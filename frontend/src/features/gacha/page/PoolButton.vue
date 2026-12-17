<template>
  <button
    ref="btnEl"
    type="button"
    class="pool-btn"
    :class="{ 'is-gl': glReady }"
    data-testid="gacha-pool-button"
    @pointerenter="hover = true"
    @pointerleave="hover = false"
    @focus="hover = true"
    @blur="hover = false"
  >
    <canvas :key="canvasKey" v-show="glReady" ref="canvasEl" class="pool-btn__gl" aria-hidden="true" />
    <span class="pool-btn__label">
      <svg class="pool-btn__icon" viewBox="0 0 20 20" fill="none" aria-hidden="true">
        <rect x="6.5" y="3" width="9" height="13" rx="1.6" stroke="currentColor" stroke-width="1.3" />
        <path d="M4.5 5.5v10.2c0 .9.7 1.6 1.6 1.6h7.4" stroke="currentColor" stroke-width="1.3" stroke-linecap="round" />
        <path d="M11 7.2l.8 1.6 1.7.3-1.3 1.2.3 1.7-1.5-.8-1.5.8.3-1.7-1.3-1.2 1.7-.3z" fill="currentColor" />
      </svg>
      <slot />
    </span>
  </button>
</template>

<script setup lang="ts">
import { nextTick, onBeforeUnmount, onMounted, ref, watch } from 'vue'
import { canAnimate } from '@/features/motion/env'
import { GLSL_NOISE, VERT_FULLSCREEN, bindQuad, createFxContext, createProgram, createQuad, releaseContext } from '../fx/glkit'

/**
 * 「查看奖池」按钮：底子是一块黑曜石，里面有缓慢流动的金色矿脉，
 * 边框上一道光沿着一圈走，颜色按 N→R→SR→SSR→UR 依次轮换；悬停时矿脉变亮、光走得更快。
 * active=false（抽卡演出、十连牌桌打开时）释放 WebGL 上下文，不和演出抢。
 */
const props = withDefaults(defineProps<{ active?: boolean }>(), { active: true })

const btnEl = ref<HTMLButtonElement | null>(null)
const canvasEl = ref<HTMLCanvasElement | null>(null)
const glReady = ref(false)
/** 换 key 让 Vue 重建画布：失去上下文的画布拿不到新上下文 */
const canvasKey = ref(0)
const hover = ref(false)

const FRAG = `
precision mediump float;
varying vec2 vPos;
uniform vec2 uRes;
uniform float uTime;
uniform float uHover;
uniform float uRadius;
${GLSL_NOISE}

// 圆角矩形的有向距离（像素）
float sdRound(vec2 p, vec2 b, float r) {
  vec2 q = abs(p) - b + r;
  return length(max(q, 0.0)) + min(max(q.x, q.y), 0.0) - r;
}

vec3 rarity(float k) {
  // N 银 / R 蓝 / SR 紫 / SSR 金 / UR 虹，循环插值
  vec3 c0 = vec3(0.78, 0.80, 0.84);
  vec3 c1 = vec3(0.40, 0.66, 1.00);
  vec3 c2 = vec3(0.72, 0.48, 1.00);
  vec3 c3 = vec3(1.00, 0.78, 0.36);
  vec3 c4 = vec3(1.00, 0.45, 0.55);
  k = fract(k) * 5.0;
  if (k < 1.0) return mix(c0, c1, k);
  if (k < 2.0) return mix(c1, c2, k - 1.0);
  if (k < 3.0) return mix(c2, c3, k - 2.0);
  if (k < 4.0) return mix(c3, c4, k - 3.0);
  return mix(c4, c0, k - 4.0);
}

void main() {
  vec2 px = (vPos * 0.5) * uRes;          // 以中心为原点的像素坐标
  vec2 hs = uRes * 0.5;
  float d = sdRound(px, hs - 1.0, uRadius);
  float inside = 1.0 - smoothstep(-0.8, 0.6, d);
  if (inside <= 0.0) { gl_FragColor = vec4(0.0); return; }

  vec2 uv = px / uRes.y;
  float t = uTime * (0.10 + 0.10 * uHover);

  // 黑曜石底 + 斜向的流动矿脉
  vec2 q = uv * vec2(3.4, 4.6);
  float warp = fbm(q * 1.3 + vec2(t * 0.9, -t * 0.5));
  float vein = fbm(q + warp * 1.6 + vec2(-t, t * 0.4));
  float line = 1.0 - abs(vein * 2.0 - 1.0);
  line = pow(smoothstep(0.86, 1.0, line), 2.0);
  vec3 base = mix(vec3(0.035, 0.034, 0.04), vec3(0.075, 0.066, 0.06), warp);
  vec3 gold = vec3(1.0, 0.78, 0.42);
  vec3 col = base + gold * line * (0.38 + 0.5 * uHover);

  // 斜扫过去的一道高光（像卡面被灯扫过）
  float sweep = fract(uTime * 0.16) * 3.0 - 1.0;
  float band = exp(-pow((uv.x + uv.y * 0.6) - sweep * (uRes.x / uRes.y) * 0.6, 2.0) * 38.0);
  col += vec3(1.0, 0.95, 0.85) * band * 0.10;

  // 细小的闪点
  vec2 g = floor(px / 3.0);
  float h = hash(g);
  float tw = sin(uTime * (1.5 + h * 3.0) + h * 40.0) * 0.5 + 0.5;
  col += vec3(1.0, 0.9, 0.7) * step(0.985, h) * pow(tw, 6.0) * (0.5 + 0.5 * uHover);

  // 沿边框走的一圈光：按周长上的位置算角度，颜色按稀有度轮换
  float ang = atan(px.y, px.x / (uRes.x / uRes.y)) / 6.2831853 + 0.5;
  float head = fract(uTime * (0.22 + 0.25 * uHover));
  float dist = fract(head - ang);
  float trail = exp(-dist * 7.0) + exp(-(1.0 - dist) * 60.0);
  vec3 rim = rarity(uTime * 0.07 + ang * 0.35);
  float edge = exp(-abs(d + 1.2) * 1.1);
  col += rim * edge * (0.16 + trail * (1.1 + 0.8 * uHover));
  col += vec3(1.0) * edge * 0.05;

  // 中间略压暗，让文字更稳
  col *= mix(0.92, 1.0, smoothstep(-hs.y, -hs.y * 0.2, d));

  gl_FragColor = vec4(col * inside, inside);
}
`

let gl: WebGLRenderingContext | null = null
let raf = 0
let start = 0
let hoverMix = 0
let visible = true
let io: IntersectionObserver | null = null
let ro: ResizeObserver | null = null
let draw: ((now: number) => void) | null = null

function setup() {
  const canvas = canvasEl.value
  if (!canvas || gl) return
  gl = createFxContext(canvas)
  if (!gl) return
  let prog
  try {
    prog = createProgram(gl, VERT_FULLSCREEN, FRAG)
  } catch {
    releaseContext(gl)
    gl = null
    return
  }
  const quad = createQuad(gl)
  const ctx = gl
  const animate = canAnimate()
  let dpr = 1

  const resize = () => {
    const rect = canvas.getBoundingClientRect()
    dpr = Math.min(window.devicePixelRatio || 1, 2)
    canvas.width = Math.max(1, Math.round(rect.width * dpr))
    canvas.height = Math.max(1, Math.round(rect.height * dpr))
  }
  resize()
  ro = new ResizeObserver(() => {
    resize()
    if (!animate) draw?.(performance.now())
  })
  ro.observe(canvas)

  start = performance.now()
  draw = (now: number) => {
    if (!gl) return
    hoverMix += ((hover.value ? 1 : 0) - hoverMix) * 0.12
    ctx.viewport(0, 0, canvas.width, canvas.height)
    ctx.clearColor(0, 0, 0, 0)
    ctx.clear(ctx.COLOR_BUFFER_BIT)
    ctx.useProgram(prog.program)
    bindQuad(ctx, quad, prog)
    ctx.uniform2f(prog.u('uRes'), canvas.width, canvas.height)
    ctx.uniform1f(prog.u('uTime'), animate ? (now - start) / 1000 : 2.4)
    ctx.uniform1f(prog.u('uHover'), hoverMix)
    ctx.uniform1f(prog.u('uRadius'), canvas.height / 2)
    ctx.drawArrays(ctx.TRIANGLE_STRIP, 0, 4)
  }
  glReady.value = true

  if (!animate) {
    draw(performance.now())
    return
  }
  loopOn = true
  wake()
}

let loopOn = false
// 不在视口里或标签页在后台时整个停掉 RAF，回来再接着画
function loop(now: number) {
  raf = 0
  if (!loopOn || !visible || document.hidden) return
  draw?.(now)
  raf = requestAnimationFrame(loop)
}
function wake() {
  if (loopOn && !raf && visible && !document.hidden) raf = requestAnimationFrame(loop)
}

function teardown() {
  loopOn = false
  cancelAnimationFrame(raf)
  raf = 0
  ro?.disconnect()
  ro = null
  draw = null
  releaseContext(gl)
  gl = null
  glReady.value = false
  canvasKey.value++
}

async function activate() {
  await nextTick() // 等新画布挂上
  if (props.active) setup()
}

onMounted(() => {
  if (typeof IntersectionObserver !== 'undefined' && btnEl.value) {
    io = new IntersectionObserver((entries) => {
      visible = entries.some((e) => e.isIntersecting)
      wake()
    })
    io.observe(btnEl.value)
  }
  document.addEventListener('visibilitychange', wake)
  if (props.active) setup()
})

watch(
  () => props.active,
  (on) => (on ? void activate() : teardown())
)

onBeforeUnmount(() => {
  io?.disconnect()
  document.removeEventListener('visibilitychange', wake)
  teardown()
})
</script>

<style scoped>
.pool-btn {
  position: relative;
  display: inline-flex;
  align-items: center;
  height: 36px;
  padding: 0 14px 0 11px;
  border-radius: 999px;
  color: #f3e6cc;
  font-size: 13px;
  font-weight: 600;
  letter-spacing: 0.02em;
  /* 没有 WebGL 时的兜底 */
  background: linear-gradient(135deg, #17150f, #0b0b0d 60%, #1a1610);
  box-shadow:
    inset 0 0 0 1px rgba(255, 214, 150, 0.28),
    0 6px 18px -8px rgba(0, 0, 0, 0.8);
  transition:
    transform 0.2s ease,
    box-shadow 0.2s ease;
  -webkit-tap-highlight-color: transparent;
}
.pool-btn.is-gl {
  background: transparent;
  box-shadow: 0 6px 20px -8px rgba(0, 0, 0, 0.85);
}
.pool-btn:hover {
  transform: translateY(-1px);
  box-shadow:
    0 10px 26px -10px rgba(255, 196, 110, 0.35),
    0 6px 20px -8px rgba(0, 0, 0, 0.85);
}
.pool-btn:active {
  transform: translateY(0) scale(0.98);
}
.pool-btn:focus-visible {
  outline: 2px solid rgba(255, 214, 150, 0.7);
  outline-offset: 2px;
}
.pool-btn__gl {
  position: absolute;
  inset: 0;
  width: 100%;
  height: 100%;
  border-radius: inherit;
  pointer-events: none;
}
.pool-btn__label {
  position: relative;
  display: inline-flex;
  align-items: center;
  gap: 6px;
  text-shadow: 0 1px 2px rgba(0, 0, 0, 0.8);
}
.pool-btn__icon {
  width: 16px;
  height: 16px;
  color: #ffd48a;
}
</style>
