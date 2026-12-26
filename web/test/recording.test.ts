// SPDX-License-Identifier: AGPL-3.0-or-later
import { test } from 'node:test'
import assert from 'node:assert/strict'
import { endedText, isStarter, markedTitle, mayRecord } from '../src/lib/recording.ts'

test('the button follows the server’s setting, and an old server has none', () => {
  assert.equal(mayRecord('anyone', false), true)
  assert.equal(mayRecord('starter', false), false)
  assert.equal(mayRecord('starter', true), true)
  assert.equal(mayRecord('off', true), false)
  assert.equal(mayRecord(undefined, true), false)
})

test('everyone reads why a recording ended', () => {
  assert.equal(endedText('stopped', 'Bob', false), 'Bob stopped the recording')
  assert.equal(endedText('stopped', 'Bob', true), 'You stopped the recording')
  assert.equal(endedText('ended', '', false), '')
  for (const r of ['unsupported', 'unconfirmed', 'max_length', 'quota', 'disk', 'codec', 'transfer', 'failed', 'something new']) assert.match(endedText(r, 'Bob', false), /ecording/)
})

test('on a phone line the person who answered here counts as the starter', () => {
  const isMe = (a: string) => a === 'alice'
  assert.equal(isStarter({ by: 'alice' }, isMe), true)
  assert.equal(isStarter({ by: 'bob' }, isMe), false)
  assert.equal(isStarter({ by: 'phone_14155550123', remote: { addr: 'phone_14155550123' } }, isMe), true)
})

test('the tab’s title says so while a call is recorded, once, and goes back', () => {
  const on = markedTitle('HFCP Chat', true)
  assert.equal(on, '● Recording · HFCP Chat')
  assert.equal(markedTitle(on, true), on)
  assert.equal(markedTitle(on, false), 'HFCP Chat')
  assert.equal(markedTitle('HFCP Chat', false), 'HFCP Chat')
})
