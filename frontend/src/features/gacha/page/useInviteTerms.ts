import { computed } from 'vue'
import { useI18n } from 'vue-i18n'
import type { GachaStatus } from '@/api/gacha'
import { yuan } from '../useGacha'

/** Only signup grants are capped. Paid grants use the invitee's cumulative actual payments. */
export function useInviteTerms(read: () => GachaStatus | null, available: () => boolean) {
  const { t } = useI18n()
  return computed(() => {
    const s = read()
    const r = s?.rules
    if (!s?.enabled || !available() || !r?.invite_enabled) return null
    const signup = r.invite_register_tickets
    const paid = r.invite_paid_tickets
    if (!(signup > 0 || paid > 0)) return null
    const cap = r.invite_daily_cap ?? 0
    const left = Math.max(0, cap - (s.invite_register_today ?? 0))
    const paused = s.invite_register_paused
    const register = signup > 0 && !paused ? (cap > 0 ? Math.min(signup, left) : signup) : 0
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
    return { register, limit, lines, canInvite: register > 0 || paid > 0 }
  })
}

export type InviteTerms = ReturnType<typeof useInviteTerms>['value']
