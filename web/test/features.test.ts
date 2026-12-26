// SPDX-License-Identifier: AGPL-3.0-or-later
// Unit tests for lib/features.ts, run with Node's own test runner (npm test):
// no test framework, Node strips the types.

import { test } from 'node:test'
import assert from 'node:assert/strict'
import { FEATURES, has, isExternal, memberNetwork, missing, networkLabel, networks, networkSummary } from '../src/lib/features.ts'

const member = (addr: string, extra: Record<string, unknown> = {}) => ({ addr, display_name: addr, role: 'member', read_n: 0, ...extra }) as any

test('absent fields: an older server means an HFCP chat with every feature', () => {
  const c = { id: 'c_1', members: [] } as any
  assert.equal(isExternal(c), false)
  for (const f of FEATURES) assert.equal(has(c, f), true)
  assert.deepEqual(missing(c), [])
  assert.equal(has(null, 'reactions'), true)
})

test('features gate exactly what is listed; unknown names are ignored', () => {
  const c = { tier: 'external', features: ['edit', 'replies', 'files', 'teleport'] } as any
  assert.equal(has(c, 'edit'), true)
  assert.equal(has(c, 'replies'), true)
  assert.equal(has(c, 'reactions'), false)
  assert.equal(has(c, 'calls'), false)
  assert.deepEqual(missing(c), [
    'reactions',
    'delete',
    'read',
    'pins',
    'ephemeral',
    'polls',
    'calls',
    'lists',
    'shared_history',
    'later',
    'bots',
  ])
  // An empty list means nothing beyond plain messages.
  assert.deepEqual(missing({ features: [] } as any).length, FEATURES.length)
})

test('a store entry works like its conversation', () => {
  const e = { info: { tier: 'external', features: ['edit'] } } as any
  assert.equal(isExternal(e), true)
  assert.equal(has(e, 'edit'), true)
  assert.equal(has(e, 'delete'), false)
})

test('tier is only what the server says', () => {
  assert.equal(isExternal({ tier: 'hfcp' } as any), false)
  assert.equal(isExternal({ tier: 'external' } as any), true)
  // A member's network alone doesn't make it external, and HFCP chats name no networks.
  assert.deepEqual(networks({ members: [member('sam@jabber.org', { network: 'xmpp' })] } as any), [])
})

test('networks: member.network first, then bridges, then origins, then "another network"', () => {
  const xmpp = { tier: 'external', members: [member('asha'), member('sam@jabber.org', { network: 'xmpp' }), member('kai@chat.example', { network: 'hfcp' })] } as any
  assert.equal(memberNetwork(xmpp, xmpp.members[0]), null)
  assert.equal(memberNetwork(xmpp, xmpp.members[2]), null)
  assert.equal(networkSummary(networks(xmpp)), 'XMPP · jabber.org')

  const wa = { tier: 'external', bridges: [{ net: 'whatsapp', name: 'WhatsApp' }], members: [member('asha'), member('whatsapp/+9198', { kind: 'bridged' })] } as any
  assert.equal(memberNetwork(wa, wa.members[1]), 'whatsapp')
  assert.equal(networkSummary(networks(wa)), 'WhatsApp')

  const mx = { tier: 'external', bridges: [{ net: 'matrix', servers: ['matrix.org', 'sam.example'] }], members: [member('matrix/sam:matrix.org', { kind: 'bridged', bridged: { net: 'matrix', remote: '@sam:matrix.org' } })] } as any
  assert.equal(networkSummary(networks(mx)), 'Matrix · matrix.org +1')

  const both = { tier: 'external', bridges: [{ net: 'whatsapp' }], members: [member('sam@jabber.org', { network: 'xmpp' })] } as any
  assert.equal(networkSummary(networks(both)), 'WhatsApp, XMPP')

  const bare = { tier: 'external', members: [member('asha')] } as any
  assert.equal(networkSummary(networks(bare, ['xmpp'])), 'XMPP')
  assert.equal(networkSummary(networks(bare)), 'Another network')
})

test('another server’s bridged person has their network, without a bridge here', () => {
  const c = { tier: 'external', members: [member('alice@b.example'), member('matrix/bob:matrix.org@home.example', { network: 'matrix' }), member('zulip/77@home.example', { network: 'zulip' })] } as any
  assert.equal(memberNetwork(c, c.members[1]), 'matrix')
  assert.deepEqual(networks(c).map((n) => [n.label, n.servers]), [['Matrix', ['matrix.org']], ['Zulip', []]])
})

test('network labels', () => {
  assert.equal(networkLabel('xmpp'), 'XMPP')
  assert.equal(networkLabel('WhatsApp'), 'WhatsApp')
  assert.equal(networkLabel('loopback', 'Loopback test'), 'Loopback test')
  assert.equal(networkLabel('zulip'), 'Zulip')
  assert.equal(networkLabel(undefined), 'Another network')
})

test('missing() counts only what your own server offers', () => {
  const c = { tier: 'hfcp', features: ['edit', 'delete', 'reactions', 'replies', 'read', 'files', 'shared_history', 'ephemeral'] } as any
  // A server without calls or bots: a local chat lacks nothing.
  assert.deepEqual(missing(c, ['edit', 'delete', 'reactions', 'replies', 'read', 'files', 'shared_history', 'ephemeral', 'search']), [])
  // Without discovery features (older server), everything the app knows counts.
  assert.deepEqual(missing(c), FEATURES.filter((f) => !c.features.includes(f)))
  assert.ok(missing(c).includes('calls'))
})

