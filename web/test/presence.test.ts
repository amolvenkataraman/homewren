// SPDX-License-Identifier: AGPL-3.0-or-later
// Unit tests for lib/presence.ts (npm test): presence (spec §6.12), status,
// activity, people lists and bridges' people.

import { test } from 'node:test'
import assert from 'node:assert/strict'
import {
  Activity,
  IDLE_AFTER,
  applyPresenceEvent,
  applySnapshot,
  bridgePeople,
  dndOn,
  emptyPresence,
  fmtUntil,
  hasPresence,
  isBridgedPerson,
  asLevel,
  shareNote,
  isListablePerson,
  mayNotify,
  myShown,
  nextMorning,
  peopleOnly,
  presenceLabel,
  presenceOf,
  stateText,
  untilChoices,
  type SelfPresence,
} from '../src/lib/presence.ts'
import type { Conversation } from '../src/lib/types.ts'

const D = 'home.example'
const ME = 'alice'

function snap() {
  return applySnapshot(
    emptyPresence(),
    {
      people: [
        { addr: 'bob', state: 'online' },
        { addr: 'charlie@home.example', state: 'online', mobile: true },
        { addr: 'dave', state: 'idle' },
        { addr: 'erin', state: 'dnd' },
        { addr: '*discord/alice', state: 'online' },
      ],
      me: { addr: 'alice', state: 'online', status: 'auto', until: null },
    },
    D,
  )
}

test('snapshot: people by bare address, unlisted people offline, me kept apart', () => {
  const m = snap()
  assert.equal(m.loaded, true)
  assert.deepEqual(presenceOf(m, { addr: 'bob' }, ME, D), { state: 'online' })
  assert.deepEqual(presenceOf(m, { addr: 'charlie' }, ME, D), { state: 'online', mobile: true })
  assert.deepEqual(presenceOf(m, { addr: 'Dave@home.example' }, ME, D), { state: 'idle' })
  assert.deepEqual(presenceOf(m, { addr: 'erin' }, ME, D), { state: 'dnd' })
  assert.deepEqual(presenceOf(m, { addr: 'frank' }, ME, D), { state: 'offline' })
  assert.equal(m.me?.status, 'auto')
  assert.equal(m.people.has('alice'), false)
})

test('snapshot replaces everything known', () => {
  const m = applySnapshot(snap(), { people: [{ addr: 'frank', state: 'online' }] }, D)
  assert.deepEqual(presenceOf(m, { addr: 'bob' }, ME, D), { state: 'offline' })
  assert.deepEqual(presenceOf(m, { addr: 'frank' }, ME, D), { state: 'online' })
  // No `me` in it: mine stays.
  assert.equal(m.me?.addr, 'alice')
})

test('before any snapshot nobody shows, not even offline', () => {
  const m = emptyPresence()
  assert.equal(presenceOf(m, { addr: 'bob' }, ME, D), null)
  const m2 = applyPresenceEvent(m, { addr: 'bob', state: 'online' }, ME, D)
  assert.deepEqual(presenceOf(m2, { addr: 'bob' }, ME, D), { state: 'online' })
})

test('events: change, go offline, mobile only with online, junk ignored', () => {
  let m = snap()
  m = applyPresenceEvent(m, { addr: 'bob', state: 'idle' }, ME, D)
  assert.deepEqual(presenceOf(m, { addr: 'bob' }, ME, D), { state: 'idle' })
  m = applyPresenceEvent(m, { addr: 'charlie', state: 'offline' }, ME, D)
  assert.deepEqual(presenceOf(m, { addr: 'charlie' }, ME, D), { state: 'offline' })
  m = applyPresenceEvent(m, { addr: 'dave', state: 'dnd', mobile: true }, ME, D)
  assert.deepEqual(presenceOf(m, { addr: 'dave' }, ME, D), { state: 'dnd' })
  const same = applyPresenceEvent(m, { addr: 'bob', state: 'sleeping' }, ME, D)
  assert.equal(same, m)
  assert.equal(applyPresenceEvent(m, { state: 'online' }, ME, D), m)
})

test('events about me update my status and until', () => {
  const m = applyPresenceEvent(snap(), { addr: 'alice@home.example', state: 'dnd', status: 'dnd', until: '2026-12-15T14:30:00Z' }, ME, D)
  assert.deepEqual(m.me, { addr: 'alice@home.example', state: 'dnd', status: 'dnd', until: '2026-12-15T14:30:00Z' })
  assert.equal(m.people.has('alice'), false)
  assert.deepEqual(presenceOf(m, { addr: 'alice' }, ME, D), { state: 'dnd' })
})

test('my own avatar: what I chose wins; invisible is a hollow ring with its own words', () => {
  const me = (status: SelfPresence['status'], state: SelfPresence['state'] = 'online', mobile?: boolean): SelfPresence => ({ addr: ME, status, state, until: null, mobile })
  assert.deepEqual(myShown(me('invisible')), { state: 'offline', invisible: true })
  assert.equal(stateText(myShown(me('invisible'))), 'Invisible')
  assert.deepEqual(myShown(me('dnd')), { state: 'dnd' })
  assert.deepEqual(myShown(me('idle')), { state: 'idle' })
  assert.deepEqual(myShown(me('auto', 'idle')), { state: 'idle', mobile: undefined })
  assert.deepEqual(myShown(me('auto', 'online', true)), { state: 'online', mobile: true })
  // I'm using this app, so never "offline" to myself.
  assert.equal(myShown(me('auto', 'offline')).state, 'online')
})

test('who has presence: people on this server and my own bridges are always known', () => {
  const has = (addr: string, extra: { kind?: string; network?: string } = {}) => hasPresence({ addr, ...extra }, ME, D)
  assert.equal(has('bob'), true)
  assert.equal(has('bob@home.example'), true)
  assert.equal(has('bob', { kind: 'person' }), true)
  assert.equal(has('helper', { kind: 'bot' }), false)
  assert.equal(has('discord/123', { kind: 'bridged' }), false)
  assert.equal(has('discord/123'), false) // a bridged person, even without a kind
  assert.equal(has('*discord/alice'), true) // my own bridge
  assert.equal(has('*discord/bob'), false) // someone else's
  assert.equal(has('carol@other.example'), false)
  assert.equal(has('xmpp:carol@jabber.example'), false)
  assert.equal(has('carol', { network: 'xmpp' }), false)
  const m = snap()
  assert.equal(presenceOf(m, { addr: 'helper', kind: 'bot' }, ME, D), null)
  assert.deepEqual(presenceOf(m, { addr: '*discord/alice' }, ME, D), { state: 'online' })
  assert.deepEqual(presenceOf(m, { addr: '*matrix/alice' }, ME, D), { state: 'offline' })
})

test('bridged people: shown only while their bridge reports a state, never offline', () => {
  assert.equal(isBridgedPerson({ addr: 'matrix/bob:example.org' }, D), true)
  assert.equal(isBridgedPerson({ addr: 'matrix/bob:example.org@home.example' }, D), true)
  assert.equal(isBridgedPerson({ addr: 'odd', kind: 'bridged' }, D), true)
  assert.equal(isBridgedPerson({ addr: '*matrix/alice' }, D), false) // a bridge's own user
  assert.equal(isBridgedPerson({ addr: 'bob' }, D), false)
  assert.equal(isBridgedPerson({ addr: 'xmpp:carol@jabber.example' }, D), false)
  // Unknown: nothing, before and after a snapshot.
  assert.equal(presenceOf(emptyPresence(), { addr: 'matrix/bob:example.org', kind: 'bridged' }, ME, D), null)
  let m = applySnapshot(emptyPresence(), { people: [{ addr: 'matrix/bob:example.org', state: 'online' }, { addr: 'discord/123', state: 'idle' }] }, D)
  assert.deepEqual(presenceOf(m, { addr: 'matrix/bob:example.org', kind: 'bridged' }, ME, D), { state: 'online' })
  assert.deepEqual(presenceOf(m, { addr: 'Matrix/Bob:example.org@home.example' }, ME, D), { state: 'online' })
  assert.deepEqual(presenceOf(m, { addr: 'discord/123' }, ME, D), { state: 'idle' })
  assert.equal(presenceOf(m, { addr: 'matrix/charlie:example.org', kind: 'bridged' }, ME, D), null)
  // Events: mobile only with online; offline (or expired) means unknown again, not offline.
  m = applyPresenceEvent(m, { addr: 'matrix/dave:example.org', state: 'online', mobile: true }, ME, D)
  assert.deepEqual(presenceOf(m, { addr: 'matrix/dave:example.org' }, ME, D), { state: 'online', mobile: true })
  m = applyPresenceEvent(m, { addr: 'matrix/bob:example.org', state: 'offline' }, ME, D)
  assert.equal(presenceOf(m, { addr: 'matrix/bob:example.org', kind: 'bridged' }, ME, D), null)
})

test('labels: name plus state, just the name without presence', () => {
  assert.equal(presenceLabel('Bob', { state: 'online' }), 'Bob, online')
  assert.equal(presenceLabel('Bob', { state: 'online', mobile: true }), 'Bob, online on phone')
  assert.equal(presenceLabel('Bob', { state: 'idle' }), 'Bob, away')
  assert.equal(presenceLabel('Bob', { state: 'dnd' }), 'Bob, do not disturb')
  assert.equal(presenceLabel('Bob', { state: 'offline' }), 'Bob, offline')
  assert.equal(presenceLabel('Bob', null), 'Bob')
})

test('expiry choices: 30 min, 1 h, 8 h, next 08:00, until I change it', () => {
  const now = new Date(2026, 11, 15, 14, 10) // local time
  const c = untilChoices(now)
  assert.deepEqual(
    c.map((x) => x.key),
    ['30m', '1h', '8h', 'morning', 'forever'],
  )
  assert.equal(c[0].until!.getTime() - now.getTime(), 30 * 60_000)
  assert.equal(c[1].until!.getTime() - now.getTime(), 60 * 60_000)
  assert.equal(c[2].until!.getTime() - now.getTime(), 8 * 60 * 60_000)
  assert.deepEqual(c[3].until, new Date(2026, 11, 16, 8, 0))
  assert.equal(c[3].label, 'Until tomorrow, 8:00')
  assert.equal(c[4].until, null)
  // Before 08:00 the next morning is today, and the label says so.
  const early = untilChoices(new Date(2026, 11, 15, 2, 0))
  assert.deepEqual(early[3].until, new Date(2026, 11, 15, 8, 0))
  assert.equal(early[3].label, 'Until 8:00 this morning')
  // Exactly 08:00: the next one.
  assert.deepEqual(nextMorning(new Date(2026, 11, 15, 8, 0)), new Date(2026, 11, 16, 8, 0))
  // Month end.
  assert.deepEqual(nextMorning(new Date(2026, 11, 31, 22, 0)), new Date(2027, 0, 1, 8, 0))
})

test('until text under my name', () => {
  const now = new Date(2026, 11, 15, 9, 0)
  assert.equal(fmtUntil(new Date(2026, 11, 15, 14, 30).toISOString(), now), 'until 14:30')
  assert.equal(fmtUntil(new Date(2026, 11, 16, 8, 0).toISOString(), now), 'until tomorrow 08:00')
  assert.match(fmtUntil(new Date(2026, 11, 18, 8, 0).toISOString(), now), /^until \S+ 08:00$/)
  assert.equal(fmtUntil(null, now), '')
  assert.equal(fmtUntil('nonsense', now), '')
})

test('activity: idle after 10 minutes without input, inactive when hidden, back on input or visible', () => {
  const sent: boolean[] = []
  const a = new Activity((on) => sent.push(on), 0, true)
  assert.equal(a.active, true)
  a.tick(IDLE_AFTER - 1)
  assert.deepEqual(sent, [])
  a.input(5 * 60_000)
  a.tick(5 * 60_000 + IDLE_AFTER - 1)
  assert.deepEqual(sent, [], 'input restarts the 10 minutes')
  a.tick(5 * 60_000 + IDLE_AFTER)
  assert.deepEqual(sent, [false])
  a.tick(5 * 60_000 + IDLE_AFTER + 30_000)
  assert.deepEqual(sent, [false], 'only transitions are reported')
  a.input(20 * 60_000)
  assert.deepEqual(sent, [false, true])
  a.input(20 * 60_000 + 1)
  assert.deepEqual(sent, [false, true])
  a.visibility(false, 21 * 60_000)
  assert.deepEqual(sent, [false, true, false])
  a.input(21 * 60_000 + 5) // input while hidden doesn't count
  assert.deepEqual(sent, [false, true, false])
  a.visibility(true, 22 * 60_000)
  assert.deepEqual(sent, [false, true, false, true])
  // Starting hidden: inactive.
  assert.equal(new Activity(() => {}, 0, false).active, false)
})

test('do not disturb suppresses notifications, chosen or said by a device', () => {
  const me = (status: SelfPresence['status'], state: SelfPresence['state']): SelfPresence => ({ addr: ME, status, state, until: null })
  const base = { enabled: true, ready: true, front: false }
  assert.equal(mayNotify({ ...base, me: me('auto', 'online') }), true)
  assert.equal(mayNotify({ ...base, me: null }), true)
  assert.equal(mayNotify({ ...base, me: me('dnd', 'dnd') }), false)
  assert.equal(mayNotify({ ...base, me: me('auto', 'dnd') }), false)
  assert.equal(mayNotify({ ...base, me: me('idle', 'idle') }), true)
  assert.equal(mayNotify({ ...base, front: true, me: null }), false)
  assert.equal(mayNotify({ ...base, enabled: false, me: null }), false)
  assert.equal(dndOn(me('invisible', 'offline')), false)
})

test('people lists: never bridges or bridged people; bots stay', () => {
  const list = [
    { addr: 'bob' },
    { addr: 'helper', kind: 'bot' as const },
    { addr: '*discord/alice' },
    { addr: '*matrix/bob' },
    { addr: 'discord/1234', kind: 'bridged' as const },
    { addr: 'matrix/@x:example.org' },
    { addr: 'carol@other.example' },
    { addr: 'odd', kind: 'bridged' as const },
  ]
  assert.deepEqual(
    peopleOnly(list).map((u) => u.addr),
    ['bob', 'helper', 'carol@other.example'],
  )
  assert.equal(isListablePerson({ addr: 'dave', kind: 'person' }), true)
})

test('bridge people: bridged members of my direct portals on that network, once each, by name', () => {
  const conv = (id: string, type: 'direct' | 'group', members: object[]) => ({ id, type, members }) as unknown as Conversation
  const convs = [
    conv('c_1', 'direct', [
      { addr: 'alice', role: 'owner' },
      { addr: 'discord/222', display_name: 'Zed', kind: 'bridged', bridged: { net: 'discord', remote: '222' } },
    ]),
    conv('c_2', 'direct', [
      { addr: 'alice' },
      { addr: 'discord/111', display_name: 'Ann', kind: 'bridged', bridged: { net: 'discord', remote: '111' }, avatar_url: '/m/1' },
    ]),
    conv('c_3', 'group', [{ addr: 'alice' }, { addr: 'discord/333', display_name: 'Grouped', kind: 'bridged', bridged: { net: 'discord', remote: '333' } }]),
    conv('c_4', 'direct', [{ addr: 'alice' }, { addr: 'matrix/@m:x.org', display_name: 'Matt', kind: 'bridged', bridged: { net: 'matrix', remote: '@m:x.org' } }]),
    conv('c_5', 'direct', [{ addr: 'alice' }, { addr: 'bob' }]),
    conv('c_6', 'direct', [{ addr: 'alice' }, { addr: 'discord/111', display_name: 'Ann again', kind: 'bridged', bridged: { net: 'discord', remote: '111' } }]),
  ]
  assert.deepEqual(bridgePeople(convs, { net: 'discord' }), [
    { addr: 'discord/111', name: 'Ann', remote: '111', conv: 'c_2', avatar_url: '/m/1' },
    { addr: 'discord/222', name: 'Zed', remote: '222', conv: 'c_1', avatar_url: undefined },
  ])
  assert.deepEqual(
    bridgePeople(convs, { net: 'matrix' }).map((p) => p.name),
    ['Matt'],
  )
  assert.deepEqual(bridgePeople(convs, { net: 'telegram' }), [])
})

test('people on other HFCP servers: only what their server reported; XMPP contacts nothing', () => {
  const m = applyPresenceEvent(snap(), { addr: 'bob@b.example', state: 'dnd' }, ME, D)
  assert.deepEqual(presenceOf(m, { addr: 'bob@b.example', network: 'hfcp' }, ME, D), { state: 'dnd' })
  assert.deepEqual(presenceOf(m, { addr: 'bob@b.example' }, ME, D), { state: 'dnd' })
  assert.equal(presenceOf(m, { addr: 'bob@b.example', network: 'xmpp' }, ME, D), null)
  assert.equal(presenceOf(m, { addr: 'xmpp:bob@b.example' }, ME, D), null)
  assert.equal(presenceOf(m, { addr: 'erin@b.example', network: 'hfcp' }, ME, D), null)
  assert.equal(presenceOf(m, { addr: 'matrix/bob:matrix.org@b.example', network: 'matrix' }, ME, D), null)
  const off = applyPresenceEvent(m, { addr: 'bob@b.example', state: 'offline' }, ME, D)
  assert.equal(presenceOf(off, { addr: 'bob@b.example', network: 'hfcp' }, ME, D), null)
})

test('status sharing: where it shows, why not, and an unknown lock reads as red', () => {
  assert.equal(shareNote({ kind: 'bridge', name: 'Matrix', level: 'platform', shared: true }), 'Shown on your account there.')
  assert.equal(shareNote({ kind: 'hfcp', name: 'b.example', level: 'secure', shared: true }), 'Shown to people there you have a chat with.')
  assert.equal(shareNote({ kind: 'bridge', name: 'Discord', level: 'compromised', shared: false, why: 'Its lock is amber or red.' }), 'Not shown. Its lock is amber or red.')
  assert.equal(asLevel('platform'), 'platform')
  assert.equal(asLevel('mauve'), 'compromised')
})
