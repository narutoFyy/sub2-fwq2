import type { GroupPlatform } from '@/types'

export interface KeyGroupCapabilities {
  id: number
  platform: GroupPlatform
  model_families?: string[]
}

export function groupConflictKeys(group: KeyGroupCapabilities): string[] {
  const families = (group.model_families ?? []).filter((family) => family.trim().length > 0)
  if (families.length > 0) return families

  const platform = group.platform.toLowerCase()
  if (platform === '') return []
  switch (platform) {
    case 'anthropic': return ['claude']
    case 'gemini':
    case 'antigravity': return ['gemini']
    case 'grok': return ['grok']
    case 'minimax': return ['minimax']
    default: return [`platform:${platform}`]
  }
}

export function groupsConflict(first: KeyGroupCapabilities, second: KeyGroupCapabilities): boolean {
  const secondKeys = new Set(groupConflictKeys(second))
  return groupConflictKeys(first).some((key) => secondKeys.has(key))
}

export function extraGroupOptions<T extends KeyGroupCapabilities>(
  groups: T[],
  primaryGroupId: number | null,
  selectedExtraGroupIds: number[]
): T[] {
  if (primaryGroupId === null) return []

  const selectedIds = new Set(selectedExtraGroupIds)
  const primary = groups.find((group) => group.id === primaryGroupId)
  return groups.filter((group) => {
    if (group.id === primaryGroupId) return false
    if (selectedIds.has(group.id)) return true
    if (!primary || groupsConflict(primary, group)) return false

    return !selectedExtraGroupIds.some((id) => {
      const selected = groups.find((candidate) => candidate.id === id)
      return selected !== undefined && groupsConflict(selected, group)
    })
  })
}

export function hasSelectedGroupConflict(
  groups: KeyGroupCapabilities[],
  primaryGroupId: number | null,
  selectedExtraGroupIds: number[]
): boolean {
  const selected = selectedExtraGroupIds
    .map((id) => groups.find((group) => group.id === id))
    .filter((group): group is KeyGroupCapabilities => group !== undefined)
  const primary = groups.find((group) => group.id === primaryGroupId)

  if (primary && selected.some((group) => groupsConflict(primary, group))) return true
  return selected.some((group, index) => selected.slice(index + 1).some((other) => groupsConflict(group, other)))
}

export function keepCompatibleExtraGroupIds(
  groups: KeyGroupCapabilities[],
  primaryGroupId: number | null,
  selectedExtraGroupIds: number[]
): number[] {
  if (primaryGroupId === null) return []
  const primary = groups.find((group) => group.id === primaryGroupId)
  if (!primary) return []

  const kept: KeyGroupCapabilities[] = []
  for (const id of selectedExtraGroupIds) {
    const candidate = groups.find((group) => group.id === id)
    if (!candidate || candidate.id === primaryGroupId || groupsConflict(primary, candidate)) continue
    if (kept.some((group) => groupsConflict(group, candidate))) continue
    kept.push(candidate)
  }
  return kept.map((group) => group.id)
}
