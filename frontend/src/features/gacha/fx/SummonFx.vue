<template>
  <canvas ref="canvasEl" class="summon-fx" :class="{ 'is-leaving': leaving }" aria-hidden="true" />
</template>

<script setup lang="ts">
// 抽卡揭晓演出（WebGL 全屏，N / R / SR / SSR；UR 交给 UrReveal）。
//
// 悬念的做法：开头一段聚能对所有稀有度都一样；之后每段“蓄力”结束时，要么心跳一下升一档颜色
// （银 → 蓝 → 紫 → 金），要么直接烧穿揭晓。蓄力段等长，用户没法从时长提前猜到结果。
// 卡背烧穿露出卡面，烧到一半时发 revealed，页面这时露出底下的 HoloCard 接管。
import { onBeforeUnmount, onMounted, ref } from 'vue'
import { loadImage } from '../holo/renderer'
import { FRAG_CARD, VERT_CARD } from './cardShader'
import {
  GLSL_NOISE,
  ParticleSystem,
  VERT_FULLSCREEN,
  bindQuad,
  createFxContext,
  createProgram,
  createQuad,
  createTexture,
  easeInOut,
  easeOut,
  fxPixelRatio,
  releaseContext,
  span,
  spawnBurst,
  spawnDust,
  spawnInflow,
  tierColor,
  type FxProgram
} from './glkit'
import { canAnimate } from '@/features/motion/env'

const props = defineProps<{
  backUrl: string
  frontUrl: string
  /** 0=N 1=R 2=SR 3=SSR */
  tier: number
  getTargetRect: () => DOMRect | null
}>()

const emit = defineEmits<{ (e: 'revealed'): void; (e: 'done'): void }>()

const canvasEl = ref<HTMLCanvasElement | null>(null)
const leaving = ref(false)

// ---------- 时间线（秒） ----------
const GATHER = 1.3
const BUILD = 0.72
const PULSE = 0.34
const REVEAL = 0.9
const SETTLE = [0.45, 0.6, 0.9, 1.3, 1.3]
const BURST_COUNT = [40, 110, 220, 380, 420]

const steps = Math.max(0, Math.min(4, Math.round(props.tier)))
/** 第 k 次升档心跳的开始时间（k 从 1 起） */
const pulseAt = (k: number) => GATHER + k * BUILD + (k - 1) * PULSE
const revealAt = GATHER + (steps + 1) * BUILD + steps * PULSE
const doneAt = revealAt + REVEAL + SETTLE[steps]

const FRAG_BG = `
precision highp float;
varying vec2 vPos;
uniform vec2 uRes;
uniform vec2 uCenter;
uniform float uCardH;
uniform float uDim;
uniform float uGlow;
uniform float uVortex;
uniform float uRays;
uniform float uTime;
uniform vec3 uColor;
uniform vec4 uRings;
${GLSL_NOISE}
void main() {
  vec2 px = (vPos * 0.5 + 0.5) * uRes;
  vec2 d = px - uCenter;
  float len = length(d);
  float r = len / uCardH;
  float a = atan(d.y, d.x);
  vec3 tint = mix(uColor, vec3(1.0), 0.3);
  vec3 col = vec3(0.0);

  // 卡片背后的光晕
  col += uColor * exp(-r * r * 2.4) * uGlow * 0.4;
  col += uColor * exp(-r * 1.5) * uGlow * 0.07;

  // 往卡心卷进去的细能量丝（在圆周上取脊状噪声，没有接缝）
  float sa = a + log(r + 0.08) * 1.9 + uTime * 0.9;
  vec2 cq = vec2(cos(sa), sin(sa));
  float n = fbm(cq * 3.2 + vec2(r * 2.2 - uTime * 1.3, uTime * 0.25));
  float ridge = 1.0 - abs(n * 2.0 - 1.0);
  float streak = pow(ridge, 14.0);
  float n2 = fbm(cq * 5.5 - vec2(r * 3.1 - uTime * 1.7, 0.0));
  streak += pow(1.0 - abs(n2 * 2.0 - 1.0), 22.0) * 0.6;
  float bandR = smoothstep(0.4, 0.7, r) * (1.0 - smoothstep(0.72, 1.3, r));
  col += tint * streak * bandR * uVortex * 0.3;

  // SSR 才有的放射光柱
  float rays = pow(abs(sin(a * 7.0 + uTime * 0.22)), 22.0) * 0.75 + pow(abs(sin(a * 12.0 - uTime * 0.15 + 1.3)), 30.0) * 0.45;
  col += tint * rays * exp(-r * 0.85) * smoothstep(0.3, 0.75, r) * uRays * 0.55;

  // 冲击波光环
  float w = uCardH * 0.013;
  vec3 ringCol = mix(uColor, vec3(1.0), 0.45);
  col += ringCol * (exp(-pow((len - uRings.x) / w, 2.0)) + exp(-pow((len - uRings.x * 0.92) / (w * 6.0), 2.0)) * 0.16) * uRings.y;
  col += ringCol * (exp(-pow((len - uRings.z) / w, 2.0)) + exp(-pow((len - uRings.z * 0.92) / (w * 6.0), 2.0)) * 0.16) * uRings.w;

  float vign = smoothstep(0.0, 0.9, len / max(uRes.x, uRes.y));
  gl_FragColor = vec4(col, uDim * (0.84 + 0.12 * vign));
}
`

let gl: WebGLRenderingContext | null = null
let raf = 0
let disposed = false
let started = false
let start = 0
let offset = 0
let lastNow = 0
let dpr = 1
let revealedSent = false
let burstDone = false
let leavingStarted = false
let nextInflow = 0
const pulsesFired = new Set<number>()
const timers: number[] = []

let bgProg: FxProgram
let cardProg: FxProgram
let quad: WebGLBuffer
let texBack: WebGLTexture
let texFront: WebGLTexture | null = null
let particles: ParticleSystem

/** 冲击波：开始时间、最大半径倍数、强度 */
const rings: Array<{ at: number; size: number; power: number }> = []

function finishImmediately() {
  if (!revealedSent) {
    revealedSent = true
    emit('revealed')
  }
  emit('done')
}

/** 跳过：直接跳到揭晓那一刻 */
function skip() {
  if (!started) return
  const t = (performance.now() - start) / 1000 + offset
  if (t < revealAt - 0.05) offset += revealAt - 0.05 - t
}

defineExpose({ skip })

function resize() {
  const canvas = canvasEl.value
  if (!canvas) return
  dpr = fxPixelRatio()
  canvas.width = Math.round(window.innerWidth * dpr)
  canvas.height = Math.round(window.innerHeight * dpr)
}

/** 当前颜色档位（小数），心跳时从上一档平滑过渡到下一档 */
function tierAt(t: number) {
  let tier = 0
  for (let k = 1; k <= steps; k++) {
    const p = span(t, pulseAt(k), pulseAt(k) + PULSE * 0.9)
    tier = k - 1 + easeOut(p)
    if (p < 1) break
  }
  return t >= revealAt ? steps : tier
}

/** 当前所在蓄力段的进度（0..1），用于越来越强的抖动和亮度 */
function buildAt(t: number) {
  if (t < GATHER || t >= revealAt) return 0
  const local = (t - GATHER) % (BUILD + PULSE)
  return local < BUILD ? local / BUILD : 0
}

function frame(now: number) {
  raf = 0
  if (disposed || !gl) return
  const g = gl
  const canvas = canvasEl.value!
  const dt = lastNow ? Math.min(0.05, (now - lastNow) / 1000) : 1 / 60
  lastNow = now
  const t = (now - start) / 1000 + offset

  const W = canvas.width
  const H = canvas.height
  const rect = props.getTargetRect()
  const cw = (rect?.width ?? 280) * dpr
  const ch = (rect?.height ?? 392) * dpr
  const cx = rect ? (rect.left + rect.width / 2) * dpr : W / 2
  const cy = rect ? (rect.top + rect.height / 2) * dpr : H / 2

  const tierF = tierAt(t)
  const color = tierColor(tierF)
  const build = buildAt(t)
  let pulsesDone = 0
  for (let k = 1; k <= steps; k++) if (t >= pulseAt(k)) pulsesDone = k

  // ---------- 触发事件 ----------
  for (let k = 1; k <= steps; k++) {
    if (t >= pulseAt(k) && t < revealAt && !pulsesFired.has(k)) {
      pulsesFired.add(k)
      rings.push({ at: pulseAt(k), size: 1.6 + k * 0.25, power: 0.45 + k * 0.1 })
      spawnBurst(particles, cx, cy, cw * 0.9, ch * 0.9, tierColor(k), 24 + k * 14, dpr, 0.55)
    }
  }
  if (t >= revealAt && !burstDone) {
    burstDone = true
    rings.push({ at: revealAt, size: 2.8 + steps * 0.4, power: 0.7 + steps * 0.1 })
    if (steps >= 2) rings.push({ at: revealAt + 0.14, size: 2.0 + steps * 0.3, power: 0.45 })
    spawnBurst(particles, cx, cy, cw, ch, color, BURST_COUNT[steps], dpr, 0.8 + steps * 0.18)
  }
  const revealP = span(t, revealAt, revealAt + REVEAL)
  if (revealP >= 0.5 && !revealedSent) {
    revealedSent = true
    emit('revealed')
  }
  if (t >= doneAt && !leavingStarted) {
    leavingStarted = true
    leaving.value = true
    timers.push(window.setTimeout(() => emit('done'), 520))
  }

  // ---------- 聚能粒子与星尘 ----------
  const charge = Math.min(1, 0.32 * easeOut(span(t, 0, GATHER)) + pulsesDone * 0.17 + build * 0.12)
  if (t < revealAt) {
    nextInflow -= dt
    while (nextInflow <= 0) {
      spawnInflow(particles, cx, cy, ch, color, dpr, 0.8 + charge * 0.6)
      nextInflow += 1 / (24 + 130 * charge)
    }
  } else if (steps >= 2 && t < doneAt && Math.random() < 0.5) {
    spawnDust(particles, cx, cy, cw, ch, color, dpr)
  }
  particles.step(dt)

  // ---------- 各通道数值 ----------
  const dim = 0.9 * easeOut(span(t, 0, 0.45)) * (1 - 0.35 * span(t, revealAt + REVEAL, doneAt))
  let flash = 0
  for (let k = 1; k <= pulsesDone; k++) flash += Math.exp(-Math.max(0, t - pulseAt(k)) * 10) * 0.5
  if (t >= revealAt) flash += Math.exp(-(t - revealAt) * 7) * (0.45 + steps * 0.14)
  const glow = 0.16 + charge * 0.42 + build * 0.2 + flash * 0.5 + (t >= revealAt ? 0.25 * (1 - revealP) : 0)
  const vortex = t < revealAt ? 0.3 + charge * 0.7 : 0.6 * (1 - easeOut(revealP))
  const raysOn = Math.max(0, Math.min(1, tierF - 2))
  const rays = raysOn * (t < revealAt ? 0.55 + 0.45 * charge : 1 - span(t, revealAt + REVEAL * 0.5, doneAt) * 0.7)

  // 缩放：聚能时卡片轻轻浮起，每次心跳收一下再弹开
  let scale = 0.94 + 0.06 * easeInOut(span(t, 0, GATHER))
  for (let k = 1; k <= pulsesDone; k++) {
    const x = t - pulseAt(k)
    if (x >= 0 && x < 0.6) scale += 0.045 * Math.exp(-x * 7) * Math.cos(x * 18)
  }
  if (t >= revealAt) {
    const x = t - revealAt
    scale = 1 + 0.07 * Math.exp(-x * 5) * Math.cos(x * 10)
  }
  // 蓄力段的颤抖：越到段尾越强，档位越高越强
  const shakeAmp = t < revealAt ? Math.pow(build, 2) * (1.2 + tierF * 1.1) * dpr : 0
  const sx = (Math.sin(now * 0.093) + Math.sin(now * 0.157)) * shakeAmp
  const sy = (Math.cos(now * 0.111) + Math.sin(now * 0.073)) * shakeAmp

  // 冲击波
  const ringU = [-1, 0, -1, 0]
  const live = rings.filter((r) => t >= r.at && t < r.at + 0.9).slice(-2)
  live.forEach((r, i) => {
    const k = span(t, r.at, r.at + 0.9)
    ringU[i * 2] = ch * (0.5 + easeOut(k) * r.size)
    ringU[i * 2 + 1] = Math.pow(1 - k, 1.6) * r.power
  })

  // ---------- 全屏底 ----------
  g.viewport(0, 0, W, H)
  g.clearColor(0, 0, 0, 0)
  g.clear(g.COLOR_BUFFER_BIT)
  g.disable(g.BLEND)
  g.useProgram(bgProg.program)
  bindQuad(g, quad, bgProg)
  g.uniform2f(bgProg.u('uRes'), W, H)
  g.uniform2f(bgProg.u('uCenter'), cx, H - cy)
  g.uniform1f(bgProg.u('uCardH'), ch)
  g.uniform1f(bgProg.u('uDim'), dim)
  g.uniform1f(bgProg.u('uGlow'), glow)
  g.uniform1f(bgProg.u('uVortex'), vortex)
  g.uniform1f(bgProg.u('uRays'), rays)
  g.uniform1f(bgProg.u('uTime'), t)
  g.uniform3f(bgProg.u('uColor'), color[0], color[1], color[2])
  g.uniform4f(bgProg.u('uRings'), ringU[0], ringU[1], ringU[2], ringU[3])
  g.drawArrays(g.TRIANGLE_STRIP, 0, 4)

  // ---------- 卡片 ----------
  g.enable(g.BLEND)
  g.blendFunc(g.ONE, g.ONE_MINUS_SRC_ALPHA)
  g.useProgram(cardProg.program)
  bindQuad(g, quad, cardProg)
  g.uniform4f(cardProg.u('uRect'), ((cx + sx) / W) * 2 - 1, 1 - ((cy + sy) / H) * 2, (cw * scale) / W, (ch * scale) / H)
  g.uniform2f(cardProg.u('uSize'), cw * scale, ch * scale)
  g.uniform1f(cardProg.u('uTime'), t)
  g.uniform1f(cardProg.u('uCharge'), t < revealAt ? charge : charge * (1 - revealP))
  g.uniform1f(cardProg.u('uBuild'), build)
  g.uniform1f(cardProg.u('uFlash'), Math.min(1.2, flash))
  g.uniform1f(cardProg.u('uRim'), t < revealAt ? Math.max(0, t - 0.25) * (0.42 + charge * 0.55) : 0)
  g.uniform1f(cardProg.u('uBurn'), easeOut(revealP))
  g.uniform1f(cardProg.u('uSheen'), steps >= 1 ? span(t, revealAt + REVEAL * 0.75, revealAt + REVEAL * 0.75 + 0.8) : 0)
  g.uniform1f(cardProg.u('uHasFront'), texFront ? 1 : 0)
  g.uniform1f(cardProg.u('uOpacity'), 1)
  g.uniform3f(cardProg.u('uColor'), color[0], color[1], color[2])
  g.activeTexture(g.TEXTURE0)
  g.bindTexture(g.TEXTURE_2D, texBack)
  g.uniform1i(cardProg.u('uBack'), 0)
  g.activeTexture(g.TEXTURE1)
  g.bindTexture(g.TEXTURE_2D, texFront ?? texBack)
  g.uniform1i(cardProg.u('uFront'), 1)
  g.drawArrays(g.TRIANGLE_STRIP, 0, 4)

  particles.draw(W, H, t)

  raf = requestAnimationFrame(frame)
}

onMounted(async () => {
  if (!canAnimate()) {
    finishImmediately()
    return
  }
  resize()
  window.addEventListener('resize', resize)
  try {
    gl = createFxContext(canvasEl.value!)
    if (!gl) throw new Error('webgl unavailable')
    const [back, front] = await Promise.all([
      loadImage(props.backUrl),
      props.frontUrl ? loadImage(props.frontUrl) : Promise.resolve(null)
    ])
    if (disposed) return
    bgProg = createProgram(gl, VERT_FULLSCREEN, FRAG_BG)
    cardProg = createProgram(gl, VERT_CARD, FRAG_CARD)
    quad = createQuad(gl)
    texBack = createTexture(gl, back)
    texFront = front ? createTexture(gl, front) : null
    particles = new ParticleSystem(gl, 900)
  } catch {
    finishImmediately()
    return
  }
  start = performance.now()
  started = true
  raf = requestAnimationFrame(frame)
})

onBeforeUnmount(() => {
  disposed = true
  if (raf) cancelAnimationFrame(raf)
  timers.forEach((id) => window.clearTimeout(id))
  window.removeEventListener('resize', resize)
  releaseContext(gl)
  gl = null
})
</script>

<style scoped>
.summon-fx {
  position: fixed;
  inset: 0;
  width: 100vw;
  height: 100vh;
  z-index: 50;
  pointer-events: none;
  transition: opacity 0.5s ease;
}

.summon-fx.is-leaving {
  opacity: 0;
}
</style>
