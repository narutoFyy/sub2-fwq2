// 抽卡页面与顶部入口共用的状态。接口通过 provide/inject 注入：正式环境用真实接口，
// 开发预览页（/dev/gacha）注入模拟接口，方便不连后端调演出。
import { inject, ref, type InjectionKey } from 'vue'
import gachaAPI, { type GachaActivity, type GachaApi, type GachaDrawRecord, type GachaStatus, type GachaTicketTier } from '@/api/gacha'
import { useAuthStore } from '@/stores/auth'
import { GACHA_CARDS, type GachaCard } from './catalog'

export const GACHA_API_KEY: InjectionKey<GachaApi> = Symbol('gacha-api')

export function useGachaApi(): GachaApi {
  return inject(GACHA_API_KEY, gachaAPI)
}

const status = ref<GachaStatus | null>(null)
const loading = ref(false)
let inflight: Promise<GachaStatus | null> | null = null
/** 每次请求的序号：只认最新一次的结果，旧请求晚回来不覆盖新状态 */
let requestSeq = 0
/** 状态属于哪个账号；换了账号就丢掉旧状态 */
let ownerId: number | null = null

export function currentUserId(): number | null {
  try {
    return useAuthStore().user?.id ?? null
  } catch {
    return null // 没有 pinia（单测、开发预览页）时不区分账号
  }
}

/** 清掉共享的抽卡状态（退出登录、切换账号时） */
export function resetGachaStatus() {
  requestSeq++
  status.value = null
  inflight = null
  loading.value = false
  ownerId = null
}

/** 共享的抽卡状态；force=false 时已有数据就不再请求，force=true 一定发新请求 */
export function useGachaStatus(api: GachaApi = gachaAPI) {
  function bindOwner() {
    const uid = currentUserId()
    if (uid !== ownerId) {
      resetGachaStatus()
      ownerId = uid
    }
  }

  async function checkActivity(cards: GachaDrawRecord[], previewCode?: string): Promise<GachaActivity | null> {
    bindOwner()
    const seq = ++requestSeq
    inflight = null
    loading.value = false
    try {
      const data = await api.checkShare(cards, previewCode)
      if (seq !== requestSeq || currentUserId() !== ownerId) return null
      // A preview approval is single-use. Keep the original full status (including
      // free draw, expiry and collection) and replace only the live subset.
      if (status.value) {
        const { enabled, tickets_available, rules, invite_register_today, invite_register_paused } = data
        status.value = { ...status.value, enabled, tickets_available, rules, invite_register_today, invite_register_paused }
      }
      return data
    } catch {
      if (seq === requestSeq && status.value?.rules) status.value.rules.invite_enabled = false
      return null
    }
  }

  async function load(force = false): Promise<GachaStatus | null> {
    bindOwner()
    if (!force && status.value) return status.value
    if (!force && inflight) return inflight
    const seq = ++requestSeq
    loading.value = true
    const req = api.getStatus()
      .then((data) => {
        if (seq !== requestSeq || currentUserId() !== ownerId) return null
        status.value = data
        return data
      })
      .catch(() => {
        if (seq === requestSeq && status.value?.rules) {
          status.value.rules.invite_enabled = false
        }
        return null
      })
      .finally(() => {
        if (seq === requestSeq) {
          loading.value = false
          inflight = null
        }
      })
    inflight = req
    return req
  }

  function patch(partial: Partial<GachaStatus>) {
    if (!status.value || currentUserId() !== ownerId) return
    // 抽卡结果比还在路上的状态请求更新：让旧请求作废
    requestSeq++
    inflight = null
    loading.value = false
    status.value = { ...status.value, ...partial }
  }

  return { status, loading, load, patch, checkActivity }
}

/** 后端 card_id（1–51）→ 图鉴里的卡 */
export function cardById(cardId: number): GachaCard {
  const id = String(cardId).padStart(3, '0')
  return GACHA_CARDS.find((card) => card.id === id) ?? GACHA_CARDS[0]
}

export function formatReward(amount: number): string {
  // The draw ledger has eight decimal places. Keep small prizes and totals exact.
  const rounded = Number(amount.toFixed(8))
  return `¥${rounded === 0 ? '0.00' : yuan(rounded)}`
}

/** 规则里的门槛金额：整数不带小数，非整数至少两位，保留精确门槛 */
export function yuan(amount: number): string {
  if (Number.isInteger(amount)) return String(amount)
  if (Number(amount.toFixed(2)) === amount) return amount.toFixed(2)
  return String(amount)
}

type Translate = (key: string, named: Record<string, unknown>) => string

/** 充值送券档位：「¥10 送 1 张 · ¥50 送 6 张 …」 */
export function formatTicketTiers(tiers: GachaTicketTier[], t: Translate): string {
  return tiers.map((tier) => t('gacha.rules.tier', { min: yuan(tier.min_amount), n: tier.tickets })).join(' · ')
}
