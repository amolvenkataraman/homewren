// SPDX-License-Identifier: AGPL-3.0-or-later
//
// PeoplePicker.tsx: search the server's user directory (GET /users?q=).

// For an address on another server it instead lists the ways to reach it
// (GET /lookup, spec §6.10), and picking one picks that network's address.
// `net/…` asks my own bridge for that network (§10.5): one row that opens
// the chat, or, in a group, why it can't.

import { useEffect, useRef, useState } from 'react'
import { api } from '../lib/api'
import { S, isMe, presenceFor, rememberUsers, sameAddr, useStore } from '../lib/store'
import { peopleOnly, stateText } from '../lib/presence'
import { MarkedAvatar, RING } from './Marks'
import type { User } from '../lib/types'
import { displayAddr, looksRemote, optionLabel, pickerState, type LookupOption, type LookupResult } from '../lib/reach'
import { Avatar, Icon, Spinner } from './ui'
import { addrLine, parseBridged } from '../lib/bridges'
import { EMERGENCY_TEXT, TEL, isEmergency, parsePhone } from '../lib/phone'
import { BridgeHints, BridgedTarget } from './Bridges'
import { AskGuardians } from './Children'

export default function PeoplePicker({
  selected,
  exclude = [],
  onPick,
  label = 'Find people',
  autoFocus,
  bridged,
  onOpened,
  onSettings,
  onBridgedMode,
}: {
  selected: string[]
  exclude?: string[]
  onPick: (u: User) => void
  label?: string
  autoFocus?: boolean
  /** `net/…`: "open" a chat through my bridge (New chat, direct), or explain it can't join a "group". Absent: ignored. */
  bridged?: 'open' | 'group'
  onOpened?: (id: string) => void
  onSettings?: () => void
  /** Told when `net/…` takes over the field (New chat hides its own button then). */
  onBridgedMode?: (on: boolean) => void
}) {
  useStore() // presence changes
  const [q, setQ] = useState('')
  const [users, setUsers] = useState<User[]>([])
  const [busy, setBusy] = useState(false)
  const [error, setError] = useState('')
  const input = useRef<HTMLInputElement>(null)
  // A phone number (when I have a line or a phone bridge) is `tel/+…` typed the usual way.
  const phone = !!bridged && (S.lines.some((l) => l.net === TEL) || !!S.bridges?.some((b) => b.net === TEL && !b.deleted))
  const number = phone ? parsePhone(q) : null
  const emergency = !!bridged && isEmergency(q.replace(/^tel\//i, ''))
  const bq = number ? `${TEL}/${number}` : q
  const viaBridge = !!bridged && !emergency && !!parseBridged(bq)
  useEffect(() => onBridgedMode?.(viaBridge), [viaBridge, onBridgedMode])

  useEffect(() => {
    // `matrix/…` is for the bridge, not the directory.
    if (viaBridge) return
    let live = true
    setBusy(true)
    const t = setTimeout(async () => {
      try {
        const r = await api<User[]>('GET', '/users', { query: { q: q.trim() } })
        if (live) {
          rememberUsers(r || [])
          setUsers(r || [])
          setError('')
        }
      } catch (err) {
        if (live) setError((err as Error).message)
      } finally {
        if (live) setBusy(false)
      }
    }, 200)
    return () => {
      live = false
      clearTimeout(t)
    }
  }, [q, viaBridge])

  // People (and bots), never bridges' own users or bridged people: those are in Settings › Bridges.
  const shown = peopleOnly(users).filter((u) => !isMe(u.addr) && !exclude.some((x) => sameAddr(x, u.addr)))
  const remote = looksRemote(q, S.disc?.domain)
  return (
    <div>
      <label className="label" htmlFor="people-q">
        {label}
      </label>
      <input
        id="people-q"
        className="field"
        type="search"
        value={q}
        onChange={(e) => setQ(e.target.value)}
        ref={input}
        placeholder={bridged === 'open' && S.bridges?.length ? (phone ? 'Name, address or phone number' : 'Name, address, or matrix/…') : 'Name, username or address'}
        autoCapitalize="none"
        autoCorrect="off"
        spellCheck={false}
        autoFocus={autoFocus}
        data-autofocus={autoFocus || undefined}
      />
      {emergency && (
        <p role="alert" className="mt-2 px-2 text-sm font-medium text-red-600 dark:text-red-400">
          {EMERGENCY_TEXT}
        </p>
      )}
      {viaBridge && <BridgedTarget q={bq} group={bridged === 'group'} onOpened={(id) => onOpened?.(id)} onSettings={() => onSettings?.()} />}
      {remote && !viaBridge && <ProtocolPicker q={q.trim()} selected={selected} exclude={exclude} onPick={onPick} />}
      <ul className="mt-2 max-h-[clamp(7rem,calc(100dvh-31rem),14rem)] space-y-0.5 overflow-y-auto" aria-label="People" hidden={remote || viaBridge || emergency}>
        {busy && !shown.length && (
          <li className="flex justify-center py-4 text-muted">
            <Spinner />
          </li>
        )}
        {error && <li className="px-2 py-3 text-sm text-red-600 dark:text-red-400">{error}</li>}
        {!busy && !error && !shown.length && <li className="px-2 py-3 text-sm text-muted">No one found.</li>}
        {shown.map((u) => {
          const on = selected.some((s) => sameAddr(s, u.addr))
          const pres = presenceFor(u)
          return (
            <li key={u.id}>
              <button
                type="button"
                aria-pressed={on}
                onClick={() => onPick(u)}
                className={`flex min-h-11 w-full items-center gap-3 rounded-xl px-2 py-1.5 text-left ${on ? 'bg-accent-soft' : 'hover:bg-raised'}`}
              >
                <MarkedAvatar name={u.display_name || u.addr} seed={u.addr} url={u.avatar_url} size="sm" mark={null} ring={RING.panel} presence={pres} />
                <span className="min-w-0 flex-1">
                  <span className="block truncate text-sm font-medium">
                    {u.display_name || u.addr}
                    {pres && <span className="sr-only">, {stateText(pres).toLowerCase()}</span>}
                  </span>
                  <span className="block truncate text-xs text-muted">{addrLine(u.addr, S.disc?.domain)}</span>
                </span>
                {on && <Icon name="check" className="size-5 text-accent dark:text-[#8db4ff]" />}
              </button>
            </li>
          )
        })}
      </ul>
      {bridged === 'open' && !remote && (!viaBridge || !parseBridged(q)?.text) && (
        <BridgeHints
          q={q}
          onSettings={() => onSettings?.()}
          onInsert={(prefix) => {
            setQ(prefix)
            input.current?.focus()
          }}
        />
      )}
    </div>
  )
}

/**
 * How to reach an address on another server: one row per network the
 * server offers (HFCP first), the unavailable ones greyed with the reason.
 */
function ProtocolPicker({ q, selected, exclude, onPick }: { q: string; selected: string[]; exclude: string[]; onPick: (u: User) => void }) {
  const [res, setRes] = useState<LookupResult | null>(null)
  const [busy, setBusy] = useState(true)
  const [failed, setFailed] = useState('')

  useEffect(() => {
    let live = true
    setBusy(true)
    setFailed('')
    const t = setTimeout(async () => {
      try {
        const r = await api<LookupResult>('GET', '/lookup', { query: { addr: q } })
        if (live) setRes(r)
      } catch (err) {
        if (live) {
          setRes(null)
          setFailed((err as Error).message)
        }
      } finally {
        if (live) setBusy(false)
      }
    }, 400)
    return () => {
      live = false
      clearTimeout(t)
    }
  }, [q])

  const state = pickerState(res, busy, !!failed)
  // A child's account (§6.13): the guardians say yes first.
  if (res && !busy && res.options[0]?.code === 'approval.needed') return <AskGuardians key={res.addr} addr={res.options[0].addr} why={res.options[0].why} />
  const pick = (o: LookupOption) => onPick({ id: o.addr, addr: o.addr, display_name: o.display_name || displayAddr(o.addr) })
  return (
    <div className="mt-2" aria-live="polite">
      {state === 'lookup' && (
        <p className="flex items-center gap-2 px-2 py-3 text-sm text-muted">
          <Spinner className="size-4" /> Looking up {displayAddr(q)}…
        </p>
      )}
      {state === 'error' && (
        <p className="px-2 py-3 text-sm text-red-600 dark:text-red-400">{failed || "Couldn't check that address right now. Try again later."}</p>
      )}
      {state === 'none' && <p className="px-2 pt-2 text-sm text-muted">There's no way to reach {displayAddr(q)} from here.</p>}
      {state === 'choose' && <p className="px-2 pt-2 text-sm text-muted">This address works on more than one network. Choose one.</p>}
      {res && !busy && (
        <ul className="mt-1 space-y-0.5" aria-label="Ways to reach them">
          {res.options.map((o) => {
            const on = selected.some((s) => sameAddr(s, o.addr))
            const gone = exclude.some((x) => sameAddr(x, o.addr))
            return (
              <li key={o.network}>
                <button
                  type="button"
                  aria-pressed={on}
                  disabled={!o.available || gone}
                  onClick={() => pick(o)}
                  className={`flex min-h-11 w-full items-center gap-3 rounded-xl px-2 py-1.5 text-left disabled:opacity-60 ${on ? 'bg-accent-soft' : 'enabled:hover:bg-raised'}`}
                >
                  <Avatar name={o.display_name || displayAddr(o.addr)} seed={o.addr} size="sm" />
                  <span className="min-w-0 flex-1">
                    <span className="flex items-center gap-2 text-sm font-medium">
                      <span className="truncate">{o.display_name || displayAddr(o.addr)}</span>
                      <span
                        className={`shrink-0 rounded-full px-2 py-0.5 text-xs ${o.trust === 'paired' ? 'bg-green-100 text-green-900 dark:bg-green-950 dark:text-green-100' : 'bg-raised text-muted'}`}
                      >
                        {optionLabel(o)}
                      </span>
                    </span>
                    {o.why && <span className="block text-xs text-muted">{o.why}</span>}
                  </span>
                  {on && <Icon name="check" className="size-5 text-accent dark:text-[#8db4ff]" />}
                </button>
              </li>
            )
          })}
        </ul>
      )}
    </div>
  )
}
