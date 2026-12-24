// SPDX-License-Identifier: AGPL-3.0-or-later
//
// actions.ts: things the user does that write to the server.
//
// Sending: every send gets a fresh txn and shows as pending at once. On a
// network failure (or a 5xx) we retry with the same txn, which the server
// deduplicates (spec §7, idempotent sends), until it lands or the user
// discards it. Other errors mark the message as failed.
//
// Text sends are also kept in the outbox (outbox.ts) until they land, so a
// reload or a closed tab resumes them with the same txn (resumeOutbox).

import { api, ApiError, NetworkError, isRetryable } from './api'
import {
  S,
  type Pending,
  addOwnEphemeral,
  addPending,
  applyReaction,
  dropConv,
  isMe,
  markReadLocal,
  mergeConv,
  myReadN,
  removePending,
  updatePending,
  upsertMessage,
} from './store'
import type { Body, Conversation, FileRef, Message } from './types'
import { makeBody, uuid } from './text'
import type { Mention } from './botcmd'
import { dropOutbox, loadOutbox, putOutbox, unsent, type OutboxItem } from './outbox'
import { OPEN_TIMEOUT_MS, memberPath } from './bridges'

const enc = encodeURIComponent

export interface Draft {
  conv: string
  text: string
  /** People picked with `@`. */
  mentions?: Mention[]
  replyTo?: string
  persist: boolean
  file?: File
  previewUrl?: string
  /** The unanswered call this audio message was left for (§6.9). */
  voicemail?: { call: string; seconds: number }
}

export function send(d: Draft) {
  const text = d.text.trim()
  const p: Pending = {
    txn: uuid(),
    conv: d.conv,
    type: d.file ? 'msg.file' : 'msg.text',
    body: text ? makeBody(text, d.mentions) : undefined,
    reply_to: d.replyTo,
    persist: d.persist,
    sent: new Date().toISOString(),
    file: d.file,
    fileName: d.file?.name,
    previewUrl: d.previewUrl,
    voicemail: d.voicemail,
    status: 'sending',
    attempt: 0,
  }
  addPending(p)
  keep(p)
  void run(p)
}

/** Only persisted text sends go in the outbox (see outbox.ts). */
function keepable(p: Pending): boolean {
  return p.type === 'msg.text' && p.persist && !p.file
}

/** Write a pending text send to the outbox (again, with its current state). */
function keep(p: Pending) {
  if (!keepable(p) || p.done) return
  const item: OutboxItem = { txn: p.txn, conv: p.conv, type: 'msg.text', body: p.body, reply_to: p.reply_to, sent: p.sent }
  if (p.status === 'failed') {
    item.failed = true
    item.error = p.error
  }
  putOutbox(S.deviceId, item)
}

/**
 * After bootstrap: put the outbox back on screen and resend what hadn't
 * failed, with the same txn (the server returns the original message if it
 * did arrive). Items whose conversation is gone, or that /sync already shows
 * as sent from this device, are dropped.
 */
export function resumeOutbox() {
  for (const it of loadOutbox(S.deviceId)) {
    const e = S.convs.get(it.conv)
    const arrived = e && [...e.msgs.values()].some((m) => m.txn === it.txn && m.from?.device === S.deviceId)
    if (!e || arrived || e.pending.some((x) => x.txn === it.txn)) {
      if (!e || arrived) dropOutbox(S.deviceId, it.txn)
      continue
    }
    const p: Pending = {
      txn: it.txn,
      conv: it.conv,
      type: 'msg.text',
      body: it.body,
      reply_to: it.reply_to,
      persist: true,
      sent: it.sent,
      status: it.failed ? 'failed' : 'sending',
      error: it.error,
      attempt: 0,
    }
    addPending(p)
    if (!it.failed) void run(p)
  }
}

/** Sends still on their way (not refused ones): leaving the page now would drop files, and delay texts. */
export function unsentCount(): number {
  let n = 0
  for (const e of S.convs.values()) n += unsent(e.pending)
  return n
}

/** Retry a failed send now (same txn), or cut a retry wait short. */
export function retry(p: Pending) {
  if (p.status === 'failed') {
    updatePending(p, { status: 'sending', error: undefined, attempt: 0 })
    keep(p)
    void run(p)
  } else {
    p.wake?.()
  }
}

export function discard(p: Pending) {
  removePending(p)
}

async function run(p: Pending) {
  for (;;) {
    if (p.done) return
    try {
      if (p.file && !p.fileRef) {
        const f = await upload(p.file)
        p.fileRef = { id: f.id, name: p.fileName }
      }
      const payload: Record<string, unknown> = { txn: p.txn, type: p.type, sent: p.sent }
      if (p.body) payload.body = p.body
      if (p.reply_to) payload.reply_to = p.reply_to
      if (p.fileRef) payload.files = [p.fileRef]
      if (p.voicemail) payload.voicemail = p.voicemail
      if (!p.persist) payload.persist = false
      const m = await api<Message>('POST', `/conversations/${enc(p.conv)}/messages`, { body: payload })
      if (p.done) return
      removePending(p)
      if (m) {
        const msg = { ...m, conv: m.conv || p.conv }
        if (msg.persist === false) addOwnEphemeral(msg)
        else upsertMessage(msg)
      }
      return
    } catch (err) {
      if (p.done) return
      if (err instanceof ApiError && err.status === 401) return
      // Network errors retry indefinitely; server errors a few times.
      const again = isRetryable(err) && (err instanceof NetworkError || p.attempt < 5)
      if (!again) {
        updatePending(p, { status: 'failed', error: (err as Error).message })
        keep(p)
        return
      }
      p.attempt++
      updatePending(p, { status: 'retrying' })
      const wait = Math.min(30000, 1000 * 2 ** Math.min(p.attempt, 5))
      await new Promise<void>((res) => {
        const t = setTimeout(res, wait)
        p.wake = () => {
          clearTimeout(t)
          res()
        }
      })
      p.wake = undefined
      if (!p.done) updatePending(p, { status: 'sending' })
    }
  }
}

export async function upload(file: File): Promise<FileRef> {
  const limit = S.disc?.limits?.upload_bytes
  if (limit && file.size > limit) {
    throw new ApiError(413, 'limit.upload_size', `That file is too big (the limit is ${Math.floor(limit / 1024 / 1024)} MB).`)
  }
  return api<FileRef>('POST', '/media', { raw: file, contentType: file.type || 'application/octet-stream' })
}

export async function editMessage(m: Message, text: string, mentions?: Mention[]) {
  const body: Body = makeBody(text.trim(), mentions)
  const r = await api<Message>('PATCH', `/messages/${enc(m.id)}`, { body: { body } })
  if (r) upsertMessage({ ...r, conv: r.conv || m.conv })
}

export async function deleteMessage(m: Message) {
  const r = await api<Message>('DELETE', `/messages/${enc(m.id)}`)
  if (r) upsertMessage({ ...r, conv: r.conv || m.conv })
}

/** Add our reaction, or remove it if we already reacted with that key. */
export async function toggleReaction(m: Message, key: string, mine: boolean) {
  const path = `/messages/${enc(m.id)}/reactions/${enc(key)}`
  await api(mine ? 'DELETE' : 'PUT', path)
  if (S.me) applyReaction(m.conv, { message: m.id, key, addr: S.me.addr }, !mine)
}

/** POST our read marker if `n` is beyond it. */
export async function markRead(conv: string, n: number) {
  const e = S.convs.get(conv)
  if (!e || !n || n <= myReadN(e)) return
  markReadLocal(e, n)
  if (e.readInflight) return // the loop below sends the latest when that one is done
  e.readInflight = true
  try {
    for (let sent = 0; sent < myReadN(e); ) {
      sent = myReadN(e)
      await api('POST', `/conversations/${enc(conv)}/read`, { body: { n: sent } })
    }
  } catch (err) {
    console.warn('read marker', err)
  } finally {
    e.readInflight = false
  }
}

// --- conversations ---

export async function createConversation(type: 'direct' | 'group', members: string[], title?: string) {
  const body: Record<string, unknown> = { type, members }
  if (type === 'group' && title?.trim()) body.title = title.trim()
  const c = await api<Conversation>('POST', '/conversations', { body })
  return mergeConv(c)
}

/**
 * Open a chat on another network through my own bridge for it (§10.5):
 * POST /conversations {target: "matrix/bob:matrix.org"}. The server waits
 * up to 20 s for the bridge; we give up after OPEN_TIMEOUT_MS with code
 * "timeout". An already-open chat comes back as the same portal.
 */
export async function openBridged(target: string) {
  const ctl = new AbortController()
  const t = setTimeout(() => ctl.abort(), OPEN_TIMEOUT_MS)
  try {
    const c = await api<Conversation>('POST', '/conversations', { body: { target }, signal: ctl.signal })
    return mergeConv(c)
  } catch (err) {
    if ((err as Error).name === 'AbortError') throw new ApiError(0, 'timeout', '')
    if (err instanceof NetworkError) throw new ApiError(0, 'network', err.message)
    throw err
  } finally {
    clearTimeout(t)
  }
}

export async function patchConversation(id: string, patch: Partial<Pick<Conversation, 'title' | 'federation' | 'history'>>) {
  const c = await api<Conversation>('PATCH', `/conversations/${enc(id)}`, { body: patch })
  mergeConv(c)
}

export async function addMember(id: string, addr: string) {
  const c = await api<Conversation>('POST', `/conversations/${enc(id)}/members`, { body: { addr } })
  mergeConv(c)
}

/** Remove a member; answers 204 (no body) when we removed ourselves. */
export async function removeMember(id: string, addr: string) {
  const c = await api<Conversation | null>('DELETE', memberPath(id, addr))
  if (c) mergeConv(c)
  else if (isMe(addr)) dropConv(id, true) // the member.removed event may follow; dropping twice is harmless
}
