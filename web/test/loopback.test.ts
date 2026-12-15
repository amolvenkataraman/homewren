// SPDX-License-Identifier: AGPL-3.0-or-later
// Unit tests for spec §5.4's loopback test-mode display exception (lib/security.ts).

import { test } from 'node:test'
import assert from 'node:assert/strict'
import { accountLevel, connectionSecure, effectiveLevel, isLoopbackHost, isLoopbackUrl, testModeWaived, LEVELS } from '../src/lib/security.ts'

test('loopback hosts: exactly localhost, 127.0.0.0/8 and ::1', () => {
  for (const h of ['localhost', 'LOCALHOST', '127.0.0.1', '127.0.0.2', '127.1.2.3', '127.255.255.254', '[::1]', '::1']) assert.ok(isLoopbackHost(h), h)
  for (const h of ['', '0.0.0.0', '[::]', '[::2]', '128.0.0.1', '126.255.255.255', '127.0.0.256', '127.01.0.1', '192.168.0.42', 'localhost.evil.com', 'mylocalhost', 'localhost.', 'foo.localhost', '127.0.0.1.nip.io'])
    assert.ok(!isLoopbackHost(h), h)
})

test('loopback URLs are parsed first: spellings normalise, look-alikes and userinfo never pass', () => {
  for (const u of ['http://localhost:8080', 'http://LocalHost', 'http://127.0.0.1:8080/v1', 'http://127.1:8080', 'http://0x7f.0.0.1', 'http://[::1]:8080', 'http://[0:0:0:0:0:0:0:1]', 'https://localhost:8443', 'ws://127.0.0.1:7881/ws'])
    assert.ok(isLoopbackUrl(u), u)
  for (const u of [
    'http://localhost.evil.com',
    'http://localhost.evil.com:8080',
    'http://127.0.0.1.nip.io:8080',
    'http://0.0.0.0:8080',
    'http://user@localhost@evil',
    'http://localhost@evil.com',
    'http://localhost:8080@evil.com',
    'http://alice@localhost:8080',
    'http://alice:pw@127.0.0.1',
    'http://192.168.0.42:8080',
    'http://[::ffff:127.0.0.1]',
    'http://foo.localhost:8080',
    'file://localhost/etc',
    'localhost:8080',
    '',
    null,
    undefined,
  ])
    assert.ok(!isLoopbackUrl(u), String(u))
})

const td = (api: string, insecure = true) => ({ insecure, api })

test('the waiver needs test mode and a loopback server (and API)', () => {
  assert.ok(testModeWaived('http://localhost:8080', td('http://localhost:8080/v1')))
  assert.ok(testModeWaived('http://127.0.0.1:8080', td('http://127.0.0.1:8080/v1')))
  assert.ok(testModeWaived('http://[::1]:8080', td('http://[::1]:8080/v1')))
  assert.ok(testModeWaived('http://localhost:8080', td('/v1')), 'a relative API lives on the origin')
  assert.ok(!testModeWaived('http://localhost:8080', td('http://localhost:8080/v1', false)), 'no test mode announced: no exception')
  assert.ok(!testModeWaived('http://localhost:8080', td('http://192.168.0.42:8080/v1')), 'an API on the LAN leaves the device')
  assert.ok(!testModeWaived('http://192.168.0.42:8080', td('http://192.168.0.42:8080/v1')), 'LAN plain http keeps the test-mode red')
  assert.ok(!testModeWaived('http://localhost.evil.com:8080', td('http://localhost.evil.com:8080/v1')))
  assert.ok(!testModeWaived('http://127.0.0.1.nip.io:8080', td('http://127.0.0.1.nip.io:8080/v1')))
  assert.ok(!testModeWaived('http://0.0.0.0:8080', td('http://0.0.0.0:8080/v1')))
  assert.ok(!testModeWaived(null, td('/v1')))
  assert.ok(!testModeWaived('http://localhost:8080', null))
})

test('the resulting lock: loopback test mode is green; LAN test mode stays red', () => {
  const lock = (origin: string, disc: { insecure?: boolean; api?: string } | null, warnings: { level?: string }[] = []) =>
    accountLevel({ encrypted: connectionSecure(origin, disc), warnings })
  assert.equal(lock('http://localhost:8080', td('http://localhost:8080/v1')), 'green')
  assert.equal(lock('http://127.0.0.1:8080', td('http://127.0.0.1:8080/v1')), 'green')
  assert.equal(lock('http://192.168.0.42:8080', td('http://192.168.0.42:8080/v1')), 'red')
  assert.equal(lock('http://localhost.evil.com:8080', td('http://localhost.evil.com:8080/v1')), 'red')
  assert.equal(lock('http://localhost:8080', td('http://192.168.0.42:8080/v1')), 'red')
  // Unchanged elsewhere: https is green, a test-mode https server is red.
  assert.equal(lock('https://chat.home.example', { api: 'https://chat.home.example/v1' }), 'green')
  assert.equal(lock('https://chat.home.example', td('https://chat.home.example/v1')), 'red')
  // Other reasons still apply on loopback: providers in the path, an untrusted media server.
  assert.equal(lock('http://localhost:8080', td('http://localhost:8080/v1'), [{ level: 'middleman' }]), 'amber')
  assert.equal(lock('http://localhost:8080', td('http://localhost:8080/v1'), [{ level: 'compromised' }]), 'red')
  assert.equal(accountLevel({ encrypted: connectionSecure('http://localhost:8080', td('/v1')), mediaBad: true, warnings: [] }), 'red')
  // And conversation levels stand on their own: a green account adds nothing.
  for (const l of LEVELS) assert.equal(effectiveLevel({ federation: 'on', security: { level: l } } as any, lock('http://localhost:8080', td('/v1'))), l)
})
