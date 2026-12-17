<template>
  <canvas
    ref="canvasEl"
    class="pack-fx"
    :class="{ 'is-leaving': leaving, 'is-passive': passive }"
    aria-hidden="true"
    @pointerdown="onPointerDown"
    @pointermove="onPointerMove"
    @pointerup="onPointerUp"
    @pointercancel="onPointerCancel"
  />
</template>

<script setup lang="ts">
// 十连开场：一包封好的卡，沿顶部划开。
//
// 卡包表面就是卡背的星盘，上下是压出锯齿的封口，整包是鼓起来的铝箔，晃鼠标时反光跟着走。
// 手指横着一划，顶部沿一条毛边撕开，撕口里透出光；撕过两道坎时光色各升一档，撕到头停在这十张里最好的那档。
// 撕完光越憋越亮，包头被顶飞，光从包口涌出来，包身往下退，那叠卡留在原地。
// 划得再快，撕口也按自己的速度走，过坎时还会顿一下，悬念不会被一下划没。点一下也能自动撕。
import { onBeforeUnmount, onMounted, ref } from 'vue'
import { CARD_BACK_URL } from '../catalog'
import { loadImage } from '../holo/renderer'
import {
  GLSL_NOISE,
  ParticleSystem,
  VERT_FULLSCREEN,
  bindQuad,
  createFxContext,
  createProgram,
  createQuad,
  createTexture,
  easeIn,
  easeOut,
  fxPixelRatio,
  releaseContext,
  sat,
  span,
  spawnBurst,
  spawnDust,
  tierColor,
  type FxProgram,
  type Vec3
} from './glkit'
import { canAnimate } from '@/features/motion/env'

const props = defineProps<{
  /** 这十张里最好的档位：0=N 1=R 2=SR 3=SSR 4=UR */
  tier: number
  /** 卡包的位置参照这个矩形（底下那叠卡最上面一张） */
  getTargetRect: () => DOMRect | null
}>()

const emit = defineEmits<{
  (e: 'ready'): void
  (e: 'start'): void
  (e: 'opened'): void
  (e: 'done'): void
}>()

const canvasEl = ref<HTMLCanvasElement | null>(null)
const leaving = ref(false)
const passive = ref(false)

// ---------- 尺寸和节奏 ----------
/** 卡包比卡大一圈 */
const PACK_W = 1.04
const PACK_H = 1.12
/** 封口高度、撕口位置（占卡包高度的比例，从上往下） */
const SEAL = 0.068
const TEAR_Y = 0.112
const ENTER = 0.8
/** 撕到这两处时各升一档，并顿一下 */
const STEPS = [0.36, 0.72]
const STALL = 0.26
const DRAG_SPEED = 1.5
const AUTO_SPEED = 0.7
/** 松手时撕过这么多就自动撕完 */
const AUTO_FINISH = 0.3
const CHARGE = [0.6, 0.75, 1.0, 1.2, 1.25]
const OPEN_AT = 0.1
const EXIT = 1.05
const LIGHT = [0.34, 0.64, 0.95]

/** 三段分别亮到哪一档。好东西在里面时，前两段有一半概率就已经比平时亮 */
function planLevels(best: number): number[] {
  const b = Math.max(0, Math.min(4, Math.round(best)))
  if (b <= 2) return [0, Math.min(1, b), b]
  if (b === 3) return Math.random() < 0.5 ? [0, 1, 3] : [0, 2, 3]
  return Math.random() < 0.5 ? [0, 2, 4] : [1, 3, 4]
}
const levels = planLevels(props.tier)
const bestTier = levels[levels.length - 1]

// ---------- 着色器 ----------
const FRAG_BG = `
precision highp float;
varying vec2 vPos;
uniform vec2 uRes;
uniform vec2 uCenter;
uniform vec2 uOpenC;
uniform float uSize;
uniform float uGlow;
uniform float uBurst;
uniform float uBurstR;
uniform vec3 uColor;
void main() {
  vec2 px = (vPos * 0.5 + 0.5) * uRes;
  // 撕口漏出来的光把卡包周围照亮一圈
  vec2 d = (px - uCenter) / uSize;
  d.x *= 1.3;
  vec3 col = uColor * exp(-dot(d, d) * 3.0) * uGlow * 0.2;
  // 包头飞走时从包口涌出来的光：一团软光加一道往上散的光柱，都不出卡包附近
  vec2 o = (px - uOpenC) / uSize;
  float r = length(o) / max(uBurstR, 0.001);
  col += mix(uColor, vec3(1.0), 0.5) * exp(-r * r * 2.0) * uBurst;
  float up = max(o.y, 0.0);
  float column = exp(-pow(o.x / (0.2 + up * 0.3), 2.0)) * exp(-up * 2.4) * smoothstep(-0.03, 0.05, o.y);
  col += mix(uColor, vec3(1.0), 0.3) * column * uBurst * 0.55;
  gl_FragColor = vec4(col, 0.0);
}
`

/** 卡包画在比它大一圈的矩形里（四周留出光晕的地方），可以绕某个支点平移、旋转、缩放 */
const VERT_PACK = `
attribute vec2 aPos;
uniform vec2 uRes;
uniform vec2 uPackC;
uniform vec2 uPackS;
uniform vec2 uPivot;
uniform vec2 uMove;
uniform float uRot;
uniform float uScale;
uniform float uPad;
varying vec2 vUv;
void main() {
  vec2 uv = mix(vec2(-uPad), vec2(1.0 + uPad), vec2(aPos.x * 0.5 + 0.5, 0.5 - aPos.y * 0.5));
  vUv = uv;
  vec2 p = (uv - uPivot) * uPackS * uScale;
  float c = cos(uRot);
  float s = sin(uRot);
  p = vec2(c * p.x - s * p.y, s * p.x + c * p.y);
  vec2 px = uPackC + (uPivot - 0.5) * uPackS + p + uMove;
  gl_Position = vec4(px.x / uRes.x * 2.0 - 1.0, 1.0 - px.y / uRes.y * 2.0, 0.0, 1.0);
}
`

const FRAG_PACK = `
precision highp float;
varying vec2 vUv;
uniform sampler2D uTex;
uniform float uTexAspect;
uniform vec2 uPackS;
uniform float uTime;
uniform float uPart;
uniform float uCut;
uniform float uTear;
uniform float uDir;
uniform float uOpen;
uniform float uLight;
uniform float uFlash;
uniform float uRimGlow;
uniform float uGuide;
uniform float uGuideA;
uniform float uSheen;
uniform vec2 uLightDir;
uniform vec3 uColor;
uniform float uAlpha;
${GLSL_NOISE}

const float SEAL = ${SEAL.toFixed(4)};
const float TEAR_Y = ${TEAR_Y.toFixed(4)};

float tearLine(float x) {
  return TEAR_Y + (noise(vec2(x * 17.0, 3.1)) - 0.5) * 0.012 + (noise(vec2(x * 83.0, 7.7)) - 0.5) * 0.004;
}

vec2 ngrad(vec2 p) {
  float e = 0.06;
  return vec2(noise(p + vec2(e, 0.0)) - noise(p - vec2(e, 0.0)), noise(p + vec2(0.0, e)) - noise(p - vec2(0.0, e))) / (2.0 * e);
}

void main() {
  vec2 uv = vUv;
  vec2 onePx = 1.0 / uPackS;
  float unit = uPackS.y / 500.0;

  // ---------- 外形：上下锯齿封口，左右两边在撕口处各有一个小三角缺口 ----------
  float teeth = abs(fract(uv.x * 26.0) - 0.5) * 2.0;
  float zig = teeth * 0.009;
  float inside = smoothstep(-onePx.y, onePx.y, uv.y - zig) * smoothstep(-onePx.y, onePx.y, 1.0 - zig - uv.y);
  float fromSide = min(uv.x, 1.0 - uv.x) * uPackS.x;
  float notch = max(0.0, uPackS.x * 0.022 - abs(uv.y - TEAR_Y) * uPackS.y);
  inside *= smoothstep(notch - 1.0, notch + 1.0, fromSide);

  // ---------- 撕口 ----------
  float ty = tearLine(clamp(uv.x, 0.0, 1.0));
  float sd = (uv.y - ty) * uPackS.y;
  float ad = abs(sd);
  if (uCut > 0.5) {
    inside *= uPart < 0.5 ? smoothstep(-1.0, 1.0, sd) : smoothstep(1.0, -1.0, sd);
  }
  float s = uDir > 0.0 ? uv.x : 1.0 - uv.x;
  float since = uTear - s;
  float inX = smoothstep(-0.03, 0.0, uv.x) * smoothstep(-0.03, 0.0, 1.0 - uv.x);
  float torn = (1.0 - uCut) * smoothstep(0.0, 0.004, since) * inX;
  float hw = (0.6 + 1.7 * clamp(since * 6.0, 0.0, 1.0) + uOpen * 3.2) * unit;
  float slit = torn * (1.0 - smoothstep(hw - 0.8, hw + 0.8, ad));
  float edge = torn * exp(-pow((ad - hw) / (1.3 * unit), 2.0));
  float halo = torn * exp(-ad / (13.0 * unit));
  float wide = torn * exp(-ad / (55.0 * unit));
  float tipX = uDir > 0.0 ? uTear : 1.0 - uTear;
  vec2 tipD = (uv - vec2(tipX, tearLine(clamp(tipX, 0.0, 1.0)))) * uPackS;
  float tip = (1.0 - uCut) * step(0.001, uTear) * (1.0 - step(0.999, uTear)) * exp(-length(tipD) / (9.0 * unit));

  // ---------- 表面：卡背星盘 + 金属封口 ----------
  float sealTop = 1.0 - smoothstep(SEAL - onePx.y, SEAL + onePx.y, uv.y);
  float sealBot = smoothstep(1.0 - SEAL - onePx.y, 1.0 - SEAL + onePx.y, uv.y);
  float seal = max(sealTop, sealBot);
  float faceH = 1.0 - 2.0 * SEAL;
  vec2 f = vec2(uv.x, (uv.y - SEAL) / faceH);
  float faceAspect = uPackS.x / (uPackS.y * faceH);
  vec2 k = faceAspect > uTexAspect ? vec2(1.0, uTexAspect / faceAspect) : vec2(faceAspect / uTexAspect, 1.0);
  vec2 tuv = clamp((f - 0.5) * k / 1.13 + 0.5, 0.002, 0.998);
  vec3 art = texture2D(uTex, tuv).rgb;
  float lum = dot(art, vec3(0.2126, 0.7152, 0.0722));
  float gold = smoothstep(0.16, 0.5, lum) * (1.0 - seal);

  // 法线：整包鼓起来；靠近封口处有被压出来的竖褶；全身一层很浅的皱
  vec2 q = vec2(clamp(uv.x, 0.0, 1.0), clamp(f.y, 0.0, 1.0));
  vec2 grad = vec2(cos(3.14159 * q.x) * sin(3.14159 * q.y), sin(3.14159 * q.x) * cos(3.14159 * q.y));
  grad *= vec2(0.32, 0.2) * (1.0 - seal);
  float dSeal = min(abs(uv.y - SEAL), abs(uv.y - (1.0 - SEAL)));
  float creaseAmt = exp(-dSeal / 0.06) * (1.0 - seal);
  grad += ngrad(vec2(uv.x * 30.0, uv.y * 2.4) + 5.0) * vec2(30.0, 2.4) * 0.006 * creaseAmt;
  grad += ngrad(uv * vec2(6.0, 4.5) + 9.0) * vec2(6.0, 4.5) * 0.012;
  // 封口上压出来的一道道竖纹
  grad.x += sin(uv.x * 6.2832 * 56.0) * 0.45 * seal;
  vec3 n = normalize(vec3(-grad, 1.0));

  vec3 L = normalize(vec3(uLightDir, 0.85));
  vec3 Hh = normalize(L + vec3(0.0, 0.0, 1.0));
  float ndl = max(dot(n, L), 0.0);
  float nh = max(dot(n, Hh), 0.0);
  float spec = pow(nh, 70.0);
  float broad = pow(nh, 9.0);

  vec3 sealCol = vec3(0.15, 0.125, 0.085);
  vec3 base = mix(art, sealCol, seal);
  vec3 col = base * (0.62 + 0.55 * ndl);
  // 铝箔反光：主要是暖白，掠过时带一点点彩
  vec3 irid = 0.5 + 0.5 * cos(6.2832 * (vec3(0.0, 0.33, 0.67) + dot(n.xy, vec2(1.7, 1.2)) + uv.y * 0.5));
  vec3 foil = mix(vec3(1.0, 0.94, 0.82), irid, 0.2);
  col += foil * (spec * 0.5 + broad * 0.05) * (0.7 + 0.5 * seal);
  // 金色油墨比底更亮
  col += art * gold * (spec * 1.6 + broad * 0.25);
  // 封口和袋身交界处一条压合线
  float sealLine = exp(-pow((min(abs(uv.y - SEAL), abs(uv.y - 1.0 + SEAL)) * uPackS.y) / (1.2 * unit), 2.0));
  col += vec3(0.5, 0.4, 0.22) * sealLine * 0.35;
  // 斜着扫过的一道亮光
  float sweep = uv.x * 0.7 + uv.y * 0.5;
  col += vec3(1.0, 0.96, 0.88) * exp(-pow((sweep - uSheen) * 7.0, 2.0)) * (0.1 + 0.35 * gold);

  // 引导：撕口位置一排虚线，一点光沿着它跑
  float dash = step(0.45, fract(uv.x * 34.0)) * exp(-ad / (0.9 * unit)) * inX;
  col += vec3(0.85, 0.7, 0.42) * dash * 0.22 * uGuideA;
  float runner = exp(-pow((uv.x - uGuide) * uPackS.x / (22.0 * unit), 2.0)) * exp(-ad / (3.0 * unit));
  col += vec3(1.0, 0.92, 0.75) * runner * 0.9 * uGuideA;

  // ---------- 里面的光 ----------
  vec3 hot = mix(uColor, vec3(1.0), 0.62);
  float begun = step(0.001, uTear) * (1.0 - uCut);
  float below = max(sd, 0.0);
  // 光透过铝箔：撕口下面一片泛色，越憋越往下渗
  col += uColor * wide * uLight * 0.3;
  col += uColor * halo * uLight * (0.7 + uFlash);
  // 星盘的金线被里面的光点亮，从撕口往下传
  float reachV = exp(-below / (140.0 * unit * (0.4 + uLight)));
  float flow = 0.6 + 0.4 * sin(below * 0.06 / unit - uTime * 5.0);
  col += uColor * gold * uLight * reachV * flow * begun * 0.9;
  // 撕开的地方能看到里面：直接是光
  col = mix(col, hot * (1.1 + uLight * 0.8 + uFlash), slit);
  col += hot * edge * (0.6 + uLight + uFlash * 0.6);
  col += hot * tip * (0.8 + uLight) * inside;

  // 包头飞走后，包口一圈还亮着
  float rim = uRimGlow * exp(-ad / (2.6 * unit)) * inX;
  col += hot * rim * 1.6;

  // 卡包外面的光（不占 alpha，只加亮）：撕口两端和尖端漏出来的光、包口往上冒的光
  // 撕开的那一段当成两头圆的线段算距离，光晕是软的，不会被画布矩形切出直边
  float x0 = uDir > 0.0 ? 0.0 : 1.0 - uTear;
  float x1 = uDir > 0.0 ? uTear : 1.0;
  float segD = length(vec2(max(max(x0 - uv.x, uv.x - x1), 0.0) * uPackS.x, sd));
  float segGlow = (1.0 - uCut) * step(0.001, uTear) * exp(-segD / (16.0 * unit));
  float sideFall = exp(-max(max(-uv.x, uv.x - 1.0), 0.0) * uPackS.x / (12.0 * unit));
  vec3 outer = vec3(0.0);
  outer += uColor * segGlow * uLight * 0.55 * (1.0 - inside);
  outer += hot * tip * (0.7 + uLight) * (1.0 - inside);
  float aboveOpen = (1.0 - uPart) * uCut * smoothstep(1.0, -1.0, sd) * sideFall;
  outer += hot * uRimGlow * exp(-ad / (24.0 * unit)) * aboveOpen * 0.8;

  float a = inside * uAlpha;
  gl_FragColor = vec4(col * a + outer * uAlpha, a);
}
`

// ---------- 状态 ----------
let gl: WebGLRenderingContext | null = null
let raf = 0
let disposed = false
let started = false
let start = 0
let lastNow = 0
let dpr = 1
let texAspect = 760 / 1064
const timers: number[] = []

let bgProg: FxProgram
let packProg: FxProgram
let quad: WebGLBuffer
let tex: WebGLTexture
let particles: ParticleSystem

let readySent = false
let startSent = false
let openedSent = false
let leavingStarted = false

/** 撕口：显示进度追着目标走，限速、过坎停顿 */
let tear = 0
let target = 0
let dir = 1
let mode: 'idle' | 'drag' | 'auto' = 'idle'
let stallUntil = 0
let crossed = 0
let tornAt = -1
let detachAt = -1

let levelFrom = levels[0]
let levelTo = levels[0]
let levelAt = 0
let flashAt = -10
let shakeAt = -10
let shakeSpin = 0
let light = 0
let lightDir: [number, number] = [-0.4, -0.6]
let lightAim: [number, number] = [-0.4, -0.6]
let hoverAt = -10

/** 每帧更新：卡包在屏幕上的中心和大小（设备像素） */
let cx = 0
let cy = 0
let pw = 1
let ph = 1

let down: { x: number; y: number; t: number; from: number } | null = null
let dragging = false

const now = () => (performance.now() - start) / 1000

function levelNow(t: number) {
  return levelFrom + (levelTo - levelFrom) * easeOut(span(t, levelAt, levelAt + 0.3))
}

function beginTear() {
  if (startSent) return
  startSent = true
  emit('start')
}

/** 撕口尖端在屏幕上的位置 */
function tipPos(): [number, number] {
  const x = dir > 0 ? tear : 1 - tear
  return [cx + (x - 0.5) * pw, cy + (TEAR_Y - 0.5) * ph]
}

function escalate(t: number) {
  levelFrom = levelNow(t)
  levelTo = levels[crossed]
  levelAt = t
  flashAt = t
  shakeAt = t
  shakeSpin = (Math.random() < 0.5 ? -1 : 1) * (0.012 + crossed * 0.006)
  stallUntil = t + STALL
  const [x, y] = tipPos()
  spawnBurst(particles, x, y, pw * 0.04, ph * 0.02, tierColor(levelTo), 26 + crossed * 16, dpr, 0.5 + crossed * 0.1)
}

function detach(t: number) {
  if (detachAt >= 0) return
  detachAt = t
  passive.value = true
  const color = tierColor(bestTier)
  const oy = cy + (TEAR_Y - 0.5) * ph
  spawnBurst(particles, cx, oy - ph * 0.04, pw * 0.9, ph * 0.08, color, 120 + bestTier * 50, dpr, 0.9 + bestTier * 0.12)
  for (let i = 0; i < 36; i++) {
    particles.add({
      x: cx + (Math.random() - 0.5) * pw * 0.9,
      y: oy - Math.random() * ph * 0.3,
      vx: (Math.random() - 0.5) * 50 * dpr,
      vy: (-30 - Math.random() * 60) * dpr,
      life: 1.6 + Math.random() * 1.4,
      size: (1 + Math.random() * 2) * dpr,
      r: color[0] * 0.5 + 0.5,
      g: color[1] * 0.5 + 0.5,
      b: color[2] * 0.5 + 0.5,
      drag: 0.6,
      twinkle: 6 + Math.random() * 9
    })
  }
}

/** 键盘或外部调用：自动撕开；撕完在憋光时再调一次就直接打开 */
function tearOpen() {
  if (!started || detachAt >= 0) return
  const t = now()
  if (tornAt >= 0) {
    if (t - tornAt > 0.25) detach(t)
    return
  }
  mode = 'auto'
  target = 1
  beginTear()
}

defineExpose({ tear: tearOpen })

// ---------- 指针 ----------
function onPointerDown(e: PointerEvent) {
  if (!started || detachAt >= 0) return
  const t = now()
  if (tornAt >= 0) {
    if (t - tornAt > 0.25) detach(t)
    return
  }
  if (t < ENTER * 0.6) return
  down = { x: e.clientX, y: e.clientY, t, from: target }
  dragging = false
  try {
    canvasEl.value?.setPointerCapture(e.pointerId)
  } catch {
    // 某些浏览器在指针已抬起时会抛错，忽略
  }
}

function onPointerMove(e: PointerEvent) {
  // 鼠标在卡包上晃，反光跟着走
  const lx = Math.max(-1, Math.min(1, (e.clientX * dpr - cx) / pw))
  const ly = Math.max(-1, Math.min(1, (e.clientY * dpr - cy) / ph))
  lightAim = [lx * 0.9 - 0.1, ly * 0.9 - 0.25]
  hoverAt = now()
  if (!down || tornAt >= 0) return
  const dx = e.clientX - down.x
  if (!dragging && Math.abs(dx) > 6) {
    dragging = true
    if (!startSent) dir = dx > 0 ? 1 : -1
    mode = 'drag'
    beginTear()
  }
  if (dragging) {
    const progress = ((dir * dx * dpr) / pw) * 1.2
    target = Math.min(1, Math.max(target, down.from + progress))
  }
}

function onPointerUp() {
  if (!down) return
  if (!dragging) {
    // 点一下：自动撕
    mode = 'auto'
    target = 1
    beginTear()
  } else if (target >= AUTO_FINISH) {
    mode = 'auto'
    target = 1
  } else {
    mode = 'idle'
  }
  down = null
  dragging = false
}

function onPointerCancel() {
  down = null
  dragging = false
  if (mode === 'drag') mode = target >= AUTO_FINISH ? 'auto' : 'idle'
  if (mode === 'auto') target = 1
}

// ---------- 渲染 ----------
function resize() {
  const canvas = canvasEl.value
  if (!canvas) return
  dpr = fxPixelRatio()
  canvas.width = Math.round(window.innerWidth * dpr)
  canvas.height = Math.round(window.innerHeight * dpr)
}

function drawPack(
  g: WebGLRenderingContext,
  o: { part: number; cut: number; pivot: [number, number]; mx: number; my: number; rot: number; scale: number; alpha: number }
) {
  g.uniform2f(packProg.u('uPivot'), o.pivot[0], o.pivot[1])
  g.uniform2f(packProg.u('uMove'), o.mx, o.my)
  g.uniform1f(packProg.u('uRot'), o.rot)
  g.uniform1f(packProg.u('uScale'), o.scale)
  g.uniform1f(packProg.u('uPart'), o.part)
  g.uniform1f(packProg.u('uCut'), o.cut)
  g.uniform1f(packProg.u('uAlpha'), o.alpha)
  g.drawArrays(g.TRIANGLE_STRIP, 0, 4)
}

function frame(nowMs: number) {
  raf = 0
  if (disposed || !gl) return
  const g = gl
  const canvas = canvasEl.value!
  const dt = lastNow ? Math.min(0.05, (nowMs - lastNow) / 1000) : 1 / 60
  lastNow = nowMs
  const t = now()
  const W = canvas.width
  const H = canvas.height

  const rect = props.getTargetRect()
  const cw = (rect?.width ?? 280) * dpr
  const ch = (rect?.height ?? 392) * dpr
  cx = rect ? (rect.left + rect.width / 2) * dpr : W / 2
  cy = rect ? (rect.top + rect.height / 2) * dpr : H / 2
  pw = cw * PACK_W
  ph = ch * PACK_H

  // ---------- 撕口推进 ----------
  if (!readySent && t >= ENTER) {
    readySent = true
    emit('ready')
  }
  const before = tear
  if (tornAt < 0 && tear < target && t >= stallUntil) {
    let next = Math.min(target, tear + (mode === 'auto' ? AUTO_SPEED : DRAG_SPEED) * dt)
    if (crossed < STEPS.length && next >= STEPS[crossed]) {
      next = STEPS[crossed]
      crossed++
      tear = next
      escalate(t)
    }
    tear = next
    if (tear >= 1) {
      tear = 1
      tornAt = t
    }
  }
  const tearing = tear > before
  if (tornAt >= 0 && detachAt < 0 && t >= tornAt + CHARGE[bestTier]) detach(t)
  const tb = detachAt >= 0 ? t - detachAt : -1
  if (tb >= OPEN_AT && !openedSent) {
    openedSent = true
    emit('opened')
  }
  if (tb >= EXIT && !leavingStarted) {
    leavingStarted = true
    leaving.value = true
    timers.push(window.setTimeout(() => emit('done'), 360))
  }

  // ---------- 数值 ----------
  const level = startSent ? levelNow(t) : levels[0]
  const color: Vec3 = tierColor(level)
  const chargeP = tornAt >= 0 ? span(t, tornAt, tornAt + CHARGE[bestTier]) : 0
  let aim = startSent ? LIGHT[Math.min(crossed, LIGHT.length - 1)] : 0
  if (tornAt >= 0) aim = 1 + 0.8 * easeIn(chargeP) + 0.12 * Math.sin(t * (9 + 16 * chargeP)) * chargeP
  if (tb >= 0) aim = 0
  light += (aim - light) * (1 - Math.exp(-dt * 8))
  const flash = Math.exp(-Math.max(0, t - flashAt) * 7) * 0.8 + (tb >= 0 ? Math.exp(-tb * 6) * 1.1 : 0)

  // 反光：鼠标停下一会儿后慢慢回到自己转
  const idleAim: [number, number] = [-0.35 + 0.3 * Math.sin(t * 0.55), -0.55 + 0.18 * Math.cos(t * 0.42)]
  const useAim = t - hoverAt < 1.5 ? lightAim : idleAim
  const kl = 1 - Math.exp(-dt * 4)
  lightDir = [lightDir[0] + (useAim[0] - lightDir[0]) * kl, lightDir[1] + (useAim[1] - lightDir[1]) * kl]

  // 整包：从下面浮上来、轻轻呼吸、过坎时一震、憋光时发抖
  const enterP = easeOut(span(t, 0.02, ENTER))
  let mx = 0
  let my = (1 - enterP) * ph * 0.16 + Math.sin(t * 1.3) * ph * 0.004
  let rot = (1 - enterP) * -0.05 + Math.sin(t * 0.8) * 0.006
  const ks = t - shakeAt
  if (ks >= 0 && ks < 0.6) {
    const amp = ph * (0.006 + crossed * 0.003) * Math.exp(-ks * 10) * Math.cos(ks * 44)
    my += amp
    rot += shakeSpin * Math.exp(-ks * 9) * Math.cos(ks * 30)
  }
  if (chargeP > 0 && tb < 0) {
    const amp = ph * 0.0035 * chargeP * chargeP
    mx += (Math.sin(nowMs * 0.091) + Math.sin(nowMs * 0.153)) * amp
    my += (Math.cos(nowMs * 0.107) + Math.sin(nowMs * 0.067)) * amp
  }
  const packAlpha = sat(span(t, 0.02, 0.3))

  // 撕的时候尖端迸火星和碎箔
  if (tearing && particles && !particles.full) {
    const [x, y] = tipPos()
    const c = tierColor(level)
    const n = 1 + (Math.random() < 0.5 ? 1 : 0)
    for (let i = 0; i < n; i++) {
      const ang = -Math.PI / 2 + (Math.random() - 0.5) * 1.8 + dir * 0.5
      const v = (60 + Math.random() * 200) * dpr
      particles.add({
        x,
        y: y + my,
        vx: Math.cos(ang) * v,
        vy: Math.sin(ang) * v,
        life: 0.4 + Math.random() * 0.5,
        size: (1.2 + Math.random() * 2.2) * dpr,
        r: c[0] * 0.6 + 0.4,
        g: c[1] * 0.6 + 0.4,
        b: c[2] * 0.6 + 0.4,
        drag: 2.2,
        gravity: 260 * dpr
      })
    }
    if (Math.random() < 0.35) {
      particles.add({
        x,
        y: y + my,
        vx: (Math.random() - 0.5) * 120 * dpr,
        vy: (-60 - Math.random() * 90) * dpr,
        life: 0.7 + Math.random() * 0.5,
        size: (1.4 + Math.random() * 1.6) * dpr,
        r: 0.55,
        g: 0.46,
        b: 0.3,
        drag: 1.6,
        gravity: 700 * dpr
      })
    }
  }
  if (tb >= 0 && tb < 0.8 && Math.random() < 0.5) spawnDust(particles, cx, cy + (TEAR_Y - 0.5) * ph, pw * 0.4, ph * 0.3, tierColor(bestTier), dpr)
  particles.step(dt)

  // ---------- 底：只加光 ----------
  g.viewport(0, 0, W, H)
  g.clearColor(0, 0, 0, 0)
  g.clear(g.COLOR_BUFFER_BIT)
  g.disable(g.BLEND)
  g.useProgram(bgProg.program)
  bindQuad(g, quad, bgProg)
  const bodyDrop = tb >= 0 ? easeIn(span(tb, 0.16, EXIT)) * ph * 0.85 : 0
  const openY = cy + (TEAR_Y - 0.5) * ph + my + bodyDrop * 0.15
  g.uniform2f(bgProg.u('uRes'), W, H)
  g.uniform2f(bgProg.u('uCenter'), cx, H - (cy + my))
  g.uniform2f(bgProg.u('uOpenC'), cx, H - openY)
  g.uniform1f(bgProg.u('uSize'), ph)
  g.uniform1f(bgProg.u('uGlow'), (tb >= 0 ? 0 : Math.min(1.8, light)) + flash * 0.2)
  g.uniform1f(bgProg.u('uBurst'), tb >= 0 ? (0.9 + bestTier * 0.2) * Math.exp(-tb * 2.4) * sat(tb / 0.04) : 0)
  g.uniform1f(bgProg.u('uBurstR'), 0.18 + Math.max(0, tb) * 0.5)
  g.uniform3f(bgProg.u('uColor'), color[0], color[1], color[2])
  g.drawArrays(g.TRIANGLE_STRIP, 0, 4)

  // ---------- 卡包 ----------
  if (tb < EXIT + 0.4) {
    g.enable(g.BLEND)
    g.blendFunc(g.ONE, g.ONE_MINUS_SRC_ALPHA)
    g.useProgram(packProg.program)
    bindQuad(g, quad, packProg)
    g.uniform2f(packProg.u('uRes'), W, H)
    g.uniform2f(packProg.u('uPackC'), cx, cy)
    g.uniform2f(packProg.u('uPackS'), pw, ph)
    g.uniform1f(packProg.u('uPad'), 0.2)
    g.uniform1f(packProg.u('uTexAspect'), texAspect)
    g.uniform1f(packProg.u('uTime'), t)
    g.uniform1f(packProg.u('uTear'), tear)
    g.uniform1f(packProg.u('uDir'), dir)
    g.uniform1f(packProg.u('uOpen'), easeIn(chargeP))
    g.uniform1f(packProg.u('uLight'), light)
    g.uniform1f(packProg.u('uFlash'), flash)
    g.uniform1f(packProg.u('uRimGlow'), tb >= 0 ? (1.1 + bestTier * 0.15) * Math.exp(-tb * 2.2) : 0)
    // 引导：进场后还没动手时，撕口处的虚线淡入，一点光沿它跑
    const guideA = startSent ? 0 : span(t, ENTER + 0.4, ENTER + 1.0)
    const cyc = Math.max(0, t - ENTER - 0.4) % 2.2
    g.uniform1f(packProg.u('uGuide'), cyc < 1.3 ? -0.05 + (cyc / 1.3) * 1.1 : -1)
    g.uniform1f(packProg.u('uGuideA'), guideA)
    // 进场时扫一道光，之后每 4 秒一道
    const sheenT = t < ENTER + 0.6 ? span(t, 0.2, ENTER + 0.6) : startSent ? -1 : ((t - ENTER - 0.6) % 4) / 1.1
    g.uniform1f(packProg.u('uSheen'), sheenT >= 0 && sheenT <= 1 ? -0.3 + sheenT * 1.9 : -9)
    g.uniform2f(packProg.u('uLightDir'), lightDir[0], lightDir[1])
    g.uniform3f(packProg.u('uColor'), color[0], color[1], color[2])
    g.activeTexture(g.TEXTURE0)
    g.bindTexture(g.TEXTURE_2D, tex)
    g.uniform1i(packProg.u('uTex'), 0)

    if (tb < 0) {
      drawPack(g, { part: 0, cut: 0, pivot: [0.5, 0.5], mx, my, rot, scale: 1, alpha: packAlpha })
    } else {
      // 包身往下退、变淡
      const bodyAlpha = 1 - span(tb, 0.45, EXIT)
      drawPack(g, { part: 0, cut: 1, pivot: [0.5, 0.5], mx, my: my + bodyDrop, rot, scale: 1 - 0.04 * span(tb, 0.2, EXIT), alpha: bodyAlpha })
      // 包头往撕的方向上方飞出去，打着转落下
      const tt = tb
      const sx = dir * pw * (0.6 * tt + 0.15 * easeOut(tt / 0.3))
      const sy = ph * (-0.9 * tt + 1.6 * tt * tt)
      const sr = dir * (1.6 * tt + 0.25 * easeOut(tt / 0.25))
      const stripAlpha = 1 - span(tt, 0.35, 0.75)
      if (stripAlpha > 0) drawPack(g, { part: 1, cut: 1, pivot: [0.5, TEAR_Y * 0.5], mx: mx + sx, my: my + sy, rot: rot + sr, scale: 1, alpha: stripAlpha })
    }
  }

  particles.draw(W, H, t)
  raf = requestAnimationFrame(frame)
}

function bail() {
  emit('ready')
  emit('start')
  emit('opened')
  emit('done')
}

onMounted(async () => {
  if (!canAnimate()) {
    bail()
    return
  }
  resize()
  window.addEventListener('resize', resize)
  try {
    gl = createFxContext(canvasEl.value!)
    if (!gl) throw new Error('webgl unavailable')
    const img = await loadImage(CARD_BACK_URL)
    if (disposed) return
    texAspect = img.naturalWidth / Math.max(1, img.naturalHeight)
    bgProg = createProgram(gl, VERT_FULLSCREEN, FRAG_BG)
    packProg = createProgram(gl, VERT_PACK, FRAG_PACK)
    quad = createQuad(gl)
    tex = createTexture(gl, img)
    particles = new ParticleSystem(gl, 800)
  } catch {
    bail()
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
.pack-fx {
  position: fixed;
  inset: 0;
  width: 100vw;
  height: 100vh;
  z-index: 2;
  cursor: grab;
  touch-action: none;
  transition: opacity 0.36s ease;
}

.pack-fx.is-passive {
  pointer-events: none;
}

.pack-fx.is-leaving {
  opacity: 0;
}
</style>
