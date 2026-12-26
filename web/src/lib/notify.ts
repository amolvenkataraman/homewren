// SPDX-License-Identifier: AGPL-3.0-or-later
//
// notify.ts: local notifications while Chat is open (spec §6.7).
//
// The page's own connection to its own server (sync.ts) delivers every
// event; when one should alert and the page isn't in front, the page shows
// the notification itself. Nothing goes through a push service: browser Web
// Push always routes through the browser vendor (Google, Mozilla, Apple,
// Microsoft), which HFCP never uses (spec §1, principle 10). The cost is
// honest and stated in the settings: when Chat is closed, nothing arrives.
//
// Opt-in per browser: a localStorage preference plus the browser's
// permission, which we ask for only from a click (never on load).

import { useSyncExternalStore } from 'react'
import { S, convTitle, isMe, loadConv, myReadN, nameIn, onApproval, onNewMessage, quiet, type Entry } from './store'
import { approvalText, quietStops } from './children'
import { mayNotify } from './presence'
import { callText } from './call'
import { listPreview } from './preview'
import type { Call, Message } from './types'

const PREF = 'homewren.notify' // 'on' | 'off'; unset follows the permission
const HINT = 'homewren.notifyHint' // 'dismissed' once the in-app hint is closed

// Earlier versions used browser push: they copied this device's token into
// IndexedDB ("hfcp") for the service worker and kept a prompt flag. Remove both.
try {
  localStorage.removeItem('hcp.pushPrompt')
  if ('indexedDB' in window) indexedDB.deleteDatabase('hcp')
} catch {
  /* storage unavailable */
}

// ---------------------------------------------------------------------------
// State

let version = 0
const listeners = new Set<() => void>()
function bump() {
  version++
  for (const fn of listeners) fn()
}
function subscribe(fn: () => void) {
  listeners.add(fn)
  return () => {
    listeners.delete(fn)
  }
}

function pref(): string | null {
  try {
    return localStorage.getItem(PREF)
  } catch {
    return null
  }
}
function setPref(v: 'on' | 'off') {
  try {
    localStorage.setItem(PREF, v)
  } catch {
    /* private mode */
  }
  bump()
}

/** Can this page show notifications at all? (Needs a secure context.) */
export function notifySupported(): boolean {
  return window.isSecureContext && 'Notification' in window
}
export function notifyPermission(): NotificationPermission {
  return notifySupported() ? Notification.permission : 'denied'
}
/** On for this browser: allowed by the browser and not turned off here. */
export function notifyEnabled(): boolean {
  return notifyPermission() === 'granted' && pref() !== 'off'
}

/** Re-render when the preference or the permission changes. */
export function useNotify(): { supported: boolean; permission: NotificationPermission; enabled: boolean } {
  useSyncExternalStore(subscribe, () => version)
  return { supported: notifySupported(), permission: notifyPermission(), enabled: notifyEnabled() }
}

// The permission can change in the browser's site settings while we're open.
if (notifySupported() && navigator.permissions?.query) {
  navigator.permissions
    .query({ name: 'notifications' })
    .then((st) => st.addEventListener('change', bump))
    .catch(() => {})
}

/**
 * Turn notifications on. Call straight from a click: the browser shows its
 * permission prompt only for a user gesture. Resolves to the permission.
 */
export async function enableNotifications(): Promise<NotificationPermission> {
  if (!notifySupported()) return 'denied'
  let perm = Notification.permission
  if (perm === 'default') perm = await Notification.requestPermission()
  if (perm === 'granted') setPref('on')
  else bump()
  return perm
}

export function disableNotifications() {
  setPref('off')
  void closeNotifications()
}

export function hintDismissed(): boolean {
  try {
    return localStorage.getItem(HINT) === 'dismissed'
  } catch {
    return true
  }
}
export function dismissHint() {
  try {
    localStorage.setItem(HINT, 'dismissed')
  } catch {
    /* private mode */
  }
  bump()
}

// ---------------------------------------------------------------------------
// Showing and closing

type Options = NotificationOptions & { tag: string; renotify?: boolean; data: { conv: string } }

const ICON = new URL('./icon-192.png', document.baseURI).href
/** Notifications made with `new Notification` (no service worker), by tag. */
const pageNotes = new Map<string, Notification>()

async function registration(): Promise<ServiceWorkerRegistration | undefined> {
  if (!('serviceWorker' in navigator)) return undefined
  const reg = await navigator.serviceWorker.getRegistration().catch(() => undefined)
  return reg?.active ? reg : undefined
}

async function show(title: string, opts: Options) {
  const reg = await registration()
  if (reg) {
    // Clicks go to the service worker, which focuses us and posts homewren:open.
    await reg.showNotification(title, opts)
    return
  }
  pageNotes.get(opts.tag)?.close()
  const n = new Notification(title, opts)
  pageNotes.set(opts.tag, n)
  n.onclick = () => {
    window.focus()
    n.close()
    requestOpen(opts.data.conv)
  }
  n.onclose = () => {
    if (pageNotes.get(opts.tag) === n) pageNotes.delete(opts.tag)
  }
}

/** Close our notifications: those with this tag, or all of them. */
export async function closeNotifications(tag?: string) {
  for (const [t, n] of pageNotes) if (!tag || t === tag) n.close()
  const reg = await registration()
  if (!reg) return
  for (const n of await reg.getNotifications(tag ? { tag } : undefined).catch(() => [])) n.close()
}

/** Is a notification with this tag still up? */
async function showing(tag: string): Promise<boolean> {
  if (pageNotes.has(tag)) return true
  const reg = await registration()
  return !!reg && (await reg.getNotifications({ tag }).catch(() => [])).length > 0
}

/** The unread missed call a voicemail was left for. */
export function missedCallOf(e: Entry, m: Message): Message | undefined {
  if (!m.voicemail) return undefined
  for (const x of e.msgs.values()) if (x.call?.id === m.voicemail.call && !x.deleted && x.n > myReadN(e)) return x
  return undefined
}

/** Is the user looking at Chat right now? */
function inFront(): boolean {
  return document.visibilityState === 'visible' && document.hasFocus()
}

// ---------------------------------------------------------------------------
// Opening a conversation from a notification

const openListeners = new Set<(conv: string) => void>()
function requestOpen(conv: string) {
  if (/^c_[0-9a-z]+$/.test(conv)) for (const fn of openListeners) fn(conv)
}
/** A notification was clicked: open its conversation. */
export function onNotificationOpen(fn: (conv: string) => void) {
  openListeners.add(fn)
  return () => {
    openListeners.delete(fn)
  }
}
if ('serviceWorker' in navigator) {
  navigator.serviceWorker.addEventListener('message', (ev: MessageEvent) => {
    const d = ev.data as { type?: string; conv?: string } | null
    if (d?.type === 'homewren:open' && typeof d.conv === 'string') requestOpen(d.conv)
  })
}

// Coming back to Chat clears the notification for the conversation on screen.
function clearOnReturn() {
  if (!inFront()) return
  const m = /^#\/c\/(c_[0-9a-z]+)/.exec(location.hash)
  if (m) void closeNotifications(m[1])
}
window.addEventListener('focus', clearOnReturn)
document.addEventListener('visibilitychange', clearOnReturn)

// ---------------------------------------------------------------------------
// Messages

/**
 * What to show for a new stored message, or null for no notification.
 * Pure apart from the store lookups, so the rules are easy to check:
 * only while Chat isn't in front; never our own messages, ephemeral
 * (persist:false) ones, deleted ones or ones already read on another
 * device; call log messages only for a missed call (the ringing itself
 * has its own notification). The body is the conversation list's line.
 */
export function messageNotice(e: Entry, m: Message, front: boolean): { title: string; body: string } | null {
  if (front) return null
  if (m.persist === false || m.deleted || !m.from || isMe(m.from.addr)) return null
  if (m.n <= myReadN(e)) return null
  if (m.type === 'hfcp.call' && !callText(m).missed) return null
  const title = e.info.type === 'group' ? convTitle(e) : nameIn(e, m.from.addr)
  return { title, body: listPreview(e, m) }
}

/** Show a notification for a new message, if it should alert. */
export async function notifyMessage(conv: Entry | undefined, m: Message) {
  // Do not disturb (§6.12): nothing pops up; unread counts still go up.
  if (!mayNotify({ enabled: notifyEnabled(), ready: S.ready, front: inFront(), me: S.presence.me })) return
  let e = conv
  if (!e) {
    // The first message of a conversation we didn't know about yet.
    await loadConv(m.conv)
    e = S.convs.get(m.conv)
  }
  const n = e && messageNotice(e, m, inFront())
  if (!e || !n) return
  // A child's quiet hours (§6.13), except from people they never stop.
  if (S.child && quietStops(S.child, [m.from.addr])) return
  // A voicemail joins the missed call's notification, if that is still up:
  // one alert, not two (§6.9).
  const missed = missedCallOf(e, m)
  const joins = !!missed && (await showing(m.conv))
  await show(n.title, { body: joins ? `${callText(missed).text} · ${n.body}` : n.body, tag: m.conv, renotify: !joins, icon: ICON, badge: ICON, data: { conv: m.conv } })
}

onNewMessage((m) => {
  notifyMessage(S.convs.get(m.conv), m).catch((err) => console.warn('notification', err))
})

// Someone new for a child of mine (§6.13).
onApproval((list) => {
  if (!mayNotify({ enabled: notifyEnabled(), ready: S.ready, front: inFront(), me: S.presence.me })) return
  void show('Approval needed', { body: approvalText(list[0]), tag: 'approvals', renotify: true, icon: ICON, badge: ICON, data: { conv: '' } })
})

// ---------------------------------------------------------------------------
// Calls

/**
 * While a call rings here: show "Incoming … call" whenever Chat isn't in
 * front, and close it when Chat comes back to the front. Returns the
 * function to call when ringing stops.
 */
export function ringNotification(c: Call, caller: string, group: string): () => void {
  const tag = 'call-' + c.id
  const title = `Incoming ${c.kind === 'video' ? 'video' : 'voice'} call from ${caller}`
  let shown: Promise<void> | null = null
  let stopped = false
  const update = () => {
    if (stopped || !notifyEnabled() || quiet()) return
    if (inFront()) {
      if (shown) void shown.finally(() => closeNotifications(tag))
      shown = null
    } else if (!shown) {
      shown = show(title, { body: group, tag, requireInteraction: true, icon: ICON, data: { conv: c.conv } }).catch((err) =>
        console.warn('notification', err),
      )
    }
  }
  update()
  window.addEventListener('blur', update)
  window.addEventListener('focus', update)
  document.addEventListener('visibilitychange', update)
  // Closing the tab mid-ring shouldn't leave a ringing notification behind.
  const stop = () => {
    if (stopped) return
    stopped = true
    window.removeEventListener('blur', update)
    window.removeEventListener('focus', update)
    document.removeEventListener('visibilitychange', update)
    window.removeEventListener('pagehide', stop)
    void (shown || Promise.resolve()).finally(() => closeNotifications(tag))
  }
  window.addEventListener('pagehide', stop)
  return stop
}
