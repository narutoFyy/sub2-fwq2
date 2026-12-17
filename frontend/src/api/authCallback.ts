import type { LocationQuery } from 'vue-router'

type Callback = {
  path: string
  query: LocationQuery
  fragment: URLSearchParams
  manualUrl: string
}

let initial: Callback | undefined
const callbackPath = /^\/auth\/(?:(?:oauth|oidc|linuxdo|dingtalk|wechat|wechat\/payment)\/)?callback\/?$/i

// Consume the URL before createWebHistory snapshots it or any async guard runs.
// A reload must never repeat a token exchange, even if the view has not mounted.
export function captureInitialCallback() {
  const { pathname, search, hash, origin } = window.location
  if (!callbackPath.test(pathname) || (!search && !hash)) return
  const query: LocationQuery = Object.create(null)
  for (const [key, value] of new URLSearchParams(search)) {
    const previous = query[key]
    query[key] = previous === undefined ? value : [previous, value].flat()
  }
  initial = {
    path: pathname,
    query,
    fragment: new URLSearchParams(hash.slice(1)),
    // Manual provider callbacks support copying the code URL, never a token fragment.
    manualUrl: origin + pathname + search
  }
  window.history.replaceState(null, '', pathname)
}

export function takeCallback(route: { path: string; query: LocationQuery }): Callback {
  const saved = initial
  initial = undefined
  if (saved && saved.path === route.path) return saved
  const { pathname, hash, search, href } = window.location
  if (callbackPath.test(pathname) && (hash || search)) {
    window.history.replaceState({ ...window.history.state, current: pathname }, '', pathname)
  }
  return { path: route.path, query: route.query, fragment: new URLSearchParams(hash?.replace(/^#/, '')), manualUrl: href?.split('#')[0] ?? '' }
}
