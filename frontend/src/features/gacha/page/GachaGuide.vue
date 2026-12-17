<template>
  <div data-testid="gacha-guide">
    <!-- 抽卡能拿到什么（「查看奖池」弹层） -->
    <section v-if="part === 'reward'" class="flex flex-col">
      <p class="text-sm text-gray-600 dark:text-dark-300">{{ t('gacha.guide.rewardLead') }}</p>
      <RewardLadder class="mt-3" :pools="status.pools" />
      <p class="mt-auto pt-3 text-xs text-gray-500 dark:text-dark-400">
        {{ t('gacha.guide.rewardNote', { n: status.pity_threshold }) }}
      </p>
    </section>

    <!-- 怎么获得抽卡机会：邀请好友放最前面 -->
    <section v-else class="flex flex-col">
      <div v-if="terms" class="invite-box" data-testid="gacha-guide-invite">
        <p class="text-sm font-medium text-gray-900 dark:text-white">{{ t('gacha.guide.inviteHead') }}</p>
        <p v-if="terms.limit" class="mt-1 text-xs text-gray-500 dark:text-dark-300">{{ terms.limit }}</p>
        <ul class="mt-2 space-y-1.5 text-sm">
          <li v-for="row in inviteRows" :key="row.key" class="flex items-start gap-2.5">
            <span class="mt-px shrink-0 whitespace-nowrap rounded-md bg-amber-100 px-1.5 py-px text-xs font-semibold tabular-nums text-amber-700 dark:bg-amber-400/10 dark:text-amber-300">
              {{ row.gain }}
            </span>
            <span class="min-w-0 text-gray-800 dark:text-gray-200">
              {{ row.title }}
              <span v-if="row.sub" class="text-xs text-gray-500 dark:text-dark-400">· {{ row.sub }}</span>
            </span>
          </li>
        </ul>
        <div class="mt-3 flex flex-wrap items-center gap-x-4 gap-y-2">
          <button
            v-if="terms.canInvite"
            type="button"
            class="btn btn-primary btn-sm flex-1 justify-center sm:flex-none"
            :disabled="copying"
            @click="copyLink"
          >
            <Icon name="copy" size="sm" />
            <span>{{ t('gacha.invite.copy') }}</span>
          </button>
          <button
            type="button"
            class="text-sm text-gray-600 underline-offset-4 hover:text-gray-900 hover:underline dark:text-dark-300 dark:hover:text-white"
            @click="emit('show-invites')"
          >
            {{ t('gacha.guide.inviteDetail') }}
          </button>
          <span v-if="earned > 0" class="text-xs text-gray-500 dark:text-dark-400 sm:ml-auto">
            {{ t('gacha.invite.earned', { n: earned }) }}
          </span>
        </div>
      </div>

      <p v-if="inviteRows.length" class="mt-4 text-xs font-medium text-gray-500 dark:text-dark-400">{{ t('gacha.guide.otherWays') }}</p>
      <ul class="divide-y divide-gray-100 text-sm dark:divide-dark-700">
        <li v-for="row in otherRows" :key="row.key" class="flex items-start gap-3 py-2.5">
          <span class="mt-px shrink-0 whitespace-nowrap rounded-md bg-gray-100 px-1.5 py-px text-xs font-semibold tabular-nums text-gray-600 dark:bg-dark-700 dark:text-dark-300">
            {{ row.gain }}
          </span>
          <span class="min-w-0 text-gray-800 dark:text-gray-200">
            {{ row.title }}
            <span v-if="row.sub" class="mt-0.5 block text-xs text-gray-500 dark:text-dark-400">{{ row.sub }}</span>
          </span>
        </li>
      </ul>
    </section>
  </div>
</template>

<script setup lang="ts">
import { computed } from 'vue'
import { useI18n } from 'vue-i18n'
import Icon from '@/components/icons/Icon.vue'
import RewardLadder from './RewardLadder.vue'
import type { InviteTerms } from './useInviteTerms'
import { useInviteCopy } from './useInviteCopy'
import { formatTicketTiers, yuan } from '../useGacha'
import type { GachaStatus } from '@/api/gacha'

const props = defineProps<{ status: GachaStatus; terms: InviteTerms; part: 'reward' | 'earn' }>()
const emit = defineEmits<{ 'show-invites': [] }>()
const { t } = useI18n()
const { copying, copyLink } = useInviteCopy(() => !!props.terms?.canInvite)

const earned = computed(() => props.status.invite_tickets ?? 0)

interface EarnRow {
  key: string
  gain: string
  title: string
  sub?: string
}

const earnRows = computed<EarnRow[]>(() => {
  const s = props.status
  const r = s.rules
  const rows: EarnRow[] = []
  if (props.terms && props.terms.register > 0) {
    rows.push({
      key: 'invite-register',
      gain: t('gacha.invite.gain', { n: props.terms.register }),
      title: t('gacha.guide.inviteRegister')
    })
  }
  if (props.terms && r && r.invite_paid_tickets > 0) {
    rows.push({
      key: 'invite-paid',
      gain: t('gacha.invite.gain', { n: r.invite_paid_tickets }),
      title: r.invite_paid_threshold > 0
        ? t('gacha.guide.invitePaid', { min: yuan(r.invite_paid_threshold) })
        : t('gacha.progress.topUp')
    })
  }
  rows.push({
    key: 'free',
    gain: t('gacha.guide.freeGain'),
    title: t('gacha.guide.free'),
    sub: t('gacha.guide.freeSub', { min: yuan(s.free_min_recharge_30d) })
  })
  if (r?.ticket_tiers.length) {
    const counts = r.ticket_tiers.map((tier) => tier.tickets)
    rows.push({
      key: 'recharge',
      gain: t('gacha.guide.rechargeGain', { min: Math.min(...counts), max: Math.max(...counts) }),
      title: t('gacha.guide.recharge'),
      sub: formatTicketTiers(r.ticket_tiers, t)
    })
  }
  return rows
})

const inviteRows = computed(() => earnRows.value.filter((row) => row.key.startsWith('invite')))
const otherRows = computed(() => earnRows.value.filter((row) => !row.key.startsWith('invite')))
</script>

<style scoped>
.invite-box {
  border-radius: 10px;
  border: 1px solid rgb(217 168 74 / 0.35);
  background: rgb(217 168 74 / 0.08);
  padding: 12px 14px;
}
</style>
