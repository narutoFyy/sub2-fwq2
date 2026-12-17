import { afterEach, expect, it } from 'vitest'
import { captureInitialCallback, takeCallback } from '../authCallback'

afterEach(() => window.history.replaceState(null, '', '/'))

it.each(['callback', 'oauth/callback', 'oidc/callback', 'linuxdo/callback', 'dingtalk/callback', 'wechat/callback', 'wechat/payment/callback'])(
  'consumes %s credentials once before router startup', suffix => {
    const path = '/auth/' + suffix
    const route = { path, query: {} }
    window.history.replaceState({ current: 'old-ticket' }, '', path + '?code=test-code&state=a&ticket=first&ticket=second#access_token=test&pending_oauth_token=pending')
    captureInitialCallback()
    expect(location.href).toBe(location.origin + path)
    expect(history.state).toBeNull()
    const current = takeCallback(route)
    expect(current.fragment.get('access_token')).toBe('test')
    expect(current.fragment.get('pending_oauth_token')).toBe('pending')
    expect(current.query).toMatchObject({ code: 'test-code', state: 'a', ticket: ['first', 'second'] })
    expect(current.manualUrl).not.toContain('access_token')
    expect(takeCallback(route).fragment.has('access_token')).toBe(false)
    expect(takeCallback(route).query).toEqual({})
  }
)

it('does not consume unrelated anchors or pending bind parameters', () => {
  history.replaceState(null, '', '/tutorials?bind=1#help')
  captureInitialCallback()
  expect(location.search + location.hash).toBe('?bind=1#help')
})
