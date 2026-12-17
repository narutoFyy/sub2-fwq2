<template>
  <canvas ref="canvasEl" class="card-fx" aria-hidden="true" />
</template>

<script setup lang="ts">
// 十连逐张揭：只给最上面那张牌加光，效果都收在牌的周围，不铺满屏幕。
//
// tease：SR 以上的牌翻开前，卡背金线里流着对应颜色的光，卡边有两道光在追，背后一团呼吸的光。
// burn：从卡心往外烧穿露出卡面（和单抽同一套着色器），稀有度越高烧得越慢、迸出的火星越多。
// 画布全屏、不接事件，每帧按 getTargetRect 对齐 DOM 里那张牌；画牌期间 DOM 里那张由页面藏起来。
// 没事做时停帧，不占电。
import { onBeforeUnmount, onMounted, ref } from 'vue'
import { loadImage } from '../holo/renderer'
import { FRAG_CARD, FRAG_HALO, VERT_CARD } from './cardShader'
import {
  ParticleSystem,
  bindQuad,
  createFxContext,
  createProgram,
  createQuad,
  createTexture,
  easeOut,
  fxPixelRatio,
  releaseContext,
  span,
  spawnBurst,
  spawnDust,
  tierColor,
  type FxProgram
} from './glkit'

const props = defineProps<{
  backUrl: string
  getTargetRect: () => DOMRect | null
}>()

const canvasEl = ref<HTMLCanvasElement | null>(null)

type Mode = 'idle' | 'tease' | 'burn' | 'settle'

const BURN = [0.42, 0.5, 0.85, 1.0, 1.0]
const SETTLE = [0.2, 0.55, 0.8, 1.0, 1.0]
const SPARKS = [10, 22, 70, 140, 160]

let gl: WebGLRenderingContext | null = null
let ready: Promise<boolean> = Promise.resolve(false)
let raf = 0
let disposed = false
let lastNow = 0
let dpr = 1
let clock = 0

let cardProg: FxProgram
let haloProg: FxProgram
let quad: WebGLBuffer
let texBack: WebGLTexture
let particles: ParticleSystem
const fronts = new Map<string, WebGLTexture>()
let front: WebGLTexture | null = null

let mode: Mode = 'idle'
let modeAt = 0
let tier = 0
let teaseCharge = 0
let resolveBurn: (() => void) | null = null

function resize() {
  const canvas = canvasEl.value
  if (!canvas) return
  dpr = fxPixelRatio()
  canvas.width = Math.round(window.innerWidth * dpr)
  canvas.height = Math.round(window.innerHeight * dpr)
}

function kick() {
  if (!raf && !disposed && gl) {
    lastNow = 0
    raf = requestAnimationFrame(frame)
  }
}

function setMode(next: Mode) {
  mode = next
  modeAt = clock
}

function targetCenter() {
  const r = props.getTargetRect()
  if (!r) return null
  return { cx: (r.left + r.width / 2) * dpr, cy: (r.top + r.height / 2) * dpr, cw: r.width * dpr, ch: r.height * dpr }
}

/** SR 以上的牌在翻开前透光 */
async function tease(t: number): Promise<boolean> {
  if (!(await ready)) return false
  tier = t
  front = null
  setMode('tease')
  kick()
  return true
}

/** 烧穿露出卡面；卡面完全露出来时 resolve，之后还会留一小段扫光，页面可以随时 clear() */
async function burn(frontUrl: string, t: number): Promise<void> {
  if (!(await ready) || !gl) return
  let texture = fronts.get(frontUrl) ?? null
  if (!texture) {
    try {
      const img = await loadImage(frontUrl)
      if (disposed || !gl) return
      texture = createTexture(gl, img)
      fronts.set(frontUrl, texture)
    } catch {
      // 卡图没加载出来：别让蓄力的光一直转着，回到空闲，页面照常把卡翻开
      if (mode === 'tease') setMode('idle')
      return
    }
  }
  teaseCharge = mode === 'tease' ? 0.55 : 0
  tier = t
  front = texture
  setMode('burn')
  const c = targetCenter()
  if (c) spawnBurst(particles, c.cx, c.cy, c.cw * 0.85, c.ch * 0.85, tierColor(t), SPARKS[t] ?? 20, dpr, 0.35 + t * 0.16)
  kick()
  return new Promise<void>((resolve) => {
    resolveBurn = resolve
  })
}

/** 停止画牌（粒子会自然散完） */
function clear() {
  setMode('idle')
  front = null
  if (resolveBurn) {
    resolveBurn()
    resolveBurn = null
  }
}

defineExpose({ tease, burn, clear })

function frame(nowMs: number) {
  raf = 0
  if (disposed || !gl) return
  const g = gl
  const canvas = canvasEl.value!
  const dt = lastNow ? Math.min(0.05, (nowMs - lastNow) / 1000) : 1 / 60
  lastNow = nowMs
  clock += dt
  const t = clock - modeAt
  const W = canvas.width
  const H = canvas.height
  const c = targetCenter()
  const color = tierColor(tier)

  // ---------- 状态推进 ----------
  if (mode === 'burn' && t >= BURN[tier]) {
    setMode('settle')
    if (resolveBurn) {
      resolveBurn()
      resolveBurn = null
    }
  } else if (mode === 'settle' && t >= SETTLE[tier]) {
    setMode('idle')
  }
  const tt = clock - modeAt

  particles.step(dt)
  if (mode === 'settle' && tier >= 2 && c && Math.random() < 0.35) spawnDust(particles, c.cx, c.cy, c.cw, c.ch, color, dpr)

  g.viewport(0, 0, W, H)
  g.clearColor(0, 0, 0, 0)
  g.clear(g.COLOR_BUFFER_BIT)

  if (mode !== 'idle' && c) {
    // ---------- 数值 ----------
    let charge = 0
    let burnP = 0
    let flash = 0
    let rim = 0
    let sheen = 0
    let halo = 0
    let jx = 0
    let jy = 0
    let opacity = 1
    if (mode === 'tease') {
      const breath = 0.5 + 0.5 * Math.sin(clock * 3.1)
      charge = 0.42 + 0.16 * breath
      rim = clock * (0.42 + tier * 0.06)
      halo = (0.32 + 0.18 * breath) * (0.75 + tier * 0.12) * Math.min(1, tt / 0.35)
      // 越稀有抖得越明显，但只有一两个像素
      const amp = Math.max(0, tier - 1) * 0.55 * dpr
      jx = (Math.sin(nowMs * 0.083) + Math.sin(nowMs * 0.141)) * amp
      jy = (Math.cos(nowMs * 0.097) + Math.sin(nowMs * 0.061)) * amp
    } else if (mode === 'burn') {
      const p = span(tt, 0, BURN[tier])
      burnP = easeOut(p)
      charge = teaseCharge * (1 - p)
      flash = Math.exp(-tt * 8) * (0.2 + tier * 0.12)
      halo = (tier >= 2 ? 0.9 + tier * 0.15 : 0.22 + tier * 0.15) * (0.4 + 0.6 * Math.exp(-tt * 2.2))
    } else {
      burnP = 1
      sheen = tier >= 1 ? span(tt, 0, Math.min(0.8, SETTLE[tier])) : 0
      halo = (tier >= 2 ? 0.9 + tier * 0.15 : 0.22 + tier * 0.15) * 0.4 * (1 - span(tt, 0, SETTLE[tier]))
      // 最后一小段淡出，把位置让给底下 DOM 里那张可以晃的全息卡
      opacity = 1 - span(tt, SETTLE[tier] - 0.18, SETTLE[tier])
    }

    g.enable(g.BLEND)
    // 牌后的软光（只加亮）
    if (halo > 0.001) {
      g.blendFunc(g.ONE, g.ONE)
      g.useProgram(haloProg.program)
      bindQuad(g, quad, haloProg)
      const hw = c.cw * 1.25
      const hh = c.ch * 1.1
      g.uniform4f(haloProg.u('uRect'), (c.cx / W) * 2 - 1, 1 - (c.cy / H) * 2, hw / W, hh / H)
      g.uniform3f(haloProg.u('uColor'), color[0], color[1], color[2])
      g.uniform1f(haloProg.u('uPower'), halo)
      g.drawArrays(g.TRIANGLE_STRIP, 0, 4)
    }

    // 牌本身：比 DOM 里那张大一丁点，抖动时边不露馅
    const s = 1.004
    g.blendFunc(g.ONE, g.ONE_MINUS_SRC_ALPHA)
    g.useProgram(cardProg.program)
    bindQuad(g, quad, cardProg)
    g.uniform4f(cardProg.u('uRect'), ((c.cx + jx) / W) * 2 - 1, 1 - ((c.cy + jy) / H) * 2, (c.cw * s) / W, (c.ch * s) / H)
    g.uniform2f(cardProg.u('uSize'), c.cw * s, c.ch * s)
    g.uniform1f(cardProg.u('uTime'), clock)
    g.uniform1f(cardProg.u('uCharge'), charge)
    g.uniform1f(cardProg.u('uBuild'), mode === 'tease' ? 0.3 : 0)
    g.uniform1f(cardProg.u('uFlash'), flash)
    g.uniform1f(cardProg.u('uRim'), rim)
    g.uniform1f(cardProg.u('uBurn'), burnP)
    g.uniform1f(cardProg.u('uSheen'), sheen)
    g.uniform1f(cardProg.u('uHasFront'), front ? 1 : 0)
    g.uniform1f(cardProg.u('uOpacity'), opacity)
    g.uniform3f(cardProg.u('uColor'), color[0], color[1], color[2])
    g.activeTexture(g.TEXTURE0)
    g.bindTexture(g.TEXTURE_2D, texBack)
    g.uniform1i(cardProg.u('uBack'), 0)
    g.activeTexture(g.TEXTURE1)
    g.bindTexture(g.TEXTURE_2D, front ?? texBack)
    g.uniform1i(cardProg.u('uFront'), 1)
    g.drawArrays(g.TRIANGLE_STRIP, 0, 4)
  }

  particles.draw(W, H, clock)

  if (mode !== 'idle' || particles.items.length > 0) raf = requestAnimationFrame(frame)
}

onMounted(() => {
  resize()
  window.addEventListener('resize', resize)
  ready = (async () => {
    try {
      gl = createFxContext(canvasEl.value!)
      if (!gl) return false
      const back = await loadImage(props.backUrl)
      if (disposed || !gl) return false
      cardProg = createProgram(gl, VERT_CARD, FRAG_CARD)
      haloProg = createProgram(gl, VERT_CARD, FRAG_HALO)
      quad = createQuad(gl)
      texBack = createTexture(gl, back)
      particles = new ParticleSystem(gl, 600)
      return true
    } catch {
      return false
    }
  })()
})

onBeforeUnmount(() => {
  disposed = true
  if (raf) cancelAnimationFrame(raf)
  window.removeEventListener('resize', resize)
  if (resolveBurn) resolveBurn()
  releaseContext(gl)
  gl = null
})
</script>

<style scoped>
.card-fx {
  position: fixed;
  inset: 0;
  width: 100vw;
  height: 100vh;
  z-index: 2;
  pointer-events: none;
}
</style>
