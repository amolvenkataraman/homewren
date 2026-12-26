// SPDX-License-Identifier: AGPL-3.0-or-later
//
// features.ts: what a conversation supports, and which network it reaches.
//
// The server computes a conversation's `tier` and `features` (spec §6.2):
//  - tier "hfcp": everyone is on this server or another HFCP server. Absent
//    means hfcp (older servers).
//  - tier "external": someone is reached through XMPP, Matrix or a bridge.
//  - features: what every party supports. Absent means everything this
//    client knows (older servers); names it doesn't know are ignored.
// Every piece of UI for a feature asks has(conv, 'name') and is left out
// (not greyed) when it's false. A new feature is one more name in
// FEATURE_INFO plus a has() check where its UI lives.
//
// Nothing here looks at which app a local person uses: only the server's
// tier, members' `network`/`bridged`, and the conversation's `bridges`.
//
// No runtime imports, so `npm test` can run it under plain Node.

import type { Conversation, Member } from './types'

/** How the "Read more" list names a missing feature, with an icon (an IconName in components/ui). */
export const FEATURE_INFO = {
  reactions: { label: 'Reactions', icon: 'smile' },
  replies: { label: 'Replies', icon: 'reply' },
  edit: { label: 'Editing messages', icon: 'edit' },
  delete: { label: 'Deleting for everyone', icon: 'trash' },
  read: { label: 'Read receipts', icon: 'check' },
  pins: { label: 'Pinned messages', icon: 'pin' },
  ephemeral: { label: 'Disappearing messages', icon: 'timer' },
  files: { label: 'Photos and files', icon: 'attach' },
  polls: { label: 'Polls', icon: 'poll' },
  calls: { label: 'Voice and video calls', icon: 'phone' },
  lists: { label: 'Shared lists', icon: 'list' },
  shared_history: { label: 'Sharing earlier history', icon: 'users' },
  later: { label: 'Send later', icon: 'clock' },
  bots: { label: 'Bots and commands', icon: 'bot' },
} as const satisfies Record<string, { label: string; icon: string }>
export type Feature = keyof typeof FEATURE_INFO
export const FEATURES = Object.keys(FEATURE_INFO) as Feature[]

/** A conversation, or a store entry holding one. */
type ConvLike = Partial<Pick<Conversation, 'tier' | 'features' | 'members' | 'bridges'>> | { info: Partial<Conversation> } | null | undefined

function conv(c: ConvLike): Partial<Conversation> | undefined {
  if (!c) return undefined
  return 'info' in c ? c.info : c
}

/** May this conversation show the UI for feature f? */
export function has(c: ConvLike, f: Feature): boolean {
  const x = conv(c)
  if (!x || !Array.isArray(x.features)) return true
  return x.features.includes(f)
}

/**
 * Features your own server offers that this conversation lacks, in
 * FEATURE_INFO order: what the people or servers in it take away, not what
 * your server never had (a server without calls doesn't make every chat
 * "missing" calls). `own` is discovery's `features`; absent (older servers)
 * means everything this client knows.
 */
export function missing(c: ConvLike, own?: readonly string[] | null): Feature[] {
  return FEATURES.filter((f) => (!own || own.includes(f)) && !has(c, f))
}

/** Someone here is reached through another network (XMPP, Matrix, a bridge). */
export function isExternal(c: ConvLike): boolean {
  return conv(c)?.tier === 'external'
}

// ---------------------------------------------------------------------------
// Networks

const NAMES: Record<string, string> = {
  hfcp: 'HFCP',
  xmpp: 'XMPP',
  matrix: 'Matrix',
  whatsapp: 'WhatsApp',
  signal: 'Signal',
  telegram: 'Telegram',
  sms: 'SMS',
  tel: 'Phone',
  irc: 'IRC',
  discord: 'Discord',
  slack: 'Slack',
  email: 'Email',
}

/** A network's display name: "XMPP", "WhatsApp"; a bridge's own name for others. */
export function networkLabel(net: string | undefined | null, bridgeName?: string): string {
  const n = (net || '').toLowerCase()
  if (NAMES[n]) return NAMES[n]
  if (bridgeName) return bridgeName
  if (!n || n === 'other') return 'Another network'
  return n.charAt(0).toUpperCase() + n.slice(1)
}

/**
 * The network a member is reached through, or null for people on HFCP
 * (local or native HFCP federation). Read defensively: `network`, then the
 * bridged user's `bridged.net`, then the conversation's only bridge.
 */
export function memberNetwork(c: ConvLike, m: Member): string | null {
  const net = typeof m.network === 'string' ? m.network.toLowerCase() : ''
  if (net) return net === 'hfcp' ? null : net
  if (m.bridged?.net) return m.bridged.net.toLowerCase()
  // A bridged address names its network: matrix/bob:matrix.org (§3.2).
  const slash = /^([a-z0-9-]{1,32})\//i.exec(m.addr || '')
  if (slash && m.kind === 'bridged') return slash[1].toLowerCase()
  if (m.kind === 'bridged') {
    const b = conv(c)?.bridges || []
    return b.length === 1 && b[0].net ? b[0].net.toLowerCase() : 'other'
  }
  return null
}

const domainOf = (addr: string) => {
  const i = addr.lastIndexOf('@')
  return i > 0 ? addr.slice(i + 1).toLowerCase() : ''
}
// "@sam:matrix.org" → "matrix.org"
const matrixServer = (id?: string) => {
  const i = id ? id.indexOf(':') : -1
  // A server name holds no `@`: what follows one is our own domain on a qualified address.
  return id && id.startsWith('@') && i > 0 ? id.slice(i + 1).split('@')[0].toLowerCase() : ''
}

export interface NetworkInfo {
  net: string
  label: string
  /** Remote servers when the network is federated (jabber.org, matrix.org); empty otherwise. */
  servers: string[]
}

/**
 * The other networks this conversation reaches, from members, bridges and
 * (when nothing else says) messages' origin.net. Empty for HFCP chats.
 */
export function networks(c: ConvLike, origins: (string | undefined)[] = []): NetworkInfo[] {
  const x = conv(c)
  if (!x || x.tier !== 'external') return []
  const out = new Map<string, NetworkInfo>()
  const add = (net: string, server?: string, name?: string) => {
    let n = out.get(net)
    if (!n) out.set(net, (n = { net, label: networkLabel(net, name), servers: [] }))
    if (server && !n.servers.includes(server)) n.servers.push(server)
  }
  for (const b of x.bridges || []) {
    if (!b?.net) continue
    const net = b.net.toLowerCase()
    add(net, undefined, b.name)
    for (const s of b.servers || []) add(net, s.toLowerCase())
  }
  for (const m of x.members || []) {
    const net = memberNetwork(x, m)
    if (!net) continue
    // XMPP addresses are user@server; Matrix IDs are @user:server.
    const server = net === 'xmpp' ? domainOf(m.addr) : net === 'matrix' ? matrixServer(m.bridged?.remote) || matrixServer('@' + m.addr.slice(m.addr.indexOf('/') + 1)) : ''
    add(net, server || undefined)
  }
  if (!out.size) for (const o of origins) if (o) add(o.toLowerCase())
  // "another network" only when nothing better is known.
  if (out.size > 1) out.delete('other')
  return [...out.values()]
}

/** One short line: "XMPP · jabber.org", "WhatsApp", "XMPP, WhatsApp", "Another network". */
export function networkSummary(list: NetworkInfo[]): string {
  if (!list.length) return 'Another network'
  if (list.length > 1) return list.map((n) => n.label).join(', ')
  const [n] = list
  if (!n.servers.length) return n.label
  return `${n.label} · ${n.servers[0]}${n.servers.length > 1 ? ` +${n.servers.length - 1}` : ''}`
}
