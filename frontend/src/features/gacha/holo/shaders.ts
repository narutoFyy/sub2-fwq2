// 全息卡牌着色器（GLSL ES 1.00，WebGL1/WebGL2 通用）。
//
// 输入只有一张卡面原画，其余全部在片元着色器里按画面推算：
//   - 浮雕法线：对亮度做两档尺度的差分，让烫金字、边框和晶体切面随光起伏；
//   - 材质分区：边框 / 标题与角标 / 金色油墨 / 镜面银色，各自用不同的金属高光；
//   - 稀有度：N 哑光覆膜 + 云母闪粉，R 珍珠拉丝，SR 斜纹镭射，SSR 放射棱镜 + 星芒；
//   - 卡背：黑底上的金线做旋纹拉丝金属，黑色部分是细腻的天鹅绒质感。
// 视角与光源都来自指针，卡片不动时画面与原画几乎一致。

export const HOLO_VERTEX = `
attribute vec2 aPos;
varying vec2 vUv;
void main() {
  vUv = aPos * vec2(0.5, -0.5) + 0.5;
  gl_Position = vec4(aPos, 0.0, 1.0);
}
`

export const HOLO_FRAGMENT = `
precision highp float;

varying vec2 vUv;

uniform sampler2D uArt;
uniform vec2 uTexel;   // 1 / 纹理尺寸
uniform vec2 uRes;     // 画布像素尺寸
uniform vec2 uView;    // 卡面坐标系里的视线偏移，-1..1，跟随卡片倾斜
uniform vec2 uLight;   // 光源在卡面上的投影位置（uv）
uniform float uLightH; // 光源离卡面的高度（以卡宽为单位）
uniform float uEnergy; // 0 静置 … 1 手在卡上
uniform float uTier;   // 0 卡背, 1 N, 2 R, 3 SR, 4 SSR
uniform float uSeed;   // 每张卡不同的随机种子
uniform float uTime;   // 秒，UR 动效用

const float ASPECT = 1.4;
const float TAU = 6.2831853;

float sat(float x) { return clamp(x, 0.0, 1.0); }
float luma(vec3 c) { return dot(c, vec3(0.2126, 0.7152, 0.0722)); }
float tap(vec2 p) { return luma(texture2D(uArt, p).rgb); }

float hash12(vec2 p) {
  vec3 p3 = fract(vec3(p.xyx) * 0.1031);
  p3 += dot(p3, p3.yzx + 33.33);
  return fract((p3.x + p3.y) * p3.z);
}

vec2 hash22(vec2 p) {
  vec3 p3 = fract(vec3(p.xyx) * vec3(0.1031, 0.1030, 0.0973));
  p3 += dot(p3, p3.yzx + 33.33);
  return fract((p3.xx + p3.yz) * p3.zy);
}

// 平滑的光谱色，用于镭射膜的衍射色
vec3 spectrum(float t) {
  vec3 w = 0.5 + 0.5 * cos(TAU * (t + vec3(0.0, 0.667, 0.333)));
  return w * w * (3.0 - 2.0 * w);
}

// 高光柔和压缩：0.95 以下保持原样，避免把原画本身的白色压暗
vec3 softKnee(vec3 c) {
  vec3 k = vec3(0.95);
  vec3 over = max(c - k, 0.0);
  return min(c, k) + 0.05 * (1.0 - exp(-over / 0.05));
}

void main() {
  vec2 uv = vUv;
  vec3 art = texture2D(uArt, uv).rgb;

  // ---------- UR：宝石内部的光隧道持续向深处流动 ----------
  bool isUR = uTier > 4.5;
  vec2 gemC = vec2(0.5, 0.372);
  vec2 gemD = (uv - gemC) * vec2(1.0, ASPECT);
  float gemR = length(gemD);
  if (isUR) {
    float gemMask = 1.0 - smoothstep(0.15, 0.25, gemR);
    float ph1 = fract(uTime * 0.11);
    float ph2 = fract(ph1 + 0.5);
    vec3 l1 = texture2D(uArt, gemC + (uv - gemC) * (1.0 - 0.42 * ph1)).rgb;
    vec3 l2 = texture2D(uArt, gemC + (uv - gemC) * (1.0 - 0.42 * ph2)).rgb;
    float w1 = sin(3.14159 * ph1);
    float w2 = sin(3.14159 * ph2);
    vec3 flow = (l1 * w1 + l2 * w2) / (w1 + w2 + 1e-4);
    art = mix(art, max(art, flow * 1.08), gemMask * 0.75);
  }
  float lum = luma(art);
  float hiC = max(art.r, max(art.g, art.b));
  float loC = min(art.r, min(art.g, art.b));
  float satur = (hiC - loC) / (hiC + 0.001);
  float px = uRes.x;

  bool isBack = uTier < 0.5;
  float holo = uTier < 1.5 ? 0.0 : (uTier < 2.5 ? 0.4 : (uTier < 3.5 ? 0.74 : 1.0));

  // ---------- 浮雕：两档尺度的亮度差分 ----------
  vec2 t1 = uTexel * 1.25;
  vec2 t2 = uTexel * 3.5;
  vec2 g1 = vec2(tap(uv + vec2(t1.x, 0.0)) - tap(uv - vec2(t1.x, 0.0)),
                 tap(uv + vec2(0.0, t1.y)) - tap(uv - vec2(0.0, t1.y)));
  vec2 g2 = vec2(tap(uv + vec2(t2.x, 0.0)) - tap(uv - vec2(t2.x, 0.0)),
                 tap(uv + vec2(0.0, t2.y)) - tap(uv - vec2(0.0, t2.y)));
  // 阈值滤掉 WebP 压缩在暗部留下的细小色块，否则高光扫过黑底时会出现网格纹
  vec2 grad = sign(g1) * max(abs(g1) - 0.022, 0.0) + sign(g2) * max(abs(g2) - 0.026, 0.0) * 0.6;

  // ---------- 分区 ----------
  float dl = uv.x;
  float dr = 1.0 - uv.x;
  float dt = uv.y * ASPECT;
  float db = (1.0 - uv.y) * ASPECT;
  float dxEdge = min(dl, dr);
  float dyEdge = min(dt, db);
  float edgeDist = min(dxEdge, dyEdge);
  vec2 outward = dl < dr ? vec2(-1.0, 0.0) : vec2(1.0, 0.0);
  if (dyEdge < dxEdge) outward = dt < db ? vec2(0.0, -1.0) : vec2(0.0, 1.0);

  float frame = 1.0 - smoothstep(0.014, 0.025, edgeDist);
  float typeZone = max(smoothstep(0.735, 0.765, uv.y), 1.0 - smoothstep(0.095, 0.12, uv.y)) * (1.0 - frame);
  float gold = smoothstep(0.04, 0.22, art.r - art.b) * smoothstep(0.30, 0.62, art.g) * smoothstep(0.45, 0.80, art.r);
  float chrome = smoothstep(0.42, 0.80, lum) * (1.0 - smoothstep(0.10, 0.32, satur));

  float metal;
  if (isBack) {
    metal = smoothstep(0.03, 0.16, art.r - art.b) * smoothstep(0.14, 0.40, lum);
  } else {
    metal = sat(frame * 0.95 + typeZone * smoothstep(0.22, 0.6, max(gold, chrome)));
    if (uTier > 2.5) metal = max(metal, gold * 0.55);
  }

  // ---------- 光照向量（卡面坐标：x 向右，y 向下，z 朝外） ----------
  vec3 P = vec3((uv - 0.5) * vec2(1.0, ASPECT), 0.0);
  vec3 Lp = vec3((uLight - 0.5) * vec2(1.0, ASPECT), uLightH);
  vec3 L = normalize(Lp - P);
  vec3 V = normalize(vec3(uView * 0.42, 1.0));
  vec3 Hv = normalize(L + V);
  vec3 N = normalize(vec3(-grad * 2.6, 1.0));
  vec3 Nm = normalize(vec3(-grad * (isBack ? 6.0 : 4.2), 1.0));
  float energy = uEnergy;
  float graze = sat(length(uView));

  // ---------- 拉丝纹理 ----------
  float brush;
  if (isBack) {
    // 星盘：绕中心的旋纹车削金属
    vec2 c = (uv - 0.5) * vec2(1.0, ASPECT);
    float r = length(c);
    brush = 0.5 + 0.5 * sin(r * px * 2.0 + hash12(vec2(floor(r * px * 0.55), 3.0)) * 5.0);
  } else {
    bool vertical = abs(outward.x) > 0.5 && frame > 0.5;
    float across = vertical ? uv.x : uv.y * ASPECT;
    float along = vertical ? uv.y * ASPECT : uv.x;
    brush = 0.5 + 0.5 * sin(across * px * 1.9 + hash12(vec2(floor(across * px * 0.6), floor(along * 16.0))) * 5.0);
  }
  brush = 0.78 + 0.44 * brush;

  // ---------- 底色 + 画面浮雕受光 ----------
  float reliefShade = clamp(1.0 + (dot(N, L) - L.z) * 1.25, 0.8, 1.26);
  vec3 color = art * mix(1.0, reliefShade, 0.3 + 0.45 * energy);

  // ---------- 覆膜光泽（整张卡） ----------
  float ndh = sat(dot(N, Hv));
  float fres = 0.05 + 0.3 * graze + 0.6 * pow(1.0 - sat(dot(N, V)), 4.0);
  // 正面是亮面覆膜；卡背黑底是哑光，只留很弱的反光
  float glossAmount = isBack ? 0.22 : 1.0;
  float sharpGloss = pow(ndh, 120.0) * 0.5;
  float broadGloss = pow(ndh, 18.0) * 0.035 * (0.35 + 0.65 * lum);
  color += vec3(1.0, 0.985, 0.955) * (sharpGloss + broadGloss) * glossAmount * (0.3 + fres) * (0.25 + 0.75 * energy) * (1.0 - metal * 0.6);

  // ---------- 金属油墨：边框、标题、角标、卡背金线 ----------
  float ndhM = sat(dot(Nm, Hv));
  float specM = pow(ndhM, 180.0) * 1.5 + pow(ndhM, 30.0) * 0.42 + pow(ndhM, 6.0) * 0.07;
  vec3 inkHue = art / (hiC + 0.02);
  vec3 metalTint = mix(inkHue, vec3(1.0), isBack ? 0.18 : 0.35);
  float metalDiffuse = 0.7 + 0.4 * sat(dot(Nm, L));
  vec3 metalCol = art * metalDiffuse * mix(1.0, brush, 0.5)
                + metalTint * specM * brush * (0.4 + 0.8 * energy);
  color = mix(color, metalCol, metal);

  // ---------- 镭射膜 ----------
  if (holo > 0.0) {
    vec2 q = (uv - 0.5) * vec2(1.0, ASPECT);
    float sweep = dot(q, vec2(0.84, 0.54)) * 1.25
                - dot(uView, vec2(0.9, 0.45)) * 0.85
                + dot(N.xy, vec2(0.6, 0.4)) * 1.4
                + (uLight.x - 0.5) * 0.6
                + uSeed * 0.071;
    vec3 rainbow = spectrum(sweep);
    // 窄光带：只有反射角对上的那一条亮起来，倾斜时扫过卡面
    float band = pow(0.5 + 0.5 * cos(TAU * (sweep * 0.8 + 0.15)), 5.0);
    float mask;
    vec3 foil;
    if (uTier < 2.5) {
      // R：珍珠光，落在银边和画面里的高光上
      mask = metal * 0.85 + chrome * (1.0 - metal) * 0.35;
      foil = mix(vec3(0.92, 0.96, 1.0), rainbow, 0.4);
    } else if (uTier < 3.5) {
      // SR：斜向蚀刻细纹镭射
      float etch = 0.6 + 0.4 * sin(dot(q, vec2(-0.55, 0.835)) * px * 1.6);
      mask = metal + (1.0 - metal) * smoothstep(0.32, 0.7, lum) * (1.0 - smoothstep(0.55, 0.9, satur)) * 0.55;
      foil = rainbow * etch;
    } else {
      // SSR：放射棱镜 + 同心细环，整张卡都有
      float ang = atan(q.y, q.x);
      float r = length(q);
      float rays = 0.7 + 0.3 * cos(ang * 18.0 + r * 6.0 + dot(uView, vec2(2.4, -1.6)));
      float rings = 0.86 + 0.14 * sin(r * px * 0.9);
      vec3 prism = spectrum(sweep * 0.8 + ang * 0.32 + r * 0.8);
      // 原画已经画了彩虹底，暗部（陨石本体、深色天空）保留原画，镭射只落在亮的星云和金线上
      mask = max(0.05 + 0.95 * smoothstep(0.18, 0.7, lum), metal);
      foil = mix(rainbow, prism, 0.55) * rays * rings;
    }
    float amount = holo * mask * (0.07 + 0.93 * band) * (0.18 + 0.82 * energy) * (0.12 + 1.0 * lum + 0.25 * metal);
    color += foil * amount * (1.0 - color * 0.55) * 0.58;
  }

  // ---------- 闪粉：每粒有自己的朝向，只在角度对上时一闪 ----------
  float density = isBack ? 0.14 : (uTier < 1.5 ? 0.09 : (uTier < 2.5 ? 0.16 : (uTier < 3.5 ? 0.3 : 0.48)));
  vec2 gp = uv * vec2(px, px * ASPECT) / 3.2;
  vec2 cell = floor(gp);
  vec2 f = fract(gp) - 0.5;
  float h = hash12(cell + uSeed * 7.3);
  vec2 jitter = hash22(cell + 11.7) - 0.5;
  vec3 FN = normalize(vec3((hash22(cell * 1.31 + 4.7) - 0.5) * 1.15, 1.0));
  float fh = sat(dot(FN, Hv));
  float glint = pow(fh, 420.0) + pow(fh, 90.0) * 0.03;
  float shape = sat(1.0 - length(f - jitter * 0.5) * 2.6);
  float flake = step(1.0 - density, h) * glint * shape;
  vec3 flakeCol = isBack
    ? vec3(1.0, 0.86, 0.6)
    : (uTier > 3.5 ? mix(spectrum(h * 4.0 + uView.x), vec3(1.0), 0.4) : vec3(1.0, 0.97, 0.92));
  // 卡背：闪粉落在烫金线上，黑底只留零星几颗，避免连成网格
  float flakeGain = isBack ? 1.25 * metal + 0.06 : (uTier < 1.5 ? 0.45 : 0.6 + holo);
  color += flakeCol * flake * flakeGain * (0.3 + 0.7 * energy);

  // ---------- 星芒：画面里的亮点拉出十字光，随角度明灭（SR / SSR） ----------
  if (uTier > 2.5) {
    float sx = 0.0;
    float sy = 0.0;
    for (int i = 1; i <= 6; i++) {
      float fi = float(i);
      float w = exp(-fi * 0.5);
      vec2 ox = vec2(uTexel.x * fi * 2.5, 0.0);
      vec2 oy = vec2(0.0, uTexel.y * fi * 2.5);
      sx += w * (pow(tap(uv + ox), 12.0) + pow(tap(uv - ox), 12.0));
      sy += w * (pow(tap(uv + oy), 12.0) + pow(tap(uv - oy), 12.0));
    }
    float crossLight = abs(sx - sy) * (1.0 - smoothstep(0.45, 0.85, lum));
    float tw = pow(0.5 + 0.5 * cos(hash12(floor(uv * vec2(26.0, 36.0))) * TAU + uView.x * 6.5 - uView.y * 5.0 + uLight.x * 3.0), 3.0);
    color += vec3(1.0, 0.94, 0.84) * crossLight * tw * holo * (0.35 + 0.9 * energy) * 0.9;
  }

  // ---------- 卡背黑底：天鹅绒般的细微光泽 ----------
  if (isBack) {
    float velvet = (1.0 - metal) * (1.0 - smoothstep(0.08, 0.2, lum));
    float nap = pow(sat(dot(normalize(vec3(-grad * 1.5, 1.0)), Hv)), 8.0);
    color += vec3(0.42, 0.36, 0.3) * velvet * nap * 0.06 * (0.4 + 0.6 * energy);
  }

  // ---------- 切边倒角：朝向光源的一侧亮起一道细边 ----------
  float rim = 1.0 - smoothstep(0.0, 0.0065, edgeDist);
  vec2 toLight = Lp.xy - P.xy;
  float facing = sat(dot(outward, toLight / (length(toLight) + 1e-4)));
  color += vec3(1.0, 0.97, 0.92) * rim * (0.06 + 0.5 * facing * facing) * (0.3 + 0.7 * energy);

  // ---------- 整体柔光 ----------
  float d = length((uv - uLight) * vec2(1.0, ASPECT));
  color += vec3(1.0, 0.98, 0.95) * exp(-d * d * 9.0) * 0.06 * energy;

  // ---------- UR：核心光呼吸 ----------
  if (isUR) {
    float breath = 0.5 + 0.5 * sin(uTime * 1.6);
    float core = exp(-gemR * gemR * 260.0) * (0.25 + 0.45 * breath);
    float halo = exp(-gemR * gemR * 14.0) * (0.03 + 0.07 * breath);
    color += vec3(1.0, 0.95, 0.85) * (core + halo);
  }

  color = softKnee(color);
  color += (hash12(gl_FragCoord.xy) - 0.5) / 255.0;
  gl_FragColor = vec4(color, 1.0);
}
`
