import { HOLO_FRAGMENT, HOLO_VERTEX } from './shaders'
import type { HoloTier } from '../catalog'

const TIER_ID: Record<HoloTier, number> = { BACK: 0, N: 1, R: 2, SR: 3, SSR: 4, UR: 5 }

/** 每帧传给着色器的状态 */
export interface HoloFrame {
  /** 卡面坐标里的视线偏移，-1..1 */
  viewX: number
  viewY: number
  /** 光源投影位置，0..1 */
  lightX: number
  lightY: number
  /** 0 静置 … 1 手在卡上 */
  energy: number
  /** 秒，UR 动效用 */
  time?: number
}

interface FaceTexture {
  texture: WebGLTexture
  width: number
  height: number
}

type GL = WebGLRenderingContext | WebGL2RenderingContext

const UNIFORMS = ['uArt', 'uTexel', 'uRes', 'uView', 'uLight', 'uLightH', 'uEnergy', 'uTier', 'uSeed', 'uTime'] as const
type UniformName = (typeof UNIFORMS)[number]

function compile(gl: GL, type: number, source: string): WebGLShader {
  const shader = gl.createShader(type)
  if (!shader) throw new Error('无法创建着色器')
  gl.shaderSource(shader, source)
  gl.compileShader(shader)
  if (!gl.getShaderParameter(shader, gl.COMPILE_STATUS)) {
    const log = gl.getShaderInfoLog(shader)
    gl.deleteShader(shader)
    throw new Error(`着色器编译失败：${log ?? ''}`)
  }
  return shader
}

export function loadImage(url: string): Promise<HTMLImageElement> {
  return new Promise((resolve, reject) => {
    const img = new Image()
    img.decoding = 'async'
    img.onload = () => resolve(img)
    img.onerror = () => reject(new Error(`卡图加载失败：${url}`))
    img.src = url
  })
}

/**
 * 一张卡一个 WebGL 画布，正反面纹理都预先上传，翻面时只切换绑定，不会卡顿。
 * WebGL2 下给非 2 次幂纹理生成 mipmap，缩小显示时细节不糊、不闪。
 */
export class HoloRenderer {
  readonly canvas: HTMLCanvasElement
  private gl: GL
  private isWebGL2: boolean
  private program: WebGLProgram
  private uniforms: Record<UniformName, WebGLUniformLocation | null>
  private faces = new Map<string, FaceTexture>()
  private activeKey: string | null = null
  private tier = 1
  private seed = 0
  private lost = false

  constructor() {
    const canvas = document.createElement('canvas')
    canvas.setAttribute('aria-hidden', 'true')
    const options: WebGLContextAttributes = {
      alpha: false,
      antialias: false,
      depth: false,
      stencil: false,
      premultipliedAlpha: false,
      preserveDrawingBuffer: false,
      powerPreference: 'low-power'
    }
    const gl2 = canvas.getContext('webgl2', options)
    const gl = gl2 ?? canvas.getContext('webgl', options)
    if (!gl) throw new Error('当前浏览器不支持 WebGL')
    this.canvas = canvas
    this.gl = gl
    this.isWebGL2 = Boolean(gl2)

    const program = gl.createProgram()
    if (!program) throw new Error('无法创建着色程序')
    const vs = compile(gl, gl.VERTEX_SHADER, HOLO_VERTEX)
    const fs = compile(gl, gl.FRAGMENT_SHADER, HOLO_FRAGMENT)
    gl.attachShader(program, vs)
    gl.attachShader(program, fs)
    gl.linkProgram(program)
    gl.deleteShader(vs)
    gl.deleteShader(fs)
    if (!gl.getProgramParameter(program, gl.LINK_STATUS)) {
      throw new Error(`着色程序链接失败：${gl.getProgramInfoLog(program) ?? ''}`)
    }
    this.program = program
    gl.useProgram(program)

    const buffer = gl.createBuffer()
    gl.bindBuffer(gl.ARRAY_BUFFER, buffer)
    // 一个盖满画布的大三角形
    gl.bufferData(gl.ARRAY_BUFFER, new Float32Array([-1, -1, 3, -1, -1, 3]), gl.STATIC_DRAW)
    const loc = gl.getAttribLocation(program, 'aPos')
    gl.enableVertexAttribArray(loc)
    gl.vertexAttribPointer(loc, 2, gl.FLOAT, false, 0, 0)

    this.uniforms = Object.fromEntries(UNIFORMS.map((name) => [name, gl.getUniformLocation(program, name)])) as Record<
      UniformName,
      WebGLUniformLocation | null
    >
    gl.uniform1i(this.uniforms.uArt, 0)
    gl.uniform1f(this.uniforms.uLightH, 0.85)

    canvas.addEventListener('webglcontextlost', (event) => {
      event.preventDefault()
      this.lost = true
    })
  }

  get isLost(): boolean {
    return this.lost || this.gl.isContextLost()
  }

  /** 上传一面的纹理；同一个 key 再次上传会替换旧纹理 */
  setFace(key: string, image: HTMLImageElement): void {
    const gl = this.gl
    const previous = this.faces.get(key)
    if (previous) gl.deleteTexture(previous.texture)
    const texture = gl.createTexture()
    if (!texture) throw new Error('无法创建纹理')
    gl.activeTexture(gl.TEXTURE0)
    gl.bindTexture(gl.TEXTURE_2D, texture)
    gl.pixelStorei(gl.UNPACK_FLIP_Y_WEBGL, false)
    gl.texImage2D(gl.TEXTURE_2D, 0, gl.RGBA, gl.RGBA, gl.UNSIGNED_BYTE, image)
    gl.texParameteri(gl.TEXTURE_2D, gl.TEXTURE_WRAP_S, gl.CLAMP_TO_EDGE)
    gl.texParameteri(gl.TEXTURE_2D, gl.TEXTURE_WRAP_T, gl.CLAMP_TO_EDGE)
    gl.texParameteri(gl.TEXTURE_2D, gl.TEXTURE_MAG_FILTER, gl.LINEAR)
    if (this.isWebGL2) {
      gl.generateMipmap(gl.TEXTURE_2D)
      gl.texParameteri(gl.TEXTURE_2D, gl.TEXTURE_MIN_FILTER, gl.LINEAR_MIPMAP_LINEAR)
    } else {
      gl.texParameteri(gl.TEXTURE_2D, gl.TEXTURE_MIN_FILTER, gl.LINEAR)
    }
    this.faces.set(key, { texture, width: image.naturalWidth, height: image.naturalHeight })
    if (this.activeKey === key) this.bindActive()
  }

  hasFace(key: string): boolean {
    return this.faces.has(key)
  }

  /** 选定当前要画的面 */
  use(key: string, tier: HoloTier, seed: number): void {
    this.activeKey = key
    this.tier = TIER_ID[tier]
    this.seed = seed
    this.bindActive()
  }

  private bindActive(): void {
    const face = this.activeKey ? this.faces.get(this.activeKey) : undefined
    if (!face) return
    const gl = this.gl
    gl.activeTexture(gl.TEXTURE0)
    gl.bindTexture(gl.TEXTURE_2D, face.texture)
    gl.uniform2f(this.uniforms.uTexel, 1 / face.width, 1 / face.height)
    gl.uniform1f(this.uniforms.uTier, this.tier)
    gl.uniform1f(this.uniforms.uSeed, this.seed)
  }

  /** 按显示尺寸设置画布分辨率，像素比最多取 2 */
  resize(cssWidth: number, cssHeight: number): void {
    const ratio = Math.min(window.devicePixelRatio || 1, 2)
    const width = Math.max(1, Math.round(cssWidth * ratio))
    const height = Math.max(1, Math.round(cssHeight * ratio))
    if (this.canvas.width === width && this.canvas.height === height) return
    this.canvas.width = width
    this.canvas.height = height
    this.gl.viewport(0, 0, width, height)
    this.gl.uniform2f(this.uniforms.uRes, width, height)
  }

  draw(frame: HoloFrame): boolean {
    if (this.isLost || !this.activeKey || !this.faces.has(this.activeKey)) return false
    const gl = this.gl
    gl.uniform2f(this.uniforms.uView, frame.viewX, frame.viewY)
    gl.uniform2f(this.uniforms.uLight, frame.lightX, frame.lightY)
    gl.uniform1f(this.uniforms.uEnergy, frame.energy)
    gl.uniform1f(this.uniforms.uTime, frame.time ?? 0)
    gl.drawArrays(gl.TRIANGLES, 0, 3)
    return true
  }

  dispose(): void {
    const gl = this.gl
    for (const face of this.faces.values()) gl.deleteTexture(face.texture)
    this.faces.clear()
    gl.deleteProgram(this.program)
    gl.getExtension('WEBGL_lose_context')?.loseContext()
    this.canvas.remove()
  }
}
