/** The generation changes on sign-in/out, never on a same-session token rotation. */
const generationKey = 'auth_generation'
const writing = 'switching'

export interface SessionSnapshot {
  key: string
  owner: number | null
  token: string | null
  refreshToken: string | null
  valid: boolean
}

// This is only a consistency check for mixed/legacy tabs. Authentication remains server-side.
export function tokenMatchesOwner(token: string, owner: number | null): boolean {
  const parts = token.split('.')
  if (parts.length !== 3) return true
  try {
    const claims = JSON.parse(atob(parts[1].replace(/-/g, '+').replace(/_/g, '/')))
    return owner !== null && claims.user_id === owner
  } catch {
    return false
  }
}

export function readSession(): SessionSnapshot {
  const generation = localStorage.getItem(generationKey)
  const token = localStorage.getItem('auth_token')
  let owner: number | null = null
  try {
    const id = JSON.parse(localStorage.getItem('auth_user') || 'null')?.id
    if (Number.isSafeInteger(id) && id > 0) owner = id
  } catch { /* checkAuth handles a corrupt profile */ }
  return {
    key: `${generation ?? 'legacy'}:${token ? 'signed' : 'anonymous'}:${owner}`,
    owner, token, refreshToken: localStorage.getItem('refresh_token'),
    valid: token !== '' && !generation?.startsWith(writing) && generation === localStorage.getItem(generationKey) &&
      (!token || tokenMatchesOwner(token, owner))
  }
}

// Avoid importing Pinia into the transport. The store binds this at router initialization.
let checkTab: ((session: SessionSnapshot) => boolean) | undefined
let cleanupFailed: ((retry: () => boolean) => void) | undefined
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
      cleanupFailed?.(erase)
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
