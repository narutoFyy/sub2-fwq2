<template>
  <button type="button" class="btn btn-secondary px-2 md:px-3" :title="label('title')" :aria-label="label('title')" @click="open = true">
    <Icon name="sort" size="sm" class="md:mr-1.5" />
    <span class="hidden md:inline">{{ label('title') }}</span>
  </button>

  <BaseDialog :show="open" :title="label('title')" width="narrow" :close-on-escape="!saving" :show-close-button="!saving" @close="close">
    <form id="group-priority-scheduling-form" class="space-y-4" @submit.prevent="save()">
      <label class="block">
        <span class="input-label">{{ label('group') }}</span>
        <select v-model.number="groupId" class="input" :disabled="saving">
          <option :value="0" disabled>{{ label('selectGroup') }}</option>
          <option v-for="group in groups" :key="group.id" :value="group.id">{{ group.name }} · #{{ group.id }}</option>
        </select>
      </label>

      <div v-if="loading" role="status" class="text-sm text-gray-500 dark:text-dark-400">{{ label('loading') }}</div>
      <div v-if="error" role="alert" class="flex flex-wrap items-center justify-between gap-2 text-sm text-red-600 dark:text-red-400">
        {{ error }}
        <button v-if="!state" type="button" class="btn btn-secondary btn-sm" @click="load()">{{ label('retry') }}</button>
      </div>

      <template v-if="state">
        <div role="status" class="flex flex-wrap items-start gap-x-3 gap-y-1 text-sm">
          <span :class="active ? 'font-medium text-emerald-700 dark:text-emerald-400' : 'text-gray-500 dark:text-dark-400'">{{ status }}</span>
          <span v-if="saved" class="text-gray-500 dark:text-dark-400">{{ label('saved') }}</span>
        </div>
        <fieldset :disabled="saving">
          <legend class="input-label">{{ label('duration') }}</legend>
          <div class="flex flex-wrap gap-x-5 gap-y-2 text-sm">
            <label class="inline-flex items-center gap-2"><input v-model="mode" type="radio" value="timed" />{{ label('timed') }}</label>
            <label class="inline-flex items-center gap-2"><input v-model="mode" type="radio" value="permanent" />{{ label('permanent') }}</label>
          </div>
          <label v-if="mode === 'timed'" class="mt-3 block">
            <span class="input-label">{{ label('hours') }}</span>
            <input v-model.number="hours" class="input max-w-40" type="number" min="1" max="8760" step="1" required />
          </label>
        </fieldset>
      </template>
    </form>

    <template #footer>
      <div class="flex flex-wrap justify-end gap-2">
        <button v-if="active" type="button" class="btn btn-secondary" :disabled="saving" @click="save('off')">{{ label('disable') }}</button>
        <button type="submit" form="group-priority-scheduling-form" class="btn btn-primary" :disabled="!state || saving || !validHours">
          {{ label(active ? 'update' : 'enable') }}
        </button>
      </div>
    </template>
  </BaseDialog>
</template>

<script setup lang="ts">
import { computed, onUnmounted, ref, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import { groupsAPI, type GroupPriorityScheduling, type GroupPrioritySchedulingUpdate } from '@/api/admin/groups'
import BaseDialog from '@/components/common/BaseDialog.vue'
import Icon from '@/components/icons/Icon.vue'
import type { AdminGroup } from '@/types'

defineProps<{ groups: AdminGroup[] }>()
const { t, locale } = useI18n()
const label = (key: string, params: Record<string, string> = {}) => t(`admin.accounts.priorityScheduling.${key}`, params)

const open = ref(false)
const groupId = ref(0)
const loading = ref(false)
const saving = ref(false)
const saved = ref(false)
const error = ref('')
const state = ref<GroupPriorityScheduling | null>(null)
const mode = ref<'timed' | 'permanent'>('timed')
const hours = ref<number | string>(1)
const now = ref(Date.now())
let reader: AbortController | undefined
let timer: ReturnType<typeof setInterval> | undefined

const expiresAt = computed(() => state.value?.expires_at ? new Date(state.value.expires_at) : null)
const active = computed(() => Boolean(state.value?.enabled && (!expiresAt.value || expiresAt.value.getTime() > now.value)))
const validHours = computed(() => mode.value === 'permanent' || (Number.isInteger(hours.value) && Number(hours.value) >= 1 && Number(hours.value) <= 8760))
const status = computed(() => {
  if (!active.value) return label('disabled')
  if (!expiresAt.value) return label('activePermanent')
  return label('activeUntil', { time: new Intl.DateTimeFormat(locale.value, { dateStyle: 'medium', timeStyle: 'short' }).format(expiresAt.value) })
})

async function load() {
  reader?.abort()
  loading.value = false
  state.value = null
  saved.value = false
  error.value = ''
  if (!open.value || !groupId.value) return
  const controller = new AbortController()
  reader = controller
  loading.value = true
  try {
    const value = await groupsAPI.getPriorityScheduling(groupId.value, controller.signal)
    if (controller.signal.aborted) return
    state.value = value
    mode.value = value.enabled && !value.expires_at ? 'permanent' : 'timed'
    hours.value = 1
  } catch {
    if (!controller.signal.aborted) error.value = label('loadFailed')
  } finally {
    if (!controller.signal.aborted) loading.value = false
  }
}

async function save(action?: 'off') {
  if (!state.value || saving.value || (!action && !validHours.value)) return
  const update: GroupPrioritySchedulingUpdate = action === 'off' || mode.value === 'permanent'
    ? { mode: action ?? 'permanent' }
    : { mode: 'timed', hours: Number(hours.value) }
  saving.value = true
  saved.value = false
  error.value = ''
  try {
    state.value = await groupsAPI.updatePriorityScheduling(groupId.value, update)
    now.value = Date.now()
    saved.value = true
  } catch {
    error.value = label('saveFailed')
  } finally {
    saving.value = false
  }
}

function close() {
  if (!saving.value) open.value = false
}

watch([open, groupId], () => void load())
watch(open, value => {
  if (timer) clearInterval(timer)
  if (value) {
    now.value = Date.now()
    timer = setInterval(() => { now.value = Date.now() }, 1000)
  }
})
onUnmounted(() => {
  reader?.abort()
  if (timer) clearInterval(timer)
})
</script>
