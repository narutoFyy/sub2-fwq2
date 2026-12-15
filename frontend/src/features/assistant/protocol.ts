import { buildApiUrl } from '@/api/url'
import { refreshAuthTokens } from '@/api/tokenRefresh'

export interface Config {
  enabled: boolean
  inference_enabled: boolean
  plaza_enabled: boolean
  failures_enabled: boolean
  prepare_key_enabled: boolean
  prepare_redeem_enabled: boolean
  remaining: number
  limit: number
  reset_at: string
  max_chars: number
}
export type Tool =
  | 'guide_step'
  | 'my_balance'
  | 'my_usage'
  | 'my_failures'
  | 'my_groups'
  | 'plaza_quote'
  | 'prepare_key'
  | 'prepare_redeem'
export type Client = 'claude-code' | 'codex'
export interface Choice {
  ref: string
  option: string
  rate: number
  conditions?: string[]
  conflict_refs: string[]
  label: string
  access: 'balance' | 'subscription'
  families: string[]
  primary?: boolean
  targets?: Record<string, 'anthropic' | 'openai' | 'gemini' | 'antigravity'>
}
export interface Ticket {
  action_id: string
  action_token: string
  expires_at: string
}
export interface Action extends Ticket {
  kind: 'create_key' | 'redeem_balance'
  payload?: { name: string; group_ids: number[] }
  display?: Choice[]
  positive_only?: boolean
}
export interface Preview extends Ticket {
  value: number
  code_expires_at: string | null
}
export interface Receipt {
  key?: string
  key_id: number
  status: string
  suffix: string
}
export interface Fact {
  tool: Tool
  data: Record<string, any>
  as_of: string
}
export interface Progress {
  tool?: Tool
  state: 'thinking' | 'run' | 'done' | 'scope' | 'options'
  code?: string
  windows?: string[]
  ms?: number
  count?: number
}
export interface Intent {
  topic: Tool
  purpose: string
  direction?: 'up' | 'down' | 'change'
  client: Client
  code?: string
  proxy?: boolean
  window?: string
  step?: string
}
export interface Query {
  window?: string
  quote_models?: string[]
  coding?: boolean
}
export interface Request extends Query {
  context?: Intent[]
  locale: 'en' | 'zh'
  text?: string
  quick?: Tool
  client?: Client
  name?: string
  group_refs?: string[]
  quote_model?: string
}
export interface Frame {
  type: 'status' | 'delta' | 'fact' | 'action' | 'done' | 'error'
  payload: any
  turn_id: string
  seq: number
  v: number
}

export class RequestError extends Error {
  constructor(
    public status: number,
    public reason = 'unavailable'
  ) {
    super(reason)
  }
}
const credential =
  /sk-|bearer|private key|:\/\/|@|(?:\d{1,3}\.){3}\d{1,3}|(?:[a-f\d]{0,4}:){3,}[a-f\d]{0,4}|[<>{}=]/i
export function localCode(text: string) {
  if (credential.test(text.replace(/(兑换码|redeem(?:ption)? code)\s*=/i, ''))) return ''
  const marked = text.match(/(?:兑换码|redeem(?:ption)? code)\s*[:：=]\s*([\da-z_-]{6,128})(?![\da-z_-])/i)
  if (marked) return marked[1]
  // Recognise generated four-part codes and the older shop format. An
  // ordinary word after "redeem" is never an implied code.
  const explicit = text.match(/\b(?:[a-z0-9]{8}-){3}[a-z0-9]{8}\b|\b[a-f\d]{32}\b/i)
  if (explicit) return explicit[0]
  if (/(?:how (?:do i|can i|to)|where (?:do i|can i)|教程|怎么|如何|哪里).*(?:redeem|兑换)/i.test(text))
    return ''
  const token = text.match(/\b(?:[a-z\d]{4,12}-){2,5}[a-z\d]{4,12}\b|\b[a-z\d]{20,96}\b/i)?.[0]
  if (token && /\d/.test(token) && /[a-z]/i.test(token)) return token
  return ''
}
export function sensitive(text: string) {
  return (
    !!localCode(text) ||
    credential.test(text) ||
    /[a-z0-9_]{20,}|(?:[a-z0-9]{4,}-){2,}[a-z0-9]{4,}/i.test(text)
  )
}
export function uncertainCode(text: string) {
  return /(?:兑换码?|redeem(?: code)?)\s*[:：]?\s*(?=[a-z\d_-]{6,})(?=[a-z\d_-]*\d)[a-z\d_-]+/i.test(text)
}
// Key names have a stricter credential boundary than free-form chat.
// Mirrors assistant.ValidName, including the 16-character consecutive run.
export function validKeyName(value: string) {
  return (
    value === value.trim() &&
    /^[\p{Script=Han}a-zA-Z0-9 _-]{1,32}$/u.test(value) &&
    !/sk-|bearer|private key|[a-z0-9_]{16,}|(?:[a-z0-9]{4,}-){2,}[a-z0-9]{4,}/i.test(value)
  )
}

// Only explicit application rejections prove that no mutation committed.
// Transport status alone never establishes this for a submitted operation.
const rejectedWrites = new Set([
  'not_committed',
  'key_limit',
  'code_expired',
  'code_used',
  'stale',
  'limited',
  'disabled',
  'invalid'
])
// JWT and panel middleware abort before either native handler runs. Their
// wire format uses a string code, while the action handler uses its numeric
// HTTP status and a short message. Never infer rejection from status alone.
const rejectedSessions = new Set([
  'UNAUTHORIZED',
  'INVALID_AUTH_HEADER',
  'EMPTY_TOKEN',
  'TOKEN_EXPIRED',
  'INVALID_TOKEN',
  'USER_NOT_FOUND',
  'USER_INACTIVE',
  'TOKEN_REVOKED',
  'SESSION_BINDING_MISMATCH'
])
function nativeFailure(status: number, body: { code?: unknown; message?: unknown } | null): string {
  const code = body?.code
  const message = body?.message
  if (message === 'check_records') return 'check_records'
  if (typeof code === 'string') {
    if (status === 429 && code === 'RATE_LIMITED') return 'panel_limited'
    if (status === 401 && rejectedSessions.has(code)) return 'login_required'
    return 'check_records'
  }
  if (code !== undefined && code !== status) return 'check_records'
  if (typeof message !== 'string' || !rejectedWrites.has(message)) return 'check_records'
  if (status >= 500 && !(status === 503 && message === 'not_committed')) return 'check_records'
  return message
}

export function isUnknownWrite(error: unknown) {
  if (!(error instanceof RequestError)) return true
  return (
    error.reason !== 'panel_limited' && error.reason !== 'login_required' && !rejectedWrites.has(error.reason)
  )
}
export function errorCode(error: unknown) {
  return error instanceof RequestError ? error.reason : 'unavailable'
}
export function sessionKey(token: string | null) {
  try {
    const payload = JSON.parse(atob((token || '').split('.')[1].replace(/-/g, '+').replace(/_/g, '/')))
    return payload.sid && payload.user_id ? payload.user_id + '/' + payload.sid : null
  } catch {
    return null
  }
}
export const currentSession = () => sessionKey(localStorage.getItem('auth_token'))
type Path = '/assistant/config' | '/assistant/turn' | '/assistant/redeem-preview' | '/keys' | '/redeem'
async function request(path: Path, signal: AbortSignal, body?: unknown, ticket?: Ticket) {
  const url = new URL(buildApiUrl(path), location.href)
  const token = localStorage.getItem('auth_token'),
    session = sessionKey(token)
  const native = path === '/keys' || path === '/redeem'
  if (
    url.origin !== location.origin ||
    !token ||
    !session ||
    (native && (!ticket?.action_token || !ticket.action_id))
  )
    throw new RequestError(403, 'disabled')
  const send = (value: string) =>
    fetch(url, {
      method: body ? 'POST' : 'GET',
      signal,
      cache: 'no-store',
      redirect: 'error',
      credentials: 'same-origin',
      headers: {
        Authorization: 'Bearer ' + value,
        'Content-Type': 'application/json',
        ...(ticket ? { 'X-Assistant-Action': ticket.action_token, 'Idempotency-Key': ticket.action_id } : {})
      },
      body: body ? JSON.stringify(body) : undefined
    })
  let res: Response
  try {
    res = await send(token)
  } catch {
    throw new RequestError(0, native ? 'check_records' : 'unavailable')
  }
  // Native confirmations must never be transparently replayed.
  if (res.status === 401 && !native && currentSession() === session && !signal.aborted) {
    const refreshed = await refreshAuthTokens({ failedAccessToken: token })
    if (currentSession() === session && sessionKey(refreshed.access_token) === session && !signal.aborted)
      res = await send(refreshed.access_token)
  }
  if (currentSession() !== session || signal.aborted)
    throw new RequestError(401, native ? 'check_records' : 'unavailable')
  if (!res.ok) {
    const err = await res.json().catch(() => null)
    const code = err?.message
    if (native) {
      throw new RequestError(res.status, nativeFailure(res.status, err))
    }
    if (res.status >= 500 || code === 'unavailable') throw new RequestError(res.status, 'unavailable')
    if (rejectedWrites.has(code)) throw new RequestError(res.status, code)
    throw new RequestError(
      res.status,
      res.status === 429
        ? 'limited'
        : res.status === 403
          ? 'disabled'
          : res.status === 409
            ? 'stale'
            : 'invalid'
    )
  }
  return res
}
export async function json<T>(
  path: Exclude<Path, '/assistant/turn'>,
  signal: AbortSignal,
  body?: unknown,
  ticket?: Ticket
): Promise<T> {
  const session = currentSession()
  const timeout = new AbortController()
  const handle = window.setTimeout(() => timeout.abort(), 20000)
  const cancel = () => timeout.abort()
  signal.addEventListener('abort', cancel, { once: true })
  try {
    if (signal.aborted) throw new RequestError(499)
    const response = await request(path, timeout.signal, body, ticket)
    const { data, code } = await response.json()
    if (code !== 0 || !data || signal.aborted || currentSession() !== session)
      throw new RequestError(503, path === '/keys' || path === '/redeem' ? 'check_records' : 'unavailable')
    return data
  } finally {
    signal.removeEventListener('abort', cancel)
    clearTimeout(handle)
  }
}
export async function stream(body: ReadableStream<Uint8Array>, id: string, onFrame: (f: Frame) => void) {
  const reader = body.getReader(),
    decoder = new TextDecoder('utf-8', { fatal: true })
  let buf = '',
    seq = 0,
    done = false
  try {
    for (;;) {
      const part = await reader.read()
      buf += decoder.decode(part.value, { stream: !part.done })
      let m: RegExpExecArray | null
      while ((m = /\r?\n\r?\n/.exec(buf))) {
        const block = buf.slice(0, m.index)
        buf = buf.slice(m.index + m[0].length)
        if (block.length > 65536) throw new RequestError(502)
        const raw = block
          .split(/\r?\n/)
          .filter((l) => l.startsWith('data:'))
          .map((l) => l.slice(5))
          .join('\n')
        if (!raw) continue
        const f = JSON.parse(raw) as Frame
        if (
          done ||
          f.v !== 1 ||
          f.turn_id !== id ||
          f.seq !== ++seq ||
          !['status', 'delta', 'fact', 'action', 'done', 'error'].includes(f.type) ||
          !f.payload
        )
          throw new RequestError(502)
        if (f.type === 'error') throw new RequestError(502, f.payload.code)
        done = f.type === 'done'
        onFrame(f)
      }
      if (buf.length > 65536) throw new RequestError(502)
      if (part.done) break
    }
    if (!done || buf.trim()) throw new RequestError(502)
  } finally {
    await reader.cancel().catch(() => {})
    reader.releaseLock()
  }
}
export async function turn(req: Request, signal: AbortSignal, onFrame: (f: Frame) => void) {
  const id = crypto.randomUUID()
  const response = await request('/assistant/turn', signal, {
    ...req,
    turn_id: id,
    timezone: Intl.DateTimeFormat().resolvedOptions().timeZone || 'UTC'
  })
  if (!response.body || !response.headers.get('content-type')?.startsWith('text/event-stream'))
    throw new RequestError(502)
  let pending: Action | undefined
  await stream(response.body, id, (f) => {
    if (signal.aborted) throw new RequestError(499)
    if (f.type === 'action') {
      if (pending || !f.payload.action_token || !f.payload.action_id || !f.payload.expires_at)
        throw new RequestError(502)
      pending = f.payload
    } else onFrame(f)
  })
  return pending
}
