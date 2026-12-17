//go:build integration

package repository

import (
	"context"
	"database/sql"
	"fmt"
	"testing"
	"time"

	"entgo.io/ent/dialect"
	entsql "entgo.io/ent/dialect/sql"
	dbent "github.com/Wei-Shaw/sub2api/ent"
	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/Wei-Shaw/sub2api/migrations"
	"github.com/stretchr/testify/require"
)

func gachaWithSettings(t *testing.T, cfg service.GachaConfig) *service.GachaService {
	t.Helper()
	client := testEntClient(t)
	settings := NewSettingRepository(client)
	newService := func() *service.GachaService {
		return service.NewGachaService(NewGachaRepository(client), service.NewSettingService(settings, &config.Config{}), nil, nil)
	}
	_, err := newService().UpdateConfig(t.Context(), cfg)
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, settings.Delete(context.Background(), service.SettingKeyGachaConfig)) })
	return newService() // 冷缓存
}

func TestGachaColdConfigReadAndRedeemRetry(t *testing.T) {
	ctx := t.Context()
	cfg := service.DefaultGachaConfig()
	cfg.Enabled = true
	svc := gachaWithSettings(t, cfg)
	u := mustCreateGachaUser(t, "cold", 0)
	client := testEntClient(t)
	codes := NewRedeemCodeRepository(client)
	redeem := service.NewRedeemService(codes, NewUserRepository(client, integrationDB), nil, nil, nil, client, nil, nil)
	redeem.SetGachaService(svc)
	createCode := func(label string) string {
		code := &service.RedeemCode{Code: fmt.Sprintf("GACHA-%s-%d", label, u.ID), Type: service.RedeemTypeBalance, Status: service.StatusUnused, Value: 100}
		require.NoError(t, codes.Create(ctx, code))
		t.Cleanup(func() { _, _ = integrationDB.Exec("DELETE FROM redeem_codes WHERE id=$1", code.ID) })
		return code.Code
	}
	canceled, cancel := context.WithCancel(ctx)
	cancel()
	_, err := svc.Status(canceled, u.ID)
	require.Error(t, err)
	_, err = redeem.RedeemForAdminFulfillment(ctx, u.ID, createCode("FIRST"))
	require.NoError(t, err)
	require.Equal(t, 15, querySingleInt(t, ctx, client, "SELECT SUM(remaining) FROM gacha_ticket_grants WHERE user_id=$1", u.ID))
	require.True(t, svc.Config(ctx).Enabled)

	// 未提交配置只在兑换事务内可见，即使已有健康缓存也不能绕过。
	tx := testEntTx(t)
	_, err = tx.Client().ExecContext(ctx, "UPDATE settings SET value='invalid' WHERE key=$1", service.SettingKeyGachaConfig)
	require.NoError(t, err)
	require.Error(t, svc.OnBalanceRedeemed(dbent.NewTxContext(ctx, tx), u.ID, "UNCOMMITTED", 100))
	require.NoError(t, tx.Rollback())
	settings := NewSettingRepository(client)
	require.NoError(t, settings.Set(ctx, service.SettingKeyGachaConfig, "invalid"))
	retry := createCode("RETRY")
	_, err = redeem.RedeemForAdminFulfillment(ctx, u.ID, retry)
	require.Error(t, err)
	require.Equal(t, 100.0, querySingleFloat(t, ctx, client, "SELECT balance FROM users WHERE id=$1", u.ID))
	code, err := codes.GetByCode(ctx, retry)
	require.NoError(t, err)
	require.Equal(t, service.StatusUnused, code.Status)
	_, err = svc.UpdateConfig(ctx, cfg)
	require.NoError(t, err)
	_, err = redeem.RedeemForAdminFulfillment(ctx, u.ID, retry)
	require.NoError(t, err)
	require.Equal(t, 30, querySingleInt(t, ctx, client, "SELECT SUM(remaining) FROM gacha_ticket_grants WHERE user_id=$1", u.ID))
}

func TestGachaRepeatableReadLimits(t *testing.T) {
	for _, mode := range []string{service.GachaPoolTen, service.GachaPoolFree} {
		t.Run(mode, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
			defer cancel()
			cfg := service.DefaultGachaConfig()
			cfg.Enabled = true
			cfg.URMonthlyStock = 1
			cfg.FreeDailyBudget = 0.1
			cfg.FreeMinRecharge30d = 0
			cfg.FreePool = []service.GachaPrize{{Rarity: service.GachaRarityN, Amount: 0.1, Weight: 1_000_000}}
			cfg.GuaranteedPool = []service.GachaPrize{{Rarity: service.GachaRarityUR, Weight: 1_000_000}}
			require.NoError(t, cfg.Validate())
			type result struct {
				out *service.GachaDrawCommitted
				err error
			}
			var pids [2]int
			var repos [2]service.GachaRepository
			var inputs [2]service.GachaDrawInput
			for i := range repos {
				db, err := sql.Open("postgres", integrationDSN)
				require.NoError(t, err)
				t.Cleanup(func() { _ = db.Close() })
				db.SetMaxOpenConns(1)
				_, err = db.ExecContext(ctx, "SET SESSION CHARACTERISTICS AS TRANSACTION ISOLATION LEVEL REPEATABLE READ")
				require.NoError(t, err)
				var level string
				require.NoError(t, db.QueryRowContext(ctx, "SELECT pg_backend_pid(),current_setting('transaction_isolation')").Scan(&pids[i], &level))
				require.Equal(t, "repeatable read", level)
				repos[i] = NewGachaRepository(dbent.NewClient(dbent.Driver(entsql.OpenDB(dialect.Postgres, db))))
				u := mustCreateGachaUser(t, "rr", 0)
				inputs[i] = gachaTestInput(u.ID, mode)
				inputs[i].Day = "2035-02-01"
				inputs[i].Month = "2035-02"
				if mode == service.GachaPoolTen {
					grantForTest(t, repos[i], u.ID, fmt.Sprintf("rr:%d", u.ID), 10, time.Now().Add(time.Hour))
				}
			}
			locked, release := make(chan struct{}), make(chan struct{})
			draw := func(i int) <-chan result {
				done := make(chan result, 1)
				go func() {
					out, err := repos[i].Draw(ctx, inputs[i], func(snap service.GachaDrawSnapshot) (*service.GachaDrawPlan, error) {
						if i == 0 {
							close(locked)
							select {
							case <-release:
							case <-ctx.Done():
								return nil, ctx.Err()
							}
						}
						return service.PlanGachaDraw(cfg, mode, snap, nil)
					})
					done <- result{out, err}
				}()
				return done
			}
			first := draw(0)
			select {
			case <-locked:
			case r := <-first:
				t.Fatalf("first draw stopped before planner: %v", r.err)
			case <-ctx.Done():
				t.Fatal(ctx.Err())
			}
			second := draw(1)
			// 确认第二个会话实际在等第一个会话的全局咨询锁。
			require.Eventually(t, func() bool {
				var waiting bool
				err := integrationDB.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM pg_locks WHERE pid=$1 AND locktype='advisory' AND NOT granted AND $2=ANY(pg_blocking_pids(pid)))`, pids[1], pids[0]).Scan(&waiting)
				return err == nil && waiting
			}, 5*time.Second, 10*time.Millisecond)
			close(release)
			a, b := <-first, <-second
			require.NoError(t, a.err)
			if mode == service.GachaPoolTen {
				require.NoError(t, b.err)
				require.Len(t, a.out.VoucherIDs, 1)
				require.Empty(t, b.out.VoucherIDs)
				require.True(t, b.out.Records[9].URConverted)
				require.Equal(t, cfg.URFallbackAmount, b.out.Records[9].Reward)
				require.Equal(t, 1, querySingleInt(t, ctx, testEntClient(t), "SELECT COUNT(*) FROM gacha_ur_vouchers WHERE issue_month=$1", inputs[0].Month))
			} else {
				require.ErrorIs(t, b.err, service.ErrGachaFreeBudgetExhausted)
				require.Equal(t, cfg.FreeDailyBudget, querySingleFloat(t, ctx, testEntClient(t), "SELECT SUM(reward_amount) FROM gacha_draws WHERE pool='free' AND draw_day=$1", inputs[0].Day))
			}
		})
	}
}

func TestGachaRejectsOuterStaleSnapshot(t *testing.T) {
	client := testEntClient(t)
	for _, level := range []sql.IsolationLevel{sql.LevelRepeatableRead, sql.LevelSerializable} {
		tx, err := client.BeginTx(t.Context(), &sql.TxOptions{Isolation: level})
		require.NoError(t, err)
		defer func() { _ = tx.Rollback() }()
		_, err = NewGachaRepository(client).Draw(dbent.NewTxContext(t.Context(), tx), gachaTestInput(1, service.GachaPoolTen), nil)
		require.ErrorIs(t, err, ErrGachaTransactionIsolation)
		_, err = NewGachaRepository(tx.Client()).Draw(t.Context(), gachaTestInput(1, service.GachaPoolFree), nil)
		require.ErrorIs(t, err, ErrGachaTransactionIsolation)
	}
}

func TestGachaDeliveredRecoveryAndMigration256(t *testing.T) {
	ctx := t.Context()
	u := mustCreateGachaUser(t, "recover", 0)
	client := testEntClient(t)
	repo := NewGachaRepository(client)
	svc := gachaWithSettings(t, service.DefaultGachaConfig())
	code := fmt.Sprintf("UR-%d", u.ID)
	grantForTest(t, repo, u.ID, service.GachaRedeemSourceRef(code), 10, time.Now().Add(time.Hour))
	draw, err := repo.Draw(ctx, gachaTestInput(u.ID, service.GachaPoolTen), func(service.GachaDrawSnapshot) (*service.GachaDrawPlan, error) {
		return fixedTenPlan(service.GachaDrawOutcome{Rarity: service.GachaRarityUR, URVoucher: true}), nil
	})
	require.NoError(t, err)
	id := draw.VoucherIDs[0]
	delivered, err := repo.UpdateURVoucher(ctx, id, service.GachaVoucherDelivered, "delivered", u.ID)
	require.NoError(t, err)
	_, err = svc.AdminUpdateURVoucher(ctx, id, service.GachaVoucherRecovered, "", u.ID)
	require.Error(t, err)
	refund := func(commit bool) *service.GachaClawbackResult {
		tx := testEntTx(t)
		results, err := svc.ClawbackOnPaymentRefund(dbent.NewTxContext(ctx, tx), code, 912, u.ID)
		require.NoError(t, err)
		require.Len(t, results, 1)
		if commit {
			require.NoError(t, tx.Commit())
		} else {
			require.NoError(t, tx.Rollback())
		}
		return results[0]
	}
	require.Equal(t, []int64{id}, refund(false).RecoveryVoucherIDs)
	require.Equal(t, []int64{id}, refund(true).RecoveryVoucherIDs)
	require.Empty(t, refund(true).RecoveryVoucherIDs)
	migration, err := migrations.FS.ReadFile("256_daily_gacha.sql")
	require.NoError(t, err)
	for range 2 {
		_, err = integrationDB.ExecContext(ctx, string(migration))
		require.NoError(t, err)
	}
	for _, status := range []string{"recovery", "actionable"} {
		vs, total, err := svc.AdminListURVouchers(ctx, service.GachaAdminFilter{UserID: u.ID, Status: status})
		require.NoError(t, err)
		require.Equal(t, int64(1), total)
		require.Equal(t, id, vs[0].ID)
		require.Equal(t, int64(912), *vs[0].RecoveryOrderID)
		require.NotNil(t, vs[0].RecoveryRequestedAt)
		require.Nil(t, vs[0].RecoveredAt)
	}
	v, err := svc.AdminUpdateURVoucher(ctx, id, service.GachaVoucherRecovered, "", u.ID)
	require.NoError(t, err)
	require.Equal(t, service.GachaVoucherDelivered, v.Status)
	require.Equal(t, delivered.DeliveredAt, v.DeliveredAt)
	require.NotNil(t, v.RecoveredAt)
	require.Equal(t, u.ID, *v.RecoveredBy)
	_, err = svc.AdminUpdateURVoucher(ctx, id, service.GachaVoucherRecovered, "", u.ID)
	require.Error(t, err)
	require.Empty(t, refund(true).RecoveryVoucherIDs)
	_, count, err := svc.AdminListURVouchers(ctx, service.GachaAdminFilter{UserID: u.ID, Status: "actionable"})
	require.NoError(t, err)
	require.Zero(t, count)
	require.Equal(t, 1, querySingleInt(t, ctx, client, "SELECT COUNT(*) FROM gacha_ur_vouchers WHERE user_id=$1 AND status <> 'revoked' AND issue_month=$2", u.ID, delivered.IssueMonth))
}

func TestGachaRefundRecomputesPity(t *testing.T) {
	ctx := t.Context()
	client := testEntClient(t)
	repo := NewGachaRepository(client)
	cfg := service.DefaultGachaConfig()
	cfg.Enabled = true
	cfg.SinglePool = []service.GachaPrize{{Rarity: service.GachaRarityN, Weight: 1_000_000, Amount: 0.2}}
	cfg.GuaranteedPool = []service.GachaPrize{{Rarity: service.GachaRaritySR, Weight: 1_000_000, Amount: 1.5}, {Rarity: service.GachaRaritySSR, Amount: 5}}
	svc := gachaWithSettings(t, cfg)
	u := mustCreateGachaUser(t, "pity", 0)
	_, err := client.ExecContext(ctx, `INSERT INTO gacha_draws(user_id,batch_id,pool,card_id,rarity,draw_day) SELECT $1,'seed','single',1,'N',CURRENT_DATE FROM generate_series(1,89)`, u.ID)
	require.NoError(t, err)
	_, err = client.ExecContext(ctx, `INSERT INTO gacha_user_state(user_id,pity_count,total_draws) VALUES ($1,89,89)`, u.ID)
	require.NoError(t, err)
	code := fmt.Sprintf("PITY-%d", u.ID)
	require.NoError(t, svc.OnBalanceRedeemed(ctx, u.ID, code, 100))
	draw := func(mode string) *service.GachaDrawCommitted {
		out, err := repo.Draw(ctx, gachaTestInput(u.ID, mode), func(snap service.GachaDrawSnapshot) (*service.GachaDrawPlan, error) {
			return service.PlanGachaDraw(cfg, mode, snap, nil)
		})
		require.NoError(t, err)
		return out
	}
	require.Equal(t, 99, draw(service.GachaPoolTen).PityCount)
	off := cfg
	off.Enabled = false
	_, err = svc.UpdateConfig(ctx, off)
	require.NoError(t, err)
	results, err := svc.ClawbackOnPaymentRefund(ctx, code, 914, u.ID)
	require.NoError(t, err)
	require.Equal(t, 10, results[0].DrawsRevoked)
	require.Equal(t, 89, querySingleInt(t, ctx, client, "SELECT pity_count FROM gacha_user_state WHERE user_id=$1", u.ID))
	grantForTest(t, repo, u.ID, fmt.Sprintf("new:%d", u.ID), 1, time.Now().Add(time.Hour))
	next := draw(service.GachaPoolSingle)
	require.False(t, next.Records[0].PityTriggered)
	require.Equal(t, 90, next.PityCount)
	// 再来一次混合来源十连，最后一张由独立来源触发保底，随后又有一次有效抽卡。
	grantForTest(t, repo, u.ID, service.GachaRedeemSourceRef("mixed"), 5, time.Now().Add(time.Hour))
	grantForTest(t, repo, u.ID, fmt.Sprintf("keep:%d", u.ID), 6, time.Now().Add(2*time.Hour))
	require.True(t, draw(service.GachaPoolTen).Records[9].PityTriggered)
	require.Equal(t, 1, draw(service.GachaPoolSingle).PityCount)
	results, err = svc.ClawbackOnPaymentRefund(ctx, "mixed", 915, u.ID)
	require.NoError(t, err)
	require.Equal(t, 5, results[0].DrawsRevoked)
	require.Equal(t, 1, querySingleInt(t, ctx, client, "SELECT pity_count FROM gacha_user_state WHERE user_id=$1", u.ID))
}

func TestGachaInvitePaidRefundUsesOriginalThreshold(t *testing.T) {
	ctx := t.Context()
	client := testEntClient(t)
	cfg := service.DefaultGachaConfig()
	cfg.Enabled = true
	svc := gachaWithSettings(t, cfg)
	inviter := mustCreateGachaUser(t, "threshold", 0)
	friend := mustCreateGachaUser(t, "friend", 0)
	_, err := client.ExecContext(ctx, `INSERT INTO user_affiliates(user_id,aff_code,inviter_id,total_paid_amount,created_at,updated_at) VALUES($1,$2,$3,20,NOW(),NOW())`, friend.ID, fmt.Sprintf("GT%d", friend.ID), inviter.ID)
	require.NoError(t, err)
	ok, err := NewGachaRepository(client).GrantInvitePaidTickets(ctx, inviter.ID, friend.ID, 3, cfg.InvitePaidThreshold, time.Now().Add(time.Hour))
	require.NoError(t, err)
	require.True(t, ok)
	cfg.InvitePaidThreshold = 20
	cfg.Enabled = false
	_, err = svc.UpdateConfig(ctx, cfg)
	require.NoError(t, err)
	tx := testEntTx(t)
	_, err = tx.Client().ExecContext(ctx, "UPDATE user_affiliates SET total_paid_amount=total_paid_amount-5 WHERE user_id=$1", friend.ID)
	require.NoError(t, err)
	res, err := svc.ClawbackOnPaymentRefund(dbent.NewTxContext(ctx, tx), "", 916, friend.ID)
	require.NoError(t, err)
	require.Empty(t, res)
	require.NoError(t, tx.Commit())
	require.Equal(t, 3, querySingleInt(t, ctx, client, "SELECT remaining FROM gacha_ticket_grants WHERE source_ref=$1", fmt.Sprintf("invite_paid:%d", friend.ID)))
}
