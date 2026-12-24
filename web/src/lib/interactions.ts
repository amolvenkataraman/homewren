// SPDX-License-Identifier: AGPL-3.0-or-later
//
// interactions.ts: running bots' commands and pressing their buttons, and
// what became of it (spec §11.5–11.7). One waits until the bot answers with a
// message, changes the message the button was on, or says it is working on
// it; after ten seconds of nothing the app says the bot didn't respond.

import { api } from './api'
import { S, changed, onBotAnswer } from './store'
import { uuid } from './text'
import type { BotCommand } from './botcmd'
import type { Message } from './types'

const SILENT_AFTER = 10_000
const FORGET_AFTER = 15 * 60_000 // the bot may answer for this long (§11.7)

export interface Interaction {
  key: string
  id?: string
  conv: string
  bot: string
  /** The message whose button was pressed, and which button. */
  message?: string
  action?: string
  state: 'waiting' | 'working' | 'silent'
}

let list: Interaction[] = []
// Answers can overtake the reply that tells us the interaction's id.
const early = new Map<string, 'answered' | 'working'>()

export const interactionsIn = (conv: string) => list.filter((i) => i.conv === conv)
export function dismiss(key: string) {
  list = list.filter((i) => i.key !== key)
  changed()
}

const enc = encodeURIComponent
const commands = new Map<string, { at: number; sig: string; list: Promise<BotCommand[]> }>()

/** The commands of the bots here; asked again after a minute, or when the bots change. */
export function commandsIn(conv: string): Promise<BotCommand[]> {
  const bots = (S.convs.get(conv)?.info.members || []).filter((m) => m.kind === 'bot').map((m) => m.addr)
  if (!bots.length) return Promise.resolve([])
  const sig = bots.join()
  const had = commands.get(conv)
  if (had && had.sig === sig && Date.now() - had.at < 60_000) return had.list
  const p = api<BotCommand[]>('GET', `/conversations/${enc(conv)}/commands`).then((l) => l || [])
  p.catch(() => commands.delete(conv))
  commands.set(conv, { at: Date.now(), sig, list: p })
  return p
}

async function start(i: Interaction, post: () => Promise<{ interaction: string }>) {
  list = [...list, i]
  changed()
  setTimeout(() => {
    if (i.state !== 'waiting' || !list.includes(i)) return
    i.state = 'silent'
    changed()
  }, SILENT_AFTER)
  setTimeout(() => dismiss(i.key), FORGET_AFTER)
  try {
    i.id = (await post()).interaction
    const e = early.get(i.id)
    early.delete(i.id)
    if (e === 'answered') dismiss(i.key)
    else if (e) i.state = 'working'
  } catch (err) {
    dismiss(i.key)
    throw err
  }
}

export function runCommand(conv: string, c: BotCommand, options: Record<string, unknown>) {
  const body = { txn: uuid(), bot: c.bot, name: c.name, options }
  return start({ key: body.txn, conv, bot: c.bot, state: 'waiting' }, () => api('POST', `/conversations/${enc(conv)}/commands`, { body }))
}

export function pressButton(m: Message, action: string) {
  list = list.filter((i) => i.message !== m.id) // a new press replaces "didn't respond"
  return start({ key: uuid(), conv: m.conv, bot: m.from.addr, message: m.id, action, state: 'waiting' }, () => api('POST', `/messages/${enc(m.id)}/actions/${enc(action)}`))
}

onBotAnswer((a) => {
  const hit = list.find((i) => (a.id ? i.id === a.id : i.message === a.edited))
  if (hit) {
    if (a.working) hit.state = 'working'
    else list = list.filter((i) => i !== hit)
  } else if (a.id && list.some((i) => !i.id)) early.set(a.id, a.working ? 'working' : 'answered')
})
