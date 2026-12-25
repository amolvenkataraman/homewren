// SPDX-License-Identifier: AGPL-3.0-or-later
//
// poll.ts: what a poll's rows show, and what a tap on one sends (spec §6.5).
// No runtime imports, so `npm test` can run it under plain Node.

import type { Poll } from './types'

export interface PollRow {
  text: string
  votes: string[]
  mine: boolean
  /** The bar behind it: its share of the people who voted, 0 to 100. */
  share: number
  /** Most votes, in a closed poll. */
  won: boolean
}

/** How many people voted (one may choose several). */
export function voters(p: Poll): number {
  return new Set(p.options.flatMap((o) => o.votes)).size
}

export function pollRows(p: Poll, isMe: (addr: string) => boolean): PollRow[] {
  const people = voters(p)
  const most = Math.max(0, ...p.options.map((o) => o.votes.length))
  return p.options.map((o) => ({
    text: o.text,
    votes: o.votes,
    mine: o.votes.some(isMe),
    share: people ? Math.round((100 * o.votes.length) / people) : 0,
    won: p.closed && most > 0 && o.votes.length === most,
  }))
}

/** My whole choice after a tap on option i. */
export function choose(p: Poll, isMe: (addr: string) => boolean, i: number): number[] {
  const mine = pollRows(p, isMe).flatMap((r, at) => (r.mine ? [at] : []))
  if (mine.includes(i)) return mine.filter((x) => x !== i)
  return p.multiple ? [...mine, i].sort((a, b) => a - b) : [i]
}

export const MAX_OPTIONS = 12

/** The options as typed, ready to send: blank ones left out. An error says what is wrong. */
export function readOptions(typed: string[]): { options: string[]; error: string } {
  const options = typed.map((t) => t.trim()).filter(Boolean)
  const same = options.find((o, i) => options.findIndex((x) => x.toLowerCase() === o.toLowerCase()) !== i)
  return { options, error: options.length < 2 ? 'Give at least two choices.' : same ? `“${same}” is there twice.` : '' }
}
