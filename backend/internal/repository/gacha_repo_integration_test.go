//go:build integration

package repository

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	dbent "github.com/Wei-Shaw/sub2api/ent"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/stretchr/testify/require"
)

var gachaTestCST = time.FixedZone("CST", 8*3600)

func mustCreateGachaUser(t *testing.T, label string, balance float64) *service.User {
	t.Helper()
	client := testEntClient(t)
	u := mustCreateUser(t, client, &service.User{
		Email:   fmt.Sprintf("gacha-%s-%d@example.com", label, time.Now().UnixNano()),
		Balance: balance,
	})
	t.Cleanup(func() {
		_, _ = integrationDB.ExecContext(context.Background(), "DELETE FROM users WHERE id = $1", u.ID)
	})
	return u
}

func mustCreateGachaRedeemCode(t *testing.T, client *dbent.Client, userID int64, typ string, value float64, usedAt time.Time) *dbent.RedeemCode {
	t.Helper()
	rc, err := client.RedeemCode.Create().
		SetCode(fmt.Sprintf("GACHA-%d-%d", userID, time.Now().UnixNano())).
		SetType(typ).
		SetValue(value).
		SetStatus(service.StatusUsed).
		SetUsedBy(userID).
		SetUsedAt(usedAt).
		Save(context.Background())
	require.NoError(t, err)
	t.Cleanup(func() {
		_, _ = integrationDB.ExecContext(context.Background(), "DELETE FROM redeem_codes WHERE id = $1", rc.ID)
	})
	return rc
}

func gachaTestInput(userID int64, mode string) service.GachaDrawInput {
	now := time.Now()
	l := now.In(gachaTestCST)
	return service.GachaDrawInput{
		UserID:     userID,
		Mode:       mode,
		BatchID:    fmt.Sprintf("test-%d", now.UnixNano()),
		Now:        now,
		DayStart:   time.Date(l.Year(), l.Month(), l.Day(), 0, 0, 0, 0, gachaTestCST),
		MonthStart: time.Date(l.Year(), l.Month(), 1, 0, 0, 0, 0, gachaTestCST),
		Day:        l.Format("2006-01-02"),
		Month:      l.Format("2006-01"),
	}
}

// fixedTenPlan：9 张 N（每张 0.2）+ 第 10 张 last。
func fixedTenPlan(last service.GachaDrawOutcome) *service.GachaDrawPlan {
	plan := &service.GachaDrawPlan{Mode: service.GachaPoolTen, TicketsUsed: 10, NewPityCount: 0}
	for i := 1; i <= 9; i++ {
		plan.Outcomes = append(plan.Outcomes, service.GachaDrawOutcome{Pool: service.GachaPoolTen, Slot: i, CardID: i, Rarity: service.GachaRarityN, Reward: 0.2})
		plan.TotalReward += 0.2
	}
	last.Pool = service.GachaPoolTen
	last.Slot = 10
	plan.Outcomes = append(plan.Outcomes, last)
	plan.TotalReward += last.Reward
	return plan
}

func grantForTest(t *testing.T, repo service.GachaRepository, userID int64, ref string, qty int, expires time.Time) {
	t.Helper()
	ok, err := repo.GrantTickets(context.Background(), service.GachaGrantInput{
		UserID: userID, Source: service.GachaSourceAdminManual, SourceRef: ref, Quantity: qty, Reason: "test", ExpiresAt: expires,
	})
	require.NoError(t, err)
	require.True(t, ok)
}

func TestGachaRepository_TenPullConsumesTicketsByExpiryAndCreditsBalance(t *testing.T) {
	ctx := context.Background()
	client := testEntClient(t)
	repo := NewGachaRepository(client)
	u := mustCreateGachaUser(t, "ten", 1)

	now := time.Now()
	refA := fmt.Sprintf("test:a:%d", u.ID)
	refB := fmt.Sprintf("test:b:%d", u.ID)
	grantForTest(t, repo, u.ID, refB, 10, now.Add(20*24*time.Hour))
	grantForTest(t, repo, u.ID, refA, 3, now.Add(5*24*time.Hour))
	grantForTest(t, repo, u.ID, fmt.Sprintf("test:expired:%d", u.ID), 50, now.Add(-time.Hour))

	var seen service.GachaDrawSnapshot
	res, err := repo.Draw(ctx, gachaTestInput(u.ID, service.GachaPoolTen), func(snap service.GachaDrawSnapshot) (*service.GachaDrawPlan, error) {
		seen = snap
		return fixedTenPlan(service.GachaDrawOutcome{CardID: 40, Rarity: service.GachaRaritySR, Reward: 1.5}), nil
	})
	require.NoError(t, err)
	require.Equal(t, 13, seen.TicketsAvailable, "过期的券不算")
	require.Len(t, res.Records, 10)
	require.Equal(t, 3, res.TicketsAvailable)
	require.InDelta(t, 3.3, res.TotalReward, 1e-9)

	require.InDelta(t, 4.3, querySingleFloat(t, ctx, client, `SELECT balance FROM users WHERE id = $1`, u.ID), 1e-9)
	require.Equal(t, 0, querySingleInt(t, ctx, client, `SELECT remaining FROM gacha_ticket_grants WHERE source_ref = $1`, refA), "先用快过期的券")
	require.Equal(t, 3, querySingleInt(t, ctx, client, `SELECT remaining FROM gacha_ticket_grants WHERE source_ref = $1`, refB))
	require.Equal(t, 3, querySingleInt(t, ctx, client, `
SELECT COUNT(*) FROM gacha_draws d JOIN gacha_ticket_grants g ON g.id = d.grant_id
WHERE d.user_id = $1 AND g.source_ref = $2`, u.ID, refA))
	require.Equal(t, 10, querySingleInt(t, ctx, client, `SELECT total_draws FROM gacha_user_state WHERE user_id = $1`, u.ID))

	_, err = repo.Draw(ctx, gachaTestInput(u.ID, service.GachaPoolTen), func(snap service.GachaDrawSnapshot) (*service.GachaDrawPlan, error) {
		return fixedTenPlan(service.GachaDrawOutcome{CardID: 40, Rarity: service.GachaRaritySR, Reward: 1.5}), nil
	})
	require.True(t, errors.Is(err, service.ErrGachaNotEnoughTickets), "planner 之外也要拦住超扣：%v", err)
	require.InDelta(t, 4.3, querySingleFloat(t, ctx, client, `SELECT balance FROM users WHERE id = $1`, u.ID), 1e-9, "失败时整笔回滚")

	status, err := repo.GetUserStatus(ctx, u.ID, time.Now(), gachaTestInput(u.ID, "").DayStart)
	require.NoError(t, err)
	require.Equal(t, 3, status.TicketsAvailable)
	require.Equal(t, 3, status.NextExpiryCount)
	require.Equal(t, 10, status.CollectedCards)

	coll, err := repo.ListUserCollection(ctx, u.ID)
	require.NoError(t, err)
	require.Len(t, coll, 10)
}

func TestGachaRepository_FreeDrawOncePerDayUnderConcurrency(t *testing.T) {
	ctx := context.Background()
	client := testEntClient(t)
	repo := NewGachaRepository(client)
	u := mustCreateGachaUser(t, "free", 0)
	mustCreateGachaRedeemCode(t, client, u.ID, service.AdjustmentTypeAdminBalance, 12, time.Now().Add(-24*time.Hour))
	mustCreateGachaRedeemCode(t, client, u.ID, service.RedeemTypeBalance, 50, time.Now().Add(-40*24*time.Hour)) // 超过 30 天不算

	cfg := service.DefaultGachaConfig()
	cfg.Enabled = true
	cfg.FreeDailyBudget = 1_000_000 // 测试库里其他用例也会抽免费，避免预算干扰

	var wg sync.WaitGroup
	var mu sync.Mutex
	var okCount int
	var errs []error
	var eligible []float64
	for i := 0; i < 6; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, err := repo.Draw(ctx, gachaTestInput(u.ID, service.GachaPoolFree), func(snap service.GachaDrawSnapshot) (*service.GachaDrawPlan, error) {
				mu.Lock()
				eligible = append(eligible, snap.FreeEligibleAmount)
				mu.Unlock()
				return service.PlanGachaDraw(cfg, service.GachaPoolFree, snap, nil)
			})
			mu.Lock()
			defer mu.Unlock()
			if err == nil {
				okCount++
			} else {
				errs = append(errs, err)
			}
		}()
	}
	wg.Wait()
	require.Equal(t, 1, okCount)
	for _, err := range errs {
		require.True(t, errors.Is(err, service.ErrGachaFreeAlreadyDrawn), "unexpected error: %v", err)
	}
	for _, v := range eligible {
		require.InDelta(t, 12, v, 1e-9, "只算近 30 天的充值")
	}
	require.Equal(t, 1, querySingleInt(t, ctx, client, `SELECT COUNT(*) FROM gacha_draws WHERE user_id = $1 AND pool = 'free'`, u.ID))

	status, err := repo.GetUserStatus(ctx, u.ID, time.Now(), gachaTestInput(u.ID, "").DayStart)
	require.NoError(t, err)
	require.NotNil(t, status.TodayFree)
	require.InDelta(t, 12, status.Recharge30d, 1e-9)
}

func TestGachaRepository_TopUpGrantsAreIdempotentAndCappedPerMonth(t *testing.T) {
	ctx := context.Background()
	repo := NewGachaRepository(testEntClient(t))
	u := mustCreateGachaUser(t, "cap", 0)
	monthStart := gachaTestInput(u.ID, "").MonthStart
	in := func(ref string, qty int) service.GachaGrantInput {
		return service.GachaGrantInput{UserID: u.ID, Source: service.GachaSourceRecharge, SourceRef: fmt.Sprintf("%s:%d", ref, u.ID), Quantity: qty, BaseAmount: 100, ExpiresAt: time.Now().Add(30 * 24 * time.Hour)}
	}

	n, err := repo.GrantTopUpTickets(ctx, in("r1", 30), monthStart, 60)
	require.NoError(t, err)
	require.Equal(t, 30, n)
	n, err = repo.GrantTopUpTickets(ctx, in("r1", 30), monthStart, 60)
	require.NoError(t, err)
	require.Equal(t, 0, n, "同一笔充值只送一次")

	grantForTest(t, repo, u.ID, fmt.Sprintf("manual:%d", u.ID), 20, time.Now().Add(time.Hour)) // 手动发券不占充值月上限

	n, err = repo.GrantTopUpTickets(ctx, in("r2", 25), monthStart, 60)
	require.NoError(t, err)
	require.Equal(t, 25, n)
	n, err = repo.GrantTopUpTickets(ctx, in("r3", 15), monthStart, 60)
	require.NoError(t, err)
	require.Equal(t, 5, n, "到月上限截断")
	n, err = repo.GrantTopUpTickets(ctx, in("r4", 1), monthStart, 60)
	require.NoError(t, err)
	require.Equal(t, 0, n)
}

func TestGachaRepository_RefundClawbackRevokesTicketsDrawsAndVoucher(t *testing.T) {
	ctx := context.Background()
	client := testEntClient(t)
	repo := NewGachaRepository(client)
	u := mustCreateGachaUser(t, "refund", 0)
	rc := mustCreateGachaRedeemCode(t, client, u.ID, service.RedeemTypeBalance, 100, time.Now())

	n, err := repo.GrantTopUpTickets(ctx, service.GachaGrantInput{
		UserID: u.ID, Source: service.GachaSourceRecharge, SourceRef: service.GachaRedeemSourceRef(rc.Code), Quantity: 15, BaseAmount: 100, ExpiresAt: time.Now().Add(30 * 24 * time.Hour),
	}, gachaTestInput(u.ID, "").MonthStart, 60)
	require.NoError(t, err)
	require.Equal(t, 15, n)

	res, err := repo.Draw(ctx, gachaTestInput(u.ID, service.GachaPoolTen), func(snap service.GachaDrawSnapshot) (*service.GachaDrawPlan, error) {
		return fixedTenPlan(service.GachaDrawOutcome{CardID: 51, Rarity: service.GachaRarityUR, URVoucher: true}), nil
	})
	require.NoError(t, err)
	require.Len(t, res.VoucherIDs, 1)
	require.InDelta(t, 1.8, querySingleFloat(t, ctx, client, `SELECT balance FROM users WHERE id = $1`, u.ID), 1e-9)

	feed := NewGachaRepository(client)
	wins, err := feed.RecentWins(ctx)
	require.NoError(t, err)
	require.Len(t, wins, 8)
	require.Equal(t, service.GachaWin{CardID: 51, Rarity: "UR"}, wins[0])
	ids := make([]int64, 0, 10)
	for _, record := range res.Records {
		ids = append(ids, record.ID)
	}
	batch := res.Records[0].BatchID
	check := func(uid int64, key string, draws []int64, want bool) {
		t.Helper()
		valid, checkErr := feed.ShareableDraws(ctx, uid, key, draws)
		require.NoError(t, checkErr)
		require.Equal(t, want, valid)
	}
	check(u.ID, batch, ids, true)
	check(u.ID+1, batch, ids, false)
	check(u.ID, "stale", ids, false)
	check(u.ID, batch, ids[:1], false)
	check(u.ID, batch, append([]int64{ids[1]}, ids[1:]...), false)
	_, err = client.ExecContext(ctx, `UPDATE gacha_ur_vouchers SET recovery_requested_at=NOW() WHERE draw_id=$1`, ids[9])
	require.NoError(t, err)
	check(u.ID, batch, ids, false)
	_, err = client.ExecContext(ctx, `UPDATE gacha_ur_vouchers SET recovery_requested_at=NULL WHERE draw_id=$1`, ids[9])
	require.NoError(t, err)
	check(u.ID, batch, ids, true)
	// 用户先花掉一部分
	_, err = client.ExecContext(ctx, `UPDATE users SET balance = 0.5 WHERE id = $1`, u.ID)
	require.NoError(t, err)

	cb, err := repo.ClawbackRedeemCode(ctx, rc.Code, "订单 1 退款", 1)
	require.NoError(t, err)
	require.NotNil(t, cb)
	require.Equal(t, 5, cb.TicketsRevoked)
	require.Equal(t, 10, cb.DrawsRevoked)
	require.InDelta(t, 1.8, cb.RewardRevoked, 1e-9)
	require.InDelta(t, 1.8, cb.BalanceDeducted, 1e-9, "全额扣回，余额不够扣成负数")
	require.Equal(t, 1, cb.VouchersRevoked)
	wins, err = feed.RecentWins(ctx)
	require.NoError(t, err)
	require.Empty(t, wins, "refund on a separate repository must take effect before cache expiry")
	check(u.ID, batch, ids, false)
	require.InDelta(t, -1.3, querySingleFloat(t, ctx, client, `SELECT balance FROM users WHERE id = $1`, u.ID), 1e-9)

	// 兑换码那一行被后台删了也照样能收回（幂等键用的是兑换码字符串）
	_, err = client.ExecContext(ctx, `DELETE FROM redeem_codes WHERE id = $1`, rc.ID)
	require.NoError(t, err)
	require.Equal(t, 1, querySingleInt(t, ctx, client, `SELECT COUNT(*) FROM gacha_ur_vouchers WHERE user_id = $1 AND status = 'revoked'`, u.ID))

	again, err := repo.ClawbackRedeemCode(ctx, rc.Code, "订单 1 退款", 1)
	require.NoError(t, err)
	require.Equal(t, 0, again.TicketsRevoked)
	require.Equal(t, 0, again.DrawsRevoked)
	require.Equal(t, 0.0, again.BalanceDeducted, "重复回收不再扣钱")

	none, err := repo.ClawbackRedeemCode(ctx, "NO-SUCH-CODE", "x", 1)
	require.NoError(t, err)
	require.Nil(t, none)
}

func TestGachaRepository_InviteTicketRules(t *testing.T) {
	ctx := context.Background()
	client := testEntClient(t)
	repo := NewGachaRepository(client)
	inviter := mustCreateGachaUser(t, "inviter", 0)
	seedInvitee := func(label string, sameIP bool) int64 {
		u := mustCreateGachaUser(t, label, 0)
		_, err := client.ExecContext(ctx, `
INSERT INTO user_affiliates (user_id, aff_code, inviter_id, same_ip_warning, created_at, updated_at)
VALUES ($1, $2, $3, $4, NOW(), NOW())`, u.ID, fmt.Sprintf("GT%d", u.ID), inviter.ID, sameIP)
		require.NoError(t, err)
		return u.ID
	}
	flagged := seedInvitee("flagged", true)
	clean1 := seedInvitee("clean1", false)
	clean2 := seedInvitee("clean2", false)
	stranger := mustCreateGachaUser(t, "stranger", 0)

	in := gachaTestInput(inviter.ID, "")
	exp := time.Now().Add(30 * 24 * time.Hour)

	ok, err := repo.GrantInviteTicket(ctx, inviter.ID, flagged, 1, exp, in.DayStart, 0)
	require.NoError(t, err)
	require.False(t, ok, "同 IP 预警的邀请不送券")

	ok, err = repo.GrantInviteTicket(ctx, inviter.ID, stranger.ID, 1, exp, in.DayStart, 0)
	require.NoError(t, err)
	require.False(t, ok, "不是自己邀请的人不送券")

	ok, err = repo.GrantInviteTicket(ctx, inviter.ID, clean1, 1, exp, in.DayStart, 0)
	require.NoError(t, err)
	require.True(t, ok)

	ok, err = repo.GrantInviteTicket(ctx, inviter.ID, clean2, 1, exp, in.DayStart, 0)
	require.NoError(t, err)
	require.True(t, ok, "不设每日上限时同一天邀几个送几张")

	ok, err = repo.GrantInviteTicket(ctx, inviter.ID, clean1, 1, exp, in.DayStart, 0)
	require.NoError(t, err)
	require.False(t, ok, "同一个被邀请人只送一次")
	require.Equal(t, 2, querySingleInt(t, ctx, client, `SELECT COALESCE(SUM(quantity), 0) FROM gacha_ticket_grants WHERE user_id = $1 AND source = 'invite'`, inviter.ID))

	clean3 := seedInvitee("clean3", false)
	ok, err = repo.GrantInviteTicket(ctx, inviter.ID, clean3, 1, exp, in.DayStart, 2)
	require.NoError(t, err)
	require.False(t, ok, "后台设了每天最多 2 张时，第 3 位不再送")

	st, err := repo.GetUserStatus(ctx, inviter.ID, time.Now(), in.DayStart)
	require.NoError(t, err)
	require.Equal(t, 2, st.InviteTickets)
	require.Equal(t, 2, st.InviteRegisterToday)
	_, err = client.ExecContext(ctx, `INSERT INTO user_affiliates (user_id,aff_code,trial_grant_paused) VALUES ($1,$2,true)`, inviter.ID, fmt.Sprintf("PA%d", inviter.ID))
	require.NoError(t, err)
	_, err = client.ExecContext(ctx, `UPDATE gacha_ticket_grants SET status='revoked' WHERE user_id=$1 AND source='invite'`, inviter.ID)
	require.NoError(t, err)
	st, err = repo.GetUserStatus(ctx, inviter.ID, time.Now(), in.DayStart)
	require.NoError(t, err)
	require.True(t, st.InviteRegisterPaused)
	require.Zero(t, st.InviteTickets)
	require.Equal(t, 2, st.InviteRegisterToday, "the grant cap counts issued quantities, even revoked ones")
	live, err := repo.GetGachaActivity(ctx, inviter.ID, time.Now(), in.DayStart, fmt.Sprintf("PA%d", inviter.ID))
	require.NoError(t, err)
	require.Equal(t, st.TicketsAvailable, live.TicketsAvailable)
	require.Equal(t, st.InviteRegisterToday, live.InviteRegisterToday)
	require.Equal(t, st.InviteRegisterPaused, live.InviteRegisterPaused)
	require.True(t, live.InviteMatches)
	live, err = repo.GetGachaActivity(ctx, inviter.ID, time.Now(), in.DayStart, "other")
	require.NoError(t, err)
	require.False(t, live.InviteMatches)
	st, err = repo.GetUserStatus(ctx, inviter.ID, time.Now(), in.DayStart.AddDate(0, 0, 1))
	require.NoError(t, err)
	require.Zero(t, st.InviteRegisterToday)
}

func TestGachaRepository_InviteTicketSameNetworkLimit(t *testing.T) {
	ctx := context.Background()
	client := testEntClient(t)
	repo := NewGachaRepository(client)
	inviter := mustCreateGachaUser(t, "net-inviter", 0)
	subnet := fmt.Sprintf("10.%d.%d.0/24", time.Now().UnixNano()%200, inviter.ID%200)
	seed := func(label, ip string) int64 {
		u := mustCreateGachaUser(t, label, 0)
		_, err := client.ExecContext(ctx, `
INSERT INTO user_affiliates (user_id, aff_code, inviter_id, register_ip, register_ip_subnet, created_at, updated_at)
VALUES ($1, $2, $3, $4, $5, NOW(), NOW())`, u.ID, fmt.Sprintf("GN%d", u.ID), inviter.ID, ip, subnet)
		require.NoError(t, err)
		return u.ID
	}
	in := gachaTestInput(inviter.ID, "")
	exp := time.Now().Add(30 * 24 * time.Hour)
	for i, want := range []bool{true, true, false} {
		id := seed(fmt.Sprintf("net-%d", i), fmt.Sprintf("%s.%d", subnet[:len(subnet)-5], 10+i))
		ok, err := repo.GrantInviteTicket(ctx, inviter.ID, id, 1, exp, in.DayStart, 0)
		require.NoError(t, err)
		require.Equal(t, want, ok, "同网段 24 小时内最多送 2 次，第 %d 位", i+1)
	}
}

func TestGachaRepository_InvitePaidTicketsAndRefundClawback(t *testing.T) {
	ctx := context.Background()
	client := testEntClient(t)
	repo := NewGachaRepository(client)
	inviter := mustCreateGachaUser(t, "paid-inviter", 0)
	invitee := mustCreateGachaUser(t, "paid-invitee", 0)
	stranger := mustCreateGachaUser(t, "paid-stranger", 0)
	_, err := client.ExecContext(ctx, `
INSERT INTO user_affiliates (user_id, aff_code, inviter_id, total_paid_amount, created_at, updated_at)
VALUES ($1, $2, $3, 6, NOW(), NOW())`, invitee.ID, fmt.Sprintf("GP%d", invitee.ID), inviter.ID)
	require.NoError(t, err)
	exp := time.Now().Add(30 * 24 * time.Hour)

	ok, err := repo.GrantInvitePaidTickets(ctx, inviter.ID, invitee.ID, 3, 10, exp)
	require.NoError(t, err)
	require.False(t, ok, "好友只充了 6 元，不送")

	_, err = client.ExecContext(ctx, `UPDATE user_affiliates SET total_paid_amount = 10 WHERE user_id = $1`, invitee.ID)
	require.NoError(t, err)
	ok, err = repo.GrantInvitePaidTickets(ctx, stranger.ID, invitee.ID, 3, 10, exp)
	require.NoError(t, err)
	require.False(t, ok, "不是自己邀请的人不送")

	ok, err = repo.GrantInvitePaidTickets(ctx, inviter.ID, invitee.ID, 3, 10, exp)
	require.NoError(t, err)
	require.True(t, ok)
	ok, err = repo.GrantInvitePaidTickets(ctx, inviter.ID, invitee.ID, 3, 10, exp)
	require.NoError(t, err)
	require.False(t, ok, "每位好友只送一次")
	require.Equal(t, 3, querySingleInt(t, ctx, client, `SELECT remaining FROM gacha_ticket_grants WHERE source_ref = $1`, fmt.Sprintf("invite_paid:%d", invitee.ID)))

	// 邀请人用其中 1 张抽了一次 R
	_, err = repo.Draw(ctx, gachaTestInput(inviter.ID, service.GachaPoolSingle), func(snap service.GachaDrawSnapshot) (*service.GachaDrawPlan, error) {
		return &service.GachaDrawPlan{
			Mode: service.GachaPoolSingle, TicketsUsed: 1, TotalReward: 0.5,
			Outcomes: []service.GachaDrawOutcome{{Pool: service.GachaPoolSingle, Slot: 1, CardID: 12, Rarity: service.GachaRarityR, Reward: 0.5}},
		}, nil
	})
	require.NoError(t, err)

	cb, err := repo.ClawbackInvitePaid(ctx, invitee.ID, 9, "订单 9 退款")
	require.NoError(t, err)
	require.Nil(t, cb, "好友累计实付还没跌破门槛，不收回")

	_, err = client.ExecContext(ctx, `UPDATE user_affiliates SET total_paid_amount = 4 WHERE user_id = $1`, invitee.ID)
	require.NoError(t, err)
	cb, err = repo.ClawbackInvitePaid(ctx, invitee.ID, 9, "订单 9 退款")
	require.NoError(t, err)
	require.NotNil(t, cb)
	require.Equal(t, inviter.ID, cb.UserID)
	require.Equal(t, 2, cb.TicketsRevoked)
	require.Equal(t, 1, cb.DrawsRevoked)
	require.InDelta(t, 0.5, cb.BalanceDeducted, 1e-9)
	require.InDelta(t, 0, querySingleFloat(t, ctx, client, `SELECT balance FROM users WHERE id = $1`, inviter.ID), 1e-9)

	st, err := repo.GetUserStatus(ctx, inviter.ID, time.Now(), gachaTestInput(inviter.ID, "").DayStart)
	require.NoError(t, err)
	require.Equal(t, 0, st.InviteTickets, "作废的券不算进邀请战绩")
	require.Equal(t, 0, st.TicketsAvailable)
}

func TestGachaRepository_ListUserInvites(t *testing.T) {
	ctx := context.Background()
	client := testEntClient(t)
	repo := NewGachaRepository(client)
	inviter := mustCreateGachaUser(t, "list-inviter", 0)
	other := mustCreateGachaUser(t, "list-other", 0)
	seed := func(label string, paid float64, sameIP bool, at time.Time, by int64) int64 {
		u := mustCreateGachaUser(t, label, 0)
		_, err := client.ExecContext(ctx, `
INSERT INTO user_affiliates (user_id, aff_code, inviter_id, total_paid_amount, same_ip_warning, created_at, updated_at)
VALUES ($1, $2, $3, $4, $5, $6, $6)`, u.ID, fmt.Sprintf("GL%d", u.ID), by, paid, sameIP, at)
		require.NoError(t, err)
		return u.ID
	}
	base := time.Now().Add(-time.Hour)
	paidFriend := seed("list-paid", 12, false, base, inviter.ID)                  // 注册 +1、充值 +3
	newFriend := seed("list-new", 0, false, base.Add(time.Minute), inviter.ID)    // 注册 +1、还没充
	flagged := seed("list-flagged", 0, true, base.Add(2*time.Minute), inviter.ID) // 风控拦下
	early := seed("list-early", 20, false, base.Add(3*time.Minute), inviter.ID)   // 充满了但活动前，没送
	_ = seed("list-not-mine", 50, false, base.Add(4*time.Minute), other.ID)       // 别人邀请的，不出现

	in := gachaTestInput(inviter.ID, "")
	exp := time.Now().Add(30 * 24 * time.Hour)
	for _, id := range []int64{paidFriend, newFriend, flagged} {
		_, err := repo.GrantInviteTicket(ctx, inviter.ID, id, 1, exp, in.DayStart, 0)
		require.NoError(t, err)
	}
	ok, err := repo.GrantInvitePaidTickets(ctx, inviter.ID, paidFriend, 3, 10, exp)
	require.NoError(t, err)
	require.True(t, ok)

	items, total, summary, err := repo.ListUserInvites(ctx, inviter.ID, 10, 1, 20)
	require.NoError(t, err)
	require.EqualValues(t, 4, total)
	require.Equal(t, service.GachaInviteSummary{Invited: 4, PaidReached: 2, Tickets: 5}, *summary)
	require.Len(t, items, 4)
	byID := map[int64]service.GachaInviteRecord{}
	for _, it := range items {
		byID[it.InviteeID] = it
	}
	require.Equal(t, early, items[0].InviteeID, "按注册时间倒序")

	require.Equal(t, "granted", byID[paidFriend].RegisterStatus)
	require.Equal(t, 1, byID[paidFriend].RegisterTickets)
	require.Equal(t, "granted", byID[paidFriend].PaidStatus)
	require.Equal(t, 3, byID[paidFriend].PaidTickets)

	require.Equal(t, "granted", byID[newFriend].RegisterStatus)
	require.Equal(t, "pending", byID[newFriend].PaidStatus)

	require.Equal(t, "none", byID[flagged].RegisterStatus)
	require.Equal(t, 0, byID[flagged].RegisterTickets)

	require.Equal(t, "none", byID[early].RegisterStatus)
	require.Equal(t, "none", byID[early].PaidStatus, "充满了但没有这笔券")

	// 好友退款跌破门槛，充值那 3 张收回后显示「已收回」，汇总不再算它
	_, err = client.ExecContext(ctx, `UPDATE user_affiliates SET total_paid_amount = 4 WHERE user_id = $1`, paidFriend)
	require.NoError(t, err)
	_, err = repo.ClawbackInvitePaid(ctx, paidFriend, 10, "退款")
	require.NoError(t, err)
	items, _, summary, err = repo.ListUserInvites(ctx, inviter.ID, 10, 1, 2)
	require.NoError(t, err)
	require.Len(t, items, 2, "分页")
	require.Equal(t, 2, summary.Tickets)
	require.Equal(t, 1, summary.PaidReached)
	items, _, _, err = repo.ListUserInvites(ctx, inviter.ID, 10, 2, 2)
	require.NoError(t, err)
	for _, it := range items {
		if it.InviteeID == paidFriend {
			require.Equal(t, "revoked", it.PaidStatus)
		}
	}

	empty, total, summary, err := repo.ListUserInvites(ctx, other.ID+100000, 10, 1, 20)
	require.NoError(t, err)
	require.Empty(t, empty)
	require.EqualValues(t, 0, total)
	require.Equal(t, 0, summary.Invited)
}

func TestGachaRepository_LaunchCandidatesAndVoucherDelivery(t *testing.T) {
	ctx := context.Background()
	client := testEntClient(t)
	repo := NewGachaRepository(client)
	big := mustCreateGachaUser(t, "big", 0)
	small := mustCreateGachaUser(t, "small", 0)
	mustCreateGachaRedeemCode(t, client, big.ID, service.AdjustmentTypeAdminBalance, 800, time.Now().Add(-90*24*time.Hour))
	mustCreateGachaRedeemCode(t, client, big.ID, service.RedeemTypeBalance, 300, time.Now().Add(-10*24*time.Hour))
	mustCreateGachaRedeemCode(t, client, small.ID, service.RedeemTypeBalance, 999, time.Now())

	find := func(list []service.GachaLaunchCandidate, id int64) *service.GachaLaunchCandidate {
		for i := range list {
			if list[i].UserID == id {
				return &list[i]
			}
		}
		return nil
	}
	list, err := repo.ListLaunchCandidates(ctx, 1000)
	require.NoError(t, err)
	c := find(list, big.ID)
	require.NotNil(t, c)
	require.InDelta(t, 1100, c.NetInflow, 1e-9)
	require.InDelta(t, 800, c.AdminInflow, 1e-9)
	require.False(t, c.AlreadyGiven)
	require.Nil(t, find(list, small.ID))

	ok, err := repo.GrantTickets(ctx, service.GachaGrantInput{UserID: big.ID, Source: service.GachaSourceLaunch, SourceRef: fmt.Sprintf("launch:%d", big.ID), Quantity: 10, ExpiresAt: time.Now().Add(time.Hour)})
	require.NoError(t, err)
	require.True(t, ok)
	list, err = repo.ListLaunchCandidates(ctx, 1000)
	require.NoError(t, err)
	require.True(t, find(list, big.ID).AlreadyGiven)

	res, err := repo.Draw(ctx, gachaTestInput(big.ID, service.GachaPoolTen), func(snap service.GachaDrawSnapshot) (*service.GachaDrawPlan, error) {
		return fixedTenPlan(service.GachaDrawOutcome{Rarity: service.GachaRarityUR, URVoucher: true}), nil
	})
	require.NoError(t, err)
	vid := res.VoucherIDs[0]
	v, err := repo.UpdateURVoucher(ctx, vid, service.GachaVoucherDelivered, "已交付 team 子号", big.ID)
	require.NoError(t, err)
	require.Equal(t, service.GachaVoucherDelivered, v.Status)
	require.NotNil(t, v.DeliveredAt)
	_, err = repo.UpdateURVoucher(ctx, vid, service.GachaVoucherRevoked, "", big.ID)
	require.Error(t, err, "已交付的不能再改")

	grants, total, err := repo.ListGrants(ctx, service.GachaAdminFilter{UserID: big.ID, Page: 1, PageSize: 20})
	require.NoError(t, err)
	require.Equal(t, int64(1), total)
	require.Equal(t, 0, grants[0].Remaining)

	draws, total, err := repo.ListDraws(ctx, service.GachaAdminFilter{UserID: big.ID, Rarity: service.GachaRarityUR, Page: 1, PageSize: 20})
	require.NoError(t, err)
	require.Equal(t, int64(1), total)
	require.NotNil(t, draws[0].URVoucherID)

	revoked, err := repo.RevokeGrant(ctx, grants[0].ID, "测试作废")
	require.NoError(t, err)
	require.Equal(t, service.GachaGrantStatusRevoked, revoked.Status)
	_, err = repo.RevokeGrant(ctx, grants[0].ID, "again")
	require.Error(t, err)

	ov, err := repo.Overview(ctx, time.Now(), gachaTestInput(big.ID, "").DayStart, gachaTestInput(big.ID, "").MonthStart)
	require.NoError(t, err)
	require.GreaterOrEqual(t, ov.MonthURIssued, 1)
	require.GreaterOrEqual(t, ov.MonthTicketsGranted[service.GachaSourceLaunch], 10)
}

func TestGachaRepository_DismissIntro(t *testing.T) {
	ctx := context.Background()
	repo := NewGachaRepository(testEntClient(t))
	u := mustCreateGachaUser(t, "intro", 0)
	require.NoError(t, repo.DismissIntro(ctx, u.ID))
	require.NoError(t, repo.DismissIntro(ctx, u.ID))
	status, err := repo.GetUserStatus(ctx, u.ID, time.Now(), gachaTestInput(u.ID, "").DayStart)
	require.NoError(t, err)
	require.True(t, status.IntroDismissed)
	require.NoError(t, repo.DismissIntro(ctx, 999_999_999), "不存在的用户静默忽略")
}

func TestGachaRepository_ResolveUserEmails(t *testing.T) {
	ctx := context.Background()
	repo := NewGachaRepository(testEntClient(t))
	u := mustCreateGachaUser(t, "email-lookup", 0)
	lower := strings.ToLower(u.Email)

	found, err := repo.ResolveUserEmails(ctx, []string{lower, "nobody-" + lower})
	require.NoError(t, err)
	require.Equal(t, map[string]int64{lower: u.ID}, found)

	empty, err := repo.ResolveUserEmails(ctx, nil)
	require.NoError(t, err)
	require.Empty(t, empty)
}

func TestGachaRepository_ConcurrentTenPullsAndListQueries(t *testing.T) {
	ctx := context.Background()
	client := testEntClient(t)
	repo := NewGachaRepository(client)
	u := mustCreateGachaUser(t, "lists", 0)
	grantForTest(t, repo, u.ID, fmt.Sprintf("lists:%d", u.ID), 11, time.Now().Add(24*time.Hour))

	var wg sync.WaitGroup
	var mu sync.Mutex
	okCount := 0
	var errs []error
	for i := 0; i < 4; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, err := repo.Draw(ctx, gachaTestInput(u.ID, service.GachaPoolTen), func(snap service.GachaDrawSnapshot) (*service.GachaDrawPlan, error) {
				if snap.TicketsAvailable < 10 {
					return nil, service.ErrGachaNotEnoughTickets
				}
				return fixedTenPlan(service.GachaDrawOutcome{CardID: 41, Rarity: service.GachaRaritySR, Reward: 1.5}), nil
			})
			mu.Lock()
			defer mu.Unlock()
			if err == nil {
				okCount++
			} else {
				errs = append(errs, err)
			}
		}()
	}
	wg.Wait()
	require.Equal(t, 1, okCount, "11 张券只够一次十连")
	for _, err := range errs {
		require.True(t, errors.Is(err, service.ErrGachaNotEnoughTickets), "unexpected: %v", err)
	}

	_, err := repo.Draw(ctx, gachaTestInput(u.ID, service.GachaPoolSingle), func(snap service.GachaDrawSnapshot) (*service.GachaDrawPlan, error) {
		require.Equal(t, 1, snap.TicketsAvailable)
		require.Equal(t, 0, snap.PityCount)
		return &service.GachaDrawPlan{Mode: service.GachaPoolSingle, TicketsUsed: 1, NewPityCount: 1, TotalReward: 0.2,
			Outcomes: []service.GachaDrawOutcome{{Pool: service.GachaPoolSingle, Slot: 1, CardID: 3, Rarity: service.GachaRarityN, Reward: 0.2}}}, nil
	})
	require.NoError(t, err)
	require.InDelta(t, 3.5, querySingleFloat(t, ctx, client, `SELECT balance FROM users WHERE id = $1`, u.ID), 1e-9)

	draws, total, err := repo.ListUserDraws(ctx, u.ID, 1, 5)
	require.NoError(t, err)
	require.Equal(t, int64(11), total)
	require.Len(t, draws, 5)
	require.Equal(t, service.GachaPoolSingle, draws[0].Pool, "最新的在前")

	grants, total, err := repo.ListUserGrants(ctx, u.ID, 1, 20)
	require.NoError(t, err)
	require.Equal(t, int64(1), total)
	require.Equal(t, 0, grants[0].Remaining)

	for _, f := range []service.GachaAdminFilter{
		{UserID: u.ID, Pool: service.GachaPoolTen, Status: service.GachaDrawStatusGranted},
		{Source: service.GachaSourceAdminManual, Status: service.GachaGrantStatusActive},
		{Status: service.GachaVoucherPending},
	} {
		f.Page, f.PageSize = 1, 10
		_, _, err = repo.ListDraws(ctx, f)
		require.NoError(t, err)
		_, _, err = repo.ListGrants(ctx, f)
		require.NoError(t, err)
		_, _, err = repo.ListURVouchers(ctx, f)
		require.NoError(t, err)
	}
	ten, total, err := repo.ListDraws(ctx, service.GachaAdminFilter{UserID: u.ID, Pool: service.GachaPoolTen, Page: 1, PageSize: 20})
	require.NoError(t, err)
	require.Equal(t, int64(10), total)
	require.Equal(t, u.Email, ten[0].UserEmail)
}

func TestGachaRepository_DrawDuringTopUp(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	client := testEntClient(t)
	repo := NewGachaRepository(client)
	u := mustCreateGachaUser(t, "topup-draw", 0)
	grantForTest(t, repo, u.ID, fmt.Sprintf("existing:%d", u.ID), 10, time.Now().Add(time.Hour))

	// 模拟兑换事务已加余额、尚未发券。此时另一连接发起抽卡。
	tx, err := client.Tx(ctx)
	require.NoError(t, err)
	defer func() { _ = tx.Rollback() }()
	_, err = tx.Client().ExecContext(ctx, "UPDATE users SET balance = balance + 100 WHERE id = $1", u.ID)
	require.NoError(t, err)
	done := make(chan error, 1)
	go func() {
		_, drawErr := repo.Draw(ctx, gachaTestInput(u.ID, service.GachaPoolTen), func(service.GachaDrawSnapshot) (*service.GachaDrawPlan, error) {
			return fixedTenPlan(service.GachaDrawOutcome{CardID: 40, Rarity: service.GachaRaritySR, Reward: 1.5}), nil
		})
		done <- drawErr
	}()

	// 等待抽卡确实被本事务阻塞，避免用固定延时猜测并发时序。
	require.Eventually(t, func() bool {
		var waiting bool
		err := gachaScanRow(ctx, tx.Client(), `SELECT EXISTS (
			SELECT 1 FROM pg_locks WHERE NOT granted AND pg_backend_pid() = ANY(pg_blocking_pids(pid))
		)`, nil, &waiting)
		return err == nil && waiting
	}, 5*time.Second, 20*time.Millisecond)

	granted, err := repo.GrantTopUpTickets(dbent.NewTxContext(ctx, tx), service.GachaGrantInput{
		UserID: u.ID, Source: service.GachaSourceRecharge, SourceRef: fmt.Sprintf("topup:%d", u.ID),
		Quantity: 2, BaseAmount: 100, ExpiresAt: time.Now().Add(24 * time.Hour),
	}, time.Now(), 0)
	require.NoError(t, err)
	require.Equal(t, 2, granted)
	require.NoError(t, tx.Commit())
	require.NoError(t, <-done)
	require.InDelta(t, 103.3, querySingleFloat(t, ctx, client, "SELECT balance FROM users WHERE id = $1", u.ID), 1e-9)
	require.Equal(t, 2, querySingleInt(t, ctx, client, "SELECT SUM(remaining) FROM gacha_ticket_grants WHERE user_id = $1", u.ID))
}

func TestGachaRepository_RecentWins(t *testing.T) {
	ctx := t.Context()
	client := testEntClient(t)
	repo := NewGachaRepository(client)
	user := mustCreateGachaUser(t, "feed", 0)
	second := mustCreateGachaUser(t, "second", 0)
	draw := func(uid int64, card int, rarity string, reward float64, converted bool, age int) int64 {
		var id int64
		err := integrationDB.QueryRowContext(ctx, `INSERT INTO gacha_draws(user_id,batch_id,pool,card_id,rarity,reward_amount,ur_converted,draw_day,created_at)
  VALUES ($1,'private','ten',$2,$3,$4,$5,CURRENT_DATE,NOW()-$6*interval '1 minute') RETURNING id`, uid, card, rarity, reward, converted, age).Scan(&id)
		require.NoError(t, err)
		return id
	}
	draw(user.ID, 51, "UR", 16.5, true, 6)
	draw(user.ID, 51, "UR", 0, false, 5) // missing voucher
	draw(user.ID, 50, "SSR", 5, false, 8*24*60)
	draw(user.ID, 1, "N", 0, false, 1)
	draw(second.ID, 49, "SSR", 6, false, 3)
	v := draw(second.ID, 51, "UR", 0, false, 4)
	_, err := client.ExecContext(ctx, `INSERT INTO gacha_ur_vouchers (user_id,draw_id,issue_month,note) VALUES ($1,$2,'2026-01','private')`, second.ID, v)
	require.NoError(t, err)
	draw(user.ID, 9, "N", 0.1, false, 0)
	wins, err := repo.RecentWins(ctx)
	require.NoError(t, err)
	require.Equal(t, []service.GachaWin{
		{CardID: 49, Rarity: "SSR", Reward: 6}, {CardID: 51, Rarity: "UR"},
		{CardID: 51, Rarity: "UR", Reward: 16.5, URConverted: true}, {CardID: 9, Rarity: "N", Reward: 0.1},
	}, wins)
	_, err = client.ExecContext(ctx, `UPDATE gacha_ur_vouchers SET status='revoked' WHERE draw_id=$1`, v)
	require.NoError(t, err)
	wins, err = repo.RecentWins(ctx)
	require.NoError(t, err)
	require.Len(t, wins, 3)
	require.True(t, wins[1].URConverted)
}

func TestGachaRepository_ZeroFallbackIsShareableButNotBroadcast(t *testing.T) {
	ctx := t.Context()
	client := testEntClient(t)
	repo := NewGachaRepository(client)
	u := mustCreateGachaUser(t, "sold-out", 0)
	grantForTest(t, repo, u.ID, "zero-fallback", 10, time.Now().Add(time.Hour))
	res, err := repo.Draw(ctx, gachaTestInput(u.ID, service.GachaPoolTen), func(service.GachaDrawSnapshot) (*service.GachaDrawPlan, error) {
		return fixedTenPlan(service.GachaDrawOutcome{CardID: 51, Rarity: service.GachaRarityUR, URConverted: true}), nil
	})
	require.NoError(t, err)
	var ids []int64
	for _, d := range res.Records {
		ids = append(ids, d.ID)
	}
	valid, err := repo.ShareableDraws(ctx, u.ID, res.Records[0].BatchID, ids)
	require.NoError(t, err)
	require.True(t, valid)
	wins, err := repo.RecentWins(ctx)
	require.NoError(t, err)
	for _, w := range wins {
		require.False(t, w.URConverted && w.Reward == 0)
	}
	_, err = client.ExecContext(ctx, `UPDATE gacha_draws SET status='revoked', revoked_at=now() WHERE id=$1`, ids[9])
	require.NoError(t, err)
	valid, err = repo.ShareableDraws(ctx, u.ID, res.Records[0].BatchID, ids)
	require.NoError(t, err)
	require.False(t, valid)
}
