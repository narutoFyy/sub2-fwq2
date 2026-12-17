import { onScopeDispose, ref } from 'vue'
import { useI18n } from 'vue-i18n'
import { useClipboard } from '@/composables/useClipboard'
import { useAppStore } from '@/stores/app'
import { currentUserId, useGachaApi } from '../useGacha'

/** 复制当前用户的邀请链接，每次重新取，避免换号或邀请码变更后复用 */
export function useInviteCopy(canInvite: () => boolean) {
  const { t } = useI18n()
  const api = useGachaApi()
  const appStore = useAppStore()
  const { copyToClipboard } = useClipboard()
  const copying = ref(false)
  let disposed = false
  onScopeDispose(() => { disposed = true })

  async function copyLink() {
    if (copying.value || !canInvite()) return
    const owner = currentUserId()
    copying.value = true
    try {
      const link = await api.getInviteLink()
      if (disposed || currentUserId() !== owner || !canInvite() || !api.inviteAvailable()) return
      await copyToClipboard(link, t('gacha.invite.copied'))
    } catch {
      if (!disposed && currentUserId() === owner) appStore.showError(t('gacha.invite.copyFailed'))
    } finally {
      copying.value = false
    }
  }

  return { copying, copyLink }
}
