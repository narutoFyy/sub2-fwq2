import { describe, expect, it } from 'vitest'
import {
  ANTHROPIC_CC_SWITCH_CLAUDE_MODEL,
  CC_SWITCH_USAGE_SCRIPT,
  GROK_CC_SWITCH_MODEL,
  OPENAI_CC_SWITCH_CODEX_MODEL,
  buildCcSwitchImportDeeplink,
  getCcSwitchModels,
  getCompatibleCcSwitchClients,
  getDefaultCcSwitchModel,
  type CcSwitchGroup,
  type CcSwitchClientType
} from '@/utils/ccswitchImport'
import type { GroupPlatform } from '@/types'

function paramsFromDeeplink(deeplink: string): URLSearchParams {
  const query = deeplink.split('?')[1] || ''
  return new URLSearchParams(query)
}

describe('ccswitchImport utils', () => {
  it('defaults OpenAI CC Switch imports to the current Codex model', () => {
    expect(OPENAI_CC_SWITCH_CODEX_MODEL).toBe('gpt-6.3-astra')
  })

  it('defaults Grok Build imports to the current Grok model', () => {
    expect(GROK_CC_SWITCH_MODEL).toBe('grok-4.5')
  })

  const baseInput = {
    baseUrl: 'https://api.example.com',
    providerName: 'Sub2API',
    apiKey: 'sk-test',
    usageScript: 'return true'
  }

  it.each([
    ['https://api.example.com', 'https://api.example.com'],
    ['https://api.example.com/', 'https://api.example.com'],
    ['https://api.example.com/v1', 'https://api.example.com/v1'],
    ['https://api.example.com/v1/', 'https://api.example.com/v1']
  ])('keeps Codex imports on the configured endpoint for base URL %s', (baseUrl, endpoint) => {
    const params = paramsFromDeeplink(
      buildCcSwitchImportDeeplink({
        ...baseInput,
        baseUrl,
        platform: 'openai',
        clientType: 'claude'
      })
    )

    expect(params.get('resource')).toBe('provider')
    expect(params.get('app')).toBe('codex')
    expect(params.get('endpoint')).toBe(endpoint)
    expect(params.get('model')).toBe(OPENAI_CC_SWITCH_CODEX_MODEL)
    expect(atob(params.get('usageScript') || '')).toBe(baseInput.usageScript)
    const payload = JSON.parse(atob(params.get('config') || '')) as { config: string }
    expect(params.get('configFormat')).toBe('json')
    expect(payload.config).toContain(`base_url = "${endpoint}"`)
    expect(payload.config).toContain(`model = "${OPENAI_CC_SWITCH_CODEX_MODEL}"`)
    expect(payload.config.split('[model_providers.')[0]).toContain('web_search = "live"')
    expect(payload.config).toContain('requires_openai_auth = false')
    expect(payload.config).not.toContain('supports_websockets')
    expect(payload.config).toContain('experimental_bearer_token = "sk-test"')
    expect(payload.config).toContain('"x-openai-actor-authorization" = "local-image-extension"')
    // Global feature choices are preserved by CC Switch, not imported per provider.
    expect(payload.config).not.toContain('[features]')
  })

  it('encodes embedded Codex configuration as UTF-8 and escapes TOML strings', () => {
    const apiKey = 'sk-"test\\key'
    const params = paramsFromDeeplink(buildCcSwitchImportDeeplink({
      ...baseInput,
      apiKey,
      baseUrl: 'https://example.com/网关',
      platform: 'openai',
      clientType: 'claude'
    }))
    const bytes = Uint8Array.from(atob(params.get('config') || ''), (char) => char.charCodeAt(0))
    const payload = JSON.parse(new TextDecoder().decode(bytes)) as { config: string }
    expect(payload.config).toContain('base_url = "https://example.com/网关"')
    expect(payload.config).toContain(`experimental_bearer_token = ${JSON.stringify(apiKey)}`)
    expect(params.get('apiKey')).toBe(apiKey)
  })

  it.each([
    'https://api.example.com',
    'https://api.example.com/',
    'https://api.example.com/v1',
    'https://api.example.com/v1/'
  ])('imports Grok Build with one /v1 suffix for base URL %s', (baseUrl) => {
    const params = paramsFromDeeplink(
      buildCcSwitchImportDeeplink({
        ...baseInput,
        baseUrl,
        platform: 'grok',
        clientType: 'claude'
      })
    )

    expect(params.get('app')).toBe('grokbuild')
    expect(params.get('endpoint')).toBe('https://api.example.com/v1')
    expect(params.get('model')).toBe(GROK_CC_SWITCH_MODEL)
    expect(params.has('config')).toBe(false)
  })

  it.each([null, 'anthropic' as GroupPlatform])('defaults Claude group imports (%s) to Opus 5.5', (platform) => {
    expect(ANTHROPIC_CC_SWITCH_CLAUDE_MODEL).toBe('claude-opus-5-5')
    const params = paramsFromDeeplink(
      buildCcSwitchImportDeeplink({
        ...baseInput,
        platform,
        clientType: 'claude'
      })
    )

    expect(params.get('app')).toBe('claude')
    expect(params.get('endpoint')).toBe(baseInput.baseUrl)
    expect(params.get('model')).toBe('claude-opus-5-5')
  })

  it.each([
    { platform: 'composite' as GroupPlatform, clientType: 'claude' as const, app: 'claude' },
    { platform: 'gemini' as GroupPlatform, clientType: 'gemini' as const, app: 'gemini' }
  ])('does not add a model parameter for $platform imports', ({ platform, clientType, app }) => {
    const params = paramsFromDeeplink(
      buildCcSwitchImportDeeplink({
        ...baseInput,
        platform,
        clientType
      })
    )

    expect(params.get('app')).toBe(app)
    expect(params.get('endpoint')).toBe(baseInput.baseUrl)
    expect(params.has('model')).toBe(false)
    expect(params.has('config')).toBe(false)
  })

  it('keeps Antigravity imports on the selected client endpoint without a model parameter', () => {
    const params = paramsFromDeeplink(
      buildCcSwitchImportDeeplink({
        ...baseInput,
        platform: 'antigravity',
        clientType: 'gemini'
      })
    )

    expect(params.get('app')).toBe('gemini')
    expect(params.get('endpoint')).toBe(`${baseInput.baseUrl}/antigravity`)
    expect(params.has('model')).toBe(false)
    expect(params.has('config')).toBe(false)
  })

  it('imports composite keys as Claude Code when Claude Code is chosen', () => {
    const params = paramsFromDeeplink(
      buildCcSwitchImportDeeplink({
        ...baseInput,
        platform: 'composite',
        clientType: 'claude'
      })
    )

    expect(params.get('app')).toBe('claude')
    expect(params.get('endpoint')).toBe(baseInput.baseUrl)
    expect(params.has('model')).toBe(false)
    expect(params.has('config')).toBe(false)
  })

  it('imports composite keys as Gemini CLI when Gemini CLI is chosen', () => {
    const params = paramsFromDeeplink(
      buildCcSwitchImportDeeplink({
        ...baseInput,
        platform: 'composite',
        clientType: 'gemini'
      })
    )

    expect(params.get('app')).toBe('gemini')
    expect(params.get('endpoint')).toBe(baseInput.baseUrl)
    expect(params.has('config')).toBe(false)
  })

  it('imports composite keys as Codex over HTTP when Codex is chosen', () => {
    const params = paramsFromDeeplink(
      buildCcSwitchImportDeeplink({
        ...baseInput,
        baseUrl: 'https://api.example.com/',
        platform: 'composite',
        clientType: 'codex-http'
      })
    )

    expect(params.get('app')).toBe('codex')
    expect(params.get('endpoint')).toBe('https://api.example.com')
    expect(params.get('model')).toBe(OPENAI_CC_SWITCH_CODEX_MODEL)
    const payload = JSON.parse(atob(params.get('config') || '')) as { config: string }
    expect(payload.config).toContain('base_url = "https://api.example.com"')
    expect(payload.config).toContain(`model = "${OPENAI_CC_SWITCH_CODEX_MODEL}"`)
    expect(payload.config).toContain('wire_api = "responses"')
    expect(payload.config).toContain('\nsupports_websockets = false\n')
    expect(payload.config).toContain('experimental_bearer_token = "sk-test"')
  })
})

describe('CC Switch usage script', () => {
  // Mirrors CC Switch: substitute the template vars as text, evaluate, read request.url.
  function usageUrlFor(baseUrl: string): string {
    const script = CC_SWITCH_USAGE_SCRIPT.split('{{baseUrl}}').join(baseUrl).split('{{apiKey}}').join('sk-test')
    // eslint-disable-next-line no-new-func
    const config = new Function(`return ${script}`)() as { request: { url: string } }
    return config.request.url
  }

  it.each([
    'https://api.example.com',
    'https://api.example.com/',
    'https://api.example.com/v1',
    'https://api.example.com/v1/',
    'https://api.example.com/v1beta/'
  ])('queries exactly one /v1/usage for base URL %s', (baseUrl) => {
    expect(usageUrlFor(baseUrl)).toBe('https://api.example.com/v1/usage')
  })

  it('works against the endpoint every platform import stores', () => {
    for (const platform of ['anthropic', 'openai', 'grok', 'gemini'] as GroupPlatform[]) {
      const endpoint = paramsFromDeeplink(
        buildCcSwitchImportDeeplink({
          baseUrl: 'https://api.example.com',
          platform,
          clientType: platform === 'gemini' ? 'gemini' : 'claude',
          providerName: 'Sub2API',
          apiKey: 'sk-test',
          usageScript: CC_SWITCH_USAGE_SCRIPT
        })
      ).get('endpoint') as string
      expect(usageUrlFor(endpoint)).toBe('https://api.example.com/v1/usage')
    }
  })
})

describe('CC Switch v4.0.58 direct imports', () => {
  const base = {
    baseUrl: 'https://relay.test/api/v1/',
    providerName: '石头中转站',
    apiKey: 'sk-local-test',
    usageScript: '用量查询 🎯'
  }
  const shell = {
    platform: 'openai',
    model_families: ['gemini'],
    available_models: ['gemini-4-hydrogen', 'gemini-helium', 'gemini-helium']
  }
  function decode(encoded: string | null) {
    return new TextDecoder().decode(Uint8Array.from(atob(encoded!), c => c.charCodeAt(0)))
  }
  function link(group: CcSwitchGroup, app: CcSwitchClientType, model?: string, primary = true) {
    const client = getCompatibleCcSwitchClients(group, primary).find(item => item.app === app)!
    return new URL(buildCcSwitchImportDeeplink({
      ...base, group, clientType: app, apiFormat: client.apiFormat, model
    })).searchParams
  }

  it.each([
    ['openai', 'codex', 'openai_responses', '/v1'],
    ['openai', 'agy', 'openai_chat', ''],
    ['openai', 'opencode', 'openai_chat', '/v1'],
    ['openai', 'openclaw', 'openai_chat', '/v1'],
    ['openai', 'hermes', 'openai_chat', '/v1'],
    ['anthropic', 'claude', 'anthropic', ''],
    ['anthropic', 'opencode', 'anthropic', '/v1'],
    ['anthropic', 'openclaw', 'anthropic', ''],
    ['anthropic', 'hermes', 'anthropic', ''],
    ['gemini', 'gemini', 'gemini_native', ''],
    ['gemini', 'agy', 'gemini_native', ''],
    ['gemini', 'opencode', 'gemini_native', '/v1beta'],
    ['gemini', 'openclaw', 'gemini_native', '/v1beta'],
    ['antigravity', 'agy', 'gemini_native', '/antigravity'],
    ['antigravity', 'claude', 'anthropic', '/antigravity'],
    ['antigravity', 'gemini', 'gemini_native', '/antigravity'],
    ['grok', 'grokbuild', 'openai_responses', '/v1'],
    ['grok', 'agy', 'openai_chat', '']
  ] as const)('%s → %s uses %s', (platform, app, format, suffix) => {
    const query = link({ platform, available_models: ['custom-模型'] }, app)
    expect(Object.fromEntries(query)).toMatchObject({
      resource: 'provider', app, apiFormat: format, name: base.providerName, apiKey: base.apiKey,
      endpoint: 'https://relay.test/api' + suffix, model: 'custom-模型'
    })
    expect(decode(query.get('usageScript'))).toBe(base.usageScript)
    if (app === 'agy') {
      expect(query.get('configFormat')).toBe('json')
      expect(JSON.parse(decode(query.get('config')))).toEqual({
        gateway: { defaultModel: 'custom-模型', models: ['custom-模型'] }
      })
    }
  })

  it('uses real Gemini IDs through both Chat and Responses for an OpenAI relay', () => {
    const clients = getCompatibleCcSwitchClients(shell)
    expect(clients.map(c => c.app)).toEqual(['agy', 'codex', 'opencode', 'openclaw', 'hermes'])
    expect(clients.filter(c => c.recommended)).toEqual([clients[0]])
    expect(clients[0].supportsMultipleModels).toBe(true)
    expect(getDefaultCcSwitchModel(shell)).toBe('gemini-helium')
    const agy = link(shell, 'agy')
    expect(agy.get('model')).toBe('gemini-helium')
    expect(JSON.parse(decode(agy.get('config'))).gateway).toEqual({
      models: ['gemini-helium', 'gemini-4-hydrogen'], defaultModel: 'gemini-helium'
    })
    const codex = link(shell, 'codex', 'gemini-4-hydrogen')
    expect(codex.get('model')).toBe('gemini-4-hydrogen')
    const toml = JSON.parse(decode(codex.get('config'))).config
    expect(toml).toContain('model = "gemini-4-hydrogen"')
    expect(toml).not.toContain(OPENAI_CC_SWITCH_CODEX_MODEL)
  })

  it('orders the selected model first and only includes chat models in agy', () => {
    const group = { platform: 'openai', available_models: [
      'gpt-image-1', 'sora-2', 'veo-3', 'embedding-small', 'tts-1', 'whisper-1', 'gpt-6.3-astra', 'gpt-6', 'gpt-*', ''
    ] }
    expect(getDefaultCcSwitchModel(group)).toBe('gpt-6.3-astra')
    const params = link(group, 'agy', 'gpt-6')
    expect(JSON.parse(decode(params.get('config'))).gateway).toEqual({
      defaultModel: 'gpt-6', models: ['gpt-6', 'gpt-6.3-astra']
    })
    expect(getCompatibleCcSwitchClients(group)[0].app).toBe('codex')
    expect(getCompatibleCcSwitchClients(group).some(c => c.app === 'claude')).toBe(false)
    expect(link({ ...group, allow_messages_dispatch: true }, 'claude').get('app')).toBe('claude')
  })

  it('filters image models in standalone agy links and rejects an explicit image default', () => {
    const input = {
      ...base, platform: 'gemini', clientType: 'agy' as const,
      availableModels: ['gemini-4-image', 'gemini-helium', 'imagen-3']
    }
    const params = new URL(buildCcSwitchImportDeeplink(input)).searchParams
    expect(JSON.parse(decode(params.get('config'))).gateway).toEqual({
      defaultModel: 'gemini-helium', models: ['gemini-helium']
    })
    expect(() => buildCcSwitchImportDeeplink({ ...input, model: 'gemini-4-image' })).toThrow('Invalid CC Switch model')
  })

  it.each(['gpt-*', 'model?', 'gpt-\n6', 'x'.repeat(257), '界'.repeat(86)])('rejects invalid direct model IDs (%#)', model => {
    for (const clientType of ['agy', 'codex', 'opencode'] as const) {
      expect(() => buildCcSwitchImportDeeplink({
        ...base, platform: 'openai', clientType, model
      })).toThrow('Invalid CC Switch model')
    }
  })

  it('limits a legacy catalog and the final agy table including an extra selected model', () => {
    const limit = '界'.repeat(85) + 'x'
    const legacy = {
      platform: 'openai',
      routable_models: ['gpt-*', 'gpt-?', 'x'.repeat(257), limit + 'y', limit, 'gpt-6', ' GPT-6 ',
        ...Array.from({ length: 140 }, (_, i) => 'custom-' + i)]
    }
    const ids = getCcSwitchModels(legacy)
    expect(ids).toHaveLength(128)
    expect(ids.slice(0, 3)).toEqual([limit, 'gpt-6', 'custom-0'])
    const params = link(legacy, 'agy', 'custom-139')
    const gateway = JSON.parse(decode(params.get('config'))).gateway
    expect(gateway.defaultModel).toBe('custom-139')
    expect(gateway.models).toEqual(['custom-139', ...ids.slice(0, 127)])
    expect(link(legacy, 'codex', limit).get('model')).toBe(limit)
  })

  it('removes a Gemini version suffix from both Codex endpoint and embedded TOML', () => {
    const params = new URL(buildCcSwitchImportDeeplink({
      ...base, platform: 'openai', clientType: 'codex', baseUrl: '  https://relay.test/path/v1beta/  '
    })).searchParams
    expect(params.get('homepage')).toBe('https://relay.test/path/v1beta/')
    expect(params.get('endpoint')).toBe('https://relay.test/path')
    expect(JSON.parse(decode(params.get('config'))).config).toContain('base_url = "https://relay.test/path"')
  })

  it('never falls back to GPT for Gemini-only groups without a catalog', () => {
    expect(getDefaultCcSwitchModel({ ...shell, available_models: [] })).toBe('')
    expect(getDefaultCcSwitchModel({ platform: 'openai', routable_models: ['gemini-*'] })).toBe('')
    expect(getDefaultCcSwitchModel({ platform: 'openai', routable_models: ['gemini-4-hydrogen'] })).toBe('gemini-4-hydrogen')
    expect(getDefaultCcSwitchModel({ platform: 'anthropic', available_models: ['claude-sonnet-4'] })).toBe('claude-sonnet-4')
  })

  it('does not advertise agents for media, unknown or restricted groups', () => {
    expect(getCompatibleCcSwitchClients({ platform: 'openai', model_families: ['openai-image'] })).toEqual([])
    expect(getCompatibleCcSwitchClients({ platform: 'grok', available_models: ['grok-imagine-video'] })).toEqual([])
    expect(getCompatibleCcSwitchClients({ platform: 'unknown' })).toEqual([])
    expect(getCompatibleCcSwitchClients({ platform: 'anthropic', claude_code_only: true }).map(c => c.app)).toEqual(['claude'])
  })

  it.each(['deepseek', 'kimi', 'zhipu', 'minimax', 'opencode_go', 'command_code', 'cline'])('supports both protocols for %s', platform => {
    expect(link({ platform }, 'agy', 'model').get('apiFormat')).toBe('openai_chat')
    expect(link({ platform }, 'claude', 'model').get('apiFormat')).toBe('anthropic')
  })

  it('respects the composite dispatch gate and primary-only Gemini auth', () => {
    expect(getCompatibleCcSwitchClients({ platform: 'composite', model_families: ['openai-chat'] }).map(c => c.app)).not.toContain('claude')
    expect(getCompatibleCcSwitchClients({ platform: 'gemini' }, false).map(c => c.app)).not.toContain('gemini')
    expect(link({ platform: 'gemini' }, 'agy', 'gemini-helium', false).get('apiFormat')).toBe('openai_chat')
  })

  it('pins composite Codex to HTTP even when the caller requests WebSocket', () => {
    const group = { platform: 'composite', available_models: ['custom-模型'] }
    const params = new URL(buildCcSwitchImportDeeplink({
      ...base, group, clientType: 'codex-websocket'
    })).searchParams
    expect(params.get('app')).toBe('codex')
    expect(params.get('model')).toBe('custom-模型')
    expect(JSON.parse(decode(params.get('config'))).config).toContain('supports_websockets = false')
    expect(getCompatibleCcSwitchClients(group, false).map(c => c.app)).not.toContain('gemini')
  })

  it('rejects protocols unsupported by the receiving app', () => {
    expect(() => buildCcSwitchImportDeeplink({ ...base, clientType: 'agy', apiFormat: 'openai_responses' })).toThrow('protocol')
    expect(() => buildCcSwitchImportDeeplink({ ...base, clientType: 'hermes', apiFormat: 'gemini_native' })).toThrow('protocol')
  })

  it.each(['opencode', 'openclaw', 'hermes'] as const)('rejects dynamic references for %s', app => {
    expect(() => link(shell, app, '{env:MODEL}')).toThrow('literal')
  })
})
