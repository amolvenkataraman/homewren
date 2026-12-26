// SPDX-License-Identifier: AGPL-3.0-or-later
//
// routes.ts: staying connected when the internet is down (spec §4.1).
//
// The public address is the normal one. When it can't be reached, Chat tries
// the server's local addresses whose certificate the person accepted in this
// browser, and goes on there with the same token, the same place in the
// events and the same unsent messages. It moves back when the public address
// answers again. No token is sent to an address before the statement there
// (GET /tls-binding) is signed by the key Chat holds.

import { apiBase, currentRoute, getSession, saveSession, useRoute, api, ApiError } from './api'
import { adopt, newNonce, ready, verify, type AddressList, type LocalAddress, type Statement, type Verdict } from './addresses'
import { serverOrigins } from './guard'

const PROBE_MS = 4000
const BACK_MS = 60_000

let busy: Promise<boolean> | null = null
let timer: ReturnType<typeof setInterval> | undefined
let moved: () => void = () => {}
let inCall: () => boolean = () => false

/** What to do after moving to another address (reconnect), and whether a call is on (then it stays put). */
export function onMoved(fn: () => void, call: () => boolean) {
  moved = fn
  inCall = call
}

/** Asks who answers there. Null: nothing did; an empty statement: something else than an HFCP server. */
async function statement(base: string, nonce: string): Promise<Statement | null> {
  const ctl = new AbortController()
  const t = setTimeout(() => ctl.abort(), PROBE_MS)
  try {
    const res = await fetch(base + '/tls-binding?nonce=' + nonce, { cache: 'no-store', credentials: 'omit', signal: ctl.signal })
    return res.ok ? ((await res.json().catch(() => ({}))) as Statement) : {}
  } catch {
    return null // nothing answered (or the browser doesn't accept its certificate)
  } finally {
    clearTimeout(t)
  }
}

export type Tested = Verdict | 'unreachable' | 'reload'

/** Is it our server that answers at this local address? Sends no token. */
export async function test(route: LocalAddress): Promise<Tested> {
  const key = getSession()?.local?.key
  if (!key) return 'bad'
  // This page's policy was fixed before the address was known (guard.ts): it takes a reload to include it.
  if (!serverOrigins().includes(new URL(route.url).origin)) return 'reload'
  const nonce = newNonce()
  const st = await statement(route.url + '/v1', nonce)
  if (!st) return 'unreachable'
  return verify(st, key, new URL(route.url).host, Date.now() / 1000, nonce, route)
}

/**
 * This server itself answers at the public address. Any other answer (the
 * 502 of a proxy that has lost it, a hotel's sign-in page) is no reason to
 * leave a local address that works.
 */
async function publicWorks(): Promise<boolean> {
  const s = getSession()
  if (!s?.local?.key) return false // no local address to choose from either
  const nonce = newNonce()
  const got = await verify(await statement(s.api, nonce), s.local.key, null, Date.now() / 1000, nonce)
  // A browser that can't check the signature goes by the key it names.
  return got === 'ok' || got === 'unsupported'
}

/**
 * The address in use stopped working: find one that does. True when Chat
 * moved (the caller then connects at once).
 */
export function findWay(): Promise<boolean> {
  busy ??= look().finally(() => {
    busy = null
  })
  return busy
}

async function look(): Promise<boolean> {
  const s = getSession()
  const options = ready(s?.local)
  if (!s || !options.length) return false
  const from = apiBase()
  if (currentRoute() || !(await publicWorks())) {
    const answers = await Promise.all(options.map(async (r) => ((await test(r)) === 'ok' ? r : null)))
    const near = answers.find((r) => r)
    if (near) useRoute(near)
    else if (currentRoute() && (await publicWorks())) useRoute(null)
  }
  if (apiBase() === from) return false
  watch()
  moved()
  return true
}

/** On a local address: go back once the public one works again, except during a call. */
function watch() {
  clearInterval(timer)
  if (!currentRoute()) return
  timer = setInterval(() => {
    if (!currentRoute()) return clearInterval(timer)
    if (inCall() || document.visibilityState !== 'visible') return
    void publicWorks().then((ok) => {
      if (!ok || !currentRoute() || inCall()) return
      useRoute(null)
      watch()
      moved()
    })
  }, BACK_MS)
}

/** Read the server's addresses again (after sign-in and on every reconnect) and keep them for later. */
export async function refreshAddresses(): Promise<void> {
  const before = getSession()
  if (!before) return
  let list: AddressList
  try {
    list = await api<AddressList>('GET', '/addresses', { signal: AbortSignal.timeout(PROBE_MS) })
  } catch (err) {
    if (!(err instanceof ApiError && err.status === 404)) return
    list = { key: before.local?.key || '', addresses: [] } // a server without local access
    if (!list.key) return
  }
  const s = getSession()
  if (!s || s.token !== before.token) return
  const next = adopt(s, list)
  if (JSON.stringify(next) === JSON.stringify(s)) return
  // Signed in at a local address: Chat stays there for now, though the session is the public one's.
  const here = next.origin !== s.origin ? next.local?.routes.find((r) => r.url === s.origin) : undefined
  saveSession(next)
  if (here) {
    useRoute(here)
    watch()
  }
}

/** The person accepted the address's certificate in this browser, and it works. */
export function accept(route: LocalAddress, compared: boolean) {
  const s = getSession()
  if (!s?.local) return
  saveSession({ ...s, local: { ...s.local, accepted: { ...s.local.accepted, [route.url]: { cert: route.cert_sha256 || '', compared } } } })
}
export function forget(route: LocalAddress) {
  const s = getSession()
  if (!s?.local) return
  const accepted = { ...s.local.accepted }
  delete accepted[route.url]
  saveSession({ ...s, local: { ...s.local, accepted } })
}
