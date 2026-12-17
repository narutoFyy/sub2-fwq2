<template>
  <section class="space-y-3" data-test="gacha-admin-vouchers">
    <p class="text-sm text-gray-600 dark:text-gray-300">{{ t('gachaAdmin.vouchers.intro', { amount: money(config.ur_fallback_amount) }) }}</p>

    <div class="flex flex-wrap items-center gap-3">
      <select v-model="statusFilter" class="input w-44" @change="reload">
        <option value="">{{ t('gachaAdmin.vouchers.allStatus') }}</option>
        <option v-for="s in statuses" :key="s" :value="s">{{ t(`gachaAdmin.vouchers.status.${s}`) }}</option>
      </select>
      <input
        v-model="userFilter"
        type="text"
        inputmode="numeric"
        class="input w-36"
        :placeholder="t('gachaAdmin.filterUser')"
        @change="reload"
      />
    </div>

    <DataTable :columns="columns" :data="rows" :loading="loading" row-key="id">
      <template #cell-user="{ row }">
        <UserRef :id="row.user_id" :email="row.user_email" @filter="filterByUser" />
      </template>
      <template #cell-issue_month="{ row }">
        <span class="font-mono text-sm text-gray-700 dark:text-gray-300">{{ row.issue_month }}</span>
      </template>
      <template #cell-created_at="{ row }">
        <span class="text-sm text-gray-700 dark:text-gray-300">{{ formatDateTime(row.created_at) }}</span>
      </template>
      <template #cell-status="{ row }">
        <span :class="['badge', statusBadge(row.status)]">{{ t(`gachaAdmin.vouchers.status.${row.status}`) }}</span>
        <div v-if="row.recovery_requested_at" class="mt-1 text-xs">
          <span :class="['badge', row.recovered_at ? 'badge-gray' : 'badge-warning']">
            {{ t(row.recovered_at ? 'gachaAdmin.vouchers.recovered' : 'gachaAdmin.vouchers.status.recovery') }}
          </span>
          <span class="ml-1">{{ t('gachaAdmin.vouchers.refundOrder', { id: row.recovery_order_id }) }}</span>
        </div>
        <span v-if="row.delivered_at" class="mt-0.5 block text-xs text-gray-500 dark:text-dark-400">{{ formatDateTime(row.delivered_at) }}</span>
      </template>
      <template #cell-note="{ row }">
        <span class="block max-w-xs whitespace-pre-wrap break-words text-sm text-gray-600 dark:text-gray-300">{{ row.note || '-' }}</span>
      </template>
      <template #cell-actions="{ row }">
        <div v-if="row.status === 'pending'" class="flex gap-2">
          <button type="button" class="btn btn-primary btn-sm" @click="open(row, 'deliver')">{{ t('gachaAdmin.vouchers.deliver') }}</button>
          <button type="button" class="btn btn-secondary btn-sm text-red-600 dark:text-red-400" @click="open(row, 'revoke')">{{ t('gachaAdmin.vouchers.revoke') }}</button>
        </div>
        <button
          v-else-if="row.status === 'delivered' && row.recovery_requested_at && !row.recovered_at"
          type="button"
          class="btn btn-primary btn-sm"
          :disabled="busy"
          data-test="gacha-recover"
          @click="recover(row)"
        >{{ t('gachaAdmin.vouchers.recover') }}</button>
        <span v-else class="text-sm text-gray-400">-</span>
      </template>
    </DataTable>

    <Pagination
      v-if="total > 0"
      :page="page"
      :total="total"
      :page-size="pageSize"
      @update:page="onPage"
      @update:page-size="onPageSize"
    />

    <BaseDialog
      :show="!!editing"
      :title="action === 'deliver' ? t('gachaAdmin.vouchers.deliverTitle') : t('gachaAdmin.vouchers.revokeTitle')"
      width="narrow"
      @close="editing = null"
    >
      <div v-if="editing" class="space-y-3">
        <p class="text-sm text-gray-600 dark:text-gray-300">
          {{ editing.user_email || t('gachaAdmin.user', { id: editing.user_id }) }} · {{ editing.issue_month }}
        </p>
        <p v-if="action === 'revoke'" class="text-sm text-red-600 dark:text-red-400">{{ t('gachaAdmin.vouchers.revokeMessage') }}</p>
        <div>
          <label class="input-label" for="gacha-voucher-note">
            {{ action === 'deliver' ? t('gachaAdmin.vouchers.note') : t('gachaAdmin.vouchers.revokeNote') }}
          </label>
          <textarea
            id="gacha-voucher-note"
            v-model="note"
            rows="3"
            maxlength="500"
            class="input text-sm"
            :placeholder="action === 'deliver' ? t('gachaAdmin.vouchers.notePlaceholder') : ''"
          ></textarea>
        </div>
      </div>
      <template #footer>
        <div class="flex justify-end gap-2">
          <button type="button" class="btn btn-secondary" @click="editing = null">{{ t('common.cancel') }}</button>
          <button
            type="button"
            :class="['btn', action === 'deliver' ? 'btn-primary' : 'btn-danger']"
            :disabled="busy"
            @click="confirm"
          >
            {{ action === 'deliver' ? t('gachaAdmin.vouchers.deliver') : t('gachaAdmin.vouchers.revoke') }}
          </button>
        </div>
      </template>
    </BaseDialog>
  </section>
</template>

<script setup lang="ts">
import { computed, onMounted, ref } from 'vue'
import { useI18n } from 'vue-i18n'
import DataTable from '@/components/common/DataTable.vue'
import Pagination from '@/components/common/Pagination.vue'
import BaseDialog from '@/components/common/BaseDialog.vue'
import type { Column } from '@/components/common/types'
import type { AdminGachaVoucher, AdminGachaVoucherStatus, GachaConfig } from '@/api/admin/gacha'
import { useAppStore } from '@/stores/app'
import { extractApiErrorMessage } from '@/utils/apiError'
import { formatDateTime } from '@/utils/format'
import { money, useGachaAdminApi } from './useGachaAdmin'
import UserRef from './UserRef.vue'

defineProps<{ config: GachaConfig }>()
const emit = defineEmits<{ changed: [] }>()

const { t } = useI18n()
const api = useGachaAdminApi()
const appStore = useAppStore()

type VoucherFilter = AdminGachaVoucherStatus | 'actionable' | 'recovery'
const statuses: VoucherFilter[] = ['actionable', 'recovery', 'pending', 'delivered', 'revoked']

const rows = ref<AdminGachaVoucher[]>([])
const total = ref(0)
const page = ref(1)
const pageSize = ref(20)
const loading = ref(false)
const statusFilter = ref<'' | VoucherFilter>('actionable')
const userFilter = ref('')

const columns = computed<Column[]>(() => [
  { key: 'user', label: t('gachaAdmin.vouchers.columns.user') },
  { key: 'issue_month', label: t('gachaAdmin.vouchers.columns.month') },
  { key: 'created_at', label: t('gachaAdmin.vouchers.columns.created') },
  { key: 'status', label: t('gachaAdmin.vouchers.columns.status') },
  { key: 'note', label: t('gachaAdmin.vouchers.columns.note') },
  { key: 'actions', label: t('gachaAdmin.vouchers.columns.actions') }
])

function statusBadge(status: AdminGachaVoucherStatus): string {
  if (status === 'pending') return 'badge-warning'
  if (status === 'delivered') return 'badge-success'
  return 'badge-gray'
}

async function load() {
  loading.value = true
  try {
    const res = await api.listURVouchers(page.value, pageSize.value, {
      status: statusFilter.value,
      user_id: Number(userFilter.value.replace('#', '')) || undefined
    })
    rows.value = res.items ?? []
    total.value = res.total ?? 0
  } catch (err) {
    appStore.showError(extractApiErrorMessage(err, t('gachaAdmin.loadFailed')))
  } finally {
    loading.value = false
  }
}

function reload() {
  page.value = 1
  void load()
}

function filterByUser(id: number) {
  userFilter.value = String(id)
  reload()
}

function onPage(p: number) {
  page.value = p
  void load()
}

function onPageSize(size: number) {
  pageSize.value = size
  reload()
}

const editing = ref<AdminGachaVoucher | null>(null)
const action = ref<'deliver' | 'revoke'>('deliver')
const note = ref('')
const busy = ref(false)

function open(row: AdminGachaVoucher, kind: 'deliver' | 'revoke') {
  editing.value = row
  action.value = kind
  note.value = row.note || ''
}

async function recover(row: AdminGachaVoucher) {
  if (busy.value) return
  busy.value = true
  try {
    await api.recoverURVoucher(row.id)
    appStore.showSuccess(t('gachaAdmin.vouchers.recovered'))
    emit('changed')
    await load()
  } catch (err) {
    appStore.showError(extractApiErrorMessage(err, t('common.error')))
  } finally {
    busy.value = false
  }
}

async function confirm() {
  if (!editing.value) return
  busy.value = true
  try {
    if (action.value === 'deliver') {
      await api.deliverURVoucher(editing.value.id, note.value.trim())
      appStore.showSuccess(t('gachaAdmin.vouchers.delivered'))
    } else {
      await api.revokeURVoucher(editing.value.id, note.value.trim())
      appStore.showSuccess(t('gachaAdmin.vouchers.revoked'))
    }
    editing.value = null
    emit('changed')
    void load()
  } catch (err) {
    appStore.showError(extractApiErrorMessage(err, t('common.error')))
  } finally {
    busy.value = false
  }
}

onMounted(load)
</script>
