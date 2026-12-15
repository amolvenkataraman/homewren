// SPDX-License-Identifier: AGPL-3.0-or-later
// Unit tests for lib/reach.ts (npm test).

import { test } from 'node:test'
import assert from 'node:assert/strict'
import { defaultOption, displayAddr, looksRemote, networkOf, optionLabel, pickerState, requestLine } from '../src/lib/reach.ts'

const opt = (network: string, available: boolean, extra: Record<string, unknown> = {}) =>
  ({ network, addr: (network === 'xmpp' ? 'xmpp:' : '') + 'dave@d.example', trust: 'open', level: 'platform', available, ...extra }) as any

test('displayAddr drops a network scheme only', () => {
  assert.equal(displayAddr('xmpp:bob@x.example'), 'bob@x.example')
  assert.equal(displayAddr('hcp:bob@x.example'), 'bob@x.example')
  assert.equal(displayAddr('bob@x.example'), 'bob@x.example')
  assert.equal(displayAddr('alice'), 'alice')
  assert.equal(displayAddr(null), '')
})

test('networkOf: scheme, plain qualified, bare and bridged', () => {
  assert.equal(networkOf('xmpp:bob@x.example'), 'xmpp')
  assert.equal(networkOf('bob@x.example'), 'hcp')
  assert.equal(networkOf('hcp:bob@x.example'), 'hcp')
  assert.equal(networkOf('alice'), 'local')
  assert.equal(networkOf('discord/1001', { bridged: { net: 'Discord' } }), 'discord')
  assert.equal(networkOf('bob@x.example', { network: 'xmpp' }), 'xmpp')
})

test('looksRemote: addresses elsewhere, not names or our own domain', () => {
  assert.equal(looksRemote('dave@d.example', 'home.example'), true)
  assert.equal(looksRemote('xmpp:dave@d.example', 'home.example'), true)
  assert.equal(looksRemote('  Dave@D.Example ', null), true)
  assert.equal(looksRemote('carol@home.example', 'home.example'), false)
  assert.equal(looksRemote('dave', 'home.example'), false)
  assert.equal(looksRemote('dave@localhost', 'home.example'), false)
  assert.equal(looksRemote('dave@', 'home.example'), false)
})

test('defaultOption: preferred, then the first available, then none', () => {
  assert.equal(defaultOption([opt('hcp', true, { preferred: true }), opt('xmpp', true)])?.network, 'hcp')
  assert.equal(defaultOption([opt('hcp', false), opt('xmpp', true)])?.network, 'xmpp')
  assert.equal(defaultOption([opt('hcp', false), opt('xmpp', false)]), null)
  assert.equal(defaultOption(null), null)
})

test('pickerState covers every screen', () => {
  const r = (...options: any[]) => ({ addr: 'dave@d.example', options })
  assert.equal(pickerState(null, true), 'lookup')
  assert.equal(pickerState(null, false, true), 'error')
  assert.equal(pickerState(r(opt('hcp', true), opt('xmpp', true)), false), 'choose')
  assert.equal(pickerState(r(opt('hcp', true, { trust: 'paired' }), opt('xmpp', false, { code: 'paired' })), false), 'paired')
  assert.equal(pickerState(r(opt('hcp', false, { code: 'not_hcp' }), opt('xmpp', true)), false), 'single')
  assert.equal(pickerState(r(opt('hcp', true)), false), 'single')
  assert.equal(pickerState(r(opt('hcp', false, { code: 'not_found' }), opt('xmpp', false, { code: 'not_xmpp' })), false), 'none')
  assert.equal(pickerState(r(opt('hcp', false, { code: 'reach.denied' })), false), 'none')
  assert.equal(pickerState(r(opt('hcp', false, { code: 'federation.unavailable' }), opt('xmpp', false, { code: 'xmpp.off' })), false), 'error')
})

test('option labels', () => {
  assert.equal(optionLabel(opt('hcp', true, { trust: 'paired' })), 'HCP · paired server')
  assert.equal(optionLabel(opt('hcp', true)), 'HCP · unverified server')
  assert.equal(optionLabel(opt('xmpp', true)), 'XMPP · another network')
})

test('request lines: text first, then counts, then what happened', () => {
  const base = { conv: { type: 'direct', title: null } as any, from: { addr: 'xmpp:dave@d.example', display_name: '' }, at: '', count: 0, preview: [] as any[] }
  assert.equal(requestLine({ ...base, count: 1, preview: [{ id: 'm', n: 1, from: 'x', text: ' hi\n there ', at: '' }] }), 'dave@d.example: hi there')
  assert.equal(requestLine({ ...base, count: 3 }), 'dave@d.example sent 3 messages')
  assert.equal(requestLine({ ...base, from: { addr: 'x', display_name: 'Dave' }, conv: { type: 'group', title: 'Club' } as any }), 'Dave added you to Club')
})
