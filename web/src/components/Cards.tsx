// SPDX-License-Identifier: AGPL-3.0-or-later
//
// Cards.tsx: messages with parts people change together (spec §6.5). They
// look the same whoever sent them: a quiet panel instead of a bubble. One
// this app doesn't know, or that came without its parts through an older
// server, is shown as its fallback text like any other message.

import type { ReactElement } from 'react'
import { ListCard } from './List'
import { api } from '../lib/api'
import { S, upsertMessage, useStore, type Entry } from '../lib/store'
import type { Message } from '../lib/types'
import { PollCard } from './Poll'

type CardView = (p: { m: Message; e: Entry }) => ReactElement

/** How a message is shown when it is a card. */
export function cardView(m: Message): CardView | null {
  if (m.list && !m.deleted) return ListCard
  if (m.deleted) return null
  return m.poll ? PollCard : null
}

export function Card({ m, view: View }: { m: Message; view: CardView }) {
  useStore() // names and votes
  const e = S.convs.get(m.conv)
  if (!e) return null
  return (
    <div className="my-1 w-[min(21rem,78cqw)] rounded-[20px] border border-line bg-panel px-4 py-3 text-[15px] leading-snug text-fg shadow-sm">
      <View m={m} e={e} />
    </div>
  )
}

/** Change a card: POST /messages/{id}/<path>. The answer is the message as it is now. */
export async function changeCard(m: Message, path: string, body: unknown) {
  const r = await api<Message>('POST', `/messages/${encodeURIComponent(m.id)}/${path}`, { body })
  if (r) upsertMessage({ ...r, conv: r.conv || m.conv })
}

/** Send a new card. The caller keeps the txn, so trying again never sends it twice. */
export async function sendCard(conv: string, txn: string, type: string, card: Record<string, unknown>) {
  const m = await api<Message>('POST', `/conversations/${encodeURIComponent(conv)}/messages`, { body: { txn, type, sent: new Date().toISOString(), ...card } })
  if (m) upsertMessage({ ...m, conv: m.conv || conv })
}
