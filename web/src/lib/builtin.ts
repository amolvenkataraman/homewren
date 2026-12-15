// SPDX-License-Identifier: AGPL-3.0-or-later
//
// builtin.ts: built-in bridges (spec §10.10), the server runs them; a person
// signs their own account in from Settings › Bridges, never in chat, and an
// admin turns each network on. Pure helpers, unit-tested in
// test/builtin.test.ts; the screens (Bridges.tsx, Agents.tsx) call the API.
//   - the Matrix ID and homeserver a person types;
//   - a bridge's state, verification and worker as sentences;
//   - catching up: hours and messages as the admin types them.

import { sentence } from './bridges.ts'
import type { BridgeObj, BuiltinNet, BuiltinState, BuiltinWorker } from './types'

/** A built-in bridge (it has `builtin`), as opposed to a program the person runs with a token. */
export function isBuiltin(b: Pick<BridgeObj, 'builtin'> | null | undefined): boolean {
  return !!b?.builtin
}

// ---------------------------------------------------------------------------
// What a person types

/**
 * A Matrix ID as typed → `@alice:example.org`, or '' when it isn't one.
 * The leading `@` may be left out; spaces around it are dropped.
 */
export function matrixId(text: string): string {
  const s = text.trim()
  if (!s) return ''
  const id = s.startsWith('@') ? s : '@' + s
  return /^@[^\s:@]+:[^\s:@/]+(:\d{1,5})?$/.test(id) ? id : ''
}

/**
 * The hosts a built-in bridge for this account would reach, as the server
 * works them out: the Matrix ID's server name and the homeserver's host.
 */
export function accountHosts(id: string, homeserver = ''): string[] {
  const out: string[] = []
  const m = /^@[^:]+:(.+)$/.exec(id.trim())
  if (m) out.push(m[1].replace(/:\d+$/, '').toLowerCase())
  try {
    const h = homeserver.trim() ? new URL(homeserver.trim()).hostname.toLowerCase() : ''
    if (h && !out.includes(h)) out.push(h)
  } catch {
    // Not a URL: homeserverProblem says so.
  }
  return out
}

/** What's wrong with a typed homeserver URL ('' when it's fine or empty: it's optional). */
export function homeserverProblem(text: string): string {
  const s = text.trim()
  if (!s) return ''
  if (!/^https:\/\//i.test(s)) return 'The homeserver address starts with https://.'
  try {
    if (!new URL(s).hostname) return 'That isn’t a web address.'
  } catch {
    return 'That isn’t a web address.'
  }
  return ''
}

// ---------------------------------------------------------------------------
// A person's built-in bridge

export type BuiltinTone = 'ok' | 'busy' | 'wait' | 'off' | 'bad'

/** The badge beside the account: short words and a tone (never a lock's colour). */
export function builtinBadge(state: BuiltinState['state']): { text: string; tone: BuiltinTone } {
  switch (state) {
    case 'running':
      return { text: 'Connected', tone: 'ok' }
    case 'starting':
      return { text: 'Connecting…', tone: 'busy' }
    case 'logged_out':
      return { text: 'Logged out', tone: 'off' }
    case 'pending':
      return { text: 'Waiting for approval', tone: 'wait' }
    case 'off':
      return { text: 'Turned off', tone: 'off' }
    case 'paused':
      return { text: 'Paused', tone: 'wait' }
    default:
      return { text: 'Not working', tone: 'bad' }
  }
}

/**
 * The bridge's state as a sentence for its owner. The server's `note` says
 * why, when it has one; otherwise our own words. `label` is the network's
 * name ("Matrix").
 */
export function builtinStateText(b: Pick<BuiltinState, 'state' | 'note' | 'account'>, label: string): string {
  const note = sentence(b.note)
  if (note) return note
  const who = b.account || `your ${label} account`
  switch (b.state) {
    case 'running':
      return `Connected to ${label} as ${who}. New messages arrive here.`
    case 'starting':
      return `Connecting to ${label}…`
    case 'logged_out':
      return `Not logged in to ${label}. Log in with your ${label} password to connect ${who}.`
    case 'pending':
      return `Waiting for an admin to approve it: your account’s server is one Chat refuses.`
    case 'off':
      return `An admin turned the built-in ${label} bridge off for you. Your account stays set up and reconnects when they turn it back on.`
    case 'paused':
      return `The ${label} bridge is paused on this server after repeated problems. An admin can restart it.`
    default:
      return `Something went wrong with your ${label} bridge. Try logging in again.`
  }
}

/** Whether a fresh login is what fixes it: not while it's off, paused or waiting for an admin. */
export function canLogIn(state: BuiltinState['state']): boolean {
  return state === 'logged_out' || state === 'running' || state === 'starting' || state === 'error'
}

/** Whether the bridge is signed in (has a device), so Log out makes sense. */
export function signedIn(b: Pick<BuiltinState, 'device'>): boolean {
  return !!b.device
}

/** The device's verification, or null while it isn't signed in. */
export function verifiedText(b: Pick<BuiltinState, 'device' | 'verified'>, label: string): { text: string; verified: boolean } | null {
  if (!b.device) return null
  if (b.verified) return { text: `Verified with your other ${label} sessions.`, verified: true }
  return { text: `Not verified. Your other ${label} apps may not share message keys with it, and may show it as an unknown session. Log in again with your recovery key to verify it.`, verified: false }
}

/** A failed create or login, as shown under the form. */
export function loginErrorText(err: { code?: string; message?: string } | null | undefined, label: string): string {
  const code = err?.code || ''
  const theirs = err?.message && !/^Server error|^http_/.test(err.message) ? sentence(err.message) : ''
  if (theirs) return theirs
  switch (code) {
    case 'bridge.login':
      return `${label} didn’t accept that password.`
    case 'bridge.unreachable':
      return `Can’t reach your ${label} server right now.`
    case 'bridge.offline':
      return `The ${label} bridge isn’t running on this server right now.`
    case 'bridge.pending':
      return 'An admin must approve this bridge before you can log in.'
    case 'conflict.username':
      return `You already have a ${label} bridge.`
    case 'network':
      return 'Can’t reach the server.'
    default:
      return `Couldn’t connect to ${label}.`
  }
}

/** After creating it: the line that says an admin must approve it first. */
export function approvalText(b: Pick<BridgeObj, 'reaches'>, label: string): string {
  const hosts = (b.reaches || []).filter((r) => r.action === 'refuse').map((r) => r.host)
  const where = hosts.length ? hosts.join(', ') : 'a server Chat refuses'
  return `Your ${label} account is on ${where}, which Chat refuses: that company sees who you talk to. An admin must approve this bridge before you can log in.`
}

// ---------------------------------------------------------------------------
// The admin's settings

export const MODE_TEXT: Record<BuiltinNet['mode'], string> = {
  off: 'Off',
  everyone: 'On for everyone',
  chosen: 'Chosen people',
}

export const MODE_ABOUT: Record<BuiltinNet['mode'], string> = {
  off: 'Nobody can set it up, and existing ones stop (their accounts are kept).',
  everyone: 'Everyone on this server can connect their own account.',
  chosen: 'Only the people you pick. Turning someone off stops their bridge without forgetting it.',
}

/** The most hours catching up may go back (2592000 s, spec §10.10). */
export const MAX_CATCHUP_HOURS = 720
/** The most messages a chat may catch up. */
export const MAX_CATCHUP_EVENTS = 10000

/** Seconds → hours as shown, to one decimal place (259200 → 72). */
export function hoursOf(seconds: number): number {
  if (!Number.isFinite(seconds) || seconds <= 0) return 0
  return Math.round(seconds / 360) / 10
}

/** Hours → seconds for the server, kept within 0 to 720 hours. */
export function secondsOf(hours: number): number {
  if (!Number.isFinite(hours) || hours <= 0) return 0
  return Math.round(Math.min(hours, MAX_CATCHUP_HOURS) * 3600)
}

/** Typed hours ("72", "1.5", "0") → hours, or null when it isn't 0 to 720. */
export function parseHours(text: string): number | null {
  const s = text.trim().replace(',', '.')
  if (!/^\d+(\.\d+)?$/.test(s)) return null
  const n = Number(s)
  return n >= 0 && n <= MAX_CATCHUP_HOURS ? n : null
}

/** A typed whole number from 0 to `max`, or null. */
export function parseCount(text: string, max: number): number | null {
  const s = text.trim()
  if (!/^\d+$/.test(s)) return null
  const n = Number(s)
  return n <= max ? n : null
}

/** What catching up does with these settings, in a sentence. */
export function catchupText(seconds: number, events: number): string {
  if (seconds <= 0 || events <= 0) return 'Off: after a gap, chats only say that messages were missed.'
  const h = hoursOf(seconds)
  const hours = h === 1 ? '1 hour' : `${h} hours`
  const msgs = events === 1 ? '1 message' : `${events} messages`
  return `After a gap, each chat fetches up to ${msgs} from the last ${hours}.`
}

const two = (n: number) => String(n).padStart(2, '0')

/** The worker for everyone's bridges on one network, as a sentence for the admin. */
export function workerText(w: BuiltinWorker | null | undefined, now: Date = new Date()): string {
  if (!w) return 'Not running: it starts when the network is on and someone has set it up.'
  const since = new Date(w.since)
  const when = isNaN(since.getTime())
    ? ''
    : since.toDateString() === now.toDateString()
      ? ` since ${two(since.getHours())}:${two(since.getMinutes())}`
      : ` since ${since.toLocaleDateString(undefined, { day: 'numeric', month: 'short' })}`
  const restarts = w.restarts > 0 ? ` It has restarted ${w.restarts === 1 ? 'once' : `${w.restarts} times`}.` : ''
  const note = sentence(w.note)
  switch (w.state) {
    case 'running':
      return `Running${when}.${restarts}${note ? ' ' + note : ''}`
    case 'starting':
      return `Starting…${restarts}${note ? ' ' + note : ''}`
    case 'paused':
      return `Paused${when} after crashing repeatedly.${note ? ' ' + note : ''} Restart it once the cause is fixed.`
    default:
      return `Idle: nobody’s bridge needs it right now.${note ? ' ' + note : ''}`
  }
}

/** Restart is offered for a paused worker. */
export function canRestart(w: BuiltinWorker | null | undefined): boolean {
  return w?.state === 'paused'
}
