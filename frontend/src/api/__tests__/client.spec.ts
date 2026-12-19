import { describe, it, expect, vi, beforeEach, afterEach } from 'vitest'
import axios from 'axios'
import type { AxiosInstance } from 'axios'

// 需要在导入 client 之前设置 mock
vi.mock('@/i18n', () => ({
  getLocale: () => 'zh-CN',
}))

// jsdom treats method overrides on a Storage instance as stored string keys.
// Keep reads bound to the real store and override writes only for this test.
function stubStorageWrites(name: 'localStorage' | 'sessionStorage', setItem: Storage['setItem'], removeItem?: Storage['removeItem']) {
  const store = globalThis[name]
  vi.stubGlobal(name, {
    get length() { return store.length },
    key: store.key.bind(store),
    clear: store.clear.bind(store),
    getItem: store.getItem.bind(store),
    removeItem: removeItem ?? store.removeItem.bind(store),
    setItem,
  } satisfies Storage)
}

describe('API Client', () => {
  let apiClient: AxiosInstance

  beforeEach(async () => {
    localStorage.clear()
    sessionStorage.clear()
    window.history.replaceState({}, '', '/')
    // 每次测试重新导入以获取干净的模块状态
    vi.resetModules()
    const mod = await import('@/api/client')
    apiClient = mod.apiClient
  })

  afterEach(() => {
    vi.restoreAllMocks()
    vi.unstubAllGlobals()
    vi.unstubAllEnvs()
  })

  // --- 请求拦截器 ---

  describe('请求拦截器', () => {
    it('规范化相对 API base，避免在回调页拼出相对 v1 路径', async () => {
      vi.resetModules()
      vi.stubEnv('VITE_API_BASE_URL', 'api/v1')

      const mod = await import('@/api/client')

      expect(mod.apiClient.defaults.baseURL).toBe('/api/v1')
      expect(mod.buildApiUrl('/auth/oauth/github/callback?code=abc')).toBe(
        '/api/v1/auth/oauth/github/callback?code=abc'
      )
    })

    it.each(['/redeem', '/gacha/draw'])('rejects the first %s POST before a delayed storage event', async url => {
      const session = await import('@/api/session')
      session.publishSession('A', { id: 7 }, 'refresh-A')
      const expected = session.readSession().key
      session.bindSessionGuard(snapshot => snapshot.key === expected)
      const adapter = vi.fn().mockImplementation(async config => ({ config, status: 200, data: { code: 0 } }))
      apiClient.defaults.adapter = adapter
      localStorage.setItem('auth_token', 'rotated-A')
      await apiClient.post(url)
      expect(adapter.mock.calls[0][0].headers.Authorization).toBe('Bearer rotated-A')
      session.publishSession('B', { id: 8 }, 'refresh-B')
      await expect(apiClient.post(url)).rejects.toMatchObject({ code: 'AUTH_SESSION_CHANGED' })
      expect(adapter).toHaveBeenCalledTimes(1)
      expect(localStorage.getItem('auth_token')).toBe('B')
    })

    it('captures anonymous at invocation even when a login commits in the same task', async () => {
      const adapter = vi.fn().mockImplementation(config => Promise.reject({ config, response: { status: 401 } }))
      apiClient.defaults.adapter = adapter
      const pending = apiClient.get('/auth/me')
      localStorage.setItem('auth_user', JSON.stringify({ id: 8 }))
      localStorage.setItem('auth_token', 'new-login')
      await expect(pending).rejects.toMatchObject({ code: 'AUTH_SESSION_CHANGED' })
      expect(adapter.mock.calls[0][0].headers.Authorization).toBeUndefined()
      expect(localStorage.getItem('auth_token')).toBe('new-login')
    })

    it('blocks the legacy OAuth token/profile mismatch and a partially published session', async () => {
      const adapter = vi.fn()
      apiClient.defaults.adapter = adapter
      localStorage.setItem('auth_user', JSON.stringify({ id: 7 }))
      localStorage.setItem('auth_token', `test.${btoa(JSON.stringify({ user_id: 8 }))}.synthetic`)
      await expect(apiClient.post('/redeem')).rejects.toMatchObject({ code: 'AUTH_SESSION_CHANGED' })
      localStorage.setItem('auth_user', JSON.stringify({ id: 8 }))
      localStorage.setItem('auth_generation', 'switching')
      await expect(apiClient.post('/redeem')).rejects.toMatchObject({ code: 'AUTH_SESSION_CHANGED' })
      expect(adapter).not.toHaveBeenCalled()
    })

    it('自动附加 Authorization 头', async () => {
      localStorage.setItem('auth_token', 'my-jwt-token')

      // 拦截实际请求
      const adapter = vi.fn().mockResolvedValue({
        status: 200,
        data: { code: 0, data: {} },
        headers: {},
        config: {},
        statusText: 'OK',
      })
      apiClient.defaults.adapter = adapter

      await apiClient.get('/test')

      const config = adapter.mock.calls[0][0]
      expect(config.headers.get('Authorization')).toBe('Bearer my-jwt-token')
    })

    it('无 token 时不附加 Authorization 头', async () => {
      const adapter = vi.fn().mockResolvedValue({
        status: 200,
        data: { code: 0, data: {} },
        headers: {},
        config: {},
        statusText: 'OK',
      })
      apiClient.defaults.adapter = adapter

      await apiClient.get('/test')

      const config = adapter.mock.calls[0][0]
      expect(config.headers.get('Authorization')).toBeFalsy()
    })

    it('GET 请求自动附加 timezone 参数', async () => {
      const adapter = vi.fn().mockResolvedValue({
        status: 200,
        data: { code: 0, data: {} },
        headers: {},
        config: {},
        statusText: 'OK',
      })
      apiClient.defaults.adapter = adapter

      await apiClient.get('/test')

      const config = adapter.mock.calls[0][0]
      expect(config.params).toHaveProperty('timezone')
    })

    it('POST 请求不附加 timezone 参数', async () => {
      const adapter = vi.fn().mockResolvedValue({
        status: 200,
        data: { code: 0, data: {} },
        headers: {},
        config: {},
        statusText: 'OK',
      })
      apiClient.defaults.adapter = adapter

      await apiClient.post('/test', { foo: 'bar' })

      const config = adapter.mock.calls[0][0]
      expect(config.params?.timezone).toBeUndefined()
    })

    it('请求默认带 withCredentials 以支持跨域 cookie', async () => {
      const adapter = vi.fn().mockResolvedValue({
        status: 200,
        data: { code: 0, data: {} },
        headers: {},
        config: {},
        statusText: 'OK',
      })
      apiClient.defaults.adapter = adapter

      await apiClient.post('/auth/oauth/bind-token')

      const config = adapter.mock.calls[0][0]
      expect(config.withCredentials).toBe(true)
    })

    it('Admin API 在进入管理页面前也带 Admin UI 标记', async () => {
      const adapter = vi.fn().mockResolvedValue({
        status: 200,
        data: { code: 0, data: {} },
        headers: {},
        config: {},
        statusText: 'OK',
      })
      apiClient.defaults.adapter = adapter

      await apiClient.get('/admin/users')

      const config = adapter.mock.calls[0][0]
      expect(config.headers.get('X-Admin-UI-Request')).toBe('1')
    })

    it('管理页面调用共享 API 时带 Admin UI 标记', async () => {
      window.history.replaceState({}, '', '/admin/dashboard')
      const adapter = vi.fn().mockResolvedValue({
        status: 200,
        data: { code: 0, data: {} },
        headers: {},
        config: {},
        statusText: 'OK',
      })
      apiClient.defaults.adapter = adapter

      await apiClient.get('/groups/available')

      const config = adapter.mock.calls[0][0]
      expect(config.headers.get('X-Admin-UI-Request')).toBe('1')
    })

    it('普通用户页面调用共享 API 时不带 Admin UI 标记', async () => {
      const adapter = vi.fn().mockResolvedValue({
        status: 200,
        data: { code: 0, data: {} },
        headers: {},
        config: {},
        statusText: 'OK',
      })
      apiClient.defaults.adapter = adapter

      await apiClient.get('/groups/available')

      const config = adapter.mock.calls[0][0]
      expect(config.headers.get('X-Admin-UI-Request')).toBeFalsy()
    })

    it('用户侧 timing API 自动带 User UI 标记', async () => {
      const adapter = vi.fn().mockResolvedValue({
        status: 200,
        data: { code: 0, data: {} },
        headers: {},
        config: {},
        statusText: 'OK',
      })
      apiClient.defaults.adapter = adapter

      await apiClient.get('/auth/me')

      const config = adapter.mock.calls[0][0]
      expect(config.headers.get('X-User-UI-Request')).toBe('1')
      expect(config.headers.get('X-Admin-UI-Request')).toBeFalsy()
    })

    it('支付用户 API 带 User UI 标记，公开支付 API 不带', async () => {
      const adapter = vi.fn().mockResolvedValue({
        status: 200,
        data: { code: 0, data: {} },
        headers: {},
        config: {},
        statusText: 'OK',
      })
      apiClient.defaults.adapter = adapter

      await apiClient.get('/payment/plans')
      expect(adapter.mock.calls[0][0].headers.get('X-User-UI-Request')).toBe('1')

      await apiClient.post('/payment/public/orders/verify', {})
      expect(adapter.mock.calls[1][0].headers.get('X-User-UI-Request')).toBeFalsy()
    })

    it('管理页调用共享 API 时同时带 Admin 与 User UI 标记', async () => {
      window.history.replaceState({}, '', '/admin/dashboard')
      const adapter = vi.fn().mockResolvedValue({
        status: 200,
        data: { code: 0, data: {} },
        headers: {},
        config: {},
        statusText: 'OK',
      })
      apiClient.defaults.adapter = adapter

      await apiClient.get('/keys')

      const config = adapter.mock.calls[0][0]
      expect(config.headers.get('X-Admin-UI-Request')).toBe('1')
      expect(config.headers.get('X-User-UI-Request')).toBe('1')
    })
  })

  // --- 响应拦截器 ---

  describe('响应拦截器', () => {
    it('code=0 时解包 data 字段', async () => {
      const adapter = vi.fn().mockResolvedValue({
        status: 200,
        data: { code: 0, data: { name: 'test' }, message: 'ok' },
        headers: {},
        config: {},
        statusText: 'OK',
      })
      apiClient.defaults.adapter = adapter

      const response = await apiClient.get('/test')
      expect(response.data).toEqual({ name: 'test' })
    })

    it('code!=0 时拒绝并返回结构化错误', async () => {
      const adapter = vi.fn().mockResolvedValue({
        status: 200,
        data: { code: 1001, message: '参数错误', data: null },
        headers: {},
        config: {},
        statusText: 'OK',
      })
      apiClient.defaults.adapter = adapter

      await expect(apiClient.get('/test')).rejects.toEqual(
        expect.objectContaining({
          code: 1001,
          message: '参数错误',
        })
      )
    })

    it.each([
      ['17', 17],
      ['Wed, 21 Oct 2026 07:28:00 GMT', undefined],
      [undefined, undefined],
    ])('429 结构化错误携带 Retry-After 秒数（%s）', async (retryAfter, expected) => {
      apiClient.defaults.adapter = vi.fn().mockRejectedValueOnce({
        response: {
          status: 429,
          data: { code: 'RATE_LIMITED', message: 'Too many requests' },
          headers: retryAfter === undefined ? {} : { 'retry-after': retryAfter },
        },
        config: { url: '/usage', headers: {} },
      })

      const error = await apiClient.get('/usage').catch((err) => err)
      expect(error).toMatchObject({ status: 429, code: 'RATE_LIMITED', message: 'Too many requests' })
      expect(error.retry_after_seconds).toBe(expected)
    })

    it('部署与运营合规未确认时广播事件且保留登录态', async () => {
      localStorage.setItem('auth_token', 'admin-token')
      const listener = vi.fn()
      window.addEventListener('admin-compliance-required', listener)

      const adapter = vi.fn().mockRejectedValue({
        response: {
          status: 423,
          data: {
            code: 'ADMIN_COMPLIANCE_ACK_REQUIRED',
            message: 'administrator compliance acknowledgement is required',
            metadata: {
              version: 'v2026.06.10',
              document_path_zh: 'docs/legal/admin-compliance.zh.md',
              document_path_en: 'docs/legal/admin-compliance.en.md',
            },
          },
        },
        config: {
          url: '/admin/users',
          headers: { Authorization: 'Bearer admin-token' },
        },
        code: 'ERR_BAD_REQUEST',
      })
      apiClient.defaults.adapter = adapter

      await expect(apiClient.get('/admin/users')).rejects.toEqual(
        expect.objectContaining({
          status: 423,
          code: 'ADMIN_COMPLIANCE_ACK_REQUIRED',
          metadata: expect.objectContaining({
            version: 'v2026.06.10',
          }),
        })
      )

      expect(listener).toHaveBeenCalledTimes(1)
      expect((listener.mock.calls[0][0] as CustomEvent).detail).toEqual(
        expect.objectContaining({
          version: 'v2026.06.10',
        })
      )
      expect(localStorage.getItem('auth_token')).toBe('admin-token')

      window.removeEventListener('admin-compliance-required', listener)
    })
  })

  // --- 401 Token 刷新 ---

  describe('401 Token 刷新', () => {
    it('never attempts a nested refresh or clears storage for a logout 401', async () => {
      const refresh = vi.spyOn(await import('@/api/tokenRefresh'), 'refreshAuthTokens')
      localStorage.setItem('auth_token', 'access')
      localStorage.setItem('refresh_token', 'current')
      localStorage.setItem('auth_user', JSON.stringify({ id: 7 }))
      const adapter = vi.fn(config => Promise.reject({ config, response: { status: 401 } }))
      apiClient.defaults.adapter = adapter
      await expect(apiClient.post('/auth/logout')).rejects.toMatchObject({ code: 'AUTH_SESSION_CHANGED' })
      expect(refresh).not.toHaveBeenCalled()
      expect(adapter).toHaveBeenCalledTimes(1)
      expect(localStorage.getItem('refresh_token')).toBe('current')
    })

    it('刚刷新成功时发生换号也不会用新身份重放抽卡请求', async () => {
      localStorage.setItem('auth_token', 'a-access')
      localStorage.setItem('auth_user', JSON.stringify({ id: 7 }))
      localStorage.setItem('refresh_token', 'a-refresh')
      const adapter = vi.fn().mockImplementation(config => Promise.reject({ config, response: { status: 401 } }))
      apiClient.defaults.adapter = adapter
      vi.spyOn(await import('@/api/tokenRefresh'), 'refreshAuthTokens').mockImplementationOnce(async () => {
        localStorage.setItem('auth_token', 'b-access')
        localStorage.setItem('auth_user', JSON.stringify({ id: 8 }))
        localStorage.setItem('refresh_token', 'b-refresh')
        return { access_token: 'renewed-a', refresh_token: 'renewed-a-refresh', expires_in: 3600, token_type: 'Bearer' }
      })
      await expect(apiClient.post('/gacha/draw')).rejects.toMatchObject({ code: 'AUTH_SESSION_CHANGED' })
      expect(adapter).toHaveBeenCalledTimes(1)
      expect(localStorage.getItem('auth_token')).toBe('b-access')
      expect(localStorage.getItem('refresh_token')).toBe('b-refresh')
    })

    it.each([false, true])('旧请求迟到的 401 不会清除 B 或用 B 重试（可刷新=%s）', async (canRefresh) => {
      localStorage.setItem('auth_token', 'a-access')
      localStorage.setItem('auth_user', JSON.stringify({ id: 7 }))
      const refresh = vi.spyOn(await import('@/api/tokenRefresh'), 'refreshAuthTokens')
      const adapter = vi.fn().mockImplementation((config) => {
        localStorage.setItem('auth_token', 'b-access')
        localStorage.setItem('auth_user', JSON.stringify({ id: 8 }))
        if (canRefresh) localStorage.setItem('refresh_token', 'b-refresh')
        return Promise.reject({ config, response: { status: 401 } })
      })
      apiClient.defaults.adapter = adapter

      await expect(apiClient.post('/gacha/draw')).rejects.toMatchObject({ code: 'AUTH_SESSION_CHANGED' })

      expect(refresh).not.toHaveBeenCalled()
      expect(adapter).toHaveBeenCalledTimes(1)
      expect(localStorage.getItem('auth_token')).toBe('b-access')
      expect(localStorage.getItem('auth_user')).toBe(JSON.stringify({ id: 8 }))
      expect(localStorage.getItem('refresh_token')).toBe(canRefresh ? 'b-refresh' : null)
      expect(sessionStorage.getItem('auth_expired')).toBeNull()
    })

    it.each([false, true])('a late anonymous 401 cannot clear or retry as a new user (refresh=%s)', async refreshable => {
      const refresh = vi.spyOn(await import('@/api/tokenRefresh'), 'refreshAuthTokens')
      const adapter = vi.fn().mockImplementation(config => {
        expect(config.headers.Authorization).toBeUndefined()
        localStorage.setItem('auth_user', JSON.stringify({ id: 8 }))
        localStorage.setItem('auth_token', 'B')
        if (refreshable) localStorage.setItem('refresh_token', 'refresh-B')
        return Promise.reject({ config, response: { status: 401 } })
      })
      apiClient.defaults.adapter = adapter
      await expect(apiClient.get('/auth/me')).rejects.toMatchObject({ code: 'AUTH_SESSION_CHANGED' })
      expect(refresh).not.toHaveBeenCalled()
      expect(adapter).toHaveBeenCalledTimes(1)
      expect(localStorage.getItem('auth_token')).toBe('B')
    })

    it.each([true, false])('clears only auth data on 401 with storage full (refresh=%s)', async refresh => {
      window.history.replaceState({}, '', '/login')
      localStorage.setItem('unrelated', 'stay')
      localStorage.setItem('auth_token', 'expired')
      if (refresh) localStorage.setItem('refresh_token', 'denied')
      const full = vi.fn(() => { throw new DOMException('full', 'QuotaExceededError') })
      stubStorageWrites('localStorage', full)
      stubStorageWrites('sessionStorage', full)
      vi.spyOn(await import('@/api/tokenRefresh'), 'refreshAuthTokens').mockRejectedValueOnce(new Error('denied'))
      apiClient.defaults.adapter = vi.fn(config => Promise.reject({ config, response: { status: 401 } }))
      await expect(apiClient.get('/auth/me')).rejects.toMatchObject({ status: 401 })
      expect(full).toHaveBeenCalledWith('auth_expired', '1')
      expect(localStorage.getItem('auth_token')).toBeNull()
      expect(localStorage.getItem('refresh_token')).toBeNull()
      expect(localStorage.getItem('unrelated')).toBe('stay')
    })

    it('blocks further dispatch if 401 cleanup fails in a read-only tab', async () => {
      const session = await import('@/api/session')
      let current = true
      session.bindSessionGuard(() => current, () => { current = false })
      session.publishSession('old', { id: 7 })
      const removeItem = vi.fn(() => { throw new Error('denied') })
      const setItem = vi.fn(() => { throw new Error('denied') })
      stubStorageWrites('localStorage', setItem, removeItem)
      const adapter = vi.fn(config => Promise.reject({ config, response: { status: 401 } }))
      apiClient.defaults.adapter = adapter
      await expect(apiClient.get('/auth/me')).rejects.toThrow('denied')
      expect(removeItem).toHaveBeenCalledWith('auth_token')
      expect(setItem).toHaveBeenCalledWith('auth_token', '')
      expect(localStorage.getItem('auth_token')).toBe('old')
      await expect(apiClient.post('/redeem')).rejects.toMatchObject({ code: 'AUTH_SESSION_CHANGED' })
      expect(adapter).toHaveBeenCalledTimes(1)
      expect(sessionStorage.getItem('auth_expired')).toBeNull()
    })

    it('does not spend a rotated RT on a late 401 with the same access token', async () => {
      const refresh = vi.spyOn(await import('@/api/tokenRefresh'), 'refreshAuthTokens')
      localStorage.setItem('auth_token', 'same')
      localStorage.setItem('refresh_token', 'old')
      apiClient.defaults.adapter = vi.fn(config => {
        localStorage.setItem('refresh_token', 'new')
        return Promise.reject({ config, response: { status: 401 } })
      })
      await expect(apiClient.get('/auth/me')).rejects.toMatchObject({ code: 'AUTH_SESSION_CHANGED' })
      expect(refresh).not.toHaveBeenCalled()
      expect(localStorage.getItem('refresh_token')).toBe('new')
    })
    it.each(['OPENAI_QUOTA_UPSTREAM_ERROR', 'OPENAI_QUOTA_RESET_UPSTREAM_ERROR'])(
      '上游额度 401 (%s) 不刷新管理员会话，也不重试请求',
      async (reason) => {
        localStorage.setItem('auth_token', 'admin-token')
        localStorage.setItem('refresh_token', 'admin-refresh')
        const refresh = vi.spyOn(axios, 'post').mockRejectedValue(new Error('unexpected refresh'))
        const url = '/admin/openai/accounts/42/quota/refresh'
        const data = { code: 401, reason, message: 'Token revoked', metadata: { account_error_id: '42' } }
        const adapter = vi.fn().mockRejectedValue({
          response: { status: 401, data, headers: {} },
          config: { url, headers: {} }
        })
        apiClient.defaults.adapter = adapter

        await expect(apiClient.post(url)).rejects.toMatchObject({ status: 401, ...data })
        expect(adapter).toHaveBeenCalledTimes(1)
        expect(refresh).not.toHaveBeenCalled()
        expect(localStorage.getItem('auth_token')).toBe('admin-token')
        expect(localStorage.getItem('refresh_token')).toBe('admin-refresh')
      }
    )

    it('无 refresh_token 时 401 清除 localStorage', async () => {
      localStorage.setItem('auth_token', 'expired-token')
      // 不设置 refresh_token

      // Mock window.location
      const originalLocation = window.location
      Object.defineProperty(window, 'location', {
        value: { ...originalLocation, pathname: '/dashboard', href: '/dashboard' },
        writable: true,
      })

      const adapter = vi.fn().mockRejectedValue({
        response: {
          status: 401,
          data: { code: 'TOKEN_EXPIRED', message: 'Token expired' },
        },
        config: {
          url: '/test',
          headers: { Authorization: 'Bearer expired-token' },
        },
        code: 'ERR_BAD_REQUEST',
      })
      apiClient.defaults.adapter = adapter

      await expect(apiClient.get('/test')).rejects.toBeDefined()

      expect(localStorage.getItem('auth_token')).toBeNull()

      // 恢复 location
      Object.defineProperty(window, 'location', {
        value: originalLocation,
        writable: true,
      })
    })

    it('有 refresh_token 时刷新并重试原请求', async () => {
      localStorage.setItem('auth_token', 'expired-token')
      localStorage.setItem('refresh_token', 'refresh-token')
      localStorage.setItem('token_expires_at', String(Date.now() - 1))
      localStorage.setItem('auth_user', JSON.stringify({ id: 7 }))

      const adapter = vi.fn()
        .mockRejectedValueOnce({
          response: {
            status: 401,
            data: { code: 'TOKEN_EXPIRED', message: 'Token expired' },
          },
          config: {
            url: '/test',
            headers: { Authorization: 'Bearer expired-token' },
          },
          code: 'ERR_BAD_REQUEST',
        })
        .mockResolvedValueOnce({
          status: 200,
          data: { code: 0, data: { ok: true } },
          headers: {},
          config: {},
          statusText: 'OK',
        })
      apiClient.defaults.adapter = adapter
      vi.spyOn(axios, 'post').mockResolvedValueOnce({
        data: {
          code: 0,
          message: 'ok',
          data: {
            access_token: 'new-token',
            refresh_token: 'new-refresh-token',
            expires_in: 3600,
            token_type: 'Bearer',
          },
        },
      })

      await expect(apiClient.get('/test')).resolves.toMatchObject({ data: { ok: true } })

      expect(adapter).toHaveBeenCalledTimes(2)
      expect(localStorage.getItem('auth_token')).toBe('new-token')
      expect(localStorage.getItem('refresh_token')).toBe('new-refresh-token')
      expect(adapter.mock.calls[1][0].headers.get('Authorization')).toBe('Bearer new-token')
    })

    it.each([429, 500, 503, 0])('刷新暂时失败（%s）时保留会话并返回实际状态', async (status) => {
      localStorage.setItem('auth_token', 'expired-token')
      localStorage.setItem('refresh_token', 'refresh-token')
      localStorage.setItem('auth_user', JSON.stringify({ id: 7 }))
      localStorage.setItem('token_expires_at', '123')
      const refreshError = new axios.AxiosError('Refresh unavailable', 'ERR_NETWORK')
      if (status) {
        refreshError.response = {
          status, data: { message: 'Please try again later' }, statusText: '',
          headers: {}, config: { headers: new axios.AxiosHeaders() },
        }
      }
      const refresh = await import('@/api/tokenRefresh')
      vi.spyOn(refresh, 'refreshAuthTokens').mockRejectedValueOnce(refreshError)
      const adapter = vi.fn().mockRejectedValueOnce({
        response: { status: 401, data: { code: 'TOKEN_EXPIRED' } },
        config: { url: '/test', headers: { Authorization: 'Bearer expired-token' } },
      })
      apiClient.defaults.adapter = adapter

      await expect(apiClient.get('/test')).rejects.toMatchObject({
        status, code: 'TOKEN_REFRESH_UNAVAILABLE',
        message: status ? 'Please try again later' : 'Refresh unavailable',
      })
      expect(adapter).toHaveBeenCalledTimes(1)
      expect(localStorage.getItem('auth_token')).toBe('expired-token')
      expect(localStorage.getItem('refresh_token')).toBe('refresh-token')
      expect(localStorage.getItem('auth_user')).toBe(JSON.stringify({ id: 7 }))
      expect(localStorage.getItem('token_expires_at')).toBe('123')
      expect(sessionStorage.getItem('auth_expired')).toBeNull()
      expect(window.location.pathname).toBe('/')
    })

    it.each([401, 403, null])('刷新被拒绝（%s）时仍清除失效会话', async (status) => {
      window.history.replaceState({}, '', '/login')
      localStorage.setItem('auth_token', 'expired-token')
      localStorage.setItem('refresh_token', 'refresh-token')
      localStorage.setItem('auth_user', JSON.stringify({ id: 7 }))
      localStorage.setItem('token_expires_at', '123')
      const refreshError = status
        ? Object.assign(new axios.AxiosError('Refresh rejected'), { response: { status } })
        : new Error('Invalid refresh response')
      const refresh = await import('@/api/tokenRefresh')
      vi.spyOn(refresh, 'refreshAuthTokens').mockRejectedValueOnce(refreshError)
      apiClient.defaults.adapter = vi.fn().mockRejectedValueOnce({
        response: { status: 401, data: { code: 'TOKEN_EXPIRED' } },
        config: { url: '/test', headers: { Authorization: 'Bearer expired-token' } },
      })

      await expect(apiClient.get('/test')).rejects.toMatchObject({ status: 401, code: 'TOKEN_REFRESH_FAILED' })
      for (const key of ['auth_token', 'refresh_token', 'auth_user', 'token_expires_at']) {
        expect(localStorage.getItem(key)).toBeNull()
      }
      expect(sessionStorage.getItem('auth_expired')).toBe('1')
    })

    it('刷新期间换号时旧请求不会清除新会话', async () => {
      localStorage.setItem('auth_token', 'user-a-access')
      localStorage.setItem('refresh_token', 'user-a-refresh')
      localStorage.setItem('token_expires_at', String(Date.now() - 1))
      localStorage.setItem('auth_user', JSON.stringify({ id: 7 }))

      apiClient.defaults.adapter = vi.fn().mockRejectedValueOnce({
        response: {
          status: 401,
          data: { code: 'TOKEN_EXPIRED', message: 'Token expired' },
        },
        config: {
          url: '/test',
          headers: { Authorization: 'Bearer user-a-access' },
        },
        code: 'ERR_BAD_REQUEST',
      })

      let rejectRefresh!: (reason: Error) => void
      vi.spyOn(axios, 'post').mockImplementationOnce(
        () => new Promise((_resolve, reject) => {
          rejectRefresh = reject
        })
      )

      const staleRequest = apiClient.get('/test')
      await vi.waitFor(() => expect(axios.post).toHaveBeenCalledTimes(1))

      localStorage.setItem('auth_token', 'user-b-access')
      localStorage.setItem('refresh_token', 'user-b-refresh')
      localStorage.setItem('token_expires_at', String(Date.now() + 3600_000))
      localStorage.setItem('auth_user', JSON.stringify({ id: 8 }))
      rejectRefresh(new Error('stale refresh failed'))

      await expect(staleRequest).rejects.toMatchObject({ code: 'AUTH_SESSION_CHANGED' })
      expect(localStorage.getItem('auth_token')).toBe('user-b-access')
      expect(localStorage.getItem('refresh_token')).toBe('user-b-refresh')
      expect(localStorage.getItem('auth_user')).toBe(JSON.stringify({ id: 8 }))
      expect(window.location.pathname).toBe('/')
    })
  })

  // --- 网络错误 ---

  describe('网络错误', () => {
    it.each(['ERR_NETWORK', 'ECONNABORTED', 'ETIMEDOUT', undefined])('网络错误保留错误码 %s', async (code) => {
      const adapter = vi.fn().mockRejectedValue({
        code,
        message: 'Network Error',
        config: { url: '/test' },
        // 没有 response
      })
      apiClient.defaults.adapter = adapter

      await expect(apiClient.get('/test')).rejects.toEqual(
        expect.objectContaining({
          status: 0,
          code: code || 'ERR_NETWORK',
          message: 'Network error. Please check your connection.',
        })
      )
    })
  })

  // --- 请求取消 ---

  describe('请求取消', () => {
    it('取消的请求保持原始取消错误', async () => {
      const source = axios.CancelToken.source()

      const adapter = vi.fn().mockRejectedValue(
        new axios.Cancel('Operation canceled')
      )
      apiClient.defaults.adapter = adapter

      await expect(
        apiClient.get('/test', { cancelToken: source.token })
      ).rejects.toBeDefined()
    })
  })
})
