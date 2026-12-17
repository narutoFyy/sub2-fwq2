<template>
  <div :inert="sharing || undefined" class="gacha mx-auto max-w-5xl space-y-6">
    <!-- 牌桌：始终是深色，卡和光效只在暗底上好看 -->
    <section class="stage" :class="{ 'is-busy': busy }">
      <PoolButton
        v-if="status?.enabled"
        class="stage__pool"
        :active="!busy && phase !== 'ten'"
        :aria-label="t('gacha.guide.poolTitle')"
        @click="poolOpen = true"
      >
        {{ t('gacha.guide.poolButton') }}
      </PoolButton>
      <div class="stage__table">
        <div ref="cardEl" class="stage__card" :class="{ 'is-hidden': cardHidden }">
          <HoloCard v-model:flipped="stageFlipped" :card="deckCard" :interactive="phase === 'idle' || phase === 'result'" />
        </div>

        <div class="stage__panel">
          <template v-if="phase === 'result' && single">
            <p class="stage__meta">
              <span :class="`rarity rarity--${single.record.rarity}`">{{ single.record.rarity }}</span>
              {{ t(`gacha.rarity.${single.record.rarity}`) }}
              <span v-if="single.record.pity_triggered" class="stage__pity-tag">{{ t('gacha.result.pity') }}</span>
            </p>
            <h2 class="stage__name">{{ localizedCardName(single.card, locale) }}</h2>
            <p class="stage__reward">{{ singleNote }}</p>
            <div class="stage__actions">
              <button type="button" class="g-btn" @click="openShare">{{ t('gacha.share.open') }}</button>
              <button type="button" class="g-btn" @click="collect">{{ t('gacha.result.close') }}</button>
              <button v-if="againMode" type="button" class="g-btn g-btn--primary" @click="startDraw(againMode)">
                {{ t('gacha.result.again') }}
                <span class="g-btn__sub">{{ t('gacha.stage.cost', 1) }}</span>
              </button>
            </div>
          </template>

          <template v-else-if="status">
            <div class="stage__stats">
              <TenProgress v-if="status.enabled" :tickets="status.tickets_available" :terms="terms" />
              <div class="stage__details">
                <p class="stage__tickets">
                  <template v-if="!status.enabled">{{ t('gacha.stage.tickets', status.tickets_available) }}</template>
                  <span v-if="expiringSoon" class="stage__muted">{{ expiringSoon }}</span>
                  <button v-if="status.enabled" type="button" class="stage__earn-link" @click="earnOpen = true">
                    {{ t('gacha.guide.earnLink') }}
                  </button>
                </p>
                <div class="stage__pity" :title="pityLabel">
                  <span class="stage__pity-bar"><span :style="{ width: `${pityPercent}%` }" /></span>
                  <span class="stage__muted">{{ pityLabel }}</span>
                </div>
              </div>
            </div>

            <div class="stage__actions stage__summons">
              <SummonButton
                mode="free"
                :heading="t('gacha.summon.free')"
                :cost="t('gacha.summon.freeCost')"
                :aria-label="t('gacha.summon.freeAria')"
                :disabled="!canFree || busy"
                :active="summonActive"
                @click="startDraw('free')"
              />
              <SummonButton
                mode="one"
                :heading="t('gacha.summon.one')"
                :amount="1"
                :cost="t('gacha.summon.ticketUnit', 1)"
                :aria-label="t('gacha.summon.oneAria')"
                :disabled="!canSingle || busy"
                :active="summonActive"
                @click="startDraw('single')"
              />
              <SummonButton
                mode="ten"
                :heading="t('gacha.summon.ten')"
                :amount="10"
                :cost="t('gacha.summon.ticketUnit', 10)"
                :aria-label="t('gacha.summon.tenAria')"
                :disabled="!canTen || busy"
                :active="summonActive"
                @click="startDraw('ten')"
              />
            </div>
            <p v-for="line in reasons" :key="line" class="stage__muted stage__reason">{{ line }}</p>
          </template>

          <p v-else class="stage__muted">{{ loadFailed ? t('gacha.errors.loadFailed') : '' }}</p>
        </div>
      </div>
      <RecentWins v-if="status?.enabled" />
    </section>

    <!-- 奖池及拿券说明 -->
    <BaseDialog :show="poolOpen && !!status" :title="t('gacha.guide.poolTitle')" width="narrow" close-on-click-outside @close="poolOpen = false">
      <GachaGuide v-if="status" part="reward" :status="status" :terms="terms" />
    </BaseDialog>
    <BaseDialog :show="earnOpen && !!status" :title="t('gacha.guide.earnDialogTitle')" width="narrow" close-on-click-outside @close="earnOpen = false">
      <GachaGuide v-if="status" part="earn" :status="status" :terms="terms" @show-invites="showInvites" />
    </BaseDialog>

    <!-- 卡册 / 记录 / 券 / 规则 -->
    <section class="card p-5">
      <nav ref="tabsEl" class="mb-5 flex scroll-mt-20 gap-1 overflow-x-auto border-b border-gray-100 dark:border-dark-700" role="tablist">
        <button
          v-for="tab in tabs"
          :key="tab.key"
          type="button"
          role="tab"
          :aria-selected="activeTab === tab.key"
          class="-mb-px whitespace-nowrap border-b-2 px-3 pb-2.5 text-sm transition-colors"
          :class="
            activeTab === tab.key
              ? 'border-gray-900 font-medium text-gray-900 dark:border-white dark:text-white'
              : 'border-transparent text-gray-500 hover:text-gray-800 dark:text-dark-400 dark:hover:text-gray-200'
          "
          @click="activeTab = tab.key"
        >
          {{ tab.label }}
        </button>
      </nav>
      <CardBook v-if="activeTab === 'book'" :items="collection" @view="viewCard = $event" />
      <DrawHistory v-else-if="activeTab === 'history'" ref="historyRef" />
      <TicketList v-else-if="activeTab === 'tickets'" ref="ticketsRef" />
      <InviteList v-else-if="activeTab === 'invites' && terms && status?.rules" ref="invitesRef" :rules="status.rules" :terms="terms" />
      <RulesPanel v-else-if="status" :status="status" :terms="terms" />
    </section>

    <!-- 演出 -->
    <SummonFx
      v-if="fx && fx.kind !== 'ur'"
      ref="summonRef"
      :key="fx.key"
      :back-url="CARD_BACK_URL"
      :front-url="fx.front"
      :tier="fx.tier"
      :get-target-rect="targetRect"
      @revealed="onRevealed"
      @done="onFxDone"
    />
    <UrReveal
      v-if="fx && fx.kind === 'ur'"
      :key="fx.key"
      :back-url="CARD_BACK_URL"
      :front-url="fx.front"
      :get-target-rect="targetRect"
      @revealed="onRevealed"
      @done="onFxDone"
    />
    <button
      v-if="fx && fx.kind !== 'ur' && !skipped"
      type="button"
      class="skip-layer"
      :aria-label="t('gacha.stage.skip')"
      @click="skip"
    >
      <span>{{ t('gacha.stage.skip') }}</span>
    </button>

    <TenPullReveal
      v-if="phase === 'ten' && tenResult"
      :key="tenResult.cards[0]?.batch_id"
      :cards="tenResult.cards"
      :total-reward="tenResult.total_reward"
      :can-again="canTen"
      :blocked="sharing"
      @share="openShare"
      @close="closeBoard"
      @again="againTen"
    />

    <ShareDialog
      v-if="sharing && resultCards.length"
      :cards="resultCards"
      :invite="!!terms?.canInvite"
      @close="closeShare"
    />

    <CardViewer v-if="viewCard" :card="viewCard" @close="viewCard = null" />
  </div>
</template>

<script setup lang="ts">
import { computed, nextTick, onBeforeUnmount, onMounted, ref, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import HoloCard from '../components/HoloCard.vue'
import UrReveal from '../components/UrReveal.vue'
import SummonFx from '../fx/SummonFx.vue'
import TenProgress from './TenProgress.vue'
import RecentWins from './RecentWins.vue'
import ShareDialog from './ShareDialog.vue'
import { useInviteTerms } from './useInviteTerms'
import TenPullReveal from './TenPullReveal.vue'
import CardBook from './CardBook.vue'
import DrawHistory from './DrawHistory.vue'
import TicketList from './TicketList.vue'
import InviteList from './InviteList.vue'
import SummonButton from './SummonButton.vue'
import RulesPanel from './RulesPanel.vue'
import GachaGuide from './GachaGuide.vue'
import PoolButton from './PoolButton.vue'
import BaseDialog from '@/components/common/BaseDialog.vue'
import CardViewer from './CardViewer.vue'
import { localizedCardName, CARD_BACK_URL, GACHA_CARD_TOTAL, cardImageUrl, cardThumbUrl, type GachaCard } from '../catalog'
import { loadImage } from '../holo/renderer'
import { RARITY_TIER } from '../fx/glkit'
import { cardById, currentUserId, formatReward, useGachaApi, useGachaStatus } from '../useGacha'
import { sessionCurrent } from '@/api/session'
import { useAppStore } from '@/stores/app'
import { extractApiErrorMessage } from '@/utils/apiError'
import type { GachaCollectionItem, GachaDrawMode, GachaDrawRecord, GachaDrawResult } from '@/api/gacha'
import './gacha.css'

const emit = defineEmits<{ (e: 'rewarded', result: GachaDrawResult): void }>()

const { t, locale } = useI18n()
const api = useGachaApi()
const appStore = useAppStore()
const { status, load, patch, checkActivity, loading } = useGachaStatus(api)

type Phase = 'idle' | 'requesting' | 'summoning' | 'result' | 'ten'
type TabKey = 'book' | 'history' | 'tickets' | 'invites' | 'odds'

const phase = ref<Phase>('idle')
const loadFailed = ref(false)
const deckCard = ref<GachaCard>(cardById(1))
const stageFlipped = ref(true)
const cardHidden = ref(false)
const cardEl = ref<HTMLElement | null>(null)
const summonRef = ref<InstanceType<typeof SummonFx> | null>(null)
const historyRef = ref<InstanceType<typeof DrawHistory> | null>(null)
const ticketsRef = ref<InstanceType<typeof TicketList> | null>(null)
const invitesRef = ref<InstanceType<typeof InviteList> | null>(null)
const fx = ref<{ key: number; kind: 'summon' | 'ur'; tier: number; front: string } | null>(null)
const skipped = ref(false)
const single = ref<{ record: GachaDrawRecord; card: GachaCard } | null>(null)
const tenResult = ref<GachaDrawResult | null>(null)
const collection = ref<GachaCollectionItem[]>([])
const viewCard = ref<GachaCard | null>(null)
const activeTab = ref<TabKey>('book')
let fxSeq = 0

const terms = useInviteTerms(() => status.value, () => api.inviteAvailable())
const sharing = ref(false)
let shareButton: HTMLElement | null = null

function openShare(event?: Event) {
  shareButton = event?.currentTarget instanceof HTMLElement ? event.currentTarget : null
  sharing.value = true
}

async function closeShare() {
  const button = shareButton
  shareButton = null
  sharing.value = false
  await nextTick()
  if (button?.isConnected && !button.matches(':disabled') && !button.closest('[inert]') && sessionCurrent()) {
    button.focus({ preventScroll: true })
  }
}

const resultCards = computed(() => {
  if (phase.value === 'ten') return tenResult.value?.cards ?? []
  return phase.value === 'result' && single.value ? [single.value.record] : []
})
watch(resultCards, cards => {
  if (!cards.length) sharing.value = false
})
watch(terms, (value) => {
  if (!value && activeTab.value === 'invites') activeTab.value = 'book'
})
let disposed = false

const busy = computed(() => phase.value === 'requesting' || phase.value === 'summoning')
/** 演出和十连牌桌打开时三颗唤星按钮停帧，不和演出抢 GPU */
const summonActive = computed(() => !busy.value && phase.value !== 'ten')
const targetRect = () => cardEl.value?.getBoundingClientRect() ?? null

const canFree = computed(() => {
  const s = status.value
  return !!s && s.enabled && s.free_eligible && !s.free_drawn_today && !s.free_budget_exhausted
})
const canSingle = computed(() => !!status.value?.enabled && status.value.tickets_available >= 1)
const canTen = computed(() => !!status.value?.enabled && status.value.tickets_available >= 10)
const poolOpen = ref(false)
const earnOpen = ref(false)
const tabsEl = ref<HTMLElement | null>(null)

/** 拿券弹层里点「看邀请明细」：关弹层、切到邀请好友页并滚过去 */
function showInvites() {
  earnOpen.value = false
  activeTab.value = 'invites'
  // 等弹层关掉、页面解除滚动锁定后再滚
  const reduced = window.matchMedia?.('(prefers-reduced-motion: reduce)').matches
  window.setTimeout(() => tabsEl.value?.scrollIntoView({ behavior: reduced ? 'auto' : 'smooth', block: 'start' }), 260)
}

const againMode = computed<GachaDrawMode | null>(() => (canSingle.value ? 'single' : null))

const pityLeft = computed(() => {
  const s = status.value
  if (!s) return 0
  return Math.max(1, s.pity_threshold - s.pity_count)
})
const pityPercent = computed(() => {
  const s = status.value
  if (!s || !s.pity_threshold) return 0
  return Math.min(100, (s.pity_count / s.pity_threshold) * 100)
})
const pityLabel = computed(() =>
  pityLeft.value <= 1 ? t('gacha.stage.pityReady') : t('gacha.stage.pity', { n: pityLeft.value })
)

function hhmm(value: string) {
  const d = new Date(value)
  return Number.isNaN(d.getTime()) ? '' : `${String(d.getHours()).padStart(2, '0')}:${String(d.getMinutes()).padStart(2, '0')}`
}

const expiringSoon = computed(() => {
  const s = status.value
  if (!s?.next_expiry_at || !s.next_expiry_count) return ''
  const d = new Date(s.next_expiry_at)
  if (d.getTime() - Date.now() > 7 * 86400_000) return ''
  return t('gacha.stage.expiring', { n: s.next_expiry_count, date: `${d.getMonth() + 1}-${d.getDate()}` })
})

/** 按钮下的提示：免费抽为什么不能用，没券时怎么拿券 */
const reasons = computed<string[]>(() => {
  const s = status.value
  if (!s) return []
  if (!s.enabled) return [t('gacha.stage.disabled')]
  const lines: string[] = []
  if (!s.free_eligible) lines.push(t('gacha.stage.freeLocked', { min: s.free_min_recharge_30d }))
  else if (s.free_drawn_today) lines.push(t('gacha.stage.freeUsed', { time: hhmm(s.next_reset_at) }))
  else if (s.free_budget_exhausted) lines.push(t('gacha.stage.freeBudget'))
  // 拿券途径（邀请、充值档位）不再堆在按钮下面：统一放进规则和「获取抽卡券」弹层
  return lines
})

const singleNote = computed(() => {
  const r = single.value?.record
  if (!r) return ''
  if (r.rarity === 'UR') {
    if (r.ur_converted && r.reward === 0) return t('gacha.share.zeroCreditNote')
    return r.ur_converted ? t('gacha.result.urConverted', { amount: formatReward(r.reward) }) : t('gacha.result.urVoucher')
  }
  return t('gacha.result.reward', { amount: formatReward(r.reward) })
})

const tabs = computed<Array<{ key: TabKey; label: string }>>(() => [
  {
    key: 'book',
    label: `${t('gacha.tabs.book')} ${status.value?.collected_cards ?? collection.value.length}/${status.value?.total_cards ?? GACHA_CARD_TOTAL}`
  },
  { key: 'history', label: t('gacha.tabs.history') },
  { key: 'tickets', label: t('gacha.tabs.tickets') },
  ...(terms.value ? [{ key: 'invites' as const, label: t('gacha.tabs.invites') }] : []),
  { key: 'odds', label: t('gacha.tabs.odds') }
])

/** 预加载卡面；最多等 1.5 秒，慢网下不卡住演出（演出里会再等图片） */
function preload(urls: string[]) {
  return Promise.race([
    Promise.all(urls.map((url) => loadImage(url).catch(() => null))),
    new Promise((resolve) => window.setTimeout(resolve, 1500))
  ])
}

const sleep = (ms: number) => new Promise((resolve) => window.setTimeout(resolve, ms))

async function startDraw(mode: GachaDrawMode) {
  if (busy.value || sharing.value || !status.value?.enabled || !sessionCurrent()) return
  const owner = currentUserId()
  const stale = () => disposed || !sessionCurrent() || currentUserId() !== owner
  const wasResult = phase.value === 'result'
  phase.value = 'requesting'
  // 从结果页再抽：先把卡翻回背面，和请求并行
  let flipBack: Promise<unknown> = Promise.resolve()
  if (wasResult) {
    stageFlipped.value = true
    flipBack = sleep(480)
  }
  let res: GachaDrawResult
  try {
    const [drawn] = await Promise.all([api.draw(mode), flipBack])
    if (stale()) return
    if (drawn.cards.some((c) => c.user_id != null && c.user_id !== owner)) throw new Error(t('gacha.errors.drawFailed'))
    res = drawn
  } catch (err) {
    if (stale()) return
    appStore.showError(extractApiErrorMessage(err, t('gacha.errors.drawFailed')))
    phase.value = 'idle'
    stageFlipped.value = true
    void load(true)
    return
  }

  const s = status.value
  patch({
    tickets_available: res.tickets_available,
    pity_count: res.pity_count,
    pity_threshold: res.pity_threshold,
    free_drawn_today: mode === 'free' ? true : (s?.free_drawn_today ?? false),
    total_draws: (s?.total_draws ?? 0) + res.cards.length
  })
  emit('rewarded', res)

  skipped.value = false
  if (mode === 'ten') {
    await preload(res.cards.flatMap((c) => [cardImageUrl(cardById(c.card_id).id), cardThumbUrl(cardById(c.card_id).id)]))
    if (stale()) return
    tenResult.value = res
    phase.value = 'ten'
    void refreshAfterDraw()
    return
  } else {
    const record = res.cards[0]
    const card = cardById(record.card_id)
    single.value = { record, card }
    const front = cardImageUrl(card.id)
    await preload([front])
    if (stale()) return
    deckCard.value = card
    stageFlipped.value = false
    cardHidden.value = true
    fx.value = {
      key: ++fxSeq,
      kind: record.rarity === 'UR' ? 'ur' : 'summon',
      tier: RARITY_TIER[record.rarity] ?? 0,
      front
    }
  }
  phase.value = 'summoning'
}

function onRevealed() {
  // 揭晓后就没什么可跳过的了，撤掉跳过层，免得挡住牌桌
  skipped.value = true
  cardHidden.value = false
}

function onFxDone() {
  fx.value = null
  cardHidden.value = false
  phase.value = 'result'
  void refreshAfterDraw()
}

function skip() {
  skipped.value = true
  summonRef.value?.skip()
}

function collect() {
  if (sharing.value) return
  phase.value = 'idle'
  single.value = null
  stageFlipped.value = true
}

function closeBoard() {
  if (sharing.value) return
  phase.value = 'idle'
  tenResult.value = null
  stageFlipped.value = true
}

function againTen() {
  if (sharing.value || !canTen.value || !sessionCurrent()) return
  phase.value = 'idle'
  tenResult.value = null
  void startDraw('ten')
}

async function loadCollection() {
  try {
    collection.value = await api.getCollection()
  } catch {
    // 卡册加载失败不影响抽卡
  }
}

async function refreshAfterDraw() {
  await Promise.all([load(true), loadCollection()])
  historyRef.value?.reload()
  ticketsRef.value?.reload()
  invitesRef.value?.reload()
}

// 按最近的券过期时间和北京时间零点刷新，也覆盖切回标签页的场景。
let resetTimer: number | undefined
let ruleTimer: number | undefined
function refreshIfIdle() {
  if (!busy.value && !sharing.value && !document.hidden && sessionCurrent()) void load(true)
}
function onVisibility() {
  if (!document.hidden) refreshIfIdle()
}
watch(
  [() => status.value?.next_reset_at, () => status.value?.next_expiry_at],
  (dates) => {
    window.clearTimeout(resetTimer)
    const ms = Math.min(...dates.map((at) => at ? new Date(at).getTime() - Date.now() : NaN).filter((n) => n > 0))
    if (Number.isFinite(ms) && ms > 0 && ms < 26 * 3600 * 1000) {
      resetTimer = window.setTimeout(refreshIfIdle, ms + 2000)
    }
  },
  { immediate: true }
)
onBeforeUnmount(() => {
  disposed = true
  window.clearInterval(ruleTimer)
  window.clearTimeout(resetTimer)
  document.removeEventListener('visibilitychange', onVisibility)
})

onMounted(async () => {
  document.addEventListener('visibilitychange', onVisibility)
  ruleTimer = window.setInterval(() => {
    if (!busy.value && !sharing.value && !loading.value && !document.hidden && status.value && sessionCurrent()) {
      void checkActivity([])
    }
  }, 30000)
  const s = await load(true)
  if (disposed) return
  loadFailed.value = !s
  void loadCollection()
  // 进过抽卡页就不再在顶部弹“上线啦”的气泡
  if (s && s.enabled && !s.intro_dismissed) {
    patch({ intro_dismissed: true })
    api.dismissIntro().catch(() => undefined)
  }
})
</script>

<style scoped>
.stage {
  position: relative;
  overflow: hidden;
  border-radius: 20px;
  background:
    radial-gradient(70% 60% at 50% 38%, rgba(255, 244, 222, 0.06), transparent 70%),
    linear-gradient(180deg, #121215 0%, #0a0a0c 100%);
  color: #ece7dd;
  box-shadow: inset 0 0 0 1px rgba(255, 255, 255, 0.05);
}

.stage__table {
  display: grid;
  grid-template-columns: minmax(0, 1fr);
  justify-items: center;
  gap: 20px;
  padding: 30px 20px 24px;
}

.stage__card {
  width: min(246px, 51vw, max(178px, 26vh));
}

.stage__card.is-hidden {
  visibility: hidden;
}

.stage__panel {
  display: grid;
  grid-template-columns: minmax(0, 1fr);
  justify-items: center;
  gap: 14px;
  width: 100%;
  max-width: 900px;
  min-height: 132px;
  text-align: center;
}

.stage__stats {
  display: grid;
  grid-template-columns: minmax(0, 1fr);
  justify-items: center;
  gap: 10px;
  width: 100%;
}

.stage__details {
  display: flex;
  align-items: center;
  justify-content: center;
  flex-wrap: wrap;
  gap: 4px 18px;
}

.stage__tickets {
  font-size: 15px;
  font-variant-numeric: tabular-nums;
}

.stage__muted {
  font-size: 13px;
  color: #8f8a82;
  font-variant-numeric: tabular-nums;
}

.stage__pity {
  display: flex;
  flex-wrap: wrap;
  align-items: center;
  justify-content: center;
  gap: 6px 10px;
}

.stage__pity .stage__muted {
  white-space: nowrap;
}

.stage__pity-bar {
  position: relative;
  width: min(140px, 30vw);
  height: 3px;
  border-radius: 999px;
  background: rgba(255, 255, 255, 0.1);
  overflow: hidden;
}

.stage__pity-bar span {
  position: absolute;
  inset: 0 auto 0 0;
  border-radius: inherit;
  background: #b48cf5;
  transition: width 0.6s ease;
}

.stage__actions {
  position: relative;
  display: flex;
  flex-wrap: wrap;
  justify-content: center;
  gap: 10px;
}

/* 三颗唤星按钮：宽屏一排，窄屏竖排 */
.stage__summons {
  display: grid;
  grid-template-columns: repeat(3, minmax(0, 1fr));
  gap: 12px;
  width: min(100%, 900px);
}

/* 左上角「查看奖池」 */
.stage__pool {
  position: absolute;
  top: 16px;
  left: 16px;
  z-index: 2;
}

.stage__earn-link {
  margin-left: 8px;
  font-size: 13px;
  color: #d9b878;
  text-decoration: underline;
  text-decoration-color: rgba(217, 184, 120, 0.4);
  text-underline-offset: 3px;
}
.stage__earn-link:hover {
  color: #f0d49a;
}

.stage__reason {
  min-height: 18px;
}

.stage__meta {
  display: flex;
  align-items: center;
  gap: 8px;
  font-size: 13px;
  color: #a8a298;
}

.stage__pity-tag {
  font-size: 12px;
  color: #c9a2ff;
}

.stage__name {
  font-size: 22px;
  font-weight: 600;
  letter-spacing: 0.04em;
}

.stage__reward {
  font-size: 15px;
  color: #efe3c4;
  font-variant-numeric: tabular-nums;
}

.skip-layer {
  position: fixed;
  inset: 0;
  z-index: 52;
  display: flex;
  align-items: flex-end;
  justify-content: center;
  padding-bottom: max(28px, env(safe-area-inset-bottom));
  background: transparent;
  cursor: pointer;
  -webkit-tap-highlight-color: transparent;
}

.skip-layer span {
  font-size: 12px;
  color: rgba(236, 231, 221, 0.45);
  animation: skip-in 0.4s ease 1.2s both;
}

@keyframes skip-in {
  from {
    opacity: 0;
  }
}

@media (max-width: 640px) {
  .stage__table {
    /* 顶部给「查看奖池」按钮让出一行，免得压到卡 */
    padding: 64px 14px 24px;
  }
  .stage__pool {
    top: 14px;
    left: 14px;
  }
}

@media (max-width: 760px) {
  .stage__summons {
    grid-template-columns: 1fr;
    width: min(100%, 380px);
    gap: 8px;
  }
}
</style>
