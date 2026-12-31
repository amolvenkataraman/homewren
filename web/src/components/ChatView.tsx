// SPDX-License-Identifier: AGPL-3.0-or-later
//
// ChatView.tsx: the open conversation: header, message list and composer.
//
// The list shows persisted messages ascending by n, with this session's
// disappearing messages merged in by time and our pending sends at the end.
// It keeps the view pinned to the bottom while you're there (whenever the
// content or the space for it changes, and only then), keeps your place when
// older history is prepended, loads older pages when you scroll near the top,
// and posts the read marker for the highest message on screen while the page
// is visible. Scrolled up, a button leads back to the latest message. A search
// result from long ago opens just that part of the chat (lib/store.ts,
// loadAround); scrolling loads on from there in both directions.

import { useCallback, useEffect, useLayoutEffect, useRef, useState } from 'react'
import { api } from '../lib/api'
import { deleteMessage, discard, markRead, retry, toggleReaction } from '../lib/actions'
import {
  S,
  amOwner,
  avatarOf,
  convTitle,
  findMsg,
  isMe,
  loadAround,
  loadLatest,
  loadNewer,
  loadOlder,
  memberOf,
  myReadN,
  nameIn,
  others,
  presenceFor,
  quoteState,
  sameAddr,
  sortedMsgs,
  useStore,
  type Entry,
  type Pending,
  takeJump,
} from '../lib/store'
import { fmtSeparator } from '../lib/text'
import type { Message } from '../lib/types'
import { confirmAction, copyText, Icon, showError, Spinner, toast } from './ui'
import { SecurityLock } from './ThirdParty'
import { MessageRow, PendingRow, TypingRow, type MenuAt, type MsgAction } from './Message'
import MessageMenu, { type MenuAction } from './MessageMenu'
import Composer, { type ComposerMode } from './Composer'
import { FedMarker } from './Sidebar'
import { CallButtons, CallLogRow, CallStage } from './Call'
import { C } from '../lib/call'
import { RecordedAlready } from './Recording'
import { has, isExternal, memberNetwork, networkLabel } from '../lib/features'
import { badgeNet, bubbleTone, convAvatarMark, headerSubtitle } from '../lib/marks'
import { FeatureNotice, entryNetworks } from './Tier'
import { CallsOnlyBar } from './Phone'
import { QuietBar } from './Children'
import { callsStop, memberKey, quietStops } from '../lib/children'
import { limitStops } from '../lib/limits'
import { MarkedAvatar, RING } from './Marks'
import PinBar, { pinMessage } from './Pins'
import { stateText } from '../lib/presence'
import { interactionsIn } from '../lib/interactions'
import { useLayout } from '../lib/layout'

const RUN_GAP = 3 * 60 * 1000 // same sender within 3 min → one run
const SEPARATOR_GAP = 15 * 60 * 1000 // a centred time label after 15 min

type Row =
  | { kind: 'sep'; key: string; label: string }
  | { kind: 'unread'; key: string; count: number }
  | { kind: 'msg'; key: string; m: Message; mine: boolean; first: boolean; last: boolean; showName: boolean; seen: string }
  | { kind: 'pending'; key: string; p: Pending; first: boolean; last: boolean }

const msgTime = (m: Message & { _arrived?: number }) => Date.parse(m.ts?.recv) || m._arrived || 0

export default function ChatView({
  convId,
  onBack,
  onTogglePanel,
  panelOpen,
}: {
  convId: string
  onBack: () => void
  onTogglePanel: () => void
  panelOpen: boolean
}) {
  useStore()
  const e = S.convs.get(convId)
  const [mode, setMode] = useState<ComposerMode>(null)
  const [bottomTick, setBottomTick] = useState(0)
  const [focusTick, setFocusTick] = useState(0)

  // A message we were replying to or editing may vanish (deleted).
  useEffect(() => {
    if (mode && e) {
      const cur = e.msgs.get(mode.m.id)
      if (!cur || cur.deleted) setMode(null)
    }
  })

  if (!e) return null
  const ongoing = S.calls.get(convId)
  const ext = isExternal(e.info)
  const title = convTitle(e)
  const isGroup = e.info.type === 'group'
  const other = !isGroup ? others(e)[0] : undefined
  const typingNames = [...e.typing.keys()].map((a) => nameIn(e, a))
  const pres = presenceFor(other)
  const subtitle = typingNames.length
    ? typingNames.length === 1
      ? `${typingNames[0]} is typing…`
      : 'Several people are typing…'
    : // "on XMPP · frank@jabber.org", "3 people · on XMPP and WhatsApp too", "@bob" (lib/marks.ts).
      (pres ? stateText(pres) + ' · ' : '') + headerSubtitle(e, isMe, entryNetworks(e))

  // A child's quiet hours and calls (§6.13): the server refuses; this says so first.
  const rest = e.info.members.filter((m) => !isMe(m.addr))
  const hushed = quietStops(S.child, rest.map(memberKey))

  return (
    <section className="flex min-w-0 flex-1 flex-col bg-bg" aria-label={`Conversation: ${title}`}>
      <header className="@container/head flex h-16 shrink-0 items-center gap-2 border-b border-line px-2 sm:px-4">
        <button type="button" className="icon-btn sm:hidden" onClick={onBack} aria-label="Back to conversations">
          <Icon name="back" />
        </button>
        <MarkedAvatar name={title} seed={other?.addr || e.info.id} url={other ? avatarOf(other.addr) : undefined} size="sm" mark={convAvatarMark(e, isMe)} ring={RING.bg} presence={pres} />
        <div className="min-w-0 flex-1">
          <h2 className="flex items-center gap-1.5 truncate font-semibold leading-tight">
            <span className="truncate">{title}</span>
            {/* External chats say their network in the subtitle instead of the globe. */}
            {!ext && <FedMarker e={e} />}
          </h2>
          <p className={`truncate text-xs ${typingNames.length ? 'text-accent dark:text-[#8db4ff]' : 'text-muted'}`} title={subtitle}>
            {subtitle}
          </p>
        </div>
        {/* During a call here, the call bar carries the lock. */}
        {C.conv !== convId && <SecurityLock place="header" conv={e.info} />}
        {has(e.info, 'calls') && !hushed && !callsStop(S.child, rest) && !limitStops(S.me?.limits?.calls, rest) && <CallButtons conv={convId} />}
        <button
          type="button"
          className={`icon-btn ${panelOpen ? 'bg-raised text-fg' : ''}`}
          onClick={onTogglePanel}
          aria-pressed={panelOpen}
          aria-label={isGroup ? 'Members and settings' : 'Conversation details'}
          title={isGroup ? 'Members and settings' : 'Details'}
        >
          <Icon name={isGroup ? 'users' : 'info'} />
        </button>
      </header>

      {!e.info.calls_only && <FeatureNotice e={e} />}

      {C.conv === convId ? <CallStage /> : ongoing?.recording && <RecordedAlready call={ongoing} className="justify-center bg-red-950 px-4 py-2 text-sm font-medium text-white" />}

      <PinBar key={convId} e={e} />

      <MessageList
        e={e}
        bottomTick={bottomTick}
        typingNames={typingNames}
        onReply={(m) => {
          setMode({ kind: 'reply', m })
          setFocusTick((t) => t + 1)
        }}
        onEdit={(m) => {
          setMode({ kind: 'edit', m })
          setFocusTick((t) => t + 1)
        }}
      />
      <p className="sr-only" aria-live="polite">
        {typingNames.length ? subtitle : ''}
      </p>

      {e.info.calls_only ? (
        <CallsOnlyBar conv={convId} />
      ) : hushed && S.child ? (
        <QuietBar c={S.child} />
      ) : (
      <Composer
        e={e}
        mode={mode}
        setMode={setMode}
        focusTick={focusTick}
        onSent={() => setBottomTick((t) => t + 1)}
        onEditLast={() => {
          if (!has(e.info, 'edit')) return
          const m = [...sortedMsgs(e)].reverse().find((x) => isMe(x.from.addr) && !x.deleted && (x.type === 'msg.text' || x.type === 'msg.file'))
          if (m) setMode({ kind: 'edit', m })
        }}
      />
      )}
    </section>
  )
}

function MessageList({
  e,
  bottomTick,
  typingNames,
  onReply,
  onEdit,
}: {
  e: Entry
  bottomTick: number
  typingNames: string[]
  onReply: (m: Message) => void
  onEdit: (m: Message) => void
}) {
  const convId = e.info.id
  const scroller = useRef<HTMLDivElement>(null)
  const atBottom = useRef(true)
  const forceBottom = useRef(true)
  const jumping = useRef(false) // on the way to a message: passing the end isn't staying there
  const lastHeight = useRef(0)
  const firstKey = useRef<string | null>(null)
  const [away, setAway] = useState(false) // scrolled well up: offer the way back
  const [menu, setMenu] = useState<{ m: Message; anchor: HTMLElement; at?: { x: number; y: number }; reactOnly?: boolean } | null>(null)
  const [highlight, setHighlight] = useState<string | null>(null)
  const isGroup = e.info.type === 'group'
  const layout = useLayout()
  const owner = amOwner(e)
  // Your bubbles: full accent, slightly discoloured when features are lost, much more when the lock isn't green (lib/marks.ts).
  const tone = bubbleTone(e, S.disc?.features)
  const [openedAt] = useState(() => Date.now())
  // Snapshot the server's read_n when opening this conversation so we can place
  // a "New messages" divider before the first unread message from someone else.
  const unreadRef = useRef<{ conv: string; afterN: number | null }>({ conv: '', afterN: null })
  if (unreadRef.current.conv !== convId) {
    const rn = myReadN(e)
    const hasUnread = e.unread > 0 || (rn > 0 && e.info.last_n > rn)
    unreadRef.current = { conv: convId, afterN: hasUnread ? rn : null }
  }
  const can = {
    read: has(e.info, 'read'),
    reactions: has(e.info, 'reactions'),
    replies: has(e.info, 'replies'),
    edit: has(e.info, 'edit'),
    delete: has(e.info, 'delete'),
  }

  const pressed = new Map(interactionsIn(convId).filter((i) => i.message && i.state !== 'silent').map((i) => [i.message, i.action]))

  // ---- rows ----
  const persisted = sortedMsgs(e)
  const eph = [...e.eph].sort((a, b) => msgTime(a) - msgTime(b))
  const merged: Message[] = []
  {
    let j = 0
    for (const m of persisted) {
      while (j < eph.length && msgTime(eph[j]) < msgTime(m)) merged.push(eph[j++])
      merged.push(m)
    }
    while (j < eph.length) merged.push(eph[j++])
  }

  // "Seen by …": under the last loaded message each other member has read
  // (skipping their own messages, where it goes without saying).
  const seenAt = new Map<number, string[]>()
  for (const mem of e.info.members) {
    if (!can.read || isMe(mem.addr) || !mem.read_n) continue
    let target: Message | null = null
    for (const m of persisted) {
      if (m.n > mem.read_n) break
      target = m
    }
    if (!target || sameAddr(target.from.addr, mem.addr)) continue
    const list = seenAt.get(target.n) || []
    list.push(mem.display_name || mem.addr)
    seenAt.set(target.n, list)
  }

  const unreadAfterN = unreadRef.current.afterN
  let firstUnreadId: string | null = null
  let unreadCount = 0
  if (unreadAfterN !== null) {
    for (const m of persisted) {
      if (m.persist !== false && !m.deleted && !isMe(m.from.addr) && m.n > unreadAfterN) {
        if (!firstUnreadId) firstUnreadId = m.id
        unreadCount++
      }
    }
  }

  const rows: Row[] = []
  let prev: Message | null = null
  for (const m of merged) {
    const t = msgTime(m)
    const pt = prev ? msgTime(prev) : 0
    const sep = !prev || t - pt > SEPARATOR_GAP
    if (sep && m.ts?.recv) rows.push({ kind: 'sep', key: `sep-${m.id}`, label: fmtSeparator(m.ts.recv) })
    const isUnreadBreak = firstUnreadId !== null && m.id === firstUnreadId
    if (isUnreadBreak) rows.push({ kind: 'unread', key: 'unread-bar', count: unreadCount })
    // Call-log rows stand alone; they never join a run of bubbles.
    const sameRun = !sep && !isUnreadBreak && !!prev && sameAddr(prev.from.addr, m.from.addr) && t - pt < RUN_GAP && m.type !== 'hfcp.call' && prev.type !== 'hfcp.call'
    const mine = isMe(m.from.addr)
    const seenNames = m.persist !== false ? seenAt.get(m.n) : undefined
    const seen = seenNames ? (isGroup ? `Seen by ${seenNames.join(', ')}` : 'Seen') : ''
    rows.push({ kind: 'msg', key: m.persist === false ? `e-${m.id}` : m.id, m, mine, first: !sameRun, last: true, showName: isGroup && !mine && !sameRun, seen })
    prev = m
  }
  for (const p of e.pending) rows.push({ kind: 'pending', key: `p-${p.txn}`, p, first: true, last: true })
  // Fix up first/last within runs (pending rows join a run of our own messages).
  for (let i = 0; i < rows.length; i++) {
    const r = rows[i]
    const n = rows[i + 1]
    if (r.kind === 'sep' || r.kind === 'unread') continue
    if (r.kind === 'pending') {
      const before = rows[i - 1]
      r.first = !(before && ((before.kind === 'msg' && before.mine) || before.kind === 'pending'))
    }
    const nextJoins = n && ((n.kind === 'msg' && !n.first) || (n.kind === 'pending' && (r.kind === 'pending' || (r.kind === 'msg' && r.mine))))
    r.last = !nextJoins
    // A "seen" line under a bubble ends its run visually.
    if (r.kind === 'msg' && r.seen) r.last = true
  }

  // ---- scrolling ----
  useLayoutEffect(() => {
    const el = scroller.current
    if (!el) return
    const fk = rows.find((r) => r.kind === 'msg')?.key ?? null
    if (forceBottom.current) {
      el.scrollTop = el.scrollHeight
      atBottom.current = true
      forceBottom.current = false
    } else if (atBottom.current) {
      // Only when something was added: a re-render for another reason must not
      // undo a small scroll up.
      if (el.scrollHeight !== lastHeight.current) el.scrollTop = el.scrollHeight
    } else if (fk !== firstKey.current && lastHeight.current) {
      // Older messages were prepended: keep what the user was reading in place.
      el.scrollTop += el.scrollHeight - lastHeight.current
    }
    firstKey.current = fk
    lastHeight.current = el.scrollHeight
    // Not enough to fill the screen? Fetch more.
    if (el.scrollHeight <= el.clientHeight + 40 && e.hasMore && !e.loadingOlder) loadOlder(convId).catch(showError)
  })

  const toBottom = useCallback(() => {
    const el = scroller.current
    if (!el) return
    if (S.convs.get(convId)?.upto != null) {
      forceBottom.current = true
      void loadLatest(convId).catch(showError)
      return
    }
    atBottom.current = true
    el.scrollTop = el.scrollHeight
  }, [convId])
  useEffect(() => {
    if (bottomTick) {
      unreadRef.current.afterN = null
      forceBottom.current = true
      toBottom()
    }
  }, [bottomTick, toBottom])

  // Pictures load, the message box grows, a keyboard opens, the window
  // changes: at the bottom, stay there.
  const list = useRef<HTMLOListElement>(null)
  useEffect(() => {
    const ro = new ResizeObserver(() => {
      if (atBottom.current) toBottom()
    })
    if (scroller.current) ro.observe(scroller.current)
    if (list.current) ro.observe(list.current)
    return () => ro.disconnect()
  }, [toBottom])

  // ---- read markers ----
  const readTimer = useRef<ReturnType<typeof setTimeout> | undefined>(undefined)
  const scheduleRead = useCallback(() => {
    clearTimeout(readTimer.current)
    readTimer.current = setTimeout(() => {
      const el = scroller.current
      if (!el || document.visibilityState !== 'visible') return
      const bottom = el.getBoundingClientRect().bottom
      const items = el.querySelectorAll<HTMLElement>('li[data-n]')
      for (let i = items.length - 1; i >= 0; i--) {
        if (items[i].getBoundingClientRect().top < bottom - 4) {
          void markRead(convId, Number(items[i].dataset.n))
          return
        }
      }
    }, 300)
  }, [convId])

  useEffect(() => {
    scheduleRead()
  })
  useEffect(() => {
    const on = () => scheduleRead()
    document.addEventListener('visibilitychange', on)
    window.addEventListener('focus', on)
    return () => {
      document.removeEventListener('visibilitychange', on)
      window.removeEventListener('focus', on)
      clearTimeout(readTimer.current)
    }
  }, [scheduleRead])

  const onScroll = () => {
    const el = scroller.current
    if (!el) return
    const below = el.scrollHeight - el.scrollTop - el.clientHeight
    const old = e.upto !== null // an old part of the chat: its end isn't the end
    atBottom.current = below < 60 && !jumping.current && !old
    setAway(below > 400 || old)
    if (old && below < 400) loadNewer(convId).catch(showError)
    if (el.scrollTop < 400 && e.hasMore && !e.loadingOlder) loadOlder(convId).catch(showError)
    scheduleRead()
  }

  // ---- jumping to a message (reply quotes, search results) ----
  const jumpTo = useCallback(
    async (id: string, at?: number) => {
      // We're going elsewhere: don't pull the view back down on the way.
      forceBottom.current = false
      atBottom.current = false
      jumping.current = true
      let far = false
      if (!document.getElementById(`m-${id}`)) {
        far = true
        try {
          const cur = S.convs.get(convId)
          const n = at || (cur && findMsg(cur, id)?.n) || (await api<Message>('GET', `/messages/${encodeURIComponent(id)}`)).n
          await loadAround(convId, n)
        } catch (err) {
          jumping.current = false
          if ((err as { status?: number }).status === 404) return toast('That message isn’t available.', 'info')
          throw err
        }
        await new Promise((r) => requestAnimationFrame(() => r(null)))
      }
      const el = document.getElementById(`m-${id}`)
      if (!el) {
        jumping.current = false
        return toast('That message isn’t available.', 'info')
      }
      el.scrollIntoView({ block: 'center', behavior: far || window.matchMedia('(prefers-reduced-motion: reduce)').matches ? 'auto' : 'smooth' })
      setHighlight(id)
      // Already in view near the end: nothing scrolls, so look again where we are.
      setTimeout(() => {
        jumping.current = false
        const s = scroller.current
        if (s) atBottom.current = S.convs.get(convId)?.upto == null && s.scrollHeight - s.scrollTop - s.clientHeight < 60
      }, 700)
      setTimeout(() => setHighlight((h) => (h === id ? null : h)), 1700)
    },
    [convId],
  )
  useEffect(() => {
    const on = () => {
      const to = takeJump(convId)
      if (to) jumpTo(to.id, to.n).catch(showError)
      return !!to
    }
    // Opened again after looking at an old part of it: back to the present.
    if (!on()) loadLatest(convId).catch(showError)
    window.addEventListener('homewren:jump', on)
    return () => window.removeEventListener('homewren:jump', on)
  }, [convId, jumpTo])

  // ---- actions ----
  const myKeys = (m: Message) => Object.entries(m.reactions || {}).filter(([, l]) => l.some((a) => isMe(a))).map(([k]) => k)

  const onAction = useCallback(
    (a: MsgAction, m: Message, arg?: string | HTMLElement | MenuAt) => {
      if ((a === 'menu' || a === 'reactions') && arg instanceof HTMLElement) setMenu({ m, anchor: arg, reactOnly: a === 'reactions' })
      else if (a === 'menu' && arg && typeof arg === 'object' && 'el' in arg)
        setMenu({ m, anchor: arg.el, at: arg.x !== undefined && arg.y !== undefined ? { x: arg.x, y: arg.y } : undefined })
      else if (a === 'reply') onReply(m)
      else if (a === 'edit') onEdit(m)
      else if (a === 'jump' && typeof arg === 'string') jumpTo(arg).catch(showError)
      else if (a === 'react' && typeof arg === 'string') {
        const cur = S.convs.get(m.conv)?.msgs.get(m.id) || m
        const mine = Object.entries(cur.reactions || {}).some(([k, l]) => k === arg && l.some((x) => isMe(x)))
        toggleReaction(cur, arg, mine).catch(showError)
      }
    },
    [onReply, onEdit, jumpTo],
  )
  const onPending = useCallback((a: 'retry' | 'discard', p: Pending) => (a === 'retry' ? retry(p) : discard(p)), [])

  async function onMenuAction(a: MenuAction, m: Message, quick?: boolean) {
    setMenu(null)
    if (a === 'reply') onReply(m)
    else if (a === 'edit') onEdit(m)
    else if (a === 'copy') {
      await copyText(m.body?.text || m.fallback || '')
    } else if (a === 'pin' || a === 'unpin') {
      void pinMessage(m.id, a === 'pin')
    } else if (a === 'delete') {
      // Shift+click skips the question.
      const ok = quick || await confirmAction({
        title: 'Delete this message?',
        body: 'It will be removed for everyone in this conversation. This can’t be undone.',
        action: 'Delete',
        danger: true,
      })
      if (ok) deleteMessage(m).catch(showError)
    }
  }

  const closeMenu = useCallback(() => setMenu(null), [])
  const menuMsg = menu ? findMsg(e, menu.m.id) || menu.m : null
  const persistedMenu = menuMsg && menuMsg.persist !== false && !menuMsg.deleted

  return (
    <div className="relative flex min-h-0 flex-1 flex-col">
    <div ref={scroller} onScroll={onScroll} className="scroller relative min-h-0 flex-1 overflow-y-auto pb-3" tabIndex={-1}>
      <div className="flex min-h-11 items-center justify-center py-3 text-xs text-muted">
        {e.loadingOlder ? (
          <Spinner className="size-4" />
        ) : e.hasMore ? (
          <button type="button" className="btn-ghost text-xs" onClick={() => loadOlder(convId).catch(showError)}>
            Load earlier messages
          </button>
        ) : persisted.length ? (
          'This is the beginning of the conversation.'
        ) : e.eph.length || e.pending.length ? (
          ''
        ) : (
          e.info.calls_only ? 'No calls yet.' : 'No messages yet. Say hello!'
        )}
      </div>
      {/* The list and the header are containers, not the whole view: in some browsers a container also traps fixed menus and the call screen. */}
      <ol ref={list} className="@container/chat flex flex-col" aria-label="Messages">
        {rows.map((r) => {
          if (r.kind === 'sep')
            return (
              <li key={r.key} className="mb-1 mt-4 text-center text-xs font-medium text-muted" role="separator">
                {r.label}
              </li>
            )
          if (r.kind === 'unread')
            return (
              <li key={r.key} className="my-3 flex items-center gap-3 px-4" role="separator" aria-label={`${r.count} new ${r.count === 1 ? 'message' : 'messages'}`}>
                <span className="h-px flex-1 bg-accent/50" />
                <span className="rounded-full bg-accent-soft px-2.5 py-0.5 text-xs font-semibold text-accent dark:text-[#8db4ff]">
                  {r.count === 1 ? 'New message' : `${r.count} new messages`}
                </span>
                <span className="h-px flex-1 bg-accent/50" />
              </li>
            )
          if (r.kind === 'pending') return <PendingRow key={r.key} p={r.p} first={r.first} last={r.last} tone={tone} layout={layout} onAction={onPending} />
          const m = r.m
          if (m.type === 'hfcp.call') return <CallLogRow key={r.key} m={m} />
          const quoted = m.reply_to ? findMsg(e, m.reply_to) || null : null
          // Not loaded: fetched with GET /messages/{id}; 404 means we can't see it.
          const qs = m.reply_to && !quoted && !m.deleted ? quoteState(e, m.reply_to) : 'ok'
          const reactNames: [string, string][] = Object.entries(m.reactions || {}).map(([k, l]) => [k, l.map((a) => nameIn(e, a)).join(', ')])
          // People on another network: their network beside their name (spec §10.7)
          // and a badge on their avatar (never on you).
          const mem = isGroup && !r.mine ? memberOf(e, m.from.addr) : undefined
          const isBot = mem?.kind === 'bot'
          const net = mem && r.showName ? memberNetwork(e.info, mem) : null
          const badge = mem ? badgeNet(e, mem, isMe) : null
          return (
            <MessageRow
              key={r.key}
              m={m}
              mine={r.mine}
              isGroup={isGroup}
              first={r.first}
              last={r.last}
              name={nameIn(e, m.from.addr)}
              nameTag={net ? networkLabel(net) : isBot && r.showName ? 'Bot' : ''}
              isBot={isBot}
              busyButton={pressed.get(m.id)}
              usedLine={m.interaction?.command ? `${nameIn(e, m.interaction.by)} used /${m.interaction.command}` : ''}
              badgeNet={badge || ''}
              tone={tone}
              avatarUrl={avatarOf(m.from.addr)}
              showName={r.showName}
              quoted={quoted}
              quotedName={quoted ? nameIn(e, quoted.from.addr) : ''}
              quoteNote={qs === 'missing' ? 'Message unavailable' : qs === 'loading' ? 'Loading…' : ''}
              seen={r.seen}
              canReply={can.replies && m.persist !== false && !m.deleted}
              canReact={can.reactions}
              canEdit={can.edit && m.persist !== false && !m.deleted && isMe(m.from.addr) && (m.type === 'msg.text' || m.type === 'msg.file')}
              highlighted={highlight === m.id}
              fresh={msgTime(m) > openedAt}
              layout={layout}
              myReactions={myKeys(m).join('\n')}
              reactionNames={JSON.stringify(reactNames)}
              onAction={onAction}
            />
          )
        })}
        {typingNames.length > 0 && <TypingRow names={typingNames} isGroup={isGroup} />}
      </ol>
      {menu && menuMsg && !menuMsg.deleted && (
        <MessageMenu
          m={menuMsg}
          anchor={menu.anchor}
          at={menu.at}
          reactOnly={menu.reactOnly}
          mine={myKeys(menuMsg)}
          allowed={{
            react: can.reactions && !!persistedMenu,
            reply: can.replies && !!persistedMenu,
            edit: can.edit && !!persistedMenu && isMe(menuMsg.from.addr) && (menuMsg.type === 'msg.text' || menuMsg.type === 'msg.file'),
            copy: !!(menuMsg.body?.text || menuMsg.fallback),
            pin: has(e.info, 'pins') && !!persistedMenu ? (e.info.pins?.includes(menuMsg.id) ? 'unpin' : 'pin') : undefined,
            delete: can.delete && !!persistedMenu && (isMe(menuMsg.from.addr) || owner),
          }}
          onReact={(k) => {
            setMenu(null)
            onAction('react', menuMsg, k)
          }}
          onAction={(a, quick) => void onMenuAction(a, menuMsg, quick)}
          onClose={closeMenu}
        />
      )}
    </div>
      {(away || (!atBottom.current && e.unread > 0)) && (
        <button
          type="button"
          onClick={toBottom}
          aria-label={e.unread ? `${e.unread} new, go to the latest message` : 'Go to the latest message'}
          title="Go to the latest message"
          className="absolute bottom-3 right-4 z-10 inline-flex h-11 min-w-11 items-center justify-center gap-1.5 rounded-full border border-line bg-panel px-3 text-sm font-medium shadow-lg hover:bg-raised motion-safe:animate-[pop_120ms_ease-out]"
        >
          {e.unread > 0 && <span className="text-accent dark:text-[#8db4ff]">{e.unread > 99 ? '99+' : e.unread} new</span>}
          <Icon name="chevronDown" />
        </button>
      )}
    </div>
  )
}
