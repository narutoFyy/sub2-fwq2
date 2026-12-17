<template>
  <main class="lab">
    <header class="lab__head">
      <p class="lab__meta">{{ current.rarity }} · {{ RARITY_LABEL[current.rarity] }} · {{ current.id }} / 050</p>
      <h1 class="lab__title">{{ current.cn }}</h1>
      <p class="lab__en">{{ current.en }}</p>
    </header>

    <UrReveal
      v-if="revealing"
      :back-url="CARD_BACK_URL"
      :front-url="cardImageUrl(current.id)"
      :get-target-rect="targetRect"
      @revealed="cardHidden = false"
      @done="revealing = false"
    />

    <section class="lab__stage">
      <div ref="cardEl" class="lab__card" :class="{ 'is-hidden': cardHidden }">
        <HoloCard v-model:flipped="flipped" :card="current" :effects="effects" />
      </div>
    </section>

    <nav class="lab__controls" aria-label="切换卡牌">
      <div class="lab__tiers">
        <button
          v-for="rarity in RARITIES"
          :key="rarity"
          type="button"
          :aria-pressed="current.rarity === rarity"
          @click="pickTier(rarity)"
        >
          {{ rarity }}
        </button>
      </div>
      <div class="lab__row">
        <button type="button" @click="step(-1)">上一张</button>
        <button type="button" @click="step(1)">下一张</button>
        <button type="button" @click="flipped = !flipped">{{ flipped ? '看正面' : '看背面' }}</button>
        <button type="button" :aria-pressed="!effects" @click="effects = !effects">
          {{ effects ? '对比原画' : '打开反光' }}
        </button>
        <button v-if="current.rarity === 'UR'" type="button" :disabled="revealing" @click="playReveal">
          播放抽中演出
        </button>
      </div>
      <p class="lab__hint">鼠标在卡上移动看反光，点卡片翻面；手机上按住拖动。键盘 ← → 换卡，F 翻面。</p>
    </nav>
  </main>
</template>

<script setup lang="ts">
import { computed, onBeforeUnmount, onMounted, ref } from 'vue'
import HoloCard from '@/features/gacha/components/HoloCard.vue'
import UrReveal from '@/features/gacha/components/UrReveal.vue'
import { CARD_BACK_URL, GACHA_CARDS, RARITY_LABEL, cardImageUrl, type GachaRarity } from '@/features/gacha/catalog'

// 仅开发环境的预览页：调卡面效果用，不进正式路由
const RARITIES: GachaRarity[] = ['N', 'R', 'SR', 'SSR', 'UR']

const index = ref(GACHA_CARDS.findIndex((card) => card.id === '050'))
const flipped = ref(false)
const effects = ref(true)
const current = computed(() => GACHA_CARDS[index.value])

// UR 抽中演出（WebGL 全屏）：演出期间先藏起 HoloCard，卡面烧穿过半时再露出来接管
const revealing = ref(false)
const cardHidden = ref(false)
const cardEl = ref<HTMLElement | null>(null)
const targetRect = () => cardEl.value?.getBoundingClientRect() ?? null
function playReveal() {
  if (revealing.value) return
  flipped.value = false
  cardHidden.value = true
  revealing.value = true
}

function step(delta: number) {
  index.value = (index.value + delta + GACHA_CARDS.length) % GACHA_CARDS.length
}

function pickTier(rarity: GachaRarity) {
  const first = GACHA_CARDS.findIndex((card) => card.rarity === rarity)
  if (current.value.rarity !== rarity) index.value = first
  else step(1)
}

function onKey(event: KeyboardEvent) {
  if (event.metaKey || event.ctrlKey || event.altKey) return
  if (event.key === 'ArrowLeft') step(-1)
  else if (event.key === 'ArrowRight') step(1)
  else if (event.key.toLowerCase() === 'f') flipped.value = !flipped.value
}

onMounted(() => window.addEventListener('keydown', onKey))
onBeforeUnmount(() => {
  window.removeEventListener('keydown', onKey)
})
</script>

<style scoped>
.lab {
  min-height: 100dvh;
  display: grid;
  grid-template-rows: auto 1fr auto;
  justify-items: center;
  gap: 20px;
  padding: 28px 16px 32px;
  background: #0b0b0e;
  color: #e9e5dc;
}

.lab__head {
  text-align: center;
}

.lab__meta {
  font-size: 13px;
  color: #a7a299;
  font-variant-numeric: tabular-nums;
}

.lab__title {
  margin-top: 6px;
  font-size: 26px;
  font-weight: 600;
  letter-spacing: 0.06em;
}

.lab__en {
  margin-top: 2px;
  font-size: 13px;
  color: #8f8a82;
}

.lab__stage {
  display: grid;
  place-items: center;
  width: 100%;
}

.lab__card {
  position: relative;
  width: min(400px, 78vw, calc((100dvh - 300px) * 5 / 7));
}

.lab__card.is-hidden {
  visibility: hidden;
}

.lab__controls {
  display: grid;
  justify-items: center;
  gap: 14px;
}

.lab__tiers,
.lab__row {
  display: flex;
  flex-wrap: wrap;
  justify-content: center;
  gap: 8px;
}

.lab button {
  min-height: 38px;
  padding: 0 14px;
  border-radius: 8px;
  border: 1px solid #2c2b30;
  background: #151518;
  color: #d9d4ca;
  font-size: 14px;
}

.lab button:hover {
  border-color: #4a463f;
  color: #fff;
}

.lab button[aria-pressed='true'] {
  border-color: #b99a5b;
  color: #f0d79c;
}

.lab__hint {
  font-size: 12px;
  color: #8f8a82;
  text-align: center;
}
</style>
