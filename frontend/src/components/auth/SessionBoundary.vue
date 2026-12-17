<template>
  <main v-if="auth.sessionChanged" class="flex min-h-screen flex-col items-center justify-center gap-4 p-6 text-center">
    <p role="status">{{ $t('gacha.share.accountChanged') }}</p>
    <button type="button" class="btn btn-primary" @click="reload">{{ $t('common.refresh') }}</button>
  </main>
  <slot v-else />
</template>

<script setup lang="ts">
import { onBeforeUnmount, onMounted } from 'vue'
import { useAuthStore } from '@/stores/auth'

const auth = useAuthStore()
const check = () => auth.checkSession()
const reload = () => window.location.reload()

onMounted(() => {
  window.addEventListener('storage', check)
  window.addEventListener('focus', check)
  window.addEventListener('pageshow', check)
  document.addEventListener('visibilitychange', check)
  check()
})
onBeforeUnmount(() => {
  window.removeEventListener('storage', check)
  window.removeEventListener('focus', check)
  window.removeEventListener('pageshow', check)
  document.removeEventListener('visibilitychange', check)
})
</script>
