<template>
  <div>
    <label class="input-label" :for="inputId">{{ label }}</label>
    <div class="flex items-center gap-2">
      <input
        :id="inputId"
        :value="Number.isFinite(modelValue) ? modelValue : ''"
        required
        type="number"
        :min="min ?? 0"
        :max="max"
        :step="step ?? 1"
        class="input w-36 tabular-nums"
        @input="onInput"
      />
      <span v-if="unit" class="text-sm text-gray-500 dark:text-dark-400">{{ unit }}</span>
    </div>
    <p v-if="hint" class="input-hint">{{ hint }}</p>
  </div>
</template>

<script setup lang="ts">
import { useId } from 'vue'

defineProps<{
  modelValue: number | null
  label: string
  unit?: string
  hint?: string
  min?: number
  max?: number
  step?: number
}>()

const emit = defineEmits<{ 'update:modelValue': [value: number] }>()
const inputId = `gacha-cfg-${useId()}`

function onInput(event: Event) {
  const raw = (event.target as HTMLInputElement).value
  emit('update:modelValue', raw === '' ? Number.NaN : Number(raw))
}
</script>
