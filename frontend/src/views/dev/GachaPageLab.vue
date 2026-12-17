<template>
  <main class="min-h-screen bg-gray-50 px-4 py-8 dark:bg-dark-950">
    <div class="mx-auto mb-6 flex max-w-5xl flex-wrap items-center gap-2 text-sm">
      <span class="mr-2 text-gray-500">开发预览 · 模拟接口 · 强制下一抽：</span>
      <button
        v-for="r in rarities"
        :key="r"
        type="button"
        class="rounded-md border px-2.5 py-1"
        :class="forced === r ? 'border-gray-900 bg-gray-900 text-white' : 'border-gray-300 text-gray-700'"
        @click="force(r)"
      >
        {{ r }}
      </button>
      <button type="button" class="rounded-md border border-gray-300 px-2.5 py-1 text-gray-700" @click="addTickets">+20 张券</button>
      <button type="button" class="rounded-md border border-gray-300 px-2.5 py-1 text-gray-700" @click="resetFree">重置免费抽</button>
      <button type="button" class="rounded-md border border-gray-300 px-2.5 py-1 text-gray-700" @click="clearTickets">清空券</button>
      <button type="button" class="rounded-md border border-gray-300 px-2.5 py-1 text-gray-700" @click="resetIntro">重置气泡</button>
      <span class="ml-auto flex items-center gap-2 text-gray-500">顶部入口预览 <GachaHeaderEntry /></span>
    </div>
    <GachaPage :key="pageKey" />
    <div class="mx-auto mt-10 max-w-5xl space-y-4">
      <p class="text-sm text-gray-500">其他页面里的抽卡提示预览</p>
      <div class="card p-6">
        <p class="mb-3 text-xs text-gray-400">充值页 / 卡密页（金额输入框下方）</p>
        <GachaPromo variant="recharge" />
      </div>
      <p class="text-xs text-gray-400">邀请页（顶部横幅下方）</p>
      <GachaPromo variant="affiliate" />
    </div>
  </main>
</template>

<script setup lang="ts">
import { provide, ref } from 'vue'
import GachaPage from '@/features/gacha/page/GachaPage.vue'
import GachaHeaderEntry from '@/features/gacha/components/GachaHeaderEntry.vue'
import GachaPromo from '@/features/gacha/promo/GachaPromo.vue'
import { GACHA_API_KEY, useGachaStatus } from '@/features/gacha/useGacha'
import { createMockGachaApi } from '@/features/gacha/dev/mockApi'
import type { GachaRarity } from '@/features/gacha/catalog'

// 仅开发环境：不连后端调抽卡页和演出
const api = createMockGachaApi()
provide(GACHA_API_KEY, api)
const { load } = useGachaStatus(api)

const rarities: GachaRarity[] = ['N', 'R', 'SR', 'SSR', 'UR']
const forced = ref<GachaRarity | null>(null)
const pageKey = ref(0)

function force(r: GachaRarity) {
  forced.value = forced.value === r ? null : r
  api.forceNext(forced.value)
}

async function addTickets() {
  api.addTickets(20)
  await load(true)
}

async function resetIntro() {
  api.resetIntro()
  await load(true)
}

async function clearTickets() {
  api.clearTickets()
  await load(true)
}

async function resetFree() {
  api.resetFree()
  await load(true)
}
</script>
