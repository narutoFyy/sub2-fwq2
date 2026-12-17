import { flushPromises, mount } from '@vue/test-utils'
import { createI18n } from 'vue-i18n'
import { describe, expect, it, vi } from 'vitest'
import type { GachaConfig } from '@/api/admin/gacha'
import en from '@/i18n/locales/en/gacha'
import ConfigPanel from '../ConfigPanel.vue'
import VouchersPanel from '../VouchersPanel.vue'
import { GACHA_ADMIN_API_KEY } from '../useGachaAdmin'

vi.mock('@/stores/app', () => ({ useAppStore: () => ({ showSuccess: vi.fn(), showError: vi.fn() }) }))

function config(): GachaConfig {
  return {
    enabled: false, free_min_recharge_30d: 10, free_daily_budget: 10, pity_threshold: 100,
    ticket_validity_days: 30, ticket_tiers: [{ min_amount: 10, tickets: 1 }],
    tickets_per_topup_cap: 30, tickets_per_user_month_cap: 60, invite_ticket_enabled: true,
    invite_register_tickets: 1, invite_daily_cap: 0, invite_paid_threshold: 10, invite_paid_tickets: 3,
    ur_monthly_stock: 2, ur_fallback_amount: 20, launch_threshold: 1000, launch_tickets: 10,
    free_pool: [{ rarity: 'N', weight: 1_000_000, amount: 0.1 }],
    single_pool: [{ rarity: 'SSR', weight: 1_000_000, amount: 5 }],
    guaranteed_pool: [{ rarity: 'SR', weight: 1_000_000, amount: 1.5 }]
  }
}

function options(api: object) {
  return {
    plugins: [createI18n({ legacy: false, locale: 'en', messages: { en: { ...en, common: { cancel: 'Cancel' } } } })],
    provide: { [GACHA_ADMIN_API_KEY]: api },
    stubs: { Toggle: true, BaseDialog: true, Pagination: true }
  }
}

describe('gacha admin', () => {
  it('keeps cleared required fields empty, blocks submission, and accepts explicit zero', async () => {
    const updateConfig = vi.fn().mockResolvedValue(config())
    const wrapper = mount(ConfigPanel, { props: { config: config() }, global: options({ updateConfig }) })
    const save = wrapper.get('button[type=submit]')
    const field = wrapper.get('input[type=number]')
    await field.setValue('')
    expect((field.element as HTMLInputElement).value).toBe('')
    expect(save.attributes('disabled')).toBeDefined()
    await wrapper.trigger('submit')
    expect(updateConfig).not.toHaveBeenCalled()
    await field.setValue('0')
    expect(save.attributes('disabled')).toBeUndefined()
    await wrapper.trigger('submit')
    expect(updateConfig).toHaveBeenCalledWith(expect.objectContaining({ free_min_recharge_30d: 0 }))
    wrapper.unmount()
  })

  it.each(['fallback', 'missing SSR', 'overflow', 'null', 'tier', 'amount'])('rejects %s', async (issue) => {
    const cfg = config()
    if (issue === 'fallback') cfg.ur_fallback_amount = 500
    if (issue === 'missing SSR') cfg.single_pool[0].rarity = 'R'
    if (issue === 'overflow') cfg.single_pool[0].weight = Number.MAX_SAFE_INTEGER
    if (issue === 'null') Object.assign(cfg, { invite_paid_threshold: null })
    const updateConfig = vi.fn()
    const wrapper = mount(ConfigPanel, { props: { config: cfg }, global: options({ updateConfig }) })
    if (issue === 'tier') await wrapper.get('input[aria-label="gives"]').setValue('')
    if (issue === 'amount') await wrapper.get('input[aria-label^="SSR "][max="200"]').setValue('')
    expect(wrapper.get('button[type=submit]').attributes('disabled')).toBeDefined()
    await wrapper.trigger('submit')
    expect(updateConfig).not.toHaveBeenCalled()
    wrapper.unmount()
  })

  it('shows delivered refund tasks by default and confirms recovery once', async () => {
    const row = { id: 15, status: 'delivered', recovery_requested_at: '2026-12-01', recovery_order_id: 23 }
    const listURVouchers = vi.fn().mockResolvedValueOnce({ items: [row], total: 1 }).mockResolvedValue({ items: [], total: 0 })
    const recoverURVoucher = vi.fn().mockResolvedValue({})
    const global = options({ listURVouchers, recoverURVoucher })
    const wrapper = mount(VouchersPanel, {
      props: { config: config() },
      global: { ...global, stubs: {
        ...global.stubs,
        DataTable: { inheritAttrs: false, props: ['data'], template: '<div v-for="r in data" :key="r.id"><slot name="cell-status" :row="r"/><slot name="cell-actions" :row="r"/></div>' }
      } }
    })
    await flushPromises()
    expect(listURVouchers).toHaveBeenCalledWith(1, 20, expect.objectContaining({ status: 'actionable' }))
    expect(wrapper.text()).toContain('Refunded order #23')
    await wrapper.get('[data-test=gacha-recover]').trigger('click')
    await flushPromises()
    expect(recoverURVoucher).toHaveBeenCalledWith(15)
    expect(wrapper.find('[data-test=gacha-recover]').exists()).toBe(false)
    expect(wrapper.emitted('changed')).toHaveLength(1)
    wrapper.unmount()
  })
})
