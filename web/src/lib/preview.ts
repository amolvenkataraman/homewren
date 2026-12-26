// SPDX-License-Identifier: AGPL-3.0-or-later
//
// preview.ts: the one line shown under a conversation in the list. Local
// notifications (notify.ts) use the same line as their body.

import { isMe, nameIn, type Entry } from './store'
import { callText } from './call'
import { previewText } from './text'
import type { Message } from './types'

export function listPreview(e: Entry, m: Message | null): string {
  if (!m) return e.info.type === 'group' ? 'New group' : 'Say hello'
  if (m.type === 'hfcp.call' && !m.deleted) return callText(m).text
  const text = previewText(m)
  if (m.deleted) return text
  if (isMe(m.from.addr)) return `You: ${text}`
  if (e.info.type === 'group') return `${nameIn(e, m.from.addr).split(' ')[0]}: ${text}`
  return text
}
