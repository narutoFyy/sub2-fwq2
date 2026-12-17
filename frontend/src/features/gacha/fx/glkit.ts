// 抽卡演出共用的 WebGL 小工具：建上下文、编译着色器、纹理、点精灵粒子。
// 演出层都是盖在页面上的全屏透明画布，用预乘 alpha 叠加，所以颜色直接加亮、alpha 只负责压暗。

export type Vec3 = [number, number, number]

export const TIER_COLORS: Vec3[] = [
  [0.8, 0.85, 0.92], // N 银白
  [0.42, 0.72, 1.0], // R 天蓝
  [0.74, 0.5, 1.0], // SR 紫
  [1.0, 0.76, 0.34], // SSR 金
  [1.0, 0.93, 0.8] // UR 白金
]

export const RARITY_TIER: Record<string, number> = { N: 0, R: 1, SR: 2, SSR: 3, UR: 4 }

export function tierColor(tier: number): Vec3 {
  const t = Math.max(0, Math.min(TIER_COLORS.length - 1, tier))
  const i = Math.floor(t)
  const f = t - i
  const a = TIER_COLORS[i]
  const b = TIER_COLORS[Math.min(TIER_COLORS.length - 1, i + 1)]
  return [a[0] + (b[0] - a[0]) * f, a[1] + (b[1] - a[1]) * f, a[2] + (b[2] - a[2]) * f]
}

export const sat = (x: number) => Math.min(1, Math.max(0, x))
export const span = (t: number, a: number, b: number) => sat((t - a) / (b - a))
export const easeOut = (x: number) => 1 - Math.pow(1 - sat(x), 3)
export const easeIn = (x: number) => Math.pow(sat(x), 3)
export const easeInOut = (x: number) => {
  x = sat(x)
  return x < 0.5 ? 4 * x * x * x : 1 - Math.pow(-2 * x + 2, 3) / 2
}

/** 演出画布的像素密度上限：全屏片元着色器在 3x 屏上太贵，1.5 倍肉眼已看不出差别 */
export function fxPixelRatio(): number {
  return Math.min(window.devicePixelRatio || 1, 1.5)
}

export function createFxContext(canvas: HTMLCanvasElement): WebGLRenderingContext | null {
  const opts: WebGLContextAttributes = { alpha: true, premultipliedAlpha: true, antialias: false, depth: false, stencil: false }
  return (canvas.getContext('webgl', opts) as WebGLRenderingContext | null) ?? null
}

export function releaseContext(gl: WebGLRenderingContext | null) {
  gl?.getExtension('WEBGL_lose_context')?.loseContext()
}

function compile(gl: WebGLRenderingContext, type: number, src: string) {
  const s = gl.createShader(type)!
  gl.shaderSource(s, src)
  gl.compileShader(s)
  if (!gl.getShaderParameter(s, gl.COMPILE_STATUS)) throw new Error(gl.getShaderInfoLog(s) || 'shader compile failed')
  return s
}

export interface FxProgram {
  program: WebGLProgram
  u: (name: string) => WebGLUniformLocation | null
  attrib: (name: string) => number
}

export function createProgram(gl: WebGLRenderingContext, vs: string, fs: string): FxProgram {
  const p = gl.createProgram()!
  gl.attachShader(p, compile(gl, gl.VERTEX_SHADER, vs))
  gl.attachShader(p, compile(gl, gl.FRAGMENT_SHADER, fs))
  gl.linkProgram(p)
  if (!gl.getProgramParameter(p, gl.LINK_STATUS)) throw new Error(gl.getProgramInfoLog(p) || 'program link failed')
  const cache = new Map<string, WebGLUniformLocation | null>()
  return {
    program: p,
    u(name) {
      if (!cache.has(name)) cache.set(name, gl.getUniformLocation(p, name))
      return cache.get(name)!
    },
    attrib: (name) => gl.getAttribLocation(p, name)
  }
}

export function createQuad(gl: WebGLRenderingContext): WebGLBuffer {
  const buf = gl.createBuffer()!
  gl.bindBuffer(gl.ARRAY_BUFFER, buf)
  gl.bufferData(gl.ARRAY_BUFFER, new Float32Array([-1, -1, 1, -1, -1, 1, 1, 1]), gl.STATIC_DRAW)
  return buf
}

export function bindQuad(gl: WebGLRenderingContext, buf: WebGLBuffer, prog: FxProgram) {
  gl.bindBuffer(gl.ARRAY_BUFFER, buf)
  const loc = prog.attrib('aPos')
  gl.enableVertexAttribArray(loc)
  gl.vertexAttribPointer(loc, 2, gl.FLOAT, false, 0, 0)
}

export function createTexture(gl: WebGLRenderingContext, img: HTMLImageElement): WebGLTexture {
  const t = gl.createTexture()!
  gl.bindTexture(gl.TEXTURE_2D, t)
  gl.pixelStorei(gl.UNPACK_PREMULTIPLY_ALPHA_WEBGL, false)
  gl.texParameteri(gl.TEXTURE_2D, gl.TEXTURE_WRAP_S, gl.CLAMP_TO_EDGE)
  gl.texParameteri(gl.TEXTURE_2D, gl.TEXTURE_WRAP_T, gl.CLAMP_TO_EDGE)
  gl.texParameteri(gl.TEXTURE_2D, gl.TEXTURE_MIN_FILTER, gl.LINEAR)
  gl.texParameteri(gl.TEXTURE_2D, gl.TEXTURE_MAG_FILTER, gl.LINEAR)
  gl.texImage2D(gl.TEXTURE_2D, 0, gl.RGBA, gl.RGBA, gl.UNSIGNED_BYTE, img)
  return t
}

// ---------- 通用 GLSL 片段 ----------

export const GLSL_NOISE = `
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
  for (int i = 0; i < 4; i++) {
    v += a * noise(p);
    p = p * 2.03 + 11.7;
    a *= 0.5;
  }
  return v;
}
`

export const VERT_FULLSCREEN = `
attribute vec2 aPos;
varying vec2 vPos;
void main() {
  vPos = aPos;
  gl_Position = vec4(aPos, 0.0, 1.0);
}
`

// ---------- 粒子 ----------

export interface Particle {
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
  /** >0 时朝 (tx, ty) 吸过去，用于蓄力时的聚能粒子 */
  pull: number
  tx: number
  ty: number
  /** 闪烁频率，0 为不闪 */
  twinkle: number
}

const VERT_POINTS = `
attribute vec2 aPos;
attribute float aSize;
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
  float d2 = dot(p, p);
  float core = exp(-d2 * 70.0);
  float glow = exp(-d2 * 10.0) * 0.4;
  float a = (core + glow) * vColor.a;
  // 核心偏白，外圈带颜色
  vec3 c = mix(vColor.rgb, vec3(1.0), core * 0.55);
  gl_FragColor = vec4(c * a, 0.0);
}
`

export class ParticleSystem {
  readonly items: Particle[] = []
  private prog: FxProgram
  private buf: WebGLBuffer
  private data: Float32Array

  constructor(
    private gl: WebGLRenderingContext,
    private max: number
  ) {
    this.prog = createProgram(gl, VERT_POINTS, FRAG_POINTS)
    this.buf = gl.createBuffer()!
    this.data = new Float32Array(max * 7)
  }

  get full() {
    return this.items.length >= this.max
  }

  add(p: Partial<Particle> & Pick<Particle, 'x' | 'y'>) {
    if (this.full) return
    this.items.push({
      vx: 0,
      vy: 0,
      life: 1,
      age: 0,
      size: 3,
      r: 1,
      g: 1,
      b: 1,
      drag: 1,
      gravity: 0,
      pull: 0,
      tx: 0,
      ty: 0,
      twinkle: 0,
      ...p
    })
  }

  step(dt: number) {
    const list = this.items
    for (let i = list.length - 1; i >= 0; i--) {
      const p = list[i]
      p.age += dt
      if (p.pull > 0) {
        const dx = p.tx - p.x
        const dy = p.ty - p.y
        const d = Math.hypot(dx, dy) || 1
        // 向心加速 + 切向分量，形成旋入的弧线
        p.vx += (dx / d) * p.pull * dt - (dy / d) * p.pull * 0.35 * dt
        p.vy += (dy / d) * p.pull * dt + (dx / d) * p.pull * 0.35 * dt
        if (d < p.size * 2) p.age = p.life
      }
      const k = Math.exp(-p.drag * dt)
      p.vx *= k
      p.vy = p.vy * k + p.gravity * dt
      p.x += p.vx * dt
      p.y += p.vy * dt
      if (p.age >= p.life) list.splice(i, 1)
    }
  }

  draw(W: number, H: number, time: number) {
    const gl = this.gl
    const n = this.items.length
    if (!n) return
    const d = this.data
    for (let i = 0; i < n; i++) {
      const p = this.items[i]
      const k = p.age / p.life
      let a = Math.min(1, p.age * 8) * (1 - k) * (1 - k)
      if (p.twinkle > 0) a *= 0.55 + 0.45 * Math.sin(time * p.twinkle + i * 1.7)
      const o = i * 7
      d[o] = (p.x / W) * 2 - 1
      d[o + 1] = 1 - (p.y / H) * 2
      d[o + 2] = p.size
      d[o + 3] = p.r
      d[o + 4] = p.g
      d[o + 5] = p.b
      d[o + 6] = a
    }
    gl.enable(gl.BLEND)
    gl.blendFunc(gl.ONE, gl.ONE)
    gl.useProgram(this.prog.program)
    gl.bindBuffer(gl.ARRAY_BUFFER, this.buf)
    gl.bufferData(gl.ARRAY_BUFFER, d.subarray(0, n * 7), gl.DYNAMIC_DRAW)
    const stride = 7 * 4
    const aPos = this.prog.attrib('aPos')
    const aSize = this.prog.attrib('aSize')
    const aColor = this.prog.attrib('aColor')
    gl.enableVertexAttribArray(aPos)
    gl.vertexAttribPointer(aPos, 2, gl.FLOAT, false, stride, 0)
    gl.enableVertexAttribArray(aSize)
    gl.vertexAttribPointer(aSize, 1, gl.FLOAT, false, stride, 8)
    gl.enableVertexAttribArray(aColor)
    gl.vertexAttribPointer(aColor, 4, gl.FLOAT, false, stride, 12)
    gl.drawArrays(gl.POINTS, 0, n)
    gl.disableVertexAttribArray(aSize)
    gl.disableVertexAttribArray(aColor)
  }
}

/** 在卡片周围一圈生成一颗往卡心旋入的聚能粒子 */
export function spawnInflow(ps: ParticleSystem, cx: number, cy: number, cardH: number, color: Vec3, dpr: number, power = 1) {
  const ang = Math.random() * Math.PI * 2
  const r = cardH * (0.85 + Math.random() * 0.9)
  ps.add({
    x: cx + Math.cos(ang) * r,
    y: cy + Math.sin(ang) * r,
    vx: -Math.sin(ang) * 60 * dpr,
    vy: Math.cos(ang) * 60 * dpr,
    life: 1.2 + Math.random() * 0.8,
    size: (1.2 + Math.random() * 2.4) * dpr,
    r: color[0],
    g: color[1],
    b: color[2],
    drag: 1.6,
    pull: (900 + Math.random() * 700) * dpr * power,
    tx: cx,
    ty: cy
  })
}

/** 从卡片范围内向外炸开 */
export function spawnBurst(
  ps: ParticleSystem,
  cx: number,
  cy: number,
  w: number,
  h: number,
  color: Vec3,
  count: number,
  dpr: number,
  speed = 1
) {
  for (let i = 0; i < count && !ps.full; i++) {
    const ang = Math.random() * Math.PI * 2
    const rr = Math.sqrt(Math.random())
    const v = (120 + Math.random() * 620) * dpr * speed
    const white = Math.random() < 0.3
    ps.add({
      x: cx + Math.cos(ang) * rr * w * 0.5,
      y: cy + Math.sin(ang) * rr * h * 0.5,
      vx: Math.cos(ang) * v,
      vy: Math.sin(ang) * v - 40 * dpr,
      life: 0.6 + Math.random() * 1.2,
      size: (1.4 + Math.random() * Math.random() * 6) * dpr,
      r: white ? 1 : color[0],
      g: white ? 0.97 : color[1],
      b: white ? 0.92 : color[2],
      drag: 2.4 + Math.random() * 1.8,
      gravity: 50 * dpr
    })
  }
}

/** 揭晓后慢慢飘落的星尘 */
export function spawnDust(ps: ParticleSystem, cx: number, cy: number, w: number, h: number, color: Vec3, dpr: number) {
  ps.add({
    x: cx + (Math.random() - 0.5) * w * 2,
    y: cy - h * (0.2 + Math.random() * 0.7),
    vx: (Math.random() - 0.5) * 16 * dpr,
    vy: (14 + Math.random() * 30) * dpr,
    life: 1.8 + Math.random() * 1.8,
    size: (1 + Math.random() * 2.2) * dpr,
    r: color[0] * 0.5 + 0.5,
    g: color[1] * 0.5 + 0.5,
    b: color[2] * 0.5 + 0.5,
    drag: 0.3,
    twinkle: 6 + Math.random() * 10
  })
}
