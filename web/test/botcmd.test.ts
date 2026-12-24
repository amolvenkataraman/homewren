// SPDX-License-Identifier: AGPL-3.0-or-later
import { test } from 'node:test'
import assert from 'node:assert/strict'
import { commandOptions, matchCommands, matchPeople, mentionSpans, mentionsOf, typingAt, type BotCommand } from '../src/lib/botcmd.ts'

test('what is being typed: a command only first in the box, a mention at a word’s start', () => {
  assert.deepEqual(typingAt('/ch', 3), { kind: 'command', q: 'ch' })
  assert.deepEqual(typingAt('/', 1), { kind: 'command', q: '' })
  assert.equal(typingAt('/chore dishes', 13), null)
  assert.equal(typingAt('and /ch', 7), null)
  assert.deepEqual(typingAt('hi @Bo', 6), { kind: 'mention', q: 'bo', from: 3 })
  assert.deepEqual(typingAt('hi @Bo there', 6), { kind: 'mention', q: 'bo', from: 3 })
  assert.equal(typingAt('bob@example', 11), null)
})

test('matching commands and people', () => {
  const cmds = [{ bot: 'x', name: 'chore', description: '' }, { bot: 'x', name: 'done', description: '' }]
  assert.deepEqual(matchCommands(cmds, 'c').map((c) => c.name), ['chore'])
  const all = [{ addr: 'bob', display_name: 'Bob Smith' }, { addr: 'charlie', display_name: 'Charlie' }]
  assert.deepEqual(matchPeople(all, 'smi').map((m) => m.addr), ['bob'])
  assert.deepEqual(matchPeople(all, '').length, 2)
})

test('mention spans: code points, whole names, longest first, not in links', () => {
  const picks = [{ name: 'Bob', addr: 'bob' }, { name: 'Bob Smith', addr: 'bob2' }]
  assert.deepEqual(mentionSpans('👍 @Bob Smith and @Bob', picks), [
    { t: 'mention', s: 2, e: 12, addr: 'bob2' },
    { t: 'mention', s: 17, e: 21, addr: 'bob' },
  ])
  assert.deepEqual(mentionSpans('@Bobby x@Bob', picks), [])
  assert.deepEqual(mentionSpans('@Bob', picks, [{ s: 0, e: 4 }]), [])
})

test('an edit keeps the mentions it had', () => {
  const body = { text: '👍 @Alice hi', spans: [{ t: 'mention', s: 2, e: 8, addr: 'alice' }] }
  assert.deepEqual(mentionsOf(body), [{ name: 'Alice', addr: 'alice' }])
  assert.deepEqual(mentionSpans(body.text, mentionsOf(body)), body.spans)
})

test('command options: types, required, empty optional ones left out', () => {
  const cmd: BotCommand = {
    bot: 'x', name: 'remind', description: '',
    options: [
      { name: 'what', description: '', type: 'text', required: true },
      { name: 'minutes', description: '', type: 'integer' },
      { name: 'loud', description: '', type: 'boolean' },
    ],
  }
  assert.deepEqual(commandOptions(cmd, { what: ' tea ', minutes: '5' }), { options: { what: 'tea', minutes: 5 } })
  assert.ok('error' in commandOptions(cmd, {}))
  assert.ok('error' in commandOptions(cmd, { what: 'x', minutes: '1.5' }))
  assert.deepEqual(commandOptions(cmd, { what: 'x', loud: true }), { options: { what: 'x', loud: true } })
})
