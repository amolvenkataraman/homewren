// SPDX-License-Identifier: AGPL-3.0-or-later
//
// Limits.tsx: who an account can talk to and what it may do (spec §6.10,
// §6.15), as an admin sets it for one person or for new accounts.

import { useId, useState, type FormEvent } from 'react'
import { FRIEND, limitWords, REACHES, readCount, RULES, sameLimits } from '../lib/limits'
import { REACH_TEXT } from '../lib/reach'
import type { Limits, Reach } from '../lib/types'
import { Spinner } from './ui'

const SELECT = 'min-h-10 w-full rounded-lg border border-line bg-bg px-2 text-sm text-fg'

export function ReachSelect({ value, onChange, disabled, label, className = SELECT }: { value: Reach; onChange: (r: Reach) => void; disabled?: boolean; label?: string; className?: string }) {
  return (
    <select className={className} value={value} disabled={disabled} onChange={(e) => onChange(e.target.value as Reach)} aria-label={label}>
      {REACHES.map((r) => (
        <option key={r} value={r}>
          {REACH_TEXT[r]}
        </option>
      ))}
    </select>
  )
}

/** The fields. onChange gets null while a number isn't one. */
export function LimitFields({ value, onChange }: { value: Limits; onChange: (l: Limits | null) => void }) {
  const id = useId()
  const [text, setText] = useState({ new_per_day: String(value.new_per_day ?? ''), per_hour: String(value.per_hour ?? '') })
  const [rules, setRules] = useState<Pick<Limits, 'calls' | 'files' | 'links'>>({ calls: value.calls, files: value.files, links: value.links })
  function tell(r: typeof rules, t: typeof text) {
    const day = readCount(t.new_per_day)
    const hour = readCount(t.per_hour)
    if (!day.ok || !hour.ok) return onChange(null)
    onChange(JSON.parse(JSON.stringify({ calls: r.calls || undefined, files: r.files || undefined, links: r.links || undefined, new_per_day: day.n, per_hour: hour.n })) as Limits)
  }
  const rule = (k: 'calls' | 'files', name: string) => (
    <label className="block text-sm">
      <span className="mb-1 block font-medium">{name}</span>
      <select
        className={SELECT}
        value={rules[k] || ''}
        onChange={(e) => {
          const next = { ...rules, [k]: e.target.value as Limits['calls'] }
          setRules(next)
          tell(next, text)
        }}
      >
        {RULES.map((r) => (
          <option key={r.value} value={r.value}>
            {r.name}
          </option>
        ))}
      </select>
    </label>
  )
  const count = (k: 'new_per_day' | 'per_hour', name: string, hint: string) => {
    const ok = readCount(text[k]).ok
    return (
      <div className="text-sm">
        <label htmlFor={`${id}-${k}`} className="mb-1 block font-medium">
          {name}
        </label>
        <input
          id={`${id}-${k}`}
          className="field"
          inputMode="numeric"
          placeholder="No limit"
          value={text[k]}
          aria-invalid={!ok}
          aria-describedby={`${id}-${k}-hint`}
          onChange={(e) => {
            const next = { ...text, [k]: e.target.value }
            setText(next)
            tell(rules, next)
          }}
        />
        <p id={`${id}-${k}-hint`} className={`mt-1 text-xs ${ok ? 'text-muted' : 'text-red-600 dark:text-red-400'}`}>
          {ok ? hint : 'A whole number, or empty for no limit.'}
        </p>
      </div>
    )
  }
  return (
    <div className="grid gap-3 sm:grid-cols-2">
      {rule('calls', 'Calls')}
      {rule('files', 'Attachments, sent and opened')}
      {count('new_per_day', 'New people outside, a day', 'People on other servers they write to first. 0: only answer.')}
      {count('per_hour', 'Messages outside, an hour', 'To chats with someone who isn’t on this server.')}
      <label className="flex min-h-11 cursor-pointer items-center gap-3 text-sm sm:col-span-2">
        <input
          type="checkbox"
          className="size-5 accent-[var(--c-accent)]"
          checked={!rules.links}
          onChange={(e) => {
            const next = { ...rules, links: e.target.checked ? undefined : ('off' as const) }
            setRules(next)
            tell(next, text)
          }}
        />
        Can have bots and bridges of their own
      </label>
    </div>
  )
}

/** Who they can talk to and what they may do, with Save. reach is left out for a child: their guardians set it. */
export function LimitsForm({ reach, limits, saveLabel = 'Save', onSave, onCancel }: { reach?: Reach; limits: Limits; saveLabel?: string; onSave: (reach: Reach | undefined, limits: Limits) => Promise<void>; onCancel?: () => void }) {
  const [r, setR] = useState(reach)
  const [l, setL] = useState<Limits | null>(limits)
  const [preset, setPreset] = useState(0) // bumped to refill the fields
  const [busy, setBusy] = useState(false)
  const same = r === reach && !!l && sameLimits(l, limits)
  async function submit(e: FormEvent) {
    e.preventDefault()
    if (!l) return
    setBusy(true)
    await onSave(r, l).finally(() => setBusy(false))
  }
  return (
    <form onSubmit={submit} className="space-y-3 rounded-xl border border-line bg-panel p-3">
      {r && (
        <label className="block text-sm">
          <span className="mb-1 block font-medium">Can talk to</span>
          <ReachSelect value={r} onChange={setR} />
        </label>
      )}
      <LimitFields key={preset} value={l || limits} onChange={setL} />
      <div className="flex flex-wrap items-center gap-2">
        {r && (
          <button
            type="button"
            className="btn-secondary"
            onClick={() => {
              setR(FRIEND.reach)
              setL(FRIEND.limits)
              setPreset((n) => n + 1)
            }}
          >
            Fill in for a friend
          </button>
        )}
        <span className="flex-1" />
        {onCancel && (
          <button type="button" className="btn-secondary" onClick={onCancel}>
            Cancel
          </button>
        )}
        <button type="submit" className="btn-primary" disabled={busy || !l || same}>
          {busy && <Spinner className="size-4" />} {saveLabel}
        </button>
      </div>
    </form>
  )
}

/** One line under a person's name: what is limited. */
export function LimitNote({ limits }: { limits?: Limits }) {
  const words = limitWords(limits)
  if (!words.length) return null
  return <p className="mt-1 text-xs text-muted">Limited: {words.join(', ')}</p>
}
