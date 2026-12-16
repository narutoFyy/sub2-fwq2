import { mount } from '@vue/test-utils'
import { describe, expect, it } from 'vitest'
import AssistantReply from '../AssistantReply.vue'

const render = (text: string) => mount(AssistantReply, { props: { text } })

describe('AssistantReply blocks', () => {
  it('keeps the starting number of each ordered list after bullet points', () => {
    const w = render(
      '1. 稍等后重试\n - 503 多数为瞬时拥堵\n 2. 查看状态与切换分组\n - 在控制台查看\n 3. 排查节点与上下文'
    )
    const lists = w.findAll('ol')
    expect(lists.map((list) => list.element.start)).toEqual([1, 2, 3])
    expect(lists.slice(1).map((list) => list.attributes('start'))).toEqual(['2', '3'])
    expect(w.findAll('ul > li')).toHaveLength(2)
    expect(w.find('[start]:not(ol)').exists()).toBe(false)
  })

  it('groups contiguous numbered rows without resetting their starting number', () => {
    const w = render('7) first\n8) second\n### 下一步\n10. third')
    expect(w.findAll('ol').map((list) => list.element.start)).toEqual([7, 10])
    expect(w.get('ol').findAll('li')).toHaveLength(2)
    expect(w.find('h4 li').exists()).toBe(false)
  })

  it.each(['#', '##', '###'])('renders %s headings with inline formatting', (prefix) => {
    const w = render(prefix + ' 检查 **Codex** 的 `base_url`\n普通正文\n#### 非标题')
    expect(w.get('h4 strong').text()).toBe('Codex')
    expect(w.get('h4 code').text()).toBe('base_url')
    expect(w.findAll('p').map((p) => p.text())).toEqual(['普通正文', '#### 非标题'])
  })

  it('preserves indentation, blank lines and literal Markdown inside fences', () => {
    const body = '  echo **literal**\n\n\t# note\n1. not a list\n- `inline`'
    const w = render(['```bash', ...body.split('\n'), '```', '2. 验证', '```', 'next', '```'].join('\r\n'))
    expect(w.findAll('pre > code').map((code) => code.element.textContent)).toEqual([body, 'next'])
    expect(w.find('pre strong, pre li, pre h4, pre code code').exists()).toBe(false)
    expect(w.get('ol').element.start).toBe(2)
  })

  it('keeps the same code node through partial fences, then resumes normal blocks', async () => {
    const w = render('### 示例\n```bash\n  echo')
    const node = w.get('pre > code').element
    const open = '### 示例\n```bash\n  echo **raw**'
    for (const tail of ['', '\n`', '\n``', '\n```', '\n```\n3. **完成**']) {
      await w.setProps({ text: open + tail })
      expect(w.get('pre > code').element).toBe(node)
      expect(node.textContent).toBe('  echo **raw**')
    }
    expect(w.get('ol li strong').text()).toBe('完成')
  })

  it.each([
    '<script>alert(1)</script>',
    '<img src=x onerror=alert(1)>',
    '[run](javascript:alert(1))',
    '</code></pre><a href="javascript:alert(1)">x</a>'
  ])('keeps %s inert in every block', async (value) => {
    const text = ['### ' + value, '2. ' + value, '- ' + value, '```html', value].join('\n')
    const w = render(text)
    for (const tail of ['', '\n```']) {
      await w.setProps({ text: text + tail })
      for (const selector of ['h4', 'ol li', 'ul li', 'pre code']) {
        expect(w.get(selector).element.textContent).toBe(value)
      }
      expect(w.find('script, img, a, iframe, [onerror], [href]').exists()).toBe(false)
    }
  })
})
