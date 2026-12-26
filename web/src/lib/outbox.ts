// SPDX-License-Identifier: AGPL-3.0-or-later
//
// outbox.ts: text sends that haven't reached the server yet, kept across a
// reload or a closed tab.
//
// Every send carries a txn, and the server answers a repeat of (device, txn)
// with the original message (spec §7), so resending after a reload can never
// post a message twice. Only persisted text sends are kept: files are
// re-picked by hand, and ephemeral (persist:false) messages are meant to
// leave no trace, here included. Kept in localStorage, per device, next to
// the session token (which already lives there); signing out removes it.
//
// No runtime imports, so `npm test` can run it under plain Node with any
// Storage-like object.

export interface OutboxItem {
  txn: string
  conv: string
  type: 'msg.text'
  body?: { text: string; spans?: unknown[] }
  reply_to?: string
  sent: string
  /** failed: the server refused it (4xx); shown with Retry, never resent by itself. */
  failed?: boolean
  error?: string
}

type Store = Pick<Storage, 'getItem' | 'setItem' | 'removeItem'>

const PREFIX = 'homewren.outbox.'
/** Never keep more than this many (oldest dropped): a runaway loop must not fill storage. */
export const OUTBOX_MAX = 200

function storage(s?: Store | null): Store | null {
  if (s) return s
  try {
    return typeof localStorage === 'undefined' ? null : localStorage
  } catch {
    return null
  }
}

/** The device's outbox, oldest first. Malformed entries are skipped. */
export function loadOutbox(device: string, s?: Store | null): OutboxItem[] {
  const st = storage(s)
  if (!st || !device) return []
  try {
    const v = JSON.parse(st.getItem(PREFIX + device) || '[]')
    if (!Array.isArray(v)) return []
    return v.filter((x) => x && typeof x.txn === 'string' && typeof x.conv === 'string' && x.type === 'msg.text')
  } catch {
    return []
  }
}

function save(device: string, list: OutboxItem[], st: Store) {
  try {
    if (list.length) st.setItem(PREFIX + device, JSON.stringify(list.slice(-OUTBOX_MAX)))
    else st.removeItem(PREFIX + device)
  } catch {
    // Storage full or blocked: the send still runs in memory.
  }
}

/** Add or replace an item (by txn). */
export function putOutbox(device: string, item: OutboxItem, s?: Store | null) {
  const st = storage(s)
  if (!st || !device) return
  const list = loadOutbox(device, st).filter((x) => x.txn !== item.txn)
  list.push(item)
  save(device, list, st)
}

/** Remove an item: it reached the server, or the user discarded it. */
export function dropOutbox(device: string, txn: string, s?: Store | null) {
  const st = storage(s)
  if (!st || !device) return
  const list = loadOutbox(device, st)
  const left = list.filter((x) => x.txn !== txn)
  if (left.length !== list.length) save(device, left, st)
}

/** Forget the device's outbox (sign-out). */
export function clearOutbox(device: string, s?: Store | null) {
  const st = storage(s)
  if (st && device) st.removeItem(PREFIX + device)
}

/** Should leaving the page warn? Any pending item that isn't a refused one. */
export function unsent(items: { status?: string; failed?: boolean }[]): number {
  return items.filter((p) => !p.failed && p.status !== 'failed').length
}
