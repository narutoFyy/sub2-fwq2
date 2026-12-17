<template>
  <AppLayout v-if="authStore.user">
    <GachaPage :key="authStore.user.id" @rewarded="onRewarded" />
  </AppLayout>
  <main v-else class="flex min-h-screen flex-col items-center justify-center gap-4 p-6 text-center">
    <p role="status">{{ $t('gacha.share.accountChanged') }}</p>
    <button type="button" class="btn btn-primary" @click="reload">{{ $t('common.refresh') }}</button>
  </main>
</template>

<script setup lang="ts">
import { onBeforeUnmount, onMounted } from 'vue'
import { getStoredUserID } from '@/api/tokenRefresh'
import { resetGachaStatus } from '@/features/gacha/useGacha'
import AppLayout from '@/components/layout/AppLayout.vue'
import GachaPage from '@/features/gacha/page/GachaPage.vue'
import { useAuthStore } from '@/stores/auth'

const authStore = useAuthStore()

// Re-read the shared identity on resume too. A suspended tab can receive delayed storage events.
function checkOwner() {
  if (!authStore.user || authStore.user.id === getStoredUserID()) return
  authStore.discardTabSession()
  resetGachaStatus()
}
function onStorage(event: StorageEvent) {
  if (event.key === null || event.key === 'auth_user') checkOwner()
}
onMounted(() => {
  window.addEventListener('storage', onStorage)
  window.addEventListener('focus', checkOwner)
  window.addEventListener('pageshow', checkOwner)
  document.addEventListener('visibilitychange', checkOwner)
  checkOwner()
})
onBeforeUnmount(() => {
  window.removeEventListener('storage', onStorage)
  window.removeEventListener('focus', checkOwner)
  window.removeEventListener('pageshow', checkOwner)
  document.removeEventListener('visibilitychange', checkOwner)
})

function reload() {
  window.location.reload()
}

// 抽到的额度直接进余额，刷新一下右上角的余额
function onRewarded() {
  authStore.refreshUser().catch(() => undefined)
}
</script>
