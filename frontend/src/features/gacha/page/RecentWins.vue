<template>
  <section v-if="wins.length" class="wins" data-testid="recent-wins">
    <h3>{{ t('gacha.wins.title') }}</h3>
    <ul tabindex="0" :aria-label="t('gacha.wins.title')">
      <li v-for="(win, i) in wins" :key="i" :class="{ rare: win.rarity === 'UR' || win.rarity === 'SSR' }">
        <img :src="cardThumbUrl(cardById(win.card_id).id)" alt="" loading="lazy" width="40" height="56" />
        <div>
          <span :class="`rarity rarity--${win.rarity}`">{{ win.rarity }}</span>
          {{ localizedCardName(cardById(win.card_id), locale) }}
          <p>{{ describe(win) }}</p>
        </div>
      </li>
    </ul>
  </section>
</template>

<script setup lang="ts">
import { onMounted, onBeforeUnmount, ref } from 'vue'
import { useI18n } from 'vue-i18n'
import type { GachaWin } from '@/api/gacha'
import { cardThumbUrl, localizedCardName } from '../catalog'
import { cardById, formatReward, useGachaApi } from '../useGacha'

const { t, locale } = useI18n()
const api = useGachaApi()
const wins = ref<GachaWin[]>([])
let timer: number | undefined
let seq = 0

function describe(win: GachaWin) {
  if (win.rarity === 'UR' && !win.ur_converted) return t('gacha.wins.voucher')
  return t(win.ur_converted ? 'gacha.wins.converted' : 'gacha.wins.credit', { amount: formatReward(win.reward) })
}

async function refresh() {
  window.clearTimeout(timer)
  const request = ++seq
  if (document.hidden) {
    wins.value = []
    return
  }
  try {
    const rows = await api.getRecentWins()
    if (seq !== request) return
    wins.value = rows.filter((w) => {
      const card = cardById(w.card_id)
      return Number(card.id) === w.card_id && card.rarity === w.rarity &&
        Number.isFinite(w.reward) && w.reward >= 0 && typeof w.ur_converted === 'boolean' &&
        (!w.ur_converted || w.rarity === 'UR') && (w.reward > 0 || (w.rarity === 'UR' && !w.ur_converted))
    }).slice(0, 8)
  } catch {
    if (seq === request) wins.value = []
  } finally {
    if (seq === request) timer = window.setTimeout(refresh, 30000)
  }
}

onMounted(() => {
  document.addEventListener('visibilitychange', refresh)
  void refresh()
})
onBeforeUnmount(() => {
  seq++
  window.clearTimeout(timer)
  document.removeEventListener('visibilitychange', refresh)
})
</script>

<style scoped>
.wins {
  display: flex;
  align-items: center;
  gap: 18px;
  padding: 12px 20px;
  background: #ffffff04;
  border-top: 1px solid #ffffff14;
  color: #ede7db;
  text-align: left;
}
h3 { font-size: 13px; color: #d7c59d; font-weight: 600; max-width: 9em; flex-shrink: 0; }
ul { display: flex; gap: 24px; overflow-x: auto; scrollbar-width: thin; scrollbar-color: #72634b transparent; padding: 4px 0; }
li { display: flex; gap: 10px; align-items: center; font-size: 13px; white-space: nowrap; flex: none; }
img { border-radius: 4px; }
.rare img { box-shadow: 0 0 12px #eab04138; }
span { margin-right: 4px; }
p { margin-top: 5px; color: #b5b1aa; font-size: 12px; }
.rare p { color: #eed399; }
@media (max-width: 640px) {
  .wins { display: block; padding: 14px 16px; }
  h3 { max-width: none; margin-bottom: 6px; }
}
</style>
