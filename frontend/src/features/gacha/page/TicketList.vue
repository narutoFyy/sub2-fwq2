<template>
  <div>
    <p class="mb-3 text-xs text-gray-500 dark:text-dark-400">{{ t('gacha.tickets.hint') }}</p>
    <p v-if="!loading && !items.length" class="py-10 text-center text-sm text-gray-400 dark:text-dark-500">
      {{ t('gacha.tickets.empty') }}
    </p>
    <ul v-else class="divide-y divide-gray-100 dark:divide-dark-700">
      <li v-for="item in items" :key="item.id" class="flex items-center gap-3 py-2.5" :class="{ 'opacity-50': inactive(item) }">
        <div class="min-w-0 flex-1">
          <p class="truncate text-sm text-gray-800 dark:text-gray-100">
            {{ t(`gacha.tickets.source.${item.source}`) }}
            <span v-if="item.source === 'admin_manual' && item.reason?.trim()" class="text-gray-400 dark:text-dark-500">· {{ item.reason }}</span>
          </p>
          <p class="mt-0.5 text-xs tabular-nums text-gray-400 dark:text-dark-500">
            <template v-if="item.status === 'revoked'">{{ t('gacha.tickets.revoked') }}</template>
            <template v-else-if="expired(item)">{{ t('gacha.tickets.expired') }}</template>
            <template v-else>{{ t('gacha.tickets.expires', { date: formatDate(item.expires_at) }) }}</template>
          </p>
        </div>
        <p class="shrink-0 text-sm tabular-nums text-gray-700 dark:text-gray-200">
          {{ t('gacha.tickets.remaining', { n: item.remaining, total: item.quantity }) }}
        </p>
      </li>
    </ul>
    <div v-if="items.length < total" class="pt-4 text-center">
      <button type="button" class="btn btn-secondary btn-sm" :disabled="loading" @click="loadMore()">
        {{ t('gacha.loadMore') }}
      </button>
    </div>
  </div>
</template>

<script setup lang="ts">
import { onMounted, ref } from 'vue'
import { useI18n } from 'vue-i18n'
import { useGachaApi } from '../useGacha'
import type { GachaTicketGrant } from '@/api/gacha'

const { t } = useI18n()
const api = useGachaApi()

const items = ref<GachaTicketGrant[]>([])
const total = ref(0)
const page = ref(0)
const loading = ref(false)

const expired = (item: GachaTicketGrant) => new Date(item.expires_at).getTime() <= Date.now()
const inactive = (item: GachaTicketGrant) => item.status === 'revoked' || expired(item) || item.remaining === 0

function formatDate(value: string) {
  const d = new Date(value)
  if (Number.isNaN(d.getTime())) return value
  return `${d.getFullYear()}-${String(d.getMonth() + 1).padStart(2, '0')}-${String(d.getDate()).padStart(2, '0')}`
}

// 每次刷新换一个序号：刷新时还在路上的旧请求回来后直接丢掉，不会把新列表冲乱
let listSeq = 0

async function loadMore(force = false) {
  if (loading.value && !force) return
  const seq = listSeq
  const nextPage = page.value + 1
  loading.value = true
  try {
    const res = await api.getTickets(nextPage, 20)
    if (seq !== listSeq) return
    items.value = nextPage === 1 ? res.items : [...items.value, ...res.items]
    total.value = res.total
    page.value = nextPage
  } finally {
    if (seq === listSeq) loading.value = false
  }
}

async function reload() {
  listSeq++
  page.value = 0
  await loadMore(true)
}

defineExpose({ reload })
onMounted(reload)
</script>
