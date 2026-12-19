import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { flushPromises, mount } from '@vue/test-utils'
import { ref, nextTick } from 'vue'
import { createPinia, setActivePinia } from 'pinia'
import { localCode, sensitive, stream, json, turn, validKeyName } from '../protocol'
import { useAssistantStore } from '../store'
import AssistantReply from '../AssistantReply.vue'
import { redact, historyOf } from '../privacy'
import KeyCard from '../KeyCard.vue'
import RedeemCard from '../RedeemCard.vue'
import Entry from '@/components/layout/AssistantEntry.vue'
import { buildSteps } from '@/features/tutorials/tutorialSteps'
import index from '../../../../../backend/internal/assistant/guides.json'

const ctx = vi.hoisted(() => ({
  user: { id: 1, role: 'user', balance: 0 },
  guide: { active: false, notifyKeyCreated: vi.fn(), notifyRedeemed: vi.fn() },
  refreshUser: vi.fn(),
  route: { path: '/dashboard', fullPath: '/dashboard' }
}))
vi.mock('vue-i18n', () => ({ useI18n: () => ({ locale: ref('zh') }) }))
vi.mock('vue-router', () => ({ useRoute: () => ctx.route }))
vi.mock('@/stores/app', () => ({
  useAppStore: () => ({ cachedPublicSettings: { assistant_enabled: true } })
}))
vi.mock('@/stores/auth', () => ({ useAuthStore: () => ctx }))
vi.mock('@/features/onboarding/guideStore', () => ({ useGuideStore: () => ctx.guide }))
vi.mock('@/stores/announcements', () => ({ useAnnouncementStore: () => ({ currentPopup: null }) }))
vi.mock('@/api/tokenRefresh', () => ({ refreshAuthTokens: vi.fn() }))
function bytes(s: string) {
  return new ReadableStream<Uint8Array>({
    start(c) {
      for (const b of new TextEncoder().encode(s)) c.enqueue(new Uint8Array([b]))
      c.close()
    }
  })
}
function frame(seq: number, type: string, payload: unknown = {}, turn_id = 't') {
  return 'data: ' + JSON.stringify({ seq, type, v: 1, turn_id, payload }) + '\r\n\r\n'
}
const auth = 'local.' + btoa(JSON.stringify({ user_id: 1, sid: 'session' })) + '.test'
const options = { global: { stubs: { RouterLink: true } } }
const ticket = {
  action_id: 'test',
  action_token: 'opaque',
  expires_at: new Date(Date.now() + 120000).toISOString()
}
beforeEach(() => {
  localStorage.clear()
  localStorage.setItem('auth_token', auth)
  setActivePinia(createPinia())
  ctx.user.role = 'user'
  ctx.guide.active = false
  ctx.route.path = '/dashboard'
})
afterEach(() => {
  vi.unstubAllGlobals()
  vi.useRealTimers()
  document.body.className = ''
})
describe('Assistant protocol', () => {
  it('buffers UTF-8 fragments and rejects incomplete, foreign or post-terminal frames', async () => {
    const emit = vi.fn()
    await stream(
      bytes(
        ': hello\r\n\r\n' +
          frame(1, 'delta', { text: '密钥' }).replace(',"type"', ',\r\ndata: "type"') +
          frame(2, 'done')
      ),
      't',
      emit
    )
    expect(emit.mock.calls[0][0].payload.text).toBe('密钥')
    for (const raw of [
      frame(1, 'action'),
      frame(1, 'done') + frame(2, 'done'),
      frame(2, 'done'),
      frame(1, 'done', {}, 'x'),
      frame(1, 'reasoning'),
      frame(1, 'error')
    ]) {
      await expect(stream(bytes(raw), 't', vi.fn())).rejects.toThrow()
    }
  })
  it('keeps pasted codes local, preserving case, and blocks credentials', () => {
    for (const code of [
      '12345678-ABCDEFGH-12abc456-1a2b3c4d',
      'STONE-8QK2-MX7D-41PA',
      '0123456789abcdef0123456789abcdef'
    ])
      expect(localCode('兑换 ' + code)).toBe(code)
    for (const text of ['sk-local-dummy-key', 'Bearer test', 'a@example.test', 'http://host']) {
      expect(localCode(text)).toBe('')
      expect(sensitive(text)).toBe(true)
    }
    expect(localCode('Claude Code 429')).toBe('')
  })
  it('never releases a provisional action on a failed stream', async () => {
    vi.stubGlobal(
      'fetch',
      vi.fn(async (_url, opts) => {
        const id = JSON.parse(opts.body).turn_id
        return new Response(
          bytes(frame(1, 'action', ticket, id) + frame(2, 'error', { code: 'invalid' }, id)),
          { headers: { 'Content-Type': 'text/event-stream' } }
        )
      })
    )
    const emit = vi.fn()
    await expect(
      turn({ locale: 'zh', quick: 'prepare_key' }, new AbortController().signal, emit)
    ).rejects.toThrow()
    expect(emit).not.toHaveBeenCalled()
  })
  it('requires a ticket and never retries a native confirmation on 401', async () => {
    const fetch = vi.fn(async () => new Response('{}', { status: 401 }))
    vi.stubGlobal('fetch', fetch)
    const signal = new AbortController().signal
    await expect(json('/keys', signal, {})).rejects.toThrow()
    expect(fetch).not.toHaveBeenCalled()
    await expect(json('/keys', signal, {}, ticket)).rejects.toThrow()
    expect(fetch).toHaveBeenCalledTimes(1)
  })
  it('checks all four reviewed bilingual tutorial snapshots', () => {
    for (const lang of ['zh', 'en'] as const)
      for (const client of ['codex', 'claude-code'] as const) {
        const steps = buildSteps({
          client,
          lang,
          ui: {} as any,
          siteName: '',
          endpoint: '',
          qqGroup: '',
          supportQQ: '',
          plaza: false
        })
        expect(index[(lang + '/' + client) as keyof typeof index]).toEqual(
          steps.map((s) => ({
            title: s.title,
            step: s.id,
            anchor: '/tutorials/' + client + '#' + s.id,
            actions: [s.lead],
            shot_ids: s.actions.flatMap((a) => (a.shot ? [a.shot.id] : [])).slice(0, 4)
          }))
        )
      }
  })
})
describe('Assistant lifecycle', () => {
  it('clears memory and does not persist messages', () => {
    const store = useAssistantStore()
    store.begin('local conversation')
    expect(localStorage.length).toBe(1)
    expect(store.messages).toHaveLength(1)
    store.clear()
    expect(store.messages).toHaveLength(0)
    expect(store.busy).toBe(false)
  })
  it('keeps entry out of admin, standalone chat and competing layers', async () => {
    for (const state of ['admin', 'chat', 'guide', 'driver', 'invite', 'allowed']) {
      ctx.user.role = state === 'admin' ? 'admin' : 'user'
      ctx.route.path = state === 'chat' ? '/chat' : '/dashboard'
      ctx.guide.active = state === 'guide'
      document.body.className = state === 'driver' ? 'driver-active' : ''
      const invite = document.createElement('aside')
      if (state === 'invite') {
        invite.className = 'og-invite'
        document.body.append(invite)
      }
      const entry = mount(Entry, options)
      await nextTick()
      expect(entry.find('button').exists()).toBe(state === 'allowed')
      entry.unmount()
      invite.remove()
    }
  })
  it('replaces conflicting groups, masks the secret, clears it and never writes it to a store', async () => {
    const secret = 'sk-local-ABCDEFGH'
    const items = ['claude', 'claude', 'openai-chat'].map((f, i) => ({
      ref: String(i),
      label: 'Group ' + i,
      families: [f],
      rate: 1,
      option: String(i),
      conflict_refs: i === 0 ? ['1'] : i === 1 ? ['0'] : [],
      access: 'balance' as const
    }))
    const fetch = vi.fn(async (url, init) => {
      if (url.pathname.endsWith('/keys')) {
        expect(init.headers['X-Assistant-Action']).toBe(ticket.action_token)
        expect(init.headers['Idempotency-Key']).toBe(ticket.action_id)
        return new Response(JSON.stringify({ code: 0, data: { key: secret, key_id: 3, suffix: 'EFGH' } }))
      }
      const req = JSON.parse(init.body)
      expect(req.group_refs).toEqual(['1', '2'])
      return new Response(
        bytes(
          frame(
            1,
            'action',
            {
              ...ticket,
              kind: 'create_key',
              payload: { name: req.name, group_ids: [12, 13] },
              display: items.slice(1)
            },
            req.turn_id
          ) + frame(2, 'done', {}, req.turn_id)
        ),
        { headers: { 'Content-Type': 'text/event-stream' } }
      )
    })
    vi.stubGlobal('fetch', fetch)
    const store = useAssistantStore()
    const wrapper = mount(KeyCard, { ...options, props: { items } })
    const optionsList = wrapper.findAll('.grp')
    await optionsList[0].trigger('click')
    await optionsList[1].trigger('click')
    expect(wrapper.text()).toContain('自动替换')
    await optionsList[2].trigger('click')
    expect(wrapper.findAll('[aria-pressed=true]')).toHaveLength(2)
    await wrapper.get('.pri').trigger('click')
    await flushPromises()
    expect(wrapper.text()).toContain('确认创建')
    await wrapper.get('.pri').trigger('click')
    await flushPromises()
    expect(fetch).toHaveBeenCalledTimes(2)
    expect(wrapper.text()).not.toContain(secret)
    await wrapper.get('[aria-label="显示密钥"]').trigger('click')
    expect(wrapper.get('textarea').element.value).toBe(secret)
    expect(JSON.stringify(store.$state)).not.toContain(secret)
    expect(localStorage.length).toBe(1)
    wrapper.unmount()
    expect(wrapper.emitted('unsaved')?.at(-1)).toEqual([false])
  })
  it('keeps the redemption code out of displayed text and requires a second click after preview', async () => {
    const code = 'EXAMPLE1-EXAMPLE2-EXAMPLE3-EXAMPLE4'
    const fetch = vi.fn(async () => new Response(JSON.stringify({ code: 0, data: { ...ticket, value: 5 } })))
    vi.stubGlobal('fetch', fetch)
    const wrapper = mount(RedeemCard, { ...options, props: { ticket } })
    await wrapper.get('input').setValue(code)
    await wrapper.get('.pri').trigger('click')
    await flushPromises()
    expect(fetch).toHaveBeenCalledTimes(1)
    expect(wrapper.text()).toContain('$5.00')
    expect(wrapper.text()).not.toContain(code)
    await wrapper.get('.gho').trigger('click')
    expect(wrapper.text()).toContain('已取消')
    expect(fetch).toHaveBeenCalledTimes(1)
    wrapper.unmount()
  })
})

import Drawer from '../AssistantDrawer.vue'
import FactCard from '../FactCard.vue'
import { onListInvalidated, invalidateList } from '@/utils/customerListEvents'
import type { Choice } from '../protocol'

const fixture: Choice[] = [
  {
    label: 'Claude 标准',
    rate: 1,
    option: 'a',
    ref: 'r1',
    access: 'balance',
    families: ['claude'],
    conflict_refs: ['r2'],
    targets: { claude: 'anthropic' }
  },
  {
    label: 'Claude 特价',
    rate: 0.6,
    option: 'b',
    ref: 'r2',
    access: 'balance',
    families: ['claude'],
    conflict_refs: ['r1']
  },
  {
    label: 'Grok',
    rate: 1,
    option: 'c',
    ref: 'r3',
    access: 'balance',
    families: ['other'],
    conflict_refs: ['r5']
  },
  {
    label: 'DeepSeek',
    rate: 1,
    option: 'd',
    ref: 'r4',
    access: 'balance',
    families: ['other'],
    conflict_refs: []
  },
  {
    label: 'Grok Plus',
    rate: 1,
    option: 'e',
    ref: 'r5',
    access: 'balance',
    families: ['other'],
    conflict_refs: ['r3']
  }
]
const reply = (data: unknown) => new Response(JSON.stringify({ code: 0, data }))
const failure = (message: string, status = 409) => new Response(JSON.stringify({ message }), { status })
const sse = (id: string, kind: string, payload: unknown, done = {}) =>
  new Response(bytes(frame(1, kind, payload, id) + frame(2, 'done', done, id)), {
    headers: { 'content-type': 'text/event-stream' }
  })
const freshTicket = () => ({ ...ticket, expires_at: new Date(Date.now() + 120000).toISOString() })
async function commitKey(native: () => Response, display = fixture[0]) {
  const fetch = vi.fn(async (url, opts) => {
    if (url.pathname.endsWith('/keys')) return native()
    const req = JSON.parse(opts.body)
    if (!req.group_refs)
      return sse(req.turn_id, 'fact', {
        tool: 'prepare_key',
        data: { items: [{ ...fixture[0], ref: 'renewed' }, fixture[1]] }
      })
    return sse(req.turn_id, 'action', {
      ...freshTicket(),
      kind: 'create_key',
      payload: { name: req.name, group_ids: [3] },
      display: [display]
    })
  })
  vi.stubGlobal('fetch', fetch)
  const w = mount(KeyCard, { ...options, props: { items: fixture } })
  await w.get('input').setValue('my-selected-name')
  await w.get('.grp').trigger('click')
  await w.get('.pri').trigger('click')
  await flushPromises()
  await w.get('.pri').trigger('click')
  await flushPromises()
  return { w, fetch }
}
describe('Assistant R1 confirmations', () => {
  it('uses the conflict refs even when the visual families both say other', async () => {
    const w = mount(KeyCard, { ...options, props: { items: fixture } })
    const groups = w.findAll('.grp')
    await groups[2].trigger('click')
    await groups[3].trigger('click')
    expect(w.findAll('[aria-pressed=true]')).toHaveLength(2)
    await groups[4].trigger('click')
    expect(groups[2].attributes('aria-pressed')).toBe('false')
    expect(groups[3].attributes('aria-pressed')).toBe('true')
    expect(w.text()).toContain('0.6×')
    w.unmount()
  })
  it('preserves still-valid selections by stable session option after refs expire', async () => {
    const { w } = await commitKey(() => failure('stale'))
    await w.get('.pri').trigger('click')
    await flushPromises()
    expect(w.get('input').element.value).toBe('my-selected-name')
    expect(w.get('.grp').attributes('aria-pressed')).toBe('true')
    expect(w.text()).not.toContain('结果待核对')
    w.unmount()
  })
  it.each([
    ['key_limit', 409, '上限'],
    ['limited', 429, '限额'],
    ['not_committed', 503, '操作未提交']
  ])('keeps known rejection %s editable', async (reason, status, copy) => {
    const { w } = await commitKey(() => failure(String(reason), Number(status)))
    expect(w.text()).toContain(copy)
    expect(w.get('input').element.value).toBe('my-selected-name')
    expect(w.get('.grp').attributes('aria-pressed')).toBe('true')
    expect(w.text()).not.toContain('结果待核对')
    w.unmount()
  })
  it('shows a committed replay without revealing or requesting a key again', async () => {
    const reload = vi.fn()
    const stop = onListInvalidated('keys', reload)
    const { w, fetch } = await commitKey(() => reply({ key_id: 7, status: 'succeeded', suffix: 'a1b2' }))
    expect(w.text()).toContain('已创建')
    expect(w.text()).toContain('a1b2')
    expect(w.text()).not.toContain('结果待核对')
    expect(fetch).toHaveBeenCalledTimes(2)
    expect(w.find('[aria-label="显示密钥"]').exists()).toBe(false)
    expect(reload).toHaveBeenCalledWith()
    stop()
    w.unmount()
  })
  it('treats a lost response as unknown and never resubmits on refresh', async () => {
    const reload = vi.fn()
    const stop = onListInvalidated('keys', reload)
    const { w, fetch } = await commitKey(() => {
      throw new TypeError('offline')
    })
    expect(w.text()).toContain('结果待核对')
    await w.get('button').trigger('click')
    expect(fetch).toHaveBeenCalledTimes(2)
    expect(reload).toHaveBeenCalledOnce()
    stop()
    w.unmount()
  })
  it('allows manual selection of all 67 characters and destroys the secret after 120s', async () => {
    vi.useFakeTimers({ toFake: ['setTimeout', 'clearTimeout', 'setInterval', 'clearInterval', 'Date'] })
    const key = 'sk-' + 'a'.repeat(64)
    const { w } = await commitKey(() => reply({ key, key_id: 2, suffix: 'aaaa' }))
    expect(w.text()).toContain('120')
    vi.stubGlobal('navigator', {
      clipboard: { writeText: vi.fn().mockRejectedValueOnce(new Error('denied')) }
    })
    await w.get('[aria-label="复制密钥"]').trigger('click')
    await flushPromises()
    const field = w.get('textarea').element
    expect(field.value).toEqual(key)
    expect(field.readOnly).toBe(true)
    expect(field.selectionEnd - field.selectionStart).toBe(67)
    expect(w.text()).toContain('全选')
    await vi.advanceTimersByTimeAsync(120001)
    expect(w.find('textarea').exists()).toBe(false)
    expect(w.text()).not.toContain(key)
    w.unmount()
  })
  it('imports a newly created OpenAI key into Codex with the default model', async () => {
    const opened = vi.spyOn(window, 'open').mockReturnValue(null)
    const { w } = await commitKey(() => reply({ key: 'sk-local-example', key_id: 5, suffix: 'mple' }), {
      ...fixture[0], families: ['openai-chat'], targets: { 'openai-chat': 'openai' }
    })
    await w.get('.acts .sec').trigger('click')
    await vi.dynamicImportSettled()
    const params = new URL(String(opened.mock.calls[0][0])).searchParams
    expect(params.get('app')).toBe('codex')
    expect(params.get('model')).toBe('gpt-6.3-astra')
    expect(params.get('apiFormat')).toBe('openai_responses')
    opened.mockRestore()
    w.unmount()
  })
  it('does not count a blurred window as a confirmed import', async () => {
    vi.useFakeTimers({ toFake: ['setTimeout', 'clearTimeout', 'setInterval', 'clearInterval', 'Date'] })
    const opened = vi.spyOn(window, 'open').mockReturnValue(null)
    const focus = vi.spyOn(document, 'hasFocus').mockReturnValue(false)
    const { w } = await commitKey(() => reply({ key: 'sk-local-example', key_id: 5, suffix: 'mple' }))
    await w.get('.acts .sec').trigger('click')
    await vi.dynamicImportSettled()
    await flushPromises()
    await vi.advanceTimersByTimeAsync(1700)
    expect(opened).toHaveBeenCalledOnce()
    expect(w.emitted('unsaved')?.at(-1)).toEqual([true])
    await w
      .findAll('button')
      .find((b) => b.text() === '我已确认导入')!
      .trigger('click')
    expect(w.emitted('unsaved')?.at(-1)).toEqual([false])
    opened.mockRestore()
    focus.mockRestore()
    w.unmount()
  })
  it.each([
    ['stale', '预览已失效'],
    ['code_used', '已被使用'],
    ['code_expired', '兑换码已过期'],
    ['check_records', '结果待核对']
  ])('keeps redemption result %s distinct', async (reason, copy) => {
    const fetch = vi
      .fn()
      .mockResolvedValueOnce(reply({ ...freshTicket(), value: 3 }))
      .mockResolvedValueOnce(failure(reason))
    vi.stubGlobal('fetch', fetch)
    const w = mount(RedeemCard, { ...options, props: { ticket: freshTicket() } })
    await w.get('input').setValue('MY-CODE-12345')
    await w.get('.pri').trigger('click')
    await flushPromises()
    await w.get('.pri').trigger('click')
    await flushPromises()
    expect(w.text()).toContain(copy)
    expect(fetch).toHaveBeenCalledTimes(2)
    w.unmount()
  })
  it('invalidates only the current list with no business payload and unsubscribes', async () => {
    const keys = vi.fn(),
      redeem = vi.fn()
    const a = onListInvalidated('keys', keys),
      b = onListInvalidated('redeem', redeem)
    invalidateList('keys')
    expect(keys).toHaveBeenCalledWith()
    expect(redeem).not.toHaveBeenCalled()
    invalidateList('redeem')
    expect(redeem).toHaveBeenCalledWith()
    a()
    b()
    invalidateList('redeem')
    expect(redeem).toHaveBeenCalledOnce()
  })
})
describe('Assistant R1 scope and display', () => {
  it('recognises natural language, explicit labelled codes, and generated codes separately', () => {
    for (const q of [
      'How do I redeem credits?',
      'Redeem balance',
      'How can I redeem a code?',
      '怎么兑换余额？',
      'How do I redeem my credits?',
      'redeem credits'
    ])
      expect(localCode(q)).toBe('')
    expect(localCode('兑换码：Axy-12345')).toBe('Axy-12345')
    expect(localCode('Redeem code: xY12-ZZ98')).toBe('xY12-ZZ98')
    expect(localCode('AB12CD34-01234567-ABCD2345-12345678')).toBe('AB12CD34-01234567-ABCD2345-12345678')
  })
  it('maps service and network failures to unavailable', async () => {
    const fetch = vi
      .fn()
      .mockResolvedValueOnce(failure('unavailable', 503))
      .mockRejectedValueOnce(new Error('network'))
    vi.stubGlobal('fetch', fetch)
    for (let i = 0; i < 2; i++)
      await expect(json('/assistant/config', new AbortController().signal)).rejects.toMatchObject({
        reason: 'unavailable'
      })
  })
  it('labels prices by unit, expires the quote and refreshes the exact query', async () => {
    vi.useFakeTimers()
    const query = { quote_models: ['o3-mini'], coding: false }
    const data = {
      offers: [
        { ...fixture[0], unit: 'Mtoks', model: 'o3-mini', input_usd: 2, output_usd: 8 },
        { ...fixture[1], unit: 'image', unit_usd: 0.2, model: 'example-1' }
      ],
      ttl_s: 45,
      as_of: new Date().toISOString(),
      query
    }
    const w = mount(FactCard, {
      ...options,
      props: { fact: { tool: 'plaza_quote', data, as_of: data.as_of } }
    })
    expect(w.findAll('table')).toHaveLength(2)
    expect(w.text()).toContain('按张计费')
    expect(w.text()).toContain('0.6×')
    expect(w.text()).not.toContain('已过期')
    await vi.advanceTimersByTimeAsync(46000)
    expect(w.text()).toContain('已过期')
    await w.get('button').trigger('click')
    expect(w.emitted('refresh')).toEqual([[query]])
    w.unmount()
  })
  const base = {
    enabled: true,
    failures_enabled: false,
    plaza_enabled: false,
    inference_enabled: false,
    prepare_key_enabled: false,
    prepare_redeem_enabled: false,
    remaining: 0,
    limit: 8,
    reset_at: new Date().toISOString()
  }
  const drawer = () =>
    mount(Drawer, {
      global: {
        stubs: { teleport: true, RouterLink: { props: ['to'], template: '<a :href="to"><slot/></a>' } }
      }
    })
  it.each([
    [false, false],
    [true, false],
    [false, true]
  ])('honors independent switches key %s redeem %s', async (key, redeem) => {
    vi.stubGlobal(
      'fetch',
      vi.fn(async () => reply({ ...base, prepare_key_enabled: key, prepare_redeem_enabled: redeem }))
    )
    const w = drawer()
    await flushPromises()
    expect(w.findAll('button.task')).toHaveLength(1 + Number(key) + Number(redeem))
    expect(w.find('.tasks a[href="/keys"]').exists()).toBe(!key)
    expect(w.find('.tasks a[href="/redeem"]').exists()).toBe(!redeem)
    expect(w.find('.tasks a[href="/usage"]').exists()).toBe(true)
    w.unmount()
  })
  it('recovers from 503 and keeps shortcuts available at zero quota', async () => {
    const fetch = vi
      .fn()
      .mockResolvedValueOnce(failure('unavailable', 503))
      .mockResolvedValueOnce(reply({ ...base, inference_enabled: true }))
    vi.stubGlobal('fetch', fetch)
    const w = drawer()
    await flushPromises()
    expect(w.text()).toContain('暂时无法')
    expect(w.find('a[href="/tutorials"]').exists()).toBe(true)
    await w.get('.chips button').trigger('click')
    await flushPromises()
    expect(w.get('textarea').attributes('disabled')).toBeDefined()
    expect(w.get('button.task').attributes('disabled')).toBeUndefined()
    w.unmount()
  })
  it.each([
    '我使用官方订阅开局5次重连怎么解决',
    '开局5次重连怎么解决',
    '报错503咋办',
    'Codex 一直转圈',
    '为什么流式输出一半断了',
    'Claude Code 提示代理错误',
    '怎么切换模型'
  ])('streams a natural question with failures disabled: %s', async (text) => {
    const sent: any[] = []
    vi.stubGlobal(
      'fetch',
      vi.fn(async (url, opts) => {
        if (url.pathname.endsWith('/config')) return reply({ ...base, remaining: 4, inference_enabled: true })
        const req = JSON.parse(opts.body)
        sent.push(req)
        const id = req.turn_id
        return new Response(
          bytes(
            frame(1, 'status', { state: 'thinking' }, id) +
              frame(2, 'delta', { text: '**Co' }, id) +
              frame(3, 'delta', { text: 'dex** 请检查 `base_url`。' }, id) +
              frame(4, 'done', { inferred: true }, id)
          ),
          { headers: { 'Content-Type': 'text/event-stream' } }
        )
      })
    )
    const w = drawer()
    await flushPromises()
    await w.get('textarea').setValue(text)
    await w.get('form').trigger('submit')
    await flushPromises()
    expect(sent).toHaveLength(1)
    expect(sent[0].text).toBe(text)
    expect(sent[0].quick).toBeUndefined()
    expect(w.get('.bot strong').text()).toBe('Codex')
    expect(w.get('.bot code').text()).toBe('base_url')
    expect(w.find('.tool').exists()).toBe(false)
    expect(w.text()).not.toContain('此功能尚未开启')
    w.unmount()
  })
  it('keeps four redacted exchanges and hides secondary actions under More', async () => {
    const sent: any[] = []
    vi.stubGlobal(
      'fetch',
      vi.fn(async (url, opts) => {
        if (url.pathname.endsWith('/config')) return reply({ ...base, remaining: 4, inference_enabled: true })
        const req = JSON.parse(opts.body)
        sent.push(req)
        return sse(req.turn_id, 'delta', { text: '按冻结份额结算。' })
      })
    )
    const w = drawer()
    await flushPromises()
    for (let i = 0; i < 6; i++) {
      await w.get('textarea').setValue(i + '主余额和体验金先扣哪个？ sk-xxx')
      await w.get('form').trigger('submit')
      await flushPromises()
    }
    expect(sent[5].history).toHaveLength(8)
    expect(sent[5].history[0]).toEqual({ role: 'user', text: '1主余额和体验金先扣哪个？ [已脱敏密钥]' })
    expect(sent[5].history[7]).toEqual({ role: 'assistant', text: '按冻结份额结算。' })
    expect(JSON.stringify(sent)).not.toContain('sk-xxx')
    expect(JSON.stringify(useAssistantStore().messages)).not.toContain('sk-xxx')
    expect(w.findAll('.chips button').length).toBeLessThanOrEqual(3)
    expect(w.text()).toContain('按冻结份额结算')
    await w.get('.chips [aria-expanded]').trigger('click')
    expect(w.find('.suggest-options').exists()).toBe(true)
    w.unmount()
  })
})

describe('Assistant R2 write outcomes and name validation', () => {
  async function commitCredit(res: Response) {
    const fetch = vi
      .fn()
      .mockResolvedValueOnce(reply({ ...freshTicket(), value: 4 }))
      .mockResolvedValueOnce(res)
    vi.stubGlobal('fetch', fetch)
    const w = mount(RedeemCard, { ...options, props: { ticket: freshTicket() } })
    await w.get('input').setValue('UNIT-TEST-9876')
    await w.get('.pri').trigger('click')
    await flushPromises()
    await w.get('.pri').trigger('click')
    await flushPromises()
    return { w, fetch }
  }
  // Exact wire formats from TestAssistantPanelRejections in the Go suite.
  it.each([
    [429, 'RATE_LIMITED', 'Too many requests, please slow down and try again later', '请求已限流'],
    [401, 'TOKEN_EXPIRED', 'Token has expired', '恢复登录'],
    [401, 'TOKEN_REVOKED', 'Token has been revoked (password changed)', '恢复登录'],
    [401, 'SESSION_BINDING_MISMATCH', 'Session network fingerprint changed, please login again', '恢复登录'],
    [429, 429, 'limited', '已达限额'],
    [503, 503, 'not_committed', '操作未提交']
  ] as const)(
    'preserves both forms without resending after %s / %s',
    async (status, code, message, notice) => {
      for (const kind of ['key', 'redeem']) {
        const response = new Response(JSON.stringify({ code, message }), {
          status,
          headers: {
            'Content-Type': 'application/json',
            ...(code === 'RATE_LIMITED' ? { 'Retry-After': '60' } : {})
          }
        })
        const { w, fetch } = kind === 'key' ? await commitKey(() => response) : await commitCredit(response)
        expect(w.text()).toContain(notice)
        expect(w.text()).not.toContain('结果待核对')
        expect(w.emitted('unresolved')).toBeUndefined()
        expect(w.get('input').element.value).toBe(kind === 'key' ? 'my-selected-name' : 'UNIT-TEST-9876')
        if (kind === 'key') expect(w.get('.grp').attributes('aria-pressed')).toBe('true')
        expect(w.get('.pri').text()).toContain(kind === 'key' ? '核对分组' : '预览')
        expect(w.get('.pri').attributes('disabled')).toBeUndefined()
        await flushPromises()
        expect(fetch).toHaveBeenCalledTimes(2)
        const path = kind === 'key' ? '/api/v1/keys' : '/api/v1/redeem'
        expect(fetch.mock.calls.filter(([url]) => url.pathname === path)).toHaveLength(1)
        w.unmount()
      }
    }
  )
  it.each([
    [401, 'RATE_LIMITED'],
    [429, 'TOKEN_EXPIRED'],
    [403, 'UNRECOGNIZED'],
    [500, 'RATE_LIMITED'],
    [503, 'TOKEN_EXPIRED'],
    [429, 'OTHER'],
    [401, 'OTHER']
  ] as const)('keeps unmatched status/code pairs indeterminate (%s, %s)', async (status, code) => {
    for (const path of ['/keys', '/redeem'] as const) {
      const fetch = vi.fn(
        async () => new Response(JSON.stringify({ code, message: 'service error' }), { status })
      )
      vi.stubGlobal('fetch', fetch)
      await expect(json(path, new AbortController().signal, {}, ticket)).rejects.toMatchObject({
        reason: 'check_records'
      })
      expect(fetch).toHaveBeenCalledOnce()
    }
  })
  it('does not infer non-commit from a generic 401/429 or a conflicting signal', async () => {
    for (const [status, body] of [
      [401, {}],
      [429, {}],
      [429, { code: 'RATE_LIMITED', message: 'check_records' }],
      [500, { code: 500, message: 'limited' }]
    ] as const) {
      const fetch = vi.fn(async () => new Response(JSON.stringify(body), { status }))
      vi.stubGlobal('fetch', fetch)
      await expect(json('/keys', new AbortController().signal, {}, ticket)).rejects.toMatchObject({
        reason: 'check_records'
      })
      expect(fetch).toHaveBeenCalledOnce()
    }
  })
  it.each([500, 502, 503, 504])(
    'requires reconciliation after an indeterminate native HTTP %i',
    async (status) => {
      for (const flow of ['key', 'redeem']) {
        const res = new Response('gateway error', { status })
        const { w, fetch } = flow === 'key' ? await commitKey(() => res) : await commitCredit(res)
        expect(w.text()).toContain('结果待核对')
        expect(w.find('.pri').exists()).toBe(false)
        expect(w.find('input').exists()).toBe(false)
        expect(w.emitted('unresolved')).toHaveLength(1)
        await w.get('button').trigger('click')
        await flushPromises()
        expect(fetch).toHaveBeenCalledTimes(2)
        w.unmount()
      }
    }
  )
  it.each(['unavailable', 'unknown', 'check_records'])(
    'treats %s as inconclusive for both native endpoints',
    async (message) => {
      for (const path of ['/keys', '/redeem'] as const) {
        vi.stubGlobal(
          'fetch',
          vi.fn(async () => failure(message, 503))
        )
        await expect(json(path, new AbortController().signal, {}, ticket)).rejects.toMatchObject({
          reason: 'check_records'
        })
      }
    }
  )
  it('only retries an explicit rejection after preview, retaining not_committed', async () => {
    const { w, fetch } = await commitCredit(failure('not_committed', 503))
    expect(w.text()).toContain('操作未提交')
    expect(w.text()).not.toContain('结果待核对')
    expect(w.get('input').element.value).toBe('UNIT-TEST-9876')
    expect(w.get('.pri').text()).toContain('预览')
    expect(fetch).toHaveBeenCalledTimes(2)
    w.unmount()
  })
  it('continues to classify query and preview HTTP 503 as unavailable', async () => {
    for (const path of ['/assistant/config', '/assistant/redeem-preview'] as const) {
      for (const response of [failure('not_committed', 503), new Response('unavailable', { status: 503 })]) {
        vi.stubGlobal(
          'fetch',
          vi.fn(async () => response)
        )
        await expect(
          json(path, new AbortController().signal, path.endsWith('preview') ? { code: 'EXAMPLE' } : undefined)
        ).rejects.toMatchObject({ reason: 'unavailable' })
      }
    }
  })
  it('validates credential-like name runs at the same boundary before preflight', async () => {
    const fetch = vi.fn()
    vi.stubGlobal('fetch', fetch)
    const w = mount(KeyCard, { ...options, props: { items: fixture } })
    await w.get('.grp').trigger('click')
    for (const [value, ok] of [
      ['development', true],
      ['development server', true],
      ['developmentserver', false],
      ['production_backend', false],
      ['a'.repeat(15), true],
      ['b'.repeat(16), false],
      ['9'.repeat(19), false],
      ['_'.repeat(20), false],
      ['A12345678901234_ B', false],
      ['中文 项目-02', true],
      ['sk-example', false]
    ] as const) {
      expect(validKeyName(value)).toBe(ok)
      await w.get('input').setValue(value)
      expect(w.get('.pri').attributes('disabled') === undefined).toBe(ok)
      if (!ok) {
        expect(w.text()).toContain('15')
        await w.get('.pri').trigger('click')
      }
    }
    expect(fetch).not.toHaveBeenCalled()
    w.unmount()
  })
  it('keeps both quote targets and the unknown target after refresh', async () => {
    const query = { quote_models: ['o3-mini', 'foobar'], coding: false }
    const data = {
      query,
      offers: [{ ...fixture[0], unit: 'Mtoks', model: 'o3-mini', input_usd: 1, output_usd: 2 }],
      missing: ['foobar'],
      as_of: new Date().toISOString(),
      ttl_s: 45
    }
    const w = mount(FactCard, {
      ...options,
      props: { fact: { tool: 'plaza_quote', data, as_of: data.as_of } }
    })
    expect(w.text()).toContain('o3-mini')
    expect(w.text()).toContain('foobar')
    await w.get('button').trigger('click')
    expect(w.emitted('refresh')).toEqual([[query]])
    w.unmount()
  })
  it('does not offer a fresh key confirmation in the drawer after an ambiguous response', async () => {
    const fetch = vi.fn(async (url, opts) => {
      if (url.pathname.endsWith('/config'))
        return reply({
          enabled: true,
          prepare_key_enabled: true,
          remaining: 8,
          limit: 8,
          reset_at: new Date().toISOString()
        })
      if (url.pathname.endsWith('/keys')) return new Response('server busy', { status: 503 })
      const req = JSON.parse(opts.body)
      return req.group_refs
        ? sse(req.turn_id, 'action', {
            ...freshTicket(),
            kind: 'create_key',
            payload: { name: req.name, group_ids: [3] },
            display: [fixture[0]]
          })
        : sse(req.turn_id, 'fact', { tool: 'prepare_key', data: { items: fixture } })
    })
    vi.stubGlobal('fetch', fetch)
    const w = mount(Drawer, { attachTo: document.body, global: { stubs: { RouterLink: true } } })
    const element = (selector: string) => document.querySelector<HTMLElement>('.stone-assistant ' + selector)!
    await flushPromises()
    const launcher = Array.from(
      document.querySelectorAll<HTMLButtonElement>('.stone-assistant button.task')
    ).find((b) => b.textContent?.includes('新建'))!
    launcher.click()
    await flushPromises()
    const card = w.getComponent(KeyCard)
    await card.get('.grp').trigger('click')
    await card.get('.pri').trigger('click')
    await flushPromises()
    expect(card.get('.pri').text()).toContain('确认创建')
    await card.get('.pri').trigger('click')
    await flushPromises()
    expect(card.text()).toContain('结果待核对')
    element('.chips [aria-expanded]').click()
    await nextTick()
    expect(element('.chips').textContent).not.toContain('创建 API 密钥')
    const input = element('textarea') as HTMLTextAreaElement
    input.value = '再创建一个密钥'
    input.dispatchEvent(new Event('input'))
    await nextTick()
    element('form').dispatchEvent(new Event('submit'))
    await flushPromises()
    expect(element('.grp')).toBeNull()
    expect(fetch.mock.calls.filter(([url]) => url.pathname.endsWith('/keys'))).toHaveLength(1)
    w.unmount()
  })
})

describe('Assistant private text and safe Markdown', () => {
  it.each([
    'sk-demo.abc123',
    'Bearer aBcd.12345-XYZ',
    '-----BEGIN RSA PRIVATE KEY-----\nshort\n-----END RSA PRIVATE KEY-----',
    'AB12CD34-01234567-ABCD2345-12345678',
    'STONE-8QK2-MX7D-41PA',
    'redeem ABC123',
    '兑换码：Axy-12345',
    'test+user@example.invalid',
    '203.0.113.5',
    '2001:db8::1',
    '::1',
    'aBcdef0123456789QWER',
    'https://server.invalid/secret'
  ])('removes %s from both sides of history', (secret) => {
    const text = '排查 ' + secret + ' 503'
    expect(redact(text)).toMatch(/^排查 \[已脱敏.+\] 503$/)
    const history = historyOf([
      { text, reply: text },
      { text: 'discard', reply: 'bad', error: 'aborted' }
    ])
    expect(history).toHaveLength(2)
    expect(JSON.stringify(history)).not.toContain(secret)
  })
  it('redacts before truncating and excludes every non-text field', () => {
    const row = {
      text: '问'.repeat(140) + 'sk-secret',
      reply: '答'.repeat(200),
      facts: [ticket],
      progress: [ticket]
    }
    const history = historyOf([row])
    expect(history.map((m) => Array.from(m.text).length)).toEqual([144, 144])
    expect(JSON.stringify(history)).not.toMatch(/sk-|opaque|action_token/)
  })
  it('reparses fragmented markup as native lists and inline text', async () => {
    const w = mount(AssistantReply, { props: { text: '**Co' } })
    expect(w.text()).toBe('**Co')
    await w.setProps({ text: '**Codex**\n1. 核对 `base_url`\n2. 重启\n- 直连\n* 换节点' })
    expect(w.get('strong').text()).toBe('Codex')
    expect(w.get('code').text()).toBe('base_url')
    expect(w.findAll('ol > li')).toHaveLength(2)
    expect(w.findAll('ul > li')).toHaveLength(2)
    w.unmount()
  })
  it.each([
    '<img src=x onerror=alert(1)>',
    '<script>alert(1)</script>',
    '<svg onload=alert(1)>',
    '[click](javascript:alert(1))',
    '</code><iframe srcdoc=x>'
  ])('renders hostile input as inert text: %s', (value) => {
    const w = mount(AssistantReply, { props: { text: '**' + value + '**\n- `' + value + '`' } })
    expect(w.find('img,script,svg,a,iframe,[onerror],[onload]').exists()).toBe(false)
    expect(w.get('strong').text()).toBe(value)
    expect(w.get('li code').text()).toBe(value)
    w.unmount()
  })
})
