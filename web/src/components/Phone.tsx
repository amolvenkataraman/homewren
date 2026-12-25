// SPDX-License-Identifier: AGPL-3.0-or-later
//
// Phone.tsx: phone numbers in the app, through a bridge (spec §10.11).
//   - DialPad: call a number (the sidebar's phone button);
//   - PhoneCallButton: call from a chat, choosing the line when there are several;
//   - InCallPad, TransferButton and TransferBar: during a call;
//   - VoiceMessage: an audio file or a voicemail, played in the chat;
//   - LinePeople: who may call from my line (admins add, the owner removes);
//   - LineUsage: who used it and what it cost, without the numbers (which the bridge and the phone company have);
//   - SharedLines: Settings, for lines other people let me call from.

import { useEffect, useRef, useState, type FormEvent } from 'react'
import { api } from '../lib/api'
import { openBridged } from '../lib/actions'
import { C, cancelTransfer, completeTransfer, pressKey, startCall, transferCall } from '../lib/call'
import { openError } from '../lib/bridges'
import {
  EMERGENCY_TEXT,
  TEL,
  costText,
  isEmergency,
  lineNote,
  minutes,
  parsePhone,
  prettyPhone,
  sumUsage,
  transferTargets,
  transferText,
  transferring,
  usageNotice,
} from '../lib/phone'
import { S, avatarOf, loadLines, personName, useStore } from '../lib/store'
import { safeMediaUrl } from '../lib/text'
import type { AdminUser, BridgeObj, FileRef, Line, LineUse, Message } from '../lib/types'
import { Avatar, CloseButton, confirmAction, Icon, Modal, showError, Spinner, toast } from './ui'

const enc = encodeURIComponent
const KEYS: [string, string][] = [
  ['1', ''],
  ['2', 'ABC'],
  ['3', 'DEF'],
  ['4', 'GHI'],
  ['5', 'JKL'],
  ['6', 'MNO'],
  ['7', 'PQRS'],
  ['8', 'TUV'],
  ['9', 'WXYZ'],
  ['*', ''],
  ['0', '+'],
  ['#', ''],
]

/** The phone lines I may call from. */
export const phoneLines = () => S.lines.filter((l) => l.net === TEL)

function Keys({ onKey, dark, compact }: { onKey: (k: string) => void; dark?: boolean; compact?: boolean }) {
  return (
    <div className={`mx-auto grid w-fit grid-cols-3 ${compact ? 'gap-x-4 gap-y-2' : 'gap-x-6 gap-y-3'}`}>
      {KEYS.map(([k, letters]) => (
        <button
          key={k}
          type="button"
          onClick={() => onKey(k)}
          aria-label={k === '*' ? 'Star' : k === '#' ? 'Pound' : k}
          className={`flex ${compact ? 'size-12' : 'size-16'} flex-col items-center justify-center rounded-full ${dark ? 'bg-white/10 text-white hover:bg-white/20' : 'bg-raised hover:bg-line'}`}
        >
          <span className={`${compact ? 'text-lg' : 'text-2xl'} font-medium leading-none`}>{k}</span>
          <span className={`mt-0.5 h-3 text-[10px] leading-3 ${dark ? 'text-white/60' : 'text-muted'}`} aria-hidden="true">
            {letters}
          </span>
        </button>
      ))}
    </div>
  )
}

/** Which line to call from. Nothing to choose with one. */
function LineChoice({ lines, value, onChange }: { lines: Line[]; value: string; onChange: (id: string) => void }) {
  const l = lines.find((x) => x.id === value) || lines[0]
  if (!l) return null
  return (
    <div className="mt-4">
      {lines.length > 1 ? (
        <label className="block text-sm">
          <span className="label">Call from</span>
          <select className="field" value={l.id} onChange={(e) => onChange(e.target.value)}>
            {lines.map((x) => (
              <option key={x.id} value={x.id} disabled={!x.available}>
                {x.label} ({lineNote(x, personName)})
              </option>
            ))}
          </select>
        </label>
      ) : (
        <p className="text-sm text-muted">
          From {l.label} · {lineNote(l, personName)}
        </p>
      )}
      {!l.own && <p className="mt-2 text-xs text-muted">{usageNotice(l, personName, !!S.child)}</p>}
    </div>
  )
}

export function DialPad({ open, onClose, onOpen }: { open: boolean; onClose: () => void; onOpen: (conv: string) => void }) {
  useStore()
  const [q, setQ] = useState('')
  const [line, setLine] = useState('')
  const [busy, setBusy] = useState(false)
  const [error, setError] = useState('')
  useEffect(() => {
    if (!open) return
    setQ('')
    setError('')
    void loadLines()
  }, [open])
  const lines = phoneLines()
  const from = lines.find((l) => l.id === line) || lines.find((l) => l.available) || lines[0]
  const number = parsePhone(q)
  const emergency = isEmergency(q)

  async function call(e: FormEvent) {
    e.preventDefault()
    if (!number || !from || busy) return
    setBusy(true)
    setError('')
    try {
      const conv = await openBridged(`${TEL}/${number}`)
      if (!conv) return
      onClose()
      onOpen(conv.info.id)
      startCall(conv.info.id, 'audio', from.id).catch(showError)
    } catch (err) {
      setError(openError(err as { code?: string; message?: string }, 'Phone').message)
    } finally {
      setBusy(false)
    }
  }

  return (
    <Modal open={open} onClose={onClose} label="Call a number">
      <div className="flex items-center justify-between">
        <h2 className="text-lg font-semibold">Call a number</h2>
        <CloseButton />
      </div>
      <form onSubmit={call}>
        <input
          className="field mt-4 text-center text-2xl tabular-nums"
          type="tel"
          inputMode="tel"
          autoFocus
          data-autofocus
          value={q}
          onChange={(e) => setQ(e.target.value)}
          placeholder="Phone number"
          aria-label="Phone number"
          maxLength={32}
        />
        <p className={`mt-2 min-h-5 text-center text-sm ${emergency ? 'font-medium text-red-600 dark:text-red-400' : 'text-muted'}`} role={emergency ? 'alert' : undefined}>
          {emergency ? EMERGENCY_TEXT : number ? prettyPhone(number) : 'Outside Canada and the US, start with +'}
        </p>
        <div className="mt-3">
          <Keys onKey={(k) => setQ((v) => (k === '0' && !v ? '+' : v + k))} />
        </div>
        <LineChoice lines={lines} value={from?.id || ''} onChange={setLine} />
        {error && (
          <p role="alert" className="mt-3 rounded-xl bg-red-50 px-3 py-2 text-sm text-red-800 dark:bg-red-950 dark:text-red-100">
            {error}
          </p>
        )}
        <button type="submit" className="mt-5 flex min-h-12 w-full items-center justify-center gap-2 rounded-full bg-emerald-600 font-medium text-white hover:bg-emerald-500 disabled:opacity-50" disabled={!number || !from?.available || busy || C.phase !== 'idle'}>
          {busy ? <Spinner className="size-5" /> : <Icon name="phone" />} Call
        </button>
        <p className="mt-3 text-center text-xs text-muted">Not for emergencies: use a phone for 911.</p>
      </form>
    </Modal>
  )
}

/** The call button in a chat with a phone number; with several lines, a menu to pick one. */
export function PhoneCallButton({ conv, disabled }: { conv: string; disabled: boolean }) {
  useStore()
  const [menu, setMenu] = useState(false)
  const net = S.convs.get(conv)?.info.bridges?.[0]?.net || TEL
  const lines = S.lines.filter((l) => l.net === net)
  const call = (line?: string) => {
    setMenu(false)
    startCall(conv, 'audio', line).catch(showError)
  }
  return (
    <span className="relative inline-flex">
      <button type="button" className="icon-btn" disabled={disabled} onClick={() => call()} aria-label="Call" title={lines.length > 1 ? 'Call from the number used last here' : 'Call'}>
        <Icon name="phone" />
      </button>
      {lines.length > 1 && (
        <button type="button" className="icon-btn -ml-1.5 w-7" disabled={disabled} aria-haspopup="menu" aria-expanded={menu} aria-label="Choose which number to call from" title="Call from…" onClick={() => setMenu((m) => !m)}>
          <Icon name="chevronDown" className="size-4" />
        </button>
      )}
      {menu && (
        <>
          <button type="button" className="fixed inset-0 z-20 cursor-default" aria-label="Close menu" tabIndex={-1} onClick={() => setMenu(false)} />
          <ul role="menu" aria-label="Call from" className="absolute right-0 top-full z-30 mt-1 w-72 rounded-2xl border border-line bg-panel p-1.5 shadow-xl" onKeyDown={(e) => e.key === 'Escape' && setMenu(false)}>
            {lines.map((l, i) => (
              <li key={l.id} role="none">
                <button type="button" role="menuitem" autoFocus={i === 0} disabled={!l.available} onClick={() => call(l.id)} className="block min-h-11 w-full rounded-xl px-3 py-1.5 text-left enabled:hover:bg-raised disabled:opacity-60">
                  <span className="block text-sm font-medium">{l.label}</span>
                  <span className="block text-xs text-muted">{lineNote(l, personName)}</span>
                </button>
              </li>
            ))}
          </ul>
        </>
      )}
    </span>
  )
}

/** Instead of the message box, in a chat that only carries calls. */
export function CallsOnlyBar({ conv }: { conv: string }) {
  useStore()
  const net = S.convs.get(conv)?.info.bridges?.[0]?.net
  const l = S.lines.find((x) => !x.own && x.net === net)
  return (
    <div className="shrink-0 border-t border-line px-4 py-3 text-sm text-muted" role="note">
      <p className="font-medium text-fg">Calls only</p>
      <p className="mt-0.5">{l ? `You can call from ${l.label}, but not text. ${usageNotice(l, personName, !!S.child)}` : 'You can’t call from here any more. Your call log stays.'}</p>
    </div>
  )
}

// ---------------------------------------------------------------------------
// During a call

/** The dial pad in a call: menus, extensions, "press 1 for…". Compact, it stands beside the call and its button closes it. */
export function InCallPad({ onClose, compact }: { onClose?: () => void; compact?: boolean }) {
  return (
    <div className="mx-auto w-full max-w-xs" role="group" aria-label="Keypad">
      <p className={`${compact ? 'mb-1 max-w-44 min-h-7 text-xl' : 'mb-3 min-h-8 text-2xl'} mx-auto truncate text-center tabular-nums tracking-wide`} aria-live="polite">
        {C.keys}
      </p>
      <Keys dark compact={compact} onKey={pressKey} />
      {onClose && (
        <button type="button" className="mx-auto mt-4 block min-h-10 rounded-full px-4 text-sm font-medium text-white/80 hover:bg-white/10" onClick={onClose}>
          Hide keypad
        </button>
      )}
    </div>
  )
}

/** Whether to show a Transfer button in the call on now. */
export const canTransfer = () => transferTargets(C.call, S.lines).length > 0

export function TransferDialog({ open, onClose }: { open: boolean; onClose: () => void }) {
  useStore()
  const [busy, setBusy] = useState(false)
  const people = transferTargets(C.call, S.lines)
  const go = async (to: string, mode: 'now' | 'ask') => {
    setBusy(true)
    try {
      await transferCall(to, mode)
      onClose()
    } catch (err) {
      showError(err)
    } finally {
      setBusy(false)
    }
  }
  return (
    <Modal open={open && people.length > 0} onClose={onClose} label="Transfer the call">
      <div className="flex items-center justify-between">
        <h2 className="text-lg font-semibold">Transfer the call</h2>
        <CloseButton />
      </div>
      <p className="mt-1 text-sm text-muted">Ask first: you talk to them while the caller is on hold. If nobody takes it, the call comes back to you.</p>
      <ul className="mt-3 divide-y divide-line">
        {people.map((a) => (
          <li key={a} className="flex flex-wrap items-center gap-3 py-3">
            <Avatar name={personName(a)} seed={a} url={avatarOf(a)} size="sm" />
            <span className="min-w-0 flex-1 truncate font-medium">{personName(a)}</span>
            <span className="flex gap-2">
              <button type="button" className="btn-secondary min-h-10 text-sm" disabled={busy} onClick={() => go(a, 'ask')} aria-label={`Ask ${personName(a)} first`}>
                Ask first
              </button>
              <button type="button" className="btn-primary min-h-10 text-sm" disabled={busy} onClick={() => go(a, 'now')} aria-label={`Transfer to ${personName(a)} now`}>
                Transfer now
              </button>
            </span>
          </li>
        ))}
      </ul>
    </Modal>
  )
}

/** While asking someone to take the call, and what came of it. */
export function TransferBar() {
  useStore()
  const c = C.call
  const from = c?.transferred_from
  if (from?.state === 'asking' && C.phase === 'live')
    return (
      <p className="mx-auto w-fit rounded-2xl bg-white/10 px-4 py-2 text-center text-sm" role="status">
        You’re talking to {personName(from.by)}. The caller is on hold until {personName(from.by)} hands the call over.
      </p>
    )
  const text = c ? transferText(c, personName) : ''
  if (!text) return null
  const act = (fn: () => Promise<void>) => () => fn().catch(showError)
  return (
    <div className="mx-auto flex w-fit max-w-full flex-wrap items-center justify-center gap-2 rounded-2xl bg-white/10 px-4 py-2 text-sm" role="status">
      <span>{text}</span>
      {c?.transfer?.state === 'talking' && (
        <button type="button" className="min-h-9 rounded-full bg-emerald-600 px-3 font-medium text-white hover:bg-emerald-500" onClick={act(completeTransfer)}>
          Hand over
        </button>
      )}
      {transferring(c) && (
        <button type="button" className="min-h-9 rounded-full bg-white/15 px-3 font-medium hover:bg-white/25" onClick={act(cancelTransfer)}>
          Take back
        </button>
      )}
    </div>
  )
}

// ---------------------------------------------------------------------------
// Voicemail and other audio

const clock = (s: number) => `${Math.floor(s / 60)}:${String(Math.floor(s % 60)).padStart(2, '0')}`

export function VoiceMessage({ f, seconds, voicemail, transcript, recording, mine }: { f: FileRef; seconds?: number; voicemail?: boolean; transcript?: Message['transcript']; recording?: boolean; mine: boolean }) {
  const url = safeMediaUrl(f.url)
  if (!url) return null
  const row = <AudioRow url={url} seconds={seconds ?? (f.duration_ms ? f.duration_ms / 1000 : undefined)} name={voicemail ? 'Voicemail' : recording ? 'Call recording' : f.name || 'Audio'} what={voicemail ? 'voicemail' : recording ? 'call recording' : 'audio'} mine={mine} />
  if (!transcript) return row
  return (
    <div className="w-64 max-w-full">
      {row}
      <Transcript text={transcript.text} lang={transcript.lang} />
    </div>
  )
}

/** What was said, written down by the server: a long one a few lines at first. */
function Transcript({ text, lang }: { text: string; lang?: string }) {
  const [all, setAll] = useState(false)
  const long = text.length > 320
  return (
    <div className="pb-1 pt-0.5 text-sm">
      <span className="sr-only">What was said, written down automatically: </span>
      <p lang={lang} dir="auto" className={`break-words ${long && !all ? 'line-clamp-6' : ''}`}>
        {text}
      </p>
      {long && (
        <button type="button" className="mt-1 text-xs font-medium underline" aria-expanded={all} onClick={() => setAll(!all)}>
          {all ? 'Show less' : 'Show all'}
        </button>
      )}
    </div>
  )
}

/** Play, where it is, how long. `what` names it to screen readers. */
export function AudioRow({ url, seconds, name, what, mine, wide }: { url: string; seconds?: number; name: string; what: string; mine?: boolean; wide?: boolean }) {
  const el = useRef<HTMLAudioElement>(null)
  const [playing, setPlaying] = useState(false)
  const [at, setAt] = useState(0)
  const [len, setLen] = useState(seconds || 0)
  const [failed, setFailed] = useState(false)
  const toggle = () => {
    const a = el.current
    if (!a) return
    if (a.paused) a.play().catch(() => setFailed(true))
    else a.pause()
  }
  return (
    <div className={`flex ${wide ? 'w-full' : 'w-64'} max-w-full items-center gap-3 py-1`}>
      <button type="button" onClick={toggle} aria-label={`${playing ? 'Pause' : 'Play'} ${what}`} className={`inline-flex size-11 shrink-0 items-center justify-center rounded-full ${mine ? 'bg-white/20 hover:bg-white/30' : 'bg-accent text-white hover:opacity-90'}`}>
        <Icon name={playing ? 'pause' : 'play'} />
      </button>
      <span className="min-w-0 flex-1">
        <span className="flex items-center gap-1.5 text-sm font-medium">
          {what !== 'audio' && <Icon name={what === 'call recording' ? 'record' : 'voicemail'} className="size-4" />}
          <span className="truncate">{name}</span>
          <span className="ml-auto text-xs font-normal tabular-nums opacity-80">{playing || at ? `${clock(at)} / ${clock(len)}` : clock(len)}</span>
        </span>
        <input
          type="range"
          min={0}
          max={Math.max(len, 1)}
          step={0.1}
          value={Math.min(at, len)}
          onChange={(e) => {
            const t = Number(e.target.value)
            setAt(t)
            if (el.current) el.current.currentTime = t
          }}
          aria-label="Position"
          className={`mt-1 h-4 w-full ${mine ? 'accent-white' : 'accent-[var(--c-accent)]'}`}
        />
        {failed && (
          <a href={url} target="_blank" rel="noopener noreferrer" className="text-xs underline">
            Can’t play it here: download
          </a>
        )}
      </span>
      <audio
        ref={el}
        src={url}
        preload="metadata"
        onPlay={() => setPlaying(true)}
        onPause={() => setPlaying(false)}
        onEnded={() => setAt(0)}
        onTimeUpdate={(e) => setAt(e.currentTarget.currentTime)}
        onLoadedMetadata={(e) => Number.isFinite(e.currentTarget.duration) && setLen(e.currentTarget.duration)}
        onError={() => setFailed(true)}
      />
    </div>
  )
}

// ---------------------------------------------------------------------------
// Settings and admin

/** Who may call from a bridge's lines. Admins add and remove; the owner removes. */
export function LinePeople({ b, admin, onChanged }: { b: BridgeObj; admin?: boolean; onChanged: () => Promise<unknown> }) {
  if (!b.lines?.length) return null
  if (!b.allow_calls) return admin ? null : <p className="mt-2 text-xs text-muted">An admin must allow this bridge to carry calls before it can.</p>
  return (
    <div className="mt-3 space-y-3">
      {b.lines.map((l) => (
        <OneLine key={l.id} b={b} l={l} admin={admin} onChanged={onChanged} />
      ))}
      <LineUsage path={admin ? `/admin/bridges/${enc(b.id)}/usage` : `/me/bridges/${enc(b.id)}/usage`} lines={b.lines} />
    </div>
  )
}

function OneLine({ b, l, admin, onChanged }: { b: BridgeObj; l: NonNullable<BridgeObj['lines']>[number]; admin?: boolean; onChanged: () => Promise<unknown> }) {
  const [users, setUsers] = useState<AdminUser[] | null>(null)
  const [who, setWho] = useState('')
  const [limit, setLimit] = useState('')
  const [busy, setBusy] = useState(false)
  const base = `${admin ? '/admin' : '/me'}/bridges/${enc(b.id)}/lines/${enc(l.id)}/people/`
  const run = async (fn: () => Promise<unknown>) => {
    setBusy(true)
    try {
      await fn()
      await onChanged()
    } catch (err) {
      showError(err)
    } finally {
      setBusy(false)
    }
  }
  const startAdding = () => {
    setUsers([])
    api<AdminUser[]>('GET', '/admin/users')
      .then((list) => setUsers((list || []).filter((u) => !u.disabled && (!u.kind || u.kind === 'person') && u.addr !== b.owner && !l.people.some((p) => p.addr === u.addr))))
      .catch(showError)
  }
  const add = (e: FormEvent) => {
    e.preventDefault()
    if (!who) return
    const n = Number(limit)
    void run(async () => {
      await api('PUT', base + enc(who), { body: limit ? { minutes_per_day: n } : {} })
      toast(`${personName(who)} can call from ${l.label}.`, 'info')
      setUsers(null)
      setWho('')
      setLimit('')
    })
  }
  const remove = (addr: string) =>
    run(async () => {
      if (!(await confirmAction({ title: `Stop ${personName(addr)} calling from ${l.label}?`, body: 'It applies at once: a call they have on this number ends.', action: 'Remove', danger: true }))) return
      await api('DELETE', base + enc(addr))
    })
  const badLimit = limit !== '' && !(Number.isInteger(Number(limit)) && Number(limit) >= 1 && Number(limit) <= 1440)
  return (
    <section aria-label={`People who can call from ${l.label}`} className="rounded-xl bg-raised px-3 py-2.5">
      <h5 className="text-sm font-medium">{l.label}</h5>
      <p className="mt-0.5 text-xs text-muted">
        {admin ? `Incoming calls and all texts are ${b.owner ? personName(b.owner) : 'its owner'}’s.` : 'Incoming calls and all texts are yours.'} People here can only call from it, and take calls transferred to them.
      </p>
      {l.people.length > 0 && (
        <ul className="mt-2 space-y-1">
          {l.people.map((p) => (
            <li key={p.addr} className="flex min-h-10 items-center gap-2.5">
              <Avatar name={personName(p.addr)} seed={p.addr} url={avatarOf(p.addr)} size="sm" />
              <span className="min-w-0 flex-1 text-sm">
                <span className="block truncate font-medium">{personName(p.addr)}</span>
                <span className="block text-xs text-muted">Calls only{p.minutes_per_day ? ` · up to ${p.minutes_per_day} min a day` : ''}</span>
              </span>
              <button type="button" className="btn-secondary min-h-9 text-sm" disabled={busy} onClick={() => remove(p.addr)} aria-label={`Remove ${personName(p.addr)} from ${l.label}`}>
                Remove
              </button>
            </li>
          ))}
        </ul>
      )}
      {admin && !users && (
        <button type="button" className="btn-secondary mt-2 min-h-9 text-sm" onClick={startAdding}>
          <Icon name="plus" className="size-4" /> Let someone call from it
        </button>
      )}
      {!admin && l.people.length === 0 && <p className="mt-1.5 text-xs text-muted">Only you. An admin can let others call from it.</p>}
      {admin && users && (
        <form onSubmit={add} className="mt-2 grid gap-2 sm:grid-cols-[1fr_9rem]">
          <label className="block text-sm">
            <span className="label">Person</span>
            <select className="field" value={who} onChange={(e) => setWho(e.target.value)}>
              <option value="">Choose…</option>
              {users.map((u) => (
                <option key={u.id} value={u.addr} disabled={u.reach !== undefined && u.reach !== 'open'}>
                  {u.display_name}
                  {u.reach !== undefined && u.reach !== 'open' ? ': reach too low' : ''}
                </option>
              ))}
            </select>
          </label>
          <label className="block text-sm">
            <span className="label">Minutes a day</span>
            <input className="field" inputMode="numeric" value={limit} onChange={(e) => setLimit(e.target.value)} placeholder="No limit" aria-invalid={badLimit} />
          </label>
          <p className="text-xs text-muted sm:col-span-2">They are told that {b.owner ? personName(b.owner) : 'the owner'} and the admins see how much they use it, and that the numbers they call aren’t shown here but can be found by whoever runs the phone bridge, and are on the phone company’s bill.</p>
          <div className="flex justify-end gap-2 sm:col-span-2">
            <button type="button" className="btn-secondary min-h-10 text-sm" onClick={() => setUsers(null)}>
              Cancel
            </button>
            <button type="submit" className="btn-primary min-h-10 text-sm" disabled={!who || badLimit || busy}>
              Allow calls
            </button>
          </div>
        </form>
      )}
    </section>
  )
}

/** The last 30 days: who used which line, for how long, at what cost. */
function LineUsage({ path, lines }: { path: string; lines?: { id: string; label: string }[] }) {
  const [list, setList] = useState<LineUse[] | null>(null)
  const [open, setOpen] = useState(false)
  useEffect(() => {
    if (!open) return
    api<LineUse[]>('GET', path, { query: { days: 30 } })
      .then((l) => setList(l || []))
      .catch(showError)
  }, [open, path])
  const rows = sumUsage(list || [])
  return (
    <details onToggle={(e) => setOpen(e.currentTarget.open)} className="text-sm">
      <summary className="min-h-9 cursor-pointer py-1.5 font-medium">Usage in the last 30 days</summary>
      {!list ? (
        open && <Spinner className="size-4" />
      ) : rows.length === 0 ? (
        <p className="text-xs text-muted">No calls.</p>
      ) : (
        <table className="w-full text-left">
          <thead className="text-xs text-muted">
            <tr>
              <th className="py-1 font-medium">Who</th>
              <th className="py-1 text-right font-medium">Calls</th>
              <th className="py-1 text-right font-medium">Time</th>
              <th className="py-1 text-right font-medium">Cost</th>
            </tr>
          </thead>
          <tbody>
            {rows.map((r) => (
              <tr key={`${r.addr} ${r.line} ${r.currency}`} className="border-t border-line align-top">
                <td className="py-1.5">
                  {personName(r.addr)}
                  {(lines?.length || 0) > 1 && <span className="block text-xs text-muted">{lines!.find((l) => l.id === r.line)?.label || r.line}</span>}
                </td>
                <td className="py-1.5 text-right tabular-nums">{r.calls}</td>
                <td className="py-1.5 text-right tabular-nums">{minutes(r.seconds)}</td>
                <td className="py-1.5 text-right tabular-nums">{costText(r.cost, r.currency) || '–'}</td>
              </tr>
            ))}
          </tbody>
        </table>
      )}
      <p className="mt-1 text-xs text-muted">Costs are estimates; the phone company’s bill decides.</p>
    </details>
  )
}

/** Settings: other people's numbers I may call from. */
export function SharedLines() {
  useStore()
  const lines = S.lines.filter((l) => !l.own)
  if (!lines.length) return null
  return (
    <section aria-label="Numbers you can call from" className="mb-4">
      <h4 className="mb-1 text-sm font-medium">Numbers you can call from</h4>
      <ul className="divide-y divide-line rounded-xl border border-line">
        {lines.map((l) => (
          <li key={l.id} className="px-3 py-2.5">
            <p className="text-sm font-medium">{l.label}</p>
            <p className="text-xs text-muted">{lineNote(l, personName)}</p>
            <p className="mt-1.5 text-xs text-muted">{usageNotice(l, personName, !!S.child)}</p>
          </li>
        ))}
      </ul>
      <LineUsage path="/me/lines/usage" />
    </section>
  )
}
