import { describe, it, expect, vi, beforeEach, afterEach } from 'vitest'
import { setActivePinia, createPinia } from 'pinia'
import { publishSession, readSession } from '@/api/session'
import { useAuthStore } from '@/stores/auth'
import { useTutorialWelcomeStore } from '@/features/tutorials/welcomeStore'

// Mock authAPI
const mockLogin = vi.fn()
const mockLogin2FA = vi.fn()
const mockLogout = vi.fn()
const mockGetCurrentUser = vi.fn()
const mockRegister = vi.fn()
const mockRefreshToken = vi.fn()

vi.mock('@/api', () => ({
  authAPI: {
    login: (...args: any[]) => mockLogin(...args),
    login2FA: (...args: any[]) => mockLogin2FA(...args),
    logout: (...args: any[]) => mockLogout(...args),
    getCurrentUser: (...args: any[]) => mockGetCurrentUser(...args),
    register: (...args: any[]) => mockRegister(...args),
    refreshToken: (...args: any[]) => mockRefreshToken(...args),
  },
  isTotp2FARequired: (response: any) => response?.requires_2fa === true,
}))

const fakeUser = {
  id: 1,
  username: 'testuser',
  email: 'test@example.com',
  role: 'user' as const,
  balance: 100,
  concurrency: 5,
  status: 'active' as const,
  allowed_groups: null,
  created_at: '2024-01-01',
  updated_at: '2024-01-01',
}

const fakeAdminUser = {
  ...fakeUser,
  id: 2,
  username: 'admin',
  email: 'admin@example.com',
  role: 'admin' as const,
}

const fakeAuthResponse = {
  access_token: 'test-token-123',
  refresh_token: 'refresh-token-456',
  expires_in: 3600,
  token_type: 'Bearer',
  user: { ...fakeUser },
}

describe('useAuthStore', () => {
  beforeEach(() => {
    setActivePinia(createPinia())
    localStorage.clear()
    sessionStorage.clear()
    vi.useFakeTimers()
    vi.clearAllMocks()
  })

  afterEach(() => {
    vi.useRealTimers()
  })

  const jwt = (id: number) => 'synthetic.' + btoa(JSON.stringify({ user_id: id })) + '.test'
  it.each(['missing', 'invalid', 'other', 'interrupted'])('recovers a stable bad JWT snapshot on cold start (%s)', async mode => {
    publishSession(jwt(1), fakeUser, 'A')
    if (mode === 'missing') localStorage.removeItem('auth_user')
    if (mode === 'invalid') localStorage.setItem('auth_user', '{')
    if (mode === 'other') localStorage.setItem('auth_user', JSON.stringify(fakeAdminUser))
    if (mode === 'interrupted') localStorage.setItem('auth_generation', 'switching')
    const store = useAuthStore()
    store.checkAuth()
    expect(store.invalidStartup).toBe(true)
    expect(store.sessionChanged).toBe(true)
    expect(store.isAuthenticated).toBe(false)
    const recovery = store.recoverSession()
    expect(localStorage.getItem('auth_token')).toBe(jwt(1))
    await vi.advanceTimersByTimeAsync(250)
    await recovery
    expect(readSession()).toMatchObject({ valid: true, token: null, owner: null })
    expect(localStorage.getItem('refresh_token')).toBeNull()
  })

  it('never clears a peer that completed sign-in during the recovery delay', async () => {
    localStorage.setItem('auth_generation', 'switching')
    const store = useAuthStore()
    store.checkAuth()
    const pending = store.recoverSession()
    publishSession(jwt(2), fakeAdminUser, 'B')
    await vi.advanceTimersByTimeAsync(250)
    await pending
    expect(readSession()).toMatchObject({ valid: true, owner: 2, token: jwt(2) })
    expect(localStorage.getItem('refresh_token')).toBe('B')
  })

  it.each([false, true])('rolls back a storage failure without restoring over a peer (peer=%s)', peer => {
    publishSession(jwt(1), fakeUser, 'A', 10)
    const before = readSession()
    const write = localStorage.setItem.bind(localStorage)
    let fail = true
    const spy = vi.spyOn(localStorage, 'setItem').mockImplementation(function (this: Storage, key, val) {
      if (key === 'refresh_token' && fail) {
        fail = false
        if (peer) publishSession(jwt(2), fakeAdminUser, 'B', 20)
        throw new Error('storage quota')
      }
      return write(key, val)
    })
    try {
      expect(() => publishSession(jwt(3), { id: 3 }, 'C', 30)).toThrow('storage quota')
      if (peer) expect(readSession()).toMatchObject({ valid: true, owner: 2, token: jwt(2) })
      else expect(readSession()).toEqual(before)
      expect(localStorage.getItem('refresh_token')).toBe(peer ? 'B' : 'A')
      expect(localStorage.getItem('token_expires_at')).toBe(peer ? '20' : '10')
    } finally { spy.mockRestore() }
  })

  // --- login ---
  it('queues the tutorial only after successful registration', async () => {
    const store = useAuthStore()
    mockRegister.mockRejectedValueOnce(new Error('registration failed'))
    await expect(store.register({ email: 'new@example.com', password: 'example-password' })).rejects.toThrow()
    expect(useTutorialWelcomeStore().pendingUserId).toBeNull()
    mockRegister.mockResolvedValueOnce(fakeAuthResponse)
    await store.register({ email: 'new@example.com', password: 'example-password' })
    expect(useTutorialWelcomeStore().pendingUserId).toBe(fakeUser.id)
  })

  it('does not prompt an existing user on ordinary login', async () => {
    mockLogin.mockResolvedValue(fakeAuthResponse)
    await useAuthStore().login({ email: 'test@example.com', password: 'example-password' })
    expect(useTutorialWelcomeStore().pendingUserId).toBeNull()
  })

  describe('login', () => {
    it('成功登录后设置 token 和 user', async () => {
      mockLogin.mockResolvedValue(fakeAuthResponse)
      const store = useAuthStore()

      await store.login({ email: 'test@example.com', password: '123456' })

      expect(store.token).toBe('test-token-123')
      expect(store.user).toEqual(fakeUser)
      expect(store.isAuthenticated).toBe(true)
      expect(localStorage.getItem('auth_token')).toBe('test-token-123')
      expect(localStorage.getItem('auth_user')).toBe(JSON.stringify(fakeUser))
    })

    it('登录失败时清除状态并抛出错误', async () => {
      mockLogin.mockRejectedValue(new Error('Invalid credentials'))
      const store = useAuthStore()

      await expect(store.login({ email: 'test@example.com', password: 'wrong' })).rejects.toThrow(
        'Invalid credentials'
      )

      expect(store.token).toBeNull()
      expect(store.user).toBeNull()
      expect(store.isAuthenticated).toBe(false)
    })

    it('需要 2FA 时返回响应但不设置认证状态', async () => {
      const twoFAResponse = { requires_2fa: true, temp_token: 'temp-123' }
      mockLogin.mockResolvedValue(twoFAResponse)
      const store = useAuthStore()

      const result = await store.login({ email: 'test@example.com', password: '123456' })

      expect(result).toEqual(twoFAResponse)
      expect(store.token).toBeNull()
      expect(store.isAuthenticated).toBe(false)
    })
  })

  // --- login2FA ---

  describe('login2FA', () => {
    it('2FA 验证成功后设置认证状态', async () => {
      mockLogin2FA.mockResolvedValue(fakeAuthResponse)
      const store = useAuthStore()

      const user = await store.login2FA('temp-123', '654321')

      expect(store.token).toBe('test-token-123')
      expect(store.user).toEqual(fakeUser)
      expect(user).toEqual(fakeUser)
      expect(mockLogin2FA).toHaveBeenCalledWith({
        temp_token: 'temp-123',
        totp_code: '654321',
      })
    })

    it('2FA 验证失败时清除状态并抛出错误', async () => {
      mockLogin2FA.mockRejectedValue(new Error('Invalid TOTP'))
      const store = useAuthStore()

      await expect(store.login2FA('temp-123', '000000')).rejects.toThrow('Invalid TOTP')
      expect(store.token).toBeNull()
      expect(store.isAuthenticated).toBe(false)
    })
  })

  // --- logout ---

  describe('logout', () => {
    it('注销后清除所有状态和 localStorage', async () => {
      mockLogin.mockResolvedValue(fakeAuthResponse)
      mockLogout.mockResolvedValue(undefined)
      const store = useAuthStore()

      // 先登录
      await store.login({ email: 'test@example.com', password: '123456' })
      expect(store.isAuthenticated).toBe(true)

      // 注销
      await store.logout()

      expect(store.token).toBeNull()
      expect(store.user).toBeNull()
      expect(store.isAuthenticated).toBe(false)
      expect(localStorage.getItem('auth_token')).toBeNull()
      expect(localStorage.getItem('auth_user')).toBeNull()
      expect(localStorage.getItem('refresh_token')).toBeNull()
      expect(localStorage.getItem('token_expires_at')).toBeNull()
    })
  })

  // --- checkAuth ---

  describe('checkAuth', () => {
    it('从 localStorage 恢复持久化状态', () => {
      localStorage.setItem('auth_token', 'saved-token')
      localStorage.setItem('auth_user', JSON.stringify(fakeUser))

      // Mock refreshUser (getCurrentUser) 防止后台刷新报错
      mockGetCurrentUser.mockResolvedValue({ data: fakeUser })

      const store = useAuthStore()
      store.checkAuth()

      expect(store.token).toBe('saved-token')
      expect(store.user).toEqual(fakeUser)
      expect(store.isAuthenticated).toBe(true)
    })

    it('localStorage 无数据时保持未认证状态', () => {
      const store = useAuthStore()
      store.checkAuth()

      expect(store.token).toBeNull()
      expect(store.user).toBeNull()
      expect(store.isAuthenticated).toBe(false)
    })

    it('localStorage 中用户数据损坏时清除状态', () => {
      localStorage.setItem('auth_token', 'saved-token')
      localStorage.setItem('auth_user', 'invalid-json{{{')

      const store = useAuthStore()
      store.checkAuth()

      expect(store.token).toBeNull()
      expect(store.user).toBeNull()
      expect(localStorage.getItem('auth_token')).toBeNull()
    })

    it('恢复 refresh token 和过期时间', () => {
      const futureTs = String(Date.now() + 3600_000)
      localStorage.setItem('auth_token', 'saved-token')
      localStorage.setItem('auth_user', JSON.stringify(fakeUser))
      localStorage.setItem('refresh_token', 'saved-refresh')
      localStorage.setItem('token_expires_at', futureTs)

      mockGetCurrentUser.mockResolvedValue({ data: fakeUser })

      const store = useAuthStore()
      store.checkAuth()

      expect(store.isAuthenticated).toBe(true)
    })

    it('恢复持久化 pending auth session', () => {
      localStorage.setItem(
        'pending_auth_session',
        JSON.stringify({
          token: 'pending-token',
          token_field: 'pending_auth_token',
          provider: 'wechat',
          redirect: '/profile',
        })
      )

      const store = useAuthStore()
      store.checkAuth()

      expect(store.hasPendingAuthSession).toBe(true)
      expect(store.pendingAuthSession).toEqual({
        token: 'pending-token',
        token_field: 'pending_auth_token',
        provider: 'wechat',
        redirect: '/profile',
      })
    })
  })

  describe('pending auth session', () => {
    it('persists and clears pending auth session state', () => {
      const store = useAuthStore()

      store.setPendingAuthSession({
        token: 'pending-token',
        token_field: 'pending_auth_token',
        provider: 'wechat',
        redirect: '/profile',
      })

      expect(store.hasPendingAuthSession).toBe(true)
      expect(JSON.parse(localStorage.getItem('pending_auth_session') || 'null')).toEqual({
        token: 'pending-token',
        token_field: 'pending_auth_token',
        provider: 'wechat',
        redirect: '/profile',
      })

      store.clearPendingAuthSession()

      expect(store.hasPendingAuthSession).toBe(false)
      expect(localStorage.getItem('pending_auth_session')).toBeNull()
    })

    it('restores a persisted pending oauth session without requiring a token value', () => {
      const firstStore = useAuthStore()

      firstStore.setPendingAuthSession({
        token: '',
        token_field: 'pending_oauth_token',
        provider: 'oidc',
        redirect: '/welcome',
        adoption_required: true,
        suggested_display_name: 'OIDC Nick'
      })

      setActivePinia(createPinia())
      const restoredStore = useAuthStore()
      restoredStore.checkAuth()

      expect(restoredStore.isAuthenticated).toBe(false)
      expect(restoredStore.hasPendingAuthSession).toBe(true)
      expect(restoredStore.pendingAuthSession).toEqual({
        token: '',
        token_field: 'pending_oauth_token',
        provider: 'oidc',
        redirect: '/welcome',
        adoption_required: true,
        suggested_display_name: 'OIDC Nick',
        suggested_avatar_url: undefined
      })
    })

    it('preserves pending auth session when registration fails', async () => {
      const store = useAuthStore()
      store.setPendingAuthSession({
        token: 'pending-token',
        token_field: 'pending_auth_token',
        provider: 'oidc',
        redirect: '/register',
      })
      mockRegister.mockRejectedValue(new Error('Register failed'))

      await expect(
        store.register({ email: 'user@example.com', password: 'secret-123' })
      ).rejects.toThrow('Register failed')

      expect(store.hasPendingAuthSession).toBe(true)
      expect(store.pendingAuthSession).toEqual({
        token: 'pending-token',
        token_field: 'pending_auth_token',
        provider: 'oidc',
        redirect: '/register',
      })
    })
  })

  // --- isAdmin ---

  describe('isAdmin', () => {
    it('管理员用户返回 true', async () => {
      const adminResponse = { ...fakeAuthResponse, user: { ...fakeAdminUser } }
      mockLogin.mockResolvedValue(adminResponse)
      const store = useAuthStore()

      await store.login({ email: 'admin@example.com', password: '123456' })

      expect(store.isAdmin).toBe(true)
    })

    it('普通用户返回 false', async () => {
      mockLogin.mockResolvedValue(fakeAuthResponse)
      const store = useAuthStore()

      await store.login({ email: 'test@example.com', password: '123456' })

      expect(store.isAdmin).toBe(false)
    })

    it('未登录时返回 false', () => {
      const store = useAuthStore()
      expect(store.isAdmin).toBe(false)
    })
  })

  it.each([200, 401])('keeps anonymous OAuth candidates private and rejects stale /me %s', async status => {
    const store = useAuthStore()
    store.checkAuth()
    if (status === 401) mockGetCurrentUser.mockRejectedValueOnce({ status })
    else mockGetCurrentUser.mockResolvedValueOnce({ data: fakeUser })
    const candidate = store.setToken('candidate', { refresh_token: 'candidate-refresh' })
    expect(mockGetCurrentUser).toHaveBeenCalledWith('candidate')
    expect(localStorage.getItem('auth_token')).toBeNull()
    expect(localStorage.getItem('refresh_token')).toBeNull()
    localStorage.setItem('auth_token', 'B')
    localStorage.setItem('refresh_token', 'B-refresh')
    localStorage.setItem('auth_user', JSON.stringify(fakeAdminUser))
    await expect(candidate).rejects.toBeDefined()
    expect(localStorage.getItem('auth_user')).toBe(JSON.stringify(fakeAdminUser))
    expect(localStorage.getItem('auth_token')).toBe('B')
    expect(localStorage.getItem('refresh_token')).toBe('B-refresh')
    expect(store.user).toBeNull()
  })

  it('publishes OAuth only after verification and never inherits the previous refresh token', async () => {
    const store = useAuthStore()
    mockLogin.mockResolvedValue(fakeAuthResponse)
    await store.login({ email: fakeUser.email, password: 'local' })
    mockGetCurrentUser.mockResolvedValueOnce({ data: fakeAdminUser })
    const pending = store.setToken('oauth-B')
    expect(localStorage.getItem('auth_token')).toBe(fakeAuthResponse.access_token)
    expect(localStorage.getItem('refresh_token')).toBe(fakeAuthResponse.refresh_token)
    await pending
    expect(store.user?.id).toBe(fakeAdminUser.id)
    expect(localStorage.getItem('auth_token')).toBe('oauth-B')
    expect(localStorage.getItem('refresh_token')).toBeNull()
    expect(localStorage.getItem('token_expires_at')).toBeNull()
  })

  it('discards the old shell on the 60s check even without storage or focus events', async () => {
    const store = useAuthStore()
    mockLogin.mockResolvedValue(fakeAuthResponse)
    await store.login({ email: fakeUser.email, password: 'local' })
    localStorage.setItem('auth_token', 'B')
    localStorage.setItem('auth_user', JSON.stringify(fakeAdminUser))
    await vi.advanceTimersByTimeAsync(120_000)
    expect(store.sessionChanged).toBe(true)
    expect(store.user).toBeNull()
    expect(mockGetCurrentUser).not.toHaveBeenCalled()
    await store.logout()
    expect(mockLogout).not.toHaveBeenCalled()
    expect(localStorage.getItem('auth_token')).toBe('B')
  })

  it('does not clear a peer login on a late logout', async () => {
    const store = useAuthStore()
    mockLogin.mockResolvedValue(fakeAuthResponse)
    await store.login({ email: fakeUser.email, password: 'local' })
    const pending = store.logout()
    localStorage.setItem('auth_token', 'B')
    localStorage.setItem('auth_user', JSON.stringify(fakeAdminUser))
    await pending
    expect(store.user).toBeNull()
    expect(localStorage.getItem('auth_token')).toBe('B')
  })

  // --- refreshUser ---

  describe('refreshUser', () => {
    it.each([200, 401])('换号后迟到的资料响应不会改写新会话（%s）', async (status) => {
      const store = useAuthStore()
      mockLogin.mockResolvedValue(fakeAuthResponse)
      await store.login({ email: fakeUser.email, password: 'example-password' })
      if (status === 401) mockGetCurrentUser.mockRejectedValueOnce({ status })
      else mockGetCurrentUser.mockResolvedValueOnce({ data: { ...fakeUser, balance: 999 } })

      const pending = store.refreshUser()
      localStorage.setItem('auth_token', 'b-access')
      localStorage.setItem('refresh_token', 'b-refresh')
      localStorage.setItem('auth_user', JSON.stringify(fakeAdminUser))
      await expect(pending).rejects.toBeDefined()
      expect(store.user?.balance).not.toBe(999)
      expect(localStorage.getItem('auth_user')).toBe(JSON.stringify(fakeAdminUser))
      expect(localStorage.getItem('auth_token')).toBe('b-access')
      expect(localStorage.getItem('refresh_token')).toBe('b-refresh')
    })

    it('仅丢弃当前页身份和刷新计时器，迟到的余额也不能恢复身份', async () => {
      mockLogin.mockResolvedValue(fakeAuthResponse)
      const store = useAuthStore()
      await store.login({ email: fakeUser.email, password: 'example-password' })
      mockGetCurrentUser.mockResolvedValueOnce({ data: fakeUser })
      const pending = store.refreshUser()
      store.discardTabSession()
      await expect(pending).rejects.toThrow('session changed')
      await vi.advanceTimersByTimeAsync(3600_000)
      expect(store.isAuthenticated).toBe(false)
      expect(store.user).toBeNull()
      expect(store.token).toBeNull()
      expect(mockGetCurrentUser).toHaveBeenCalledTimes(1)
      expect(mockRefreshToken).not.toHaveBeenCalled()
      expect(mockLogout).not.toHaveBeenCalled()
      expect(localStorage.getItem('auth_token')).toBe(fakeAuthResponse.access_token)
    })

    it('刷新用户数据并更新 localStorage', async () => {
      mockLogin.mockResolvedValue(fakeAuthResponse)
      const store = useAuthStore()
      await store.login({ email: 'test@example.com', password: '123456' })

      const updatedUser = { ...fakeUser, username: 'updated-name' }
      mockGetCurrentUser.mockResolvedValue({ data: updatedUser })

      const result = await store.refreshUser()

      expect(result).toEqual(updatedUser)
      expect(store.user).toEqual(updatedUser)
      expect(JSON.parse(localStorage.getItem('auth_user')!)).toEqual(updatedUser)
    })

    it('未认证时抛出错误', async () => {
      const store = useAuthStore()
      await expect(store.refreshUser()).rejects.toThrow('Not authenticated')
    })
  })

  // --- isSimpleMode ---

  describe('isSimpleMode', () => {
    it('run_mode 为 simple 时返回 true', async () => {
      const simpleResponse = {
        ...fakeAuthResponse,
        user: { ...fakeUser, run_mode: 'simple' as const },
      }
      mockLogin.mockResolvedValue(simpleResponse)
      const store = useAuthStore()

      await store.login({ email: 'test@example.com', password: '123456' })

      expect(store.isSimpleMode).toBe(true)
    })

    it('默认为 standard 模式', () => {
      const store = useAuthStore()
      expect(store.isSimpleMode).toBe(false)
    })
  })
})
