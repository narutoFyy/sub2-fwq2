<template>
  <main v-if="auth.sessionChanged" class="flex min-h-screen flex-col items-center justify-center gap-4 p-6 text-center">
    <p role="status">{{ $t(message) }}</p>
    <button type="button" class="btn btn-primary" :disabled="recovering" @click="reload">{{ $t(action) }}</button>
  </main>
  <slot v-else />
</template>

<script setup lang="ts">
import { computed, onBeforeUnmount, onMounted, ref } from 'vue'
import { useAuthStore } from '@/stores/auth'
import { listenForSignout } from '@/api/session'

const auth = useAuthStore()
const check = () => auth.checkSession()
const recovering = ref(false)
const failed = ref(false)
const message = computed(() => {
  if (auth.cleanupFailed) return 'gacha.share.cleanupFailed'
  if (failed.value) return 'gacha.share.recoveryFailed'
  return auth.invalidStartup ? 'gacha.share.invalidSession' : 'gacha.share.accountChanged'
})
const action = computed(() => {
  if (auth.cleanupFailed) return 'gacha.share.retryCleanup'
  return auth.invalidStartup ? 'gacha.share.recover' : 'common.refresh'
})
async function reload() {
  if (recovering.value) return
  recovering.value = true
  try {
    await auth.recoverSession()
    // Never replay a callback, a pending bind or a redirect carrying its parameters.
    const path = window.location.pathname
    const safe = !auth.invalidStartup && !auth.cleanupFailed && (path === '/gacha' || path === '/redeem')
    window.location.replace(safe ? path : '/login')
  } catch {
    failed.value = true
    recovering.value = false
  }
}

let stopListening: (() => void) | undefined
onMounted(() => {
  stopListening = listenForSignout(auth.receiveSignout)
  window.addEventListener('storage', check)
  window.addEventListener('focus', check)
  window.addEventListener('pageshow', check)
  document.addEventListener('visibilitychange', check)
  check()
})
onBeforeUnmount(() => {
  stopListening?.()
  window.removeEventListener('storage', check)
  window.removeEventListener('focus', check)
  window.removeEventListener('pageshow', check)
  document.removeEventListener('visibilitychange', check)
})
</script>
