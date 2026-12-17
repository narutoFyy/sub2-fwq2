package service

import (
	"crypto/rand"
	"encoding/json"
	"fmt"
	"math"
	"math/big"
	"sort"
	"strings"
	"time"

	infraerrors "github.com/Wei-Shaw/sub2api/internal/pkg/errors"
)

// 每日抽卡（矿石图鉴）规则：奖池、保底、发券档位。这里只放纯逻辑，不碰数据库，方便单测。

const (
	SettingKeyGachaConfig = "gacha_config"

	GachaPoolFree       = "free"
	GachaPoolSingle     = "single"
	GachaPoolTen        = "ten"
	GachaPoolGuaranteed = "guaranteed" // 十连第 10 张，只在规则里使用，不会写进 gacha_draws.pool

	GachaRarityN   = "N"
	GachaRarityR   = "R"
	GachaRaritySR  = "SR"
	GachaRaritySSR = "SSR"
	GachaRarityUR  = "UR"

	GachaSourceRecharge    = "recharge"
	GachaSourceAdminTopUp  = "admin_topup"
	GachaSourceInvite      = "invite"
	GachaSourceInvitePaid  = "invite_paid"
	GachaSourceLaunch      = "launch"
	GachaSourceAdminManual = "admin_manual"

	GachaGrantStatusActive  = "active"
	GachaGrantStatusRevoked = "revoked"

	GachaDrawStatusGranted = "granted"
	GachaDrawStatusRevoked = "revoked"

	GachaVoucherPending   = "pending"
	GachaVoucherDelivered = "delivered"
	GachaVoucherRecovered = "recovered" // 管理动作，原交付状态和库存占用不变
	GachaVoucherRevoked   = "revoked"

	gachaWeightTotal = 1_000_000 // 概率按百万分之一记，避免浮点误差
	gachaTenSize     = 10
	gachaURCardID    = 51
	gachaMaxPrize    = 200.0
)

// gachaCardRanges 对应矿石图鉴编号：N 001–024、R 025–039、SR 040–047、SSR 048–050；UR 只有 051 无限宝石一张。
var gachaCardRanges = map[string][2]int{
	GachaRarityN:   {1, 24},
	GachaRarityR:   {25, 39},
	GachaRaritySR:  {40, 47},
	GachaRaritySSR: {48, 50},
}

var gachaRarityRank = map[string]int{
	GachaRarityN: 1, GachaRarityR: 2, GachaRaritySR: 3, GachaRaritySSR: 4, GachaRarityUR: 5,
}

func gachaIsSRPlus(rarity string) bool {
	return gachaRarityRank[rarity] >= gachaRarityRank[GachaRaritySR]
}

// gachaIsSSRPlus 判断是否 SSR 及以上：保底计数只在出 SSR/UR 时清零。
func gachaIsSSRPlus(rarity string) bool {
	return gachaRarityRank[rarity] >= gachaRarityRank[GachaRaritySSR]
}

// GachaPrize 是奖池里的一档：Weight 为百万分之一的概率，Amount 为发到余额的额度。
type GachaPrize struct {
	Rarity string  `json:"rarity"`
	Weight int     `json:"weight"`
	Amount float64 `json:"amount"`
}

type GachaTicketTier struct {
	MinAmount float64 `json:"min_amount"`
	Tickets   int     `json:"tickets"`
}

type GachaConfig struct {
	Enabled bool `json:"enabled"`

	FreeMinRecharge30d float64 `json:"free_min_recharge_30d"`
	FreeDailyBudget    float64 `json:"free_daily_budget"`
	PityThreshold      int     `json:"pity_threshold"`

	TicketValidityDays     int               `json:"ticket_validity_days"`
	TicketTiers            []GachaTicketTier `json:"ticket_tiers"`
	TicketsPerTopUpCap     int               `json:"tickets_per_topup_cap"`
	TicketsPerUserMonthCap int               `json:"tickets_per_user_month_cap"`

	// 邀请裂变：好友注册（过了体验金风控）送邀请人 InviteRegisterTickets 张，可累加；
	// 好友累计实付满 InvitePaidThreshold 元再送邀请人 InvitePaidTickets 张。InviteDailyCap 为 0 表示注册券不设每日上限。
	InviteTicketEnabled   bool    `json:"invite_ticket_enabled"`
	InviteRegisterTickets int     `json:"invite_register_tickets"`
	InviteDailyCap        int     `json:"invite_daily_cap"`
	InvitePaidThreshold   float64 `json:"invite_paid_threshold"`
	InvitePaidTickets     int     `json:"invite_paid_tickets"`

	URMonthlyStock   int     `json:"ur_monthly_stock"`
	URFallbackAmount float64 `json:"ur_fallback_amount"`

	LaunchThreshold float64 `json:"launch_threshold"`
	LaunchTickets   int     `json:"launch_tickets"`

	FreePool       []GachaPrize `json:"free_pool"`
	SinglePool     []GachaPrize `json:"single_pool"`
	GuaranteedPool []GachaPrize `json:"guaranteed_pool"`
}

// DefaultGachaConfig 是讨论定稿的规则。默认关闭，上线时在后台打开。
func DefaultGachaConfig() GachaConfig {
	return GachaConfig{
		Enabled:            false,
		FreeMinRecharge30d: 10,
		FreeDailyBudget:    10,
		PityThreshold:      100,
		TicketValidityDays: 30,
		TicketTiers: []GachaTicketTier{
			{MinAmount: 10, Tickets: 1},
			{MinAmount: 50, Tickets: 6},
			{MinAmount: 100, Tickets: 15},
			{MinAmount: 200, Tickets: 30},
		},
		TicketsPerTopUpCap:     30,
		TicketsPerUserMonthCap: 60,
		InviteTicketEnabled:    true,
		InviteRegisterTickets:  1,
		InviteDailyCap:         0,
		InvitePaidThreshold:    10,
		InvitePaidTickets:      3,
		URMonthlyStock:         2,
		URFallbackAmount:       20,
		LaunchThreshold:        1000,
		LaunchTickets:          10,
		FreePool: []GachaPrize{
			{Rarity: GachaRarityN, Weight: 979_000, Amount: 0.1},
			{Rarity: GachaRarityR, Weight: 20_000, Amount: 0.3},
			{Rarity: GachaRaritySR, Weight: 1_000, Amount: 1},
		},
		SinglePool: []GachaPrize{
			{Rarity: GachaRarityN, Weight: 800_000, Amount: 0.2},
			{Rarity: GachaRarityR, Weight: 172_000, Amount: 0.5},
			{Rarity: GachaRaritySR, Weight: 26_000, Amount: 1.5},
			{Rarity: GachaRaritySSR, Weight: 2_000, Amount: 5},
		},
		GuaranteedPool: []GachaPrize{
			{Rarity: GachaRaritySR, Weight: 945_000, Amount: 1.5},
			{Rarity: GachaRaritySSR, Weight: 50_000, Amount: 5},
			{Rarity: GachaRarityUR, Weight: 5_000, Amount: 0},
		},
	}
}

// ParseGachaConfig 读取 settings 里的 JSON；缺省字段用默认值补齐，非法配置回退到默认值并返回错误。
func ParseGachaConfig(raw string) (GachaConfig, error) {
	cfg := DefaultGachaConfig()
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return cfg, nil
	}
	if err := json.Unmarshal([]byte(raw), &cfg); err != nil {
		return DefaultGachaConfig(), fmt.Errorf("parse gacha config: %w", err)
	}
	if err := cfg.Validate(); err != nil {
		return DefaultGachaConfig(), err
	}
	return cfg, nil
}

func (c GachaConfig) Validate() error {
	for _, amount := range []float64{c.FreeMinRecharge30d, c.FreeDailyBudget, c.URFallbackAmount, c.LaunchThreshold, c.InvitePaidThreshold} {
		if amount < 0 || math.IsInf(amount, 0) || math.IsNaN(amount) {
			return fmt.Errorf("gacha config: amounts must be finite and non-negative")
		}
	}
	if c.URFallbackAmount > gachaMaxPrize {
		return fmt.Errorf("gacha config: UR fallback exceeds %.0f", gachaMaxPrize)
	}
	if c.PityThreshold < 1 || c.PityThreshold > 10000 {
		return fmt.Errorf("gacha config: pity_threshold must be between 1 and 10000")
	}
	if c.TicketValidityDays < 1 || c.TicketValidityDays > 365 {
		return fmt.Errorf("gacha config: ticket_validity_days must be between 1 and 365")
	}
	for _, capValue := range []int{c.TicketsPerTopUpCap, c.TicketsPerUserMonthCap, c.URMonthlyStock, c.LaunchTickets, c.InviteRegisterTickets, c.InviteDailyCap, c.InvitePaidTickets} {
		if capValue < 0 || capValue > math.MaxInt32 {
			return fmt.Errorf("gacha config: caps must fit a non-negative database integer")
		}
	}
	if c.InviteRegisterTickets > 10 || c.InvitePaidTickets > 30 {
		return fmt.Errorf("gacha config: invite tickets per friend are too large")
	}
	for i, tier := range c.TicketTiers {
		if tier.MinAmount <= 0 || math.IsInf(tier.MinAmount, 0) || math.IsNaN(tier.MinAmount) || tier.Tickets <= 0 || tier.Tickets > math.MaxInt32 {
			return fmt.Errorf("gacha config: ticket tier %d must have positive amount and tickets", i+1)
		}
		if i > 0 && tier.MinAmount <= c.TicketTiers[i-1].MinAmount {
			return fmt.Errorf("gacha config: ticket tiers must be in ascending order")
		}
	}
	if err := validateGachaPool("free_pool", c.FreePool, false); err != nil {
		return err
	}
	if err := validateGachaPool("single_pool", c.SinglePool, false); err != nil {
		return err
	}
	if err := validateGachaPool("guaranteed_pool", c.GuaranteedPool, true); err != nil {
		return err
	}
	for _, p := range c.GuaranteedPool {
		if !gachaIsSRPlus(p.Rarity) {
			return fmt.Errorf("gacha config: guaranteed_pool may only contain SR or above")
		}
	}
	for _, pool := range [][]GachaPrize{c.FreePool, c.SinglePool, c.GuaranteedPool} {
		if roundTo(c.pityPrize(pool).Amount, 8) <= 0 {
			return fmt.Errorf("gacha config: each pool must resolve a positive SSR pity reward")
		}
	}
	return nil
}

func (c GachaConfig) pityPrize(pool []GachaPrize) GachaPrize {
	for _, p := range [][]GachaPrize{pool, c.SinglePool, c.GuaranteedPool} {
		if prize, ok := gachaPrizeOf(p, GachaRaritySSR); ok {
			return prize
		}
	}
	return GachaPrize{}
}

func validateGachaPool(name string, pool []GachaPrize, allowUR bool) error {
	if len(pool) == 0 {
		return fmt.Errorf("gacha config: %s must not be empty", name)
	}
	total := 0
	seen := map[string]bool{}
	for _, p := range pool {
		if _, ok := gachaRarityRank[p.Rarity]; !ok {
			return fmt.Errorf("gacha config: %s has unknown rarity %q", name, p.Rarity)
		}
		if seen[p.Rarity] {
			return fmt.Errorf("gacha config: %s has duplicate rarity %s", name, p.Rarity)
		}
		seen[p.Rarity] = true
		if p.Rarity == GachaRarityUR && !allowUR {
			return fmt.Errorf("gacha config: UR is only allowed in the ten-pull guaranteed slot")
		}
		if p.Weight < 0 || p.Weight > gachaWeightTotal {
			return fmt.Errorf("gacha config: %s weight must be between 0 and %d", name, gachaWeightTotal)
		}
		if p.Amount < 0 || p.Amount > gachaMaxPrize || math.IsNaN(p.Amount) {
			return fmt.Errorf("gacha config: %s amount must be between 0 and %.0f", name, gachaMaxPrize)
		}
		total += p.Weight
	}
	if total != gachaWeightTotal {
		return fmt.Errorf("gacha config: %s weights must add up to %d (got %d)", name, gachaWeightTotal, total)
	}
	return nil
}

func (c GachaConfig) poolFor(name string) []GachaPrize {
	switch name {
	case GachaPoolFree:
		return c.FreePool
	case GachaPoolGuaranteed:
		return c.GuaranteedPool
	default:
		return c.SinglePool
	}
}

// TicketsForTopUp 按充值金额算应送的券（单笔封顶），不考虑每月上限。
func (c GachaConfig) TicketsForTopUp(amount float64) int {
	if amount <= 0 || len(c.TicketTiers) == 0 {
		return 0
	}
	tiers := append([]GachaTicketTier(nil), c.TicketTiers...)
	sort.Slice(tiers, func(i, j int) bool { return tiers[i].MinAmount < tiers[j].MinAmount })
	tickets := 0
	for _, tier := range tiers {
		if amount+1e-9 >= tier.MinAmount {
			tickets = tier.Tickets
		}
	}
	if c.TicketsPerTopUpCap > 0 && tickets > c.TicketsPerTopUpCap {
		tickets = c.TicketsPerTopUpCap
	}
	return tickets
}

// gachaRandom 抽象随机数，测试里可以替换。
type gachaRandom interface {
	Intn(n int) int
}

type cryptoGachaRandom struct{}

func (cryptoGachaRandom) Intn(n int) int {
	if n <= 1 {
		return 0
	}
	v, err := rand.Int(rand.Reader, big.NewInt(int64(n)))
	if err != nil {
		// crypto/rand 在受支持的平台上不会失败；万一失败宁可报错也不要退化成可预测的随机数
		panic(fmt.Sprintf("gacha: crypto/rand failed: %v", err))
	}
	return int(v.Int64())
}

func rollGachaPrize(pool []GachaPrize, rnd gachaRandom) GachaPrize {
	n := rnd.Intn(gachaWeightTotal)
	acc := 0
	for _, p := range pool {
		acc += p.Weight
		if n < acc {
			return p
		}
	}
	return pool[len(pool)-1]
}

func pickGachaCard(rarity string, rnd gachaRandom) int {
	r, ok := gachaCardRanges[rarity]
	if !ok {
		return gachaURCardID
	}
	return r[0] + rnd.Intn(r[1]-r[0]+1)
}

func gachaPrizeOf(pool []GachaPrize, rarity string) (GachaPrize, bool) {
	for _, p := range pool {
		if p.Rarity == rarity {
			return p, true
		}
	}
	return GachaPrize{}, false
}

// GachaDrawSnapshot 是抽卡事务里读到的当前状态（已加锁）。
type GachaDrawSnapshot struct {
	Now                time.Time
	PityCount          int
	FreeDrawnToday     bool
	FreeEligibleAmount float64 // 近 30 天充值额
	FreeBudgetUsed     float64 // 今天全站免费抽已发额度
	TicketsAvailable   int
	URIssuedThisMonth  int
}

// GachaDrawOutcome 是一张卡的结果。
type GachaDrawOutcome struct {
	Pool          string  `json:"pool"`
	Slot          int     `json:"slot"`
	CardID        int     `json:"card_id"`
	Rarity        string  `json:"rarity"`
	Reward        float64 `json:"reward"`
	PityTriggered bool    `json:"pity_triggered"`
	URVoucher     bool    `json:"ur_voucher"`
	URConverted   bool    `json:"ur_converted"`
}

type GachaDrawPlan struct {
	Mode         string
	Outcomes     []GachaDrawOutcome
	TicketsUsed  int
	NewPityCount int
	TotalReward  float64
}

func newGachaError(code int, reason, message string) *infraerrors.ApplicationError {
	return infraerrors.New(code, reason, message)
}

var (
	ErrGachaDisabled            = newGachaError(503, "GACHA_DISABLED", "抽卡活动暂未开放")
	ErrGachaInvalidMode         = newGachaError(400, "GACHA_INVALID_MODE", "未知的抽卡方式")
	ErrGachaFreeNotEligible     = newGachaError(403, "GACHA_FREE_NOT_ELIGIBLE", "近 30 天充值满额后才能每日免费抽")
	ErrGachaFreeAlreadyDrawn    = newGachaError(409, "GACHA_FREE_ALREADY_DRAWN", "今天的免费抽已经用过了，明天再来")
	ErrGachaFreeBudgetExhausted = newGachaError(429, "GACHA_FREE_BUDGET_EXHAUSTED", "今天的免费抽奖励已经发完，明天再来")
	ErrGachaNotEnoughTickets    = newGachaError(409, "GACHA_NOT_ENOUGH_TICKETS", "抽卡券不够")
)

// PlanGachaDraw 根据当前状态决定这一次抽卡的结果。mode 为 free / single / ten。
func PlanGachaDraw(cfg GachaConfig, mode string, snap GachaDrawSnapshot, rnd gachaRandom) (*GachaDrawPlan, error) {
	if !cfg.Enabled {
		return nil, ErrGachaDisabled
	}
	if rnd == nil {
		rnd = cryptoGachaRandom{}
	}
	var slots []string
	tickets := 0
	switch mode {
	case GachaPoolFree:
		if snap.FreeEligibleAmount+1e-9 < cfg.FreeMinRecharge30d {
			return nil, ErrGachaFreeNotEligible
		}
		if snap.FreeDrawnToday {
			return nil, ErrGachaFreeAlreadyDrawn
		}
		if snap.FreeBudgetUsed+1e-9 >= cfg.FreeDailyBudget {
			return nil, ErrGachaFreeBudgetExhausted
		}
		slots = []string{GachaPoolFree}
	case GachaPoolSingle:
		tickets = 1
		slots = []string{GachaPoolSingle}
	case GachaPoolTen:
		tickets = gachaTenSize
		slots = make([]string, gachaTenSize)
		for i := range slots {
			slots[i] = GachaPoolSingle
		}
		slots[gachaTenSize-1] = GachaPoolGuaranteed
	default:
		return nil, ErrGachaInvalidMode
	}
	if tickets > 0 && snap.TicketsAvailable < tickets {
		return nil, ErrGachaNotEnoughTickets
	}

	plan := &GachaDrawPlan{Mode: mode, TicketsUsed: tickets}
	pity := snap.PityCount
	urIssued := snap.URIssuedThisMonth
	for i, slotPool := range slots {
		pool := cfg.poolFor(slotPool)
		prize := rollGachaPrize(pool, rnd)
		pity++
		out := GachaDrawOutcome{Pool: mode, Slot: i + 1, Rarity: prize.Rarity, Reward: prize.Amount}
		if !gachaIsSSRPlus(prize.Rarity) && pity >= cfg.PityThreshold {
			// 保底给 SSR：免费池没有 SSR 档，按单抽池（再不行按十连第 10 张池）的 SSR 额度发
			ssr := cfg.pityPrize(pool)
			out.Rarity = GachaRaritySSR
			out.Reward = ssr.Amount
			out.PityTriggered = true
		}
		if out.Rarity == GachaRarityUR {
			if urIssued < cfg.URMonthlyStock {
				out.URVoucher = true
				urIssued++
			} else {
				out.URConverted = true
				out.Reward = cfg.URFallbackAmount
			}
		}
		if gachaIsSSRPlus(out.Rarity) {
			pity = 0
		}
		out.CardID = pickGachaCard(out.Rarity, rnd)
		out.Reward = roundTo(out.Reward, 8)
		plan.TotalReward += out.Reward
		plan.Outcomes = append(plan.Outcomes, out)
	}
	plan.NewPityCount = pity
	plan.TotalReward = roundTo(plan.TotalReward, 8)
	// 免费抽的全站日预算按“已发 + 这一抽”算，不能被一次保底 SSR 冲破；拒掉时免费次数和保底计数都不动
	if mode == GachaPoolFree && snap.FreeBudgetUsed+plan.TotalReward > cfg.FreeDailyBudget+1e-9 {
		return nil, ErrGachaFreeBudgetExhausted
	}
	return plan, nil
}

// gachaLocation 统一用北京时间划分“每天”和“每月”。
func gachaLocation() *time.Location {
	loc, err := time.LoadLocation("Asia/Shanghai")
	if err != nil {
		return time.FixedZone("CST", 8*3600)
	}
	return loc
}

func gachaDay(t time.Time) string {
	return t.In(gachaLocation()).Format("2006-01-02")
}

func gachaMonth(t time.Time) string {
	return t.In(gachaLocation()).Format("2006-01")
}

func gachaDayStart(t time.Time) time.Time {
	l := t.In(gachaLocation())
	return time.Date(l.Year(), l.Month(), l.Day(), 0, 0, 0, 0, l.Location())
}

func gachaMonthStart(t time.Time) time.Time {
	l := t.In(gachaLocation())
	return time.Date(l.Year(), l.Month(), 1, 0, 0, 0, 0, l.Location())
}
