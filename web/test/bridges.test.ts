// SPDX-License-Identifier: AGPL-3.0-or-later
// Unit tests for lib/bridges.ts (npm test): one bridge per person (spec §10).

import { test } from 'node:test'
import assert from 'node:assert/strict'
import {
  addrLine,
  addrSegment,
  bridgeLevel,
  bridgeRow,
  bridgeStatus,
  bridgeUserName,
  bridgeUserOf,
  bridgedTarget,
  configNote,
  exampleFor,
  guestAt,
  hintsFor,
  homeserverHost,
  hostsOf,
  isBridgedAddr,
  memberPath,
  openError,
  parseBridged,
  portalAdd,
  refusedHosts,
  relayWarning,
  runCommand,
  stripDomain,
} from '../src/lib/bridges.ts'
import { defaultOption, pickerState, optionLabel, type LookupOption } from '../src/lib/reach.ts'

const label = (n: string) => ({ matrix: 'Matrix', discord: 'Discord', whatsapp: 'WhatsApp' })[n] || n.charAt(0).toUpperCase() + n.slice(1)
const bridge = (net: string, more: Record<string, unknown> = {}) => ({ id: `b_${net}`, net, name: label(net), disabled: false, needs_approval: false, relays_household: false, ...more })

test('parseBridged: `net/…` names a network; other input does not', () => {
  assert.deepEqual(parseBridged('matrix/bob:matrix.org'), { net: 'matrix', text: 'bob:matrix.org' })
  assert.deepEqual(parseBridged('  Matrix/@Bob:matrix.org '), { net: 'matrix', text: '@Bob:matrix.org' })
  assert.deepEqual(parseBridged('discord/80351110224678912'), { net: 'discord', text: '80351110224678912' })
  assert.deepEqual(parseBridged('whatsapp/+15551234567'), { net: 'whatsapp', text: '+15551234567' })
  assert.deepEqual(parseBridged('matrix/'), { net: 'matrix', text: '' })
  // The id may itself hold a `/`.
  assert.deepEqual(parseBridged('irc/libera/#hfcp'), { net: 'irc', text: 'libera/#hfcp' })
  for (const q of ['bob', 'bob@example.com', 'xmpp:bob@jabber.org', '/bob', '*discord/alice', 'my net/x', 'Ünï/x', '']) assert.equal(parseBridged(q), null, q)
})

test('bridgedTarget: only with 1 to 200 characters after the /', () => {
  assert.equal(bridgedTarget('Matrix/bob:matrix.org'), 'matrix/bob:matrix.org')
  assert.equal(bridgedTarget('matrix/'), null)
  assert.equal(bridgedTarget('matrix/   '), null)
  assert.equal(bridgedTarget('x/' + 'a'.repeat(200)), 'x/' + 'a'.repeat(200))
  assert.equal(bridgedTarget('x/' + 'a'.repeat(201)), null)
  assert.equal(bridgedTarget('bob'), null)
})

test('addresses: bridged ones, a bridge’s own user, and how they show', () => {
  assert.ok(isBridgedAddr('matrix/bob:matrix.org'))
  assert.ok(isBridgedAddr('*discord/alice'))
  assert.ok(!isBridgedAddr('alice'))
  assert.ok(!isBridgedAddr('bob@example.com'))
  assert.deepEqual(bridgeUserOf('*discord/alice'), { net: 'discord', owner: 'alice' })
  assert.deepEqual(bridgeUserOf('*discord/alice@home.example', 'home.example'), { net: 'discord', owner: 'alice' })
  assert.equal(bridgeUserOf('discord/80351110224678912'), null)
  assert.equal(stripDomain('matrix/bob:matrix.org@home.example', 'home.example'), 'matrix/bob:matrix.org')
  assert.equal(stripDomain('xmpp/bob@jabber.org', 'home.example'), 'xmpp/bob@jabber.org')
  assert.equal(addrLine('matrix/bob:matrix.org@home.example', 'home.example'), 'matrix/bob:matrix.org')
  assert.equal(addrLine('alice'), '@alice')
  assert.equal(addrLine('xmpp:charlie@jabber.org'), '@charlie@jabber.org')
})

test('another server’s bridged person: shown whole, found by address, never one of ours (§12.8)', () => {
  const bob = { addr: 'matrix/bob:matrix.org@home.example', display_name: 'Bob', network: 'matrix' }
  const charlie = { addr: 'matrix/charlie:matrix.org@b.example', kind: 'bridged', bridged: { net: 'matrix', remote: '@charlie:matrix.org' } } as any
  const all = [{ addr: 'alice@b.example' }, bob, charlie]
  assert.equal(addrLine(bob.addr, 'b.example'), 'matrix/bob:matrix.org@home.example')
  assert.equal(memberPath('c_1', bob.addr), '/conversations/c_1/members/matrix%2Fbob%3Amatrix.org%40home.example')
  assert.equal(guestAt(' Matrix/bob:matrix.org@home.example', all, 'b.example'), bob)
  // My own bridge may still find the same person, and anyone nobody shares a chat with.
  assert.equal(guestAt('matrix/bob:matrix.org', all, 'b.example'), undefined)
  assert.equal(guestAt('matrix/dave:matrix.org@home.example', all, 'b.example'), undefined)
  assert.equal(guestAt(charlie.addr, all, 'b.example'), undefined)
  assert.equal(guestAt('alice@b.example', all, 'b.example'), undefined)
})

test('an address in a URL path is one percent-encoded segment (§3.2)', () => {
  assert.equal(addrSegment('matrix/bob:matrix.org'), 'matrix%2Fbob%3Amatrix.org')
  assert.equal(addrSegment('whatsapp/+15551234567'), 'whatsapp%2F%2B15551234567')
  assert.equal(addrSegment('*discord/alice'), '%2Adiscord%2Falice')
  assert.equal(addrSegment('bob@example.com'), 'bob%40example.com')
  assert.equal(addrSegment('alice'), 'alice')
  assert.equal(memberPath('c_1', 'matrix/bob:matrix.org'), '/conversations/c_1/members/matrix%2Fbob%3Amatrix.org')
  // Every segment decodes back to the address, so the server sees exactly one.
  for (const a of ['matrix/bob:matrix.org', 'irc/libera/#hfcp', '*discord/alice', 'tel/+1 555 0100']) {
    const seg = addrSegment(a)
    assert.ok(!seg.includes('/'), seg)
    assert.equal(decodeURIComponent(seg), a)
  }
})

test('a bridge’s own user is named by whose bridge it is', () => {
  assert.equal(bridgeUserName('*discord/alice', 'alice', 'Discord'), 'Your Discord bridge')
  assert.equal(bridgeUserName('*discord/alice@home.example', 'alice', 'Discord', undefined, 'home.example'), 'Your Discord bridge')
  assert.equal(bridgeUserName('*matrix/dave', 'alice', 'Matrix', 'Dave'), 'Dave’s Matrix bridge')
  assert.equal(bridgeUserName('*matrix/dave', 'alice', 'Matrix'), 'Dave’s Matrix bridge')
  assert.equal(bridgeUserName('matrix/bob:matrix.org', 'alice', 'Matrix'), null)
})

test('hints: my bridges with the field empty, narrowed by a network’s name', () => {
  const mine = [bridge('matrix'), bridge('discord', { needs_approval: true }), bridge('whatsapp', { deleted: true })]
  const all = hintsFor('', mine, label)
  assert.deepEqual(
    all.map((h) => [h.prefix, h.example, h.status]),
    [
      ['matrix/', 'matrix/name:server', 'active'],
      ['discord/', 'discord/user or channel ID', 'approval'],
    ],
  )
  assert.deepEqual(hintsFor('disc', mine, label).map((h) => h.net), ['discord'])
  assert.deepEqual(hintsFor('Matrix', mine, label).map((h) => h.net), ['matrix'])
  assert.deepEqual(hintsFor('matrix/', mine, label).map((h) => h.net), ['matrix'])
  // Once there's something after the /, or a name that isn't a network, nothing.
  assert.deepEqual(hintsFor('matrix/bob', mine, label), [])
  assert.deepEqual(hintsFor('bob', mine, label), [])
  assert.deepEqual(hintsFor('d', mine, label), [])
  assert.deepEqual(hintsFor('', [], label), [])
  assert.equal(exampleFor('whatsapp'), '+number')
  assert.equal(exampleFor('signal'), '+number')
  assert.equal(exampleFor('zork'), 'ID')
})

test('lookup: the one option for `net/…` becomes one row', () => {
  const ok: LookupOption = {
    network: 'matrix',
    addr: 'matrix/bob:matrix.org',
    trust: 'bridge',
    level: 'middleman',
    available: true,
    preferred: true,
    why: 'Through your Matrix bridge.',
    bridge: { id: 'b_1', name: 'Matrix', net: 'matrix', user: '*matrix/alice', level: 'middleman' },
  }
  const r = bridgeRow(ok, label)
  assert.equal(r.label, 'Matrix')
  assert.equal(r.addr, 'matrix/bob:matrix.org')
  assert.equal(r.line, 'Through your Matrix bridge.')
  assert.equal(r.level, 'middleman')
  assert.ok(r.available && !r.settings)
  assert.equal(optionLabel(ok), 'Matrix · your bridge')
  assert.equal(defaultOption([ok]), ok)
  assert.equal(pickerState({ addr: ok.addr, options: [ok] }, false), 'single')

  const red = bridgeRow({ ...ok, network: 'discord', addr: 'discord/80351110224678912', level: 'compromised', why: undefined, bridge: undefined }, label)
  assert.equal(red.line, 'Through your Discord bridge.')
  assert.equal(red.level, 'compromised')

  const none = bridgeRow({ network: 'whatsapp', addr: 'whatsapp/+15551234567', trust: 'bridge', level: 'compromised', available: false, code: 'bridge.none' }, label)
  assert.ok(!none.available && none.settings)
  assert.match(none.line, /haven’t connected WhatsApp.*Settings › Bridges/)
  const pending = bridgeRow({ ...ok, available: false, code: 'bridge.pending', why: undefined }, label)
  assert.match(pending.line, /waiting for an admin/)
  assert.ok(pending.settings)
  const denied = bridgeRow({ ...ok, available: false, code: 'reach.denied', why: 'your account can only talk to people here' }, label)
  assert.equal(denied.line, 'Your account can only talk to people here.')
  // The server's wording for its own codes is replaced by ours, the same on every app.
  assert.equal(bridgeRow({ ...ok, available: false, code: 'bridge.none', why: 'You have no bridge for matrix. Set one up first.' }, label).line, 'You haven’t connected Matrix. Add a Matrix bridge in Settings › Bridges.')
  assert.equal(bridgeRow({ ...ok, why: 'Through your Matrix bridge: messages leave HFCP for matrix.' }, label).line, 'Through your Matrix bridge.')
  assert.ok(!denied.settings)
  // An unknown level fails to "another network", never to secure.
  assert.equal(bridgeRow({ ...ok, level: 'weird' }, label).level, 'platform')
})

test('opening errors: the server’s message, Retry where waiting helps', () => {
  const e = (status: number, code: string, message = '') => openError({ status, code, message }, 'Discord')
  assert.deepEqual(e(404, 'bridge.not_found', 'No Discord user or channel 123.'), { message: 'No Discord user or channel 123.', retry: false, settings: false })
  // The bridge's words, as a sentence; the server's own codes in ours.
  assert.equal(e(403, 'bridge.not_allowed', 'that user shares no server with the bot').message, 'That user shares no server with the bot.')
  assert.equal(e(404, 'bridge.none', 'you have no bridge for discord: set one up in your account’s bridges first').message, 'You haven’t connected Discord. Add a Discord bridge in Settings › Bridges.')
  assert.equal(e(503, 'bridge.offline', 'your Discord bridge didn’t answer').message, 'Your Discord bridge didn’t answer. Is it running?')
  assert.ok(e(503, 'bridge.offline').retry)
  assert.match(e(503, 'bridge.offline').message, /didn’t answer/)
  assert.ok(e(502, 'bridge.unreachable').retry)
  assert.ok(e(404, 'bridge.none').settings)
  assert.ok(e(403, 'bridge.pending').settings)
  assert.match(e(403, 'bridge.not_allowed').message, /doesn’t allow/)
  assert.match(e(400, 'bad_request').message, /Check the address/)
  assert.ok(!e(403, 'reach.denied').retry)
  assert.ok(e(0, 'timeout').retry)
  assert.ok(e(0, 'network', 'Can’t reach the server.').retry)
  // A bare status text isn't shown as the message.
  assert.match(e(500, 'http_500', 'Server error 500').message, /Couldn’t open/)
})

test('status and lock of my bridges', () => {
  assert.equal(bridgeStatus({ disabled: false, needs_approval: false }), 'active')
  assert.equal(bridgeStatus({ disabled: false, needs_approval: true }), 'approval')
  assert.equal(bridgeStatus({ disabled: true, needs_approval: false }), 'disabled')
  assert.equal(bridgeStatus({ disabled: true, needs_approval: false, deleted: true }), 'deleted')
  const discord = [{ host: 'discord.com', category: 'platforms', action: 'refuse' as const, level: 'compromised' as const }, { host: 'gateway.discord.gg' }]
  assert.equal(bridgeLevel({ federated: false, reaches: discord }), 'compromised')
  assert.deepEqual(refusedHosts(discord).map((r) => r.host), ['discord.com'])
  const mx = [{ host: 'matrix.org', category: 'platforms-e2ee', action: 'refuse' as const, level: 'middleman' as const }]
  // A federated network fails closed until a chat says it's encrypted; a centralised e2ee one is amber.
  assert.equal(bridgeLevel({ federated: true, reaches: mx }), 'compromised')
  assert.equal(bridgeLevel({ federated: false, reaches: [{ ...mx[0], host: 'signal.org' }] }), 'middleman')
  assert.equal(bridgeLevel({ federated: true, reaches: [{ host: 'matrix.home.example' }] }), 'platform')
  assert.equal(bridgeLevel({ federated: false, reaches: [{ host: 'b.tail1.ts.net', action: 'warn', level: 'middleman' }] }), 'middleman')
  assert.equal(bridgeLevel({ level: 'middleman', reaches: discord }), 'middleman')
})

test('Add bridge helpers: hosts, homeserver, run command', () => {
  assert.deepEqual(hostsOf('discord.com, Gateway.discord.gg\ndiscord.com'), ['discord.com', 'gateway.discord.gg'])
  assert.equal(homeserverHost('https://Matrix.Example.org:8448/_matrix'), 'matrix.example.org')
  assert.equal(homeserverHost('matrix.home.example'), 'matrix.home.example')
  assert.equal(homeserverHost('[::1]:8008'), '[::1]')
  assert.match(runCommand('discord', 'https://chat.home.example/v1', 'hfcp_bridge_x'), /^HOMEWREN_BRIDGE_TOKEN=hfcp_bridge_x DISCORD_BOT_TOKEN=… \.\/homewren-discord -config discord-bridge\.json$/)
  assert.equal(configNote('discord', 'https://chat.home.example/v1'), 'In discord-bridge.json, set "hfcp_url": "https://chat.home.example/v1".')
  assert.equal(configNote('matrix', 'https://chat.home.example/v1'), '')
  assert.match(runCommand('matrix', 'https://chat.home.example/v1', 'hfcp_bridge_x'), /HCPM_HCP_API=https:\/\/chat\.home\.example\/v1 HCPM_HCP_TOKEN=hfcp_bridge_x .*hcp-matrix run/)
  assert.match(runCommand('signal', 'https://chat.home.example/v1', 'hfcp_bridge_x'), /HOMEWREN_URL=.* HOMEWREN_BRIDGE_TOKEN=hfcp_bridge_x/)
})

test('household members in a portal: owner only, when the bridge relays them (§10.6)', () => {
  const same = (a: string, b: string) => a === b
  const conv = (bridges: { id?: string; net: string }[], owner = 'alice', type: 'group' | 'direct' = 'group') => ({
    type,
    bridges,
    members: [
      { addr: 'alice', display_name: 'Alice', role: owner === 'alice' ? 'owner' : 'member', read_n: 0 },
      { addr: 'discord/1001', display_name: 'Dave', role: 'member', read_n: 0, kind: 'bridged' },
    ],
  }) as any
  const relaying = [bridge('discord', { relays_household: true })]
  assert.equal(portalAdd(conv([]), 'alice', [], same), 'not-portal')
  assert.equal(portalAdd(conv([{ id: 'b_discord', net: 'discord' }]), 'alice', relaying, same), 'ok')
  assert.equal(portalAdd(conv([{ id: 'b_discord', net: 'discord' }]), 'alice', [bridge('discord')], same), 'no-relay')
  assert.equal(portalAdd(conv([{ id: 'b_discord', net: 'discord' }], 'charlie'), 'alice', relaying, same), 'not-owner')
  assert.equal(portalAdd(conv([{ id: 'b_discord', net: 'discord' }]), 'bob', relaying, same), 'not-owner')
  assert.equal(portalAdd(conv([{ id: 'b_discord', net: 'discord' }], 'alice', 'direct'), 'alice', relaying, same), 'not-owner')
  // Someone else's bridge (another id) doesn't count as mine.
  assert.equal(portalAdd(conv([{ id: 'b_other', net: 'discord' }]), 'alice', relaying, same), 'no-relay')
  assert.equal(relayWarning('Discord'), 'Their messages will go to Discord through your bridge, labelled with their name.')
})
