import { computed } from 'vue'
import { useI18n } from 'vue-i18n'
import type { GachaActivity, GachaStatus } from '@/api/gacha'
import { yuan } from '../useGacha'

// Rollouts may still route to nodes without registration-switch, pause and cap checks.
export function inviteAmounts(s: GachaActivity | null) {
  const r = s?.rules
  const cap = r?.invite_daily_cap
  const today = s?.invite_register_today
  const paused = s?.invite_register_paused
  if (!s?.enabled || !r?.invite_enabled || typeof cap !== 'number' || !Number.isSafeInteger(cap) || cap < 0 ||
    typeof today !== 'number' || !Number.isSafeInteger(today) || today < 0 || typeof paused !== 'boolean' ||
    !Number.isFinite(r.invite_paid_threshold) || r.invite_paid_threshold < 0) return null
  const signup = r.invite_register_tickets
  const paid = r.invite_paid_tickets
  if (!(signup > 0 || paid > 0)) return null
  const left = Math.max(0, cap - today)
  const register = signup > 0 && !paused ? (cap > 0 ? Math.min(signup, left) : signup) : 0
  return { r, signup, paid, cap, left, paused, register, canInvite: register > 0 || paid > 0 }
}

/** Only signup grants are capped. Paid grants use the invitee's cumulative actual payments. */
export function useInviteTerms(read: () => GachaStatus | null, available: () => boolean) {
  const { t } = useI18n()
  return computed(() => {
    const amounts = inviteAmounts(read())
    if (!amounts || !available()) return null
    const { r, signup, paid, cap, left, paused, register, canInvite } = amounts
    let limit = ''
    if (signup > 0) {
      if (paused) limit = t('gacha.progress.paused')
      else if (cap > 0) limit = t(left ? 'gacha.progress.cap' : 'gacha.progress.capped', { cap, left })
    }
    const lines = []
    if (register > 0) lines.push(t('gacha.progress.signup', { n: register }, register))
    if (paid > 0) {
      const key = register > 0 ? 'gacha.progress.extra' : 'gacha.progress.paid'
      lines.push(r.invite_paid_threshold > 0
        ? t(key, { n: paid, min: yuan(r.invite_paid_threshold) }, paid)
        : t('gacha.progress.anyPayment', { n: paid }, paid))
    }
    return { register, limit, lines, canInvite }
  })
}

export type InviteTerms = ReturnType<typeof useInviteTerms>['value']
