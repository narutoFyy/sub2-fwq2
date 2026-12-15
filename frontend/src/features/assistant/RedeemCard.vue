<script setup lang="ts">
import { ref, computed, onUnmounted } from 'vue'
import { invalidateList } from '@/utils/customerListEvents'
import { useAuthStore } from '@/stores/auth'
import { useGuideStore } from '@/features/onboarding/guideStore'
import { json, turn, RequestError, errorCode, isUnknownWrite, type Preview, type Ticket } from './protocol'
import { useCopy, at, money } from './copy'
import I from './AssistantIcon.vue'
const props = defineProps<{ ticket: Ticket }>()
const inputTicket = ref(props.ticket)
const emit = defineEmits<{ busy: [boolean]; finished: []; unresolved: []; scroll: [] }>()
const auth = useAuthStore(),
  guide = useGuideStore()
const { w, lang, label } = useCopy()
const code = ref(''),
  preview = ref<Preview>(),
  error = ref(''),
  busy = ref(false),
  cancelled = ref(false),
  unknown = ref(false),
  success = ref(false)
const balance = ref<number>(),
  amount = ref(0)
const controller = new AbortController()
const now = ref(Date.now())
const timer = setInterval(() => (now.value = Date.now()), 1000)
const expired = computed(() => Date.parse((preview.value || inputTicket.value).expires_at) <= now.value)
function wipe() {
  code.value = ''
  preview.value = undefined
}
onUnmounted(() => {
  controller.abort()
  clearInterval(timer)
  wipe()
})
function cancel() {
  wipe()
  cancelled.value = true
  emit('finished')
}
function fill(v: string) {
  if (!busy.value && !preview.value && !success.value) code.value = v.trim()
}
defineExpose({ fill })
async function submit() {
  if (!code.value.trim() || busy.value || unknown.value || success.value) return
  busy.value = true
  emit('busy', true)
  error.value = ''
  const writing = !!preview.value && !expired.value
  const body = { code: code.value.trim() }
  try {
    if (!preview.value || expired.value) {
      if (Date.parse(inputTicket.value.expires_at) <= Date.now()) {
        const renewed = await turn(
          { locale: lang.value, quick: 'prepare_redeem' },
          controller.signal,
          () => {}
        )
        if (renewed?.kind !== 'redeem_balance') throw new RequestError(409)
        inputTicket.value = renewed
      }
      preview.value = await json<Preview>(
        '/assistant/redeem-preview',
        controller.signal,
        body,
        inputTicket.value
      )
    } else {
      const result = await json<{ value: number }>('/redeem', controller.signal, body, preview.value)
      if (controller.signal.aborted) return
      amount.value = result.value
      wipe()
      success.value = true
      invalidateList('redeem')
      guide.notifyRedeemed()
      emit('finished')
      try {
        balance.value = (await auth.refreshUser()).balance
      } catch {
        error.value = w.value.unavailable
      }
    }
  } catch (e) {
    if (controller.signal.aborted) return
    if (writing && isUnknownWrite(e)) {
      wipe()
      unknown.value = true
      emit('unresolved')
    } else {
      preview.value = undefined
      const reason = errorCode(e)
      if (reason === 'code_used' || reason === 'code_expired') wipe()
      error.value = reason === 'stale' ? w.value.previewStale : label(reason)
    }
  } finally {
    if (!controller.signal.aborted) {
      busy.value = false
      emit('busy', false)
      emit('scroll')
    }
  }
}
</script>
<template>
  <section class="assist-card">
    <div v-if="cancelled" class="c-head">{{ w.cancelled }}</div>
    <div v-else-if="unknown" class="c-body">
      {{ w.unconfirmed }}
      <button class="link" @click="invalidateList('redeem')">{{ w.checkList }}</button><RouterLink
        to="/redeem"
        class="link"
        >{{ w.redeem }}</RouterLink
      >
    </div>
    <template v-else-if="success">
      <div class="c-head">
        <I name="check" class="ok-h" />{{ w.redeemed }} <span class="state">+{{ money(amount) }}</span>
      </div>
      <div class="c-body">
        <span class="muted">{{ w.my_balance }}</span><strong class="bigbal success-value">{{
          money(balance)
        }}</strong
        ><span v-if="error">{{ error }}</span
        ><RouterLink class="link" to="/redeem">{{ w.redeem }}</RouterLink>
      </div>
    </template>
    <template v-else>
      <div class="c-head">
        <span class="dot"></span><b>{{ w.prepare_redeem }}</b
        ><span class="tag">{{ w.confirm }}</span
        ><span class="state"><I name="lock" :size="12" />{{ w.positive }}</span>
      </div>
      <div class="c-body">
        <template v-if="preview">
          <dl class="kv">
            <dt>{{ w.ending }}</dt>
            <dd>••••{{ code.trim().slice(-4) }}</dd>
            <dt>{{ w.value }}</dt>
            <dd>{{ money(preview.value) }}</dd>
            <dt>{{ w.expires }}</dt>
            <dd>{{ preview.code_expires_at ? at(preview.code_expires_at) : w.forever }}</dd>
            <dt>{{ w.after }}</dt>
            <dd>{{ money(auth.user?.balance) }} → {{ money(Number(auth.user?.balance) + preview.value) }}</dd>
          </dl>
          <button class="link" :disabled="busy" @click="preview = undefined">{{ w.edit }}</button></template
        >
        <input
          v-else
          v-model="code"
          class="inp"
          type="password"
          :aria-label="w.code"
          autocomplete="off"
          :disabled="busy"
          :placeholder="w.code"
          maxlength="128"
        />
        <p v-if="expired || error" class="hint err">{{ error || w.previewStale }}</p>
      </div>
      <div class="c-foot">
        <span class="note">{{ w.expires }} · {{ at(preview?.expires_at || inputTicket.expires_at) }}</span>
        <button class="assist-btn gho" :disabled="busy" @click="cancel">{{ w.cancel }}</button>
        <button class="assist-btn pri" :disabled="busy || !code.trim()" @click="submit">
          {{ busy ? w.working : preview && !expired ? w.redeemNow : w.preview }}
        </button>
      </div>
    </template>
  </section>
</template>
