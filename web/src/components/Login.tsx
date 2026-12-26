// SPDX-License-Identifier: AGPL-3.0-or-later
//
// Login.tsx: sign in or create an account on a server the user names, like
// setting up an email client. "chat.home.example" means https://; plain
// http:// only when typed explicitly (never a silent downgrade). A server
// on a refused third-party host is refused before anything is sent; one on
// a warn host (tunnel, app hosting, cloud) asks "Continue?" before the
// password goes anywhere (§5.4).

import { useEffect, useState, type FormEvent } from 'react'
import { ApiError, NetworkError, api, deviceName, discover, lastServer, saveSession, serverOrigin } from '../lib/api'
import { knownDevice } from '../lib/knowndevice'
import { reportServerRefused } from '../lib/guard'
import { ThirdPartyError, assertNotRefused, hostWarning, type TpWarning } from '../lib/thirdparty'
import { accept, serverWarnings, unaccepted } from '../lib/tpwarn'
import type { Discovery, User } from '../lib/types'
import { ProviderRows, RefusedInline, WarnGate } from './ThirdParty'
import { homeHost } from '../lib/addresses'
import { testModeWaived } from '../lib/security'
import { errorText, Icon, Spinner } from './ui'

export default function Login({ note, onDone }: { note: string; onDone: () => void }) {
  const [mode, setMode] = useState<'login' | 'register'>('login')
  const [server, setServer] = useState(lastServer())
  const [username, setUsername] = useState('')
  const [password, setPassword] = useState('')
  const [displayName, setDisplayName] = useState('')
  const [busy, setBusy] = useState(false)
  const [error, setError] = useState('')
  const [disc, setDisc] = useState<Discovery | null>(null)
  // At a home address the certificate is usually the server's own (spec §4.1): who answers there is for the person to check.
  const [silent, setSilent] = useState(false)
  const [compared, setCompared] = useState(false)
  const [gate, setGate] = useState<{ origin: string; list: TpWarning[] } | null>(null)

  // Checked locally as the address is typed: no request goes to a refused host.
  let listedErr: ThirdPartyError | null = null
  let warnW: TpWarning | null = null
  let typedOrigin = ''
  try {
    const o = serverOrigin(server)
    typedOrigin = o
    assertNotRefused(o)
    warnW = hostWarning('server', o)
  } catch (err) {
    if (err instanceof ThirdPartyError) listedErr = err
  }
  const listed = listedErr?.message || ''

  const home = typedOrigin.startsWith('https:') && homeHost(new URL(typedOrigin).hostname)

  // Look the server up shortly after the address is typed, so we know before
  // submitting whether it allows sign-up and whether it's in test mode.
  useEffect(() => {
    setDisc(null)
    setSilent(false)
    setCompared(false)
    let origin: string
    try {
      origin = serverOrigin(server)
    } catch {
      return
    }
    try {
      assertNotRefused(origin)
    } catch {
      return
    }
    const ctl = new AbortController()
    const t = setTimeout(() => {
      discover(origin, ctl.signal).then(setDisc, (e) => setSilent(e instanceof NetworkError))
    }, 500)
    return () => {
      clearTimeout(t)
      ctl.abort()
    }
  }, [server])

  // No sign-up on servers where the admin makes the accounts.
  const closed = disc?.registration === 'closed'
  useEffect(() => {
    if (closed) setMode('login')
  }, [closed])

  async function submit(ev?: FormEvent, accepted = false) {
    ev?.preventDefault()
    setError('')
    setBusy(true)
    try {
      const origin = serverOrigin(server)
      const d = await discover(origin)
      setDisc(d)
      // A third party the operator chose: ask before any credentials are sent.
      const pending = unaccepted(origin, serverWarnings(origin, d))
      if (pending.length && !accepted) {
        setGate({ origin, list: pending })
        return
      }
      const user = username.trim().toLowerCase()
      if (mode === 'register') {
        await api<User>('POST', '/auth/register', {
          base: d.api,
          auth: false,
          body: { username: user, password, ...(displayName.trim() ? { display_name: displayName.trim() } : {}) },
        })
      }
      const known = knownDevice(origin, user)
      const r = await api<{ token: string; device: { id: string; name: string }; user: User }>('POST', '/auth/login', {
        base: d.api,
        auth: false,
        body: { username: user, password, device_name: deviceName(), platform: 'web', ...(known ? { known_device: known } : {}) },
      })
      saveSession({
        origin, api: d.api, token: r.token, deviceId: r.device.id, user: r.user, disc: d,
        ...(home ? { local: { key: '', routes: [], accepted: { [origin]: { cert: '', compared } } } } : {}),
      })
      onDone()
    } catch (err) {
      if (err instanceof ApiError && err.code === 'transport.third_party') {
        reportServerRefused(err) // e.g. this web client is served from a listed host
      } else if (err instanceof ApiError && err.code === 'forbidden' && mode === 'register') {
        setError(err.message || 'This server doesn’t allow new accounts.')
      } else {
        setError(errorText(err))
      }
    } finally {
      setBusy(false)
    }
  }

  const reg = mode === 'register'
  return (
    <div className="flex min-h-full items-center justify-center bg-rail px-4 py-10">
      <div className="w-full max-w-sm">
        <div className="mb-8 flex flex-col items-center text-center">
          <img src="./icon.svg" alt="" className="size-16 rounded-2xl shadow-lg" />
          <h1 className="mt-4 text-2xl font-semibold tracking-tight">{reg ? 'Create your account' : 'Welcome back'}</h1>
          <p className="mt-1 text-sm text-muted">Your household’s chat, on your own server.</p>
        </div>

        <form onSubmit={submit} className="rounded-2xl border border-line bg-panel p-5 shadow-sm sm:p-6" noValidate>
          {note && (
            <p role="status" className="mb-4 rounded-xl bg-accent-soft px-3 py-2 text-sm">
              {note}
            </p>
          )}
          <div className="space-y-4">
            <div>
              <label htmlFor="server" className="label">
                Server
              </label>
              <input
                id="server"
                className="field"
                placeholder="chat.home.example"
                value={server}
                onChange={(e) => (setServer(e.target.value), setError(''))}
                autoCapitalize="none"
                autoCorrect="off"
                spellCheck={false}
                inputMode="url"
                autoComplete="url"
                required
              />
              <p className="mt-1.5 text-xs text-muted">Uses https:// unless you type http:// yourself.</p>
            </div>
            <div>
              <label htmlFor="username" className="label">
                Username
              </label>
              <input
                id="username"
                className="field"
                value={username}
                onChange={(e) => (setUsername(e.target.value), setError(''))}
                autoFocus={!!server}
                autoCapitalize="none"
                autoCorrect="off"
                spellCheck={false}
                autoComplete="username"
                required
              />
            </div>
            {reg && (
              <div>
                <label htmlFor="display" className="label">
                  Your name <span className="font-normal">(optional)</span>
                </label>
                <input id="display" className="field" value={displayName} onChange={(e) => setDisplayName(e.target.value)} autoComplete="name" />
              </div>
            )}
            <div>
              <label htmlFor="password" className="label">
                Password
              </label>
              <input
                id="password"
                type="password"
                className="field"
                value={password}
                onChange={(e) => (setPassword(e.target.value), setError(''))}
                autoComplete={reg ? 'new-password' : 'current-password'}
                minLength={reg ? 8 : undefined}
                required
              />
              {reg && <p className="mt-1.5 text-xs text-muted">At least 8 characters.</p>}
            </div>
          </div>

          {!listedErr && home && (silent || disc) && (
            <div className="mt-4 rounded-xl bg-raised px-3 py-2.5 text-sm" data-home={silent ? 'silent' : 'found'}>
              {silent ? (
                <>
                  <p className="font-medium">No answer from this address yet</p>
                  <p className="mt-1 text-muted">
                    A server’s home address usually has its own certificate, which the browser has to accept once.{' '}
                    <a className="font-medium text-accent underline dark:text-[#8db4ff]" href={typedOrigin + '/.well-known/hfcp'} target="_blank" rel="noreferrer noopener">
                      Open it in a tab
                    </a>
                    , compare the certificate’s SHA-256 fingerprint with the one in the server’s log or on a device that’s signed in (Account, Works without internet), accept
                    it, and come back.
                  </p>
                  <button type="button" className="btn-secondary mt-2" onClick={() => discover(typedOrigin).then((d) => (setDisc(d), setSilent(false)), () => {})}>
                    Try again
                  </button>
                </>
              ) : (
                <label className="flex cursor-pointer items-start gap-2">
                  <input type="checkbox" className="mt-0.5 size-4 accent-accent" checked={compared} onChange={(e) => setCompared(e.target.checked)} />
                  <span>
                    I compared this server’s certificate with the one in its log or on a device that’s signed in
                    <span className="mt-0.5 block text-xs text-muted">If you didn’t, someone else’s device could be answering here. Chat then shows an amber lock.</span>
                  </span>
                </label>
              )}
            </div>
          )}
          {!listedErr && warnW && (
            <div className="mt-4" data-warn-line>
              <ProviderRows list={[warnW]} />
            </div>
          )}
          {listedErr && (
            <RefusedInline err={listedErr!} />
          )}
          {!listed && disc?.insecure && !testModeWaived(typedOrigin, disc) && (
            <p className="mt-4 flex gap-2 rounded-xl bg-red-50 px-3 py-2 text-sm text-red-900 dark:bg-red-950 dark:text-red-100">
              <Icon name="lockOpen" className="mt-0.5 size-4 shrink-0 text-red-700 dark:text-red-300" />
              <span>
                <strong className="font-semibold">Not secure:</strong> this server runs without encryption (test mode). Testing only.
              </span>
            </p>
          )}
          {error && error !== listed && (
            <p role="alert" className="mt-4 rounded-xl bg-red-50 px-3 py-2 text-sm text-red-800 dark:bg-red-950 dark:text-red-100">
              {error}
            </p>
          )}

          <button type="submit" className="btn-primary mt-5 w-full" disabled={busy || !!listed || !server.trim() || !username.trim() || !password}>
            {busy && <Spinner className="size-4" />}
            {reg ? 'Create account' : 'Sign in'}
          </button>
        </form>

        {closed ? (
          <p className="mt-5 text-center text-sm text-muted">This server doesn’t offer sign-up. Ask whoever runs it for an account.</p>
        ) : (
          <p className="mt-5 text-center text-sm text-muted">
            {reg ? 'Already have an account?' : 'New here?'}{' '}
            <button
              type="button"
              className="min-h-11 font-medium text-accent hover:underline dark:text-[#8db4ff]"
              onClick={() => {
                setMode(reg ? 'login' : 'register')
                setError('')
              }}
            >
              {reg ? 'Sign in' : 'Create an account'}
            </button>
          </p>
        )}
      </div>
      {gate && (
        <WarnGate
          list={gate.list}
          onCancel={() => setGate(null)}
          onContinue={() => {
            accept(gate.origin, gate.list)
            setGate(null)
            void submit(undefined, true)
          }}
        />
      )}
    </div>
  )
}
