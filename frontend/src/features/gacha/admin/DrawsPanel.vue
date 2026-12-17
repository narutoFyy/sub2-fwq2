<template>
  <section class="space-y-3" data-test="gacha-admin-draws">
    <div class="flex flex-wrap items-center gap-3">
      <input
        v-model="userFilter"
        type="text"
        inputmode="numeric"
        class="input w-36"
        :placeholder="t('gachaAdmin.filterUser')"
        @change="reload"
      />
      <select v-model="poolFilter" class="input w-32" @change="reload">
        <option value="">{{ t('gachaAdmin.draws.allPools') }}</option>
        <option v-for="p in GACHA_POOLS" :key="p" :value="p">{{ t(`gachaAdmin.pool.${p}`) }}</option>
      </select>
      <select v-model="rarityFilter" class="input w-32" @change="reload">
        <option value="">{{ t('gachaAdmin.draws.allRarities') }}</option>
        <option v-for="r in GACHA_RARITIES" :key="r" :value="r">{{ r }}</option>
      </select>
      <select v-model="statusFilter" class="input w-32" @change="reload">
        <option value="">{{ t('gachaAdmin.draws.allStatus') }}</option>
        <option value="granted">{{ t('gachaAdmin.draws.status.granted') }}</option>
        <option value="revoked">{{ t('gachaAdmin.draws.status.revoked') }}</option>
      </select>
    </div>

    <DataTable :columns="columns" :data="rows" :loading="loading" row-key="id">
      <template #cell-user="{ row }">
        <UserRef :id="row.user_id" :email="row.user_email" @filter="filterByUser" />
      </template>
      <template #cell-pool="{ row }">
        <span class="text-sm text-gray-700 dark:text-gray-300">{{ t(`gachaAdmin.pool.${row.pool}`) }}</span>
        <span v-if="row.pool === 'ten'" class="ml-1 text-xs text-gray-400 dark:text-dark-500">{{ t('gachaAdmin.draws.tenSlot', { slot: row.slot }) }}</span>
      </template>
      <template #cell-card="{ row }">
        <span class="inline-flex items-center gap-2">
          <span :class="rarityChipClass(row.rarity)">{{ row.rarity }}</span>
          <span class="text-sm text-gray-700 dark:text-gray-300">{{ cardName(row.card_id) }}</span>
        </span>
      </template>
      <template #cell-reward="{ row }">
        <span class="tabular-nums text-sm font-medium" :class="row.status === 'revoked' ? 'text-gray-400 line-through' : 'text-gray-900 dark:text-white'">¥{{ money(row.reward) }}</span>
      </template>
      <template #cell-flags="{ row }">
        <div class="flex flex-wrap gap-1 text-xs">
          <span v-if="row.pity_triggered" class="rounded bg-violet-50 px-1.5 py-0.5 text-violet-700 dark:bg-violet-900/30 dark:text-violet-300">{{ t('gachaAdmin.draws.pity') }}</span>
          <span v-if="row.ur_converted" class="rounded bg-amber-50 px-1.5 py-0.5 text-amber-700 dark:bg-amber-900/30 dark:text-amber-300">{{ t('gachaAdmin.draws.urConverted') }}</span>
          <span v-if="row.ur_voucher_id" class="rounded bg-amber-50 px-1.5 py-0.5 text-amber-700 dark:bg-amber-900/30 dark:text-amber-300">{{ t('gachaAdmin.draws.urVoucher', { id: row.ur_voucher_id }) }}</span>
          <span v-if="!row.pity_triggered && !row.ur_converted && !row.ur_voucher_id" class="text-gray-400">-</span>
        </div>
      </template>
      <template #cell-status="{ row }">
        <span :class="['badge', row.status === 'granted' ? 'badge-success' : 'badge-gray']">{{ t(`gachaAdmin.draws.status.${row.status}`) }}</span>
      </template>
      <template #cell-created_at="{ row }">
        <span class="text-sm text-gray-700 dark:text-gray-300">{{ formatDateTime(row.created_at) }}</span>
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
</template>

<script setup lang="ts">
import { computed, onMounted, ref } from 'vue'
import { useI18n } from 'vue-i18n'
import DataTable from '@/components/common/DataTable.vue'
import Pagination from '@/components/common/Pagination.vue'
import type { Column } from '@/components/common/types'
import type { AdminGachaDraw } from '@/api/admin/gacha'
import { GACHA_CARDS, localizedCardName } from '@/features/gacha/catalog'
import { useAppStore } from '@/stores/app'
import { extractApiErrorMessage } from '@/utils/apiError'
import { formatDateTime } from '@/utils/format'
import { GACHA_POOLS, GACHA_RARITIES, money, rarityChipClass, useGachaAdminApi } from './useGachaAdmin'
import UserRef from './UserRef.vue'

const { t, locale } = useI18n()
const api = useGachaAdminApi()
const appStore = useAppStore()

const rows = ref<AdminGachaDraw[]>([])
const total = ref(0)
const page = ref(1)
const pageSize = ref(20)
const loading = ref(false)
const userFilter = ref('')
const poolFilter = ref('')
const rarityFilter = ref('')
const statusFilter = ref('')

const columns = computed<Column[]>(() => [
  { key: 'user', label: t('gachaAdmin.draws.columns.user') },
  { key: 'pool', label: t('gachaAdmin.draws.columns.pool') },
  { key: 'card', label: t('gachaAdmin.draws.columns.card') },
  { key: 'reward', label: t('gachaAdmin.draws.columns.reward') },
  { key: 'flags', label: t('gachaAdmin.draws.columns.flags') },
  { key: 'status', label: t('gachaAdmin.draws.columns.status') },
  { key: 'created_at', label: t('gachaAdmin.draws.columns.created') }
])

function cardName(id: number): string {
  const no = String(id).padStart(3, '0')
  const card = GACHA_CARDS.find((c) => c.id === no)
  if (!card) return `#${id}`
  return `${no} ${localizedCardName(card, locale.value)}`
}

async function load() {
  loading.value = true
  try {
    const res = await api.listDraws(page.value, pageSize.value, {
      user_id: Number(userFilter.value.replace('#', '')) || undefined,
      pool: poolFilter.value,
      rarity: rarityFilter.value,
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

onMounted(load)
</script>
