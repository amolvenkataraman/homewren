// SPDX-License-Identifier: AGPL-3.0-or-later
//
// limits.ts: what an admin took away from an account (spec §6.15), in words
// and for what the screens show. Pure helpers, unit-tested in
// test/limits.test.ts; the server decides.

import type { CallMember } from './children'
import type { Limits, Reach } from './types'

export const REACHES: Reach[] = ['local', 'verified', 'servers', 'open']

/** What a new friend's account can start from: people this household knows, nothing that leaves in bulk. */
export const FRIEND: { reach: Reach; limits: Limits } = { reach: 'verified', limits: { links: 'off', new_per_day: 5, per_hour: 60 } }

export const RULES: { value: '' | 'home' | 'off'; name: string }[] = [
  { value: '', name: 'With everyone they can talk to' },
  { value: 'home', name: 'Only with people on this server' },
  { value: 'off', name: 'Off' },
]

/** One rule less than everything, for a row in a list. */
export function limitWords(l: Limits | undefined): string[] {
  if (!l) return []
  const out: string[] = []
  if (l.calls) out.push(l.calls === 'off' ? 'no calls' : 'calls on this server only')
  if (l.files) out.push(l.files === 'off' ? 'no attachments' : 'attachments on this server only')
  if (l.links) out.push('no bots or bridges')
  if (l.new_per_day !== undefined) out.push(l.new_per_day ? `${l.new_per_day} new ${l.new_per_day === 1 ? 'person' : 'people'} outside a day` : 'can’t write first outside')
  if (l.per_hour !== undefined) out.push(l.per_hour ? `${l.per_hour} ${l.per_hour === 1 ? 'message' : 'messages'} an hour outside` : 'no messages outside')
  return out
}

/** The same for the person themselves, as sentences. */
export function limitLines(l: Limits | undefined): string[] {
  if (!l) return []
  const out: string[] = []
  if (l.calls) out.push(l.calls === 'off' ? 'Calls are off.' : 'Calls work only with people on this server.')
  if (l.files) out.push(l.files === 'off' ? 'Attachments are off: you can’t send or open them.' : 'You can send and open attachments only with people on this server.')
  if (l.links) out.push('You can’t have bots or bridges of your own.')
  if (l.new_per_day !== undefined)
    out.push(l.new_per_day ? `You can write to ${l.new_per_day} new ${l.new_per_day === 1 ? 'person' : 'people'} outside this server in a day.` : 'You can answer people outside this server, but not write to them first.')
  if (l.per_hour !== undefined) out.push(l.per_hour ? `You can send ${l.per_hour} ${l.per_hour === 1 ? 'message' : 'messages'} an hour to people outside this server.` : 'You can’t send messages to people outside this server.')
  return out
}

/** Does a rule for calls or attachments stop them in a chat with these others? */
export function limitStops(rule: Limits['calls'], others: CallMember[]): boolean {
  return rule === 'off' || (rule === 'home' && others.some((m) => !!m.network || !!m.bridged))
}

/** A number field: empty is no limit; undefined when it isn't a whole number. */
export function readCount(text: string): { ok: boolean; n?: number } {
  const t = text.trim()
  if (!t) return { ok: true }
  return /^\d{1,6}$/.test(t) && Number(t) <= 100000 ? { ok: true, n: Number(t) } : { ok: false }
}

export const sameLimits = (a: Limits, b: Limits) =>
  (['calls', 'files', 'links', 'new_per_day', 'per_hour'] as const).every((k) => a[k] === b[k])
