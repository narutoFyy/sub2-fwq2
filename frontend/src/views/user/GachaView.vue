<template>
  <AppLayout>
    <GachaPage v-if="accountMatches && authStore.user" :key="authStore.user?.id" @rewarded="onRewarded" />
    <p v-else>{{ $t('gacha.share.accountChanged') }}</p>
  </AppLayout>
</template>

<script setup lang="ts">
import { onBeforeUnmount, onMounted, ref } from 'vue'
import { resetGachaStatus } from '@/features/gacha/useGacha'
import AppLayout from '@/components/layout/AppLayout.vue'
import GachaPage from '@/features/gacha/page/GachaPage.vue'
import { useAuthStore } from '@/stores/auth'

const authStore = useAuthStore()

// Another tab may replace the browser credentials before this tab refreshes its profile.
const accountMatches = ref(true)
function checkOwner(event: StorageEvent) {
  if (event.key !== null && event.key !== 'auth_user') return
  try {
    if (event.newValue && JSON.parse(event.newValue)?.id === authStore.user?.id) return
  } catch {
    // Invalid stored identity: discard the previous account's draw and invite.
  }
  accountMatches.value = false
  resetGachaStatus()
}
onMounted(() => window.addEventListener('storage', checkOwner))
onBeforeUnmount(() => window.removeEventListener('storage', checkOwner))

// 抽到的额度直接进余额，刷新一下右上角的余额
function onRewarded() {
  authStore.refreshUser().catch(() => undefined)
}
</script>
