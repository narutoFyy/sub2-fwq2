<script setup lang="ts">
import { ref, onMounted } from 'vue'
import { useI18n } from 'vue-i18n'
import client from '@/api/client'
const { locale } = useI18n()
const w = (zh: string, en: string) => (locale.value.startsWith('zh') ? zh : en)
const path = '/admin/settings/customer-assistant'
const fields = ['enabled', 'inference_enabled', 'prepare_key_enabled', 'prepare_redeem_enabled'] as const
type Config = Record<(typeof fields)[number], boolean> & {
  group_id: number
  model: string
  daily_usd: number
  daily_turns: number
}
const settings = ref<Config>(),
  busy = ref(false),
  status = ref('')
async function load(save = false) {
  if (busy.value) return
  busy.value = true
  status.value = ''
  try {
    settings.value = (
      save ? await client.put<Config>(path, settings.value) : await client.get<Config>(path)
    ).data
    if (save)
      status.value = w('已保存，刷新客户页面可更新入口', 'Saved. Reload the console to update visibility.')
  } catch {
    status.value = w('读取或保存失败，请检查设置', 'Could not load or save. Check the settings.')
  } finally {
    busy.value = false
  }
}
onMounted(() => load())
</script>
<template>
  <section class="card space-y-4 p-6">
    <h2 class="text-lg font-semibold text-gray-900 dark:text-white">
      {{ w('客户侧 AI 助理', 'Customer AI assistant') }}
    </h2>
    <p class="text-sm text-gray-500">
      {{
        w(
          '仅限普通客户。站方承担推理费用，预算按参考价估算。每次保存会使旧确认卡失效。',
          'Customers only. Inference is site-funded and cost is estimated. Saving invalidates pending confirmations.'
        )
      }}
    </p>
    <fieldset
      v-if="settings"
      class="grid gap-4 text-sm text-gray-700 dark:text-gray-300 md:grid-cols-2"
      :disabled="busy"
    >
      <label v-for="(key, i) of fields" :key="key" class="flex items-center gap-2"
        ><input v-model="settings[key]" type="checkbox" />{{
          w(
            ['开启助理', '开启推理', '允许确认建密钥', '允许确认兑换余额'][i],
            ['Enable assistant', 'Enable inference', 'Confirm key creation', 'Confirm credit redemption'][i]
          )
        }}</label
      >
      <label
        >{{ w('福利分组 ID', 'Inference group ID')
        }}<input v-model.number="settings.group_id" class="input" type="number" min="0"
      /></label>
      <label>{{ w('固定模型', 'Fixed model') }}<input v-model.trim="settings.model" class="input" /></label>
      <label
        >{{ w('每日估算预算（美元）', 'Estimated daily budget (USD)')
        }}<input v-model.number="settings.daily_usd" type="number" class="input" min="0.01" step="0.01"
      /></label>
      <label
        >{{ w('全站每日推理轮次上限', 'Daily inference turn cap')
        }}<input v-model.number="settings.daily_turns" type="number" min="1" class="input"
      /></label>
    </fieldset>
    <button type="button" class="btn btn-primary" :disabled="busy" @click="load(!!settings)">
      {{ settings ? w('单独保存助理设置', 'Save assistant settings') : w('重新读取', 'Reload') }}
    </button>
    <span role="status" class="ml-2 text-sm">{{ status }}</span>
  </section>
</template>
