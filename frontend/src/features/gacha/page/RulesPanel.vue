<template>
  <div class="space-y-8 text-sm">
    <section>
      <h3 class="mb-1 text-sm font-semibold text-gray-900 dark:text-white">{{ t('gacha.rules.rewardTitle') }}</h3>
      <p class="mb-3 text-gray-500 dark:text-dark-400">{{ t('gacha.rules.rewardLead') }}</p>
      <OddsTable :pools="status.pools" />
    </section>

    <section v-if="rules">
      <h3 class="mb-3 text-sm font-semibold text-gray-900 dark:text-white">{{ t('gacha.rules.earnTitle') }}</h3>
      <dl class="divide-y divide-gray-100 rounded-xl border border-gray-100 dark:divide-dark-700 dark:border-dark-700">
        <div
          v-for="row in earnRows"
          :key="row.key"
          class="grid gap-1 px-4 py-3 sm:grid-cols-[12rem_1fr] sm:gap-4"
          :class="{ 'bg-amber-50/60 font-medium dark:bg-amber-400/5': row.key.startsWith('invite') }"
        >
          <dt class="text-gray-500 dark:text-dark-400">{{ row.label }}</dt>
          <dd class="text-gray-900 dark:text-gray-100">
            {{ row.value }}
            <span v-if="row.sub" class="mt-0.5 block text-xs font-normal text-gray-400 dark:text-dark-500">{{ row.sub }}</span>
          </dd>
        </div>
      </dl>
    </section>

    <section>
      <h3 class="mb-3 text-sm font-semibold text-gray-900 dark:text-white">{{ t('gacha.rules.drawTitle') }}</h3>
      <ul class="list-disc space-y-1.5 pl-5 text-gray-600 dark:text-dark-300">
        <li>{{ t('gacha.rules.cost') }}</li>
        <li v-if="rules">{{ t('gacha.rules.validity', { days: rules.ticket_validity_days }) }}</li>
        <li>{{ t('gacha.odds.tenNote') }}</li>
        <li>{{ t('gacha.odds.pity', { n: status.pity_threshold }) }}</li>
        <li>{{ t('gacha.odds.ur', { amount: formatReward(status.ur_fallback_amount ?? 20) }) }}</li>
        <li>{{ t('gacha.odds.rewardNote') }}</li>
        <li v-if="terms?.limit">{{ terms.limit }}</li>
        <li v-if="terms">{{ t('gacha.rules.inviteRisk') }}</li>
        <li>{{ t('gacha.rules.refund') }}</li>
        <li v-if="terms && rules && rules.invite_paid_tickets > 0 && rules.invite_paid_threshold > 0">
          {{ t('gacha.rules.refundInvite', { min: yuan(rules.invite_paid_threshold), n: rules.invite_paid_tickets }) }}
        </li>
        <li>{{ t('gacha.rules.fair') }}</li>
      </ul>
    </section>
  </div>
</template>

<script setup lang="ts">
import { computed } from 'vue'
import { useI18n } from 'vue-i18n'
import OddsTable from './OddsTable.vue'
import { formatReward, formatTicketTiers, yuan } from '../useGacha'
import type { InviteTerms } from './useInviteTerms'
import type { GachaStatus } from '@/api/gacha'

const props = defineProps<{ status: GachaStatus; terms: InviteTerms }>()
const { t } = useI18n()

const rules = computed(() => props.status.rules ?? null)
const terms = computed(() => props.terms)

interface EarnRow {
  key: string
  label: string
  value: string
  sub?: string
}

const earnRows = computed<EarnRow[]>(() => {
  const r = rules.value
  if (!r) return []
  const rows: EarnRow[] = []
  if (terms.value && r.invite_register_tickets > 0) {
    rows.push({
      key: 'invite-register',
      label: t('gacha.rules.inviteRegister'),
      value: t('gacha.rules.inviteRegisterValue', { n: r.invite_register_tickets }, r.invite_register_tickets)
    })
  }
  if (terms.value && r.invite_paid_tickets > 0) {
    rows.push({
      key: 'invite-paid',
      label: r.invite_paid_threshold > 0
        ? t('gacha.rules.invitePaid', { min: yuan(r.invite_paid_threshold) })
        : t('gacha.progress.topUp'),
      value: t('gacha.rules.invitePaidValue', { n: r.invite_paid_tickets }, r.invite_paid_tickets)
    })
  }
  if (r.ticket_tiers.length) {
    rows.push({
      key: 'recharge',
      label: t('gacha.rules.recharge'),
      value: formatTicketTiers(r.ticket_tiers, t),
      sub:
        r.tickets_per_topup_cap > 0 && r.tickets_per_user_month_cap > 0
          ? t('gacha.rules.rechargeCap', { per: r.tickets_per_topup_cap, month: r.tickets_per_user_month_cap })
          : undefined
    })
  }
  rows.push({
    key: 'free',
    label: t('gacha.rules.free'),
    value: t('gacha.rules.freeValue', { min: yuan(props.status.free_min_recharge_30d) })
  })
  if (r.launch_tickets > 0 && r.launch_threshold > 0) {
    rows.push({
      key: 'launch',
      label: t('gacha.rules.launch'),
      value: t('gacha.rules.launchValue', { min: yuan(r.launch_threshold), n: r.launch_tickets })
    })
  }
  return rows
})
</script>
