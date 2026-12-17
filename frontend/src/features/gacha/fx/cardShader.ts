// 单张卡的着色器：卡背金线里的能量流、沿卡边追跑的光、升档闪白、从卡心往外烧穿露出卡面、揭晓后的扫光。
// 单抽演出（SummonFx）和十连逐张揭（CardFx）共用。
import { GLSL_NOISE } from './glkit'

/** uRect = (中心 x, 中心 y, 半宽, 半高)，都是裁剪空间坐标 */
export const VERT_CARD = `
attribute vec2 aPos;
uniform vec4 uRect;
varying vec2 vUv;
void main() {
  vUv = aPos * vec2(0.5, -0.5) + 0.5;
  gl_Position = vec4(uRect.xy + aPos * uRect.zw, 0.0, 1.0);
}
`

export const FRAG_CARD = `
precision highp float;
varying vec2 vUv;
uniform sampler2D uBack;
uniform sampler2D uFront;
uniform float uHasFront;
uniform float uTime;
uniform float uCharge;
uniform float uBuild;
uniform float uFlash;
uniform float uBurn;
uniform float uRim;
uniform float uSheen;
uniform float uOpacity;
uniform vec3 uColor;
uniform vec2 uSize;
${GLSL_NOISE}
float luma(vec3 c) { return dot(c, vec3(0.2126, 0.7152, 0.0722)); }

void main() {
  vec2 uv = vUv;
  vec2 p = (uv - 0.5) * uSize;
  vec2 hs = uSize * 0.5;
  float rad = uSize.x * 0.046;
  vec2 q = abs(p) - (hs - rad);
  float sd = length(max(q, 0.0)) + min(max(q.x, q.y), 0.0) - rad;
  float mask = 1.0 - smoothstep(-1.0, 1.0, sd);
  if (mask <= 0.0) discard;

  vec3 white = vec3(1.0);
  vec3 tint = mix(uColor, white, 0.35);
  float dist = length((uv - 0.5) * vec2(1.0, 1.4));

  // ---- 卡背：金线里有能量顺着纹路流动 ----
  vec3 back = texture2D(uBack, uv).rgb;
  float lum = luma(back);
  float gold = smoothstep(0.2, 0.55, lum) * smoothstep(0.0, 0.08, back.r - back.b);
  float flow = 0.5 + 0.5 * sin(dist * 22.0 - uTime * 6.0 + noise(uv * 7.0 + uTime * 0.4) * 5.0);
  vec3 col = back * (1.0 - 0.38 * uCharge);
  col += gold * tint * (0.18 + 1.2 * uCharge) * (0.4 + 0.6 * flow);
  // 卡心的暗光，蓄力越满越亮
  col += uColor * exp(-dist * dist * 7.0) * (uCharge * 0.22 + uBuild * 0.16);

  // ---- 沿卡边追跑的两道光 ----
  float edge = min(hs.x - abs(p.x), hs.y - abs(p.y));
  float band = 1.0 - smoothstep(0.0, uSize.x * 0.022, edge);
  float ang = atan(p.y / hs.y, p.x / hs.x) / 6.2831853 + 0.5;
  float c1 = exp(-fract(uRim - ang) * 9.0);
  float c2 = exp(-fract(uRim + 0.5 - ang) * 9.0);
  float comet = (c1 + c2) * step(0.0001, uRim);
  col += tint * band * (comet * 1.5 + uCharge * 0.45 + uBuild * 0.3);
  col += white * band * comet * 0.35;

  // ---- 升档心跳的闪白 ----
  col += mix(uColor, white, 0.45) * uFlash * (0.3 + 0.5 * (1.0 - dist));

  // ---- 揭晓：从卡心往外烧穿，烧口是带颜色的白热边 ----
  if (uHasFront > 0.5) {
    vec3 front = texture2D(uFront, uv).rgb;
    float m = fbm(uv * 3.4 + 1.7) * 0.62 + dist * 0.78;
    float th = uBurn * 1.3;
    float shown = 1.0 - smoothstep(th - 0.014, th + 0.014, m);
    float rimBurn = exp(-pow((m - th) * 24.0, 2.0)) * step(0.001, uBurn) * (1.0 - smoothstep(0.9, 1.0, uBurn));
    col = mix(col, front, shown);
    col += mix(tint, white, smoothstep(0.0, 1.0, fract(m * 6.0))) * rimBurn * 1.9;
    // 揭晓后一道斜向扫光
    float sweep = uv.x * 0.75 + uv.y * 0.55;
    float sheen = exp(-pow((sweep - (uSheen * 1.9 - 0.4)) * 10.0, 2.0)) * step(0.001, uSheen) * (1.0 - uSheen);
    col += mix(white, uColor, 0.25) * sheen * 0.45 * shown;
  }

  float a = mask * uOpacity;
  gl_FragColor = vec4(col * a, a);
}
`

/** 卡片背后的一团软光，画在比卡大一圈的矩形里，只加亮不压暗 */
export const FRAG_HALO = `
precision mediump float;
varying vec2 vUv;
uniform vec3 uColor;
uniform float uPower;
void main() {
  vec2 p = (vUv - 0.5) * vec2(1.0, 1.3) * 2.0;
  float r2 = dot(p, p);
  float g = exp(-r2 * 3.4) * 0.55 + exp(-r2 * 1.2) * 0.14;
  gl_FragColor = vec4(uColor * g * uPower, 0.0);
}
`
