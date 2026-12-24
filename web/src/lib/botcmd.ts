// SPDX-License-Identifier: AGPL-3.0-or-later
//
// botcmd.ts: the rules behind bots' commands and `@` mentions in the message
// box (spec §11.5, §6.5), without the network or React so they can be tested.
//
// What is being typed at the caret decides what is offered: `/` first in the
// box lists the conversation's bot commands, `@` at the start of a word lists
// its members. A picked mention is remembered by name and address, and turned
// into spans when the message goes out.

export interface CommandOption {
  name: string
  description: string
  type: 'text' | 'integer' | 'number' | 'boolean' | 'user'
  required?: boolean
  choices?: { label: string; value: string | number }[]
}

/** GET /conversations/{id}/commands. */
export interface BotCommand {
  bot: string
  name: string
  description: string
  options?: CommandOption[]
}

export interface Mention {
  /** As shown, without the `@`. */
  name: string
  addr: string
}

export type Typing = { kind: 'command'; q: string } | { kind: 'mention'; q: string; from: number } | null

/** What the text before the caret asks for. */
export function typingAt(text: string, caret: number): Typing {
  const before = text.slice(0, caret)
  const cmd = /^\/([a-z0-9_-]*)$/i.exec(before)
  if (cmd) return { kind: 'command', q: cmd[1].toLowerCase() }
  const at = /(?:^|[\s(])@([^\s@]{0,40})$/.exec(before)
  if (at) return { kind: 'mention', q: at[1].toLowerCase(), from: caret - at[1].length - 1 }
  return null
}

export function matchCommands(all: BotCommand[], q: string): BotCommand[] {
  return all.filter((c) => c.name.startsWith(q)).slice(0, 8)
}

export function matchPeople<T extends { addr: string; display_name?: string }>(all: T[], q: string): T[] {
  const starts = (s: string | undefined) => !!s && s.toLowerCase().split(/\s+/).some((w) => w.startsWith(q))
  return all.filter((m) => !q || starts(m.display_name) || m.addr.toLowerCase().startsWith(q)).slice(0, 8)
}

/** The mention spans for picks still in the text: whole names only, code-point offsets, never inside `taken` ranges. */
export function mentionSpans(text: string, picks: Mention[], taken: { s: number; e: number }[] = []) {
  const out: { t: 'mention'; s: number; e: number; addr: string }[] = []
  // Longest first, so "@Bob Smith" isn't taken for "@Bob".
  const names = [...new Map(picks.map((p) => [p.name, p])).values()].sort((a, b) => b.name.length - a.name.length)
  for (const p of names) {
    const needle = '@' + p.name
    for (let i = text.indexOf(needle); i >= 0; i = text.indexOf(needle, i + needle.length)) {
      if (/[\p{L}\p{N}_]/u.test(text.slice(i + needle.length, i + needle.length + 2).slice(0, 1))) continue
      if (i > 0 && /[\p{L}\p{N}_]/u.test(text[i - 1])) continue
      const s = Array.from(text.slice(0, i)).length
      const e = s + Array.from(needle).length
      if ([...taken, ...out].some((x) => s < x.e && x.s < e)) continue
      out.push({ t: 'mention', s, e, addr: p.addr })
    }
  }
  return out.sort((a, b) => a.s - b.s)
}

/** The mentions a message already has, to keep them through an edit. */
export function mentionsOf(body: { text: string; spans?: { t: string; s: number; e: number; addr?: string }[] } | undefined): Mention[] {
  const cps = Array.from(body?.text || '')
  return (body?.spans || [])
    .filter((s) => s.t === 'mention' && s.addr && cps[s.s] === '@')
    .map((s) => ({ name: cps.slice(s.s + 1, s.e).join(''), addr: s.addr! }))
}

/**
 * A filled-in command form as the request's `options`, or the first problem.
 * Empty optional fields are left out.
 */
export function commandOptions(cmd: BotCommand, form: Record<string, string | boolean>): { options: Record<string, unknown> } | { error: string } {
  const options: Record<string, unknown> = {}
  for (const o of cmd.options || []) {
    const v = form[o.name]
    if (o.type === 'boolean') {
      if (o.required || v) options[o.name] = !!v
      continue
    }
    const s = typeof v === 'string' ? v.trim() : ''
    if (!s) {
      if (o.required) return { error: `Fill in “${o.name}”.` }
      continue
    }
    if (o.type === 'integer' || o.type === 'number') {
      const n = Number(s)
      if (!Number.isFinite(n) || (o.type === 'integer' && !Number.isInteger(n))) return { error: `“${o.name}” must be a ${o.type === 'integer' ? 'whole ' : ''}number.` }
      options[o.name] = n
    } else options[o.name] = s
  }
  return { options }
}
