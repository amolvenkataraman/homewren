// SPDX-License-Identifier: AGPL-3.0-or-later
//
// thirdparty.ts: the third-party list (spec §5.4).
//
// HFCP is a secure channel, not a wiretap. The built-in list is
// spec/third-party-hosts.json, bundled at build time; the server can add
// entries (GET /blocked-hosts). We use the union. An entry matches that
// domain and every subdomain. Each category has an action:
//  - refuse: enforced like plaintext (push, public STUN/TURN, big tech,
//    telemetry…). Never contacted, never signed in to, no setting.
//  - warn: allowed, but shown to people (tunnels, app hosting, cloud). The
//    operator chose it; their messages pass through machines they don't
//    control, so we say so.
// Each category also has a level, the lock it sets: 'middleman' (amber) when
// the provider keeps TLS end to end and sees only who connects and when
// (Tailscale, a TCP tunnel), 'compromised' (red) when it terminates TLS and
// can read every message (Cloudflare's proxy or Tunnel, ngrok HTTP, CDNs,
// app hosting). Refused categories are always 'compromised'.

// Bundled as the file's text and parsed here, so the build carries it
// verbatim: every host stays a whole "quoted" JSON entry, which is how
// tools/check-third-party.py recognises the bundled list (the minifier would
// otherwise merge an imported JSON array into one comma-joined string).
import RAW from '../../../spec/third-party-hosts.json?raw'

export type Action = 'refuse' | 'warn'
/** The lock a category sets: amber (sees metadata) or red (decrypts). */
export type TpLevel = 'middleman' | 'compromised'
export interface Category {
  action: Action
  level?: TpLevel
  why: string
}
export interface BlockedEntry {
  host: string
  category: string
  action: Action
  custom?: boolean
  note?: string
}

/** A category's level as written; anything but a clear 'middleman' decrypts (fail closed). */
function readLevel(c: { action?: string; level?: string } | undefined): TpLevel {
  return c?.action === 'warn' && c.level === 'middleman' ? 'middleman' : 'compromised'
}

const LIST = JSON.parse(RAW) as { version: string; categories: Record<string, Category>; hosts: Record<string, string[]> }

const builtinCats: Record<string, Category> = LIST.categories
const builtin = new Map<string, BlockedEntry>()
for (const [category, hosts] of Object.entries(LIST.hosts)) {
  const action = builtinCats[category]?.action === 'warn' ? 'warn' : 'refuse'
  for (const host of hosts) builtin.set(host, { host, category, action })
}

/** The bundled list's version. */
export const LIST_VERSION: string = LIST.version
let categories: Record<string, Category> = { ...builtinCats }
export function categoryInfo(): Record<string, Category> {
  return categories
}
/** A category's action; unknown categories are refused (fail closed). */
export function actionOf(category: string): Action {
  return categories[category]?.action === 'warn' ? 'warn' : 'refuse'
}
/** A category's level: 'middleman' only when it says so (an unknown category decrypts). */
export function levelOf(category: string): TpLevel {
  return readLevel(categories[category])
}

// What the server added (and its view of the built-ins, which we already have).
let serverHosts = new Map<string, BlockedEntry>()
let version = 0
const listeners = new Set<() => void>()
function bump() {
  version++
  for (const fn of listeners) fn()
}
export function onListChange(fn: () => void) {
  listeners.add(fn)
  return () => {
    listeners.delete(fn)
  }
}
export function listVersion() {
  return version
}

/** Replace the server's list (from GET /blocked-hosts). Built-ins always stay as they are. */
export function setServerList(l: { version?: string; categories?: Record<string, Category | string>; hosts?: Partial<BlockedEntry>[] } | null) {
  const cats: Record<string, Category> = {}
  for (const [name, c] of Object.entries(l?.categories || {})) {
    // Older servers sent name → explanation: treat those as refused.
    cats[name] =
      typeof c === 'string'
        ? { action: 'refuse', level: 'compromised', why: c }
        : { action: c?.action === 'warn' ? 'warn' : 'refuse', level: readLevel(c), why: c?.why || '' }
  }
  categories = { ...cats, ...builtinCats } // a server can't soften a built-in category
  serverHosts = new Map()
  for (const e of l?.hosts || []) {
    const h = normalizeHost(e?.host || '')
    if (!h || typeof e.category !== 'string') continue
    // The category decides the action (a built-in category can't be softened).
    serverHosts.set(h, { host: h, category: e.category, action: actionOf(e.category), custom: !!e.custom, note: e.note })
  }
  bump()
}

/** Every entry we use: built-in, then the server's additions. */
export function effectiveList(): BlockedEntry[] {
  const out = [...builtin.values()]
  for (const [h, e] of serverHosts) if (!builtin.has(h)) out.push({ ...e, custom: true })
  return out.sort((a, b) => a.host.localeCompare(b.host))
}
export function customCount() {
  let n = 0
  for (const h of serverHosts.keys()) if (!builtin.has(h)) n++
  return n
}

/**
 * The bare host name: lower case, no port, no IPv6 brackets, no trailing
 * dot. Accepts "Host.Example.:443", "[::1]:80", "::1" or a whole URL.
 */
export function normalizeHost(input: string): string {
  let h = (input || '').trim().toLowerCase()
  if (h.includes('://')) {
    try {
      h = new URL(h).hostname
    } catch {
      return ''
    }
  }
  if (h.startsWith('[')) {
    const end = h.indexOf(']')
    h = end > 0 ? h.slice(1, end) : h.slice(1)
  } else if ((h.match(/:/g) || []).length === 1) {
    h = h.slice(0, h.indexOf(':')) // host:port (more than one colon is a bare IPv6 address)
  }
  return h.replace(/\.+$/, '')
}

/**
 * The entry `host` falls under, or null: the host itself or its nearest
 * listed parent domain (the most specific entry wins, spec §5.4).
 */
export function match(host: string): BlockedEntry | null {
  let h = normalizeHost(host)
  if (!h || h.includes(':')) return null // IPv6 literals are never listed names
  for (;;) {
    const e = builtin.get(h) || serverHosts.get(h)
    if (e) return { ...e, custom: !builtin.has(h) }
    const i = h.indexOf('.')
    if (i < 0) return null
    h = h.slice(i + 1)
  }
}
/** The refuse-category entry for host, or null. */
export function refused(host: string): BlockedEntry | null {
  const e = match(host)
  return e?.action === 'refuse' ? e : null
}
/** The warn-category entry for host, or null. */
export function warned(host: string): BlockedEntry | null {
  const e = match(host)
  return e?.action === 'warn' ? e : null
}

const LABELS: Record<string, string> = {
  push: 'a vendor push service',
  messaging: 'a hosted messaging service',
  platforms: 'a messaging platform run by one company',
  'platforms-e2ee': 'an end-to-end encrypted messaging service run by one company',
  rtc: 'a public media, STUN or TURN service',
  telemetry: 'a telemetry service',
  cdn: 'a third-party CDN',
  ai: 'a hosted AI service',
  bigtech: 'big-tech infrastructure',
  relay: 'a tunnel or relay',
  'relay-decrypting': 'a tunnel that decrypts traffic',
  hosting: 'third-party hosting',
  cloud: 'cloud infrastructure',
  'cloud-decrypting': 'a CDN or proxy that decrypts traffic',
}
export function categoryLabel(c: string): string {
  return LABELS[c] || `listed as “${c}”`
}
/** The label without its article, for headings: "Tunnel or relay". */
export function categoryTitle(c: string): string {
  const l = categoryLabel(c).replace(/^an? /, '')
  return l.charAt(0).toUpperCase() + l.slice(1)
}

/** A connection refused because its host is in a refuse category. */
export class ThirdPartyError extends Error {
  host: string
  entry: BlockedEntry
  constructor(host: string, entry: BlockedEntry, what = 'Chat won’t connect.') {
    // Category and list entry stay in `entry` (shown only as technical detail).
    super(`${host} is an untrusted third party. ${what}`)
    this.name = 'ThirdPartyError'
    this.host = host
    this.entry = entry
  }
}

/** Throw ThirdPartyError if the URL's (or host's) host is in a refuse category. */
export function assertNotRefused(urlOrHost: string, what?: string) {
  const host = normalizeHost(urlOrHost)
  const e = refused(host)
  if (e) throw new ThirdPartyError(host, e, what)
}

// ---------------------------------------------------------------------------
// Warnings: third parties the operator chose (warn categories), shown to people.

export interface TpWarning {
  /** What it's about: the server, its media or push host, a proxy in front of it, or this web client. */
  about: 'server' | 'media' | 'push' | 'proxy' | 'client'
  /** The real host ("house.tail0c3a.ts.net"); none for a proxy. */
  host?: string
  /** The list entry it falls under ("ts.net"). */
  listed?: string
  /** A provider name the server detected ("cloudflare", for proxies). */
  provider?: string
  category: string
  /** 'compromised': it terminates TLS and can read every message (red); 'middleman': it sees who connects and when (amber). */
  level: TpLevel
  /** For a proxy the server detected: the request headers that showed it ("Cf-Ray"). */
  detected?: string[]
  why: string
}

/** Whether a warning's provider decrypts the traffic (the lock is red). */
export function decrypts(w: Pick<TpWarning, 'level'>): boolean {
  return w.level !== 'middleman'
}

/**
 * A stable key: one warning per (about, host), so our own lookup and the
 * server's report of the same host count once. A proxy has no host: by provider.
 */
export function warningKey(w: TpWarning): string {
  return w.host ? `${w.about}|${normalizeHost(w.host)}` : `${w.about}|~${(w.provider || w.listed || w.category).toLowerCase()}`
}

/** The warning for a host in a warn category, or null. */
export function hostWarning(about: TpWarning['about'], urlOrHost: string): TpWarning | null {
  const host = normalizeHost(urlOrHost)
  const e = warned(host)
  if (!e) return null
  return { about, host, listed: e.host, category: e.category, level: levelOf(e.category), why: categories[e.category]?.why || '' }
}

const UNKNOWN_VPN = 'an unknown VPN'
/**
 * The warning for a local address (spec §4.1) on a VPN that isn't, or may not
 * be, the household's own: named on the list (whatever the server said), said
 * by the server (`via`), or in the range Tailscale shares with others with
 * nobody able to tell (`unknown`). Null for the LAN and a VPN of one's own.
 */
export function viaWarning(host: string, via?: string, unknown?: boolean): TpWarning | null {
  const w = hostWarning('server', host) || (via ? hostWarning('server', via) : null)
  if (w) return { ...w, host }
  if (via) return { about: 'server', host, listed: via, category: '', level: 'middleman', why: '' }
  if (!unknown) return null
  return {
    about: 'server', host, provider: UNKNOWN_VPN, category: '', level: 'middleman',
    why: 'This address is in a range that VPN companies such as Tailscale use, and your server can’t tell whose VPN it is. A company’s VPN sees who connects and when. If your household runs the VPN itself, whoever runs the server can say so (HOMEWREN_LOCAL_VPN=own).',
  }
}
export const isUnknownVpn = (provider: string) => provider === UNKNOWN_VPN

// Names people know, for common list entries (and the server's proxy names).
const PROVIDERS: [RegExp, string][] = [
  [/(^|\.)ts\.net$|^tailscale\b|(^|\.)tailscale\./, 'Tailscale'],
  [/(^|\.)trycloudflare\.com$|cfargotunnel|^cloudflare\b|(^|\.)cloudflare\.|(^|\.)pages\.dev$|(^|\.)workers\.dev$/, 'Cloudflare'],
  [/ngrok/, 'ngrok'],
  [/(^|\.)amazonaws\.com$|(^|\.)amplifyapp\.com$|^aws$|^amazon\b/, 'AWS'],
  [/(^|\.)cloudfront\.net$|^cloudfront$/, 'CloudFront'],
  [/^azure|(^|\.)azure[a-z]*\.|(^|\.)windows\.net$/, 'Azure'],
  [/(^|\.)github\.io$/, 'GitHub Pages'],
  [/(^|\.)vercel\.app$|^vercel$/, 'Vercel'],
  [/(^|\.)netlify\.|^netlify$/, 'Netlify'],
  [/(^|\.)fly\.dev$|^fly(\.io)?$/, 'Fly.io'],
  [/(^|\.)fastly|^fastly$/, 'Fastly'],
  [/akamai|(^|\.)edgekey\.net$/, 'Akamai'],
  [/(^|\.)appspot\.com$|(^|\.)run\.app$|(^|\.)cloudfunctions\.net$|^google cloud$/, 'Google Cloud'],
  [/(^|\.)gitlab\.io$/, 'GitLab Pages'],
  [/(^|\.)herokuapp\.com$|^heroku$/, 'Heroku'],
  [/(^|\.)onrender\.com$/, 'Render'],
  [/(^|\.)zerotier\.com$/, 'ZeroTier'],
  [/(^|\.)loca\.lt$|(^|\.)localtunnel\.me$/, 'localtunnel'],
  [/(^|\.)serveo(usercontent)?\.(net|com)$/, 'Serveo'],
  [/pinggy/, 'Pinggy'],
  [/(^|\.)lhr\.life$|(^|\.)localhost\.run$/, 'localhost.run'],
  [/(^|\.)netbird\.io$/, 'NetBird'],
]
export function providerOf(name: string): string {
  const n = (name || '').toLowerCase().trim()
  for (const [re, label] of PROVIDERS) if (re.test(n)) return label
  return name
}
/** "Tailscale", "Vercel"…, or the list entry's domain. */
export function providerName(w: TpWarning): string {
  for (const n of [w.listed, w.provider, w.host]) {
    if (!n) continue
    const p = providerOf(n)
    if (p !== n) return p
  }
  return w.provider || w.listed || w.host || categoryTitle(w.category)
}
