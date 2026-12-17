package service

import (
	"errors"
	"math"
	mrand "math/rand"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

// seqRandom 依次返回给定的数，用完后一直返回最后一个。
type seqRandom struct {
	vals []int
	i    int
}

func (r *seqRandom) Intn(n int) int {
	if len(r.vals) == 0 {
		return 0
	}
	v := r.vals[len(r.vals)-1]
	if r.i < len(r.vals) {
		v = r.vals[r.i]
		r.i++
	}
	if v >= n {
		v = n - 1
	}
	return v
}

type mathRandom struct{ r *mrand.Rand }

func (m mathRandom) Intn(n int) int { return m.r.Intn(n) }

func enabledGachaConfig() GachaConfig {
	cfg := DefaultGachaConfig()
	cfg.Enabled = true
	return cfg
}

func poolEV(pool []GachaPrize) float64 {
	ev := 0.0
	for _, p := range pool {
		ev += float64(p.Weight) / gachaWeightTotal * p.Amount
	}
	return ev
}

func TestDefaultGachaConfigIsValidAndDisabled(t *testing.T) {
	cfg := DefaultGachaConfig()
	require.NoError(t, cfg.Validate())
	require.False(t, cfg.Enabled, "抽卡默认关闭，上线时在后台打开")
}

func TestDefaultGachaPoolsMatchAgreedRules(t *testing.T) {
	cfg := DefaultGachaConfig()
	require.InDelta(t, 0.1049, poolEV(cfg.FreePool), 1e-9)
	require.InDelta(t, 0.295, poolEV(cfg.SinglePool), 1e-9)
	require.InDelta(t, 1.6675, poolEV(cfg.GuaranteedPool), 1e-9)
	tenPull := 9*poolEV(cfg.SinglePool) + poolEV(cfg.GuaranteedPool)
	require.InDelta(t, 4.3225, tenPull, 1e-9)

	for _, p := range cfg.FreePool {
		require.NotEqual(t, GachaRaritySSR, p.Rarity, "免费池不出 SSR")
		require.NotEqual(t, GachaRarityUR, p.Rarity, "免费池不出 UR")
	}
	for _, p := range cfg.SinglePool {
		require.NotEqual(t, GachaRarityUR, p.Rarity, "UR 只能十连出")
	}
}

func TestGachaConfigValidateRejectsBadPools(t *testing.T) {
	cases := map[string]func(*GachaConfig){
		"UR in single pool": func(c *GachaConfig) {
			c.SinglePool = []GachaPrize{{Rarity: GachaRarityN, Weight: 999_000, Amount: 0.2}, {Rarity: GachaRarityUR, Weight: 1_000}}
		},
		"UR in free pool": func(c *GachaConfig) {
			c.FreePool = []GachaPrize{{Rarity: GachaRarityN, Weight: 999_000, Amount: 0.1}, {Rarity: GachaRarityUR, Weight: 1_000}}
		},
		"weights not summing": func(c *GachaConfig) {
			c.FreePool = []GachaPrize{{Rarity: GachaRarityN, Weight: 900_000, Amount: 0.1}}
		},
		"N in guaranteed slot": func(c *GachaConfig) {
			c.GuaranteedPool = []GachaPrize{{Rarity: GachaRarityN, Weight: 1_000_000, Amount: 0.1}}
		},
		"negative amount": func(c *GachaConfig) {
			c.FreePool = []GachaPrize{{Rarity: GachaRarityN, Weight: 1_000_000, Amount: -1}}
		},
		"duplicate rarity": func(c *GachaConfig) {
			c.FreePool = []GachaPrize{{Rarity: GachaRarityN, Weight: 500_000, Amount: 0.1}, {Rarity: GachaRarityN, Weight: 500_000, Amount: 0.1}}
		},
		"unordered tiers": func(c *GachaConfig) {
			c.TicketTiers = []GachaTicketTier{{MinAmount: 50, Tickets: 6}, {MinAmount: 10, Tickets: 1}}
		},
		"zero pity": func(c *GachaConfig) { c.PityThreshold = 0 },
	}
	for name, mutate := range cases {
		t.Run(name, func(t *testing.T) {
			cfg := DefaultGachaConfig()
			mutate(&cfg)
			require.Error(t, cfg.Validate())
		})
	}
}

func TestParseGachaConfigFallsBackToDisabledDefaults(t *testing.T) {
	cfg, err := ParseGachaConfig("")
	require.NoError(t, err)
	require.Equal(t, DefaultGachaConfig(), cfg)

	cfg, err = ParseGachaConfig(`{"enabled":true,"free_daily_budget":5}`)
	require.NoError(t, err)
	require.True(t, cfg.Enabled)
	require.Equal(t, 5.0, cfg.FreeDailyBudget)
	require.Equal(t, 100, cfg.PityThreshold, "缺省字段用默认值补齐")

	cfg, err = ParseGachaConfig(`{"enabled":true,"free_pool":[{"rarity":"UR","weight":1000000}]}`)
	require.Error(t, err)
	require.False(t, cfg.Enabled)
}

func TestTicketsForTopUp(t *testing.T) {
	cfg := DefaultGachaConfig()
	cases := []struct {
		amount float64
		want   int
	}{
		{0, 0}, {9.99, 0}, {10, 1}, {49.9, 1}, {50, 6}, {99, 6}, {100, 15}, {150, 15}, {199.99, 15}, {200, 30}, {1000, 30},
	}
	for _, tc := range cases {
		require.Equal(t, tc.want, cfg.TicketsForTopUp(tc.amount), "amount %.2f", tc.amount)
	}
	cfg.TicketsPerTopUpCap = 20
	require.Equal(t, 20, cfg.TicketsForTopUp(500), "单笔封顶")
}

func TestPlanGachaDrawGuards(t *testing.T) {
	cfg := enabledGachaConfig()
	eligible := GachaDrawSnapshot{FreeEligibleAmount: 10, TicketsAvailable: 10}

	_, err := PlanGachaDraw(DefaultGachaConfig(), GachaPoolFree, eligible, &seqRandom{})
	require.True(t, errors.Is(err, ErrGachaDisabled))

	_, err = PlanGachaDraw(cfg, "bogus", eligible, &seqRandom{})
	require.True(t, errors.Is(err, ErrGachaInvalidMode))

	_, err = PlanGachaDraw(cfg, GachaPoolFree, GachaDrawSnapshot{FreeEligibleAmount: 9.99}, &seqRandom{})
	require.True(t, errors.Is(err, ErrGachaFreeNotEligible))

	snap := eligible
	snap.FreeDrawnToday = true
	_, err = PlanGachaDraw(cfg, GachaPoolFree, snap, &seqRandom{})
	require.True(t, errors.Is(err, ErrGachaFreeAlreadyDrawn))

	snap = eligible
	snap.FreeBudgetUsed = cfg.FreeDailyBudget
	_, err = PlanGachaDraw(cfg, GachaPoolFree, snap, &seqRandom{})
	require.True(t, errors.Is(err, ErrGachaFreeBudgetExhausted))

	// 预算只剩 ¥0.1，这一抽正好碰上保底 SSR（¥5）：不能冲破全站日预算
	snap = eligible
	snap.FreeBudgetUsed = cfg.FreeDailyBudget - 0.1
	snap.PityCount = cfg.PityThreshold - 1
	_, err = PlanGachaDraw(cfg, GachaPoolFree, snap, &seqRandom{})
	require.True(t, errors.Is(err, ErrGachaFreeBudgetExhausted))
	// 普通 N（¥0.1）刚好用满预算可以抽
	snap.PityCount = 0
	plan, err := PlanGachaDraw(cfg, GachaPoolFree, snap, &seqRandom{})
	require.NoError(t, err)
	require.InDelta(t, 0.1, plan.TotalReward, 1e-9)

	_, err = PlanGachaDraw(cfg, GachaPoolSingle, GachaDrawSnapshot{TicketsAvailable: 0}, &seqRandom{})
	require.True(t, errors.Is(err, ErrGachaNotEnoughTickets))

	_, err = PlanGachaDraw(cfg, GachaPoolTen, GachaDrawSnapshot{TicketsAvailable: 9}, &seqRandom{})
	require.True(t, errors.Is(err, ErrGachaNotEnoughTickets))
}

func TestPlanGachaDrawFreeAndSingle(t *testing.T) {
	cfg := enabledGachaConfig()

	plan, err := PlanGachaDraw(cfg, GachaPoolFree, GachaDrawSnapshot{FreeEligibleAmount: 20}, &seqRandom{vals: []int{0, 0}})
	require.NoError(t, err)
	require.Len(t, plan.Outcomes, 1)
	require.Equal(t, 0, plan.TicketsUsed)
	require.Equal(t, GachaRarityN, plan.Outcomes[0].Rarity)
	require.Equal(t, 1, plan.Outcomes[0].CardID)
	require.InDelta(t, 0.1, plan.TotalReward, 1e-9)
	require.Equal(t, 1, plan.NewPityCount)

	// 落在单抽池 SSR 区间（最后 2000 个百万分位）
	plan, err = PlanGachaDraw(cfg, GachaPoolSingle, GachaDrawSnapshot{TicketsAvailable: 1, PityCount: 40}, &seqRandom{vals: []int{999_999, 2}})
	require.NoError(t, err)
	require.Equal(t, 1, plan.TicketsUsed)
	require.Equal(t, GachaRaritySSR, plan.Outcomes[0].Rarity)
	require.Equal(t, 50, plan.Outcomes[0].CardID)
	require.InDelta(t, 5, plan.TotalReward, 1e-9)
	require.Equal(t, 0, plan.NewPityCount, "出 SSR 以上保底清零")
}

func TestPlanGachaDrawTenPullGuaranteesSRPlusOnLastSlot(t *testing.T) {
	cfg := enabledGachaConfig()
	plan, err := PlanGachaDraw(cfg, GachaPoolTen, GachaDrawSnapshot{TicketsAvailable: 10}, &seqRandom{vals: []int{0}})
	require.NoError(t, err)
	require.Len(t, plan.Outcomes, 10)
	require.Equal(t, 10, plan.TicketsUsed)
	for i := 0; i < 9; i++ {
		require.Equal(t, GachaRarityN, plan.Outcomes[i].Rarity)
		require.Equal(t, i+1, plan.Outcomes[i].Slot)
	}
	require.Equal(t, GachaRaritySR, plan.Outcomes[9].Rarity)
	require.InDelta(t, 9*0.2+1.5, plan.TotalReward, 1e-9)
	require.Equal(t, 10, plan.NewPityCount, "SR 不清零保底，只有 SSR 以上才清零")
}

func TestPlanGachaDrawURVoucherAndStockFallback(t *testing.T) {
	cfg := enabledGachaConfig()
	// 前 9 张随便，第 10 张落在保底池最后 5000 个百万分位 = UR
	vals := []int{}
	for i := 0; i < 9; i++ {
		vals = append(vals, 0, 0) // 抽档 + 选卡
	}
	vals = append(vals, 999_999)

	plan, err := PlanGachaDraw(cfg, GachaPoolTen, GachaDrawSnapshot{TicketsAvailable: 10, URIssuedThisMonth: 1}, &seqRandom{vals: append([]int(nil), vals...)})
	require.NoError(t, err)
	last := plan.Outcomes[9]
	require.Equal(t, GachaRarityUR, last.Rarity)
	require.True(t, last.URVoucher)
	require.False(t, last.URConverted)
	require.Equal(t, 51, last.CardID)
	require.Equal(t, 0.0, last.Reward)

	plan, err = PlanGachaDraw(cfg, GachaPoolTen, GachaDrawSnapshot{TicketsAvailable: 10, URIssuedThisMonth: cfg.URMonthlyStock}, &seqRandom{vals: append([]int(nil), vals...)})
	require.NoError(t, err)
	last = plan.Outcomes[9]
	require.Equal(t, GachaRarityUR, last.Rarity)
	require.False(t, last.URVoucher)
	require.True(t, last.URConverted, "本月库存用完自动换成额度")
	require.InDelta(t, cfg.URFallbackAmount, last.Reward, 1e-9)
	cfg.URFallbackAmount = 0
	require.NoError(t, cfg.Validate())
	plan, err = PlanGachaDraw(cfg, GachaPoolTen, GachaDrawSnapshot{TicketsAvailable: 10, URIssuedThisMonth: cfg.URMonthlyStock}, &seqRandom{vals: vals})
	require.NoError(t, err)
	require.True(t, plan.Outcomes[9].URConverted)
	require.False(t, plan.Outcomes[9].URVoucher)
	require.Zero(t, plan.Outcomes[9].Reward)

}

func TestPlanGachaDrawPityForcesSSR(t *testing.T) {
	cfg := enabledGachaConfig()
	snap := GachaDrawSnapshot{FreeEligibleAmount: 10, PityCount: cfg.PityThreshold - 1}
	plan, err := PlanGachaDraw(cfg, GachaPoolFree, snap, &seqRandom{vals: []int{0}})
	require.NoError(t, err)
	out := plan.Outcomes[0]
	require.Equal(t, GachaRaritySSR, out.Rarity)
	require.True(t, out.PityTriggered)
	require.InDelta(t, 5.0, out.Reward, 1e-9, "免费池没有 SSR 档，按单抽池的 SSR 额度发")
	require.GreaterOrEqual(t, out.CardID, 48)
	require.LessOrEqual(t, out.CardID, 50)
	require.Equal(t, 0, plan.NewPityCount)

	// 十连中途触发保底：第 3 张到线
	plan, err = PlanGachaDraw(cfg, GachaPoolTen, GachaDrawSnapshot{TicketsAvailable: 10, PityCount: cfg.PityThreshold - 3}, &seqRandom{vals: []int{0}})
	require.NoError(t, err)
	require.False(t, plan.Outcomes[1].PityTriggered)
	require.True(t, plan.Outcomes[2].PityTriggered)
	require.Equal(t, GachaRaritySSR, plan.Outcomes[2].Rarity)
	require.InDelta(t, 5, plan.Outcomes[2].Reward, 1e-9)
	require.Equal(t, GachaRaritySR, plan.Outcomes[9].Rarity)
	require.False(t, plan.Outcomes[9].PityTriggered)
	require.Equal(t, 7, plan.NewPityCount, "保底后重新计数，SR 不清零")

	// 到线那张正好是十连第 10 张、本来抽到 SR：也要升成 SSR
	plan, err = PlanGachaDraw(cfg, GachaPoolTen, GachaDrawSnapshot{TicketsAvailable: 10, PityCount: cfg.PityThreshold - 10}, &seqRandom{vals: []int{0}})
	require.NoError(t, err)
	last := plan.Outcomes[9]
	require.True(t, last.PityTriggered)
	require.Equal(t, GachaRaritySSR, last.Rarity)
	require.InDelta(t, 5, last.Reward, 1e-9)
	require.Equal(t, 0, plan.NewPityCount)

	// 自然抽到 UR 也清零，且不算保底
	vals := []int{}
	for i := 0; i < 9; i++ {
		vals = append(vals, 0, 0)
	}
	vals = append(vals, 999_999)
	plan, err = PlanGachaDraw(cfg, GachaPoolTen, GachaDrawSnapshot{TicketsAvailable: 10, PityCount: cfg.PityThreshold - 10}, &seqRandom{vals: vals})
	require.NoError(t, err)
	require.Equal(t, GachaRarityUR, plan.Outcomes[9].Rarity)
	require.False(t, plan.Outcomes[9].PityTriggered)
	require.Equal(t, 0, plan.NewPityCount)
}

func TestPickGachaCardRanges(t *testing.T) {
	rnd := mathRandom{mrand.New(mrand.NewSource(7))}
	for rarity, r := range gachaCardRanges {
		seen := map[int]bool{}
		for i := 0; i < 2000; i++ {
			id := pickGachaCard(rarity, rnd)
			require.GreaterOrEqual(t, id, r[0])
			require.LessOrEqual(t, id, r[1])
			seen[id] = true
		}
		require.Len(t, seen, r[1]-r[0]+1, "%s 每张卡都能抽到", rarity)
	}
	require.Equal(t, 51, pickGachaCard(GachaRarityUR, rnd))
}

func TestPlanGachaDrawDistribution(t *testing.T) {
	cfg := enabledGachaConfig()
	cfg.PityThreshold = 10000 // 统计概率时关掉保底干扰
	rnd := mathRandom{mrand.New(mrand.NewSource(42))}
	const n = 200_000
	counts := map[string]int{}
	total := 0.0
	for i := 0; i < n; i++ {
		plan, err := PlanGachaDraw(cfg, GachaPoolSingle, GachaDrawSnapshot{TicketsAvailable: 1}, rnd)
		require.NoError(t, err)
		counts[plan.Outcomes[0].Rarity]++
		total += plan.TotalReward
	}
	for _, p := range cfg.SinglePool {
		want := float64(p.Weight) / gachaWeightTotal
		got := float64(counts[p.Rarity]) / n
		tol := 4 * math.Sqrt(want*(1-want)/n)
		require.InDelta(t, want, got, tol+1e-4, "rarity %s", p.Rarity)
	}
	require.InDelta(t, 0.295, total/n, 0.01)
}

func TestGachaDayAndMonthUseBeijingTime(t *testing.T) {
	// UTC 16:30 已经是北京时间第二天 00:30
	ts := time.Date(2026, 12, 31, 16, 30, 0, 0, time.UTC)
	require.Equal(t, "2027-01-01", gachaDay(ts))
	require.Equal(t, "2027-01", gachaMonth(ts))
	require.Equal(t, time.Date(2026, 12, 31, 16, 0, 0, 0, time.UTC), gachaDayStart(ts).UTC())
	require.Equal(t, time.Date(2026, 12, 31, 16, 0, 0, 0, time.UTC), gachaMonthStart(ts).UTC())
}

func TestGachaConfigRejectsUnsafePrizesAndCaps(t *testing.T) {
	for name, change := range map[string]func(*GachaConfig){
		"fallback":        func(c *GachaConfig) { c.URFallbackAmount = 500 },
		"not finite":      func(c *GachaConfig) { c.URFallbackAmount = math.NaN() },
		"infinite budget": func(c *GachaConfig) { c.FreeDailyBudget = math.Inf(1) },
		"no SSR": func(c *GachaConfig) {
			c.SinglePool = []GachaPrize{{Rarity: GachaRarityN, Weight: gachaWeightTotal}}
			c.GuaranteedPool = []GachaPrize{{Rarity: GachaRaritySR, Weight: gachaWeightTotal}}
		},
		"zero pity": func(c *GachaConfig) { c.SinglePool[3].Amount = 0 },
		"weight overflow": func(c *GachaConfig) {
			c.FreePool[0].Weight = math.MaxInt
			c.FreePool[1].Weight = math.MaxInt
			c.FreePool[2].Weight = gachaWeightTotal + 2
		},
		"cap":  func(c *GachaConfig) { c.TicketsPerUserMonthCap = math.MaxInt32 + 1 },
		"tier": func(c *GachaConfig) { c.TicketTiers[0].Tickets = math.MaxInt32 + 1 },
	} {
		t.Run(name, func(t *testing.T) {
			cfg := DefaultGachaConfig()
			change(&cfg)
			require.Error(t, cfg.Validate())
		})
	}
	cfg := DefaultGachaConfig()
	cfg.URFallbackAmount = 200
	require.NoError(t, cfg.Validate())
}
