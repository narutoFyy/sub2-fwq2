<template>
  <div
    ref="rootEl"
    class="holo"
    :class="[`holo--${card.rarity.toLowerCase()}`, { 'is-gl': glReady, 'is-interactive': interactive }]"
    :style="{ '--tint': card.tint }"
    :tabindex="interactive ? 0 : -1"
    role="button"
    :aria-label="ariaLabel"
    :aria-pressed="showingBack"
    @pointerenter="onPointerEnter"
    @pointermove="onPointerMove"
    @pointerleave="onPointerLeave"
    @pointerdown="onPointerDown"
    @pointerup="onPointerUp"
    @pointercancel="onPointerCancel"
    @click="onClick"
    @keydown.enter.prevent="toggleFlip"
    @keydown.space.prevent="toggleFlip"
  >
    <div class="holo__stage">
      <div class="holo__glow" aria-hidden="true" />
      <div class="holo__shadow" aria-hidden="true" />
      <div class="holo__body">
        <div ref="frontEl" class="holo__face holo__face--front">
          <img class="holo__art" :src="frontUrl" alt="" draggable="false" decoding="async" />
          <span class="holo__sheen" aria-hidden="true" />
        </div>
        <span
          v-for="layer in EDGE_LAYERS"
          :key="layer"
          class="holo__edge"
          :style="{ '--layer': layer }"
          aria-hidden="true"
        />
        <div ref="backEl" class="holo__face holo__face--back">
          <img class="holo__art" :src="CARD_BACK_URL" alt="" draggable="false" decoding="async" />
          <span class="holo__sheen" aria-hidden="true" />
        </div>
      </div>
    </div>
  </div>
</template>

<script setup lang="ts">
import { computed, onBeforeUnmount, onMounted, ref, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import { CARD_BACK_URL, localizedCardName, cardImageUrl, type GachaCard } from '../catalog'
import { HoloRenderer, loadImage } from '../holo/renderer'
import { createSpring, isSettled, snapSpring, stepSpring } from '../holo/spring'

const { t, locale } = useI18n()
const props = withDefaults(
  defineProps<{
    card: GachaCard
    /** true 时显示卡背 */
    flipped?: boolean
    /** 关掉后不响应指针和点击，只做展示 */
    interactive?: boolean
    /** 没人碰时光线和卡片轻轻漂移 */
    idle?: boolean
    /** 关掉 WebGL 反光，只显示原画（对比用） */
    effects?: boolean
  }>(),
  { flipped: false, interactive: true, idle: true, effects: true }
)

const emit = defineEmits<{
  'update:flipped': [value: boolean]
  flip: [showingBack: boolean]
}>()

const MAX_TILT = 15
const SIN_MAX_TILT = Math.sin((MAX_TILT * Math.PI) / 180)
const REST_ENERGY = 0.38
const EDGE_LAYERS = 6
const DEG = Math.PI / 180

const rootEl = ref<HTMLElement | null>(null)
const frontEl = ref<HTMLElement | null>(null)
const backEl = ref<HTMLElement | null>(null)
const glReady = ref(false)
const showingBack = ref(props.flipped)

const frontUrl = computed(() => cardImageUrl(props.card.id))
const ariaLabel = computed(() => {
  const side = showingBack.value
    ? t('gacha.cardBack')
    : [props.card.rarity, t('gacha.rarity.' + props.card.rarity), '·', localizedCardName(props.card, locale.value)].join(' ')
  return props.interactive ? t('gacha.flipCard', { side }) : side
})

// ---------- 动画状态（不走响应式，每帧直接写 CSS 变量） ----------
const rx = createSpring(0, 170, 19)
const ry = createSpring(0, 170, 19)
const flip = createSpring(props.flipped ? 180 : 0, 95, 15)
const lift = createSpring(0, 150, 21)
const lx = createSpring(0.32, 220, 30)
const ly = createSpring(0.24, 220, 30)
const energy = createSpring(REST_ENERGY, 60, 15)
const springs = [rx, ry, flip, lift, lx, ly, energy]

let hovering = false
let pressing: { id: number; x: number; y: number; moved: boolean } | null = null
let suppressClick = false
let raf = 0
let lastTime = 0
let idleStart = 0
let inView = true
let reduceMotion = false
let disposed = false
let renderer: HoloRenderer | null = null
let activeFace: 'front' | 'back' | null = null
let resizeObserver: ResizeObserver | null = null
let intersectionObserver: IntersectionObserver | null = null

const clamp = (value: number, lo: number, hi: number) => Math.min(hi, Math.max(lo, value))
const wrapDeg = (deg: number) => ((((deg + 180) % 360) + 360) % 360) - 180

// ---------- 指针 ----------
function aim(event: PointerEvent) {
  const el = rootEl.value
  if (!el) return
  const rect = el.getBoundingClientRect()
  const u = clamp((event.clientX - rect.left) / rect.width, 0, 1)
  const v = clamp((event.clientY - rect.top) / rect.height, 0, 1)
  if (!reduceMotion) {
    ry.target = -(u * 2 - 1) * MAX_TILT
    rx.target = (v * 2 - 1) * MAX_TILT * 0.82
  }
  lx.target = u
  ly.target = v
  energy.target = 1
  lift.target = 0.16
  wake()
}

function release() {
  hovering = false
  rx.target = 0
  ry.target = 0
  lift.target = 0
  energy.target = REST_ENERGY
  idleStart = performance.now()
  wake()
}

function onPointerEnter(event: PointerEvent) {
  if (!props.interactive || event.pointerType !== 'mouse') return
  hovering = true
  aim(event)
}

function onPointerMove(event: PointerEvent) {
  if (!props.interactive) return
  if (event.pointerType === 'mouse') {
    hovering = true
    aim(event)
    return
  }
  if (pressing && pressing.id === event.pointerId) {
    if (Math.hypot(event.clientX - pressing.x, event.clientY - pressing.y) > 6) pressing.moved = true
    aim(event)
  }
}

function onPointerLeave(event: PointerEvent) {
  if (event.pointerType === 'mouse' || !pressing) release()
}

function onPointerDown(event: PointerEvent) {
  if (!props.interactive || !event.isPrimary || event.button !== 0) return
  pressing = { id: event.pointerId, x: event.clientX, y: event.clientY, moved: false }
  if (event.pointerType !== 'mouse') {
    rootEl.value?.setPointerCapture(event.pointerId)
    aim(event)
  }
  lift.target = 0.04
  wake()
}

function onPointerUp(event: PointerEvent) {
  if (!pressing || pressing.id !== event.pointerId) return
  const wasDrag = pressing.moved
  pressing = null
  if (event.pointerType === 'mouse') {
    lift.target = 0.16
    wake()
    return
  }
  if (rootEl.value?.hasPointerCapture(event.pointerId)) rootEl.value.releasePointerCapture(event.pointerId)
  if (wasDrag) suppressClick = true
  release()
}

function onPointerCancel() {
  pressing = null
  release()
}

function onClick() {
  if (suppressClick) {
    suppressClick = false
    return
  }
  if (props.interactive) toggleFlip()
}

// ---------- 翻面 ----------
function toggleFlip() {
  if (!props.interactive) return
  setFlipped(!showingBack.value, true)
}

function setFlipped(value: boolean, notify: boolean) {
  if (value === showingBack.value) return
  showingBack.value = value
  // 总是朝同一个方向转，来回翻也像真的在手里翻
  flip.target += 180
  if (reduceMotion) snapSpring(flip, flip.target)
  energy.target = Math.max(energy.target, 0.8)
  if (!hovering && !pressing) window.setTimeout(() => !hovering && !pressing && (energy.target = REST_ENERGY), 700)
  if (notify) {
    emit('update:flipped', value)
    emit('flip', value)
  }
  wake()
}

watch(
  () => props.flipped,
  (value) => setFlipped(value, false)
)

// ---------- 逐帧 ----------
function wake() {
  if (raf || disposed || !inView) return
  lastTime = 0
  raf = requestAnimationFrame(tick)
}

function tick(now: number) {
  raf = 0
  const dt = lastTime ? (now - lastTime) / 1000 : 1 / 60
  lastTime = now

  const idling = props.idle && !hovering && !pressing && !reduceMotion
  if (idling) {
    const t = (now - idleStart) / 1000
    const ramp = Math.min(1, t / 1.8)
    lx.target = 0.5 + 0.3 * Math.cos(t * 0.42)
    ly.target = 0.34 + 0.2 * Math.sin(t * 0.57)
    ry.target = -3.2 * Math.sin(t * 0.42) * ramp
    rx.target = 2.2 * Math.sin(t * 0.57) * ramp
  }

  for (const spring of springs) stepSpring(spring, dt)
  apply()

  // UR 卡面自带持续动效（光隧道、核心呼吸），只要在视口内就一直绘制
  const animatedFace = props.card.rarity === 'UR' && props.effects && !reduceMotion
  const moving = idling || animatedFace || springs.some((spring) => !isSettled(spring))
  if (moving && inView && !document.hidden) raf = requestAnimationFrame(tick)
  else lastTime = 0
}

function apply() {
  const el = rootEl.value
  if (!el) return
  const flipDeg = flip.value
  const flipLift = Math.abs(Math.sin(flipDeg * DEG))
  const totalLift = lift.value + flipLift * 0.9
  const style = el.style
  style.setProperty('--rx', `${rx.value.toFixed(3)}deg`)
  style.setProperty('--ry', `${ry.value.toFixed(3)}deg`)
  style.setProperty('--flip', `${flipDeg.toFixed(3)}deg`)
  style.setProperty('--lift', totalLift.toFixed(4))
  style.setProperty('--lx', `${(lx.value * 100).toFixed(2)}%`)
  style.setProperty('--ly', `${(ly.value * 100).toFixed(2)}%`)
  style.setProperty('--energy', energy.value.toFixed(3))
  style.setProperty('--sx', ((ry.value / MAX_TILT) * 2.6).toFixed(3))
  style.setProperty('--sy', (-(rx.value / MAX_TILT) * 1.8 + totalLift * 5).toFixed(3))

  if (!renderer || !glReady.value) return
  if (renderer.isLost) {
    glReady.value = false
    return
  }
  // 当前朝外的是哪一面
  const yaw = wrapDeg(flipDeg + ry.value)
  const face: 'front' | 'back' = Math.abs(yaw) <= 90 ? 'front' : 'back'
  if (face !== activeFace) mountCanvas(face)
  const faceYaw = face === 'front' ? yaw : wrapDeg(yaw - 180)
  renderer.draw({
    viewX: clamp(-Math.sin(faceYaw * DEG) / SIN_MAX_TILT, -2.6, 2.6),
    viewY: clamp(Math.sin(rx.value * DEG) / SIN_MAX_TILT, -2.6, 2.6),
    lightX: lx.value,
    lightY: ly.value,
    energy: Math.min(1, energy.value + flipLift * 0.4),
    time: reduceMotion ? 0 : performance.now() / 1000
  })
}

function mountCanvas(face: 'front' | 'back') {
  const host = face === 'front' ? frontEl.value : backEl.value
  if (!renderer || !host) return
  host.appendChild(renderer.canvas)
  renderer.use(face, face === 'front' ? props.card.rarity : 'BACK', Number(props.card.id) || 0)
  activeFace = face
}

// ---------- WebGL ----------
async function initRenderer() {
  if (renderer || disposed || !props.effects) return
  let next: HoloRenderer | null = null
  try {
    next = new HoloRenderer()
    Object.assign(next.canvas.style, {
      position: 'absolute',
      inset: '0',
      width: '100%',
      height: '100%',
      display: 'block',
      opacity: '0',
      transition: 'opacity .4s ease'
    })
    const cardId = props.card.id
    const [front, back] = await Promise.all([loadImage(cardImageUrl(cardId)), loadImage(CARD_BACK_URL)])
    if (disposed || !props.effects) {
      next.dispose()
      return
    }
    next.setFace('front', front)
    next.setFace('back', back)
    renderer = next
    syncSize()
    activeFace = null
    glReady.value = true
    apply()
    requestAnimationFrame(() => renderer && (renderer.canvas.style.opacity = '1'))
    wake()
    if (cardId !== props.card.id) void swapFront(props.card.id)
  } catch (error) {
    next?.dispose()
    renderer = null
    glReady.value = false
    console.warn('[HoloCard] 使用基础反光效果', error)
  }
}

function destroyRenderer() {
  renderer?.dispose()
  renderer = null
  activeFace = null
  glReady.value = false
}

async function swapFront(id: string) {
  if (!renderer) return
  try {
    const image = await loadImage(cardImageUrl(id))
    if (!renderer || id !== props.card.id) return
    renderer.setFace('front', image)
    activeFace = null
    apply()
  } catch (error) {
    console.warn('[HoloCard] 换卡失败', error)
  }
}

function syncSize() {
  const host = frontEl.value
  if (!renderer || !host) return
  renderer.resize(host.clientWidth, host.clientHeight)
}

watch(
  () => props.card.id,
  (id) => {
    void swapFront(id)
    wake()
  }
)

watch(
  () => props.effects,
  (enabled) => {
    if (enabled) void initRenderer()
    else destroyRenderer()
  }
)

function onVisibilityChange() {
  if (!document.hidden) wake()
}

onMounted(() => {
  reduceMotion = window.matchMedia?.('(prefers-reduced-motion: reduce)').matches ?? false
  idleStart = performance.now()
  if (typeof ResizeObserver !== 'undefined' && frontEl.value) {
    resizeObserver = new ResizeObserver(() => {
      syncSize()
      wake()
    })
    resizeObserver.observe(frontEl.value)
  }
  if (typeof IntersectionObserver !== 'undefined' && rootEl.value) {
    intersectionObserver = new IntersectionObserver((entries) => {
      inView = entries.some((entry) => entry.isIntersecting)
      if (inView) wake()
    })
    intersectionObserver.observe(rootEl.value)
  }
  document.addEventListener('visibilitychange', onVisibilityChange)
  apply()
  wake()
  void initRenderer()
})

onBeforeUnmount(() => {
  disposed = true
  if (raf) cancelAnimationFrame(raf)
  raf = 0
  resizeObserver?.disconnect()
  intersectionObserver?.disconnect()
  document.removeEventListener('visibilitychange', onVisibilityChange)
  destroyRenderer()
})
</script>

<style scoped>
.holo {
  --rx: 0deg;
  --ry: 0deg;
  --flip: 0deg;
  --lift: 0;
  --lx: 32%;
  --ly: 24%;
  --energy: 0.38;
  --sx: 0;
  --sy: 0;
  --edge: #1c1c21;
  --edge-hi: #34343b;
  --glow: 0.5;
  position: relative;
  width: 100%;
  aspect-ratio: 5 / 7;
  container-type: inline-size;
  isolation: isolate;
  outline: none;
  user-select: none;
  -webkit-user-select: none;
  -webkit-touch-callout: none;
  -webkit-tap-highlight-color: transparent;
}

.holo.is-interactive {
  cursor: pointer;
  touch-action: none;
}

.holo--r {
  --edge: #222833;
  --edge-hi: #4a5568;
  --glow: 0.6;
}

/* SR / SSR：刷金边 */
.holo--sr {
  --edge: #8a6a33;
  --edge-hi: #e3c47f;
  --glow: 0.75;
}

.holo--ssr {
  --edge: #9a7438;
  --edge-hi: #f1d796;
  --glow: 0.95;
}

/* UR：白金边 */
.holo--ur {
  --edge: #a8a29a;
  --edge-hi: #fbf6ea;
  --glow: 1;
}

.holo__stage {
  position: absolute;
  inset: 0;
  perspective: 420cqw;
}

/* 卡面主色打在背后的环境光 */
.holo__glow {
  position: absolute;
  inset: -16% -22%;
  background: radial-gradient(closest-side, var(--tint), transparent 74%);
  filter: saturate(1.7) brightness(1.9);
  opacity: calc(var(--glow) * (0.45 + var(--energy) * 0.45));
  pointer-events: none;
}

/* 桌面上的投影：卡片抬起来时变淡、变远 */
.holo__shadow {
  position: absolute;
  inset: 9% 7% -2%;
  border-radius: 10cqw;
  background: rgb(0 0 0 / 0.78);
  filter: blur(6cqw);
  transform: translate3d(calc(var(--sx) * 1cqw), calc(var(--sy) * 1cqw + 2.5cqw), 0)
    scale(calc(1 - var(--lift) * 0.08));
  opacity: calc(0.85 - var(--lift) * 0.35);
  pointer-events: none;
}

.holo__body {
  position: absolute;
  inset: 0;
  transform-style: preserve-3d;
  transform: translate3d(0, calc(var(--lift) * -1.5cqw), calc(var(--lift) * 16cqw)) rotateX(var(--rx))
    rotateY(var(--ry)) rotateY(var(--flip));
  will-change: transform;
}

.holo__face {
  position: absolute;
  inset: 0;
  border-radius: 4.6cqw;
  overflow: hidden;
  background: #0c0c0f;
  backface-visibility: hidden;
  -webkit-backface-visibility: hidden;
}

.holo__face--front {
  transform: translateZ(0.6cqw);
}

.holo__face--back {
  transform: rotateY(180deg) translateZ(0.6cqw);
}

/* 切边的一圈细亮线 + 底部一点压暗，像真的卡纸 */
.holo__face::after {
  content: '';
  position: absolute;
  inset: 0;
  z-index: 2;
  border-radius: inherit;
  box-shadow:
    inset 0 0 0 0.14cqw rgb(255 255 255 / 0.2),
    inset 0 -0.4cqw 0.6cqw rgb(0 0 0 / 0.28);
  pointer-events: none;
}

.holo:focus-visible .holo__face::after {
  box-shadow:
    inset 0 0 0 0.14cqw rgb(255 255 255 / 0.2),
    0 0 0 0.9cqw rgb(232 206 146 / 0.9);
}

.holo__art {
  position: absolute;
  inset: 0;
  display: block;
  width: 100%;
  height: 100%;
  object-fit: cover;
  pointer-events: none;
}

/* 卡纸厚度：几层叠在正反面之间，倾斜和翻面时露出侧边 */
.holo__edge {
  position: absolute;
  inset: 0;
  border-radius: 4.6cqw;
  background: linear-gradient(180deg, var(--edge-hi), var(--edge) 28%, var(--edge) 72%, var(--edge-hi));
  transform: translateZ(calc((var(--layer) / 7 - 0.5) * 1.2cqw));
  pointer-events: none;
}

/* WebGL 不可用时的退路：一层跟随指针的柔光 */
.holo__sheen {
  position: absolute;
  inset: 0;
  z-index: 1;
  border-radius: inherit;
  background:
    radial-gradient(circle at var(--lx) var(--ly), rgb(255 255 255 / 0.5), transparent 46%),
    linear-gradient(115deg, transparent 32%, rgb(255 255 255 / 0.16) 48%, transparent 62%);
  mix-blend-mode: soft-light;
  opacity: calc(var(--energy) * 0.9);
  pointer-events: none;
}

.holo.is-gl .holo__sheen {
  display: none;
}

@media (prefers-reduced-motion: reduce) {
  .holo__body {
    transform: rotateY(var(--flip));
  }
}
</style>
