// SPDX-License-Identifier: AGPL-3.0-or-later
//
// BotTools.tsx: using bots in a chat (spec §11.8): the menu that opens on `/`
// (commands) and `@` (people), the form for a command's options, the buttons
// under a bot's message, and the line that says a bot is working on it or
// didn't respond.

import { useEffect, useRef, useState, type FormEvent } from 'react'
import { commandOptions, type BotCommand } from '../lib/botcmd'
import { memberNetwork, networkLabel } from '../lib/features'
import { dismiss, interactionsIn, pressButton, runCommand } from '../lib/interactions'
import { avatarOf, nameIn, type Entry } from '../lib/store'
import type { Member, Message } from '../lib/types'
import { Avatar, Icon, Spinner, showError } from './ui'

export type Suggestion = { key: string; command?: BotCommand; member?: Member }

/** The list over the message box. The box keeps the focus; arrows, Enter and Tab are handled there. */
export function Suggestions({ e, list, at, onPick, id }: { e: Entry; list: Suggestion[]; at: number; onPick: (s: Suggestion) => void; id: string }) {
  const ref = useRef<HTMLUListElement>(null)
  useEffect(() => {
    ref.current?.children[at]?.scrollIntoView({ block: 'nearest' })
  }, [at])
  return (
    <ul
      ref={ref}
      id={id}
      role="listbox"
      aria-label={list[0]?.command ? 'Commands' : 'People'}
      className="absolute inset-x-1 bottom-full z-10 mb-1.5 max-h-72 overflow-y-auto rounded-2xl border border-line bg-panel p-1.5 shadow-xl"
    >
      {list.map((s, i) => (
        <li
          key={s.key}
          id={`${id}-${i}`}
          role="option"
          aria-selected={i === at}
          // Not a click: that would take the focus from the box first.
          onPointerDown={(ev) => {
            ev.preventDefault()
            onPick(s)
          }}
          className={`flex min-h-11 cursor-pointer items-center gap-3 rounded-xl px-3 py-1.5 text-sm ${i === at ? 'bg-raised' : 'hover:bg-raised'}`}
        >
          {s.command ? (
            <>
              <Icon name="bot" className="size-4 shrink-0 text-muted" />
              <span className="min-w-0 flex-1">
                <span className="block truncate font-medium">/{s.command.name}</span>
                <span className="block truncate text-xs text-muted">{s.command.description}</span>
              </span>
              <span className="shrink-0 text-xs text-muted">{nameIn(e, s.command.bot)}</span>
            </>
          ) : (
            <>
              <Avatar name={nameIn(e, s.member!.addr)} seed={s.member!.addr} url={avatarOf(s.member!.addr)} size="sm" />
              <span className="min-w-0 flex-1 truncate font-medium">{nameIn(e, s.member!.addr)}</span>
              {s.member!.kind === 'bot' && <BotTag />}
              {memberNetwork(e.info, s.member!) && <span className="shrink-0 text-xs text-muted">{networkLabel(memberNetwork(e.info, s.member!))}</span>}
            </>
          )}
        </li>
      ))}
    </ul>
  )
}

export function BotTag() {
  return <span className="shrink-0 rounded-full bg-raised px-1.5 py-0.5 text-[11px] font-medium leading-none text-muted">Bot</span>
}

/** A command's options, above the message box. */
export function CommandForm({ e, cmd, onClose }: { e: Entry; cmd: BotCommand; onClose: () => void }) {
  const [form, setForm] = useState<Record<string, string | boolean>>({})
  const [error, setError] = useState('')
  const [busy, setBusy] = useState(false)
  const set = (k: string, v: string | boolean) => {
    setForm((f) => ({ ...f, [k]: v }))
    setError('')
  }
  async function submit(ev: FormEvent) {
    ev.preventDefault()
    const r = commandOptions(cmd, form)
    if ('error' in r) return setError(r.error)
    setBusy(true)
    try {
      await runCommand(e.info.id, cmd, r.options)
      onClose()
    } catch (err) {
      setError((err as Error).message)
      setBusy(false)
    }
  }
  return (
    <form
      onSubmit={submit}
      onKeyDown={(ev) => {
        if (ev.key !== 'Escape') return
        ev.preventDefault()
        onClose()
      }}
      aria-label={`Command ${cmd.name}`}
      className="mx-1 mb-1.5 max-h-[50dvh] space-y-3 overflow-y-auto rounded-2xl border border-line bg-panel p-3 text-sm"
    >
      <div className="flex items-start gap-2">
        <div className="min-w-0 flex-1">
          <p className="font-semibold">/{cmd.name}</p>
          <p className="text-xs text-muted">
            {cmd.description} · {nameIn(e, cmd.bot)}
          </p>
        </div>
        <button type="button" className="icon-btn -m-1.5 size-10" onClick={onClose} aria-label="Cancel command">
          <Icon name="close" className="size-4" />
        </button>
      </div>
      {(cmd.options || []).map((o, i) => {
        const id = `opt-${cmd.name}-${o.name}`
        const v = form[o.name]
        const pick = o.choices?.map((c) => ({ value: String(c.value), label: c.label })) || (o.type === 'user' ? e.info.members.map((m) => ({ value: m.addr, label: nameIn(e, m.addr) })) : null)
        if (o.type === 'boolean')
          return (
            <label key={o.name} className="flex min-h-11 items-center gap-3">
              <input type="checkbox" autoFocus={i === 0} checked={!!v} onChange={(ev) => set(o.name, ev.target.checked)} className="size-5 accent-accent" />
              <span>
                {o.name} <span className="text-muted">· {o.description}</span>
              </span>
            </label>
          )
        return (
          <div key={o.name}>
            <label htmlFor={id} className="mb-1 block text-xs font-medium">
              {o.name} <span className="font-normal text-muted">· {o.description}{o.required ? '' : ' (optional)'}</span>
            </label>
            {pick ? (
              <select id={id} autoFocus={i === 0} className="field" value={(v as string) || ''} onChange={(ev) => set(o.name, ev.target.value)}>
                <option value="">Choose…</option>
                {pick.map((c) => (
                  <option key={c.value} value={c.value}>
                    {c.label}
                  </option>
                ))}
              </select>
            ) : (
              <input
                id={id}
                autoFocus={i === 0}
                className="field"
                value={(v as string) || ''}
                onChange={(ev) => set(o.name, ev.target.value)}
                inputMode={o.type === 'integer' ? 'numeric' : o.type === 'number' ? 'decimal' : undefined}
                maxLength={o.type === 'text' ? 2000 : 32}
                autoComplete="off"
              />
            )}
          </div>
        )
      })}
      {error && (
        <p role="alert" className="text-red-600 dark:text-red-400">
          {error}
        </p>
      )}
      <button type="submit" className="btn-primary w-full" disabled={busy}>
        {busy && <Spinner className="size-4" />} Run
      </button>
    </form>
  )
}

/** The buttons under a bot's message. `busy` is the one pressed, while the bot hasn't answered. */
export function MessageButtons({ m, busy }: { m: Message; busy: string }) {
  if (!m.actions?.length || m.deleted) return null
  const tone = { primary: 'border-accent bg-accent text-white enabled:hover:bg-accent-hover', danger: 'border-red-600 text-red-600 enabled:hover:bg-red-600/10 dark:border-red-400 dark:text-red-400', default: 'border-line bg-panel enabled:hover:bg-raised' }
  return (
    <div className="mt-1.5 flex max-w-full flex-wrap gap-1.5" role="group" aria-label="Buttons">
      {m.actions.map((a) => (
        <button
          key={a.id}
          type="button"
          disabled={!!busy}
          onClick={() => pressButton(m, a.id).catch(showError)}
          className={`inline-flex min-h-9 max-w-full items-center gap-1.5 rounded-full border px-3.5 py-1 text-left text-sm font-medium transition-colors disabled:opacity-60 pointer-coarse:min-h-11 ${tone[a.style || 'default'] || tone.default}`}
        >
          {busy === a.id && <Spinner className="size-3.5" />}
          <span className="min-w-0 break-words">{a.label}</span>
        </button>
      ))}
    </div>
  )
}

/** "Chores is working on it…", "Chores didn't respond". */
export function InteractionLines({ e }: { e: Entry }) {
  const list = interactionsIn(e.info.id)
  if (!list.length) return null
  return (
    <ul className="mx-1 mb-1 space-y-0.5 text-xs text-muted" role="status">
      {list.map((i) => (
        <li key={i.key} className="flex min-h-8 items-center gap-2 px-2">
          {i.state === 'silent' ? <Icon name="alert" className="size-3.5" /> : <Spinner className="size-3" />}
          <span className="min-w-0 flex-1 truncate">
            {nameIn(e, i.bot)} {i.state === 'waiting' ? 'is answering…' : i.state === 'working' ? 'is working on it…' : 'didn’t respond.'}
          </span>
          {i.state === 'silent' && (
            <button type="button" className="icon-btn size-8" onClick={() => dismiss(i.key)} aria-label="Dismiss">
              <Icon name="close" className="size-3.5" />
            </button>
          )}
        </li>
      ))}
    </ul>
  )
}
