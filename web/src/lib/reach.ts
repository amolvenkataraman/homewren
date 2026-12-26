// SPDX-License-Identifier: AGPL-3.0-or-later
//
// reach.ts: reach, contact rules, requests and choosing the protocol (spec
// §6.10). Pure helpers, unit-tested in test/reach.test.ts; the screens call
// the API themselves.

import type { Conversation, Reach } from './types'

/** One way to reach an address (GET /lookup). */
export interface LookupOption {
  network: string
  addr: string
  trust: 'local' | 'paired' | 'open' | 'bridge'
  level: string
  available: boolean
  preferred?: boolean
  display_name?: string
  why?: string
  code?: string
  /** A bridged address's option: the person's own bridge for that network (§10.5). */
  bridge?: { id: string; name: string; net: string; user: string; level?: string }
}

export interface LookupResult {
  addr: string
  options: LookupOption[]
}

export interface NetworkRule {
  network: string
  label: string
  bridge?: string
  strangers: Strangers
  contacts: boolean
  paired?: boolean
  reachable: boolean
}

export type Strangers = 'requests' | 'refuse' | 'allow'

export interface AllowEntry {
  network: string
  match: string
  created_at: string
}

export interface ContactRules {
  reach: Reach
  networks: NetworkRule[]
  allow: AllowEntry[]
}

export interface RequestInfo {
  conv: Conversation
  from: { addr: string; display_name: string; network?: string; trust?: string }
  at: string
  count: number
  preview: { id: string; n: number; from: string; text: string; at: string }[]
}

const SCHEME = /^(xmpp|hfcp):/i

/** An address as people read it: without a network scheme (xmpp:bob@x → bob@x). */
export function displayAddr(addr: string | null | undefined): string {
  return (addr || '').replace(SCHEME, '')
}

/**
 * The network an address names: its scheme, "hfcp" for a plain qualified
 * address, "local" for a bare username. A bridged member names their
 * bridge's network.
 */
export function networkOf(addr: string | null | undefined, m?: { network?: string; bridged?: { net?: string } }): string {
  if (m?.bridged?.net) return m.bridged.net.toLowerCase()
  if (m?.network) return m.network.toLowerCase()
  const a = (addr || '').trim().toLowerCase()
  const s = a.match(SCHEME)
  if (s) return s[1]
  return a.includes('@') ? 'hfcp' : 'local'
}

/**
 * Whether a search box holds an address on another server (worth a lookup)
 * rather than a name to search for here.
 */
export function looksRemote(q: string, ownDomain?: string | null): boolean {
  const a = displayAddr(q.trim().toLowerCase())
  const m = a.match(/^([a-z0-9._+-]+)@([a-z0-9-]+(\.[a-z0-9-]+)+)$/)
  if (!m) return false
  return !ownDomain || m[2] !== ownDomain.toLowerCase()
}

/** The option apps preselect: the preferred one, else the first available. */
export function defaultOption(opts: LookupOption[] | null | undefined): LookupOption | null {
  const ok = (opts || []).filter((o) => o.available)
  return ok.find((o) => o.preferred) || ok[0] || null
}

/**
 * The protocol picker's state (the mobile design's nc-proto-* screens):
 * lookup (asking), choose (several ways), single (one way), paired (only
 * HFCP, to a paired server), none (no way), error (couldn't check).
 */
export type PickerState = 'lookup' | 'choose' | 'single' | 'paired' | 'none' | 'error'

export function pickerState(r: LookupResult | null, loading: boolean, failed?: boolean): PickerState {
  if (loading) return 'lookup'
  if (failed || !r) return 'error'
  const ok = r.options.filter((o) => o.available)
  if (!ok.length) {
    const down = r.options.filter((o) => o.code === 'federation.unavailable')
    return down.length && r.options.every((o) => o.code === 'federation.unavailable' || o.code === 'xmpp.off') ? 'error' : 'none'
  }
  if (ok.length > 1) return 'choose'
  return ok[0].network === 'hfcp' && ok[0].trust === 'paired' ? 'paired' : 'single'
}

/** A short name for an option: "HFCP · paired server", "XMPP · another network". */
export function optionLabel(o: LookupOption): string {
  if (o.network === 'hfcp') {
    if (o.trust === 'local') return 'HFCP · on this server'
    return o.trust === 'paired' ? 'HFCP · paired server' : 'HFCP · unverified server'
  }
  if (o.network === 'xmpp') return 'XMPP · another network'
  if (o.trust === 'bridge') return `${o.bridge?.name || o.network.charAt(0).toUpperCase() + o.network.slice(1)} · your bridge`
  return o.network.charAt(0).toUpperCase() + o.network.slice(1)
}

/** One line for a request in a list: "Dave: hello there" (no text: a count). */
export function requestLine(r: RequestInfo): string {
  const who = r.from.display_name || displayAddr(r.from.addr)
  const first = r.preview.find((p) => p.text.trim())
  if (first) return `${who}: ${first.text.trim().replace(/\s+/g, ' ')}`
  if (r.count > 0) return `${who} sent ${r.count === 1 ? 'a message' : r.count + ' messages'}`
  return r.conv.type === 'group' ? `${who} added you to ${r.conv.title || 'a group'}` : `${who} wants to chat`
}

/** What each reach means, for admins and the person themselves. */
export const REACH_TEXT: Record<Reach, string> = {
  local: 'People on this server only',
  verified: 'People here and on paired servers',
  servers: 'People here and on other servers, no bridges',
  open: 'Everyone, bridged networks too',
}

export const STRANGERS_TEXT: Record<Strangers, string> = {
  requests: 'Ask me first (Requests)',
  refuse: "Don't let them reach me",
  allow: 'Let them message me',
}
