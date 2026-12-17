/**
 * Authentication Store
 * Manages user authentication state, login/logout, token refresh, and token persistence
 */

import { defineStore } from 'pinia'
import { ref, computed, readonly, nextTick } from 'vue'
import { authAPI, isTotp2FARequired, passkeyAPI, type LoginResponse } from '@/api'
import { bindSessionGuard, coldStartRecovery, publishSession, readSession, rememberedSignout, rememberSignout, removeSession, sameLogoutSession, type CleanupRetry, type SessionSnapshot } from '@/api/session'
import { isSigningOut, withLogoutLock } from '@/api/tokenRefresh'
import { useTutorialWelcomeStore } from '@/features/tutorials/welcomeStore'
import type {
  User,
  LoginRequest,
  RegisterRequest,
  AuthResponse,
  ActionCaptchaRequestProof
} from '@/types'

const AUTH_USER_KEY = 'auth_user'
const TOKEN_EXPIRES_AT_KEY = 'token_expires_at' // 存储过期时间戳而非有效期
const PENDING_AUTH_SESSION_KEY = 'pending_auth_session'
const AUTO_REFRESH_INTERVAL = 60 * 1000 // 60 seconds for user data refresh
const TOKEN_REFRESH_BUFFER = 120 * 1000 // 120 seconds before expiry to refresh token

type PendingAuthTokenField = 'pending_auth_token' | 'pending_oauth_token'

interface PendingAuthSessionSummary {
  token: string
  token_field: PendingAuthTokenField
  provider: string
  redirect?: string
  adoption_required?: boolean
  suggested_display_name?: string
  suggested_avatar_url?: string
}

function normalizePendingAuthTokenField(value: unknown): PendingAuthTokenField {
  return value === 'pending_oauth_token' ? 'pending_oauth_token' : 'pending_auth_token'
}

function getPersistedPendingAuthSession(): PendingAuthSessionSummary | null {
  const raw = localStorage.getItem(PENDING_AUTH_SESSION_KEY)
  if (!raw) {
    return null
  }

  try {
    const parsed = JSON.parse(raw) as Partial<PendingAuthSessionSummary> | null
    const provider = typeof parsed?.provider === 'string' ? parsed.provider.trim() : ''
    if (!provider) {
      localStorage.removeItem(PENDING_AUTH_SESSION_KEY)
      return null
    }
    return {
      token: typeof parsed?.token === 'string' ? parsed.token : '',
      token_field: normalizePendingAuthTokenField(parsed?.token_field),
      provider,
      redirect: typeof parsed?.redirect === 'string' ? parsed.redirect : undefined,
      adoption_required: typeof parsed?.adoption_required === 'boolean' ? parsed.adoption_required : undefined,
      suggested_display_name: typeof parsed?.suggested_display_name === 'string' ? parsed.suggested_display_name : undefined,
      suggested_avatar_url: typeof parsed?.suggested_avatar_url === 'string' ? parsed.suggested_avatar_url : undefined
    }
  } catch {
    localStorage.removeItem(PENDING_AUTH_SESSION_KEY)
    return null
  }
}

function persistPendingAuthSession(session: PendingAuthSessionSummary): void {
  localStorage.setItem(PENDING_AUTH_SESSION_KEY, JSON.stringify(session))
}

function clearPendingAuthSessionStorage(): void {
  localStorage.removeItem(PENDING_AUTH_SESSION_KEY)
}

export const useAuthStore = defineStore('auth', () => {
  // ==================== State ====================

  const user = ref<User | null>(null)
  const token = ref<string | null>(null)
  const refreshTokenValue = ref<string | null>(null)
  const tokenExpiresAt = ref<number | null>(null) // 过期时间戳（毫秒）
  const runMode = ref<'standard' | 'simple'>('standard')
  const pendingAuthSession = ref<PendingAuthSessionSummary | null>(null)
  let refreshIntervalId: ReturnType<typeof setInterval> | null = null
  let tokenRefreshTimeoutId: ReturnType<typeof setTimeout> | null = null

  const sessionChanged = ref(false)
  let tabKey = readSession().key
  let attempt = 0
  let recoverSnapshot: ReturnType<typeof coldStartRecovery>
  const invalidStartup = ref(false)
  const cleanupFailed = ref(false)
  let retryCleanup: CleanupRetry | undefined

  // Invalidate the entire shell, including teleports, without logging out a newer session.
  function checkSession(session = readSession()): boolean {
    if (sessionChanged.value) return false
    if (session.valid && session.key === tabKey && (!user.value || user.value.id === session.owner)) return true
    sessionChanged.value = true
    discardTabSession()
    return false
  }

  function blockCleanup(retry: CleanupRetry, notify: boolean) {
    retryCleanup = retry
    cleanupFailed.value = true
    sessionChanged.value = true
    discardTabSession()
    const current = readSession()
    if (current.valid && current.sid && current.key === tabKey) rememberSignout(tabKey, notify)
  }

  function receiveSignout(key: unknown) {
    if (!key || key !== tabKey || cleanupFailed.value) return
    const original = readSession()
    if (!original.valid || !original.sid || original.key !== key) return
    blockCleanup(() => {
      if (removeSession(original, true)) return 'cleared'
      const latest = readSession()
      if (latest.valid && !latest.token) return 'cleared'
      if (latest.valid && latest.key !== key) return 'replaced'
      return 'incomplete'
    }, false)
  }

  function bindTab() {
    tabKey = readSession().key
    bindSessionGuard(checkSession, retry => blockCleanup(retry, true))
  }

  // A late sign-in must not overwrite a newer attempt or a peer's login, even from anonymous.
  function beginAttempt() {
    if (!checkSession()) throw new Error('Authentication session changed')
    const current = ++attempt
    return () => {
      if (current !== attempt || !checkSession()) throw new Error('Authentication session changed')
    }
  }

  // ==================== Computed ====================

  const isAuthenticated = computed(() => {
    return !!token.value && !!user.value
  })

  const isAdmin = computed(() => {
    return user.value?.role === 'admin'
  })

  const isSimpleMode = computed(() => runMode.value === 'simple')
  const hasPendingAuthSession = computed(() => pendingAuthSession.value !== null)

  // ==================== Actions ====================

  /**
   * Initialize auth state from localStorage
   * Call this on app startup to restore session
   * Also starts auto-refresh and immediately fetches latest user data
   */
  function checkAuth(): void {
    if (sessionChanged.value) return
    bindTab()
    receiveSignout(rememberedSignout())
    recoverSnapshot = coldStartRecovery()
    invalidStartup.value = !!recoverSnapshot
    if (!checkSession()) return
    const restored = readSession()
    const savedToken = restored.token
    const savedUser = localStorage.getItem(AUTH_USER_KEY)
    const savedRefreshToken = restored.refreshToken
    const savedExpiresAt = localStorage.getItem(TOKEN_EXPIRES_AT_KEY)
    pendingAuthSession.value = getPersistedPendingAuthSession()

    if (savedToken && savedUser) {
      try {
        token.value = savedToken
        user.value = JSON.parse(savedUser)
        if (!user.value?.id) throw new Error('Invalid session owner')
        if (!checkSession()) return
        refreshTokenValue.value = savedRefreshToken
        tokenExpiresAt.value = savedExpiresAt ? parseInt(savedExpiresAt, 10) : null

        // Immediately refresh user data from backend (async, don't block)
        refreshUser().catch((error) => {
          console.error('Failed to refresh user on init:', error)
        })

        // Start auto-refresh interval for user data
        startAutoRefresh()

        // Start proactive token refresh if we have refresh token and expiry info
        // Note: use !== null to handle case when tokenExpiresAt.value is 0 (expired)
        if (savedRefreshToken && tokenExpiresAt.value !== null) {
          scheduleTokenRefreshAt(tokenExpiresAt.value)
        }
      } catch (error) {
        console.error('Failed to parse saved user data:', error)
        if (readSession().key === tabKey) clearAuth(restored, { preservePendingAuthSession: true })
      }
    }
  }

  async function recoverSession() {
    if (!sessionChanged.value) return
    if (retryCleanup) {
      // If another session won the race, leave it intact and reopen a clean entry.
      if (retryCleanup() === 'incomplete') throw new Error('Sign-out is incomplete')
      return
    }
    await recoverSnapshot?.()
  }

  /**
   * Start auto-refresh interval for user data
   * Refreshes user data every 60 seconds
   */
  function startAutoRefresh(): void {
    // Clear existing interval if any
    stopAutoRefresh()

    refreshIntervalId = setInterval(() => {
      if (token.value) {
        refreshUser().catch((error) => {
          console.error('Auto-refresh user failed:', error)
        })
      }
    }, AUTO_REFRESH_INTERVAL)
  }

  /**
   * Stop auto-refresh interval
   */
  function stopAutoRefresh(): void {
    if (refreshIntervalId) {
      clearInterval(refreshIntervalId)
      refreshIntervalId = null
    }
  }

  /**
   * Schedule proactive token refresh before expiry (based on expiry timestamp)
   * @param expiresAtMs - Token expiry timestamp in milliseconds
   */
  function scheduleTokenRefreshAt(expiresAtMs: number): void {
    // Clear any existing timeout
    if (tokenRefreshTimeoutId) {
      clearTimeout(tokenRefreshTimeoutId)
      tokenRefreshTimeoutId = null
    }

    // Calculate remaining time until refresh (buffer time before expiry)
    const now = Date.now()
    const refreshInMs = Math.max(0, expiresAtMs - now - TOKEN_REFRESH_BUFFER)

    if (refreshInMs <= 0) {
      // Token is about to expire or already expired, refresh immediately
      performTokenRefresh()
      return
    }

    tokenRefreshTimeoutId = setTimeout(() => {
      performTokenRefresh()
    }, refreshInMs)
  }

  /**
   * Schedule proactive token refresh before expiry (based on expires_in seconds)
   * @param expiresInSeconds - Token expiry time in seconds from now
   */
  function scheduleTokenRefresh(expiresInSeconds: number): void {
    const expiresAtMs = Date.now() + expiresInSeconds * 1000
    tokenExpiresAt.value = expiresAtMs
    localStorage.setItem(TOKEN_EXPIRES_AT_KEY, String(expiresAtMs))
    scheduleTokenRefreshAt(expiresAtMs)
  }

  /**
   * Perform the actual token refresh
   */
  async function performTokenRefresh(): Promise<void> {
    const owner = user.value?.id
    const key = tabKey
    if (isSigningOut(key) || !refreshTokenValue.value || !checkSession()) {
      return
    }

    try {
      const response = await authAPI.refreshToken()
      if (isSigningOut(key) || key !== tabKey || owner !== user.value?.id || !checkSession()) return

      // Update state
      token.value = response.access_token
      refreshTokenValue.value = response.refresh_token

      // Schedule next refresh (this also updates tokenExpiresAt and localStorage)
      scheduleTokenRefresh(response.expires_in)
    } catch (error) {
      console.error('Token refresh failed:', error)
      // Don't clear auth here - the interceptor will handle 401 errors
    }
  }

  /**
   * Stop token refresh timeout
   */
  function stopTokenRefresh(): void {
    if (tokenRefreshTimeoutId) {
      clearTimeout(tokenRefreshTimeoutId)
      tokenRefreshTimeoutId = null
    }
  }

  /**
   * User login
   * @param credentials - Login credentials (email and password)
   * @returns Promise resolving to the login response (may require 2FA)
   * @throws Error if login fails
   */
  async function login(credentials: LoginRequest): Promise<LoginResponse> {
    const verify = beginAttempt()
    const response = await authAPI.login(credentials)
    verify()
    if (!isTotp2FARequired(response)) setAuthFromResponse(response)
    return response
  }

  async function login2FA(tempToken: string, totpCode: string): Promise<User> {
    const verify = beginAttempt()
    const response = await authAPI.login2FA({ temp_token: tempToken, totp_code: totpCode })
    verify()
    return setAuthFromResponse(response)
  }

  async function loginWithPasskey(proof?: ActionCaptchaRequestProof): Promise<User> {
    const verify = beginAttempt()
    const response = await passkeyAPI.login(proof)
    verify()
    return setAuthFromResponse(response)
  }

  function setAuthFromResponse(response: AuthResponse): User {
    const { run_mode, ...userData } = response.user
    const expiresAt = response.expires_in ? Date.now() + response.expires_in * 1000 : undefined
    try {
      publishSession(response.access_token, userData, response.refresh_token, expiresAt)
    } catch (error) {
      // OAuth may already have detached the old user before an unsuccessful write.
      if (!user.value && readSession().token) {
        sessionChanged.value = true
        discardTabSession()
      } else checkSession()
      throw error
    }
    bindTab()
    stopTokenRefresh()
    runMode.value = run_mode ?? 'standard'
    token.value = response.access_token
    refreshTokenValue.value = response.refresh_token ?? null
    tokenExpiresAt.value = expiresAt ?? null
    user.value = userData
    clearPendingAuthSession()
    startAutoRefresh()
    if (response.refresh_token && expiresAt) scheduleTokenRefreshAt(expiresAt)
    return userData
  }

  async function register(userData: RegisterRequest): Promise<User> {
    const verify = beginAttempt()
    const response = await authAPI.register(userData)
    verify()
    const registered = setAuthFromResponse(response)
    useTutorialWelcomeStore().queue(response.user)
    return registered
  }

  /** Keep the complete OAuth candidate local until /me confirms its owner. */
  async function setToken(newToken: string, context: Pick<AuthResponse, 'refresh_token' | 'expires_in'> = {}): Promise<User> {
    if (!newToken) throw new Error('Missing access token')
    const verify = beginAttempt()
    const { data } = await authAPI.getCurrentUser(newToken)
    verify()
    if (user.value && user.value.id !== data.id) {
      // Let identity-scoped watchers clear old subscriptions and notifications before rebinding.
      stopAutoRefresh()
      stopTokenRefresh()
      user.value = null
      token.value = null
      await nextTick()
      verify()
    }
    const signedIn = setAuthFromResponse({
      access_token: newToken, refresh_token: context.refresh_token, expires_in: context.expires_in,
      token_type: 'Bearer', user: data
    })
    useTutorialWelcomeStore().queueNewOAuthUser(signedIn)
    return signedIn
  }

  function setPendingAuthSession(session: PendingAuthSessionSummary | null): void {
    pendingAuthSession.value = session

    if (session) {
      persistPendingAuthSession(session)
      return
    }

    clearPendingAuthSessionStorage()
  }

  function clearPendingAuthSession(): void {
    setPendingAuthSession(null)
  }

  /**
   * User logout
   * Clears all authentication state and persisted data
   */
  async function logout(): Promise<boolean> {
    const original = readSession()
    if (!checkSession(original)) return false
    if (isSigningOut(original.key)) return false
    // A legacy tab may replace credentials before the click without changing
    // the generation. Without a family ID require the pair bound to this tab.
    if (!original.sid && (original.token !== token.value || original.refreshToken !== refreshTokenValue.value)) {
      sessionChanged.value = true
      discardTabSession()
      return false
    }
    ++attempt
    stopAutoRefresh()
    stopTokenRefresh()
    const removed = await withLogoutLock(original.key, async () => {
      // A lockless or older peer can rotate between the POST and its response.
      // Retry only a proven successor of this login, never a new login by the same user.
      for (let pass = 0; pass < 2; pass++) {
        const current = readSession()
        if (!checkSession(current) || !sameLogoutSession(original, current)) return false
        try {
          await authAPI.logout(current.refreshToken)
        } catch {
          // Local sign-out must remain available if the server cannot be reached.
        }
        if (!checkSession()) return false
        if (clearAuth(current)) return true
        if (cleanupFailed.value) return false
      }
      return false
    })
    if (!removed && tabKey === original.key) {
      sessionChanged.value = true
      discardTabSession()
    }
    return removed
  }

  /**
   * Refresh current user data
   * Fetches latest user info from the server
   * @returns Promise resolving to the updated user
   * @throws Error if not authenticated or request fails
   */
  async function refreshUser(): Promise<User> {
    if (!token.value || !user.value) {
      throw new Error('Not authenticated')
    }

    const key = tabKey
    const original = readSession()
    const owner = user.value.id
    const changed = () => isSigningOut(key) || key !== tabKey || owner !== user.value?.id || !checkSession()
    if (changed()) throw new Error('Authentication session changed')
    try {
      const response = await authAPI.getCurrentUser()
      if (changed() || response.data.id !== owner) {
        throw new Error('Authentication session changed')
      }
      if (response.data.run_mode) {
        runMode.value = response.data.run_mode
      }
      const { run_mode: _run_mode, ...userData } = response.data
      user.value = userData

      // Update localStorage
      localStorage.setItem(AUTH_USER_KEY, JSON.stringify(userData))

      return userData
    } catch (error) {
      // If refresh fails with 401, clear auth state
      if ((error as { status?: number }).status === 401 && owner === user.value?.id) {
        if (!changed()) clearAuth(original, { preservePendingAuthSession: pendingAuthSession.value !== null })
      }
      throw error
    }
  }

  /** Drop this tab's identity and timers without signing out the other tab. */
  function discardTabSession(): void {
    ++attempt
    stopAutoRefresh()
    stopTokenRefresh()

    token.value = null
    refreshTokenValue.value = null
    tokenExpiresAt.value = null
    user.value = null
    pendingAuthSession.value = null
    runMode.value = 'standard'
  }

  function clearAuth(original: SessionSnapshot, options?: { preservePendingAuthSession?: boolean }): boolean {
    try {
      if (!removeSession(original, !options?.preservePendingAuthSession)) return false
    } catch (error) {
      if (cleanupFailed.value) return false
      throw error
    }
    discardTabSession()
    bindTab()

    if (options?.preservePendingAuthSession) {
      pendingAuthSession.value = getPersistedPendingAuthSession()
    }
    return true
  }

  // ==================== Return Store API ====================

  return {
    // State
    user,
    token,
    runMode: readonly(runMode),
    pendingAuthSession: readonly(pendingAuthSession),

    // Computed
    isAuthenticated,
    isAdmin,
    isSimpleMode,
    hasPendingAuthSession,

    // Actions
    login,
    loginWithPasskey,
    login2FA,
    register,
    setToken,
    logout,
    discardTabSession,
    sessionChanged: readonly(sessionChanged),
    invalidStartup: readonly(invalidStartup),
    cleanupFailed: readonly(cleanupFailed),
    recoverSession,
    receiveSignout,
    checkSession,
    checkAuth,
    refreshUser,
    setPendingAuthSession,
    clearPendingAuthSession
  }
})
