<template>
  <div class="space-y-6">
    <p class="text-sm text-gray-500 dark:text-dark-400">
      {{ t('gacha.book.progress', { n: ownedCount, total: GACHA_CARD_TOTAL }) }}
    </p>
    <section v-for="group in groups" :key="group.rarity" class="space-y-3">
      <h3 class="flex items-center gap-2 text-sm font-medium text-gray-700 dark:text-gray-200">
        <span :class="`rarity rarity--${group.rarity}`">{{ group.rarity }}</span>
        {{ t(`gacha.rarity.${group.rarity}`) }}
        <span class="text-xs font-normal tabular-nums text-gray-400 dark:text-dark-500">
          {{ group.owned }} / {{ group.cards.length }}
        </span>
      </h3>
      <ul class="book-grid">
        <li v-for="card in group.cards" :key="card.id">
          <button
            v-if="owned.get(card.id)"
            type="button"
            class="book-cell is-owned"
            :title="locale.startsWith('zh') ? `${card.cn} · ${card.en}` : card.en"
            @click="emit('view', card)"
          >
            <img :src="cardThumbUrl(card.id)" :alt="localizedCardName(card, locale)" loading="lazy" draggable="false" />
            <span v-if="(owned.get(card.id) ?? 0) > 1" class="book-count">×{{ owned.get(card.id) }}</span>
          </button>
          <div v-else class="book-cell is-locked" :title="t('gacha.book.locked')">
            <img :src="CARD_BACK_THUMB_URL" alt="" loading="lazy" draggable="false" />
            <span class="book-no">No.{{ card.id }}</span>
          </div>
        </li>
      </ul>
    </section>
  </div>
</template>

<script setup lang="ts">
import { computed } from 'vue'
import { useI18n } from 'vue-i18n'
import { localizedCardName, CARD_BACK_THUMB_URL, GACHA_CARDS, GACHA_CARD_TOTAL, cardThumbUrl, type GachaCard, type GachaRarity } from '../catalog'
import type { GachaCollectionItem } from '@/api/gacha'
import './gacha.css'

const props = defineProps<{ items: GachaCollectionItem[] }>()
const emit = defineEmits<{ (e: 'view', card: GachaCard): void }>()
const { t, locale } = useI18n()

const ORDER: GachaRarity[] = ['UR', 'SSR', 'SR', 'R', 'N']

const owned = computed(() => {
  const map = new Map<string, number>()
  for (const item of props.items) map.set(String(item.card_id).padStart(3, '0'), item.count)
  return map
})

const ownedCount = computed(() => GACHA_CARDS.filter((card) => owned.value.has(card.id)).length)

const groups = computed(() =>
  ORDER.map((rarity) => {
    const cards = GACHA_CARDS.filter((card) => card.rarity === rarity)
    return { rarity, cards, owned: cards.filter((card) => owned.value.has(card.id)).length }
  }).filter((group) => group.cards.length > 0)
)
</script>

<style scoped>
.book-grid {
  display: grid;
  grid-template-columns: repeat(auto-fill, minmax(84px, 1fr));
  gap: 10px;
}

.book-cell {
  position: relative;
  display: block;
  width: 100%;
  aspect-ratio: 5 / 7;
  border-radius: 6px;
  overflow: hidden;
  background: #111114;
}

.book-cell img {
  width: 100%;
  height: 100%;
  object-fit: cover;
}

.book-cell.is-owned {
  box-shadow: 0 4px 12px rgba(0, 0, 0, 0.18);
  transition: transform 0.18s ease;
}

.book-cell.is-owned:hover {
  transform: translateY(-3px);
}

.book-cell.is-locked img {
  opacity: 0.22;
  filter: grayscale(1);
}

.book-count {
  position: absolute;
  right: 4px;
  bottom: 4px;
  padding: 1px 6px;
  border-radius: 999px;
  background: rgba(0, 0, 0, 0.62);
  color: #f1ece2;
  font-size: 11px;
  font-variant-numeric: tabular-nums;
}

.book-no {
  position: absolute;
  inset: auto 0 8px;
  text-align: center;
  font-size: 11px;
  color: #77736c;
  font-variant-numeric: tabular-nums;
}
</style>
