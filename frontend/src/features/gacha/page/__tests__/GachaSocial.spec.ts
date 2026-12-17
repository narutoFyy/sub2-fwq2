import { defineComponent, ref } from 'vue'
import { flushPromises, mount, shallowMount } from '@vue/test-utils'
import { createI18n } from 'vue-i18n'
import { afterEach, beforeEach, expect, it, vi } from 'vitest'
import { getInviteLink, type GachaDrawRecord, type GachaStatus } from '@/api/gacha'
import zh from '@/i18n/locales/zh/gacha'
import en from '@/i18n/locales/en/gacha'
import { GACHA_API_KEY, formatReward, resetGachaStatus, yuan } from '../../useGacha'
import GachaPage from '../GachaPage.vue'
import TenProgress from '../TenProgress.vue'
import RecentWins from '../RecentWins.vue'
import ShareDialog from '../ShareDialog.vue'
import TenPullReveal from '../TenPullReveal.vue'
import HoloCard from '../../components/HoloCard.vue'
import * as motion from '@/features/motion/env'
import { useInviteTerms } from '../useInviteTerms'

const mocks = vi.hoisted(() => ({
  copy: vi.fn(), error: vi.fn(), poster: vi.fn(), detail: vi.fn(), flag: vi.fn()
}))
const owner = ref(1)
vi.mock('@/stores/auth', () => ({ useAuthStore: () => ({ get user() { return { id: owner.value } } }) }))
vi.mock('@/stores/app', () => ({ useAppStore: () => ({ showError: mocks.error }) }))
vi.mock('@/composables/useClipboard', () => ({ useClipboard: () => ({ copyToClipboard: mocks.copy }) }))
vi.mock('@/api/user', () => ({ getAffiliateDetail: mocks.detail }))
vi.mock('@/utils/featureFlags', () => ({ isFeatureFlagEnabled: mocks.flag, FeatureFlags: { affiliate: {} } }))
vi.mock('../sharePoster', () => ({ sharePoster: mocks.poster }))
vi.mock('../../holo/renderer', () => ({ loadImage: async () => null }))

const record = {
  id: 1, user_id: 1, card_id: 48, pool: 'single', rarity: 'SSR', reward: 5,
  status: 'granted', batch_id: 'private', slot: 1, created_at: '2026-12-17',
  draw_day: '2026-12-17', ur_converted: false, pity_triggered: false
} satisfies GachaDrawRecord

const status = () => ({
  enabled: true, free_eligible: true, tickets_available: 6, intro_dismissed: true, pity_count: 0, pity_threshold: 100,
  rules: { invite_enabled: true, invite_register_tickets: 1, invite_paid_threshold: 10, invite_paid_tickets: 3 }
} as GachaStatus)
const api = {
  getStatus: vi.fn(), draw: vi.fn(), getCollection: async () => [], getRecentWins: vi.fn(),
  getInviteLink: vi.fn(), inviteAvailable: vi.fn()
}
function options(locale = 'zh') {
  return {
    plugins: [createI18n({ legacy: false, locale, messages: { zh, en } })],
    provide: { [GACHA_API_KEY]: api }
  }
}
beforeEach(() => {
  vi.resetAllMocks()
  owner.value = 1
  api.inviteAvailable.mockReturnValue(true)
  api.getStatus.mockResolvedValue(status())
  api.getInviteLink.mockResolvedValue('https://local.test/register?aff=ABCD')
  mocks.poster.mockResolvedValue(new Blob())
  mocks.flag.mockReturnValue(true)
})
afterEach(() => {
  vi.useRealTimers()
  vi.restoreAllMocks()
  vi.unstubAllGlobals()
  resetGachaStatus()
})

it('shows only spendable tickets and uses live signup, paid and partial cap rules', async () => {
  const state = ref(status())
  const available = ref(true)
  const wrapper = mount(defineComponent({
    components: { TenProgress },
    setup: () => ({ state, terms: useInviteTerms(() => state.value, () => available.value) }),
    template: '<TenProgress :tickets="state.tickets_available" :terms="terms" />'
  }), { global: options() })
  expect(wrapper.text()).toContain('还差 4 张券')
  expect(wrapper.findAll('.filled')).toHaveLength(6)
  expect(wrapper.text()).toContain('符合条件的好友注册可得 1 张')
  expect(wrapper.text()).toContain('累计实付满 ¥10 可再得 3 张')
  expect(api.getInviteLink).not.toHaveBeenCalled()
  await wrapper.get('button').trigger('click')
  await flushPromises()
  expect(mocks.copy).toHaveBeenCalledWith('https://local.test/register?aff=ABCD', expect.any(String))
  Object.assign(state.value.rules!, { invite_register_tickets: 4, invite_paid_tickets: 7, invite_paid_threshold: 13.75, invite_daily_cap: 5 })
  state.value.invite_register_today = 3
  await flushPromises()
  expect(wrapper.text()).toContain('注册可得 2 张')
  expect(wrapper.text()).toContain('¥13.75 可再得 7 张')
  state.value.invite_register_today = 5
  state.value.tickets_available = 14
  await flushPromises()
  expect(wrapper.text()).toContain('已达上限')
  expect(wrapper.text()).not.toContain('注册可得')
  expect(wrapper.text()).toContain('已集齐')
  expect(wrapper.findAll('.filled')).toHaveLength(10)
  expect(wrapper.find('button').exists()).toBe(true)
  state.value.rules!.invite_paid_threshold = 0
  await flushPromises()
  expect(wrapper.text()).toContain('完成实付充值')
  expect(wrapper.text()).not.toContain('¥0')
  state.value.rules!.invite_paid_tickets = 0
  await flushPromises()
  expect(wrapper.find('button').exists()).toBe(false)
  state.value.invite_register_paused = true
  await flushPromises()
  expect(wrapper.text()).toContain('暂不可用')
  state.value.invite_register_paused = false
  state.value.rules!.invite_daily_cap = 0
  state.value.tickets_available = 0
  await flushPromises()
  expect(wrapper.text()).toContain('还差 10 张')
  expect(wrapper.text()).toContain('注册可得 4 张')
  expect(wrapper.text()).not.toContain('累计实付')
  available.value = false
  await flushPromises()
  expect(wrapper.find('button').exists()).toBe(false)
  available.value = true
  state.value.rules!.invite_enabled = false
  await flushPromises()
  expect(wrapper.find('button').exists()).toBe(false)
  wrapper.unmount()
})

it('hides the feed, progress and invite tab while draws are closed', async () => {
  api.getStatus.mockResolvedValue({ ...status(), enabled: false })
  const page = shallowMount(GachaPage, { global: options() })
  await flushPromises()
  expect(page.findComponent(RecentWins).exists()).toBe(false)
  expect(page.findComponent(TenProgress).exists()).toBe(false)
  expect(page.text()).not.toContain('邀请好友')
  page.unmount()
})

it('renders only anonymous prize fields, distinguishes voucher and conversion and removes stale wins', async () => {
  vi.useFakeTimers()
  const ur = { card_id: 51, rarity: 'UR', reward: 0, ur_converted: false }
  api.getRecentWins.mockResolvedValueOnce([ur, { ...ur, reward: 17, ur_converted: true }, record, { ...record, card_id: 99 }])
    .mockResolvedValueOnce([]).mockRejectedValueOnce(new Error('offline'))
  const feed = mount(RecentWins, { global: options('en') })
  await flushPromises()
  expect(feed.findAll('li')).toHaveLength(3)
  expect(feed.text()).toContain('GPT Team seat voucher')
  expect(feed.text()).toContain('Converted to ¥17 credit')
  expect(feed.text()).toContain('Won ¥5 credit')
  expect(feed.html()).not.toContain('private')
  await vi.advanceTimersByTimeAsync(30000)
  expect(feed.find('section').exists()).toBe(false)
  await vi.advanceTimersByTimeAsync(30000)
  expect(feed.find('section').exists()).toBe(false)
  expect(mocks.error).not.toHaveBeenCalled()
  feed.unmount()
  await vi.advanceTimersByTimeAsync(30000)
  expect(api.getRecentWins).toHaveBeenCalledTimes(3)
})

it('only shares the completed draw on request and allows a retry after a failed render', async () => {
  api.draw.mockResolvedValue({ ...status(), cards: [record] })
  const page = shallowMount(GachaPage, { global: options() })
  await flushPromises()
  await page.get('[mode="one"]').trigger('click')
  await flushPromises()
  page.getComponent({ name: 'SummonFx' }).vm.$emit('done')
  await flushPromises()
  expect(page.findComponent(ShareDialog).exists()).toBe(false)
  await page.get('.stage__actions button').trigger('click')
  expect(page.getComponent(ShareDialog).props('cards')).toEqual([record])
  page.unmount()
  mocks.poster.mockRejectedValueOnce(new Error('canvas'))
  const dialog = mountDialog()
  await flushPromises()
  expect(dialog.text()).toContain('图片生成失败')
  await dialog.get('button').trigger('click')
  await flushPromises()
  expect(dialog.get('a').attributes('download')).toBe('yf-mail-draw.png')
  expect(mocks.copy).not.toHaveBeenCalled()
  await dialog.get('button').trigger('click')
  expect(mocks.copy).toHaveBeenCalledWith('https://local.test/register?aff=ABCD', expect.any(String))
  dialog.unmount()
})

function mountDialog(invite = true) {
  vi.stubGlobal('URL', class extends URL {
    static createObjectURL = vi.fn(() => 'blob:fixture')
    static revokeObjectURL = vi.fn()
  })
  return mount(ShareDialog, {
    props: { cards: [record], invite },
    global: { ...options(), stubs: { BaseDialog: { template: '<div><slot/><slot name="footer"/></div>' } } }
  })
}

it.each([true, false])('shares without a link when unavailable or disabled (enabled=%s)', async (enabled) => {
  api.getInviteLink.mockRejectedValue(new Error('forbidden'))
  const dialog = mountDialog(enabled)
  await flushPromises()
  expect(api.getInviteLink).toHaveBeenCalledTimes(enabled ? 1 : 0)
  expect(mocks.poster).toHaveBeenCalledWith([record], '', 'zh', expect.any(Function))
  expect(dialog.find('a').exists()).toBe(true)
  expect(dialog.find('button').exists()).toBe(false)
  dialog.unmount()
  expect(URL.revokeObjectURL).toHaveBeenCalledWith('blob:fixture')
})

it('drops an in-flight link on account change and rejects mismatched affiliate responses', async () => {
  let resolve!: (value: string) => void
  api.getInviteLink.mockReturnValue(new Promise<string>((done) => { resolve = done }))
  const dialog = mountDialog()
  owner.value = 2
  resolve('https://local.test/register?aff=ABCD')
  await flushPromises()
  expect(mocks.poster).not.toHaveBeenCalled()
  expect(dialog.emitted('close')).toHaveLength(1)
  expect(dialog.html()).not.toContain('ABCD')
  dialog.unmount()
  mocks.detail.mockResolvedValue({ user_id: 1, aff_code: 'ABCD' })
  await expect(getInviteLink()).rejects.toThrow()
  mocks.detail.mockResolvedValue({ user_id: 2, aff_code: 'EF-G' })
  await expect(getInviteLink()).resolves.toBe(window.location.origin + '/register?aff=EF-G')
})

it.each(['zh', 'en'])('allows vertical swipes on every card and releases the footer on skip (%s)', async locale => {
  vi.spyOn(motion, 'canAnimate').mockReturnValue(true)
  const cards: GachaDrawRecord[] = Array.from({ length: 10 }, (_, i) => ({ ...record, id: i + 1, slot: i + 1 }))
  cards[9] = { ...cards[9], card_id: 51, rarity: 'UR', ur_converted: true, reward: 20 }
  const board = mount(TenPullReveal, {
    props: { cards, totalReward: 65, canAgain: true },
    global: {
      ...options(locale),
      stubs: { teleport: true, PackFx: true, CardFx: true, HoloCard: true, CardViewer: true }
    }
  })
  try {
    expect(board.get('.tb__foot').classes()).not.toContain('is-complete')
    await board.get('.tb__skip').trigger('click')
    const faces = board.findAllComponents(HoloCard)
    expect(faces).toHaveLength(10)
    // jsdom drops unsupported touch-action declarations from the rendered DOM.
    for (const face of faces) expect(face.vm.$attrs.style).toMatchObject({ 'touch-action': 'pan-y pinch-zoom' })
    expect(board.findAll('.tb__label.is-shown')).toHaveLength(10)
    expect(board.get('.tb__slot:last-child .tb__reward').text()).toBe('+¥20')
    expect(board.get('.tb__foot').classes()).toContain('is-complete')
    await board.get('.tb__actions button').trigger('click')
    expect(board.emitted('share')).toHaveLength(1)
  } finally {
    board.unmount()
  }
})

it('preserves fractional thresholds and small ledger amounts', () => {
  expect(yuan(12.345)).toBe('12.345')
  expect(formatReward(0.001)).toBe('¥0.001')
  expect(formatReward(0.1 + 0.2)).toBe('¥0.30')
})
