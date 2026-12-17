import { onScopeDispose, ref } from 'vue'
import { useI18n } from 'vue-i18n'
import { useClipboard } from '@/composables/useClipboard'
import { useAppStore } from '@/stores/app'
import { sessionCurrent } from '@/api/session'
import { inviteAmounts } from './useInviteTerms'
import { currentUserId, useGachaApi, useGachaStatus } from '../useGacha'

/** 复制当前用户的邀请链接，每次重新取，避免换号或邀请码变更后复用 */
export function useInviteCopy(canInvite: () => boolean) {
  const { t } = useI18n()
  const api = useGachaApi()
  const { checkActivity } = useGachaStatus(api)
  const appStore = useAppStore()
  const { copyToClipboard } = useClipboard()
  const copying = ref(false)
  let disposed = false
  onScopeDispose(() => { disposed = true })

  async function copyLink() {
    if (copying.value || !canInvite() || !sessionCurrent()) return
    const owner = currentUserId()
    copying.value = true
    try {
      const link = await api.getInviteLink()
      if (disposed || !sessionCurrent() || currentUserId() !== owner) return
      const fresh = await checkActivity([])
      if (disposed || !sessionCurrent() || currentUserId() !== owner) return
      if (!canInvite() || !api.inviteAvailable() || !inviteAmounts(fresh)?.canInvite) throw new Error('Invite unavailable')
      await copyToClipboard(link, t('gacha.invite.copied'), () =>
        !disposed && sessionCurrent() && currentUserId() === owner && canInvite() && api.inviteAvailable())
    } catch {
      if (!disposed && currentUserId() === owner) appStore.showError(t('gacha.invite.copyFailed'))
    } finally {
      copying.value = false
    }
  }

  return { copying, copyLink }
}
