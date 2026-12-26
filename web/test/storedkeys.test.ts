// SPDX-License-Identifier: AGPL-3.0-or-later
// lib/storedkeys.ts: what an earlier version saved in the browser moves to the new names.

import { test } from 'node:test'
import assert from 'node:assert/strict'
import { readFileSync } from 'node:fs'

function mem(init: Record<string, string> = {}) {
  const m = new Map(Object.entries(init))
  return {
    m,
    get length() {
      return m.size
    },
    key: (i: number) => [...m.keys()][i] ?? null,
    getItem: (k: string) => m.get(k) ?? null,
    setItem: (k: string, v: string) => void m.set(k, v),
    removeItem: (k: string) => void m.delete(k),
  }
}

const session = { origin: 'https://home.example', api: 'https://home.example/v1', token: 't', deviceId: 'd_1', user: { addr: 'alice' }, disc: { hcp: '0.1', api: 'https://home.example/v1' } }
const outbox = [{ txn: 't1', conv: 'c_1', type: 'msg.text', body: { text: 'hi' }, sent: '2026-12-15T10:00:00Z' }]
const local = mem({ 'hcp.session': JSON.stringify(session), 'hcp.outbox.d_1': JSON.stringify(outbox), 'hcp.known:https://home.example:alice': 'abc' })
const tab = mem({ 'hcp.loginNote': 'Signed out.' })
for (const [name, value] of [['localStorage', local], ['sessionStorage', tab]] as const) Object.defineProperty(globalThis, name, { value, configurable: true })

const { moveOldKeys } = await import('../src/lib/storedkeys.ts')
const { loadOutbox } = await import('../src/lib/outbox.ts')
const { knownDevice } = await import('../src/lib/knowndevice.ts')

test('importing it moves both storages: still signed in, unsent texts and the known device kept', () => {
  assert.deepEqual(JSON.parse(local.getItem('homewren.session')!), { ...session, disc: { hfcp: '0.1', api: 'https://home.example/v1' } })
  assert.deepEqual(loadOutbox('d_1'), outbox)
  assert.equal(knownDevice('https://home.example', 'alice'), 'abc')
  assert.deepEqual([...tab.m], [['homewren.loginNote', 'Signed out.']])
  assert.ok(![...local.m.keys()].some((k) => k.startsWith('hcp.')))
})

test('every hcp. key moves, whatever follows; other keys and the old push flag stay', () => {
  const st = mem({ 'hcp.lastServer': 'https://home.example', 'hcp.tpAccepted:client': '["x"]', 'hcp.notify': 'on', 'hcp.pushPrompt': '1', 'hcpish': 'a', other: 'b' })
  moveOldKeys(st)
  assert.deepEqual(Object.fromEntries(st.m), { 'homewren.lastServer': 'https://home.example', 'homewren.tpAccepted:client': '["x"]', 'homewren.notify': 'on', 'hcp.pushPrompt': '1', hcpish: 'a', other: 'b' })
})

test('never over a newer value, and a second run changes nothing', () => {
  const st = mem({ 'hcp.notify': 'on', 'homewren.notify': 'off' })
  moveOldKeys(st)
  assert.deepEqual([...st.m], [['homewren.notify', 'off']])
  st.removeItem('homewren.notify')
  moveOldKeys(st)
  assert.equal(st.m.size, 0, 'a value removed later doesn’t come back')
})

test('a session that isn’t JSON, or has no discovery, moves as it is', () => {
  for (const v of ['{not json', 'null', '{"token":"t"}']) {
    const st = mem({ 'hcp.session': v })
    moveOldKeys(st)
    assert.deepEqual([...st.m], [['homewren.session', v]])
  }
})

test('full storage: the old key stays for the next start, the rest still move', () => {
  const st = mem({ 'hcp.session': 's', 'hcp.notify': 'on' })
  const set = st.setItem
  st.setItem = (k, v) => {
    if (k === 'homewren.session') throw new Error('QuotaExceededError')
    set(k, v)
  }
  moveOldKeys(st)
  assert.deepEqual(Object.fromEntries(st.m), { 'hcp.session': 's', 'homewren.notify': 'on' })
})

test('main.tsx runs it before the app, which reads the session as it loads', () => {
  const imports = [...readFileSync(new URL('../src/main.tsx', import.meta.url), 'utf8').matchAll(/^import (?:.* from )?'(.*)'/gm)].map((m) => m[1])
  assert.deepEqual(imports.slice(0, 2), ['./lib/guard-install', './lib/storedkeys'])
})
