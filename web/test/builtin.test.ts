// SPDX-License-Identifier: AGPL-3.0-or-later
// Unit tests for lib/builtin.ts (npm test): built-in bridges (spec §10.10).

import { test } from 'node:test'
import assert from 'node:assert/strict'
import {
  MAX_CATCHUP_EVENTS,
  accountHosts,
  approvalText,
  builtinBadge,
  builtinStateText,
  canLogIn,
  canRestart,
  catchupText,
  homeserverProblem,
  hoursOf,
  isBuiltin,
  loginErrorText,
  matrixId,
  parseCount,
  parseHours,
  secondsOf,
  signedIn,
  verifiedText,
  workerText,
} from '../src/lib/builtin.ts'
import type { BuiltinState } from '../src/lib/types.ts'

const st = (state: BuiltinState['state'], more: Partial<BuiltinState> = {}): BuiltinState => ({
  module: 'matrix',
  account: '@alice:example.org',
  server: 'https://matrix.example.org',
  device: state === 'running' ? 'HFCPABCDEF' : null,
  state,
  verified: false,
  ...more,
})

test('isBuiltin: only bridges with builtin', () => {
  assert.equal(isBuiltin({ builtin: st('running') }), true)
  assert.equal(isBuiltin({}), false)
  assert.equal(isBuiltin(null), false)
})

test('matrixId: @name:server, the @ optional, junk refused', () => {
  assert.equal(matrixId('@alice:example.org'), '@alice:example.org')
  assert.equal(matrixId('  alice:example.org '), '@alice:example.org')
  assert.equal(matrixId('@bob:matrix.example.org:8448'), '@bob:matrix.example.org:8448')
  assert.equal(matrixId(''), '')
  assert.equal(matrixId('alice'), '')
  assert.equal(matrixId('@alice'), '')
  assert.equal(matrixId('@al ice:example.org'), '')
  assert.equal(matrixId('alice@example.org'), '')
  assert.equal(matrixId('@alice:https://example.org'), '')
})

test('homeserverProblem: optional, https only', () => {
  assert.equal(homeserverProblem(''), '')
  assert.equal(homeserverProblem('https://matrix.example.org'), '')
  assert.equal(homeserverProblem('https://matrix.example.org:8448/'), '')
  assert.match(homeserverProblem('http://matrix.example.org'), /https:\/\//)
  assert.match(homeserverProblem('matrix.example.org'), /https:\/\//)
  assert.match(homeserverProblem('https://'), /web address/)
})

test('accountHosts: the ID’s server and the homeserver, once each', () => {
  assert.deepEqual(accountHosts('@alice:example.org'), ['example.org'])
  assert.deepEqual(accountHosts('@alice:Example.org:8448', 'https://matrix.example.org/'), ['example.org', 'matrix.example.org'])
  assert.deepEqual(accountHosts('@alice:example.org', 'https://example.org'), ['example.org'])
  assert.deepEqual(accountHosts('@bob:matrix.org', 'not a url'), ['matrix.org'])
  assert.deepEqual(accountHosts(''), [])
})

test('state sentences: the server’s note wins, else our own words', () => {
  assert.equal(builtinStateText(st('running'), 'Matrix'), 'Connected to Matrix as @alice:example.org. New messages arrive here.')
  assert.equal(builtinStateText(st('logged_out'), 'Matrix'), 'Not logged in to Matrix. Log in with your Matrix password to connect @alice:example.org.')
  assert.equal(builtinStateText(st('logged_out', { account: null }), 'Matrix'), 'Not logged in to Matrix. Log in with your Matrix password to connect your Matrix account.')
  assert.match(builtinStateText(st('off'), 'Matrix'), /admin turned the built-in Matrix bridge off/)
  assert.match(builtinStateText(st('paused'), 'Matrix'), /paused on this server/)
  assert.match(builtinStateText(st('pending'), 'Matrix'), /approve/)
  assert.equal(builtinStateText(st('starting'), 'Matrix'), 'Connecting to Matrix…')
  assert.match(builtinStateText(st('error'), 'Matrix'), /went wrong/)
  // A note, as a sentence.
  assert.equal(builtinStateText(st('error', { note: 'the homeserver answered 502' }), 'Matrix'), 'The homeserver answered 502.')
  assert.equal(builtinStateText(st('logged_out', { note: 'Matrix signed this session out.' }), 'Matrix'), 'Matrix signed this session out.')
})

test('badges: short words and a tone for every state', () => {
  assert.deepEqual(builtinBadge('running'), { text: 'Connected', tone: 'ok' })
  assert.deepEqual(builtinBadge('logged_out'), { text: 'Logged out', tone: 'off' })
  assert.equal(builtinBadge('starting').tone, 'busy')
  assert.equal(builtinBadge('pending').tone, 'wait')
  assert.equal(builtinBadge('paused').tone, 'wait')
  assert.equal(builtinBadge('off').tone, 'off')
  assert.equal(builtinBadge('error').tone, 'bad')
})

test('what a person may do: log in unless off, paused or waiting; log out when signed in', () => {
  for (const s of ['logged_out', 'running', 'starting', 'error'] as const) assert.equal(canLogIn(s), true, s)
  for (const s of ['off', 'paused', 'pending'] as const) assert.equal(canLogIn(s), false, s)
  assert.equal(signedIn(st('running')), true)
  assert.equal(signedIn(st('logged_out')), false)
})

test('verification: nothing while logged out; verified or a warning', () => {
  assert.equal(verifiedText(st('logged_out'), 'Matrix'), null)
  assert.deepEqual(verifiedText(st('running', { verified: true }), 'Matrix'), { text: 'Verified with your other Matrix sessions.', verified: true })
  const v = verifiedText(st('running'), 'Matrix')!
  assert.equal(v.verified, false)
  assert.match(v.text, /recovery key/)
})

test('login errors: the server’s message, else ours by code', () => {
  assert.equal(loginErrorText({ code: 'bridge.login', message: 'Matrix didn’t accept that password' }, 'Matrix'), 'Matrix didn’t accept that password.')
  assert.equal(loginErrorText({ code: 'bridge.login' }, 'Matrix'), 'Matrix didn’t accept that password.')
  assert.equal(loginErrorText({ code: 'bridge.unreachable', message: 'Server error 502' }, 'Matrix'), 'Can’t reach your Matrix server right now.')
  assert.equal(loginErrorText({ code: 'http_500', message: 'http_500' }, 'Matrix'), 'Couldn’t connect to Matrix.')
  assert.equal(loginErrorText(null, 'Matrix'), 'Couldn’t connect to Matrix.')
})

test('approval: names the refused hosts', () => {
  const reaches = [{ host: 'matrix.org', category: 'platforms-e2ee', action: 'refuse' as const, level: 'middleman' as const }, { host: 'matrix-client.matrix.org' }]
  assert.match(approvalText({ reaches }, 'Matrix'), /^Your Matrix account is on matrix\.org, which Chat refuses/)
  assert.match(approvalText({ reaches: [] }, 'Matrix'), /a server Chat refuses/)
})

test('catch-up hours: seconds ↔ hours, 0 to 720, one decimal', () => {
  assert.equal(hoursOf(259200), 72)
  assert.equal(hoursOf(5400), 1.5)
  assert.equal(hoursOf(0), 0)
  assert.equal(hoursOf(-5), 0)
  assert.equal(hoursOf(2592000), 720)
  assert.equal(secondsOf(72), 259200)
  assert.equal(secondsOf(1.5), 5400)
  assert.equal(secondsOf(0), 0)
  assert.equal(secondsOf(900), 2592000) // capped at 720 hours
  assert.equal(secondsOf(Number.NaN), 0)
  assert.equal(parseHours('72'), 72)
  assert.equal(parseHours(' 1.5 '), 1.5)
  assert.equal(parseHours('1,5'), 1.5)
  assert.equal(parseHours('0'), 0)
  assert.equal(parseHours('720'), 720)
  assert.equal(parseHours('721'), null)
  assert.equal(parseHours('-1'), null)
  assert.equal(parseHours(''), null)
  assert.equal(parseHours('3 days'), null)
})

test('catch-up messages: whole numbers 0 to 10000', () => {
  assert.equal(parseCount('1000', MAX_CATCHUP_EVENTS), 1000)
  assert.equal(parseCount('0', MAX_CATCHUP_EVENTS), 0)
  assert.equal(parseCount('10000', MAX_CATCHUP_EVENTS), 10000)
  assert.equal(parseCount('10001', MAX_CATCHUP_EVENTS), null)
  assert.equal(parseCount('2.5', MAX_CATCHUP_EVENTS), null)
  assert.equal(parseCount('', MAX_CATCHUP_EVENTS), null)
})

test('catch-up sentence: off when either is 0', () => {
  assert.equal(catchupText(259200, 1000), 'After a gap, each chat fetches up to 1000 messages from the last 72 hours.')
  assert.equal(catchupText(3600, 1), 'After a gap, each chat fetches up to 1 message from the last 1 hour.')
  assert.match(catchupText(0, 1000), /^Off/)
  assert.match(catchupText(3600, 0), /^Off/)
})

test('worker: a sentence per state; restart only when paused', () => {
  const now = new Date(2026, 11, 15, 15, 0)
  const since = new Date(2026, 11, 15, 9, 5).toISOString()
  assert.equal(workerText({ state: 'running', restarts: 0, since }, now), 'Running since 09:05.')
  assert.equal(workerText({ state: 'running', restarts: 2, since }, now), 'Running since 09:05. It has restarted 2 times.')
  assert.equal(workerText({ state: 'running', restarts: 1, since }, now), 'Running since 09:05. It has restarted once.')
  assert.match(workerText({ state: 'paused', restarts: 5, since, note: 'the worker exited: out of memory' }, now), /^Paused since 09:05 after crashing repeatedly\. The worker exited: out of memory\. Restart/)
  assert.match(workerText({ state: 'idle', restarts: 0, since }, now), /^Idle/)
  assert.match(workerText({ state: 'starting', restarts: 0, since }, now), /^Starting/)
  assert.match(workerText(null, now), /^Not running/)
  assert.equal(canRestart({ state: 'paused', restarts: 5, since }), true)
  assert.equal(canRestart({ state: 'running', restarts: 0, since }), false)
  assert.equal(canRestart(null), false)
})
