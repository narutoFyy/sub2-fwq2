<template>
  <div>
    <p v-if="!loading && !items.length" class="py-10 text-center text-sm text-gray-400 dark:text-dark-500">
      {{ t('gacha.history.empty') }}
    </p>
    <ul v-else class="divide-y divide-gray-100 dark:divide-dark-700">
      <li v-for="item in items" :key="item.id" class="flex items-center gap-3 py-2.5" :class="{ 'opacity-50': item.status === 'revoked' }">
        <img :src="cardThumbUrl(cardById(item.card_id).id)" alt="" class="h-11 w-8 shrink-0 rounded object-cover" loading="lazy" />
        <div class="min-w-0 flex-1">
          <p class="flex items-center gap-2 text-sm text-gray-800 dark:text-gray-100">
            <span :class="`rarity rarity--${item.rarity}`">{{ item.rarity }}</span>
            <span class="truncate">{{ localizedCardName(cardById(item.card_id), locale) }}</span>
            <span v-if="item.pity_triggered" class="text-xs text-amber-600 dark:text-amber-400">{{ t('gacha.history.pity') }}</span>
          </p>
          <p class="mt-0.5 text-xs tabular-nums text-gray-400 dark:text-dark-500">
            {{ t(`gacha.pool.${item.pool}`) }} · {{ formatDateTime(item.created_at) }}
          </p>
        </div>
        <div class="shrink-0 text-right text-sm tabular-nums">
          <p v-if="item.status === 'revoked'" class="text-gray-400">{{ t('gacha.history.revoked') }}</p>
          <p v-else-if="item.rarity === 'UR' && !item.ur_converted" class="text-amber-700 dark:text-amber-300">
            {{ t('gacha.history.voucher') }}
          </p>
          <p v-else-if="item.ur_converted && item.reward === 0">{{ t('gacha.share.zeroCredit') }}</p>
          <p v-else class="text-gray-700 dark:text-gray-200">+{{ formatReward(item.reward) }}</p>
        </div>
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
import { localizedCardName, cardThumbUrl } from '../catalog'
import { cardById, formatReward, useGachaApi } from '../useGacha'
import type { GachaDrawRecord } from '@/api/gacha'
import './gacha.css'

const { t, locale } = useI18n()
const api = useGachaApi()

const items = ref<GachaDrawRecord[]>([])
const total = ref(0)
const page = ref(0)
const loading = ref(false)

function formatDateTime(value: string) {
  const d = new Date(value)
  if (Number.isNaN(d.getTime())) return value
  const pad = (n: number) => String(n).padStart(2, '0')
  return `${d.getMonth() + 1}-${pad(d.getDate())} ${pad(d.getHours())}:${pad(d.getMinutes())}`
}

// 每次刷新换一个序号：刷新时还在路上的旧请求回来后直接丢掉，不会把新列表冲乱
let listSeq = 0

async function loadMore(force = false) {
  if (loading.value && !force) return
  const seq = listSeq
  const nextPage = page.value + 1
  loading.value = true
  try {
    const res = await api.getHistory(nextPage, 20)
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
