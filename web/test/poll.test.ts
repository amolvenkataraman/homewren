// SPDX-License-Identifier: AGPL-3.0-or-later
import { test } from 'node:test'
import assert from 'node:assert/strict'
import { choose, pollRows, readOptions, voters } from '../src/lib/poll.ts'

const me = (a: string) => a === 'me'
const poll = (multiple: boolean, ...votes: string[][]) => ({ question: '?', multiple, closed: false, options: votes.map((v, i) => ({ text: `o${i}`, votes: v })) })

test('a tap sets one choice, moves it, and takes it back', () => {
  assert.deepEqual(choose(poll(false, [], []), me, 1), [1])
  assert.deepEqual(choose(poll(false, ['me'], ['x']), me, 1), [1])
  assert.deepEqual(choose(poll(false, ['me'], []), me, 0), [])
})

test('several choices add up', () => {
  assert.deepEqual(choose(poll(true, [], ['me'], ['x']), me, 0), [0, 1])
  assert.deepEqual(choose(poll(true, ['me'], ['me'], []), me, 0), [1])
})

test('shares are of the people who voted, not of the votes', () => {
  const p = poll(true, ['a', 'b'], ['a'], [])
  assert.equal(voters(p), 2)
  assert.deepEqual(pollRows(p, me).map((r) => r.share), [100, 50, 0])
  assert.deepEqual(pollRows(poll(false, [], []), me).map((r) => r.share), [0, 0])
})

test('only a closed poll has a winner, and ties share it', () => {
  const p = poll(false, ['a'], ['b'], [])
  assert.ok(!pollRows(p, me).some((r) => r.won))
  assert.deepEqual(pollRows({ ...p, closed: true }, me).map((r) => r.won), [true, true, false])
  assert.ok(!pollRows({ ...poll(false, [], []), closed: true }, me).some((r) => r.won))
})

test('blank choices are left out, doubles are refused', () => {
  assert.deepEqual(readOptions([' Dosa ', '', 'Pizza']), { options: ['Dosa', 'Pizza'], error: '' })
  assert.ok(readOptions(['Dosa', ' ']).error)
  assert.ok(readOptions(['Dosa', 'dosa']).error)
})
