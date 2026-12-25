// SPDX-License-Identifier: AGPL-3.0-or-later
//
// Sidebar.tsx: account menu, search box and the conversation list.

import { memo, useEffect, useRef, useState } from 'react'
import { api, getSession } from '../lib/api'
import { S, activity, askJump, avatarOf, convTitle, isMe, lastMsg, nameIn, personName, presenceFor, setMyStatus, useStore, type Entry } from '../lib/store'
import { STATUS_CHOICES, fmtUntil, myShown, stateText, untilChoices, type Status } from '../lib/presence'
import { fmtListTime, previewText } from '../lib/text'
import type { Message } from '../lib/types'
import { Icon, Spinner, showError } from './ui'
import NewConversation from './NewConversation'
import AccountDialog from './Account'
import { listPreview } from '../lib/preview'
import AdminDialog from './Admin'
import { SecurityLock } from './ThirdParty'
import { testModeWaived } from '../lib/security'
import { isExternal } from '../lib/features'
import { convAvatarMark, previewPrefix } from '../lib/marks'
import { entryNetworks } from './Tier'
import { MarkedAvatar, PresenceShape, RING } from './Marks'
import { RequestsButton } from './Requests'
import { ApprovalsButton, ChildrenDialog, MyRulesButton } from './Children'
import { DialPad, phoneLines } from './Phone'

export default function Sidebar({ current, onOpen, onLogout }: { current: string | null; onOpen: (id: string | null) => void; onLogout: () => void }) {
  useStore()
  const [q, setQ] = useState('')
  const [creating, setCreating] = useState(false)
  const [dialling, setDialling] = useState(false)
  const entries = [...S.convs.values()].sort((a, b) => activity(b) - activity(a))

  return (
    <>
      <div className="flex items-center gap-1 px-3 pb-2 pt-3">
        <AccountMenu onLogout={onLogout} onOpen={(id) => onOpen(id)} />
        {phoneLines().length > 0 && (
          <button type="button" className="icon-btn" onClick={() => setDialling(true)} aria-label="Call a number" title="Call a number">
            <Icon name="keypad" />
          </button>
        )}
        <button type="button" className="icon-btn" onClick={() => setCreating(true)} aria-label="New conversation" title="New conversation">
          <Icon name="compose" />
        </button>
      </div>
      <div className="flex px-3 pb-2">
        <SecurityLock place="list" />
      </div>
      <div className="px-3 pb-2">
        <label className="relative block">
          <span className="sr-only">Search messages</span>
          <Icon name="search" className="pointer-events-none absolute left-3.5 top-1/2 size-4 -translate-y-1/2 text-muted" />
          <input
            type="search"
            value={q}
            onChange={(e) => setQ(e.target.value)}
            onKeyDown={(e) => e.key === 'Escape' && setQ('')}
            placeholder="Search messages"
            className="min-h-11 w-full rounded-full border border-transparent bg-raised pl-10 pr-4 text-fg placeholder:text-muted focus:border-accent focus:outline-none"
          />
        </label>
      </div>
      <div className="min-h-0 flex-1 overflow-y-auto px-2 pb-3">
        {!q.trim() && <MyRulesButton />}
        {!q.trim() && <ApprovalsButton />}
        {!q.trim() && <RequestsButton onOpenConv={(id) => onOpen(id)} />}
        {q.trim() ? (
          <SearchResults q={q.trim()} onOpen={(id) => onOpen(id)} />
        ) : entries.length ? (
          <ul className="space-y-0.5">
            {entries.map((e) => (
              <li key={e.info.id}>
                <ConvRow e={e} selected={e.info.id === current} onOpen={onOpen} v={rowVersion(e)} />
              </li>
            ))}
          </ul>
        ) : (
          <div className="px-4 py-10 text-center text-sm text-muted">
            <p className="font-medium text-fg">No conversations yet</p>
            <p className="mt-1">Start one with the pencil button above.</p>
          </div>
        )}
      </div>
      <DialPad open={dialling} onClose={() => setDialling(false)} onOpen={onOpen} />
      <NewConversation
        open={creating}
        onClose={() => setCreating(false)}
        onCreated={(id) => {
          setCreating(false)
          onOpen(id)
        }}
      />
    </>
  )
}

/** Everything a row shows, as one string, so memo() can skip unchanged rows. */
function rowVersion(e: Entry): string {
  const m = lastMsg(e)
  const other = e.info.type === 'direct' ? e.info.members.find((x) => !isMe(x.addr)) : undefined
  // Marks (lib/marks.ts): who is on which network.
  const nets = e.info.members.map((x) => [x.addr, x.network, x.kind, x.bridged?.net].join(':')).join(',')
  const pres = presenceFor(other)
  return [convTitle(e), e.unread, e.info.federation, e.info.tier, nets, JSON.stringify(e.info.bridges || null), m?.id, m?.edited, m?.deleted, m?.body?.text, e.typing.size, avatarOf(other?.addr), S.calls.get(e.info.id)?.state, pres?.state, pres?.mobile].join('|')
}

const ConvRow = memo(function ConvRow({ e, selected, onOpen }: { e: Entry; selected: boolean; onOpen: (id: string) => void; v: string }) {
  const title = convTitle(e)
  const m = lastMsg(e)
  const typing = e.typing.size > 0
  const unread = e.unread > 0
  const other = e.info.type === 'direct' ? e.info.members.find((x) => !isMe(x.addr)) : undefined
  // Presence (§6.12): direct chats with a person on this server (or my own bridge); never groups.
  const pres = presenceFor(other)
  return (
    <button
      type="button"
      onClick={() => onOpen(e.info.id)}
      aria-current={selected ? 'page' : undefined}
      className={`group/row flex w-full items-center gap-3 rounded-xl px-2.5 py-2 text-left transition-colors ${
        selected ? 'bg-accent-soft' : 'hover:bg-raised'
      }`}
    >
      {/* People on other networks: a badge on the avatar (a count for groups), and the preview starts "XMPP ·". */}
      <MarkedAvatar name={title} seed={other?.addr || e.info.id} url={other ? avatarOf(other.addr) : undefined} size="md" mark={convAvatarMark(e, isMe)} ring={RING.list} presence={pres} />
      <span className="min-w-0 flex-1">
        <span className="flex items-baseline gap-2">
          <span className={`truncate ${unread ? 'font-semibold' : 'font-medium'}`}>
            {title}
            {pres && <span className="sr-only">, {stateText(pres).toLowerCase()}</span>}
          </span>
          <FedMarker e={e} />
          <span className="ml-auto shrink-0 text-xs text-muted">{fmtListTime(m?.ts?.recv || e.info.created_at)}</span>
        </span>
        <span className="mt-0.5 flex items-center gap-2">
          <span className={`truncate text-sm ${typing ? 'text-accent dark:text-[#8db4ff]' : unread ? 'text-fg' : 'text-muted'}`}>
            {typing ? 'typing…' : previewPrefix(e, entryNetworks(e)) + listPreview(e, m)}
          </span>
          {unread && (
            <span className="ml-auto inline-flex h-5 min-w-5 shrink-0 items-center justify-center rounded-full bg-accent px-1.5 text-xs font-semibold text-white">
              {e.unread > 99 ? '99+' : e.unread}
              <span className="sr-only"> unread</span>
            </span>
          )}
        </span>
      </span>
    </button>
  )
})

export function FedMarker({ e }: { e: Entry }) {
  // Someone on another network (XMPP, Matrix, a bridge): the avatar badge and
  // the preview's "XMPP ·" say more than the globe (lib/marks.ts).
  if (isExternal(e.info)) return null
  if (e.info.federation === 'on')
    return (
      <span className="shrink-0 text-muted" title="Open to federation">
        <Icon name="globe" className="size-3.5" title="Open to federation" />
      </span>
    )
  if (e.info.federation === 'locked')
    return (
      <span className="shrink-0 text-muted" title="Federation locked (local only)">
        <Icon name="lock" className="size-3.5" title="Federation locked" />
      </span>
    )
  return null
}

function SearchResults({ q, onOpen }: { q: string; onOpen: (id: string) => void }) {
  const [res, setRes] = useState<Message[] | null>(null)
  const [busy, setBusy] = useState(false)
  useEffect(() => {
    let live = true
    setBusy(true)
    const t = setTimeout(async () => {
      try {
        const r = await api<{ messages: Message[] }>('GET', '/search', { query: { q, limit: 30 } })
        if (live) setRes(r.messages || [])
      } catch (err) {
        if (live) {
          showError(err)
          setRes([])
        }
      } finally {
        if (live) setBusy(false)
      }
    }, 250)
    return () => {
      live = false
      clearTimeout(t)
    }
  }, [q])

  if (busy && !res)
    return (
      <div className="flex justify-center py-8 text-muted">
        <Spinner />
      </div>
    )
  if (!res?.length) return <p className="px-4 py-8 text-center text-sm text-muted">{busy ? 'Searching…' : `No messages match “${q}”.`}</p>
  return (
    <ul className="space-y-0.5" aria-label="Search results">
      {res.map((m) => {
        const e = S.convs.get(m.conv)
        return (
          <li key={m.id}>
            <button
              type="button"
              className="w-full rounded-xl px-3 py-2.5 text-left hover:bg-raised"
              onClick={() => {
                if (!e) return showError(new Error('You’re no longer in that conversation.'))
                onOpen(m.conv)
                askJump(m.conv, m.id)
              }}
            >
              <span className="flex items-baseline gap-2 text-xs text-muted">
                <span className="truncate font-medium text-fg">{e ? convTitle(e) : 'Conversation'}</span>
                <span className="ml-auto shrink-0">{fmtListTime(m.ts.recv)}</span>
              </span>
              <span className="mt-0.5 block text-xs text-muted">{e ? nameIn(e, m.from.addr) : personName(m.from.addr)}</span>
              <span className="mt-0.5 line-clamp-2 text-sm">
                <Highlight text={previewText(m)} q={q} />
              </span>
            </button>
          </li>
        )
      })}
    </ul>
  )
}

/** Mark the first case-insensitive occurrence of q (as text, never HTML). */
function Highlight({ text, q }: { text: string; q: string }) {
  const i = text.toLowerCase().indexOf(q.toLowerCase())
  if (i < 0 || !q) return <>{text}</>
  return (
    <>
      {text.slice(0, i)}
      <mark className="rounded bg-accent-soft px-0.5 text-fg">{text.slice(i, i + q.length)}</mark>
      {text.slice(i + q.length)}
    </>
  )
}

const CONN_LABEL = {
  live: 'Connected',
  polling: 'Connected (fallback)',
  connecting: 'Connecting…',
  offline: 'Offline',
} as const

function AccountMenu({ onLogout, onOpen }: { onLogout: () => void; onOpen: (id: string) => void }) {
  useStore()
  const [open, setOpen] = useState(false)
  const [dialog, setDialog] = useState<'' | 'account' | 'admin' | 'children'>('')
  const [section, setSection] = useState('')
  const ref = useRef<HTMLDivElement>(null)
  const trigger = useRef<HTMLButtonElement>(null)
  // Another screen asks for a section of Account settings (New chat › "Settings › Bridges").
  useEffect(() => {
    const go = (ev: Event) => {
      setSection(String((ev as CustomEvent).detail || ''))
      setDialog('account')
    }
    window.addEventListener('hcp:settings', go)
    return () => window.removeEventListener('hcp:settings', go)
  }, [])
  const me = S.me
  const session = getSession()
  const host = session ? new URL(session.origin).host : ''

  useEffect(() => {
    if (!open) return
    const onDown = (ev: PointerEvent) => {
      if (!ref.current?.contains(ev.target as Node)) setOpen(false)
    }
    const onKey = (ev: KeyboardEvent) => {
      if (ev.key !== 'Escape') return
      setOpen(false)
      trigger.current?.focus()
    }
    document.addEventListener('pointerdown', onDown)
    document.addEventListener('keydown', onKey)
    return () => {
      document.removeEventListener('pointerdown', onDown)
      document.removeEventListener('keydown', onKey)
    }
  }, [open])

  if (!me) return <div className="flex-1" />
  // My presence (§6.12): what I chose wins, else what others see. While not
  // connected, the line says so instead.
  const self = S.presence.me
  const shown = self ? myShown(self) : null
  const live = S.conn === 'live' || S.conn === 'polling'
  const until = self && self.status !== 'auto' ? fmtUntil(self.until, new Date()) : ''
  const line = live && shown ? stateText(shown) + (until ? ` · ${until}` : '') : CONN_LABEL[S.conn]
  return (
    <div ref={ref} className="relative min-w-0 flex-1">
      <button
        ref={trigger}
        type="button"
        className="flex min-h-11 w-full items-center gap-2.5 rounded-xl px-1.5 text-left hover:bg-raised"
        aria-expanded={open}
        aria-haspopup="true"
        aria-label={`${me.display_name || me.addr}, ${line.toLowerCase()}. Status and account`}
        onClick={() => setOpen((o) => !o)}
      >
        <MarkedAvatar name={me.display_name || me.addr} seed={me.addr} url={me.avatar_url} size="sm" mark={null} ring={RING.rail} presence={live ? shown : { state: 'offline' }} />
        <span className="min-w-0">
          <span className="block truncate text-sm font-semibold">{me.display_name || me.addr}</span>
          <span className="block truncate text-xs text-muted">{line}</span>
        </span>
      </button>
      {open && (
        <div className="absolute left-0 top-full z-30 mt-1 max-h-[calc(100dvh-5rem)] w-80 max-w-[calc(100vw-1.5rem)] overflow-y-auto rounded-2xl border border-line bg-panel p-2 shadow-xl motion-safe:animate-[pop_120ms_ease-out]">
          <div className="px-3 py-2">
            <p className="truncate font-semibold">{me.display_name}</p>
            <p className="truncate text-sm text-muted">@{me.addr}</p>
          </div>
          {self && <StatusPicker current={self.status} until={until} onDone={() => setOpen(false)} />}
          <div className="flex items-center gap-2 rounded-xl bg-raised px-3 py-2 text-sm">
            <Icon name="server" className="size-4 shrink-0 text-muted" />
            <span className="min-w-0 flex-1">
              <span className="block truncate" title={session?.origin}>
                {host}
              </span>
              <span className="block text-xs text-muted">
                {CONN_LABEL[S.conn]}
                {S.disc?.insecure && !testModeWaived(session?.origin, S.disc) ? ' · not encrypted' : ''}
                {S.disc?.domain ? ` · ${S.disc.domain}` : ''}
              </span>
            </span>
          </div>
          <button
            type="button"
            onClick={() => {
              setOpen(false)
              setDialog('account')
            }}
            className="mt-1 flex min-h-11 w-full items-center gap-2 rounded-xl px-3 text-left text-sm hover:bg-raised"
          >
            <Icon name="user" className="size-4" />
            Account settings
          </button>
          {S.children.length > 0 && (
            <button
              type="button"
              onClick={() => {
                setOpen(false)
                setDialog('children')
              }}
              className="flex min-h-11 w-full items-center gap-2 rounded-xl px-3 text-left text-sm hover:bg-raised"
            >
              <Icon name="users" className="size-4" />
              Children
            </button>
          )}
          {me.admin && (
            <button
              type="button"
              onClick={() => {
                setOpen(false)
                setDialog('admin')
              }}
              className="flex min-h-11 w-full items-center gap-2 rounded-xl px-3 text-left text-sm hover:bg-raised"
            >
              <Icon name="shield" className="size-4" />
              Server administration
            </button>
          )}
          <button type="button" onClick={onLogout} className="flex min-h-11 w-full items-center gap-2 rounded-xl px-3 text-left text-sm text-red-600 hover:bg-raised dark:text-red-400">
            <Icon name="logout" className="size-4" />
            Log out
          </button>
        </div>
      )}
      {dialog === 'account' && (
        <AccountDialog
          open
          section={section}
          onClose={() => {
            setDialog('')
            setSection('')
            setTimeout(() => trigger.current?.focus())
          }}
          onOpenChat={(id) => {
            setDialog('')
            setSection('')
            onOpen(id)
          }}
          onLogout={onLogout}
        />
      )}
      {dialog === 'children' && <ChildrenDialog open onClose={() => (setDialog(''), void setTimeout(() => trigger.current?.focus()))} />}
      {dialog === 'admin' && <AdminDialog open onClose={() => (setDialog(''), void setTimeout(() => trigger.current?.focus()))} />}
    </div>
  )
}

/** The shape beside each status choice. */
const CHOICE_SHAPE: Record<Status, { state: 'online' | 'idle' | 'dnd' | 'offline' }> = {
  auto: { state: 'online' },
  idle: { state: 'idle' },
  dnd: { state: 'dnd' },
  invisible: { state: 'offline' },
}

/**
 * Choosing my status (§6.12): Online (automatic), Away, Do not disturb or
 * Invisible; the last three ask for how long. A radio group; the durations
 * open under the chosen one and take the focus.
 */
function StatusPicker({ current, until, onDone }: { current: Status; until: string; onDone: () => void }) {
  const [expand, setExpand] = useState<Status | null>(null)
  const [busy, setBusy] = useState(false)
  const firstChoice = useRef<HTMLButtonElement>(null)
  useEffect(() => {
    if (expand) firstChoice.current?.focus()
  }, [expand])
  const choose = async (status: Status, at: Date | null) => {
    setBusy(true)
    try {
      await setMyStatus(status, at)
      onDone()
    } catch (err) {
      showError(err)
    } finally {
      setBusy(false)
    }
  }
  return (
    <div role="radiogroup" aria-label="Status" className="mb-1 border-b border-line pb-1">
      {STATUS_CHOICES.map((c) => {
        const on = c.status === current
        const open = expand === c.status
        return (
          <div key={c.status}>
            <button
              type="button"
              role="radio"
              aria-checked={on}
              aria-expanded={c.status === 'auto' ? undefined : open}
              disabled={busy}
              onClick={() => (c.status === 'auto' ? void choose('auto', null) : setExpand(open ? null : c.status))}
              className={`flex min-h-11 w-full items-start gap-3 rounded-xl px-3 py-2 text-left hover:bg-raised ${on ? 'bg-raised' : ''}`}
            >
              <PresenceShape p={CHOICE_SHAPE[c.status]} className="mt-0.5 size-4" />
              <span className="min-w-0 flex-1">
                <span className="block text-sm font-medium">
                  {c.label}
                  {c.status === 'auto' && <span className="font-normal text-muted"> (automatic)</span>}
                </span>
                {on && until && <span className="block text-xs text-muted">{until.charAt(0).toUpperCase() + until.slice(1)}</span>}
                {c.about && <span className="mt-0.5 block text-xs text-muted">{c.about}</span>}
              </span>
              {on && <Icon name="check" className="mt-0.5 size-4 shrink-0 text-accent dark:text-[#8db4ff]" />}
              {c.status !== 'auto' && <Icon name="chevronDown" className={`mt-0.5 size-4 shrink-0 text-muted transition-transform ${open ? 'rotate-180' : ''}`} />}
            </button>
            {open && (
              <div role="group" aria-label={`${c.label}: for how long`} className="mb-1 ml-10 mr-1 flex flex-col">
                {untilChoices(new Date()).map((u, i) => (
                  <button
                    key={u.key}
                    ref={i === 0 ? firstChoice : undefined}
                    type="button"
                    disabled={busy}
                    onClick={() => void choose(c.status, u.until)}
                    className="flex min-h-9 items-center rounded-lg px-3 text-left text-sm hover:bg-raised"
                  >
                    {u.label}
                  </button>
                ))}
              </div>
            )}
          </div>
        )
      })}
    </div>
  )
}
