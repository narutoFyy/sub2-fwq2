<template>
  <canvas ref="canvasEl" class="ur-reveal" :class="{ 'is-leaving': leaving }" aria-hidden="true" />
</template>

<script setup lang="ts">
// UR 抽中演出：全屏 WebGL。
// 蓄力：卡背金线从中心沿线条点亮、卡片推近 → 裂开：发光裂纹 → 爆发：卡背沿噪声烧穿露出卡面，
// 粒子飞散 + 冲击波 + 顿帧 → 落定：卡面回到原位，星尘慢慢落下。结束后交给 HoloCard 接管。
import { onBeforeUnmount, onMounted, ref } from 'vue'
import { loadImage } from '../holo/renderer'

const props = defineProps<{
  backUrl: string
  frontUrl: string
  /** 卡片最终停留的位置（视口坐标），演出结束时卡面与它对齐 */
  getTargetRect: () => DOMRect | null
}>()

const emit = defineEmits<{ (e: 'revealed'): void; (e: 'done'): void }>()

const canvasEl = ref<HTMLCanvasElement | null>(null)
const leaving = ref(false)

// ---------- 时间线（秒） ----------
const T = {
  crackStart: 1.6,
  dimIn: 0.7,
  chargeStart: 0.6,
  chargeEnd: 3.1,
  crackEnd: 4.5,
  hitStop: 0.38,
  burnEnd: 5.7,
  settleEnd: 7.0
}

// 心跳：越来越快的脉冲，爆发前最急
function heartbeat(t: number) {
  if (t < T.chargeStart || t > T.crackEnd) return 0
  const phi = (t - T.chargeStart) * 1.1 + Math.pow(t - T.chargeStart, 2) * 0.22
  const x = phi - Math.floor(phi)
  // 两下一组：咚-咚
  return Math.exp(-Math.pow((x - 0.08) * 26, 2)) + 0.6 * Math.exp(-Math.pow((x - 0.24) * 26, 2))
}

const VERT_QUAD = `
attribute vec2 aPos;
uniform vec4 uRect; // 中心与半宽高（NDC）
varying vec2 vUv;
void main() {
  vUv = aPos * vec2(0.5, -0.5) + 0.5;
  gl_Position = vec4(uRect.xy + aPos * uRect.zw, 0.0, 1.0);
}
`

const FRAG_CARD = `
precision highp float;
varying vec2 vUv;
uniform sampler2D uBack;
uniform sampler2D uFront;
uniform float uTime;
uniform float uCharge;
uniform float uCrack;
uniform float uBurn;
uniform float uFlash;
uniform float uBeat;
uniform vec2 uSize; // 卡片像素尺寸

float luma(vec3 c) { return dot(c, vec3(0.2126, 0.7152, 0.0722)); }
float hash(vec2 p) { return fract(sin(dot(p, vec2(127.1, 311.7))) * 43758.5453); }
float noise(vec2 p) {
  vec2 i = floor(p);
  vec2 f = fract(p);
  vec2 u = f * f * (3.0 - 2.0 * f);
  return mix(mix(hash(i), hash(i + vec2(1.0, 0.0)), u.x), mix(hash(i + vec2(0.0, 1.0)), hash(i + vec2(1.0, 1.0)), u.x), u.y);
}
float fbm(vec2 p) {
  float v = 0.0;
  float a = 0.5;
  for (int i = 0; i < 5; i++) {
    v += a * noise(p);
    p = p * 2.03 + 11.7;
    a *= 0.5;
  }
  return v;
}

// 圆角矩形遮罩
float cardMask(vec2 uv) {
  vec2 p = (uv - 0.5) * uSize;
  vec2 hs = uSize * 0.5 - vec2(uSize.x * 0.046);
  float r = uSize.x * 0.046;
  vec2 q = abs(p) - hs;
  float d = length(max(q, 0.0)) + min(max(q.x, q.y), 0.0) - r;
  return 1.0 - smoothstep(-1.0, 1.0, d);
}

void main() {
  vec2 uv = vUv;
  float mask = cardMask(uv);
  if (mask <= 0.0) discard;

  vec2 c = (uv - 0.5) * vec2(1.0, 1.4);
  float dist = length(c);

  vec3 back = texture2D(uBack, uv).rgb;
  vec3 front = texture2D(uFront, uv).rgb;
  float gold = smoothstep(0.22, 0.55, luma(back)) * smoothstep(0.0, 0.08, back.r - back.b);

  vec3 hot = vec3(1.0, 0.93, 0.78);
  vec3 ice = vec3(0.72, 0.86, 1.0);

  // 蓄力：金线由中心向外点亮，最前沿有一道更亮的电流
  float reach = uCharge * 0.95;
  float lit = 1.0 - smoothstep(reach - 0.04, reach, dist);
  float front_ = exp(-pow((dist - reach) * 26.0, 2.0)) * step(0.001, uCharge);
  float flicker = 0.85 + 0.15 * sin(uTime * 40.0 + dist * 60.0);
  vec3 col = back * (1.0 - 0.55 * uCharge);
  col += gold * vec3(1.0, 0.78, 0.42) * (lit * (1.1 + 0.5 * uBeat) + front_ * 4.0) * flicker * uCharge;
  col += hot * front_ * 0.12 * uCharge;

  // 裂开：沿噪声等值线长出发光裂纹，从中心向外蔓延
  // 裂纹：噪声等值线，按梯度换算成像素宽度，得到粗细一致、边缘锐利的细线
  vec2 e = vec2(1.0 / uSize.x, 0.0);
  float crackCore = 0.0;
  float crackHalo = 0.0;
  if (uCrack > 0.001) {
    vec2 sc1 = vec2(4.0, 5.6);
    float n = fbm(uv * sc1 + 3.1);
    float gx = fbm((uv + e.xy) * sc1 + 3.1) - n;
    float gy = fbm((uv + e.yx * 1.4) * sc1 + 3.1) - n;
    float pxDist = abs(n - 0.5) / max(length(vec2(gx, gy)), 1e-5);
    crackCore = 1.0 - smoothstep(0.4, 1.4, pxDist);
    crackHalo = exp(-pxDist * 0.22);
    vec2 sc2 = vec2(10.0, 14.0);
    float m2 = fbm(uv * sc2 + 7.3);
    float hx = fbm((uv + e.xy) * sc2 + 7.3) - m2;
    float hy = fbm((uv + e.yx * 1.4) * sc2 + 7.3) - m2;
    float pd2 = abs(m2 - 0.5) / max(length(vec2(hx, hy)), 1e-5);
    // 细支裂纹只出现在主裂纹附近
    float branch = (1.0 - smoothstep(0.3, 1.0, pd2)) * smoothstep(0.02, 0.25, crackHalo);
    crackCore = max(crackCore, branch * 0.65);
  }
  float crackReach = 1.0 - smoothstep(uCrack * 0.9 - 0.035, uCrack * 0.9, dist);
  col *= 1.0 - crackHalo * crackReach * 0.35;
  col += vec3(1.0, 0.98, 0.94) * crackCore * crackReach * 1.6;
  col += mix(vec3(1.0, 0.72, 0.35), ice, 0.35) * crackHalo * crackReach * 0.55;

  // 爆发：卡背沿噪声烧穿，边缘是白热的燃烧带
  float m = fbm(uv * 3.2 + 1.7) * 0.7 + dist * 0.75;
  float th = uBurn * 1.25;
  float alive = step(0.001, uBurn) * (1.0 - smoothstep(0.9, 1.0, uBurn));
  float revealed = 1.0 - smoothstep(th - 0.004, th + 0.004, m);
  float ahead = m - th; // >0 尚未烧到
  float char_ = smoothstep(0.06, 0.0, ahead) * step(0.0, ahead) * alive;
  col *= 1.0 - char_ * 0.75; // 烧到之前先焦黑
  col = mix(col, front, revealed);
  float coreE = exp(-pow(ahead * 140.0, 2.0)) * alive;
  float midE = exp(-pow(ahead * 45.0, 2.0)) * alive;
  float outE = exp(-pow((ahead + 0.02) * 18.0, 2.0)) * alive * revealed;
  col += vec3(1.0, 0.99, 0.95) * coreE * 1.5;
  col += vec3(1.0, 0.68, 0.28) * midE * 0.9;
  col += ice * outE * 0.25;

  // 闪光
  col += hot * uFlash * 0.35 * (1.0 - dist);

  // 卡片边缘的细光边
  float rim = 1.0 - smoothstep(0.0, 0.02, min(min(uv.x, 1.0 - uv.x), min(uv.y, 1.0 - uv.y) * 1.4));
  col += hot * rim * (0.15 * uCharge + 0.4 * uFlash);

  gl_FragColor = vec4(col * mask, mask);
}
`

const VERT_POINTS = `
attribute vec2 aPos;   // NDC
attribute float aSize; // 像素
attribute vec4 aColor;
varying vec4 vColor;
void main() {
  vColor = aColor;
  gl_PointSize = aSize;
  gl_Position = vec4(aPos, 0.0, 1.0);
}
`

const FRAG_POINTS = `
precision mediump float;
varying vec4 vColor;
void main() {
  vec2 p = gl_PointCoord - 0.5;
  float d = length(p);
  float core = exp(-d * d * 140.0);
  float glow = exp(-d * d * 22.0) * 0.25;
  // 十字星芒：细长的两道光
  float arms = exp(-abs(p.x) * 70.0) * exp(-abs(p.y) * 7.0) + exp(-abs(p.y) * 70.0) * exp(-abs(p.x) * 7.0);
  float a = (core + glow + arms * 0.55) * vColor.a;
  gl_FragColor = vec4(vColor.rgb * a, 0.0);
}
`

const VERT_LINES = `
attribute vec2 aPos;
attribute vec4 aColor;
varying vec4 vColor;
void main() {
  vColor = aColor;
  gl_Position = vec4(aPos, 0.0, 1.0);
}
`

const FRAG_LINES = `
precision mediump float;
varying vec4 vColor;
void main() {
  gl_FragColor = vec4(vColor.rgb * vColor.a, 0.0);
}
`

const VERT_FULL = `
attribute vec2 aPos;
varying vec2 vPos;
void main() {
  vPos = aPos;
  gl_Position = vec4(aPos, 0.0, 1.0);
}
`

// 全屏：压暗底、卡片背后的辉光、冲击波光环
const FRAG_FULL = `
precision highp float;
varying vec2 vPos;
uniform vec2 uRes;
uniform vec2 uCenter;  // 像素
uniform float uDim;
uniform float uGlow;
uniform float uRing;   // 冲击波半径（像素），<0 表示没有
uniform float uRingA;
uniform float uCardH;
void main() {
  vec2 px = (vPos * 0.5 + 0.5) * uRes;
  float d = length(px - uCenter);
  vec3 col = vec3(0.0);
  float vign = smoothstep(uRes.y * 1.1, uRes.y * 0.2, d);
  col += vec3(0.02, 0.018, 0.014) * vign * uDim;
  float glow = exp(-pow(d / (uCardH * 0.62), 2.0));
  col += vec3(1.0, 0.88, 0.66) * glow * uGlow * 0.32;
  col += vec3(0.55, 0.7, 1.0) * exp(-pow(d / (uCardH * 1.1), 2.0)) * uGlow * 0.05;
  if (uRing > 0.0) {
    float w = uCardH * 0.012;
    float ring = exp(-pow((d - uRing) / w, 2.0));
    float inner = exp(-pow((d - uRing * 0.9) / (w * 5.0), 2.0)) * 0.18;
    col += mix(vec3(1.0, 0.92, 0.76), vec3(0.7, 0.85, 1.0), 0.35) * (ring + inner) * uRingA;
  }
  gl_FragColor = vec4(col, uDim * 0.94);
}
`

interface Particle {
  x: number
  y: number
  vx: number
  vy: number
  life: number
  age: number
  size: number
  r: number
  g: number
  b: number
  drag: number
  gravity: number
  streak: boolean
}

const MAX_PARTICLES = 520

let gl: WebGLRenderingContext | null = null
let raf = 0
let disposed = false
let start = 0
let pausedFor = 0
let lastNow = 0
let burstDone = false
let revealedEmitted = false
let dustSpawned = 0
const particles: Particle[] = []
const timers: number[] = []

function sat(x: number) {
  return Math.min(1, Math.max(0, x))
}
function easeInOut(x: number) {
  x = sat(x)
  return x < 0.5 ? 4 * x * x * x : 1 - Math.pow(-2 * x + 2, 3) / 2
}
function easeOut(x: number) {
  x = sat(x)
  return 1 - Math.pow(1 - x, 3)
}
function easeInOutSine(x: number) {
  x = sat(x)
  return -(Math.cos(Math.PI * x) - 1) / 2
}
function span(t: number, a: number, b: number) {
  return sat((t - a) / (b - a))
}

function compile(type: number, src: string) {
  const g = gl!
  const s = g.createShader(type)!
  g.shaderSource(s, src)
  g.compileShader(s)
  if (!g.getShaderParameter(s, g.COMPILE_STATUS)) throw new Error(g.getShaderInfoLog(s) || 'shader compile failed')
  return s
}
function program(vs: string, fs: string) {
  const g = gl!
  const p = g.createProgram()!
  g.attachShader(p, compile(g.VERTEX_SHADER, vs))
  g.attachShader(p, compile(g.FRAGMENT_SHADER, fs))
  g.linkProgram(p)
  if (!g.getProgramParameter(p, g.LINK_STATUS)) throw new Error(g.getProgramInfoLog(p) || 'program link failed')
  return p
}
function texture(img: HTMLImageElement) {
  const g = gl!
  const t = g.createTexture()!
  g.bindTexture(g.TEXTURE_2D, t)
  g.texParameteri(g.TEXTURE_2D, g.TEXTURE_WRAP_S, g.CLAMP_TO_EDGE)
  g.texParameteri(g.TEXTURE_2D, g.TEXTURE_WRAP_T, g.CLAMP_TO_EDGE)
  g.texParameteri(g.TEXTURE_2D, g.TEXTURE_MIN_FILTER, g.LINEAR)
  g.texParameteri(g.TEXTURE_2D, g.TEXTURE_MAG_FILTER, g.LINEAR)
  g.texImage2D(g.TEXTURE_2D, 0, g.RGBA, g.RGBA, g.UNSIGNED_BYTE, img)
  return t
}

let cardProg: WebGLProgram
let pointProg: WebGLProgram
let lineProg: WebGLProgram
let lineBuf: WebGLBuffer
const lineData = new Float32Array(MAX_PARTICLES * 12)
let fullProg: WebGLProgram
let quadBuf: WebGLBuffer
let pointBuf: WebGLBuffer
let texBack: WebGLTexture
let texFront: WebGLTexture
const pointData = new Float32Array(MAX_PARTICLES * 7)
let dpr = 1

function spawnBurst(cx: number, cy: number, w: number, h: number) {
  const count = window.innerWidth < 640 ? 220 : 420
  for (let i = 0; i < count && particles.length < MAX_PARTICLES; i++) {
    const ang = Math.random() * Math.PI * 2
    // 从卡片内部沿烧穿方向向外喷
    const rr = Math.sqrt(Math.random())
    const x = cx + Math.cos(ang) * rr * w * 0.5
    const y = cy + Math.sin(ang) * rr * h * 0.5
    const speed = (180 + Math.random() * 720) * dpr
    const hot = Math.random()
    particles.push({
      x,
      y,
      vx: Math.cos(ang) * speed,
      vy: Math.sin(ang) * speed - 60 * dpr,
      life: 0.7 + Math.random() * 1.3,
      age: 0,
      size: (4 + Math.random() * Math.random() * 18) * dpr,
      r: hot < 0.7 ? 1.0 : 0.75,
      g: hot < 0.7 ? 0.86 + Math.random() * 0.1 : 0.88,
      b: hot < 0.7 ? 0.6 + Math.random() * 0.25 : 1.0,
      drag: 2.2 + Math.random() * 1.6,
      gravity: 40 * dpr,
      streak: Math.random() < 0.78
    })
  }
}

function spawnDust(cx: number, cy: number, w: number, h: number) {
  if (particles.length >= MAX_PARTICLES) return
  particles.push({
    x: cx + (Math.random() - 0.5) * w * 1.8,
    y: cy - h * (0.3 + Math.random() * 0.6),
    vx: (Math.random() - 0.5) * 20 * dpr,
    vy: (20 + Math.random() * 40) * dpr,
    life: 1.6 + Math.random() * 1.6,
    age: 0,
    size: (5 + Math.random() * 9) * dpr,
    r: 1,
    g: 0.92,
    b: 0.75,
    drag: 0.4,
    gravity: 0,
    streak: false
  })
}

function frame(now: number) {
  raf = 0
  if (disposed || !gl) return
  const g = gl
  const canvas = canvasEl.value!
  const dtRaw = lastNow ? Math.min(0.05, (now - lastNow) / 1000) : 1 / 60
  lastNow = now

  // 顿帧：爆发那一刻停住 hitStop 秒
  let t = (now - start) / 1000 - pausedFor
  if (t >= T.crackEnd && pausedFor === 0) {
    pausedFor = T.hitStop
    t = T.crackEnd
  }
  const frozen = t >= T.crackEnd - 1e-3 && (now - start) / 1000 < T.crackEnd + T.hitStop
  const dt = frozen ? 0 : dtRaw

  const W = canvas.width
  const H = canvas.height
  const rect = props.getTargetRect()
  const cw = (rect?.width ?? 300) * dpr
  const ch = (rect?.height ?? 420) * dpr
  const cx = rect ? (rect.left + rect.width / 2) * dpr : W / 2
  const cy = rect ? (rect.top + rect.height / 2) * dpr : H / 2

  // ---------- 各阶段进度 ----------
  const dim = easeOut(span(t, 0, T.dimIn))
  const charge = easeInOut(span(t, T.chargeStart, T.chargeEnd))
  // 裂纹从蓄力中段开始，从中心匀速而稳定地向外延伸，直到爆开那一刻刚好爬满整张卡
  const crack = easeInOutSine(span(t, T.crackStart, T.crackEnd))
  const beat = heartbeat(t)
  const burnP = span(t, T.crackEnd, T.burnEnd)
  const burn = easeOut(burnP)
  const flash = t >= T.crackEnd ? Math.exp(-(t - T.crackEnd) * 9) * 0.8 : crack * crack * 0.2

  // 卡片推近 → 爆发弹大 → 回落到原位
  let scale = 0.88 + 0.1 * easeOut(span(t, 0, T.chargeEnd)) + 0.04 * crack + beat * 0.012
  if (t >= T.crackEnd) {
    const k = span(t, T.crackEnd, T.settleEnd)
    const pop = Math.exp(-k * 5) * Math.cos(k * 9)
    scale = 1 + 0.12 * pop
  }
  // 蓄力抖动，越来越强
  const shakeAmp = (charge * 0.5 + crack * 3.0 + beat * 2.2) * dpr * (t < T.crackEnd ? 1 : 0) * (frozen ? 0 : 1)
  const sx = (Math.sin(now * 0.09) + Math.sin(now * 0.153)) * shakeAmp
  const sy = (Math.cos(now * 0.11) + Math.sin(now * 0.071)) * shakeAmp

  if (t >= T.crackEnd && !burstDone && !frozen) {
    burstDone = true
    spawnBurst(cx, cy, cw, ch)
  }
  if (burnP >= 0.55 && !revealedEmitted) {
    revealedEmitted = true
    emit('revealed')
  }
  if (t > T.crackEnd + 0.2 && t < T.settleEnd + 1.5 && dustSpawned < 80 && Math.random() < 0.6) {
    dustSpawned++
    spawnDust(cx, cy, cw, ch)
  }

  // ---------- 全屏底 ----------
  g.viewport(0, 0, W, H)
  g.clearColor(0, 0, 0, 0)
  g.clear(g.COLOR_BUFFER_BIT)
  g.disable(g.BLEND)
  g.useProgram(fullProg)
  bindQuad(fullProg)
  g.uniform2f(g.getUniformLocation(fullProg, 'uRes'), W, H)
  g.uniform2f(g.getUniformLocation(fullProg, 'uCenter'), cx, H - cy)
  g.uniform1f(g.getUniformLocation(fullProg, 'uDim'), dim)
  g.uniform1f(g.getUniformLocation(fullProg, 'uGlow'), (frozen ? 0.05 : charge * 0.22 + crack * 0.45 + beat * 0.35 + flash * 0.7) + (t > T.crackEnd && !frozen ? 0.12 * (1 - span(t, T.burnEnd, T.settleEnd)) : 0))
  const ringK = span(t, T.crackEnd, T.crackEnd + 0.75)
  g.uniform1f(g.getUniformLocation(fullProg, 'uRing'), t >= T.crackEnd ? easeOut(ringK) * Math.max(W, H) * 0.75 : -1)
  g.uniform1f(g.getUniformLocation(fullProg, 'uRingA'), Math.pow(1 - ringK, 1.5) * 0.9)
  g.uniform1f(g.getUniformLocation(fullProg, 'uCardH'), ch)
  g.drawArrays(g.TRIANGLE_STRIP, 0, 4)

  // ---------- 卡片 ----------
  g.enable(g.BLEND)
  g.blendFuncSeparate(g.ONE, g.ONE_MINUS_SRC_ALPHA, g.ONE, g.ONE_MINUS_SRC_ALPHA)
  g.useProgram(cardProg)
  bindQuad(cardProg)
  const hw = (cw * scale) / W
  const hh = (ch * scale) / H
  const ncx = ((cx + sx) / W) * 2 - 1
  const ncy = 1 - ((cy + sy) / H) * 2
  g.uniform4f(g.getUniformLocation(cardProg, 'uRect'), ncx, ncy, hw, hh)
  g.uniform2f(g.getUniformLocation(cardProg, 'uSize'), cw * scale, ch * scale)
  g.uniform1f(g.getUniformLocation(cardProg, 'uTime'), t)
  g.uniform1f(g.getUniformLocation(cardProg, 'uCharge'), charge)
  g.uniform1f(g.getUniformLocation(cardProg, 'uBeat'), frozen ? 0 : beat)
  g.uniform1f(g.getUniformLocation(cardProg, 'uCrack'), crack)
  g.uniform1f(g.getUniformLocation(cardProg, 'uBurn'), burn)
  g.uniform1f(g.getUniformLocation(cardProg, 'uFlash'), Math.min(1, flash))
  g.activeTexture(g.TEXTURE0)
  g.bindTexture(g.TEXTURE_2D, texBack)
  g.activeTexture(g.TEXTURE1)
  g.bindTexture(g.TEXTURE_2D, texFront)
  g.uniform1i(g.getUniformLocation(cardProg, 'uBack'), 0)
  g.uniform1i(g.getUniformLocation(cardProg, 'uFront'), 1)
  g.drawArrays(g.TRIANGLE_STRIP, 0, 4)

  // ---------- 粒子（叠加发光） ----------
  let n = 0
  for (let i = particles.length - 1; i >= 0; i--) {
    const p = particles[i]
    p.age += dt
    if (p.age >= p.life) {
      particles.splice(i, 1)
      continue
    }
    const k = Math.exp(-p.drag * dt)
    p.vx *= k
    p.vy = p.vy * k + p.gravity * dt
    p.x += p.vx * dt
    p.y += p.vy * dt
  }
  let ln = 0
  for (const p of particles) {
    if (n >= MAX_PARTICLES) break
    const life = p.age / p.life
    const a = Math.min(1, p.age * 12) * (1 - life) * (1 - life)
    if (p.streak) {
      // 火花：沿速度方向拉出一条尾巴，头亮尾暗
      const tail = 0.045
      const o = ln * 12
      lineData[o] = (p.x / W) * 2 - 1
      lineData[o + 1] = 1 - (p.y / H) * 2
      lineData[o + 2] = p.r
      lineData[o + 3] = p.g
      lineData[o + 4] = p.b
      lineData[o + 5] = a
      lineData[o + 6] = ((p.x - p.vx * tail) / W) * 2 - 1
      lineData[o + 7] = 1 - ((p.y - p.vy * tail) / H) * 2
      lineData[o + 8] = p.r
      lineData[o + 9] = p.g * 0.8
      lineData[o + 10] = p.b * 0.6
      lineData[o + 11] = 0
      ln++
      continue
    }
    const o = n * 7
    pointData[o] = (p.x / W) * 2 - 1
    pointData[o + 1] = 1 - (p.y / H) * 2
    pointData[o + 2] = p.size * (1 + 1.5 * (1 - life))
    pointData[o + 3] = p.r
    pointData[o + 4] = p.g
    pointData[o + 5] = p.b
    pointData[o + 6] = a
    n++
  }
  g.blendFuncSeparate(g.ONE, g.ONE, g.ZERO, g.ONE)
  if (ln > 0) {
    g.useProgram(lineProg)
    g.bindBuffer(g.ARRAY_BUFFER, lineBuf)
    g.bufferData(g.ARRAY_BUFFER, lineData.subarray(0, ln * 12), g.DYNAMIC_DRAW)
    const la = g.getAttribLocation(lineProg, 'aPos')
    const lc = g.getAttribLocation(lineProg, 'aColor')
    g.enableVertexAttribArray(la)
    g.vertexAttribPointer(la, 2, g.FLOAT, false, 24, 0)
    g.enableVertexAttribArray(lc)
    g.vertexAttribPointer(lc, 4, g.FLOAT, false, 24, 8)
    g.drawArrays(g.LINES, 0, ln * 2)
    g.disableVertexAttribArray(lc)
  }
  if (n > 0) {
    g.useProgram(pointProg)
    g.bindBuffer(g.ARRAY_BUFFER, pointBuf)
    g.bufferData(g.ARRAY_BUFFER, pointData.subarray(0, n * 7), g.DYNAMIC_DRAW)
    const stride = 7 * 4
    const aPos = g.getAttribLocation(pointProg, 'aPos')
    const aSize = g.getAttribLocation(pointProg, 'aSize')
    const aColor = g.getAttribLocation(pointProg, 'aColor')
    g.enableVertexAttribArray(aPos)
    g.vertexAttribPointer(aPos, 2, g.FLOAT, false, stride, 0)
    g.enableVertexAttribArray(aSize)
    g.vertexAttribPointer(aSize, 1, g.FLOAT, false, stride, 8)
    g.enableVertexAttribArray(aColor)
    g.vertexAttribPointer(aColor, 4, g.FLOAT, false, stride, 12)
    g.drawArrays(g.POINTS, 0, n)
    g.disableVertexAttribArray(aSize)
    g.disableVertexAttribArray(aColor)
  }

  if (t >= T.settleEnd && !leaving.value) {
    leaving.value = true
    timers.push(window.setTimeout(() => emit('done'), 700))
  }
  if (t < T.settleEnd + 1.2) raf = requestAnimationFrame(frame)
}

function bindQuad(prog: WebGLProgram) {
  const g = gl!
  g.bindBuffer(g.ARRAY_BUFFER, quadBuf)
  const loc = g.getAttribLocation(prog, 'aPos')
  g.enableVertexAttribArray(loc)
  g.vertexAttribPointer(loc, 2, g.FLOAT, false, 0, 0)
}

function resize() {
  const canvas = canvasEl.value
  if (!canvas) return
  dpr = Math.min(window.devicePixelRatio || 1, 2)
  canvas.width = Math.round(window.innerWidth * dpr)
  canvas.height = Math.round(window.innerHeight * dpr)
}

onMounted(async () => {
  const canvas = canvasEl.value!
  resize()
  window.addEventListener('resize', resize)
  gl = canvas.getContext('webgl', { premultipliedAlpha: true, alpha: true, antialias: true })
  if (!gl) {
    emit('revealed')
    emit('done')
    return
  }
  try {
    cardProg = program(VERT_QUAD, FRAG_CARD)
    pointProg = program(VERT_POINTS, FRAG_POINTS)
    lineProg = program(VERT_LINES, FRAG_LINES)
    lineBuf = gl.createBuffer()!
    fullProg = program(VERT_FULL, FRAG_FULL)
    quadBuf = gl.createBuffer()!
    gl.bindBuffer(gl.ARRAY_BUFFER, quadBuf)
    gl.bufferData(gl.ARRAY_BUFFER, new Float32Array([-1, -1, 1, -1, -1, 1, 1, 1]), gl.STATIC_DRAW)
    pointBuf = gl.createBuffer()!
    const [back, front] = await Promise.all([loadImage(props.backUrl), loadImage(props.frontUrl)])
    if (disposed) return
    texBack = texture(back)
    texFront = texture(front)
  } catch (err) {
    console.warn('[UrReveal]', err)
    emit('revealed')
    emit('done')
    return
  }
  start = performance.now()
  raf = requestAnimationFrame(frame)
})

onBeforeUnmount(() => {
  disposed = true
  if (raf) cancelAnimationFrame(raf)
  timers.forEach((id) => window.clearTimeout(id))
  window.removeEventListener('resize', resize)
  gl?.getExtension('WEBGL_lose_context')?.loseContext()
  gl = null
})
</script>

<style scoped>
.ur-reveal {
  position: fixed;
  inset: 0;
  width: 100vw;
  height: 100vh;
  z-index: 50;
  pointer-events: none;
  transition: opacity 0.7s ease;
}

.ur-reveal.is-leaving {
  opacity: 0;
}
</style>
