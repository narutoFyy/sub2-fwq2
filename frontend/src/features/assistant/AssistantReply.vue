<script setup lang="ts">
import { computed } from 'vue'

const props = defineProps<{ text: string }>()

// The only possible tags come from this parser. Model text always goes
// through Vue interpolation, even inside code or incomplete stream chunks.
function inline(text: string) {
  return text.split(/(\*\*[^*\n]+\*\*|`[^`\n]+`)/g).map((part, i) => {
    if (i % 2 === 0) return { tag: 'span', text: part }
    return part.startsWith('`')
      ? { tag: 'code', text: part.slice(1, -1) }
      : { tag: 'strong', text: part.slice(2, -2) }
  })
}
type Block =
  | { tag: 'ol' | 'ul' | 'p' | 'h4'; start?: number; rows: ReturnType<typeof inline>[] }
  | { tag: 'pre'; code: string }

const blocks = computed(() => {
  const out: Block[] = []
  const lines = props.text.split(/\r?\n/)
  // A trailing tick or two can still become an opening or closing fence.
  const tail = lines[lines.length - 1].trim()
  if (tail === '`' || tail === '``') lines.pop()

  for (let i = 0; i < lines.length; i++) {
    const line = lines[i]
    const content = line.trimStart()
    if (!content) continue

    // Consume a fence once, including an unfinished block at the stream tail.
    // The language hint never becomes an element, class or attribute.
    if (/^```[^`]*$/.test(content)) {
      const first = ++i
      while (i < lines.length && lines[i].trim() !== '```') i++
      out.push({ tag: 'pre', code: lines.slice(first, i).join('\n') })
      continue
    }

    const heading = /^#{1,3}\s+/.exec(content)
    if (heading) {
      out.push({ tag: 'h4', rows: [inline(content.slice(heading[0].length))] })
      continue
    }
    const marker = /^(?:(\d+)[.)]|[-*+])\s+/.exec(content)
    if (!marker) {
      out.push({ tag: 'p', rows: [inline(line)] })
      continue
    }
    const tag = marker[1] ? 'ol' : 'ul'
    const row = inline(content.slice(marker[0].length))
    const last = out[out.length - 1]
    if (last?.tag === tag) {
      last.rows.push(row)
    } else {
      const number = Number(marker[1])
      const start = number > 1 && number <= 2147483647 ? number : undefined
      out.push({ tag, start, rows: [row] })
    }
  }
  return out
})
</script>
<template>
  <div class="msg bot">
    <template v-for="(block, i) in blocks" :key="i">
      <pre v-if="block.tag === 'pre'"><code>{{ block.code }}</code></pre>
      <component :is="block.tag" v-else :start="block.start">
        <component
          :is="block.tag === 'ol' || block.tag === 'ul' ? 'li' : 'span'"
          v-for="(row, j) in block.rows"
          :key="j"
        >
          <component :is="part.tag" v-for="(part, k) in row" :key="k">{{ part.text }}</component>
        </component>
      </component>
    </template>
  </div>
</template>
<style scoped>
h4 {
  margin-block: 0.85em 0.3em;
  font-weight: 600;
}
h4:first-child {
  margin-top: 0;
}
pre {
  max-width: 100%;
  margin-block: 0.6em;
  padding: 0.7em 0.85em;
  overflow-x: auto;
  white-space: pre;
  overflow-wrap: normal;
  border-radius: 8px;
  background: var(--raised);
}
.msg.bot pre > code {
  padding: 0;
  background: transparent;
}

ol,
ul {
  padding-inline-start: 1.6em;
  margin-block: 0.5em;
}
ol {
  list-style-type: decimal;
}
ul {
  list-style-type: disc;
}
li + li {
  margin-top: 0.3em;
}
strong {
  font-weight: 650;
}
</style>
