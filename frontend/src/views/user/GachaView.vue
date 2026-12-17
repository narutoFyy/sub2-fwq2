<template>
  <AppLayout v-if="authStore.user">
    <GachaPage :key="authStore.user.id" @rewarded="onRewarded" />
  </AppLayout>
</template>

<script setup lang="ts">
import AppLayout from '@/components/layout/AppLayout.vue'
import GachaPage from '@/features/gacha/page/GachaPage.vue'
import { useAuthStore } from '@/stores/auth'

const authStore = useAuthStore()

// 抽到的额度直接进余额，刷新一下右上角的余额
function onRewarded() {
  authStore.refreshUser().catch(() => undefined)
}
</script>
