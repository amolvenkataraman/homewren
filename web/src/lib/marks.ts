// SPDX-License-Identifier: AGPL-3.0-or-later
//
// marks.ts: the chat marks, which show that someone in a conversation is
// reached over another network. The owner chose four ideas together:
//  - 2, tinted bubble, in three tones (the owner refined it): the full accent
//    when the chat is secure and nothing is missing; slightly discoloured
//    ('reduced') when it's still secure (local or secure lock) but features
//    are lost, such as an older server; much more discoloured ('muted') for a
//    potential security risk, meaning any lock that isn't green (platform,
//    middleman, compromised). Theirs never change.
//  - 6, avatar badge: a small neutral disc with the network's glyph on the
//    avatar of each person reached over another network; a group's avatar
//    shows how many such people there are. Never on you.
//  - 9, subtitle: "on XMPP · frank@jabber.org" under a direct chat's name,
//    "3 people · on XMPP and WhatsApp too" under a group's; list previews
//    start with "XMPP ·" (or "2 networks ·").
//  - 12, send button: the same badge on the send button, whose accessible
//    name becomes "Send over XMPP".
// Everything here reads only what the server says: `tier`, `security.level`,
// members' `network`/`kind`/`bridged`, and the conversation's `bridges`
// (through lib/features.ts). Who "you" are comes in as a predicate, so the
// module stays pure; components/Marks.tsx draws the glyphs.
//
// Runtime imports carry their .ts extension so `npm test` can run this under
// plain Node (tsconfig allows it; Vite resolves it either way).

import type { Conversation, Member } from './types'
import { isExternal, memberNetwork, missing, networkLabel, networks, type NetworkInfo } from './features.ts'
import { convLevel } from './security.ts'
import { displayAddr } from './reach.ts'
import { bridgeUserOf, isBridgedAddr } from './bridges.ts'
import { TEL, numberOf, prettyPhone } from './phone.ts'

/** A conversation, or a store entry holding one. */
export type MarkConv = Partial<Conversation> | { info: Partial<Conversation> } | null | undefined
/** Whether an address is the signed-in person. */
export type IsMe = (addr: string) => boolean

const unwrap = (c: MarkConv): Partial<Conversation> | undefined => (!c ? undefined : 'info' in c ? c.info : c)

// ---------------------------------------------------------------------------
// Idea 2: your own bubbles

export type BubbleTone = 'accent' | 'reduced' | 'muted'

/**
 * The tone of your own bubbles, in three steps:
 *  - 'accent': the lock is green (local, secure) and nothing is missing;
 *  - 'reduced', slightly discoloured: still green, but features this server
 *    offers are missing in the chat (an older server, a narrower network);
 *  - 'muted', much more discoloured: a potential security risk, meaning any
 *    other level (platform, middleman, compromised).
 * Uses the conversation's own level (convLevel: security.level, with the
 * older-server fallback), not the account's connection lock. own is this
 * server's features (discovery), as in features.ts missing(): only what the
 * chat takes away counts, and a chat that lists no features loses nothing.
 */
export function bubbleTone(c: MarkConv, own?: readonly string[] | null): BubbleTone {
  const conv = unwrap(c)
  const l = convLevel(conv)
  if (l !== 'local' && l !== 'secure') return 'muted'
  return conv && missing(conv, own).length > 0 ? 'reduced' : 'accent'
}

/** The Tailwind classes for your own bubble in a tone. */
export function mineToneClass(t: BubbleTone | undefined): string {
  if (t === 'muted') return 'bg-accent-muted text-accent-muted-fg'
  if (t === 'reduced') return 'bg-accent-reduced text-white'
  return 'bg-accent text-white'
}

// ---------------------------------------------------------------------------
// Idea 6: avatar badges

/**
 * The network to badge on a member's avatar, or null: you never get one,
 * and neither does anyone on HFCP (local or a native HFCP server, paired or
 * not). Only in chats the server calls external, like lib/features.ts.
 */
export function badgeNet(c: MarkConv, m: Member, isMe: IsMe): string | null {
  const x = unwrap(c)
  if (!x || !isExternal(x) || isMe(m.addr)) return null
  return memberNetwork(x, m)
}

/** Everyone here reached over another network, with their network. */
export function externalPeople(c: MarkConv, isMe: IsMe): { member: Member; net: string }[] {
  const x = unwrap(c)
  const out: { member: Member; net: string }[] = []
  for (const m of x?.members || []) {
    const net = badgeNet(x, m, isMe)
    if (net) out.push({ member: m, net })
  }
  return out
}

/** What a conversation's own avatar carries: the other person's network (direct), a count (group), or nothing. */
export type AvatarMark = { kind: 'net'; net: string } | { kind: 'count'; n: number } | { kind: 'bot' } | null

export function convAvatarMark(c: MarkConv, isMe: IsMe): AvatarMark {
  const x = unwrap(c)
  if (!x) return null
  if (x.type !== 'group' && x.members?.some((m) => m.kind === 'bot' && !isMe(m.addr))) return { kind: 'bot' }
  const ext = externalPeople(x, isMe)
  if (!ext.length) return null
  if (x.type === 'group') return { kind: 'count', n: ext.length }
  return { kind: 'net', net: ext[0].net }
}

/** Networks with a glyph of their own (components/Marks.tsx); anything else gets the generic one. */
export const GLYPHS = ['xmpp', 'matrix', 'whatsapp', 'discord', 'telegram', 'signal', 'sms', 'email', 'irc', 'slack', 'tel'] as const
export type Glyph = (typeof GLYPHS)[number] | 'generic'

export function glyphFor(net: string | null | undefined): Glyph {
  const n = (net || '').toLowerCase()
  return (GLYPHS as readonly string[]).includes(n) ? (n as Glyph) : 'generic'
}

// ---------------------------------------------------------------------------
// Idea 9: the subtitle and list previews

/** "XMPP", "XMPP and WhatsApp", "XMPP, WhatsApp and Discord". */
export function joinAnd(list: string[]): string {
  if (list.length <= 1) return list[0] || ''
  return `${list.slice(0, -1).join(', ')} and ${list[list.length - 1]}`
}

// A network's name inside a sentence ("on another network", "on XMPP").
const inSentence = (label: string) => (label === 'Another network' ? 'another network' : label)

/** How a member is known on their network: a bridged handle, else their address without a scheme. */
export function remoteName(m: Member): string {
  if (m.bridged?.remote) return m.bridged.remote
  // matrix/bob:matrix.org → bob:matrix.org
  if (isBridgedAddr(m.addr)) return m.addr.slice(m.addr.indexOf('/') + 1)
  return displayAddr(m.addr)
}

const people = (n: number) => `${n} ${n === 1 ? 'person' : 'people'}`

/**
 * The line under the chat's name (not while someone is typing):
 *  - a direct chat with someone on another network: "on XMPP · frank@jabber.org"
 *  - any other direct chat: "@bob"
 *  - a group with people on other networks: "3 people · on XMPP and WhatsApp too"
 *  - any other group: "3 people"
 * `list` is the chat's networks when the caller knows better (messages'
 * origin.net); networks() otherwise.
 */
export function headerSubtitle(c: MarkConv, isMe: IsMe, list?: NetworkInfo[]): string {
  const x = unwrap(c)
  if (!x) return ''
  const members = x.members || []
  if (x.type === 'group') {
    const nets = list ?? networks(x)
    const bots = members.filter((m) => m.kind === 'bot').length
    const base = people(members.length - bots) + (bots ? `, ${bots} ${bots === 1 ? 'bot' : 'bots'}` : '')
    if (!isExternal(x)) return base
    const labels = nets.length ? nets.map((n) => inSentence(n.label)) : ['another network']
    return `${base} · on ${joinAnd(labels)} too`
  }
  const other = members.find((m) => !isMe(m.addr))
  if (!other) return ''
  // The chat with a bridge's own user (*discord/alice): where it leads.
  const own = bridgeUserOf(other.addr)
  if (own) return `Bridge to ${networkLabel(own.net, bridgeName(x, own.net))}`
  const net = badgeNet(x, other, isMe)
  if (!net) return (other.kind === 'bot' ? 'Bot · ' : '') + `@${displayAddr(other.addr)}`
  if (net === TEL) {
    const n = prettyPhone(numberOf(other.addr) || remoteName(other))
    const what = x.calls_only ? 'Phone, calls only' : 'Phone'
    return other.display_name === n ? what : `${what} · ${n}`
  }
  return `on ${inSentence(networkLabel(net, bridgeName(x, net)))} · ${remoteName(other)}`
}

const bridgeName = (x: Partial<Conversation>, net: string) => (x.bridges || []).find((b) => b.net?.toLowerCase() === net)?.name

/** What a list preview starts with: "XMPP · ", "2 networks · ", or nothing for HFCP chats. */
export function previewPrefix(c: MarkConv, list?: NetworkInfo[]): string {
  const x = unwrap(c)
  if (!x || !isExternal(x)) return ''
  const nets = list ?? networks(x)
  if (nets.length > 1) return `${nets.length} networks · `
  return `${nets[0]?.label || 'Another network'} · `
}

// ---------------------------------------------------------------------------
// Idea 12: the send button

/** The send button's accessible name: "Send", or "Send over XMPP" (and others) in external chats. */
export function sendLabel(c: MarkConv, list?: NetworkInfo[]): string {
  const x = unwrap(c)
  if (!x || !isExternal(x)) return 'Send'
  const nets = list ?? networks(x)
  if (!nets.length) return 'Send over another network'
  if (nets.length === 1 && nets[0].net === TEL) return 'Send as a text message'
  return `Send over ${joinAnd(nets.map((n) => inSentence(n.label)))}`
}

/** The send button's badge: the chat's one network, the generic glyph for several, none for HFCP chats. */
export function sendGlyph(c: MarkConv, list?: NetworkInfo[]): Glyph | null {
  const x = unwrap(c)
  if (!x || !isExternal(x)) return null
  const nets = list ?? networks(x)
  return nets.length === 1 ? glyphFor(nets[0].net) : 'generic'
}
