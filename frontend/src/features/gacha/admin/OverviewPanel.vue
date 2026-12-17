<template>
  <div v-if="overview" class="grid grid-cols-1 gap-4 md:grid-cols-2 xl:grid-cols-3" data-test="gacha-admin-overview">
    <section class="card p-5">
      <h3 class="text-sm text-gray-500 dark:text-dark-400">{{ t('gachaAdmin.overview.todayFree') }}</h3>
      <p class="mt-2 text-2xl font-semibold tabular-nums text-gray-900 dark:text-white">¥{{ money(overview.today_free_reward) }}</p>
      <div class="mt-3 h-1.5 overflow-hidden rounded-full bg-gray-100 dark:bg-dark-700">
        <div class="h-full rounded-full" :class="budgetRatio >= 1 ? 'bg-red-500' : 'bg-primary-500'" :style="{ width: `${Math.min(100, budgetRatio * 100)}%` }"></div>
      </div>
      <p class="mt-2 text-sm text-gray-500 dark:text-dark-400">
        {{ t('gachaAdmin.overview.todayFreeSub', { count: overview.today_free_draws, reward: money(overview.today_free_reward), budget: money(overview.free_daily_budget) }) }}
      </p>
    </section>

    <section class="card p-5">
      <h3 class="text-sm text-gray-500 dark:text-dark-400">{{ t('gachaAdmin.overview.todayTicket') }}</h3>
      <p class="mt-2 text-2xl font-semibold tabular-nums text-gray-900 dark:text-white">¥{{ money(overview.today_ticket_reward) }}</p>
      <p class="mt-2 text-sm text-gray-500 dark:text-dark-400">
        {{ t('gachaAdmin.overview.todayTicketSub', { count: overview.today_ticket_draws, reward: money(overview.today_ticket_reward) }) }}
      </p>
    </section>

    <section class="card p-5">
      <h3 class="text-sm text-gray-500 dark:text-dark-400">{{ t('gachaAdmin.overview.monthReward') }} · {{ overview.month }}</h3>
      <p class="mt-2 text-2xl font-semibold tabular-nums text-gray-900 dark:text-white">¥{{ money(monthReward) }}</p>
      <p class="mt-2 text-sm text-gray-500 dark:text-dark-400">
        {{ t('gachaAdmin.overview.monthRewardSub', { free: money(byPool.free), single: money(byPool.single), ten: money(byPool.ten) }) }}
      </p>
      <p v-if="overview.month_reward_revoked > 0" class="mt-1 text-sm text-gray-500 dark:text-dark-400">
        {{ t('gachaAdmin.overview.monthRevoked', { amount: money(overview.month_reward_revoked) }) }}
      </p>
    </section>

    <section class="card p-5">
      <h3 class="text-sm text-gray-500 dark:text-dark-400">{{ t('gachaAdmin.overview.monthTickets') }}</h3>
      <p class="mt-2 text-2xl font-semibold tabular-nums text-gray-900 dark:text-white">{{ t('gachaAdmin.overview.tickets', { count: monthTickets }) }}</p>
      <ul v-if="sourceRows.length" class="mt-3 space-y-1 text-sm">
        <li v-for="row in sourceRows" :key="row.source" class="flex justify-between gap-3">
          <span class="text-gray-500 dark:text-dark-400">{{ t(`gachaAdmin.source.${row.source}`) }}</span>
          <span class="tabular-nums text-gray-800 dark:text-gray-200">{{ row.count }}</span>
        </li>
      </ul>
      <p class="mt-2 text-sm text-gray-500 dark:text-dark-400">
        {{ t('gachaAdmin.overview.monthTicketsUsed', { count: overview.month_tickets_used }) }}
      </p>
    </section>

    <section class="card p-5">
      <h3 class="text-sm text-gray-500 dark:text-dark-400">{{ t('gachaAdmin.overview.ur') }}</h3>
      <p class="mt-2 text-2xl font-semibold tabular-nums text-gray-900 dark:text-white">{{ overview.month_ur_issued }} / {{ overview.ur_monthly_stock }}</p>
      <p class="mt-2 text-sm text-gray-500 dark:text-dark-400">
        {{ t('gachaAdmin.overview.urSub', { issued: overview.month_ur_issued, stock: overview.ur_monthly_stock }) }}
      </p>
      <button
        v-if="overview.pending_ur_vouchers > 0"
        type="button"
        class="mt-2 text-sm font-medium text-amber-700 hover:underline dark:text-amber-300"
        @click="emit('go', 'vouchers')"
      >
        {{ t('gachaAdmin.overview.urPending', { count: overview.pending_ur_vouchers }) }} →
      </button>
    </section>

    <section class="card p-5">
      <h3 class="text-sm text-gray-500 dark:text-dark-400">{{ t('gachaAdmin.overview.outstanding') }}</h3>
      <p class="mt-2 text-2xl font-semibold tabular-nums text-gray-900 dark:text-white">{{ t('gachaAdmin.overview.tickets', { count: overview.outstanding_tickets }) }}</p>
      <p class="mt-2 text-sm text-gray-500 dark:text-dark-400">
        {{ t('gachaAdmin.overview.outstandingSub', { amount: money(overview.outstanding_tickets * singleExpected) }) }}
      </p>
    </section>
  </div>
</template>

<script setup lang="ts">
import { computed } from 'vue'
import { useI18n } from 'vue-i18n'
import type { GachaConfig, GachaOverview } from '@/api/admin/gacha'
import { GACHA_SOURCES, money, poolExpected, type GachaAdminTab } from './useGachaAdmin'

const props = defineProps<{
  overview: GachaOverview | null
  config: GachaConfig
}>()

const emit = defineEmits<{
  go: [tab: GachaAdminTab]
}>()

const { t } = useI18n()

const budgetRatio = computed(() => {
  const ov = props.overview
  if (!ov || ov.free_daily_budget <= 0) return 0
  return ov.today_free_reward / ov.free_daily_budget
})

const byPool = computed(() => ({
  free: props.overview?.month_reward_by_pool?.free ?? 0,
  single: props.overview?.month_reward_by_pool?.single ?? 0,
  ten: props.overview?.month_reward_by_pool?.ten ?? 0
}))

const monthReward = computed(() => byPool.value.free + byPool.value.single + byPool.value.ten)

const sourceRows = computed(() =>
  GACHA_SOURCES.map((source) => ({ source, count: props.overview?.month_tickets_granted?.[source] ?? 0 })).filter((row) => row.count > 0)
)

const monthTickets = computed(() => sourceRows.value.reduce((sum, row) => sum + row.count, 0))

const singleExpected = computed(() => poolExpected(props.config.single_pool))
</script>
