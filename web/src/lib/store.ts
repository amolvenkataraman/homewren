// SPDX-License-Identifier: AGPL-3.0-or-later
//
// store.ts: the client's in-memory model.
//
// Nothing here is persisted: on load the client rebuilds everything from
// GET /v1/sync and then follows the event stream from the seq it returned
// (spec §8). Conversations and their loaded messages live in `S.convs`.
// React components subscribe through useStore(); every mutation bumps a
// version number and notifies them.
//
// Unread counts: the server gives `unread` in /sync and /conversations.
// While the loaded messages cover everything above our read marker we count
// exactly; otherwise we adjust the server's number as events arrive and ask
// for a fresh list when we can't know.

import { useSyncExternalStore } from 'react'
import { api } from './api'
import { numberOf, prettyPhone } from './phone'
import type { BridgeObj, Call, Conversation, Discovery, HfcpEvent, EphemeralEvent, Later, Line, Member, Message, User } from './types'
import { displayAddr, type RequestInfo } from './reach'
import type { Approval, Child } from './children'
import { bridgeUserName, bridgeUserOf, isBridgedAddr, stripDomain } from './bridges'
import { networkLabel } from './features'
import { dropOutbox } from './outbox'
import { applyPresenceEvent, applySnapshot, dndOn, emptyPresence, presenceOf, type Presence, type SelfPresence, type Status, type Who } from './presence'

export interface Pending {
  txn: string
  conv: string
  type: 'msg.text' | 'msg.file'
  body?: { text: string; spans?: unknown[] }
  reply_to?: string
  persist: boolean
  sent: string
  file?: File
  fileName?: string
  previewUrl?: string
  voicemail?: { call: string; seconds: number }
  fileRef?: { id: string; name?: string }
  status: 'sending' | 'retrying' | 'failed'
  error?: string
  attempt: number
  done?: boolean
  wake?: () => void
}

export interface Entry {
  info: Conversation
  msgs: Map<string, Message>
  sorted: Message[] | null
  /** True while older messages may exist on the server. */
  hasMore: boolean
  loadingOlder: boolean
  /**
   * Looking at an old part of the chat (loadAround): what is loaded ends at
   * this n and newer messages are left out until they are asked for. Null:
   * loaded to the end.
   */
  upto: number | null
  /** Ephemeral (persist:false) messages seen this session, by arrival. */
  eph: (Message & { _arrived: number })[]
  pending: Pending[]
  /** canonical addr → expiry time (ms) */
  typing: Map<string, number>
  unread: number
  lastMessage: Message | null
  draft: string
  ephemeralMode: boolean
  readInflight: boolean
  /** Pinned messages, fetched on their own: they may be older than what is loaded. */
  pinned: Map<string, Message>
}

export type ConnState = 'connecting' | 'live' | 'polling' | 'offline'

export const S = {
  me: null as User | null,
  deviceId: '',
  disc: null as Discovery | null,
  convs: new Map<string, Entry>(),
  /** canonical addr → display name, remembered across membership changes. */
  people: new Map<string, string>(),
  /** canonical addr → signed avatar thumbnail URL. */
  avatars: new Map<string, string>(),
  /** conversation id → the call in progress there (from call.* events). */
  calls: new Map<string, Call>(),
  /** The lines I may call from through a bridge (§10.11). */
  lines: [] as Line[],
  lastSeq: 0,
  conn: 'offline' as ConnState,
  ready: false,
  /** Pending message requests (§6.10), newest first. */
  requests: [] as RequestInfo[],
  /** What I wrote to be sent later, soonest first (§7.1). */
  later: [] as Later[],
  /** Children I look after, what waits for me about them, and, on a child's own account, its rules (§6.13). */
  children: [] as Child[],
  approvals: [] as Approval[],
  child: null as Child | null,
  /** My own bridges (GET /me/bridges, §10.1); null until loaded. */
  bridges: null as BridgeObj[] | null,
  /** Presence of the people on this server, and mine (§6.12). */
  presence: emptyPresence(),
}

// ---------------------------------------------------------------------------
// Change notification

let version = 0
const listeners = new Set<() => void>()
type Signal = { kind: 'revoked' } | { kind: 'dropped'; conv: string; byMe: boolean; title: string }
const signalListeners = new Set<(s: Signal) => void>()

export function changed() {
  version++
  for (const fn of listeners) fn()
}
function subscribe(fn: () => void) {
  listeners.add(fn)
  return () => {
    listeners.delete(fn)
  }
}
/** Re-render the calling component whenever the model changes. */
export function useStore(): number {
  return useSyncExternalStore(subscribe, () => version)
}
/** One-off happenings the app must react to (not just re-render). */
export function onSignal(fn: (s: Signal) => void) {
  signalListeners.add(fn)
  return () => {
    signalListeners.delete(fn)
  }
}
function signal(s: Signal) {
  for (const fn of signalListeners) fn(s)
}

// ---------------------------------------------------------------------------
// Addresses (spec §3.2)

/** Canonical form: bare addresses get "@domain" when the server has one. */
export function canon(addr: string | undefined | null): string {
  if (!addr) return ''
  const a = addr.toLowerCase()
  const d = S.disc?.domain?.toLowerCase()
  // A bridged id may itself hold an `@`: it is qualified only by our own domain (§3.2).
  if (isBridgedAddr(a)) {
    const bare = stripDomain(a, d)
    return d ? `${bare}@${d}` : bare
  }
  if (a.includes('@')) return a
  return d ? `${a}@${d}` : a
}
export function sameAddr(a: string | undefined | null, b: string | undefined | null) {
  return !!a && !!b && canon(a) === canon(b)
}
export function isMe(addr: string | undefined | null) {
  return !!S.me && sameAddr(addr, S.me.addr)
}
export function localpart(addr: string) {
  if (isBridgedAddr(addr)) return stripDomain(addr, S.disc?.domain)
  return displayAddr(addr).split('@')[0]
}
function remember(addr: string, name: string, avatarUrl?: string) {
  if (!addr) return
  if (name) S.people.set(canon(addr), name)
  if (avatarUrl) S.avatars.set(canon(addr), avatarUrl)
}
/** Learn names and avatars from any list of users (directory, admin). */
export function rememberUsers(users: User[]) {
  for (const u of users) remember(u.addr, u.display_name, u.avatar_url)
}
/** A person's avatar thumbnail URL, if they have one. */
export function avatarOf(addr: string | undefined | null): string | undefined {
  if (!addr) return undefined
  if (isMe(addr)) return S.me?.avatar_url || undefined
  return S.avatars.get(canon(addr))
}
/** After PATCH /me or GET /me. */
export function setMe(u: User) {
  S.me = { ...S.me, ...u, avatar_url: u.avatar_url || undefined }
  changed()
}
export function personName(addr: string): string {
  if (isMe(addr) && S.me) return S.me.display_name || localpart(S.me.addr)
  const tel = numberOf(addr)
  return bridgeName(addr) || S.people.get(canon(addr)) || (tel ? prettyPhone(tel) : localpart(addr))
}
/** A bridge's own user `*net/owner`: "Your Discord bridge", "Alice’s Discord bridge" (else null). */
export function bridgeName(addr: string): string | null {
  const b = bridgeUserOf(addr, S.disc?.domain)
  if (!b) return null
  return bridgeUserName(addr, S.me?.addr, networkLabel(b.net), S.people.get(canon(b.owner)), S.disc?.domain)
}
/** A member's name as shown: a bridge's own user by whose bridge it is, else their display name. */
export function shownName(m: { addr: string; display_name?: string }): string {
  return bridgeName(m.addr) || m.display_name || localpart(m.addr)
}
export function memberOf(e: Entry, addr: string): Member | undefined {
  return e.info.members.find((m) => sameAddr(m.addr, addr))
}
/** A person's name as shown in this conversation. */
export function nameIn(e: Entry, addr: string): string {
  if (isMe(addr)) return 'You'
  const m = memberOf(e, addr)
  return m ? shownName(m) : personName(addr)
}
export function myMember(e: Entry): Member | undefined {
  return e.info.members.find((m) => isMe(m.addr))
}
export function myReadN(e: Entry): number {
  return myMember(e)?.read_n || 0
}
export function amOwner(e: Entry): boolean {
  return myMember(e)?.role === 'owner'
}
export function others(e: Entry): Member[] {
  return e.info.members.filter((m) => !isMe(m.addr))
}
export function convTitle(e: Entry): string {
  if (e.info.type === 'group') {
    if (e.info.title) return e.info.title
    const names = others(e).map(shownName)
    return names.length ? names.join(', ') : 'Group'
  }
  const o = others(e)[0]
  return o ? shownName(o) : 'Just you'
}

// ---------------------------------------------------------------------------
// Messages

export function sortedMsgs(e: Entry): Message[] {
  if (!e.sorted) e.sorted = [...e.msgs.values()].sort((a, b) => a.n - b.n)
  return e.sorted
}
function lowestN(e: Entry): number | null {
  const s = sortedMsgs(e)
  return s.length ? s[0].n : null
}
export function lastMsg(e: Entry): Message | null {
  const s = sortedMsgs(e)
  const loaded = s.length ? s[s.length - 1] : null
  if (e.lastMessage && (!loaded || e.lastMessage.n > loaded.n)) return e.lastMessage
  return loaded
}
export function activity(e: Entry): number {
  const m = lastMsg(e)
  return Date.parse(m?.ts?.recv || e.info.created_at) || 0
}
export function findMsg(e: Entry, id: string): Message | undefined {
  const q = quotes.get(id)
  return e.msgs.get(id) || e.eph.find((m) => m.id === id) || (typeof q === 'object' ? q : undefined)
}

// Reply quotes whose original isn't among the loaded messages are fetched
// one by one with GET /messages/{id}. Kept apart from e.msgs so they don't
// punch holes in the history we page through.
const quotes = new Map<string, Message | 'loading' | 'missing'>()

/** 'ok' once we have it, 'loading' while fetching, 'missing' on 404. */
export function quoteState(e: Entry, id: string): 'ok' | 'loading' | 'missing' {
  if (findMsg(e, id)) return 'ok'
  const q = quotes.get(id)
  if (q === 'missing') return 'missing'
  if (!q) void fetchQuote(id)
  return 'loading'
}

async function fetchQuote(id: string) {
  if (quotes.has(id)) return
  quotes.set(id, 'loading')
  try {
    quotes.set(id, await api<Message>('GET', `/messages/${enc(id)}`))
  } catch (err) {
    const status = (err as { status?: number }).status
    if (status === 404) quotes.set(id, 'missing')
    else quotes.delete(id) // try again on a later render
  }
  changed()
}

/** Do the loaded messages include everything above our read marker? */
function covered(e: Entry): boolean {
  if (e.upto !== null) return false
  if (!e.hasMore) return true
  const lo = lowestN(e)
  return lo !== null && lo <= myReadN(e) + 1
}
function countsAsUnread(m: Message, readN: number) {
  return m.n > readN && !m.deleted && !isMe(m.from?.addr)
}
function recount(e: Entry) {
  if (!covered(e)) return
  const readN = myReadN(e)
  let c = 0
  for (const m of e.msgs.values()) if (countsAsUnread(m, readN)) c++
  e.unread = c
}

function newEntry(info: Conversation): Entry {
  return {
    info,
    msgs: new Map(),
    sorted: null,
    hasMore: (info.last_n || 0) > 0,
    loadingOlder: false,
    upto: null,
    eph: [],
    pending: [],
    typing: new Map(),
    unread: 0,
    lastMessage: null,
    draft: '',
    ephemeralMode: false,
    readInflight: false,
    pinned: new Map(),
  }
}

/** Insert or update a conversation from any server answer or event. */
export function mergeConv(data: Conversation): Entry | null {
  if (!data?.id) return null
  const { last_message, unread, ...info } = data
  let e = S.convs.get(data.id)
  if (!e) {
    e = newEntry({ ...info, members: info.members || [] })
    S.convs.set(data.id, e)
  } else {
    const old = e.info
    // Pins are left out when there are none.
    e.info = { ...old, ...info, pins: info.pins, last_n: Math.max(old.last_n || 0, info.last_n || 0) }
    if (info.members) {
      // read_n never decreases; keep the higher of what we know.
      e.info.members = info.members.map((m) => {
        const o = old.members.find((x) => sameAddr(x.addr, m.addr))
        return o && (o.read_n || 0) > (m.read_n || 0) ? { ...m, read_n: o.read_n } : m
      })
    } else {
      e.info.members = old.members
    }
  }
  for (const m of e.info.members) {
    remember(m.addr, m.display_name, m.avatar_url)
    if (!m.avatar) S.avatars.delete(canon(m.addr)) // they removed it
  }
  if (last_message !== undefined) e.lastMessage = last_message
  if (typeof unread === 'number' && !covered(e)) e.unread = unread
  recount(e)
  changed()
  return e
}

function setMyRead(e: Entry, n: number) {
  bumpRead(e, S.me?.addr || '', n)
}
function bumpRead(e: Entry, addr: string, n: number) {
  let hit = false
  e.info.members = e.info.members.map((m) => {
    if (!sameAddr(m.addr, addr)) return m
    hit = true
    return (m.read_n || 0) < n ? { ...m, read_n: n } : m
  })
  if (!hit) return
  if (isMe(addr)) {
    if (covered(e)) recount(e)
    else if (n >= (e.info.last_n || 0)) e.unread = 0
    else refreshListSoon()
  }
}

/** Mark our own read marker locally (the caller POSTs it). */
export function markReadLocal(e: Entry, n: number) {
  setMyRead(e, n)
  changed()
}

/**
 * Insert or update a message by id. Events may carry an already edited
 * message or a tombstone (spec §8: message events carry current state).
 */
export function upsertMessage(m: Message) {
  if (!m?.id || !m.conv) return
  if (m.persist === false) {
    addEphemeral(m)
    return
  }
  const e = S.convs.get(m.conv)
  if (!e) {
    void loadConv(m.conv)
    return
  }
  if (e.pinned.has(m.id)) {
    e.pinned.set(m.id, m)
    changed()
  }
  // Deleting a message unpins it.
  if (m.deleted && e.info.pins?.includes(m.id)) {
    e.info = { ...e.info, pins: e.info.pins.filter((id) => id !== m.id) }
    changed()
  }
  const prev = e.msgs.get(m.id)
  // A reply quote fetched on its own stays current too.
  if (quotes.has(m.id)) {
    quotes.set(m.id, m)
    changed()
  }
  // Our own message, sent from this device: drop its pending copy. Matched
  // exactly by (device, txn), which the server echoes on our own messages.
  if (m.txn && m.from?.device && m.from.device === S.deviceId) matchPending(e, m.txn)
  // Don't create a hole: an unknown message older than what we've loaded is
  // fetched when the user scrolls up.
  const lo = lowestN(e)
  if (!prev && lo !== null && m.n < lo && e.hasMore) return
  // The same at the other end, while an old part is shown.
  if (!prev && e.upto !== null && m.n > e.upto) {
    if (m.n > (e.info.last_n || 0)) {
      e.info = { ...e.info, last_n: m.n }
      if (!isMe(m.from?.addr) && !m.deleted) e.unread++
    }
    if (m.n >= (e.lastMessage?.n || 0)) e.lastMessage = m
    changed()
    return
  }
  const wasCovered = covered(e)
  const readN = myReadN(e)
  e.msgs.set(m.id, m)
  e.sorted = null
  if (m.n > (e.info.last_n || 0)) e.info = { ...e.info, last_n: m.n }
  if (e.lastMessage?.id === m.id) e.lastMessage = m
  const mine = isMe(m.from?.addr)
  // Sending a message advances the sender's own read marker (spec §6.5),
  // unless the server sent it at a chosen time (§7.1).
  if (mine && !prev && !m.txn?.startsWith('later:')) setMyRead(e, m.n)
  if (!wasCovered && !mine) {
    const was = !!prev && countsAsUnread(prev, readN)
    const now = countsAsUnread(m, readN)
    if (now && !was) e.unread++
    else if (!now && was) e.unread = Math.max(0, e.unread - 1)
  }
  recount(e)
  changed()
}

/** The pinned messages of a chat, as fetched (Pins.tsx). */
export function setPinned(conv: string, list: Message[]) {
  const e = S.convs.get(conv)
  if (!e) return
  e.pinned = new Map(list.map((m) => [m.id, m]))
  changed()
}

function addEphemeral(m: Message) {
  const e = S.convs.get(m.conv)
  if (!e || e.eph.some((x) => x.id === m.id)) return
  e.eph = [...e.eph, { ...m, _arrived: Date.now() }].slice(-200)
  changed()
}

/** Our message is on the server (event or response): drop its pending copy. */
function matchPending(e: Entry, txn: string) {
  const p = e.pending.find((x) => x.txn === txn)
  if (!p) return
  p.done = true
  p.wake?.()
  if (p.previewUrl) URL.revokeObjectURL(p.previewUrl)
  e.pending = e.pending.filter((x) => x !== p)
  dropOutbox(S.deviceId, txn)
}

export function addPending(p: Pending) {
  const e = S.convs.get(p.conv)
  if (!e) return
  e.pending = [...e.pending, p]
  changed()
}
export function updatePending(p: Pending, patch: Partial<Pending>) {
  Object.assign(p, patch)
  const e = S.convs.get(p.conv)
  if (e) e.pending = [...e.pending] // new array: React sees the change
  changed()
}
export function removePending(p: Pending) {
  dropOutbox(S.deviceId, p.txn)
  p.done = true
  p.wake?.()
  if (p.previewUrl) URL.revokeObjectURL(p.previewUrl)
  const e = S.convs.get(p.conv)
  if (e) e.pending = e.pending.filter((x) => x !== p)
  changed()
}
export function addOwnEphemeral(m: Message) {
  addEphemeral(m)
}

export function applyReaction(convId: string, d: { message: string; key: string; addr: string }, added: boolean) {
  const e = S.convs.get(convId)
  const m = e?.msgs.get(d.message)
  if (!e || !m || m.deleted) return
  const r = { ...(m.reactions || {}) }
  let list = (r[d.key] || []).filter((a) => !sameAddr(a, d.addr))
  if (added) list = [...list, d.addr]
  if (list.length) r[d.key] = list
  else delete r[d.key]
  e.msgs.set(m.id, { ...m, reactions: r })
  e.sorted = null
  changed()
}

// ---------------------------------------------------------------------------
// Events (spec §8)

let ahead = 0
/** Now, by the server's clock, which `started_at` and the like are by. The two can be far apart: no internet, no time server. */
export const serverNow = () => Date.now() + ahead
function readClock(now?: string) {
  const t = Date.parse(now || '')
  ahead = Number.isNaN(t) ? 0 : t - Date.now()
}

/** Apply a batch from /events or a WebSocket "events" frame. */
export function applyEvents(events: HfcpEvent[] = [], next?: number, now?: string) {
  readClock(now)
  for (const ev of events) {
    if (typeof ev.seq === 'number' && ev.seq <= S.lastSeq) continue // already seen
    try {
      applyEvent(ev)
    } catch (err) {
      console.error('event failed', ev, err)
    }
    if (ev.seq > S.lastSeq) S.lastSeq = ev.seq
  }
  if (typeof next === 'number' && next > S.lastSeq) S.lastSeq = next
}

function applyEvent(ev: HfcpEvent) {
  const d = ev.data || {}
  const conv = ev.conv || d.conv
  switch (ev.type) {
    case 'conv.created':
    case 'conv.updated':
      mergeConv(d)
      break
    case 'member.added': {
      const e = conv ? S.convs.get(conv) : undefined
      if (!e || isMe(d.addr)) {
        // We were added (or don't know the conversation yet): fetch it.
        if (conv) void loadConv(conv)
        break
      }
      // data: {addr, by, display_name, role}. A new member's read marker
      // starts at the conversation's current last_n (spec §6.4).
      if (d.display_name) remember(d.addr, d.display_name)
      if (!memberOf(e, d.addr)) {
        const member: Member = {
          addr: d.addr,
          display_name: d.display_name || personName(d.addr),
          role: d.role === 'owner' ? 'owner' : 'member',
          read_n: e.info.last_n || 0,
        }
        e.info = { ...e.info, members: [...e.info.members, member] }
      }
      changed()
      break
    }
    case 'member.removed': {
      if (!conv) break
      if (isMe(d.addr)) {
        dropConv(conv, isMe(d.by))
        break
      }
      const e = S.convs.get(conv)
      if (e) {
        e.info = { ...e.info, members: e.info.members.filter((m) => !sameAddr(m.addr, d.addr)) }
        e.typing.delete(canon(d.addr))
        changed()
      }
      break
    }
    case 'msg.new':
    case 'msg.edited':
    case 'msg.deleted': {
      const m: Message = { ...d, conv: d.conv || conv }
      upsertMessage(m)
      if (m.interaction && ev.type === 'msg.new') botAnswered({ id: m.interaction.id })
      else if (ev.type !== 'msg.new') botAnswered({ edited: m.id })
      if (ev.type === 'msg.new') for (const fn of newMsgListeners) fn(m)
      break
    }
    case 'msg.transcript': // what was said in a voicemail, written down (§6.9)
      upsertMessage({ ...d, conv: d.conv || conv })
      break
    case 'msg.status': {
      // A bridge's delivery report (§10.4): only the sender is told.
      const m = conv ? S.convs.get(conv)?.msgs.get(d.message) : undefined
      if (m && isMe(m.from.addr)) upsertMessage({ ...m, undelivered: d.status === 'failed' ? d.reason || '' : undefined })
      break
    }
    case 'reaction.added':
    case 'reaction.removed':
      if (conv) applyReaction(conv, d, ev.type === 'reaction.added')
      break
    case 'read.updated': {
      const e = conv ? S.convs.get(conv) : undefined
      if (e) {
        bumpRead(e, d.addr, d.n)
        changed()
      }
      break
    }
    case 'call.started':
    case 'call.updated':
    case 'call.ended': {
      const c = d as Call
      if (!c?.conv) break
      if (ev.type === 'call.ended') S.calls.delete(c.conv)
      else S.calls.set(c.conv, c)
      for (const fn of callListeners) fn(ev.type, c)
      changed()
      break
    }
    case 'later.updated':
      void loadLater()
      break
    case 'lines.updated':
      void loadLines()
      break
    case 'request.new':
    case 'request.removed':
      // User-scoped (§6.10). An accepted request is followed by conv.created.
      void refreshRequests()
      break
    case 'approval.new':
    case 'child.updated':
      // User-scoped (§6.13): a question for me as a guardian, or changed rules.
      void refreshChildren(ev.type === 'approval.new')
      break
    case 'session.revoked':
      // User-scoped: only wipe if it is this device (or unspecified).
      if (!d.device || d.device === S.deviceId) signal({ kind: 'revoked' })
      break
    default:
      // Unknown event types are ignored (forward compatibility).
      break
  }
}

/** A bot answered an interaction, says it's working on it, or changed the message a button was on (§11.7). */
type BotAnswer = { id?: string; working?: boolean; edited?: string }
let botAnswered: (a: BotAnswer) => void = () => {}
export function onBotAnswer(fn: (a: BotAnswer) => void) {
  botAnswered = fn
}

const newMsgListeners = new Set<(m: Message) => void>()
/** Local notifications follow stored new messages (msg.new events) through this. */
export function onNewMessage(fn: (m: Message) => void) {
  newMsgListeners.add(fn)
  return () => {
    newMsgListeners.delete(fn)
  }
}

const callListeners = new Set<(type: string, c: Call) => void>()
/** The call manager follows call.* events through this. */
export function onCallEvent(fn: (type: string, c: Call) => void) {
  callListeners.add(fn)
  return () => {
    callListeners.delete(fn)
  }
}

/** Typing indicators and persist:false messages (WebSocket only). */
export function applyEphemeral(ev: EphemeralEvent) {
  if (ev.type === 'typing') {
    const e = S.convs.get(ev.conv)
    const addr = ev.data?.addr
    if (!e || !addr || isMe(addr)) return
    if (ev.data.on) e.typing.set(canon(addr), Date.now() + 6000)
    else e.typing.delete(canon(addr))
    changed()
  } else if (ev.type === 'msg.new' && ev.data) {
    if (ev.data.interaction) botAnswered({ id: ev.data.interaction.id })
    addEphemeral({ ...ev.data, conv: ev.data.conv || ev.conv, persist: false })
  } else if (ev.type === 'interaction.updated') {
    botAnswered({ id: ev.data?.id, working: true })
    changed()
  } else if (ev.type === 'presence.snapshot') {
    S.presence = applySnapshot(S.presence, ev.data, S.disc?.domain)
    mineChanged()
  } else if (ev.type === 'presence') {
    S.presence = applyPresenceEvent(S.presence, ev.data, S.me?.addr || '', S.disc?.domain)
    mineChanged()
  }
}

const quietListeners = new Set<() => void>()
/** Told when my own presence may have changed (do not disturb on or off). */
export function onMyPresence(fn: () => void): () => void {
  quietListeners.add(fn)
  return () => quietListeners.delete(fn)
}
function mineChanged() {
  changed()
  for (const fn of quietListeners) fn()
}

// ---------------------------------------------------------------------------
// Presence (§6.12)

/** Someone's presence as shown, or null when they have none (bots, other servers, bridged people nobody reported). */
export function presenceFor(w: Who | null | undefined): Presence | null {
  if (!w) return null
  return presenceOf(S.presence, w, S.me?.addr, S.disc?.domain)
}

/** Do not disturb: no sounds, no notifications, calls don't ring (§6.12). */
export function quiet(): boolean {
  return dndOn(S.presence.me) || !!S.child?.quiet.now
}

/** GET /presence: the snapshot, for long-polling and before the socket watches. */
export async function loadPresence() {
  try {
    S.presence = applySnapshot(S.presence, await api('GET', '/presence'), S.disc?.domain)
    mineChanged()
  } catch {
    // An older server without presence: nobody shows any.
  }
}

/** PUT /me/status: what I chose, until when (null: until I change it). */
export async function setMyStatus(status: Status, until: Date | null) {
  const me = await api<SelfPresence>('PUT', '/me/status', { body: { status, until: until ? until.toISOString() : null } })
  S.presence = applyPresenceEvent(S.presence, me, S.me?.addr || me.addr, S.disc?.domain)
  mineChanged()
}

/** Drop typing indicators whose sender went quiet. Returns true if any changed. */
export function expireTyping(): boolean {
  const now = Date.now()
  let any = false
  for (const e of S.convs.values()) {
    for (const [k, until] of e.typing) {
      if (until < now) {
        e.typing.delete(k)
        any = true
      }
    }
  }
  if (any) changed()
  return any
}

export function dropConv(id: string, byMe = false) {
  const e = S.convs.get(id)
  if (!e) return
  const title = convTitle(e)
  S.convs.delete(id)
  S.calls.delete(id)
  changed()
  signal({ kind: 'dropped', conv: id, byMe, title })
}

// ---------------------------------------------------------------------------
// Loading

const loadingConv = new Map<string, Promise<void>>()
const enc = encodeURIComponent

/** Fetch a conversation we don't have (we were just added, or it's new). */
export function loadConv(id: string): Promise<void> {
  const inflight = loadingConv.get(id)
  if (inflight) return inflight
  const p = (async () => {
    try {
      const info = await api<Conversation>('GET', `/conversations/${enc(id)}`)
      const e = mergeConv(info)
      if (e && e.msgs.size === 0) {
        const r = await api<{ messages: Message[]; more: boolean }>('GET', `/conversations/${enc(id)}/messages`, { query: { limit: 50 } })
        for (const m of r.messages || []) if (!e.msgs.has(m.id)) e.msgs.set(m.id, m)
        e.sorted = null
        e.hasMore = !!r.more
        recount(e)
        changed()
      }
    } catch (err) {
      if ((err as { status?: number }).status === 404) dropConv(id)
      else console.warn('loadConv', id, err)
    } finally {
      loadingConv.delete(id)
    }
  })()
  loadingConv.set(id, p)
  return p
}

/** Page backwards: GET messages?before=<lowest n>&limit=50. */
const olderRunning = new Map<Entry, Promise<void>>()

/** Load a page of older messages. Asked again meanwhile, it waits for the same page. */
export function loadOlder(id: string, limit = 50): Promise<void> {
  const e = S.convs.get(id)
  if (!e || !e.hasMore) return Promise.resolve()
  let run = olderRunning.get(e)
  if (!run) olderRunning.set(e, (run = fetchOlder(e, id, limit).finally(() => olderRunning.delete(e))))
  return run
}

async function fetchOlder(e: Entry, id: string, limit: number): Promise<void> {
  e.loadingOlder = true
  changed()
  try {
    const lo = lowestN(e)
    const r = await api<{ messages: Message[]; more: boolean }>('GET', `/conversations/${enc(id)}/messages`, {
      query: { limit, before: lo ?? undefined },
    })
    for (const m of r.messages || []) if (!e.msgs.has(m.id)) e.msgs.set(m.id, m)
    e.sorted = null
    e.hasMore = !!r.more && (r.messages || []).length > 0
    recount(e)
  } finally {
    e.loadingOlder = false
    changed()
  }
}

type Page = { messages: Message[]; more: boolean }

/** Show another part of a chat: only these messages are loaded then. */
function showPart(e: Entry, r: Page, upto: number | null) {
  // What the list shows of the newest message goes on without it loaded.
  e.lastMessage = lastMsg(e)
  e.msgs = new Map((r.messages || []).map((m) => [m.id, m]))
  e.sorted = null
  e.hasMore = !!r.more
  e.upto = upto !== null && upto < (e.info.last_n || 0) ? upto : null
  recount(e)
  changed()
}

/**
 * Load the messages around n. A little above what is loaded, page there; far
 * away (a search result from years ago), show just that part.
 */
export async function loadAround(id: string, n: number) {
  const e = S.convs.get(id)
  if (!e) return
  for (let lo = lowestN(e); lo !== null && n < lo && lo - n <= 400 && e.hasMore; ) {
    await loadOlder(id, 200)
    const next = lowestN(e)
    if (next === lo) break
    lo = next
  }
  const lo = lowestN(e)
  if (lo !== null && n >= lo && (e.upto === null || n <= e.upto)) return
  const upto = n + 25
  showPart(e, await api<Page>('GET', `/conversations/${enc(id)}/messages`, { query: { limit: 50, before: upto + 1 } }), upto)
}

/** The next messages after an old part of a chat. */
const newerRunning = new Set<Entry>()
export async function loadNewer(id: string) {
  const e = S.convs.get(id)
  if (!e || e.upto === null || newerRunning.has(e)) return
  newerRunning.add(e)
  try {
    const from = e.upto
    const r = await api<Page>('GET', `/conversations/${enc(id)}/messages`, { query: { limit: 50, before: from + 51 } })
    if (e.upto !== from) return // elsewhere by now
    for (const m of r.messages || []) if (m.n > from) e.msgs.set(m.id, m)
    e.sorted = null
    e.upto = from + 50 < (e.info.last_n || 0) ? from + 50 : null
    recount(e)
    changed()
  } finally {
    newerRunning.delete(e)
  }
}

/** Back from an old part of a chat to its newest messages. */
export async function loadLatest(id: string) {
  const e = S.convs.get(id)
  if (!e || e.upto === null) return
  showPart(e, await api<Page>('GET', `/conversations/${enc(id)}/messages`, { query: { limit: 50 } }), null)
}

/** Refresh one message, e.g. because its signed media URLs expired. */
export async function refreshMessage(m: Message) {
  const fresh = await api<Message>('GET', `/messages/${enc(m.id)}`)
  if (fresh) upsertMessage({ ...fresh, conv: fresh.conv || m.conv })
}

export async function refreshList() {
  const list = await api<Conversation[]>('GET', '/conversations')
  for (const c of list || []) mergeConv(c)
}

let listTimer: ReturnType<typeof setTimeout> | undefined
function refreshListSoon() {
  clearTimeout(listTimer)
  listTimer = setTimeout(() => refreshList().catch(() => {}), 500)
}

/** Rebuild everything from GET /sync (spec §8, "Starting point"). */
export async function bootstrap(disc: Discovery, deviceId: string) {
  S.disc = disc
  S.deviceId = deviceId
  S.me = await api<User>('GET', '/me')
  S.calls.clear()
  // Presence alongside: do not disturb must be known before a ringing call is.
  const presence = loadPresence()
  const snap = await api<{ seq: number; now?: string; conversations: Conversation[]; messages: Record<string, Message[]>; calls?: Call[] }>('GET', '/sync', {
    query: { limit: 50 },
  })
  readClock(snap.now)
  S.convs.clear()
  for (const c of snap.conversations || []) mergeConv(c)
  for (const [cid, list] of Object.entries(snap.messages || {})) {
    const e = S.convs.get(cid)
    if (!e) continue
    for (const m of list) e.msgs.set(m.id, m)
    e.sorted = null
    const lo = lowestN(e)
    e.hasMore = lo === null ? (e.info.last_n || 0) > 0 : lo > 1
    recount(e)
  }
  S.lastSeq = snap.seq || 0
  // Calls in progress (§7): "Join" for active ones, and the call manager
  // rings for a ringing one we haven't answered or declined.
  for (const c of snap.calls || []) if (c.state !== 'ended' && S.convs.has(c.conv)) S.calls.set(c.conv, c)
  S.ready = true
  changed()
  await presence
  for (const c of S.calls.values()) for (const fn of callListeners) fn('call.sync', c)
  void refreshRequests()
  void loadLater()
  void refreshChildren()
  void loadLines()
}

/** The lines I may call from through a bridge (GET /me/lines, §10.11). */
export async function loadLines() {
  if (!S.disc?.profiles?.includes('calls')) return
  try {
    S.lines = (await api<Line[]>('GET', '/me/lines')) || []
    // Whose lines they are, and who may use mine: people here I may have no chat with yet.
    if (S.lines.some((l) => [l.owner, ...(l.people || []).map((p) => p.addr)].some((a) => !isMe(a) && !S.people.has(canon(a))))) {
      for (const u of await api<User[]>('GET', '/users', { query: { q: '' } })) if (u.display_name) S.people.set(canon(u.addr), u.display_name)
    }
    changed()
  } catch {
    // An older server without lines: nothing to show.
  }
}

/** Reload pending message requests (GET /requests, §6.10). */
/** My messages to send later (GET /me/later, §7.1). */
export async function loadLater() {
  if (!S.disc?.features?.includes('later')) return
  try {
    S.later = (await api<{ later: Later[] }>('GET', '/me/later')).later || []
    changed()
  } catch (err) {
    console.warn('later', err) // the next event or connection asks again
  }
}

export async function refreshRequests() {
  try {
    S.requests = (await api<RequestInfo[]>('GET', '/requests')) || []
    changed()
  } catch {
    // An older server without requests: nothing to show.
  }
}

let quietTimer: ReturnType<typeof setTimeout> | undefined
const approvalListeners = new Set<(a: Approval[]) => void>()
/** A new question about a child of mine arrived. */
export function onApproval(fn: (a: Approval[]) => void) {
  approvalListeners.add(fn)
}

/** Reload what I see of children's accounts (§6.13). */
export async function refreshChildren(isNew = false) {
  try {
    const [children, approvals] = await Promise.all([api<Child[]>('GET', '/children'), api<Approval[]>('GET', '/approvals')])
    S.children = children || []
    S.approvals = approvals || []
    // My own rules: null when this isn't a child's account.
    S.child = children && !children.length ? await api<Child>('GET', '/me/child').catch(() => null) : null
    clearTimeout(quietTimer)
    const next = [S.child, ...S.children].flatMap((c) => (c ? [c.quiet.until, c.quiet.off_until] : [])).filter(Boolean) as string[]
    // The server says whether it is quiet: ask again when that ends, and now and then for when it starts.
    if (S.child || S.children.length) {
      const wait = Math.min(60_000, ...next.map((t) => Math.max(1000, new Date(t).getTime() - Date.now() + 500)))
      quietTimer = setTimeout(() => void refreshChildren(), wait)
    }
    changed()
    if (isNew && S.approvals.length) for (const fn of approvalListeners) fn(S.approvals)
  } catch {
    // An older server without children's accounts: nothing to show.
  }
}

export function resetStore() {
  clearTimeout(quietTimer)
  S.children = []
  S.approvals = []
  S.child = null
  S.me = null
  S.deviceId = ''
  S.disc = null
  S.convs.clear()
  S.people.clear()
  S.avatars.clear()
  S.calls.clear()
  S.requests = []
  S.later = []
  S.bridges = null
  S.lines = []
  S.presence = emptyPresence()
  quotes.clear()
  S.lastSeq = 0
  S.conn = 'offline'
  S.ready = false
  changed()
}

/** GET /me/bridges: my own bridges, for New chat's hints and Settings › Bridges. A failure leaves an empty list. */
export async function loadMyBridges(): Promise<BridgeObj[]> {
  try {
    S.bridges = (await api<BridgeObj[]>('GET', '/me/bridges')) || []
  } catch (err) {
    console.warn('my bridges', err)
    if (!S.bridges) S.bridges = []
  }
  changed()
  return S.bridges
}

export function setConn(c: ConnState) {
  if (S.conn !== c) {
    S.conn = c
    changed()
  }
}

/** Ask the app to open Account settings at a section ("bridges"); Sidebar listens. */
export function openSettings(section: string) {
  window.dispatchEvent(new CustomEvent('homewren:settings', { detail: section }))
}

// ---- going to a message (a search result) ----
// The chat it is in may not be on screen yet, so the wish is kept until its
// message list takes it.
let jump: { conv: string; id: string; n?: number } | null = null

export function askJump(conv: string, id: string, n?: number) {
  jump = { conv, id, n }
  window.dispatchEvent(new Event('homewren:jump'))
}

export function takeJump(conv: string): { id: string; n?: number } | null {
  if (jump?.conv !== conv) return null
  const to = jump
  jump = null
  return to
}
