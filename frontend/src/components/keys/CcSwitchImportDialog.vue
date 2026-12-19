<script setup lang="ts">
import { computed, onMounted, onUnmounted, ref, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import BaseDialog from '@/components/common/BaseDialog.vue'
import Icon from '@/components/icons/Icon.vue'
import { useClipboard } from '@/composables/useClipboard'
import { useAppStore } from '@/stores/app'
import { useGuideStore } from '@/features/onboarding/guideStore'
import { guideCopyEn } from '@/features/onboarding/copy'
import { buildCcSwitchBlock, CC_SWITCH_FALLBACK_VERSION, CC_SWITCH_RELEASES } from '@/features/onboarding/downloads'
import { loadCcSwitchManifest } from '@/features/onboarding/useDownloadResources'
import { detectArch, detectOS } from '@/features/onboarding/platform'
import type { ApiKey, Group, PublicSettings } from '@/types'
import {
  buildCcSwitchImportDeeplink, CC_SWITCH_USAGE_SCRIPT,
  getCcSwitchModels, getCompatibleCcSwitchClients, getDefaultCcSwitchModel, isCcSwitchChatModel, isConcreteCcSwitchModel,
  type CcSwitchClient, type CcSwitchImportTarget
} from '@/utils/ccswitchImport'

const props = defineProps<{
  row: ApiKey
  groups: Group[]
  loading: boolean
  groupsLoadFailed: boolean
  settings: PublicSettings | null
}>()
const emit = defineEmits<{ close: [] }>()
const { t } = useI18n()
const app = useAppStore()
const guide = useGuideStore()
const { copyToClipboard } = useClipboard()
const primary = props.row.group_id ?? props.row.group?.id ?? props.row.group_ids?.[0]
const ids = [...new Set([
  primary, ...(props.row.group_ids ?? []), ...(props.row.extra_group_ids ?? [])
].filter((id): id is number => id != null))]
const selectedId = ref<number | undefined>(primary ?? ids[0])
// A successful /groups/available response is authoritative, even when empty.
const groups = computed(() => ids.map(id => {
  const item = props.groupsLoadFailed && id === props.row.group?.id
    ? props.row.group
    : props.groups.find(candidate => candidate.id === id)
  return item?.status == null || item.status === 'active' ? item : undefined
}))
watch(groups, items => {
  if (!items.some(item => item && item.id === selectedId.value)) {
    selectedId.value = items.find(item => item != null)?.id
  }
}, { immediate: true })
const group = computed(() => groups.value.find(item => item?.id === selectedId.value))
const isPrimary = computed(() => selectedId.value === primary)
type ImportChoice = Omit<CcSwitchClient, 'app'> & { app: CcSwitchImportTarget }
const clients = computed<ImportChoice[]>(() => {
  const selected = group.value
  if (!selected) return []
  return getCompatibleCcSwitchClients(selected, isPrimary.value).flatMap<ImportChoice>(client => {
    if (client.app !== 'codex') return [client]
    const http = { ...client, name: t('keys.ccsClientSelect.codexHttp') }
    if (selected.platform !== 'openai') return [http]
    return [http, {
      ...client, app: 'codex-websocket', name: t('keys.ccsClientSelect.codexWebSocket'), recommended: false
    }]
  })
})
const models = computed(() => group.value ? getCcSwitchModels(group.value).filter(isCcSwitchChatModel) : [])
const model = ref('')
const copyApp = ref<CcSwitchImportTarget>()
const canImport = computed(() => isConcreteCcSwitchModel(model.value) && isCcSwitchChatModel(model.value))
const download = ref(CC_SWITCH_RELEASES + '/latest')

watch(group, value => {
  model.value = value ? getDefaultCcSwitchModel(value) : ''
  copyApp.value = clients.value[0]?.app
}, { immediate: true })

let disposed = false
onMounted(async () => {
  guide.importDialogOpen = true
  const os = detectOS()
  if (os === 'unknown' || os === 'mobile') return
  const [arch, manifest] = await Promise.all([detectArch(os).catch(() => 'unknown' as const), loadCcSwitchManifest()])
  if (disposed) return
  const block = buildCcSwitchBlock({ os, arch }, manifest, guideCopyEn)
  if (block.type === 'download' && block.primary) download.value = block.primary.href
})
onUnmounted(() => {
  disposed = true
  guide.importDialogOpen = false
})

function importClient(client: ImportChoice, copy = false) {
  if (!group.value || !canImport.value) return
  copyApp.value = client.app
  const site = props.settings?.site_name?.trim() || 'sub2api'
  let link: string
  try {
    link = buildCcSwitchImportDeeplink({
      baseUrl: props.settings?.api_base_url?.trim() || window.location.origin,
      providerName: ids.length > 1 ? site + ' · ' + group.value.name : site,
      apiKey: props.row.key,
      group: group.value,
      clientType: client.app === 'codex' ? 'codex-http' : client.app,
      apiFormat: client.apiFormat,
      model: model.value,
      usageScript: CC_SWITCH_USAGE_SCRIPT
    })
  } catch {
    app.showError(t('keys.ccsClientSelect.invalid'))
    return
  }
  if (copy) {
    void copyToClipboard(link, t('keys.ccsClientSelect.copied'))
    return
  }
  try {
    window.open(link, '_self')
    if (guide.active && guide.step === 'import') {
      guide.go('imported')
      emit('close')
    }
  } catch {
    app.showError(t('keys.ccSwitchNotInstalled'))
  }
}

function copyLink() {
  const client = clients.value.find(item => item.app === copyApp.value)
  if (client) importClient(client, true)
}
</script>

<template>
  <BaseDialog :show="true" :title="t('keys.ccsClientSelect.title')" width="normal" @close="emit('close')">
    <div class="space-y-4 text-sm text-gray-900 dark:text-white">
      <p v-if="loading">{{ t('common.loading') }}</p>
      <template v-else>
        <label v-if="ids.length > 1" class="block">
          <span class="mb-1.5 block text-[13px] font-medium">{{ t('keys.ccsClientSelect.group') }}</span>
          <select v-model="selectedId" class="input w-full truncate" data-test="ccs-group">
            <option v-for="(id, i) in ids" :key="id" :value="id" :disabled="!groups[i]">
              {{ groups[i]?.name || t('keys.ccsClientSelect.unavailable') }}
            </option>
          </select>
        </label>
        <p v-if="!group" class="text-gray-500">{{ t('keys.ccsClientSelect.noGroup') }}</p>
        <p v-else-if="!clients.length" class="text-gray-500">{{ t('keys.ccsClientSelect.unsupported') }}</p>
        <template v-else>
          <label class="block">
            <span class="mb-1.5 block text-[13px] font-medium">{{ t('keys.ccsClientSelect.model') }}</span>
            <select v-if="models.length > 1" v-model="model" class="input w-full truncate font-mono" data-test="ccs-model">
              <option v-for="id in models" :key="id" :value="id">{{ id }}</option>
            </select>
            <span v-else-if="models.length" class="block break-all font-mono">{{ model }}</span>
            <input v-else v-model.trim="model" class="input w-full font-mono" data-test="ccs-manual"
              :placeholder="t('keys.ccsClientSelect.enterModel')" autocomplete="off" />
          </label>
          <p v-if="!isPrimary && ['gemini', 'antigravity'].includes(group.platform)" class="text-xs text-gray-500 dark:text-gray-400">
            {{ group.platform === 'antigravity' ? t('keys.ccsClientSelect.primaryOnly') : t('keys.ccsClientSelect.geminiPrimaryOnly') }}
          </p>
          <div>
            <p class="mb-1.5 block text-[13px] font-medium">{{ t('keys.ccsClientSelect.description') }}</p>
            <div class="grid grid-cols-1 gap-2 sm:grid-cols-2">
              <button v-for="client in clients" :key="client.app" type="button" :data-client="client.app"
                :disabled="!canImport" @click="importClient(client)"
                class="group flex min-w-0 flex-col gap-1 rounded-xl border border-gray-200 p-3 text-left transition-colors hover:border-gray-400 hover:bg-gray-50 focus-visible:ring-2 focus-visible:ring-gray-400 disabled:opacity-50 dark:border-dark-600 dark:hover:border-dark-400 dark:hover:bg-dark-700">
                <span class="flex w-full flex-wrap items-center gap-1.5 font-semibold">
                  {{ client.name }}
                  <span v-if="client.recommended" class="rounded-full bg-gray-900 px-2 py-0.5 text-[10px] font-medium text-white dark:bg-white dark:text-gray-900">
                    {{ t('keys.ccsClientSelect.recommended') }}
                  </span>
                  <Icon v-else name="arrowRight" size="xs" class="ml-auto text-gray-400 group-hover:text-current" />
                </span>
                <span class="text-xs text-gray-500 dark:text-gray-400">
                  {{ t('keys.ccsClientSelect.protocol.' + client.apiFormat) }}
                  <template v-if="client.app === 'codex'"> · {{ t('keys.ccsClientSelect.codexHttpDesc') }}</template>
                  <template v-if="client.app === 'codex-websocket'"> · {{ t('keys.ccsClientSelect.codexWebSocketDesc') }}</template>
                  <template v-if="client.supportsMultipleModels && models.length > 1">
                    · {{ t('keys.ccsClientSelect.multiple') }}
                  </template>
                </span>
              </button>
            </div>
          </div>
        </template>
      </template>
      <p class="text-xs leading-5 text-gray-500 dark:text-gray-400">
        {{ t('keys.ccsClientSelect.version', { version: CC_SWITCH_FALLBACK_VERSION }) }}
        <a :href="download" target="_blank" rel="noopener noreferrer" class="inline-flex items-center gap-1 text-gray-900 underline underline-offset-2 dark:text-white">
          {{ t('keys.ccsClientSelect.download') }}<Icon name="externalLink" size="xs" />
        </a>
      </p>
    </div>
    <template v-if="!loading && clients.length" #footer>
      <div class="w-full space-y-2">
        <div class="flex flex-wrap items-center gap-2">
          <select v-model="copyApp" class="input min-w-0 flex-1 basis-28 truncate" data-test="ccs-copy-app"
            :aria-label="t('keys.ccsClientSelect.copyClient')">
            <option v-for="client in clients" :key="client.app" :value="client.app">{{ client.name }}</option>
          </select>
          <button type="button" class="btn btn-primary gap-1.5" data-test="ccs-copy" :disabled="!canImport" @click="copyLink">
            <Icon name="copy" size="sm" />{{ t('keys.ccsClientSelect.copy') }}
          </button>
        </div>
        <p class="text-xs text-gray-500 dark:text-gray-400">{{ t('keys.ccsClientSelect.secret') }}</p>
      </div>
    </template>
  </BaseDialog>
</template>
