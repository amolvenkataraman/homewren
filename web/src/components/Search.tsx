// SPDX-License-Identifier: AGPL-3.0-or-later
//
// Search.tsx: the search box over the conversation list, its filters and the
// results (spec §7). What the typed text means is in lib/search.ts.

import { useEffect, useRef, useState, type ReactNode } from 'react'
import { api } from '../lib/api'
import { S, activity, askJump, avatarOf, canon, convTitle, isMe, nameIn, others, personName, shownName, useStore } from '../lib/store'
import { HAS, addDays, dayOf, groupByDay, hasFilters, matchChoices, parseSearch, pieces, searchQuery, whenLabel, type Choice, type FilterKey, type Filters, type Group, type Match } from '../lib/search'
import { fmtTime, previewText, safeMediaUrl } from '../lib/text'
import { bridgeUserOf } from '../lib/bridges'
import type { Message } from '../lib/types'
import { Avatar, Icon, Spinner, showError, type IconName } from './ui'

/** Ask the search box to search in one chat ("Search in this chat"). */
export function searchIn(conv: string) {
  window.dispatchEvent(new CustomEvent('homewren:search', { detail: conv }))
}

function people(): Choice[] {
  const seen = new Map<string, Choice>()
  for (const e of S.convs.values())
    for (const m of e.info.members)
      if (!isMe(m.addr) && !bridgeUserOf(m.addr, S.disc?.domain) && !seen.has(canon(m.addr))) seen.set(canon(m.addr), { id: m.addr, name: shownName(m), also: m.addr })
  return [{ id: 'me', name: 'Me', also: S.me ? `${S.me.addr} ${S.me.display_name}` : '' }, ...[...seen.values()].sort((a, b) => a.name.localeCompare(b.name))]
}
const chats = (): Choice[] => [...S.convs.values()].sort((a, b) => activity(b) - activity(a)).map((e) => ({ id: e.info.id, name: convTitle(e) }))

const FILTERS: { key: FilterKey; label: string }[] = [
  { key: 'from', label: 'From' },
  { key: 'in', label: 'Chat' },
  { key: 'has', label: 'With' },
  { key: 'when', label: 'Date' },
]
const HAS_ICON: Record<string, IconName> = { image: 'image', video: 'video', file: 'file', link: 'link', voicemail: 'voicemail' }

function chosen(key: FilterKey, f: Filters): string {
  if (key === 'from') return f.from ? (f.from === 'me' ? 'Me' : personName(f.from)) : ''
  if (key === 'in') {
    const e = f.conv && S.convs.get(f.conv)
    return e ? convTitle(e) : ''
  }
  if (key === 'has') return HAS.find((h) => h.id === f.has)?.name || ''
  return whenLabel(f, new Date())
}
function without(key: FilterKey, f: Filters): Filters {
  const { from, conv, has, after, before } = f
  if (key === 'from') return { conv, has, after, before }
  if (key === 'in') return { from, has, after, before }
  if (key === 'has') return { from, conv, after, before }
  return { from, conv, has }
}

/** The box, its filters, and below them the results, or `children` while nothing is searched for. */
export default function Search({ onOpen, children }: { onOpen: (id: string | null) => void; children: ReactNode }) {
  useStore()
  const [typed, setTyped] = useState('')
  const [filters, setFilters] = useState<Filters>({})
  const [picking, setPicking] = useState<FilterKey | null>(null)
  const [active, setActive] = useState(false)
  const input = useRef<HTMLInputElement>(null)
  const area = useRef<HTMLDivElement>(null)

  const parsed = parseSearch(typed, filters, { people: people(), convs: chats() }, new Date())
  const open = picking || parsed.open?.key || null
  const text = parsed.text.trim()
  const searching = !!text || hasFilters({ ...filters, conv: undefined })

  function clear() {
    setTyped('')
    setFilters({})
    setPicking(null)
  }
  function type(v: string, enter = false) {
    const p = parseSearch(v, filters, { people: people(), convs: chats() }, new Date(), enter)
    setPicking(null)
    setFilters(p.filters)
    // Finished filters leave the text; one being typed stays in it.
    setTyped(p.open || JSON.stringify(p.filters) === JSON.stringify(filters) ? v : p.text)
  }
  function pick(f: Filters) {
    setFilters(f)
    if (parsed.open) setTyped(parsed.text)
    setPicking(null)
    input.current?.focus()
  }
  useEffect(() => {
    const on = (ev: Event) => {
      setTyped('')
      setPicking(null)
      setFilters({ conv: String((ev as CustomEvent).detail) })
      setActive(true)
      if (!area.current?.offsetParent) onOpen(null) // on a phone the chat covers the list
      setTimeout(() => input.current?.focus())
    }
    window.addEventListener('homewren:search', on)
    return () => window.removeEventListener('homewren:search', on)
  }, [onOpen])

  const showFilters = active || !!picking || !!typed || hasFilters(filters)
  return (
    <div
      ref={area}
      className="flex min-h-0 flex-1 flex-col"
      onFocus={(ev) => ev.target === input.current && setActive(true)}
      onBlur={(ev) => !area.current?.contains(ev.relatedTarget as Node | null) && setActive(false)}
      onKeyDown={(ev) => {
        if (ev.key !== 'Escape') return
        if (picking) setPicking(null)
        else clear()
      }}
    >
      <div className="px-3 pb-2">
        <label className="relative block">
          <span className="sr-only">Search messages</span>
          <Icon name="search" className="pointer-events-none absolute left-3.5 top-1/2 size-4 -translate-y-1/2 text-muted" />
          <input
            ref={input}
            type="text"
            role="searchbox"
            enterKeyHint="search"
            autoComplete="off"
            value={typed}
            onChange={(e) => type(e.target.value)}
            onKeyDown={(e) => e.key === 'Enter' && !e.nativeEvent.isComposing && type(typed, true)}
            placeholder="Search messages"
            className="min-h-11 w-full rounded-full border border-transparent bg-raised pl-10 pr-11 text-fg placeholder:text-muted focus:border-accent focus:outline-none"
          />
          {(typed || hasFilters(filters)) && (
            <button type="button" className="absolute right-0 top-0 inline-flex size-11 items-center justify-center rounded-full text-muted hover:text-fg" onClick={clear} aria-label="Clear the search">
              <Icon name="close" className="size-4" />
            </button>
          )}
        </label>
        {showFilters && (
          <div className="mt-2 flex flex-wrap gap-1.5" role="group" aria-label="Filters" onMouseDown={(ev) => ev.preventDefault() /* the box keeps the focus */}>
            {FILTERS.map(({ key, label }) => {
              const value = chosen(key, filters)
              return (
                <span key={key} className={`inline-flex min-h-8 max-w-full items-center rounded-full border text-sm ${value ? 'border-transparent bg-accent-soft font-medium' : open === key ? 'border-accent' : 'border-line'}`}>
                  <button type="button" className={`inline-flex min-h-8 min-w-0 items-center gap-1 rounded-full pl-3 ${value ? 'pr-1' : 'pr-2 text-muted hover:text-fg'}`} aria-expanded={open === key} onClick={() => setPicking(picking === key ? null : key)}>
                    <span className="truncate">{value ? (key === 'from' ? `From ${value}` : key === 'in' ? `In ${value}` : value) : label}</span>
                    {!value && <Icon name="chevronDown" className="size-3.5" />}
                  </button>
                  {value && (
                    <button type="button" className="inline-flex size-8 shrink-0 items-center justify-center rounded-full text-muted hover:text-fg" onClick={() => setFilters(without(key, filters))} aria-label={`Remove: ${value}`}>
                      <Icon name="close" className="size-3.5" />
                    </button>
                  )}
                </span>
              )
            })}
          </div>
        )}
      </div>
      <div className="min-h-0 flex-1 overflow-y-auto px-2 pb-3">
        {open ? (
          <Choices kind={open} q={picking ? '' : parsed.open?.q || ''} filters={filters} onPick={pick} />
        ) : searching ? (
          <Results text={text} filters={filters} onOpen={onOpen} />
        ) : filters.conv ? (
          <p className="px-4 py-8 text-center text-sm text-muted">Type a word to look for in this chat.</p>
        ) : (
          children
        )}
      </div>
    </div>
  )
}

const ROW = 'flex min-h-11 w-full items-center gap-3 rounded-xl px-2.5 py-1.5 text-left hover:bg-raised'

function Choices({ kind, q, filters, onPick }: { kind: FilterKey; q: string; filters: Filters; onPick: (f: Filters) => void }) {
  if (kind === 'when') return <Dates q={q} filters={filters} onPick={onPick} />
  const all: Choice[] = kind === 'from' ? people() : kind === 'in' ? chats() : HAS
  const list = matchChoices(all, q)
  const set = (id: string): Filters => (kind === 'from' ? { ...filters, from: id } : kind === 'in' ? { ...filters, conv: id } : { ...filters, has: id as Filters['has'] })
  if (!list.length) return <p className="px-4 py-8 text-center text-sm text-muted">{kind === 'from' ? `Nobody here is called “${q}”.` : kind === 'in' ? `No chat is called “${q}”.` : 'Try picture, file, link or voicemail.'}</p>
  return (
    <ul className="space-y-0.5" aria-label={kind === 'from' ? 'People' : kind === 'in' ? 'Chats' : 'Kinds of message'}>
      {list.map((c) => {
        const e = kind === 'in' ? S.convs.get(c.id) : undefined
        const addr = kind === 'from' ? (c.id === 'me' ? S.me?.addr || '' : c.id) : e?.info.type === 'direct' ? others(e)[0]?.addr : undefined
        return (
          <li key={c.id}>
            <button type="button" className={ROW} onClick={() => onPick(set(c.id))}>
              {kind === 'has' ? (
                <span className="inline-flex size-9 items-center justify-center rounded-full bg-raised text-muted">
                  <Icon name={HAS_ICON[c.id]} className="size-4.5" />
                </span>
              ) : (
                <Avatar name={c.id === 'me' ? S.me?.display_name || 'Me' : c.name} seed={addr || c.id} url={avatarOf(addr)} size="sm" />
              )}
              <span className="truncate">{c.name}</span>
            </button>
          </li>
        )
      })}
    </ul>
  )
}

function Dates({ q, filters, onPick }: { q: string; filters: Filters; onPick: (f: Filters) => void }) {
  const today = dayOf(new Date())
  const quick: [string, string, string?][] = [
    ['Today', today, addDays(today, 1)],
    ['Yesterday', addDays(today, -1), today],
    ['Last 7 days', addDays(today, -6)],
    ['Last 30 days', addDays(today, -29)],
    ['This year', `${today.slice(0, 4)}-01-01`],
  ]
  return (
    <div>
      {q && <p className="px-2.5 pb-2 text-sm text-muted">A day like 2026-12-24, yesterday, monday, march or 2025.</p>}
      <ul className="space-y-0.5" aria-label="Dates">
        {quick.map(([label, after, before]) => (
          <li key={label}>
            <button type="button" className={ROW} onClick={() => onPick({ ...without('when', filters), after, before })}>
              {label}
            </button>
          </li>
        ))}
      </ul>
      <div className="mt-2 grid grid-cols-2 gap-2 px-2.5">
        <label className="text-sm">
          <span className="label">From</span>
          <input type="date" className="field px-2.5" max={today} value={filters.after || ''} onChange={(ev) => ev.target.value && onPick({ ...filters, after: ev.target.value })} />
        </label>
        <label className="text-sm">
          <span className="label">Until</span>
          <input type="date" className="field px-2.5" max={today} value={filters.before ? addDays(filters.before, -1) : ''} onChange={(ev) => ev.target.value && onPick({ ...filters, before: addDays(ev.target.value, 1) })} />
        </label>
      </div>
    </div>
  )
}

interface Found {
  messages: Message[]
  matches: Match[]
  next?: string
}

function Results({ text, filters, onOpen }: { text: string; filters: Filters; onOpen: (id: string) => void }) {
  const [res, setRes] = useState<Found | null>(null)
  const [busy, setBusy] = useState(true)
  const [seen, setSeen] = useState('')
  const what = JSON.stringify([text, filters])
  const now = useRef(what)
  now.current = what

  async function load(cursor?: string) {
    setBusy(true)
    try {
      const r = await api<Partial<Found>>('GET', '/search', { query: searchQuery(text, filters, cursor) })
      if (now.current !== what) return
      const page = { messages: r.messages || [], matches: r.matches || [], next: r.next }
      setRes((old) => (cursor && old ? { ...page, messages: [...old.messages, ...page.messages], matches: [...old.matches, ...page.matches] } : page))
      // The server looks through so much at a time: nothing yet isn't nothing.
      if (!page.messages.length && page.next) return void load(page.next)
    } catch (err) {
      if (now.current !== what) return
      showError(err)
      if (!cursor) setRes({ messages: [], matches: [] })
    } finally {
      if (now.current === what) setBusy(false)
    }
  }
  useEffect(() => {
    setBusy(true)
    const t = setTimeout(() => void load(), 200)
    return () => clearTimeout(t)
    // load belongs to `what`
  }, [what])

  if (busy && !res)
    return (
      <div className="flex justify-center py-8 text-muted">
        <Spinner />
      </div>
    )
  if (!res?.messages.length)
    return <p className="px-4 py-8 text-center text-sm text-muted">{busy ? 'Searching…' : text ? `No messages match “${text}”.` : 'No messages like that.'}</p>
  const { exact, similar } = groupByDay(res.messages, res.matches)
  const list = (groups: Group<Message>[]) =>
    groups.map((g) => (
      <section key={g.day}>
        <h3 className="px-3 pb-1 pt-3 text-xs font-medium text-muted">{dayLabel(g.day)}</h3>
        <ul className="space-y-0.5">
          {g.hits.map(({ m, match }) => (
            <li key={m.id}>
              <Hit
                m={m}
                marks={match.marks}
                chat={!filters.conv}
                seen={seen === m.id}
                onOpen={() => {
                  setSeen(m.id)
                  onOpen(m.conv)
                  askJump(m.conv, m.id, m.n)
                }}
              />
            </li>
          ))}
        </ul>
      </section>
    ))
  return (
    <div aria-label="Search results" role="region" aria-busy={busy}>
      {list(exact)}
      {similar.length > 0 && (
        <>
          <h2 className={`px-3 text-sm font-semibold ${exact.length ? 'mt-3 border-t border-line pt-4' : 'pt-1'}`}>Similar spellings</h2>
          {list(similar)}
        </>
      )}
      {res.next && (
        <div className="flex justify-center pt-2">
          <button type="button" className="btn-ghost text-sm" disabled={busy} onClick={() => void load(res.next)}>
            Show more
          </button>
        </div>
      )}
    </div>
  )
}

function dayLabel(day: string): string {
  const today = dayOf(new Date())
  if (day === today) return 'Today'
  if (day === addDays(today, -1)) return 'Yesterday'
  const [y, m, d] = day.split('-').map(Number)
  return new Intl.DateTimeFormat(undefined, { weekday: 'long', month: 'short', day: 'numeric', ...(day.slice(0, 4) !== today.slice(0, 4) && { year: 'numeric' }) }).format(new Date(y, m - 1, d))
}

function Hit({ m, marks, chat, seen, onOpen }: { m: Message; marks?: [number, number][]; chat: boolean; seen: boolean; onOpen: () => void }) {
  const e = S.convs.get(m.conv)
  const image = m.files?.find((f) => f.mime?.startsWith('image/'))
  const thumb = safeMediaUrl(image?.thumb || image?.url)
  // The marks are for what it says; a picture without words has its usual name.
  const said = m.body?.text || m.transcript?.text || (m.type === 'msg.file' ? '' : m.fallback) || ''
  return (
    <button
      type="button"
      aria-current={seen || undefined}
      className={`flex w-full items-center gap-3 rounded-xl px-3 py-2 text-left ${seen ? 'bg-accent-soft' : 'hover:bg-raised'}`}
      onClick={() => (e ? onOpen() : showError(new Error('You’re no longer in that conversation.')))}
    >
      <span className="min-w-0 flex-1">
        <span className="flex items-baseline gap-2 text-xs text-muted">
          <span className="truncate">
            <span className="font-medium text-fg">{e ? nameIn(e, m.from.addr) : personName(m.from.addr)}</span>
            {chat && (e?.info.type !== 'direct' || isMe(m.from.addr)) && ` · ${e ? convTitle(e) : 'Conversation'}`}
          </span>
          <span className="ml-auto shrink-0">{fmtTime(m.ts.recv)}</span>
        </span>
        <span className="mt-0.5 line-clamp-2 text-sm [overflow-wrap:anywhere]">
          {m.voicemail && said && <Icon name="voicemail" className="mr-1.5 inline size-4 align-[-3px] text-muted" />}
          {pieces(said || previewText(m), said ? marks : []).map((p, i) =>
            p.on ? (
              <mark key={i} className="rounded bg-amber-200 px-0.5 text-fg dark:bg-amber-400/35">
                {p.t}
              </mark>
            ) : (
              <span key={i}>{p.t}</span>
            ),
          )}
        </span>
      </span>
      {thumb && <img src={thumb} alt="" className="size-11 shrink-0 rounded-lg object-cover" />}
    </button>
  )
}
