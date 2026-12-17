<template>
  <button
    ref="bar" type="button" class="verify-bar" :class="{ passed }" :disabled="passed"
    data-testid="slider-bar" aria-haspopup="dialog" @click="open"
  >
    <span class="seal">
      <svg viewBox="0 0 24 24" width="19" height="19" aria-hidden="true">
        <path v-if="passed" d="m5 12 5 5 9-10" />
        <path v-else d="M12 2 4 5v6q0 7 8 11 8-4 8-11V5Z M8.5 11.5l2.5 2.5 4.5-5" />
      </svg>
    </span>
    <span aria-live="polite">{{ t(passed ? 'auth.slider.verified' : 'auth.slider.start') }}</span>
    <svg v-if="!passed" class="ml-auto" width="16" height="16" viewBox="0 0 24 24" aria-hidden="true"><path d="m9 6 6 6-6 6" /></svg>
  </button>
  <Teleport to="body">
    <dialog ref="modal" aria-labelledby="slider-title" @cancel.prevent="close" @click.self="close">
      <div class="panel" :class="{ shake: failed }">
        <div class="heading">
          <h2 id="slider-title">{{ t('auth.slider.title') }}</h2>
          <button type="button" class="ml-auto" :disabled="busy || passed" :aria-label="t('auth.slider.refresh')" @click="refresh">
            <svg viewBox="0 0 24 24" aria-hidden="true"><path d="M20 11a8 8 0 1 0-1 5M20 4v7h-7" /></svg>
          </button>
          <button type="button" :aria-label="t('auth.slider.close')" @click="close">
            <svg viewBox="0 0 24 24" aria-hidden="true"><path d="m6 6 12 12M6 18 18 6" /></svg>
          </button>
        </div>
        <div class="puzzle">
          <template v-if="challenge">
            <img :src="challenge.bg_image" alt="" draggable="false" />
            <img class="piece" :src="challenge.piece_image" alt="" draggable="false" :style="pieceStyle" />
          </template>
          <span v-else role="status">{{ t(loadError ? 'auth.slider.unavailable' : 'auth.slider.loading') }}</span>
        </div>
        <div ref="rail" class="rail" :class="{ passed, failed }">
          <span role="status">{{ t(status) }}</span>
          <button
            type="button" class="handle" :disabled="!challenge || busy || passed"
            :aria-label="t('auth.slider.drag')" :style="{ left: position + '%' }"
            @pointerdown="start" @pointermove="move" @pointerup="finish"
            @pointercancel="cancelDrag" @lostpointercapture="cancelDrag"
          >
            <svg viewBox="0 0 24 24" aria-hidden="true">
              <path v-if="passed" d="m5 12 5 5 9-10" />
              <path v-else d="m6 7 5 5-5 5m7-10 5 5-5 5" />
            </svg>
          </button>
        </div>
      </div>
    </dialog>
  </Teleport>
</template>

<script setup lang="ts">
import { computed, onBeforeUnmount, ref } from 'vue'
import { useI18n } from 'vue-i18n'
import { apiClient } from '@/api/client'

interface Challenge {
  challenge_id: string
  bg_image: string
  piece_image: string
  piece_y: number
  piece_size: number
  bg_width: number
  bg_height: number
}

const { t } = useI18n()
const emit = defineEmits<{ verify: [token: string], expire: [] }>()
const modal = ref<HTMLDialogElement>()
const bar = ref<HTMLButtonElement>()
const rail = ref<HTMLDivElement>()
const challenge = ref<Challenge>()
const busy = ref(false)
const passed = ref(false)
const failed = ref(false)
const loadError = ref(false)
const x = ref(0)
const position = computed(() => 100 * x.value / (challenge.value?.bg_width || 320))
const pieceStyle = computed(() => {
  const c = challenge.value
  return c && { left: position.value + '%', top: 100 * c.piece_y / c.bg_height + '%', width: 100 * c.piece_size / c.bg_width + '%' }
})
const status = computed(() => passed.value ? 'auth.slider.verified' : failed.value ? 'auth.slider.retry' : 'auth.slider.drag')

let generation = 0
let transitionTimer: ReturnType<typeof setTimeout> | undefined
let expiryTimer: ReturnType<typeof setTimeout> | undefined
let drag: { id: number, origin: number, start: number, scale: number, track: number[] } | undefined

function open() {
  modal.value?.showModal()
  void refresh()
}

function cancelDrag() {
  if (!drag) return
  drag = undefined
  x.value = 0
}

function close() {
  generation++
  clearTimeout(transitionTimer)
  cancelDrag()
  modal.value?.close()
  challenge.value = undefined
  busy.value = false
  if (!passed.value) bar.value?.focus()
}

function reset() {
  clearTimeout(expiryTimer)
  passed.value = false
  close()
}

async function refresh() {
  const current = ++generation
  cancelDrag()
  busy.value = true
  failed.value = loadError.value = false
  challenge.value = undefined
  x.value = 0
  try {
    const { data } = await apiClient.post<Challenge>('/captcha/slider/challenge')
    if (current === generation) challenge.value = data
  } catch {
    if (current === generation) loadError.value = true
  } finally {
    if (current === generation) busy.value = false
  }
}

function start(e: PointerEvent) {
  if (!challenge.value || !rail.value || drag || !e.isPrimary || e.button !== 0) return
  const handle = e.currentTarget as HTMLButtonElement
  handle.setPointerCapture(e.pointerId)
  drag = { id: e.pointerId, origin: e.clientX, start: performance.now(), scale: challenge.value.bg_width / rail.value.getBoundingClientRect().width, track: [0] }
}

function move(e: PointerEvent) {
  const c = challenge.value
  if (!drag || drag.id !== e.pointerId || !c) return
  x.value = Math.min(c.bg_width - c.piece_size, Math.max(0, Math.round((e.clientX - drag.origin) * drag.scale)))
  const points = drag.track
  if (points.length >= 299) drag.track = points.filter((_, i) => i % 2 === 0)
  drag.track.push(x.value)
}

async function finish(e: PointerEvent) {
  if (!drag || drag.id !== e.pointerId || !challenge.value) return
  move(e)
  const attempt = { challenge_id: challenge.value.challenge_id, x: x.value, duration_ms: Math.round(performance.now() - drag.start), track: drag.track }
  drag = undefined
  busy.value = true
  const current = generation
  try {
    const { data } = await apiClient.post<{ verified: boolean, token: string, expires_in: number }>('/captcha/slider/verify', attempt)
    if (current !== generation) return
    if (!data.verified || !data.token) throw new Error('Invalid ticket')
    passed.value = true
    emit('verify', data.token)
    expiryTimer = setTimeout(() => { reset(); emit('expire') }, data.expires_in * 1000)
    transitionTimer = setTimeout(close, 350)
  } catch {
    if (current !== generation) return
    failed.value = true
    transitionTimer = setTimeout(refresh, 550)
  }
}

onBeforeUnmount(reset)
defineExpose({ reset })
</script>

<style scoped>
.verify-bar, dialog {
  --surface: #fff;
  --ink: #27272a;
  --muted: #60606b;
  --track: #f4f4f5;
  --line: #dedee3;
  --success: #047857;
  color: var(--ink);
  font-size: 14px;
}
.dark .verify-bar, .dark dialog {
  --surface: #202023;
  --ink: #f4f4f5;
  --muted: #b4b4be;
  --track: #2c2c31;
  --line: #414147;
  --success: #6ee7b7;
}
svg { fill: none; stroke: currentColor; stroke-width: 1.9; stroke-linecap: round; stroke-linejoin: round; }
.verify-bar, .heading, .rail, .puzzle { display: flex; align-items: center; }
.verify-bar { width: 100%; gap: 10px; padding: 10px 14px; border-radius: 11px; border: 1px solid var(--line); background: var(--track); font-weight: 500; }
.verify-bar:hover { border-color: var(--muted); }
.seal { display: grid; place-items: center; }
dialog { margin: auto; padding: 0; border: 0; width: min(356px, calc(100vw - 24px)); border-radius: 18px; background: var(--surface); box-shadow: 0 20px 80px #0005; }
dialog::backdrop { background: rgb(9 9 11 / 46%); backdrop-filter: blur(6px); }
.panel { padding: 12px 18px 18px; }
.heading { margin: 0 -6px 10px 0; }
h2 { font-size: 16px; font-weight: 600; }
.heading button { color: var(--muted); width: 34px; height: 34px; display: grid; place-items: center; border-radius: 8px; }
.heading button:hover { background: var(--track); }
.heading svg { width: 18px; }
.puzzle, .rail { position: relative; background: var(--track); border-radius: 10px; justify-content: center; color: var(--muted); user-select: none; touch-action: none; font-size: 13px; }
.puzzle { aspect-ratio: 2; overflow: hidden; }
.puzzle img { width: 100%; pointer-events: none; }
.piece { position: absolute; filter: drop-shadow(0 2px 3px #0008); }
.rail { height: 44px; margin-top: 14px; }
.handle { position: absolute; width: 15%; height: 100%; border-radius: 10px; display: grid; place-items: center; background: var(--ink); color: var(--surface); cursor: grab; touch-action: none; box-shadow: 0 2px 5px #0002; }
.handle:active { cursor: grabbing; }
.handle svg { width: 21px; }
.passed { color: var(--success); background: color-mix(in srgb, var(--success) 10%, var(--surface)); border-color: color-mix(in srgb, var(--success) 45%, transparent); }
.passed .handle { background: var(--success); }
.failed { color: #ef4444; }
@media (prefers-reduced-motion: no-preference) {
  .shake { animation: shake .28s ease-in-out; }
  @keyframes shake { 25%, 75% { transform: translateX(-4px); } 50% { transform: translateX(4px); } }
}
</style>
