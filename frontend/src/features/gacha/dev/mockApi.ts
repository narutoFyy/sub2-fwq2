// 仅开发预览页用：在内存里模拟抽卡接口，概率与后端默认配置一致，可强制下一抽的稀有度。
import type {
  GachaApi,
  GachaCollectionItem,
  GachaDrawMode,
  GachaDrawRecord,
  GachaDrawResult,
  GachaPublicPrize,
  GachaPublicRules,
  GachaStatus,
  GachaTicketGrant
} from '@/api/gacha'
import type { GachaRarity } from '../catalog'

const FREE: GachaPublicPrize[] = [
  { rarity: 'N', probability: 97.9, amount: 0.1 },
  { rarity: 'R', probability: 2, amount: 0.3 },
  { rarity: 'SR', probability: 0.1, amount: 1 }
]
const SINGLE: GachaPublicPrize[] = [
  { rarity: 'N', probability: 80, amount: 0.2 },
  { rarity: 'R', probability: 17.2, amount: 0.5 },
  { rarity: 'SR', probability: 2.6, amount: 1.5 },
  { rarity: 'SSR', probability: 0.2, amount: 5 }
]
const GUARANTEED: GachaPublicPrize[] = [
  { rarity: 'SR', probability: 94.5, amount: 1.5 },
  { rarity: 'SSR', probability: 5, amount: 5 },
  { rarity: 'UR', probability: 0.5, amount: 0 }
]
const RULES: GachaPublicRules = {
  ticket_tiers: [
    { min_amount: 10, tickets: 1 },
    { min_amount: 50, tickets: 6 },
    { min_amount: 100, tickets: 15 },
    { min_amount: 200, tickets: 30 }
  ],
  tickets_per_topup_cap: 30,
  tickets_per_user_month_cap: 60,
  ticket_validity_days: 30,
  invite_enabled: true,
  invite_daily_cap: 0,
  invite_register_tickets: 1,
  invite_paid_threshold: 10,
  invite_paid_tickets: 3,
  launch_threshold: 1000,
  launch_tickets: 10
}
const RANGES: Record<GachaRarity, [number, number]> = { N: [1, 24], R: [25, 39], SR: [40, 47], SSR: [48, 50], UR: [51, 51] }

export interface MockGachaApi extends GachaApi {
  /** 强制下一抽（十连则是第 10 张）的稀有度 */
  forceNext(rarity: GachaRarity | null): void
  addTickets(n: number): void
  clearTickets(): void
  resetFree(): void
  resetIntro(): void
}

export function createMockGachaApi(): MockGachaApi {
  let tickets = 25
  let pity = 0
  let freeDrawn = false
  let totalDraws = 0
  let forced: GachaRarity | null = null
  let seq = 0
  let introDismissed = false
  const history: GachaDrawRecord[] = []
  const owned = new Map<number, GachaCollectionItem>()
  const grants: GachaTicketGrant[] = [
    {
      id: 1,
      source: 'recharge',
      quantity: 15,
      remaining: 15,
      base_amount: 100,
      status: 'active',
      reason: '',
      expires_at: new Date(Date.now() + 5 * 86400_000).toISOString(),
      created_at: new Date().toISOString()
    },
    {
      id: 2,
      source: 'launch',
      quantity: 10,
      remaining: 10,
      base_amount: 0,
      status: 'active',
      reason: '抽卡上线：千元老客户送一次十连',
      expires_at: new Date(Date.now() + 30 * 86400_000).toISOString(),
      created_at: new Date().toISOString()
    },
    {
      id: 3,
      source: 'invite_paid',
      quantity: 3,
      remaining: 0,
      base_amount: 10,
      status: 'active',
      reason: '好友 #1024 累计充值满 10 元',
      expires_at: new Date(Date.now() + 26 * 86400_000).toISOString(),
      created_at: new Date(Date.now() - 4 * 86400_000).toISOString()
    },
    {
      id: 4,
      source: 'invite',
      quantity: 1,
      remaining: 0,
      base_amount: 0,
      status: 'active',
      reason: '邀请新用户 #1024 注册',
      expires_at: new Date(Date.now() + 25 * 86400_000).toISOString(),
      created_at: new Date(Date.now() - 5 * 86400_000).toISOString()
    }
  ]

  const delay = <T>(value: T, ms = 380) => new Promise<T>((resolve) => setTimeout(() => resolve(value), ms))

  function roll(pool: GachaPublicPrize[]): GachaPublicPrize {
    let x = Math.random() * 100
    for (const p of pool) {
      if ((x -= p.probability) < 0) return p
    }
    return pool[pool.length - 1]
  }

  function makeRecord(pool: GachaDrawMode, slot: number, prize: GachaPublicPrize, pityTriggered: boolean): GachaDrawRecord {
    const [a, b] = RANGES[prize.rarity]
    const cardId = a + Math.floor(Math.random() * (b - a + 1))
    const rec: GachaDrawRecord = {
      id: ++seq,
      batch_id: `mock-${Date.now()}`,
      pool,
      slot,
      card_id: cardId,
      rarity: prize.rarity,
      reward: prize.amount,
      pity_triggered: pityTriggered,
      ur_converted: false,
      ur_voucher_id: prize.rarity === 'UR' ? seq : undefined,
      status: 'granted',
      draw_day: new Date().toISOString().slice(0, 10),
      created_at: new Date().toISOString()
    }
    const item = owned.get(cardId)
    if (item) item.count++
    else owned.set(cardId, { card_id: cardId, rarity: prize.rarity, count: 1, first_drawn_at: rec.created_at })
    return rec
  }

  function drawOne(mode: GachaDrawMode, slot: number, pool: GachaPublicPrize[], allowForce: boolean): GachaDrawRecord {
    pity++
    let prize = roll(pool)
    if (allowForce && forced) {
      prize = [...SINGLE, ...GUARANTEED].find((p) => p.rarity === forced) ?? prize
      forced = null
    }
    let pityTriggered = false
    if (!['SSR', 'UR'].includes(prize.rarity) && pity >= 100) {
      prize = pool.find((p) => p.rarity === 'SSR') ?? SINGLE.find((p) => p.rarity === 'SSR') ?? prize
      pityTriggered = true
    }
    if (['SSR', 'UR'].includes(prize.rarity)) pity = 0
    return makeRecord(mode, slot, prize, pityTriggered)
  }

  function consume(n: number) {
    tickets -= n
    for (const g of grants) {
      const take = Math.min(g.remaining, n)
      g.remaining -= take
      n -= take
      if (!n) break
    }
  }

  return {
    forceNext(rarity) {
      forced = rarity
    },
    addTickets(n) {
      tickets += n
      grants[0].remaining += n
      grants[0].quantity += n
    },
    resetFree() {
      freeDrawn = false
    },
    resetIntro() {
      introDismissed = false
    },
    clearTickets() {
      tickets = 0
      for (const g of grants) g.remaining = 0
    },
    getStatus() {
      const status: GachaStatus = {
        enabled: true,
        free_eligible: true,
        free_min_recharge_30d: 10,
        recharge_30d: 120,
        free_drawn_today: freeDrawn,
        free_budget_exhausted: false,
        tickets_available: tickets,
        next_expiry_at: grants[0].expires_at,
        next_expiry_count: grants[0].remaining,
        pity_count: pity,
        pity_threshold: 100,
        ur_fallback_amount: 20,
        total_draws: totalDraws,
        collected_cards: owned.size,
        total_cards: 51,
        intro_dismissed: introDismissed,
        next_reset_at: new Date(new Date().setHours(24, 0, 0, 0)).toISOString(),
        pools: { free: FREE, single: SINGLE, guaranteed: GUARANTEED },
        rules: RULES,
        invite_register_today: 0,
        invite_register_paused: false,
        invite_tickets: 4
      }
      return delay(status, 200)
    },
    async checkShare(cards, code) {
      return { ...await this.getStatus(), invite_matches: code === 'DEMO8K2Q', share_valid: cards.length > 0 && cards.every(c => c.status === 'granted') }
    },
    draw(mode) {
      const cards: GachaDrawRecord[] = []
      if (mode === 'free') {
        if (freeDrawn) return Promise.reject(new Error('今天已经免费抽过了'))
        freeDrawn = true
        cards.push(drawOne('free', 1, FREE, true))
      } else if (mode === 'single') {
        if (tickets < 1) return Promise.reject(new Error('抽卡券不够'))
        consume(1)
        cards.push(drawOne('single', 1, SINGLE, true))
      } else {
        if (tickets < 10) return Promise.reject(new Error('抽卡券不够'))
        consume(10)
        for (let i = 1; i <= 9; i++) cards.push(drawOne('ten', i, SINGLE, false))
        cards.push(drawOne('ten', 10, GUARANTEED, true))
      }
      totalDraws += cards.length
      history.unshift(...[...cards].reverse())
      const result: GachaDrawResult = {
        mode,
        cards,
        total_reward: cards.reduce((sum, c) => sum + c.reward, 0),
        tickets_available: tickets,
        pity_count: pity,
        pity_threshold: 100
      }
      return delay(result)
    },
    getHistory(page = 1, pageSize = 20) {
      const items = history.slice((page - 1) * pageSize, page * pageSize)
      return delay({ items, total: history.length, page, page_size: pageSize, pages: Math.max(1, Math.ceil(history.length / pageSize)) }, 150)
    },
    getCollection() {
      return delay([...owned.values()], 150)
    },
    async getRecentWins() {
      return history.slice(0, 8).map(({ card_id, rarity, reward, ur_converted }) => ({ card_id, rarity, reward, ur_converted }))
    },
    getTickets(page = 1, pageSize = 20) {
      return delay({ items: grants.slice((page - 1) * pageSize, page * pageSize), total: grants.length, page, page_size: pageSize, pages: 1 }, 150)
    },
    getInvites(page = 1, pageSize = 20) {
      const day = 24 * 3600 * 1000
      const all = [
        { invitee_email: 'li***@qq.com', registered_at: new Date(Date.now() - 2 * 3600 * 1000).toISOString(), register_tickets: 1, register_status: 'granted' as const, paid_tickets: 0, paid_status: 'pending' as const },
        { invitee_email: 'zh***@163.com', registered_at: new Date(Date.now() - 1 * day).toISOString(), register_tickets: 1, register_status: 'granted' as const, paid_tickets: 3, paid_status: 'granted' as const },
        { invitee_email: 'wa***@gmail.com', registered_at: new Date(Date.now() - 3 * day).toISOString(), register_tickets: 0, register_status: 'none' as const, paid_tickets: 0, paid_status: 'pending' as const },
        { invitee_email: 'ch***@outlook.com', registered_at: new Date(Date.now() - 6 * day).toISOString(), register_tickets: 1, register_status: 'granted' as const, paid_tickets: 3, paid_status: 'revoked' as const }
      ]
      return delay({
        items: all.slice((page - 1) * pageSize, page * pageSize),
        total: all.length,
        page,
        page_size: pageSize,
        pages: 1,
        summary: { invited: all.length, paid_reached: 1, tickets: 4 }
      }, 150)
    },
    dismissIntro() {
      introDismissed = true
      return delay(undefined, 100)
    },
    inviteAvailable() {
      return true
    },
    getInviteLink() {
      return delay(`${window.location.origin}/register?aff=DEMO8K2Q`, 250)
    }
  }
}
