// SPDX-License-Identifier: AGPL-3.0-or-later
// Unit tests for lib/update.ts: "New version available" when a new service worker takes over.

import { test } from 'node:test'
import assert from 'node:assert/strict'
import { CHECK_EVERY_MS, dismissUpdate, onUpdateChange, updateAvailable, watchForUpdates } from '../src/lib/update.ts'

function fakes(controller: unknown) {
  const sw = {
    controller,
    fire: () => {},
    registered: [] as [string, unknown][],
    updates: 0,
    addEventListener(_t: string, fn: () => void) {
      this.fire = fn
    },
    async register(url: string, opts: unknown) {
      this.registered.push([url, opts])
      return { update: async () => void sw.updates++ }
    },
  }
  const win = {
    vis: () => {},
    tick: () => {},
    every: 0,
    shown: true,
    addEventListener(_t: string, fn: () => void) {
      this.vis = fn
    },
    setInterval(fn: () => void, ms: number) {
      this.tick = fn
      this.every = ms
    },
    visible() {
      return this.shown
    },
  }
  return { sw, win }
}

test('first install is not an update; a later takeover is', async () => {
  dismissUpdate()
  const { sw, win } = fakes(null)
  await watchForUpdates(sw, win)
  assert.deepEqual(sw.registered, [['./sw.js', { updateViaCache: 'none' }]], 'sw.js must bypass the HTTP cache')
  sw.fire() // the first worker claims the page
  assert.equal(updateAvailable(), false)
  let calls = 0
  const off = onUpdateChange(() => calls++)
  sw.fire() // a new version took over
  assert.equal(updateAvailable(), true)
  assert.equal(calls, 1)
  dismissUpdate()
  assert.equal(updateAvailable(), false)
  off()
})

test('a page already controlled offers the reload on the first change; checks hourly and on return', async () => {
  dismissUpdate()
  const { sw, win } = fakes({})
  await watchForUpdates(sw, win)
  sw.fire()
  assert.equal(updateAvailable(), true)
  assert.equal(win.every, CHECK_EVERY_MS)
  win.tick()
  win.shown = false
  win.vis()
  win.shown = true
  win.vis()
  await new Promise((r) => setTimeout(r, 0))
  assert.equal(sw.updates, 2, 'hourly tick plus coming back to the foreground; not while hidden')
  dismissUpdate()
})
