<template>
  <ul class="divide-y divide-gray-100 text-sm dark:divide-dark-700">
    <li v-for="row in rows" :key="row.rarity" class="flex items-center gap-3 py-2">
      <span :class="`rarity rarity--${row.rarity}`">{{ row.rarity }}</span>
      <span class="text-gray-500 dark:text-dark-400">{{ t(`gacha.rarity.${row.rarity}`) }}</span>
      <span class="ml-auto text-right font-medium tabular-nums text-gray-900 dark:text-white">
        {{ row.prize }}
        <span v-if="row.note" class="ml-1 text-xs font-normal text-gray-400 dark:text-dark-500">{{ row.note }}</span>
      </span>
    </li>
  </ul>
</template>

<script setup lang="ts">
import { computed } from 'vue'
import { useI18n } from 'vue-i18n'
import { formatReward } from '../useGacha'
import type { GachaPublicPools } from '@/api/gacha'
import type { GachaRarity } from '../catalog'
import './gacha.css'

// 用券抽每种稀有度送多少余额；UR 只在十连第 10 张出，奖品是 Team 子号
const props = defineProps<{ pools: GachaPublicPools }>()
const { t } = useI18n()

const ORDER: GachaRarity[] = ['N', 'R', 'SR', 'SSR', 'UR']

interface LadderRow {
  rarity: GachaRarity
  prize: string
  note: string
}

const rows = computed<LadderRow[]>(() =>
  ORDER.flatMap((rarity): LadderRow[] => {
    if (rarity === 'UR') {
      if (!props.pools.guaranteed.some((p) => p.rarity === 'UR')) return []
      return [{ rarity, prize: t('gacha.guide.urPrize'), note: t('gacha.guide.urOnlyTen') }]
    }
    const prize = props.pools.single.find((p) => p.rarity === rarity) ?? props.pools.guaranteed.find((p) => p.rarity === rarity)
    return prize ? [{ rarity, prize: formatReward(prize.amount), note: '' }] : []
  })
)
</script>
