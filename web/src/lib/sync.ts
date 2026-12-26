// SPDX-License-Identifier: AGPL-3.0-or-later
//
// sync.ts: following the event stream (spec §8).
//
// Preferred: one WebSocket to <api>/ws. First frame {"op":"auth"}, then
// {"op":"sync","after":lastSeq}; the server sends everything after that and
// then pushes new events. We ping every 25 s and treat a missing pong as a
// dead socket. On close we reconnect with backoff and resync from lastSeq.
//
// Fallback: if the WebSocket fails to come up twice in a row we long-poll
// the events endpoint (after=lastSeq, timeout=30) and keep trying the
// WebSocket now and then. Long-poll clients never get typing indicators or
// ephemeral messages.
//
// Both paths feed applyEvents(), which skips anything at or below lastSeq,
// so overlapping deliveries are harmless.

import { api, apiBase, ApiError, getSession, NetworkError, refreshBlockedHosts, triggerUnauthorized } from './api'
import { S, applyEphemeral, applyEvents, bootstrap, changed, loadPresence, setConn } from './store'
import { Activity } from './presence'
import type { HfcpEvent } from './types'
import { reportServerRefused } from './guard'
import { findWay, refreshAddresses } from './routes'

let ws: WebSocket | null = null
let wsLive = false // auth accepted and first events frame received
let wsFails = 0
let backoff = 1000
let retryTimer: ReturnType<typeof setTimeout> | undefined
let pingTimer: ReturnType<typeof setInterval> | undefined
let pongTimer: ReturnType<typeof setTimeout> | undefined
let polling = false
let pollAbort: AbortController | null = null
let running = false

export function startSync() {
  if (running) return
  running = true
  wsFails = 0
  backoff = 1000
  startActivity()
  connectWS()
  window.addEventListener('online', kick)
  document.addEventListener('visibilitychange', onVisible)
}

export function stopSync() {
  running = false
  stopActivity()
  clearTimeout(retryTimer)
  stopPing()
  stopPolling()
  window.removeEventListener('online', kick)
  document.removeEventListener('visibilitychange', onVisible)
  const s = ws
  ws = null
  wsLive = false
  if (s) {
    s.onclose = null
    s.close()
  }
  setConn('offline')
}

// Calls (spec §6.9, Calls profile v2): media is negotiated on this socket.
// call.ts registers for call.* frames (and errors about a call) and for the
// moment the socket is live again, to re-attach its media session.
// eslint-disable-next-line @typescript-eslint/no-explicit-any
let callFrame: ((f: any) => void) | null = null
let callLive: (() => void) | null = null
// eslint-disable-next-line @typescript-eslint/no-explicit-any
export function onCallSignal(frame: (f: any) => void, live: () => void) {
  callFrame = frame
  callLive = live
}

/** Send a call.* op. False when the WebSocket isn't live (calls need it). */
export function sendCallOp(op: Record<string, unknown>): boolean {
  if (!ws || !wsLive || ws.readyState !== WebSocket.OPEN) return false
  ws.send(JSON.stringify(op))
  return true
}

// ---------------------------------------------------------------------------
// Presence (spec §6.12): this tab is a device. It is active while visible and
// used within 10 minutes; only changes are sent (the server rate-limits).

let activity: Activity | null = null
let activityTimer: ReturnType<typeof setInterval> | undefined
let lastInput = 0
const INPUT_EVENTS = ['pointerdown', 'keydown', 'wheel', 'touchstart', 'mousemove'] as const

function onInput() {
  const now = Date.now()
  if (now - lastInput < 1000) return // mousemove fires a lot
  lastInput = now
  activity?.input(now)
}
function onActivityVisible() {
  activity?.visibility(document.visibilityState === 'visible', Date.now())
}

function startActivity() {
  stopActivity()
  activity = new Activity((active) => sendPresence({ active }), Date.now(), document.visibilityState === 'visible')
  for (const t of INPUT_EVENTS) window.addEventListener(t, onInput, { passive: true, capture: true })
  document.addEventListener('visibilitychange', onActivityVisible)
  activityTimer = setInterval(() => activity?.tick(Date.now()), 30_000)
}
function stopActivity() {
  for (const t of INPUT_EVENTS) window.removeEventListener(t, onInput, { capture: true })
  document.removeEventListener('visibilitychange', onActivityVisible)
  clearInterval(activityTimer)
  activity = null
}

/** Send a presence op ({active}, {status, until}); false without a live WebSocket. */
export function sendPresence(fields: Record<string, unknown>): boolean {
  if (!ws || ws.readyState !== WebSocket.OPEN) return false
  ws.send(JSON.stringify({ op: 'presence', ...fields }))
  return true
}

/** Send a typing indicator. Only possible over the WebSocket. */
export function sendTyping(conv: string, on: boolean) {
  if (ws && wsLive && ws.readyState === WebSocket.OPEN) ws.send(JSON.stringify({ op: 'typing', conv, on }))
}

function onVisible() {
  if (document.visibilityState === 'visible') kick()
}

/** Reconnect now instead of waiting out the backoff (back online, tab shown). */
function kick() {
  if (!running || ws) return
  backoff = 1000
  connectWS()
}

/** Chat moved to another address of the server (routes.ts): connect there now, from the same place in the events. */
export function reconnect() {
  if (!running) return
  clearTimeout(retryTimer)
  stopPing()
  stopPolling()
  const s = ws
  ws = null
  wsLive = false
  if (s) {
    s.onclose = null
    s.close()
  }
  wsFails = 0
  backoff = 1000
  connectWS()
}

/** The API base with http→ws / https→wss, plus "/ws". */
function wsUrl(): string {
  return apiBase().replace(/^http/i, 'ws') + '/ws'
}

function connectWS() {
  clearTimeout(retryTimer)
  if (!running || ws) return
  const session = getSession()
  if (!session) return
  if (!polling) setConn('connecting')
  let sock: WebSocket
  try {
    sock = new WebSocket(wsUrl())
  } catch {
    onWsDown(false)
    return
  }
  ws = sock
  wsLive = false
  // Give up on a socket that hasn't delivered its first batch in 10 s.
  const openTimer = setTimeout(() => {
    if (ws === sock && !wsLive) sock.close()
  }, 10000)

  sock.onopen = () => {
    sock.send(JSON.stringify({ op: 'auth', token: session.token }))
    sock.send(JSON.stringify({ op: 'sync', after: S.lastSeq }))
    // Watch presence (a snapshot comes back) and say whether this tab is in use.
    sock.send(JSON.stringify({ op: 'presence', active: activity?.active ?? document.visibilityState === 'visible', platform: 'web' }))
    startPing(sock)
  }
  sock.onmessage = (msg) => {
    let f: any // eslint-disable-line @typescript-eslint/no-explicit-any
    try {
      f = JSON.parse(String(msg.data))
    } catch {
      return
    }
    switch (f?.op) {
      case 'events':
        applyEvents(f.events as HfcpEvent[], f.next, f.now)
        if (!wsLive) {
          wsLive = true
          wsFails = 0
          backoff = 1000
          clearTimeout(openTimer)
          stopPolling()
          setConn('live')
          // (Re)connected: refresh the server's third-party list (spec §5.4).
          void refreshBlockedHosts()
          // And its addresses, for the next time the internet is down (spec §4.1).
          void refreshAddresses().then(changed)
          callLive?.()
        }
        break
      case 'ephemeral':
        if (f.event) applyEphemeral(f.event)
        break
      case 'pong':
        clearTimeout(pongTimer)
        break
      case 'call.offer':
      case 'call.roster':
      case 'call.speakers':
      case 'call.quality':
      case 'call.small':
      case 'call.recording':
      case 'call.closed':
        callFrame?.(f)
        break
      case 'error': {
        if (f.call) {
          callFrame?.(f) // about a call's media session (call.ts)
          break
        }
        const code: string = f.error?.code || ''
        if (code.startsWith('auth.')) {
          running = false // the app wipes the session and stops us
          triggerUnauthorized(new ApiError(401, code, f.error?.message || 'Signed out'))
        } else if (code === 'events.resync') {
          // The server's history is behind our position (restored from a
          // backup): rebuild from GET /sync, then follow from its seq.
          void resync().then(() => {
            if (ws === sock && sock.readyState === WebSocket.OPEN) sock.send(JSON.stringify({ op: 'sync', after: S.lastSeq }))
          })
        } else if (code === 'rate_limited') {
          // Presence ops only: the next change goes through.
        } else if (code === 'transport.third_party') {
          running = false
          reportServerRefused(new ApiError(403, code, f.error?.message || 'A third party is in the path to the server.'))
        } else {
          console.warn('websocket error frame', f.error)
        }
        break
      }
    }
  }
  sock.onerror = () => {
    /* onclose follows */
  }
  sock.onclose = () => {
    clearTimeout(openTimer)
    if (ws !== sock) return
    const wasLive = wsLive
    ws = null
    wsLive = false
    stopPing()
    onWsDown(wasLive)
  }
}

function onWsDown(wasLive: boolean) {
  if (!running) return
  void findWay() // another address of the server, if this one stopped working
  if (!wasLive) wsFails++
  if (wsFails >= 2 && !polling) void startPolling()
  if (!polling) setConn('connecting')
  // While long-polling, retry the WebSocket only occasionally.
  const delay = polling ? 60000 : backoff
  backoff = Math.min(backoff * 2, 30000)
  retryTimer = setTimeout(connectWS, delay + Math.random() * 500)
}

function startPing(sock: WebSocket) {
  stopPing()
  pingTimer = setInterval(() => {
    if (sock.readyState !== WebSocket.OPEN) return
    sock.send(JSON.stringify({ op: 'ping' }))
    clearTimeout(pongTimer)
    pongTimer = setTimeout(() => sock.close(), 10000)
  }, 25000)
}
function stopPing() {
  clearInterval(pingTimer)
  clearTimeout(pongTimer)
}

async function startPolling() {
  if (polling) return
  polling = true
  setConn('polling')
  let delay = 1000
  let down = false
  let presenceAt = 0
  while (polling && running) {
    // No ephemeral events while long-polling: refresh presence now and then.
    if (Date.now() - presenceAt > 60_000) {
      presenceAt = Date.now()
      void loadPresence()
    }
    pollAbort = new AbortController()
    try {
      const r = await api<{ next: number; now?: string; events: HfcpEvent[] }>('GET', '/events', {
        query: { after: S.lastSeq, timeout: down ? 0 : 30 }, // after an outage: just ask whether it is back
        signal: pollAbort.signal,
      })
      if (!polling) break
      applyEvents(r.events, r.next, r.now)
      setConn('polling')
      delay = 1000
      if (down) {
        // The server is back: so is the WebSocket, probably (calls need it).
        down = false
        wsFails = 0
        backoff = 1000
        connectWS()
      }
    } catch (err) {
      if ((err as Error).name === 'AbortError' || !polling) break
      if (err instanceof ApiError && err.status === 401) break
      if (err instanceof ApiError && err.code === 'events.resync') {
        await resync()
        continue
      }
      setConn('offline')
      down = true
      if (err instanceof NetworkError) void findWay()
      await new Promise((res) => setTimeout(res, delay))
      delay = Math.min(delay * 2, 10000)
    }
  }
  polling = false
}

// resync rebuilds the store from GET /sync when the server says our event
// position is past its history (events.resync, spec §8).
let resyncing: Promise<void> | null = null
function resync(): Promise<void> {
  if (!resyncing) {
    const disc = S.disc
    resyncing = (disc ? bootstrap(disc, S.deviceId) : Promise.resolve())
      .catch((err) => console.warn('resync', err))
      .finally(() => {
        resyncing = null
      })
  }
  return resyncing
}

function stopPolling() {
  polling = false
  pollAbort?.abort()
  pollAbort = null
}
