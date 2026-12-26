// SPDX-License-Identifier: AGPL-3.0-or-later
//
// Bridges.tsx: one bridge per person (spec §10.1, §10.5).
//   - BridgeHints: under New chat's field, how to reach someone on each of
//     my networks ("matrix/name:server"); a tap types the `net/` part;
//   - BridgedTarget: the one row for a typed `net/…`, which opens the chat
//     through my bridge, with progress and the error in place;
//   - MyBridges: Settings › Bridges (list, add, token once, pause, delete);
//   - BuiltinCard: a network the server builds in (Matrix, §10.10): sign the
//     person's own account in with its password (used once, never stored),
//     its state, log out, delete;
//   - BridgeForm and TokenOnce, shared with the admin's tab (Agents.tsx).
// Values from the server are rendered as React text only.

import { useEffect, useRef, useState, type FormEvent } from 'react'
import { ApiError, api, getSession } from '../lib/api'
import { openBridged } from '../lib/actions'
import { S, avatarOf, loadMyBridges, presenceFor, shownName, useStore } from '../lib/store'
import { bridgePeople, bridgeRunningText, stateText } from '../lib/presence'
import {
  NO_BRIDGES,
  PHONE_PROVIDERS,
  STATUS_TEXT,
  askingText,
  bridgeLevel,
  bridgeRow,
  bridgeStatus,
  bridgedTarget,
  guestAt,
  hintsFor,
  homeserverHost,
  hostsOf,
  NET_RE,
  openError,
  parseBridged,
  presetOf,
  configNote,
  readmeFor,
  refusedHosts,
  runCommand,
  sentence,
  type BridgeStatus,
} from '../lib/bridges'
import { networkLabel } from '../lib/features'
import { TEL, numberOf, prettyPhone } from '../lib/phone'
import { glyphFor } from '../lib/marks'
import { type LookupResult } from '../lib/reach'
import { LEVEL_TEXT, type ConvLevel } from '../lib/security'
import { levelOf, match } from '../lib/thirdparty'
import {
  accountHosts,
  approvalText,
  builtinBadge,
  builtinStateText,
  canLogIn,
  homeserverProblem,
  isBuiltin,
  loginErrorText,
  matrixId,
  signedIn,
  verifiedText,
  type BuiltinTone,
} from '../lib/builtin'
import type { AdminUser, BridgeCreated, BridgeObj, BuiltinLogin, BuiltinOffer, ReachedHost } from '../lib/types'
import { MarkedAvatar, NetGlyph, RING } from './Marks'
import { LevelChip } from './ThirdParty'
import { LinePeople, SharedLines } from './Phone'
import { confirmAction, copyText, Icon, showError, Spinner, toast } from './ui'

const enc = encodeURIComponent
const label = (net: string) => networkLabel(net)

/** A network's glyph in a round tile, the size of a small avatar. */
function NetTile({ net, className = 'size-9' }: { net: string; className?: string }) {
  return (
    <span className={`flex shrink-0 items-center justify-center rounded-full bg-raised text-fg ${className}`} aria-hidden="true">
      <NetGlyph glyph={glyphFor(net)} className="size-[55%]" />
    </span>
  )
}

const STATUS_TONE: Record<BridgeStatus, string> = {
  active: 'bg-emerald-50 text-emerald-800 dark:bg-emerald-950 dark:text-emerald-300',
  approval: 'bg-[#fde3bf] text-[#8a3c00] dark:bg-[#f59e0b]/20 dark:text-[#fdb05a]',
  disabled: 'bg-raised text-muted',
  deleted: 'bg-red-100 text-red-800 dark:bg-red-950 dark:text-red-200',
}

function StatusBadge({ status }: { status: BridgeStatus }) {
  return <span className={`inline-flex h-6 shrink-0 items-center rounded-full px-2 text-xs font-medium ${STATUS_TONE[status]}`}>{STATUS_TEXT[status]}</span>
}

// ---------------------------------------------------------------------------
// New chat

/** My networks, as hints under the field; a tap types `net/`. */
export function BridgeHints({ q, onInsert, onSettings }: { q: string; onInsert: (prefix: string) => void; onSettings: () => void }) {
  useStore()
  useEffect(() => {
    if (!S.bridges) void loadMyBridges()
  }, [])
  const mine = S.bridges
  if (!mine) return null
  const hints = hintsFor(q, mine, label)
  if (!hints.length) {
    if (q.trim() || mine.some((b) => !b.deleted)) return null
    return (
      <p className="mt-3 flex items-center gap-2 rounded-xl bg-raised px-3 py-2.5 text-sm text-muted">
        <Icon name="plus" className="size-4 shrink-0" />
        <span>
          People on Matrix, Discord or WhatsApp?{' '}
          <button type="button" className="font-medium text-accent underline-offset-2 hover:underline dark:text-[#8db4ff]" onClick={onSettings}>
            {NO_BRIDGES}
          </button>
        </span>
      </p>
    )
  }
  return (
    <div className="mt-3" aria-label="Start a chat on another network">
      <p className="px-2 text-xs font-medium text-muted">{q.trim() ? 'On another network' : 'Or someone on another network: type'}</p>
      <ul className="mt-1 space-y-0.5">
        {hints.map((h) => (
          <li key={h.net}>
            <button type="button" onClick={() => onInsert(h.prefix)} className="flex min-h-11 w-full items-center gap-3 rounded-xl px-2 py-1.5 text-left hover:bg-raised">
              <NetTile net={h.net} className="size-8" />
              <span className="min-w-0 flex-1">
                <span className="block truncate text-sm font-medium">{h.example}</span>
                <span className="block truncate text-xs text-muted">
                  {h.status === 'active' ? `Through your ${h.label} bridge` : `Your ${h.label} bridge: ${STATUS_TEXT[h.status].toLowerCase()}`}
                </span>
              </span>
              <span className="shrink-0 rounded-full border border-line px-2.5 py-1 text-xs font-medium text-muted">Type {h.prefix}</span>
            </button>
          </li>
        ))}
      </ul>
    </div>
  )
}

/**
 * The row for a typed `net/…`: GET /lookup's one option, which opens the
 * chat (POST /conversations {target}) when tapped. In a group it explains
 * instead: bridged people only ever have their own chat.
 */
export function BridgedTarget({ q, group, onOpened, onSettings }: { q: string; group?: boolean; onOpened: (id: string) => void; onSettings: () => void }) {
  useStore()
  const target = bridgedTarget(q)
  const p = parseBridged(q)
  // Someone else's bridge brings them into a chat we share: mine can't reach them (§12.8).
  const guest = guestAt(q, [...S.convs.values()].flatMap((c) => c.info.members), S.disc?.domain)
  const skip = !target || group || !!guest
  const [res, setRes] = useState<LookupResult | null>(null)
  const [busy, setBusy] = useState(false)
  const [failed, setFailed] = useState('')
  const [opening, setOpening] = useState(false)
  const [err, setErr] = useState<ReturnType<typeof openError> | null>(null)
  const [tries, setTries] = useState(0)

  useEffect(() => {
    setRes(null)
    setErr(null)
    setFailed('')
    if (skip) {
      setBusy(false)
      return
    }
    let live = true
    setBusy(true)
    const t = setTimeout(async () => {
      try {
        const r = await api<LookupResult>('GET', '/lookup', { query: { addr: target } })
        if (live) setRes(r)
      } catch (e) {
        if (live) setFailed(e instanceof ApiError && e.code === 'rate_limited' ? 'Too many lookups at once. Wait a moment, then type again.' : (e as Error).message)
      } finally {
        if (live) setBusy(false)
      }
    }, 350)
    return () => {
      live = false
      clearTimeout(t)
    }
  }, [target, skip, tries])

  if (!p) return null
  const l = label(p.net)
  if (guest)
    return (
      <p className="mt-2 rounded-xl bg-raised px-3 py-2.5 text-sm text-muted">
        {shownName(guest)} is on {l} through another server ({guest.addr.slice(guest.addr.lastIndexOf('@') + 1)}). You can talk in the chats you share, but not message or call them directly.
      </p>
    )
  if (group)
    return (
      <p className="mt-2 rounded-xl bg-raised px-3 py-2.5 text-sm text-muted">
        People on {l} can’t be added to a group here. Open a direct chat with <span className="font-medium text-fg">{p.net}/…</span> instead: a {l} group or channel opens as its own chat.
      </p>
    )
  if (!target) {
    if (p.text) return <p className="mt-2 px-2 py-2 text-sm text-red-600 dark:text-red-400">That’s too long: at most 200 characters after the /.</p>
    // `matrix/` alone: the hint shows what to type; without such a bridge, say where to get one.
    if (!S.bridges || S.bridges.some((b) => b.net === p.net && !b.deleted)) return null
    return (
      <div className="mt-2 rounded-xl bg-raised px-3 py-2.5 text-sm">
        <p>You haven’t connected {l}. Add a {l} bridge first.</p>
        <button type="button" className="btn-secondary mt-2 min-h-9 text-sm" onClick={onSettings}>
          Open Settings › Bridges
        </button>
      </div>
    )
  }
  if (busy)
    return (
      <p className="mt-2 flex items-center gap-2 px-2 py-3 text-sm text-muted" aria-live="polite">
        <Spinner className="size-4" /> Checking your {l} bridge…
      </p>
    )
  if (failed || !res)
    return (
      <p className="mt-2 px-2 py-3 text-sm text-red-600 dark:text-red-400" role="alert">
        {failed || 'Couldn’t check that right now.'}
      </p>
    )
  const o = res.options.find((x) => x.trust === 'bridge') || res.options[0]
  if (!o) return <p className="mt-2 px-2 py-3 text-sm text-muted">There’s no way to reach {target} from here.</p>
  const row = bridgeRow(o, label)
  // Someone else's line: calls only (§10.11).
  const shared = row.available && !S.lines.some((l) => l.net === row.net && l.own) ? S.lines.find((l) => l.net === row.net) : undefined

  async function open() {
    setOpening(true)
    setErr(null)
    try {
      const e = await openBridged(row.addr)
      if (e) onOpened(e.info.id)
    } catch (e) {
      setErr(openError(e as ApiError, row.label))
    } finally {
      setOpening(false)
    }
  }

  return (
    <div className="mt-2" aria-live="polite">
      <button
        type="button"
        disabled={!row.available || opening}
        onClick={open}
        className="flex min-h-14 w-full items-center gap-3 rounded-xl border border-line px-2.5 py-2 text-left enabled:hover:bg-raised disabled:cursor-default"
      >
        <NetTile net={row.net} />
        <span className="min-w-0 flex-1">
          <span className="flex items-center gap-2">
            <span className="truncate text-sm font-semibold">{prettyPhone(numberOf(row.addr) || row.addr)}</span>
          </span>
          <span className={`block text-xs ${row.available ? 'text-muted' : 'text-fg'}`}>{shared ? `Calls only, from ${shared.label}` : row.line}</span>
          {row.available && (
            <span className="mt-1 flex flex-wrap items-center gap-1.5">
              <LevelChip level={row.level} />
              <span className="text-xs text-muted">{lockLine(row.level)}</span>
            </span>
          )}
        </span>
        {row.available && !opening && <span className="shrink-0 rounded-full bg-accent px-3 py-1.5 text-sm font-medium text-white">Open chat</span>}
      </button>
      {!row.available && row.settings && (
        <button type="button" className="btn-secondary mt-2 min-h-10 text-sm" onClick={onSettings}>
          Open Settings › Bridges
        </button>
      )}
      {opening && (
        <p className="mt-2 flex items-center gap-2 rounded-xl bg-raised px-3 py-2.5 text-sm" role="status">
          <Spinner className="size-4" />
          <span className="min-w-0 flex-1">{askingText(row.label)}</span>
          <span className="text-xs text-muted">up to 20 s</span>
        </p>
      )}
      {err && (
        <div role="alert" className="mt-2 rounded-xl bg-red-50 px-3 py-2.5 text-sm text-red-800 dark:bg-red-950 dark:text-red-100">
          <p>{err.message}</p>
          {(err.retry || err.settings) && (
            <div className="mt-2 flex flex-wrap gap-2">
              {err.retry && (
                <button type="button" className="btn-secondary min-h-9 text-sm" onClick={open}>
                  Try again
                </button>
              )}
              {err.settings && (
                <button type="button" className="btn-secondary min-h-9 text-sm" onClick={onSettings}>
                  Open Settings › Bridges
                </button>
              )}
            </div>
          )}
        </div>
      )}
      {!row.available && row.code === 'bridge.offline' && (
        <button type="button" className="btn-ghost mt-1 min-h-9 text-sm" onClick={() => setTries((n) => n + 1)}>
          Check again
        </button>
      )}
    </div>
  )
}

function lockLine(level: ConvLevel): string {
  if (level === 'compromised') return 'That company can read this chat.'
  if (level === 'middleman') return 'That company sees who talks, not what’s said.'
  return 'Its servers see this chat.'
}

// ---------------------------------------------------------------------------
// The token, once

/** A new bridge's token (or a component's secret), shown once, with the command that runs it. */
export function TokenOnce({ bridge, token, secret, onDone }: { bridge: BridgeObj; token?: string; secret?: string; onDone: () => void }) {
  const apiBase = getSession()?.api || S.disc?.api || 'https://…/v1'
  const value = token || secret || ''
  const cmd = token ? runCommand(bridge.net, apiBase, token) : ''
  const box = useRef<HTMLDivElement>(null)
  useEffect(() => {
    box.current?.scrollIntoView({ block: 'nearest' })
    box.current?.focus({ preventScroll: true })
  }, [])
  return (
    <div ref={box} tabIndex={-1} data-once className="my-3 rounded-xl border border-accent bg-accent-soft p-3 text-sm outline-none" role="status" aria-label="New bridge token">
      <p className="font-medium">
        {token ? 'The token' : 'The secret'} for {bridge.name} ({bridge.user}). It is shown once: copy it now.
      </p>
      <code className="mt-2 block break-all rounded-lg bg-bg px-2 py-1.5 font-mono text-xs">{value}</code>
      <button type="button" className="btn-secondary mt-2 min-h-10 text-sm" onClick={() => copyText(value)}>
        Copy {token ? 'token' : 'secret'}
      </button>
      {cmd && (
        <>
          <p className="mt-3 font-medium">Run the bridge with it</p>
          <code className="mt-1.5 block break-all rounded-lg bg-bg px-2 py-1.5 font-mono text-xs">{cmd}</code>
          {configNote(bridge.net, apiBase) && <p className="mt-1.5 text-xs">{configNote(bridge.net, apiBase)}</p>}
          <p className="mt-1 text-xs text-muted">The setup steps (and what the … stand for) are in {readmeFor(bridge.net)}.</p>
          <button type="button" className="btn-secondary mt-2 min-h-10 text-sm" onClick={() => copyText(cmd)}>
            Copy command
          </button>
        </>
      )}
      {bridge.component && <p className="mt-2 text-xs text-muted">XMPP component domain: {bridge.component.domain}</p>}
      <div className="mt-3 flex justify-end">
        <button type="button" className="btn-primary min-h-10 text-sm" onClick={onDone}>
          I’ve copied it
        </button>
      </div>
    </div>
  )
}

// ---------------------------------------------------------------------------
// Adding a bridge (mine, or an admin's for someone)

/** How the bundled list classes each host, as the server will (§5.4). */
function classify(hosts: string[]): ReachedHost[] {
  return hosts.map((host) => {
    const e = match(host.replace(/^\*\./, ''))
    if (!e) return { host }
    return { host, category: e.category, action: e.action, level: levelOf(e.category) }
  })
}

type Choice = 'matrix' | 'discord' | 'whatsapp' | 'tel' | 'other'

/** Add bridge: pick a network, a name and the hosts it connects to. With `owner`, an admin sets one up for that person. */
export function BridgeForm({ admin, onDone, onCancel }: { admin?: boolean; onDone: (out: BridgeCreated) => void; onCancel: () => void }) {
  useStore()
  const [choice, setChoice] = useState<Choice>('matrix')
  const [net, setNet] = useState('')
  const [name, setName] = useState('Matrix')
  // Start on the first network I have no bridge for.
  useEffect(() => {
    if (admin) return
    const first = (['matrix', 'discord', 'whatsapp', 'tel', 'other'] as const).find((c) => c === 'other' || !(S.bridges || []).some((b) => b.net === c && !b.deleted))
    if (first && first !== 'matrix') pick(first)
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [])
  const [homeserver, setHomeserver] = useState('')
  const [provider, setProvider] = useState('')
  const [hosts, setHosts] = useState('')
  const [federated, setFederated] = useState(false)
  const [owner, setOwner] = useState('')
  const [people, setPeople] = useState<AdminUser[] | null>(null)
  const [approve, setApprove] = useState(true)
  const [busy, setBusy] = useState(false)

  useEffect(() => {
    if (!admin) return
    api<AdminUser[]>('GET', '/admin/users')
      .then((l) => setPeople((l || []).filter((u) => !u.disabled && (!u.kind || u.kind === 'person'))))
      .catch(showError)
  }, [admin])

  function pick(c: Choice) {
    setChoice(c)
    const p = c === 'other' ? undefined : presetOf(c)
    setName(p?.name || '')
    setHosts(p && !p.askHomeserver ? p.reaches.join(', ') : '')
    setFederated(p?.federated ?? false)
  }

  const code = choice === 'other' ? net.trim().toLowerCase() : choice
  const preset = presetOf(code)
  const reachList = preset?.askHomeserver ? [homeserverHost(homeserver)].filter(Boolean) : hostsOf(hosts)
  const fed = preset ? preset.federated : federated
  const classified = classify(reachList)
  const refusedList = refusedHosts(classified)
  const level = bridgeLevel({ net: code, federated: fed, reaches: classified })
  const mine = (S.bridges || []).filter((b) => !b.deleted)
  const taken = !admin && mine.some((b) => b.net === code)
  const reachOk = admin || !S.me?.reach || S.me.reach === 'open'
  const valid = NET_RE.test(code) && name.trim() !== '' && !taken && reachOk && (!preset?.askHomeserver || reachList.length > 0) && (!admin || owner !== '')

  async function submit(e: FormEvent) {
    e.preventDefault()
    const allow = admin ? true : !!S.me?.admin && approve && refusedList.length > 0
    if (refusedList.length && (admin || allow)) {
      const ok = await confirmAction({
        title: `Approve a bridge to ${refusedList.map((r) => r.host).join(', ')}?`,
        body: `${refusedList.length === 1 ? 'That host is' : 'Those hosts are'} on the list Chat refuses. Bridges are the one exception, once an admin approves them. Its chats start as “${LEVEL_TEXT[level].label}”.`,
        action: 'Approve and add',
        danger: true,
      })
      if (!ok) return
    }
    setBusy(true)
    try {
      const body: Record<string, unknown> = { net: code, name: name.trim(), federated: fed, reaches: reachList }
      if (code === TEL && (admin || S.me?.admin)) body.allow_calls = true
      if (admin) body.owner = owner
      else if (allow) body.allow_refused = true
      const out = await api<BridgeCreated>('POST', admin ? '/admin/bridges' : '/me/bridges', { body })
      toast(out.bridge.needs_approval ? `${out.bridge.name} is added. It works once an admin approves it.` : `${out.bridge.name} is added.`, 'info')
      onDone(out)
    } catch (err) {
      if (err instanceof ApiError && err.code === 'conflict.username') showError(new Error(admin ? `${owner} already has a ${label(code)} bridge.` : `You already have a ${label(code)} bridge.`))
      else showError(err)
    } finally {
      setBusy(false)
    }
  }

  return (
    <form onSubmit={submit} className="mb-4 space-y-3 rounded-xl border border-line p-3" aria-label={admin ? 'Set up a bridge for someone' : 'Add a bridge'}>
      {admin && (
        <label className="block text-sm">
          <span className="label">For</span>
          <select className="field" value={owner} onChange={(e) => setOwner(e.target.value)} disabled={!people}>
            <option value="">Choose a person…</option>
            {(people || []).map((u) => (
              <option key={u.id} value={u.addr} disabled={u.reach !== undefined && u.reach !== 'open'}>
                {u.display_name} (@{u.addr}){u.reach !== undefined && u.reach !== 'open' ? ': reach too low' : ''}
              </option>
            ))}
          </select>
        </label>
      )}
      <fieldset>
        <legend className="label">Network</legend>
        <div role="radiogroup" className="grid grid-cols-2 gap-1.5 sm:grid-cols-3">
          {(['matrix', 'discord', 'whatsapp', 'tel', 'other'] as const).map((c) => {
            const has = !admin && c !== 'other' && mine.some((b) => b.net === c)
            return (
              <button
                key={c}
                type="button"
                role="radio"
                aria-checked={choice === c}
                onClick={() => pick(c)}
                disabled={has}
                className={`flex min-h-12 disabled:cursor-not-allowed disabled:opacity-60 items-center gap-2 rounded-xl border px-2.5 text-left text-sm ${choice === c ? 'border-accent bg-accent-soft font-medium' : 'border-line hover:bg-raised'}`}
              >
                <NetGlyph glyph={c === 'other' ? 'generic' : glyphFor(c)} className="size-4 shrink-0" />
                <span className="min-w-0">
                  <span className="block truncate">{c === 'other' ? 'Other' : label(c)}</span>
                  {has && <span className="block text-xs font-normal text-muted">Added</span>}
                </span>
              </button>
            )
          })}
        </div>
      </fieldset>
      <div className="grid gap-3 sm:grid-cols-2">
        {choice === 'other' && (
          <label className="block text-sm">
            <span className="label">Network code</span>
            <input className="field" value={net} onChange={(e) => setNet(e.target.value.toLowerCase())} placeholder="signal" aria-describedby="net-code-hint" autoCapitalize="none" spellCheck={false} />
            <span id="net-code-hint" className="mt-1 block text-xs text-muted">
              What people type before the <span className="font-medium">/</span>: lowercase letters, digits and dashes.
            </span>
          </label>
        )}
        <label className="block text-sm">
          <span className="label">Name</span>
          <input className="field" value={name} onChange={(e) => setName(e.target.value)} placeholder="Signal" maxLength={64} />
        </label>
        {preset?.askHomeserver ? (
          <label className="block text-sm">
            <span className="label">Your homeserver</span>
            <input className="field" value={homeserver} onChange={(e) => setHomeserver(e.target.value)} placeholder="matrix.example.org" autoCapitalize="none" spellCheck={false} />
            <span className="mt-1 block text-xs text-muted">Where your Matrix account lives. The bridge connects only there.</span>
          </label>
        ) : (
          <div className="contents">
          {preset?.askProvider && (
            <label className="block text-sm">
              <span className="label">Who holds your number</span>
              <select className="field" value={provider} onChange={(e) => (setProvider(e.target.value), setHosts(PHONE_PROVIDERS.find((x) => x.name === e.target.value)?.hosts.join(', ') || ''))}>
                <option value="">Choose…</option>
                {PHONE_PROVIDERS.map((x) => (
                  <option key={x.name}>{x.name}</option>
                ))}
              </select>
              <span className="mt-1 block text-xs text-muted">They and the phone network can hear these calls and read these texts.</span>
            </label>
          )}
          <label className="block text-sm sm:col-span-2">
            <span className="label">Hosts it connects to</span>
            <textarea className="field min-h-20 py-2" rows={2} value={hosts} onChange={(e) => setHosts(e.target.value)} placeholder="signal.example.org" autoCapitalize="none" spellCheck={false} />
            <span className="mt-1 block text-xs text-muted">The bridge runs on its own, so Chat can’t check this list: it is your statement. It sets the lock of its chats.</span>
          </label>
          </div>
        )}
        {choice === 'other' && (
          <label className="flex items-center gap-2 text-sm sm:col-span-2">
            <input type="checkbox" checked={federated} onChange={(e) => setFederated(e.target.checked)} className="size-4 accent-[var(--c-accent)]" />
            Federated: each person chooses their server (like Matrix or XMPP)
          </label>
        )}
      </div>
      {code && NET_RE.test(code) && (
        <div className="flex flex-wrap items-center gap-2 text-sm">
          <span className="text-muted">Its chats start as</span>
          <LevelChip level={level} />
          {fed && <span className="text-xs text-muted">until a chat says it is end-to-end encrypted</span>}
        </div>
      )}
      {refusedList.length > 0 && (
        <div className="rounded-xl bg-[#fde3bf] px-3 py-2.5 text-sm text-[#5c2900] dark:bg-[#f59e0b]/20 dark:text-[#fdb05a]">
          <p>
            Chat refuses {refusedList.map((r) => r.host).join(', ')}: {refusedList.length === 1 ? 'its company sees' : 'their company sees'} what passes through. A bridge may still connect to{' '}
            {refusedList.length === 1 ? 'it' : 'them'}, but only once an admin approves it.
          </p>
          {!admin && S.me?.admin && (
            <label className="mt-2 flex items-center gap-2">
              <input type="checkbox" checked={approve} onChange={(e) => setApprove(e.target.checked)} className="size-4 accent-[var(--c-accent)]" />
              Approve it now (you’re an admin)
            </label>
          )}
        </div>
      )}
      {taken && <p className="text-sm text-red-600 dark:text-red-400">You already have a {label(code)} bridge. Delete it first to set up another.</p>}
      {!reachOk && <p className="text-sm text-red-600 dark:text-red-400">Your account can’t reach other networks, so it can’t have a bridge. Ask an admin.</p>}
      <div className="flex justify-end gap-2">
        <button type="button" className="btn-secondary" onClick={onCancel}>
          Cancel
        </button>
        <button type="submit" className="btn-primary" disabled={busy || !valid}>
          {busy && <Spinner className="size-4" />} {admin ? 'Set up bridge' : 'Add bridge'}
        </button>
      </div>
    </form>
  )
}

// ---------------------------------------------------------------------------
// Settings › Bridges

/** The hosts a bridge reaches, the refused ones marked. */
export function Hosts({ reaches }: { reaches: ReachedHost[] }) {
  if (!reaches.length) return <span className="text-xs text-muted">Reaches nothing else</span>
  return (
    <span className="flex flex-wrap gap-1">
      {reaches.map((r) => (
        <span
          key={r.host}
          className={`rounded-full px-2 py-0.5 text-xs ${r.action === 'refuse' || r.level === 'compromised' ? 'bg-red-100 text-red-800 dark:bg-red-950 dark:text-red-200' : r.level === 'middleman' ? 'bg-amber-100 text-amber-900 dark:bg-amber-950 dark:text-amber-200' : 'bg-raised text-muted'}`}
        >
          {r.host}
        </span>
      ))}
    </span>
  )
}

/** My bridges, one per network: their state and lock, and what I can do with them. */
/**
 * Is the bridge program running? Live from my presence of its user (online
 * while it's connected, §6.12), else what GET /me/bridges said.
 */
function bridgeRunning(b: BridgeObj): boolean {
  const p = S.presence.loaded ? presenceFor({ addr: b.user }) : null
  if (p) return p.state !== 'offline'
  return !!b.connected
}

/** Running / Not running: a hollow or filled dot plus words, never a lock colour. */
function RunningBadge({ running }: { running: boolean }) {
  return (
    <span className="inline-flex h-6 shrink-0 items-center gap-1.5 rounded-full bg-raised px-2 text-xs font-medium">
      <span aria-hidden="true" className={`size-2 rounded-full ${running ? 'bg-pres-online' : 'border-[1.5px] border-pres-offline'}`} />
      <span className={running ? 'text-fg' : 'text-muted'}>{bridgeRunningText(running)}</span>
    </span>
  )
}

/** "People on Discord": who I have direct chats with through this bridge. Each opens the chat. */
function BridgePeopleList({ b, onOpenChat }: { b: BridgeObj; onOpenChat?: (id: string) => void }) {
  const people = bridgePeople(
    [...S.convs.values()].map((e) => e.info),
    b,
  )
  const title = `People on ${label(b.net)}`
  return (
    <div className="mt-3">
      <h4 className="mb-1 text-xs font-medium text-muted">{title}</h4>
      {people.length === 0 ? (
        <p className="text-xs text-muted">No one yet. Type {b.net}/… in New chat to start a chat.</p>
      ) : (
        <ul aria-label={title} className="-mx-1 space-y-0.5">
          {people.map((p) => (
            <li key={p.addr}>
              <button
                type="button"
                onClick={() => onOpenChat?.(p.conv)}
                disabled={!onOpenChat}
                className="flex min-h-10 w-full items-center gap-2.5 rounded-lg px-1 text-left enabled:hover:bg-raised"
              >
                <MarkedAvatar name={p.name} seed={p.addr} url={p.avatar_url || avatarOf(p.addr)} size="sm" mark={null} ring={RING.panel} presence={presenceFor({ addr: p.addr, kind: 'bridged' })} />
                <span className="min-w-0 flex-1">
                  <span className="block truncate text-sm">
                    {p.name}
                    {presenceFor({ addr: p.addr, kind: 'bridged' }) && <span className="sr-only">, {stateText(presenceFor({ addr: p.addr, kind: 'bridged' })!).toLowerCase()}</span>}
                  </span>
                  <span className="block truncate text-xs text-muted">{p.remote}</span>
                </span>
                <Icon name="chevronRight" className="size-4 shrink-0 text-muted" />
              </button>
            </li>
          ))}
        </ul>
      )}
    </div>
  )
}

// ---------------------------------------------------------------------------
// Built-in bridges (§10.10): the server runs them; the person signs in here.

/** GET /me/bridges/builtin: one card per network the server builds in. Nothing on a server without any. */
function BuiltinBridges({ onOpenChat }: { onOpenChat?: (id: string) => void }) {
  useStore()
  const [offers, setOffers] = useState<BuiltinOffer[] | null>(null)
  const load = async () => {
    try {
      setOffers((await api<BuiltinOffer[]>('GET', '/me/bridges/builtin')) || [])
    } catch {
      // An older server has none (404): say nothing.
      setOffers([])
    }
  }
  useEffect(() => {
    void load()
  }, [])
  // Keep the cards in step with GET /me/bridges (deleted elsewhere, state changes).
  const sig = (S.bridges || [])
    .filter(isBuiltin)
    .map((b) => `${b.id}:${b.builtin?.state}:${b.builtin?.device}:${b.needs_approval}:${b.deleted}`)
    .join(',')
  useEffect(() => {
    if (offers) void load()
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [sig])
  if (!offers?.length) return null
  const refresh = async () => {
    await Promise.all([load(), loadMyBridges()])
  }
  return (
    <div className="space-y-3">
      {offers.map((o) => (
        <BuiltinCard key={o.net} offer={o} onChanged={refresh} onOpenChat={onOpenChat} />
      ))}
    </div>
  )
}

const TONE: Record<BuiltinTone, string> = {
  ok: 'bg-raised text-fg',
  busy: 'bg-raised text-fg',
  wait: 'bg-[#fde3bf] text-[#8a3c00] dark:bg-[#f59e0b]/20 dark:text-[#fdb05a]',
  off: 'bg-raised text-muted',
  bad: 'bg-red-100 text-red-800 dark:bg-red-950 dark:text-red-200',
}

/** Connected / Logged out / …: a dot (filled only while connected) and words. */
function BuiltinBadge({ state }: { state: NonNullable<BridgeObj['builtin']>['state'] }) {
  const b = builtinBadge(state)
  return (
    <span className={`inline-flex h-6 shrink-0 items-center gap-1.5 rounded-full px-2 text-xs font-medium ${TONE[b.tone]}`}>
      {b.tone === 'busy' ? (
        <Spinner className="size-3" />
      ) : (
        <span aria-hidden="true" className={`size-2 rounded-full ${b.tone === 'ok' ? 'bg-pres-online' : 'border-[1.5px] border-current'}`} />
      )}
      {b.text}
    </span>
  )
}

/** One built-in network: set it up, or the bridge's account and state with what I can do. */
function BuiltinCard({ offer, onChanged, onOpenChat }: { offer: BuiltinOffer; onChanged: () => Promise<void>; onOpenChat?: (id: string) => void }) {
  const [editing, setEditing] = useState(false)
  const [flash, setFlash] = useState<{ text: string; tone: 'warn' | 'info' } | null>(null)
  const [busy, setBusy] = useState('')
  const b = offer.bridge && !offer.bridge.deleted ? offer.bridge : null
  const st = b?.builtin
  const l = offer.name || label(offer.net)
  const showForm = offer.available && (!b || (editing && !!st && canLogIn(st.state) && !b.needs_approval))

  async function run(what: string, fn: () => Promise<void>) {
    setBusy(what)
    try {
      await fn()
      await onChanged()
    } catch (err) {
      showError(err)
    } finally {
      setBusy('')
    }
  }
  const logout = () =>
    run('logout', async () => {
      if (
        !(await confirmAction({
          title: `Log out of ${l}?`,
          body: `The bridge signs its ${l} session out and forgets its encryption keys. Your chats stay here; nothing new arrives until you log in again.`,
          action: 'Log out',
          danger: true,
        }))
      )
        return
      await api<{ bridge: BridgeObj }>('POST', `/me/bridges/${enc(b!.id)}/logout`)
      setFlash(null)
      toast(`Logged out of ${l}.`, 'info')
    })
  const remove = () =>
    run('delete', async () => {
      if (
        !(await confirmAction({
          title: `Delete your ${l} bridge?`,
          body: `It logs out of ${l} and forgets everything it kept, keys included. People from ${l} leave your chats with them; messages already sent stay. You can connect again later.`,
          action: 'Delete bridge',
          danger: true,
        }))
      )
        return
      await api('DELETE', `/me/bridges/${enc(b!.id)}`)
      setFlash(null)
      setEditing(false)
      toast(`Your ${l} bridge was deleted.`, 'info')
    })

  const ver = st ? verifiedText(st, l) : null
  return (
    <section className="rounded-xl border border-line px-3 py-3" aria-label={`${l} (built in)`}>
      <div className="flex items-center gap-3">
        <NetTile net={offer.net} />
        <span className="min-w-0 flex-1">
          <span className="block truncate text-sm font-medium">{l} (built in)</span>
          <span className="block truncate text-xs text-muted">{st?.account || 'Runs on this server: nothing to install.'}</span>
        </span>
        {st && <BuiltinBadge state={b!.needs_approval ? 'pending' : st.state} />}
      </div>

      {!offer.available && !b && <p className="mt-2.5 rounded-lg bg-raised px-3 py-2 text-sm text-muted">{S.me?.admin ? `The built-in ${l} bridge isn’t on for you. Turn it on in Server administration › Bridges and bots.` : sentence(offer.why) || `An admin hasn’t turned on the built-in ${l} bridge for you.`}</p>}

      {b && st && (
        <>
          <p className="mt-2.5 text-sm">{b.needs_approval ? approvalText(b, l) : builtinStateText(st, l)}</p>
          {!offer.available && offer.why && st.state !== 'off' && <p className="mt-1 text-xs text-muted">{sentence(offer.why)}</p>}
          {b.needs_approval && S.me?.admin && <p className="mt-1 text-xs text-muted">You’re an admin: approve it in Administration › Bridges.</p>}
          {ver && (
            <p className={`mt-2 flex items-start gap-1.5 text-xs ${ver.verified ? 'text-fg' : 'text-[#8a3c00] dark:text-[#fdb05a]'}`}>
              <Icon name={ver.verified ? 'check' : 'alert'} className="mt-px size-3.5 shrink-0" />
              <span>{ver.text}</span>
            </p>
          )}
          {flash && (
            <p role="status" className={`mt-2 rounded-lg px-3 py-2 text-xs ${flash.tone === 'warn' ? 'bg-[#fde3bf] text-[#5c2900] dark:bg-[#f59e0b]/20 dark:text-[#fdb05a]' : 'bg-raised'}`}>
              {flash.text}
            </p>
          )}
          <div className="mt-2 flex flex-wrap items-center gap-2">
            <LevelChip level={bridgeLevel(b)} />
            <Hosts reaches={b.reaches || []} />
          </div>
          {st.state === 'running' && <BridgePeopleList b={b} onOpenChat={onOpenChat} />}
        </>
      )}

      {showForm && (
        <BuiltinLoginForm
          offer={offer}
          bridge={b}
          onCreated={() => setEditing(true)}
          onCancel={b ? () => setEditing(false) : undefined}
          onDone={async (out) => {
            setEditing(false)
            setFlash(out.message ? { text: out.message, tone: out.warn ? 'warn' : 'info' } : null)
            await onChanged()
          }}
        />
      )}

      {b && st && !showForm && (
        <div className="mt-3 flex flex-wrap gap-2">
          {busy ? (
            <Spinner className="size-4" />
          ) : (
            <>
              {offer.available && canLogIn(st.state) && !b.needs_approval && (
                <button type="button" className={`min-h-10 text-sm ${signedIn(st) ? 'btn-secondary' : 'btn-primary'}`} onClick={() => setEditing(true)}>
                  {signedIn(st) ? 'Log in again' : 'Log in'}
                </button>
              )}
              {signedIn(st) && (
                <button type="button" className="btn-secondary min-h-10 text-sm" onClick={logout}>
                  Log out
                </button>
              )}
              <button type="button" className="btn-secondary min-h-10 text-sm text-red-600 dark:text-red-400" onClick={remove}>
                Delete
              </button>
            </>
          )}
        </div>
      )}
    </section>
  )
}

/** The hosts an account reaches that Chat refuses outright (it would see everything): checked before sending. */
function blockedHosts(hosts: string[]): string[] {
  return hosts.filter((h) => {
    const e = match(h)
    return !!e && e.action === 'refuse' && levelOf(e.category) === 'compromised'
  })
}

/**
 * Connect (create, then log in) or log in again. The password and recovery
 * key leave this form's state as soon as it is sent: the server uses them
 * for that one request and keeps neither.
 */
function BuiltinLoginForm({
  offer,
  bridge,
  onCreated,
  onDone,
  onCancel,
}: {
  offer: BuiltinOffer
  bridge: BridgeObj | null
  onCreated: () => void
  onDone: (out: { message?: string; warn?: boolean }) => Promise<void>
  onCancel?: () => void
}) {
  const l = offer.name || label(offer.net)
  const [account, setAccount] = useState('')
  const [homeserver, setHomeserver] = useState('')
  const [advanced, setAdvanced] = useState(false)
  const [password, setPassword] = useState('')
  const [recovery, setRecovery] = useState('')
  const [phase, setPhase] = useState<'' | 'create' | 'login'>('')
  const [error, setError] = useState('')
  // The bridge this form created, when its login then failed: the next try only logs in.
  const [made, setMade] = useState<BridgeObj | null>(null)
  const target = bridge || made
  const id = target?.builtin?.account || matrixId(account)
  const hsProblem = homeserverProblem(homeserver)
  const ids = `bi-${offer.net}`
  // A refused host (matrix.org) is allowed once an admin approves (§10.1): say so before they type a
  // password for nothing. An admin approves their own by setting it up, after confirming.
  const refusedNow = target ? [] : accountHosts(id, homeserver).filter((h) => match(h)?.action === 'refuse' && !blockedHosts([h]).length)
  const waits = refusedNow.length > 0 && !S.me?.admin
  const valid = !!id && (!!password || waits) && !hsProblem && !phase

  async function submit(e: FormEvent) {
    e.preventDefault()
    if (!valid) return
    const blocked = blockedHosts(accountHosts(id, homeserver))
    if (blocked.length) {
      setError(`${blocked.join(', ')} ${blocked.length === 1 ? 'is' : 'are'} on Chat’s refused list: a bridge there would show that company everything. Use an account on another ${l} server.`)
      return
    }
    const approve = refusedNow.length > 0 && !!S.me?.admin
    if (
      approve &&
      !(await confirmAction({
        title: `Approve a bridge to ${refusedNow.join(', ')}?`,
        body: `${refusedNow.length === 1 ? 'That host is' : 'Those hosts are'} on the list Chat refuses. Bridges are the one exception, once an admin approves them; you’re an admin, so setting it up approves it.`,
        action: 'Approve and connect',
        danger: true,
      }))
    )
      return
    // Out of state at once: the password lives only in this request.
    const pw = password
    const rk = recovery.trim()
    setPassword('')
    setRecovery('')
    setError('')
    const hs = homeserver.trim()
    let b = target
    try {
      if (!b) {
        setPhase('create')
        const out = await api<BridgeCreated>('POST', '/me/bridges', { body: { builtin: offer.net, account: id, ...(hs ? { homeserver: hs } : {}), ...(approve ? { allow_refused: true } : {}) } })
        b = out.bridge
        setMade(b)
        onCreated()
        if (b.needs_approval) {
          // The card says why; logging in waits for the admin.
          toast(`Your ${l} bridge is set up. An admin must approve it before you can log in.`, 'info')
          await onDone({})
          return
        }
      }
      setPhase('login')
      const out = await api<BuiltinLogin>('POST', `/me/bridges/${enc(b.id)}/login`, { body: { password: pw, ...(hs ? { homeserver: hs } : {}), ...(rk ? { recovery: rk } : {}) } })
      toast(`Connected to ${l}.`, 'info')
      await onDone(out.warning ? { message: sentence(out.warning), warn: true } : {})
    } catch (err) {
      setError(loginErrorText(err instanceof ApiError ? err : { code: 'network', message: (err as Error).message }, l))
    } finally {
      setPhase('')
    }
  }

  return (
    <form onSubmit={submit} className="mt-3 space-y-3 border-t border-line pt-3" aria-label={target ? `Log in to ${l}` : `Connect ${l}`} autoComplete="off">
      {target ? (
        <p className="text-sm">
          Log in as <span className="font-medium">{id}</span>
          {bridge?.builtin?.device ? ': this replaces the bridge’s current session.' : '.'}
        </p>
      ) : (
        <label className="block text-sm">
          <span className="label">{l} ID</span>
          <input
            className="field"
            value={account}
            onChange={(e) => setAccount(e.target.value)}
            placeholder="@alice:example.org"
            autoCapitalize="none"
            autoComplete="off"
            spellCheck={false}
            aria-describedby={`${ids}-id`}
            aria-invalid={account.trim() !== '' && !matrixId(account)}
          />
          <span id={`${ids}-id`} className="mt-1 block text-xs text-muted">
            {account.trim() && !matrixId(account) ? 'A Matrix ID looks like @name:server.' : 'Your own account, on your Matrix server.'}
          </span>
        </label>
      )}
      {refusedNow.length > 0 && (
        <p className="rounded-lg bg-[#fde3bf] px-3 py-2 text-xs text-[#5c2900] dark:bg-[#f59e0b]/20 dark:text-[#fdb05a]">
          {refusedNow.join(', ')} {refusedNow.length === 1 ? 'is' : 'are'} on the list Chat refuses: that company sees who you talk to.{' '}
          {waits ? 'You can set the bridge up now and log in once an admin approves it.' : 'You’re an admin: connecting approves it.'}
        </p>
      )}
      <div>
        <button type="button" className="btn-ghost -ml-2 min-h-9 text-sm" aria-expanded={advanced} onClick={() => setAdvanced((a) => !a)}>
          <Icon name={advanced ? 'chevronDown' : 'chevronRight'} className="size-4" /> Homeserver address (optional)
        </button>
        {advanced && (
          <label className="mt-1 block text-sm">
            <span className="sr-only">Homeserver address</span>
            <input className="field" value={homeserver} onChange={(e) => setHomeserver(e.target.value)} placeholder="https://matrix.example.org" autoCapitalize="none" spellCheck={false} inputMode="url" aria-describedby={`${ids}-hs`} />
            <span id={`${ids}-hs`} className={`mt-1 block text-xs ${hsProblem ? 'text-red-600 dark:text-red-400' : 'text-muted'}`}>
              {hsProblem || 'Only if your server isn’t found from your ID. The bridge connects only there.'}
            </span>
          </label>
        )}
      </div>
      {!waits && (
        <>
          <label className="block text-sm">
            <span className="label">Password</span>
            <input className="field" type="password" value={password} onChange={(e) => setPassword(e.target.value)} autoComplete="off" aria-describedby={`${ids}-pw`} />
            <span id={`${ids}-pw`} className="mt-1 block text-xs text-muted">
              Used once, to sign this server in to {l} as a new session. It isn’t stored anywhere; Chat keeps only that session’s key, sealed on this server.
            </span>
          </label>
          <label className="block text-sm">
            <span className="label">Recovery key or passphrase (optional)</span>
            <input className="field" type="password" value={recovery} onChange={(e) => setRecovery(e.target.value)} autoComplete="off" spellCheck={false} aria-describedby={`${ids}-rk`} />
            <span id={`${ids}-rk`} className="mt-1 block text-xs text-muted">
              Verifies the session with your other {l} apps, so they share the keys to your encrypted chats. Also used once and not stored.
            </span>
          </label>
        </>
      )}
      {error && (
        <p role="alert" className="rounded-lg bg-red-50 px-3 py-2 text-sm text-red-800 dark:bg-red-950 dark:text-red-100">
          {error}
        </p>
      )}
      {phase && (
        <p role="status" className="flex items-center gap-2 text-sm text-muted">
          <Spinner className="size-4" /> {phase === 'create' ? `Setting up your ${l} bridge…` : `Logging in to ${l}… This can take a minute.`}
        </p>
      )}
      <div className="flex justify-end gap-2">
        {onCancel && (
          <button type="button" className="btn-secondary" onClick={onCancel} disabled={!!phase}>
            Cancel
          </button>
        )}
        <button type="submit" className="btn-primary" disabled={!valid}>
          {target ? 'Log in' : waits ? 'Set up and ask an admin' : 'Connect'}
        </button>
      </div>
    </form>
  )
}

export function MyBridges({ onOpenChat }: { onOpenChat?: (id: string) => void } = {}) {
  useStore()
  const [adding, setAdding] = useState(false)
  const [busy, setBusy] = useState('')
  const [fresh, setFresh] = useState<BridgeCreated | null>(null)
  useEffect(() => {
    void loadMyBridges()
  }, [])
  // Built-in bridges have their own card (BuiltinBridges); these are programs run with a token.
  const list = (S.bridges || []).filter((b) => !b.deleted && !isBuiltin(b))

  async function run(b: BridgeObj, fn: () => Promise<void>) {
    setBusy(b.id)
    try {
      await fn()
      await loadMyBridges()
    } catch (err) {
      showError(err)
    } finally {
      setBusy('')
    }
  }
  const toggle = (b: BridgeObj) =>
    run(b, async () => {
      if (!b.disabled && !(await confirmAction({ title: `Pause your ${b.name} bridge?`, body: 'Its token stops working until you resume it. Your chats stay; nothing reaches them meanwhile.', action: 'Pause', danger: true }))) return
      await api('PATCH', `/me/bridges/${enc(b.id)}`, { body: { disabled: !b.disabled } })
      toast(b.disabled ? `${b.name} is running again.` : `${b.name} is paused.`, 'info')
    })
  const rotate = (b: BridgeObj) =>
    run(b, async () => {
      if (!(await confirmAction({ title: `New token for ${b.name}?`, body: 'The old token stops working at once. Restart the bridge with the new one.', action: 'New token' }))) return
      const out = await api<BridgeCreated>('POST', `/me/bridges/${enc(b.id)}/token`)
      setFresh({ ...out, bridge: out.bridge || b })
    })
  const remove = (b: BridgeObj) =>
    run(b, async () => {
      if (
        !(await confirmAction({
          title: `Delete your ${b.name} bridge?`,
          body: `People from ${label(b.net)} leave your chats with them, and the bridge stops. Messages already sent stay. You can add a new ${label(b.net)} bridge later.`,
          action: 'Delete bridge',
          danger: true,
        }))
      )
        return
      await api('DELETE', `/me/bridges/${enc(b.id)}`)
      toast(`${b.name} was deleted.`, 'info')
    })

  return (
    <div>
      <p className="mb-3 text-sm text-muted">
        A bridge connects your own account on another network to Chat, and it acts only for you. Then type <span className="font-medium text-fg">matrix/…</span>,{' '}
        <span className="font-medium text-fg">discord/…</span> and so on in New chat.
      </p>
      <SharedLines />
      <BuiltinBridges onOpenChat={onOpenChat} />
      {fresh && <TokenOnce bridge={fresh.bridge} token={fresh.token} secret={fresh.secret} onDone={() => setFresh(null)} />}
      <h4 className="mb-1 mt-4 text-sm font-medium">Bridges you run yourself</h4>
      <p className="mb-2 text-xs text-muted">A program you run with its token, on this server’s machine or another one.</p>
      {!S.bridges ? (
        <div className="flex justify-center py-4 text-muted">
          <Spinner />
        </div>
      ) : list.length === 0 ? (
        !adding && <p className="mb-3 rounded-xl bg-raised px-3 py-3 text-sm text-muted">None yet.</p>
      ) : (
        <ul className="mb-3 divide-y divide-line rounded-xl border border-line">
          {list.map((b) => {
            const st = bridgeStatus(b)
            const lvl = bridgeLevel(b)
            const ref = refusedHosts(b.reaches)
            return (
              <li key={b.id} className="px-3 py-3" aria-label={`${b.name} bridge`}>
                <div className="flex items-center gap-3">
                  <NetTile net={b.net} />
                  <span className="min-w-0 flex-1">
                    <span className="block truncate text-sm font-medium">{b.name}</span>
                    <span className="block truncate text-xs text-muted">
                      {b.net}/… · {b.user}
                    </span>
                  </span>
                  {st === 'active' ? <RunningBadge running={bridgeRunning(b)} /> : <StatusBadge status={st} />}
                </div>
                <div className="mt-2 flex flex-wrap items-center gap-2">
                  <LevelChip level={lvl} />
                  <Hosts reaches={b.reaches || []} />
                </div>
                {st === 'approval' && (
                  <p className="mt-2 text-xs text-muted">
                    It connects to {ref.map((r) => r.host).join(', ') || 'a refused host'}, which Chat refuses: an admin must approve it before it works.
                  </p>
                )}
                {b.note && <p className="mt-2 text-xs text-muted">{b.note}</p>}
                {st === 'active' && !bridgeRunning(b) && <p className="mt-2 text-xs text-muted">The bridge program isn’t connected. Start it with its token; messages wait until it is.</p>}
                {st === 'active' && <LinePeople b={b} onChanged={loadMyBridges} />}
                <BridgePeopleList b={b} onOpenChat={onOpenChat} />
                <div className="mt-2.5 flex flex-wrap gap-2">
                  {busy === b.id ? (
                    <Spinner className="size-4" />
                  ) : (
                    <>
                      <button type="button" className="btn-secondary min-h-10 text-sm" onClick={() => toggle(b)}>
                        {b.disabled ? 'Resume' : 'Pause'}
                      </button>
                      <button type="button" className="btn-secondary min-h-10 text-sm" onClick={() => rotate(b)}>
                        New token
                      </button>
                      <button type="button" className="btn-secondary min-h-10 text-sm text-red-600 dark:text-red-400" onClick={() => remove(b)}>
                        Delete
                      </button>
                    </>
                  )}
                </div>
              </li>
            )
          })}
        </ul>
      )}
      {adding ? (
        <BridgeForm
          onCancel={() => setAdding(false)}
          onDone={(out) => {
            setAdding(false)
            setFresh(out)
            void loadMyBridges()
          }}
        />
      ) : (
        <button type="button" className="btn-secondary" onClick={() => setAdding(true)}>
          <Icon name="plus" className="size-4" /> Connect another bridge…
        </button>
      )}
    </div>
  )
}
