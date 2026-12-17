import { ref } from 'vue'
import { useI18n } from 'vue-i18n'
import { useClipboard } from '@/composables/useClipboard'
import { useAppStore } from '@/stores/app'
import { useGachaApi } from '../useGacha'

/** 复制当前用户的邀请链接；链接取一次后缓存 */
export function useInviteCopy() {
  const { t } = useI18n()
  const api = useGachaApi()
  const appStore = useAppStore()
  const { copyToClipboard } = useClipboard()
  const copying = ref(false)
  let cached = ''

  async function copyLink() {
    if (copying.value) return
    copying.value = true
    try {
      if (!cached) cached = await api.getInviteLink()
      await copyToClipboard(cached, t('gacha.invite.copied'))
    } catch {
      appStore.showError(t('gacha.invite.copyFailed'))
    } finally {
      copying.value = false
    }
  }

  return { copying, copyLink }
}
