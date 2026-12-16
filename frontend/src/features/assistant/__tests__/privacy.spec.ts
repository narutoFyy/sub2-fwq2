import { describe, expect, it } from 'vitest'
import cases from '../../../../../backend/internal/assistant/testdata/privacy.json'
import { redact, historyOf } from '../privacy'
import { localCode, sensitive } from '../protocol'

describe('assistant privacy contract shared with Go', () => {
  it.each(cases.public)('preserves %s in the question and history', (text) => {
    expect(redact(text)).toBe(text)
    expect(sensitive(text)).toBe(false)
    expect(localCode(text)).toBe('')
    expect(historyOf([{ text, reply: text }]).map((m) => m.text)).toEqual([text, text])
  })

  it.each(cases.private)('redacts private data in case %#', (secret) => {
    const text = '排查 ' + secret + ' 503'
    const clean = redact(text)
    expect(clean).toMatch(/^排查 \[已脱敏[^\]]+\] 503$/)
    expect(redact(clean)).toBe(clean)
    expect(historyOf([{ text, reply: text }]).map((m) => m.text)).toEqual([clean, clean])
  })

  it('does not send a standalone provider credential into the redemption form', () => {
    expect(localCode('AIzaSyDummyExampleOnly123456789')).toBe('')
    expect(localCode('abcdefgh-abcdefgh-abcdefgh-abcdefgh')).toBe('')
  })

  it('keeps ports and sentence boundaries and masks assignments even if the value resembles a model', () => {
    expect(redact('IP 192.0.2.1:443 和 [2001:db8::1]:443')).toBe('IP [已脱敏IP]:443 和 [[已脱敏IP]]:443')
    expect(redact('ip:2001:db8::1 source:fe80::1')).toBe('ip:[已脱敏IP] source:[已脱敏IP]')
    expect(redact('Hello!foo@bar.com ok?foo@bar.com')).toBe('Hello![已脱敏邮箱] ok?[已脱敏邮箱]')
    expect(redact('token=claude-sonnet-4-6')).toBe('[已脱敏密钥]')
  })
})
