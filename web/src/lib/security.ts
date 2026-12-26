// SPDX-License-Identifier: AGPL-3.0-or-later
//
// security.ts: a conversation's lock (five levels), from the server's
// `security` object on the conversation, combined with the account's
// connection lock (green/amber/red, ThirdParty.tsx).
//
//   local        dark green  "Local only": everyone is on your server.
//   secure       green       "Secure": only servers you've verified.
//   platform     yellow      "Another network": XMPP, Matrix, a bridge, or
//                            an HFCP server you haven't paired ("Unverified server").
//   middleman    amber       "Third party in the path": a tunnel or cloud host
//                            that keeps TLS end to end (sees who and when).
//   compromised  red         "Not secure": no encryption, a refused host, or a
//                            provider that decrypts (Cloudflare, ngrok HTTP).
//
// The header shows the worst of the conversation's level and the account's:
// red > amber > yellow > green > dark green. A green account adds nothing
// (it can't make a local-only chat less local); amber and red always show.
//
// No runtime imports, so `npm test` can run it under plain Node.

import type { Conversation } from './types'

export type ConvLevel = 'local' | 'secure' | 'platform' | 'middleman' | 'compromised'
/** Worst last. */
export const LEVELS: readonly ConvLevel[] = ['local', 'secure', 'platform', 'middleman', 'compromised']

export interface SecurityParty {
  kind?: string
  name?: string
  host?: string
  level?: ConvLevel | string
  why?: string
}
export interface ConvSecurity {
  level?: ConvLevel | string
  parties?: SecurityParty[]
}

const rank = (l: string | undefined) => {
  const i = LEVELS.indexOf(l as ConvLevel)
  return i < 0 ? -1 : i
}

/** The worse of two levels. */
export function worst(a: ConvLevel, b: ConvLevel): ConvLevel {
  return rank(b) > rank(a) ? b : a
}

type ConvLike = Partial<Pick<Conversation, 'federation' | 'members' | 'bridges'>> & { security?: ConvSecurity | null }

/**
 * The conversation's own level. Fails closed: without a `security` object
 * (an older server, or a reply that lost it) nothing vouches for the chat, so
 * it reads as platform ("Another network": yellow, never green). An unknown
 * level from a newer server reads as platform too (not green, not alarming).
 */
export function convLevel(c: ConvLike | null | undefined): ConvLevel {
  const l = c?.security?.level
  if (l) return rank(l) >= 0 ? (l as ConvLevel) : 'platform'
  return 'platform'
}

/**
 * The account's connection lock (spec §5.4): red when the connection isn't
 * encrypted, the media server is refused or unencrypted, or any third party
 * in the path decrypts the traffic (it can read every message, though the
 * operator chose it and it stays allowed); amber when the only third parties
 * keep TLS end to end; green otherwise.
 */
export function accountLevel(a: { encrypted: boolean; mediaBad?: boolean; pageInsecure?: boolean; warnings: { level?: string }[] }): 'green' | 'amber' | 'red' {
  if (!a.encrypted || a.mediaBad || a.pageInsecure) return 'red'
  if (a.warnings.some((w) => w.level !== 'middleman')) return 'red'
  return a.warnings.length ? 'amber' : 'green'
}

// ---------------------------------------------------------------------------
// The loopback test-mode display exception (spec §5.4, decided 2026-12-15).
//
// A server in test mode (plain http, `-insecure-plaintext-for-testing`,
// announced as discovery `insecure`) reached at a loopback address shows as a
// normal secure connection: no test-mode banner, no red for the plain http.
// Loopback traffic never leaves the device (a phone's `adb reverse` carries it
// over the USB cable), which is also why browsers treat localhost as a secure
// context. A testing aid, not a security claim: the server still needs its
// flag, and every other reason the lock drops still applies.
//
// Loopback is decided on the parsed URL's hostname, exactly: `localhost`,
// 127.0.0.0/8 and [::1]. The URL parser normalises IP spellings (127.1,
// 0x7f.0.0.1, [0:0:0:0:0:0:0:1]) before we look. Never `*.localhost` (a
// resolver may send it to DNS), 0.0.0.0, look-alike names (localhost.evil.com,
// 127.0.0.1.nip.io) or a URL with userinfo.

const IPV4_LOOPBACK = /^127\.(25[0-5]|2[0-4]\d|1\d\d|[1-9]?\d)\.(25[0-5]|2[0-4]\d|1\d\d|[1-9]?\d)\.(25[0-5]|2[0-4]\d|1\d\d|[1-9]?\d)$/

/** Is this hostname (as `new URL(...).hostname` gives it) a loopback address? */
export function isLoopbackHost(hostname: string): boolean {
  const h = (hostname || '').toLowerCase()
  return h === 'localhost' || h === '[::1]' || h === '::1' || IPV4_LOOPBACK.test(h)
}

/** Does this URL name a loopback host? Parsed first; a URL with userinfo never does. */
export function isLoopbackUrl(url: string | null | undefined): boolean {
  if (!url) return false
  let u: URL
  try {
    u = new URL(url)
  } catch {
    return false
  }
  if (u.username || u.password || !/^(https?|wss?):$/.test(u.protocol)) return false
  return isLoopbackHost(u.hostname)
}

/**
 * Is the test-mode treatment waived for a session at `origin`? Only when the
 * server announces test mode and is reached at a loopback address, and so is
 * its API (discovery `api`) unless that is https or relative.
 */
export function testModeWaived(origin: string | null | undefined, disc: { insecure?: boolean; api?: string } | null | undefined): boolean {
  if (!disc?.insecure || !isLoopbackUrl(origin)) return false
  const api = disc.api
  if (!api || !/^[a-z][a-z0-9+.-]*:/i.test(api)) return true
  return isLoopbackUrl(api) || api.toLowerCase().startsWith('https:')
}

/** Is the connection to the server encrypted, or covered by the loopback test-mode exception? */
export function connectionSecure(origin: string, disc: { insecure?: boolean; api?: string } | null | undefined): boolean {
  return (origin.startsWith('https:') && !disc?.insecure) || testModeWaived(origin, disc)
}

/**
 * Was this page itself delivered securely? The app's own code and the token
 * it keeps are only as safe as the page: served over plain http from anything
 * but a loopback address, anyone on the network could change the app and read
 * every message, however well the server's connection is encrypted. Browsers
 * call loopback http a secure context too; the hostname check covers browsers
 * that don't (and tests, which have no window).
 */
export function pageSecure(page: { isSecureContext?: boolean; hostname?: string } | null | undefined): boolean {
  if (!page) return true
  return !!page.isSecureContext || isLoopbackHost(page.hostname || '')
}

/** The account's connection lock as a conversation level: green imposes nothing. */
export function fromAccount(a: 'green' | 'amber' | 'red'): ConvLevel {
  return a === 'red' ? 'compromised' : a === 'amber' ? 'middleman' : 'local'
}

/** What a conversation's header shows: the worst of the conversation and the account. */
export function effectiveLevel(c: ConvLike | null | undefined, account: 'green' | 'amber' | 'red'): ConvLevel {
  return worst(convLevel(c), fromAccount(account))
}

/** Unpaired HFCP servers are "Unverified server", other platforms "Another network". */
export function platformLabel(parties: SecurityParty[] = []): string {
  const p = parties.filter((x) => x.level === 'platform')
  const unverified = (x: SecurityParty) => /^(hfcp|server|unverified|unverified_server)$/i.test(x.kind || '')
  return p.length > 0 && p.every(unverified) ? 'Unverified server' : 'Another network'
}

export const LEVEL_TEXT: Record<ConvLevel, { label: string; line: string }> = {
  local: { label: 'Local only', line: 'Everyone here is on your server. Nothing leaves it.' },
  secure: { label: 'Secure', line: 'Only servers you’ve verified.' },
  platform: { label: 'Another network', line: 'Messages here also go to another network, whose servers see them.' },
  middleman: { label: 'Third party in the path', line: 'Someone in the path can see metadata, but not messages: who talks, and when, but not what’s said.' },
  compromised: { label: 'Not secure', line: 'Messages here go through a server Chat can’t trust, or a provider that can read them.' },
}
