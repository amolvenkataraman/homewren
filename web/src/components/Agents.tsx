// SPDX-License-Identifier: AGPL-3.0-or-later
//
// Agents.tsx: bridges and bots (spec §10, §11).
//   - confirmAgentAdd: the warning, with the lock it brings, before a bot or
//     a bridged person joins a conversation (§10.6, §11.3);
//   - AdminAgents: the admin's tab: the built-in bridges (each network off,
//     on for everyone or for chosen people; its worker; catching up), every
//     person's bridges (owner, approval of refused hosts, setting one up for
//     someone, pause, token, delete) and the bots.
// A person's own bridges are in Bridges.tsx (Settings › Bridges).
// Values from the server are rendered as React text only.

import { useEffect, useState, type FormEvent } from 'react'
import { api } from '../lib/api'
import { S } from '../lib/store'
import {
  MAX_CATCHUP_EVENTS,
  MAX_CATCHUP_HOURS,
  MODE_ABOUT,
  MODE_TEXT,
  builtinBadge,
  builtinStateText,
  canRestart,
  catchupText,
  hoursOf,
  isBuiltin,
  parseCount,
  parseHours,
  secondsOf,
  workerText,
} from '../lib/builtin'
import { peopleOnly } from '../lib/presence'
import { addWarning, botLevel } from '../lib/agents'
import { bridgeLevel, bridgeStatus, hostsOf, refusedHosts, STATUS_TEXT } from '../lib/bridges'
import { networkLabel } from '../lib/features'
import { LEVEL_TEXT } from '../lib/security'
import type { AdminUser, Bot, BridgeCreated, BridgeObj, BuiltinNet, User } from '../lib/types'
import { BridgeForm, Hosts, TokenOnce } from './Bridges'
import { LevelChip } from './ThirdParty'
import { LinePeople } from './Phone'
import { TEL } from '../lib/phone'
import { confirmAction, copyText, Icon, showError, Spinner, toast } from './ui'

const enc = encodeURIComponent

/** Ask before adding u, when u is a bot or from another network. */
export async function confirmAgentAdd(u: User): Promise<boolean> {
  const w = addWarning(u)
  if (!w) return true
  const lock = `${w.atLeast ? 'Lock: at least' : 'Lock:'} ${LEVEL_TEXT[w.level].label}.`
  return confirmAction({ title: w.title, body: [...w.lines, lock].join(' '), action: 'Add', danger: w.level === 'compromised' || w.level === 'middleman' })
}

function Badge({ children, tone = 'muted' }: { children: React.ReactNode; tone?: 'muted' | 'red' | 'accent' | 'amber' }) {
  const cls =
    tone === 'red'
      ? 'bg-red-100 text-red-800 dark:bg-red-950 dark:text-red-200'
      : tone === 'amber'
        ? 'bg-[#fde3bf] text-[#8a3c00] dark:bg-[#f59e0b]/20 dark:text-[#fdb05a]'
        : tone === 'accent'
          ? 'bg-accent-soft'
          : 'bg-raised text-muted'
  return <span className={`rounded-full px-2 py-0.5 text-xs font-medium ${cls}`}>{children}</span>
}

/** A bot's token, shown once, with a copy button. */
function BotTokenOnce({ what, token, onDone }: { what: string; token: string; onDone: () => void }) {
  return (
    <div data-once className="mb-3 rounded-xl border border-accent bg-accent-soft p-3 text-sm" role="status">
      <p className="font-medium">The token for {what}. It is shown once: copy it into the program’s configuration now.</p>
      <code className="mt-2 block break-all rounded-lg bg-bg px-2 py-1.5 font-mono text-xs">{token}</code>
      <div className="mt-2 flex gap-2">
        <button
          type="button"
          className="btn-secondary min-h-10 text-sm"
          onClick={() => copyText(token)}
        >
          Copy
        </button>
        <button type="button" className="btn-ghost min-h-10 text-sm" onClick={onDone}>
          Done
        </button>
      </div>
    </div>
  )
}

// ---------------------------------------------------------------------------
// The admin tab.

export function AdminAgents() {
  return (
    <div className="space-y-8">
      <BuiltinBridges />
      <Bridges />
      <Bots />
    </div>
  )
}

// ---------------------------------------------------------------------------
// Built-in bridges (§10.10): off until the admin turns a network on.

function BuiltinBridges() {
  const [list, setList] = useState<BuiltinNet[] | null>(null)
  const [people, setPeople] = useState<AdminUser[] | null>(null)
  const load = async () => {
    try {
      setList((await api<BuiltinNet[]>('GET', '/admin/bridges/builtin')) || [])
    } catch {
      // An older server builds none in.
      setList([])
    }
  }
  useEffect(() => {
    void load()
    api<AdminUser[]>('GET', '/admin/users')
      .then((l) => setPeople(peopleOnly(l || []).filter((u) => !u.disabled && (!u.kind || u.kind === 'person'))))
      .catch(() => setPeople([]))
  }, [])
  if (list && !list.length) return null
  return (
    <section>
      <h3 className="mb-1 text-sm font-semibold">Built-in bridges</h3>
      <p className="mb-3 text-xs text-muted">
        This server runs these itself, so nobody installs anything: each person connects their own account in Settings › Bridges, and it acts only for them. Off until you turn a network on.
      </p>
      {!list ? (
        <div className="flex justify-center py-6 text-muted">
          <Spinner />
        </div>
      ) : (
        <div className="space-y-3">
          {list.map((n) => (
            <BuiltinNetCard key={n.net} n={n} people={people} onSaved={(x) => setList((l) => (l || []).map((y) => (y.net === x.net ? x : y)))} />
          ))}
        </div>
      )}
    </section>
  )
}

function BuiltinNetCard({ n, people, onSaved }: { n: BuiltinNet; people: AdminUser[] | null; onSaved: (n: BuiltinNet) => void }) {
  const [mode, setMode] = useState(n.mode)
  const [chosen, setChosen] = useState<string[]>(n.people.map((p) => p.addr))
  const [hours, setHours] = useState(String(hoursOf(n.catchup_max_age)))
  const [events, setEvents] = useState(String(n.catchup_max_events))
  const [filter, setFilter] = useState('')
  const [busy, setBusy] = useState<'' | 'save' | 'restart'>('')
  // A fresh entry from the server (after saving or a restart) resets the form.
  useEffect(() => {
    setMode(n.mode)
    setChosen(n.people.map((p) => p.addr))
    setHours(String(hoursOf(n.catchup_max_age)))
    setEvents(String(n.catchup_max_events))
  }, [n])

  const h = parseHours(hours)
  const ev = parseCount(events, MAX_CATCHUP_EVENTS)
  const same = (a: string[], b: string[]) => a.length === b.length && a.every((x) => b.includes(x))
  const body: Record<string, unknown> = {}
  if (mode !== n.mode) body.mode = mode
  if (mode === 'chosen' && !same(chosen, n.people.map((p) => p.addr))) body.people = chosen
  // Hours are shown rounded: only a changed number is sent.
  if (h !== null && h !== hoursOf(n.catchup_max_age)) body.catchup_max_age = secondsOf(h)
  if (ev !== null && ev !== n.catchup_max_events) body.catchup_max_events = ev
  const dirty = Object.keys(body).length > 0
  const valid = h !== null && ev !== null
  const off = !!n.unavailable
  const ids = `bn-${n.net}`

  async function save(e: FormEvent) {
    e.preventDefault()
    if (!dirty || !valid) return
    if (body.mode === 'off' && n.bridges > 0) {
      const ok = await confirmAction({
        title: `Turn the built-in ${n.name} bridge off?`,
        body: `${n.bridges === 1 ? 'The one bridge' : `All ${n.bridges} bridges`} on it stop. Their accounts are kept, and they resume without a new login when you turn it back on.`,
        action: 'Turn off',
        danger: true,
      })
      if (!ok) return
    }
    setBusy('save')
    try {
      onSaved(await api<BuiltinNet>('PATCH', `/admin/bridges/builtin/${enc(n.net)}`, { body }))
      toast('Saved.', 'info')
    } catch (err) {
      showError(err)
    } finally {
      setBusy('')
    }
  }
  async function restart() {
    setBusy('restart')
    try {
      onSaved(await api<BuiltinNet>('POST', `/admin/bridges/builtin/${enc(n.net)}/restart`))
      toast(`The ${n.name} worker is restarting.`, 'info')
    } catch (err) {
      showError(err)
    } finally {
      setBusy('')
    }
  }

  const q = filter.trim().toLowerCase()
  const shown = (people || []).filter((u) => !q || u.addr.toLowerCase().includes(q) || (u.display_name || '').toLowerCase().includes(q))
  // People chosen earlier who aren't in the list now (disabled since): still shown, so they can be taken off.
  const extra = n.people.filter((p) => !(people || []).some((u) => u.addr === p.addr))
  const rows = [...extra, ...shown.map((u) => ({ addr: u.addr, display_name: u.display_name }))]

  return (
    <form onSubmit={save} className="rounded-xl border border-line px-3 py-3" aria-label={`Built-in ${n.name} bridge`}>
      <div className="flex flex-wrap items-center gap-2">
        <span className="font-medium">{n.name}</span>
        <span className="text-xs text-muted">
          {n.federated ? 'many servers' : 'one company'} · {n.bridges === 0 ? 'nobody has connected yet' : n.bridges === 1 ? '1 person connected' : `${n.bridges} people connected`}
        </span>
        {n.mode === 'off' ? <Badge>Off</Badge> : <Badge tone="accent">On</Badge>}
      </div>
      {n.about && <p className="mt-1 text-xs text-muted">{n.about}</p>}
      {off && <p className="mt-2 rounded-lg bg-raised px-3 py-2 text-sm">{n.unavailable}</p>}

      <fieldset className="mt-3" disabled={off}>
        <legend className="label">Who can connect</legend>
        <div role="radiogroup" aria-label="Who can connect" className="grid gap-1.5 sm:grid-cols-3">
          {(['off', 'everyone', 'chosen'] as const).map((m) => (
            <button
              key={m}
              type="button"
              role="radio"
              aria-checked={mode === m}
              onClick={() => setMode(m)}
              className={`min-h-11 rounded-xl border px-3 text-left text-sm disabled:opacity-60 ${mode === m ? 'border-accent bg-accent-soft font-medium' : 'border-line hover:bg-raised'}`}
            >
              {MODE_TEXT[m]}
            </button>
          ))}
        </div>
        <p className="mt-1.5 text-xs text-muted">{MODE_ABOUT[mode]}</p>
      </fieldset>

      {mode === 'chosen' && !off && (
        <fieldset className="mt-3">
          <legend className="label">People ({chosen.length} chosen)</legend>
          {(people || []).length > 8 && (
            <input className="field mb-2" value={filter} onChange={(e) => setFilter(e.target.value)} placeholder="Find someone" aria-label="Find someone" autoCapitalize="none" spellCheck={false} />
          )}
          {!people ? (
            <Spinner className="size-4" />
          ) : (
            <ul className="max-h-56 space-y-0.5 overflow-y-auto rounded-xl border border-line p-1" aria-label={`People who can connect ${n.name}`}>
              {rows.map((u) => (
                <li key={u.addr}>
                  <label className="flex min-h-10 cursor-pointer items-center gap-2.5 rounded-lg px-2 hover:bg-raised">
                    <input
                      type="checkbox"
                      className="size-4 accent-[var(--c-accent)]"
                      checked={chosen.includes(u.addr)}
                      onChange={(e) => setChosen((c) => (e.target.checked ? [...c, u.addr] : c.filter((x) => x !== u.addr)))}
                    />
                    <span className="min-w-0 flex-1 truncate text-sm">
                      {u.display_name || u.addr} <span className="text-xs text-muted">@{u.addr}</span>
                    </span>
                  </label>
                </li>
              ))}
              {!rows.length && <li className="px-2 py-2 text-sm text-muted">No one found.</li>}
            </ul>
          )}
        </fieldset>
      )}

      <fieldset className="mt-3" disabled={off}>
        <legend className="label">Catching up after a gap</legend>
        <div className="flex flex-wrap items-center gap-x-2 gap-y-2 text-sm">
          <label htmlFor={`${ids}-h`}>Catch up missed messages up to</label>
          <input id={`${ids}-h`} className="field w-20 text-right tabular-nums" inputMode="decimal" value={hours} onChange={(e) => setHours(e.target.value)} aria-invalid={h === null} aria-describedby={`${ids}-c`} />
          <span>hours back,</span>
        </div>
        <div className="mt-2 flex flex-wrap items-center gap-x-2 gap-y-2 text-sm">
          <label htmlFor={`${ids}-n`}>at most</label>
          <input id={`${ids}-n`} className="field w-24 text-right tabular-nums" inputMode="numeric" value={events} onChange={(e) => setEvents(e.target.value)} aria-invalid={ev === null} aria-describedby={`${ids}-c`} />
          <span>messages per chat</span>
        </div>
        <p id={`${ids}-c`} className={`mt-1.5 text-xs ${valid ? 'text-muted' : 'text-red-600 dark:text-red-400'}`}>
          {h === null
            ? `Hours: 0 to ${MAX_CATCHUP_HOURS} (0 turns catching up off).`
            : ev === null
              ? `Messages: a whole number from 0 to ${MAX_CATCHUP_EVENTS} (0 turns catching up off).`
              : catchupText(secondsOf(h), ev)}
        </p>
      </fieldset>

      <div className="mt-3 rounded-lg bg-raised px-3 py-2 text-sm">
        <div className="flex flex-wrap items-center justify-between gap-2">
          <span className="min-w-0">
            <span className="font-medium">Worker: </span>
            {workerText(n.worker)}
          </span>
          {canRestart(n.worker) && (
            <button type="button" className="btn-secondary min-h-9 text-sm" onClick={restart} disabled={!!busy}>
              {busy === 'restart' && <Spinner className="size-4" />} Restart
            </button>
          )}
        </div>
        {n.worker?.crypto && <p className="mt-0.5 text-xs text-muted">Encryption: {n.worker.crypto}</p>}
      </div>

      <div className="mt-3 flex justify-end">
        <button type="submit" className="btn-primary" disabled={!dirty || !valid || !!busy || off}>
          {busy === 'save' && <Spinner className="size-4" />} Save
        </button>
      </div>
    </form>
  )
}

function Bridges() {
  const [list, setList] = useState<BridgeObj[] | null>(null)
  const [busy, setBusy] = useState('')
  const [adding, setAdding] = useState(false)
  const [fresh, setFresh] = useState<BridgeCreated | null>(null)
  const load = async () => {
    try {
      setList((await api<BridgeObj[]>('GET', '/admin/bridges')) || [])
    } catch (err) {
      showError(err)
    }
  }
  useEffect(() => {
    void load()
  }, [])

  async function run(b: BridgeObj, fn: () => Promise<void>) {
    setBusy(b.id)
    try {
      await fn()
      await load()
    } catch (err) {
      showError(err)
    } finally {
      setBusy('')
    }
  }
  const whose = (b: BridgeObj) => (b.owner ? `@${b.owner}’s ${b.name}` : `the ${b.name}`)
  const approve = (b: BridgeObj) =>
    run(b, async () => {
      const on = !b.allow_refused
      const hosts = refusedHosts(b.reaches).map((r) => r.host)
      // The lock its chats get once approved: what it reaches decides.
      const lvl = LEVEL_TEXT[bridgeLevel(b)].label
      if (
        on &&
        !(await confirmAction({
          title: `Approve ${whose(b)} bridge?`,
          body: `It connects to ${hosts.join(', ') || 'a refused host'}, which Chat refuses. Bridges are the one exception, once you approve them. Its chats will be “${lvl}”, and everyone in them is told.`,
          action: 'Approve',
          danger: true,
        }))
      )
        return
      if (!on && !(await confirmAction({ title: `Withdraw approval for ${whose(b)} bridge?`, body: 'It pauses until an admin approves it again. Its chats stay.', action: 'Withdraw', danger: true }))) return
      await api('PATCH', `/admin/bridges/${enc(b.id)}`, { body: { allow_refused: on } })
      toast(on ? `${b.name} is approved.` : `${b.name} waits for approval again.`, 'info')
    })
  const toggle = (b: BridgeObj) =>
    run(b, async () => {
      if (!b.disabled && !(await confirmAction({ title: `Pause ${whose(b)} bridge?`, body: 'Its token stops working until you enable it again. Its portals stay.', action: 'Pause', danger: true }))) return
      await api('PATCH', `/admin/bridges/${enc(b.id)}`, { body: { disabled: !b.disabled } })
      toast(b.disabled ? `${b.name} is running again.` : `${b.name} is paused.`, 'info')
    })
  const calls = (b: BridgeObj) =>
    run(b, async () => {
      const on = !b.allow_calls
      if (
        !(await confirmAction({
          title: on ? `Let ${whose(b)} bridge carry calls?` : `Stop calls through ${whose(b)} bridge?`,
          body: on
            ? 'It can ring its owner and carry the calls they and the people you allow make. It can’t join calls between people here, or start one to the outside by itself.'
            : 'Calls in progress on it end. Its texts go on.',
          action: on ? 'Allow calls' : 'Stop calls',
          danger: !on,
        }))
      )
        return
      await api('PATCH', `/admin/bridges/${enc(b.id)}`, { body: { allow_calls: on } })
    })
  const rotate = (b: BridgeObj) =>
    run(b, async () => {
      if (!(await confirmAction({ title: `New token for ${whose(b)} bridge?`, body: 'The old token stops working at once. Its owner restarts the bridge with the new one.', action: 'New token' }))) return
      const out = await api<BridgeCreated>('POST', `/admin/bridges/${enc(b.id)}/token`)
      setFresh({ ...out, bridge: out.bridge || b })
    })
  const remove = (b: BridgeObj) =>
    run(b, async () => {
      if (!(await confirmAction({ title: `Delete ${whose(b)} bridge?`, body: `People from ${networkLabel(b.net)} leave its chats, and its own user leaves every conversation. Messages already sent stay.`, action: 'Delete bridge', danger: true })))
        return
      await api('DELETE', `/admin/bridges/${enc(b.id)}`)
      toast(`${b.name} was deleted.`, 'info')
    })

  return (
    <section>
      <div className="mb-3 flex items-center justify-between gap-2">
        <h3 className="text-sm font-semibold">Bridges</h3>
        <button type="button" className="btn-primary" onClick={() => setAdding((a) => !a)} aria-expanded={adding}>
          <Icon name="plus" className="size-4" /> Set up for someone
        </button>
      </div>
      <p className="mb-3 text-xs text-muted">
        Each bridge belongs to one person and acts only for them (people add their own in Settings › Bridges). A bridge that connects to a company Chat refuses waits for your approval.
      </p>
      {fresh && <TokenOnce bridge={fresh.bridge} token={fresh.token} secret={fresh.secret} onDone={() => setFresh(null)} />}
      {adding && (
        <BridgeForm
          admin
          onCancel={() => setAdding(false)}
          onDone={async (out) => {
            setAdding(false)
            setFresh(out)
            await load()
          }}
        />
      )}
      {!list ? (
        <div className="flex justify-center py-6 text-muted">
          <Spinner />
        </div>
      ) : list.length === 0 ? (
        <p className="text-sm text-muted">No bridges.</p>
      ) : (
        <ul className="divide-y divide-line rounded-xl border border-line">
          {list.map((b) => {
            const st = bridgeStatus(b)
            const refused = refusedHosts(b.reaches)
            return (
              <li key={b.id} className={`px-3 py-2.5 ${b.disabled || b.deleted ? 'opacity-70' : ''}`}>
                <div className="flex flex-wrap items-center gap-2">
                  <span className="font-medium">{b.name}</span>
                  <span className="text-xs text-muted">
                    {b.owner ? `Owner @${b.owner}` : 'No owner'} · {b.user} · {b.federated ? 'many servers' : (b.reaches || []).some((r) => r.action === 'refuse') ? 'one company' : 'one service'}
                  </span>
                  {st === 'approval' ? <Badge tone="amber">Needs approval</Badge> : st !== 'active' ? <Badge tone="red">{STATUS_TEXT[st]}</Badge> : null}
                  {!b.owner && !b.deleted && <Badge tone="red">Needs an owner</Badge>}
                  {b.allow_refused && refused.length > 0 && <Badge tone="accent">Approved</Badge>}
                </div>
                <div className="mt-1.5 flex flex-wrap items-center gap-2">
                  <LevelChip level={bridgeLevel(b)} />
                  <Hosts reaches={b.reaches || []} />
                </div>
                {st === 'approval' && (
                  <p className="mt-1.5 text-xs text-muted">
                    Refused: {refused.map((r) => r.host).join(', ') || 'a listed host'}. Approving lets it run; its chats start as “{LEVEL_TEXT[bridgeLevel(b)].label}”.
                  </p>
                )}
                {b.builtin && (
                  <p className="mt-1 text-xs text-muted">
                    Built in · {b.builtin.account || 'no account'} · {builtinBadge(b.builtin.state).text}
                    {b.builtin.device ? (b.builtin.verified ? ' · verified' : ' · unverified') : ''}
                    {b.builtin.state !== 'running' && ` · ${builtinStateText(b.builtin, networkLabel(b.net))}`}
                  </p>
                )}
                {b.note && <p className="mt-1 text-xs text-muted">{b.note}</p>}
                {b.features?.length > 0 && <p className="mt-1 text-xs text-muted">Carries: {b.features.join(', ')}{b.relays_household ? ' · relays household members' : ''}</p>}
                {!b.deleted && <LinePeople b={b} admin onChanged={load} />}
                {!b.deleted && !b.owner && <SetOwner b={b} onDone={load} />}
                {!b.deleted && (
                  <div className="mt-2 flex flex-wrap gap-2">
                    {busy === b.id ? (
                      <Spinner className="size-4" />
                    ) : (
                      <>
                        {(b.needs_approval || (b.allow_refused && refused.length > 0)) && (
                          <button type="button" className={`min-h-10 text-sm ${b.needs_approval ? 'btn-primary' : 'btn-secondary'}`} onClick={() => approve(b)}>
                            {b.needs_approval ? 'Approve' : 'Withdraw approval'}
                          </button>
                        )}
                        {(b.net === TEL || b.allow_calls || !!b.lines?.length) && (
                          <button type="button" className={`min-h-10 text-sm ${b.allow_calls ? 'btn-secondary' : 'btn-primary'}`} onClick={() => calls(b)}>
                            {b.allow_calls ? 'Stop calls' : 'Allow calls'}
                          </button>
                        )}
                        <button type="button" className="btn-secondary min-h-10 text-sm" onClick={() => toggle(b)}>
                          {b.disabled ? 'Enable' : 'Pause'}
                        </button>
                        {/* The server keeps a built-in bridge's token (§10.10). */}
                        {!isBuiltin(b) && (
                          <button type="button" className="btn-secondary min-h-10 text-sm" onClick={() => rotate(b)}>
                            New token
                          </button>
                        )}
                        <button type="button" className="btn-secondary min-h-10 text-sm text-red-600 dark:text-red-400" onClick={() => remove(b)}>
                          Delete
                        </button>
                      </>
                    )}
                  </div>
                )}
              </li>
            )
          })}
        </ul>
      )}
    </section>
  )
}

/** A bridge the migration left without an owner (§10.9): name one, which also resumes it. */
function SetOwner({ b, onDone }: { b: BridgeObj; onDone: () => Promise<void> }) {
  const [owner, setOwner] = useState('')
  const [busy, setBusy] = useState(false)
  async function submit(e: FormEvent) {
    e.preventDefault()
    const who = owner.trim().toLowerCase().replace(/^@/, '')
    if (!who) return
    setBusy(true)
    try {
      await api('PATCH', `/admin/bridges/${enc(b.id)}`, { body: { owner: who, disabled: false } })
      toast(`${b.name} now belongs to @${who}.`, 'info')
      await onDone()
    } catch (err) {
      showError(err)
    } finally {
      setBusy(false)
    }
  }
  return (
    <form onSubmit={submit} className="mt-2 flex flex-wrap items-center gap-2">
      <label className="text-sm" htmlFor={`owner-${b.id}`}>
        Owner
      </label>
      <input id={`owner-${b.id}`} className="field max-w-48" value={owner} onChange={(e) => setOwner(e.target.value)} placeholder="alice" autoCapitalize="none" spellCheck={false} />
      <button type="submit" className="btn-secondary min-h-10 text-sm" disabled={busy || !owner.trim()}>
        {busy && <Spinner className="size-4" />} Set owner
      </button>
    </form>
  )
}

function Bots() {
  const [list, setList] = useState<Bot[] | null>(null)
  const [create, setCreate] = useState<'everyone' | 'admins' | 'off' | null>(null)
  const [busy, setBusy] = useState('')
  const [adding, setAdding] = useState(false)
  const [token, setToken] = useState<{ what: string; token: string } | null>(null)
  const load = async () => {
    try {
      setList((await api<Bot[]>('GET', '/admin/bots')) || [])
    } catch (err) {
      showError(err)
    }
  }
  useEffect(() => {
    void load()
    api<{ bots?: 'everyone' | 'admins' | 'off' }>('GET', '/admin/settings').then((s) => setCreate(s.bots || 'everyone'), showError)
  }, [])

  async function setWho(v: 'everyone' | 'admins' | 'off') {
    try {
      await api('PATCH', '/admin/settings', { body: { bots: v } })
      setCreate(v)
      if (S.disc) S.disc = { ...S.disc, bots: { create: v } }
      toast('Saved.', 'info')
    } catch (err) {
      showError(err)
    }
  }
  async function run(b: Bot, fn: () => Promise<void>) {
    setBusy(b.addr)
    try {
      await fn()
      await load()
    } catch (err) {
      showError(err)
    } finally {
      setBusy('')
    }
  }
  const refused = (b: Bot) => (b.bot?.reaches || []).some((r) => r.action === 'refuse')
  const approve = (b: Bot) =>
    run(b, async () => {
      const on = !b.allow_refused
      if (on && !(await confirmAction({ title: `Approve ${b.display_name}?`, body: 'It sends what it reads to a company HCP refuses. Every conversation it joins turns red, and everyone there is told.', action: 'Approve', danger: true })))
        return
      if (!on && !(await confirmAction({ title: `Withdraw approval for ${b.display_name}?`, body: 'It leaves every conversation it is in.', action: 'Withdraw', danger: true }))) return
      const out = await api<Bot>('PATCH', `/admin/bots/${enc(b.addr)}`, { body: { allow_refused: on } })
      const n = out.left?.length || 0
      toast(on ? `${b.display_name} is approved.` : `${b.display_name} left ${n} ${n === 1 ? 'conversation' : 'conversations'}.`, 'info')
    })
  const toggle = (b: Bot) =>
    run(b, async () => {
      if (!b.disabled && !(await confirmAction({ title: `Disable ${b.display_name}?`, body: 'Its token stops working. It stays in its conversations, silent, until you enable it.', action: 'Disable', danger: true }))) return
      await api('PATCH', `/admin/bots/${enc(b.addr)}`, { body: { disabled: !b.disabled } })
      toast(b.disabled ? `${b.display_name} is enabled.` : `${b.display_name} is disabled.`, 'info')
    })
  // Only a bot's owner issues tokens and deletes it (§11.1).
  const rotate = (b: Bot) =>
    run(b, async () => {
      if (!(await confirmAction({ title: `New token for ${b.display_name}?`, body: 'The old token stops working at once.', action: 'New token' }))) return
      const out = await api<{ token: string }>('POST', `/bots/${enc(b.addr)}/token`)
      setToken({ what: b.display_name, token: out.token })
    })
  const remove = (b: Bot) =>
    run(b, async () => {
      if (!(await confirmAction({ title: `Delete ${b.display_name}?`, body: 'It leaves every conversation. Its messages stay, and its name stays taken.', action: 'Delete bot', danger: true }))) return
      await api('DELETE', `/bots/${enc(b.addr)}`)
      toast(`${b.display_name} was deleted.`, 'info')
    })

  return (
    <section>
      <div className="mb-3 flex items-center justify-between gap-2">
        <h3 className="text-sm font-semibold">Bots</h3>
        <button type="button" className="btn-primary" onClick={() => setAdding((a) => !a)} aria-expanded={adding}>
          <Icon name="plus" className="size-4" /> Make a bot
        </button>
      </div>
      <label className="mb-3 flex flex-wrap items-center gap-2 text-sm">
        Who can make bots
        <select className="rounded-lg border border-line bg-bg px-2 py-1 text-sm" value={create || 'everyone'} disabled={!create} onChange={(e) => setWho(e.target.value as 'everyone' | 'admins' | 'off')}>
          <option value="everyone">Everyone here</option>
          <option value="admins">Only admins</option>
          <option value="off">Nobody</option>
        </select>
      </label>
      {token && <BotTokenOnce what={token.what} token={token.token} onDone={() => setToken(null)} />}
      {adding && (
        <MakeBot
          onCancel={() => setAdding(false)}
          onDone={async (t) => {
            setAdding(false)
            if (t) setToken(t)
            await load()
          }}
        />
      )}
      {!list ? (
        <div className="flex justify-center py-6 text-muted">
          <Spinner />
        </div>
      ) : list.length === 0 ? (
        <p className="text-sm text-muted">No bots.</p>
      ) : (
        <ul className="divide-y divide-line rounded-xl border border-line">
          {list.map((b) => {
            const mine = b.bot?.owner === S.me?.addr
            const level = botLevel(b.bot?.reaches)
            return (
              <li key={b.id} className={`px-3 py-2.5 ${b.disabled || b.deleted ? 'opacity-70' : ''}`}>
                <div className="flex flex-wrap items-center gap-2">
                  <span className="font-medium">{b.display_name}</span>
                  <span className="text-xs text-muted">
                    @{b.addr} · by @{b.bot?.owner} · reads {b.bot?.reads === 'all' ? 'everything' : 'mentions'} · {b.bot?.public ? 'anyone can add' : 'owner only'}
                  </span>
                  {b.deleted ? <Badge tone="red">Deleted</Badge> : b.disabled ? <Badge tone="red">Disabled</Badge> : null}
                  {b.needs_approval && !b.deleted && <Badge tone="red">Needs approval</Badge>}
                  {b.allow_refused && <Badge tone="accent">Approved</Badge>}
                </div>
                <div className="mt-1.5 flex flex-wrap items-center gap-2">
                  <Hosts reaches={b.bot?.reaches || []} />
                  <span className="text-xs text-muted">Lock: {LEVEL_TEXT[level].label}</span>
                </div>
                {!b.deleted && (
                  <div className="mt-2 flex flex-wrap gap-2">
                    {busy === b.addr ? (
                      <Spinner className="size-4" />
                    ) : (
                      <>
                        {(refused(b) || b.allow_refused) && (
                          <button type="button" className="btn-secondary min-h-10 text-sm" onClick={() => approve(b)}>
                            {b.allow_refused ? 'Withdraw approval' : 'Approve'}
                          </button>
                        )}
                        <button type="button" className="btn-secondary min-h-10 text-sm" onClick={() => toggle(b)}>
                          {b.disabled ? 'Enable' : 'Disable'}
                        </button>
                        {mine && (
                          <>
                            <button type="button" className="btn-secondary min-h-10 text-sm" onClick={() => rotate(b)}>
                              New token
                            </button>
                            <button type="button" className="btn-secondary min-h-10 text-sm text-red-600 dark:text-red-400" onClick={() => remove(b)}>
                              Delete
                            </button>
                          </>
                        )}
                      </>
                    )}
                  </div>
                )}
              </li>
            )
          })}
        </ul>
      )}
    </section>
  )
}

function MakeBot({ onCancel, onDone }: { onCancel: () => void; onDone: (t?: { what: string; token: string }) => Promise<void> }) {
  const [username, setUsername] = useState('')
  const [name, setName] = useState('')
  const [reads, setReads] = useState<'mentions' | 'all'>('mentions')
  const [pub, setPub] = useState(false)
  const [reaches, setReaches] = useState('')
  const [busy, setBusy] = useState(false)
  const valid = /^[a-z0-9._-]{1,64}$/.test(username) && name.trim() !== ''
  async function submit(e: FormEvent) {
    e.preventDefault()
    setBusy(true)
    try {
      const out = await api<{ bot: Bot; token: string }>('POST', '/bots', { body: { username, display_name: name.trim(), reads, public: pub, reaches: hostsOf(reaches) } })
      toast(out.bot.needs_approval ? `${out.bot.display_name} is made, and needs approval before it can join conversations.` : `${out.bot.display_name} is made.`, 'info')
      await onDone({ what: out.bot.display_name, token: out.token })
    } catch (err) {
      showError(err)
    } finally {
      setBusy(false)
    }
  }
  return (
    <form onSubmit={submit} className="mb-4 grid gap-3 rounded-xl border border-line p-3 sm:grid-cols-2">
      <label className="block text-sm">
        <span className="label">Username</span>
        <input className="field" value={username} onChange={(e) => setUsername(e.target.value.toLowerCase())} placeholder="lists" />
      </label>
      <label className="block text-sm">
        <span className="label">Name people see</span>
        <input className="field" value={name} onChange={(e) => setName(e.target.value)} placeholder="Shopping list" />
      </label>
      <label className="block text-sm">
        <span className="label">Hosts it sends what it reads to</span>
        <input className="field" value={reaches} onChange={(e) => setReaches(e.target.value)} placeholder="none" />
        <span className="mt-1 block text-xs text-muted">Leave empty for a bot that talks only to this server.</span>
      </label>
      <fieldset className="text-sm">
        <legend className="label">It reads</legend>
        <label className="flex items-center gap-2">
          <input type="radio" name="reads" checked={reads === 'mentions'} onChange={() => setReads('mentions')} className="size-4 accent-[var(--c-accent)]" /> Only what mentions it
        </label>
        <label className="mt-1 flex items-center gap-2">
          <input type="radio" name="reads" checked={reads === 'all'} onChange={() => setReads('all')} className="size-4 accent-[var(--c-accent)]" /> Every message
        </label>
      </fieldset>
      <label className="flex items-center gap-2 text-sm sm:col-span-2">
        <input type="checkbox" checked={pub} onChange={(e) => setPub(e.target.checked)} className="size-4 accent-[var(--c-accent)]" />
        Anyone here can add it to their conversations
      </label>
      <div className="flex justify-end gap-2 sm:col-span-2">
        <button type="button" className="btn-secondary" onClick={onCancel}>
          Cancel
        </button>
        <button type="submit" className="btn-primary" disabled={busy || !valid}>
          {busy && <Spinner className="size-4" />} Make bot
        </button>
      </div>
    </form>
  )
}
