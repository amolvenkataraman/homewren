// SPDX-License-Identifier: AGPL-3.0-or-later
// Unit tests for lib/agents.ts (npm test).

import { test } from 'node:test'
import assert from 'node:assert/strict'
import { addWarning, agentKind, botLevel } from '../src/lib/agents.ts'

test('botLevel mirrors the server (spec §11.8)', () => {
  assert.equal(botLevel([]), 'local')
  assert.equal(botLevel(undefined), 'local')
  assert.equal(botLevel([{ host: 'weather.example.org' }]), 'platform')
  assert.equal(botLevel([{ host: 'bot.tail1234.ts.net', action: 'warn', level: 'middleman' }]), 'middleman')
  assert.equal(botLevel([{ host: 'x.ngrok-free.app', action: 'warn', level: 'compromised' }, { host: 'a.example' }]), 'compromised')
  assert.equal(botLevel([{ host: 'api.openai.com', action: 'refuse' }]), 'compromised')
})

test('agentKind: bots, bridged people and a bridge’s own user', () => {
  assert.equal(agentKind({ addr: 'bob', display_name: 'Bob' }), null)
  assert.equal(agentKind({ addr: 'lists', display_name: 'Lists', kind: 'bot', bot: { owner: 'alice' } }), 'bot')
  assert.equal(agentKind({ addr: 'discord/80351110224678912', display_name: 'Charlie' }), 'bridged')
  assert.equal(agentKind({ addr: '*discord/alice', display_name: 'Discord', kind: 'bot' }), 'bridged')
  assert.equal(agentKind({ addr: 'whatsapp/+15551234567', display_name: 'Dave', kind: 'bridged', bridged: { net: 'whatsapp' } }), 'bridged')
})

test('addWarning says what a bot reads and reaches', () => {
  assert.equal(addWarning({ addr: 'bob', display_name: 'Bob' }), null)
  const home = addWarning({ addr: 'lists', display_name: 'Lists', kind: 'bot', bot: { owner: 'alice', reads: 'mentions', reaches: [] } })!
  assert.equal(home.level, 'local')
  assert.match(home.lines.join(' '), /run by @alice.*mention it.*lock stays/)
  const all = addWarning({ addr: 'w', display_name: 'Weather', kind: 'bot', bot: { owner: 'bob', reads: 'all', reaches: [{ host: 'weather.example.org' }] } })!
  assert.equal(all.level, 'platform')
  assert.match(all.lines.join(' '), /every message.*weather\.example\.org/)
})

test('addWarning for a bridged person names the network', () => {
  const w = addWarning({ addr: 'discord/80351110224678912', display_name: 'Charlie', kind: 'bridged', bridged: { net: 'discord' } })!
  assert.equal(w.title, 'Add Charlie from Discord?')
  assert.equal(w.level, 'platform')
  assert.ok(w.atLeast)
  assert.match(w.lines[0], /through your Discord bridge/)
  assert.equal(addWarning({ addr: 'matrix/bob:matrix.org', display_name: 'Bob' })!.title, 'Add Bob from Matrix?')
})
