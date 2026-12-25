// SPDX-License-Identifier: AGPL-3.0-or-later
//
// list.ts: how a shared list shows, with my changes on top until the server
// has them (spec §6.5). No runtime imports, so `npm test` can run it under
// plain Node.

import type { ListItem } from './types'

/** A change on its way: a new item (`text` and no such id yet), other text, a tick, or its removal. */
export type ItemChange = { text?: string; done?: boolean; gone?: boolean }

/** The items with my changes, ticked ones last, otherwise in the order they were added. */
export function shownItems(items: ListItem[], mine: ReadonlyMap<string, ItemChange>): ListItem[] {
  const all = items.map((i) => ({ ...i, ...pick(mine.get(i.id)) }))
  for (const [id, c] of mine) if (c.text !== undefined && !items.some((i) => i.id === id)) all.push({ id, text: c.text, done: !!c.done })
  const here = all.filter((i) => !mine.get(i.id)?.gone)
  return [...here.filter((i) => !i.done), ...here.filter((i) => i.done)]
}

function pick(c?: ItemChange): Partial<ListItem> {
  return { ...(c?.text !== undefined && { text: c.text }), ...(c?.done !== undefined && { done: c.done }) }
}

export const MAX_ITEMS = 200
export const MAX_ITEM = 200

/** Typed or pasted text as items: one per line, without bullets and empty lines. */
export function toItems(text: string): string[] {
  return text
    .split(/\r?\n/)
    .map((l) => l.replace(/^\s*(?:[-*•☐☑]|\[[ x]?\])\s+/i, '').trim())
    .filter(Boolean)
    .map((l) => [...l].slice(0, MAX_ITEM).join(''))
}
