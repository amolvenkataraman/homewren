// SPDX-License-Identifier: AGPL-3.0-or-later
//
// Children.tsx: children's accounts (spec §6.13). For guardians: who waits
// for a yes, and each child's stage, rules, quiet hours and people. For the
// child: the same rules, in plain words, with who set them. The server
// enforces all of it; these screens only show and change it.

import { useEffect, useState, type FormEvent, type ReactNode } from 'react'
import { api } from '../lib/api'
import { S, refreshChildren, useStore } from '../lib/store'
import {
  STAGES,
  CALLS,
  alwaysReachable,
  approvalText,
  clock,
  logText,
  nameOf,
  orList,
  quietText,
  ruleLines,
  stageName,
  type Approval,
  type Child,
  type ChildPerson,
  type QuietTimes,
  type Stage,
} from '../lib/children'
import { displayAddr } from '../lib/reach'
import { networkLabel } from '../lib/features'
import { fmtListTime, fmtSeparator } from '../lib/text'
import type { User } from '../lib/types'
import { Avatar, CloseButton, confirmAction, Icon, Modal, showError, Spinner, toast } from './ui'

const enc = encodeURIComponent
const zone = () => Intl.DateTimeFormat().resolvedOptions().timeZone

// ---------------------------------------------------------------------------
// Approvals

/** "Approvals" above the conversation list, while a child of mine waits. */
export function ApprovalsButton() {
  useStore()
  const [open, setOpen] = useState(false)
  const n = S.approvals.length
  if (!n && !open) return null
  return (
    <>
      <button type="button" onClick={() => setOpen(true)} className="flex min-h-11 w-full items-center gap-3 rounded-xl px-3 text-left text-sm hover:bg-raised">
        <Icon name="users" className="size-5 text-muted" />
        <span className="flex-1 font-medium">For {orList([...new Set(S.approvals.map((a) => nameOf(a.child)))].sort(), 'and')}</span>
        <span className="rounded-full bg-accent-soft px-2 py-0.5 text-xs font-semibold">{n}</span>
      </button>
      <Modal open={open} onClose={() => setOpen(false)} label="Approvals">
        <div className="flex items-center justify-between">
          <h2 className="text-lg font-semibold">Approvals</h2>
          <CloseButton />
        </div>
        <p className="mt-1 text-sm text-muted">A child hears from someone new only after you approve. You see who it is, not what they wrote.</p>
        <Approvals list={S.approvals} empty="Nothing is waiting." />
      </Modal>
    </>
  )
}

function Approvals({ list, empty }: { list: Approval[]; empty?: string }) {
  if (!list.length) return empty ? <p className="py-6 text-center text-sm text-muted">{empty}</p> : null
  return (
    <ul className="mt-4 space-y-2">
      {list.map((a) => (
        <ApprovalRow key={a.kind + a.child.addr + (a.conv || a.people[0]?.addr)} a={a} />
      ))}
    </ul>
  )
}

function ApprovalRow({ a }: { a: Approval }) {
  const [busy, setBusy] = useState('')
  const first = a.people[0]
  async function decide(decision: 'approve' | 'later' | 'block') {
    setBusy(decision)
    try {
      await api('POST', '/approvals', { body: { child: a.child.addr, ...(a.conv ? { conv: a.conv } : { addr: first?.addr }), ...(a.kind === 'trusted' ? { kind: a.kind } : {}), decision } })
      await refreshChildren()
    } catch (err) {
      showError(err)
    } finally {
      setBusy('')
    }
  }
  return (
    <li className="rounded-xl border border-line p-3">
      <div className="flex items-start gap-3">
        <Avatar name={first ? nameOf(first) : a.title || '?'} seed={first?.addr || a.conv || ''} size="sm" />
        <div className="min-w-0 flex-1">
          <p className="text-sm font-medium">{approvalText(a)}</p>
          <ul className="mt-0.5 text-xs text-muted">
            {a.people.map((p) => (
              <li key={p.addr} className="truncate">
                {/[@/]/.test(p.addr) ? `${displayAddr(p.addr)} · ${networkLabel(p.network || 'hfcp')}` : 'On this server'}
              </li>
            ))}
          </ul>
        </div>
      </div>
      <div className="mt-3 flex flex-wrap justify-end gap-2">
        {(['block', 'later', 'approve'] as const).filter((d) => d !== 'block' || a.kind !== 'trusted').map((d) => (
          <button key={d} type="button" className={(d === 'approve' ? 'btn-primary' : 'btn-secondary') + ' max-sm:flex-1 max-sm:px-2 whitespace-nowrap'} disabled={!!busy} onClick={() => decide(d)}>
            {busy === d && <Spinner className="size-4" />}
            {{ block: 'Block', later: 'Not now', approve: 'Approve' }[d]}
          </button>
        ))}
      </div>
    </li>
  )
}

// ---------------------------------------------------------------------------
// A guardian's page

export function ChildrenDialog({ open, onClose, start }: { open: boolean; onClose: () => void; start?: string }) {
  useStore()
  const [addr, setAddr] = useState(start || '')
  const child = S.children.find((c) => c.addr === addr) || S.children[0]
  return (
    <Modal
      open={open}
      onClose={onClose}
      label="Children"
      size="lg"
      head={
        <>
          <div className="flex items-center justify-between">
            <h2 className="text-lg font-semibold">Children</h2>
            <CloseButton />
          </div>
          {S.children.length > 1 && (
            <div role="tablist" aria-label="Children" className="mt-4 inline-flex flex-wrap gap-1 rounded-xl bg-raised p-1">
              {S.children.map((c) => (
                <button
                  key={c.addr}
                  type="button"
                  role="tab"
                  aria-selected={c.addr === child?.addr}
                  onClick={() => setAddr(c.addr)}
                  className={`min-h-10 rounded-lg px-4 text-sm font-medium transition-colors ${c.addr === child?.addr ? 'bg-panel text-fg shadow-sm' : 'text-muted hover:text-fg'}`}
                >
                  {nameOf(c)}
                </button>
              ))}
            </div>
          )}
        </>
      }
    >
      <div className="space-y-7">
        {child ? <ChildSettings key={child.addr} c={child} /> : <p className="py-6 text-center text-sm text-muted">No child's account. An admin makes one under Server administration.</p>}
      </div>
    </Modal>
  )
}

function Section({ title, children }: { title: string; children: ReactNode }) {
  return (
    <section>
      <h3 className="mb-2.5 text-xs font-semibold uppercase tracking-wide text-muted">{title}</h3>
      {children}
    </section>
  )
}

function QuietLines({ q }: { q: QuietTimes }) {
  return (
    <>
      <p>{quietText({ from: q.from, to: q.to })}</p>
      {q.weekend && <p>Fri and Sat {quietText(q.weekend)}</p>}
    </>
  )
}

function ChildSettings({ c }: { c: Child }) {
  const [busy, setBusy] = useState(false)
  const waiting = S.approvals.filter((a) => a.child.addr === c.addr)
  const name = nameOf(c)
  async function send(method: 'PATCH' | 'PUT' | 'DELETE', path: string, body?: unknown): Promise<boolean> {
    setBusy(true)
    try {
      await api(method, `/children/${enc(c.addr)}${path}`, body ? { body } : {})
      await refreshChildren()
      return true
    } catch (err) {
      showError(err)
      return false
    } finally {
      setBusy(false)
    }
  }
  const patch = (body: Record<string, unknown>) => send('PATCH', '', body)
  return (
    <>
      {waiting.length > 0 && (
        <Section title="Waiting for you">
          <div className="-mt-4 flow-root">
            <Approvals list={waiting} />
          </div>
        </Section>
      )}
      <Section title={`Who ${name} can talk to`}>
        <div role="radiogroup" aria-label="Stage" className="grid gap-2 sm:grid-cols-2">
          {STAGES.map((s) => (
            <label key={s.stage} className={`flex cursor-pointer gap-3 rounded-xl border p-3 ${c.stage === s.stage ? 'border-accent bg-accent-soft' : 'border-line hover:bg-raised'}`}>
              <input type="radio" name={`stage-${c.addr}`} className="mt-1 size-4 shrink-0 accent-[var(--c-accent)]" checked={c.stage === s.stage} disabled={busy} onChange={() => patch({ stage: s.stage })} />
              <span>
                <span className="block text-sm font-medium">{s.name}</span>
                <span className="block text-xs text-muted">{s.text}</span>
              </span>
            </label>
          ))}
        </div>
        <div className="mt-3 divide-y divide-line rounded-xl border border-line">
          {c.stage !== 'near_adult' && (
            <Toggle on={c.rules.group_people} disabled={busy} onChange={(v) => patch({ group_people: v })} label="People from groups you approved" text="They can write, and new people in those groups are fine." />
          )}
          {c.stage !== 'near_adult' && (
            <Toggle on={c.rules.paired} disabled={busy} onChange={(v) => patch({ paired: v })} label="Everyone on paired servers" text="Servers your admin paired with this one." />
          )}
          <Toggle on={c.rules.links} disabled={busy} onChange={(v) => patch({ links: v })} label="Bots and other networks" text={`Let ${name} connect Matrix and others. New people there still follow the rules above.`} />
          <label className="flex min-h-11 flex-wrap items-center gap-x-3 gap-y-2 px-3 py-2.5">
            <span className="min-w-0 flex-1 basis-48">
              <span className="block text-sm font-medium">Calls</span>
              <span className="block text-xs text-muted">Guardians and the trusted adult can always call.</span>
            </span>
            <select className="ml-auto min-h-10 max-w-full rounded-lg border border-line bg-bg px-2 !text-sm text-fg" value={c.rules.calls} disabled={busy} onChange={(e) => patch({ calls: e.target.value })}>
              {CALLS.map((x) => (
                <option key={x.calls} value={x.calls}>
                  {x.name}
                </option>
              ))}
            </select>
          </label>
          <label className="flex min-h-11 flex-wrap items-center gap-x-3 gap-y-2 px-3 py-2.5">
            <span className="min-w-0 flex-1 basis-48">
              <span className="block text-sm font-medium">Attachments</span>
              <span className="block text-xs text-muted">Photos, voice messages and files, sent and opened. Guardians and the trusted adult always can.</span>
            </span>
            <select className="ml-auto min-h-10 max-w-full rounded-lg border border-line bg-bg px-2 !text-sm text-fg" value={c.rules.files} disabled={busy} onChange={(e) => patch({ files: e.target.value })}>
              {CALLS.map((x) => (
                <option key={x.calls} value={x.calls}>
                  {x.name}
                </option>
              ))}
            </select>
          </label>
        </div>
      </Section>
      <Section title="Quiet hours">
        <QuietHours c={c} busy={busy} patch={patch} />
      </Section>
      <Section title="People">
        <People c={c} busy={busy} send={send} />
      </Section>
      <Section title={`What ${name} sees`}>
        <p className="text-sm text-muted">
          {name} reads these rules under Your rules, with who set them and every change below. You decide who, not what: nobody is shown {name}'s messages here. The server's admin can read
          everything on it, like everyone else's.
        </p>
        <Log c={c} />
      </Section>
      <div className="border-t border-line pt-4">
        <button
          type="button"
          className="btn-secondary"
          disabled={busy}
          onClick={async () => {
            const ok = await confirmAction({
              title: `End ${name}'s child's account?`,
              body: 'It becomes an ordinary account: no approvals and no quiet hours. Who you approved or blocked is forgotten.',
              action: 'End it',
              danger: true,
            })
            if (ok && (await send('DELETE', ''))) toast(`${name} now has an ordinary account.`, 'info')
          }}
        >
          End the child's account
        </button>
      </div>
    </>
  )
}

function Toggle({ on, label, text, disabled, onChange }: { on: boolean; label: string; text: string; disabled?: boolean; onChange: (v: boolean) => void }) {
  return (
    <label className="flex min-h-11 cursor-pointer items-center gap-3 px-3 py-2.5">
      <span className="min-w-0 flex-1">
        <span className="block text-sm font-medium">{label}</span>
        <span className="block text-xs text-muted">{text}</span>
      </span>
      <input type="checkbox" className="size-5 accent-[var(--c-accent)]" checked={on} disabled={disabled} onChange={(e) => onChange(e.target.checked)} />
    </label>
  )
}

function QuietHours({ c, busy, patch }: { c: Child; busy: boolean; patch: (b: Record<string, unknown>) => Promise<boolean> }) {
  const h = c.quiet.hours
  const [edit, setEdit] = useState<QuietTimes | null>(null)
  const set = (q: QuietTimes | null) => patch({ quiet: q, time_zone: zone() })
  const always = alwaysReachable(c)
  const name = nameOf(c)
  if (edit)
    return (
      <form
        className="space-y-3 rounded-xl border border-line p-3"
        onSubmit={async (e) => {
          e.preventDefault()
          if (await set(edit)) setEdit(null)
        }}
      >
        <Times label="Every night" value={edit} onChange={(v) => setEdit({ ...edit, ...v })} />
        <label className="flex min-h-11 items-center gap-2 text-sm">
          <input
            type="checkbox"
            className="size-5 accent-[var(--c-accent)]"
            checked={!!edit.weekend}
            onChange={(e) => setEdit({ ...edit, weekend: e.target.checked ? { from: '22:00', to: '08:00' } : undefined })}
          />
          Other times on Friday and Saturday nights
        </label>
        {edit.weekend && <Times label="Friday and Saturday" value={edit.weekend} onChange={(v) => setEdit({ ...edit, weekend: v })} />}
        <div className="flex justify-end gap-2">
          {h && (
            <button type="button" className="btn-secondary mr-auto max-sm:px-3" disabled={busy} onClick={async () => (await set(null)) && setEdit(null)}>
              Turn off
            </button>
          )}
          <button type="button" className="btn-secondary" onClick={() => setEdit(null)}>
            Cancel
          </button>
          <button type="submit" className="btn-primary" disabled={busy}>
            Save
          </button>
        </div>
      </form>
    )
  return (
    <div className="rounded-xl border border-line p-3">
      <div className="flex flex-wrap items-center gap-2">
        <div className="min-w-0 flex-1 max-sm:basis-full">
          <div className="text-sm font-medium">{h ? <QuietLines q={h} /> : 'No quiet hours'}</div>
          <p className="text-xs text-muted">
            {!h
              ? `Set times when ${name} can't send and nothing rings.`
              : c.quiet.off_until
                ? `Lifted until ${clock(c.quiet.off_until, c.quiet.time_zone)}`
                : c.quiet.now
                  ? `Quiet now, until ${clock(c.quiet.until, c.quiet.time_zone)}`
                  : `${name} can't send, and nothing rings. Messages wait.`}
          </p>
        </div>
        {h && (
          <button type="button" className="btn-secondary max-sm:px-3" disabled={busy} onClick={() => patch({ stay_up: !c.quiet.off_until })}>
            {c.quiet.off_until ? 'Put them back' : 'Lift for tonight'}
          </button>
        )}
        <button type="button" className="btn-secondary max-sm:px-3" disabled={busy} onClick={() => setEdit(h || { from: '21:00', to: '07:00' })}>
          {h ? 'Change' : 'Set'}
        </button>
      </div>
      {h && (
        <p className="mt-2 border-t border-line pt-2 text-xs text-muted">
          Always reachable: {always.map(nameOf).join(', ')}. This server can't call emergency numbers: use a phone.
        </p>
      )}
    </div>
  )
}

function Times({ label, value, onChange }: { label: string; value: { from: string; to: string }; onChange: (v: { from: string; to: string }) => void }) {
  const field = 'min-h-11 rounded-xl border border-line bg-bg px-3 text-fg'
  return (
    <fieldset className="flex flex-wrap items-center gap-2 text-sm">
      <legend className="label">{label}</legend>
      <input type="time" required className={field} aria-label={`${label}, from`} value={value.from} onChange={(e) => onChange({ from: e.target.value, to: value.to })} />
      <span className="text-muted">to</span>
      <input type="time" required className={field} aria-label={`${label}, to`} value={value.to} onChange={(e) => onChange({ from: value.from, to: e.target.value })} />
    </fieldset>
  )
}

// ---------------------------------------------------------------------------
// People

type Send = (method: 'PATCH' | 'PUT' | 'DELETE', path: string, body?: unknown) => Promise<boolean>

const STATE_TEXT = { asked: 'Waiting for you', approved: 'Approved', later: 'Not now', blocked: 'Blocked' } as const

function People({ c, busy, send }: { c: Child; busy: boolean; send: Send }) {
  const [adding, setAdding] = useState<'' | 'person' | 'trusted'>('')
  const name = nameOf(c)
  const known = c.people.filter((p) => p.state !== 'asked')
  return (
    <div>
      {known.length > 0 && (
        <ul className="divide-y divide-line rounded-xl border border-line">
          {known.map((p) => (
            <PersonRow key={p.addr} p={p} busy={busy} send={send} child={name} />
          ))}
        </ul>
      )}
      {!known.length && <p className="text-sm text-muted">Nobody from outside yet. Everyone on this server can always talk to {name}.</p>}
      {adding ? (
        <AddPerson c={c} trusted={adding === 'trusted'} busy={busy} send={send} onDone={() => setAdding('')} />
      ) : (
        <div className="mt-3 flex flex-wrap gap-2">
          <button type="button" className="btn-secondary" onClick={() => setAdding('person')}>
            <Icon name="plus" className="size-4" /> Add someone
          </button>
          {c.people.filter((p) => p.trusted).length < 2 && (
            <button type="button" className="btn-ghost" onClick={() => setAdding('trusted')}>
              Add a trusted adult
            </button>
          )}
        </div>
      )}
    </div>
  )
}

function PersonRow({ p, busy, send, child }: { p: ChildPerson; busy: boolean; send: Send; child: string }) {
  const home = !p.addr.includes('@') && !p.addr.includes('/')
  const value = p.state === 'approved' && p.always ? 'always' : p.state
  async function change(v: string) {
    if (v === 'forget') return void send('DELETE', '/people', { addr: p.addr })
    await send('PUT', '/people', v === 'always' ? { addr: p.addr, state: 'approved', always: true } : { addr: p.addr, state: v, always: v === 'approved' ? false : undefined })
  }
  async function removeTrusted() {
    const ok = await confirmAction({
      title: `Remove ${nameOf(p)} as ${child}'s trusted adult?`,
      body: `${home ? `Quiet hours apply to ${nameOf(p)} again.` : `${nameOf(p)} is blocked at once: no messages or calls.`} ${child} is told that you did this and when, and can ask for someone else.`,
      action: 'Remove',
      danger: true,
    })
    if (ok) await send('DELETE', '/trusted', { addr: p.addr })
  }
  return (
    <li className="flex min-h-14 flex-wrap items-center gap-x-3 gap-y-2 px-3 py-2">
      <Avatar name={nameOf(p)} seed={p.addr} size="sm" />
      <div className="min-w-0 flex-1 basis-40">
        <p className="truncate text-sm font-medium">{nameOf(p)}</p>
        <p className="truncate text-xs text-muted">{home ? 'On this server' : (p.display_name ? displayAddr(p.addr) + ' · ' : '') + networkLabel(p.network || 'hfcp')}</p>
      </div>
      {p.trusted ? (
        <span className="ml-auto flex shrink-0 items-center gap-1">
          <span className="rounded-full bg-accent-soft px-2.5 py-1 text-xs font-medium">Trusted adult</span>
          <button type="button" className="icon-btn" disabled={busy} onClick={removeTrusted} aria-label={`Remove ${nameOf(p)} as trusted adult`} title="Remove as trusted adult">
            <Icon name="close" />
          </button>
        </span>
      ) : (
        <select
          className="ml-auto min-h-10 max-w-44 shrink-0 rounded-lg border border-line bg-bg px-2 !text-sm text-fg"
          value={value}
          disabled={busy}
          onChange={(e) => change(e.target.value)}
          aria-label={`${nameOf(p)} and ${child}`}
        >
          {p.state === 'later' && <option value="later">{STATE_TEXT.later}</option>}
          {!home && <option value="approved">{STATE_TEXT.approved}</option>}
          <option value="always">Always reachable</option>
          {!home && <option value="blocked">{STATE_TEXT.blocked}</option>}
          <option value="forget">Remove from list</option>
        </select>
      )}
    </li>
  )
}

function AddPerson({ c, trusted, busy, send, onDone }: { c: Child; trusted: boolean; busy: boolean; send: Send; onDone: () => void }) {
  const [addr, setAddr] = useState('')
  const [users, setUsers] = useState<User[]>([])
  const name = nameOf(c)
  useEffect(() => {
    api<User[]>('GET', '/users', { query: { q: '' } })
      .then((l) => setUsers((l || []).filter((u) => !u.kind && u.addr !== c.addr)))
      .catch(() => {})
  }, [c.addr])
  async function add(ev: FormEvent) {
    ev.preventDefault()
    const at = addr.trim()
    const home = users.some((u) => u.addr === at.toLowerCase())
    if (trusted) {
      const ok = await confirmAction({
        title: `Make ${at} ${name}'s trusted adult?`,
        body: `${name} can always reach them, also in quiet hours. Quiet hours, stages and blocks don't touch them. You can remove them any time, and ${name} is told.`,
        action: 'Add trusted adult',
      })
      if (!ok) return
    }
    if (await send('PUT', '/people', { addr: at, state: 'approved', trusted, ...(home || trusted ? { always: true } : {}) })) onDone()
  }
  return (
    <form onSubmit={add} className="mt-3 rounded-xl border border-line p-3">
      <label htmlFor="child-person" className="label">
        {trusted ? 'Trusted adult: a grandparent, a teacher, an aunt' : 'Who may talk to ' + name}
      </label>
      <input
        id="child-person"
        className="field"
        value={addr}
        onChange={(e) => setAddr(e.target.value)}
        placeholder="name@their-server.example"
        list="child-home"
        autoCapitalize="none"
        autoCorrect="off"
        spellCheck={false}
        autoFocus
      />
      <datalist id="child-home">
        {users.map((u) => (
          <option key={u.id} value={u.addr}>
            {u.display_name}
          </option>
        ))}
      </datalist>
      <p className="mt-1.5 text-xs text-muted">
        {trusted
          ? `Someone ${name} can turn to without you. You can remove them, and ${name} is told if you do. Their messages are stored here like all others, so the admin could read them.`
          : 'Someone at home is added to those quiet hours never stop.'}
      </p>
      <div className="mt-3 flex justify-end gap-2">
        <button type="button" className="btn-secondary" onClick={onDone}>
          Cancel
        </button>
        <button type="submit" className="btn-primary" disabled={busy || !addr.trim()}>
          {trusted ? 'Add trusted adult' : 'Approve'}
        </button>
      </div>
    </form>
  )
}

function Log({ c }: { c: Child }) {
  const [all, setAll] = useState(false)
  if (!c.log.length) return null
  const shown = all ? c.log : c.log.slice(0, 4)
  return (
    <>
      <ul className="mt-3 space-y-1.5 text-sm">
        {shown.map((l, i) => (
          <li key={i} className="flex gap-3">
            <span className="w-20 shrink-0 text-xs leading-5 text-muted">{fmtListTime(l.at)}</span>
            <span className="min-w-0 flex-1">
              {l.by ? nameOf(l.by) : 'Someone'} {logText(l)}
            </span>
          </li>
        ))}
      </ul>
      {c.log.length > 4 && (
        <button type="button" className="btn-ghost -ml-3 mt-1 text-sm" onClick={() => setAll(!all)}>
          {all ? 'Show less' : 'Show all changes'}
        </button>
      )}
    </>
  )
}

// ---------------------------------------------------------------------------
// The child's page

// The removal of a trusted adult stays under the account name until the
// child opened their rules in this browser (and in the rules after that).
const SEEN = 'homewren.trustRemovedSeen'
function lastSeen(): string {
  try {
    return localStorage.getItem(SEEN) || ''
  } catch {
    return ''
  }
}
function markSeen(at: string): string {
  try {
    localStorage.setItem(SEEN, at)
  } catch {
    // private mode: seen until the page reloads
  }
  return at
}

/** Under the account name: that quiet hours are on, and the way to the rules. */
export function MyRulesButton() {
  useStore()
  const [open, setOpen] = useState(false)
  const [seen, setSeen] = useState(lastSeen)
  const c = S.child
  if (!c) return null
  const news = !!c.trust_removed && c.trust_removed.at !== seen
  function show() {
    setOpen(true)
    if (c?.trust_removed) setSeen(markSeen(c.trust_removed.at))
  }
  return (
    <>
      {news && c.trust_removed && (
        <p className="px-3 pt-1 text-sm">
          {c.trust_removed.by ? nameOf(c.trust_removed.by) : 'An admin'} removed {nameOf(c.trust_removed)} as your trusted adult.
        </p>
      )}
      <button type="button" onClick={show} className="flex min-h-11 w-full items-center gap-3 rounded-xl px-3 text-left text-sm hover:bg-raised">
        <Icon name="shield" className="size-5 text-muted" />
        <span className="flex-1 font-medium">Your rules</span>
        <span className="text-xs text-muted">{c.quiet.now ? `Quiet until ${clock(c.quiet.until, c.quiet.time_zone)}` : ''}</span>
      </button>
      <Modal
        open={open}
        onClose={() => setOpen(false)}
        label="Your rules"
        head={
          <div className="flex items-center justify-between">
            <h2 className="text-lg font-semibold">Your rules</h2>
            <CloseButton />
          </div>
        }
      >
        <MyRules c={c} />
      </Modal>
    </>
  )
}

function MyRules({ c }: { c: Child }) {
  const g = orList(c.guardians.map(nameOf), 'and')
  const asked = c.people.filter((p) => p.state !== 'approved')
  const trusted = c.people.filter((p) => p.trusted)
  const asks = c.trust_asks || []
  const others = c.waiting - [...asked, ...asks].filter((p) => p.state === 'asked').length
  async function drop(p: ChildPerson) {
    const ok = await confirmAction({
      title: `Is ${nameOf(p)} no longer your trusted adult?`,
      body: `You can still talk to them for now, but ${g} could then block them.`,
      action: 'Remove as trusted adult',
    })
    if (!ok) return
    try {
      await api('DELETE', '/me/child/trusted', { body: { addr: p.addr } })
      await refreshChildren()
    } catch (err) {
      showError(err)
    }
  }
  return (
    <>
      <p className="text-sm text-muted">
        {g} set these for you: {stageName(c.stage)}. If something seems wrong, ask them.
      </p>
      <div className="mt-4 space-y-6">
        <Section title="Who you can talk to">
          <ul className="list-disc space-y-1.5 pl-4 text-sm marker:text-muted">
            {ruleLines(c).map((l) => (
              <li key={l}>{l}</li>
            ))}
          </ul>
          {asked.length > 0 && (
            <ul className="mt-3 divide-y divide-line rounded-xl border border-line text-sm">
              {asked.map((p) => (
                <li key={p.addr} className="flex min-h-11 items-center gap-3 px-3 py-2">
                  <span className="min-w-0 flex-1 truncate">{nameOf(p)}</span>
                  <span className="shrink-0 text-xs text-muted">
                    {p.state === 'asked' ? `Waiting for ${orList(c.guardians.map(nameOf))}` : `${p.decided_by ? nameOf(p.decided_by) : 'A guardian'} said ${p.state === 'later' ? 'not now' : 'no'}`}
                  </span>
                </li>
              ))}
            </ul>
          )}
          {others > 0 && (
            <p className="mt-2 text-xs text-muted">
              {others === 1 ? 'Someone new is' : `${others} new people are`} waiting for {orList(c.guardians.map(nameOf))} to answer.
            </p>
          )}
        </Section>
        <Section title="Quiet hours">
          <div className="text-sm">{c.quiet.hours ? <QuietLines q={c.quiet.hours} /> : 'You have none.'}</div>
          {c.quiet.hours && (
            <p className="mt-1 text-sm text-muted">
              {c.quiet.off_until ? `Lifted until ${clock(c.quiet.off_until, c.quiet.time_zone).replace(/\.$/, '')}. ` : ''}
              You can't send then and nothing rings. Messages wait for you. You can always reach {orList(alwaysReachable(c).map(nameOf), 'and')}.
            </p>
          )}
        </Section>
        <Section title="Your trusted adult">
          {c.trust_removed && (
            <p className="mb-2 text-sm">
              {fmtSeparator(c.trust_removed.at)}: {c.trust_removed.by ? nameOf(c.trust_removed.by) : 'An admin'} removed {nameOf(c.trust_removed)} as your trusted adult. You can ask for someone else.
            </p>
          )}
          {trusted.length > 0 && (
            <ul className="space-y-2">
              {trusted.map((p) => (
                <li key={p.addr} className="flex items-center gap-3 rounded-xl border border-line px-3 py-2">
                  <Avatar name={nameOf(p)} seed={p.addr} size="sm" />
                  <span className="min-w-0 flex-1">
                    <span className="block truncate text-sm font-medium">{nameOf(p)}</span>
                    <span className="block text-xs text-muted">You can always write to or call them. If someone removes them, you see who and when.</span>
                  </span>
                  <button type="button" className="icon-btn" onClick={() => drop(p)} aria-label={`Remove ${nameOf(p)} as trusted adult`} title="Remove as trusted adult">
                    <Icon name="close" />
                  </button>
                </li>
              ))}
            </ul>
          )}
          {trusted.length < 2 && <AskTrusted c={c} />}
        </Section>
        <Section title="Who can see what">
          <p className="text-sm text-muted">
            {g} can see who wants to talk to you, not what you write. The person who runs this server can read everything on it, yours and everyone else's.
          </p>
        </Section>
        <Section title="Changes">
          <Log c={c} />
        </Section>
      </div>
    </>
  )
}

/** The child asks for someone they can always reach. */
function AskTrusted({ c }: { c: Child }) {
  const [open, setOpen] = useState(false)
  const [addr, setAddr] = useState('')
  const [busy, setBusy] = useState(false)
  const g = orList(c.guardians.map(nameOf))
  async function ask(ev: FormEvent) {
    ev.preventDefault()
    setBusy(true)
    try {
      await api('POST', '/me/child/trusted', { body: { addr: addr.trim() } })
      await refreshChildren()
      setOpen(false)
      setAddr('')
    } catch (err) {
      showError(err)
    } finally {
      setBusy(false)
    }
  }
  return (
    <>
      {(c.trust_asks || []).map((p) => (
        <p key={p.addr} className="mt-2 text-sm text-muted">
          You asked for {nameOf(p)}. {p.state === 'asked' ? `Waiting for ${g}.` : 'The answer was not now. You can ask again tomorrow.'}
        </p>
      ))}
      {open ? (
        <form onSubmit={ask} className="mt-2">
          <label htmlFor="trusted-ask" className="label">
            Who should you always be able to reach?
          </label>
          <input id="trusted-ask" className="field" value={addr} onChange={(e) => setAddr(e.target.value)} placeholder="name@their-server.example" autoCapitalize="none" autoCorrect="off" spellCheck={false} autoFocus />
          <div className="mt-3 flex justify-end gap-2">
            <button type="button" className="btn-secondary" onClick={() => setOpen(false)}>
              Cancel
            </button>
            <button type="submit" className="btn-primary" disabled={busy || !addr.trim()}>
              Ask {g}
            </button>
          </div>
        </form>
      ) : (
        <button type="button" className="btn-ghost -ml-3 mt-1 text-sm" onClick={() => setOpen(true)}>
          Ask for {c.trust_removed ? 'someone else' : c.people.some((p) => p.trusted) ? 'a second one' : 'a trusted adult'}
        </button>
      )}
    </>
  )
}

/** In place of the composer, in quiet hours. */
export function QuietBar({ c }: { c: Child }) {
  return (
    <div className="shrink-0 border-t border-line px-4 py-3 text-sm text-muted" role="note">
      <p className="font-medium text-fg">Quiet hours until {clock(c.quiet.until, c.quiet.time_zone)}</p>
      <p className="mt-0.5">You can always write to {orList(alwaysReachable(c).map(nameOf), 'and')}.</p>
    </div>
  )
}

/** New chat, for a child: ask the guardians about an address. */
export function AskGuardians({ addr, why }: { addr: string; why?: string }) {
  const [state, setState] = useState<'' | 'busy' | 'asked'>('')
  const c = S.child
  const g = c ? orList(c.guardians.map(nameOf)) : 'your guardians'
  const known = c?.people.find((p) => displayAddr(p.addr) === displayAddr(addr.toLowerCase()))
  async function ask() {
    setState('busy')
    try {
      await api('POST', '/conversations', { body: { type: 'direct', members: [addr] } })
      setState('') // approved in the meantime: the chat is there
      toast('You can chat with them now.', 'info')
    } catch (err) {
      const code = (err as { code?: string }).code
      if (code !== 'approval.needed') showError(err)
      setState(code === 'approval.needed' ? 'asked' : '')
      void refreshChildren()
    }
  }
  const waiting = state === 'asked' || known?.state === 'asked'
  return (
    <div className="mt-2 rounded-xl border border-line p-3">
      <p className="text-sm font-medium">{displayAddr(addr)}</p>
      <p className="mt-0.5 text-sm text-muted">{waiting ? `${g} has been asked. You can start the chat once they say yes.` : why || `${g} has to say yes first.`}</p>
      {!waiting && !known && (
        <button type="button" className="btn-primary mt-3" disabled={state === 'busy'} onClick={ask}>
          {state === 'busy' && <Spinner className="size-4" />}
          Ask {g}
        </button>
      )}
    </div>
  )
}

// ---------------------------------------------------------------------------
// Server administration: mark an account as a child's

export function MarkChild({ u, users, onCancel, onDone }: { u: User; users: User[]; onCancel: () => void; onDone: () => void }) {
  const adults = users.filter((x) => !x.kind && x.addr !== u.addr && !S.children.some((c) => c.addr === x.addr))
  const now = S.children.find((c) => c.addr === u.addr)
  const [stage, setStage] = useState<Stage>(now?.stage || 'approved')
  const [picked, setPicked] = useState<string[]>(now ? now.guardians.map((g) => g.addr) : S.me ? [S.me.addr] : [])
  const [busy, setBusy] = useState(false)
  return (
    <form
      className="mt-2 rounded-xl border border-line p-3"
      onSubmit={async (e) => {
        e.preventDefault()
        setBusy(true)
        try {
          await api('PUT', `/children/${enc(u.addr)}`, { body: { stage, guardians: picked, time_zone: zone() } })
          await refreshChildren()
          onDone()
        } catch (err) {
          showError(err)
        } finally {
          setBusy(false)
        }
      }}
    >
      <label htmlFor={`stage-${u.id}`} className="label">
        Stage
      </label>
      <select id={`stage-${u.id}`} className="field" value={stage} onChange={(e) => setStage(e.target.value as Stage)}>
        {STAGES.map((s) => (
          <option key={s.stage} value={s.stage}>
            {s.name}
          </option>
        ))}
      </select>
      <p className="mt-1 text-xs text-muted">{STAGES.find((s) => s.stage === stage)?.text}</p>
      <fieldset className="mt-3">
        <legend className="label">Guardians</legend>
        <div className="flex flex-wrap gap-x-4">
          {adults.map((a) => (
            <label key={a.id} className="flex min-h-10 items-center gap-2 text-sm">
              <input
                type="checkbox"
                className="size-5 accent-[var(--c-accent)]"
                checked={picked.includes(a.addr)}
                onChange={(e) => setPicked((p) => (e.target.checked ? [...p, a.addr] : p.filter((x) => x !== a.addr)))}
              />
              {a.display_name || a.addr}
            </label>
          ))}
        </div>
      </fieldset>
      {!now && (
        <p className="mt-2 text-xs text-muted">
          Chats with people from outside are hidden until a guardian approves them. While there is a child's account, nobody can sign themselves up on this server.
        </p>
      )}
      <div className="mt-3 flex justify-end gap-2">
        <button type="button" className="btn-secondary" onClick={onCancel}>
          Cancel
        </button>
        <button type="submit" className="btn-primary" disabled={busy || !picked.length}>
          {busy && <Spinner className="size-4" />}
          {now ? 'Save' : "Make it a child's account"}
        </button>
      </div>
    </form>
  )
}
