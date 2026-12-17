package service

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

type gachaMemSettingRepo struct {
	values map[string]string
}

func (r *gachaMemSettingRepo) Get(ctx context.Context, key string) (*Setting, error) {
	v, ok := r.values[key]
	if !ok {
		return nil, ErrSettingNotFound
	}
	return &Setting{Key: key, Value: v}, nil
}
func (r *gachaMemSettingRepo) GetValue(ctx context.Context, key string) (string, error) {
	if err := ctx.Err(); err != nil {
		return "", err
	}
	v, ok := r.values[key]
	if !ok {
		return "", ErrSettingNotFound
	}
	return v, nil
}
func (r *gachaMemSettingRepo) Set(ctx context.Context, key, value string) error {
	r.values[key] = value
	return nil
}
func (r *gachaMemSettingRepo) GetMultiple(ctx context.Context, keys []string) (map[string]string, error) {
	out := map[string]string{}
	for _, k := range keys {
		if v, ok := r.values[k]; ok {
			out[k] = v
		}
	}
	return out, nil
}
func (r *gachaMemSettingRepo) SetMultiple(ctx context.Context, settings map[string]string) error {
	for k, v := range settings {
		r.values[k] = v
	}
	return nil
}
func (r *gachaMemSettingRepo) GetAll(ctx context.Context) (map[string]string, error) {
	return r.values, nil
}
func (r *gachaMemSettingRepo) Delete(ctx context.Context, key string) error {
	delete(r.values, key)
	return nil
}

// gachaFakeRepo 只记录调用，满足 GachaRepository 接口。
type gachaFakeRepo struct {
	GachaRepository
	topUps        []GachaGrantInput
	topUpCap      int
	grants        []GachaGrantInput
	invites       [][2]int64
	inviteQty     []int
	inviteCap     []int
	invitePaid    [][2]int64
	paidQty       int
	paidThreshold float64
	clawbackCodes []string
	clawbackPaid  []int64
	candidates    []GachaLaunchCandidate
	status        *GachaUserStatusData
	userGrants    []GachaTicketGrant
	drawSnap      GachaDrawSnapshot
}

func (r *gachaFakeRepo) GrantTopUpTickets(ctx context.Context, in GachaGrantInput, monthStart time.Time, monthCap int) (int, error) {
	r.topUps = append(r.topUps, in)
	r.topUpCap = monthCap
	return in.Quantity, nil
}
func (r *gachaFakeRepo) GrantTickets(ctx context.Context, in GachaGrantInput) (bool, error) {
	if in.UserID == 404 {
		return false, nil
	}
	r.grants = append(r.grants, in)
	return true, nil
}
func (r *gachaFakeRepo) ResolveUserEmails(ctx context.Context, emails []string) (map[string]int64, error) {
	known := map[string]int64{"a@qq.com": 7, "b@qq.com": 5}
	out := map[string]int64{}
	for _, e := range emails {
		if id, ok := known[e]; ok {
			out[e] = id
		}
	}
	return out, nil
}
func (r *gachaFakeRepo) GrantInviteTicket(ctx context.Context, inviterID, inviteeID int64, quantity int, expiresAt, dayStart time.Time, dailyCap int) (bool, error) {
	r.invites = append(r.invites, [2]int64{inviterID, inviteeID})
	r.inviteQty = append(r.inviteQty, quantity)
	r.inviteCap = append(r.inviteCap, dailyCap)
	return true, nil
}
func (r *gachaFakeRepo) GrantInvitePaidTickets(ctx context.Context, inviterID, inviteeID int64, quantity int, threshold float64, expiresAt time.Time) (bool, error) {
	r.invitePaid = append(r.invitePaid, [2]int64{inviterID, inviteeID})
	r.paidQty = quantity
	r.paidThreshold = threshold
	return true, nil
}
func (r *gachaFakeRepo) ClawbackInvitePaid(ctx context.Context, inviteeID, orderID int64, reason string) (*GachaClawbackResult, error) {
	r.clawbackPaid = append(r.clawbackPaid, inviteeID)
	return nil, nil
}
func (r *gachaFakeRepo) ClawbackRedeemCode(ctx context.Context, code, reason string, orderID int64) (*GachaClawbackResult, error) {
	r.clawbackCodes = append(r.clawbackCodes, code)
	return &GachaClawbackResult{}, nil
}
func (r *gachaFakeRepo) ListLaunchCandidates(ctx context.Context, threshold float64) ([]GachaLaunchCandidate, error) {
	return r.candidates, nil
}
func (r *gachaFakeRepo) GetUserStatus(ctx context.Context, userID int64, now, dayStart time.Time) (*GachaUserStatusData, error) {
	return r.status, nil
}
func (r *gachaFakeRepo) ListUserGrants(ctx context.Context, userID int64, page, pageSize int) ([]GachaTicketGrant, int64, error) {
	return r.userGrants, int64(len(r.userGrants)), nil
}
func (r *gachaFakeRepo) Draw(ctx context.Context, in GachaDrawInput, planner func(GachaDrawSnapshot) (*GachaDrawPlan, error)) (*GachaDrawCommitted, error) {
	plan, err := planner(r.drawSnap)
	if err != nil {
		return nil, err
	}
	recs := make([]GachaDrawRecord, 0, len(plan.Outcomes))
	for _, o := range plan.Outcomes {
		recs = append(recs, GachaDrawRecord{Pool: plan.Mode, Slot: o.Slot, CardID: o.CardID, Rarity: o.Rarity, Reward: o.Reward})
	}
	return &GachaDrawCommitted{Records: recs, TotalReward: plan.TotalReward, PityCount: plan.NewPityCount}, nil
}

func newTestGachaService(t *testing.T, cfg *GachaConfig) (*GachaService, *gachaFakeRepo, *gachaMemSettingRepo) {
	t.Helper()
	settings := &gachaMemSettingRepo{values: map[string]string{}}
	if cfg != nil {
		raw, err := json.Marshal(cfg)
		require.NoError(t, err)
		settings.values[SettingKeyGachaConfig] = string(raw)
	}
	repo := &gachaFakeRepo{}
	svc := NewGachaService(repo, &SettingService{settingRepo: settings}, nil, nil)
	now := time.Date(2026, 12, 15, 4, 0, 0, 0, time.UTC)
	svc.now = func() time.Time { return now }
	return svc, repo, settings
}

func TestGachaHooksDoNothingWhileDisabled(t *testing.T) {
	svc, repo, _ := newTestGachaService(t, nil)
	require.NoError(t, svc.OnBalanceRedeemed(context.Background(), 1, "RC-10", 100))
	svc.OnAdminTopUp(context.Background(), 1, 11, 100, 9)
	svc.OnInviteeBound(context.Background(), 2, 1)
	svc.OnInviteePaid(context.Background(), 2, 1)
	require.Empty(t, repo.topUps)
	require.Empty(t, repo.invites)
	require.Empty(t, repo.invitePaid)

	_, err := svc.Draw(context.Background(), 1, GachaPoolFree)
	require.True(t, errors.Is(err, ErrGachaDisabled))
}

func TestGachaRechargeHookUsesTiersAndMonthCap(t *testing.T) {
	cfg := enabledGachaConfig()
	svc, repo, _ := newTestGachaService(t, &cfg)

	require.NoError(t, svc.OnBalanceRedeemed(context.Background(), 7, "RC-321", 100))
	require.NoError(t, svc.OnBalanceRedeemed(context.Background(), 7, "RC-322", 5)) // 不够档位，不发
	require.Len(t, repo.topUps, 1)
	in := repo.topUps[0]
	require.Equal(t, GachaSourceRecharge, in.Source)
	require.Equal(t, "redeem_code:RC-321", in.SourceRef)
	require.Equal(t, 15, in.Quantity)
	require.Equal(t, 60, repo.topUpCap)
	require.Equal(t, svc.now().Add(30*24*time.Hour), in.ExpiresAt)

	svc.OnAdminTopUp(context.Background(), 7, 99, 200, 3)
	require.Len(t, repo.topUps, 2)
	require.Equal(t, GachaSourceAdminTopUp, repo.topUps[1].Source)
	require.Equal(t, "admin_topup:99", repo.topUps[1].SourceRef)
	require.Equal(t, 30, repo.topUps[1].Quantity)
	require.NotNil(t, repo.topUps[1].OperatorID)
	require.Equal(t, int64(3), *repo.topUps[1].OperatorID)
}

func TestGachaInviteHookRespectsSwitch(t *testing.T) {
	cfg := enabledGachaConfig()
	svc, repo, _ := newTestGachaService(t, &cfg)
	svc.OnInviteeBound(context.Background(), 20, 10)
	svc.OnInviteeBound(context.Background(), 22, 10) // 同一天再邀一位，照样送
	svc.OnInviteeBound(context.Background(), 10, 10) // 自己邀请自己
	require.Equal(t, [][2]int64{{10, 20}, {10, 22}}, repo.invites)
	require.Equal(t, []int{1, 1}, repo.inviteQty)
	require.Equal(t, []int{0, 0}, repo.inviteCap, "默认不设每日上限")

	svc.OnInviteePaid(context.Background(), 20, 10)
	svc.OnInviteePaid(context.Background(), 10, 10)
	require.Equal(t, [][2]int64{{10, 20}}, repo.invitePaid)
	require.Equal(t, 3, repo.paidQty)
	require.InDelta(t, 10, repo.paidThreshold, 1e-9)

	cfg.InviteTicketEnabled = false
	svc2, repo2, _ := newTestGachaService(t, &cfg)
	svc2.OnInviteeBound(context.Background(), 21, 10)
	svc2.OnInviteePaid(context.Background(), 21, 10)
	require.Empty(t, repo2.invites)
	require.Empty(t, repo2.invitePaid)

	cfg = enabledGachaConfig()
	cfg.InvitePaidTickets = 0
	svc3, repo3, _ := newTestGachaService(t, &cfg)
	svc3.OnInviteeBound(context.Background(), 23, 10)
	svc3.OnInviteePaid(context.Background(), 23, 10)
	require.Len(t, repo3.invites, 1)
	require.Empty(t, repo3.invitePaid)
}

func TestGachaRefundHookRunsEvenWhenDisabled(t *testing.T) {
	svc, repo, _ := newTestGachaService(t, nil)
	_, err := svc.ClawbackOnPaymentRefund(context.Background(), "", 1, 0)
	require.NoError(t, err)
	_, err = svc.ClawbackOnPaymentRefund(context.Background(), "RC-123", 2, 55)
	require.NoError(t, err)
	require.Equal(t, []string{"RC-123"}, repo.clawbackCodes, "关掉活动后退款仍要回收已送出的券")
	require.Equal(t, []int64{55}, repo.clawbackPaid, "付款人是被邀请人时也要检查好友充值券")
}

func TestGachaInviteTicketFollowsTrialRiskControl(t *testing.T) {
	require.False(t, gachaInviteTicketAllowed(nil))
	require.True(t, gachaInviteTicketAllowed(&AffiliateTrialGrantOutcome{Granted: true}))
	require.True(t, gachaInviteTicketAllowed(&AffiliateTrialGrantOutcome{SkipReason: "daily_circuit_breaker"}))
	for _, reason := range []string{"email_not_whitelisted", "ip_rate_limited", "inviter_paused"} {
		require.False(t, gachaInviteTicketAllowed(&AffiliateTrialGrantOutcome{SkipReason: reason}), reason)
	}
}

func TestGachaStatusExposesInviteRules(t *testing.T) {
	cfg := enabledGachaConfig()
	svc, repo, settings := newTestGachaService(t, &cfg)
	settings.values[SettingKeyAffiliateEnabled] = "true"
	settings.values[SettingKeyRegistrationEnabled] = "true"
	repo.status = &GachaUserStatusData{InviteTickets: 7}
	st, err := svc.Status(context.Background(), 1)
	require.NoError(t, err)
	require.Equal(t, 7, st.InviteTickets)
	require.True(t, st.Rules.InviteEnabled)
	require.Equal(t, 1, st.Rules.InviteRegisterTickets)
	require.Equal(t, 3, st.Rules.InvitePaidTickets)
	require.InDelta(t, 10, st.Rules.InvitePaidThreshold, 1e-9)
	require.Len(t, st.Rules.TicketTiers, 4)
	require.Equal(t, 30, st.Rules.TicketValidityDays)
}

func TestGachaAdminGrantValidation(t *testing.T) {
	cfg := enabledGachaConfig()
	svc, repo, _ := newTestGachaService(t, &cfg)
	ctx := context.Background()

	_, err := svc.AdminGrantTickets(ctx, 1, []int64{5}, nil, 0, "补偿", "")
	require.Error(t, err)
	_, err = svc.AdminGrantTickets(ctx, 1, []int64{5}, nil, 3, "  ", "")
	require.Error(t, err)
	_, err = svc.AdminGrantTickets(ctx, 1, []int64{0, -1}, []string{"", "not-an-email"}, 3, "补偿", "")
	require.Error(t, err)

	res, err := svc.AdminGrantTickets(ctx, 1, []int64{5, 5, 6, 404}, nil, 3, "补偿", "")
	require.NoError(t, err)
	require.Equal(t, []int64{5, 6}, res.Granted)
	require.Equal(t, []int64{404}, res.Skipped)
	require.Len(t, repo.grants, 2)
	require.Equal(t, GachaSourceAdminManual, repo.grants[0].Source)
	require.NotEqual(t, repo.grants[0].SourceRef, repo.grants[1].SourceRef)
}

func TestGachaAdminGrantRetryReusesRequestID(t *testing.T) {
	cfg := enabledGachaConfig()
	svc, repo, _ := newTestGachaService(t, &cfg)
	ctx := context.Background()
	_, err := svc.AdminGrantTickets(ctx, 1, []int64{5}, nil, 3, "补偿", "r1234abcd")
	require.NoError(t, err)
	_, err = svc.AdminGrantTickets(ctx, 1, []int64{5}, nil, 3, "补偿", "r1234abcd")
	require.NoError(t, err)
	require.Len(t, repo.grants, 2)
	require.Equal(t, repo.grants[0].SourceRef, repo.grants[1].SourceRef, "重试用同一个幂等键，数据库唯一索引会挡掉第二次")

	_, err = svc.AdminGrantTickets(ctx, 1, []int64{5}, nil, 3, "补偿", "bad id!")
	require.NoError(t, err)
	require.NotEqual(t, repo.grants[0].SourceRef, repo.grants[2].SourceRef, "不合规的请求 ID 当没传")
}

func TestGachaAdminGrantByEmail(t *testing.T) {
	cfg := enabledGachaConfig()
	svc, repo, _ := newTestGachaService(t, &cfg)

	// 邮箱不区分大小写、去重；和 ID 指向同一个人时只发一次
	res, err := svc.AdminGrantTickets(context.Background(), 1, []int64{5}, []string{" A@qq.com ", "a@qq.com", "b@qq.com", "nobody@qq.com"}, 2, "活动补偿", "")
	require.NoError(t, err)
	require.Equal(t, []int64{5, 7}, res.Granted)
	require.Empty(t, res.Skipped)
	require.Equal(t, []string{"nobody@qq.com"}, res.UnknownEmails)
	require.Len(t, repo.grants, 2)

	ids := make([]int64, 0, 501)
	for i := int64(1); i <= 501; i++ {
		ids = append(ids, i)
	}
	_, err = svc.AdminGrantTickets(context.Background(), 1, ids, nil, 1, "太多", "")
	require.Error(t, err)
}

func TestGachaAdminGrantLaunchOnlyEligible(t *testing.T) {
	cfg := enabledGachaConfig()
	svc, repo, _ := newTestGachaService(t, &cfg)
	repo.candidates = []GachaLaunchCandidate{{UserID: 1, NetInflow: 1500}, {UserID: 2, NetInflow: 1000}}

	res, err := svc.AdminGrantLaunch(context.Background(), 9, []int64{1, 3, 2})
	require.NoError(t, err)
	require.Equal(t, []int64{1, 2}, res.Granted)
	require.Equal(t, []int64{3}, res.Skipped)
	require.Len(t, repo.grants, 2)
	require.Equal(t, "launch:1", repo.grants[0].SourceRef)
	require.Equal(t, 10, repo.grants[0].Quantity)
}

func TestGachaUpdateConfigValidatesAndRefreshesCache(t *testing.T) {
	svc, _, settings := newTestGachaService(t, nil)
	ctx := context.Background()
	require.False(t, svc.Config(ctx).Enabled)

	bad := enabledGachaConfig()
	bad.FreePool = []GachaPrize{{Rarity: GachaRarityUR, Weight: 1_000_000}}
	_, err := svc.UpdateConfig(ctx, bad)
	require.Error(t, err)
	require.Empty(t, settings.values[SettingKeyGachaConfig])

	good := enabledGachaConfig()
	good.FreeDailyBudget = 6
	_, err = svc.UpdateConfig(ctx, good)
	require.NoError(t, err)
	require.True(t, svc.Config(ctx).Enabled)
	require.Equal(t, 6.0, svc.Config(ctx).FreeDailyBudget)
	require.Contains(t, settings.values[SettingKeyGachaConfig], `"free_daily_budget":6`)
}

func TestGachaStatusAndTicketsView(t *testing.T) {
	cfg := enabledGachaConfig()
	svc, repo, _ := newTestGachaService(t, &cfg)
	repo.status = &GachaUserStatusData{Recharge30d: 12.345, FreeBudgetUsed: 10, TicketsAvailable: 4, PityCount: 37}
	st, err := svc.Status(context.Background(), 1)
	require.NoError(t, err)
	require.True(t, st.Enabled)
	require.True(t, st.FreeEligible)
	require.True(t, st.FreeBudgetExhausted)
	require.False(t, st.FreeDrawnToday)
	require.Equal(t, 12.35, st.Recharge30d)
	require.Equal(t, 37, st.PityCount)
	require.Equal(t, 100, st.PityThreshold)
	require.Equal(t, 51, st.TotalCards)
	require.Len(t, st.Pools.Free, 3)
	require.InDelta(t, 97.9, st.Pools.Free[0].Probability, 1e-9)
	require.Equal(t, time.Date(2026, 12, 15, 16, 0, 0, 0, time.UTC), st.NextResetAt.UTC())

	op := int64(9)
	repo.userGrants = []GachaTicketGrant{{ID: 1, SourceRef: "redeem:5", OperatorID: &op}}
	items, _, err := svc.Tickets(context.Background(), 1, 1, 20)
	require.NoError(t, err)
	require.Empty(t, items[0].SourceRef)
	require.Nil(t, items[0].OperatorID)
}

func TestGachaServiceDrawPassesConfigToPlanner(t *testing.T) {
	cfg := enabledGachaConfig()
	svc, repo, _ := newTestGachaService(t, &cfg)
	svc.rnd = &seqRandom{vals: []int{0}}
	repo.drawSnap = GachaDrawSnapshot{TicketsAvailable: 10}

	res, err := svc.Draw(context.Background(), 1, GachaPoolTen)
	require.NoError(t, err)
	require.Len(t, res.Cards, 10)
	require.Equal(t, GachaRaritySR, res.Cards[9].Rarity)
	require.Equal(t, 100, res.PityThreshold)

	_, err = svc.Draw(context.Background(), 1, "eleven")
	require.True(t, errors.Is(err, ErrGachaInvalidMode))
	_, err = svc.Draw(context.Background(), 0, GachaPoolSingle)
	require.Error(t, err)
}

func TestGachaConfigReadFailureDoesNotPoisonOrSkipTopUp(t *testing.T) {
	cfg := enabledGachaConfig()
	svc, repo, settings := newTestGachaService(t, &cfg)
	ctx := context.Background()
	canceled, cancel := context.WithCancel(ctx)
	cancel()
	require.False(t, svc.Config(canceled).Enabled)
	require.Nil(t, svc.cfgCached)
	require.True(t, svc.Config(ctx).Enabled)
	require.ErrorIs(t, svc.OnBalanceRedeemed(canceled, 7, "retry", 100), context.Canceled)
	for _, bad := range []string{"", "null", "{", "{}", `{"enabled":null}`} {
		settings.values[SettingKeyGachaConfig] = bad
		require.Error(t, svc.OnBalanceRedeemed(ctx, 7, "retry", 100))
	}
	require.Empty(t, repo.topUps)
	delete(settings.values, SettingKeyGachaConfig)
	require.NoError(t, svc.OnBalanceRedeemed(ctx, 7, "missing", 100))
	require.Empty(t, repo.topUps)
}

type gachaRoundTrip func(*http.Request) (*http.Response, error)

func (f gachaRoundTrip) RoundTrip(req *http.Request) (*http.Response, error) { return f(req) }

func TestGachaFeishuLogsOmitWebhook(t *testing.T) {
	const url = "https://example.invalid/open-apis/bot/v2/hook/fake-secret?sign=query-secret"
	for _, kind := range []string{"draw", "recovery"} {
		var logs strings.Builder
		logf := func(_ string, format string, args ...any) { fmt.Fprintf(&logs, format, args...) }
		client := &http.Client{Transport: gachaRoundTrip(func(req *http.Request) (*http.Response, error) {
			body, err := io.ReadAll(req.Body)
			require.NoError(t, err)
			require.NotContains(t, string(body), "secret")
			if kind == "recovery" {
				require.Contains(t, string(body), "待人工回收")
			}
			return nil, errors.New("failed " + url)
		})}
		sendGachaFeishu(client, logf, url, kind, 7, []int64{42})
		require.Contains(t, logs.String(), "error=transport")
		client.Transport = gachaRoundTrip(func(*http.Request) (*http.Response, error) {
			return &http.Response{StatusCode: 502, Body: http.NoBody}, nil
		})
		sendGachaFeishu(client, logf, url, kind, 7, []int64{42})
		require.Contains(t, logs.String(), "status=502")
		require.Contains(t, logs.String(), "type="+kind)
		require.NotContains(t, logs.String(), "/open-apis/bot/v2/hook/")
		require.NotContains(t, logs.String(), "secret")
	}
}

func TestGachaPromotionGates(t *testing.T) {
	cfg := enabledGachaConfig()
	cfg.InviteDailyCap = 4
	cfg.InvitePaidThreshold = 12.75
	svc, repo, settings := newTestGachaService(t, &cfg)
	repo.status = &GachaUserStatusData{InviteRegisterToday: 3, TicketsAvailable: 6}
	for _, flags := range [][2]string{{"", "true"}, {"true", "false"}, {"false", "true"}, {"true", "true"}} {
		settings.values[SettingKeyAffiliateEnabled] = flags[0]
		settings.values[SettingKeyRegistrationEnabled] = flags[1]
		st, err := svc.Status(t.Context(), 1)
		require.NoError(t, err)
		require.Equal(t, flags[0] == "true" && flags[1] == "true", st.Rules.InviteEnabled)
		require.Equal(t, 4, st.Rules.InviteDailyCap)
		require.Equal(t, 3, st.InviteRegisterToday)
		require.Equal(t, 12.75, st.Rules.InvitePaidThreshold)
		require.Equal(t, 6, st.TicketsAvailable)
	}
	cfg.InviteRegisterTickets, cfg.InvitePaidTickets = 0, 0
	require.False(t, publicGachaRules(cfg).InviteEnabled)
	cfg.InvitePaidTickets = 2
	require.True(t, publicGachaRules(cfg).InviteEnabled)
	cfg.InviteTicketEnabled = false
	require.False(t, publicGachaRules(cfg).InviteEnabled)
	cfg.Enabled = false
	svc, _, _ = newTestGachaService(t, &cfg)
	wins, err := svc.RecentWins(t.Context())
	require.NoError(t, err)
	require.Empty(t, wins)
}

func TestGachaWinWireFields(t *testing.T) {
	raw, err := json.Marshal(GachaWin{CardID: 51, Rarity: "UR", Reward: 12.5, URConverted: true})
	require.NoError(t, err)
	require.JSONEq(t, `{"card_id":51,"rarity":"UR","reward":12.5,"ur_converted":true}`, string(raw))
}

func TestGachaShareStatusBypassesWarmNodeConfig(t *testing.T) {
	cfg := enabledGachaConfig()
	svc, repo, settings := newTestGachaService(t, &cfg)
	repo.status = &GachaUserStatusData{TicketsAvailable: 10}
	settings.values[SettingKeyAffiliateEnabled] = "true"
	settings.values[SettingKeyRegistrationEnabled] = "true"
	require.True(t, svc.Config(t.Context()).Enabled)
	status, err := svc.ShareStatus(t.Context(), 1, "", nil)
	require.NoError(t, err)
	require.True(t, status.Rules.InviteEnabled)
	require.False(t, status.ShareValid)
	settings.values[SettingKeyRegistrationEnabled] = "false"
	status, err = svc.ShareStatus(t.Context(), 1, "", nil)
	require.NoError(t, err)
	require.False(t, status.Rules.InviteEnabled)
	settings.values[SettingKeyRegistrationEnabled] = "true"
	cfg.Enabled = false
	raw, err := json.Marshal(cfg)
	require.NoError(t, err)
	settings.values[SettingKeyGachaConfig] = string(raw)
	require.True(t, svc.Config(t.Context()).Enabled)
	status, err = svc.ShareStatus(t.Context(), 1, "", nil)
	require.NoError(t, err)
	require.False(t, status.Enabled)
	require.False(t, status.Rules.InviteEnabled)
	settings.values[SettingKeyGachaConfig] = "bad"
	_, err = svc.ShareStatus(t.Context(), 1, "", nil)
	require.Error(t, err)
}
