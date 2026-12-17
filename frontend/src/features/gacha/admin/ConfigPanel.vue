<template>
  <form class="space-y-5 pb-20" data-test="gacha-admin-config" @submit.prevent="save">
    <section class="card p-5">
      <h3 class="text-base font-semibold text-gray-900 dark:text-white">{{ t('gachaAdmin.config.switchTitle') }}</h3>
      <div class="mt-3 flex items-start gap-3">
        <Toggle v-model="draft.enabled" />
        <div>
          <p class="text-sm font-medium text-gray-900 dark:text-white">{{ t('gachaAdmin.config.enabled') }}</p>
          <p class="text-sm text-gray-500 dark:text-dark-400">{{ t('gachaAdmin.config.enabledHint') }}</p>
        </div>
      </div>
    </section>

    <div class="grid gap-5 xl:grid-cols-2">
      <section class="card space-y-4 p-5">
        <h3 class="text-base font-semibold text-gray-900 dark:text-white">{{ t('gachaAdmin.config.freeTitle') }}</h3>
        <div class="grid gap-4 sm:grid-cols-2">
          <ConfigField v-model="draft.free_min_recharge_30d" :label="t('gachaAdmin.config.freeMin')" :unit="u.yuan" :hint="t('gachaAdmin.config.freeMinHint')" :step="0.01" />
          <ConfigField v-model="draft.free_daily_budget" :label="t('gachaAdmin.config.freeBudget')" :unit="u.yuan" :hint="t('gachaAdmin.config.freeBudgetHint')" :step="0.01" />
          <ConfigField v-model="draft.pity_threshold" :label="t('gachaAdmin.config.pity')" :unit="u.draws" :hint="t('gachaAdmin.config.pityHint')" :min="1" :max="10000" />
        </div>
      </section>

      <section class="card space-y-4 p-5">
        <h3 class="text-base font-semibold text-gray-900 dark:text-white">{{ t('gachaAdmin.config.ticketsTitle') }}</h3>
        <div class="space-y-2">
          <div v-for="(tier, i) in draft.ticket_tiers" :key="i" class="flex flex-wrap items-center gap-2 text-sm text-gray-600 dark:text-gray-300">
            <span>{{ t('gachaAdmin.config.tierMin') }}</span>
            <input v-model.number="tier.min_amount" type="number" required min="0" step="0.01" class="input w-24 tabular-nums" :aria-label="t('gachaAdmin.config.tierMin')" />
            <span>{{ u.yuan }}</span>
            <span>{{ t('gachaAdmin.config.tierTickets') }}</span>
            <input v-model.number="tier.tickets" type="number" required min="1" step="1" class="input w-20 tabular-nums" :aria-label="t('gachaAdmin.config.tierTickets')" />
            <span>{{ u.tickets }}</span>
            <button type="button" class="ml-1 text-sm text-red-600 hover:underline dark:text-red-400" @click="draft.ticket_tiers.splice(i, 1)">
              {{ t('gachaAdmin.config.removeTier') }}
            </button>
          </div>
          <button type="button" class="btn btn-secondary btn-sm" @click="addTier">{{ t('gachaAdmin.config.addTier') }}</button>
        </div>
        <div class="grid gap-4 sm:grid-cols-3">
          <ConfigField v-model="draft.tickets_per_topup_cap" :label="t('gachaAdmin.config.perTopUpCap')" :unit="u.tickets" />
          <ConfigField v-model="draft.tickets_per_user_month_cap" :label="t('gachaAdmin.config.monthCap')" :unit="u.tickets" />
          <ConfigField v-model="draft.ticket_validity_days" :label="t('gachaAdmin.config.validity')" :unit="u.days" :min="1" :max="365" />
        </div>
      </section>

      <section class="card space-y-4 p-5">
        <h3 class="text-base font-semibold text-gray-900 dark:text-white">{{ t('gachaAdmin.config.inviteTitle') }}</h3>
        <div class="flex items-start gap-3">
          <Toggle v-model="draft.invite_ticket_enabled" />
          <div>
            <p class="text-sm font-medium text-gray-900 dark:text-white">{{ t('gachaAdmin.config.inviteEnabled') }}</p>
            <p class="text-sm text-gray-500 dark:text-dark-400">{{ t('gachaAdmin.config.inviteEnabledHint') }}</p>
          </div>
        </div>
        <div class="grid gap-4 sm:grid-cols-2">
          <ConfigField v-model="draft.invite_register_tickets" :label="t('gachaAdmin.config.inviteRegister')" :unit="u.tickets" :max="10" />
          <ConfigField v-model="draft.invite_daily_cap" :label="t('gachaAdmin.config.inviteDailyCap')" :unit="u.tickets" :hint="t('gachaAdmin.config.inviteDailyCapHint')" />
          <ConfigField v-model="draft.invite_paid_threshold" :label="t('gachaAdmin.config.invitePaidThreshold')" :unit="u.yuan" :step="0.01" />
          <ConfigField v-model="draft.invite_paid_tickets" :label="t('gachaAdmin.config.invitePaidTickets')" :unit="u.tickets" :max="30" />
        </div>
      </section>

      <section class="card space-y-4 p-5">
        <h3 class="text-base font-semibold text-gray-900 dark:text-white">{{ t('gachaAdmin.config.urTitle') }}</h3>
        <div class="grid gap-4 sm:grid-cols-2">
          <ConfigField v-model="draft.ur_monthly_stock" :label="t('gachaAdmin.config.urStock')" :unit="u.perMonth" />
          <ConfigField v-model="draft.ur_fallback_amount" :label="t('gachaAdmin.config.urFallback')" :unit="u.yuan" :step="0.01" :max="200" />
        </div>
        <h3 class="pt-2 text-base font-semibold text-gray-900 dark:text-white">{{ t('gachaAdmin.config.launchTitle') }}</h3>
        <div class="grid gap-4 sm:grid-cols-2">
          <ConfigField v-model="draft.launch_threshold" :label="t('gachaAdmin.config.launchThreshold')" :unit="u.yuan" :step="0.01" />
          <ConfigField v-model="draft.launch_tickets" :label="t('gachaAdmin.config.launchTickets')" :unit="u.tickets" />
        </div>
      </section>
    </div>

    <section class="card p-5">
      <h3 class="text-base font-semibold text-gray-900 dark:text-white">{{ t('gachaAdmin.config.poolsTitle') }}</h3>
      <p class="mt-1 text-sm text-gray-500 dark:text-dark-400">{{ t('gachaAdmin.config.poolsHint') }}</p>
      <div class="mt-4 grid gap-5 lg:grid-cols-3">
        <div v-for="pool in poolKeys" :key="pool.key" class="rounded-lg border border-gray-200 p-4 dark:border-dark-700">
          <h4 class="text-sm font-semibold text-gray-900 dark:text-white">{{ t(`gachaAdmin.pool.${pool.label}`) }}</h4>
          <table class="mt-3 w-full text-sm">
            <thead>
              <tr class="text-left text-xs text-gray-500 dark:text-dark-400">
                <th class="pb-2 font-medium">{{ t('gachaAdmin.config.rarity') }}</th>
                <th class="pb-2 font-medium">{{ t('gachaAdmin.config.probability') }}</th>
                <th class="pb-2 font-medium">{{ t('gachaAdmin.config.amount') }}</th>
              </tr>
            </thead>
            <tbody>
              <tr v-for="row in pools[pool.key]" :key="row.rarity">
                <td class="py-1 pr-2"><span :class="rarityChipClass(row.rarity)">{{ row.rarity }}</span></td>
                <td class="py-1 pr-2">
                  <div class="flex items-center gap-1">
                    <input v-model.number="row.percent" type="number" required min="0" max="100" step="0.0001" class="input w-24 px-2 py-1.5 tabular-nums" :aria-label="`${row.rarity} ${t('gachaAdmin.config.probability')}`" />
                    <span class="text-gray-500">%</span>
                  </div>
                </td>
                <td class="py-1">
                  <span v-if="row.rarity === 'UR'" class="text-xs text-amber-700 dark:text-amber-300">{{ t('gachaAdmin.config.urPrize') }}</span>
                  <div v-else class="flex items-center gap-1">
                    <span class="text-gray-500">¥</span>
                    <input v-model.number="row.amount" type="number" required min="0" max="200" step="0.01" class="input w-20 px-2 py-1.5 tabular-nums" :aria-label="`${row.rarity} ${t('gachaAdmin.config.amount')}`" />
                  </div>
                </td>
              </tr>
            </tbody>
          </table>
          <p class="mt-3 text-xs" :class="poolOk(pool.key) ? 'text-gray-500 dark:text-dark-400' : 'font-medium text-red-600 dark:text-red-400'">
            {{ poolOk(pool.key) ? t('gachaAdmin.config.total', { total: poolPercent(pool.key) }) : t('gachaAdmin.config.totalBad', { total: poolPercent(pool.key) }) }}
            · {{ t('gachaAdmin.config.expected', { amount: poolEv(pool.key) }) }}
          </p>
        </div>
      </div>
    </section>

    <div class="sticky bottom-0 z-10 -mx-1 flex flex-wrap items-center gap-3 rounded-xl border border-gray-200 bg-white/95 px-4 py-3 shadow-sm backdrop-blur dark:border-dark-700 dark:bg-dark-800/95">
      <span v-if="!validInputs" role="alert" class="text-sm text-red-600 dark:text-red-400">{{ t('gachaAdmin.config.invalidInputs') }}</span>
      <span v-else-if="dirty" class="text-sm text-amber-700 dark:text-amber-300">{{ t('gachaAdmin.config.unsaved') }}</span>
      <div class="ml-auto flex gap-2">
        <button type="button" class="btn btn-secondary" :disabled="!dirty || saving" @click="reset">{{ t('gachaAdmin.config.reset') }}</button>
        <button type="submit" class="btn btn-primary" :disabled="!dirty || !validInputs || saving" data-test="gacha-admin-config-save">{{ t('gachaAdmin.config.save') }}</button>
      </div>
    </div>
  </form>
</template>

<script setup lang="ts">
import { computed, reactive, ref, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import Toggle from '@/components/common/Toggle.vue'
import type { GachaConfig, GachaPrizeConfig } from '@/api/admin/gacha'
import type { GachaRarity } from '@/features/gacha/catalog'
import { useAppStore } from '@/stores/app'
import { extractApiErrorMessage } from '@/utils/apiError'
import ConfigField from './ConfigField.vue'
import {
  GACHA_WEIGHT_TOTAL,
  moneyPrecise,
  percentToWeight,
  poolExpected,
  rarityChipClass,
  useGachaAdminApi,
  weightToPercent
} from './useGachaAdmin'

type PoolKey = 'free_pool' | 'single_pool' | 'guaranteed_pool'
interface PoolRow {
  rarity: GachaRarity
  percent: number
  amount: number
}

const props = defineProps<{ config: GachaConfig }>()
const emit = defineEmits<{ saved: [config: GachaConfig] }>()

const { t } = useI18n()
const api = useGachaAdminApi()
const appStore = useAppStore()

const u = computed(() => ({
  yuan: t('gachaAdmin.config.units.yuan'),
  tickets: t('gachaAdmin.config.units.tickets'),
  days: t('gachaAdmin.config.units.days'),
  draws: t('gachaAdmin.config.units.draws'),
  perMonth: t('gachaAdmin.config.units.perMonth')
}))

const poolKeys: Array<{ key: PoolKey; label: string }> = [
  { key: 'free_pool', label: 'free' },
  { key: 'single_pool', label: 'single' },
  { key: 'guaranteed_pool', label: 'guaranteed' }
]

const draft = reactive<GachaConfig>(clone(props.config))
const pools = reactive<Record<PoolKey, PoolRow[]>>(toRows(props.config))
const saving = ref(false)

function clone(cfg: GachaConfig): GachaConfig {
  return JSON.parse(JSON.stringify(cfg)) as GachaConfig
}

function toRows(cfg: GachaConfig): Record<PoolKey, PoolRow[]> {
  const map = (pool: GachaPrizeConfig[]) => pool.map((p) => ({ rarity: p.rarity, percent: Number.isFinite(p.weight) ? weightToPercent(p.weight) : Number.NaN, amount: p.amount }))
  return { free_pool: map(cfg.free_pool), single_pool: map(cfg.single_pool), guaranteed_pool: map(cfg.guaranteed_pool) }
}

function rowsToPool(rows: PoolRow[]): GachaPrizeConfig[] {
  return rows.map((r) => ({ rarity: r.rarity, weight: percentToWeight(r.percent), amount: r.rarity === 'UR' ? 0 : Number(r.amount) }))
}

function payload(): GachaConfig {
  return {
    ...clone(draft),
    free_pool: rowsToPool(pools.free_pool),
    single_pool: rowsToPool(pools.single_pool),
    guaranteed_pool: rowsToPool(pools.guaranteed_pool)
  }
}

function poolWeight(key: PoolKey): number {
  return rowsToPool(pools[key]).reduce((sum, p) => sum + p.weight, 0)
}

function poolOk(key: PoolKey): boolean {
  return poolWeight(key) === GACHA_WEIGHT_TOTAL
}

function poolPercent(key: PoolKey): string {
  return String(Math.round(poolWeight(key)) / 10_000)
}

function poolEv(key: PoolKey): string {
  return moneyPrecise(poolExpected(rowsToPool(pools[key]), Number(draft.ur_fallback_amount) || 0))
}

function validCount(value: number, min = 0, max = 2_147_483_647) {
  return Number.isInteger(value) && value >= min && value <= max
}

function validAmount(value: number, max = Infinity) {
  return Number.isFinite(value) && value >= 0 && value <= max
}

// 先验证输入原值。JSON 克隆会把 NaN 变成 null，Number('') 也会变成 0。
const validInputs = computed(() => {
  if (![draft.free_min_recharge_30d, draft.free_daily_budget, draft.invite_paid_threshold, draft.launch_threshold]
    .every((value) => validAmount(value)) || !validAmount(draft.ur_fallback_amount, 200)) return false
  if (![draft.tickets_per_topup_cap, draft.tickets_per_user_month_cap, draft.invite_daily_cap, draft.ur_monthly_stock, draft.launch_tickets]
    .every((value) => validCount(value))) return false
  if (!validCount(draft.pity_threshold, 1, 10000) || !validCount(draft.ticket_validity_days, 1, 365)
    || !validCount(draft.invite_register_tickets, 0, 10) || !validCount(draft.invite_paid_tickets, 0, 30)) return false
  if (!draft.ticket_tiers.every((tier, i, tiers) => validAmount(tier.min_amount)
    && tier.min_amount > (i ? tiers[i - 1].min_amount : 0) && validCount(tier.tickets, 1))) return false
  if (!pools.single_pool.concat(pools.guaranteed_pool).some((r) => r.rarity === 'SSR')) return false
  return poolKeys.every(({ key }) => pools[key].every((r) => validAmount(r.percent, 100)
    && validAmount(r.amount, 200) && (r.rarity !== 'SSR' || Math.round(r.amount * 1e8) > 0)))
})

const dirty = computed(() => !validInputs.value || JSON.stringify(payload()) !== JSON.stringify(props.config))

function addTier() {
  const last = draft.ticket_tiers[draft.ticket_tiers.length - 1]
  draft.ticket_tiers.push({ min_amount: last ? last.min_amount * 2 : 10, tickets: last ? last.tickets * 2 : 1 })
}

function reset() {
  Object.assign(draft, clone(props.config))
  Object.assign(pools, toRows(props.config))
}

watch(() => props.config, reset)

async function save() {
  if (saving.value || !validInputs.value) return
  if (!poolKeys.every((p) => poolOk(p.key))) {
    appStore.showError(t('gachaAdmin.config.invalidPools'))
    return
  }
  saving.value = true
  try {
    const saved = await api.updateConfig(payload())
    appStore.showSuccess(t('gachaAdmin.config.saved'))
    emit('saved', saved)
  } catch (err) {
    appStore.showError(extractApiErrorMessage(err, t('common.error')))
  } finally {
    saving.value = false
  }
}
</script>
