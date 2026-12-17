<template>
  <div v-if="status?.enabled" class="gacha-entry">
    <router-link
      to="/gacha"
      class="gacha-entry__link"
      :title="t('gacha.entry.label')"
      :aria-label="t('gacha.entry.label')"
      @click="dismiss"
    >
      <img :src="CARD_BACK_THUMB_URL" alt="" class="gacha-entry__card" draggable="false" />
      <span v-if="hasFree" class="gacha-entry__dot" aria-hidden="true" />
    </router-link>

    <Transition name="gacha-bubble">
      <div v-if="showBubble" class="gacha-entry__bubble" role="status">
        <router-link to="/gacha" class="gacha-entry__bubble-text" @click="dismiss">
          <strong>{{ t('gacha.entry.bubble') }}</strong>
          <span>{{ t('gacha.entry.bubbleSub') }}</span>
        </router-link>
        <button type="button" class="gacha-entry__close" :aria-label="t('gacha.entry.close')" @click="dismiss">
          <svg viewBox="0 0 16 16" width="12" height="12" aria-hidden="true">
            <path d="M4 4l8 8M12 4l-8 8" stroke="currentColor" stroke-width="1.6" stroke-linecap="round" />
          </svg>
        </button>
      </div>
    </Transition>
  </div>
</template>

<script setup lang="ts">
// 顶部栏的抽卡入口：一张小卡背。没关过“上线啦”气泡的用户会看到气泡，关掉后记在账号上，换设备也不再出现。
import { computed, onMounted, ref, watch } from 'vue'
import { useAuthStore } from '@/stores/auth'
import { useI18n } from 'vue-i18n'
import { CARD_BACK_THUMB_URL } from '../catalog'
import { useGachaApi, useGachaStatus } from '../useGacha'

const { t } = useI18n()
const api = useGachaApi()
const { status, load, patch } = useGachaStatus(api)
const dismissedLocally = ref(false)

const showBubble = computed(() => !!status.value?.enabled && !status.value.intro_dismissed && !dismissedLocally.value)
const hasFree = computed(() => {
  const s = status.value
  return !!s && s.free_eligible && !s.free_drawn_today && !s.free_budget_exhausted
})

function dismiss() {
  if (!showBubble.value) return
  dismissedLocally.value = true
  patch({ intro_dismissed: true })
  api.dismissIntro().catch(() => undefined)
}

onMounted(() => {
  void load()
})

// 退出后换个账号登录：丢掉上一个账号的抽卡状态，重新拉
const authStore = useAuthStore()
watch(
  () => authStore.user?.id ?? null,
  (id, prev) => {
    if (id === prev) return
    dismissedLocally.value = false
    if (id) void load(true)
  }
)
</script>

<style scoped>
.gacha-entry {
  position: relative;
  display: flex;
  align-items: center;
}

.gacha-entry__link {
  position: relative;
  display: grid;
  place-items: center;
  width: 36px;
  height: 36px;
  border-radius: 10px;
  transition: background-color 0.15s ease;
}

.gacha-entry__link:hover {
  background: rgba(17, 24, 39, 0.05);
}

:global(.dark) .gacha-entry__link:hover {
  background: rgba(255, 255, 255, 0.07);
}

/* 卡背本身是深色，加一圈细金边，深色顶部栏上也认得出是张卡 */
.gacha-entry__card {
  width: 20px;
  height: 28px;
  border-radius: 3px;
  object-fit: cover;
  box-shadow:
    0 1px 3px rgba(0, 0, 0, 0.28),
    0 0 0 1px rgba(201, 164, 92, 0.6);
  transform: rotate(-8deg);
  transition: transform 0.2s ease;
}

.gacha-entry__link:hover .gacha-entry__card {
  transform: rotate(0deg) translateY(-1px);
}

.gacha-entry__dot {
  position: absolute;
  top: 3px;
  right: 5px;
  width: 7px;
  height: 7px;
  border-radius: 50%;
  background: #e5484d;
  box-shadow: 0 0 0 2px #fff;
}

:global(.dark) .gacha-entry__dot {
  box-shadow: 0 0 0 2px #18181b;
}

.gacha-entry__bubble {
  position: absolute;
  top: calc(100% + 10px);
  right: -6px;
  z-index: 40;
  display: flex;
  align-items: flex-start;
  gap: 4px;
  width: max-content;
  max-width: min(260px, calc(100vw - 24px));
  padding: 10px 8px 10px 14px;
  border-radius: 12px;
  background: #16161a;
  color: #ece7dd;
  box-shadow: 0 10px 30px rgba(0, 0, 0, 0.22);
}

/* 小三角对准卡背图标 */
.gacha-entry__bubble::before {
  content: '';
  position: absolute;
  top: -5px;
  right: 19px;
  width: 10px;
  height: 10px;
  border-radius: 2px;
  background: inherit;
  transform: rotate(45deg);
}

.gacha-entry__bubble-text {
  display: grid;
  gap: 2px;
  font-size: 13px;
  line-height: 1.35;
}

.gacha-entry__bubble-text strong {
  font-weight: 600;
}

.gacha-entry__bubble-text span {
  font-size: 12px;
  color: #a39d93;
}

.gacha-entry__close {
  display: grid;
  place-items: center;
  width: 22px;
  height: 22px;
  flex-shrink: 0;
  border-radius: 6px;
  color: #8f8a82;
  transition:
    background-color 0.15s ease,
    color 0.15s ease;
}

.gacha-entry__close:hover {
  background: rgba(255, 255, 255, 0.08);
  color: #ece7dd;
}

.gacha-bubble-enter-active {
  transition:
    opacity 0.3s ease 0.6s,
    transform 0.3s ease 0.6s;
}

.gacha-bubble-leave-active {
  transition:
    opacity 0.15s ease,
    transform 0.15s ease;
}

.gacha-bubble-enter-from,
.gacha-bubble-leave-to {
  opacity: 0;
  transform: translateY(-4px);
}
</style>
