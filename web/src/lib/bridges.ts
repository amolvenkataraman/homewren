// SPDX-License-Identifier: AGPL-3.0-or-later
//
// bridges.ts: one bridge per person (spec §3.2, §6.10, §10.1, §10.5).
// Pure helpers, unit-tested in test/bridges.test.ts; the screens call the API.
//   - `net/…` typed in New chat: parsing, the hints, the lookup row, the
//     progress line and the errors of opening a chat;
//   - addresses: `net/id` for bridged people, `*net/owner` for a bridge's own
//     user, always one URL path segment;
//   - Settings › Bridges: status, lock, presets, the run command;
//   - adding household members to a portal (owner only, when it relays them).

import type { ConvLevel } from './security'
import type { BridgeObj, Conversation, Member, ReachedHost } from './types'
import type { LookupOption } from './reach'

// ---------------------------------------------------------------------------
// Networks

export interface NetPreset {
  /** Network code (§10.1). */
  net: string
  /** Name people see: "Matrix". */
  name: string
  /** What to type after the `/`: "name:server". */
  example: string
  federated: boolean
  /** Hosts the bridge connects to, prefilled in Add bridge. */
  reaches: string[]
  /** Matrix: ask for the homeserver, which becomes `reaches`. */
  askHomeserver?: boolean
  /** Phone: ask which company holds the number; its hosts become `reaches`. */
  askProvider?: boolean
}

/** Phone companies the phone bridge has settings for (homewren-bridges/phone). */
export const PHONE_PROVIDERS: { name: string; hosts: string[] }[] = [
  { name: 'Telnyx', hosts: ['sip.telnyx.com', 'sip.telnyx.ca', 'api.telnyx.com'] },
  { name: 'Twilio', hosts: ['*.sip.twilio.com', '*.pstn.twilio.com', 'api.twilio.com'] },
  { name: 'VoIP.ms', hosts: ['*.voip.ms'] },
  { name: 'Another SIP provider', hosts: [] },
]

/** Networks the apps know, in the order Add bridge offers them. */
export const PRESETS: NetPreset[] = [
  { net: 'matrix', name: 'Matrix', example: 'name:server', federated: true, reaches: [], askHomeserver: true },
  { net: 'discord', name: 'Discord', example: 'user or channel ID', federated: false, reaches: ['discord.com', 'gateway.discord.gg', 'cdn.discordapp.com', 'media.discordapp.net'] },
  { net: 'whatsapp', name: 'WhatsApp', example: '+number', federated: false, reaches: ['web.whatsapp.com', '*.whatsapp.net'] },
  { net: 'tel', name: 'Phone', example: '+number', federated: false, reaches: [], askProvider: true },
]

const EXAMPLES: Record<string, string> = {
  signal: '+number',
  telegram: 'username',
  sms: '+number',
  irc: 'nick',
  slack: 'user or channel ID',
  xmpp: 'name@server',
}

export function presetOf(net: string): NetPreset | undefined {
  return PRESETS.find((p) => p.net === net.toLowerCase())
}

/** What to type after `net/`: "name:server", "+number"; "ID" for a network the apps don't know. */
export function exampleFor(net: string): string {
  const n = net.toLowerCase()
  return presetOf(n)?.example || EXAMPLES[n] || 'ID'
}

/** A network code is lowercase `[a-z0-9-]{1,32}` (§10.1). */
export const NET_RE = /^[a-z0-9-]{1,32}$/

// ---------------------------------------------------------------------------
// Addresses

const BRIDGED_RE = /^\*?[a-z0-9-]{1,32}\//i

/** `matrix/bob:matrix.org` or `*discord/alice`: an address only a bridge has (§3.2). */
export function isBridgedAddr(addr: string | null | undefined): boolean {
  return BRIDGED_RE.test(addr || '')
}

/** A bridge's own user `*net/owner` → its network and owner; null for anything else. */
export function bridgeUserOf(addr: string | null | undefined, domain?: string | null): { net: string; owner: string } | null {
  const m = /^\*([a-z0-9-]{1,32})\/(.+)$/i.exec(stripDomain(addr || '', domain))
  return m ? { net: m[1].toLowerCase(), owner: m[2].toLowerCase() } : null
}

/** A bridged address without the server's own domain (`matrix/bob:matrix.org@home.example` → `matrix/bob:matrix.org`). */
export function stripDomain(addr: string, domain?: string | null): string {
  const d = (domain || '').toLowerCase()
  if (d && addr.toLowerCase().endsWith('@' + d)) return addr.slice(0, -(d.length + 1))
  return addr
}

/**
 * The member an address names when they are another server's bridged person,
 * here only through a chat we share (§12.8): `matrix/bob:matrix.org@home.example`.
 * Nobody here can message or call them directly, our own bridge included.
 */
export function guestAt<M extends Pick<Member, 'addr' | 'bridged'>>(addr: string, members: Iterable<M>, domain?: string | null): M | undefined {
  const a = addr.trim().toLowerCase()
  if (!isBridgedAddr(a) || !stripDomain(a, domain).includes('@')) return undefined
  // Our own bridges' people come with `bridged`.
  for (const m of members) if (!m.bridged && m.addr.toLowerCase() === a) return m
  return undefined
}

/**
 * An address as shown under a name: `@alice`, `@bob@example.com`, and a
 * bridged person's `matrix/bob:matrix.org` (no `@`; the own domain dropped).
 */
export function addrLine(addr: string, domain?: string | null): string {
  if (isBridgedAddr(addr)) return stripDomain(addr, domain)
  return '@' + addr.replace(/^(xmpp|hfcp):/i, '')
}

/** The URL path segment for an address: its `/`, `:`, `@`, `+` and `*` percent-encoded (§3.2). */
export function addrSegment(addr: string): string {
  return encodeURIComponent(addr).replace(/\*/g, '%2A')
}

/** DELETE /conversations/{id}/members/{addr}. */
export function memberPath(conv: string, addr: string): string {
  return `/conversations/${encodeURIComponent(conv)}/members/${addrSegment(addr)}`
}

/**
 * How a bridge's own user is named: "Your Discord bridge", "Alice's Discord
 * bridge". `ownerName` is the owner's display name when known; `label` the
 * network's name.
 */
export function bridgeUserName(addr: string, me: string | null | undefined, label: string, ownerName?: string, domain?: string | null): string | null {
  const b = bridgeUserOf(addr, domain)
  if (!b) return null
  const mine = !!me && stripDomain(me, domain).toLowerCase() === b.owner
  if (mine) return `Your ${label} bridge`
  const who = ownerName || b.owner.charAt(0).toUpperCase() + b.owner.slice(1)
  return `${who}’s ${label} bridge`
}

// ---------------------------------------------------------------------------
// `net/…` in New chat (§10.5)

export interface BridgedQuery {
  net: string
  /** The text after the first `/`, as typed (trimmed). */
  text: string
}

/**
 * What a person typed, when it names a network: `Matrix/@bob:matrix.org` →
 * {net: "matrix", text: "@bob:matrix.org"}; `matrix/` → {net, text: ""}.
 * A bridge's own user (`*net/…`), a plain address and a name are null.
 */
export function parseBridged(q: string): BridgedQuery | null {
  const s = q.trim()
  const i = s.indexOf('/')
  if (i < 1) return null
  const net = s.slice(0, i).toLowerCase()
  if (!NET_RE.test(net)) return null
  return { net, text: s.slice(i + 1).trim() }
}

/** The `target` to send (`net/text`), or null while there's nothing to look up (empty, or over 200 characters). */
export function bridgedTarget(q: string): string | null {
  const p = parseBridged(q)
  if (!p || !p.text || [...p.text].length > 200) return null
  return `${p.net}/${p.text}`
}

/** A bridge's state for its owner. */
export type BridgeStatus = 'active' | 'approval' | 'disabled' | 'deleted'

export function bridgeStatus(b: Pick<BridgeObj, 'disabled' | 'needs_approval' | 'deleted'>): BridgeStatus {
  if (b.deleted) return 'deleted'
  if (b.needs_approval) return 'approval'
  if (b.disabled) return 'disabled'
  return 'active'
}

export const STATUS_TEXT: Record<BridgeStatus, string> = {
  active: 'Active',
  approval: 'Waiting for admin approval',
  disabled: 'Paused',
  deleted: 'Deleted',
}

export interface Hint {
  net: string
  /** "Matrix" */
  label: string
  /** What tapping inserts: "matrix/". */
  prefix: string
  /** "matrix/name:server" */
  example: string
  status: BridgeStatus
}

/**
 * Hints under the New chat field: with the field empty, one per bridge the
 * person has; typing a network's name (or `net/` with nothing after it)
 * narrows them to that network. Nothing once they type an address or a
 * name that isn't a network.
 */
export function hintsFor(q: string, bridges: Pick<BridgeObj, 'net' | 'name' | 'disabled' | 'needs_approval' | 'deleted'>[], label: (net: string) => string): Hint[] {
  const s = q.trim().toLowerCase()
  const live = bridges.filter((b) => !b.deleted)
  const hint = (b: (typeof live)[number]): Hint => ({ net: b.net, label: label(b.net), prefix: `${b.net}/`, example: `${b.net}/${exampleFor(b.net)}`, status: bridgeStatus(b) })
  if (!s) return live.map(hint)
  const p = parseBridged(s)
  if (p) return p.text ? [] : live.filter((b) => b.net === p.net).map(hint)
  if (s.length < 2 || /[\s@:]/.test(s)) return []
  return live.filter((b) => b.net.startsWith(s) || label(b.net).toLowerCase().startsWith(s) || (b.name || '').toLowerCase().startsWith(s)).map(hint)
}

/** The line shown when the person has no bridge at all. */
export const NO_BRIDGES = 'Connect a network in Settings › Bridges'

// ---------------------------------------------------------------------------
// The lookup row

export interface BridgeRow {
  net: string
  /** "Matrix" */
  label: string
  /** "matrix/bob:matrix.org" */
  addr: string
  /** "Through your Matrix bridge." or why it can't be used. */
  line: string
  /** The lock a new chat starts with. */
  level: ConvLevel
  available: boolean
  code?: string
  /** Show a way to Settings › Bridges. */
  settings: boolean
  /** Show "Try again". */
  retry: boolean
}

const LEVELS: ConvLevel[] = ['local', 'secure', 'platform', 'middleman', 'compromised']
const asLevel = (l: string | null | undefined): ConvLevel => (LEVELS.includes(l as ConvLevel) ? (l as ConvLevel) : 'platform')

/** The one option GET /lookup gives for `net/…`, as the row shows it. */
export function bridgeRow(o: LookupOption, label: (net: string) => string): BridgeRow {
  const net = (o.bridge?.net || o.network || '').toLowerCase()
  const l = label(net)
  const code = o.available ? undefined : o.code || 'bridge.none'
  // Our own words for what the server decides (the same on every app); its `why` for anything else.
  const line = o.available ? `Through your ${l} bridge.` : OWN_CODES.has(code || '') ? unavailableText(code, l) : sentence(o.why) || unavailableText(code, l)
  return {
    net,
    label: l,
    addr: o.addr,
    line,
    level: asLevel(o.level || o.bridge?.level),
    available: !!o.available,
    code,
    settings: code === 'bridge.none' || code === 'bridge.pending' || code === 'bridge.offline',
    retry: false,
  }
}

/** Codes the server decides itself, which the apps word themselves. */
const OWN_CODES = new Set(['bridge.none', 'bridge.pending', 'bridge.offline'])

/** A server or bridge message as a sentence: capital first letter, a full stop. */
export function sentence(text: string | null | undefined): string {
  const t = (text || '').trim()
  if (!t) return ''
  const c = t.charAt(0).toUpperCase() + t.slice(1)
  return /[.!?…]$/.test(c) ? c : c + '.'
}

function unavailableText(code: string | undefined, l: string): string {
  switch (code) {
    case 'bridge.none':
      return `You haven’t connected ${l}. Add a ${l} bridge in Settings › Bridges.`
    case 'bridge.pending':
      return `Your ${l} bridge is waiting for an admin to approve it.`
    case 'bridge.offline':
      return `Your ${l} bridge is paused.`
    case 'reach.denied':
      return 'Your account can’t reach other networks. Ask an admin.'
    default:
      return `You can’t reach ${l} from here.`
  }
}

/** The progress line while the server asks the bridge (up to 20 s). */
export function askingText(label: string): string {
  return `Asking your ${label} bridge…`
}

/** How long to wait for POST /conversations {target} (the server waits up to 20 s). */
export const OPEN_TIMEOUT_MS = 30_000

/**
 * A failed open, shown in place of the row: the server's message, else
 * ours; Retry where waiting could help; Settings where the fix is there.
 */
export function openError(err: { status?: number; code?: string; message?: string } | null | undefined, label: string): { message: string; retry: boolean; settings: boolean } {
  const code = err?.code || ''
  const fallback: Record<string, string> = {
    bad_request: `That isn’t something your ${label} bridge can open. Check the address.`,
    'bridge.none': `You haven’t connected ${label}. Add a ${label} bridge in Settings › Bridges.`,
    'bridge.pending': `Your ${label} bridge is waiting for an admin to approve it.`,
    'bridge.offline': `Your ${label} bridge didn’t answer. Is it running?`,
    'bridge.not_found': `Your ${label} bridge found no such person or chat on ${label}.`,
    'bridge.not_allowed': `${label} doesn’t allow your bridge to open that chat.`,
    'bridge.unreachable': `Your ${label} bridge can’t reach ${label} right now.`,
    'reach.denied': 'Your account can’t reach other networks. Ask an admin.',
    timeout: `Your ${label} bridge didn’t answer in time.`,
    network: 'Can’t reach the server.',
  }
  // What the server decides is said our way; what the bridge reports (not found, not allowed…) in its words.
  const theirs = err?.message && !/^Server error|^http_/.test(err.message) && !OWN_CODES.has(code) && code !== 'timeout' ? sentence(err.message) : ''
  const message = theirs || fallback[code] || `Couldn’t open the chat on ${label}.`
  const retry = ['bridge.offline', 'bridge.unreachable', 'timeout', 'network', 'rate_limited'].includes(code) || (err?.status ?? 0) >= 500
  const settings = code === 'bridge.none' || code === 'bridge.pending'
  return { message, retry, settings }
}

// ---------------------------------------------------------------------------
// Settings › Bridges

const rank = (l: ConvLevel) => LEVELS.indexOf(l)
const worse = (a: ConvLevel, b: ConvLevel) => (rank(b) > rank(a) ? b : a)

/**
 * The lock a new portal on this bridge starts with (§10.7): `platform` at
 * best; a refused host's level, where `platforms-e2ee` (amber) is red on a
 * federated network until a chat reports it is end-to-end encrypted (fail
 * closed); a warned host's level. The phone network is always red (§10.7).
 */
export function bridgeLevel(b: { net?: string; federated?: boolean; reaches?: ReachedHost[]; level?: string | null }): ConvLevel {
  if (b.net === 'tel') return 'compromised'
  if (b.level && LEVELS.includes(b.level as ConvLevel)) return b.level as ConvLevel
  let l: ConvLevel = 'platform'
  for (const r of b.reaches || []) {
    if (r.category === 'platforms-e2ee') l = worse(l, b.federated ? 'compromised' : 'middleman')
    else if (r.level === 'compromised' || r.level === 'middleman') l = worse(l, r.level)
    else if (r.action === 'refuse') l = 'compromised'
  }
  return l
}

/** The hosts in `reaches` that are refused (§5.4), which an admin must approve. */
export function refusedHosts(reaches: ReachedHost[] = []): ReachedHost[] {
  return reaches.filter((r) => r.action === 'refuse')
}

/** "discord.com, gateway.discord.gg" → ["discord.com", "gateway.discord.gg"]. */
export function hostsOf(text: string): string[] {
  return [
    ...new Set(
      text
        .split(/[\s,]+/)
        .map((h) => h.trim().toLowerCase())
        .filter(Boolean),
    ),
  ]
}

/** A Matrix homeserver as typed (`https://matrix.example.org:8448/`) → its host. */
export function homeserverHost(text: string): string {
  let s = text.trim().toLowerCase()
  if (!s) return ''
  s = s.replace(/^[a-z]+:\/\//, '').replace(/\/.*$/, '')
  if (s.startsWith('[')) return s.replace(/\]:\d+$/, ']')
  return s.replace(/:\d+$/, '')
}

/**
 * The command that runs the bridge with its token (the bridge READMEs in
 * homewren-bridges). `api` is the server's API base from discovery.
 */
export function runCommand(net: string, api: string, token: string): string {
  switch (net) {
    case 'discord':
      // The API address goes in discord-bridge.json as hfcp_url (configNote).
      return `HOMEWREN_BRIDGE_TOKEN=${token} DISCORD_BOT_TOKEN=… ./homewren-discord -config discord-bridge.json`
    case 'matrix':
      return `HCPM_HCP_API=${api} HCPM_HCP_TOKEN=${token} HCPM_SECRET_KEY=… ./hcp-matrix run`
    case 'tel':
      return `HOMEWREN_BRIDGE_TOKEN=${token} ./homewren-phone -config phone.json`
    default:
      return `HOMEWREN_URL=${api} HOMEWREN_BRIDGE_TOKEN=${token} ./your-bridge`
  }
}

/** What else the bridge's configuration needs from this server, beside the command. */
export function configNote(net: string, api: string): string {
  if (net === 'discord') return `In discord-bridge.json, set "hfcp_url": "${api}".`
  return net === 'tel' ? `In phone.json, set "hfcp_url": "${api}". The README has the rest, provider by provider.` : ''
}

/** Where the bridge's setup is described. */
export function readmeFor(net: string): string {
  if (net === 'tel') return 'homewren-bridges/phone/README.md'
  return net === 'discord' || net === 'matrix' ? `homewren-bridges/${net}/README.md` : 'homewren-bridges/loopback/README.md'
}

// ---------------------------------------------------------------------------
// Household members in a portal (§10.6)

export type PortalAdd = 'ok' | 'not-portal' | 'not-owner' | 'no-relay'

/**
 * Whether I may add a household member to this conversation, as far as
 * bridges go: a conversation with no bridge is 'not-portal' (the usual
 * rules apply); in a portal only its owner adds, and only when every bridge
 * there is mine and relays household members.
 */
export function portalAdd(
  c: Pick<Conversation, 'type' | 'bridges' | 'members'>,
  me: string | null | undefined,
  mine: Pick<BridgeObj, 'id' | 'net' | 'relays_household'>[],
  same: (a: string, b: string) => boolean,
): PortalAdd {
  const bridges = c.bridges || []
  if (!bridges.length) return 'not-portal'
  const owner = c.members.find((m) => m.role === 'owner')
  if (c.type !== 'group' || !me || !owner || !same(owner.addr, me)) return 'not-owner'
  const relays = bridges.every((b) => mine.some((x) => (b.id ? x.id === b.id : x.net === b.net) && x.relays_household))
  return relays ? 'ok' : 'no-relay'
}

/** The warning before adding a household member to a portal (apps MUST warn, §10.6). */
export function relayWarning(label: string): string {
  return `Their messages will go to ${label} through your bridge, labelled with their name.`
}
