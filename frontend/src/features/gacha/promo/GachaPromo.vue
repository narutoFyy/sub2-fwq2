<template>
  <p
    v-if="variant === 'recharge' && rechargeText"
    class="flex flex-wrap items-center gap-x-2 gap-y-1 text-xs text-gray-500 dark:text-dark-400"
    data-testid="gacha-promo-recharge"
  >
    <img :src="CARD_BACK_THUMB_URL" alt="" class="h-4 w-auto rounded-[2px]" draggable="false" />
    <span>{{ rechargeText }}</span>
    <RouterLink to="/gacha" class="text-primary-600 hover:underline dark:text-primary-400">{{ t('gacha.promo.go') }}</RouterLink>
  </p>

  <div
    v-else-if="variant === 'affiliate' && inviteRules"
    class="card flex flex-col gap-4 p-5 sm:flex-row sm:items-center sm:justify-between"
    data-testid="gacha-promo-affiliate"
  >
    <div class="flex min-w-0 items-start gap-3.5">
      <img :src="CARD_BACK_THUMB_URL" alt="" class="h-12 w-auto shrink-0 rounded" draggable="false" />
      <div class="min-w-0">
        <p class="text-sm font-semibold text-gray-900 dark:text-white">{{ t('gacha.promo.affiliateTitle') }}</p>
        <p class="mt-1 text-sm text-gray-600 dark:text-dark-300">
          {{
            t('gacha.promo.affiliate', {
              reg: inviteRules.invite_register_tickets,
              paid: inviteRules.invite_paid_tickets,
              min: yuan(inviteRules.invite_paid_threshold)
            })
          }}
        </p>
      </div>
    </div>
    <div class="flex shrink-0 items-center gap-4">
      <span v-if="earned > 0" class="text-xs text-gray-500 dark:text-dark-400">{{ t('gacha.promo.earned', { n: earned }) }}</span>
      <RouterLink to="/gacha" class="btn btn-secondary btn-sm">{{ t('gacha.promo.go') }}</RouterLink>
    </div>
  </div>
</template>

<script setup lang="ts">
import { computed, onMounted } from 'vue'
import { useI18n } from 'vue-i18n'
import { CARD_BACK_THUMB_URL } from '../catalog'
import { formatTicketTiers, useGachaApi, useGachaStatus, yuan } from '../useGacha'

// recharge：充值页 / 卡密页里一行送券档位；affiliate：邀请页里的「邀请送抽卡券」卡片。
// 抽卡活动关着、或后端还没有抽卡接口时什么都不渲染。
const props = defineProps<{ variant: 'recharge' | 'affiliate' }>()
const { t } = useI18n()
const { status, load } = useGachaStatus(useGachaApi())

onMounted(() => {
  load().catch(() => undefined)
})

const rechargeText = computed(() => {
  const s = status.value
  if (props.variant !== 'recharge' || !s?.enabled || !s.rules?.ticket_tiers.length) return ''
  return t('gacha.promo.recharge', { tiers: formatTicketTiers(s.rules.ticket_tiers, t) })
})

const inviteRules = computed(() => {
  const s = status.value
  const r = s?.rules
  if (props.variant !== 'affiliate' || !s?.enabled || !r?.invite_enabled) return null
  if (r.invite_register_tickets <= 0 && r.invite_paid_tickets <= 0) return null
  return r
})

const earned = computed(() => status.value?.invite_tickets ?? 0)
</script>
