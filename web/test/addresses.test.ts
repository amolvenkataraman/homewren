// SPDX-License-Identifier: AGPL-3.0-or-later
// Unit tests for lib/addresses.ts (spec §4.1): which addresses are kept, whose
// statement counts, moving file URLs, and pairing codes.

import { test } from 'node:test'
import assert from 'node:assert/strict'
import { adopt, newNonce, sharedRange, fileUrl, fingerprintOf, homeHost, pairingCode, ready, signedText, usable, verify, type LocalAddress, type Statement } from '../src/lib/addresses.ts'
import { qr } from '../src/lib/qr.ts'

const b64 = (b: ArrayBuffer | Uint8Array) => Buffer.from(b as ArrayBuffer).toString('base64url')
async function identity() {
  const pair = (await crypto.subtle.generateKey({ name: 'Ed25519' }, true, ['sign', 'verify'])) as CryptoKeyPair
  const key = 'ed25519:' + b64(await crypto.subtle.exportKey('raw', pair.publicKey))
  const raw = async (text: string) => b64(await crypto.subtle.sign({ name: 'Ed25519' }, pair.privateKey, new TextEncoder().encode(text)))
  const sign = async (st: Statement): Promise<Statement> => ({
    ...st,
    key,
    sig: await raw(signedText(st)),
    ...(st.nonce ? { nonce_sig: await raw(signedText(st, st.nonce)) } : {}),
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
  assert.equal(await verify(good, home.key, '192.168.1.10:8443', now, '', lan), 'ok')
  assert.equal(await verify(await other.sign(st), home.key, '192.168.1.10:8443', now, '', lan), 'other')
  assert.equal(await verify({ ...(await other.sign(st)), key: home.key }, home.key, '192.168.1.10:8443', now, '', lan), 'bad')
  assert.equal(await verify(good, home.key, '192.168.1.99:8443', now, '', lan), 'bad')
  assert.equal(await verify(good, home.key, '192.168.1.10:8443', now + 301, '', lan), 'bad')
  assert.equal(await verify({ ...good, tls: 'proxy' }, home.key, '192.168.1.10:8443', now, '', lan), 'bad')
  assert.equal(await verify(good, home.key, '192.168.1.10:8443', now, '', { ...lan, spki: ['sha256/new'] }), 'bad')
  assert.equal(await verify(await home.sign({ ...st, tls: 'proxy' }), home.key, '192.168.1.10:8443', now, '', lan), 'bad')
  assert.equal(await verify({}, home.key, '192.168.1.10:8443', now, '', lan), 'bad')
  assert.equal(await verify(null, home.key, '192.168.1.10:8443', now, ''), 'bad')
  assert.match(await fingerprintOf(home.key), /^([0-9a-f]{4}:){7}[0-9a-f]{4}$/)
  assert.equal(await fingerprintOf('ed25519:short'), '')
})

test('a server whose clock is wrong still counts, with a nonce it signed', async () => {
  const home = await identity()
  const now = 1_800_000_000
  const nonce = newNonce()
  assert.match(nonce, /^[A-Za-z0-9_-]{16,64}$/)
  assert.notEqual(nonce, newNonce())
  const at = '192.168.1.10:8443'
  const st: Statement = { host: at, tls: 'server', binding: 'b', spki: ['sha256/lan'], time: 3600, nonce }
  const good = await home.sign(st)
  assert.equal(await verify(good, home.key, at, now, nonce, lan), 'ok')
  assert.equal(await verify(good, home.key, at, now, newNonce(), lan), 'bad') // an old answer
  assert.equal(await verify({ ...good, nonce_sig: good.sig }, home.key, at, now, nonce, lan), 'bad')
  // An older server ignores the nonce: the clocks decide.
  assert.equal(await verify(await home.sign({ ...st, nonce: undefined }), home.key, at, now, nonce, lan), 'bad')
  assert.equal(await verify(await home.sign({ ...st, nonce: undefined, time: now }), home.key, at, now, nonce, lan), 'ok')
  // The public address: whatever name the operator's proxy passed on, but only a real statement.
  assert.equal(await verify(good, home.key, null, now, nonce), 'ok')
  assert.equal(await verify({}, home.key, null, now, nonce), 'bad')
  assert.equal(await verify('Bad Gateway' as unknown as Statement, home.key, null, now, nonce), 'bad')
})

test('the certificate changed: nobody compared the new one', () => {
  const list = { key: 'k', public: null, api: null, addresses: [lan] }
  const at = (cert: string, compared: boolean) =>
    adopt({ origin: lan.url, api: lan.url + '/v1', local: { key: 'k', routes: [lan], accepted: { [lan.url]: { cert, compared } } } }, list).local.accepted[lan.url]
  assert.deepEqual(at('AA:BB', true), { cert: 'AA:BB', compared: true })
  assert.deepEqual(at('OLD', true), { cert: 'AA:BB', compared: false })
  assert.deepEqual(at('', false), { cert: 'AA:BB', compared: false })
})

test('signed in at an address the server doesn’t list', () => {
  const list = { key: 'k', public: 'https://chat.home.example', api: 'https://chat.home.example/v1', addresses: [lan] }
  const at = 'https://homewren.lan:8443'
  const from = (origin: string) => ({ origin, api: origin + '/v1', local: { key: '', routes: [] as LocalAddress[], accepted: { [origin]: { cert: '', compared: true } } as Record<string, { cert: string; compared: boolean }> } })
  const got = adopt(from(at), list)
  assert.equal(got.origin, 'https://chat.home.example') // or it would be cut off away from home
  assert.deepEqual(ready(got.local).map((r) => r.url), [at]) // and the way that works stays
  assert.deepEqual(adopt(got, list), got)
  // It has the certificate of the server's listed addresses, and goes when the person turns it off.
  assert.deepEqual(ready(adopt(got, { ...list, addresses: [{ ...lan, cert_sha256: 'CC' }] }).local), [])
  assert.deepEqual(adopt({ ...got, local: { ...got.local, accepted: {} } }, list).local.routes, [lan])
  // Listed after all: once.
  assert.equal(adopt(got, { ...list, addresses: [lan, { ...lan, url: at }] }).local.routes.length, 2)
  assert.equal(adopt(got, { ...list, key: 'evil' }), got)
  // No listener of the server's own on the list: something else answered here, so nothing moves.
  assert.equal(adopt(from(at), { ...list, addresses: [name] }).origin, at)
  const vpn = 'https://100.100.1.2:8443'
  assert.equal(adopt(from(vpn), list).local.routes.find((r) => r.url === vpn)?.via_unknown, true)
  for (const h of ['100.64.0.1', '100.127.9.9']) assert.ok(sharedRange(h), h)
  for (const h of ['100.63.0.1', '100.128.0.1', '100.64.example', '10.64.0.1']) assert.ok(!sharedRange(h), h)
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
  // No public address: the session stays where it is, and knows how the server's file URLs begin.
  assert.equal(adopt(s, { ...list, public: null, api: null }).origin, lan.url)
  const home = adopt(s, { ...list, public: null, api: 'https://localhost:8443/v1' })
  assert.equal(home.origin, lan.url)
  assert.equal(home.files, 'https://localhost:8443/v1')
  assert.equal(fileUrl('https://localhost:8443/v1/media/a?sig=1', home.files!, home.api), lan.url + '/v1/media/a?sig=1')
  assert.equal(got.files, undefined)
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
  assert.deepEqual(JSON.parse(Buffer.from(code.slice('hfcppair1:'.length), 'base64url').toString()), { url: lan.url, key: 'ed25519:abc' })
  assert.ok(!code.includes('='))
  for (const h of ['192.168.1.10', '[fd00::5]', 'homewren.lan', 'nas', 'chat.home.arpa']) assert.ok(homeHost(h), h)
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
