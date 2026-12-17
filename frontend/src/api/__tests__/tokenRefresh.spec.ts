import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import axios from 'axios'

vi.mock('axios', () => ({
  default: {
    post: vi.fn()
  }
}))

const mockedPost = vi.mocked(axios.post)

function seedSession(overrides: Partial<Record<string, string>> = {}): void {
  localStorage.setItem('auth_token', overrides.auth_token || 'old-access')
  localStorage.setItem('refresh_token', overrides.refresh_token || 'old-refresh')
  localStorage.setItem('token_expires_at', overrides.token_expires_at || String(Date.now() - 1))
  localStorage.setItem('auth_user', JSON.stringify({ id: 7, email: 'admin@example.com' }))
}

function refreshedResponse() {
  return {
    data: {
      code: 0,
      message: 'ok',
      data: {
        access_token: 'new-access',
        refresh_token: 'new-refresh',
        expires_in: 3600,
        token_type: 'Bearer'
      }
    }
  }
}

describe('refreshAuthTokens', () => {
  beforeEach(() => {
    localStorage.clear()
    mockedPost.mockReset()
    vi.resetModules()
    Object.defineProperty(navigator, 'locks', {
      configurable: true,
      value: undefined
    })
  })

  afterEach(() => {
    vi.useRealTimers()
  })

  it.each([false, true])('joins this document’s rotation if Web Locks are unavailable (denied=%s)', async denied => {
    seedSession()
    const { refreshAuthTokens, withLogoutLock, isSigningOut } = await import('@/api/tokenRefresh')
    const { readSession } = await import('@/api/session')
    const { key } = readSession()
    let finish!: (response: ReturnType<typeof refreshedResponse>) => void
    mockedPost.mockImplementationOnce(() => new Promise(resolve => { finish = resolve }))
    const rotation = refreshAuthTokens()
    if (denied) Object.defineProperty(navigator, 'locks', {
      configurable: true,
      value: { request: () => Promise.reject(new Error('permission denied')) }
    })
    const logout = vi.fn(async () => readSession().refreshToken === 'new-refresh')
    const pending = withLogoutLock(key, logout)
    await expect(refreshAuthTokens()).rejects.toThrow('Sign-out in progress')
    expect(logout).not.toHaveBeenCalled()
    finish(refreshedResponse())
    await rotation
    await expect(pending).resolves.toBe(true)
    expect(logout).toHaveBeenCalledTimes(1)
    expect(isSigningOut(key)).toBe(false)
  })

  it('does not replay a failed logout callback after acquiring the shared lock', async () => {
    const { withLogoutLock, isSigningOut } = await import('@/api/tokenRefresh')
    const request = vi.fn((_name: string, run: () => Promise<boolean>) => run())
    Object.defineProperty(navigator, 'locks', { configurable: true, value: { request } })
    const logout = vi.fn(async () => { throw new Error('storage blocked') })
    await expect(withLogoutLock('login', logout)).rejects.toThrow('storage blocked')
    expect(request).toHaveBeenCalledWith('sub2api-auth-token-refresh', expect.any(Function))
    expect(logout).toHaveBeenCalledTimes(1)
    expect(isSigningOut('login')).toBe(false)
  })

  it('shares one refresh request between concurrent callers in the same document', async () => {
    seedSession()
    let resolveRequest!: (value: ReturnType<typeof refreshedResponse>) => void
    mockedPost.mockImplementationOnce(
      () => new Promise((resolve) => {
        resolveRequest = resolve
      })
    )
    const { refreshAuthTokens } = await import('@/api/tokenRefresh')

    const first = refreshAuthTokens({ failedAccessToken: 'old-access' })
    const second = refreshAuthTokens({ failedAccessToken: 'old-access' })

    expect(mockedPost).toHaveBeenCalledTimes(1)
    resolveRequest(refreshedResponse())

    await expect(first).resolves.toMatchObject({ access_token: 'new-access' })
    await expect(second).resolves.toMatchObject({ refresh_token: 'new-refresh' })
    expect(localStorage.getItem('refresh_token')).toBe('new-refresh')
  })

  it.each([7, 8])('isolates a new login generation from a pending failed refresh (next user %s)', async id => {
    seedSession()
    let rejectOld!: (reason: Error) => void
    mockedPost.mockImplementationOnce(() => new Promise((_, reject) => { rejectOld = reject }))
      .mockResolvedValueOnce(refreshedResponse())
    const { refreshAuthTokens } = await import('@/api/tokenRefresh')
    const { publishSession } = await import('@/api/session')
    const old = refreshAuthTokens()
    publishSession('next-access', { id }, 'next-refresh')
    const fresh = refreshAuthTokens()
    expect(mockedPost).toHaveBeenCalledTimes(2)
    await expect(fresh).resolves.toMatchObject({ access_token: 'new-access' })
    rejectOld(new Error('first failed'))
    await expect(old).rejects.toThrow('first failed')
    expect(localStorage.getItem('auth_token')).toBe('new-access')
    expect(localStorage.getItem('refresh_token')).toBe('new-refresh')
  })

  it('adopts tokens refreshed by another tab after acquiring the Web Lock', async () => {
    seedSession()
    const request = vi.fn(async (_name: string, callback: () => Promise<unknown>) => {
      localStorage.setItem('auth_token', 'peer-access')
      localStorage.setItem('token_expires_at', String(Date.now() + 3600_000))
      localStorage.setItem('refresh_token', 'peer-refresh')
      return callback()
    })
    Object.defineProperty(navigator, 'locks', {
      configurable: true,
      value: { request }
    })
    const { refreshAuthTokens } = await import('@/api/tokenRefresh')

    const result = await refreshAuthTokens({ failedAccessToken: 'old-access' })

    expect(request).toHaveBeenCalledWith('sub2api-auth-token-refresh', expect.any(Function))
    expect(request).toHaveBeenCalledTimes(1)
    expect(mockedPost).not.toHaveBeenCalled()
    expect(result).toMatchObject({
      access_token: 'peer-access',
      refresh_token: 'peer-refresh'
    })
  })

  it.each([false, true])('rechecks generation and adopts only a same-session rotation after a slow legacy lock (relogin=%s)', async relogin => {
    vi.useFakeTimers()
    seedSession()
    const { publishSession } = await import('@/api/session')
    const { refreshAuthTokens } = await import('@/api/tokenRefresh')
    const request = vi.fn(async (name: string, callback: () => Promise<unknown>) => {
      expect(name).toBe('sub2api-auth-token-refresh')
      await new Promise(resolve => setTimeout(resolve, 1500))
      if (relogin) publishSession('new-owner', { id: 8 }, 'next', Date.now() + 3600000)
      else seedSession({ auth_token: 'peer', refresh_token: 'rotated', token_expires_at: String(Date.now() + 3600000) })
      return callback()
    })
    Object.defineProperty(navigator, 'locks', { configurable: true, value: { request } })
    const pending = refreshAuthTokens()
    const result = relogin ? expect(pending).rejects.toThrow('Session changed') : expect(pending).resolves.toMatchObject({ refresh_token: 'rotated' })
    await vi.advanceTimersByTimeAsync(1500)
    await result
    expect(mockedPost).not.toHaveBeenCalled()
  })

  it('adopts a legacy rotation if storage arrives one task after the lock', async () => {
    vi.useFakeTimers()
    seedSession()
    const request = vi.fn(async (_name: string, callback: () => Promise<unknown>) => {
      window.setTimeout(() => seedSession({
        auth_token: 'peer', refresh_token: 'rotated', token_expires_at: String(Date.now() + 3600000)
      }), 5)
      return callback()
    })
    Object.defineProperty(navigator, 'locks', { configurable: true, value: { request } })
    const { refreshAuthTokens } = await import('@/api/tokenRefresh')
    const pending = refreshAuthTokens()
    await vi.advanceTimersByTimeAsync(25)
    await expect(pending).resolves.toMatchObject({ refresh_token: 'rotated' })
    expect(mockedPost).not.toHaveBeenCalled()
  })

  it('does not mistake boundary timer jitter for a completed peer refresh', async () => {
    vi.useFakeTimers()
    seedSession({ token_expires_at: String(Date.now() + 120_001) })
    mockedPost.mockResolvedValueOnce(refreshedResponse())
    const request = vi.fn(async (_name: string, callback: () => Promise<unknown>) => callback())
    Object.defineProperty(navigator, 'locks', {
      configurable: true,
      value: { request }
    })
    const { refreshAuthTokens } = await import('@/api/tokenRefresh')

    const pending = refreshAuthTokens()
    await vi.advanceTimersByTimeAsync(50)
    await expect(pending).resolves.toMatchObject({ access_token: 'new-access' })

    expect(request).toHaveBeenCalledTimes(1)
    expect(mockedPost).toHaveBeenCalledTimes(1)
  })

  it('recovers when a peer publishes the rotated token just after this request fails', async () => {
    seedSession()
    mockedPost.mockRejectedValueOnce(new Error('refresh token already used'))
    const { refreshAuthTokens } = await import('@/api/tokenRefresh')

    window.setTimeout(() => {
      localStorage.setItem('auth_token', 'peer-access')
      localStorage.setItem('token_expires_at', String(Date.now() + 3600_000))
      localStorage.setItem('refresh_token', 'peer-refresh')
    }, 10)

    await expect(
      refreshAuthTokens({ failedAccessToken: 'old-access' })
    ).resolves.toMatchObject({
      access_token: 'peer-access',
      refresh_token: 'peer-refresh'
    })
  })

  it('waits for a slow peer after losing a refresh-token race without Web Locks', async () => {
    vi.useFakeTimers()
    seedSession()
    let resolveWinningRequest!: (value: ReturnType<typeof refreshedResponse>) => void
    mockedPost.mockImplementationOnce(
      () => new Promise((resolve) => {
        resolveWinningRequest = resolve
      })
    )
    const firstTab = await import('@/api/tokenRefresh')
    vi.resetModules()
    const secondTab = await import('@/api/tokenRefresh')

    const winner = firstTab.refreshAuthTokens({ failedAccessToken: 'old-access' })
    mockedPost.mockRejectedValueOnce({ response: { status: 401 } })
    const loser = secondTab.refreshAuthTokens({ failedAccessToken: 'old-access' })

    window.setTimeout(() => resolveWinningRequest(refreshedResponse()), 1_500)
    await vi.advanceTimersByTimeAsync(1_600)

    await expect(winner).resolves.toMatchObject({ access_token: 'new-access' })
    await expect(loser).resolves.toMatchObject({ refresh_token: 'new-refresh' })
    expect(mockedPost).toHaveBeenCalledTimes(2)
    expect(localStorage.getItem('refresh_token')).toBe('new-refresh')
  })

  it('does not adopt a token from a different signed-in user', async () => {
    vi.useFakeTimers()
    seedSession()
    mockedPost.mockRejectedValueOnce(new Error('refresh token already used'))
    const { refreshAuthTokens } = await import('@/api/tokenRefresh')

    window.setTimeout(() => {
      localStorage.setItem('auth_user', JSON.stringify({ id: 8, email: 'other@example.com' }))
      localStorage.setItem('auth_token', 'other-access')
      localStorage.setItem('token_expires_at', String(Date.now() + 3600_000))
      localStorage.setItem('refresh_token', 'other-refresh')
    }, 10)

    const rejection = expect(
      refreshAuthTokens({ failedAccessToken: 'old-access' })
    ).rejects.toThrow('refresh token already used')
    await vi.advanceTimersByTimeAsync(1_100)
    await rejection
  })

  it('does not restore a session that was logged out while refresh was in flight', async () => {
    vi.useFakeTimers()
    seedSession()
    let resolveRequest!: (value: ReturnType<typeof refreshedResponse>) => void
    mockedPost.mockImplementationOnce(
      () => new Promise((resolve) => {
        resolveRequest = resolve
      })
    )
    const { refreshAuthTokens } = await import('@/api/tokenRefresh')

    const pending = refreshAuthTokens({ failedAccessToken: 'old-access' })
    localStorage.clear()
    resolveRequest(refreshedResponse())

    const rejection = expect(pending).rejects.toThrow('Session changed during token refresh')
    await vi.advanceTimersByTimeAsync(1_100)
    await rejection
    expect(localStorage.getItem('auth_token')).toBeNull()
    expect(localStorage.getItem('refresh_token')).toBeNull()
  })
})
