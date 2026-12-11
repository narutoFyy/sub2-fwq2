import { describe, expect, it } from 'vitest'
import { guideCopyEn, guideCopyZh } from '../copy'

describe('onboarding purchase copy', () => {
  it('shows the current shop amounts and direct top-up contact in Chinese and English', () => {
    const chinese = guideCopyZh.buy.body('购买套餐')
    expect(chinese).toContain('1 / 5 / 10 / 50 / 100 / 200 / 300')
    expect(chinese).toContain('3368833742')
    expect(chinese).toContain('1127453722')
    expect(chinese).toContain('3%')

    const english = guideCopyEn.buy.body('Buy plan')
    expect(english).toContain('$1 / $5 / $10 / $50 / $100 / $200 / $300')
    expect(english).toContain('3368833742')
    expect(english).toContain('1127453722')
    expect(english).toContain('3%')
  })
})
