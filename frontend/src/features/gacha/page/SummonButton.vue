<template>
  <button
    ref="el"
    type="button"
    class="summon"
    :data-mode="mode"
    :disabled="disabled"
    :aria-label="ariaLabel"
    :data-testid="`gacha-summon-${mode}`"
  >
    <canvas width="1800" height="520" aria-hidden="true" />
    <canvas width="1800" height="520" aria-hidden="true" />
    <svg viewBox="0 0 1800 520" aria-hidden="true">
      <defs>
        <linearGradient :id="`${uid}-foil`" x1="0" x2="0.1" y1="0" y2="1">
          <stop v-for="(s, i) in palette.foil" :key="i" :offset="s[0]" :stop-color="s[1]" />
        </linearGradient>
        <linearGradient :id="`${uid}-hair`">
          <stop :stop-color="palette.hair[0]" stop-opacity="0" />
          <stop offset=".73" :stop-color="palette.hair[1]" />
          <stop offset="1" :stop-color="palette.hair[2]" />
        </linearGradient>
        <g :id="`${uid}-label`" text-anchor="middle" class="summon__type">
          <text class="heading" :style="SERIF" font-size="130" y="257" :x="headingX">{{ heading }}</text>
          <text class="cost" :style="SERIF" font-size="68" letter-spacing="3" x="900" y="366">
            <tspan v-if="amount !== undefined" class="amount" :style="NUMERAL" font-size="78">{{ amount }}</tspan>{{ amount !== undefined ? ' ' : '' }}{{ cost }}
          </text>
        </g>
      </defs>
      <use :href="`#${uid}-label`" fill="#020207" transform="translate(1 4)" opacity=".85" />
      <use :href="`#${uid}-label`" :fill="`url(#${uid}-foil)`" stroke="#fff0c8" stroke-opacity=".4" stroke-width="1.1" />
      <path :id="`${uid}-hairline`" d="M526 345 Q636 341 683 344 L687 345 Q673 349 526 345Z" :fill="`url(#${uid}-hair)`" />
      <use :href="`#${uid}-hairline`" transform="translate(1800 0) scale(-1 1)" />
    </svg>
  </button>
</template>

<script setup lang="ts">
import { computed, onBeforeUnmount, onMounted, ref, watch } from 'vue'
import { mountSummonButton, type SummonButtonHandle } from '../fx/summonButton'

/** 「唤星」按钮：免费 / 单抽 / 十连，动效来自《唤星按钮组.html》 */
const props = withDefaults(
  defineProps<{
    mode: 'free' | 'one' | 'ten'
    heading: string
    cost: string
    /** 券数，单独用衬线数字排 */
    amount?: number
    disabled?: boolean
    /** false 时停帧（抽卡演出中不和演出抢 GPU） */
    active?: boolean
    ariaLabel?: string
  }>(),
  { amount: undefined, disabled: false, active: true, ariaLabel: undefined }
)

const SERIF = 'font-family:Songti SC,STSong,Noto Serif CJK SC,SimSun,serif;font-weight:500'
const NUMERAL = 'font-family:Baskerville,Times New Roman,serif;font-weight:500'

const PALETTES = {
  free: {
    foil: [['0', '#eaffff'], ['.28', '#def9ff'], ['.49', '#d0f5ff'], ['.5', '#9dd8f1'], ['.84', '#dcffff'], ['1', '#84c7ed']],
    hair: ['#508db3', '#c5f6ff', '#6bccf5']
  },
  one: {
    foil: [['0', '#f9f6ff'], ['.28', '#fff4ff'], ['.49', '#f0e0ff'], ['.5', '#ceb9fe'], ['.84', '#eedcff'], ['1', '#c6a9f3']],
    hair: ['#9166b7', '#f6d9ff', '#d39eff']
  },
  ten: {
    foil: [['0', '#fffcde'], ['.28', '#fff2d1'], ['.49', '#ffedc0'], ['.5', '#f5d698'], ['.84', '#ffe0a4'], ['1', '#fac982']],
    hair: ['#ba7930', '#ffeba8', '#ffbe56']
  }
} as const

const uid = `summon-${props.mode}-${Math.random().toString(36).slice(2, 9)}`
const palette = computed(() => PALETTES[props.mode])
/** 四个汉字按原稿逐字定位；其它长度（英文）居中排 */
const headingX = computed(() => ([...props.heading].length === 4 ? '568 790 1010 1232' : '900'))

const el = ref<HTMLButtonElement | null>(null)
let handle: SummonButtonHandle | null = null

onMounted(() => {
  if (!el.value) return
  try {
    handle = mountSummonButton(el.value)
    handle.setActive(props.active && !props.disabled)
  } catch {
    handle = null // 画不出来就只剩文字层，按钮照样能点
  }
})

watch(
  () => props.active && !props.disabled,
  (on) => handle?.setActive(on)
)

onBeforeUnmount(() => {
  handle?.dispose()
  handle = null
})
</script>

<style scoped>
.summon {
  display: block;
  position: relative;
  background: transparent;
  isolation: isolate;
  width: 100%;
  container-type: inline-size;
  padding: 0;
  border: 0;
  cursor: pointer;
  aspect-ratio: 1800 / 520;
  touch-action: manipulation;
  border-radius: 999px;
  transition:
    transform 0.22s cubic-bezier(0.2, 0.9, 0.4, 1.4),
    opacity 0.2s ease,
    filter 0.2s ease;
  -webkit-tap-highlight-color: transparent;
}
.summon canvas,
.summon svg {
  pointer-events: none;
  position: absolute;
  inset: 0;
  display: block;
  width: 100%;
  height: 100%;
  overflow: visible;
}
.summon:focus-visible {
  outline: 2px solid #f5dca7;
  outline-offset: 4px;
}
.summon:active:not(:disabled) {
  transform: scale(0.966);
}
.summon:disabled {
  cursor: not-allowed;
  opacity: 0.42;
  filter: saturate(0.35);
}
@container (max-width: 400px) {
  .summon .cost {
    font-size: 81px;
  }
  .summon .amount {
    font-size: 88px;
  }
  .summon .heading {
    font-size: 143px;
  }
}
@media (prefers-reduced-motion: reduce) {
  .summon {
    transition: none;
  }
}
</style>
