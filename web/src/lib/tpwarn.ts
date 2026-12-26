// SPDX-License-Identifier: AGPL-3.0-or-later
//
// tpwarn.ts: third parties people should know about (spec §5.4, "warn").
//
// A server on a tunnel, app host or cloud (or behind a proxy) is allowed:
// the operator chose it. People are told,
// once with a Continue/Cancel interstitial (remembered per server), and then
// by a small indicator that opens the explanation. A web client served
// from such a host says so once too.

import { useSyncExternalStore } from 'react'
import { categoryInfo, hostWarning, levelOf, warningKey, type TpWarning } from './thirdparty'
import type { Discovery } from './types'

let current: TpWarning[] = []
let version = 0
const listeners = new Set<() => void>()
function bump() {
  version++
  for (const fn of listeners) fn()
}
function subscribe(fn: () => void) {
  listeners.add(fn)
  return () => {
    listeners.delete(fn)
  }
}
/** The warnings for this page: the server's (once known) and this web client's. */
export function useWarnings(): TpWarning[] {
  useSyncExternalStore(subscribe, () => version)
  return current
}
export function warnings(): TpWarning[] {
  return current
}

function dedupe(list: TpWarning[]): TpWarning[] {
  const seen = new Set<string>()
  // A server that reports the list entry as the host ("ts.net") for a host we
  // already matched to that entry: the same warning.
  const entries = new Set(list.filter((w) => w.host && w.listed).map((w) => `${w.about}|${w.listed}`))
  return list.filter((w) => {
    const k = warningKey(w)
    if (seen.has(k)) return false
    if (w.host && !w.listed && entries.has(`${w.about}|${w.host}`)) return false
    seen.add(k)
    return true
  })
}

/** This web client itself served from a warn host? */
export function clientWarnings(): TpWarning[] {
  const w = hostWarning('client', location.hostname)
  return w ? [w] : []
}

/** What a server's address and discovery document tell us. */
export function serverWarnings(origin: string, d: Discovery | null): TpWarning[] {
  const out: TpWarning[] = []
  const s = hostWarning('server', origin)
  if (s) out.push(s)
  if (d?.api) {
    const a = hostWarning('server', d.api)
    if (a) out.push(a)
  }
  for (const w of d?.third_party?.warnings || []) {
    if (!w || typeof w.category !== 'string') continue
    const about = w.about === 'media' || w.about === 'proxy' || w.about === 'push' ? w.about : 'server'
    // The worse of the server's level and the category's in our list (a proxy rewriting discovery can't
    // soften a category we know). An older server sends none: a detected proxy always decrypted.
    const said = w.level === 'middleman' || w.level === 'compromised' ? w.level : about === 'proxy' ? 'compromised' : undefined
    const ours = categoryInfo()[w.category] ? levelOf(w.category) : undefined
    const level = said === 'compromised' || ours === 'compromised' ? 'compromised' : (said ?? ours ?? 'compromised')
    const detected = Array.isArray(w.detected) ? w.detected.filter((h): h is string => typeof h === 'string') : undefined
    out.push({ about, host: w.host || undefined, listed: w.listed || undefined, provider: w.provider || undefined, category: w.category, level, detected, why: w.why || '' })
  }
  // One per (about, host): our own lookup and the server's report of the same host count once.
  return dedupe(out)
}

/** Set the page's warnings for the signed-in server (or none). */
export function setServerWarnings(list: TpWarning[]) {
  current = dedupe([...clientWarnings(), ...list])
  bump()
}
/** Add one learnt later. */
export function addWarning(w: TpWarning | null) {
  if (!w || current.some((x) => warningKey(x) === warningKey(w))) return
  current = [...current, w]
  bump()
}

// Accepted warnings, per server (the client's own are per browser).
function storeKey(server: string) {
  return 'homewren.tpAccepted:' + server
}
function acceptedSet(server: string): Set<string> {
  try {
    return new Set(JSON.parse(localStorage.getItem(storeKey(server)) || '[]') as string[])
  } catch {
    return new Set()
  }
}
/** The warnings not yet accepted for this server ('' for the client alone). */
export function unaccepted(server: string, list: TpWarning[]): TpWarning[] {
  const acc = acceptedSet(server)
  const client = acceptedSet('client')
  return list.filter((w) => !(w.about === 'client' ? client : acc).has(warningKey(w)))
}
export function accept(server: string, list: TpWarning[]) {
  for (const [key, ws] of [
    [server, list.filter((w) => w.about !== 'client')],
    ['client', list.filter((w) => w.about === 'client')],
  ] as const) {
    if (!ws.length || !key) continue
    const acc = acceptedSet(key)
    for (const w of ws) acc.add(warningKey(w))
    try {
      localStorage.setItem(storeKey(key), JSON.stringify([...acc]))
    } catch {
      /* private mode */
    }
  }
  bump()
}

current = clientWarnings()
