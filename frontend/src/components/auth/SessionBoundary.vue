<template>
  <main v-if="auth.sessionChanged" class="flex min-h-screen flex-col items-center justify-center gap-4 p-6 text-center">
    <p role="status">{{ $t(failed ? 'gacha.share.recoveryFailed' : auth.invalidStartup ? 'gacha.share.invalidSession' : 'gacha.share.accountChanged') }}</p>
    <button type="button" class="btn btn-primary" :disabled="recovering" @click="reload">{{ $t(auth.invalidStartup ? 'gacha.share.recover' : 'common.refresh') }}</button>
  </main>
  <slot v-else />
</template>

<script setup lang="ts">
import { onBeforeUnmount, onMounted, ref } from 'vue'
import { useAuthStore } from '@/stores/auth'

const auth = useAuthStore()
const check = () => auth.checkSession()
const recovering = ref(false)
const failed = ref(false)
async function reload() {
  if (recovering.value) return
  recovering.value = true
  try {
    await auth.recoverSession()
    // Never replay a callback, a pending bind or a redirect carrying its parameters.
    const path = window.location.pathname
    const safe = !auth.invalidStartup && (path === '/gacha' || path === '/redeem')
    window.location.replace(safe ? path : '/login')
  } catch {
    failed.value = true
    recovering.value = false
  }
}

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
