// SPDX-License-Identifier: AGPL-3.0-or-later
//
// update.ts: notice when a new version of this app has been deployed.
//
// The service worker (src/sw.js) installs a new version as soon as the
// browser sees a changed sw.js, and takes over the open tabs at once
// (skipWaiting + clients.claim). The page itself still runs the old code
// until it reloads, so we offer "New version available, reload" when the
// controlling worker changes, except for the very first install (no
// previous controller: nothing old is running).
//
// sw.js must never come from a cache: we register with updateViaCache
// "none", and the web server sends it with Cache-Control: no-cache. The
// browser looks for an update on each load; we also ask every hour and
// whenever the tab comes back to the foreground.
//
// No runtime imports, so `npm test` can run it under plain Node.

let available = false
const listeners = new Set<() => void>()

export function updateAvailable(): boolean {
  return available
}

export function onUpdateChange(fn: () => void): () => void {
  listeners.add(fn)
  return () => listeners.delete(fn)
}

function set(v: boolean) {
  if (available === v) return
  available = v
  for (const fn of listeners) fn()
}

/** "Later": hide the prompt until the next update. */
export function dismissUpdate() {
  set(false)
}

/** For tests and previews. */
export function markUpdateAvailable() {
  set(true)
}

interface Registration {
  update(): Promise<unknown>
}
export interface SwContainer {
  controller: unknown
  addEventListener(type: 'controllerchange', fn: () => void): void
  register(url: string, opts: { updateViaCache: 'none' }): Promise<Registration>
}
interface Win {
  addEventListener(type: 'visibilitychange', fn: () => void): void
  setInterval(fn: () => void, ms: number): unknown
  visible(): boolean
}

export const CHECK_EVERY_MS = 60 * 60 * 1000

/** Register sw.js and watch for a new version taking over. */
export async function watchForUpdates(sw: SwContainer, win: Win): Promise<void> {
  let hadController = !!sw.controller
  sw.addEventListener('controllerchange', () => {
    if (hadController) set(true)
    hadController = true
  })
  const reg = await sw.register('./sw.js', { updateViaCache: 'none' })
  const check = () => void reg.update().catch(() => {})
  win.setInterval(check, CHECK_EVERY_MS)
  win.addEventListener('visibilitychange', () => {
    if (win.visible()) check()
  })
}
