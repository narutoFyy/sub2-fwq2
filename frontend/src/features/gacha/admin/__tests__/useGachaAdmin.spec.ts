import { describe, expect, it } from 'vitest'
import {
  GACHA_WEIGHT_TOTAL,
  money,
  moneyPrecise,
  parseUserTokens,
  percentToWeight,
  poolExpected,
  weightToPercent
} from '../useGachaAdmin'

describe('parseUserTokens', () => {
  it('splits ids and emails, dedupes and flags the rest', () => {
    const parsed = parseUserTokens('2, #2 friend@QQ.com\nfriend@qq.com；nobody@example.com 999 abc 0')
    expect(parsed.ids).toEqual([2, 999])
    expect(parsed.emails).toEqual(['friend@qq.com', 'nobody@example.com'])
    expect(parsed.invalid).toEqual(['abc', '0'])
  })

  it('returns nothing for blank input', () => {
    expect(parseUserTokens('  \n , ')).toEqual({ ids: [], emails: [], invalid: [] })
  })
})

describe('amounts', () => {
  it('trims trailing zeros', () => {
    expect(money(100)).toBe('100')
    expect(money(0)).toBe('0')
    expect(money(1.5)).toBe('1.5')
    expect(money(2.656)).toBe('2.66')
    expect(moneyPrecise(0.1049)).toBe('0.105')
    expect(moneyPrecise(0.295)).toBe('0.295')
  })

  it('round-trips percent and weight without drift', () => {
    for (const weight of [979_000, 20_000, 1_000, 5_000, 945_000, 172_000, 2_000]) {
      expect(percentToWeight(weightToPercent(weight))).toBe(weight)
    }
    expect(percentToWeight(0.0001)).toBe(1)
  })

  it('computes the expected credit per draw, pricing UR at the fallback amount', () => {
    const pool = [
      { rarity: 'SR' as const, weight: 945_000, amount: 1.5 },
      { rarity: 'SSR' as const, weight: 50_000, amount: 5 },
      { rarity: 'UR' as const, weight: 5_000, amount: 0 }
    ]
    expect(pool.reduce((s, p) => s + p.weight, 0)).toBe(GACHA_WEIGHT_TOTAL)
    // 0.945 × 1.5 + 0.05 × 5 + 0.005 × 20
    expect(poolExpected(pool, 20)).toBeCloseTo(1.7675, 6)
    expect(poolExpected(pool)).toBeCloseTo(1.6675, 6)
  })
})
