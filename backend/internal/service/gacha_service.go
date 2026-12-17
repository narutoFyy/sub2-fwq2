package service

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"strings"
	"sync"
	"time"

	dbent "github.com/Wei-Shaw/sub2api/ent"
	infraerrors "github.com/Wei-Shaw/sub2api/internal/pkg/errors"
	"github.com/Wei-Shaw/sub2api/internal/pkg/logger"
)

// ---------- 仓储层数据结构 ----------

// GachaWin is intentionally anonymous. Never serialize a draw record in the feed.
type GachaWin struct {
	CardID      int     `json:"card_id"`
	Rarity      string  `json:"rarity"`
	Reward      float64 `json:"reward"`
	URConverted bool    `json:"ur_converted"`
}

type GachaDrawRecord struct {
	ID            int64     `json:"id"`
	UserID        int64     `json:"user_id"`
	UserEmail     string    `json:"user_email,omitempty"`
	BatchID       string    `json:"batch_id"`
	Pool          string    `json:"pool"`
	Slot          int       `json:"slot"`
	GrantID       *int64    `json:"grant_id,omitempty"`
	CardID        int       `json:"card_id"`
	Rarity        string    `json:"rarity"`
	Reward        float64   `json:"reward"`
	PityTriggered bool      `json:"pity_triggered"`
	URConverted   bool      `json:"ur_converted"`
	URVoucherID   *int64    `json:"ur_voucher_id,omitempty"`
	Status        string    `json:"status"`
	DrawDay       string    `json:"draw_day"`
	CreatedAt     time.Time `json:"created_at"`
}

type GachaTicketGrant struct {
	ID           int64      `json:"id"`
	UserID       int64      `json:"user_id"`
	UserEmail    string     `json:"user_email,omitempty"`
	Source       string     `json:"source"`
	SourceRef    string     `json:"-"`
	Quantity     int        `json:"quantity"`
	Remaining    int        `json:"remaining"`
	BaseAmount   float64    `json:"base_amount"`
	Status       string     `json:"status"`
	Reason       string     `json:"reason"`
	OperatorID   *int64     `json:"operator_id,omitempty"`
	ExpiresAt    time.Time  `json:"expires_at"`
	RevokedAt    *time.Time `json:"revoked_at,omitempty"`
	RevokeReason string     `json:"revoke_reason,omitempty"`
	CreatedAt    time.Time  `json:"created_at"`
}

// GachaInviteRecord 用户自己看的一条邀请明细：好友注册和充值分别拿了多少券。
type GachaInviteRecord struct {
	InviteeID       int64     `json:"-"`
	InviteeEmail    string    `json:"invitee_email"`
	RegisteredAt    time.Time `json:"registered_at"`
	RegisterTickets int       `json:"register_tickets"`
	// RegisterStatus granted 已送 / revoked 已收回 / none 没送（风控拦下或活动前注册）
	RegisterStatus string `json:"register_status"`
	PaidTickets    int    `json:"paid_tickets"`
	// PaidStatus granted 已送 / revoked 已收回 / pending 还没充满门槛 / none 充满了但没送（活动前或活动关闭）
	PaidStatus string `json:"paid_status"`
}

// GachaInviteSummary 邀请战绩汇总。
type GachaInviteSummary struct {
	Invited     int `json:"invited"`
	PaidReached int `json:"paid_reached"`
	Tickets     int `json:"tickets"`
}

type GachaURVoucher struct {
	RecoveryOrderID     *int64     `json:"recovery_order_id,omitempty"`
	RecoveryRequestedAt *time.Time `json:"recovery_requested_at,omitempty"`
	RecoveredAt         *time.Time `json:"recovered_at,omitempty"`
	RecoveredBy         *int64     `json:"recovered_by,omitempty"`
	ID                  int64      `json:"id"`
	UserID              int64      `json:"user_id"`
	UserEmail           string     `json:"user_email,omitempty"`
	DrawID              int64      `json:"draw_id"`
	Status              string     `json:"status"`
	IssueMonth          string     `json:"issue_month"`
	Note                string     `json:"note"`
	DeliveredAt         *time.Time `json:"delivered_at,omitempty"`
	DeliveredBy         *int64     `json:"delivered_by,omitempty"`
	CreatedAt           time.Time  `json:"created_at"`
}

type GachaCollectionItem struct {
	CardID       int       `json:"card_id"`
	Rarity       string    `json:"rarity"`
	Count        int       `json:"count"`
	FirstDrawnAt time.Time `json:"first_drawn_at"`
}

type GachaUserStatusData struct {
	PityCount        int
	TotalDraws       int
	IntroDismissed   bool
	TicketsAvailable int
	NextExpiryAt     *time.Time
	NextExpiryCount  int
	TodayFree        *GachaDrawRecord
	Recharge30d      float64
	FreeBudgetUsed   float64
	CollectedCards   int
	// InviteTickets 靠邀请好友（注册 + 充值）累计拿到、未作废的券数。
	InviteTickets        int
	InviteRegisterToday  int
	InviteRegisterPaused bool
}

type GachaDrawInput struct {
	UserID     int64
	Mode       string
	BatchID    string
	Now        time.Time
	DayStart   time.Time
	MonthStart time.Time
	Day        string
	Month      string
}

type GachaDrawCommitted struct {
	Records          []GachaDrawRecord
	TicketsAvailable int
	PityCount        int
	TotalReward      float64
	VoucherIDs       []int64
}

type GachaGrantInput struct {
	UserID     int64
	Source     string
	SourceRef  string
	Quantity   int
	BaseAmount float64
	Reason     string
	OperatorID *int64
	ExpiresAt  time.Time
}

type GachaClawbackResult struct {
	RecoveryVoucherIDs []int64 `json:"recovery_voucher_ids,omitempty"`
	GrantIDs           []int64 `json:"grant_ids"`
	UserID             int64   `json:"user_id"`
	TicketsRevoked     int     `json:"tickets_revoked"`
	DrawsRevoked       int     `json:"draws_revoked"`
	RewardRevoked      float64 `json:"reward_revoked"`
	BalanceDeducted    float64 `json:"balance_deducted"`
	VouchersRevoked    int     `json:"vouchers_revoked"`
}

type GachaLaunchCandidate struct {
	UserID       int64   `json:"user_id"`
	Email        string  `json:"email"`
	NetInflow    float64 `json:"net_inflow"`
	AdminInflow  float64 `json:"admin_inflow"`
	AlreadyGiven bool    `json:"already_given"`
}

type GachaAdminFilter struct {
	UserID   int64
	Source   string
	Pool     string
	Rarity   string
	Status   string
	Page     int
	PageSize int
}

type GachaOverview struct {
	Day                 string             `json:"day"`
	Month               string             `json:"month"`
	TodayFreeDraws      int                `json:"today_free_draws"`
	TodayFreeReward     float64            `json:"today_free_reward"`
	FreeDailyBudget     float64            `json:"free_daily_budget"`
	TodayTicketDraws    int                `json:"today_ticket_draws"`
	TodayTicketReward   float64            `json:"today_ticket_reward"`
	MonthTicketsGranted map[string]int     `json:"month_tickets_granted"`
	MonthTicketsUsed    int                `json:"month_tickets_used"`
	MonthRewardByPool   map[string]float64 `json:"month_reward_by_pool"`
	MonthRewardRevoked  float64            `json:"month_reward_revoked"`
	MonthURIssued       int                `json:"month_ur_issued"`
	URMonthlyStock      int                `json:"ur_monthly_stock"`
	PendingURVouchers   int                `json:"pending_ur_vouchers"`
	OutstandingTickets  int                `json:"outstanding_tickets"`
}

type GachaRepository interface {
	GetGachaActivity(ctx context.Context, userID int64, now, dayStart time.Time, previewCode string) (*GachaActivity, error)
	ShareableDraws(ctx context.Context, userID int64, batch string, ids []int64) (bool, error)
	RecentWins(ctx context.Context) ([]GachaWin, error)
	Draw(ctx context.Context, in GachaDrawInput, planner func(GachaDrawSnapshot) (*GachaDrawPlan, error)) (*GachaDrawCommitted, error)
	GetUserStatus(ctx context.Context, userID int64, now, dayStart time.Time) (*GachaUserStatusData, error)
	ListUserDraws(ctx context.Context, userID int64, page, pageSize int) ([]GachaDrawRecord, int64, error)
	ListUserCollection(ctx context.Context, userID int64) ([]GachaCollectionItem, error)
	ListUserGrants(ctx context.Context, userID int64, page, pageSize int) ([]GachaTicketGrant, int64, error)
	// ListUserInvites 列出该用户邀请的好友和每人带来的券，threshold 是好友充值送券的门槛。
	ListUserInvites(ctx context.Context, inviterID int64, threshold float64, page, pageSize int) ([]GachaInviteRecord, int64, *GachaInviteSummary, error)
	DismissIntro(ctx context.Context, userID int64) error

	// GrantTopUpTickets 按每月上限截断后发券（来源 recharge / admin_topup），source_ref 幂等。返回实际发放张数。
	GrantTopUpTickets(ctx context.Context, in GachaGrantInput, monthStart time.Time, monthCap int) (int, error)
	// GrantInviteTicket 好友注册送券：被邀请人确实绑定在该邀请人名下、没有同 IP 预警时发 quantity 张。
	// dailyCap 为 0 表示不设每日上限；大于 0 时按邀请人当天已拿的注册券张数截断。source_ref 幂等。
	GrantInviteTicket(ctx context.Context, inviterID, inviteeID int64, quantity int, expiresAt, dayStart time.Time, dailyCap int) (bool, error)
	// GrantInvitePaidTickets 好友累计实付达到 threshold 时给邀请人发 quantity 张，每个好友只发一次。
	GrantInvitePaidTickets(ctx context.Context, inviterID, inviteeID int64, quantity int, threshold float64, expiresAt time.Time) (bool, error)
	// ClawbackInvitePaid 好友退款后累计实付跌破原发券门槛 时，作废邀请人因此拿到的券并收回用它们抽到的奖励。
	ClawbackInvitePaid(ctx context.Context, inviteeID, orderID int64, reason string) (*GachaClawbackResult, error)
	// GrantTickets 直接发券（千元老客户、后台手动），source_ref 幂等。
	GrantTickets(ctx context.Context, in GachaGrantInput) (bool, error)
	// ResolveUserEmails 按邮箱（不区分大小写）找未删除的用户，返回 小写邮箱 -> 用户 ID。
	ResolveUserEmails(ctx context.Context, emails []string) (map[string]int64, error)
	RevokeGrant(ctx context.Context, grantID int64, reason string) (*GachaTicketGrant, error)
	// ClawbackRedeemCode 退款时作废这笔充值送的券，并收回用这些券抽到的奖励。
	ClawbackRedeemCode(ctx context.Context, rechargeCode, reason string, orderID int64) (*GachaClawbackResult, error)

	ListDraws(ctx context.Context, f GachaAdminFilter) ([]GachaDrawRecord, int64, error)
	ListGrants(ctx context.Context, f GachaAdminFilter) ([]GachaTicketGrant, int64, error)
	ListURVouchers(ctx context.Context, f GachaAdminFilter) ([]GachaURVoucher, int64, error)
	UpdateURVoucher(ctx context.Context, id int64, status, note string, operatorID int64) (*GachaURVoucher, error)
	ListLaunchCandidates(ctx context.Context, threshold float64) ([]GachaLaunchCandidate, error)
	Overview(ctx context.Context, now, dayStart, monthStart time.Time) (*GachaOverview, error)
}

// ---------- 对外返回 ----------

type GachaPublicPrize struct {
	Rarity      string  `json:"rarity"`
	Probability float64 `json:"probability"` // 百分比
	Amount      float64 `json:"amount"`
}

type GachaPublicPools struct {
	Free       []GachaPublicPrize `json:"free"`
	Single     []GachaPublicPrize `json:"single"`
	Guaranteed []GachaPublicPrize `json:"guaranteed"`
}

type GachaStatus struct {
	ShareValid           bool             `json:"share_valid,omitempty"`
	Enabled              bool             `json:"enabled"`
	FreeEligible         bool             `json:"free_eligible"`
	FreeMinRecharge30d   float64          `json:"free_min_recharge_30d"`
	Recharge30d          float64          `json:"recharge_30d"`
	FreeDrawnToday       bool             `json:"free_drawn_today"`
	FreeBudgetExhausted  bool             `json:"free_budget_exhausted"`
	TodayFree            *GachaDrawRecord `json:"today_free,omitempty"`
	TicketsAvailable     int              `json:"tickets_available"`
	NextExpiryAt         *time.Time       `json:"next_expiry_at,omitempty"`
	NextExpiryCount      int              `json:"next_expiry_count"`
	PityCount            int              `json:"pity_count"`
	PityThreshold        int              `json:"pity_threshold"`
	URFallbackAmount     float64          `json:"ur_fallback_amount"`
	TotalDraws           int              `json:"total_draws"`
	CollectedCards       int              `json:"collected_cards"`
	TotalCards           int              `json:"total_cards"`
	IntroDismissed       bool             `json:"intro_dismissed"`
	NextResetAt          time.Time        `json:"next_reset_at"`
	Pools                GachaPublicPools `json:"pools"`
	Rules                GachaPublicRules `json:"rules"`
	InviteTickets        int              `json:"invite_tickets"`
	InviteRegisterToday  int              `json:"invite_register_today"`
	InviteRegisterPaused bool             `json:"invite_register_paused"`
}

// GachaPublicRules 是抽卡页「规则」里要展示的发券口径，跟着后台配置走。
type GachaPublicRules struct {
	TicketTiers            []GachaTicketTier `json:"ticket_tiers"`
	TicketsPerTopUpCap     int               `json:"tickets_per_topup_cap"`
	TicketsPerUserMonthCap int               `json:"tickets_per_user_month_cap"`
	TicketValidityDays     int               `json:"ticket_validity_days"`
	InviteDailyCap         int               `json:"invite_daily_cap"`
	InviteEnabled          bool              `json:"invite_enabled"`
	InviteRegisterTickets  int               `json:"invite_register_tickets"`
	InvitePaidThreshold    float64           `json:"invite_paid_threshold"`
	InvitePaidTickets      int               `json:"invite_paid_tickets"`
	LaunchThreshold        float64           `json:"launch_threshold"`
	LaunchTickets          int               `json:"launch_tickets"`
}

type GachaDrawResult struct {
	Mode             string            `json:"mode"`
	Cards            []GachaDrawRecord `json:"cards"`
	TotalReward      float64           `json:"total_reward"`
	TicketsAvailable int               `json:"tickets_available"`
	PityCount        int               `json:"pity_count"`
	PityThreshold    int               `json:"pity_threshold"`
}

// GachaAdminGrantResult 后台手动发券的结果：Skipped 是用户不存在或已删除的 ID，UnknownEmails 是找不到的邮箱。
type GachaAdminGrantResult struct {
	Granted       []int64  `json:"granted"`
	Skipped       []int64  `json:"skipped"`
	UnknownEmails []string `json:"unknown_emails"`
}

type GachaLaunchGrantResult struct {
	Granted []int64 `json:"granted"`
	Skipped []int64 `json:"skipped"`
}

// ---------- 服务 ----------

const (
	gachaTotalCards     = 51
	gachaConfigCacheTTL = 15 * time.Second
)

type GachaService struct {
	repo                 GachaRepository
	settingService       *SettingService
	billingCacheService  *BillingCacheService
	authCacheInvalidator APIKeyAuthCacheInvalidator
	rnd                  gachaRandom
	now                  func() time.Time

	cfgMu       sync.Mutex
	cfgCached   *GachaConfig
	cfgLoadedAt time.Time
}

func NewGachaService(repo GachaRepository, settingService *SettingService, billingCacheService *BillingCacheService, authCacheInvalidator APIKeyAuthCacheInvalidator) *GachaService {
	return &GachaService{
		repo:                 repo,
		settingService:       settingService,
		billingCacheService:  billingCacheService,
		authCacheInvalidator: authCacheInvalidator,
		rnd:                  cryptoGachaRandom{},
		now:                  time.Now,
	}
}

func (s *GachaService) settingRepo() SettingRepository {
	if s == nil || s.settingService == nil {
		return nil
	}
	return s.settingService.settingRepo
}

// readConfig 不读写进程缓存。余额事务必须用当前连接读到真实配置，读取失败时一起回滚。
func (s *GachaService) readConfig(ctx context.Context) (GachaConfig, error) {
	repo := s.settingRepo()
	if repo == nil {
		return GachaConfig{}, errors.New("gacha settings repository unavailable")
	}
	raw, err := repo.GetValue(ctx, SettingKeyGachaConfig)
	if errors.Is(err, ErrSettingNotFound) {
		return DefaultGachaConfig(), nil
	}
	if err != nil {
		return GachaConfig{}, fmt.Errorf("read gacha config: %w", err)
	}
	return parseStoredGachaConfig(raw)
}

func parseStoredGachaConfig(raw string) (GachaConfig, error) {
	var state struct {
		Enabled *bool `json:"enabled"`
	}
	if err := json.Unmarshal([]byte(raw), &state); err != nil || state.Enabled == nil {
		return GachaConfig{}, errors.New("invalid or missing gacha enabled setting")
	}
	return ParseGachaConfig(raw)
}

// Config 在展示和抽卡路径短暂缓存成功读取的规则。读取失败仅本次按关闭处理。
func (s *GachaService) Config(ctx context.Context) GachaConfig {
	// 外层事务可能有未提交的配置，不能从中填充共享缓存。
	if dbent.TxFromContext(ctx) != nil {
		cfg, err := s.readConfig(ctx)
		if err != nil {
			return DefaultGachaConfig()
		}
		return cfg
	}
	s.cfgMu.Lock()
	if s.cfgCached != nil && s.now().Sub(s.cfgLoadedAt) < gachaConfigCacheTTL {
		cfg := *s.cfgCached
		s.cfgMu.Unlock()
		return cfg
	}
	s.cfgMu.Unlock()

	cfg, err := s.readConfig(ctx)
	if err != nil {
		return DefaultGachaConfig()
	}
	s.cfgMu.Lock()
	s.cfgCached = &cfg
	s.cfgLoadedAt = s.now()
	s.cfgMu.Unlock()
	return cfg
}

func (s *GachaService) UpdateConfig(ctx context.Context, cfg GachaConfig) (GachaConfig, error) {
	if err := cfg.Validate(); err != nil {
		return GachaConfig{}, infraerrors.BadRequest("GACHA_CONFIG_INVALID", err.Error())
	}
	repo := s.settingRepo()
	if repo == nil {
		return GachaConfig{}, infraerrors.ServiceUnavailable("SERVICE_UNAVAILABLE", "setting repository unavailable")
	}
	raw, err := json.Marshal(cfg)
	if err != nil {
		return GachaConfig{}, err
	}
	if err := repo.Set(ctx, SettingKeyGachaConfig, string(raw)); err != nil {
		return GachaConfig{}, fmt.Errorf("save gacha config: %w", err)
	}
	s.cfgMu.Lock()
	s.cfgCached = &cfg
	s.cfgLoadedAt = s.now()
	s.cfgMu.Unlock()
	return cfg, nil
}

func publicGachaPool(pool []GachaPrize) []GachaPublicPrize {
	out := make([]GachaPublicPrize, 0, len(pool))
	for _, p := range pool {
		out = append(out, GachaPublicPrize{
			Rarity:      p.Rarity,
			Probability: roundTo(float64(p.Weight)*100/float64(gachaWeightTotal), 4),
			Amount:      p.Amount,
		})
	}
	return out
}

func (s *GachaService) Status(ctx context.Context, userID int64) (*GachaStatus, error) {
	return s.status(ctx, userID, s.Config(ctx))
}

// GachaActivity is the small live subset of a page. Never include an affiliate
// code, invitees, a user's profile, or a full draw record in this response.
type GachaActivity struct {
	Enabled              bool             `json:"enabled"`
	TicketsAvailable     int              `json:"tickets_available"`
	InviteRegisterToday  int              `json:"invite_register_today"`
	InviteRegisterPaused bool             `json:"invite_register_paused"`
	Rules                GachaPublicRules `json:"rules"`
	ShareValid           bool             `json:"share_valid,omitempty"`
	InviteMatches        bool             `json:"invite_matches,omitempty"`
}

// Activity needs only one settings read and one indexed user query. An open
// preview additionally rechecks its exact batch, including voucher revocations.
func (s *GachaService) Activity(ctx context.Context, userID int64, batch string, ids []int64, previewCode string) (*GachaActivity, error) {
	ctx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	repo := s.settingRepo()
	if repo == nil {
		return nil, errors.New("gacha settings repository unavailable")
	}
	flags, err := repo.GetMultiple(ctx, []string{SettingKeyGachaConfig, SettingKeyAffiliateEnabled, SettingKeyRegistrationEnabled})
	if err != nil {
		return nil, err
	}
	cfg := DefaultGachaConfig()
	if raw, ok := flags[SettingKeyGachaConfig]; ok {
		cfg, err = parseStoredGachaConfig(raw)
		if err != nil {
			return nil, err
		}
	}
	now := s.now()
	data, err := s.repo.GetGachaActivity(ctx, userID, now, gachaDayStart(now), previewCode)
	if err != nil {
		return nil, err
	}
	data.Enabled = cfg.Enabled
	data.Rules = publicGachaRules(cfg)
	data.Rules.InviteEnabled = data.Rules.InviteEnabled && promotionEnabled(flags)
	if len(ids) != 0 {
		data.ShareValid, err = s.repo.ShareableDraws(ctx, userID, batch, ids)
		if err != nil {
			return nil, err
		}
	}
	data.InviteMatches = data.InviteMatches && data.ShareValid && data.Rules.InviteEnabled
	return data, nil
}

func promotionEnabled(flags map[string]string) bool {
	return flags[SettingKeyAffiliateEnabled] == "true" && flags[SettingKeyRegistrationEnabled] == "true"
}

// ShareStatus bypasses the per-node configuration cache for explicit share/copy actions.
// A missing batch requests just the current promotion rules, never poster approval.
func (s *GachaService) ShareStatus(ctx context.Context, userID int64, batch string, ids []int64) (*GachaStatus, error) {
	ctx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	cfg, err := s.readConfig(ctx)
	if err != nil {
		return nil, err
	}
	status, err := s.status(ctx, userID, cfg)
	if err != nil {
		return nil, err
	}
	if len(ids) != 0 {
		status.ShareValid, err = s.repo.ShareableDraws(ctx, userID, batch, ids)
		if err != nil {
			return nil, err
		}
	}
	return status, nil
}

func (s *GachaService) status(ctx context.Context, userID int64, cfg GachaConfig) (*GachaStatus, error) {
	now := s.now()
	dayStart := gachaDayStart(now)
	status := &GachaStatus{
		Enabled:            cfg.Enabled,
		FreeMinRecharge30d: cfg.FreeMinRecharge30d,
		PityThreshold:      cfg.PityThreshold,
		URFallbackAmount:   cfg.URFallbackAmount,
		TotalCards:         gachaTotalCards,
		NextResetAt:        dayStart.AddDate(0, 0, 1),
		Pools: GachaPublicPools{
			Free:       publicGachaPool(cfg.FreePool),
			Single:     publicGachaPool(cfg.SinglePool),
			Guaranteed: publicGachaPool(cfg.GuaranteedPool),
		},
		Rules: publicGachaRules(cfg),
	}
	data, err := s.repo.GetUserStatus(ctx, userID, now, dayStart)
	if err != nil {
		return nil, err
	}
	status.Recharge30d = roundTo(data.Recharge30d, 2)
	status.FreeEligible = data.Recharge30d+1e-9 >= cfg.FreeMinRecharge30d
	status.FreeDrawnToday = data.TodayFree != nil
	status.TodayFree = data.TodayFree
	status.FreeBudgetExhausted = data.FreeBudgetUsed+1e-9 >= cfg.FreeDailyBudget
	status.TicketsAvailable = data.TicketsAvailable
	status.NextExpiryAt = data.NextExpiryAt
	status.NextExpiryCount = data.NextExpiryCount
	status.PityCount = data.PityCount
	status.TotalDraws = data.TotalDraws
	status.CollectedCards = data.CollectedCards
	status.IntroDismissed = data.IntroDismissed
	status.InviteTickets = data.InviteTickets
	status.InviteRegisterToday = data.InviteRegisterToday
	status.InviteRegisterPaused = data.InviteRegisterPaused
	if status.Rules.InviteEnabled {
		// The sign-up link needs both switches. Fail closed for promotion only.
		flags, flagErr := s.settingRepo().GetMultiple(ctx, []string{SettingKeyAffiliateEnabled, SettingKeyRegistrationEnabled})
		status.Rules.InviteEnabled = flagErr == nil && promotionEnabled(flags)
	}
	return status, nil
}

func (s *GachaService) RecentWins(ctx context.Context) ([]GachaWin, error) {
	ctx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	if !s.Config(ctx).Enabled {
		return []GachaWin{}, nil
	}
	return s.repo.RecentWins(ctx)
}

func publicGachaRules(cfg GachaConfig) GachaPublicRules {
	tiers := make([]GachaTicketTier, len(cfg.TicketTiers))
	copy(tiers, cfg.TicketTiers)
	inviteOn := cfg.Enabled && cfg.InviteTicketEnabled && (cfg.InviteRegisterTickets > 0 || cfg.InvitePaidTickets > 0)
	return GachaPublicRules{
		TicketTiers:            tiers,
		TicketsPerTopUpCap:     cfg.TicketsPerTopUpCap,
		TicketsPerUserMonthCap: cfg.TicketsPerUserMonthCap,
		TicketValidityDays:     cfg.TicketValidityDays,
		InviteEnabled:          inviteOn,
		InviteDailyCap:         cfg.InviteDailyCap,
		InviteRegisterTickets:  cfg.InviteRegisterTickets,
		InvitePaidThreshold:    cfg.InvitePaidThreshold,
		InvitePaidTickets:      cfg.InvitePaidTickets,
		LaunchThreshold:        cfg.LaunchThreshold,
		LaunchTickets:          cfg.LaunchTickets,
	}
}

// sanitizeGachaRequestID 只接受 8~40 位字母数字，其它一律当没传。
func sanitizeGachaRequestID(id string) string {
	id = strings.TrimSpace(id)
	if len(id) < 8 || len(id) > 40 {
		return ""
	}
	for _, r := range id {
		if r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' {
			continue
		}
		return ""
	}
	return id
}

func newGachaBatchID() string {
	b := make([]byte, 12)
	if _, err := rand.Read(b); err != nil {
		return fmt.Sprintf("g%d", time.Now().UnixNano())
	}
	return "g" + hex.EncodeToString(b)
}

func (s *GachaService) Draw(ctx context.Context, userID int64, mode string) (*GachaDrawResult, error) {
	if userID <= 0 {
		return nil, infraerrors.Unauthorized("UNAUTHORIZED", "user not authenticated")
	}
	if mode != GachaPoolFree && mode != GachaPoolSingle && mode != GachaPoolTen {
		return nil, ErrGachaInvalidMode
	}
	cfg := s.Config(ctx)
	if !cfg.Enabled {
		return nil, ErrGachaDisabled
	}
	now := s.now()
	in := GachaDrawInput{
		UserID:     userID,
		Mode:       mode,
		BatchID:    newGachaBatchID(),
		Now:        now,
		DayStart:   gachaDayStart(now),
		MonthStart: gachaMonthStart(now),
		Day:        gachaDay(now),
		Month:      gachaMonth(now),
	}
	committed, err := s.repo.Draw(ctx, in, func(snap GachaDrawSnapshot) (*GachaDrawPlan, error) {
		return PlanGachaDraw(cfg, mode, snap, s.rnd)
	})
	if err != nil {
		return nil, err
	}
	if committed.TotalReward > 0 {
		s.invalidateBalance(ctx, userID)
	}
	if len(committed.VoucherIDs) > 0 {
		go s.notifyURFeishu("draw", userID, committed.VoucherIDs)
	}
	return &GachaDrawResult{
		Mode:             mode,
		Cards:            committed.Records,
		TotalReward:      committed.TotalReward,
		TicketsAvailable: committed.TicketsAvailable,
		PityCount:        committed.PityCount,
		PityThreshold:    cfg.PityThreshold,
	}, nil
}

func (s *GachaService) invalidateBalance(ctx context.Context, userID int64) {
	if s.authCacheInvalidator != nil {
		s.authCacheInvalidator.InvalidateAuthCacheByUserID(ctx, userID)
	}
	if s.billingCacheService == nil {
		return
	}
	go func() {
		cacheCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		if err := s.billingCacheService.InvalidateUserBalance(cacheCtx, userID); err != nil {
			logger.LegacyPrintf("service.gacha", "[Gacha] invalidate balance cache failed user=%d: %v", userID, err)
		}
	}()
}

func (s *GachaService) History(ctx context.Context, userID int64, page, pageSize int) ([]GachaDrawRecord, int64, error) {
	page, pageSize = NormalizeGachaPage(page, pageSize)
	return s.repo.ListUserDraws(ctx, userID, page, pageSize)
}

func (s *GachaService) Collection(ctx context.Context, userID int64) ([]GachaCollectionItem, error) {
	return s.repo.ListUserCollection(ctx, userID)
}

func (s *GachaService) Tickets(ctx context.Context, userID int64, page, pageSize int) ([]GachaTicketGrant, int64, error) {
	page, pageSize = NormalizeGachaPage(page, pageSize)
	items, total, err := s.repo.ListUserGrants(ctx, userID, page, pageSize)
	for i := range items {
		items[i].SourceRef = "" // 内部幂等键不给用户看
		items[i].OperatorID = nil
	}
	return items, total, err
}

// Invites 返回当前用户的邀请明细，好友邮箱打码。
func (s *GachaService) Invites(ctx context.Context, userID int64, page, pageSize int) ([]GachaInviteRecord, int64, *GachaInviteSummary, error) {
	page, pageSize = NormalizeGachaPage(page, pageSize)
	cfg := s.Config(ctx)
	items, total, summary, err := s.repo.ListUserInvites(ctx, userID, cfg.InvitePaidThreshold, page, pageSize)
	if err != nil {
		return nil, 0, nil, err
	}
	for i := range items {
		items[i].InviteeEmail = maskEmail(items[i].InviteeEmail)
	}
	return items, total, summary, nil
}

func (s *GachaService) DismissIntro(ctx context.Context, userID int64) error {
	return s.repo.DismissIntro(ctx, userID)
}

// NormalizeGachaPage 抽卡列表统一的分页口径：页码从 1 起，每页 1~100 条（默认 20）。
func NormalizeGachaPage(page, pageSize int) (int, int) {
	if page < 1 {
		page = 1
	}
	if pageSize < 1 {
		pageSize = 20
	}
	if pageSize > 100 {
		pageSize = 100
	}
	return page, pageSize
}

// ---------- 发券钩子（全部 best-effort，失败只记日志，不影响充值/注册/加款本身） ----------

func (s *GachaService) ticketExpiry(cfg GachaConfig) time.Time {
	return s.now().Add(time.Duration(cfg.TicketValidityDays) * 24 * time.Hour)
}

// GachaRedeemSourceRef 充值送券的幂等键：直接用兑换码字符串，退款时不依赖兑换码那一行还在。
func GachaRedeemSourceRef(code string) string {
	return "redeem_code:" + strings.TrimSpace(code)
}

// OnBalanceRedeemed 在卡密兑换或站内支付到账时调用（两者都走余额兑换码）。
// 必须在兑换事务里调用（ctx 带着事务）：送券和到账一起提交或一起回滚，失败会让这次兑换失败、可以重试。
func (s *GachaService) OnBalanceRedeemed(ctx context.Context, userID int64, code string, amount float64) error {
	if s == nil || userID <= 0 || strings.TrimSpace(code) == "" || amount <= 0 {
		return nil
	}
	cfg, err := s.readConfig(ctx)
	if err != nil {
		return err
	}
	if !cfg.Enabled {
		return nil
	}
	in := GachaGrantInput{
		UserID:     userID,
		Source:     GachaSourceRecharge,
		SourceRef:  GachaRedeemSourceRef(code),
		BaseAmount: amount,
		Reason:     fmt.Sprintf("充值 ¥%.2f 送券", amount),
		Quantity:   cfg.TicketsForTopUp(amount),
	}
	if in.Quantity <= 0 {
		return nil
	}
	in.ExpiresAt = s.ticketExpiry(cfg)
	granted, err := s.repo.GrantTopUpTickets(ctx, in, gachaMonthStart(s.now()), cfg.TicketsPerUserMonthCap)
	if err != nil {
		return fmt.Errorf("grant gacha top-up tickets: %w", err)
	}
	if granted > 0 {
		logger.LegacyPrintf("service.gacha", "[Gacha] granted %d recharge tickets user=%d", granted, userID)
	}
	return nil
}

// OnAdminTopUp 在后台加款且勾选了“按档送券”时调用。
func (s *GachaService) OnAdminTopUp(ctx context.Context, userID, adjustmentID int64, amount float64, operatorID int64) {
	if s == nil || userID <= 0 || adjustmentID <= 0 || amount <= 0 {
		return
	}
	cfg := s.Config(ctx)
	if !cfg.Enabled {
		return
	}
	var op *int64
	if operatorID > 0 {
		op = &operatorID
	}
	s.grantTopUp(ctx, cfg, GachaGrantInput{
		UserID:     userID,
		Source:     GachaSourceAdminTopUp,
		SourceRef:  fmt.Sprintf("admin_topup:%d", adjustmentID),
		BaseAmount: amount,
		Reason:     fmt.Sprintf("后台加款 ¥%.2f 送券", amount),
		OperatorID: op,
	})
}

func (s *GachaService) grantTopUp(ctx context.Context, cfg GachaConfig, in GachaGrantInput) {
	in.Quantity = cfg.TicketsForTopUp(in.BaseAmount)
	if in.Quantity <= 0 {
		return
	}
	in.ExpiresAt = s.ticketExpiry(cfg)
	granted, err := s.repo.GrantTopUpTickets(ctx, in, gachaMonthStart(s.now()), cfg.TicketsPerUserMonthCap)
	if err != nil {
		logger.LegacyPrintf("service.gacha", "[Gacha] grant top-up tickets failed user=%d ref=%s: %v", in.UserID, in.SourceRef, err)
		return
	}
	if granted > 0 {
		logger.LegacyPrintf("service.gacha", "[Gacha] granted %d tickets user=%d ref=%s", granted, in.UserID, in.SourceRef)
	}
}

// OnInviteeBound 在新用户绑定邀请人、并通过体验金风控（主流邮箱、同 IP 限额、邀请人未被暂停）后调用：
// 给邀请人发注册券，每邀请一位发一次，可累加。
func (s *GachaService) OnInviteeBound(ctx context.Context, inviteeID, inviterID int64) {
	if s == nil || inviteeID <= 0 || inviterID <= 0 || inviteeID == inviterID {
		return
	}
	cfg := s.Config(ctx)
	if !cfg.Enabled || !cfg.InviteTicketEnabled || cfg.InviteRegisterTickets <= 0 {
		return
	}
	ok, err := s.repo.GrantInviteTicket(ctx, inviterID, inviteeID, cfg.InviteRegisterTickets, s.ticketExpiry(cfg), gachaDayStart(s.now()), cfg.InviteDailyCap)
	if err != nil {
		logger.LegacyPrintf("service.gacha", "[Gacha] grant invite ticket failed inviter=%d invitee=%d: %v", inviterID, inviteeID, err)
		return
	}
	if ok {
		logger.LegacyPrintf("service.gacha", "[Gacha] granted invite ticket inviter=%d invitee=%d", inviterID, inviteeID)
	}
}

// OnInviteePaid 在被邀请人实付充值记账（且所在事务已提交）后调用：
// 好友累计实付第一次达到门槛时，给邀请人发充值券，每位好友只发一次。
func (s *GachaService) OnInviteePaid(ctx context.Context, inviteeID, inviterID int64) {
	if s == nil || inviteeID <= 0 || inviterID <= 0 || inviteeID == inviterID {
		return
	}
	cfg := s.Config(ctx)
	if !cfg.Enabled || !cfg.InviteTicketEnabled || cfg.InvitePaidTickets <= 0 {
		return
	}
	ok, err := s.repo.GrantInvitePaidTickets(ctx, inviterID, inviteeID, cfg.InvitePaidTickets, cfg.InvitePaidThreshold, s.ticketExpiry(cfg))
	if err != nil {
		logger.LegacyPrintf("service.gacha", "[Gacha] grant invite-paid tickets failed inviter=%d invitee=%d: %v", inviterID, inviteeID, err)
		return
	}
	if ok {
		logger.LegacyPrintf("service.gacha", "[Gacha] granted %d invite-paid tickets inviter=%d invitee=%d", cfg.InvitePaidTickets, inviterID, inviteeID)
	}
}

// ClawbackOnPaymentRefund 在站内支付退款的事务里调用（ctx 带着退款事务，且返利累计已经扣减）：
// 作废这笔充值送的券并收回用它们抽到的奖励；付款人是被邀请人、退款后累计实付跌破门槛时，
// 邀请人因此拿到的券也一并作废。出错会让整笔退款回滚，之后重试退款时再收回。
// 返回的结果在事务提交后交给 AfterClawbacks 记日志、清余额缓存。
func (s *GachaService) ClawbackOnPaymentRefund(ctx context.Context, rechargeCode string, orderID, userID int64) ([]*GachaClawbackResult, error) {
	if s == nil {
		return nil, nil
	}
	reason := fmt.Sprintf("订单 %d 退款", orderID)
	var out []*GachaClawbackResult
	if strings.TrimSpace(rechargeCode) != "" {
		res, err := s.repo.ClawbackRedeemCode(ctx, rechargeCode, reason, orderID)
		if err != nil {
			return nil, fmt.Errorf("claw back gacha recharge tickets: %w", err)
		}
		if res != nil {
			out = append(out, res)
		}
	}
	if userID > 0 {
		res, err := s.repo.ClawbackInvitePaid(ctx, userID, orderID, reason+"，好友充值未满门槛")
		if err != nil {
			return nil, fmt.Errorf("claw back gacha invite-paid tickets: %w", err)
		}
		if res != nil {
			out = append(out, res)
		}
	}
	return out, nil
}

// AfterClawbacks 退款事务提交后记日志、清余额缓存。
func (s *GachaService) AfterClawbacks(ctx context.Context, orderID int64, results []*GachaClawbackResult) {
	if s == nil {
		return
	}
	for _, res := range results {
		s.logClawback(ctx, "refund", orderID, res)
		if res != nil && len(res.RecoveryVoucherIDs) > 0 {
			go s.notifyURFeishu("recovery", res.UserID, res.RecoveryVoucherIDs)
		}
	}
}

func (s *GachaService) logClawback(ctx context.Context, kind string, orderID int64, res *GachaClawbackResult) {
	if res == nil || len(res.GrantIDs) == 0 {
		return
	}
	logger.LegacyPrintf("service.gacha", "[Gacha] %s clawback order=%d user=%d tickets=%d draws=%d reward=%.4f deducted=%.4f vouchers=%d",
		kind, orderID, res.UserID, res.TicketsRevoked, res.DrawsRevoked, res.RewardRevoked, res.BalanceDeducted, res.VouchersRevoked)
	if res.BalanceDeducted > 0 {
		s.invalidateBalance(ctx, res.UserID)
	}
}

// ---------- 后台 ----------

const gachaAdminGrantMaxUsers = 500

// AdminGrantTickets 后台手动发券：用户可以按 ID 或邮箱指定，同一批次每人只发一次。
// requestID 由前端给同一次发券生成、重试时复用：发券幂等键带上它，部分失败后重试不会给已发的人再发一遍。
func (s *GachaService) AdminGrantTickets(ctx context.Context, operatorID int64, userIDs []int64, emails []string, quantity int, reason, requestID string) (*GachaAdminGrantResult, error) {
	reason = strings.TrimSpace(reason)
	if quantity < 1 || quantity > 100 {
		return nil, infraerrors.BadRequest("GACHA_INVALID_QUANTITY", "每次发券数量需在 1 到 100 之间")
	}
	if reason == "" {
		return nil, infraerrors.BadRequest("GACHA_REASON_REQUIRED", "请填写发券原因")
	}
	emails = normalizeGachaEmails(emails)
	ids := uniquePositiveIDs(userIDs)
	if len(ids) == 0 && len(emails) == 0 {
		return nil, infraerrors.BadRequest("GACHA_NO_USERS", "请选择要发券的用户")
	}
	if len(ids)+len(emails) > gachaAdminGrantMaxUsers {
		return nil, infraerrors.BadRequest("GACHA_TOO_MANY_USERS", "一次最多给 500 个用户发券")
	}
	result := &GachaAdminGrantResult{Granted: []int64{}, Skipped: []int64{}, UnknownEmails: []string{}}
	if len(emails) > 0 {
		found, err := s.repo.ResolveUserEmails(ctx, emails)
		if err != nil {
			return nil, err
		}
		for _, email := range emails {
			if uid, ok := found[email]; ok {
				ids = append(ids, uid)
			} else {
				result.UnknownEmails = append(result.UnknownEmails, email)
			}
		}
		ids = uniquePositiveIDs(ids)
	}
	cfg := s.Config(ctx)
	batch := newGachaBatchID()
	if id := sanitizeGachaRequestID(requestID); id != "" {
		batch = fmt.Sprintf("op%d:%s", operatorID, id)
	}
	var op *int64
	if operatorID > 0 {
		op = &operatorID
	}
	for _, uid := range ids {
		ok, err := s.repo.GrantTickets(ctx, GachaGrantInput{
			UserID:     uid,
			Source:     GachaSourceAdminManual,
			SourceRef:  fmt.Sprintf("admin:%s:%d", batch, uid),
			Quantity:   quantity,
			Reason:     reason,
			OperatorID: op,
			ExpiresAt:  s.ticketExpiry(cfg),
		})
		if err != nil {
			return result, err
		}
		if ok {
			result.Granted = append(result.Granted, uid)
		} else {
			result.Skipped = append(result.Skipped, uid)
		}
	}
	return result, nil
}

func normalizeGachaEmails(emails []string) []string {
	seen := make(map[string]struct{}, len(emails))
	out := make([]string, 0, len(emails))
	for _, e := range emails {
		e = strings.ToLower(strings.TrimSpace(e))
		if e == "" || !strings.Contains(e, "@") {
			continue
		}
		if _, ok := seen[e]; ok {
			continue
		}
		seen[e] = struct{}{}
		out = append(out, e)
	}
	return out
}

func (s *GachaService) AdminLaunchCandidates(ctx context.Context) ([]GachaLaunchCandidate, error) {
	cfg := s.Config(ctx)
	return s.repo.ListLaunchCandidates(ctx, cfg.LaunchThreshold)
}

// AdminGrantLaunch 给勾选的千元老客户每人发一次十连（10 张券），每人只发一次。
func (s *GachaService) AdminGrantLaunch(ctx context.Context, operatorID int64, userIDs []int64) (*GachaLaunchGrantResult, error) {
	ids := uniquePositiveIDs(userIDs)
	if len(ids) == 0 {
		return nil, infraerrors.BadRequest("GACHA_NO_USERS", "请选择要发放的用户")
	}
	cfg := s.Config(ctx)
	if cfg.LaunchTickets <= 0 {
		return nil, infraerrors.BadRequest("GACHA_LAUNCH_DISABLED", "千元老客户十连已关闭")
	}
	candidates, err := s.repo.ListLaunchCandidates(ctx, cfg.LaunchThreshold)
	if err != nil {
		return nil, err
	}
	eligible := make(map[int64]bool, len(candidates))
	for _, c := range candidates {
		eligible[c.UserID] = true
	}
	var op *int64
	if operatorID > 0 {
		op = &operatorID
	}
	result := &GachaLaunchGrantResult{Granted: []int64{}, Skipped: []int64{}}
	for _, uid := range ids {
		if !eligible[uid] {
			result.Skipped = append(result.Skipped, uid)
			continue
		}
		ok, err := s.repo.GrantTickets(ctx, GachaGrantInput{
			UserID:     uid,
			Source:     GachaSourceLaunch,
			SourceRef:  fmt.Sprintf("launch:%d", uid),
			Quantity:   cfg.LaunchTickets,
			Reason:     "抽卡上线：千元老客户送一次十连",
			OperatorID: op,
			ExpiresAt:  s.ticketExpiry(cfg),
		})
		if err != nil {
			return result, err
		}
		if ok {
			result.Granted = append(result.Granted, uid)
		} else {
			result.Skipped = append(result.Skipped, uid)
		}
	}
	return result, nil
}

func (s *GachaService) AdminRevokeGrant(ctx context.Context, grantID int64, reason string) (*GachaTicketGrant, error) {
	if grantID <= 0 {
		return nil, infraerrors.BadRequest("GACHA_INVALID_GRANT", "invalid grant id")
	}
	return s.repo.RevokeGrant(ctx, grantID, strings.TrimSpace(reason))
}

func (s *GachaService) AdminListDraws(ctx context.Context, f GachaAdminFilter) ([]GachaDrawRecord, int64, error) {
	f.Page, f.PageSize = NormalizeGachaPage(f.Page, f.PageSize)
	return s.repo.ListDraws(ctx, f)
}

func (s *GachaService) AdminListGrants(ctx context.Context, f GachaAdminFilter) ([]GachaTicketGrant, int64, error) {
	f.Page, f.PageSize = NormalizeGachaPage(f.Page, f.PageSize)
	return s.repo.ListGrants(ctx, f)
}

func (s *GachaService) AdminListURVouchers(ctx context.Context, f GachaAdminFilter) ([]GachaURVoucher, int64, error) {
	f.Page, f.PageSize = NormalizeGachaPage(f.Page, f.PageSize)
	return s.repo.ListURVouchers(ctx, f)
}

func (s *GachaService) AdminUpdateURVoucher(ctx context.Context, id int64, status, note string, operatorID int64) (*GachaURVoucher, error) {
	if id <= 0 {
		return nil, infraerrors.BadRequest("GACHA_INVALID_VOUCHER", "invalid voucher id")
	}
	if status != GachaVoucherDelivered && status != GachaVoucherRevoked && status != GachaVoucherRecovered {
		return nil, infraerrors.BadRequest("GACHA_INVALID_VOUCHER_STATUS", "invalid voucher action")
	}
	if status == GachaVoucherRecovered && operatorID <= 0 {
		return nil, infraerrors.BadRequest("GACHA_INVALID_OPERATOR", "invalid operator")
	}
	return s.repo.UpdateURVoucher(ctx, id, status, strings.TrimSpace(note), operatorID)
}

func (s *GachaService) AdminOverview(ctx context.Context) (*GachaOverview, error) {
	cfg := s.Config(ctx)
	now := s.now()
	ov, err := s.repo.Overview(ctx, now, gachaDayStart(now), gachaMonthStart(now))
	if err != nil {
		return nil, err
	}
	ov.Day = gachaDay(now)
	ov.Month = gachaMonth(now)
	ov.FreeDailyBudget = cfg.FreeDailyBudget
	ov.URMonthlyStock = cfg.URMonthlyStock
	return ov, nil
}

// ---------- 飞书通知 ----------

func (s *GachaService) feishuWebhookURL() string {
	if v := strings.TrimSpace(os.Getenv("GACHA_FEISHU_WEBHOOK_URL")); v != "" {
		return v
	}
	if v := strings.TrimSpace(os.Getenv("FEISHU_WEBHOOK_URL")); v != "" {
		return v
	}
	if repo := s.settingRepo(); repo != nil {
		if val, err := repo.GetValue(context.Background(), SettingKeyAffiliateFeishuWebhookURL); err == nil {
			return strings.TrimSpace(val)
		}
	}
	return ""
}

func (s *GachaService) notifyURFeishu(kind string, userID int64, voucherIDs []int64) {
	logger.LegacyPrintf("service.gacha", "ALERT: [Gacha] UR %s user=%d vouchers=%v", kind, userID, voucherIDs)
	if url := s.feishuWebhookURL(); url != "" {
		sendGachaFeishu(http.DefaultClient, logger.LegacyPrintf, url, kind, userID, voucherIDs)
	}
}

func sendGachaFeishu(client *http.Client, logf func(string, string, ...any), webhookURL, kind string, userID int64, voucherIDs []int64) {
	// 错误可能包含完整 webhook URL（包括路径和密钥），仅记录固定分类。
	fail := func(category string, status int) {
		logf("service.gacha", "[Gacha] Feishu type=%s user=%d vouchers=%v error=%s status=%d", kind, userID, voucherIDs, category, status)
	}
	message := fmt.Sprintf("【石头抽卡】用户 %d 抽中 UR（GPT Team 子号兑换券 #%v），请到后台「抽卡管理 → UR 交付」处理。", userID, voucherIDs)
	if kind == "recovery" {
		message = fmt.Sprintf("【石头抽卡】用户 %d 退款，已交付 UR 兑换券 #%v 待人工回收，请到后台「抽卡管理 → UR 交付」核对并确认回收。", userID, voucherIDs)
	}
	body, err := json.Marshal(map[string]any{"msg_type": "text", "content": map[string]string{"text": message}})
	if err != nil {
		fail("encode", 0)
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, webhookURL, bytes.NewReader(body)) //nolint:gosec // G704: 目标来自运维环境变量或 settings 内部配置
	if err != nil {
		fail("request", 0)
		return
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := client.Do(req) //nolint:gosec // G704: 飞书 webhook 由运维配置
	if err != nil {
		fail("transport", 0)
		return
	}
	_ = resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		fail("http", resp.StatusCode)
	}
}

// ---------- 注入到现有服务的钩子 ----------

type gachaAdminTopUpKey struct{}

// WithGachaAdminTopUp 标记这次后台加款需要按档送券（后台加款弹窗里勾选“按档送券”）。
func WithGachaAdminTopUp(ctx context.Context, operatorID int64) context.Context {
	return context.WithValue(ctx, gachaAdminTopUpKey{}, operatorID)
}

func gachaAdminTopUpFromContext(ctx context.Context) (int64, bool) {
	v, ok := ctx.Value(gachaAdminTopUpKey{}).(int64)
	return v, ok
}

// SetGachaService 注入每日抽卡服务：后台加款勾选送券时按档发券。
func (s *adminServiceImpl) SetGachaService(g *GachaService) { s.gachaService = g }

// SetGachaService 注入每日抽卡服务：新用户绑定邀请人后给邀请人发券。
func (s *AffiliateService) SetGachaService(g *GachaService) { s.gachaService = g }

// SetGachaService 注入每日抽卡服务：站内支付退款后作废送券并收回奖励。
func (s *PaymentService) SetGachaService(g *GachaService) { s.gachaService = g }
