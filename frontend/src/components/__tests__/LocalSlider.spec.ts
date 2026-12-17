import { mount, flushPromises } from '@vue/test-utils'
import { afterEach, expect, it, vi } from 'vitest'
import LocalSlider from '../LocalSlider.vue'

const { post } = vi.hoisted(() => ({ post: vi.fn() }))
vi.mock('@/api/client', () => ({ apiClient: { post } }))
vi.mock('vue-i18n', () => ({ useI18n: () => ({ t: (key: string) => key }) }))

afterEach(() => {
  vi.useRealTimers()
  post.mockReset()
  Reflect.deleteProperty(HTMLDialogElement.prototype, "close")
  Reflect.deleteProperty(HTMLDialogElement.prototype, "showModal")
})

it('scales pointer movement, bounds the track and clears the ticket after three minutes', async () => {
  vi.useFakeTimers()
  const wrapper = mount(LocalSlider, { global: { stubs: { teleport: true } } })
  HTMLDialogElement.prototype.showModal = vi.fn()
  HTMLDialogElement.prototype.close = vi.fn()
  post.mockResolvedValueOnce({ data: {
    challenge_id: 'challenge', bg_width: 320, bg_height: 160, piece_size: 48, piece_y: 30
  } }).mockResolvedValueOnce({ data: { verified: true, token: 'proof', expires_in: 180 } })
  await wrapper.get('.verify-bar').trigger('click')
  await flushPromises()
  const rail = wrapper.get('.rail').element
  rail.getBoundingClientRect = () => ({ width: 240 }) as DOMRect
  const handle = wrapper.get('.handle')
  handle.element.setPointerCapture = vi.fn()
  const pointer = { pointerId: 2, isPrimary: true, button: 0 }
  await handle.trigger('pointerdown', { ...pointer, clientX: 40 })
  for (let i = 1; i <= 360; i++) {
    await handle.trigger('pointermove', { ...pointer, clientX: 40 + i / 3 })
  }
  vi.advanceTimersByTime(500)
  await handle.trigger('pointerup', { ...pointer, clientX: 160 })
  await flushPromises()
  expect(post.mock.calls[1][1].x).toBe(160)
  expect(post.mock.calls[1][1].track.length).toBeLessThanOrEqual(300)
  expect(wrapper.emitted('verify')).toEqual([['proof']])
  await vi.advanceTimersByTimeAsync(179999)
  expect(wrapper.emitted('expire')).toBeUndefined()
  await vi.advanceTimersByTimeAsync(1)
  expect(wrapper.emitted('expire')).toHaveLength(1)
  wrapper.unmount()
})
