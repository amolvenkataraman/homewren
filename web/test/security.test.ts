// SPDX-License-Identifier: AGPL-3.0-or-later
// Unit tests for lib/security.ts: the conversation lock's five levels and their precedence.

import { test } from 'node:test'
import assert from 'node:assert/strict'
import { LEVELS, accountLevel, convLevel, effectiveLevel, fromAccount, platformLabel, worst } from '../src/lib/security.ts'

test('precedence: red > amber > yellow > green > dark green', () => {
  assert.deepEqual(LEVELS, ['local', 'secure', 'platform', 'middleman', 'compromised'])
  assert.equal(worst('local', 'secure'), 'secure')
  assert.equal(worst('platform', 'secure'), 'platform')
  assert.equal(worst('platform', 'middleman'), 'middleman')
  assert.equal(worst('compromised', 'middleman'), 'compromised')
  for (const a of LEVELS) for (const b of LEVELS) assert.equal(worst(a, b), worst(b, a))
})

test('without security: local when federation is off and nobody is bridged, else secure', () => {
  assert.equal(convLevel({ federation: 'off', members: [] } as any), 'local')
  assert.equal(convLevel({ federation: 'on', members: [] } as any), 'secure')
  assert.equal(convLevel({ federation: 'locked', members: [] } as any), 'secure')
  assert.equal(convLevel({ federation: 'off', members: [{ addr: 'whatsapp/+1', kind: 'bridged' }] } as any), 'secure')
  assert.equal(convLevel({ federation: 'off', bridges: [{ net: 'whatsapp' }] } as any), 'secure')
  assert.equal(convLevel(null), 'secure')
})

test("the server's level wins; an unknown one reads as another network", () => {
  assert.equal(convLevel({ federation: 'off', security: { level: 'platform' } } as any), 'platform')
  assert.equal(convLevel({ federation: 'on', security: { level: 'local' } } as any), 'local')
  assert.equal(convLevel({ federation: 'off', security: { level: 'quantum' } } as any), 'platform')
})

test('the header shows the worst of the conversation and the account', () => {
  const local = { federation: 'off', members: [] } as any
  const xmpp = { security: { level: 'platform' } } as any
  // A green account adds nothing: a local chat stays dark green.
  assert.equal(fromAccount('green'), 'local')
  assert.equal(effectiveLevel(local, 'green'), 'local')
  assert.equal(effectiveLevel(xmpp, 'green'), 'platform')
  // Amber and red always show.
  assert.equal(effectiveLevel(local, 'amber'), 'middleman')
  assert.equal(effectiveLevel(xmpp, 'amber'), 'middleman')
  assert.equal(effectiveLevel(xmpp, 'red'), 'compromised')
  assert.equal(effectiveLevel({ security: { level: 'compromised' } } as any, 'amber'), 'compromised')
})

test('unpaired HCP servers are "Unverified server"', () => {
  assert.equal(platformLabel([{ kind: 'hcp', name: 'chat.example', level: 'platform' }]), 'Unverified server')
  assert.equal(platformLabel([{ kind: 'xmpp', name: 'jabber.org', level: 'platform' }]), 'Another network')
  assert.equal(platformLabel([]), 'Another network')
})

test('the account lock: whatever decrypts is red, a tunnel that keeps TLS is amber', () => {
  const tailscale = { level: 'middleman' }
  const cloudflare = { level: 'compromised' }
  assert.equal(accountLevel({ encrypted: true, warnings: [] }), 'green')
  assert.equal(accountLevel({ encrypted: true, warnings: [tailscale] }), 'amber')
  assert.equal(accountLevel({ encrypted: true, warnings: [cloudflare] }), 'red')
  assert.equal(accountLevel({ encrypted: true, warnings: [tailscale, cloudflare] }), 'red')
  // A warning without a level (fail closed) decrypts.
  assert.equal(accountLevel({ encrypted: true, warnings: [{}] }), 'red')
  assert.equal(accountLevel({ encrypted: false, warnings: [] }), 'red')
  assert.equal(accountLevel({ encrypted: true, mediaBad: true, warnings: [tailscale] }), 'red')
  // Red through a provider stays red in every conversation, local ones too.
  assert.equal(effectiveLevel({ federation: 'off', members: [] } as any, accountLevel({ encrypted: true, warnings: [cloudflare] })), 'compromised')
})
