/**
 * 抽卡管理（/api/v1/admin/gacha）
 */

import { apiClient } from '../client'
import type { BasePaginationResponse } from '@/types'
import type { GachaRarity } from '@/features/gacha/catalog'
import type { GachaTicketSource, GachaTicketTier } from '@/api/gacha'

export type AdminGachaPool = 'free' | 'single' | 'ten'

export interface GachaPrizeConfig {
  rarity: GachaRarity
  /** 百万分之一 */
  weight: number
  amount: number
}

export interface GachaConfig {
  enabled: boolean
  free_min_recharge_30d: number
  free_daily_budget: number
  pity_threshold: number
  ticket_validity_days: number
  ticket_tiers: GachaTicketTier[]
  tickets_per_topup_cap: number
  tickets_per_user_month_cap: number
  invite_ticket_enabled: boolean
  invite_register_tickets: number
  invite_daily_cap: number
  invite_paid_threshold: number
  invite_paid_tickets: number
  ur_monthly_stock: number
  ur_fallback_amount: number
  launch_threshold: number
  launch_tickets: number
  free_pool: GachaPrizeConfig[]
  single_pool: GachaPrizeConfig[]
  guaranteed_pool: GachaPrizeConfig[]
}

export interface GachaOverview {
  day: string
  month: string
  today_free_draws: number
  today_free_reward: number
  free_daily_budget: number
  today_ticket_draws: number
  today_ticket_reward: number
  month_tickets_granted: Partial<Record<GachaTicketSource, number>>
  month_tickets_used: number
  month_reward_by_pool: Partial<Record<AdminGachaPool, number>>
  month_reward_revoked: number
  month_ur_issued: number
  ur_monthly_stock: number
  pending_ur_vouchers: number
  outstanding_tickets: number
}

export interface AdminGachaGrant {
  id: number
  user_id: number
  user_email?: string
  source: GachaTicketSource
  quantity: number
  remaining: number
  base_amount: number
  status: 'active' | 'revoked'
  reason: string
  operator_id?: number
  expires_at: string
  revoked_at?: string
  revoke_reason?: string
  created_at: string
}

export interface AdminGachaDraw {
  id: number
  user_id: number
  user_email?: string
  batch_id: string
  pool: AdminGachaPool
  slot: number
  grant_id?: number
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

export type AdminGachaVoucherStatus = 'pending' | 'delivered' | 'revoked'

export interface AdminGachaVoucher {
  id: number
  user_id: number
  user_email?: string
  draw_id: number
  status: AdminGachaVoucherStatus
  issue_month: string
  note: string
  delivered_at?: string
  delivered_by?: number
  recovery_requested_at?: string
  recovery_order_id?: number
  recovered_at?: string
  recovered_by?: number
  created_at: string
}

export interface GachaLaunchCandidate {
  user_id: number
  email: string
  net_inflow: number
  admin_inflow: number
  already_given: boolean
}

export interface GachaAdminGrantResult {
  granted: number[]
  skipped: number[]
  unknown_emails: string[]
}

export interface GachaLaunchGrantResult {
  granted: number[]
  skipped: number[]
}

export interface AdminGachaFilter {
  user_id?: number
  source?: string
  pool?: string
  rarity?: string
  status?: string
}

function cleanParams(page: number, pageSize: number, filter: AdminGachaFilter) {
  const params: Record<string, string | number> = { page, page_size: pageSize }
  for (const [key, value] of Object.entries(filter)) {
    if (value !== undefined && value !== null && value !== '' && value !== 0) params[key] = value
  }
  return params
}

export async function getOverview(): Promise<GachaOverview> {
  const { data } = await apiClient.get<GachaOverview>('/admin/gacha/overview')
  return data
}

export async function getConfig(): Promise<GachaConfig> {
  const { data } = await apiClient.get<GachaConfig>('/admin/gacha/config')
  return data
}

export async function updateConfig(config: GachaConfig): Promise<GachaConfig> {
  const { data } = await apiClient.put<GachaConfig>('/admin/gacha/config', config)
  return data
}

export async function listGrants(page: number, pageSize: number, filter: AdminGachaFilter = {}): Promise<BasePaginationResponse<AdminGachaGrant>> {
  const { data } = await apiClient.get<BasePaginationResponse<AdminGachaGrant>>('/admin/gacha/grants', {
    params: cleanParams(page, pageSize, filter)
  })
  return data
}

export async function grantTickets(request: {
  user_ids: number[]
  emails: string[]
  quantity: number
  reason: string
  /** 同一次发券的重试复用同一个 ID，后端据此去重，不会重复发 */
  request_id?: string
}): Promise<GachaAdminGrantResult> {
  const { data } = await apiClient.post<GachaAdminGrantResult>('/admin/gacha/grants', request)
  return data
}

export async function revokeGrant(id: number, reason: string): Promise<AdminGachaGrant> {
  const { data } = await apiClient.post<AdminGachaGrant>(`/admin/gacha/grants/${id}/revoke`, { reason })
  return data
}

export async function listDraws(page: number, pageSize: number, filter: AdminGachaFilter = {}): Promise<BasePaginationResponse<AdminGachaDraw>> {
  const { data } = await apiClient.get<BasePaginationResponse<AdminGachaDraw>>('/admin/gacha/draws', {
    params: cleanParams(page, pageSize, filter)
  })
  return data
}

export async function listURVouchers(page: number, pageSize: number, filter: AdminGachaFilter = {}): Promise<BasePaginationResponse<AdminGachaVoucher>> {
  const { data } = await apiClient.get<BasePaginationResponse<AdminGachaVoucher>>('/admin/gacha/ur-vouchers', {
    params: cleanParams(page, pageSize, filter)
  })
  return data
}

export async function deliverURVoucher(id: number, note: string): Promise<AdminGachaVoucher> {
  const { data } = await apiClient.post<AdminGachaVoucher>(`/admin/gacha/ur-vouchers/${id}/deliver`, { note })
  return data
}

export async function recoverURVoucher(id: number): Promise<AdminGachaVoucher> {
  const { data } = await apiClient.post<AdminGachaVoucher>(`/admin/gacha/ur-vouchers/${id}/recover`, {})
  return data
}

export async function revokeURVoucher(id: number, note: string): Promise<AdminGachaVoucher> {
  const { data } = await apiClient.post<AdminGachaVoucher>(`/admin/gacha/ur-vouchers/${id}/revoke`, { note })
  return data
}

export async function listLaunchCandidates(): Promise<GachaLaunchCandidate[]> {
  const { data } = await apiClient.get<GachaLaunchCandidate[]>('/admin/gacha/launch-candidates')
  return data
}

export async function grantLaunch(userIDs: number[]): Promise<GachaLaunchGrantResult> {
  const { data } = await apiClient.post<GachaLaunchGrantResult>('/admin/gacha/launch-grants', { user_ids: userIDs })
  return data
}

export const gachaAdminAPI = {
  getOverview,
  getConfig,
  updateConfig,
  listGrants,
  grantTickets,
  revokeGrant,
  listDraws,
  listURVouchers,
  deliverURVoucher,
  revokeURVoucher,
  recoverURVoucher,
  listLaunchCandidates,
  grantLaunch
}

export type GachaAdminApi = typeof gachaAdminAPI

export default gachaAdminAPI
