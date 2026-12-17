import { defineComponent, ref } from 'vue'
import { flushPromises, mount, shallowMount } from '@vue/test-utils'
import { createI18n } from 'vue-i18n'
import { afterEach, beforeEach, expect, it, vi } from 'vitest'
import * as session from '@/api/session'
import { getInviteLink, type GachaDrawRecord, type GachaStatus } from '@/api/gacha'
import zh from '@/i18n/locales/zh/gacha'
import en from '@/i18n/locales/en/gacha'
import { GACHA_API_KEY, formatReward, resetGachaStatus, useGachaStatus, yuan } from '../../useGacha'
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
  invite_register_today: 0, invite_register_paused: false,
  rules: { invite_daily_cap: 0, invite_enabled: true, invite_register_tickets: 1, invite_paid_threshold: 10, invite_paid_tickets: 3 }
} as GachaStatus)
const api = {
  getHistory: vi.fn(), getTickets: vi.fn(), getInvites: vi.fn(), dismissIntro: vi.fn(),
  checkShare: vi.fn(), getStatus: vi.fn(), draw: vi.fn(), getCollection: async () => [], getRecentWins: vi.fn(),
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
  api.checkShare.mockResolvedValue({ ...status(), share_valid: true, invite_matches: true })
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
  expect(mocks.copy).toHaveBeenCalledWith('https://local.test/register?aff=ABCD', expect.any(String), expect.any(Function))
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
  api.getRecentWins.mockResolvedValueOnce([ur, { ...ur, reward: 17, ur_converted: true }, { ...ur, ur_converted: true }, { ...record, reward: 0 }, record, { ...record, card_id: 99 }])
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
  expect(dialog.findAll('button')).toHaveLength(2)
  expect(dialog.find('a').exists()).toBe(false)
  expect(mocks.copy).not.toHaveBeenCalled()
  await dialog.get('button').trigger('click')
  await flushPromises()
  expect(mocks.copy).toHaveBeenCalledWith('https://local.test/register?aff=ABCD', expect.any(String), expect.any(Function))
  dialog.unmount()
})

function mountDialog(invite = true, locale = 'zh') {
  vi.stubGlobal('URL', class extends URL {
    static createObjectURL = vi.fn(() => 'blob:fixture')
    static revokeObjectURL = vi.fn()
  })
  return mount(ShareDialog, {
    props: { cards: [record], invite },
    global: { ...options(locale), stubs: { BaseDialog: { template: '<div><slot/><slot name="footer"/></div>' } } }
  })
}

it.each([true, false])('shares without a link when unavailable or disabled (enabled=%s)', async (enabled) => {
  api.getInviteLink.mockRejectedValue(new Error('forbidden'))
  const dialog = mountDialog(enabled)
  await flushPromises()
  expect(api.getInviteLink).toHaveBeenCalledTimes(enabled ? 1 : 0)
  expect(mocks.poster).toHaveBeenCalledWith([record], '', 'zh', expect.any(Function))
  expect(dialog.find('img').exists()).toBe(true)
  expect(dialog.findAll('button')).toHaveLength(1)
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

it('fails closed on alternating legacy, current and unavailable status nodes', async () => {
  vi.useFakeTimers()
  const old = status()
  delete old.rules!.invite_daily_cap
  delete old.invite_register_today
  delete old.invite_register_paused
  api.getStatus.mockResolvedValueOnce(old)
  api.checkShare.mockResolvedValueOnce(status()).mockRejectedValueOnce(new Error('offline'))
  const page = shallowMount(GachaPage, { global: options() })
  await flushPromises()
  expect(page.getComponent(TenProgress).props('terms')).toBeNull()
  await vi.advanceTimersByTimeAsync(30000)
  expect(page.getComponent(TenProgress).props('terms')).toMatchObject({ canInvite: true })
  await vi.advanceTimersByTimeAsync(30000)
  expect(page.getComponent(TenProgress).props('terms')).toBeNull()
  expect(page.getComponent(TenProgress).props('tickets')).toBe(6)
  expect(api.getStatus).toHaveBeenCalledTimes(1)
  expect(api.checkShare).toHaveBeenCalledTimes(2)
  page.unmount()
})

it.each(['disabled', 'closed', 'capped', 'paused', 'old'])('removes stale promotion before copying or downloading (%s)', async condition => {
  const fresh = status()
  if (condition === 'disabled') fresh.enabled = false
  if (condition === 'closed') fresh.rules!.invite_enabled = false
  if (condition === 'old') delete fresh.invite_register_paused
  if (condition === 'capped' || condition === 'paused') {
    fresh.rules!.invite_paid_tickets = 0
    fresh.rules!.invite_daily_cap = 1
    if (condition === 'paused') fresh.invite_register_paused = true
    else fresh.invite_register_today = 1
  }
  const dialog = mountDialog()
  await flushPromises()
  expect(dialog.html()).toContain('ABCD')
  api.checkShare.mockResolvedValue({ ...fresh, share_valid: true, invite_matches: true })
  const click = vi.spyOn(HTMLAnchorElement.prototype, 'click').mockImplementation(() => {})
  await dialog.get('button.btn-secondary').trigger('click')
  await flushPromises()
  expect(mocks.copy).not.toHaveBeenCalled()
  expect(dialog.html()).not.toContain('ABCD')
  expect(mocks.poster).toHaveBeenLastCalledWith([record], '', 'zh', expect.any(Function))
  expect(click).not.toHaveBeenCalled()
  dialog.unmount()
})

it.each(['refund', 'legacy', 'failure'])('refuses revoked or unverified awards on save and removes the old image (%s)', async mode => {
  const dialog = mountDialog()
  await flushPromises()
  const click = vi.spyOn(HTMLAnchorElement.prototype, 'click').mockImplementation(() => {})
  if (mode === 'refund') api.checkShare.mockResolvedValue({ ...status(), share_valid: false })
  else if (mode === 'legacy') api.checkShare.mockResolvedValue(status())
  else api.checkShare.mockRejectedValue(new Error('404'))
  await dialog.get('.btn-primary').trigger('click')
  await flushPromises()
  expect(click).not.toHaveBeenCalled()
  expect(dialog.find('img').exists()).toBe(false)
  expect(dialog.html()).not.toContain('ABCD')
  expect(URL.revokeObjectURL).toHaveBeenCalled()
  dialog.unmount()
})

it('restores a verified link on the first retry after a legacy 404 and rechecks after the lookup', async () => {
  vi.stubGlobal('URL', class extends URL {
    static createObjectURL = vi.fn(() => 'blob:fixture')
    static revokeObjectURL = vi.fn()
  })
  api.checkShare.mockRejectedValueOnce(new Error('404'))
  await useGachaStatus(api).load(true)
  const page = mount(defineComponent({
    components: { ShareDialog },
    setup() {
      const { status: shared } = useGachaStatus()
      const terms = useInviteTerms(() => shared.value, () => true)
      return { terms, cards: [record] }
    },
    template: '<ShareDialog :cards="cards" :invite="!!terms?.canInvite" />'
  }), { global: { ...options(), stubs: { BaseDialog: { template: '<div><slot/><slot name="footer"/></div>' } } } })
  await flushPromises()
  expect(page.getComponent(ShareDialog).props('invite')).toBe(false)
  expect(page.find('img').exists()).toBe(false)
  await page.get('button').trigger('click')
  await flushPromises()
  expect(page.text()).toContain('ABCD')
  expect(api.checkShare.mock.invocationCallOrder.at(-1)).toBeGreaterThan(api.getInviteLink.mock.invocationCallOrder.at(-1)!)
  expect(mocks.poster).toHaveBeenCalledTimes(1)
  page.unmount()
})

it('refreshes an already open preview and revokes the blob after voucher cancellation', async () => {
  vi.useFakeTimers()
  const dialog = mountDialog()
  await flushPromises()
  expect(dialog.find('img').exists()).toBe(true)
  api.checkShare.mockResolvedValue({ ...status(), share_valid: false })
  await vi.advanceTimersByTimeAsync(30000)
  expect(dialog.find('img').exists()).toBe(false)
  expect(dialog.text()).toContain('战绩已失效')
  dialog.unmount()
})

it('blocks background ten-pull actions, closes sharing cleanly and respects activity shutdown', async () => {
  vi.useFakeTimers()
  const ten = { ...status(), tickets_available: 20 }
  const cards = Array.from({ length: 10 }, (_, i) => ({ ...record, id: i + 1, slot: i + 1 }))
  api.getStatus.mockResolvedValue(ten)
  api.draw.mockResolvedValue({ ...ten, cards, total_reward: 50 })
  const page = shallowMount(GachaPage, { global: options() })
  await flushPromises()
  await page.get('[mode="ten"]').trigger('click')
  await flushPromises()
  const board = page.getComponent(TenPullReveal)
  board.vm.$emit('share')
  await flushPromises()
  expect(board.props('blocked')).toBe(true)
  board.vm.$emit('again')
  board.vm.$emit('close')
  await flushPromises()
  expect(api.draw).toHaveBeenCalledTimes(1)
  page.getComponent(ShareDialog).vm.$emit('close')
  api.checkShare.mockResolvedValue({ ...ten, enabled: false })
  await vi.advanceTimersByTimeAsync(30000)
  expect(board.props('canAgain')).toBe(false)
  board.vm.$emit('again')
  expect(api.draw).toHaveBeenCalledTimes(1)
  board.vm.$emit('close')
  await flushPromises()
  api.checkShare.mockResolvedValue(ten)
  await vi.advanceTimersByTimeAsync(30000)
  await page.get('[mode="ten"]').trigger('click')
  expect(api.draw).toHaveBeenCalledTimes(2)
  page.unmount()
})

it('polls only the batch and current code, then removes a stale preview without a backend request', async () => {
  vi.useFakeTimers()
  const dialog = mountDialog()
  await flushPromises()
  await vi.advanceTimersByTimeAsync(30000)
  expect(api.getInviteLink).toHaveBeenCalledTimes(1)
  expect(api.checkShare).toHaveBeenLastCalledWith([record], 'ABCD')
  expect(dialog.text()).toContain('ABCD')
  api.checkShare.mockResolvedValue({ ...status(), share_valid: true, invite_matches: false })
  await vi.advanceTimersByTimeAsync(30000)
  expect(dialog.text()).not.toContain('ABCD')
  expect(api.getInviteLink).toHaveBeenCalledTimes(1)
  vi.spyOn(session, 'sessionCurrent').mockReturnValue(false)
  await vi.advanceTimersByTimeAsync(1500)
  expect(dialog.find('img').exists()).toBe(false)
  expect(api.checkShare).toHaveBeenCalledTimes(3)
  dialog.unmount()
})

it.each(['zh', 'en'])('requests confirmation after the link changes before save (%s)', async locale => {
  const dialog = mountDialog(true, locale)
  await flushPromises()
  const click = vi.spyOn(HTMLAnchorElement.prototype, 'click').mockImplementation(() => {})
  api.getInviteLink.mockResolvedValue('https://local.test/register?aff=NEXT')
  await dialog.get('.btn-primary').trigger('click')
  await flushPromises()
  expect(dialog.text()).toContain('NEXT')
  expect(dialog.get('[role=status]').text()).toContain(locale === 'zh' ? '请确认新图' : 'Review the new image')
  expect(click).not.toHaveBeenCalled()
  await dialog.get('.btn-primary').trigger('click')
  await flushPromises()
  expect(click).toHaveBeenCalledTimes(1)
  dialog.unmount()
})

it('restores the share trigger after the dialog unmounts', async () => {
  api.draw.mockResolvedValue({ ...status(), cards: [record] })
  const page = shallowMount(GachaPage, { global: options(), attachTo: document.body })
  try {
    await flushPromises()
    await page.get('[mode="one"]').trigger('click')
    await flushPromises()
    page.getComponent({ name: 'SummonFx' }).vm.$emit('done')
    await flushPromises()
    const trigger = page.get('.stage__actions button')
    await trigger.trigger('click')
    page.getComponent(ShareDialog).vm.$emit('close')
    await flushPromises()
    expect(document.activeElement).toBe(trigger.element)
  } finally { page.unmount() }
})
