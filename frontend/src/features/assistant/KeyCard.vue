<script setup lang="ts">
import { computed, onUnmounted, ref, watch, nextTick } from 'vue'
import { useAppStore } from '@/stores/app'
import { useGuideStore } from '@/features/onboarding/guideStore'
import { invalidateList } from '@/utils/customerListEvents'
import {
  json,
  turn,
  validKeyName,
  RequestError,
  errorCode,
  isUnknownWrite,
  type Choice,
  type Action,
  type Receipt
} from './protocol'
import { useCopy, at } from './copy'
import I from './AssistantIcon.vue'
const props = defineProps<{ items: Choice[] }>()
const emit = defineEmits<{ busy: [boolean]; unsaved: [boolean]; finished: []; unresolved: []; scroll: [] }>()
const { w, lang, label, rateText } = useCopy()
const app = useAppStore(),
  guide = useGuideStore()
const items = ref(props.items),
  selected = ref<Choice[]>([])
const name = ref('my-api-key'),
  note = ref(''),
  err = ref(''),
  busy = ref(false),
  cancelled = ref(false),
  unknown = ref(false),
  retry = ref(false)
const ticket = ref<Action>(),
  now = ref(Date.now()),
  refreshAt = ref(Date.now() + 290000)
const timer = setInterval(() => (now.value = Date.now()), 1000)
const expired = computed(
  () => now.value >= (ticket.value ? Date.parse(ticket.value.expires_at) : refreshAt.value)
)
const valid = computed(() => validKeyName(name.value))
const controller = new AbortController()
const secret = ref(''),
  suffix = ref(''),
  shown = ref(false),
  manual = ref(false),
  copied = ref(''),
  fallback = ref(false)
const replayed = ref(false)
const deadline = ref(0)
const seconds = computed(() => Math.max(0, Math.ceil((deadline.value - now.value) / 1000)))
const secretField = ref<HTMLTextAreaElement>()
const requestedImport = ref(false)
const confirmedImport = ref(false)
async function selectSecret() {
  if (!secret.value) return
  shown.value = true
  await nextTick()
  secretField.value?.focus({ preventScroll: true })
  secretField.value?.select()
}
function confirmImport() {
  confirmedImport.value = true
  emit('unsaved', false)
}
let timeout: number | undefined, launchTimer: number | undefined
const masked = computed(() => (shown.value ? secret.value : '••••••••••••••••' + suffix.value))
const routes = ref<NonNullable<Choice['targets']>>({})
const targets = computed(() =>
  Object.keys(routes.value).filter((f) => ['claude', 'openai-chat', 'gemini'].includes(f))
)
const target = ref('')
const root = computed(() => {
  try {
    const url = new URL(app.cachedPublicSettings?.api_base_url?.trim() || window.location.origin)
    if (
      (url.protocol !== 'https:' && url.origin !== location.origin) ||
      url.username ||
      url.password ||
      url.search ||
      url.hash
    )
      return ''
    return url.href.replace(/\/+$/, '').replace(/\/v1$/, '')
  } catch {
    return ''
  }
})
function toggleManual() {
  manual.value = !manual.value
  emit('scroll')
}
function env(value: string) {
  const base = root.value + (routes.value[target.value] === 'antigravity' ? '/antigravity' : '')
  switch (target.value) {
    case 'openai-chat':
      return 'OPENAI_BASE_URL=' + base + '/v1\nOPENAI_API_KEY=' + value
    case 'claude':
      return 'ANTHROPIC_BASE_URL=' + base + '\nANTHROPIC_AUTH_TOKEN=' + value
    case 'gemini':
      return 'GOOGLE_GEMINI_BASE_URL=' + base + '\nGEMINI_API_KEY=' + value
    default:
      return ''
  }
}
async function copy(config = false) {
  try {
    await navigator.clipboard.writeText(config ? env(secret.value) : secret.value)
    copied.value = w.value.copied
    emit('unsaved', false)
  } catch {
    copied.value = w.value.copyError
    await selectSecret()
  }
}
async function launch() {
  fallback.value = false
  try {
    const { buildCcSwitchImportDeeplink, CC_SWITCH_USAGE_SCRIPT } = await import('@/utils/ccswitchImport')
    if (!root.value || !secret.value || !target.value || !routes.value[target.value]) return
    const link = buildCcSwitchImportDeeplink({
      baseUrl: root.value,
      apiKey: secret.value,
      providerName: app.cachedPublicSettings?.site_name || 'Stone',
      usageScript: CC_SWITCH_USAGE_SCRIPT,
      platform: routes.value[target.value],
      clientType: target.value === 'openai-chat' ? 'codex' : target.value === 'gemini' ? 'gemini' : 'claude'
    })
    window.open(link, '_self')
    requestedImport.value = true
    clearTimeout(launchTimer)
    launchTimer = window.setTimeout(() => {
      if (!confirmedImport.value && document.hasFocus() && document.visibilityState === 'visible') {
        fallback.value = true
        manual.value = true
        emit('scroll')
      }
    }, 1500)
  } catch {
    fallback.value = true
    manual.value = true
  }
}
function wipe() {
  secret.value = ''
  clearTimeout(launchTimer)
  shown.value = false
  manual.value = false
  emit('unsaved', false)
}
onUnmounted(() => {
  controller.abort()
  clearInterval(timer)
  clearTimeout(timeout)
  clearTimeout(launchTimer)
  wipe()
})
watch(name, () => {
  ticket.value = undefined
  err.value = ''
})
function conflictsWith(a: Choice, b: Choice) {
  return a.conflict_refs?.includes(b.ref) || b.conflict_refs?.includes(a.ref)
}
function preserveSelection(fresh: Choice[]) {
  const keep: Choice[] = []
  for (const prior of selected.value) {
    const candidate = fresh.find((g) => g.ref === prior.ref || (g.option && g.option === prior.option))
    if (candidate && !keep.some((g) => conflictsWith(g, candidate))) keep.push(candidate)
  }
  selected.value = keep
}
function toggle(g: Choice) {
  ticket.value = undefined
  err.value = ''
  note.value = ''
  if (selected.value.includes(g)) {
    selected.value = selected.value.filter((v) => v !== g)
    return
  }
  const conflicts = selected.value.filter((v) => conflictsWith(v, g))
  selected.value = selected.value.filter((v) => !conflicts.includes(v)).concat(g)
  if (conflicts.length)
    note.value = w.value.conflict + ' · ' + conflicts.map((v) => v.label).join(', ') + ' → ' + g.label
}
async function submit() {
  if (busy.value || unknown.value || cancelled.value || suffix.value) return
  const writing = !!ticket.value && !expired.value
  busy.value = true
  emit('busy', true)
  err.value = ''
  try {
    if (expired.value || retry.value) {
      let fresh: Choice[] = []
      await turn({ locale: lang.value, quick: 'prepare_key' }, controller.signal, (f) => {
        if (f.type === 'fact') fresh = f.payload.data.items
      })
      preserveSelection(fresh)
      items.value = fresh
      ticket.value = undefined
      retry.value = false
      note.value = ''
      refreshAt.value = Date.now() + 290000
    } else if (!ticket.value) {
      if (!valid.value || !selected.value.length) return
      const a = await turn(
        {
          locale: lang.value,
          quick: 'prepare_key',
          name: name.value.trim(),
          group_refs: selected.value.map((g) => g.ref)
        },
        controller.signal,
        (f) => {
          if (f.type === 'status' && f.payload.state === 'options') throw new RequestError(403, 'disabled')
        }
      )
      if (
        a?.kind !== 'create_key' ||
        a.payload?.name !== name.value.trim() ||
        !a.display?.length ||
        a.display.map((g) => g.ref).join() !== selected.value.map((g) => g.ref).join()
      )
        throw new RequestError(409, 'stale')
      routes.value = Object.assign({}, ...a.display.map((d) => d.targets || {}))
      ticket.value = a
    } else {
      const result = await json<Receipt>('/keys', controller.signal, ticket.value.payload, ticket.value)
      if (controller.signal.aborted) return
      ticket.value = undefined
      if (!result.key && !(result.status === 'succeeded' && result.suffix))
        throw new RequestError(502, 'check_records')
      invalidateList('keys')
      replayed.value = !result.key
      secret.value = result.key || ''
      suffix.value = result.suffix
      target.value = targets.value[0] || ''
      if (!replayed.value) {
        now.value = Date.now()
        deadline.value = now.value + 120000
        timeout = window.setTimeout(wipe, 120000)
        guide.notifyKeyCreated(result.key_id)
        emit('unsaved', true)
      }
      emit('finished')
    }
  } catch (e) {
    if (controller.signal.aborted) return
    if (writing && isUnknownWrite(e)) {
      ticket.value = undefined
      unknown.value = true
      emit('unresolved')
    } else {
      retry.value = errorCode(e) === 'stale'
      err.value = label(errorCode(e))
      ticket.value = undefined
    }
  } finally {
    if (!controller.signal.aborted) {
      busy.value = false
      emit('busy', false)
      emit('scroll')
    }
  }
}
function cancel() {
  cancelled.value = true
  ticket.value = undefined
  emit('finished')
}
</script>
<template>
  <section class="assist-card">
    <div v-if="cancelled" class="c-head">{{ w.cancelled }}</div>
    <div v-else-if="unknown" class="c-body">
      {{ w.unconfirmed }}
      <button class="link" @click="invalidateList('keys')">{{ w.checkList }}</button><RouterLink
        class="link"
        to="/keys"
        >{{ w.keys }}</RouterLink
      >
    </div>
    <template v-else-if="suffix">
      <div class="c-head">
        <I class="ok-h" name="check" /><b>{{ w.created }}</b
        ><span class="tag mono">{{ name }}</span
        ><span class="state">{{ secret ? w.once : w.ending }}</span>
      </div>
      <div class="c-body">
        <div class="secret">
          <textarea
            v-if="shown && secret"
            ref="secretField"
            class="revealed-key"
            readonly
            rows="4"
            spellcheck="false"
            autocomplete="off"
            :aria-label="w.copyKey"
            :value="secret"
            @click="selectSecret"
          ></textarea>
          <code v-else>{{ masked }}</code>
          <button v-if="secret" class="ib" :aria-label="shown ? w.hide : w.show" @click="shown = !shown">
            <I :name="shown ? 'eyeoff' : 'eye'" />
          </button>
          <button v-if="secret" class="ib" :aria-label="w.copyKey" @click="copy()"><I name="copy" /></button>
        </div>
        <div v-if="secret" class="expiry-row">
          <span aria-live="off">{{ w.wipeIn }} {{ seconds }} {{ w.seconds }}</span
          ><button class="link" @click="selectSecret">{{ w.selectAll }}</button>
        </div>
        <dl class="kv">
          <template v-for="g in selected" :key="g.ref"
            ><dt>{{ g.label }}</dt>
            <dd>{{ rateText(g) }}</dd></template
          >
        </dl>
        <div v-if="secret" class="warnbox"><I name="shield" />{{ w.warning }}</div>
        <div v-else-if="replayed" class="muted">{{ w.replay }}</div>
        <template v-if="secret">
          <span v-if="targets.length" class="target-label"
            >{{ w.target }} ·
            {{ target === 'openai-chat' ? 'Codex' : target === 'claude' ? 'Claude Code' : 'Gemini' }}</span
          >
          <div v-if="targets.length > 1" class="segs">
            <button v-for="f in targets" :key="f" :aria-pressed="f === target" @click="target = f">
              {{ f === 'openai-chat' ? 'Codex' : f === 'claude' ? 'Claude Code' : 'Gemini' }}
            </button>
          </div>
          <div class="acts">
            <button class="assist-btn pri sm" @click="copy()">
              <I name="copy" :size="14" />{{ w.copyKey }}
            </button>
            <template v-if="root && target">
              <button class="assist-btn sec sm" @click="launch">
                <I name="import" :size="14" />{{ w.import }}
              </button>
              <button class="assist-btn gho sm" @click="toggleManual">
                <I name="code" :size="14" />{{ w.manual }}
              </button>
            </template>
          </div>
          <p v-if="target && root" class="muted">
            {{ confirmedImport ? w.saved : fallback ? w.fallback : requestedImport ? w.launched : w.launch }}
          </p>
          <button v-if="requestedImport && !confirmedImport" class="link" @click="confirmImport">
            {{ w.imported }}
          </button>
          <div v-if="manual" class="code">
            {{ env(masked)
            }}<button class="ib cp" :aria-label="w.copy" @click="copy(true)"><I name="copy" /></button>
          </div>
          <span v-if="copied" class="muted" role="status">{{ copied }}</span>
        </template>
        <RouterLink class="link" to="/keys">{{ w.keys }}</RouterLink>
      </div>
    </template>
    <template v-else>
      <div class="c-head">
        <span class="dot"></span><b>{{ w.prepare_key }}</b
        ><span class="tag">{{ w.confirm }}</span
        ><span class="state"><I name="lock" :size="12" />{{ w.notYet }}</span>
      </div>
      <fieldset class="c-body" :disabled="busy">
        <div class="field">
          <label for="stone-key-name"
            >{{ w.name }}<span>{{ w.editable }}</span></label
          >
          <input
            id="stone-key-name"
            v-model="name"
            class="inp"
            autocomplete="off"
            spellcheck="false"
            maxlength="32"
          />
          <p v-if="!valid" class="hint err">{{ w.checkName }}</p>
        </div>
        <div class="field">
          <div class="lab">
            {{ w.groups }}<span>{{ w.one }}</span>
          </div>
          <div class="grps">
            <button
              v-for="g in items"
              :key="g.ref"
              :aria-pressed="selected.includes(g)"
              class="grp"
              @click="toggle(g)"
            >
              <span class="box"><I name="check" :size="12" /></span
              ><span class="n"
                >{{ g.label
                }}<span class="m">{{ g.families.map(label).join(' · ') }} · {{ rateText(g) }}</span></span
              >
              <span class="rt">{{ selected[0] === g ? w.primary : '' }}</span>
            </button>
          </div>
          <div v-if="ticket" class="review-summary">
            <p v-for="g in ticket.display" :key="g.ref">
              {{ g.primary ? w.primary + ' · ' : '' }}{{ g.label }} · {{ rateText(g) }}
            </p>
          </div>
          <p v-if="!items.length" class="hint">{{ w.empty }}</p>
          <p class="hint info" aria-live="polite">{{ note }}</p>
        </div>
        <span class="muted">{{ w.defaults }} · {{ w.rateNote }}</span>
        <span v-if="ticket && !expired" class="muted">{{ w.expires }} · {{ at(ticket.expires_at) }}</span>
        <p v-if="err || expired" class="hint err" role="alert">{{ err || w.stale }}</p>
        <RouterLink class="link" to="/keys">{{ w.more }}</RouterLink>
      </fieldset>
      <div class="c-foot">
        <span class="note">{{
          selected.length ? selected.map((v) => v.label).join(' / ') : w.untouched
        }}</span>
        <button class="assist-btn gho" :disabled="busy" @click="cancel">{{ w.cancel }}</button>
        <button
          class="assist-btn pri"
          :disabled="busy || (!expired && !retry && (!valid || !selected.length))"
          @click="submit"
        >
          {{ busy ? w.working : expired ? w.regenerate : retry ? w.retry : ticket ? w.create : w.review }}
        </button>
      </div>
    </template>
  </section>
</template>
