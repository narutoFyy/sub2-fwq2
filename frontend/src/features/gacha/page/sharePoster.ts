import QRCode from 'qrcode'
import type { GachaDrawRecord } from '@/api/gacha'
import { cardImageUrl, cardThumbUrl, localizedCardName, type GachaRarity } from '../catalog'
import { loadImage } from '../holo/renderer'
import { cardById, formatReward } from '../useGacha'

type Translate = (key: string, values?: Record<string, string>) => string
const colors: Record<GachaRarity, string> = {
  N: '#c1c9d5', R: '#8fcbff', SR: '#ccabff', SSR: '#ffc765', UR: '#ffe9ad'
}

// Loaded only on an explicit share action. No DOM capture, identity fields or remote images.
export async function sharePoster(records: GachaDrawRecord[], link: string, locale: string, t: Translate): Promise<Blob> {
  const ten = records.length === 10
  if (!ten && records.length !== 1) throw new Error('Incomplete draw')
  const cards = records.map((r) => {
    const card = cardById(r.card_id)
    if (r.status !== 'granted' || Number(card.id) !== r.card_id || card.rarity !== r.rarity || !Number.isFinite(r.reward)) {
      throw new Error('Invalid draw')
    }
    return card
  })
  const images = await Promise.all(cards.map(({ id }) => loadImage(ten ? cardThumbUrl(id) : cardImageUrl(id))))
  const canvas = document.createElement('canvas')
  canvas.width = 1080
  canvas.height = 1440
  const ctx = canvas.getContext('2d')
  if (!ctx) throw new Error('Canvas unavailable')
  const gold = '#efcf91'
  const white = '#fcf6e9'
  const muted = '#c9c4ba'
  const font = 'Geist, "PingFang SC", "Microsoft YaHei", sans-serif'
  const label = (text: string, x: number, y: number, px: number, color: string, max: number, align: CanvasTextAlign = 'left', weight = 600) => {
    ctx.font = `${weight} ${px}px ${font}`
    ctx.fillStyle = color
    ctx.textAlign = align
    ctx.fillText(text, x, y, max)
  }

  const bg = ctx.createRadialGradient(540, 540, 40, 540, 540, 940)
  bg.addColorStop(0, '#383146')
  bg.addColorStop(0.65, '#17151e')
  bg.addColorStop(1, '#09090d')
  ctx.fillStyle = bg
  ctx.fillRect(0, 0, 1080, 1440)
  ctx.strokeStyle = '#f5ce811e'
  for (const radius of [370, 416, 430, 534]) {
    ctx.beginPath()
    ctx.arc(540, 620, radius, 0, Math.PI * 2)
    ctx.stroke()
  }
  for (let i = 1; i < 235; i++) {
    const x = (i * 731) % 1080
    const y = (i * i * 131) % 1440
    ctx.fillStyle = '#f8db9c66'
    ctx.fillRect(x, y, 2, 2)
    if (i % 11 === 0) {
      ctx.fillRect(x - 5, y, 12, 1)
      ctx.fillRect(x, y - 5, 1, 12)
    }
  }
  ctx.strokeStyle = '#daa65d77'
  ctx.lineWidth = 2
  ctx.strokeRect(26, 26, 1028, 1388)
  label(t('gacha.share.brand'), 68, 98, 30, gold, 640)
  label(records[0].draw_day, 1012, 98, 28, muted, 290, 'right', 400)
  label(t(ten ? 'gacha.share.ten' : 'gacha.share.one'), 64, 202, 74, white, 535)
  const total = records.reduce((sum, r) => sum + r.reward, 0)
  const hasSeat = records.some((r) => r.rarity === 'UR' && !r.ur_converted)
  if (total || !hasSeat) label('+' + formatReward(total), 1012, hasSeat ? 172 : 196, 48, gold, 387, 'right')
  if (hasSeat) label(t('gacha.wins.voucher'), 1012, 220, 30, gold, 438, 'right')

  images.forEach((image, i) => {
    const r = records[i]
    const x = ten ? 66 + (i % 5) * 193 : 300
    const y = ten ? 277 + Math.floor(i / 5) * 375 : 260
    const w = ten ? 176 : 480
    const h = w * 1.4
    const color = colors[r.rarity]
    ctx.save()
    ctx.shadowColor = color + '55'
    ctx.shadowBlur = r.rarity === 'UR' || r.rarity === 'SSR' ? 30 : 8
    ctx.drawImage(image, x, y, w, h)
    ctx.restore()
    const prize = r.ur_converted && r.reward === 0 ? t('gacha.share.zeroCredit')
      : r.ur_converted ? t('gacha.share.converted', { amount: formatReward(r.reward) })
      : r.rarity === 'UR' ? t('gacha.share.voucher') : '+' + formatReward(r.reward)
    if (ten) {
      label(r.rarity, x + w / 2, y + h + 40, 32, color, w, 'center', 700)
      label(prize, x + w / 2, y + h + 77, 26, white, w, 'center', 500)
    } else {
      label(r.rarity + '  /  ' + localizedCardName(cards[i], locale), 540, 1018, 52, color, 910, 'center')
      if (r.ur_converted) label(prize, 540, 1070, 30, white, 880, 'center')
    }
  })
  ctx.fillStyle = '#e4c68866'
  ctx.fillRect(66, 1096, 948, 2)
  if (link) {
    const qr = await QRCode.toCanvas(link, { errorCorrectionLevel: 'M', margin: 4, scale: 6 })
    const size = Math.min(qr.width, 252)
    ctx.imageSmoothingEnabled = false
    ctx.drawImage(qr, 1012 - size, 1248 - size / 2, size, size)
    label(t('gacha.share.join'), 68, 1210, 45, gold, 646)
    // The QR always contains the complete URL. Wrap normal links without ellipses.
    ctx.font = `400 28px ${font}`
    const lines = ['']
    for (const c of link) {
      if (ctx.measureText(lines[lines.length - 1] + c).width > 650) lines.push('')
      lines[lines.length - 1] += c
    }
    const display = lines.length <= 3 ? lines : [t('gacha.share.scan')]
    display.forEach((line, i) => label(line, 68, 1272 + 40 * i, 28, white, 650, 'left', 400))
  } else {
    label(t('gacha.title'), 540, 1240, 50, gold, 850, 'center')
    label(t('gacha.share.brand'), 540, 1310, 28, muted, 850, 'center')
  }
  return new Promise((resolve, reject) => canvas.toBlob((blob) => {
    if (blob) resolve(blob)
    else reject(new Error('Image export failed'))
  }, 'image/png'))
}
