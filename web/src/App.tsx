// SPDX-License-Identifier: AGPL-3.0-or-later
//
// App.tsx: session lifecycle (login → bootstrap → live) and the layout.
//
// Layout: a left rail with the conversation list, the chat in the middle and
// a members/settings panel that slides in from the right. At 640px and below
// it becomes a stack (list → chat) with a back button. The open conversation
// lives in the URL hash (#/c/<id>) so a refresh lands in the same place.

import { useCallback, useEffect, useRef, useState, useSyncExternalStore } from 'react'
import { ApiError, NetworkError, api, clearSession, discover, getSession, isThirdPartyRefusal, onUnauthorized, saveSession } from './lib/api'
import { cspState, narrowCsp, onServerRefused, reportServerRefused } from './lib/guard'
import { ThirdPartyError, normalizeHost, refused as refusedHost, type TpWarning } from './lib/thirdparty'
import { accept, clientWarnings, serverWarnings, setServerWarnings, unaccepted, warnings } from './lib/tpwarn'
import { RefusedBlock, WarnGate, refusalOf } from './components/ThirdParty'
import { testModeWaived } from './lib/security'
import { S, bootstrap, changed, expireTyping, onSignal, resetStore, useStore } from './lib/store'
import { reconnect, startSync, stopSync } from './lib/sync'
import { findWay, onMoved, refreshAddresses } from './lib/routes'
import { closeNotifications, dismissHint, enableNotifications, hintDismissed, onNotificationOpen, useNotify } from './lib/notify'
import { C, hangUp } from './lib/call'
import { resumeOutbox, unsentCount } from './lib/actions'
import { clearOutbox } from './lib/outbox'
import { dismissUpdate, onUpdateChange, updateAvailable } from './lib/update'
import { errorText, ConfirmHost, Icon, Spinner, Toaster, ViewerHost, toast } from './components/ui'
import { onDialogEntry } from './lib/dialogs'
import { CallBar, IncomingCall, QuietCall, inCall } from './components/Call'
import { VoicemailHost } from './components/Voicemail'
import { cancelVoicemail } from './lib/voicemail'
import { PhoneCall } from './components/PhoneCall'
import Login from './components/Login'
import Sidebar from './components/Sidebar'
import ChatView from './components/ChatView'
import InfoPanel from './components/InfoPanel'

type Phase = 'login' | 'loading' | 'app'

function readHash(): string | null {
  const m = /^#\/c\/(c_[0-9a-z]+)/.exec(location.hash)
  return m ? m[1] : null
}

const NOTE_KEY = 'homewren.loginNote'

/** This copy of the web client itself served from a refused host (spec §5.4)? */
function selfHosted(): Error | null {
  const host = normalizeHost(location.hostname)
  const e = refusedHost(host)
  return e ? new ThirdPartyError(host, e, 'This copy of Chat is served by it, so Chat won’t run.') : null
}

export default function App() {
  const [phase, setPhase] = useState<Phase>(getSession() ? 'loading' : 'login')
  const [loginNote, setLoginNote] = useState(() => {
    const n = sessionStorage.getItem(NOTE_KEY) || ''
    sessionStorage.removeItem(NOTE_KEY)
    return n
  })
  const [bootError, setBootError] = useState('')
  // A third party in the path: blocks everything, like plaintext would.
  const [refused, setRefused] = useState(selfHosted)
  // Third parties the operator chose (warn): "Continue?" once, then an indicator.
  // Before sign-in that's only this web client's own host, if any.
  const [gate, setGate] = useState<{ server: string; list: TpWarning[] } | null>(() => {
    const list = unaccepted('', clientWarnings())
    return list.length ? { server: '', list } : null
  })

  // Wipe everything local and go back to the login screen.
  const wipe = useCallback((note: string) => {
    void hangUp(false)
    cancelVoicemail()
    stopSync()
    // Unsent texts belong to this device's session; they can't go out after it.
    clearOutbox(getSession()?.deviceId || S.deviceId)
    clearSession()
    setServerWarnings([])
    // The last account's message notifications go with it.
    void closeNotifications().catch(() => {})
    // A narrowed CSP can't be lifted: start the next sign-in from a fresh page.
    if (cspState() !== 'none') {
      if (note) sessionStorage.setItem(NOTE_KEY, note)
      location.replace(location.pathname + location.search)
      return
    }
    resetStore()
    setLoginNote(note)
    setPhase('login')
    if (location.hash) history.replaceState(null, '', location.pathname + location.search)
  }, [])

  // Leaving in a call, or with sends still on their way: ask first. Texts would resume on
  // the next load (outbox), but files and ephemeral messages would be lost.
  useEffect(() => {
    const onLeave = (e: BeforeUnloadEvent) => {
      if (unsentCount() === 0 && !inCall()) return
      e.preventDefault()
      e.returnValue = '' // older browsers need it set
    }
    window.addEventListener('beforeunload', onLeave)
    return () => window.removeEventListener('beforeunload', onLeave)
  }, [])

  useEffect(() => {
    onServerRefused((err) => {
      stopSync()
      void hangUp(false)
      setRefused(err)
    })
    onMoved(
      () => {
        changed() // pictures load from the new address
        reconnect()
      },
      () => C.phase !== 'idle',
    )
    onUnauthorized(() => wipe('Your session has ended. Please sign in again.'))
    return onSignal((s) => {
      if (s.kind === 'revoked') wipe('This device was signed out.')
    })
  }, [wipe])

  // Boot: refresh discovery, then rebuild from /sync and follow events.
  useEffect(() => {
    if (phase !== 'loading') return
    let cancelled = false
    let delay = 2000
    const run = async () => {
      const s = getSession()
      if (!s) return setPhase('login')
      try {
        let disc = s.disc
        try {
          disc = await discover(s.origin)
          saveSession({ ...s, disc, api: disc.api })
          await refreshAddresses() // before narrowCsp, which has to name them
        } catch (err) {
          if (isThirdPartyRefusal(err)) throw err
          // No internet: one of the server's local addresses, if this browser has one (spec §4.1).
          if (err instanceof NetworkError) await findWay()
          else console.warn('discovery', err)
        }
        // The server is known: let the browser enforce it too (guard.ts).
        narrowCsp()
        // Warnings about the server (its host, a proxy in front, its media server).
        setServerWarnings(serverWarnings(getSession()?.origin || s.origin, disc))
        const pending = unaccepted(s.origin, warnings())
        if (pending.length) setGate({ server: s.origin, list: pending })
        await bootstrap(disc, s.deviceId)
        if (cancelled) return
        resumeOutbox() // texts a reload or a closed tab interrupted, same txn
        setBootError('')
        startSync()
        setPhase('app')
      } catch (err) {
        if (cancelled) return
        if (err instanceof ApiError && err.status === 401) return // wipe() already ran
        if (isThirdPartyRefusal(err)) return reportServerRefused(err)
        setBootError(err instanceof NetworkError ? `Can’t reach ${new URL(s.origin).host}. Retrying…` : err instanceof ApiError && err.status >= 500 ? `${new URL(s.origin).host} isn’t answering properly (${err.status}). Retrying…` : errorText(err))
        setTimeout(() => !cancelled && run(), delay)
        delay = Math.min(delay * 2, 30000)
      }
    }
    void run()
    return () => {
      cancelled = true
    }
  }, [phase])

  const logout = useCallback(async () => {
    try {
      await hangUp()
      await Promise.race([api('POST', '/auth/logout'), new Promise((r) => setTimeout(r, 3000))])
    } catch {
      /* signing out locally anyway */
    }
    wipe('')
  }, [wipe])

  if (refused) return <Refused err={refused} signedIn={!!getSession()} onBack={() => (getSession() ? wipe('') : setRefused(null))} />
  if (gate)
    return (
      <div className="h-full bg-rail">
        <WarnGate
          list={gate.list}
          cancelLabel={gate.server ? 'Sign out' : 'Close Chat'}
          onCancel={() => {
            if (gate.server) {
              setGate(null)
              wipe('')
            } else location.replace('about:blank')
          }}
          onContinue={() => {
            accept(gate.server, gate.list)
            setGate(null)
          }}
        />
      </div>
    )
  if (phase === 'login') {
    return (
      <>
        <UpdateBar />
        <Login
          note={loginNote}
          onDone={() => {
            setLoginNote('')
            setPhase('loading')
          }}
        />
        <Toaster />
      </>
    )
  }
  if (phase === 'loading') {
    return (
      <div className="flex h-full flex-col items-center justify-center gap-4 p-6 text-center text-muted">
        <Spinner className="size-7" />
        <p>{bootError || 'Loading your conversations…'}</p>
        {bootError && (
          <button type="button" className="btn-secondary" onClick={() => wipe('')}>
            Sign out
          </button>
        )}
      </div>
    )
  }
  return <Shell onLogout={logout} />
}

function Shell({ onLogout }: { onLogout: () => void }) {
  useStore()
  const [conv, setConv] = useState<string | null>(readHash)
  const [panel, setPanel] = useState(false)
  const convRef = useRef(conv)
  convRef.current = conv

  useEffect(() => {
    // Back and Forward move between chats; the details panel is of the one we left.
    const onHash = () => {
      const now = readHash()
      if (now !== convRef.current) setPanel(false)
      setConv(now)
    }
    window.addEventListener('hashchange', onHash)
    window.addEventListener('popstate', onHash)
    return () => {
      window.removeEventListener('hashchange', onHash)
      window.removeEventListener('popstate', onHash)
    }
  }, [])

  // A file dropped anywhere but on a chat (Composer.tsx) must not replace the app with itself.
  useEffect(() => {
    const stop = (ev: DragEvent) => {
      if (ev.dataTransfer?.types.includes('Files')) ev.preventDefault()
    }
    window.addEventListener('dragover', stop)
    window.addEventListener('drop', stop)
    return () => {
      window.removeEventListener('dragover', stop)
      window.removeEventListener('drop', stop)
    }
  }, [])

  // A clicked notification opens its conversation.
  useEffect(() => onNotificationOpen((c) => openRef.current(c)), [])

  // Typing indicators expire if the sender goes quiet.
  useEffect(() => {
    const t = setInterval(expireTyping, 1000)
    return () => clearInterval(t)
  }, [])

  // Leaving a conversation (or being removed) closes it.
  useEffect(
    () =>
      onSignal((s) => {
        if (s.kind !== 'dropped') return
        // For a child it may be their guardians' doing, which reads the same here (§6.13).
        toast(s.byMe ? (S.child ? `“${s.title}” is no longer in your list.` : `You left “${s.title}”.`) : `You were removed from “${s.title}”.`, 'info')
        if (readHash() === s.conv) history.replaceState(null, '', location.pathname + location.search)
        setConv(readHash())
      }),
    [],
  )

  const open = useCallback((id: string | null) => {
    if (id) {
      // List → chat pushes a history entry (so Back returns to the list);
      // chat → another chat replaces it.
      const url = `${location.pathname}${location.search}#/c/${id}`
      if (readHash() === id) {
        /* already there */
      } else if (onDialogEntry()) {
        // Opened from a dialog: the chat takes the place of its entry.
        history.replaceState(readHash() ? null : { homewrenOpened: true }, '', url)
      } else if (readHash()) history.replaceState(history.state, '', url)
      else history.pushState({ homewrenOpened: true }, '', url)
    } else if (readHash()) {
      // Back to the list: pop our own history entry if there is one.
      if (history.state?.homewrenOpened) history.back()
      else history.replaceState(null, '', location.pathname + location.search)
    }
    setConv(id)
    setPanel(false)
  }, [])
  const openRef = useRef(open)
  openRef.current = open

  const entry = conv ? S.convs.get(conv) : undefined
  // Spec §5.4's loopback test-mode exception: a test-mode server at localhost shows no banner.
  const insecure = !!S.disc?.insecure && !testModeWaived(getSession()?.origin, S.disc)

  return (
    <div className="flex h-full flex-col">
      {insecure && (
        <div role="alert" className="flex items-center justify-center gap-2 bg-red-700 px-3 py-1 text-center text-xs font-medium text-white">
          <Icon name="lockOpen" className="size-3.5 shrink-0" />
          <span>
            <strong className="font-semibold">Not secure:</strong> this server runs without encryption (test mode). Anyone on the network can read your messages.
          </span>
        </div>
      )}
      <UpdateBar />
      <OfflineBar />
      <CallBar current={entry ? conv : null} onReturn={open} />
      <NotifyHint />
      {/* Clipped, not hidden: the details panel starts its slide past the right
          edge, and that must never make the page scroll sideways (a hidden
          overflow can still be scrolled by focus()). tools/web-panel-check.mjs */}
      <div className="flex min-h-0 flex-1 overflow-x-clip">
        <aside
          className={`${entry ? 'hidden sm:flex' : 'flex'} w-full shrink-0 flex-col border-line bg-rail sm:w-80 sm:border-r lg:w-[22rem]`}
          aria-label="Conversations"
        >
          <Sidebar current={entry ? conv : null} onOpen={open} onLogout={onLogout} />
        </aside>
        <main className={`${entry ? 'flex' : 'hidden sm:flex'} min-w-0 flex-1`}>
          {entry && conv ? (
            <>
              <ChatView key={conv} convId={conv} onBack={() => open(null)} onTogglePanel={() => setPanel((p) => !p)} panelOpen={panel} />
              {panel && <InfoPanel key={`p-${conv}`} convId={conv} onClose={() => setPanel(false)} />}
            </>
          ) : (
            <EmptyState missing={!!conv} />
          )}
        </main>
      </div>
      <IncomingCall onOpen={open} />
      <QuietCall onOpen={open} />
      <PhoneCall onReturn={open} />
      <VoicemailHost />
      <ViewerHost />
      <Toaster />
      <ConfirmHost />
    </div>
  )
}

/** The server can't be reached: say so wherever one is in the app, after a moment (a blip passes by itself). */
function OfflineBar() {
  useStore()
  const down = S.conn === 'offline' || S.conn === 'connecting'
  const [show, setShow] = useState(false)
  useEffect(() => {
    if (!down) return setShow(false)
    const t = setTimeout(() => setShow(true), 4000)
    return () => clearTimeout(t)
  }, [down])
  if (!show) return null
  return (
    <div role="status" className="flex items-center justify-center gap-2 bg-amber-300 px-3 py-1.5 text-center text-sm font-medium text-amber-950">
      <Spinner className="size-3.5 shrink-0" />
      No connection to your server. Trying again…
    </div>
  )
}

/**
 * A new version of this app was deployed and its service worker has taken
 * over: the page still runs the old code until it reloads (lib/update.ts).
 */
function UpdateBar() {
  const show = useSyncExternalStore(onUpdateChange, updateAvailable)
  if (!show) return null
  return (
    <div role="status" className="flex items-center gap-3 border-b border-line bg-accent-soft px-3 py-1.5 text-sm">
      <Icon name="download" className="size-4 shrink-0" />
      <span className="min-w-0 flex-1">New version available.</span>
      <button type="button" className="btn-primary min-h-9 px-3 text-sm" onClick={() => location.reload()}>
        Reload
      </button>
      <button type="button" className="icon-btn size-9" aria-label="Later" onClick={dismissUpdate}>
        <Icon name="close" className="size-4" />
      </button>
    </div>
  )
}

/**
 * A one-time, dismissible offer to turn on notifications, shown in the app
 * (never a browser prompt on load). The browser asks only after "Turn on".
 */
function NotifyHint() {
  const st = useNotify()
  const [busy, setBusy] = useState(false)
  if (!st.supported || st.enabled || st.permission === 'denied' || hintDismissed()) return null
  return (
    <div className="flex items-center gap-3 border-b border-line bg-accent-soft px-3 py-1.5 text-sm">
      <Icon name="bell" className="size-4 shrink-0" />
      <span className="min-w-0 flex-1">Get notified about new messages and calls while Chat is open in the background.</span>
      <button
        type="button"
        className="btn-primary min-h-9 px-3 text-sm"
        disabled={busy}
        onClick={async () => {
          setBusy(true)
          const perm = await enableNotifications()
          if (perm === 'granted') toast('Notifications are on for this browser.', 'info')
          else if (perm === 'denied') toast('Notifications are blocked for this site. You can allow them in the browser’s site settings.', 'error')
          setBusy(false)
          dismissHint()
        }}
      >
        Turn on
      </button>
      <button type="button" className="icon-btn size-9" aria-label="Not now" onClick={dismissHint}>
        <Icon name="close" className="size-4" />
      </button>
    </div>
  )
}

/**
 * A third party in the path (spec §5.4): refused like plaintext, so this
 * blocks the app instead of showing a toast.
 */
function Refused({ err, signedIn, onBack }: { err: Error; signedIn: boolean; onBack: () => void }) {
  // A web client served from a refused host has nowhere to go back to.
  const client = refusalOf(err).client
  return (
    <div className="flex h-full items-center justify-center bg-rail px-4 py-10">
      <RefusedBlock
        err={err}
        action={
          !client && (
            <button type="button" className="btn-secondary" onClick={onBack}>
              {signedIn ? 'Sign out' : 'Back'}
            </button>
          )
        }
      />
    </div>
  )
}

function EmptyState({ missing }: { missing: boolean }) {
  return (
    <div className="flex flex-1 flex-col items-center justify-center gap-3 p-8 text-center text-muted">
      <div className="flex size-16 items-center justify-center rounded-2xl bg-raised text-fg">
        <Icon name="compose" className="size-7" />
      </div>
      <p className="text-lg font-medium text-fg">{missing ? 'Conversation not found' : 'Pick a conversation'}</p>
      <p className="max-w-xs text-sm">
        {missing ? 'You may have left it, or it was removed.' : 'Choose one from the list, or start a new one with the pencil button.'}
      </p>
    </div>
  )
}
