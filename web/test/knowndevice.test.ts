// SPDX-License-Identifier: AGPL-3.0-or-later
// lib/knowndevice.ts: what a browser keeps to show it signed in before (spec §5.3).

import { test } from 'node:test'
import assert from 'node:assert/strict'
import { knownDevice, rememberDevice } from '../src/lib/knowndevice.ts'

const m = new Map<string, string>()
Object.assign(globalThis, {
  localStorage: { getItem: (k: string) => m.get(k) ?? null, setItem: (k: string, v: string) => void m.set(k, v), removeItem: (k: string) => void m.delete(k) },
})

test('a browser remembers a hash of its token, per server and person', async () => {
  await rememberDevice('https://home.example', 'alice@home.example', 'abc')
  assert.equal(knownDevice('https://home.example', 'alice'), 'ba7816bf8f01cfea414140de5dae2223b00361a396177a9cb410ff61f20015ad')
  assert.equal(knownDevice('https://home.example', 'bob'), '')
  assert.equal(knownDevice('https://other.example', 'alice'), '')
  assert.ok(![...m.values()].includes('abc'), 'never the token itself')
})
