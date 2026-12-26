// SPDX-License-Identifier: AGPL-3.0-or-later
//
// api.ts: talking to an HFCP server.
//
// The client is a standalone app, like a webmail client: the user names a
// server on the login screen, we fetch <origin>/.well-known/hfcp and use its
// `api` value as the base URL for every call. All calls are cross-origin
// fetches with a bearer token (no cookies). The server, API base and token
// are kept in localStorage (prototype); logging out forgets the token but
// keeps the server as the default for next time, and a hash that says this
// browser signed in before (rememberDevice).

import type { Discovery, User } from './types'
import type { LocalAccess, LocalAddress } from './addresses'
import { rememberDevice } from './knowndevice'
import { RefusedError, reportServerRefused, trustPending, trustServer } from './guard'
import { ThirdPartyError, assertNotRefused, normalizeHost, refused, setServerList, type BlockedEntry } from './thirdparty'

/** An error answer from the server: {"error":{"code","message"}} (spec §9). */
export class ApiError extends Error {
  status: number
  code: string
  constructor(status: number, code: string, message: string) {
    super(message)
    this.status = status
    this.code = code
  }
}

/** The request never got an HTTP answer (offline, DNS, refused, CORS…). */
export class NetworkError extends Error {}

/** Worth retrying with the same request (sends are idempotent by txn). */
export function isRetryable(err: unknown): boolean {
  return err instanceof NetworkError || (err instanceof ApiError && err.status >= 500)
}

export interface Session {
  origin: string // e.g. "https://chat.home.example"
  api: string // e.g. "https://chat.home.example/v1" (from discovery)
  /** What the server's file URLs begin with, when that isn't `api`: a server at home without a public address. */
  files?: string
  token: string
  deviceId: string
  user: User
  /** The discovery document as last fetched. */
  disc: Discovery
  /** The same server's local addresses (spec §4.1); absent in sessions from before them. */
  local?: LocalAccess
}

const SESSION_KEY = 'homewren.session'
const SERVER_KEY = 'homewren.lastServer'

let session: Session | null = loadSession()
let unauthorized: (err: ApiError) => void = () => {}
// The local address in use (routes.ts checked it), or null for the public one. Never kept across a reload.
let route: LocalAddress | null = null
if (session) trust(session)

/** What this page may contact: the server, at each of its addresses with a certificate of its own. */
function trust(s: Session) {
  trustServer(s.origin, s.api, s.local?.routes.filter((r) => r.kind === 'pinned').map((r) => r.url))
}

/** The API base in use: the public one, or a local address while the internet is down (spec §4.1). */
export function apiBase(): string {
  return route ? route.url + '/v1' : session?.api || ''
}
export function currentRoute(): LocalAddress | null {
  return route
}
/** Moves requests to a checked local address, or back (routes.ts only). */
export function useRoute(r: LocalAddress | null) {
  route = r
}

function loadSession(): Session | null {
  try {
    const s = JSON.parse(localStorage.getItem(SESSION_KEY) || 'null')
    return s && s.token && s.api ? s : null
  } catch {
    return null
  }
}

export function getSession(): Session | null {
  return session
}

export function saveSession(s: Session) {
  session = s
  trust(s)
  localStorage.setItem(SESSION_KEY, JSON.stringify(s))
  localStorage.setItem(SERVER_KEY, s.origin)
  void rememberDevice(s.origin, s.user.addr, s.token)
}

export function updateSessionUser(user: User) {
  if (session) saveSession({ ...session, user })
}

/** Forget the token (and everything else about the session), keep the server. */
export function clearSession() {
  session = null
  route = null
  trustServer(null)
  localStorage.removeItem(SESSION_KEY)
}

export function lastServer(): string {
  return localStorage.getItem(SERVER_KEY) || ''
}

/** Called once by the app: what to do when any call answers 401. */
export function onUnauthorized(fn: (err: ApiError) => void) {
  unauthorized = fn
}
export function triggerUnauthorized(err: ApiError) {
  unauthorized(err)
}

// ---------------------------------------------------------------------------
// Discovery

/**
 * Turn what the user typed into candidate origins. Without a scheme we use
 * https:// only: we never silently downgrade to plaintext. A user who wants
 * http:// (a test server) types it.
 */
export function serverOrigin(input: string): string {
  let s = input.trim()
  if (!s) throw new Error('Enter your server’s address.')
  if (!/^[a-z][a-z0-9+.-]*:\/\//i.test(s)) s = 'https://' + s
  let u: URL
  try {
    u = new URL(s)
  } catch {
    throw new Error('That doesn’t look like a server address.')
  }
  if (/[\s%]/.test(u.hostname) || /\s/.test(s)) throw new Error('That doesn’t look like a server address.')
  if (u.protocol !== 'https:' && u.protocol !== 'http:') throw new Error('Use an https:// address.')
  return u.origin
}

/** Is this a refusal of a third party (ours, or the server's transport.third_party)? */
export function isThirdPartyRefusal(err: unknown): err is Error {
  return err instanceof ThirdPartyError || (err instanceof ApiError && err.code === 'transport.third_party')
}

export async function discover(origin: string, signal?: AbortSignal): Promise<Discovery> {
  // A server on a refused host is refused before anything is sent to it (spec §5.4).
  assertNotRefused(origin)
  trustPending(origin)
  let res: Response
  try {
    res = await fetch(origin + '/.well-known/hfcp', { cache: 'no-store', signal, credentials: 'omit' })
  } catch (e) {
    if ((e as Error).name === 'AbortError' || e instanceof RefusedError || e instanceof ThirdPartyError) throw e
    throw new NetworkError(`Couldn’t reach ${origin}. Check the address and that the server is running.`)
  }
  if (!res.ok) {
    const err = await res.json().catch(() => null)
    if (err?.error?.code) throw new ApiError(res.status, err.error.code, err.error.message || `${origin} answered ${res.status}.`)
    throw new Error(`${origin} answered ${res.status}: is it an HFCP server?`)
  }
  let d: Discovery
  try {
    d = await res.json()
  } catch {
    throw new Error(`${origin} isn’t an HFCP server (no discovery document).`)
  }
  if (!d || typeof d.hfcp !== 'string') throw new Error(`${origin} isn’t an HFCP server.`)
  // `api` is normally absolute; resolve a relative one against the origin.
  d.api = new URL(d.api || '/v1', origin + '/').href.replace(/\/+$/, '')
  if (new URL(origin).protocol === 'https:' && new URL(d.api).protocol !== 'https:') {
    throw new Error('The server’s discovery document points at an unencrypted API. Refusing to downgrade.')
  }
  assertNotRefused(d.api)
  trustPending(origin, d.api)
  // The server's own additions to the list (public), then check both again.
  await loadBlockedHosts(d.api, signal)
  assertNotRefused(origin)
  assertNotRefused(d.api)
  return d
}

/**
 * GET /blocked-hosts: the list as the server enforces it (built-in plus the
 * admin's additions). Kept in memory; we enforce the union with our own.
 * A server without the endpoint leaves us with the built-in list.
 */
export async function loadBlockedHosts(base = apiBase(), signal?: AbortSignal): Promise<void> {
  if (!base) return
  try {
    const res = await fetch(base + '/blocked-hosts', { cache: 'no-store', signal, credentials: 'omit' })
    if (!res.ok) return
    setServerList((await res.json()) as { version: string; categories: Record<string, string>; hosts: BlockedEntry[] })
  } catch (e) {
    if ((e as Error).name === 'AbortError' || e instanceof RefusedError || e instanceof ThirdPartyError) throw e
  }
}

/** Refresh the list (on reconnect) and make sure our own server isn't on it. */
export async function refreshBlockedHosts(): Promise<void> {
  const s = session
  if (!s) return
  await loadBlockedHosts().catch(() => {})
  for (const u of [s.origin, s.api]) {
    const host = normalizeHost(u)
    const e = refused(host)
    if (e) reportServerRefused(new ThirdPartyError(host, e))
  }
}

// ---------------------------------------------------------------------------
// Requests

export interface RequestOpts {
  body?: unknown
  query?: Record<string, string | number | undefined | null>
  raw?: Blob
  contentType?: string
  headers?: Record<string, string>
  signal?: AbortSignal
  /** Base URL to use when there is no session yet (login, register). */
  base?: string
  /** Whether to send the token (and treat 401 as "session over"). */
  auth?: boolean
}

export async function api<T = any>(method: string, path: string, opts: RequestOpts = {}): Promise<T> { // eslint-disable-line @typescript-eslint/no-explicit-any
  const auth = opts.auth ?? true
  const base = opts.base ?? apiBase()
  if (!base) throw new ApiError(401, 'auth.required', 'Not signed in.')
  let url = base + path
  if (opts.query) {
    const q = new URLSearchParams()
    for (const [k, v] of Object.entries(opts.query)) if (v !== undefined && v !== null) q.set(k, String(v))
    const qs = q.toString()
    if (qs) url += '?' + qs
  }
  const headers: Record<string, string> = { ...opts.headers }
  if (auth && session) headers.Authorization = 'Bearer ' + session.token
  let body: BodyInit | undefined
  if (opts.raw) {
    body = opts.raw
    headers['Content-Type'] = opts.contentType || 'application/octet-stream'
  } else if (opts.body !== undefined) {
    body = JSON.stringify(opts.body)
    headers['Content-Type'] = 'application/json'
  }
  const sentWith = session?.token
  let res: Response
  try {
    res = await fetch(url, { method, headers, body, signal: opts.signal, cache: 'no-store', credentials: 'omit' })
  } catch (e) {
    if ((e as Error).name === 'AbortError' || e instanceof RefusedError || e instanceof ThirdPartyError) throw e
    throw new NetworkError('Can’t reach the server.')
  }
  if (res.status === 204) return null as T
  const text = await res.text()
  let data: any = null // eslint-disable-line @typescript-eslint/no-explicit-any
  if (text) {
    try {
      data = JSON.parse(text)
    } catch {
      data = null
    }
  }
  if (!res.ok) {
    const code = data?.error?.code || `http_${res.status}`
    const message = data?.error?.message || res.statusText || `Server error ${res.status}`
    const err = new ApiError(res.status, code, message)
    // A 401 on an authenticated call means the session is over, unless the
    // user already signed in again with a new token in the meantime.
    if (res.status === 401 && auth && sentWith && sentWith === session?.token) unauthorized(err)
    // The server refused a third party in the path (spec §5.4): block, like plaintext.
    if (code === 'transport.third_party') reportServerRefused(err)
    throw err
  }
  return data as T
}

/** A friendly name for this browser, sent as the device name at login. */
export function deviceName(): string {
  const ua = navigator.userAgent
  const browser = /Edg\//.test(ua) ? 'Edge' : /Firefox\//.test(ua) ? 'Firefox' : /Chrome\//.test(ua) ? 'Chrome' : /Safari\//.test(ua) ? 'Safari' : 'Browser'
  const os = /Android/.test(ua) ? 'Android' : /iPhone|iPad/.test(ua) ? 'iOS' : /Mac OS X/.test(ua) ? 'macOS' : /Windows/.test(ua) ? 'Windows' : /Linux/.test(ua) ? 'Linux' : ''
  return `${browser}${os ? ' on ' + os : ''} (web)`
}
