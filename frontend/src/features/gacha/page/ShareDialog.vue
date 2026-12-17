<template>
  <BaseDialog :show="true" :title="t('gacha.share.title')" width="narrow" :z-index="70" close-on-click-outside @close="emit('close')">
    <div class="text-center text-sm text-gray-600 dark:text-dark-300">
      <template v-if="image">
        <img class="poster" :src="image" :alt="t('gacha.share.title')" />
        <p class="mt-3">{{ link ? t('gacha.share.hint') : t('gacha.share.noLink') }}</p>
        <p v-if="link" class="mt-1 break-all text-xs select-all">{{ link }}</p>
      </template>
      <p v-else role="status">{{ failed ? t('gacha.share.failed') : t('gacha.share.loading') }}</p>
    </div>
    <template #footer>
      <div class="flex w-full flex-wrap justify-center gap-2">
        <button v-if="failed" type="button" class="btn btn-secondary" @click="generate">{{ t('gacha.share.retry') }}</button>
        <button v-if="link" type="button" class="btn btn-secondary" @click="copy">{{ t('gacha.invite.copy') }}</button>
        <a v-if="image" class="btn btn-primary" :href="image" download="yf-mail-draw.png">{{ t('gacha.share.save') }}</a>
      </div>
    </template>
  </BaseDialog>
</template>

<script setup lang="ts">
import { onBeforeUnmount, ref, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import type { GachaDrawRecord } from '@/api/gacha'
import BaseDialog from '@/components/common/BaseDialog.vue'
import { useClipboard } from '@/composables/useClipboard'
import { currentUserId, useGachaApi } from '../useGacha'

const props = defineProps<{ cards: GachaDrawRecord[]; invite: boolean }>()
const emit = defineEmits<{ close: [] }>()
const { t, locale } = useI18n()
const { copyToClipboard } = useClipboard()
const api = useGachaApi()
const owner = currentUserId()
const image = ref('')
const link = ref('')
const failed = ref(false)
let sequence = 0

function clear() {
  sequence++
  if (image.value) URL.revokeObjectURL(image.value)
  image.value = ''
  link.value = ''
}

function copy() {
  if (link.value && currentUserId() === owner && props.invite && api.inviteAvailable()) {
    void copyToClipboard(link.value, t('gacha.invite.copied'))
  }
}

async function generate() {
  clear()
  const request = sequence
  failed.value = false
  const stale = () => request !== sequence || currentUserId() !== owner
  try {
    const [{ sharePoster }, invite] = await Promise.all([
      import('./sharePoster'),
      props.invite && api.inviteAvailable() ? api.getInviteLink().catch(() => '') : ''
    ])
    if (stale()) return
    const blob = await sharePoster(props.cards, invite, locale.value, t)
    if (stale()) return
    link.value = invite
    image.value = URL.createObjectURL(blob)
  } catch {
    if (!stale()) failed.value = true
  }
}

watch([() => props.invite, () => props.cards, locale], generate, { immediate: true })
watch(currentUserId, () => {
  clear()
  emit('close')
}, { flush: 'sync' })
onBeforeUnmount(clear)
</script>

<style scoped>
.poster { width: min(100%, 43vh); margin: auto; border-radius: 10px; }
</style>
