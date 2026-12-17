<template>
  <div>
    <div class="grid gap-4 md:grid-cols-3">
      <section v-for="pool in tables" :key="pool.key" class="rounded-xl border border-gray-100 p-4 dark:border-dark-700">
        <h3 class="mb-3 text-sm font-medium text-gray-800 dark:text-gray-100">{{ pool.title }}</h3>
        <table class="w-full text-sm">
          <thead>
            <tr class="text-left text-xs text-gray-400 dark:text-dark-500">
              <th class="pb-2 font-normal">{{ t('gacha.odds.rarity') }}</th>
              <th class="pb-2 text-right font-normal">{{ t('gacha.odds.prob') }}</th>
              <th class="pb-2 text-right font-normal">{{ t('gacha.odds.prize') }}</th>
            </tr>
          </thead>
          <tbody class="tabular-nums text-gray-700 dark:text-gray-200">
            <tr v-for="row in pool.rows" :key="row.rarity">
              <td class="py-1.5"><span :class="`rarity rarity--${row.rarity}`">{{ row.rarity }}</span></td>
              <td class="py-1.5 text-right">{{ formatProb(row.probability) }}</td>
              <td class="py-1.5 text-right">{{ row.rarity === 'UR' ? t('gacha.odds.urPrize') : formatReward(row.amount) }}</td>
            </tr>
          </tbody>
        </table>
      </section>
    </div>
  </div>
</template>

<script setup lang="ts">
import { computed } from 'vue'
import { useI18n } from 'vue-i18n'
import { formatReward } from '../useGacha'
import type { GachaPublicPools } from '@/api/gacha'
import './gacha.css'

const props = defineProps<{ pools: GachaPublicPools }>()
const { t } = useI18n()

const tables = computed(() => [
  { key: 'free', title: t('gacha.odds.free'), rows: props.pools.free },
  { key: 'single', title: t('gacha.odds.single'), rows: props.pools.single },
  { key: 'ten', title: t('gacha.odds.ten'), rows: props.pools.guaranteed }
])

function formatProb(p: number) {
  return `${Number(p.toFixed(3))}%`
}
</script>
