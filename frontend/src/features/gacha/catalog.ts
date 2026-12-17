// 矿石图鉴 · 第一辑：50 张正面 + 1 张共用卡背（星盘）。
// 图片由 Vite 打包成带哈希的文件名，后端按一年 immutable 缓存下发；这里只拿 URL，不会提前下载。

export type GachaRarity = 'N' | 'R' | 'SR' | 'SSR' | 'UR'
export type HoloTier = 'BACK' | GachaRarity

export interface GachaCard {
  id: string
  cn: string
  en: string
  rarity: GachaRarity
  /** 卡面主色，用于卡牌背后的环境光 */
  tint: string
}

export function localizedCardName(card: GachaCard, locale: string): string {
  return locale.startsWith('zh') ? card.cn : card.en
}

const RAW: Array<[string, string, string, GachaRarity, string]> = [
  ['001', '鹅卵石', 'RIVER PEBBLE', 'N', '#1d2a32'],
  ['002', '砂岩', 'SANDSTONE', 'N', '#38231c'],
  ['003', '页岩', 'SHALE', 'N', '#1d302b'],
  ['004', '石灰岩', 'LIMESTONE', 'N', '#25312b'],
  ['005', '玄武岩', 'BASALT', 'N', '#142438'],
  ['006', '花岗岩', 'GRANITE', 'N', '#302329'],
  ['007', '大理石', 'MARBLE', 'N', '#252938'],
  ['008', '板岩', 'SLATE', 'N', '#19262c'],
  ['009', '浮石', 'PUMICE', 'N', '#1b2e34'],
  ['010', '燧石', 'FLINT', 'N', '#332520'],
  ['011', '石英', 'QUARTZ', 'N', '#192538'],
  ['012', '云母', 'MICA', 'N', '#292314'],
  ['013', '方解石', 'CALCITE', 'N', '#22383b'],
  ['014', '赤铁矿', 'HEMATITE', 'N', '#2c2227'],
  ['015', '磁铁矿', 'MAGNETITE', 'N', '#1f2632'],
  ['016', '石膏', 'GYPSUM', 'N', '#382828'],
  ['017', '黄铁矿', 'PYRITE', 'N', '#34291d'],
  ['018', '玛瑙', 'AGATE', 'N', '#38221c'],
  ['019', '碧玉', 'JASPER', 'N', '#382d24'],
  ['020', '珊瑚石', 'FOSSIL CORAL', 'N', '#1b3537'],
  ['021', '木化石', 'PETRIFIED WOOD', 'N', '#292b1b'],
  ['022', '岩盐', 'HALITE', 'N', '#382328'],
  ['023', '虎眼石', 'TIGER EYE', 'N', '#382921'],
  ['024', '黑曜石', 'OBSIDIAN', 'N', '#31211e'],
  ['025', '紫水晶', 'AMETHYST', 'R', '#2e1d42'],
  ['026', '青金石', 'LAPIS LAZULI', 'R', '#162243'],
  ['027', '孔雀石', 'MALACHITE', 'R', '#102e29'],
  ['028', '琥珀', 'AMBER', 'R', '#392512'],
  ['029', '萤石', 'FLUORITE', 'R', '#22253b'],
  ['030', '海蓝宝', 'AQUAMARINE', 'R', '#162d3f'],
  ['031', '月光石', 'MOONSTONE', 'R', '#172434'],
  ['032', '石榴石', 'GARNET', 'R', '#391a29'],
  ['033', '粉晶', 'ROSE QUARTZ', 'R', '#3e2530'],
  ['034', '绿松石', 'TURQUOISE', 'R', '#183638'],
  ['035', '碧玺', 'TOURMALINE', 'R', '#302233'],
  ['036', '欧泊', 'OPAL', 'R', '#1b2c35'],
  ['037', '拉长石', 'LABRADORITE', 'R', '#172b38'],
  ['038', '橄榄石', 'PERIDOT', 'R', '#2a331b'],
  ['039', '金刚石', 'DIAMOND', 'R', '#1e2a35'],
  ['040', '潮汐石', 'TIDE STONE', 'SR', '#112746'],
  ['041', '熔心石', 'MAGMA HEART', 'SR', '#3a1e15'],
  ['042', '霜华石', 'FROST BLOOM', 'SR', '#1a3041'],
  ['043', '雷鸣石', 'THUNDER STONE', 'SR', '#1b2041'],
  ['044', '森灵石', 'FOREST SPIRIT', 'SR', '#112f2b'],
  ['045', '逐日石', 'SUN CHASER', 'SR', '#37241c'],
  ['046', '镜月石', 'MIRROR MOON', 'SR', '#192433'],
  ['047', '星砂石', 'STAR SAND', 'SR', '#291a39'],
  ['048', '龙脉石', 'DRAGON VEIN', 'SSR', '#0e3021'],
  ['049', '虚空石', 'VOID STONE', 'SSR', '#281437'],
  ['050', '陨星石', 'METEORITE', 'SSR', '#331726'],
  ['051', '无限宝石', 'INFINITY GEM', 'UR', '#2a2418']
]

export const GACHA_CARDS: readonly GachaCard[] = RAW.map(([id, cn, en, rarity, tint]) => ({ id, cn, en, rarity, tint }))

export const GACHA_CARD_TOTAL = GACHA_CARDS.length

export const RARITY_LABEL: Record<GachaRarity, string> = {
  N: '普通',
  R: '稀有',
  SR: '史诗',
  SSR: '传说',
  UR: '至尊'
}

const fullUrls = import.meta.glob<string>('./assets/cards/*.webp', { eager: true, query: '?url', import: 'default' })
const thumbUrls = import.meta.glob<string>('./assets/thumbs/*.webp', { eager: true, query: '?url', import: 'default' })

export function cardImageUrl(id: string): string {
  return fullUrls[`./assets/cards/${id}.webp`] ?? ''
}

export function cardThumbUrl(id: string): string {
  return thumbUrls[`./assets/thumbs/${id}.webp`] ?? ''
}

export const CARD_BACK_URL = cardImageUrl('back')
export const CARD_BACK_THUMB_URL = cardThumbUrl('back')

export function findGachaCard(id: string): GachaCard | undefined {
  return GACHA_CARDS.find((card) => card.id === id)
}
