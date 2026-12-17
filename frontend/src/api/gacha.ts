/**
 * 每日抽卡接口（/api/v1/gacha）
 */

import { sessionCurrent } from './session'
import { apiClient } from './client'
import { useAuthStore } from '@/stores/auth'
import { getAffiliateDetail } from './user'
import type { PaginatedResponse } from '@/types'
import type { GachaRarity } from '@/features/gacha/catalog'
import { buildInviteLink } from '@/features/affiliate/helpers'
import { FeatureFlags, isFeatureFlagEnabled } from '@/utils/featureFlags'

export type GachaDrawMode = 'free' | 'single' | 'ten'

export interface GachaPublicPrize {
  rarity: GachaRarity
  /** 百分比，例如 97.9 */
  probability: number
  amount: number
}

export interface GachaPublicPools {
  free: GachaPublicPrize[]
  single: GachaPublicPrize[]
  guaranteed: GachaPublicPrize[]
}

export interface GachaDrawRecord {
  user_id?: number
  id: number
  batch_id: string
  pool: GachaDrawMode
  slot: number
  card_id: number
  rarity: GachaRarity
  reward: number
  pity_triggered: boolean
  ur_converted: boolean
  ur_voucher_id?: number
  status: 'granted' | 'revoked'
  draw_day: string
  created_at: string
}

export type GachaWin = Pick<GachaDrawRecord, 'card_id' | 'rarity' | 'reward' | 'ur_converted'>

export interface GachaStatus {
  share_valid?: boolean
  invite_register_today?: number
  invite_register_paused?: boolean
  enabled: boolean
  free_eligible: boolean
  free_min_recharge_30d: number
  recharge_30d: number
  free_drawn_today: boolean
  free_budget_exhausted: boolean
  today_free?: GachaDrawRecord
  tickets_available: number
  next_expiry_at?: string
  next_expiry_count: number
  pity_count: number
  pity_threshold: number
  ur_fallback_amount: number
  total_draws: number
  collected_cards: number
  total_cards: number
  intro_dismissed: boolean
  next_reset_at: string
  pools: GachaPublicPools
  /** 发券口径，抽卡页「规则」和各处引导文案都读这里 */
  rules?: GachaPublicRules
  /** 靠邀请好友（注册 + 充值）累计拿到的券 */
  invite_tickets?: number
}

export interface GachaTicketTier {
  min_amount: number
  tickets: number
}

export interface GachaPublicRules {
  ticket_tiers: GachaTicketTier[]
  tickets_per_topup_cap: number
  tickets_per_user_month_cap: number
  ticket_validity_days: number
  invite_enabled: boolean
  invite_daily_cap?: number
  invite_register_tickets: number
  invite_paid_threshold: number
  invite_paid_tickets: number
  launch_threshold: number
  launch_tickets: number
}

export interface GachaDrawResult {
  mode: GachaDrawMode
  cards: GachaDrawRecord[]
  total_reward: number
  tickets_available: number
  pity_count: number
  pity_threshold: number
}

export interface GachaCollectionItem {
  card_id: number
  rarity: GachaRarity
  count: number
  first_drawn_at: string
}

export type GachaTicketSource = 'recharge' | 'admin_topup' | 'invite' | 'invite_paid' | 'launch' | 'admin_manual'

export interface GachaTicketGrant {
  id: number
  source: GachaTicketSource
  quantity: number
  remaining: number
  base_amount: number
  status: 'active' | 'revoked'
  reason: string
  expires_at: string
  revoked_at?: string
  created_at: string
}

export type GachaInviteGrantStatus = 'granted' | 'revoked' | 'pending' | 'none'

export interface GachaInviteRecord {
  invitee_email: string
  registered_at: string
  register_tickets: number
  register_status: Exclude<GachaInviteGrantStatus, 'pending'>
  paid_tickets: number
  paid_status: GachaInviteGrantStatus
}

export interface GachaInviteSummary {
  invited: number
  paid_reached: number
  tickets: number
}

export interface GachaInvitePage extends PaginatedResponse<GachaInviteRecord> {
  summary: GachaInviteSummary
}

export type GachaActivity = Pick<GachaStatus, 'enabled' | 'tickets_available' | 'invite_register_today' |
  'invite_register_paused' | 'rules' | 'share_valid'> & { invite_matches?: boolean }

export interface GachaApi {
  getStatus(): Promise<GachaStatus>
  checkShare(cards: GachaDrawRecord[], previewCode?: string): Promise<GachaActivity>
  getRecentWins(): Promise<GachaWin[]>
  draw(mode: GachaDrawMode): Promise<GachaDrawResult>
  getHistory(page?: number, pageSize?: number): Promise<PaginatedResponse<GachaDrawRecord>>
  getCollection(): Promise<GachaCollectionItem[]>
  getTickets(page?: number, pageSize?: number): Promise<PaginatedResponse<GachaTicketGrant>>
  /** 我邀请的好友和每人带来的券 */
  getInvites(page?: number, pageSize?: number): Promise<GachaInvitePage>
  dismissIntro(): Promise<void>
  /** 邀请返利开着才在抽卡页引导邀请 */
  inviteAvailable(): boolean
  /** 当前用户的邀请链接 */
  getInviteLink(): Promise<string>
}

export async function getStatus(): Promise<GachaStatus> {
  const { data } = await apiClient.get<GachaStatus>('/gacha/status')
  return data
}

/** No cards means check only current promotion rules. Never infer approval from an old status. */
export async function checkShare(cards: GachaDrawRecord[], previewCode?: string): Promise<GachaActivity> {
  const owner = useAuthStore().user?.id
  if (!owner || !sessionCurrent() || cards.some(c => c.user_id !== owner || c.batch_id !== cards[0].batch_id || c.status !== 'granted')) {
    throw new Error('Invalid draw owner')
  }
  const body = cards.length ? { batch_id: cards[0].batch_id, draw_ids: cards.map(c => c.id) } : {}
  const { data } = await apiClient.post<GachaActivity>('/gacha/share-check', {
    ...body, compact: true, preview_code: previewCode
  }, { timeout: 5000 })
  return data
}

export async function getRecentWins(): Promise<GachaWin[]> {
  const { data } = await apiClient.get<GachaWin[]>('/gacha/recent-wins', { timeout: 5000 })
  return data
}

export async function draw(mode: GachaDrawMode): Promise<GachaDrawResult> {
  const { data } = await apiClient.post<GachaDrawResult>('/gacha/draw', { mode })
  return data
}

export async function getHistory(page = 1, pageSize = 20): Promise<PaginatedResponse<GachaDrawRecord>> {
  const { data } = await apiClient.get<PaginatedResponse<GachaDrawRecord>>('/gacha/history', {
    params: { page, page_size: pageSize }
  })
  return data
}

export async function getCollection(): Promise<GachaCollectionItem[]> {
  const { data } = await apiClient.get<GachaCollectionItem[] | { items: GachaCollectionItem[] }>('/gacha/collection')
  return Array.isArray(data) ? data : (data?.items ?? [])
}

export async function getTickets(page = 1, pageSize = 20): Promise<PaginatedResponse<GachaTicketGrant>> {
  const { data } = await apiClient.get<PaginatedResponse<GachaTicketGrant>>('/gacha/tickets', {
    params: { page, page_size: pageSize }
  })
  return data
}

export async function getInvites(page = 1, pageSize = 20): Promise<GachaInvitePage> {
  const { data } = await apiClient.get<GachaInvitePage>('/gacha/invites', {
    params: { page, page_size: pageSize }
  })
  return data
}

export async function dismissIntro(): Promise<void> {
  await apiClient.post('/gacha/intro/dismiss')
}

export function inviteAvailable(): boolean {
  return isFeatureFlagEnabled(FeatureFlags.affiliate)
}

export async function getInviteLink(): Promise<string> {
  const auth = useAuthStore()
  const owner = auth.user?.id
  if (!owner || !sessionCurrent() || !inviteAvailable()) throw new Error('invite unavailable')
  const detail = await getAffiliateDetail({ page: 1, page_size: 1 })
  if (!sessionCurrent() || detail?.user_id !== owner || owner !== auth.user?.id || !inviteAvailable() || !detail.aff_code?.trim()) {
    throw new Error('invite unavailable')
  }
  return buildInviteLink(detail.aff_code)
}

export const gachaAPI: GachaApi = {
  getStatus,
  checkShare,
  getRecentWins,
  draw,
  getHistory,
  getCollection,
  getTickets,
  getInvites,
  dismissIntro,
  inviteAvailable,
  getInviteLink
}

export default gachaAPI
