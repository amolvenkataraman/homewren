// SPDX-License-Identifier: AGPL-3.0-or-later
//
// guard.ts: this page talks to its server and nothing else (spec §5.4).
// Calls included: their media goes to the same server (spec §6.9).
//
// Two layers:
//  1. A runtime guard. installGuard() wraps fetch, WebSocket, XMLHttpRequest,
//     EventSource and sendBeacon for the whole page:
//     a request to any other origin, or to any host in a refuse category of
//     the third-party list, throws and is logged with console.error.
//     RTCPeerConnection drops every ICE server (no STUN or TURN, spec §6.9).
//     Warn-category hosts (tunnels, app hosting, cloud) get no exception:
//     they're reachable only if they are the server, and then shown as a
//     warning (tpwarn.ts).
//  2. The browser's own enforcement. Once the server is known, narrowCsp()
//     adds a second Content-Security-Policy <meta> that limits connect-src,
//     img-src and media-src to the server's origins. A second policy can only
//     narrow the first (index.html keeps its own), and a policy can't be
//     removed or widened without reloading, so signing out reloads the page
//     (App.tsx) and the next server starts clean.

import { ThirdPartyError, normalizeHost, refused } from './thirdparty'

/** A request to somewhere that isn't this server. */
export class RefusedError extends Error {
  constructor(message: string) {
    super(message)
    this.name = 'RefusedError'
  }
}

const SELF = location.origin
let server: string[] = [] // http(s) origins of the signed-in server (origin and API)
let pending: string[] = [] // a server being looked at on the sign-in screen
let refusedHandler: (err: Error) => void = () => {}

/** Where to report a refusal that involves our own server. */
export function onServerRefused(fn: (err: Error) => void) {
  refusedHandler = fn
}
export function reportServerRefused(err: Error) {
  console.error('[homewren] refused:', err.message)
  refusedHandler(err)
}

/** ws→http, wss→https; the origin to compare. Null if not a network URL. */
function httpOrigin(u: URL): string | null {
  const p = u.protocol === 'ws:' ? 'http:' : u.protocol === 'wss:' ? 'https:' : u.protocol
  if (p !== 'http:' && p !== 'https:') return null
  return `${p}//${u.host}`
}
function originOf(url: string): string {
  const u = new URL(url, location.href)
  return httpOrigin(u) || u.origin
}

/** The signed-in server (its origin, API base and local addresses, spec §4.1). Empty to forget it. */
export function trustServer(origin: string | null, api?: string | null, local: string[] = []) {
  server = origin ? [...new Set([originOf(origin), ...(api ? [originOf(api)] : []), ...local.map(originOf)])] : []
  pending = []
}
/** A server the sign-in screen is about to contact (already checked against the list). */
export function trustPending(origin: string, api?: string) {
  pending = [...new Set([originOf(origin), ...(api ? [originOf(api)] : [])])]
}
/** Is this URL on the signed-in server (or the one being signed in to)? */
export function isServerUrl(url: string): boolean {
  try {
    const o = originOf(url)
    return server.includes(o) || pending.includes(o)
  } catch {
    return false
  }
}
/** The server's origins this page can reach now: once the policy below is set, only those it names. */
export function serverOrigins(): string[] {
  return cspApplied === 'none' ? server : server.filter((o) => named.includes(o))
}

/** Throw unless url may be contacted. Also used by the app before it connects. */
export function checkUrl(url: string | URL, what = 'connect to'): void {
  let u: URL
  try {
    u = new URL(String(url), location.href)
  } catch {
    throw new RefusedError(`Refused to ${what} an invalid address.`)
  }
  if (u.protocol === 'blob:' || u.protocol === 'data:') return
  const o = httpOrigin(u)
  if (!o) throw new RefusedError(`Refused to ${what} ${u.protocol} addresses.`)
  const listed = refused(u.hostname)
  if (listed) {
    const err = new ThirdPartyError(normalizeHost(u.hostname), listed)
    // Our own server turned out to be listed (e.g. the server's list grew).
    if (server.includes(o)) reportServerRefused(err)
    throw err
  }
  if (o === SELF || server.includes(o) || pending.includes(o)) return
  throw new RefusedError(`Refused to ${what} ${u.host}: Chat only talks to your own server${server[0] ? ` (${new URL(server[0]).host})` : ''}.`)
}

function refuse(err: unknown): never {
  console.error('[homewren] blocked:', (err as Error).message)
  throw err
}
function guarded(url: string | URL, what?: string) {
  try {
    checkUrl(url, what)
  } catch (err) {
    refuse(err)
  }
}

let installed = false
/** Wrap the page's network APIs. Call once, before anything else runs. */
export function installGuard() {
  if (installed) return
  installed = true
  const w = window as typeof window & { __homewrenGuard?: boolean }
  w.__homewrenGuard = true

  const realFetch = window.fetch.bind(window)
  window.fetch = (input: RequestInfo | URL, init?: RequestInit) => {
    const url = input instanceof Request ? input.url : String(input)
    try {
      checkUrl(url)
    } catch (err) {
      console.error('[homewren] blocked:', (err as Error).message)
      return Promise.reject(err)
    }
    return realFetch(input, init)
  }

  const RealWS = window.WebSocket
  class GuardedWebSocket extends RealWS {
    constructor(url: string | URL, protocols?: string | string[]) {
      guarded(url)
      super(url, protocols)
    }
  }
  window.WebSocket = GuardedWebSocket

  const open = XMLHttpRequest.prototype.open as (this: XMLHttpRequest, ...a: unknown[]) => void
  XMLHttpRequest.prototype.open = function (this: XMLHttpRequest, ...a: unknown[]) {
    guarded(a[1] as string)
    return open.apply(this, a)
  } as typeof XMLHttpRequest.prototype.open

  if ('EventSource' in window) {
    const RealES = window.EventSource
    window.EventSource = class extends RealES {
      constructor(url: string | URL, init?: EventSourceInit) {
        guarded(url)
        super(url, init)
      }
    }
  }
  if (navigator.sendBeacon) {
    const beacon = navigator.sendBeacon.bind(navigator)
    navigator.sendBeacon = (url: string | URL, data?: BodyInit | null) => {
      guarded(url)
      return beacon(url, data)
    }
  }

  // No STUN or TURN, ever (spec §6.9): call media goes only to our own
  // server, so every peer connection gets an empty ICE server list.
  if ('RTCPeerConnection' in window) {
    const RealPC = window.RTCPeerConnection
    class GuardedPC extends RealPC {
      constructor(config?: RTCConfiguration) {
        super(filterIce(config))
      }
      setConfiguration(config?: RTCConfiguration) {
        return super.setConfiguration(filterIce(config))
      }
    }
    window.RTCPeerConnection = GuardedPC as typeof RTCPeerConnection
  }
}

/** The host in a stun:/turn: URL ("turns:host:443?transport=tcp", "stun:[::1]"). */
export function iceHost(url: string): string {
  const rest = url.replace(/^[a-z]+:/i, '').replace(/^\/\//, '').split('?')[0]
  return normalizeHost(rest)
}

/** Drop every ICE server (spec §6.9: clients pass an empty list), naming any third party. */
export function filterIce(config?: RTCConfiguration): RTCConfiguration | undefined {
  if (!config?.iceServers?.length) return config
  for (const srv of config.iceServers)
    for (const u of Array.isArray(srv.urls) ? srv.urls : [srv.urls]) {
      const e = refused(iceHost(u))
      console.error(`[homewren] blocked: ICE server ${u}${e ? ` is a third party (${e.host})` : ': calls use no STUN or TURN'}`)
    }
  return { ...config, iceServers: [] }
}

// ---------------------------------------------------------------------------
// Content-Security-Policy

let cspApplied: 'none' | 'exact' = 'none'
let named: string[] = [] // the origins that policy names

function sources(o: string): string[] {
  const u = new URL(o)
  return [o, `${u.protocol === 'https:' ? 'wss:' : 'ws:'}//${u.host}`]
}

/**
 * Add the page's CSP for the signed-in server: its origins, exactly. Once
 * per page (a policy can't be widened later).
 */
export function narrowCsp() {
  if (!server.length || cspApplied !== 'none') return
  for (const o of server) if (refused(new URL(o).hostname)) return // never name a refused host
  const conn = new Set<string>(["'self'"])
  for (const o of server) for (const s of sources(o)) conn.add(s)
  const img = new Set<string>(["'self'", 'blob:', 'data:', ...server])
  const policy = [`connect-src ${[...conn].join(' ')}`, `img-src ${[...img].join(' ')}`, `media-src ${["'self'", 'blob:', 'mediastream:', ...server].join(' ')}`].join('; ')
  const meta = document.createElement('meta')
  meta.httpEquiv = 'Content-Security-Policy'
  meta.content = policy
  meta.dataset.homewren = 'exact'
  document.head.append(meta)
  cspApplied = 'exact'
  named = [...server]
}
export function cspState() {
  return cspApplied
}
