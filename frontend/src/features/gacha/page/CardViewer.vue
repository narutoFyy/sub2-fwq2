<template>
  <Teleport to="body">
    <div class="viewer" role="dialog" aria-modal="true" :aria-label="localizedCardName(card, locale)" @click.self="close">
      <UrReveal
        v-if="revealing"
        :back-url="CARD_BACK_URL"
        :front-url="cardImageUrl(card.id)"
        :get-target-rect="targetRect"
        @revealed="cardHidden = false"
        @done="onRevealDone"
      />
      <div ref="cardEl" class="viewer__card" :class="{ 'is-hidden': cardHidden }">
        <HoloCard :card="card" />
      </div>
      <div class="viewer__info" :class="{ 'is-hidden': revealing }">
        <p class="viewer__meta">
          <span :class="`rarity rarity--${card.rarity}`">{{ card.rarity }}</span>
          {{ t(`gacha.rarity.${card.rarity}`) }} · No.{{ card.id }}
        </p>
        <h2 class="viewer__name">{{ localizedCardName(card, locale) }}</h2>
        <p v-if="locale.startsWith('zh')" class="viewer__en">{{ card.en }}</p>
        <p v-if="note" class="viewer__note">{{ note }}</p>
        <button type="button" class="viewer__close" @click="close">{{ closeLabel || t('common.close') }}</button>
      </div>
    </div>
  </Teleport>
</template>

<script setup lang="ts">
import { onBeforeUnmount, onMounted, ref } from 'vue'
import { useI18n } from 'vue-i18n'
import HoloCard from '../components/HoloCard.vue'
import UrReveal from '../components/UrReveal.vue'
import { localizedCardName, CARD_BACK_URL, cardImageUrl, type GachaCard } from '../catalog'
import './gacha.css'

const props = defineProps<{
  card: GachaCard
  /** 打开时先放 UR 抽中演出 */
  playUr?: boolean
  note?: string
  closeLabel?: string
}>()

const emit = defineEmits<{ (e: 'close'): void; (e: 'revealed'): void }>()
const { t, locale } = useI18n()

const cardEl = ref<HTMLElement | null>(null)
const revealing = ref(!!props.playUr)
const cardHidden = ref(!!props.playUr)
const targetRect = () => cardEl.value?.getBoundingClientRect() ?? null

function onRevealDone() {
  revealing.value = false
  cardHidden.value = false
  emit('revealed')
}

function close() {
  if (revealing.value) return
  emit('close')
}

function onKey(event: KeyboardEvent) {
  if (event.key === 'Escape') close()
}

onMounted(() => window.addEventListener('keydown', onKey))
onBeforeUnmount(() => window.removeEventListener('keydown', onKey))
</script>

<style scoped>
.viewer {
  position: fixed;
  inset: 0;
  z-index: 60;
  display: flex;
  flex-direction: column;
  align-items: center;
  justify-content: center;
  gap: 22px;
  padding: 24px 16px;
  background: rgba(6, 6, 8, 0.9);
  color: #ece7dd;
  animation: viewer-in 0.24s ease-out;
}

.viewer__card {
  width: min(360px, 74vw, calc((100dvh - 260px) * 5 / 7));
}

.viewer__card.is-hidden,
.viewer__info.is-hidden {
  visibility: hidden;
}

.viewer__info {
  display: grid;
  justify-items: center;
  gap: 4px;
  text-align: center;
}

.viewer__meta {
  display: flex;
  align-items: center;
  gap: 8px;
  font-size: 13px;
  color: #a8a298;
  font-variant-numeric: tabular-nums;
}

.viewer__name {
  font-size: 22px;
  font-weight: 600;
  letter-spacing: 0.04em;
}

.viewer__en {
  font-size: 12px;
  color: #8a857c;
}

.viewer__note {
  margin-top: 6px;
  max-width: 340px;
  font-size: 14px;
  color: #e6d7b4;
}

.viewer__close {
  margin-top: 12px;
  min-height: 38px;
  padding: 0 22px;
  border-radius: 999px;
  border: 1px solid rgba(255, 255, 255, 0.16);
  color: #ece7dd;
  font-size: 14px;
  transition: background-color 0.15s ease;
}

.viewer__close:hover {
  background: rgba(255, 255, 255, 0.08);
}

@keyframes viewer-in {
  from {
    opacity: 0;
  }
}
</style>
