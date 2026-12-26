// SPDX-License-Identifier: AGPL-3.0-or-later
// Unit tests for lib/outbox.ts: pending text sends kept across a reload, by txn.

import { test } from 'node:test'
import assert from 'node:assert/strict'
import { OUTBOX_MAX, clearOutbox, dropOutbox, loadOutbox, putOutbox, unsent } from '../src/lib/outbox.ts'

function mem() {
  const m = new Map<string, string>()
  return { getItem: (k: string) => m.get(k) ?? null, setItem: (k: string, v: string) => void m.set(k, v), removeItem: (k: string) => void m.delete(k), m }
}
const item = (txn: string, conv = 'c_1') => ({ txn, conv, type: 'msg.text' as const, body: { text: 'hi ' + txn }, sent: '2026-12-15T10:00:00Z' })

test('put, load, drop: by txn, per device, oldest first', () => {
  const st = mem()
  putOutbox('d_alice', item('t1'), st)
  putOutbox('d_alice', item('t2'), st)
  putOutbox('d_bob', item('t9'), st)
  assert.deepEqual(loadOutbox('d_alice', st).map((x) => x.txn), ['t1', 't2'])
  assert.deepEqual(loadOutbox('d_bob', st).map((x) => x.txn), ['t9'])
  // Replacing keeps one copy (a send that failed and is marked so).
  putOutbox('d_alice', { ...item('t1'), failed: true, error: 'forbidden' }, st)
  const l = loadOutbox('d_alice', st)
  assert.equal(l.length, 2)
  assert.equal(l.find((x) => x.txn === 't1')?.failed, true)
  dropOutbox('d_alice', 't1', st)
  dropOutbox('d_alice', 'nope', st)
  assert.deepEqual(loadOutbox('d_alice', st).map((x) => x.txn), ['t2'])
  dropOutbox('d_alice', 't2', st)
  assert.equal(st.m.has('homewren.outbox.d_alice'), false, 'an empty outbox leaves no key')
  clearOutbox('d_bob', st)
  assert.deepEqual(loadOutbox('d_bob', st), [])
})

test('survives junk and stays bounded', () => {
  const st = mem()
  st.setItem('homewren.outbox.d_x', '{not json')
  assert.deepEqual(loadOutbox('d_x', st), [])
  st.setItem('homewren.outbox.d_x', JSON.stringify([{ txn: 1 }, null, { txn: 't', conv: 'c', type: 'msg.file' }, item('ok')]))
  assert.deepEqual(loadOutbox('d_x', st).map((x) => x.txn), ['ok'])
  for (let i = 0; i < OUTBOX_MAX + 20; i++) putOutbox('d_y', item('t' + i), st)
  const l = loadOutbox('d_y', st)
  assert.equal(l.length, OUTBOX_MAX)
  assert.equal(l[l.length - 1].txn, 't' + (OUTBOX_MAX + 19))
  // No device (signed out): nothing stored.
  putOutbox('', item('z'), st)
  assert.deepEqual(loadOutbox('', st), [])
})

test('leaving warns only for sends still on their way', () => {
  assert.equal(unsent([]), 0)
  assert.equal(unsent([{ status: 'sending' }, { status: 'retrying' }, { status: 'failed' }]), 2)
  assert.equal(unsent([{ failed: true }]), 0)
})
