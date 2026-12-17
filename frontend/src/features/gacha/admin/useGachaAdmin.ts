import { inject, type InjectionKey } from 'vue'
import gachaAdminAPI, { type GachaAdminApi, type GachaPrizeConfig } from '@/api/admin/gacha'
import type { GachaRarity } from '@/features/gacha/catalog'

export const GACHA_ADMIN_API_KEY: InjectionKey<GachaAdminApi> = Symbol('gacha-admin-api')

export function useGachaAdminApi(): GachaAdminApi {
  return inject(GACHA_ADMIN_API_KEY, gachaAdminAPI)
}

export type GachaAdminTab = 'overview' | 'grants' | 'draws' | 'vouchers' | 'launch' | 'config'

export const GACHA_WEIGHT_TOTAL = 1_000_000
export const GACHA_ADMIN_MAX_USERS = 500

/** 后台金额：保留两位小数，去掉多余的 0 */
export function money(amount: number | null | undefined): string {
  const n = Number(amount ?? 0)
  if (!Number.isFinite(n)) return '0'
  return n.toFixed(2).replace(/\.?0+$/, '')
}

/** 每抽期望这类小额：最多 3 位小数 */
export function moneyPrecise(amount: number): string {
  const n = Number(amount)
  if (!Number.isFinite(n)) return '0'
  return n.toFixed(3).replace(/\.?0+$/, '')
}

/** 权重（百万分之一）转百分比，最多 4 位小数 */
export function weightToPercent(weight: number): number {
  return Math.round(weight) / 10_000
}

export function percentToWeight(percent: number): number {
  return Math.round(Number(percent) * 10_000)
}

export function poolWeightTotal(pool: GachaPrizeConfig[]): number {
  return pool.reduce((sum, p) => sum + (Number.isFinite(p.weight) ? p.weight : 0), 0)
}

/** 每抽期望额度；UR 按 fallback 额度算（库存用完时的成本上限） */
export function poolExpected(pool: GachaPrizeConfig[], urAmount = 0): number {
  return pool.reduce((sum, p) => sum + (p.weight / GACHA_WEIGHT_TOTAL) * (p.rarity === 'UR' ? urAmount : p.amount), 0)
}

export interface ParsedUserTokens {
  ids: number[]
  emails: string[]
  invalid: string[]
}

/** 把「ID 或邮箱，逗号 / 空格 / 换行分隔」的输入拆成 ID 和邮箱，去重 */
export function parseUserTokens(text: string): ParsedUserTokens {
  const ids = new Set<number>()
  const emails = new Set<string>()
  const invalid: string[] = []
  for (const raw of text.split(/[\s,，;；、]+/)) {
    const token = raw.trim()
    if (!token) continue
    if (/^#?\d+$/.test(token)) {
      const id = Number(token.replace('#', ''))
      if (Number.isSafeInteger(id) && id > 0) {
        ids.add(id)
        continue
      }
    }
    if (/^[^@\s]+@[^@\s]+\.[^@\s]+$/.test(token)) {
      emails.add(token.toLowerCase())
      continue
    }
    invalid.push(token)
  }
  return { ids: [...ids], emails: [...emails], invalid }
}

const RARITY_CHIP: Record<GachaRarity, string> = {
  N: 'border-gray-300 text-gray-500 dark:border-dark-500 dark:text-dark-300',
  R: 'border-sky-300 text-sky-600 dark:border-sky-700 dark:text-sky-300',
  SR: 'border-violet-300 text-violet-600 dark:border-violet-700 dark:text-violet-300',
  SSR: 'border-amber-300 text-amber-600 dark:border-amber-700 dark:text-amber-300',
  UR: 'border-amber-500 bg-amber-50 text-amber-700 dark:border-amber-500 dark:bg-amber-900/30 dark:text-amber-200'
}

export function rarityChipClass(rarity: GachaRarity): string {
  return `inline-flex h-5 min-w-[2.25rem] items-center justify-center rounded border px-1.5 text-[11px] font-semibold tabular-nums ${RARITY_CHIP[rarity] ?? RARITY_CHIP.N}`
}

export const GACHA_SOURCES = ['recharge', 'admin_topup', 'invite', 'invite_paid', 'launch', 'admin_manual'] as const
export const GACHA_POOLS = ['free', 'single', 'ten'] as const
export const GACHA_RARITIES: GachaRarity[] = ['N', 'R', 'SR', 'SSR', 'UR']
