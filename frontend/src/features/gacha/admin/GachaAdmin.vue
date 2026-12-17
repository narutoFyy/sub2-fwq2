<template>
  <div class="space-y-5">
    <div class="flex flex-wrap items-center justify-between gap-3">
      <div class="flex flex-wrap items-center gap-3">
        <span
          v-if="config"
          class="inline-flex items-center gap-2 rounded-full px-3 py-1 text-sm font-medium"
          :class="config.enabled
            ? 'bg-emerald-50 text-emerald-700 dark:bg-emerald-900/30 dark:text-emerald-300'
            : 'bg-gray-100 text-gray-600 dark:bg-dark-700 dark:text-dark-300'"
          data-test="gacha-admin-status"
        >
          <span class="h-1.5 w-1.5 rounded-full" :class="config.enabled ? 'bg-emerald-500' : 'bg-gray-400'"></span>
          {{ config.enabled ? t('gachaAdmin.status.on') : t('gachaAdmin.status.off') }}
        </span>
        <button
          v-if="config && !config.enabled && tab !== 'config'"
          type="button"
          class="text-sm font-medium text-primary-600 hover:underline dark:text-primary-400"
          @click="tab = 'config'"
        >
          {{ t('gachaAdmin.status.open') }}
        </button>
      </div>
      <button type="button" class="btn btn-secondary btn-sm inline-flex items-center gap-1.5" :disabled="loading" @click="refreshAll">
        <Icon name="refresh" size="sm" :class="loading ? 'animate-spin' : ''" />
        {{ t('gachaAdmin.refresh') }}
      </button>
    </div>

    <div class="overflow-x-auto">
      <div class="tabs inline-flex min-w-max" role="tablist" :aria-label="t('gachaAdmin.title')">
        <button
          v-for="item in tabs"
          :key="item.key"
          type="button"
          role="tab"
          class="tab inline-flex items-center gap-1.5"
          :class="tab === item.key ? 'tab-active' : ''"
          :aria-selected="tab === item.key"
          :data-test="`gacha-admin-tab-${item.key}`"
          @click="tab = item.key"
        >
          {{ item.label }}
          <span
            v-if="item.badge"
            class="rounded-full bg-amber-100 px-1.5 text-xs font-semibold tabular-nums text-amber-700 dark:bg-amber-900/40 dark:text-amber-300"
          >
            {{ item.badge }}
          </span>
        </button>
      </div>
    </div>

    <p v-if="loadError" class="rounded-lg border border-red-200 bg-red-50 px-4 py-3 text-sm text-red-700 dark:border-red-900/50 dark:bg-red-900/20 dark:text-red-300">
      {{ loadError }}
    </p>

    <div v-if="!config && loading" class="flex justify-center py-16">
      <div class="h-7 w-7 animate-spin rounded-full border-2 border-primary-500 border-t-transparent"></div>
    </div>

    <template v-else-if="config">
      <OverviewPanel v-if="tab === 'overview'" :overview="overview" :config="config" @go="tab = $event" />
      <GrantsPanel v-else-if="tab === 'grants'" :config="config" @changed="loadOverview" />
      <DrawsPanel v-else-if="tab === 'draws'" />
      <VouchersPanel v-else-if="tab === 'vouchers'" :config="config" @changed="loadOverview" />
      <LaunchPanel v-else-if="tab === 'launch'" :config="config" @changed="loadOverview" />
      <ConfigPanel v-else-if="tab === 'config'" :config="config" @saved="onConfigSaved" />
    </template>
  </div>
</template>

<script setup lang="ts">
import { computed, onMounted, ref } from 'vue'
import { useI18n } from 'vue-i18n'
import Icon from '@/components/icons/Icon.vue'
import type { GachaConfig, GachaOverview } from '@/api/admin/gacha'
import { extractApiErrorMessage } from '@/utils/apiError'
import { useGachaAdminApi, type GachaAdminTab } from './useGachaAdmin'
import OverviewPanel from './OverviewPanel.vue'
import GrantsPanel from './GrantsPanel.vue'
import DrawsPanel from './DrawsPanel.vue'
import VouchersPanel from './VouchersPanel.vue'
import LaunchPanel from './LaunchPanel.vue'
import ConfigPanel from './ConfigPanel.vue'

const { t } = useI18n()
const api = useGachaAdminApi()

const tab = ref<GachaAdminTab>('overview')
const config = ref<GachaConfig | null>(null)
const overview = ref<GachaOverview | null>(null)
const loading = ref(false)
const loadError = ref('')

const tabs = computed(() => [
  { key: 'overview' as const, label: t('gachaAdmin.tabs.overview'), badge: 0 },
  { key: 'grants' as const, label: t('gachaAdmin.tabs.grants'), badge: 0 },
  { key: 'draws' as const, label: t('gachaAdmin.tabs.draws'), badge: 0 },
  { key: 'vouchers' as const, label: t('gachaAdmin.tabs.vouchers'), badge: overview.value?.pending_ur_vouchers ?? 0 },
  { key: 'launch' as const, label: t('gachaAdmin.tabs.launch'), badge: 0 },
  { key: 'config' as const, label: t('gachaAdmin.tabs.config'), badge: 0 }
])

async function loadOverview() {
  try {
    overview.value = await api.getOverview()
  } catch (err) {
    loadError.value = extractApiErrorMessage(err, t('gachaAdmin.loadFailed'))
  }
}

async function refreshAll() {
  loading.value = true
  loadError.value = ''
  try {
    const [cfg, ov] = await Promise.all([api.getConfig(), api.getOverview()])
    config.value = cfg
    overview.value = ov
  } catch (err) {
    loadError.value = extractApiErrorMessage(err, t('gachaAdmin.loadFailed'))
  } finally {
    loading.value = false
  }
}

function onConfigSaved(saved: GachaConfig) {
  config.value = saved
  void loadOverview()
}

onMounted(refreshAll)
</script>
