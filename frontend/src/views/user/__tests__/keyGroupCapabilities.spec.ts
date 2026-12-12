import { describe, expect, it } from 'vitest'

import {
  extraGroupOptions,
  groupConflictKeys,
  groupsConflict,
  hasSelectedGroupConflict,
  keepCompatibleExtraGroupIds
} from '../keyGroupCapabilities'

const groups = [
  { id: 15, platform: 'openai', model_families: ['openai-chat'] },
  { id: 16, platform: 'openai', model_families: ['openai-chat'] },
  { id: 55, platform: 'openai', model_families: ['openai-chat'] },
  { id: 45, platform: 'openai', model_families: ['openai-image'] },
  { id: 59, platform: 'openai', model_families: ['openai-image'] },
  { id: 61, platform: 'openai', model_families: ['gemini'] },
  { id: 20, platform: 'anthropic', model_families: ['claude'] },
  { id: 29, platform: 'grok', model_families: ['grok'] }
]

describe('API key group model-family selection', () => {
  it('hides conflicting GPT groups while keeping image, Gemini, and Claude groups visible', () => {
    const visible = extraGroupOptions(groups, 16, []).map((group) => group.id)

    expect(visible).toEqual([45, 59, 61, 20, 29])
  })

  it('hides another image group after selection and shows it again after unchecking', () => {
    expect(extraGroupOptions(groups, 16, [45]).map((group) => group.id)).toEqual([45, 61, 20, 29])
    expect(extraGroupOptions(groups, 16, []).map((group) => group.id)).toContain(59)
  })

  it('removes extras that conflict with a newly selected primary group', () => {
    expect(keepCompatibleExtraGroupIds(groups, 15, [16, 45, 61, 20])).toEqual([45, 61, 20])
  })

  it('keeps legacy conflicting selections visible and reports the conflict', () => {
    expect(extraGroupOptions(groups, 15, [16, 45]).map((group) => group.id)).toEqual([16, 45, 61, 20, 29])
    expect(hasSelectedGroupConflict(groups, 15, [16, 45])).toBe(true)
  })

  it('uses platform as a fallback when capability metadata is absent', () => {
    expect(groupsConflict(
      { id: 1, platform: 'openai' },
      { id: 2, platform: 'openai' }
    )).toBe(true)
    expect(groupsConflict(
      { id: 1, platform: 'openai' },
      { id: 2, platform: 'anthropic' }
    )).toBe(false)
    expect(groupConflictKeys({ id: 1, platform: 'anthropic' })).toEqual(['claude'])
    expect(groupConflictKeys({ id: 1, platform: '' })).toEqual([])
    expect(groupsConflict(
      { id: 1, platform: 'antigravity' },
      { id: 2, platform: 'gemini' }
    )).toBe(true)
  })
})
