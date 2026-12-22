// SPDX-License-Identifier: AGPL-3.0-or-later
//
// ThirdParty.tsx: telling people who is in the path (spec §5.4). Short by
// design: a title, one or two lines, and the rest under "Read more".
//  - SecurityLock: the lock shown wherever someone is signed in (the
//    conversation list, every conversation, the call screen). Green "Secure"
//    (closed lock), amber "Through Tailscale" (lock with a warning mark: a
//    tunnel that keeps TLS end to end), red "Not secure" (open lock: no
//    encryption, or "Not secure · Cloudflare", a provider that decrypts the
//    traffic, which is allowed but can read every message). Shape and label
//    change with the colour.
//    Tapping it opens the sheet that names every party in the path.
//  - WarnGate: Continue/Cancel before going on through a warn-category host.
//  - RefusedBlock / RefusedInline: a refused third party (full screen, and the
//    sign-in form's alert). They never name the list category up front; it
//    appears only in the technical detail under "Read more".

import { useId, useState, type ReactNode } from 'react'
import { currentRoute, getSession, lastServer } from '../lib/api'
import { S, useStore } from '../lib/store'
import { ThirdPartyError, decrypts, normalizeHost, providerName, isUnknownVpn, refused, viaWarning, type TpWarning } from '../lib/thirdparty'
import { useWarnings } from '../lib/tpwarn'
import { Icon, Modal, type IconName } from './ui'
import { LEVEL_TEXT, accountLevel, connectionSecure, effectiveLevel, pageSecure, platformLabel, testModeWaived, type ConvLevel, type SecurityParty } from '../lib/security'
import type { Conversation } from '../lib/types'

// ---------------------------------------------------------------------------
// Pieces

/** A "Read more" disclosure: a real button with aria-expanded. */
export function ReadMore({ children, className = '' }: { children: ReactNode; className?: string }) {
  const [open, setOpen] = useState(false)
  const id = useId()
  return (
    <div className={className}>
      <button
        type="button"
        aria-expanded={open}
        aria-controls={id}
        onClick={() => setOpen((o) => !o)}
        className="inline-flex items-center gap-1 rounded text-sm font-medium text-accent hover:underline dark:text-[#8db4ff]"
      >
        Read more
        <Icon name="chevronDown" className={`size-4 transition-transform ${open ? 'rotate-180' : ''}`} />
      </button>
      <div id={id} hidden={!open} className="mt-2">
        {children}
      </div>
    </div>
  )
}

function Point({ icon, children }: { icon: IconName; children: ReactNode }) {
  return (
    <li className="flex gap-2.5 text-sm">
      <Icon name={icon} className="mt-0.5 size-4 shrink-0 opacity-70" />
      <span>{children}</span>
    </li>
  )
}

export type LockLevel = 'green' | 'amber' | 'red'
const ICON: Record<LockLevel, IconName> = { green: 'lock', amber: 'lockWarn', red: 'lockOpen' }
const TONE: Record<LockLevel, string> = {
  green: 'bg-emerald-50 text-emerald-800 dark:bg-emerald-950 dark:text-emerald-300',
  // Amber leans orange so it never reads as the yellow of "Another network".
  amber: 'bg-[#fde3bf] text-[#8a3c00] dark:bg-[#f59e0b]/20 dark:text-[#fdb05a]',
  red: 'bg-red-100 text-red-800 dark:bg-red-950 dark:text-red-200',
}
// On the call screen's dark background.
const TONE_DARK: Record<LockLevel, string> = {
  green: 'bg-emerald-400/15 text-emerald-300',
  amber: 'bg-amber-400/15 text-amber-300',
  red: 'bg-red-500/20 text-red-300',
}

// A conversation's lock: five levels (lib/security.ts). Dark green is a solid
// fill, so it never reads as the pale green of "Secure"; yellow and amber
// differ in hue, label and shape. Text contrast is 5.3:1 or more everywhere.
const C_ICON: Record<ConvLevel, IconName> = { local: 'lockHome', secure: 'lock', platform: 'lockLink', middleman: 'lockWarn', compromised: 'lockOpen' }
const C_TONE: Record<ConvLevel, string> = {
  local: 'bg-[#1e7a4c] text-white',
  secure: TONE.green,
  platform: 'bg-[#fbf0a6] text-[#574a00] dark:bg-[#d4b400]/20 dark:text-[#f0d43a]',
  middleman: TONE.amber,
  compromised: TONE.red,
}
const C_TONE_DARK: Record<ConvLevel, string> = {
  local: 'bg-[#1e7a4c] text-white',
  secure: TONE_DARK.green,
  platform: 'bg-[#d4b400]/20 text-[#f0d43a]',
  middleman: TONE_DARK.amber,
  compromised: TONE_DARK.red,
}
const ACCOUNT_LEVEL: Record<LockLevel, ConvLevel> = { green: 'secure', amber: 'middleman', red: 'compromised' }

/** The lock glyph in a round badge (for headings). */
export function LockMark({ level, className = 'size-10' }: { level: LockLevel | ConvLevel; className?: string }) {
  const l: ConvLevel = level in ACCOUNT_LEVEL ? ACCOUNT_LEVEL[level as LockLevel] : (level as ConvLevel)
  return (
    <span className={`flex shrink-0 items-center justify-center rounded-full ${C_TONE[l]} ${className}`}>
      <Icon name={C_ICON[l]} className="size-1/2" />
    </span>
  )
}

/** A lock level as a small static pill: its colour, icon and words (for lists and rows). */
export function LevelChip({ level, prefix = '', className = '' }: { level: ConvLevel; prefix?: string; className?: string }) {
  const label = LEVEL_TEXT[level].label
  return (
    <span className={`inline-flex h-6 shrink-0 items-center gap-1 rounded-full px-2 text-xs font-medium ${C_TONE[level]} ${className}`} data-lock={level} title={LEVEL_TEXT[level].line}>
      <Icon name={C_ICON[level]} className="size-3.5 shrink-0" />
      {prefix}
      {label}
    </span>
  )
}

function SheetHead({ level, title, onClose }: { level: LockLevel | ConvLevel; title: string; onClose?: () => void }) {
  return (
    <div className="flex items-center gap-3">
      <LockMark level={level} />
      <h2 className="min-w-0 flex-1 text-lg font-semibold leading-tight">{title}</h2>
      {onClose && (
        <button type="button" className="icon-btn -mr-2" onClick={onClose} aria-label="Close">
          <Icon name="close" />
        </button>
      )}
    </div>
  )
}

// ---------------------------------------------------------------------------
// Red: a refused third party

/**
 * What to say about a refusal: the host, and a technical line for "Read more"
 * (the list entry it matched and the error code). Never the category, and
 * never the server's message verbatim (it names the category).
 */
export function refusalOf(err: Error): { host: string; detail: string; client: boolean } {
  const code = 'transport.third_party'
  if (err instanceof ThirdPartyError) {
    return {
      host: err.host,
      detail: `Matched ${err.entry.host} on the refused list · ${code}`,
      client: err.host === normalizeHost(location.hostname),
    }
  }
  // The server's own refusal: take the host (and the entry) from its message.
  const by = /served by ([a-z0-9.-]+)/i.exec(err.message)
  const server = getSession()?.origin || lastServer()
  let host = by?.[1] || ''
  if (!host && server) {
    try {
      host = new URL(server).host
    } catch {
      host = server
    }
  }
  const entry = /listed as ([a-z0-9.-]+[a-z0-9])/i.exec(err.message)?.[1] || (host ? refused(host)?.host : '') || ''
  return { host: host || 'This server', detail: entry ? `Matched ${entry} on the refused list · ${code}` : code, client: false }
}

function RefusedPoints({ detail }: { detail: string }) {
  return (
    <>
      <ul className="space-y-2.5">
        <Point icon="lockSlash">End-to-end encryption only protects you when you control the ends. Here one end is a server you don’t control, so encryption can’t help.</Point>
        <Point icon="relay">Even if it’s only a proxy in between, what passes through it may be read or changed.</Point>
        <Point icon="home">Use a server you run yourself, or ask whoever runs yours.</Point>
      </ul>
      {detail && <p className="mt-3 break-words text-xs opacity-70">{detail}</p>}
    </>
  )
}

/** The full-screen block. */
export function RefusedBlock({ err, action }: { err: Error; action?: ReactNode }) {
  const r = refusalOf(err)
  return (
    <div role="alert" className="w-full max-w-md rounded-2xl border border-line bg-panel p-6 shadow-sm">
      <SheetHead level="red" title="Not secure" />
      <p className="mt-4 text-sm">
        <strong className="font-semibold">{r.host}</strong> is an untrusted third-party server. Chat can’t guarantee your security there, so it won’t connect.
      </p>
      <ReadMore className="mt-3">
        <div className="text-muted">
          <RefusedPoints detail={r.detail} />
        </div>
      </ReadMore>
      {action && <div className="mt-5">{action}</div>}
    </div>
  )
}

/** The sign-in form's short alert. */
export function RefusedInline({ err }: { err: ThirdPartyError }) {
  const r = refusalOf(err)
  return (
    <div className="mt-4 rounded-xl bg-red-50 px-3 py-2.5 text-red-900 dark:bg-red-950 dark:text-red-100">
      <p role="alert" className="flex gap-2 text-sm">
        <Icon name="lockOpen" className="mt-0.5 size-4 shrink-0 text-red-700 dark:text-red-300" />
        <span>
          <strong className="font-semibold">{r.host}</strong> is an untrusted third party. Chat won’t connect.
        </span>
      </p>
      <ReadMore className="mt-1.5 pl-6">
        <RefusedPoints detail={r.detail} />
      </ReadMore>
    </div>
  )
}

// ---------------------------------------------------------------------------
// Amber: third parties the operator chose

interface Group {
  provider: string
  hosts: string[]
  icon: IconName
  whys: string[]
  /** It terminates TLS: it can read every message (red). */
  decrypts: boolean
  /** For a detected proxy: the request headers that showed it. */
  detected: string[]
}
function iconOf(w: TpWarning): IconName {
  if (w.about === 'proxy') return 'proxy'
  const c = w.category.replace(/-decrypting$/, '')
  return c === 'relay' ? 'relay' : c === 'cloud' ? 'cloud' : c === 'hosting' ? 'globe' : 'alert'
}
/** One row per provider (warnings are already deduped by about and host). Providers that decrypt come first. */
export function groupWarnings(list: TpWarning[]): Group[] {
  const out = new Map<string, Group>()
  for (const w of list) {
    const p = providerName(w)
    const g = out.get(p) || { provider: p, hosts: [], icon: iconOf(w), whys: [], decrypts: false, detected: [] }
    const h = w.host || (w.about === 'proxy' ? 'in front of the server' : '')
    if (h && !g.hosts.includes(h)) g.hosts.push(h)
    if (w.why && !g.whys.includes(w.why)) g.whys.push(w.why)
    for (const d of w.detected || []) if (!g.detected.includes(d)) g.detected.push(d)
    g.decrypts ||= decrypts(w)
    out.set(p, g)
  }
  return [...out.values()].sort((a, b) => Number(b.decrypts) - Number(a.decrypts))
}

export function ProviderRows({ list }: { list: TpWarning[] }) {
  return (
    <ul className="space-y-1.5">
      {groupWarnings(list).map((g) => (
        <li
          key={g.provider}
          className={`flex items-center gap-2.5 rounded-xl px-3 py-2 text-sm ${
            g.decrypts ? 'bg-red-100 text-red-950 dark:bg-red-950 dark:text-red-100' : 'bg-amber-100 text-amber-950 dark:bg-amber-950 dark:text-amber-100'
          }`}
        >
          <Icon name={g.decrypts ? 'lockOpen' : g.icon} className="size-4 shrink-0" />
          <span className="min-w-0 truncate">
            <strong className="font-semibold">
              {g.decrypts ? 'Readable by' : 'Through'} {g.provider}
            </strong>
            {g.hosts.length > 0 && ` · ${g.hosts.join(', ')}`}
          </span>
        </li>
      ))}
    </ul>
  )
}

const PASS = 'Your messages pass through a service you don’t control. It can see who connects and when, not what’s said.'
const PASS_RED = 'It decrypts the connection to your server, so it can read every message and change what passes through.'
/** The one-line summary under the provider rows. */
function passLine(list: TpWarning[]): string {
  const gs = groupWarnings(list)
  const red = gs.filter((g) => g.decrypts)
  if (!red.length) return gs.length && gs.every((g) => isUnknownVpn(g.provider)) ? 'This address may be on a company’s VPN, which could see who connects and when, not what’s said.' : PASS
  return `${red.map((g) => g.provider).join(' and ')}: ${PASS_RED.charAt(0).toLowerCase()}${PASS_RED.slice(1)}`
}

function AmberMore({ list, clientOnly = false }: { list: TpWarning[]; clientOnly?: boolean }) {
  const gs = groupWarnings(list)
  const whys = [...new Set(gs.flatMap((g) => (isUnknownVpn(g.provider) ? [] : g.whys)))]
  return (
    <div className="text-muted">
      <ul className="space-y-2.5">
        {gs.map((g) => (
          <Point key={g.provider} icon={g.decrypts ? 'lockOpen' : 'info'}>
            {g.decrypts
              ? `${g.provider} terminates TLS in front of your server: it can read every message, your password when you sign in, and every file.`
              : isUnknownVpn(g.provider)
                ? g.whys.join(' ')
                : `${g.provider} keeps the encryption end to end: it can see who connects, when and how much, not what’s said.`}
            {g.detected.length > 0 && ` Your server saw its request headers (${g.detected.join(', ')}).`}
          </Point>
        ))}
        <Point icon="server">
          {clientOnly ? 'Whoever set up this copy of Chat chose this.' : 'Your server’s operator chose this.'} It’s allowed, but it’s not as private as a server reached
          directly.
        </Point>
      </ul>
      {whys.map((w) => (
        <p key={w} className="mt-2 text-xs opacity-70">
          {w}
        </p>
      ))}
    </div>
  )
}

/** "Continue?" before going on with a server (or web client) on a warn host. */
export function WarnGate({ list, onContinue, onCancel, cancelLabel = 'Cancel' }: { list: TpWarning[]; onContinue: () => void; onCancel: () => void; cancelLabel?: string }) {
  const clientOnly = list.every((w) => w.about === 'client')
  const red = list.some(decrypts)
  const title = red ? 'Not secure' : 'Third party in the path'
  return (
    <Modal open onClose={onCancel} label={title}>
      <SheetHead level={red ? 'red' : 'amber'} title={title} />
      <div className="mt-4">
        <ProviderRows list={list} />
      </div>
      <p className="mt-3 text-sm">{passLine(list)}</p>
      <ReadMore className="mt-2">
        <AmberMore list={list} clientOnly={clientOnly} />
        <p className="mt-2 text-xs text-muted">We’ll remember your answer{clientOnly ? ' in this browser' : ' for this server'}.</p>
      </ReadMore>
      <div className="mt-5 flex justify-end gap-2">
        <button type="button" className="btn-secondary" onClick={onCancel}>
          {cancelLabel}
        </button>
        <button type="button" className="btn-primary" onClick={onContinue} autoFocus>
          Continue
        </button>
      </div>
    </Modal>
  )
}

/** The warnings, for Account. */
export function WarnDetails({ list }: { list: TpWarning[] }) {
  return (
    <div>
      <ProviderRows list={list} />
      <p className="mt-2 text-sm">{passLine(list)}</p>
      <ReadMore className="mt-1.5">
        <AmberMore list={list} />
      </ReadMore>
    </div>
  )
}

// ---------------------------------------------------------------------------
// The security lock

/** The lock's state for the signed-in server, and the parties in the path. */
export interface LockState {
  level: LockLevel
  label: string
  /** `loopback`: plain http to a test-mode server at a loopback address, shown as secure (spec §5.4). */
  server: { host: string; encrypted: boolean; loopback: boolean }
  media: { host: string; encrypted: boolean; refused: boolean } | null
  client: string
  /** This page itself came over plain http from a non-loopback host: anyone on the network could change the app. */
  pageInsecure: boolean
  warnings: TpWarning[]
  /** Connected at this local address now (spec §4.1). */
  local?: string
  /** There, and nobody compared its certificate: a browser can't tell who ends TLS. */
  uncompared: boolean
}

export function lockState(about: TpWarning[]): LockState {
  const s = getSession()
  const route = currentRoute() || s?.local?.routes.find((r) => r.kind === 'pinned' && r.url === s.origin)
  const via = route && viaWarning(new URL(route.url).hostname, route.via, route.via_unknown)
  const warnings = via && !about.some((w) => w.about === 'server' && w.host === via.host) ? [...about, via] : about
  const uncompared = !!route && !s?.local?.accepted[route.url]?.compared
  const disc = S.disc || s?.disc || null
  const origin = s?.origin || ''
  const host = origin ? new URL(origin).host : ''
  // Spec §5.4's loopback test-mode exception: a test-mode server at localhost counts as encrypted for the lock.
  const loopback = !!origin && testModeWaived(origin, disc)
  const encrypted = !!origin && connectionSecure(origin, disc)
  // Calls go to the server itself (spec §6.9): its media ports, DTLS-SRTP, no STUN or TURN.
  const media: LockState['media'] = disc?.profiles?.includes('calls') && host ? { host: new URL(origin).hostname, encrypted: true, refused: false } : null
  const mediaBad = !!media && (media.refused || !media.encrypted)
  const pageInsecure = typeof window !== 'undefined' && !pageSecure({ isSecureContext: window.isSecureContext, hostname: location.hostname })
  const base: LockLevel = accountLevel({ encrypted, mediaBad, pageInsecure, warnings })
  const level: LockLevel = base === 'green' && uncompared ? 'amber' : base
  const gs = groupWarnings(warnings)
  const more = gs.length > 1 ? ` +${gs.length - 1}` : ''
  // Red only because a provider decrypts: name it ("Not secure · Cloudflare"); the open lock still says red.
  const byProvider = level === 'red' && encrypted && !mediaBad && !pageInsecure
  const label =
    level === 'green'
      ? 'Secure'
      : level === 'red'
        ? pageInsecure
          ? 'This page isn’t secure'
          : byProvider
            ? `Not secure · ${gs[0].provider}${more}`
            : 'Not secure'
        : gs.length
          ? `Through ${gs[0].provider}${more}`
          : 'Certificate not compared'
  return { level, label, server: { host, encrypted, loopback }, media, client: location.host, pageInsecure, warnings, local: route ? new URL(route.url).host : undefined, uncompared }
}

/**
 * The lock. `place` sets its look: the conversation list (label always
 * shown), a conversation header (label from md up; the shape still differs),
 * or the dark call screen.
 */
export function SecurityLock({ place, conv }: { place: 'list' | 'header' | 'call'; conv?: Conversation }) {
  useStore()
  const st = lockState(useWarnings())
  const [open, setOpen] = useState(false)
  if (conv) return <ConvLock place={place} st={st} conv={conv} open={open} setOpen={setOpen} />
  const tone = place === 'call' ? TONE_DARK[st.level] : TONE[st.level]
  const size = place === 'list' ? 'h-7 px-2.5 text-xs' : place === 'call' ? 'h-6 px-2 text-xs' : 'h-8 px-2 text-xs'
  return (
    <>
      <button
        type="button"
        onClick={() => setOpen(true)}
        className={`inline-flex min-w-0 shrink-0 items-center gap-1.5 rounded-full font-medium hover:brightness-95 ${size} ${tone}`}
        aria-label={`Security: ${st.label}. Show details`}
        title={st.label}
        data-lock={st.level}
      >
        <Icon name={ICON[st.level]} className="size-3.5 shrink-0" />
        <span className={`truncate ${place === 'header' ? 'hidden md:inline' : ''}`}>{st.label}</span>
      </button>
      {open && <LockSheet st={st} onClose={() => setOpen(false)} />}
    </>
  )
}

/** A conversation's lock: the worst of its own level and the account's (lib/security.ts). */
function ConvLock({ place, st, conv, open, setOpen }: { place: 'list' | 'header' | 'call'; st: LockState; conv: Conversation; open: boolean; setOpen: (o: boolean) => void }) {
  const level = effectiveLevel(conv, st.level)
  const parties = conv.security?.parties || []
  // The account's own words when it is what makes the lock amber or red ("Through Tailscale").
  const label =
    level === ACCOUNT_LEVEL[st.level] && st.level !== 'green' ? st.label : level === 'platform' ? platformLabel(parties) : LEVEL_TEXT[level].label
  const tone = place === 'call' ? C_TONE_DARK[level] : C_TONE[level]
  const size = place === 'call' ? 'h-6 px-2 text-xs' : 'h-8 px-2 text-xs'
  return (
    <>
      <button
        type="button"
        onClick={() => setOpen(true)}
        className={`inline-flex min-w-0 shrink-0 items-center gap-1.5 rounded-full font-medium hover:brightness-95 ${size} ${tone}`}
        aria-label={`Security: ${label}. Show details`}
        title={label}
        data-lock={level}
      >
        <Icon name={C_ICON[level]} className="size-3.5 shrink-0" />
        <span className={`truncate ${place === 'header' ? 'hidden md:inline' : ''}`}>{label}</span>
      </button>
      {open && <ConvLockSheet st={st} level={level} label={label} parties={parties} onClose={() => setOpen(false)} />}
    </>
  )
}

const PARTY_WORD: Record<ConvLevel, string> = {
  local: 'Your server',
  secure: 'Verified',
  platform: 'Another network',
  middleman: 'Third party',
  compromised: 'Not secure',
}

/** The parties the server names for this conversation, each with its own small lock. */
function ConvParties({ parties }: { parties: SecurityParty[] }) {
  return (
    <ul className="divide-y divide-line">
      {parties.map((p, i) => {
        const l = (LEVEL_TEXT as Record<string, unknown>)[p.level || ''] ? (p.level as ConvLevel) : 'platform'
        return (
          <li key={i} className="flex items-start gap-3 py-2 text-sm">
            <LockMark level={l} className="mt-0.5 size-7" />
            <span className="min-w-0 flex-1">
              <span className="block font-medium">
                {p.name || p.host || PARTY_WORD[l]}
                {p.host && p.name && <span className="font-normal text-muted"> · {p.host}</span>}
              </span>
              <span className="block text-xs text-muted">{p.why || PARTY_WORD[l]}</span>
            </span>
          </li>
        )
      })}
    </ul>
  )
}

function ConvLockSheet({ st, level, label, parties, onClose }: { st: LockState; level: ConvLevel; label: string; parties: SecurityParty[]; onClose: () => void }) {
  // When the account's connection is what sets the level, say what it says.
  const fromAccount = level === ACCOUNT_LEVEL[st.level] && st.level !== 'green'
  return (
    <Modal open onClose={onClose} label="Conversation security">
      <SheetHead level={level} title={level === 'middleman' && !(fromAccount && !st.warnings.length) ? 'Third party in the path' : label} onClose={onClose} />
      {fromAccount && st.level === 'amber' && !st.warnings.length ? (
        <Uncompared st={st} />
      ) : fromAccount && st.level === 'amber' ? (
        <>
          <div className="mt-4">
            <ProviderRows list={st.warnings} />
          </div>
          <p className="mt-3 text-sm">{passLine(st.warnings)}</p>
        </>
      ) : fromAccount && st.level === 'red' ? (
        <RedWhy st={st} />
      ) : (
        <p className="mt-3 text-sm">{LEVEL_TEXT[level].line}</p>
      )}
      {parties.length > 0 && (
        <div className="mt-3">
          <ConvParties parties={parties} />
        </div>
      )}
      <ReadMore className="mt-3">
        <p className="mb-2 text-xs text-muted">Your connection to your server:</p>
        <Parties st={st} />
      </ReadMore>
    </Modal>
  )
}

function Party({ name, host, state, bad }: { name: string; host: string; state: string; bad?: boolean }) {
  return (
    <div className="flex items-start justify-between gap-3 py-2">
      <dt className="text-sm text-muted">{name}</dt>
      <dd className="min-w-0 text-right text-sm">
        <span className="block truncate font-medium text-fg">{host}</span>
        <span className={`block text-xs ${bad ? 'font-semibold text-red-700 dark:text-red-300' : 'text-muted'}`}>{state}</span>
      </dd>
    </div>
  )
}

/** Amber at a local address whose certificate nobody compared (spec §4.1). */
function Uncompared({ st }: { st: LockState }) {
  return (
    <p className="mt-3 text-sm">
      You’re connected straight to <strong className="font-semibold">{st.local}</strong>, with the server’s own certificate. Nobody compared that certificate in this
      browser, so Chat can’t say for sure that nothing sits in between. Compare it under Account, Works without internet: turn the address off and set it up again.
    </p>
  )
}

/** Every party in the path: the server, its media server, this app, and how each is reached. */
function Parties({ st }: { st: LockState }) {
  const via = (about: TpWarning['about']) => groupWarnings(st.warnings.filter((w) => w.about === about)).map((g) => g.provider)
  const tail = (about: TpWarning['about']) => {
    const v = via(about)
    return v.length ? ` · through ${v.join(', ')}` : ''
  }
  return (
    <dl className="divide-y divide-line">
      <Party
        name="Your server"
        host={st.server.host}
        state={(st.server.loopback ? 'On this device (loopback, test mode)' : st.server.encrypted ? 'Encrypted (TLS)' : 'Not encrypted (test mode)') + tail('server')}
        bad={!st.server.encrypted}
      />
      {st.local && <Party name="Connected at" host={st.local} state="Directly, on your network or VPN" />}
      {via('proxy').length > 0 && <Party name="In front of it" host={via('proxy').join(', ')} state="A proxy" />}
      {st.media ? (
        <Party
          name="Media server (calls)"
          host={st.media.host}
          state={st.media.refused ? 'Untrusted third party: calls refused' : (st.media.encrypted ? 'Your server itself, encrypted (DTLS-SRTP)' : 'Not encrypted') + tail('media')}
          bad={st.media.refused || !st.media.encrypted}
        />
      ) : (
        <Party name="Media server (calls)" host="None" state="Calls are off on this server" />
      )}
      <Party
        name="This app"
        host={st.client}
        state={st.pageInsecure ? 'Served without encryption (plain http)' : `Served from here${tail('client')}`}
        bad={st.pageInsecure}
      />
    </dl>
  )
}

/** Why the account's lock is red: no encryption, an untrusted media server, or a provider that decrypts. */
function RedWhy({ st }: { st: LockState }) {
  if (st.pageInsecure) {
    return (
      <p className="mt-3 text-sm">
        This page came from <strong className="font-semibold">{st.client}</strong> without encryption (plain http). Anyone on the network could change the app and read
        your messages, however well your server is protected. Open the app over https.
      </p>
    )
  }
  if (!st.server.encrypted) {
    return <p className="mt-3 text-sm">{st.server.host} runs without encryption (test mode). Anyone on the network can read your messages.</p>
  }
  if (st.media && (st.media.refused || !st.media.encrypted)) {
    return <p className="mt-3 text-sm">Calls would go through {st.media.host}, which Chat can’t trust, so it won’t connect them.</p>
  }
  const red = st.warnings.filter(decrypts)
  return (
    <>
      <div className="mt-4">
        <ProviderRows list={red} />
      </div>
      <p className="mt-3 text-sm">{passLine(red)}</p>
      <p className="mt-2 text-sm text-muted">Your server’s operator chose it, so Chat allows it. It isn’t secure.</p>
    </>
  )
}

function LockSheet({ st, onClose }: { st: LockState; onClose: () => void }) {
  const title = st.level === 'amber' && st.warnings.length && !st.warnings.every((w) => isUnknownVpn(providerName(w))) ? 'Third party in the path' : st.label
  return (
    <Modal open onClose={onClose} label="Connection security">
      <SheetHead level={st.level} title={title} onClose={onClose} />
      {st.level === 'green' && (
        <p className="mt-3 text-sm">
          Encrypted to <strong className="font-semibold">{st.server.host}</strong>, which your household runs. Nothing else is in the path.
        </p>
      )}
      {st.level === 'red' && <RedWhy st={st} />}
      {st.level === 'amber' && !st.warnings.length && <Uncompared st={st} />}
      {st.level === 'amber' && st.warnings.length > 0 && (
        <>
          <div className="mt-4">
            <ProviderRows list={st.warnings} />
          </div>
          <p className="mt-3 text-sm">{passLine(st.warnings)}</p>
        </>
      )}
      <ReadMore className="mt-3">
        {st.level === 'amber' && st.warnings.length > 0 && (
          <div className="mb-3">
            <AmberMore list={st.warnings} clientOnly={st.warnings.every((w) => w.about === 'client')} />
          </div>
        )}
        {st.level === 'red' && st.warnings.length > 0 && (
          <div className="mb-3">
            <AmberMore list={st.warnings} clientOnly={st.warnings.every((w) => w.about === 'client')} />
          </div>
        )}
        <Parties st={st} />
      </ReadMore>
    </Modal>
  )
}
