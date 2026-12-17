<template>
  <div class="space-y-5">
    <section class="card p-5" data-test="gacha-admin-grant-form">
      <h3 class="text-base font-semibold text-gray-900 dark:text-white">{{ t('gachaAdmin.grant.title') }}</h3>
      <form class="mt-4 grid gap-4 lg:grid-cols-[minmax(0,1fr)_minmax(0,22rem)]" @submit.prevent="askConfirm">
        <div>
          <label class="input-label" for="gacha-grant-users">{{ t('gachaAdmin.grant.users') }}</label>
          <textarea
            id="gacha-grant-users"
            v-model="usersText"
            rows="4"
            class="input font-mono text-sm"
            :placeholder="t('gachaAdmin.grant.usersPlaceholder')"
          ></textarea>
          <p class="input-hint" :class="parsed.ids.length + parsed.emails.length > GACHA_ADMIN_MAX_USERS ? 'text-red-600 dark:text-red-400' : ''">
            {{ t('gachaAdmin.grant.usersHint', { ids: parsed.ids.length, emails: parsed.emails.length }) }}
          </p>
          <p v-if="parsed.invalid.length" class="input-hint text-red-600 dark:text-red-400">
            {{ t('gachaAdmin.grant.invalid', { items: preview(parsed.invalid) }) }}
          </p>
        </div>
        <div class="space-y-4">
          <div>
            <label class="input-label" for="gacha-grant-qty">{{ t('gachaAdmin.grant.quantity') }}</label>
            <input id="gacha-grant-qty" v-model.number="quantity" type="number" min="1" max="100" step="1" class="input w-32" />
            <p class="input-hint">{{ t('gachaAdmin.grant.expiry', { days: config.ticket_validity_days }) }}</p>
          </div>
          <div>
            <label class="input-label" for="gacha-grant-reason">{{ t('gachaAdmin.grant.reason') }}</label>
            <input
              id="gacha-grant-reason"
              v-model="reason"
              type="text"
              maxlength="120"
              class="input"
              :placeholder="t('gachaAdmin.grant.reasonPlaceholder')"
            />
            <p class="input-hint">{{ t('gachaAdmin.grant.reasonHint') }}</p>
          </div>
          <button type="submit" class="btn btn-primary" :disabled="submitting" data-test="gacha-admin-grant-submit">
            {{ t('gachaAdmin.grant.submit') }}
          </button>
        </div>
      </form>

      <div
        v-if="result"
        class="mt-4 space-y-1 rounded-lg border border-gray-200 bg-gray-50 px-4 py-3 text-sm dark:border-dark-700 dark:bg-dark-800"
        data-test="gacha-admin-grant-result"
      >
        <p class="font-medium text-emerald-700 dark:text-emerald-300">{{ t('gachaAdmin.grant.result', { count: result.granted.length }) }}</p>
        <p v-if="result.unknown_emails.length" class="text-amber-700 dark:text-amber-300">
          {{ t('gachaAdmin.grant.unknownEmails', { items: preview(result.unknown_emails) }) }}
        </p>
        <p v-if="result.skipped.length" class="text-amber-700 dark:text-amber-300">
          {{ t('gachaAdmin.grant.skipped', { items: preview(result.skipped.map(String)) }) }}
        </p>
      </div>
    </section>

    <section class="space-y-3">
      <div class="flex flex-wrap items-center gap-3">
        <h3 class="mr-auto text-base font-semibold text-gray-900 dark:text-white">{{ t('gachaAdmin.grants.title') }}</h3>
        <input
          v-model="userFilter"
          type="text"
          inputmode="numeric"
          class="input w-36"
          :placeholder="t('gachaAdmin.filterUser')"
          @change="reload"
        />
        <select v-model="sourceFilter" class="input w-36" @change="reload">
          <option value="">{{ t('gachaAdmin.grants.allSources') }}</option>
          <option v-for="s in GACHA_SOURCES" :key="s" :value="s">{{ t(`gachaAdmin.source.${s}`) }}</option>
        </select>
        <select v-model="statusFilter" class="input w-32" @change="reload">
          <option value="">{{ t('gachaAdmin.grants.allStatus') }}</option>
          <option value="active">{{ t('gachaAdmin.grants.status.active') }}</option>
          <option value="revoked">{{ t('gachaAdmin.grants.status.revoked') }}</option>
        </select>
      </div>

      <DataTable :columns="columns" :data="rows" :loading="loading" row-key="id">
        <template #cell-user="{ row }">
          <UserRef :id="row.user_id" :email="row.user_email" @filter="filterByUser" />
        </template>
        <template #cell-source="{ row }">
          <span class="text-sm text-gray-700 dark:text-gray-300">{{ t(`gachaAdmin.source.${row.source}`) }}</span>
        </template>
        <template #cell-tickets="{ row }">
          <span class="tabular-nums text-sm text-gray-900 dark:text-white">{{ row.remaining }} / {{ row.quantity }}</span>
        </template>
        <template #cell-reason="{ row }">
          <span class="block max-w-xs truncate text-sm text-gray-600 dark:text-gray-300" :title="row.reason">{{ row.reason || '-' }}</span>
          <span v-if="row.revoke_reason" class="block max-w-xs truncate text-xs text-red-600 dark:text-red-400" :title="row.revoke_reason">{{ row.revoke_reason }}</span>
        </template>
        <template #cell-expires_at="{ row }">
          <span class="text-sm" :class="isExpired(row) ? 'text-gray-400 dark:text-dark-500' : 'text-gray-700 dark:text-gray-300'">
            {{ formatDateTime(row.expires_at) }}
            <template v-if="isExpired(row)"> · {{ t('gachaAdmin.grants.expired') }}</template>
          </span>
        </template>
        <template #cell-status="{ row }">
          <span :class="['badge', row.status === 'active' ? 'badge-success' : 'badge-gray']">{{ t(`gachaAdmin.grants.status.${row.status}`) }}</span>
        </template>
        <template #cell-created_at="{ row }">
          <span class="text-sm text-gray-700 dark:text-gray-300">{{ formatDateTime(row.created_at) }}</span>
        </template>
        <template #cell-actions="{ row }">
          <button
            v-if="row.status === 'active' && row.remaining > 0 && !isExpired(row)"
            type="button"
            class="btn btn-secondary btn-sm text-red-600 dark:text-red-400"
            @click="openRevoke(row)"
          >
            {{ t('gachaAdmin.grants.revoke') }}
          </button>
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
    </section>

    <ConfirmDialog
      :show="confirmOpen"
      :title="t('gachaAdmin.grant.confirmTitle')"
      :message="t('gachaAdmin.grant.confirmMessage', { users: parsed.ids.length + parsed.emails.length, quantity, reason: reason.trim() })"
      :confirm-text="t('gachaAdmin.grant.submit')"
      @confirm="submit"
      @cancel="confirmOpen = false"
    />

    <BaseDialog :show="!!revoking" :title="t('gachaAdmin.grants.revokeTitle')" width="narrow" @close="revoking = null">
      <div v-if="revoking" class="space-y-3">
        <p class="text-sm text-gray-600 dark:text-gray-300">{{ t('gachaAdmin.grants.revokeMessage', { remaining: revoking.remaining }) }}</p>
        <div>
          <label class="input-label" for="gacha-revoke-reason">{{ t('gachaAdmin.grants.revokeReason') }}</label>
          <input id="gacha-revoke-reason" v-model="revokeReason" type="text" maxlength="120" class="input" />
        </div>
      </div>
      <template #footer>
        <div class="flex justify-end gap-2">
          <button type="button" class="btn btn-secondary" @click="revoking = null">{{ t('common.cancel') }}</button>
          <button type="button" class="btn btn-danger" :disabled="revokeBusy" @click="confirmRevoke">{{ t('gachaAdmin.grants.revoke') }}</button>
        </div>
      </template>
    </BaseDialog>
  </div>
</template>

<script setup lang="ts">
import { computed, onMounted, ref } from 'vue'
import { useI18n } from 'vue-i18n'
import DataTable from '@/components/common/DataTable.vue'
import Pagination from '@/components/common/Pagination.vue'
import BaseDialog from '@/components/common/BaseDialog.vue'
import ConfirmDialog from '@/components/common/ConfirmDialog.vue'
import type { Column } from '@/components/common/types'
import type { AdminGachaGrant, GachaAdminGrantResult, GachaConfig } from '@/api/admin/gacha'
import { useAppStore } from '@/stores/app'
import { extractApiErrorMessage } from '@/utils/apiError'
import { formatDateTime } from '@/utils/format'
import { GACHA_ADMIN_MAX_USERS, GACHA_SOURCES, parseUserTokens, useGachaAdminApi } from './useGachaAdmin'
import UserRef from './UserRef.vue'

defineProps<{ config: GachaConfig }>()
const emit = defineEmits<{ changed: [] }>()

const { t } = useI18n()
const api = useGachaAdminApi()
const appStore = useAppStore()

// ---------- 发券 ----------
const usersText = ref('')
const quantity = ref(1)
const reason = ref('')
const submitting = ref(false)
const confirmOpen = ref(false)
const result = ref<GachaAdminGrantResult | null>(null)

const parsed = computed(() => parseUserTokens(usersText.value))

function preview(items: string[]): string {
  return items.length > 8 ? `${items.slice(0, 8).join(', ')} … (${items.length})` : items.join(', ')
}

function askConfirm() {
  const count = parsed.value.ids.length + parsed.value.emails.length
  if (count === 0) return appStore.showError(t('gachaAdmin.grant.needUsers'))
  if (count > GACHA_ADMIN_MAX_USERS) return appStore.showError(t('gachaAdmin.grant.tooMany'))
  if (!reason.value.trim()) return appStore.showError(t('gachaAdmin.grant.needReason'))
  const q = Math.floor(Number(quantity.value))
  if (!Number.isFinite(q) || q < 1 || q > 100) return appStore.showError(t('gachaAdmin.grant.badQuantity'))
  quantity.value = q
  confirmOpen.value = true
}

// 同一份名单+数量+原因的重试（比如上次请求超时）复用同一个请求 ID，后端按它去重，不会给人发两遍
let pendingRequest: { key: string; id: string } | null = null

function grantRequestId(): string {
  const key = JSON.stringify([parsed.value.ids, parsed.value.emails, quantity.value, reason.value.trim()])
  if (!pendingRequest || pendingRequest.key !== key) {
    const rand =
      typeof crypto !== 'undefined' && 'randomUUID' in crypto
        ? crypto.randomUUID().replace(/-/g, '')
        : `${Date.now().toString(36)}${Math.random().toString(36).slice(2, 12)}`
    pendingRequest = { key, id: `r${rand}`.slice(0, 40) }
  }
  return pendingRequest.id
}

async function submit() {
  confirmOpen.value = false
  submitting.value = true
  try {
    result.value = await api.grantTickets({
      user_ids: parsed.value.ids,
      emails: parsed.value.emails,
      quantity: quantity.value,
      reason: reason.value.trim(),
      request_id: grantRequestId()
    })
    pendingRequest = null
    appStore.showSuccess(t('gachaAdmin.grant.result', { count: result.value.granted.length }))
    if (result.value.granted.length) {
      usersText.value = ''
      emit('changed')
      page.value = 1
      void load()
    }
  } catch (err) {
    appStore.showError(extractApiErrorMessage(err, t('common.error')))
  } finally {
    submitting.value = false
  }
}

// ---------- 券记录 ----------
const rows = ref<AdminGachaGrant[]>([])
const total = ref(0)
const page = ref(1)
const pageSize = ref(20)
const loading = ref(false)
const userFilter = ref('')
const sourceFilter = ref('')
const statusFilter = ref('')

const columns = computed<Column[]>(() => [
  { key: 'user', label: t('gachaAdmin.grants.columns.user') },
  { key: 'source', label: t('gachaAdmin.grants.columns.source') },
  { key: 'tickets', label: t('gachaAdmin.grants.columns.tickets') },
  { key: 'reason', label: t('gachaAdmin.grants.columns.reason') },
  { key: 'expires_at', label: t('gachaAdmin.grants.columns.expires') },
  { key: 'status', label: t('gachaAdmin.grants.columns.status') },
  { key: 'created_at', label: t('gachaAdmin.grants.columns.created') },
  { key: 'actions', label: t('gachaAdmin.grants.columns.actions') }
])

function isExpired(row: AdminGachaGrant): boolean {
  return new Date(row.expires_at).getTime() <= Date.now()
}

async function load() {
  loading.value = true
  try {
    const res = await api.listGrants(page.value, pageSize.value, {
      user_id: Number(userFilter.value.replace('#', '')) || undefined,
      source: sourceFilter.value,
      status: statusFilter.value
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

// ---------- 作废 ----------
const revoking = ref<AdminGachaGrant | null>(null)
const revokeReason = ref('')
const revokeBusy = ref(false)

function openRevoke(row: AdminGachaGrant) {
  revoking.value = row
  revokeReason.value = ''
}

async function confirmRevoke() {
  if (!revoking.value) return
  revokeBusy.value = true
  try {
    await api.revokeGrant(revoking.value.id, revokeReason.value.trim())
    appStore.showSuccess(t('gachaAdmin.grants.revoked'))
    revoking.value = null
    emit('changed')
    void load()
  } catch (err) {
    appStore.showError(extractApiErrorMessage(err, t('common.error')))
  } finally {
    revokeBusy.value = false
  }
}

onMounted(load)
</script>
