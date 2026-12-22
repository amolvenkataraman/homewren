// SPDX-License-Identifier: AGPL-3.0-or-later
//
// LocalAccess.tsx: Account › Works without internet (spec §4.1). The local
// addresses of the server, setting one up in this browser (compare its
// certificate, accept it in a tab, test it), and a pairing code for a phone.

import { useEffect, useState } from 'react'
import { currentRoute, getSession } from '../lib/api'
import { fingerprintOf, pairingCode, type LocalAddress } from '../lib/addresses'
import { qr } from '../lib/qr'
import { accept, forget, test, type Tested } from '../lib/routes'
import { changed, useStore } from '../lib/store'
import { providerName, viaWarning } from '../lib/thirdparty'
import { Icon, Spinner, toast } from './ui'

const hostOf = (url: string) => new URL(url).host

export default function LocalAccess() {
  useStore()
  const s = getSession()
  const local = s?.local
  const pinned = local?.routes.filter((r) => r.kind === 'pinned') || []
  const named = local?.routes.filter((r) => r.kind === 'public_cert') || []
  const [code, setCode] = useState('')
  const [phone, setPhone] = useState(false)
  useEffect(() => {
    if (local?.key) void fingerprintOf(local.key).then(setCode, () => {})
  }, [local?.key])

  if (!s || !local || !local.routes.length)
    return (
      <p className="text-sm text-muted">
        Your server doesn’t offer a local address, so this browser needs the internet to reach it, even at home. Whoever runs the server can turn that on.
      </p>
    )
  const here = currentRoute()
  return (
    <div className="space-y-4 text-sm">
      <p className="text-muted">
        At home, Chat can talk straight to your server, so chats and calls inside your household go on when the internet is down. People on other servers have to wait.
      </p>
      {here && (
        <p className="flex items-center gap-2 rounded-xl bg-accent-soft px-3 py-2">
          <Icon name="home" className="size-4 shrink-0" /> Connected directly to {hostOf(here.url)}.
        </p>
      )}
      {named.length > 0 && (
        <div className="rounded-xl border border-line p-3">
          <p className="font-medium">Under its normal name</p>
          <p className="mt-1 text-muted">
            Your server also answers at {named.map((r) => r.connect).join(' and ')} with its normal certificate. If your router’s DNS sends {hostOf(s.origin)} there, this
            browser needs nothing else. Ask whoever runs the server.
          </p>
        </div>
      )}
      {pinned.map((r) => (
        <Pinned key={r.url} route={r} accepted={local.accepted[r.url]} />
      ))}
      {pinned.length > 0 && (
        <div className="rounded-xl border border-line p-3">
          <div className="flex items-center gap-3">
            <span className="min-w-0 flex-1">
              <span className="block font-medium">Sign in on a phone at home</span>
              <span className="block text-muted">Shows which server is yours. It isn’t a password.</span>
            </span>
            <button type="button" className="btn-secondary shrink-0" aria-expanded={phone} onClick={() => setPhone((p) => !p)}>
              {phone ? 'Hide code' : 'Show code'}
            </button>
          </div>
          {phone && <Pairing url={pinned[0].url} serverKey={local.key} />}
        </div>
      )}
      {code && (
        <div>
          <p className="font-medium">Your server’s code</p>
          <p className="mt-1 select-all rounded-xl bg-raised px-3 py-2 font-mono text-[0.8rem] tracking-wide [word-spacing:0.25em]">{code.split(':').join(' ')}</p>
          <p className="mt-1 text-xs text-muted">The same at every address. A phone signing in at home shows it: compare them.</p>
        </div>
      )}
    </div>
  )
}

const PROBLEM: Record<Exclude<Tested, 'ok' | 'reload'>, string> = {
  unreachable: 'No answer. Open the address in a tab and accept the certificate first. If the browser asks whether Chat may reach devices on your local network, allow it.',
  other: 'Another server answers at this address, not yours. Chat won’t use it.',
  bad: 'Whatever answers at this address couldn’t prove it is your server. Chat won’t use it.',
  unsupported: 'This browser is too old to check that it’s your server, so Chat won’t use the address. Update the browser.',
}

/** One address with the server's own certificate: compare, accept, test. */
function Pinned({ route, accepted }: { route: LocalAddress; accepted?: { cert: string; compared: boolean } }) {
  const ok = !!accepted && accepted.cert === route.cert_sha256
  const [open, setOpen] = useState(false)
  const [compared, setCompared] = useState(ok && accepted.compared)
  const [busy, setBusy] = useState(false)
  const [result, setResult] = useState<Tested | null>(null)
  const host = hostOf(route.url)
  const via = viaWarning(new URL(route.url).hostname, route.via, route.via_unknown)

  async function run() {
    setBusy(true)
    const got = await test(route).finally(() => setBusy(false))
    setResult(got)
    if (got !== 'ok') return
    accept(route, compared)
    changed()
    setOpen(false)
    toast(`Ready: Chat uses ${host} when the internet is down.`, 'info')
  }

  return (
    <div className="rounded-xl border border-line p-3" data-local={ok ? 'ready' : 'off'}>
      <div className="flex items-center gap-3">
        <Icon name="home" className="size-5 shrink-0 text-muted" />
        <span className="min-w-0 flex-1">
          <span className="block truncate font-medium">{host}</span>
          <span className="block text-xs text-muted">
            {ok ? (accepted.compared ? 'Ready in this browser' : 'Ready in this browser, certificate not compared') : 'Not set up in this browser'}
            {via ? ` · through ${providerName(via)}` : ''}
          </span>
        </span>
        {ok ? (
          <button
            type="button"
            className="btn-secondary shrink-0"
            onClick={() => {
              forget(route)
              changed()
            }}
          >
            Turn off
          </button>
        ) : (
          <button type="button" className="btn-secondary shrink-0" aria-expanded={open} onClick={() => setOpen((o) => !o)}>
            {open ? 'Cancel' : 'Set up'}
          </button>
        )}
      </div>
      {open && !ok && (
        <ol className="mt-3 list-decimal space-y-3 border-t border-line pl-5 pt-3">
          <li>
            Open{' '}
            <a className="font-medium text-accent underline dark:text-[#8db4ff]" href={route.url + '/.well-known/hcp'} target="_blank" rel="noreferrer noopener">
              {host}
            </a>{' '}
            in a new tab. The browser warns, because the certificate is your server’s own.
          </li>
          <li>
            In that warning, view the certificate and compare its SHA-256 fingerprint. If it differs in any place, stop: that isn’t your server.
            <span className="mt-1.5 block select-all break-all rounded-lg bg-raised px-2.5 py-2 font-mono text-xs leading-relaxed">{route.cert_sha256}</span>
            <label className="mt-2 flex cursor-pointer items-start gap-2">
              <input type="checkbox" className="mt-0.5 size-4 accent-accent" checked={compared} onChange={(e) => setCompared(e.target.checked)} />
              <span>I compared it, and it’s the same</span>
            </label>
          </li>
          <li>Accept the certificate there, come back, and test it.</li>
          <li className="list-none">
            {result === 'reload' ? (
              <button type="button" className="btn-primary" onClick={() => location.reload()}>
                Reload Chat to continue
              </button>
            ) : (
              <button type="button" className="btn-primary" onClick={run} disabled={busy}>
                {busy && <Spinner className="size-4" />} Test and turn on
              </button>
            )}
            {!compared && <p className="mt-2 text-xs text-muted">Without comparing, Chat works at this address but shows an amber lock there.</p>}
          </li>
        </ol>
      )}
      {open && result && result !== 'ok' && result !== 'reload' && (
        <p role="alert" className="mt-3 rounded-xl bg-amber-100 px-3 py-2 text-amber-950 dark:bg-amber-950 dark:text-amber-100">
          {PROBLEM[result]}
        </p>
      )}
    </div>
  )
}

/** The pairing code as a QR code and as text. */
function Pairing({ url, serverKey }: { url: string; serverKey: string }) {
  const text = pairingCode(url, serverKey)
  const rows = qr(text)
  const n = rows.length + 8 // four light modules around it, as scanners need
  const path = rows.flatMap((row, r) => row.map((on, c) => (on ? `M${c + 4} ${r + 4}h1v1h-1z` : ''))).join('')
  async function copy() {
    try {
      await navigator.clipboard.writeText(text)
      toast('Copied. Paste it as the server address on the phone.', 'info')
    } catch {
      toast('Couldn’t copy. Select the code instead.', 'info')
    }
  }
  return (
    <div className="mt-3 flex flex-col gap-3 border-t border-line pt-3 sm:flex-row sm:items-start">
      <svg viewBox={`0 0 ${n} ${n}`} width={n * 4} height={n * 4} className="shrink-0 self-center bg-white" role="img" aria-label="Pairing code" shapeRendering="crispEdges">
        <path d={path} fill="#000" />
      </svg>
      <div className="min-w-0 flex-1">
        <p>On the phone, scan this with the camera and compare your server’s code below, or copy this one and paste it as the server address. Then sign in as usual.</p>
        <p className="mt-2 max-h-24 select-all overflow-y-auto break-all rounded-lg bg-raised px-2.5 py-2 font-mono text-xs">{text}</p>
        <button type="button" className="btn-secondary mt-2" onClick={copy}>
          <Icon name="copy" className="size-4" /> Copy
        </button>
      </div>
    </div>
  )
}
