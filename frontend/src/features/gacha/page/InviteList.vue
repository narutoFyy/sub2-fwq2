<template>
  <div data-testid="gacha-invite-list">
    <!-- 规则 + 复制链接：这一页最该做的事放最上面 -->
    <div class="invite-hero">
      <div class="min-w-0 flex-1">
        <p class="text-sm font-medium text-gray-900 dark:text-white">{{ t('gacha.inviteTab.lead') }}</p>
        <p class="mt-1 text-xs text-gray-600 dark:text-dark-300">
          {{ terms.lines.join(' · ') }}
          <span v-if="terms.limit" class="block">{{ terms.limit }}</span>
        </p>
      </div>
      <button v-if="terms.canInvite" type="button" class="btn btn-primary btn-sm shrink-0" :disabled="copying" @click="copyLink">
        <Icon name="copy" size="sm" />
        <span>{{ t('gacha.invite.copy') }}</span>
      </button>
    </div>

    <dl class="mt-4 grid gap-2 text-center" :class="stats.length === 3 ? 'grid-cols-3' : 'grid-cols-2'">
      <div v-for="stat in stats" :key="stat.key" class="rounded-lg bg-gray-50 px-2 py-2.5 dark:bg-dark-800">
        <dd class="text-lg font-semibold tabular-nums text-gray-900 dark:text-white">{{ stat.value }}</dd>
        <dt class="mt-0.5 text-xs text-gray-500 dark:text-dark-400">{{ stat.label }}</dt>
      </div>
    </dl>

    <p v-if="!loading && !items.length" class="py-10 text-center text-sm text-gray-400 dark:text-dark-500">
      {{ t('gacha.inviteTab.empty') }}
    </p>
    <ul v-else class="mt-3 divide-y divide-gray-100 dark:divide-dark-700">
      <li v-for="(item, i) in items" :key="`${item.invitee_email}-${item.registered_at}-${i}`" class="flex flex-wrap items-center gap-x-3 gap-y-1.5 py-2.5">
        <div class="min-w-0 flex-1">
          <p class="truncate text-sm text-gray-800 dark:text-gray-100">{{ item.invitee_email || t('gacha.inviteTab.anonymous') }}</p>
          <p class="mt-0.5 text-xs tabular-nums text-gray-400 dark:text-dark-500">
            {{ t('gacha.inviteTab.registeredAt', { date: formatDate(item.registered_at) }) }}
          </p>
        </div>
        <div class="flex shrink-0 gap-1.5">
          <span class="whitespace-nowrap rounded-md px-1.5 py-px text-xs tabular-nums" :class="chipClass(item.register_status)">{{ registerLabel(item) }}</span>
          <span v-if="rules && rules.invite_paid_tickets > 0" class="whitespace-nowrap rounded-md px-1.5 py-px text-xs tabular-nums" :class="chipClass(item.paid_status)">{{ paidLabel(item) }}</span>
        </div>
      </li>
    </ul>
    <div v-if="items.length < total" class="pt-4 text-center">
      <button type="button" class="btn btn-secondary btn-sm" :disabled="loading" @click="loadMore()">
        {{ t('gacha.loadMore') }}
      </button>
    </div>
    <p class="mt-4 text-xs text-gray-400 dark:text-dark-500">{{ t('gacha.inviteTab.note') }}</p>
  </div>
</template>

<script setup lang="ts">
import { computed, onMounted, ref } from 'vue'
import { useI18n } from 'vue-i18n'
import Icon from '@/components/icons/Icon.vue'
import { useGachaApi, yuan } from '../useGacha'
import type { InviteTerms } from './useInviteTerms'
import { useInviteCopy } from './useInviteCopy'
import type { GachaInviteGrantStatus, GachaInviteRecord, GachaInviteSummary, GachaPublicRules } from '@/api/gacha'

const props = defineProps<{ rules: GachaPublicRules; terms: NonNullable<InviteTerms> }>()
const rules = computed(() => props.rules)
const { t } = useI18n()
const api = useGachaApi()
const { copying, copyLink } = useInviteCopy(() => !!props.terms?.canInvite)

const items = ref<GachaInviteRecord[]>([])
const total = ref(0)
const page = ref(0)
const loading = ref(false)
const summary = ref<GachaInviteSummary>({ invited: 0, paid_reached: 0, tickets: 0 })

const stats = computed(() => [
  { key: 'invited', value: summary.value.invited, label: t('gacha.inviteTab.statInvited') },
  ...(rules.value.invite_paid_tickets > 0 && rules.value.invite_paid_threshold > 0 ? [{
    key: 'paid',
    value: summary.value.paid_reached,
    label: t('gacha.inviteTab.statPaid', { min: yuan(rules.value.invite_paid_threshold) })
  }] : []),
  { key: 'tickets', value: summary.value.tickets, label: t('gacha.inviteTab.statTickets') }
])

function chipClass(status: GachaInviteGrantStatus) {
  if (status === 'granted') return 'bg-amber-100 text-amber-700 dark:bg-amber-400/10 dark:text-amber-300'
  if (status === 'revoked') return 'bg-gray-100 text-gray-400 line-through dark:bg-dark-700 dark:text-dark-500'
  return 'bg-gray-100 text-gray-500 dark:bg-dark-700 dark:text-dark-400'
}

function registerLabel(item: GachaInviteRecord) {
  if (item.register_status === 'granted') return t('gacha.inviteTab.registerGranted', { n: item.register_tickets })
  if (item.register_status === 'revoked') return t('gacha.inviteTab.revoked')
  return t('gacha.inviteTab.registerNone')
}

function paidLabel(item: GachaInviteRecord) {
  const min = yuan(rules.value.invite_paid_threshold)
  if (item.paid_status === 'granted') return t('gacha.inviteTab.paidGranted', { n: item.paid_tickets })
  if (item.paid_status === 'revoked') return t('gacha.inviteTab.revoked')
  if (item.paid_status === 'pending') return rules.value.invite_paid_threshold > 0
    ? t('gacha.inviteTab.paidPending', { min }) : t('gacha.progress.awaitingPayment')
  return t('gacha.inviteTab.paidNone')
}

function formatDate(value: string) {
  const d = new Date(value)
  if (Number.isNaN(d.getTime())) return value
  return `${d.getFullYear()}-${String(d.getMonth() + 1).padStart(2, '0')}-${String(d.getDate()).padStart(2, '0')}`
}

// 每次刷新换一个序号：刷新时还在路上的旧请求回来后直接丢掉，不会把新列表冲乱
let listSeq = 0

async function loadMore(force = false) {
  if (loading.value && !force) return
  const seq = listSeq
  const nextPage = page.value + 1
  loading.value = true
  try {
    const res = await api.getInvites(nextPage, 20)
    if (seq !== listSeq) return
    items.value = nextPage === 1 ? res.items : [...items.value, ...res.items]
    total.value = res.total
    if (res.summary) summary.value = res.summary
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

<style scoped>
.invite-hero {
  display: flex;
  flex-wrap: wrap;
  align-items: center;
  gap: 12px 16px;
  border-radius: 10px;
  border: 1px solid rgb(217 168 74 / 0.35);
  background: rgb(217 168 74 / 0.08);
  padding: 12px 14px;
}
</style>
