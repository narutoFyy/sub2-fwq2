<script setup lang="ts">
import type { Fact, Tool, Query } from './protocol'
import { useCopy, at, money } from './copy'
import I from './AssistantIcon.vue'
import { computed, ref, onUnmounted } from 'vue'
const props = defineProps<{ fact: Fact }>()
const emit = defineEmits<{ ask: [Tool]; refresh: [Query] }>()
const { w, label, rateText } = useCopy()
const d = computed(() => props.fact.data)
const tool = computed(() => props.fact.tool)
const now = ref(Date.now())
const timer =
  tool.value === 'plaza_quote' ? window.setInterval(() => (now.value = Date.now()), 1000) : undefined
onUnmounted(() => clearInterval(timer))
const expired = computed(
  () => now.value >= Date.parse(d.value.as_of || props.fact.as_of) + Number(d.value.ttl_s || 45) * 1000
)
const priceGroups = computed(() =>
  ['Mtoks', 'per_request', 'image', 'video']
    .map((unit) => ({
      unit,
      rows: d.value.offers.filter((o: { unit: string }) => (o.unit || 'Mtoks') === unit)
    }))
    .filter((g) => g.rows.length)
)
const total = computed(
  () => d.value.items?.reduce((n: number, item: { count: number }) => n + item.count, 0) || 1
)
const icon = computed(() =>
  tool.value === 'my_failures'
    ? 'alert'
    : tool.value === 'guide_step'
      ? 'term'
      : tool.value === 'my_groups'
        ? 'key'
        : tool.value === 'plaza_quote'
          ? 'grid'
          : 'wallet'
)
</script>
<template>
  <section class="assist-card">
    <div class="c-head">
      <I :name="icon" :size="15" /><b>{{ label(tool) }}</b
      ><span class="state">{{ w.asOf }} {{ at(d.as_of || fact.as_of) }}</span>
    </div>
    <div v-if="tool === 'guide_step'" class="c-body">
      <b>{{ d.client === 'codex' ? 'Codex' : 'Claude Code' }}</b>
      <ol class="steps">
        <li v-for="step in d.steps" :key="step.step">
          <div>
            <RouterLink class="link" :to="step.anchor"
              ><b :class="{ 'ok-h': step.step === d.step }">{{ step.title }}</b></RouterLink
            >
            <div class="muted">{{ step.actions[0] }}</div>
          </div>
        </li>
      </ol>
      <RouterLink class="link" :to="'/tutorials/' + d.client">{{ w.fullGuide }}</RouterLink>
    </div>
    <div v-else-if="tool === 'my_balance'" class="c-body">
      <div class="mini">
        <div>
          <div class="l">{{ w.my_balance }}</div>
          <div class="v">{{ money(d.balance) }}</div>
        </div>
        <div>
          <div class="l">{{ w.trial }}</div>
          <div class="v">{{ money(d.trial.remaining) }}</div>
          <div class="d">
            {{ ['none', 'unavailable'].includes(d.trial.state) ? w.noTrial : label(d.trial.state) }}
          </div>
        </div>
        <div>
          <div class="l">{{ w.frozen }}</div>
          <div class="v">{{ money(d.frozen) }}</div>
        </div>
      </div>
      <div v-if="d.trial.expires_at" class="muted">
        {{ w.trial }} · {{ w.expires }} {{ at(d.trial.expires_at) }}
      </div>
      <div v-if="d.pending_settlement" class="warnbox">{{ w.pending }}</div>
      <button class="assist-btn sec" @click="emit('ask', 'my_usage')">{{ w.my_usage }}</button>
    </div>
    <div v-else-if="tool === 'my_usage'" class="c-body">
      <div class="muted">{{ at(d.from) }} – {{ at(d.to) }}</div>
      <dl class="kv">
        <dt>{{ w.requests }}</dt>
        <dd>{{ d.requests }}</dd>
        <dt>{{ w.cost }}</dt>
        <dd>{{ money(d.actual) }}</dd>
        <dt>{{ w.tokens }}</dt>
        <dd>{{ d.input }} / {{ d.output }}</dd>
        <dt>{{ w.cache }}</dt>
        <dd>{{ d.cache }}</dd>
      </dl>
      <p v-if="d.comparison === 'unavailable'" class="muted">{{ w.noComparison }}</p>
      <table v-if="d.recent.length" class="mt">
        <tbody>
          <tr v-for="(u, i) of d.recent" :key="i">
            <td>
              {{ u.model || at(u.at) }}<span class="gp">{{ label(u.billing) }}</span>
            </td>
            <td class="r">{{ money(u.actual) }}</td>
          </tr>
        </tbody>
      </table>
      <RouterLink to="/usage" class="link">{{ w.usage }}</RouterLink>
    </div>
    <div v-else-if="tool === 'my_failures'" class="c-body">
      <div class="muted">{{ at(d.from) }} – {{ at(d.to) }}</div>
      <span v-if="!d.items.length">{{ w.none }}</span>
      <div class="reasons">
        <div v-for="(f, i) of d.items" :key="i" class="reason" :class="{ lead: i === 0 }">
          <div class="t">
            <span class="code-s">{{ f.status || '—' }}</span>{{ label(f.category)
            }}<span class="c">{{ f.count }}</span>
          </div>
          <div class="s">
            {{ label(f.help) }} <span v-if="f.retryable">· {{ w.retryable }}</span>
          </div>
          <div class="bar"><i :style="{ width: (100 * f.count) / total + '%' }"></i></div>
        </div>
      </div>
      <div class="acts">
        <RouterLink to="/usage" class="link">{{ w.usage }}</RouterLink><button
          class="link"
          @click="emit('ask', 'my_balance')"
        >
          {{ w.my_balance }}
        </button>
      </div>
    </div>
    <div v-else-if="tool === 'plaza_quote'" class="c-body">
      <p v-if="d.query?.coding" class="muted">{{ w.coding }}</p>
      <p v-if="!d.offers.length || d.missing?.length">{{ w.noOffer }} {{ d.missing?.join(' · ') }}</p>
      <section v-for="section in priceGroups" :key="section.unit">
        <div class="quote-cap">
          <strong>{{ label(section.unit) }}</strong> ·
          {{ section.unit === 'Mtoks' ? w.sortTokens : w.sortUnit }}
        </div>
        <table class="mt">
          <thead>
            <tr>
              <th>{{ w.groups }}</th>
              <template v-if="section.unit === 'Mtoks'"
                ><th class="r">{{ w.input }}</th>
                <th class="r">{{ w.output }}</th></template
              >
              <th v-else class="r">{{ label(section.unit) }}</th>
            </tr>
          </thead>
          <tbody>
            <tr v-for="(o, i) in section.rows" :key="i">
              <td>
                <span class="md">{{ o.model }}</span><span class="gp">{{ o.label }}</span
                ><span class="gp">{{ rateText(o) }}</span>
              </td>
              <td v-if="o.conditional" :colspan="section.unit === 'Mtoks' ? 2 : 1" class="r">
                {{ w.conditional }}
              </td>
              <td v-else-if="section.unit !== 'Mtoks'" class="r">{{ money(o.unit_usd) }}</td>
              <template v-else
                ><td class="r">{{ money(o.input_usd) }}</td>
                <td class="r">{{ money(o.output_usd) }}</td></template
              >
            </tr>
          </tbody>
        </table>
      </section>
      <p class="cap">{{ expired ? w.outdated : w.quoteHelp }}</p>
      <div class="acts">
        <RouterLink class="link" to="/plaza">{{ w.plaza }}</RouterLink>
        <button class="link" @click="emit('refresh', d.query || {})">{{ w.refresh }}</button>
      </div>
    </div>
    <div v-else class="c-body">
      <span v-if="!d.items?.length">{{ w.empty }}</span>
      <dl class="kv">
        <template v-for="g of d.items" :key="g.ref"
          ><dt>{{ g.label }}</dt>
          <dd>{{ rateText(g) }}</dd></template
        >
      </dl>
      <RouterLink class="link" to="/keys">{{ w.keys }}</RouterLink>
    </div>
  </section>
</template>
