// SPDX-License-Identifier: AGPL-3.0-or-later
//
// Admin.tsx: server administration for admins (spec §6.8): the people on
// the server (create, make or remove admin, disable or enable, reset a
// password), the server settings (sign-up, group size) and the third-party
// list (spec §5.4: refused and warning hosts; built-ins are locked, admins
// may add their own).

import { Fragment, useEffect, useRef, useState, type FormEvent } from 'react'
import { api, updateSessionUser } from '../lib/api'
import { S, presenceFor, rememberUsers, setMe, useStore } from '../lib/store'
import { peopleOnly, stateText } from '../lib/presence'
import { MarkedAvatar, RING } from './Marks'
import { fmtListTime } from '../lib/text'
import { actionOf, levelOf, categoryInfo, categoryTitle, normalizeHost, setServerList, type Action, type BlockedEntry, type Category } from '../lib/thirdparty'
import type { RecordingPolicy } from '../lib/recording'
import type { AdminUser, BridgeObj, Limits, Reach, User } from '../lib/types'
import { REACHES } from '../lib/limits'
import { REACH_TEXT } from '../lib/reach'
import { AdminAgents } from './Agents'
import { MarkChild } from './Children'
import { LimitFields, LimitNote, LimitsForm, ReachSelect } from './Limits'
import { CloseButton, confirmAction, Icon, Modal, showError, Spinner, toast } from './ui'

const enc = encodeURIComponent

export default function AdminDialog({ open, onClose }: { open: boolean; onClose: () => void }) {
  const [tab, setTab] = useState<'people' | 'settings' | 'blocked' | 'federation' | 'agents'>('people')
  return (
    <Modal
      open={open}
      onClose={onClose}
      label="Server administration"
      size="xl"
      head={
        <>
          <div className="flex items-center gap-3">
            <Icon name="shield" className="size-5 text-muted" />
            <h2 className="flex-1 text-lg font-semibold">Server administration</h2>
            <CloseButton />
          </div>
          <div role="tablist" aria-label="Administration" className="mt-4 grid grid-cols-2 gap-1 rounded-xl bg-raised p-1 max-[18rem]:grid-cols-1 sm:flex sm:w-fit sm:flex-wrap">
            {(['people', 'settings', 'blocked', 'federation', 'agents'] as const).map((t) => (
              <button
                key={t}
                type="button"
                role="tab"
                aria-selected={tab === t}
                onClick={() => setTab(t)}
                className={`min-h-10 rounded-lg px-4 text-sm font-medium max-sm:last:odd:col-span-full ${tab === t ? 'bg-panel text-fg shadow-sm' : 'text-muted hover:text-fg'}`}
              >
                {t === 'people' ? 'People' : t === 'settings' ? 'Settings' : t === 'blocked' ? 'Blocked hosts' : t === 'federation' ? 'Federation' : 'Bridges and bots'}
              </button>
            ))}
          </div>
        </>
      }
    >
      {tab === 'people' ? <People onLostAdmin={onClose} onBridges={() => setTab('agents')} /> : tab === 'settings' ? <Settings /> : tab === 'blocked' ? <BlockedHosts /> : tab === 'federation' ? <Federation /> : <AdminAgents />}
    </Modal>
  )
}

function People({ onLostAdmin, onBridges }: { onLostAdmin: () => void; onBridges: () => void }) {
  useStore() // presence
  const [users, setUsers] = useState<AdminUser[] | null>(null)
  const [bridgeCount, setBridgeCount] = useState(0)
  const [creating, setCreating] = useState(false)
  const [busy, setBusy] = useState('')
  const [resetFor, setResetFor] = useState<string | null>(null)
  const [childFor, setChildFor] = useState<string | null>(null)
  const [limitsFor, setLimitsFor] = useState<string | null>(null)
  const isChild = (u: AdminUser) => S.children.some((c) => c.addr === u.addr)

  const load = async () => {
    try {
      const list = await api<AdminUser[]>('GET', '/admin/users')
      rememberUsers(list || [])
      // People and bots only: bridges' accounts are under Bridges (also for an older server that lists them).
      setUsers(peopleOnly(list || []))
    } catch (err) {
      showError(err)
    }
  }
  useEffect(() => {
    void load()
    api<BridgeObj[]>('GET', '/admin/bridges')
      .then((l) => setBridgeCount((l || []).filter((b) => !b.deleted).length))
      .catch(() => {})
  }, [])

  async function patch(u: AdminUser, body: Record<string, unknown>, done: string) {
    setBusy(u.addr)
    try {
      await api('PATCH', `/admin/users/${enc(u.addr)}`, { body })
      toast(done, 'info')
      await load()
      // Removing our own admin rights: refresh who we are and close.
      if (u.addr === S.me?.addr && body.admin === false) {
        const me = await api<User>('GET', '/me')
        setMe(me)
        updateSessionUser(me)
        onLostAdmin()
      }
    } catch (err) {
      showError(err) // e.g. the server refuses to remove or disable its last admin
    } finally {
      setBusy('')
    }
  }

  async function toggleAdmin(u: AdminUser) {
    if (u.admin) {
      const self = u.addr === S.me?.addr
      const ok = await confirmAction({
        title: self ? 'Remove your own admin rights?' : `Remove ${u.display_name || u.addr} as admin?`,
        body: self ? 'You won’t be able to open this page again unless another admin gives them back.' : 'They will no longer be able to manage people or settings.',
        action: 'Remove admin',
        danger: true,
      })
      if (ok) await patch(u, { admin: false }, `${u.display_name || u.addr} is no longer an admin.`)
    } else {
      await patch(u, { admin: true }, `${u.display_name || u.addr} is now an admin.`)
    }
  }
  // Reach and limits (spec §6.10, §6.15): lowering reach makes the account leave conversations
  // with people now outside it, so ask first and say what happened.
  async function setReach(u: AdminUser, reach: Reach | undefined, limits: Limits) {
    const lower = !!reach && REACHES.indexOf(reach) < REACHES.indexOf(u.reach || 'open')
    if (lower) {
      const ok = await confirmAction({
        title: `Change who ${u.display_name || u.addr} can talk to?`,
        body: `${REACH_TEXT[reach]}. They will leave any conversation with someone outside that, here and on other servers.`,
        action: 'Change reach',
        danger: true,
      })
      if (!ok) return false
    }
    setBusy(u.addr)
    try {
      const out = await api<AdminUser>('PATCH', `/admin/users/${enc(u.addr)}`, { body: { ...(reach && reach !== u.reach && { reach }), limits } })
      const n = out.left?.length || 0
      toast(n ? `${u.display_name || u.addr} left ${n} ${n === 1 ? 'conversation' : 'conversations'}.` : `Changed for ${u.display_name || u.addr}.`, 'info')
      await load()
      return true
    } catch (err) {
      showError(err)
      return false
    } finally {
      setBusy('')
    }
  }
  async function toggleDisabled(u: AdminUser) {
    if (!u.disabled) {
      const ok = await confirmAction({
        title: `Disable ${u.display_name || u.addr}?`,
        body: 'They are signed out everywhere and can’t sign in until you enable the account again. Their messages stay.',
        action: 'Disable account',
        danger: true,
      })
      if (ok) await patch(u, { disabled: true }, `${u.display_name || u.addr} is disabled.`)
    } else {
      await patch(u, { disabled: false }, `${u.display_name || u.addr} can sign in again.`)
    }
  }

  if (!users)
    return (
      <div className="flex justify-center py-10 text-muted">
        <Spinner />
      </div>
    )
  const bots = users.filter((u) => u.kind === 'bot').length
  const people = users.length - bots
  return (
    <div>
      <div className="mb-3 flex items-center justify-between gap-2">
        <p className="text-sm text-muted">
          {people} {people === 1 ? 'person' : 'people'}
          {bots > 0 && ` and ${bots} ${bots === 1 ? 'bot' : 'bots'}`} on this server
          {bridgeCount > 0 && (
            <>
              {' · '}
              <button type="button" onClick={onBridges} className="font-medium text-accent underline-offset-2 hover:underline dark:text-[#8db4ff]">
                {bridgeCount} bridge {bridgeCount === 1 ? 'account' : 'accounts'} → Bridges
              </button>
            </>
          )}
        </p>
        <button type="button" className="btn-primary shrink-0 whitespace-nowrap" onClick={() => setCreating((c) => !c)} aria-expanded={creating}>
          <Icon name="plus" className="size-4" /> New person
        </button>
      </div>
      {creating && (
        <CreateUser
          onDone={async () => {
            setCreating(false)
            await load()
          }}
        />
      )}
      <div className="rounded-xl border border-line">
        <table className="w-full table-fixed text-left text-sm">
          <thead className="text-xs uppercase tracking-wide text-muted">
            <tr>
              <th scope="col" className="px-3 py-2 font-semibold">
                Person
              </th>
              <th scope="col" className="hidden w-32 px-3 py-2 font-semibold sm:table-cell">
                Status
              </th>
              <th scope="col" className="hidden w-32 px-3 py-2 font-semibold md:table-cell">
                Last seen
              </th>
              <th scope="col" className="hidden w-24 px-3 py-2 text-right font-semibold md:table-cell">
                Devices
              </th>
              <th scope="col" className="w-16 px-2 py-2">
                <span className="sr-only">Actions</span>
              </th>
            </tr>
          </thead>
          <tbody className="divide-y divide-line">
            {users.map((u) => (
              <Fragment key={u.id}>
              <tr className={u.disabled ? 'opacity-60' : ''}>
                <td className="px-3 py-2">
                  <div className="flex items-center gap-2.5">
                    <MarkedAvatar name={u.display_name || u.addr} seed={u.addr} url={u.avatar_url} size="sm" mark={null} ring={RING.panel} presence={presenceFor(u)} />
                    <div className="min-w-0">
                      <p className="truncate font-medium">
                        {u.display_name || u.addr}
                        {presenceFor(u) && <span className="sr-only">, {stateText(presenceFor(u)!).toLowerCase()}</span>}
                        {u.addr === S.me?.addr && <span className="font-normal text-muted"> (you)</span>}
                      </p>
                      <p className="truncate text-xs text-muted">@{u.addr}</p>
                      <p className="mt-0.5 flex gap-1 sm:hidden">
                        <Badges u={u} />
                      </p>
                    </div>
                  </div>
                  {childFor === u.addr && (
                    <MarkChild
                      u={u}
                      users={users}
                      onCancel={() => setChildFor(null)}
                      onDone={() => {
                        setChildFor(null)
                        toast(`${u.display_name || u.addr} has a child’s account. Its rules are under Children in your menu.`, 'info')
                        void load()
                      }}
                    />
                  )}
                  {limitsFor !== u.addr && u.kind !== 'bot' && (
                    <>
                      {u.reach && !isChild(u) && u.reach !== 'open' && <p className="mt-1.5 text-xs text-muted">Can talk to: {REACH_TEXT[u.reach].toLowerCase()}</p>}
                      <LimitNote limits={u.limits} />
                    </>
                  )}
                  {resetFor === u.addr && (
                    <ResetPassword
                      u={u}
                      onCancel={() => setResetFor(null)}
                      onSave={async (pw) => {
                        await patch(u, { password: pw }, `Password reset for ${u.display_name || u.addr}.`)
                        setResetFor(null)
                      }}
                    />
                  )}
                </td>
                <td className="hidden px-3 py-2 sm:table-cell">
                  <span className="flex flex-wrap gap-1">
                    <Badges u={u} />
                  </span>
                </td>
                <td className="hidden px-3 py-2 text-muted md:table-cell">{u.last_seen ? fmtListTime(u.last_seen) : isChild(u) ? '' : 'Never'}</td>
                <td className="hidden px-3 py-2 text-right tabular-nums text-muted md:table-cell">{u.devices}</td>
                <td className="px-2 py-2 text-right align-top">
                  {busy === u.addr ? (
                    <span className="inline-flex size-11 items-center justify-center text-muted">
                      <Spinner className="size-4" />
                    </span>
                  ) : u.kind === 'bot' ? null : (
                    <RowMenu
                      label={`Actions for ${u.display_name || u.addr}`}
                      items={[
                        ...(isChild(u) ? [] : [{ label: u.admin ? 'Remove admin' : 'Make admin', run: () => toggleAdmin(u), danger: u.admin }]),
                        ...(u.admin ? [] : [{ label: isChild(u) ? 'Stage and guardians' : 'Child’s account', run: () => setChildFor(u.addr) }]),
                        { label: 'Who and what they can', run: () => setLimitsFor(u.addr) },
                        { label: u.disabled ? 'Enable account' : 'Disable account', run: () => toggleDisabled(u), danger: !u.disabled },
                        { label: 'Reset password', run: () => setResetFor(u.addr) },
                      ]}
                    />
                  )}
                </td>
              </tr>
              {limitsFor === u.addr && (
                <tr className="!border-t-0">
                  <td colSpan={5} className="px-3 pb-3">
                    <LimitsForm
                      reach={isChild(u) ? undefined : u.reach}
                      limits={u.limits || {}}
                      onCancel={() => setLimitsFor(null)}
                      onSave={async (reach, limits) => {
                        if (await setReach(u, reach, limits)) setLimitsFor(null) // else what was typed stays
                      }}
                    />
                  </td>
                </tr>
              )}
              </Fragment>
            ))}
          </tbody>
        </table>
      </div>
    </div>
  )
}

function Badges({ u }: { u: AdminUser }) {
  const child = S.children.some((c) => c.addr === u.addr)
  return (
    <>
      {child && <span className="rounded-full bg-accent-soft px-2 py-0.5 text-xs font-medium">Child</span>}
      {u.admin && <span className="rounded-full bg-accent-soft px-2 py-0.5 text-xs font-medium">Admin</span>}
      {u.disabled && <span className="rounded-full bg-red-100 px-2 py-0.5 text-xs font-medium text-red-800 dark:bg-red-950 dark:text-red-200">Disabled</span>}
      {!u.admin && !u.disabled && !child && <span className="text-xs text-muted">{u.kind === 'bot' ? 'Bot' : 'Member'}</span>}
    </>
  )
}

function RowMenu({ label, items }: { label: string; items: { label: string; run: () => void; danger?: boolean }[] }) {
  const [open, setOpen] = useState(false)
  const [up, setUp] = useState(false)
  const ref = useRef<HTMLDivElement>(null)
  useEffect(() => {
    if (!open) return
    const onDown = (e: PointerEvent) => !ref.current?.contains(e.target as Node) && setOpen(false)
    document.addEventListener('pointerdown', onDown)
    return () => document.removeEventListener('pointerdown', onDown)
  }, [open])
  const toggle = () => {
    // Upwards when there's no room below in the dialog (it would be cut off).
    const at = ref.current?.getBoundingClientRect()
    const box = ref.current?.closest('dialog')?.getBoundingClientRect()
    setUp(!!at && !!box && at.bottom + items.length * 44 + 16 > box.bottom && at.top - box.top > items.length * 44)
    setOpen((o) => !o)
  }
  // Escape closes the menu, not the dialog around it.
  const onKey = (e: { key: string; preventDefault(): void }) => {
    if (e.key !== 'Escape' || !open) return
    e.preventDefault()
    setOpen(false)
  }
  return (
    <div ref={ref} className="relative inline-block text-left">
      <button
        type="button"
        className="icon-btn"
        aria-label={label}
        aria-haspopup="menu"
        aria-expanded={open}
        onClick={toggle}
        onKeyDown={onKey}
      >
        <Icon name="more" />
      </button>
      {open && (
        <div role="menu" className={`absolute right-0 z-20 w-48 rounded-xl border border-line bg-panel p-1 shadow-xl ${up ? 'bottom-full mb-1' : 'top-full mt-1'}`} onKeyDown={onKey}>
          {items.map((it) => (
            <button
              key={it.label}
              type="button"
              role="menuitem"
              onClick={() => {
                setOpen(false)
                it.run()
              }}
              className={`flex min-h-11 w-full items-center rounded-lg px-3 text-left text-sm hover:bg-raised ${it.danger ? 'text-red-600 dark:text-red-400' : ''}`}
            >
              {it.label}
            </button>
          ))}
        </div>
      )}
    </div>
  )
}

function ResetPassword({ u, onCancel, onSave }: { u: AdminUser; onCancel: () => void; onSave: (pw: string) => Promise<void> }) {
  const [pw, setPw] = useState('')
  const [busy, setBusy] = useState(false)
  return (
    <form
      className="mt-2 flex flex-wrap items-end gap-2"
      onSubmit={async (e) => {
        e.preventDefault()
        setBusy(true)
        await onSave(pw)
        setBusy(false)
      }}
    >
      <div className="min-w-0 flex-1">
        <label htmlFor={`reset-${u.id}`} className="label">
          New password for @{u.addr}
        </label>
        <input id={`reset-${u.id}`} type="password" className="field" value={pw} onChange={(e) => setPw(e.target.value)} minLength={8} autoComplete="new-password" autoFocus />
      </div>
      <button type="submit" className="btn-primary" disabled={busy || pw.length < 8}>
        Set password
      </button>
      <button type="button" className="btn-secondary" onClick={onCancel}>
        Cancel
      </button>
    </form>
  )
}

function CreateUser({ onDone }: { onDone: () => Promise<void> }) {
  const [username, setUsername] = useState('')
  const [name, setName] = useState('')
  const [pw, setPw] = useState('')
  const [admin, setAdmin] = useState(false)
  const [start, setStart] = useState<NewAccounts>({ reach: 'open', limits: {} }) // what the server gives new accounts
  const [reach, setReachV] = useState<Reach>('open')
  const [limits, setLimits] = useState<Limits | null>({})
  const [busy, setBusy] = useState(false)
  useEffect(() => {
    api<ServerSettings>('GET', '/admin/settings')
      .then((s) => {
        if (!s.new_accounts) return
        setStart(s.new_accounts)
        setReachV(s.new_accounts.reach)
        setLimits(s.new_accounts.limits)
      })
      .catch(() => {})
  }, [])
  async function submit(e: FormEvent) {
    e.preventDefault()
    setBusy(true)
    try {
      await api('POST', '/admin/users', {
        body: { username: username.trim().toLowerCase(), password: pw, admin, reach: admin ? 'open' : reach, limits: admin ? {} : limits || {}, ...(name.trim() ? { display_name: name.trim() } : {}) },
      })
      toast(`@${username.trim().toLowerCase()} can sign in now.`, 'info')
      await onDone()
    } catch (err) {
      showError(err)
    } finally {
      setBusy(false)
    }
  }
  return (
    <form onSubmit={submit} className="mb-4 grid gap-3 rounded-xl border border-line p-4 sm:grid-cols-3">
      <div>
        <label htmlFor="new-username" className="label">
          Username
        </label>
        <input id="new-username" className="field" value={username} onChange={(e) => setUsername(e.target.value)} autoCapitalize="none" autoCorrect="off" spellCheck={false} autoComplete="off" required autoFocus />
      </div>
      <div>
        <label htmlFor="new-name" className="label">
          Name <span className="font-normal">(optional)</span>
        </label>
        <input id="new-name" className="field" value={name} onChange={(e) => setName(e.target.value)} autoComplete="off" />
      </div>
      <div>
        <label htmlFor="new-pw" className="label">
          Password
        </label>
        <input id="new-pw" type="password" className="field" value={pw} onChange={(e) => setPw(e.target.value)} minLength={8} autoComplete="new-password" required />
      </div>
      <div className="flex flex-wrap items-center gap-3 sm:col-span-3">
        <label className="inline-flex min-h-11 cursor-pointer items-center gap-2 text-sm">
          <input type="checkbox" checked={admin} onChange={(e) => setAdmin(e.target.checked)} className="size-5 accent-[var(--c-accent)]" />
          Admin
        </label>
        {!admin && (
          <label className="inline-flex min-h-11 items-center gap-2 text-sm">
            Can talk to
            <ReachSelect value={reach} onChange={setReachV} className="min-w-0 rounded-lg border border-line bg-bg px-2 py-1.5 text-sm" />
          </label>
        )}
        <span className="flex-1" />
        <button type="submit" className="btn-primary" disabled={busy || !username.trim() || pw.length < 8 || !limits}>
          {busy && <Spinner className="size-4" />} Create
        </button>
      </div>
      {!admin && (
        <details className="sm:col-span-3">
          <summary className="min-h-11 cursor-pointer content-center text-sm font-medium">Limits for this account</summary>
          <div className="pt-2">
            <LimitFields key={JSON.stringify(start)} value={start.limits} onChange={setLimits} />
          </div>
        </details>
      )}
    </form>
  )
}

type NewAccounts = { reach: Reach; limits: Limits }
type ServerSettings = { registration: 'open' | 'closed'; group_limit: number; call_recording?: RecordingPolicy; new_accounts?: NewAccounts }

function Settings() {
  const [reg, setReg] = useState<'open' | 'closed' | null>(null)
  const [limit, setLimit] = useState('')
  const [saved, setSaved] = useState<ServerSettings | null>(null)
  const [rec, setRec] = useState<RecordingPolicy | undefined>()
  const [busy, setBusy] = useState(false)
  useEffect(() => {
    api<ServerSettings>('GET', '/admin/settings').then((s) => {
      setSaved(s)
      setReg(s.registration)
      setLimit(String(s.group_limit))
      setRec(s.call_recording)
    }, showError)
  }, [])
  const n = Number(limit)
  const valid = Number.isInteger(n) && n >= 2 && n <= 500
  async function save(e: FormEvent) {
    e.preventDefault()
    setBusy(true)
    try {
      const s = await api<ServerSettings>('PATCH', '/admin/settings', { body: { registration: reg, group_limit: n, ...(rec && { call_recording: rec }) } })
      setSaved(s)
      if (S.disc) S.disc = { ...S.disc, registration: s.registration, limits: { ...S.disc.limits, group_size: s.group_limit }, ...(S.disc.calls && { calls: { ...S.disc.calls, recording: s.call_recording } }) }
      toast('Settings saved.', 'info')
    } catch (err) {
      showError(err)
    } finally {
      setBusy(false)
    }
  }
  if (!saved || !reg)
    return (
      <div className="flex justify-center py-10 text-muted">
        <Spinner />
      </div>
    )
  return (
    <div className="max-w-lg space-y-8">
    <form onSubmit={save} className="space-y-6">
      <fieldset>
        <legend className="label">Who can create an account</legend>
        <div className="space-y-1.5">
          {(
            [
              ['open', 'Anyone who can reach this server', 'The sign-in screen offers “Create an account”.'],
              ['closed', 'Only admins', 'Add people yourself from the People tab.'],
            ] as const
          ).map(([v, title, hint]) => (
            <label key={v} className={`flex cursor-pointer items-start gap-3 rounded-xl border p-3 text-sm ${reg === v ? 'border-accent bg-accent-soft' : 'border-line hover:bg-raised'}`}>
              <input type="radio" name="registration" value={v} checked={reg === v} onChange={() => setReg(v)} className="mt-0.5 size-4 accent-[var(--c-accent)]" />
              <span>
                <span className="block font-medium">{title}</span>
                <span className="block text-xs text-muted">{hint}</span>
              </span>
            </label>
          ))}
        </div>
      </fieldset>
      <div>
        <label htmlFor="group-limit" className="label">
          Largest group
        </label>
        <input id="group-limit" type="number" inputMode="numeric" min={2} max={500} className="field max-w-32" value={limit} onChange={(e) => setLimit(e.target.value)} aria-invalid={!valid} />
        <p className="mt-1.5 text-xs text-muted">{valid ? 'Between 2 and 500 people. Lowering it doesn’t remove anyone.' : 'Enter a whole number from 2 to 500.'}</p>
      </div>
      {rec && (
        <fieldset>
          <legend className="label">Who can record calls</legend>
          <div className="space-y-1.5">
            {(
              [
                ['anyone', 'Anyone in the call', 'Every app sounds a tone and shows who is recording, and anyone in the call can stop it.'],
                ['starter', 'Only the person who started the call', 'On a phone line, also whoever answered it. Everyone in it is told in the same way.'],
                ['off', 'Nobody', 'Calls can’t be recorded on this server.'],
              ] as const
            ).map(([v, title, hint]) => (
              <label key={v} className={`flex cursor-pointer items-start gap-3 rounded-xl border p-3 text-sm ${rec === v ? 'border-accent bg-accent-soft' : 'border-line hover:bg-raised'}`}>
                <input type="radio" name="call-recording" value={v} checked={rec === v} onChange={() => setRec(v)} className="mt-0.5 size-4 accent-[var(--c-accent)]" />
                <span>
                  <span className="block font-medium">{title}</span>
                  <span className="block text-xs text-muted">{hint}</span>
                </span>
              </label>
            ))}
          </div>
        </fieldset>
      )}
      <button type="submit" className="btn-primary" disabled={busy || !valid || (reg === saved.registration && n === saved.group_limit && rec === saved.call_recording)}>
        {busy && <Spinner className="size-4" />} Save settings
      </button>
    </form>
    <section>
      <h3 className="label">New accounts start with</h3>
      <p className="mb-2 text-xs text-muted">For people you add and people who sign up. Accounts that exist stay as they are; change those under People. New admins start without limits.</p>
      <LimitsForm
        key={JSON.stringify(saved.new_accounts)}
        reach={saved.new_accounts?.reach || 'open'}
        limits={saved.new_accounts?.limits || {}}
        onSave={async (reach, limits) => {
          try {
            setSaved(await api<ServerSettings>('PATCH', '/admin/settings', { body: { new_accounts: { reach, limits } } }))
            toast('Saved for new accounts.', 'info')
          } catch (err) {
            showError(err)
          }
        }}
      />
    </section>
    </div>
  )
}

type BlockedList = { version: string; categories: Record<string, Category | string>; hosts: BlockedEntry[] }

function ActionBadge({ action, decrypts = false }: { action: Action; decrypts?: boolean }) {
  return action === 'refuse' ? (
    <span className="rounded-full bg-red-100 px-2 py-0.5 text-xs font-medium text-red-800 dark:bg-red-950 dark:text-red-200">Refused</span>
  ) : decrypts ? (
    // Allowed, but it terminates TLS: the lock shows red (spec §5.4).
    <span className="rounded-full bg-red-100 px-2 py-0.5 text-xs font-medium text-red-800 dark:bg-red-950 dark:text-red-200">Warning · decrypts</span>
  ) : (
    <span className="rounded-full bg-amber-100 px-2 py-0.5 text-xs font-medium text-amber-900 dark:bg-amber-950 dark:text-amber-200">Warning</span>
  )
}

/**
 * The third-party list as this server uses it (spec §5.4). Refuse
 * categories are never contacted; warn categories are allowed and shown to
 * people. Built-in entries are locked; admins can add hosts and remove
 * their own.
 */
function BlockedHosts() {
  const [list, setList] = useState<BlockedList | null>(null)
  const [q, setQ] = useState('')
  const [adding, setAdding] = useState(false)
  const [busy, setBusy] = useState('')
  const load = async () => {
    try {
      const l = await api<BlockedList>('GET', '/blocked-hosts')
      setServerList(l) // used by this client right away
      setList(l)
    } catch (err) {
      showError(err)
    }
  }
  useEffect(() => {
    void load()
  }, [])
  async function remove(e: BlockedEntry) {
    const ok = await confirmAction({
      title: `Remove ${e.host}?`,
      body: 'Chat clients and this server will treat it like any other host again.',
      action: 'Remove',
      danger: true,
    })
    if (!ok) return
    setBusy(e.host)
    try {
      await api('DELETE', `/admin/blocked-hosts/${enc(e.host)}`)
      toast(`${e.host} is no longer on the list.`, 'info')
      await load()
    } catch (err) {
      showError(err)
    } finally {
      setBusy('')
    }
  }
  if (!list)
    return (
      <div className="flex justify-center py-10 text-muted">
        <Spinner />
      </div>
    )
  const info = categoryInfo()
  const needle = q.trim().toLowerCase()
  const shown = needle
    ? list.hosts.filter((h) => h.host.includes(needle) || h.category.includes(needle) || (h.note || '').toLowerCase().includes(needle))
    : list.hosts
  const cats = Object.keys(info)
  for (const h of list.hosts) if (!cats.includes(h.category)) cats.push(h.category)
  // Refused categories first, then warnings.
  cats.sort((a, b) => (actionOf(a) === actionOf(b) ? 0 : actionOf(a) === 'refuse' ? -1 : 1))
  const custom = list.hosts.filter((h) => h.custom).length
  const refusedN = list.hosts.filter((h) => actionOf(h.category) === 'refuse').length
  return (
    <div>
      <p className="mb-3 text-sm text-muted">
        <strong className="font-medium text-fg">Refused</strong> hosts are never contacted, and requests through them are turned away, like plaintext.{' '}
        <strong className="font-medium text-fg">Warning</strong> hosts (tunnels, app hosting, cloud) are allowed, but people are told their messages pass
        through them. An entry covers the domain and all its subdomains. List {list.version}: {refusedN} refused, {list.hosts.length - refusedN} warnings
        {custom ? `, ${custom} added here` : ''}.
      </p>
      <div className="mb-3 flex flex-wrap items-center gap-2">
        <div className="relative min-w-48 flex-1">
          <Icon name="search" className="pointer-events-none absolute left-3.5 top-1/2 size-4 -translate-y-1/2 text-muted" />
          <input
            type="search"
            className="field pl-10"
            placeholder="Search hosts"
            aria-label="Search blocked hosts"
            value={q}
            onChange={(e) => setQ(e.target.value)}
            autoCapitalize="none"
            autoCorrect="off"
            spellCheck={false}
          />
        </div>
        <button type="button" className="btn-primary" onClick={() => setAdding((a) => !a)} aria-expanded={adding}>
          <Icon name="plus" className="size-4" /> Add a host
        </button>
      </div>
      {adding && (
        <AddBlockedHost
          categories={cats}
          onDone={async () => {
            setAdding(false)
            await load()
          }}
        />
      )}
      {shown.length === 0 && <p className="py-6 text-center text-sm text-muted">No host matches “{q}”.</p>}
      <div className="space-y-5">
        {cats.map((c) => {
          const hosts = shown.filter((h) => h.category === c)
          if (!hosts.length) return null
          const action = actionOf(c)
          const warn = action === 'warn'
          return (
            <section key={c} aria-label={categoryTitle(c)} className={warn ? 'border-l-2 border-amber-400 pl-3' : 'border-l-2 border-red-400 pl-3'}>
              <h3 className="flex flex-wrap items-center gap-2 text-sm font-semibold">
                {categoryTitle(c)} <span className="font-normal text-muted">· {hosts.length}</span>
                <ActionBadge action={action} decrypts={levelOf(c) === 'compromised'} />
              </h3>
              {info[c]?.why && <p className="mt-0.5 text-xs text-muted">{info[c].why}</p>}
              <ul className="mt-2 flex flex-wrap gap-1.5">
                {hosts.map((h) =>
                  h.custom ? (
                    <li key={h.host} className="inline-flex items-center gap-1 rounded-full border border-accent bg-accent-soft py-0.5 pl-2.5 pr-0.5 text-xs" title={h.note || undefined}>
                      <span className="font-medium">{h.host}</span>
                      <span className="text-muted">· added{h.note ? `: ${h.note}` : ''}</span>
                      <button type="button" className="icon-btn size-7" aria-label={`Remove ${h.host}`} onClick={() => remove(h)} disabled={busy === h.host}>
                        {busy === h.host ? <Spinner className="size-3.5" /> : <Icon name="close" className="size-3.5" />}
                      </button>
                    </li>
                  ) : (
                    <li
                      key={h.host}
                      className={`inline-flex items-center gap-1 rounded-full px-2.5 py-1 text-xs ${warn ? 'bg-amber-50 text-amber-950 dark:bg-amber-950/60 dark:text-amber-100' : 'bg-raised'}`}
                      title="Built-in: can’t be removed"
                    >
                      <Icon name="lock" className="size-3 opacity-60" />
                      <span>{h.host}</span>
                      <span className="sr-only">(built-in)</span>
                    </li>
                  ),
                )}
              </ul>
            </section>
          )
        })}
      </div>
    </div>
  )
}

function AddBlockedHost({ categories, onDone }: { categories: string[]; onDone: () => Promise<void> }) {
  const [host, setHost] = useState('')
  const [category, setCategory] = useState(categories.includes('telemetry') ? 'telemetry' : categories[0] || '')
  const [note, setNote] = useState('')
  const [busy, setBusy] = useState(false)
  const h = normalizeHost(host.includes('/') && !host.includes('://') ? host.split('/')[0] : host)
  const why = categoryInfo()[category]?.why
  async function submit(e: FormEvent) {
    e.preventDefault()
    setBusy(true)
    try {
      await api('PUT', `/admin/blocked-hosts/${enc(h)}`, { body: { category, ...(note.trim() ? { note: note.trim() } : {}) } })
      toast(actionOf(category) === 'refuse' ? `${h} is refused now.` : `${h} now shows a warning.`, 'info')
      await onDone()
    } catch (err) {
      showError(err)
    } finally {
      setBusy(false)
    }
  }
  return (
    <form onSubmit={submit} className="mb-4 grid gap-3 rounded-xl border border-line p-4 sm:grid-cols-3">
      <div>
        <label htmlFor="block-host" className="label">
          Host
        </label>
        <input
          id="block-host"
          className="field"
          placeholder="tracker.example"
          value={host}
          onChange={(e) => setHost(e.target.value)}
          autoCapitalize="none"
          autoCorrect="off"
          spellCheck={false}
          autoComplete="off"
          required
          autoFocus
        />
      </div>
      <div>
        <label htmlFor="block-cat" className="label">
          Category
        </label>
        <select id="block-cat" className="field" value={category} onChange={(e) => setCategory(e.target.value)}>
          {categories.map((c) => (
            <option key={c} value={c}>
              {categoryTitle(c)} ({actionOf(c) === 'refuse' ? 'refused' : 'warning'})
            </option>
          ))}
        </select>
      </div>
      <div>
        <label htmlFor="block-note" className="label">
          Note <span className="font-normal">(optional)</span>
        </label>
        <input id="block-note" className="field" value={note} onChange={(e) => setNote(e.target.value)} maxLength={200} autoComplete="off" />
      </div>
      <div className="flex flex-wrap items-center gap-3 sm:col-span-3">
        <span className="flex-1 text-xs text-muted">
          <ActionBadge action={actionOf(category)} /> {why} Covers {h || 'the host'} and all its subdomains.
        </span>
        <button type="submit" className="btn-primary" disabled={busy || !h.includes('.')}>
          {busy && <Spinner className="size-4" />} Add
        </button>
      </div>
    </form>
  )
}

// --- Federation (spec §12.2): pairing with other HFCP servers ---

interface Peer {
  domain: string
  url: string
  fingerprint: string
  sas: string
  trust: 'paired' | 'open'
  status: 'paired' | 'disabled'
  version: string | null
  last_ok: string | null
  last_error: string | null
  warning?: { why: string }
}

function Federation() {
  const [peers, setPeers] = useState<Peer[] | null>(null)
  const [off, setOff] = useState('')
  const [invite, setInvite] = useState('')
  const [code, setCode] = useState('')
  const [busy, setBusy] = useState('')
  const load = async () => {
    try {
      setPeers(await api<Peer[]>('GET', '/admin/federation/peers'))
      setOff('')
    } catch (err) {
      setOff(err instanceof Error ? err.message : String(err))
      setPeers([])
    }
  }
  useEffect(() => {
    void load()
  }, [])
  async function makeInvite() {
    setBusy('invite')
    try {
      const r = await api<{ invite: string }>('POST', '/admin/federation/invites', { body: {} })
      setInvite(r.invite)
    } catch (err) {
      showError(err)
    } finally {
      setBusy('')
    }
  }
  async function pair(e: FormEvent) {
    e.preventDefault()
    setBusy('pair')
    try {
      const p = await api<Peer>('POST', '/admin/federation/peers', { body: { invite: code.trim() } })
      setCode('')
      toast(`Paired with ${p.domain}. Compare the code ${p.sas} with its admin.`, 'info')
      await load()
    } catch (err) {
      showError(err)
    } finally {
      setBusy('')
    }
  }
  async function setStatus(p: Peer, status: Peer['status']) {
    setBusy(p.domain)
    try {
      await api('PATCH', `/admin/federation/peers/${enc(p.domain)}`, { body: { status } })
      await load()
    } catch (err) {
      showError(err)
    } finally {
      setBusy('')
    }
  }
  async function remove(p: Peer) {
    const ok = await confirmAction({
      title: `Remove ${p.domain}?`,
      body: 'Conversations it hosts stay readable here but stop changing. You can pair again later.',
      action: 'Remove',
      danger: true,
    })
    if (!ok) return
    setBusy(p.domain)
    try {
      await api('DELETE', `/admin/federation/peers/${enc(p.domain)}`)
      await load()
    } catch (err) {
      showError(err)
    } finally {
      setBusy('')
    }
  }
  if (!peers)
    return (
      <div className="flex justify-center py-10 text-muted">
        <Spinner />
      </div>
    )
  if (off) return <p className="py-6 text-sm text-muted">Federation isn’t available: {off}</p>
  return (
    <div className="space-y-5">
      <p className="text-sm text-muted">
        Pair with another HFCP server so people on both can share conversations. One admin makes an invite and sends it to the other admin, who pastes it
        here. Then you both see a six-digit code: read it to each other by phone or in person. If the codes differ, remove the server and pair again.
      </p>
      <section aria-label="Invite another server" className="space-y-2">
        <button type="button" className="btn-primary" onClick={makeInvite} disabled={busy === 'invite'}>
          <Icon name="plus" className="size-4" /> Make an invite
        </button>
        {invite && (
          <div className="space-y-1">
            <textarea className="field h-24 font-mono text-xs" readOnly value={invite} aria-label="Invite" onFocus={(e) => e.currentTarget.select()} />
            <p className="text-xs text-muted">Valid once, for 24 hours. Send it to the other server’s admin.</p>
          </div>
        )}
      </section>
      <form onSubmit={pair} className="space-y-2" aria-label="Pair with an invite">
        <label className="block text-sm font-medium" htmlFor="fed-invite">
          Pair with an invite from another server
        </label>
        <textarea
          id="fed-invite"
          className="field h-20 font-mono text-xs"
          value={code}
          onChange={(e) => setCode(e.target.value)}
          placeholder="hfcpfed1:…"
          autoCapitalize="none"
          autoCorrect="off"
          spellCheck={false}
        />
        <button type="submit" className="btn-primary" disabled={!code.trim() || busy === 'pair'}>
          Pair
        </button>
      </form>
      <section aria-label="Servers">
        <h3 className="mb-2 text-sm font-semibold">Servers</h3>
        {peers.length === 0 && <p className="text-sm text-muted">No other servers yet.</p>}
        <ul className="space-y-2">
          {peers.map((p) => (
            <li key={p.domain} className="rounded-xl border border-line p-3 text-sm">
              <div className="flex flex-wrap items-center gap-2">
                <span className="font-semibold">{p.domain}</span>
                <span className="rounded-full bg-raised px-2 py-0.5 text-xs">
                  {p.trust === 'paired' ? 'Paired' : 'Unverified (open)'}
                  {p.status === 'disabled' ? ' · disabled' : ''}
                </span>
                <span className="flex-1" />
                <button
                  type="button"
                  className="btn-secondary"
                  disabled={busy === p.domain}
                  onClick={() => setStatus(p, p.status === 'paired' ? 'disabled' : 'paired')}
                >
                  {p.status === 'paired' ? 'Disable' : 'Enable'}
                </button>
                <button type="button" className="btn-secondary" disabled={busy === p.domain} onClick={() => remove(p)}>
                  Remove
                </button>
              </div>
              {p.sas && (
                <p className="mt-1">
                  Code: <span className="font-mono font-semibold tracking-wider">{p.sas}</span>
                </p>
              )}
              <p className="mt-1 break-all text-xs text-muted">
                {p.url} · key {p.fingerprint}
                {p.version ? ` · protocol ${p.version}` : ''}
              </p>
              <p className="mt-1 text-xs text-muted">
                {p.last_error ? `Last error: ${p.last_error}` : p.last_ok ? `Last synced ${fmtListTime(p.last_ok)}` : 'Not synced yet'}
              </p>
              {p.warning && <p className="mt-1 text-xs text-amber-700 dark:text-amber-300">{p.warning.why}</p>}
            </li>
          ))}
        </ul>
      </section>
    </div>
  )
}
