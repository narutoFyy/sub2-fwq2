<script setup lang="ts">
import { computed, defineAsyncComponent, nextTick, onMounted, onUnmounted, ref, watch } from 'vue'
import { useRoute } from 'vue-router'
import { useI18n } from 'vue-i18n'
import { useAuthStore } from '@/stores/auth'
import { useAppStore } from '@/stores/app'
import { useAnnouncementStore } from '@/stores/announcements'
import { useGuideStore } from '@/features/onboarding/guideStore'

const Drawer = defineAsyncComponent(() => import('@/features/assistant/AssistantDrawer.vue'))
const emit = defineEmits<{ opened: [value: boolean] }>()
const auth = useAuthStore(),
  app = useAppStore(),
  guide = useGuideStore(),
  announcements = useAnnouncementStore()
const route = useRoute()
const { locale } = useI18n()
const launcher = ref<HTMLButtonElement>()
const panel = ref<{ requestClose: () => void }>()
const open = ref(false),
  blocked = ref(false)
const eligible = computed(
  () =>
    auth.user?.role === 'user' &&
    !auth.isSimpleMode &&
    !app.backendModeEnabled &&
    app.cachedPublicSettings?.assistant_enabled === true &&
    /^\/(dashboard|keys|usage|redeem|profile|orders|subscriptions|purchase|affiliate|activities|available-channels|reset-radar|batch-image|monitor)$/.test(
      route.path
    )
)
const visible = computed(
  () => eligible.value && !guide.active && !announcements.currentPopup && !app.mobileOpen && !blocked.value
)
function check() {
  blocked.value = !!document.querySelector(
    'body.driver-active,.driver-overlay,body.modal-open,.og-invite,.og-fly,.og-home-tip,.og-pill,.og-card,.popup-fade-leave-active'
  )
}
function close() {
  open.value = false
  void nextTick(() => launcher.value?.focus({ preventScroll: true }))
}
function toggle() {
  check()
  if (open.value) {
    panel.value?.requestClose()
    return
  }
  if (visible.value) open.value = true
}
function shortcut(e: KeyboardEvent) {
  if ((e.ctrlKey || e.metaKey) && !e.altKey && e.key.toLowerCase() === 'j' && visible.value) {
    e.preventDefault()
    toggle()
  }
}
let observer: MutationObserver | undefined
onMounted(() => {
  document.addEventListener('keydown', shortcut)
  observer = new MutationObserver(check)
  watch(
    eligible,
    (on) => {
      observer?.disconnect()
      if (on) {
        check()
        observer?.observe(document.body, {
          attributes: true,
          attributeFilter: ['class'],
          childList: true,
          subtree: true
        })
      }
    },
    { immediate: true }
  )
})
watch(
  [visible, () => auth.user?.id, () => route.fullPath],
  () => {
    open.value = false
  },
  { flush: 'sync' }
)
watch(open, (v) => emit('opened', v))
onUnmounted(() => {
  emit('opened', false)
  observer?.disconnect()
  document.removeEventListener('keydown', shortcut)
})
</script>
<template>
  <button
    v-if="visible && !open"
    ref="launcher"
    type="button"
    aria-keyshortcuts="Meta+J Control+J"
    class="fixed bottom-5 right-5 z-30 flex h-10 items-center gap-2 rounded-full border border-zinc-200 bg-white px-3 text-[13px] font-medium text-zinc-900 shadow-lg hover:bg-zinc-100 dark:border-zinc-700 dark:bg-zinc-900 dark:text-zinc-50 dark:hover:bg-zinc-800"
    @click="toggle"
  >
    <svg width="18" height="18" viewBox="0 0 24 24" aria-hidden="true">
      <path
        d="M4.2 14.6c-.9-3.9 2.2-7.9 7-8.9 4.7-1 8.6 1.4 8.9 5.1.3 3.9-2.6 7.2-7.4 7.9-4.1.6-7.7-.9-8.5-4.1Z"
        fill="currentColor"
      />
      <ellipse cx="17.6" cy="6" rx="2.5" ry="1.9" fill="#be123c" />
    </svg>
    {{ locale.startsWith('zh') ? '助理' : 'Assistant'
    }}<kbd class="hidden rounded border border-zinc-500/30 px-1 text-xs sm:inline">⌘J</kbd>
  </button>
  <Drawer v-if="visible && open" ref="panel" @close="close" />
</template>
