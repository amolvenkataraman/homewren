// SPDX-License-Identifier: AGPL-3.0-or-later
import assert from 'node:assert/strict'
import { test } from 'node:test'
import { FRIEND, limitLines, limitStops, limitWords, readCount, sameLimits } from '../src/lib/limits.ts'

test('limits in words', () => {
  assert.deepEqual(limitWords(undefined), [])
  assert.deepEqual(limitLines({}), [])
  assert.deepEqual(limitWords(FRIEND.limits), ['no bots or bridges', '5 new people outside a day', '60 messages an hour outside'])
  assert.deepEqual(limitWords({ calls: 'home', files: 'off', new_per_day: 0, per_hour: 1 }), ['calls on this server only', 'no attachments', 'can’t write first outside', '1 message an hour outside'])
  assert.equal(limitLines({ new_per_day: 0 })[0], 'You can answer people outside this server, but not write to them first.')
})

test('what a rule stops', () => {
  const home = [{ addr: 'bob' }]
  const out = [...home, { addr: 'charlie@b.example', network: 'hfcp' }]
  assert.equal(limitStops(undefined, out), false)
  assert.equal(limitStops('home', home), false)
  assert.equal(limitStops('home', out), true)
  assert.equal(limitStops('home', [{ addr: 'discord/1', bridged: { net: 'discord' } }]), true)
  assert.equal(limitStops('off', home), true)
})

test('counts: empty is no limit, 0 is none', () => {
  assert.deepEqual(readCount(' '), { ok: true })
  assert.deepEqual(readCount('0'), { ok: true, n: 0 })
  for (const bad of ['-1', '1.5', 'ten', '100001']) assert.equal(readCount(bad).ok, false)
  assert.equal(sameLimits({ per_hour: 0 }, {}), false)
  assert.equal(sameLimits({}, { calls: undefined }), true)
})
