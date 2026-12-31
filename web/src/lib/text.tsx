// SPDX-License-Identifier: AGPL-3.0-or-later
//
// text.tsx: message bodies and small formatting helpers.
//
// Bodies are plain text plus spans (spec §6.5): offsets count Unicode code
// points and `e` is exclusive. We cut the text at every span boundary and
// wrap each piece in the spans that cover it, as React elements. Text is
// only ever rendered as React text, never as HTML.

import { useState, type ReactNode } from 'react'
import type { Body, Message, Span } from './types'
import { apiBase, getSession } from './api'
import { fileUrl } from './addresses'
import { isServerUrl } from './guard'
import { refused } from './thirdparty'
import { mentionSpans, type Mention } from './botcmd'
import { parseMarkdown } from './markdown'

const SAFE_PROTOCOLS = new Set(['http:', 'https:', 'mailto:'])

/** The href if it is http, https or mailto; otherwise null. */
export function safeHref(href: string | undefined | null): string | null {
  if (!href) return null
  try {
    const u = new URL(href)
    return SAFE_PROTOCOLS.has(u.protocol) ? u.href : null
  } catch {
    return null
  }
}

/**
 * Media URLs (files, thumbnails, avatars) are signed URLs on our own server.
 * Anything else, another origin or a refused third party, is never loaded
 * (spec §5.4).
 */
export function safeMediaUrl(url: string | undefined | null): string | null {
  if (!url) return null
  try {
    // Connected at a local address, files come from there too (spec §4.1).
    const u = new URL(fileUrl(url, getSession()?.files || getSession()?.api || '', apiBase()))
    if (u.protocol !== 'https:' && u.protocol !== 'http:') return null
    if (!isServerUrl(u.href) || refused(u.hostname)) return null
    return u.href
  } catch {
    return null
  }
}

/** Click-to-reveal spoiler span. */
function Spoiler({ children }: { children: ReactNode }) {
  const [open, setOpen] = useState(false)
  return (
    <span
      role="button"
      tabIndex={0}
      aria-label={open ? undefined : 'Reveal spoiler'}
      onClick={(ev) => {
        if (!open) {
          ev.stopPropagation()
          setOpen(true)
        }
      }}
      onKeyDown={(ev) => {
        if (!open && (ev.key === 'Enter' || ev.key === ' ')) {
          ev.preventDefault()
          ev.stopPropagation()
          setOpen(true)
        }
      }}
      className={`rounded px-1 py-0.5 transition-colors ${
        open ? 'bg-black/10 dark:bg-white/15' : 'cursor-pointer select-none bg-fg/80 text-transparent hover:bg-fg/70 dark:bg-white/25'
      }`}
    >
      {children}
    </span>
  )
}

// Wrapping order, innermost first.
const ORDER: Span['t'][] = ['code', 'italic', 'bold', 'underline', 'strike', 'mention', 'link', 'spoiler']

function renderInline(cps: string[], from: number, to: number, spans: Span[], mentionName?: (addr: string) => string): ReactNode[] {
  const cuts = new Set<number>([from, to])
  for (const s of spans) {
    if (s.e <= from || s.s >= to) continue
    cuts.add(Math.max(from, s.s))
    cuts.add(Math.min(to, s.e))
  }
  const pts = [...cuts].sort((a, b) => a - b)
  const out: ReactNode[] = []
  for (let i = 0; i < pts.length - 1; i++) {
    const a = pts[i]
    const b = pts[i + 1]
    let node: ReactNode = cps.slice(a, b).join('')
    const active = spans.filter((s) => s.s <= a && s.e >= b)
    for (const t of ORDER) {
      const sp = active.find((s) => s.t === t)
      if (!sp) continue
      const k = `${t}${a}`
      switch (t) {
        case 'code':
          node = (
            <code key={k} className="rounded bg-black/12 px-1 py-0.5 font-mono text-[0.88em] dark:bg-white/15">
              {node}
            </code>
          )
          break
        case 'italic':
          node = <em key={k}>{node}</em>
          break
        case 'bold':
          node = <strong key={k} className="font-semibold">{node}</strong>
          break
        case 'underline':
          node = <u key={k} className="underline underline-offset-2">{node}</u>
          break
        case 'strike':
          node = <del key={k} className="line-through opacity-85">{node}</del>
          break
        case 'spoiler':
          node = <Spoiler key={k}>{node}</Spoiler>
          break
        case 'mention':
          node = (
            <span key={k} className="font-semibold" title={sp.addr ? (mentionName?.(sp.addr) ?? sp.addr) : undefined}>
              {node}
            </span>
          )
          break
        case 'link': {
          const href = safeHref(sp.href)
          if (href)
            node = (
              <a key={k} href={href} target="_blank" rel="noopener noreferrer" className="underline underline-offset-2 break-all">
                {node}
              </a>
            )
          break
        }
      }
    }
    out.push(<span key={`s${a}`}>{node}</span>)
  }
  return out
}

export function renderBody(body: Body | undefined, mentionName?: (addr: string) => string): ReactNode {
  const text = body?.text ?? ''
  const cps = Array.from(text)
  const L = cps.length
  const valid = new Set<Span['t']>([...ORDER, 'codeblock'])
  const spans = (body?.spans || [])
    .filter((s) => s && valid.has(s.t) && Number.isInteger(s.s) && Number.isInteger(s.e))
    .map((s) => ({ ...s, s: Math.max(0, Math.min(L, s.s)), e: Math.max(0, Math.min(L, s.e)) }))
    .filter((s) => s.s < s.e)
  if (!spans.length) return text

  const blocks = spans.filter((s) => s.t === 'codeblock').sort((a, b) => a.s - b.s)
  const inline = spans.filter((s) => s.t !== 'codeblock')
  if (!blocks.length) return renderInline(cps, 0, L, inline, mentionName)

  const out: ReactNode[] = []
  let pos = 0
  for (const blk of blocks) {
    if (blk.s < pos) continue
    if (blk.s > pos) {
      let end = blk.s
      if (end > pos && cps[end - 1] === '\n') end--
      if (end > pos) out.push(<span key={`t${pos}`}>{renderInline(cps, pos, end, inline, mentionName)}</span>)
    }
    out.push(
      <pre
        key={`cb${blk.s}`}
        className="my-1.5 overflow-x-auto rounded-xl border border-black/10 bg-black/15 px-3 py-2 font-mono text-[13px] leading-relaxed dark:border-white/10 dark:bg-black/40"
      >
        {blk.lang && <div className="mb-1 text-[10px] font-semibold uppercase tracking-wider opacity-65">{blk.lang}</div>}
        <code>{cps.slice(blk.s, blk.e).join('')}</code>
      </pre>,
    )
    pos = blk.e
    if (pos < L && cps[pos] === '\n') pos++
  }
  if (pos < L) out.push(<span key={`t${pos}`}>{renderInline(cps, pos, L, inline, mentionName)}</span>)
  return out
}

/** Find http(s) and mailto links in typed text and return link spans. */
export function linkSpans(text: string): Span[] {
  const re = /\b(?:https?:\/\/|mailto:)[^\s<>"]+/gi
  const spans: Span[] = []
  let m: RegExpExecArray | null
  while ((m = re.exec(text))) {
    let url = m[0].replace(/[.,;:!?'")\]]+$/, '')
    if (!url) continue
    if (!safeHref(url)) continue
    const s = Array.from(text.slice(0, m.index)).length
    const e = s + Array.from(url).length
    spans.push({ t: 'link', s, e, href: url })
    url = ''
  }
  return spans
}

/** A typed message's body: Discord-style Markdown spans, links, and `@` mentions. */
export function makeBody(text: string, mentions: Mention[] = []): Body {
  const md = parseMarkdown(text)
  const codeRanges = md.spans.filter((s) => s.t === 'code' || s.t === 'codeblock')
  const inCode = (s: number, e: number) => codeRanges.some((r) => s < r.e && e > r.s)
  const links = linkSpans(md.text).filter((l) => !inCode(l.s, l.e))
  const spans: Span[] = [...md.spans, ...links, ...mentionSpans(md.text, mentions, [...links, ...codeRanges])].sort((a, b) => a.s - b.s)
  return spans.length ? { text: md.text, spans } : { text: md.text }
}

/** One line for the conversation list, notifications and reply quotes. */
export function previewText(m: Message | null | undefined): string {
  if (!m) return ''
  if (m.deleted) return 'Message deleted'
  if (m.list) return `List: ${m.list.title}`
  if (m.type === 'msg.text') return m.body?.text || ''
  if (m.type === 'msg.file') {
    if (m.voicemail) return `Voicemail · ${Math.floor(m.voicemail.seconds / 60)}:${String(m.voicemail.seconds % 60).padStart(2, '0')}`
    if (m.body?.text) return m.body.text
    const f = m.files?.[0]
    if (!f || f.mime?.startsWith('image/')) return 'Photo'
    if (f.mime?.startsWith('video/')) return 'Video'
    if (f.mime?.startsWith('audio/')) return 'Audio'
    return f.name || 'File'
  }
  if (m.poll) return `Poll: ${m.poll.question}`
  return m.fallback || m.body?.text || 'Unsupported message'
}

const timeFmt = new Intl.DateTimeFormat(undefined, { hour: 'numeric', minute: '2-digit' })
const dayFmt = new Intl.DateTimeFormat(undefined, { weekday: 'long', month: 'short', day: 'numeric' })
const oldDayFmt = new Intl.DateTimeFormat(undefined, { weekday: 'long', month: 'short', day: 'numeric', year: 'numeric' })
const shortDateFmt = new Intl.DateTimeFormat(undefined, { month: 'short', day: 'numeric' })
const weekdayFmt = new Intl.DateTimeFormat(undefined, { weekday: 'short' })

export function fmtTime(iso: string | undefined): string {
  const d = iso ? new Date(iso) : null
  return d && !isNaN(+d) ? timeFmt.format(d) : ''
}

function startOfDay(d: Date) {
  return new Date(d.getFullYear(), d.getMonth(), d.getDate()).getTime()
}

/** "Today 14:02", "Yesterday 09:10", "Monday, Dec 7 18:30", "Friday, Jan 17, 2025 14:06". */
export function fmtSeparator(iso: string): string {
  const d = new Date(iso)
  if (isNaN(+d)) return ''
  const days = Math.round((startOfDay(new Date()) - startOfDay(d)) / 86400000)
  const day = days === 0 ? 'Today' : days === 1 ? 'Yesterday' : (d.getFullYear() === new Date().getFullYear() ? dayFmt : oldDayFmt).format(d)
  return `${day} ${timeFmt.format(d)}`
}

/** Compact time for the conversation list. */
export function fmtListTime(iso: string | undefined): string {
  if (!iso) return ''
  const d = new Date(iso)
  if (isNaN(+d)) return ''
  const days = Math.round((startOfDay(new Date()) - startOfDay(d)) / 86400000)
  if (days === 0) return timeFmt.format(d)
  if (days < 7) return weekdayFmt.format(d)
  return shortDateFmt.format(d)
}

export function fmtBytes(n: number | undefined): string {
  if (!n && n !== 0) return ''
  if (n < 1024) return `${n} B`
  if (n < 1024 * 1024) return `${(n / 1024).toFixed(0)} KB`
  return `${(n / 1024 / 1024).toFixed(1)} MB`
}

/** A random UUID, also in insecure contexts (plain-http LAN addresses). */
export function uuid(): string {
  if (typeof crypto.randomUUID === 'function' && window.isSecureContext) return crypto.randomUUID()
  const b = crypto.getRandomValues(new Uint8Array(16))
  b[6] = (b[6] & 0x0f) | 0x40
  b[8] = (b[8] & 0x3f) | 0x80
  const h = [...b].map((x) => x.toString(16).padStart(2, '0')).join('')
  return `${h.slice(0, 8)}-${h.slice(8, 12)}-${h.slice(12, 16)}-${h.slice(16, 20)}-${h.slice(20)}`
}

/** Initials for an avatar: "Asha Rao" → "AR", "dad" → "D"; of a phone number, its last two digits. */
export function initials(name: string): string {
  if (/^\+\d[\d ]+$/.test(name)) return name.slice(-2)
  const parts = name.trim().split(/\s+/).filter(Boolean)
  const first = Array.from(parts[0] || '?')[0] || '?'
  const second = parts.length > 1 ? Array.from(parts[parts.length - 1])[0] || '' : ''
  return (first + second).toUpperCase()
}

/** A stable hue for an avatar, from the person's address. */
export function hueFor(key: string): number {
  let h = 0
  for (const ch of key) h = (h * 31 + ch.codePointAt(0)!) >>> 0
  return h % 360
}
