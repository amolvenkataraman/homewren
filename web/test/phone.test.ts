// SPDX-License-Identifier: AGPL-3.0-or-later
import { test } from 'node:test'
import assert from 'node:assert/strict'
import { costText, failure, isEmergency, lineNote, looksLikePhone, numberOf, parsePhone, prettyPhone, remoteText, sumUsage, transferTargets, transferText, transferredText } from '../src/lib/phone.ts'
import type { Call, Line } from '../src/lib/types.ts'

const call = (x: Partial<Call>): Call =>
  ({ id: 'k_1', conv: 'c_1', kind: 'audio', by: 'tel/+14155550123', state: 'active', started_at: '', answered_at: null, ended_at: null, participants: [], end_reason: null, line: { id: 'b_1/us', label: '+1 415 555 0100' }, remote: { addr: 'tel/+14155550123', state: 'answered' }, ...x }) as Call
const name = (a: string) => a.charAt(0).toUpperCase() + a.slice(1)
const line = (x: Partial<Line> = {}): Line => ({ id: 'b_1/us', net: 'tel', label: '+1 415 555 0100', owner: 'alice', own: true, available: true, people: [{ addr: 'bob', since: '' }], ...x }) as Line

test('a number pasted from a link, a contact list or a web page', () => {
  const same = ['tel:+1-416-555-0101', '\u202a+1 416 555 0101\u202c', '416\u2011555\u20110101', '\u00a0416\u00a0555\u00a00101', '\u2068(416) 555-0101\u2069', '416/555-0101']
  for (const n of same) assert.equal(parsePhone(n), '+14165550101', JSON.stringify(n))
  for (const n of ['tel:911', '\u202a911\u202c', '9\u20111\u20111']) assert.ok(isEmergency(n), JSON.stringify(n))
})

test('numbers as people type them', () => {
  for (const q of ['4155550123', '(415) 555-0123', '1 415 555 0123', '+1 415.555.0123', '+14155550123']) assert.equal(parsePhone(q), '+14155550123', q)
  assert.equal(parsePhone('604-555-0142'), '+16045550142')
  assert.equal(parsePhone('+44 20 7946 0123'), '+442079460123')
  assert.equal(parsePhone('011 44 20 7946 0123'), '+442079460123')
  for (const q of ['', 'bob', '555-0123', '415555012', '115 555 0123', 'matrix/415', 'bob4155550123', '+1 415 055 0123']) assert.equal(parsePhone(q), null, q)
  assert.equal(looksLikePhone('415'), true)
  assert.equal(looksLikePhone('alice'), false)
  assert.equal(prettyPhone('+14155550123'), '+1 415 555 0123')
  assert.equal(prettyPhone('+442079460123'), '+442079460123')
  assert.equal(numberOf('tel/+14155550123'), '+14155550123')
  assert.equal(numberOf('alice'), null)
})

test('emergency numbers are never phone numbers to call', () => {
  for (const q of ['911', '9-1-1', '1911', '+1 911', '112', '999', '933']) {
    assert.equal(isEmergency(q), true, q)
    assert.equal(parsePhone(q), null, q)
  }
  assert.equal(isEmergency('4155550911'), false)
})

test('the far side in words', () => {
  assert.equal(remoteText(call({ remote: { addr: '', state: 'ringing' } })), 'Ringing…')
  assert.equal(failure(call({ remote: { addr: '', state: 'busy' } })), 'Busy.')
  assert.equal(failure(call({ remote: { addr: '', state: 'failed', reason: 'This number isn’t in service.' } })), 'This number isn’t in service.')
  assert.equal(failure(call({})), null)
})

test('who a call can go to', () => {
  assert.deepEqual(transferTargets(call({}), [line()]), ['bob'])
  assert.deepEqual(transferTargets(call({ state: 'ringing' }), [line()]), [])
  assert.deepEqual(transferTargets(call({ transfer: { to: 'bob', call: 'k_2', mode: 'ask', state: 'talking' } }), [line()]), [])
  assert.deepEqual(transferTargets(call({ transfer: { to: 'bob', call: 'k_2', mode: 'ask', state: 'declined' } }), [line()]), ['bob'])
  const bobs = [line({ own: false, people: undefined })]
  assert.deepEqual(transferTargets(call({}), bobs), [])
  assert.deepEqual(transferTargets(call({ transferred_from: { by: 'alice', call: 'k_1', mode: 'now', state: 'done' } }), bobs), ['alice'])
  assert.deepEqual(transferTargets(call({ transferred_from: { by: 'alice', call: 'k_1', mode: 'ask', state: 'asking' } }), bobs), [])
  // Back with its owner: she can pass it on again.
  assert.deepEqual(transferTargets(call({ transferred_from: { by: 'alice', call: 'k_2', mode: 'now', state: 'done', returned: true } }), [line()]), ['bob'])
  assert.deepEqual(transferTargets(call({ line: undefined, remote: undefined }), [line()]), [])
})

test('transfers in words', () => {
  assert.equal(transferredText(call({ transferred_from: { by: 'alice', call: 'k', mode: 'now', state: 'done' } }), name), 'Transferred by Alice')
  assert.match(transferredText(call({ transferred_from: { by: 'alice', call: 'k', mode: 'now', state: 'done', returned: true } }), name), /nobody took/)
  assert.match(transferText(call({ transfer: { to: 'bob', call: 'k', mode: 'ask', state: 'ringing' } }), name), /Ringing Bob.*on hold/)
})

test('lines and usage', () => {
  assert.equal(lineNote(line(), name), 'Your number')
  assert.equal(lineNote(line({ own: false, minutes_left: 12 }), name), 'Alice’s number, calls only · 12 min left today')
  assert.equal(lineNote(line({ available: false, why: 'The bridge isn’t running.' }), name), 'The bridge isn’t running.')
  const day = { line: 'us', currency: 'USD' }
  assert.deepEqual(
    sumUsage([
      { ...day, day: '2026-12-20', addr: 'alice', calls: 1, seconds: 60, cost: 0.01 },
      { ...day, day: '2026-12-20', addr: 'bob', calls: 2, seconds: 100, cost: 0.02 },
      { ...day, day: '2026-12-21', addr: 'bob', calls: 1, seconds: 50, cost: 0.01 },
    ]).map((r) => [r.addr, r.calls, r.seconds]),
    [
      ['bob', 3, 150],
      ['alice', 1, 60],
    ],
  )
  assert.equal(costText(0.421, 'USD'), 'about $0.42 USD')
  assert.equal(costText(0, 'USD'), '')
})
