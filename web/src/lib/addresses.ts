// SPDX-License-Identifier: AGPL-3.0-or-later
//
// addresses.ts: one server at several addresses (spec §4.1), the parts that
// need no page: which addresses are worth keeping, the server's key and its
// signed statement, pairing codes and file URLs.
//
// A browser can neither pin a certificate nor see which one it got. So a
// local address with the server's own certificate works only after the person
// accepted that certificate in a tab of its own, and all this app can check is
// that the statement behind it is signed by the key it already holds.
//
// No runtime imports, so `npm test` can run it under plain Node.

export interface LocalAddress {
  /** pinned: the server's own listener and certificate; public_cert: the public name at a local IP address. */
  kind: string
  url: string
  connect?: string
  spki?: string[]
  cert_sha256?: string
  /** The third-party list's entry for the company whose VPN it belongs to ("ts.net"). */
  via?: string
}
export interface AddressList {
  key: string
  fingerprint?: string
  public?: string | null
  api?: string | null
  addresses?: LocalAddress[]
}
/** What the browser remembers about the server's local addresses, next to the session. */
export interface LocalAccess {
  /** The server's long-term key, from the first list; an answer never replaces it. */
  key: string
  routes: LocalAddress[]
  /** Addresses that worked after the person accepted the certificate: which one, and whether they compared it. */
  accepted: Record<string, { cert: string; compared: boolean }>
}
export interface Statement {
  key?: string
  host?: string
  tls?: string
  binding?: string | null
  spki?: string[]
  time?: number
  sig?: string
}

const hostOf = (u: string) => {
  try {
    return new URL(u).hostname
  } catch {
    return ''
  }
}
const trimSlash = (s: string) => {
  while (s.endsWith('/')) s = s.slice(0, -1)
  return s
}

/** The addresses worth keeping: from this server (same key), https, in a form the app understands. */
export function usable(list: AddressList, key: string, origin: string): LocalAddress[] {
  if (!key || list.key !== key || !Array.isArray(list.addresses)) return []
  return list.addresses
    .filter((a) => {
      if (!a || typeof a.url !== 'string') return false
      let u: URL
      try {
        u = new URL(a.url)
      } catch {
        return false
      }
      if (u.protocol !== 'https:' || u.origin !== a.url) return false
      if (a.kind === 'pinned') return !!a.spki?.length && typeof a.cert_sha256 === 'string'
      return a.kind === 'public_cert' && !!a.connect && u.hostname === hostOf(origin)
    })
    .slice(0, 16)
}

/**
 * The session after reading the server's addresses. The key stays the one
 * already held: a list naming another changes nothing. Signed in at a local
 * address, the server's public one becomes the session's.
 */
export function adopt<S extends { origin: string; api: string; local?: LocalAccess }>(s: S, list: AddressList): S {
  const key = s.local?.key || list.key
  if (!key || list.key !== key) return s
  let { origin, api } = s
  const here = list.addresses?.find((a) => a.kind === 'pinned' && a.url === origin)
  let accepted = s.local?.accepted || {}
  if (here) {
    accepted = { ...accepted, [here.url]: { cert: here.cert_sha256 || '', compared: accepted[here.url]?.compared ?? false } }
    if (list.public?.startsWith('https:') && list.api && new URL(list.api).origin === new URL(list.public).origin) {
      origin = new URL(list.public).origin
      api = trimSlash(list.api)
    }
  }
  return { ...s, origin, api, local: { key, routes: usable(list, key, origin), accepted } }
}

/** Local addresses this browser can use: accepted, and still with that certificate. */
export function ready(local: LocalAccess | undefined): LocalAddress[] {
  if (!local) return []
  return local.routes.filter((r) => r.kind === 'pinned' && local.accepted[r.url]?.cert === r.cert_sha256)
}

/** A signed file URL at the address in use: the server signs its path and query, not the host. */
export function fileUrl(url: string, publicApi: string, api: string): string {
  const from = trimSlash(publicApi) + '/'
  return api && publicApi !== api && url.startsWith(from) ? trimSlash(api) + '/' + url.slice(from.length) : url
}

// ---------------------------------------------------------------------------
// The server's key

function b64url(s: string): Uint8Array<ArrayBuffer> {
  const bin = atob(s.replaceAll('-', '+').replaceAll('_', '/'))
  const out = new Uint8Array(new ArrayBuffer(bin.length))
  for (let i = 0; i < bin.length; i++) out[i] = bin.charCodeAt(i)
  return out
}
function rawKey(key: string): Uint8Array<ArrayBuffer> | null {
  if (!key.startsWith('ed25519:')) return null
  try {
    const raw = b64url(key.slice(8))
    return raw.length === 32 ? raw : null
  } catch {
    return null
  }
}

/** What people compare: the first 16 bytes of the key's SHA-256, from the key itself. */
export async function fingerprintOf(key: string): Promise<string> {
  const raw = rawKey(key)
  if (!raw) return ''
  const h = new Uint8Array(await crypto.subtle.digest('SHA-256', raw)).slice(0, 16)
  const hex = [...h].map((b) => b.toString(16).padStart(2, '0')).join('')
  return hex.match(/.{4}/g)!.join(':')
}

/** What the signature covers (spec §5.4), one field per line. */
export function signedText(st: Statement): string {
  const spki = [...(st.spki || [])].sort().join(',')
  return ['HCP-TLS-v1', (st.host || '').toLowerCase(), st.tls || '', st.binding || '-', spki || '-', String(st.time || 0)].join('\n')
}

/** A Host value without its port, lowercase. */
function bare(h: string): string {
  h = h.trim().toLowerCase()
  if (h.startsWith('[')) return h.slice(1, h.indexOf(']'))
  const i = h.indexOf(':')
  if (i >= 0 && i === h.lastIndexOf(':')) h = h.slice(0, i)
  return h.endsWith('.') ? h.slice(0, -1) : h
}

export type Verdict = 'ok' | 'other' | 'bad' | 'unsupported'

/**
 * Is this statement the server's (the holder of `key`), for `host`, now? With
 * `route`, also: that server ends TLS there itself, with the certificate it
 * listed. `unsupported`: this browser can't check Ed25519; not a yes.
 */
export async function verify(st: Statement | null, key: string, host: string, now: number, route?: LocalAddress): Promise<Verdict> {
  if (!st || !st.sig || !st.key) return 'bad'
  if (st.key !== key) return 'other'
  const raw = rawKey(key)
  if (!raw) return 'bad'
  let signed = false
  try {
    const k = await crypto.subtle.importKey('raw', raw, { name: 'Ed25519' }, false, ['verify'])
    signed = await crypto.subtle.verify({ name: 'Ed25519' }, k, b64url(st.sig), new TextEncoder().encode(signedText(st)))
  } catch (e) {
    return (e as Error).name === 'NotSupportedError' ? 'unsupported' : 'bad'
  }
  if (!signed || !st.host || bare(st.host) !== bare(host) || Math.abs(now - (st.time || 0)) > 300) return 'bad'
  if (route && (st.tls !== 'server' || !route.spki?.length || !route.spki.every((p) => st.spki?.includes(p)))) return 'bad'
  return 'ok'
}

/** A pairing code for a phone (spec §4.1): an address of the server and its key. Not a secret. */
export function pairingCode(url: string, key: string): string {
  const json = new TextEncoder().encode(JSON.stringify({ url, key }))
  return 'hcppair1:' + btoa(String.fromCharCode(...json)).replaceAll('+', '-').replaceAll('/', '_').replaceAll('=', '')
}

const HOME_SUFFIX = ['.local', '.lan', '.home', '.internal', '.home.arpa']

/** Does this address look like one inside a home (an IP address, or a name only a home network has)? */
export function homeHost(host: string): boolean {
  const h = host.toLowerCase()
  if (h === 'localhost') return false
  return h.startsWith('[') || !h.includes('.') || /^[0-9.]+$/.test(h) || HOME_SUFFIX.some((s) => h.endsWith(s))
}
