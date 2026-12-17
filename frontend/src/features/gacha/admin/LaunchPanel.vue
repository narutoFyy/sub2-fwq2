<template>
  <section class="space-y-3" data-test="gacha-admin-launch">
    <p class="text-sm text-gray-600 dark:text-gray-300">
      {{ t('gachaAdmin.launch.intro', { threshold: money(config.launch_threshold), tickets: config.launch_tickets }) }}
    </p>
    <p v-if="config.launch_tickets <= 0" class="rounded-lg bg-amber-50 px-4 py-2.5 text-sm text-amber-800 dark:bg-amber-900/20 dark:text-amber-300">
      {{ t('gachaAdmin.launch.disabled') }}
    </p>

    <div class="flex flex-wrap items-center gap-2">
      <button type="button" class="btn btn-secondary btn-sm" :disabled="!pendingIds.length" @click="selected = [...pendingIds]">
        {{ t('gachaAdmin.launch.selectPending') }}
      </button>
      <button v-if="selected.length" type="button" class="btn btn-secondary btn-sm" @click="selected = []">
        {{ t('gachaAdmin.launch.clearSelection') }}
      </button>
      <button
        type="button"
        class="btn btn-primary btn-sm ml-auto"
        :disabled="!selectedPending.length || busy || config.launch_tickets <= 0"
        data-test="gacha-admin-launch-submit"
        @click="confirmOpen = true"
      >
        {{ t('gachaAdmin.launch.submit', { count: selectedPending.length }) }}
      </button>
    </div>

    <DataTable
      v-model:selected-keys="selected"
      :columns="columns"
      :data="rows"
      :loading="loading"
      row-key="user_id"
      selectable
      :selection-label="(row: GachaLaunchCandidate) => row.email || String(row.user_id)"
    >
      <template #cell-user="{ row }">
        <div class="min-w-0">
          <span class="block truncate text-sm text-gray-900 dark:text-white">{{ row.email || '-' }}</span>
          <span class="block font-mono text-xs text-gray-500 dark:text-dark-400">{{ t('gachaAdmin.user', { id: row.user_id }) }}</span>
        </div>
      </template>
      <template #cell-net_inflow="{ row }">
        <span class="tabular-nums text-sm font-medium text-gray-900 dark:text-white">¥{{ money(row.net_inflow) }}</span>
      </template>
      <template #cell-admin_inflow="{ row }">
        <span class="tabular-nums text-sm text-gray-600 dark:text-gray-300">¥{{ money(row.admin_inflow) }}</span>
      </template>
      <template #cell-status="{ row }">
        <span :class="['badge', row.already_given ? 'badge-success' : 'badge-gray']">
          {{ row.already_given ? t('gachaAdmin.launch.given') : t('gachaAdmin.launch.pending') }}
        </span>
      </template>
      <template #empty>
        <p class="py-10 text-center text-sm text-gray-500 dark:text-dark-400">{{ t('gachaAdmin.launch.empty') }}</p>
      </template>
    </DataTable>

    <ConfirmDialog
      :show="confirmOpen"
      :title="t('gachaAdmin.launch.confirmTitle')"
      :message="t('gachaAdmin.launch.confirmMessage', { count: selectedPending.length, tickets: config.launch_tickets })"
      @confirm="submit"
      @cancel="confirmOpen = false"
    />
  </section>
</template>

<script setup lang="ts">
import { computed, onMounted, ref } from 'vue'
import { useI18n } from 'vue-i18n'
import DataTable from '@/components/common/DataTable.vue'
import ConfirmDialog from '@/components/common/ConfirmDialog.vue'
import type { Column } from '@/components/common/types'
import type { GachaConfig, GachaLaunchCandidate } from '@/api/admin/gacha'
import { useAppStore } from '@/stores/app'
import { extractApiErrorMessage } from '@/utils/apiError'
import { money, useGachaAdminApi } from './useGachaAdmin'

defineProps<{ config: GachaConfig }>()
const emit = defineEmits<{ changed: [] }>()

const { t } = useI18n()
const api = useGachaAdminApi()
const appStore = useAppStore()

const rows = ref<GachaLaunchCandidate[]>([])
const loading = ref(false)
const busy = ref(false)
const confirmOpen = ref(false)
const selected = ref<Array<string | number>>([])

const columns = computed<Column[]>(() => [
  { key: 'user', label: t('gachaAdmin.launch.columns.user') },
  { key: 'net_inflow', label: t('gachaAdmin.launch.columns.net') },
  { key: 'admin_inflow', label: t('gachaAdmin.launch.columns.admin') },
  { key: 'status', label: t('gachaAdmin.launch.columns.status') }
])

const pendingIds = computed(() => rows.value.filter((r) => !r.already_given).map((r) => r.user_id))

// 已经送过的勾上了也不会重复发，按钮上的人数只算没送过的
const selectedPending = computed(() => {
  const pending = new Set(pendingIds.value)
  return selected.value.map(Number).filter((id) => pending.has(id))
})

async function load() {
  loading.value = true
  try {
    rows.value = await api.listLaunchCandidates()
  } catch (err) {
    appStore.showError(extractApiErrorMessage(err, t('gachaAdmin.loadFailed')))
  } finally {
    loading.value = false
  }
}

async function submit() {
  confirmOpen.value = false
  busy.value = true
  try {
    const res = await api.grantLaunch(selectedPending.value)
    appStore.showSuccess(t('gachaAdmin.launch.result', { granted: res.granted.length, skipped: res.skipped.length }))
    selected.value = []
    emit('changed')
    await load()
  } catch (err) {
    appStore.showError(extractApiErrorMessage(err, t('common.error')))
  } finally {
    busy.value = false
  }
}

onMounted(load)
</script>
