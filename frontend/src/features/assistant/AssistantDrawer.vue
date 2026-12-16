<script setup lang="ts">
import { ref, computed, onMounted, onUnmounted, nextTick, watch } from 'vue'
import { useAuthStore } from '@/stores/auth'
import { useAssistantStore } from './store'
import {
  currentSession,
  json,
  turn,
  localCode,
  type Query,
  RequestError,
  type Ticket,
  type Fact,
  type Config,
  type Tool,
  type Client
} from './protocol'
import { useCopy, at } from './copy'
import I from './AssistantIcon.vue'
import AssistantReply from './AssistantReply.vue'
import { historyOf, redact } from './privacy'
import FactCard from './FactCard.vue'
import KeyCard from './KeyCard.vue'
import RedeemCard from './RedeemCard.vue'
import './assistant.css'

const emit = defineEmits<{ close: [] }>()
const store = useAssistantStore()
const { w, lang, label } = useCopy()
const draft = ref(''),
  notice = ref(''),
  pending = ref(0),
  saving = ref(false),
  slow = ref(false),
  expanded = ref<string[]>([])
const thread = ref<HTMLElement>(),
  panel = ref<HTMLElement>(),
  input = ref<HTMLTextAreaElement>()
const session = currentSession()
const auth = useAuthStore()
watch(
  () => auth.token,
  () => checkIdentity(),
  { flush: 'post' }
)
const pendingRedeem = ref<Record<number, Ticket>>({})
let redeemInput: { fill: (code: string) => void } | null = null
function bindRedeem(id: number, el: unknown) {
  if (pending.value === id) redeemInput = el as typeof redeemInput
}
const controller = new AbortController()
let active: AbortController | undefined,
  timer: number | undefined,
  alertTimer: number | undefined,
  slowTimer: number | undefined
const unsaved = new Set<number>()
let warned = false
function progressId(id: number, i: number) {
  return id + '-' + i
}
function toggleProgress(id: number, i: number) {
  const key = progressId(id, i)
  expanded.value = expanded.value.includes(key)
    ? expanded.value.filter((v) => v !== key)
    : expanded.value.concat(key)
}
const more = ref(false)
// After an ambiguous result only the original list can resolve the mutation.
// Suppress both shortcuts and new cards for that kind in this drawer instance.
const unresolved = ref(new Set<Tool>())
function reconcile(tool: Tool) {
  unresolved.value.add(tool)
  pending.value = 0
  more.value = false
}
const last = computed(() => store.messages[store.messages.length - 1])
function enabled(tool: Tool) {
  const cfg = store.config
  if (!cfg || unresolved.value.has(tool)) return false
  switch (tool) {
    case 'prepare_key':
      return cfg.prepare_key_enabled
    case 'prepare_redeem':
      return cfg.prepare_redeem_enabled
    case 'my_failures':
      return cfg.failures_enabled
    case 'plaza_quote':
      return cfg.plaza_enabled
    default:
      return true
  }
}
function destination(tool?: Tool) {
  if (tool === 'prepare_redeem') return '/redeem'
  if (tool === 'my_failures') return '/usage'
  return '/keys'
}
const tasks: Tool[] = ['guide_step', 'my_failures', 'prepare_key', 'prepare_redeem']
const shortcuts: Tool[] = [
  'my_balance',
  'my_usage',
  'my_failures',
  'plaza_quote',
  'guide_step',
  'prepare_key',
  'prepare_redeem',
  'my_groups'
]
const suggested = computed(() => {
  const tool = last.value?.progress[last.value.progress.length - 1]?.tool
  const related: Partial<Record<Tool, Tool[]>> = {
    guide_step: ['prepare_key', 'my_groups'],
    prepare_key: ['guide_step', 'my_usage'],
    prepare_redeem: ['my_balance', 'prepare_key'],
    my_failures: ['my_usage', 'guide_step'],
    my_balance: ['prepare_redeem', 'my_failures'],
    my_usage: ['my_balance', 'plaza_quote'],
    plaza_quote: ['my_groups', 'prepare_key'],
    my_groups: ['plaza_quote', 'prepare_key']
  }
  const choices = tool ? related[tool] || [] : []
  return [...new Set([...choices, 'my_balance' as const, 'guide_step' as const, 'my_usage' as const])]
    .filter((v) => v !== tool && enabled(v))
    .slice(0, 2)
})
const additional = computed(() =>
  shortcuts.filter((tool) => enabled(tool) && !suggested.value.includes(tool))
)
function suggestion(i: number) {
  if (i === 1 && !enabled('plaza_quote')) return
  const text = w.value.suggestions[i]
  if (!low.value && store.config?.inference_enabled) void ask(undefined, text)
  else void ask(i ? 'plaza_quote' : 'my_balance', text, '', undefined, i ? { coding: true } : {})
}
const mobile = ref(false),
  height = ref(''),
  top = ref('')
const allow = computed(() => !!store.config && !saving.value && !pending.value && !store.busy)
const low = computed(() => store.config?.remaining === 0 && store.config?.inference_enabled)
let dragStart = 0
function dragEnd(e: TouchEvent) {
  if (e.changedTouches[0].clientY - dragStart > 65) requestClose()
}
function viewport() {
  const vp = window.visualViewport
  mobile.value = window.innerWidth < 768
  height.value = mobile.value && vp ? vp.height + 'px' : ''
  top.value = mobile.value && vp ? vp.offsetTop + 'px' : ''
}
function resetIdle() {
  clearTimeout(timer)
  timer = window.setTimeout(() => emit('close'), 15 * 60 * 1000)
}
function notify(text: string) {
  notice.value = text
  clearTimeout(alertTimer)
  alertTimer = window.setTimeout(() => (notice.value = ''), 5000)
}
function requestClose(clear = false) {
  if (saving.value) return
  if (unsaved.size && !warned) {
    warned = true
    notify(w.value.notCopied)
    return
  }
  active?.abort()
  if (!clear) {
    emit('close')
    return
  }
  const config = store.config
  store.clear()
  store.config = config
  pending.value = 0
  pendingRedeem.value = {}
  draft.value = ''
  expanded.value = []
  notify(w.value.cleared)
}
defineExpose({ requestClose })
function keydown(event: KeyboardEvent) {
  if (event.key === 'Escape') {
    event.preventDefault()
    requestClose()
    return
  }
  if (!mobile.value || event.key !== 'Tab' || !panel.value) return
  const nodes = panel.value.querySelectorAll<HTMLElement>(
    'button:enabled,a[href],input:enabled,textarea:enabled'
  )
  const first = nodes[0],
    last = nodes[nodes.length - 1]
  if (
    !panel.value.contains(document.activeElement) ||
    (event.shiftKey && document.activeElement === first) ||
    (!event.shiftKey && document.activeElement === last)
  ) {
    event.preventDefault()
    ;(event.shiftKey ? last : first)?.focus()
  }
}
function checkIdentity() {
  if (session !== currentSession()) {
    active?.abort()
    controller.abort()
    store.clear()
    emit('close')
  }
}
async function config() {
  try {
    store.config = await json<Config>('/assistant/config', controller.signal)
  } catch (e) {
    if (e instanceof RequestError && e.status === 403) emit('close')
    else notify(w.value.unavailable)
  }
}
onMounted(async () => {
  viewport()
  resetIdle()
  window.visualViewport?.addEventListener('resize', viewport)
  window.visualViewport?.addEventListener('scroll', viewport)
  window.addEventListener('resize', viewport)
  window.addEventListener('storage', checkIdentity)
  document.addEventListener('keydown', keydown)
  await config()
  if (!mobile.value) input.value?.focus({ preventScroll: true })
  else panel.value?.focus()
})
onUnmounted(() => {
  active?.abort()
  controller.abort()
  store.clear()
  clearTimeout(timer)
  clearTimeout(alertTimer)
  clearTimeout(slowTimer)
  window.visualViewport?.removeEventListener('resize', viewport)
  window.visualViewport?.removeEventListener('scroll', viewport)
  window.removeEventListener('resize', viewport)
  window.removeEventListener('storage', checkIdentity)
  document.removeEventListener('keydown', keydown)
})
function toggleMore() {
  more.value = !more.value
  scroll()
}
function scroll() {
  void nextTick(() => {
    if (thread.value) thread.value.scrollTop = thread.value.scrollHeight
  })
}
function setDirty(id: number, value: boolean) {
  if (value) {
    unsaved.add(id)
    warned = false
  } else unsaved.delete(id)
}
// Only a standalone code belongs in the redemption form. Preserve the
// surrounding question when someone includes credentials in a diagnosis.
function standaloneCode(text: string) {
  const code = localCode(text)
  if (!code) return ''
  const rest = text.replace(code, '').trim()
  return !rest || /^(?:兑换码?|redeem(?:ption)?(?:\s+code)?)\s*[:：=]?$/i.test(rest) ? code : ''
}
function onPaste(e: ClipboardEvent) {
  if (draft.value.trim()) return
  const code = standaloneCode(e.clipboardData?.getData('text/plain') || '')
  if (code) {
    e.preventDefault()
    if (enabled('prepare_redeem')) void ask('prepare_redeem', '', code)
    else notify(w.value.disabled + ' ' + w.value.readonlyRedeem)
  }
}
function submit() {
  const text = draft.value.trim()
  if (!text || !allow.value) return
  const code = standaloneCode(text)
  draft.value = ''
  if (code) {
    if (enabled('prepare_redeem')) void ask('prepare_redeem', '', code)
    else notify(w.value.disabled + ' ' + w.value.readonlyRedeem)
    return
  }
  const clean = redact(text)
  if (clean) void ask(undefined, clean)
  if (clean !== text) notify(w.value.privacy)
}
watch(draft, () =>
  nextTick(() => {
    if (input.value) {
      input.value.style.height = 'auto'
      input.value.style.height = Math.min(input.value.scrollHeight, 120) + 'px'
    }
  })
)
function reason(e: unknown) {
  if (e instanceof RequestError && ['limited', 'disabled', 'stale', 'invalid'].includes(e.reason))
    return label(e.reason)
  return w.value.unavailable
}
async function ask(quick?: Tool, text = '', code = '', client?: Client, query: Query = {}) {
  if (!allow.value || currentSession() !== session) return
  notice.value = ''
  more.value = false
  const prior = quick ? undefined : historyOf(store.messages)
  const message = store.begin(text || (client === 'codex' ? 'Codex' : label(quick || '')))
  const request = new AbortController()
  const timeout = window.setTimeout(() => request.abort(), 40000)
  active = request
  slow.value = false
  slowTimer = window.setTimeout(() => (slow.value = true), 3000)
  scroll()
  try {
    if (
      (quick === 'prepare_key' && !store.config?.prepare_key_enabled) ||
      (quick === 'prepare_redeem' && !store.config?.prepare_redeem_enabled)
    )
      throw new RequestError(403, 'disabled')
    let editor: Fact | undefined
    const action = await turn(
      {
        quick,
        text: quick ? '' : text,
        locale: lang.value,
        client,
        history: prior,
        window: query.window,
        quote_models: query.quote_models,
        coding: query.coding
      },
      request.signal,
      (f) => {
        if (f.type !== 'status' || f.payload.state !== 'thinking') {
          message.progress = message.progress.filter((item) => item.state !== 'thinking')
          clearTimeout(slowTimer)
          slow.value = false
        }
        switch (f.type) {
          case 'status': {
            const last = message.progress[message.progress.length - 1]
            if (last && last.tool === f.payload.tool)
              message.progress[message.progress.length - 1] = f.payload
            else message.progress.push(f.payload)
            break
          }
          case 'delta':
            message.reply += f.payload.text
            break
          case 'fact':
            if (f.payload.tool !== 'prepare_key') message.facts.push(f.payload)
            else editor = f.payload
            break
        }
        scroll()
      }
    )
    if (request.signal.aborted || currentSession() !== session) return
    if (
      (action?.kind === 'redeem_balance' && unresolved.value.has('prepare_redeem')) ||
      (editor && unresolved.value.has('prepare_key'))
    ) {
      message.error = w.value.unconfirmed
      return
    }
    if (action?.kind === 'redeem_balance' && action.positive_only) {
      pending.value = message.id
      pendingRedeem.value[message.id] = action
      await nextTick()
      if (code) redeemInput?.fill(code)
    } else if (editor) {
      message.facts.push(editor)
      pending.value = message.id
    }
  } catch (e) {
    message.error = request.signal.aborted ? w.value.cancelled : reason(e)
    message.facts = message.facts.filter((f) => f.tool !== 'prepare_key')
    message.progress = message.progress.filter((item) => item.state === 'done')
  } finally {
    clearTimeout(timeout)
    if (active === request) {
      clearTimeout(slowTimer)
      slow.value = false
      store.busy = false
      active = undefined
      scroll()
      if (
        (!quick || message.error || message.progress.some((s) => s.state === 'options')) &&
        !controller.signal.aborted
      )
        void config()
    }
  }
}
function enter(e: KeyboardEvent) {
  if (!e.isComposing && !e.shiftKey && e.key === 'Enter') {
    e.preventDefault()
    submit()
  }
}
</script>
<template>
  <Teleport to="body">
    <section
      ref="panel"
      class="stone-assistant"
      role="dialog"
      tabindex="-1"
      :aria-label="w.title"
      :aria-modal="mobile"
      :style="{ height, top }"
      @pointerdown="resetIdle"
      @keydown="resetIdle"
    >
      <div class="dots" aria-hidden="true"></div>
      <div class="handle" @touchstart="dragStart = $event.touches[0].clientY" @touchend="dragEnd"></div>
      <header class="d-head">
        <div class="d-title"><I name="logo" :size="18" />{{ w.title }}</div>
        <span class="sp"></span>
        <span
          v-if="store.config"
          class="quota"
          :class="{ low: store.config.remaining <= 5 }"
          :title="w.reset + ' ' + at(store.config.reset_at)"
          ><span class="lbl">{{ w.left }}</span
          ><b>{{ store.config.remaining }}</b
          >/ {{ store.config.limit }}</span
        >
        <button class="ib" :disabled="saving" :aria-label="w.clear" @click="requestClose(true)">
          <I name="trash" />
        </button>
        <button class="ib" :disabled="saving" :aria-label="w.close" @click="requestClose()">
          <I name="x" />
        </button>
      </header>
      <div ref="thread" class="thread" aria-live="polite" :aria-busy="store.busy">
        <div v-if="!store.messages.length" class="welcome">
          <div class="mark"><I name="logo" :size="22" /></div>
          <div>
            <h3>{{ w.title }}</h3>
            <p>{{ w.intro }}</p>
          </div>
          <div class="tasks">
            <template v-for="(tool, i) of tasks" :key="tool">
              <button
                v-if="enabled(tool) || !store.config"
                class="task"
                :disabled="!allow"
                @click="ask(tool, w.tasks[i])"
              >
                <I class="ti" :name="['term', 'pulse', 'key', 'ticket'][i]" /><b>{{ w.tasks[i] }}</b
                ><span>{{ w.sub[i] }}</span>
              </button>
              <RouterLink v-else :to="destination(tool)" class="task link-task">
                <I class="ti" name="ext" /><b>{{
                  i === 1 ? w.usage : i === 2 ? w.readonlyKeys : w.readonlyRedeem
                }}</b
                ><span>{{ i === 1 ? w.failuresOff : w.original }}</span>
              </RouterLink>
            </template>
          </div>
          <div class="also">
            <small>{{ w.also }}</small><button
              v-for="(s, i) of enabled('plaza_quote') ? w.suggestions : w.suggestions.slice(0, 1)"
              :key="s"
              class="sugg"
              :disabled="!allow"
              @click="suggestion(i)"
            >
              {{ s }}
            </button>
          </div>
          <div class="scope">
            <I name="shield" /><span
              >{{ w.scope }}
              <template v-if="store.config"
                >{{ w.left }} <b class="mono">{{ store.config.remaining }}</b> · {{ w.reset }}
                {{ at(store.config.reset_at) }}</template
              ></span
            >
          </div>
          <p v-if="store.config && !store.config.inference_enabled">{{ w.readOnly }}</p>
        </div>
        <template v-for="m of store.messages" :key="m.id">
          <div class="msg user">{{ m.text }}</div>
          <div v-if="m.progress.length" class="tools">
            <template v-for="(status, i) in m.progress" :key="i">
              <div v-if="status.state === 'options'" class="notice-options" role="status">
                <span>{{
                  status.code === 'window'
                    ? w.options
                    : status.tool === 'my_failures'
                      ? w.failuresOff
                      : label(status.code || 'disabled')
                }}</span>
                <div v-if="status.windows" class="suggest-options">
                  <button
                    v-for="range in status.windows"
                    :key="range"
                    class="sugg"
                    :disabled="!allow"
                    @click="
                      ask(status.tool, label(status.tool || '') + ' · ' + label(range), '', undefined, {
                        window: range
                      })
                    "
                  >
                    {{ label(range) }}
                  </button>
                </div>
                <RouterLink v-else class="link" :to="destination(status.tool)">{{
                  status.tool === 'my_failures'
                    ? w.usage
                    : status.tool === 'prepare_redeem'
                      ? w.redeem
                      : w.keys
                }}</RouterLink>
              </div>
              <div
                v-else
                class="tool"
                :data-s="status.state === 'done' ? 'done' : 'run'"
                :class="{ x: expanded.includes(progressId(m.id, i)) }"
              >
                <button
                  class="tool-h"
                  :aria-expanded="expanded.includes(progressId(m.id, i))"
                  @click="toggleProgress(m.id, i)"
                >
                  <span class="ic"><I :name="status.state === 'done' ? 'check' : 'load'" :size="14" /></span>
                  {{
                    status.state === 'thinking'
                      ? w.thinking
                      : (status.state === 'done' ? w.done : w.running) +
                        ' ' +
                        label(status.tool === 'prepare_key' ? 'my_groups' : status.tool || '')
                  }}
                  <span v-if="status.count != null && status.count !== 1">· {{ status.count }}</span>
                  <span class="ms">{{ status.ms != null ? (status.ms / 1000).toFixed(2) + 's' : '' }}</span><I
                    class="chev"
                    name="chev"
                    :size="12"
                  />
                </button>
                <div class="tool-b">{{ label(status.tool || '') }} · {{ w.scope }}</div>
              </div>
            </template>
          </div>
          <AssistantReply v-if="m.reply" :text="m.reply" />
          <template v-for="fact of m.facts" :key="fact.tool">
            <KeyCard
              v-if="fact.tool === 'prepare_key'"
              :items="fact.data.items"
              @busy="saving = $event"
              @unsaved="setDirty(m.id, $event)"
              @unresolved="reconcile('prepare_key')"
              @finished="pending = 0"
              @scroll="scroll"
            />
            <FactCard
              v-else
              :fact="fact"
              @ask="ask"
              @refresh="(q) => ask('plaza_quote', w.refresh + ' · ' + w.plaza_quote, '', undefined, q)"
            />
          </template>
          <RedeemCard
            v-if="pendingRedeem[m.id]"
            :ref="(el) => bindRedeem(m.id, el)"
            :ticket="pendingRedeem[m.id]"
            @unresolved="reconcile('prepare_redeem')"
            @busy="saving = $event"
            @finished="pending = 0"
            @scroll="scroll"
          />
          <div v-if="m.error" class="warnbox"><I name="alert" />{{ m.error }}</div>
        </template>
        <div v-if="slow" class="muted">{{ w.slow }}</div>
        <div
          v-if="(store.messages.length || !store.config) && !store.busy && !pending"
          class="chips"
          :aria-label="w.help"
        >
          <button v-for="tool of suggested" :key="tool" class="sugg" @click="ask(tool)">
            {{ label(tool) }}
          </button>
          <button v-if="allow" class="sugg" :aria-expanded="more" @click="toggleMore">
            {{ w.moreActions }} <span aria-hidden="true">{{ more ? '−' : '+' }}</span>
          </button>
          <div v-if="more && allow" class="suggest-options">
            <button v-for="tool of additional" :key="tool" class="sugg" @click="ask(tool)">
              {{ label(tool) }}
            </button>
            <button class="sugg" @click="ask('guide_step', '', '', 'codex')">Codex</button>
          </div>
          <button v-if="!store.config" class="sugg" @click="config">{{ w.retry }}</button>
          <div v-if="!store.config || last?.error" class="help-links">
            <RouterLink class="link" to="/keys">{{ w.keys }}</RouterLink><RouterLink
              class="link"
              to="/redeem"
              >{{ w.redeem }}</RouterLink
            ><RouterLink class="link" to="/tutorials">{{ w.guide_step }}</RouterLink>
          </div>
        </div>
      </div>
      <div v-if="notice" role="status" class="notice">{{ notice }}</div>
      <form class="composer" @submit.prevent="submit">
        <div v-if="low && store.config" class="hint">{{ w.reset }} {{ at(store.config.reset_at) }}</div>
        <div class="box-in">
          <textarea
            ref="input"
            v-model="draft"
            :aria-label="w.placeholder"
            :placeholder="w.placeholder"
            :maxlength="store.config?.max_chars"
            rows="1"
            :disabled="!allow || low || store.config?.inference_enabled === false"
            @paste="onPaste"
            @keydown="enter"
          ></textarea>
          <button v-if="store.busy" class="assist-btn sec sm" type="button" @click="active?.abort()">
            {{ w.stop }}
          </button>
          <button
            v-else
            class="send"
            type="submit"
            :aria-label="w.send"
            :disabled="!allow || !draft.trim() || low || store.config?.inference_enabled === false"
          >
            <I name="up" />
          </button>
        </div>
        <div class="c-meta">
          <span>{{ w.trust }}</span><span class="kh"><span class="kbd">⏎</span> {{ w.send }}</span>
        </div>
      </form>
    </section>
  </Teleport>
</template>
