// SPDX-License-Identifier: AGPL-3.0-or-later
// Protocol object shapes (spec/PROTOCOL-v0.1.md §4, §6, §8).

export interface Discovery {
  hfcp: string
  api: string
  server?: { name: string; version: string }
  domain: string | null
  profiles?: string[]
  limits?: { group_size?: number; upload_bytes?: number }
  /** Set by servers started in plaintext test mode. */
  insecure?: boolean
  /** Whether anyone may create an account (closed: the admin makes them). */
  registration?: 'open' | 'closed'
  /** Third parties refused (spec §5.4): the server's list version and size. */
  third_party?: {
    refused: boolean
    list_version: string
    hosts: number
    /** Third parties the operator chose (warn categories): shown to people, not refused. */
    warnings?: { about: 'server' | 'media' | 'push' | 'proxy'; host?: string; listed?: string; provider?: string; category: string; level?: string; detected?: string[]; why?: string }[]
  }
  /** The media server, when the Calls profile is on (spec §6.9). */
  calls?: { v?: number; udp?: number; tcp?: number; recording?: 'anyone' | 'starter' | 'off' }
  /** Protocol version and the features this server offers (spec §2.1). */
  version?: string
  features?: string[]
  /** Who may make bots (§11.1). */
  bots?: { create: 'everyone' | 'admins' | 'off' }
}

export interface User {
  id: string
  addr: string
  display_name: string
  avatar?: string | null
  /** Signed thumbnail URL of the avatar, for the viewer (spec §6.1). */
  avatar_url?: string
  /** Only on GET /me. */
  admin?: boolean
  /** Only on GET /me: how far this account's conversations may reach (§6.10). */
  reach?: Reach
  /** Only on GET /me, when an admin set any (§6.15). */
  limits?: Limits
  /** Only on GET /me: a child's account; GET /me/child has its rules (§6.13). */
  child?: boolean
  /** Only on GET /me: people may leave me a message when I don't answer (§6.9). */
  voicemail?: boolean
  /** person (absent), bot (§11) or bridged (§10). */
  kind?: 'person' | 'bot' | 'bridged'
  /** A bot: its owner, what it reads and the hosts it says it reaches (§11.1). */
  bot?: BotInfo
  /** A bridged person: their network and how they're known there (§10.3). */
  bridged?: BridgedInfo
}

/** A bridged person (§10.3): the network's code and how people know them there. */
export interface BridgedInfo {
  net?: string
  remote?: string
}

/** An account's reach, set by an admin (§6.10). */
export type Reach = 'local' | 'verified' | 'servers' | 'open'

/** What an admin took away from an account (§6.15). What is missing isn't limited. */
export interface Limits {
  calls?: 'home' | 'off'
  /** Attachments, sent and opened. */
  files?: 'home' | 'off'
  links?: 'off'
  new_per_day?: number
  per_hour?: number
}

export interface Member {
  addr: string
  display_name: string
  role: 'owner' | 'member'
  read_n: number
  avatar?: string | null
  avatar_url?: string
  /** person (absent), bot (§11) or bridged (§10). */
  kind?: 'person' | 'bot' | 'bridged'
  /** A bridged person: their network and how they're known there (§10.3). */
  bridged?: BridgedInfo
  /** The network a remote member is reached through: hfcp, xmpp, matrix, whatsapp… (absent for local people). */
  network?: string
  /** A remote member's server: paired or open (§12.8). */
  trust?: 'paired' | 'open'
}

/** A bridge a conversation reaches (§10.7). */
export interface ConvBridge {
  id?: string
  net: string
  name?: string
  federated?: boolean
  /** Hosts the bridge connects to, checked against the third-party list (§5.4). */
  reaches?: { host: string; category?: string | null; action?: 'refuse' | 'warn' | null; level?: 'middleman' | 'compromised' | null }[]
  servers?: string[]
  encrypted?: boolean
}

/**
 * hfcp: every member is local or on an HFCP server federating natively.
 * external: someone is reached through XMPP, a bridge or Matrix. Absent means hfcp.
 */
export type Tier = 'hfcp' | 'external'

export type Federation = 'off' | 'on' | 'locked'
export type History = 'joined' | 'shared'

export interface Conversation {
  id: string
  type: 'direct' | 'group'
  title: string | null
  host: string | null
  federation: Federation
  history: History
  members: Member[]
  last_n: number
  created_at: string
  /** Absent means hfcp (older servers). See lib/features.ts. */
  tier?: Tier
  /** Features every party supports; absent means all the client knows. Gate UI with has() in lib/features.ts. */
  features?: string[]
  bridges?: ConvBridge[]
  /** The conversation's lock, computed by the server (five levels; lib/security.ts). Absent on older servers. */
  security?: import('./security').ConvSecurity
  /** A chat that carries calls and their log, no messages (§10.11). */
  calls_only?: boolean
  /** Ids of the pinned messages, newest pin first; absent when there are none (§6.14). */
  pins?: string[]
  // Only in GET /conversations and GET /sync:
  last_message?: Message | null
  unread?: number
}

export type SpanType = 'bold' | 'italic' | 'underline' | 'strike' | 'spoiler' | 'code' | 'codeblock' | 'link' | 'mention'
export interface Span {
  t: SpanType
  s: number
  e: number
  href?: string
  addr?: string
  lang?: string
}
export interface Body {
  text: string
  spans?: Span[]
}

/** A message of mine to send later (§7.1). */
export interface Later {
  id: string
  conv: string
  at: string
  state: 'waiting' | 'sending' | 'failed'
  /** Why it failed, or why it is tried again. */
  error?: string
  type: string
  body?: Body
  reply_to?: string
  files?: { id: string; name?: string }[]
}

export interface FileRef {
  id: string
  mime?: string
  size?: number
  name?: string
  w?: number
  h?: number
  url?: string
  /** Signed URL of a thumbnail (images only, spec §6.6). */
  thumb?: string
  /** Of sound, when the server knows it. */
  duration_ms?: number
  /** This account may not open it, so there is no url (§6.13, §6.15). */
  blocked?: boolean
}

/** One line of a shared list (§6.5). */
export interface ListItem {
  id: string
  text: string
  done: boolean
}

export interface Message {
  id: string
  conv: string
  n: number
  from: { addr: string; device?: string }
  ts: { sent?: string; recv: string }
  type: string
  body?: Body
  fallback?: string
  reply_to?: string | null
  files?: FileRef[]
  persist: boolean
  origin?: unknown
  edited: boolean
  deleted: boolean
  reactions?: Record<string, string[]>
  /** Only on our own messages: the txn the sending device chose. */
  txn?: string
  /** On hfcp.call messages: the call as it ended (spec §6.9). */
  call?: Call
  /** A message left when this call wasn't answered (§6.5). */
  voicemail?: { call: string; seconds: number }
  /** What was said in it, as our server wrote it down (§6.9). */
  transcript?: { text: string; lang?: string }
  /** On hfcp.recording messages (§6.9). No files: we weren't in that call. */
  recording?: { call: string; seconds: number }
  /** On msg.poll messages (§6.5). Absent when an older server passed it on. */
  poll?: Poll
  /** A bot's buttons (§11.6). */
  actions?: { id: string; label: string; style?: 'default' | 'primary' | 'danger' }[]
  /** A bot's answer to someone's command or button (§11.7). */
  interaction?: { id: string; by: string; command?: string }
  /** On msg.list messages (§6.5). Absent when an older server passed it on. */
  list?: { title: string; items: ListItem[] }
  /** An answer only we were sent; never stored. */
  private?: boolean
  /** Only on our own: a bridge couldn't deliver it, and why (may be empty, §10.4). */
  undelivered?: string
}

/** A question with choices; votes are addresses (§6.5). */
export interface Poll {
  question: string
  options: { text: string; votes: string[] }[]
  multiple: boolean
  closed: boolean
}

export type RemoteState = 'calling' | 'voicemail' | 'dialing' | 'ringing' | 'answered' | 'busy' | 'no_answer' | 'refused' | 'failed'

export interface Call {
  id: string
  conv: string
  kind: 'audio' | 'video'
  by: string
  state: 'ringing' | 'active' | 'ended'
  started_at: string
  answered_at: string | null
  ended_at: string | null
  participants: string[]
  // Members who declined, by address (spec §6.9).
  declined?: string[]
  end_reason: null | 'hangup' | 'declined' | 'missed' | 'failed'
  /** Nobody answered, and the person called lets the caller leave a message (§6.9). */
  takes_voicemail?: boolean
  /** Being recorded now; `recorded` stays once it was (§6.9). */
  recording?: { by: string; since: string }
  recorded?: boolean
  // Only in a call through a bridge (§10.11):
  line?: { id: string; label: string }
  remote?: { addr: string; state: RemoteState; reason?: string }
  transfer?: { to: string; call: string; mode: 'now' | 'ask'; state: 'ringing' | 'talking' | 'sent' | 'returned' | 'no_answer' | 'declined' | 'failed' | 'taken_back' | 'done' }
  transferred_from?: { by: string; call: string; mode: 'now' | 'ask'; state: 'asking' | 'done'; returned?: boolean }
}

/** Someone allowed to call from a line (§10.11). */
export interface LinePerson {
  addr: string
  minutes_per_day?: number | null
  since: string
}

/** GET /me/lines: a line I may call from. */
export interface Line {
  /** `<bridge id>/<line id>` */
  id: string
  net: string
  label: string
  owner: string
  own: boolean
  available: boolean
  why?: string
  minutes_per_day?: number
  minutes_left?: number
  people?: LinePerson[]
}

/** A day's use of a line by one person: never whom they called. */
export interface LineUse {
  day: string
  line: string
  addr: string
  calls: number
  seconds: number
  cost?: number
  currency?: string
}

export interface Device {
  id: string
  name: string
  created_at: string
  last_seen: string | null
  current: boolean
}

export interface AdminUser extends User {
  admin: boolean
  disabled: boolean
  reach?: Reach
  limits?: Limits
  /** PATCH answers: conversations the account left because its reach was lowered. */
  left?: { id: string; title: string | null }[]
  created_at: string
  last_seen: string | null
  devices: number
}

export interface HfcpEvent {
  seq: number
  type: string
  conv: string | null
  at: string
  data: any // eslint-disable-line @typescript-eslint/no-explicit-any
}

export interface EphemeralEvent {
  type: 'typing' | 'msg.new' | string
  conv: string
  at: string
  data: any // eslint-disable-line @typescript-eslint/no-explicit-any
}

/** A host a bridge or bot reaches, as the server classified it (§5.4). */
export interface ReachedHost {
  host: string
  category?: string | null
  action?: 'refuse' | 'warn' | null
  level?: 'middleman' | 'compromised' | null
}

/** A bot's public facts (§6.1, §11.1). */
export interface BotInfo {
  owner: string
  about?: string
  public?: boolean
  reads?: 'mentions' | 'all'
  reaches?: ReachedHost[]
}

/** A Bot object (§11.1): GET /bots, GET /admin/bots. */
export interface Bot extends User {
  disabled: boolean
  allow_refused: boolean
  needs_approval: boolean
  deleted?: boolean
  commands?: { name: string; description: string }[]
  left?: { id: string; title: string | null }[]
}

/** A Bridge object (§10.1): GET /me/bridges, GET /admin/bridges. */
export interface BridgeObj {
  id: string
  net: string
  name: string
  about?: string
  /** The owner's address; null only for one the migration left without (§10.9). */
  owner: string | null
  /** The bridge's own user, `*net/owner`. */
  user: string
  federated: boolean
  reaches: ReachedHost[]
  features: string[]
  relays_household?: boolean
  disabled: boolean
  allow_refused?: boolean
  /** An admin lets it carry calls (§10.11). */
  allow_calls?: boolean
  lines?: { id: string; label: string; people: LinePerson[] }[]
  needs_approval?: boolean
  /** Why an admin must act on it. */
  note?: string
  deleted?: boolean
  created_at: string
  transport?: 'http' | 'xmpp-component'
  component?: { domain: string; connected: boolean }
  /** Whether the bridge program is connected to homewren now (§6.12). */
  connected?: boolean
  /** Not in the spec's object (yet): the lock a new portal starts with. */
  level?: string
  /** Only for a built-in bridge (§10.10): its account and state. */
  builtin?: BuiltinState
}

/** A built-in bridge's account and state (§10.10). */
export interface BuiltinState {
  module: string
  /** The account on the network: "@alice:example.org". */
  account: string | null
  /** The client API URL the account uses. */
  server: string | null
  /** The bridge's device on the network; null when logged out. */
  device: string | null
  state: 'off' | 'paused' | 'pending' | 'logged_out' | 'starting' | 'running' | 'error'
  /** Why, in a sentence, when it isn't running. */
  note?: string
  verified: boolean
}

/** GET /me/bridges/builtin: a network the server builds in, for me (§10.10). */
export interface BuiltinOffer {
  net: string
  name: string
  federated: boolean
  about: string
  /** The admin turned it on for me. */
  available: boolean
  /** Why not, in a sentence. */
  why?: string
  bridge: BridgeObj | null
}

/** The worker that runs a built-in network for everyone (§10.10). */
export interface BuiltinWorker {
  state: 'idle' | 'starting' | 'running' | 'paused'
  restarts: number
  note?: string
  since: string
  crypto?: string
}

/** GET /admin/bridges/builtin: one built-in network, as the admin sets it (§10.10). */
export interface BuiltinNet {
  net: string
  name: string
  federated: boolean
  about: string
  mode: 'off' | 'everyone' | 'chosen'
  people: { addr: string; display_name: string }[]
  /** Seconds; 0 turns catching up off. */
  catchup_max_age: number
  /** Messages per chat; 0 turns catching up off. */
  catchup_max_events: number
  worker: BuiltinWorker | null
  /** How many people have set it up. */
  bridges: number
  /** Why this server can't run it, in a sentence. */
  unavailable?: string
}

/** POST /me/bridges/{id}/login. */
export interface BuiltinLogin {
  bridge: BridgeObj
  /** Such as: the device is unverified. */
  warning?: string
}

/** POST /me/bridges, POST /admin/bridges, POST …/token. */
export interface BridgeCreated {
  bridge: BridgeObj
  token?: string
  /** An XMPP component's secret (§10.1). */
  secret?: string
}
