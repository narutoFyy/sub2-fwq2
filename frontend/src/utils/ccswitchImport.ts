import type { Group, GroupPlatform } from '@/types'
import { buildCodexApiKeyAuthConfig } from '@/utils/codexAuthConfig'

export const OPENAI_CC_SWITCH_CODEX_MODEL = 'gpt-6.3-astra'
export const ANTHROPIC_CC_SWITCH_CLAUDE_MODEL = 'claude-opus-5-5'
export const GROK_CC_SWITCH_MODEL = 'grok-4.5'

export type CcSwitchClientType = 'claude' | 'codex' | 'gemini' | 'agy' | 'opencode' | 'openclaw' | 'hermes' | 'grokbuild'
// Transport variants are input choices only. CC Switch still receives app=codex.
export type CcSwitchImportTarget = CcSwitchClientType | 'codex-http' | 'codex-websocket'
export type CcSwitchApiFormat = 'anthropic' | 'openai_chat' | 'openai_responses' | 'gemini_native'
export type CcSwitchGroup = Pick<Group, 'platform'> & Partial<Pick<Group,
  'available_models' | 'routable_models' | 'model_families' | 'allow_messages_dispatch' | 'claude_code_only'
>>

export interface CcSwitchClient {
  app: CcSwitchClientType
  name: string
  apiFormat: CcSwitchApiFormat
  recommended: boolean
  supportsMultipleModels: boolean
}

export interface CcSwitchImportConfig {
  app: CcSwitchClientType
  apiFormat: CcSwitchApiFormat
  endpoint: string
  model?: string
}

export interface CcSwitchImportDeeplinkInput {
  baseUrl: string
  platform?: GroupPlatform | null
  clientType: CcSwitchImportTarget
  group?: CcSwitchGroup
  apiFormat?: CcSwitchApiFormat
  model?: string
  availableModels?: string[]
  providerName: string
  apiKey: string
  usageScript: string
}

// The provider URL can include a version segment, depending on its SDK.
export const CC_SWITCH_USAGE_SCRIPT = `({
    request: {
      url: "{{baseUrl}}".replace(/\\/+$/, "").replace(/\\/v1(beta)?$/, "") + "/v1/usage",
      method: "GET",
      headers: { "Authorization": "Bearer {{apiKey}}" }
    },
    extractor: function(response) {
      const remaining = response?.remaining ?? response?.quota?.remaining ?? response?.balance;
      const unit = response?.unit ?? response?.quota?.unit ?? "USD";
      return {
        isValid: response?.is_active ?? response?.isValid ?? true,
        remaining,
        unit
      };
    }
  })`

const clientNames: Record<CcSwitchClientType, string> = {
  agy: 'Antigravity', claude: 'Claude Code', codex: 'Codex', gemini: 'Gemini CLI',
  opencode: 'OpenCode', openclaw: 'OpenClaw', hermes: 'Hermes', grokbuild: 'Grok Build'
}

// Same limits as dto.AvailableModels, including legacy routable_models and manual input.
const modelEncoder = new TextEncoder()
const maxModels = 128

export function isConcreteCcSwitchModel(id: string): boolean {
  return !!id && !/[*?\p{Cc}]/u.test(id) && modelEncoder.encode(id).length <= 256
}

function concreteModels(values: string[]): string[] {
  const ids = new Map<string, string>()
  for (const value of values) {
    const id = value.trim()
    if (!isConcreteCcSwitchModel(id)) continue
    const key = id.toLowerCase()
    if (!ids.has(key)) ids.set(key, id)
    if (ids.size === maxModels) break
  }
  return [...ids.values()]
}

export function getCcSwitchModels(group: CcSwitchGroup): string[] {
  return concreteModels(group.available_models ?? group.routable_models ?? [])
}

// Do not choose media/embedding endpoints as a coding agent's default model.
export function isCcSwitchChatModel(id: string): boolean {
  return !/(?:^|\/)(?:dall-?e|imagen-|imagegen|sora-|veo-|grok-imagine|tts-|whisper-)|(?:^|[-/])(?:image|embedding|realtime|audio|tts|video)(?:-|$)/i.test(id)
}

function geminiOnly(group: CcSwitchGroup): boolean {
  const families = group.model_families?.filter(f => f !== 'openai-image')
  if (families?.length) return families.every(f => f === 'gemini')
  const models = getCcSwitchModels(group).filter(isCcSwitchChatModel)
  return models.length > 0 && models.every(id => /(^|\/)gemini-/i.test(id))
}

export function getDefaultCcSwitchModel(group: CcSwitchGroup): string {
  const models = getCcSwitchModels(group).filter(isCcSwitchChatModel)
  const preferred = [
    OPENAI_CC_SWITCH_CODEX_MODEL, 'gemini-helium', 'gemini-4-hydrogen',
    ANTHROPIC_CC_SWITCH_CLAUDE_MODEL, GROK_CC_SWITCH_MODEL
  ]
  if (models.length) return preferred.find(id => models.includes(id)) ?? models[0]
  // Older servers may have no catalog. Never infer GPT for a Gemini-only relay.
  if (group.routable_models?.length || group.available_models?.length) return ''
  if (group.platform === 'openai' && (!group.model_families?.length || group.model_families.includes('openai-chat'))) {
    return OPENAI_CC_SWITCH_CODEX_MODEL
  }
  if (group.platform === 'anthropic') return ANTHROPIC_CC_SWITCH_CLAUDE_MODEL
  if (group.platform === 'grok') return GROK_CC_SWITCH_MODEL
  return ''
}

function apiFormatFor(app: CcSwitchClientType, platform: GroupPlatform, primary = true): CcSwitchApiFormat {
  if (app === 'codex' || app === 'grokbuild') return 'openai_responses'
  if (app === 'claude' || platform === 'anthropic') return 'anthropic'
  if (app === 'gemini' || (primary && (platform === 'gemini' || platform === 'antigravity'))) return 'gemini_native'
  return 'openai_chat'
}

export function getCompatibleCcSwitchClients(group: CcSwitchGroup, primary = true): CcSwitchClient[] {
  const models = getCcSwitchModels(group)
  const families = group.model_families
  if ((families?.length && families.every(f => f === 'openai-image' || f === 'video-image')) ||
    (models.length && !models.some(isCcSwitchChatModel))) return []

  let apps: CcSwitchClientType[]
  switch (group.platform) {
    case 'openai':
      apps = geminiOnly(group) ? ['agy', 'codex'] : ['codex', 'agy']
      apps.push('opencode', 'openclaw', 'hermes')
      if (group.allow_messages_dispatch) apps.push('claude')
      break
    case 'gemini':
      // Only /v1 routes select extra groups by model. Google auth uses the primary group.
      apps = primary ? ['agy', 'gemini', 'opencode', 'openclaw'] : ['agy', 'opencode', 'openclaw']
      break
    case 'antigravity':
      apps = primary ? ['agy', 'claude', 'gemini'] : ['claude']
      break
    case 'anthropic':
      apps = ['claude', 'opencode', 'openclaw', 'hermes']
      break
    case 'grok':
      apps = ['grokbuild', 'agy', 'opencode', 'openclaw']
      break
    case 'deepseek':
    case 'kimi':
    case 'zhipu':
    case 'minimax':
    case 'opencode_go':
    case 'command_code':
    case 'cline':
    case 'composite':
      apps = ['agy', 'opencode', 'openclaw', 'hermes']
      if (group.platform === 'composite') {
        // Native Gemini auth uses the primary group, unlike /v1 model routing.
        apps.push('codex')
        if (primary) apps.push('gemini')
      }
      if (group.platform !== 'composite' || group.allow_messages_dispatch || (families?.length === 1 && families[0] === 'claude')) {
        apps.push('claude')
      }
      break
    default:
      return []
  }
  if (group.claude_code_only) apps = apps.filter(app => app === 'claude')
  return apps.map((app, index) => ({
    app, name: clientNames[app], apiFormat: apiFormatFor(app, group.platform, primary),
    recommended: index === 0, supportsMultipleModels: app === 'agy'
  }))
}

// CC Switch stores the supplied endpoint verbatim. OpenCode uses the versioned
// AI SDK baseURL even for Messages. OpenClaw and Hermes use the Anthropic SDK
// root instead. Both Google SDK adapters below expect the version in baseURL.
function endpointFor(baseUrl: string, platform: GroupPlatform, app: CcSwitchClientType, format: CcSwitchApiFormat): string {
  const base = baseUrl.trim().replace(/\/+$/, '')
  const root = base.replace(/\/v1(beta)?$/, '')
  if (platform === 'antigravity') return root.replace(/\/antigravity$/, '') + '/antigravity'
  if (app === 'codex') return base.replace(/\/v1beta$/, '')
  if (app === 'agy' || app === 'gemini' || app === 'claude') return root
  if (format === 'gemini_native') return root + '/v1beta'
  if (format === 'anthropic' && app !== 'opencode') return root
  return root + '/v1'
}

export function resolveCcSwitchImportConfig(
  platform: GroupPlatform | undefined | null,
  clientType: CcSwitchImportTarget,
  baseUrl: string,
  options: Pick<CcSwitchImportDeeplinkInput, 'group' | 'apiFormat' | 'model' | 'availableModels'> = {}
): CcSwitchImportConfig {
  const group = options.group ?? { platform: platform || 'anthropic', available_models: options.availableModels }
  // Earlier callers used "claude" as a placeholder for every non-Gemini platform.
  const legacy = clientType === 'claude' && !options.group && !options.apiFormat
  let app: CcSwitchClientType = clientType === 'codex-http' || clientType === 'codex-websocket'
    ? 'codex' : clientType
  if (legacy && group.platform === 'openai') app = 'codex'
  if (legacy && group.platform === 'grok') app = 'grokbuild'
  if (legacy && group.platform === 'gemini') app = 'gemini'
  const apiFormat = options.apiFormat ?? apiFormatFor(app, group.platform)
  // A legacy composite HTTP import supplied no group or catalog. Never
  // override a catalog or a manual selection in the universal dialog.
  const legacyComposite = app === 'codex' && group.platform === 'composite' && !options.group && !options.availableModels
  const model = options.model?.trim() || getDefaultCcSwitchModel(group) || (legacyComposite ? OPENAI_CC_SWITCH_CODEX_MODEL : undefined)
  return { app, apiFormat, endpoint: endpointFor(baseUrl, group.platform, app, apiFormat), model }
}

function utf8Base64(text: string): string {
  return btoa(Array.from(new TextEncoder().encode(text), byte => String.fromCharCode(byte)).join(''))
}

export function buildCcSwitchImportDeeplink(input: CcSwitchImportDeeplinkInput): string {
  const config = resolveCcSwitchImportConfig(input.platform, input.clientType, input.baseUrl, input)
  const { app, apiFormat, model, endpoint } = config
  if ((app === 'agy' && apiFormat !== 'gemini_native' && apiFormat !== 'openai_chat') ||
    (app === 'gemini' && apiFormat !== 'gemini_native') || (app === 'hermes' && apiFormat === 'gemini_native')) {
    throw new Error('Unsupported CC Switch protocol')
  }
  if (['opencode', 'openclaw', 'hermes'].includes(app) &&
    [input.providerName, input.apiKey, endpoint, model].some(value => value && /\$\{|\{env:|\{file:/.test(value))) {
    throw new Error('CC Switch requires literal provider settings')
  }
  if ((model && !isConcreteCcSwitchModel(model)) || (app === 'codex' && !model) ||
    (app === 'agy' && model && !isCcSwitchChatModel(model))) {
    throw new Error('Invalid CC Switch model')
  }
  const entries: [string, string][] = [
    ['resource', 'provider'], ['app', app], ['apiFormat', apiFormat],
    ['name', input.providerName], ['homepage', input.baseUrl.trim()], ['endpoint', endpoint],
    ['apiKey', input.apiKey], ['configFormat', 'json'], ['usageEnabled', 'true'],
    ['usageScript', utf8Base64(input.usageScript)], ['usageAutoInterval', '30']
  ]
  if (model) entries.push(['model', model])
  if (app === 'agy' && model) {
    const all = input.group ? getCcSwitchModels(input.group) : concreteModels(input.availableModels ?? [])
    const models = concreteModels([model, ...all.filter(isCcSwitchChatModel)])
    // Leave option defaults (including Gemini 4 effort variants) to CC Switch.
    entries.push(['config', utf8Base64(JSON.stringify({ gateway: { models, defaultModel: model } }))])
  }

  if (config.app === 'codex') {
    // CC Switch's embedded-config import preserves provider auth and headers.
    // It deliberately leaves global [features] settings to the user.
    // Composite Responses WS cannot reach every target. Pin those links to
    // HTTP even if an older caller passes the WebSocket variant.
    const composite = (input.group?.platform ?? input.platform) === 'composite'
    const transport = composite || input.clientType === 'codex-http' || input.clientType === 'codex-websocket'
      ? `supports_websockets = ${!composite && input.clientType === 'codex-websocket'}\n`
      : ''
    const codexConfig = `model_provider = "sub2api"
model = ${JSON.stringify(config.model)}
web_search = "live"

[model_providers.sub2api]
name = "Sub2API"
base_url = ${JSON.stringify(config.endpoint)}
wire_api = "responses"
${transport}${buildCodexApiKeyAuthConfig(input.apiKey)}
`
    entries.push(['config', utf8Base64(JSON.stringify({ config: codexConfig }))])
  }

  return `ccswitch://v1/import?${new URLSearchParams(entries).toString()}`
}
