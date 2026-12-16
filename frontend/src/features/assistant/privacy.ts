// Mirror backend/internal/assistant/privacy.go. Explicit secrets take
// precedence over the public identifiers supported by the token classifier.
export const modelToken = /^(?:claude|gemini|gpt|deepseek|qwen|minimax|o[134])(?:[-_][a-z0-9]{1,15})+$/i
const technicalName = /^[a-z]+(?:_(?:[a-z]+|v?[0-9]{1,3}))+$/i
const groupedCode = /^(?:[a-z0-9]{4,}-){2,}[a-z0-9]{4,}$/i
const ipCandidate =
  /(?:[a-f0-9]{0,4}:){2,}(?:(?:[0-9]{1,3}\.){3}[0-9]{1,3}|[a-f0-9]{0,4})|(?:[0-9]{1,3}\.){3}[0-9]{1,3}/gi

function redactIP(match: string, offset: number, text: string) {
  if (!match.includes(':')) {
    return match.split('.').every((part) => Number(part) <= 255 && !/^0\d/.test(part)) ? '[已脱敏IP]' : match
  }
  // Ignore a label's colon (ip:2001:db8::1), but not scope operators.
  const skip = /^:(?:[^:]|::)/.test(match) || /\w/.test(text.charAt(offset - 1)) ? match.indexOf(':') + 1 : 0
  const value = match.slice(skip)
  if (
    value.includes('::') &&
    (/\w/.test(text.charAt(offset + skip - 1)) || /\w/.test(text.charAt(offset + match.length)))
  )
    return match
  try {
    // The browser's IPv6 parser validates compressed and IPv4-mapped addresses locally.
    return new URL('http://[' + value + ']/').hostname ? match.slice(0, skip) + '[已脱敏IP]' : match
  } catch {
    return match
  }
}

function mixedCase(value: string) {
  return /[a-z]/.test(value) && /[A-Z]/.test(value)
}

function redactToken(token: string) {
  const mixed = mixedCase(token)
  const digit = /\d/.test(token)
  if (modelToken.test(token) || (!mixed && technicalName.test(token))) return token
  if (digit && groupedCode.test(token)) return '[已脱敏兑换码]'
  if (
    /^[a-f0-9]{24,}$/i.test(token) ||
    (token.length >= 16 && digit && (mixed || !/[_-]/.test(token))) ||
    (token.length >= 24 && (digit || mixed))
  )
    return '[已脱敏凭据]'
  return token
}

export function redact(text: string) {
  return text
    .replace(/[\p{Cf}\p{Cc}]/gu, (ch) => (/\s/.test(ch) ? ch : ''))
    .replace(
      /-{2,}BEGIN [A-Z0-9 ]*PRIVATE KEY[\s\S]*?(?:-{2,}END [A-Z0-9 ]*PRIVATE KEY-{2,}|$)/gi,
      '[已脱敏私钥]'
    )
    .replace(/(?:[a-z][a-z0-9+.-]*:\/\/|www\.)[^\s，。！？；<>\x60"']+/gi, '[已脱敏链接]')
    .replace(
      /(?:bearer[\s:=]+|sk-|AIza|gh[po]_|xox[a-z]*-|(?:api[_ -]?key|token|access[_-]?token|refresh[_-]?token|password|secret|authorization|cookie|密钥|密码|私钥)["'\s]*[:=：]["'\s\x60]*(?:bearer\s+)?)[a-z0-9_./+~%:=@!$#&*?-]+/gi,
      '[已脱敏密钥]'
    )
    .replace(
      /(?:兑换码?|充值码|礼品码|redeem(?:ption)?\s+code|voucher)\s*(?:是|为|is\b)?[\s"'\x60：:=]*[a-z0-9_-]{6,}|redeem[\s"'\x60：:=]+[a-z_-]*[0-9][a-z0-9_-]*/gi,
      '[已脱敏兑换码]'
    )
    .replace(/[a-z0-9.#$%&'*+/=^_{|}~-]+@[a-z0-9.-]+/gi, '[已脱敏邮箱]')
    .replace(/(?:[a-z0-9_-]{8,}\.){2}[a-z0-9_-]+|[a-z0-9+/]{22,}={1,2}/gi, '[已脱敏凭据]')
    .replace(/[a-z0-9+/]{24,}/gi, (value) =>
      value.includes('/') && mixedCase(value) && /[\d+]/.test(value) ? '[已脱敏凭据]' : value
    )
    .replace(ipCandidate, redactIP)
    .replace(/[A-Za-z0-9_+-]{14,}/g, redactToken)
    .trim()
}

export type Message = { role: 'user' | 'assistant'; text: string }

export function historyOf(messages: { text: string; reply: string; error?: string }[]): Message[] {
  const brief = (text: string) => Array.from(redact(text)).slice(0, 144).join('')
  return messages
    .filter((m) => !m.error && m.reply.trim())
    .slice(-4)
    .flatMap((m): Message[] => [
      { role: 'user', text: brief(m.text) },
      { role: 'assistant', text: brief(m.reply) }
    ])
}
