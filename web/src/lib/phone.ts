// SPDX-License-Identifier: AGPL-3.0-or-later
//
// phone.ts: calls through a bridge (spec §10.11), in words. Pure helpers,
// unit-tested in test/phone.test.ts.
//   - phone numbers as people type and read them (Canada and US by default);
//   - emergency numbers, which the apps never call or text;
//   - what the far side and a transfer are doing, for the call screens.

import type { Call, Line, LineUse } from './types'

/** The network code of phone numbers. */
export const TEL = 'tel'

export const EMERGENCY_TEXT = 'Chat can’t reach 911 or other emergency services. Use a phone.'

const EMERGENCY = new Set(['911', '112', '999', '000', '933', '988', '110', '118', '119', '08'])

/**
 * Only digits, keeping a leading +. Letters and other marks make it null.
 * What comes along when a number is copied goes: a link's tel:, the unseen
 * marks around a number from a contact list, and its longer hyphens.
 */
function digits(q: string): string | null {
  const s = q.replace(/[\u200b-\u200f\u202a-\u202e\u2060-\u2069\ufeff]/g, '').trim().replace(/^tel:/i, '')
  if (!/^\+?[\d\s().\-‐‑‒–—/]+$/.test(s)) return null
  return (s.startsWith('+') ? '+' : '') + s.replace(/\D/g, '')
}

/** 911, 112, 999… however they are written (1-911, +1 911). */
export function isEmergency(q: string): boolean {
  const d = digits(q)
  if (!d) return false
  const n = d.replace(/^\+/, '')
  return EMERGENCY.has(n) || /^1(911|933|988)$/.test(n)
}

/**
 * A phone number as typed → E.164, or null while it isn't one. Ten digits
 * are Canada and the US; other countries need the + (or 011).
 */
export function parsePhone(q: string): string | null {
  let d = digits(q)
  if (!d || isEmergency(q)) return null
  if (d.startsWith('011')) d = '+' + d.slice(3)
  if (!d.startsWith('+')) {
    if (d.length === 10) d = '+1' + d
    else if (d.length === 11 && d[0] === '1') d = '+' + d
    else return null
  }
  if (d.startsWith('+1')) return /^\+1[2-9]\d{2}[2-9]\d{6}$/.test(d) ? d : null
  return /^\+[2-9]\d{6,14}$/.test(d) ? d : null
}

/** Whether what's typed is on its way to being a phone number. */
export function looksLikePhone(q: string): boolean {
  const d = digits(q)
  return !!d && (isEmergency(q) || d.replace('+', '').length >= 3)
}

/** +14155550123 → "+1 415 555 0123"; other countries keep their digits. */
export function prettyPhone(n: string): string {
  const m = /^\+1(\d{3})(\d{3})(\d{4})$/.exec(n)
  return m ? `+1 ${m[1]} ${m[2]} ${m[3]}` : n
}

/** `tel/+14155550123` → its number, or null. */
export function numberOf(addr: string | null | undefined): string | null {
  const m = /^tel\/(\+\d+)/.exec(addr || '')
  return m ? m[1] : null
}

// ---------------------------------------------------------------------------
// The far side

/** A call the bridge carries, as opposed to one between people here. */
export const isBridged = (c: Call | null | undefined): boolean => !!c?.remote

/** What to say under the name until the far side has answered. */
export function remoteText(c: Call): string {
  switch (c.remote?.state) {
    case 'dialing':
      return 'Dialling…'
    case 'ringing':
      return 'Ringing…'
    case 'voicemail':
      return 'Leaving a voicemail…'
    case 'busy':
      return 'Busy'
    case 'no_answer':
      return 'No answer'
    case 'refused':
      return 'Declined'
    case 'failed':
      return 'The call failed'
    default:
      return 'Connecting…'
  }
}

/** Why a call someone here placed ended without an answer, or null. */
export function failure(c: Call): string | null {
  const s = c.remote?.state
  if (s !== 'busy' && s !== 'no_answer' && s !== 'refused' && s !== 'failed') return null
  return c.remote?.reason || remoteText(c) + '.'
}

// ---------------------------------------------------------------------------
// Transfers

/** The line above an incoming call that was passed on. `name` names an address. */
export function transferredText(c: Call, name: (addr: string) => string): string {
  const t = c.transferred_from
  if (!t) return ''
  if (t.returned) return 'Back to you: nobody took the call'
  return t.mode === 'ask' ? `${name(t.by)} wants to pass this call to you` : `Transferred by ${name(t.by)}`
}

/** What the person passing the call on sees, or '' when there's nothing under way. */
export function transferText(c: Call, name: (addr: string) => string): string {
  const t = c.transfer
  if (!t) return ''
  const who = name(t.to)
  switch (t.state) {
    case 'ringing':
      return `Ringing ${who}. The caller is on hold.`
    case 'talking':
      return `You’re talking to ${who}. The caller is on hold.`
    case 'no_answer':
      return `${who} didn’t answer.`
    case 'declined':
      return `${who} declined.`
    case 'failed':
      return `Couldn’t reach ${who}.`
    default:
      return ''
  }
}

/** A transfer under way: the caller is on hold. */
export const transferring = (c: Call | null | undefined): boolean => c?.transfer?.state === 'ringing' || c?.transfer?.state === 'talking'

/**
 * Who I can pass this call to: the people allowed on my line, or, for
 * someone it was passed to, whoever gave it to them.
 */
export function transferTargets(c: Call | null | undefined, lines: Line[] | null | undefined): string[] {
  if (!c?.line || c.state !== 'active' || transferring(c)) return []
  const from = c.transferred_from
  if (from && !from.returned) return from.state === 'asking' ? [] : [from.by]
  const l = lines?.find((x) => x.id === c.line!.id)
  return l?.own ? (l.people || []).map((p) => p.addr) : []
}

// ---------------------------------------------------------------------------
// Lines and usage

/** What to say about a line in a menu: whose it is, or why it can't be used. */
export function lineNote(l: Line, name: (addr: string) => string): string {
  if (!l.available) return l.why || 'Not available right now'
  if (l.own) return 'Your number'
  const left = l.minutes_left !== undefined ? ` · ${l.minutes_left} min left today` : ''
  return `${name(l.owner)}’s number, calls only${left}`
}

/** What someone allowed on a line must be told (§10.11). */
export function usageNotice(l: Line, name: (addr: string) => string, child = false): string {
  // A child's calls are in nobody else's list (§6.13).
  if (child) return `The app shows your calls on ${l.label} to nobody. Whoever runs the phone bridge can find the numbers you call, and they are on the phone company’s bill.`
  return `${name(l.owner)} and the admins see how many calls you make on ${l.label}, how long they last and about what they cost. The app doesn't list the numbers you call, but whoever runs the phone bridge can find them, and they are on the phone company's bill.`
}

export function minutes(seconds: number): string {
  const m = Math.ceil(seconds / 60)
  return `${m} min`
}

export interface UseRow {
  addr: string
  line: string
  calls: number
  seconds: number
  cost: number
  currency: string
}

/** Daily totals added up per person and line, the most used first. */
export function sumUsage(list: LineUse[]): UseRow[] {
  const out = new Map<string, UseRow>()
  for (const u of list) {
    const k = `${u.addr}\n${u.line}\n${u.currency || ''}`
    const r = out.get(k) || { addr: u.addr, line: u.line, calls: 0, seconds: 0, cost: 0, currency: u.currency || '' }
    r.calls += u.calls
    r.seconds += u.seconds
    r.cost += u.cost || 0
    out.set(k, r)
  }
  return [...out.values()].sort((a, b) => b.seconds - a.seconds)
}

/** "about $0.42 USD", or '' when nothing was reported. */
export function costText(cost: number, currency: string): string {
  if (!cost || !currency) return ''
  return `about $${cost < 0.01 ? '0.01' : cost.toFixed(2)} ${currency}`
}
