/** The generation changes on sign-in/out, never on a same-session token rotation. */
const generationKey = 'auth_generation'
const writing = 'switching'

export interface SessionSnapshot {
  key: string
  owner: number | null
  sid: string | null
  token: string | null
  refreshToken: string | null
  valid: boolean
}

// This is only a consistency check for mixed/legacy tabs. Authentication remains server-side.
function tokenIdentity(token: string | null, owner: number | null) {
  const parts = token?.split('.')
  if (!parts || parts.length !== 3) return { valid: true, sid: null }
  try {
    const claims = JSON.parse(atob(parts[1].replace(/-/g, '+').replace(/_/g, '/')))
    const valid = owner !== null && claims.user_id === owner
    // GenerateTokenPair uses a 16-byte random family ID. Never adopt a
    // replacement pair solely because its user ID or a missing sid matches.
    const sid = valid && parts[0] && parts[2] && typeof claims.sid === 'string' &&
      /^[a-f0-9]{32}$/.test(claims.sid) ? claims.sid : null
    return { valid, sid }
  } catch {
    return { valid: false, sid: null }
  }
}

export function tokenMatchesOwner(token: string, owner: number | null): boolean {
  return tokenIdentity(token, owner).valid
}

export function sameTokenFamily(first: string | null, second: string, owner: number | null): boolean {
  const sid = tokenIdentity(first, owner).sid
  return sid !== null && sid === tokenIdentity(second, owner).sid
}

export function sameLogoutSession(original: SessionSnapshot, current: SessionSnapshot): boolean {
  if (!original.valid || !current.valid || original.key !== current.key || !original.owner || !original.token || !current.token) return false
  if (original.token === current.token && original.refreshToken === current.refreshToken) return true
  return !!original.refreshToken && !!current.refreshToken && !!original.sid && original.sid === current.sid
}

export function readSession(): SessionSnapshot {
  const generation = localStorage.getItem(generationKey)
  const token = localStorage.getItem('auth_token')
  const refreshToken = localStorage.getItem('refresh_token')
  const profile = localStorage.getItem('auth_user')
  let owner: number | null = null
  try {
    const id = JSON.parse(profile || 'null')?.id
    if (Number.isSafeInteger(id) && id > 0) owner = id
  } catch { /* checkAuth handles a corrupt profile */ }
  const { valid, sid } = tokenIdentity(token, owner)
  // An interrupted token-first deletion is not a usable anonymous session.
  // Never try to restore it from a leftover refresh token.
  const partial = !token && (profile !== null || refreshToken !== null || localStorage.getItem('token_expires_at') !== null)
  return {
    key: `${generation ?? 'legacy'}:${token ? 'signed' : 'anonymous'}:${owner}:${sid ?? ''}`,
    owner, sid, token, refreshToken,
    valid: valid && !partial && token !== '' && !generation?.startsWith(writing) &&
      generation === localStorage.getItem(generationKey)
  }
}

// If Web Storage is completely read-only, the exact login can still be
// blocked in live peers and on reload of this history entry. No bearer or
// refresh token, profile or URL is written. This is not server revocation.
const blockedLogin = 'sub2api-interrupted-signout'

export function rememberedSignout(): unknown {
  return window.history.state?.[blockedLogin]
}

export function rememberSignout(key: string, notify: boolean) {
  try {
    window.history.replaceState({ ...window.history.state, [blockedLogin]: key }, '')
  } catch { /* Some embedded browsers restrict history as well. */ }
  if (!notify || !window.BroadcastChannel) return
  try {
    const channel = new window.BroadcastChannel(blockedLogin)
    channel.postMessage(key)
    channel.close()
  } catch { /* The initiating document stays blocked. */ }
}

export function listenForSignout(receive: (key: unknown) => void) {
  if (!window.BroadcastChannel) return
  try {
    const channel = new window.BroadcastChannel(blockedLogin)
    channel.onmessage = event => receive(event.data)
    return () => channel.close()
  } catch { /* Storage and focus events remain active. */ }
}

// Avoid importing Pinia into the transport. The store binds this at router initialization.
let checkTab: ((session: SessionSnapshot) => boolean) | undefined
export type CleanupRetry = () => 'cleared' | 'replaced' | 'incomplete'
let cleanupFailed: ((retry: CleanupRetry) => void) | undefined
export function bindSessionGuard(guard: typeof checkTab, onFailure?: typeof cleanupFailed) {
  checkTab = guard
  cleanupFailed = onFailure
}

export function sessionCurrent(session = readSession()): boolean {
  return (checkTab?.(session) ?? true) && session.valid
}

const sessionKeys = ['auth_user', 'auth_token', 'refresh_token', 'token_expires_at'] as const

function snapshot() {
  return [localStorage.getItem(generationKey), ...sessionKeys.map(key => localStorage.getItem(key))]
}

function unchanged(expected: (string | null)[]) {
  return snapshot().every((value, i) => value === expected[i])
}

function write(key: string, value: string | null) {
  if (value === null) localStorage.removeItem(key)
  else localStorage.setItem(key, value)
}

// The marker belongs to this writer. A quota failure must not leave a half-login
// or roll back a different tab's successful publication.
function replaceSession(values: (string | null)[]) {
  const previous = snapshot()
  const next = crypto.getRandomValues(new Uint32Array(4)).join('-')
  const marker = writing + ':' + next
  localStorage.setItem(generationKey, marker)
  try {
    for (const [i, key] of sessionKeys.entries()) {
      if (localStorage.getItem(generationKey) !== marker) throw new Error('Session changed during write')
      write(key, values[i])
    }
    if (localStorage.getItem(generationKey) !== marker) throw new Error('Session changed during write')
    localStorage.setItem(generationKey, next)
  } catch (error) {
    // If storage itself stays unavailable, leave the marker for cold-start recovery.
    for (const [i, key] of sessionKeys.entries()) {
      if (localStorage.getItem(generationKey) !== marker) throw error
      if (localStorage.getItem(key) !== previous[i + 1]) write(key, previous[i + 1])
    }
    if (localStorage.getItem(generationKey) === marker) write(generationKey, previous[0])
    throw error
  }
}

export function publishSession(token: string, user: { id: number }, refresh?: string, expiresAt?: number) {
  if (!user.id || !token || !tokenMatchesOwner(token, user.id)) throw new Error('Invalid session owner')
  replaceSession([JSON.stringify(user), token, refresh || null, expiresAt ? String(expiresAt) : null])
}

// Signing out must work even when there is no room for a switching marker.
// Delete the access token first and never roll back a completed deletion.
// A retry can only finish this exact snapshot, never a later sign-in or rotation.
export function removeSession(expected: SessionSnapshot, clearPending = false): boolean {
  const keys = ['auth_token', 'refresh_token', 'token_expires_at', 'auth_user', generationKey]
  if (clearPending) keys.push('pending_auth_session')
  const remaining = keys.map(key => localStorage.getItem(key))
  const current = readSession()
  if (current.key !== expected.key || current.token !== expected.token ||
      current.refreshToken !== expected.refreshToken || current.valid !== expected.valid) return false

  const matches = () => keys.every((key, i) => localStorage.getItem(key) === remaining[i])
  function retry(): ReturnType<CleanupRetry> {
    // A peer /me may update profile fields while removal is blocked. Accept
    // just that change. Every credential and generation is still compared.
    const index = keys.indexOf('auth_user')
    const raw = localStorage.getItem('auth_user')
    if (remaining[index] && raw && expected.owner && raw !== remaining[index]) {
      try {
        if (JSON.parse(raw)?.id === expected.owner) remaining[index] = raw
      } catch { /* A damaged profile is not evidence of continuity. */ }
    }
    if (erase()) return 'cleared'
    const latest = readSession()
    if (latest.valid && !latest.token && !latest.refreshToken && !latest.owner &&
        keys.every(key => key === generationKey || localStorage.getItem(key) === null)) return 'cleared'
    if (latest.valid && latest.token && latest.owner && latest.key !== expected.key) return 'replaced'
    return 'incomplete'
  }
  function erase(): boolean {
    try {
      for (const [i, key] of keys.entries()) {
        if (remaining[i] === null) continue
        if (!matches()) return false
        localStorage.removeItem(key)
        if (localStorage.getItem(key) === remaining[i]) throw new Error('Session removal failed')
        remaining[i] = null
      }
      return matches()
    } catch (error) {
      // Some stores reject removals but still allow shrinking an existing value.
      // Blank only the original access token, never claim sign-out succeeded.
      try {
        if (remaining[0] && matches()) {
          localStorage.setItem('auth_token', '')
          remaining[0] = ''
        }
      } catch { /* Read-only storage: keep the tab blocked and offer retry. */ }
      cleanupFailed?.(retry)
      throw error
    }
  }
  return erase()
}

// Only a cold start may offer to discard broken storage. Compare every value again
// after a short delay, including the rotating refresh token and interrupted marker.
export function coldStartRecovery() {
  const original = snapshot()
  if (readSession().valid) return
  return async () => {
    await new Promise(resolve => window.setTimeout(resolve, 200))
    const current = readSession()
    if (current.valid || !unchanged(original)) return
    removeSession(current)
  }
}
