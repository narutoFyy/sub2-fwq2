import { flushPromises, mount, shallowMount } from '@vue/test-utils'
import { createI18n } from 'vue-i18n'
import { afterEach, expect, it, vi } from 'vitest'
import type { GachaTicketGrant } from '@/api/gacha'
import en from '@/i18n/locales/en/gacha'
import { GACHA_API_KEY, cardById, resetGachaStatus } from '../../useGacha'
import HoloCard from '../../components/HoloCard.vue'
import GachaPage from '../GachaPage.vue'
import DrawHistory from '../DrawHistory.vue'
import TicketList from '../TicketList.vue'

vi.mock('@/stores/app', () => ({ useAppStore: () => ({ showError: vi.fn() }) }))
vi.mock('../../holo/renderer', () => ({ loadImage: vi.fn().mockResolvedValue(null) }))

const card = cardById(1)
const record = { id: 1, card_id: 1, rarity: card.rarity, pool: 'single', reward: 0.2, created_at: '2026-12-01' }
function options(tickets: GachaTicketGrant[] = []) {
  const status = { enabled: true, intro_dismissed: true, tickets_available: 2, pity_threshold: 100, pity_count: 0 }
  return {
    plugins: [createI18n({ legacy: false, locale: 'en', messages: { en } })],
    provide: { [GACHA_API_KEY]: {
      getHistory: async () => ({ items: [record], total: 1 }),
      getTickets: async () => ({ items: tickets, total: tickets.length }),
      getCollection: async () => [],
      getStatus: async () => status,
      inviteAvailable: () => false,
      draw: async () => ({ ...status, cards: [record] })
    } }
  }
}

afterEach(resetGachaStatus)

it('localizes automatic ticket sources and preserves only manual notes', async () => {
  const automatic = [
    { source: 'invite', reason: '邀请新用户 #2 注册' },
    { source: 'invite_paid', reason: '好友 #2 累计充值满 10 元' },
    { source: 'launch', reason: '抽卡上线：千元老客户送一次十连' },
    { source: 'recharge', reason: '充值 ¥100.00 送券' },
    { source: 'admin_topup', reason: '后台加款 ¥100.00 送券' }
  ] as const
  const note = '客服补发 · Case #42'
  const tickets: GachaTicketGrant[] = [
    ...automatic,
    { source: 'admin_manual' as const, reason: note },
    { source: 'admin_manual' as const, reason: '' }
  ].map((item, i) => ({
    ...item, id: i + 1, quantity: 1, remaining: 1, base_amount: 0,
    status: 'active', created_at: '2026-12-01', expires_at: '2099-12-31'
  }))
  const list = mount(TicketList, { global: options(tickets) })
  await flushPromises()
  const rows = list.findAll('li')
  expect(rows).toHaveLength(tickets.length)
  automatic.forEach(({ source }, i) => {
    expect(rows[i].text()).not.toMatch(/\p{Script=Han}/u)
    expect(rows[i].get('p').text()).toBe(en.gacha.tickets.source[source])
  })
  expect(rows[automatic.length].get('p span').text()).toBe(`· ${note}`)
  expect(rows[automatic.length + 1].get('p').text()).toBe(en.gacha.tickets.source.admin_manual)
  list.unmount()
})

it('displays the English name in history and the single draw result', async () => {
  const history = mount(DrawHistory, { global: options() })
  await flushPromises()
  expect(history.text()).toContain(card.en)
  expect(history.text()).not.toMatch(/\p{Script=Han}/u)
  history.unmount()
  const page = shallowMount(GachaPage, { global: options() })
  await flushPromises()
  await page.get('[aria-label="Summon once, uses 1 ticket"]').trigger('click')
  await flushPromises()
  page.getComponent({ name: 'SummonFx' }).vm.$emit('done')
  await flushPromises()
  expect(page.get('.stage__name').text()).toBe(card.en)
  expect(page.text()).not.toMatch(/\p{Script=Han}/u)
  page.unmount()
})

it('localizes both sides of the interactive card for screen readers', () => {
  for (const flipped of [false, true]) {
    const wrapper = mount(HoloCard, { props: { card, flipped, idle: false, effects: false }, global: options() })
    const label = wrapper.attributes('aria-label')
    expect(label).toContain(flipped ? 'Card back' : card.en)
    expect(label).toContain('tap to flip')
    expect(label).not.toMatch(/\p{Script=Han}/u)
    wrapper.unmount()
  }
})
