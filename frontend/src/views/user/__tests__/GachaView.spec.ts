import { mount } from '@vue/test-utils'
import { createPinia } from 'pinia'
import { nextTick } from 'vue'
import { afterEach, expect, it, vi } from 'vitest'
import { useAuthStore } from '@/stores/auth'
import SessionBoundary from '@/components/auth/SessionBoundary.vue'
import GachaView from '../GachaView.vue'

vi.mock('@/components/layout/AppLayout.vue', () => ({
  default: { template: '<div><header>Demo A · 12.34</header><slot/></div>' }
}))
vi.mock('@/features/gacha/page/GachaPage.vue', () => ({
  default: { emits: ['rewarded'], template: '<Teleport to="body"><div class="poster">A share</div></Teleport>' }
}))
vi.mock('@/api', () => ({ authAPI: { getCurrentUser: async () => ({ data: { id: 1 } }) } }))

afterEach(() => localStorage.clear())

it.each(['storage', 'focus', 'pageshow', 'visibilitychange'])(
  'drops the entire shell and teleported share on %s without touching the new login',
  async (event) => {
    const pinia = createPinia()
    const auth = useAuthStore(pinia)
    localStorage.setItem('auth_token', 'a-access')
    localStorage.setItem('auth_user', JSON.stringify({ id: 1 }))
    auth.checkAuth()
    auth.$patch({ user: { id: 1, balance: 12.34 }, token: 'a-access' })
    localStorage.setItem('auth_user', JSON.stringify({ id: 1 }))
    const view = mount(SessionBoundary, { slots: { default: GachaView }, global: { plugins: [pinia], mocks: { $t: (key: string) => key } } })
    try {
      // A balance update for the same user must leave a share in progress alone.
      localStorage.setItem('auth_user', JSON.stringify({ id: 1, balance: 20 }))
      window.dispatchEvent(new StorageEvent('storage', { key: 'auth_user' }))
      await nextTick()
      expect(view.text()).toContain('Demo A · 12.34')
      expect(document.querySelector('.poster')).not.toBeNull()

      localStorage.setItem('auth_token', 'b-access')
      localStorage.setItem('auth_user', JSON.stringify({ id: 2 }))
      if (event === 'storage') window.dispatchEvent(new StorageEvent(event, { key: 'auth_user' }))
      else if (event === 'visibilitychange') document.dispatchEvent(new Event(event))
      else window.dispatchEvent(new Event(event))
      await nextTick()

      expect(view.get('[role="status"]').text()).toBe('gacha.share.accountChanged')
      expect(view.find('header').exists()).toBe(false)
      expect(document.querySelector('.poster')).toBeNull()
      expect(auth.user).toBeNull()
      expect(localStorage.getItem('auth_token')).toBe('b-access')
      expect(localStorage.getItem('auth_user')).toBe(JSON.stringify({ id: 2 }))
    } finally {
      view.unmount()
    }
  }
)
