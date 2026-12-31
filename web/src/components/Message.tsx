// SPDX-License-Identifier: AGPL-3.0-or-later
//
// Message.tsx: one message row. iMessage-style bubbles: ours on the right
// in the accent colour (a toned-down step of it while the chat's lock isn't
// green, lib/marks.ts), others on the left; consecutive messages from one
// sender form a run, and only the last bubble of a run gets the tail
// corner. Tombstones, disappearing (persist:false) and pending messages
// each have their own look.

import { memo, useRef, useState, type CSSProperties } from 'react'
import { refreshMessage, type Pending } from '../lib/store'
import { fmtBytes, fmtTime, previewText, renderBody, safeMediaUrl } from '../lib/text'
import { VoiceMessage } from './Phone'
import type { FileRef, Message } from '../lib/types'
import { Icon, Spinner, openViewer } from './ui'
import { MarkedAvatar, RING } from './Marks'
import { mineToneClass, type BubbleTone } from '../lib/marks'
import type { ChatLayout } from '../lib/layout'
import { MessageButtons } from './BotTools'
import { Card, cardView } from './Cards'

export type MsgAction = 'menu' | 'reactions' | 'reply' | 'edit' | 'react' | 'jump' | 'retry' | 'discard'

/** Where a message's menu opens: under an element, or at a point (right-click, long-press). */
export interface MenuAt {
  el: HTMLElement
  x?: number
  y?: number
}

export interface RowProps {
  m: Message
  mine: boolean
  isGroup: boolean
  first: boolean
  last: boolean
  name: string
  /** The sender's network beside their name ("XMPP"), or empty. */
  nameTag?: string
  /** The sender's network as a badge on their avatar (groups), or empty. */
  badgeNet?: string
  /** The tone of our bubbles (lib/marks.ts): full accent, slightly discoloured, or much more. */
  tone?: BubbleTone
  /** The sender is a bot: a badge, and its buttons (§11.8). */
  isBot?: boolean
  /** The button we pressed that the bot hasn't answered yet. */
  busyButton?: string
  /** "Alice used /weather" over a bot's answer, or empty. */
  usedLine?: string
  avatarUrl?: string
  showName: boolean
  quoted: Message | null
  quotedName: string
  /** Shown when the quoted message isn't available: "Loading…", "Message unavailable". */
  quoteNote: string
  /** "Seen by …" line, or empty. */
  seen: string
  canReply: boolean
  /** Reactions work here (features): otherwise existing ones show, but can't be toggled. */
  canReact?: boolean
  /** I may edit this one (mine, editing allowed here): the toolbar shows Edit. */
  canEdit?: boolean
  highlighted: boolean
  /** Arrived while the chat was open: animate it in. */
  fresh: boolean
  layout?: ChatLayout
  myReactions: string // keys we reacted with, joined by \n (stable for memo)
  reactionNames: string // per-key names for titles, joined (stable for memo)
  onAction: (a: MsgAction, m: Message, arg?: string | HTMLElement | MenuAt) => void
}

const isCoarse = () => window.matchMedia?.('(pointer: coarse)').matches
const LONG_PRESS = 500
const LONG_PRESS_SLOP = 10

export const MessageRow = memo(function MessageRow(p: RowProps) {
  const { m, mine, first, last } = p
  const eph = m.persist === false
  const tail = last ? (mine ? 'rounded-br-[5px]' : 'rounded-bl-[5px]') : ''
  const files = m.deleted ? [] : m.files || []
  const images = files.filter((f) => f.mime?.startsWith('image/') && safeMediaUrl(f.url))
  const videos = files.filter((f) => f.mime?.startsWith('video/') && safeMediaUrl(f.url))
  const others = files.filter((f) => !images.includes(f) && !videos.includes(f))
  const recording = m.type === 'hfcp.recording'
  const hasText = !m.deleted && !!(m.body?.text || (!recording && m.type !== 'msg.text' && m.type !== 'msg.file' && m.fallback))
  const card = cardView(m)
  const mediaOnly = !m.deleted && (images.length > 0 || videos.length > 0) && !hasText && !m.reply_to && others.length === 0

  let tone: string
  if (m.deleted) tone = 'border border-line bg-transparent text-muted italic'
  else if (eph) tone = mine ? 'border-2 border-dashed border-accent bg-accent-soft text-fg' : 'border-2 border-dashed border-muted/50 bg-transparent text-fg'
  else tone = mine ? mineToneClass(p.tone) : 'bg-bubble text-bubble-fg'

  const reactions = Object.entries(m.reactions || {}).filter(([, list]) => list.length > 0)
  const mineKeys = p.myReactions ? p.myReactions.split('\n') : []
  const namesByKey = new Map<string, string>(p.reactionNames ? (JSON.parse(p.reactionNames) as [string, string][]) : [])
  const time = fmtTime(m.ts?.recv)
  const full = m.ts?.recv ? new Date(m.ts.recv).toLocaleString() : ''
  const interactive = !m.deleted

  const bubbleRef = useRef<HTMLDivElement>(null)
  const press = useRef<{ t: ReturnType<typeof setTimeout>; x: number; y: number } | null>(null)
  const pressed = useRef(0) // when a long-press opened the menu (its click is then swallowed)
  const onBubbleClick = (ev: React.MouseEvent) => {
    if (Date.now() - pressed.current < 800) return
    // On touch screens, tapping a bubble opens its menu too (no hover there).
    if (!interactive || !isCoarse()) return
    if ((ev.target as HTMLElement).closest('a,button,input,label,video')) return
    p.onAction('menu', m, bubbleRef.current || undefined)
  }
  const openAt = (x?: number, y?: number) => {
    const el = bubbleRef.current
    if (el) p.onAction('menu', m, { el, x, y })
  }
  // Right-click on the bubble opens the menu at the pointer; the ContextMenu
  // key or Shift+F10 on the focused message (its toolbar) opens it under the
  // bubble. Links and a text selection keep the browser's own menu.
  const onContextMenu = (ev: React.MouseEvent) => {
    if (!interactive) return
    const t = ev.target as HTMLElement
    if (t.closest('a') || String(window.getSelection?.() || '').trim()) return
    ev.preventDefault()
    const fromKeys = (ev.clientX === 0 && ev.clientY === 0) || !bubbleRef.current?.contains(t)
    if (fromKeys) openAt()
    else openAt(ev.clientX, ev.clientY)
  }
  const onKeyDown = (ev: React.KeyboardEvent) => {
    if (!interactive) return
    if (ev.key === 'ContextMenu' || (ev.key === 'F10' && ev.shiftKey)) {
      ev.preventDefault()
      openAt()
    }
  }
  // Touch: a long-press (~500 ms, cancelled by moving or scrolling) opens the menu.
  const cancelPress = () => {
    if (press.current) clearTimeout(press.current.t)
    press.current = null
  }
  const onPointerDown = (ev: React.PointerEvent) => {
    if (!interactive || ev.pointerType === 'mouse') return
    if ((ev.target as HTMLElement).closest('a,button,input,label,video')) return
    cancelPress()
    const x = ev.clientX
    const y = ev.clientY
    press.current = {
      x,
      y,
      t: setTimeout(() => {
        press.current = null
        pressed.current = Date.now()
        navigator.vibrate?.(10)
        openAt(x, y)
      }, LONG_PRESS),
    }
  }
  const onPointerMove = (ev: React.PointerEvent) => {
    const pr = press.current
    if (pr && Math.hypot(ev.clientX - pr.x, ev.clientY - pr.y) > LONG_PRESS_SLOP) cancelPress()
  }
  const pressHandlers = { onPointerDown, onPointerMove, onPointerUp: cancelPress, onPointerCancel: cancelPress, onContextMenu }

  if (p.layout === 'discord') {
    return (
      <li
        id={`m-${m.id}`}
        data-n={m.n > 0 ? m.n : undefined}
        onKeyDown={onKeyDown}
        className={`group/msg relative flex flex-col px-4 py-0.5 hover:bg-raised/60 ${first ? 'mt-3 pt-1' : ''} ${
          p.highlighted ? 'flash' : ''
        } ${p.fresh ? 'motion-safe:animate-[rise_180ms_ease-out]' : ''}`}
      >
        {m.reply_to && !m.deleted && (
          <button
            type="button"
            onClick={() => p.onAction('jump', m, m.reply_to!)}
            className="mb-1 ml-12 flex max-w-[min(40rem,82cqw)] items-center gap-1.5 text-left text-xs text-muted hover:text-fg"
          >
            <Icon name="reply" className="size-3.5 shrink-0 opacity-75" />
            <span className="shrink-0 font-semibold">{p.quoted ? p.quotedName : 'Reply'}</span>
            <span className={`truncate ${p.quoted ? '' : 'italic'}`}>
              {p.quoted ? previewText(p.quoted) : p.quoteNote || 'Earlier message'}
            </span>
          </button>
        )}
        <div className="flex items-start gap-3">
          <div className="w-10 shrink-0 pt-0.5">
            {first ? (
              <MarkedAvatar
                name={p.name}
                seed={m.from.addr}
                url={p.avatarUrl}
                size="md"
                mark={p.badgeNet ? { kind: 'net', net: p.badgeNet } : p.isBot ? { kind: 'bot' } : null}
                ring={RING.bg}
              />
            ) : (
              <span className="block text-right text-[10px] leading-5 tabular-nums text-muted opacity-0 transition-opacity group-hover/msg:opacity-100">
                {time}
              </span>
            )}
          </div>
          <div ref={bubbleRef} onClick={onBubbleClick} {...pressHandlers} className="min-w-0 flex-1" title={full}>
            {first && (
              <div className="mb-0.5 flex flex-wrap items-baseline gap-2">
                <span className={`text-[15px] font-semibold leading-snug ${mine ? 'text-accent dark:text-[#8db4ff]' : 'text-fg'}`}>
                  {p.name}
                </span>
                {p.nameTag && <span className="rounded bg-raised px-1.5 py-0.5 text-[10px] font-medium text-muted">{p.nameTag}</span>}
                <span className="text-[11px] tabular-nums text-muted">{time}</span>
              </div>
            )}
            {p.usedLine && <div className="mb-0.5 text-xs text-muted">{p.usedLine}</div>}
            {m.deleted ? (
              <div className="text-[15px] italic text-muted">Message deleted</div>
            ) : card ? (
              <div className="mt-1 max-w-md">
                <Card m={m} view={card} />
              </div>
            ) : (
              <div className={`space-y-1.5 text-[15px] leading-relaxed text-fg ${eph ? 'rounded-xl border border-dashed border-accent/60 bg-accent-soft/40 px-2.5 py-1.5' : ''}`}>
                {hasText && (
                  <div className="whitespace-pre-wrap break-words">
                    {m.body?.text ? renderBody(m.body) : m.fallback}
                    {m.edited && <span className="ml-1.5 text-[11px] text-muted">(edited)</span>}
                  </div>
                )}
                {images.length > 0 && <Images files={images} m={m} className="rounded-xl" />}
                {videos.map((f) => (
                  <VideoEmbed key={f.id} f={f} m={m} className="rounded-xl" />
                ))}
                {others.map((f) =>
                  f.mime?.startsWith('audio/') && safeMediaUrl(f.url) ? (
                    <div key={f.id} className="max-w-sm rounded-xl border border-line bg-panel px-2.5 py-1.5">
                      <VoiceMessage f={f} seconds={m.voicemail?.seconds} voicemail={!!m.voicemail} transcript={m.transcript} recording={recording} mine={false} />
                    </div>
                  ) : (
                    <div key={f.id} className="max-w-sm rounded-xl border border-line bg-panel px-2 py-1">
                      <FileLink f={f} mine={false} />
                    </div>
                  ),
                )}
                {recording && others.length === 0 && (
                  <div className="rounded-xl border border-line bg-panel px-3 py-2 text-sm">
                    <span className="flex items-center gap-1.5 font-medium">
                      <Icon name="record" className="size-4" /> {m.fallback || 'Call recording'}
                    </span>
                    <span className="block text-xs text-muted">Only people who were in the call can play it.</span>
                  </div>
                )}
              </div>
            )}
            <MessageButtons m={m} busy={p.busyButton || ''} />
            {reactions.length > 0 && (
              <div className="mt-1 flex flex-wrap gap-1">
                {reactions.map(([key, list]) => {
                  const minePressed = mineKeys.includes(key)
                  if (p.canReact === false)
                    return (
                      <span
                        key={key}
                        title={namesByKey.get(key)}
                        className="inline-flex h-7 items-center gap-1 rounded-full border border-line bg-panel px-2 text-sm"
                      >
                        <span>{key}</span>
                        <span className="text-xs font-medium tabular-nums text-muted">{list.length}</span>
                      </span>
                    )
                  return (
                    <button
                      key={key}
                      type="button"
                      aria-pressed={minePressed}
                      title={namesByKey.get(key)}
                      onClick={() => p.onAction('react', m, key)}
                      className={`inline-flex h-7 items-center gap-1 rounded-full border px-2 text-sm transition-colors ${
                        minePressed ? 'border-accent bg-accent-soft' : 'border-line bg-panel hover:bg-raised'
                      }`}
                    >
                      <span>{key}</span>
                      <span className="text-xs font-medium tabular-nums text-muted">{list.length}</span>
                    </button>
                  )
                })}
              </div>
            )}
            {eph && !m.deleted && (
              <span className="mt-0.5 flex items-center gap-1 text-[11px] text-muted">
                {m.private ? <Icon name="lock" className="size-3" /> : <Icon name="timer" className="size-3" />}{' '}
                {m.private ? 'Only you can see this · not saved' : 'Disappearing · not saved'}
              </span>
            )}
            {mine && !m.deleted && m.undelivered !== undefined && (
              <span role="status" className="mt-1 flex items-start gap-1 text-xs text-red-600 dark:text-red-400">
                <Icon name="alert" className="mt-px size-3.5 shrink-0" />
                <span>Not delivered{m.undelivered ? `: ${m.undelivered}` : ''}</span>
              </span>
            )}
            {p.seen && <span className="mt-0.5 block text-[11px] text-muted">{p.seen}</span>}
          </div>
        </div>
        {interactive && (
          <div className="pointer-events-none absolute -top-3.5 right-4 z-[2] flex items-center gap-0.5 rounded-lg border border-line bg-panel px-0.5 opacity-0 shadow-md transition-opacity focus-within:pointer-events-auto focus-within:opacity-100 group-hover/msg:pointer-events-auto group-hover/msg:opacity-100 pointer-coarse:hidden">
            {p.canReact && m.persist !== false && (
              <button type="button" className="icon-btn size-8" aria-label="Add reaction" title="Add reaction" onClick={(ev) => p.onAction('reactions', m, ev.currentTarget)}>
                <Icon name="smile" className="size-4" />
              </button>
            )}
            {p.canReply && (
              <button type="button" className="icon-btn size-8" aria-label="Reply" title="Reply" onClick={() => p.onAction('reply', m)}>
                <Icon name="reply" className="size-4" />
              </button>
            )}
            {p.canEdit && (
              <button type="button" className="icon-btn size-8" aria-label="Edit" title="Edit" onClick={() => p.onAction('edit', m)}>
                <Icon name="edit" className="size-4" />
              </button>
            )}
            <button type="button" className="icon-btn size-8" aria-label="More actions" title="More" onClick={(ev) => p.onAction('menu', m, ev.currentTarget)}>
              <Icon name="more" className="size-4" />
            </button>
          </div>
        )}
      </li>
    )
  }

  return (
    <li
      id={`m-${m.id}`}
      data-n={m.n > 0 ? m.n : undefined}
      onKeyDown={onKeyDown}
      className={`group/msg flex flex-col px-3 sm:px-5 ${mine ? 'items-end' : 'items-start'} ${first ? 'mt-3' : 'mt-0.5'} ${
        p.highlighted ? 'flash' : ''
      } ${p.fresh ? 'motion-safe:animate-[rise_180ms_ease-out]' : ''}`}
    >
      {p.showName && (
        <span className={`mb-1 text-xs font-medium text-muted ${p.isGroup ? 'ml-11' : 'ml-1'}`}>
          {p.name}
          {p.nameTag && <span className="font-normal"> · {p.nameTag}</span>}
        </span>
      )}
      {p.usedLine && <span className={`mb-1 text-xs text-muted ${p.isGroup ? 'ml-11' : 'ml-1'}`}>{p.usedLine}</span>}
      <div className={`relative flex max-w-full items-end gap-2 ${mine ? 'flex-row-reverse' : ''}`}>
        {p.isGroup && !mine && <span className="w-8 shrink-0">{last && <MarkedAvatar name={p.name} seed={m.from.addr} url={p.avatarUrl} size="sm" mark={p.badgeNet ? { kind: 'net', net: p.badgeNet } : p.isBot ? { kind: 'bot' } : null} ring={RING.bg} />}</span>}
        <div className={`flex min-w-0 max-w-[min(34rem,78cqw)] flex-col ${mine ? 'items-end' : 'items-start'}`}>
          {mediaOnly ? (
            <div ref={bubbleRef} onClick={onBubbleClick} {...pressHandlers} className={`flex flex-col gap-1 ${mine ? 'items-end' : 'items-start'}`} title={full}>
              {images.length > 0 && <Images files={images} m={m} className={`rounded-[18px] ${tail}`} />}
              {videos.map((f) => (
                <VideoEmbed key={f.id} f={f} m={m} className={`rounded-[18px] ${tail}`} />
              ))}
            </div>
          ) : card ? (
            <div ref={bubbleRef} onClick={onBubbleClick} {...pressHandlers} title={full}>
              <Card m={m} view={card} />
            </div>
          ) : (
            <div
              ref={bubbleRef}
              onClick={onBubbleClick}
              {...pressHandlers}
              title={full}
              className={`min-w-0 max-w-full rounded-[20px] ${tail} ${tone} ${images.length || videos.length ? 'p-1' : 'px-3.5 py-2'} text-[15px] leading-snug`}
            >
              {m.deleted ? (
                <span>Message deleted</span>
              ) : (
                <>
                  {m.reply_to && (
                    <button
                      type="button"
                      onClick={() => p.onAction('jump', m, m.reply_to!)}
                      className={`mb-1.5 block w-full rounded-xl border-l-[3px] px-2.5 py-1 text-left text-[13px] ${
                        mine && !eph ? 'border-white/70 bg-white/15' : 'border-accent bg-black/5 dark:bg-white/5'
                      } ${images.length || videos.length ? 'mx-1 mt-1 w-[calc(100%-0.5rem)]' : ''}`}
                    >
                      <span className="block font-semibold">{p.quoted ? p.quotedName : 'Reply'}</span>
                      <span className={`line-clamp-2 opacity-90 ${p.quoted ? '' : 'italic'}`}>
                        {p.quoted ? previewText(p.quoted) : p.quoteNote || 'Earlier message'}
                      </span>
                    </button>
                  )}
                  {images.length > 0 && <Images files={images} m={m} className="rounded-2xl" />}
                  {videos.map((f) => (
                    <VideoEmbed key={f.id} f={f} m={m} className="rounded-2xl" />
                  ))}
                  {others.map((f) =>
                    f.mime?.startsWith('audio/') && safeMediaUrl(f.url) ? (
                      <VoiceMessage key={f.id} f={f} seconds={m.voicemail?.seconds} voicemail={!!m.voicemail} transcript={m.transcript} recording={recording} mine={mine && !eph} />
                    ) : (
                      <FileLink key={f.id} f={f} mine={mine && !eph} />
                    ),
                  )}
                  {recording && others.length === 0 && (
                    <span className="block">
                      <span className="flex items-center gap-1.5 font-medium">
                        <Icon name="record" className="size-4" /> {m.fallback || 'Call recording'}
                      </span>
                      <span className="block text-xs opacity-80">Only people who were in the call can play it.</span>
                    </span>
                  )}
                  {hasText && (
                    <div className={`whitespace-pre-wrap break-words ${images.length || videos.length ? 'w-0 min-w-full px-2.5 pb-1.5 pt-1.5' : ''}`}>
                      {m.body?.text ? renderBody(m.body) : m.fallback}
                    </div>
                  )}
                </>
              )}
            </div>
          )}

          <MessageButtons m={m} busy={p.busyButton || ''} />

          {reactions.length > 0 && (
            <div className={`relative z-[1] -mt-1 flex flex-wrap gap-1 ${mine ? 'justify-end pr-1' : 'pl-1'}`}>
              {reactions.map(([key, list]) => {
                const minePressed = mineKeys.includes(key)
                if (p.canReact === false)
                  return (
                    <span
                      key={key}
                      title={namesByKey.get(key)}
                      aria-label={`${key} ${list.length}, ${namesByKey.get(key) || ''}`}
                      className="inline-flex h-7 items-center gap-1 rounded-full border border-line bg-panel px-2 text-sm shadow-sm"
                    >
                      <span>{key}</span>
                      <span className="text-xs font-medium tabular-nums text-muted">{list.length}</span>
                    </span>
                  )
                return (
                  <button
                    key={key}
                    type="button"
                    aria-pressed={minePressed}
                    title={namesByKey.get(key)}
                    aria-label={`${key} ${list.length}, ${namesByKey.get(key) || ''}${minePressed ? ' (tap to remove yours)' : ''}`}
                    onClick={() => p.onAction('react', m, key)}
                    className={`inline-flex h-7 items-center gap-1 rounded-full border px-2 text-sm shadow-sm transition-colors pointer-coarse:h-9 ${
                      minePressed ? 'border-accent bg-accent-soft' : 'border-line bg-panel hover:bg-raised'
                    }`}
                  >
                    <span>{key}</span>
                    <span className="text-xs font-medium tabular-nums text-muted">{list.length}</span>
                  </button>
                )
              })}
            </div>
          )}
        </div>

        {interactive && (
          <div
            // Beside the bubble where there's room; else floating over its top
            // edge, so it never narrows the text.
            className={`pointer-events-none absolute -top-6 z-[2] flex shrink-0 items-center gap-0.5 rounded-full border border-line bg-panel opacity-0 shadow-md transition-opacity focus-within:pointer-events-auto focus-within:opacity-100 group-hover/msg:pointer-events-auto group-hover/msg:opacity-100 pointer-coarse:hidden @3xl/chat:static @3xl/chat:self-center @3xl/chat:border-0 @3xl/chat:bg-transparent @3xl/chat:shadow-none ${
              mine ? 'right-0 flex-row-reverse' : p.isGroup ? 'left-10' : 'left-0'
            }`}
          >
            {p.canReact && m.persist !== false && (
              <button type="button" className="icon-btn size-9" aria-label="Add reaction" aria-haspopup="menu" title="Add reaction" onClick={(ev) => p.onAction('reactions', m, ev.currentTarget)}>
                <Icon name="smile" className="size-4" />
              </button>
            )}
            {p.canReply && (
              <button type="button" className="icon-btn size-9" aria-label="Reply" title="Reply" onClick={() => p.onAction('reply', m)}>
                <Icon name="reply" className="size-4" />
              </button>
            )}
            {p.canEdit && (
              <button type="button" className="icon-btn size-9" aria-label="Edit" title="Edit" onClick={() => p.onAction('edit', m)}>
                <Icon name="edit" className="size-4" />
              </button>
            )}
            <button
              type="button"
              className="icon-btn size-9"
              aria-label="More actions"
              aria-haspopup="menu"
              title="More (or right-click the message)"
              onClick={(ev) => p.onAction('menu', m, ev.currentTarget)}
            >
              <Icon name="more" className="size-4" />
            </button>
            <span className="px-1 text-xs tabular-nums text-muted">{time}</span>
          </div>
        )}
      </div>

      {(m.edited || eph) && !m.deleted && (
        <span className={`mt-0.5 flex items-center gap-1 text-[11px] text-muted ${!mine && p.isGroup ? 'ml-11' : 'mx-1'}`}>
          {eph && (
            <>
              {m.private ? <Icon name="lock" className="size-3" /> : <Icon name="timer" className="size-3" />} {m.private ? 'Only you can see this · not saved' : 'Disappearing · not saved'}
            </>
          )}
          {eph && m.edited && ' · '}
          {m.edited && 'Edited'}
        </span>
      )}
      {mine && !m.deleted && m.undelivered !== undefined && (
        <span role="status" className="mr-1 mt-1 flex max-w-[min(34rem,78cqw)] items-start gap-1 text-right text-xs text-red-600 dark:text-red-400">
          <Icon name="alert" className="mt-px size-3.5 shrink-0" />
          <span>Not delivered{m.undelivered ? `: ${m.undelivered}` : ''}</span>
        </span>
      )}
      {p.seen && <span className={`mt-1 text-[11px] text-muted ${mine ? 'mr-1' : p.isGroup ? 'ml-11' : 'ml-1'}`}>{p.seen}</span>}
    </li>
  )
})

/**
 * A message's images: one on its own, several as a grid of square tiles.
 * Bubbles show the server's thumbnail (`thumb`, at most 640 px); the viewer
 * and download use the full `url`.
 */
function Images({ files, m, className }: { files: FileRef[]; m: Message; className: string }) {
  if (files.length === 1) return <Img f={files[0]} m={m} className={className} open={() => openViewer(files, 0)} />
  return (
    <div className={`grid w-[min(20rem,70cqw)] grid-cols-2 gap-0.5 overflow-hidden ${className}`}>
      {files.map((f, i) => (
        <Img key={f.id} f={f} m={m} tile className={files.length % 2 && i === 0 ? 'col-span-2' : ''} open={() => openViewer(files, i)} />
      ))}
    </div>
  )
}

/** Inline image from a signed URL (works in <img> directly). */
function Img({ f, m, className, open, tile }: { f: FileRef; m: Message; className: string; open: () => void; tile?: boolean }) {
  const src = safeMediaUrl(f.thumb) || safeMediaUrl(f.url)!
  const retried = useRef(false)
  const [gen, setGen] = useState(0) // bumped to remount (and so reload) the <img>
  let style: CSSProperties | undefined
  if (!tile && f.w && f.h) {
    // Never larger than 320px, never so small it can't be seen or tapped.
    const s = Math.max(Math.min(1, 320 / f.w, 320 / f.h), Math.min(64 / f.w, 64 / f.h))
    style = { width: Math.round(f.w * s), aspectRatio: `${f.w} / ${f.h}` }
  }
  return (
    <button type="button" onClick={open} className={`block max-w-full ${tile ? 'aspect-square' : ''} ${className}`} aria-label={`View ${f.name || 'photo'}`}>
      <img
        key={gen}
        src={src}
        alt={f.name || 'Photo'}
        loading="lazy"
        decoding="async"
        style={style}
        className={`block bg-raised object-cover ${tile ? 'size-full' : `h-auto max-h-80 max-w-full ${className}`}`}
        onError={() => {
          // Signed URLs expire after some hours: fetch the message again once
          // (GET /messages/{id}) for fresh URLs, then load the image again.
          if (retried.current) return
          retried.current = true
          refreshMessage(m)
            .catch(() => {})
            .finally(() => setGen((g) => g + 1))
        }}
      />
    </button>
  )
}

/** Inline video player from a signed URL, with one refresh on expired link. */
function VideoEmbed({ f, m, className }: { f: FileRef; m: Message; className: string }) {
  const src = safeMediaUrl(f.url)!
  const retried = useRef(false)
  const [gen, setGen] = useState(0)
  return (
    <video
      key={gen}
      src={src}
      controls
      playsInline
      preload="metadata"
      aria-label={f.name || 'Video'}
      className={`block max-h-80 w-[min(22rem,72cqw)] max-w-full bg-black ${className}`}
      onError={() => {
        if (retried.current) return
        retried.current = true
        refreshMessage(m)
          .catch(() => {})
          .finally(() => setGen((g) => g + 1))
      }}
    />
  )
}

function FileLink({ f, mine }: { f: FileRef; mine: boolean }) {
  const url = safeMediaUrl(f.url)
  const inner = (
    <>
      <span className={`flex size-9 shrink-0 items-center justify-center rounded-lg ${mine ? 'bg-white/20' : 'bg-panel'}`}>
        <Icon name="file" className="size-5" />
      </span>
      <span className="min-w-0">
        <span className="block truncate font-medium">{f.name || 'File'}</span>
        <span className="block text-xs opacity-80">{f.blocked ? 'Your account can’t open this attachment' : [f.mime, fmtBytes(f.size)].filter(Boolean).join(' · ')}</span>
      </span>
    </>
  )
  if (!url) return <span className="my-0.5 flex items-center gap-2.5 px-1 py-1">{inner}</span>
  return (
    <a href={url} target="_blank" rel="noopener noreferrer" className="my-0.5 flex min-h-11 items-center gap-2.5 rounded-xl px-1 py-1 hover:underline">
      {inner}
    </a>
  )
}

/** Our message on its way: shown at once, retried with the same txn. */
export function PendingRow({
  p,
  first,
  last,
  tone,
  layout,
  onAction,
}: {
  p: Pending
  first: boolean
  last: boolean
  tone?: BubbleTone
  layout?: ChatLayout
  onAction: (a: 'retry' | 'discard', p: Pending) => void
}) {
  const tail = last ? 'rounded-br-[5px]' : ''
  const eph = !p.persist
  if (layout === 'discord') {
    return (
      <li className={`flex flex-col px-4 py-0.5 opacity-70 ${first ? 'mt-2' : ''}`}>
        <div className="ml-[52px] text-[15px] leading-relaxed text-fg">
          {p.body?.text && <div className="whitespace-pre-wrap break-words">{p.body.text}</div>}
          {p.fileName && <div className="text-xs text-muted">{p.fileName}</div>}
          <div className="mt-0.5 flex items-center gap-2 text-[11px] text-muted">
            <span>{p.status === 'failed' ? p.error || 'Not sent' : 'Sending…'}</span>
            {p.status === 'failed' && (
              <>
                <button type="button" className="font-medium text-accent hover:underline" onClick={() => onAction('retry', p)}>
                  Retry
                </button>
                <button type="button" className="text-muted hover:underline" onClick={() => onAction('discard', p)}>
                  Discard
                </button>
              </>
            )}
          </div>
        </div>
      </li>
    )
  }
  return (
    <li className={`flex flex-col items-end px-3 sm:px-5 ${first ? 'mt-3' : 'mt-0.5'}`}>
      <div
        className={`max-w-[min(34rem,78cqw)] rounded-[20px] ${tail} px-3.5 py-2 text-[15px] leading-snug ${
          eph ? 'border-2 border-dashed border-accent bg-accent-soft text-fg' : mineToneClass(tone)
        } ${p.status === 'failed' ? 'opacity-60' : 'opacity-75'}`}
      >
        {p.previewUrl && <img src={p.previewUrl} alt="" className="mb-1 max-h-60 rounded-xl" />}
        {!p.previewUrl && p.fileName && (
          <span className="flex items-center gap-2">
            <Icon name={p.voicemail ? 'voicemail' : 'file'} className="size-4" /> {p.voicemail ? 'Voicemail' : p.fileName}
          </span>
        )}
        {p.body?.text && <div className="whitespace-pre-wrap break-words">{p.body.text}</div>}
      </div>
      <span className="mt-1 flex items-center gap-2 text-xs text-muted" role={p.status === 'failed' ? 'alert' : 'status'}>
        {p.status === 'sending' && (
          <>
            <Spinner className="size-3" /> {p.file && !p.fileRef ? 'Uploading…' : 'Sending…'}
          </>
        )}
        {p.status === 'retrying' && (
          <>
            Not delivered yet, retrying
            <button type="button" className="min-h-8 font-medium text-accent hover:underline dark:text-[#8db4ff]" onClick={() => onAction('retry', p)}>
              Retry now
            </button>
          </>
        )}
        {p.status === 'failed' && (
          <>
            <span className="text-red-600 dark:text-red-400">Not sent: {p.error}</span>
            <button type="button" className="min-h-8 font-medium text-accent hover:underline dark:text-[#8db4ff]" onClick={() => onAction('retry', p)}>
              Retry
            </button>
            <button type="button" className="min-h-8 font-medium hover:underline" onClick={() => onAction('discard', p)}>
              Discard
            </button>
          </>
        )}
      </span>
    </li>
  )
}

/** Animated three-dot bubble for "is typing". */
export function TypingRow({ names, isGroup }: { names: string[]; isGroup: boolean }) {
  const label = names.length === 1 ? `${names[0]} is typing` : names.length === 2 ? `${names[0]} and ${names[1]} are typing` : `${names.length} people are typing`
  return (
    <li className="mt-3 flex flex-col items-start px-3 sm:px-5" aria-hidden="true">
      {isGroup && <span className="mb-1 ml-1 text-xs text-muted">{label}</span>}
      <span className="inline-flex items-center gap-1 rounded-[20px] rounded-bl-[5px] bg-bubble px-4 py-3 text-muted">
        <span className="typing-dot" />
        <span className="typing-dot" />
        <span className="typing-dot" />
      </span>
    </li>
  )
}
