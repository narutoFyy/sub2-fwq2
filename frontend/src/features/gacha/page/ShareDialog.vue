<template>
  <BaseDialog :show="true" :title="t('gacha.share.title')" width="narrow" :z-index="70" close-on-click-outside trap-focus @close="emit('close')">
    <div class="text-center text-sm text-gray-600 dark:text-dark-300">
      <template v-if="image">
        <img class="poster" :src="image" :alt="t('gacha.share.title')" />
        <p class="mt-3">{{ link ? t('gacha.share.hint') : t('gacha.share.noLink') }}</p>
        <p v-if="updated" role="status" class="mt-2 font-medium">{{ t('gacha.share.previewChanged') }}</p>
        <p v-if="link" class="mt-1 break-all text-xs select-all">{{ link }}</p>
      </template>
      <p v-else role="status">{{ t(errorKey || 'gacha.share.loading') }}</p>
    </div>
    <template #footer>
      <div class="flex w-full flex-wrap justify-center gap-2">
        <button v-if="errorKey" type="button" class="btn btn-secondary" @click="check()">{{ t('gacha.share.retry') }}</button>
        <button v-if="link" type="button" class="btn btn-secondary" :disabled="checking" @click="check('copy')">{{ t('gacha.invite.copy') }}</button>
        <button v-if="image" type="button" class="btn btn-primary" :disabled="checking" @click="check('save')">{{ t('gacha.share.save') }}</button>
      </div>
    </template>
  </BaseDialog>
</template>

<script setup lang="ts">
import { onBeforeUnmount, onMounted, ref, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import type { GachaDrawRecord } from '@/api/gacha'
import BaseDialog from '@/components/common/BaseDialog.vue'
import { useClipboard } from '@/composables/useClipboard'
import { sessionCurrent } from '@/api/session'
import { inviteAmounts } from './useInviteTerms'
import { currentUserId, useGachaApi, useGachaStatus } from '../useGacha'

const props = defineProps<{ cards: GachaDrawRecord[]; invite: boolean }>()
const emit = defineEmits<{ close: [] }>()
const { t, locale } = useI18n()
const { copyToClipboard } = useClipboard()
const api = useGachaApi()
const owner = currentUserId()
const { checkActivity } = useGachaStatus(api)
const image = ref('')
const link = ref('')
const errorKey = ref('')
const checking = ref(false)
const updated = ref(false)
let ownerTimer: number | undefined
let sequence = 0
let timer: number | undefined

function clear() {
  sequence++
  checking.value = false
  if (image.value) URL.revokeObjectURL(image.value)
  image.value = ''
  link.value = ''
  updated.value = false
}

function sameOwner() {
  return currentUserId() === owner && sessionCurrent()
}

// Never expose a persistent download href. Revalidate after the potentially slow affiliate
// lookup and require a second click if the current link no longer matches the preview.
async function check(action: 'preview' | 'save' | 'copy' | 'poll' = 'preview') {
  if (checking.value || !sameOwner() || document.hidden) return
  const request = ++sequence
  const stale = () => request !== sequence || !sameOwner()
  errorKey.value = ''
  checking.value = true
  try {
    const lookup = () => api.getInviteLink().catch(() => '')
    const requested = props.invite && api.inviteAvailable()
    const polling = action === 'poll'
    let candidate = polling ? link.value : requested ? await lookup() : ''
    if (stale()) return
    const verify = () => checkActivity(props.cards, candidate ? new URL(candidate).searchParams.get('aff') ?? undefined : undefined)
    let fresh = await verify()
    if (stale()) return
    // A retry on a current node may restore eligibility suppressed by a legacy 404.
    // Recheck the batch after this late lookup too, before using the recovered link.
    if (!polling && !requested && fresh?.share_valid && props.invite && api.inviteAvailable() && inviteAmounts(fresh)?.canInvite) {
      candidate = await lookup()
      if (stale()) return
      fresh = await verify()
      if (stale()) return
    }
    if (!fresh?.share_valid) {
      clear()
      errorKey.value = fresh ? 'gacha.share.unavailable' : 'gacha.share.unverified'
      return
    }
    const invite = fresh.invite_matches && props.invite && api.inviteAvailable() && inviteAmounts(fresh)?.canInvite ? candidate : ''
    if (image.value && invite === link.value) {
      if (!polling) updated.value = false
      if (action === 'copy' && invite) {
        await copyToClipboard(invite, t('gacha.invite.copied'), () => !stale() && props.invite && api.inviteAvailable())
      }
      if (action === 'save') {
        const anchor = document.createElement('a')
        anchor.download = 'yf-mail-draw.png'
        anchor.href = image.value
        anchor.click()
      }
      return
    }
    updated.value = action === 'save' || action === 'copy'
    if (image.value) URL.revokeObjectURL(image.value)
    image.value = ''
    link.value = ''
    const { sharePoster } = await import('./sharePoster')
    if (stale()) return
    const blob = await sharePoster(props.cards, invite, locale.value, t)
    if (stale()) return
    link.value = invite
    image.value = URL.createObjectURL(blob)
  } catch {
    if (!stale()) {
      clear()
      errorKey.value = 'gacha.share.failed'
    }
  } finally {
    if (request === sequence) checking.value = false
  }
}

function restart() {
  clear()
  void check()
}
function refresh() {
  if (document.hidden || !sameOwner()) clear()
  else void check(image.value ? 'poll' : 'preview')
}
watch([() => props.cards, locale], restart, { immediate: true })
watch(() => props.invite, () => {
  if (!checking.value) restart()
})
watch(currentUserId, () => {
  clear()
  emit('close')
}, { flush: 'sync' })
onMounted(() => {
  // A backgrounded or suspended document may miss storage and focus events.
  // Check local ownership only. Never poll the affiliate detail endpoint.
  ownerTimer = window.setInterval(() => {
    if (!sameOwner()) clear()
  }, 1500)
  timer = window.setInterval(() => {
    if (!document.hidden && sameOwner()) void check('poll')
  }, 30000)
  document.addEventListener('visibilitychange', refresh)
  window.addEventListener('focus', refresh)
})
onBeforeUnmount(() => {
  window.clearInterval(timer)
  window.clearInterval(ownerTimer)
  document.removeEventListener('visibilitychange', refresh)
  window.removeEventListener('focus', refresh)
  clear()
})
</script>

<style scoped>
.poster { width: min(100%, 43vh); margin: auto; border-radius: 10px; }
</style>
