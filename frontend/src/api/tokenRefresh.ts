import axios from 'axios'
import type { ApiResponse } from '@/types'
import { readSession, sameTokenFamily, sessionCurrent, tokenMatchesOwner } from './session'
import { getAPIBaseURL } from './url'

const AUTH_TOKEN_KEY = 'auth_token'
const REFRESH_TOKEN_KEY = 'refresh_token'
const TOKEN_EXPIRES_AT_KEY = 'token_expires_at'
const TOKEN_REFRESH_LOCK_NAME = 'sub2api-auth-token-refresh'
const TOKEN_REFRESH_TIMEOUT_MS = 30_000
const PEER_REFRESH_WAIT_MS = 1_000
const PEER_REFRESH_GRACE_MS = 1_000
const PEER_REFRESH_POLL_MS = 25

export interface RefreshTokenResponse {
  access_token: string
  refresh_token: string
  expires_in: number
  token_type: string
}

export interface RefreshAuthTokensOptions {
  /** Access token attached to the request that received a 401 response. */
  failedAccessToken?: string | null
}

interface AuthSnapshot {
  accessToken: string | null
  refreshToken: string
  expiresAt: number
  key: string
  userID: number | null
}

const inFlight = new Map<string, Promise<RefreshTokenResponse>>()

const signingOut = new Set<string>()

export function isSigningOut(key: string) {
  return signingOut.has(key)
}

// Serialize explicit sign-out behind rotation, including refreshes in legacy tabs.
// Without Web Locks we can still join this document's current rotation.
export async function withLogoutLock(key: string, logout: () => Promise<boolean>): Promise<boolean> {
  if (signingOut.has(key)) return false
  signingOut.add(key)
  try {
    let acquired = false
    try {
      if (typeof navigator !== 'undefined' && navigator.locks) {
        return await navigator.locks.request(TOKEN_REFRESH_LOCK_NAME, async () => {
          acquired = true
          await new Promise(resolve => window.setTimeout(resolve, PEER_REFRESH_POLL_MS))
          return logout()
        })
      }
    } catch (error) {
      // Some restricted contexts expose locks but deny the request. Only
      // fall back before entering the critical section, never replay its work.
      if (acquired) throw error
    }
    const pending = inFlight.get(key)
    if (pending) await pending.catch(() => undefined)
    return await logout()
  } finally {
    signingOut.delete(key)
  }
}

function readAuthSnapshot(): AuthSnapshot {
  const refreshToken = localStorage.getItem(REFRESH_TOKEN_KEY)
  const session = readSession()
  if (!sessionCurrent(session)) throw new Error('Session changed during token refresh')
  if (!refreshToken) {
    throw new Error('No refresh token available')
  }

  return {
    accessToken: session.token,
    refreshToken,
    expiresAt: Number(localStorage.getItem(TOKEN_EXPIRES_AT_KEY)),
    userID: session.owner,
    key: session.key
  }
}

function sameSession(snapshot: AuthSnapshot): boolean {
  const session = readSession()
  return session.key === snapshot.key && sessionCurrent(session)
}

function readStoredTokenPair(snapshot: AuthSnapshot): RefreshTokenResponse | null {
  const accessToken = localStorage.getItem(AUTH_TOKEN_KEY)
  const refreshToken = localStorage.getItem(REFRESH_TOKEN_KEY)
  const expiresAt = Number(localStorage.getItem(TOKEN_EXPIRES_AT_KEY))

  if (
    !accessToken ||
    !refreshToken ||
    !Number.isFinite(expiresAt) ||
    expiresAt <= Date.now() ||
    !sameSession(snapshot)
  ) {
    return null
  }

  return {
    access_token: accessToken,
    refresh_token: refreshToken,
    expires_in: Math.max(1, Math.ceil((expiresAt - Date.now()) / 1000)),
    token_type: 'Bearer'
  }
}

function readPeerRefreshResult(
  snapshot: AuthSnapshot,
  failedAccessToken?: string | null
): RefreshTokenResponse | null {
  const storedPair = readStoredTokenPair(snapshot)
  if (!storedPair) {
    return null
  }

  if (storedPair.refresh_token !== snapshot.refreshToken) {
    return storedPair
  }

  if (
    failedAccessToken &&
    snapshot.accessToken !== failedAccessToken &&
    storedPair.access_token === snapshot.accessToken
  ) {
    return storedPair
  }

  return null
}

async function waitForPeerRefresh(
  snapshot: AuthSnapshot,
  failedAccessToken?: string | null,
  deadline = Date.now() + PEER_REFRESH_WAIT_MS
): Promise<RefreshTokenResponse | null> {
  while (sameSession(snapshot) && Date.now() < deadline) {
    const peerResult = readPeerRefreshResult(snapshot, failedAccessToken)
    if (peerResult) {
      return peerResult
    }
    await new Promise((resolve) => window.setTimeout(resolve, PEER_REFRESH_POLL_MS))
  }

  return readPeerRefreshResult(snapshot, failedAccessToken)
}

function persistTokenPair(tokens: RefreshTokenResponse): void {
  localStorage.setItem(AUTH_TOKEN_KEY, tokens.access_token)
  localStorage.setItem(TOKEN_EXPIRES_AT_KEY, String(Date.now() + tokens.expires_in * 1000))
  // The rotating refresh token is written last so other tabs can treat its change as a commit marker.
  localStorage.setItem(REFRESH_TOKEN_KEY, tokens.refresh_token)
}

async function requestTokenPair(
  snapshot: AuthSnapshot,
  failedAccessToken?: string | null,
  mayHaveUncoordinatedPeer = false
): Promise<RefreshTokenResponse> {
  // If this request loses a one-time-token race, the winning peer can legitimately take as long
  // as our own HTTP timeout to publish its replacement token. Keep the recovery window tied to
  // that timeout instead of an arbitrary short delay.
  const peerRefreshDeadline = Date.now() + TOKEN_REFRESH_TIMEOUT_MS + PEER_REFRESH_GRACE_MS

  try {
    const response = await axios.post<ApiResponse<RefreshTokenResponse>>(
      `${getAPIBaseURL()}/auth/refresh`,
      { refresh_token: snapshot.refreshToken },
      { headers: { 'Content-Type': 'application/json' }, timeout: TOKEN_REFRESH_TIMEOUT_MS }
    )
    const payload = response.data
    if (payload.code !== 0 || !payload.data) {
      throw new Error(payload.message || 'Token refresh failed')
    }

    if (
      localStorage.getItem(REFRESH_TOKEN_KEY) !== snapshot.refreshToken ||
      !sameSession(snapshot)
    ) {
      const peerResult = readPeerRefreshResult(snapshot, failedAccessToken)
      if (peerResult) return peerResult
      // A lockless peer may already have signed out while this response was
      // in transit. Revoke the unpublished successor without sending cookies
      // or touching a newer login. Never persist it over the sign-out.
      if (sameTokenFamily(snapshot.accessToken, payload.data.access_token, snapshot.userID) &&
          readSession().refreshToken !== payload.data.refresh_token) {
        void fetch(`${getAPIBaseURL()}/auth/logout`, {
          method: 'POST', credentials: 'omit', headers: { 'Content-Type': 'application/json' },
          body: JSON.stringify({ refresh_token: payload.data.refresh_token }), keepalive: true
        }).catch(() => undefined)
      }
      throw new Error('Session changed during token refresh')
    }

    if (!tokenMatchesOwner(payload.data.access_token, snapshot.userID)) throw new Error('Invalid session owner')
    persistTokenPair(payload.data)
    return payload.data
  } catch (error) {
    // A peer tab may have rotated the one-time refresh token while this request was in flight.
    // A 4xx response can arrive quickly while the winning peer's response is still in flight, so
    // wait through the shared request deadline before treating the session as expired. Transient
    // non-4xx failures retain the short reconciliation window.
    const responseStatus = (error as { response?: { status?: unknown } }).response?.status
    const isTokenRejection =
      typeof responseStatus === 'number' && responseStatus >= 400 && responseStatus < 500
    const peerResult = await waitForPeerRefresh(
      snapshot,
      failedAccessToken,
      isTokenRejection && mayHaveUncoordinatedPeer
        ? peerRefreshDeadline
        : Date.now() + PEER_REFRESH_WAIT_MS
    )
    if (peerResult) {
      return peerResult
    }
    throw error
  }
}

async function runRefresh(snapshot: AuthSnapshot, options: RefreshAuthTokensOptions): Promise<RefreshTokenResponse> {
  const refresh = async (mayHaveUncoordinatedPeer = false): Promise<RefreshTokenResponse> => {
    if (!sameSession(snapshot)) throw new Error('Session changed during token refresh')
    const peerResult = readPeerRefreshResult(snapshot, options.failedAccessToken)
    if (peerResult) {
      return peerResult
    }
    if (localStorage.getItem(REFRESH_TOKEN_KEY) !== snapshot.refreshToken) {
      throw new Error('Session changed during token refresh')
    }
    return requestTokenPair(snapshot, options.failedAccessToken, mayHaveUncoordinatedPeer)
  }

  if (typeof navigator !== 'undefined' && navigator.locks) {
    // Old tabs rotate the same one-use token under this origin-wide name.
    // Only the in-document promise is generation-specific. Recheck after waiting.
    return navigator.locks.request(TOKEN_REFRESH_LOCK_NAME, async () => {
      // The lock handoff and storage notifications travel independently between
      // renderers. Allow a pending rotation to arrive before spending the old RT,
      // and let legacy waiters observe our publication before releasing the lock.
      const peer = await waitForPeerRefresh(snapshot, options.failedAccessToken, Date.now() + PEER_REFRESH_POLL_MS)
      if (peer) return peer
      const result = await refresh(false)
      await new Promise(resolve => window.setTimeout(resolve, PEER_REFRESH_POLL_MS))
      if (!sameSession(snapshot)) throw new Error('Session changed during token refresh')
      return result
    })
  }

  return refresh(true)
}

/**
 * Refresh and persist the browser session.
 *
 * Calls in the same session share one promise. Web Locks serialize refreshes across tabs, while
 * the token snapshot check adopts a peer's newly rotated token instead of logging the user out.
 */
export function refreshAuthTokens(
  options: RefreshAuthTokensOptions = {}
): Promise<RefreshTokenResponse> {
  let snapshot: AuthSnapshot
  try {
    snapshot = readAuthSnapshot()
  } catch (error) {
    return Promise.reject(error)
  }
  if (isSigningOut(snapshot.key)) return Promise.reject(new Error('Sign-out in progress'))
  const current = inFlight.get(snapshot.key)
  if (current) return current
  const pending = runRefresh(snapshot, options)
  inFlight.set(snapshot.key, pending)
  const clearPending = () => { inFlight.delete(snapshot.key) }
  void pending.then(clearPending, clearPending)
  return pending
}
