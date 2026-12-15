import { defineStore } from 'pinia'
import { ref } from 'vue'
import type { Config, Fact, Progress, Intent } from './protocol'

export interface Exchange {
  id: number
  intent?: Intent
  text: string
  progress: Progress[]
  facts: Fact[]
  reply: string
  error?: string
}
export const useAssistantStore = defineStore('customerAssistant', () => {
  const messages = ref<Exchange[]>([])
  const config = ref<Config>()
  const busy = ref(false)
  let serial = 0
  function begin(text: string) {
    const id = ++serial
    messages.value.push({ id, text, progress: [], facts: [], reply: '' })
    busy.value = true
    return messages.value[messages.value.length - 1]
  }
  function clear() {
    messages.value = []
    busy.value = false
    config.value = undefined
  }
  return { messages, busy, config, begin, clear }
})
