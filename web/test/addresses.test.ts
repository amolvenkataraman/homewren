// SPDX-License-Identifier: AGPL-3.0-or-later
// Unit tests for lib/addresses.ts (spec §4.1): which addresses are kept, whose
// statement counts, moving file URLs, and pairing codes.

import { test } from 'node:test'
import assert from 'node:assert/strict'
import { adopt, fileUrl, fingerprintOf, homeHost, pairingCode, ready, signedText, usable, verify, type LocalAddress, type Statement } from '../src/lib/addresses.ts'
import { qr } from '../src/lib/qr.ts'

const b64 = (b: ArrayBuffer | Uint8Array) => Buffer.from(b as ArrayBuffer).toString('base64url')
async function identity() {
  const pair = (await crypto.subtle.generateKey({ name: 'Ed25519' }, true, ['sign', 'verify'])) as CryptoKeyPair
  const key = 'ed25519:' + b64(await crypto.subtle.exportKey('raw', pair.publicKey))
  const sign = async (st: Statement): Promise<Statement> => ({
    ...st,
    key,
    sig: b64(await crypto.subtle.sign({ name: 'Ed25519' }, pair.privateKey, new TextEncoder().encode(signedText(st)))),
  })
  return { key, sign }
}
const lan: LocalAddress = { kind: 'pinned', url: 'https://192.168.1.10:8443', spki: ['sha256/lan'], cert_sha256: 'AA:BB' }
const name: LocalAddress = { kind: 'public_cert', url: 'https://chat.home.example', connect: '192.168.1.10:443' }

test('only this server’s addresses, in a form that can be checked', () => {
  const list = { key: 'k', addresses: [lan, name, { ...lan, url: 'http://192.168.1.10' }, { ...lan, spki: [] }, { ...name, url: 'https://evil.example' }, { ...lan, kind: 'x' }] }
  assert.deepEqual(usable(list, 'k', 'https://chat.home.example'), [lan, name])
  assert.deepEqual(usable(list, 'other', 'https://chat.home.example'), [])
  assert.deepEqual(usable({ key: '', addresses: [lan] }, '', 'https://chat.home.example'), [])
})

test('a statement counts only from the server’s key, for this address, now', async () => {
  const home = await identity()
  const other = await identity()
  const now = 1_800_000_000
  const st: Statement = { host: '192.168.1.10:8443', tls: 'server', binding: 'b', spki: ['sha256/lan'], time: now }
  const good = await home.sign(st)
  assert.equal(await verify(good, home.key, '192.168.1.10:8443', now, lan), 'ok')
  assert.equal(await verify(await other.sign(st), home.key, '192.168.1.10:8443', now, lan), 'other')
  assert.equal(await verify({ ...(await other.sign(st)), key: home.key }, home.key, '192.168.1.10:8443', now, lan), 'bad')
  assert.equal(await verify(good, home.key, '192.168.1.99:8443', now, lan), 'bad')
  assert.equal(await verify(good, home.key, '192.168.1.10:8443', now + 301, lan), 'bad')
  assert.equal(await verify({ ...good, tls: 'proxy' }, home.key, '192.168.1.10:8443', now, lan), 'bad')
  assert.equal(await verify(good, home.key, '192.168.1.10:8443', now, { ...lan, spki: ['sha256/new'] }), 'bad')
  assert.equal(await verify(await home.sign({ ...st, tls: 'proxy' }), home.key, '192.168.1.10:8443', now, lan), 'bad')
  assert.equal(await verify({}, home.key, '192.168.1.10:8443', now, lan), 'bad')
  assert.equal(await verify(null, home.key, '192.168.1.10:8443', now), 'bad')
  assert.match(await fingerprintOf(home.key), /^([0-9a-f]{4}:){7}[0-9a-f]{4}$/)
  assert.equal(await fingerprintOf('ed25519:short'), '')
})

test('the key and the public address of a session', () => {
  const list = { key: 'k', public: 'https://chat.home.example', api: 'https://chat.home.example/v1', addresses: [lan, name] }
  // Signed in at home: the public address becomes the session's, and this one stays usable.
  const s = { origin: lan.url, api: lan.url + '/v1', token: 't', local: { key: '', routes: [], accepted: { [lan.url]: { cert: '', compared: true } } } }
  const got = adopt(s, list)
  assert.equal(got.origin, 'https://chat.home.example')
  assert.equal(got.api, 'https://chat.home.example/v1')
  assert.equal(got.local.key, 'k')
  assert.deepEqual(ready(got.local), [lan])
  assert.equal(got.local.accepted[lan.url].compared, true)
  assert.deepEqual(adopt(got, list), got)
  // Another key changes nothing, whoever sends it.
  assert.equal(adopt(got, { ...list, key: 'evil', addresses: [] }), got)
  // A new certificate has to be accepted again.
  assert.deepEqual(ready(adopt(got, { ...list, addresses: [{ ...lan, cert_sha256: 'CC' }] }).local), [])
  // Signed in at the public address: nothing is accepted yet.
  const pub = adopt<{ origin: string; api: string; local?: typeof got.local }>({ origin: 'https://chat.home.example', api: 'https://chat.home.example/v1' }, list)
  assert.deepEqual(ready(pub.local), [])
  // No public address: the session stays where it is.
  assert.equal(adopt(s, { ...list, public: null, api: null }).origin, lan.url)
})

test('file URLs move only for the server’s own prefix', () => {
  const pub = 'https://chat.home.example/v1'
  const here = 'https://192.168.1.10:8443/v1'
  assert.equal(fileUrl(pub + '/f/a?sig=1', pub, here), here + '/f/a?sig=1')
  assert.equal(fileUrl(pub + '/f/a', pub, pub), pub + '/f/a')
  assert.equal(fileUrl('https://chat.home.example.evil.example/v1/f/a', pub, here), 'https://chat.home.example.evil.example/v1/f/a')
  assert.equal(fileUrl('https://chat.home.example/v10/a', pub, here), 'https://chat.home.example/v10/a')
})

test('pairing codes and home addresses', () => {
  const code = pairingCode(lan.url, 'ed25519:abc')
  assert.deepEqual(JSON.parse(Buffer.from(code.slice('hcppair1:'.length), 'base64url').toString()), { url: lan.url, key: 'ed25519:abc' })
  assert.ok(!code.includes('='))
  for (const h of ['192.168.1.10', '[fd00::5]', 'hcp.lan', 'nas', 'chat.home.arpa']) assert.ok(homeHost(h), h)
  for (const h of ['chat.home.example', 'localhost', 'example.com']) assert.ok(!homeHost(h), h)
})

test('QR codes have the right size and finders', () => {
  for (const [n, size] of [[10, 21], [60, 33], [150, 49], [400, 77]] as const) {
    const q = qr('x'.repeat(n))
    assert.equal(q.length, size, `${n} bytes`)
    for (const [r, c] of [[0, 0], [0, size - 7], [size - 7, 0]]) {
      assert.ok(q[r][c] && q[r + 3][c + 3] && !q[r + 1][c + 1] && q[r + 6][c + 6])
    }
  }
  assert.throws(() => qr('x'.repeat(500)))
})
