<template>
  <Teleport to="body">
    <div
      class="tb"
      :inert="blocked || undefined"
      :class="[`tb--${phase}`, { 'is-instant': instant }]"
      role="dialog"
      aria-modal="true"
      :aria-label="t('gacha.stage.ten')"
    >
      <!-- 卡包画在 PackFx 里，这里只占个位置：屏幕正中，和单抽的卡一样大 -->
      <div ref="packSlot" class="tb__pack" aria-hidden="true" />
      <p class="tb__pack-hint" :class="{ 'is-shown': phase === 'pack' && packReady && !packStarted }" aria-live="polite">
        {{ t('gacha.ten.tearPack') }}
      </p>

      <p class="tb__hint" :class="{ 'is-shown': phase === 'board' && !allFlipped }">{{ t('gacha.result.tapToFlip') }}</p>

      <ul class="tb__grid">
        <li v-for="(item, i) in items" :key="i" class="tb__slot">
          <!-- 点击和回车在捕获阶段截下来：翻牌、看大图由这里决定，全息卡只负责跟着鼠标动 -->
          <div
            :ref="(el) => (cardEls[i] = el as HTMLElement | null)"
            class="tb__card"
            :class="{ 'is-dealt': dealt, 'is-hidden': item.hidden }"
            :style="cardStyle(item, i)"
            @click.capture.stop="onCardClick(i)"
            @keydown.capture="onCardKey($event, i)"
          >
            <HoloCard
              style="touch-action: pan-y pinch-zoom"
              :card="item.card"
              :flipped="!item.flipped"
              :interactive="phase === 'board'"
              :idle="item.flipped && item.tier >= 2"
              :effects="item.flipped && (finePointer || item.tier >= 2)"
            />
          </div>
          <p class="tb__label" :class="{ 'is-shown': item.flipped }">
            <span :class="`rarity rarity--${item.record.rarity}`">{{ item.record.rarity }}</span>
            <span class="tb__reward">{{ rewardText(item.record) }}</span>
          </p>
        </li>
      </ul>

      <div class="tb__foot" :class="{ 'is-shown': phase === 'board', 'is-complete': allFlipped }">
        <div class="tb__sum" :class="{ 'is-shown': allFlipped }">
          <p class="tb__total">{{ t('gacha.result.total', { amount: formatReward(totalReward) }) }}</p>
          <p class="tb__breakdown">{{ breakdown }}</p>
        </div>
        <div class="tb__actions">
          <button
            v-if="!allFlipped"
            type="button"
            class="g-btn g-btn--primary"
            :disabled="autoFlipping || phase !== 'board'"
            @click="revealAll"
          >
            {{ t('gacha.result.revealAll') }}
          </button>
          <template v-else>
            <button type="button" class="g-btn" @click="emit('share', $event)">{{ t('gacha.share.open') }}</button>
            <button type="button" class="g-btn" @click="emit('close')">{{ t('gacha.result.close') }}</button>
            <button v-if="canAgain" type="button" class="g-btn g-btn--primary" @click="emit('again')">
              {{ t('gacha.result.tenAgain') }}
            </button>
          </template>
        </div>
      </div>

      <button v-if="phase === 'pack'" type="button" class="tb__skip" @click="skipToResults">
        {{ t('gacha.ten.skip') }}
      </button>

      <PackFx
        v-if="packAlive"
        ref="packFx"
        :tier="bestTier"
        :get-target-rect="packRect"
        @ready="packReady = true"
        @start="packStarted = true"
        @opened="onPackOpened"
        @done="packAlive = false"
      />
      <CardFx ref="cardFx" :back-url="CARD_BACK_URL" :get-target-rect="activeRect" />

      <CardViewer
        v-if="viewing !== null"
        :card="items[viewing].card"
        :play-ur="viewingUr"
        :note="noteFor(items[viewing].record)"
        @revealed="onUrRevealed"
        @close="closeViewer"
      />
    </div>
  </Teleport>
</template>

<script setup lang="ts">
// 十连：撕开卡包 → 十张牌从包里飞出来平铺 → 自己点着翻。
//
// 翻开后的牌就是全息卡，跟着鼠标转、反光（手机上按住拖动）。
// N、R 点一下直接翻；SR 以上点了先在原位蓄力、光色升一档，再从卡心烧穿；UR 放大进查看页播完整演出。
// “全部翻开”从低到高依次翻，好卡前停一下，最好的一张最后翻。
import { computed, nextTick, onBeforeUnmount, onMounted, reactive, ref } from 'vue'
import { useI18n } from 'vue-i18n'
import HoloCard from '../components/HoloCard.vue'
import PackFx from '../fx/PackFx.vue'
import CardFx from '../fx/CardFx.vue'
import CardViewer from './CardViewer.vue'
import { CARD_BACK_URL, cardImageUrl, type GachaCard } from '../catalog'
import { RARITY_TIER } from '../fx/glkit'
import { cardById, formatReward } from '../useGacha'
import { canAnimate } from '@/features/motion/env'
import type { GachaDrawRecord } from '@/api/gacha'
import './gacha.css'

const props = defineProps<{
  cards: GachaDrawRecord[]
  totalReward: number
  canAgain: boolean
  blocked?: boolean
}>()

const emit = defineEmits<{ (e: 'share', event: MouseEvent): void; (e: 'close'): void; (e: 'again'): void }>()
const { t } = useI18n()

interface Item {
  record: GachaDrawRecord
  card: GachaCard
  tier: number
  flipped: boolean
  hidden: boolean
  fromX: number
  fromY: number
  fromS: number
  fromR: number
}

type Phase = 'pack' | 'board'

const items = reactive<Item[]>(
  props.cards.map((record) => ({
    record,
    card: cardById(record.card_id),
    tier: RARITY_TIER[record.rarity] ?? 0,
    flipped: false,
    hidden: false,
    fromX: 0,
    fromY: 0,
    fromS: 1,
    fromR: 0
  }))
)

const animate = canAnimate()
const finePointer = typeof window !== 'undefined' && (window.matchMedia?.('(pointer: fine)').matches ?? false)
const phase = ref<Phase>(animate ? 'pack' : 'board')
const instant = ref(!animate)
const dealt = ref(!animate)
const packAlive = ref(animate)
const packReady = ref(false)
const packStarted = ref(false)
const packSlot = ref<HTMLElement | null>(null)
const packFx = ref<InstanceType<typeof PackFx> | null>(null)
const cardFx = ref<InstanceType<typeof CardFx> | null>(null)
const cardEls: Array<HTMLElement | null> = []
const autoFlipping = ref(false)
const revealing = ref(false)
const viewing = ref<number | null>(null)
const viewingUr = ref(false)
const timers: number[] = []
let activeIndex = -1
let viewerClosed: (() => void) | null = null
let disposed = false

const bestTier = computed(() => items.reduce((m, item) => Math.max(m, item.tier), 0))
const allFlipped = computed(() => items.every((item) => item.flipped))
const packRect = () => packSlot.value?.getBoundingClientRect() ?? null
const activeRect = () => (activeIndex >= 0 ? (cardEls[activeIndex]?.getBoundingClientRect() ?? null) : null)

const breakdown = computed(() => {
  const counts = new Map<string, number>()
  items.forEach((item) => counts.set(item.record.rarity, (counts.get(item.record.rarity) ?? 0) + 1))
  return ['UR', 'SSR', 'SR', 'R', 'N']
    .filter((r) => counts.get(r))
    .map((r) => `${r} ×${counts.get(r)}`)
    .join(' · ')
})

function cardStyle(item: Item, i: number) {
  return {
    '--from-x': `${item.fromX}px`,
    '--from-y': `${item.fromY}px`,
    '--from-s': String(item.fromS),
    '--from-r': `${item.fromR}deg`,
    '--deal-delay': `${i * 55}ms`
  }
}

function rewardText(record: GachaDrawRecord) {
  if (record.ur_converted && record.reward === 0) return t('gacha.share.zeroCredit')
  if (record.rarity === 'UR' && !record.ur_converted) return t('gacha.odds.urPrize')
  return `+${formatReward(record.reward)}`
}

function noteFor(record: GachaDrawRecord) {
  if (record.rarity === 'UR') {
    if (record.ur_converted && record.reward === 0) return t('gacha.share.zeroCreditNote')
    return record.ur_converted
      ? t('gacha.result.urConverted', { amount: formatReward(record.reward) })
      : t('gacha.result.urVoucher')
  }
  return t('gacha.result.reward', { amount: formatReward(record.reward) })
}

const wait = (ms: number) => new Promise<void>((resolve) => timers.push(window.setTimeout(resolve, ms)))

// ---------- 发牌：从包口飞到各自的位置 ----------
function measureDeal() {
  const pack = packRect()
  if (!pack) return
  // 起点在包口：牌从撕开的口子里往外飞，包口以下被包身挡着
  const px = pack.left + pack.width / 2
  const py = pack.top + pack.height * 0.16
  items.forEach((item, i) => {
    const r = cardEls[i]?.getBoundingClientRect()
    if (!r || r.width === 0) return
    item.fromX = px - (r.left + r.width / 2)
    item.fromY = py - (r.top + r.height / 2)
    item.fromS = Math.min(2.2, (pack.width * 0.8) / r.width)
    item.fromR = (Math.random() - 0.5) * 10
  })
}

function onPackOpened() {
  if (phase.value !== 'pack') return
  measureDeal()
  phase.value = 'board'
  requestAnimationFrame(() => requestAnimationFrame(() => (dealt.value = true)))
}

function skipToResults() {
  packAlive.value = false
  instant.value = true
  measureDeal()
  phase.value = 'board'
  dealt.value = true
  items.forEach((item) => (item.flipped = true))
}

// ---------- 翻牌 ----------
async function reveal(i: number) {
  const item = items[i]
  if (item.flipped) return
  if (item.record.rarity === 'UR') {
    // UR 不在牌桌上翻：放大进查看页播完整演出，等用户关掉再继续
    await new Promise<void>((resolve) => {
      viewerClosed = resolve
      openViewer(i, true)
    })
    return
  }
  if (item.tier < 2 || !animate) {
    item.flipped = true
    return
  }
  // SR 以上：先在原位蓄力（光色先低一档再升上来），然后从卡心烧穿
  revealing.value = true
  activeIndex = i
  // 手机上牌桌要滚动，先把这张滚到看得见的地方（底部按钮挡住的那截不算）
  const el = cardEls[i]
  if (el) {
    const before = el.getBoundingClientRect().top
    el.scrollIntoView({ block: 'nearest', behavior: 'smooth' })
    await wait(30)
    if (Math.abs(el.getBoundingClientRect().top - before) > 1) await wait(380)
  }
  const fx = cardFx.value
  const drawing = fx ? await fx.tease(item.tier - 1) : false
  if (drawing) {
    requestAnimationFrame(() => {
      if (activeIndex === i && !item.flipped) item.hidden = true
    })
  }
  await wait(item.tier >= 3 ? 650 : 480)
  if (drawing && !disposed) void fx?.tease(item.tier)
  await wait(item.tier >= 3 ? 800 : 520)
  if (disposed) return
  // 底下的全息卡趁着被盖住时翻过来，烧完正好露出正面
  item.flipped = true
  if (drawing) await fx?.burn(cardImageUrl(item.card.id), item.tier)
  item.hidden = false
  revealing.value = false
}

function onCardClick(i: number) {
  if (phase.value !== 'board' || autoFlipping.value || revealing.value) return
  const item = items[i]
  if (item.flipped) openViewer(i, false)
  else void reveal(i)
}

function onCardKey(e: KeyboardEvent, i: number) {
  if (e.key !== 'Enter' && e.key !== ' ') return
  e.preventDefault()
  e.stopPropagation()
  onCardClick(i)
}

async function revealAll() {
  if (autoFlipping.value || revealing.value) return
  autoFlipping.value = true
  const order = items
    .map((item, i) => ({ i, tier: item.tier }))
    .filter(({ i }) => !items[i].flipped)
    .sort((a, b) => a.tier - b.tier || a.i - b.i)
  for (let k = 0; k < order.length; k++) {
    if (disposed) return
    const { i, tier } = order[k]
    if (tier >= 2) {
      await wait(k === order.length - 1 ? 520 : 320)
      await reveal(i)
    } else {
      items[i].flipped = true
      await wait(140)
    }
  }
  autoFlipping.value = false
}

// ---------- 大图 ----------
function openViewer(i: number, playUr: boolean) {
  viewingUr.value = playUr
  viewing.value = i
}

function onUrRevealed() {
  if (viewing.value !== null) items[viewing.value].flipped = true
}

function closeViewer() {
  if (viewing.value !== null && viewingUr.value) items[viewing.value].flipped = true
  viewing.value = null
  viewingUr.value = false
  if (viewerClosed) {
    const resume = viewerClosed
    viewerClosed = null
    resume()
  }
}

function onKeydown(e: KeyboardEvent) {
  if (props.blocked || viewing.value !== null) return
  if (phase.value === 'pack' && (e.key === ' ' || e.key === 'Enter')) {
    e.preventDefault()
    packFx.value?.tear()
  }
}

let prevOverflow = ''
onMounted(async () => {
  prevOverflow = document.documentElement.style.overflow
  document.documentElement.style.overflow = 'hidden'
  window.addEventListener('keydown', onKeydown)
  if (!animate) {
    await nextTick()
    measureDeal()
  }
})

onBeforeUnmount(() => {
  disposed = true
  timers.forEach((id) => window.clearTimeout(id))
  window.removeEventListener('keydown', onKeydown)
  document.documentElement.style.overflow = prevOverflow
  if (viewerClosed) viewerClosed()
})
</script>

<style scoped>
.tb {
  --card-w: min(300px, 66vw, calc((100dvh - 260px) * 5 / 7));
  position: fixed;
  inset: 0;
  z-index: 45;
  display: flex;
  flex-direction: column;
  align-items: center;
  justify-content: flex-start;
  gap: 18px;
  padding: 20px 12px 28px;
  overflow-x: hidden;
  overflow-y: auto;
  background: radial-gradient(120% 90% at 50% 45%, #121216 0%, #070709 70%);
  color: #ece7dd;
  animation: tb-in 0.35s ease-out;
}

.tb--pack {
  overflow: hidden;
}

.tb__pack {
  position: absolute;
  top: 50%;
  left: 50%;
  width: var(--card-w);
  aspect-ratio: 5 / 7;
  transform: translate(-50%, -50%);
  pointer-events: none;
}

.tb__pack-hint {
  position: absolute;
  top: calc(50% + var(--card-w) * 0.79 + 14px);
  left: 0;
  right: 0;
  z-index: 3;
  text-align: center;
  font-size: 13px;
  color: #8f8a82;
  opacity: 0;
  transition: opacity 0.3s ease;
  pointer-events: none;
}

.tb__pack-hint.is-shown {
  opacity: 1;
}

.tb__hint {
  /* 上下 auto 外边距：放得下时居中，放不下时从顶部开始、可以滚动 */
  margin-top: auto;
  min-height: 20px;
  font-size: 13px;
  color: #8f8a82;
  opacity: 0;
  transition: opacity 0.3s ease;
}

.tb__hint.is-shown {
  opacity: 1;
}

.tb__grid {
  display: grid;
  grid-template-columns: repeat(5, minmax(0, 1fr));
  gap: 18px 16px;
  width: min(940px, 100%, calc((100dvh - 250px) / 2 * 5 / 7 * 5 + 64px));
}

@media (max-width: 640px) {
  .tb__grid {
    grid-template-columns: repeat(3, minmax(0, 1fr));
    gap: 12px 10px;
    width: min(420px, 100%);
  }

  /* 最后一张（必出 SR 以上）单独居中 */
  .tb__slot:last-child {
    grid-column: 2;
  }

  .tb {
    scroll-padding-bottom: 160px;
  }

  /* 翻牌时保留快捷按钮，揭晓后让汇总紧跟最后一张卡，避免遮住奖励。 */
  .tb__foot {
    width: 100%;
    padding-bottom: env(safe-area-inset-bottom);
  }

  .tb__foot:not(.is-complete) {
    position: sticky;
    bottom: -28px;
    z-index: 1;
    width: calc(100% + 24px);
    padding: 22px 12px calc(28px + env(safe-area-inset-bottom));
    background: linear-gradient(to top, #070709 62%, rgba(7, 7, 9, 0));
  }
}

.tb__slot {
  display: grid;
  grid-template-columns: minmax(0, 1fr);
  gap: 8px;
  min-width: 0;
}

/* 发牌前停在包口（被包身挡着），发牌时飞到自己的位置 */
.tb__card {
  position: relative;
  opacity: 0;
  transform: translate(var(--from-x), var(--from-y)) scale(var(--from-s)) rotate(var(--from-r));
  -webkit-tap-highlight-color: transparent;
}

.tb__card.is-dealt {
  opacity: 1;
  transform: none;
  transition:
    transform 0.72s cubic-bezier(0.2, 0.85, 0.25, 1.04) var(--deal-delay),
    opacity 0.18s ease var(--deal-delay);
}

.tb.is-instant .tb__card {
  transition: none;
}

.tb__card.is-hidden {
  visibility: hidden;
}

.tb__label {
  display: flex;
  flex-wrap: wrap;
  align-items: center;
  justify-content: center;
  gap: 2px 6px;
  min-height: 20px;
  font-size: 12px;
  color: #cfc8bb;
  font-variant-numeric: tabular-nums;
  opacity: 0;
  transform: translateY(-4px);
  transition:
    opacity 0.3s ease 0.3s,
    transform 0.3s ease 0.3s;
}

.tb__label.is-shown {
  opacity: 1;
  transform: none;
}

.tb__reward {
  overflow-wrap: anywhere;
  text-align: center;
}

.tb__foot {
  margin-bottom: auto;
  display: grid;
  justify-items: center;
  gap: 12px;
  opacity: 0;
  transition: opacity 0.4s ease 0.5s;
}

.tb__foot.is-shown {
  opacity: 1;
}

.tb__sum {
  display: grid;
  justify-items: center;
  gap: 2px;
  min-height: 42px;
  opacity: 0;
  transition: opacity 0.4s ease;
}

.tb__sum.is-shown {
  opacity: 1;
}

.tb__total {
  font-size: 16px;
  font-weight: 600;
  color: #efe3c4;
  font-variant-numeric: tabular-nums;
}

.tb__breakdown {
  font-size: 12px;
  color: #8f8a82;
  font-variant-numeric: tabular-nums;
}

.tb__actions {
  display: flex;
  flex-wrap: wrap;
  justify-content: center;
  gap: 10px;
}

.tb__skip {
  position: fixed;
  top: max(14px, env(safe-area-inset-top));
  right: 14px;
  z-index: 3;
  padding: 8px 10px;
  font-size: 13px;
  color: rgba(236, 231, 221, 0.5);
  transition: color 0.15s ease;
}

.tb__skip:hover {
  color: rgba(236, 231, 221, 0.85);
}

@keyframes tb-in {
  from {
    opacity: 0;
  }
}

@media (prefers-reduced-motion: reduce) {
  .tb,
  .tb__card,
  .tb__label {
    animation: none;
    transition: none;
  }
}
</style>
