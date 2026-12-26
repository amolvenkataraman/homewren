// SPDX-License-Identifier: AGPL-3.0-or-later
//
// presence.ts: online, away, do not disturb, offline (spec §6.12). Pure rules, no React and no network, so they
// are easy to test (test/presence.test.ts); store.ts keeps the live state
// and sync.ts talks to the server.
//
// The server sends a snapshot when a socket starts watching (any presence
// op) and then one event per change. People on this server who aren't listed
// are offline. Bridged people (`matrix/bob:example.org`) show a state only
// while their bridge reports one, and people on other HFCP servers only while
// their server does: unlisted, they show nothing, not offline. Everyone else
// (bots, other people's bridges, XMPP contacts elsewhere) has no presence at
// all: apps show nothing for them, never "offline".

import { LEVEL_TEXT, type ConvLevel } from './security.ts'
import type { BridgeObj, Conversation, Member, User } from './types'

export type PresenceState = 'online' | 'idle' | 'dnd' | 'offline'
export type Status = 'auto' | 'idle' | 'dnd' | 'invisible'

/** What others see of a person. `mobile` only with online: only phones are in use. */
export interface Presence {
  state: PresenceState
  mobile?: boolean
}

/** What I see of myself: plus the status I chose and when it ends (ISO, or null). */
export interface SelfPresence extends Presence {
  addr: string
  status: Status
  until: string | null
}

export interface PresenceModel {
  /** Lowercase bare address → presence (only people who aren't offline, plus changes). */
  people: Map<string, Presence>
  me: SelfPresence | null
  /** A snapshot has come: until then nobody is shown (not even offline). */
  loaded: boolean
}

export function emptyPresence(): PresenceModel {
  return { people: new Map(), me: null, loaded: false }
}

const STATES = new Set(['online', 'idle', 'dnd', 'offline'])
const STATUSES = new Set(['auto', 'idle', 'dnd', 'invisible'])

/** A presence from the wire, or null if it isn't one. */
function parse(d: unknown): Presence | null {
  const x = d as { state?: unknown; mobile?: unknown } | null
  if (!x || typeof x.state !== 'string' || !STATES.has(x.state)) return null
  const p: Presence = { state: x.state as PresenceState }
  if (p.state === 'online' && x.mobile === true) p.mobile = true
  return p
}

function parseSelf(d: unknown, fallbackAddr: string): SelfPresence | null {
  const p = parse(d)
  if (!p) return null
  const x = d as { addr?: unknown; status?: unknown; until?: unknown }
  const status = typeof x.status === 'string' && STATUSES.has(x.status) ? (x.status as Status) : 'auto'
  const until = typeof x.until === 'string' && x.until ? x.until : null
  return { ...p, addr: typeof x.addr === 'string' && x.addr ? x.addr : fallbackAddr, status, until }
}

/** Addresses as keys: lowercase, without our own domain. */
export function presenceKey(addr: string, domain?: string | null): string {
  const a = (addr || '').toLowerCase()
  const d = (domain || '').toLowerCase()
  if (d && a.endsWith('@' + d)) return a.slice(0, -(d.length + 1))
  return a
}

/** A presence.snapshot (or GET /v1/presence): replaces everything. */
export function applySnapshot(model: PresenceModel, data: unknown, domain?: string | null): PresenceModel {
  const d = data as { people?: unknown; me?: unknown } | null
  const people = new Map<string, Presence>()
  for (const x of Array.isArray(d?.people) ? d.people : []) {
    const p = parse(x)
    const addr = (x as { addr?: unknown })?.addr
    if (p && typeof addr === 'string' && addr) people.set(presenceKey(addr, domain), p)
  }
  const me = d?.me ? parseSelf(d.me, model.me?.addr || '') : model.me
  return { people, me, loaded: true }
}

/**
 * A presence event: about someone else, or (with `status`) about me. `myAddr`
 * decides which; my own presence is kept in `me`, not in `people`.
 */
export function applyPresenceEvent(model: PresenceModel, data: unknown, myAddr: string, domain?: string | null): PresenceModel {
  const addr = (data as { addr?: unknown })?.addr
  if (typeof addr !== 'string' || !addr) return model
  const key = presenceKey(addr, domain)
  if (myAddr && key === presenceKey(myAddr, domain)) {
    const me = parseSelf(data, addr)
    return me ? { ...model, me } : model
  }
  const p = parse(data)
  if (!p) return model
  const people = new Map(model.people)
  if (p.state === 'offline') people.delete(key)
  else people.set(key, p)
  return { ...model, people }
}

// ---------------------------------------------------------------------------
// Who has presence

const BRIDGED_RE = /^\*?[a-z0-9-]{1,32}\//i
const BRIDGE_USER_RE = /^\*([a-z0-9-]{1,32})\/(.+)$/i

/** Someone in a list, a member, or a user: what decides whether they have presence. */
export interface Who {
  addr: string
  kind?: string
  network?: string
}

/**
 * Is this person's presence always known to me, so that not being listed
 * means offline? People on this server (no `kind`, no remote `network`, not
 * a bridged address), and my own bridges' users (`*net/<me>`). Bridged
 * people are known only while reported (isBridgedPerson); everyone else
 * shows nothing.
 */
export function hasPresence(w: Who, myAddr: string | null | undefined, domain?: string | null): boolean {
  const addr = presenceKey(w.addr, domain)
  const b = BRIDGE_USER_RE.exec(addr)
  if (b) return !!myAddr && b[2] === presenceKey(myAddr, domain)
  if (w.kind && w.kind !== 'person') return false
  if (w.network) return false
  if (BRIDGED_RE.test(addr)) return false
  // Qualified with another server's domain (or an xmpp:/hfcp: contact): remote.
  if (addr.includes('@') || addr.includes(':')) return false
  return true
}

/**
 * A person on another network that a bridge brings in (`net/id`, §10.3), not
 * a bridge's own user (`*net/owner`). Their bridge may report their presence.
 */
export function isBridgedPerson(w: Who, domain?: string | null): boolean {
  const addr = presenceKey(w.addr, domain)
  if (addr.startsWith('*')) return false
  return w.kind === 'bridged' || BRIDGED_RE.test(addr)
}

/** Someone on another HFCP server (`bob@b.example`): their server may tell ours their status. */
export function isRemoteHfcp(w: Who, domain?: string | null): boolean {
  if (w.kind && w.kind !== 'person') return false
  if (w.network && w.network !== 'hfcp') return false
  const addr = presenceKey(w.addr, domain)
  return addr.includes('@') && !addr.includes(':') && !BRIDGED_RE.test(addr)
}

/**
 * A person's presence as shown: null when they have none; offline when not
 * listed. A bridged person shows only what their bridge reported (§6.12), and
 * someone on another HFCP server only what their server did,
 * and nothing (not offline) when it reported nothing.
 */
export function presenceOf(model: PresenceModel, w: Who, myAddr: string | null | undefined, domain?: string | null): Presence | null {
  if (isBridgedPerson(w, domain) || isRemoteHfcp(w, domain)) return model.people.get(presenceKey(w.addr, domain)) || null
  if (!hasPresence(w, myAddr, domain)) return null
  const key = presenceKey(w.addr, domain)
  if (myAddr && key === presenceKey(myAddr, domain)) return model.me ? myShown(model.me) : null
  if (!model.loaded) return model.people.get(key) || null
  return model.people.get(key) || { state: 'offline' }
}

/**
 * How my own avatar looks: what I chose wins (invisible shows as a hollow
 * ring with its own words), else what others see.
 */
export function myShown(me: SelfPresence): Presence & { invisible?: boolean } {
  if (me.status === 'invisible') return { state: 'offline', invisible: true }
  if (me.status === 'dnd') return { state: 'dnd' }
  if (me.status === 'idle') return { state: 'idle' }
  return { state: me.state === 'offline' ? 'online' : me.state, mobile: me.mobile }
}

// ---------------------------------------------------------------------------
// Words

/** "Online", "Online on phone", "Away", "Do not disturb", "Offline" ("Invisible" for my own). */
export function stateText(p: Presence & { invisible?: boolean }): string {
  if (p.invisible) return 'Invisible'
  switch (p.state) {
    case 'online':
      return p.mobile ? 'Online on phone' : 'Online'
    case 'idle':
      return 'Away'
    case 'dnd':
      return 'Do not disturb'
    default:
      return 'Offline'
  }
}

/** The screen reader's name for an avatar: "Bob, online on phone"; just the name without presence. */
export function presenceLabel(name: string, p: (Presence & { invisible?: boolean }) | null): string {
  if (!p) return name
  return `${name}, ${stateText(p).toLowerCase()}`
}

/** A bridge's own user: running or not. */
export function bridgeRunningText(running: boolean): string {
  return running ? 'Running' : 'Not running'
}

// ---------------------------------------------------------------------------
// My status outside this server (GET /me/status-sharing)

export interface ShareConn {
  kind: 'hfcp' | 'xmpp' | 'bridge'
  name: string
  net?: string
  level: string
  shared: boolean
  why?: string
}

export interface Sharing {
  enabled: boolean
  connections: ShareConn[]
}

/** A lock level from the wire; one this app doesn't know reads as the worst. */
export function asLevel(l: string): ConvLevel {
  return l in LEVEL_TEXT ? (l as ConvLevel) : 'compromised'
}

/** Under a connection: whether my status goes there, or why not. */
export function shareNote(c: ShareConn): string {
  if (!c.shared) return `Not shown. ${c.why || ''}`.trim()
  if (c.kind === 'bridge') return 'Shown on your account there.'
  return 'Shown to people there you have a chat with.'
}

// ---------------------------------------------------------------------------
// Choosing a status

export const STATUS_CHOICES: { status: Status; label: string; about?: string }[] = [
  { status: 'auto', label: 'Online', about: 'Automatic: away after 10 minutes without using any of your devices.' },
  { status: 'idle', label: 'Away' },
  {
    status: 'dnd',
    label: 'Do not disturb',
    about: 'No notification sounds or pop-ups; calls show in the app without ringing. Mentions still count as unread.',
  },
  { status: 'invisible', label: 'Invisible', about: 'You’ll appear offline to everyone, here and on other servers, but you can still use the app as usual.' },
]

export interface UntilChoice {
  key: '30m' | '1h' | '8h' | 'morning' | 'forever'
  label: string
  /** null: until I change it. */
  until: Date | null
}

/** The next 08:00 local time after `now` ("until tomorrow morning"). */
export function nextMorning(now: Date): Date {
  const d = new Date(now)
  d.setHours(8, 0, 0, 0)
  if (d.getTime() <= now.getTime()) d.setDate(d.getDate() + 1)
  return d
}

export function untilChoices(now: Date): UntilChoice[] {
  const plus = (ms: number) => new Date(now.getTime() + ms)
  const morning = nextMorning(now)
  const today = morning.getDate() === now.getDate()
  return [
    { key: '30m', label: 'For 30 minutes', until: plus(30 * 60_000) },
    { key: '1h', label: 'For 1 hour', until: plus(60 * 60_000) },
    { key: '8h', label: 'For 8 hours', until: plus(8 * 60 * 60_000) },
    { key: 'morning', label: today ? 'Until 8:00 this morning' : 'Until tomorrow, 8:00', until: morning },
    { key: 'forever', label: 'Until I change it', until: null },
  ]
}

const two = (n: number) => String(n).padStart(2, '0')
const hm = (d: Date) => `${two(d.getHours())}:${two(d.getMinutes())}`

/** "until 14:30" today, "until tomorrow 08:00", else "until Tue 08:00"; empty without an end. */
export function fmtUntil(until: string | null | undefined, now: Date): string {
  if (!until) return ''
  const d = new Date(until)
  if (isNaN(d.getTime())) return ''
  const day = (x: Date) => new Date(x.getFullYear(), x.getMonth(), x.getDate()).getTime()
  const days = Math.round((day(d) - day(now)) / 86_400_000)
  if (days <= 0) return `until ${hm(d)}`
  if (days === 1) return `until tomorrow ${hm(d)}`
  if (days < 7) return `until ${d.toLocaleDateString(undefined, { weekday: 'short' })} ${hm(d)}`
  return `until ${d.toLocaleDateString(undefined, { day: 'numeric', month: 'short' })}`
}

/** Do not disturb is on for me: chosen, or said by one of my devices (an XMPP app). */
export function dndOn(me: SelfPresence | null | undefined): boolean {
  return !!me && (me.status === 'dnd' || me.state === 'dnd')
}

/**
 * May this browser show a notification (or ring)? Not when they're off or
 * the chat is in front, and never in do not disturb; unread counts are
 * unaffected (they're the server's).
 */
export function mayNotify(o: { enabled: boolean; ready: boolean; front: boolean; me: SelfPresence | null | undefined }): boolean {
  return o.enabled && o.ready && !o.front && !dndOn(o.me)
}

// ---------------------------------------------------------------------------
// Activity: am I using this device?

export const IDLE_AFTER = 10 * 60_000

/**
 * Follows input and visibility and reports only transitions: inactive after
 * IDLE_AFTER without input or when the page is hidden, active again on input
 * while visible. The clock is passed in, so it can be tested.
 */
export class Activity {
  private last: number
  private visible: boolean
  private report: (active: boolean) => void
  private idleAfter: number
  active: boolean
  constructor(report: (active: boolean) => void, now: number, visible: boolean, idleAfter = IDLE_AFTER) {
    this.report = report
    this.idleAfter = idleAfter
    this.last = now
    this.visible = visible
    this.active = visible
  }
  private set(on: boolean) {
    if (on === this.active) return
    this.active = on
    this.report(on)
  }
  /** Pointer, key, touch or wheel. */
  input(now: number) {
    this.last = now
    if (this.visible) this.set(true)
  }
  visibility(visible: boolean, now: number) {
    this.visible = visible
    if (visible) {
      this.last = now
      this.set(true)
    } else this.set(false)
  }
  /** Called now and then: goes idle once input stopped long enough. */
  tick(now: number) {
    if (this.active && now - this.last >= this.idleAfter) this.set(false)
  }
}

// ---------------------------------------------------------------------------
// People lists and bridges' people

/** Lists of people hold people (and bots where shown), never bridges' users or bridged people. */
export function isListablePerson(u: Pick<User, 'addr' | 'kind'>): boolean {
  if (u.kind === 'bridged') return false
  return !BRIDGED_RE.test(u.addr || '')
}

export function peopleOnly<T extends Pick<User, 'addr' | 'kind'>>(list: T[]): T[] {
  return list.filter(isListablePerson)
}

export interface BridgePerson {
  addr: string
  name: string
  /** Their id on that network ("ann.k"), as the bridge reports it. */
  remote: string
  conv: string
  avatar_url?: string
}

/**
 * The people on a bridge's network I have direct chats with (its portals):
 * bridged members of my direct conversations whose network is the bridge's.
 * Only what my conversation list already shows.
 */
export function bridgePeople(convs: Conversation[], bridge: Pick<BridgeObj, 'net'>): BridgePerson[] {
  const out = new Map<string, BridgePerson>()
  for (const c of convs) {
    if (c.type !== 'direct') continue
    for (const m of c.members as Member[]) {
      if (m.kind !== 'bridged') continue
      const net = (m.bridged?.net || m.addr.split('/')[0] || '').toLowerCase()
      if (net !== bridge.net.toLowerCase()) continue
      const key = m.addr.toLowerCase()
      const remote = m.bridged?.remote || m.addr.slice(m.addr.indexOf('/') + 1)
      if (!out.has(key)) out.set(key, { addr: m.addr, name: m.display_name || m.addr, remote, conv: c.id, avatar_url: m.avatar_url })
    }
  }
  return [...out.values()].sort((a, b) => a.name.localeCompare(b.name))
}
