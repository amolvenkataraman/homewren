// SPDX-License-Identifier: AGPL-3.0-or-later
// Unit tests for lib/marks.ts (npm test): the chat marks (ideas 2, 6, 9, 12).

import { test } from 'node:test'
import assert from 'node:assert/strict'
import { badgeNet, bubbleTone, convAvatarMark, externalPeople, glyphFor, headerSubtitle, joinAnd, previewPrefix, sendGlyph, sendLabel } from '../src/lib/marks.ts'

const member = (addr: string, extra: Record<string, unknown> = {}) => ({ addr, display_name: addr, role: 'member', read_n: 0, ...extra }) as any
const isMe = (a: string) => a === 'alice' || a === 'alice@home.example'

// Alice and Frank, who is on jabber.org over XMPP.
const xmppDirect = {
  type: 'direct',
  tier: 'external',
  security: { level: 'platform' },
  members: [member('alice@home.example'), member('xmpp:frank@jabber.org', { network: 'xmpp', trust: 'open' })],
} as any
// Alice, Bob (local), Charlie on XMPP and Dave through the Discord bridge.
const mixedGroup = {
  type: 'group',
  tier: 'external',
  security: { level: 'compromised' },
  bridges: [{ id: 'b_dc', net: 'discord', name: 'Discord' }],
  members: [
    member('alice'),
    member('bob'),
    member('xmpp:charlie@jabber.org', { network: 'xmpp' }),
    member('discord/1001', { kind: 'bridged', bridged: { net: 'discord', remote: 'dave#1001' } }),
  ],
} as any
// Alice, Bob and Erin, all at home.
const household = { type: 'group', tier: 'hfcp', federation: 'off', security: { level: 'local' }, members: [member('alice'), member('bob'), member('erin')] } as any

test('bubble tone: the full accent only while the lock is green', () => {
  for (const level of ['local', 'secure']) assert.equal(bubbleTone({ security: { level } } as any), 'accent', level)
  for (const level of ['platform', 'middleman', 'compromised']) assert.equal(bubbleTone({ security: { level } } as any), 'muted', level)
  // An unknown level from a newer server reads as platform.
  assert.equal(bubbleTone({ security: { level: 'teleported' } } as any), 'muted')
  // Without `security` nothing vouches for the chat (fails closed): muted.
  assert.equal(bubbleTone({ federation: 'off', members: [] } as any), 'muted')
  assert.equal(bubbleTone({ federation: 'on', members: [] } as any), 'muted')
  // A store entry works like its conversation; amber without another network still tones down.
  assert.equal(bubbleTone({ info: { tier: 'hfcp', security: { level: 'middleman' } } } as any), 'muted')
  assert.equal(bubbleTone(null), 'muted')
})

test('bubble tone: slightly discoloured when secure but features are lost', () => {
  const own = ['read', 'reactions', 'edit', 'calls']
  // Bob's older paired server: green lock, but no reactions or edits.
  const older = { tier: 'hfcp', security: { level: 'secure' }, features: ['read', 'calls'] } as any
  assert.equal(bubbleTone(older, own), 'reduced')
  // Everything we offer is there: the full accent.
  assert.equal(bubbleTone({ ...older, features: own }, own), 'accent')
  // Losing only what our server never had doesn't count.
  assert.equal(bubbleTone({ ...older, features: own }, [...own, 'stickers']), 'accent')
  // A security risk outranks lost features: much more discoloured.
  assert.equal(bubbleTone({ ...older, security: { level: 'platform' } }, own), 'muted')
  assert.equal(bubbleTone({ info: older }, own), 'reduced')
})

test('badges: people on other networks, never you, never HFCP people', () => {
  assert.equal(badgeNet(xmppDirect, xmppDirect.members[0], isMe), null)
  assert.equal(badgeNet(xmppDirect, xmppDirect.members[1], isMe), 'xmpp')
  const [me, bob, charlie, dave] = mixedGroup.members
  assert.equal(badgeNet(mixedGroup, me, isMe), null)
  assert.equal(badgeNet(mixedGroup, bob, isMe), null)
  assert.equal(badgeNet(mixedGroup, charlie, isMe), 'xmpp')
  assert.equal(badgeNet(mixedGroup, dave, isMe), 'discord')
  // A bridged person without `bridged.net` takes the chat's only bridge.
  const wa = { tier: 'external', bridges: [{ net: 'whatsapp' }], members: [member('alice'), member('whatsapp/+447700900123', { kind: 'bridged' })] } as any
  assert.equal(badgeNet(wa, wa.members[1], isMe), 'whatsapp')
  // Someone on another HFCP server (paired or not) is on HFCP: no badge.
  const paired = { tier: 'hfcp', security: { level: 'secure' }, members: [member('alice'), member('dave@d.example', { network: 'hfcp', trust: 'paired' })] } as any
  assert.equal(badgeNet(paired, paired.members[1], isMe), null)
  const unverified = { tier: 'hfcp', security: { level: 'platform' }, members: [member('alice'), member('dave@d.example', { network: 'hfcp', trust: 'open' })] } as any
  assert.equal(badgeNet(unverified, unverified.members[1], isMe), null)
  // Even if "you" are somehow listed with a network, never on you.
  const odd = { tier: 'external', members: [member('alice', { network: 'xmpp' })] } as any
  assert.equal(badgeNet(odd, odd.members[0], isMe), null)
  // Only what the server says: no badges in an HFCP chat.
  assert.equal(badgeNet({ tier: 'hfcp', members: [] } as any, member('frank@jabber.org', { network: 'xmpp' }), isMe), null)
})

test('another server’s bridged person gets a badge and counts in the subtitle', () => {
  const c = { type: 'group', tier: 'external', members: [member('alice@home.example'), member('matrix/bob:matrix.org@b.example', { network: 'matrix' })] } as any
  assert.deepEqual(externalPeople(c, isMe).map((x) => x.net), ['matrix'])
  assert.equal(headerSubtitle(c, isMe), '2 people · on Matrix too')
})

test('conversation avatars: the network for a direct chat, a count for a group', () => {
  assert.deepEqual(convAvatarMark(xmppDirect, isMe), { kind: 'net', net: 'xmpp' })
  assert.deepEqual(convAvatarMark(mixedGroup, isMe), { kind: 'count', n: 2 })
  assert.equal(convAvatarMark(household, isMe), null)
  assert.deepEqual(
    externalPeople(mixedGroup, isMe).map((p) => [p.member.addr, p.net]),
    [
      ['xmpp:charlie@jabber.org', 'xmpp'],
      ['discord/1001', 'discord'],
    ],
  )
})

test('glyphs: known networks have their own, anything else the generic one', () => {
  assert.equal(glyphFor('xmpp'), 'xmpp')
  assert.equal(glyphFor('Matrix'), 'matrix')
  assert.equal(glyphFor('discord'), 'discord')
  assert.equal(glyphFor('whatsapp'), 'whatsapp')
  assert.equal(glyphFor('other'), 'generic')
  assert.equal(glyphFor('carrierpigeon'), 'generic')
  assert.equal(glyphFor(null), 'generic')
})

test('subtitles: direct, mixed group, household group', () => {
  assert.equal(headerSubtitle(xmppDirect, isMe), 'on XMPP · frank@jabber.org')
  assert.equal(headerSubtitle(mixedGroup, isMe), '4 people · on Discord and XMPP too')
  assert.equal(headerSubtitle(household, isMe), '3 people')
  // An HFCP direct chat keeps the address.
  assert.equal(headerSubtitle({ type: 'direct', tier: 'hfcp', members: [member('alice'), member('bob')] } as any, isMe), '@bob')
  // A bridged person by their handle there.
  const wa = { type: 'direct', tier: 'external', bridges: [{ net: 'whatsapp', name: 'WhatsApp' }], members: [member('alice'), member('whatsapp/+447700900123', { kind: 'bridged', bridged: { net: 'whatsapp', remote: '+44 7700 900123' } })] } as any
  assert.equal(headerSubtitle(wa, isMe), 'on WhatsApp · +44 7700 900123')
  // Nothing known about the network.
  const bare = { type: 'group', tier: 'external', members: [member('alice'), member('bob')] } as any
  assert.equal(headerSubtitle(bare, isMe), '2 people · on another network too')
  // Three networks; one person.
  assert.equal(joinAnd(['XMPP', 'WhatsApp', 'Discord']), 'XMPP, WhatsApp and Discord')
  assert.equal(headerSubtitle({ type: 'group', tier: 'hfcp', members: [member('alice')] } as any, isMe), '1 person')
})

test('preview prefix: the network, or how many', () => {
  assert.equal(previewPrefix(xmppDirect), 'XMPP · ')
  assert.equal(previewPrefix(mixedGroup), '2 networks · ')
  assert.equal(previewPrefix(household), '')
  assert.equal(previewPrefix({ tier: 'hfcp', security: { level: 'middleman' } } as any), '')
  assert.equal(previewPrefix({ tier: 'external', members: [] } as any), 'Another network · ')
})

test('send button: label and badge', () => {
  assert.equal(sendLabel(xmppDirect), 'Send over XMPP')
  assert.equal(sendGlyph(xmppDirect), 'xmpp')
  assert.equal(sendLabel(mixedGroup), 'Send over Discord and XMPP')
  assert.equal(sendGlyph(mixedGroup), 'generic')
  assert.equal(sendLabel(household), 'Send')
  assert.equal(sendGlyph(household), null)
  assert.equal(sendLabel({ tier: 'external', members: [] } as any), 'Send over another network')
})

test('bots are marked, and not counted as people', () => {
  const bot = member('chores', { kind: 'bot' })
  const direct = { type: 'direct', tier: 'hfcp', federation: 'off', security: { level: 'local' }, members: [member('alice'), bot] } as any
  assert.deepEqual(convAvatarMark(direct, isMe), { kind: 'bot' })
  assert.equal(headerSubtitle(direct, isMe), 'Bot · @chores')
  const group = { ...household, members: [...household.members, bot] }
  assert.equal(convAvatarMark(group, isMe), null)
  assert.match(headerSubtitle(group, isMe), /^3 people, 1 bot/)
})
