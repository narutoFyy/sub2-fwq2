// Run with Node 22+ after reviewing tutorial changes. CI checks the committed
// snapshot, so the Go binary does not depend on a frontend build at runtime.
import { buildSteps } from '../src/features/tutorials/tutorialSteps.ts'
import { writeFileSync } from 'node:fs'
const result = {}
for (const lang of ['zh', 'en']) {
  for (const client of ['claude-code', 'codex']) {
    result[lang + '/' + client] = buildSteps({
      lang,
      client,
      ui: {},
      siteName: '',
      supportQQ: '',
      qqGroup: '',
      endpoint: '',
      plaza: false
    }).map(({ id, title, lead, actions }) => ({
      step: id,
      title,
      actions: [lead],
      anchor: '/tutorials/' + client + '#' + id,
      shot_ids: actions.flatMap((a) => (a.shot ? [a.shot.id] : [])).slice(0, 4)
    }))
  }
}
writeFileSync(
  new URL('../../backend/internal/assistant/guides.json', import.meta.url),
  JSON.stringify(result, null, 2) + '\n'
)
