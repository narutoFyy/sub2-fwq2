<template>
  <button
    type="button"
    class="group min-w-0 text-left"
    :title="t('gachaAdmin.filterUser')"
    @click.stop="emit('filter', id)"
  >
    <span class="block truncate text-sm text-gray-900 group-hover:text-primary-600 dark:text-white dark:group-hover:text-primary-400">{{ email || '-' }}</span>
    <span class="block font-mono text-xs text-gray-500 dark:text-dark-400">{{ t('gachaAdmin.user', { id }) }}</span>
  </button>
</template>

<script setup lang="ts">
import { useI18n } from 'vue-i18n'

defineProps<{ id: number; email?: string }>()
const emit = defineEmits<{ filter: [id: number] }>()
const { t } = useI18n()
</script>
