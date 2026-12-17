/** The generation changes on sign-in/out, never on a same-session token rotation. */
const generationKey = 'auth_generation'
const writing = 'switching'

export interface SessionSnapshot {
  key: string
  owner: number | null
  token: string | null
  valid: boolean
}

// This is only a consistency check for mixed/legacy tabs. Authentication remains server-side.
export function tokenMatchesOwner(token: string, owner: number | null): boolean {
  const parts = token.split('.')
  if (parts.length !== 3) return true
  try {
    const claims = JSON.parse(atob(parts[1].replace(/-/g, '+').replace(/_/g, '/')))
    return claims.user_id === owner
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
    owner, token,
    valid: generation !== writing && generation === localStorage.getItem(generationKey) &&
      (!token || tokenMatchesOwner(token, owner))
  }
}

// Avoid importing Pinia into the transport. The store binds this at router initialization.
let checkTab: ((session: SessionSnapshot) => boolean) | undefined
export function bindSessionGuard(guard: typeof checkTab) {
  checkTab = guard
}

export function sessionCurrent(session = readSession()): boolean {
  return (checkTab?.(session) ?? true) && session.valid
}

/** Mark the synchronous multi-key legacy storage write unreadable until it is complete. */
export function publishSession(token: string, user: { id: number }, refresh?: string, expiresAt?: number) {
  if (!user.id || !token || !tokenMatchesOwner(token, user.id)) throw new Error('Invalid session owner')
  const generation = crypto.getRandomValues(new Uint32Array(4)).join('-')
  localStorage.setItem(generationKey, writing)
  localStorage.setItem('auth_user', JSON.stringify(user))
  localStorage.setItem('auth_token', token)
  if (refresh) localStorage.setItem('refresh_token', refresh)
  else localStorage.removeItem('refresh_token')
  if (expiresAt) localStorage.setItem('token_expires_at', String(expiresAt))
  else localStorage.removeItem('token_expires_at')
  localStorage.setItem(generationKey, generation)
}

export function removeSession() {
  localStorage.setItem(generationKey, writing)
  for (const key of ['auth_token', 'auth_user', 'refresh_token', 'token_expires_at']) localStorage.removeItem(key)
  localStorage.setItem(generationKey, crypto.getRandomValues(new Uint32Array(4)).join('-'))
}
