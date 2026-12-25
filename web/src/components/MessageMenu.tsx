// SPDX-License-Identifier: AGPL-3.0-or-later
//
// MessageMenu.tsx: the popover for one message: a reaction picker and the
// actions the user may take (reply, edit, copy, pin, delete).

import { useEffect, useLayoutEffect, useRef, useState } from 'react'
import type { Message } from '../lib/types'
import { Icon, type IconName } from './ui'

export const REACTIONS = ['👍', '❤️', '😂', '😮', '😢', '🙏']

export type MenuAction = 'reply' | 'edit' | 'copy' | 'pin' | 'unpin' | 'delete'

export default function MessageMenu({
  m,
  anchor,
  at,
  reactOnly,
  mine,
  allowed,
  onReact,
  onAction,
  onClose,
}: {
  m: Message
  anchor: HTMLElement
  /** Open at this point (right-click, long-press) instead of under the anchor. */
  at?: { x: number; y: number }
  /** The toolbar's React button: only the reactions. */
  reactOnly?: boolean
  mine: string[] // reaction keys we already used on this message
  allowed: { react: boolean; reply: boolean; edit: boolean; copy: boolean; pin?: 'pin' | 'unpin'; delete: boolean }
  onReact: (key: string) => void
  /** `quick`: Shift was held (Delete then skips its confirmation). */
  onAction: (a: MenuAction, quick?: boolean) => void
  onClose: () => void
}) {
  const ref = useRef<HTMLDivElement>(null)
  // What had the focus before (the message's toolbar after Shift+F10): it gets it back on Escape.
  const [back] = useState(() => document.activeElement as HTMLElement | null)
  const [pos, setPos] = useState<{ top: number; left: number } | null>(null)

  // Place at the point, or below the anchor (above when there's no room); keep on screen.
  const ax = at?.x
  const ay = at?.y
  useLayoutEffect(() => {
    const el = ref.current
    if (!el) return
    const w = el.offsetWidth
    const h = el.offsetHeight
    const fit = (left: number, top: number) => ({
      left: Math.min(Math.max(8, left), window.innerWidth - w - 8),
      top: Math.min(Math.max(8, top), window.innerHeight - h - 8),
    })
    if (ax !== undefined && ay !== undefined) {
      setPos(fit(ax + w + 8 > window.innerWidth ? ax - w : ax, ay + h + 8 > window.innerHeight ? ay - h : ay))
      return
    }
    const r = anchor.getBoundingClientRect()
    let top = r.bottom + 6
    if (top + h > window.innerHeight - 8) top = Math.max(8, r.top - h - 6)
    setPos(fit(r.left + r.width / 2 - w / 2, top))
  }, [anchor, ax, ay])

  // Focus the first item once, when the menu opens.
  useEffect(() => {
    ref.current?.querySelector<HTMLElement>('button')?.focus({ preventScroll: true })
  }, [])

  useEffect(() => {
    const onDown = (ev: PointerEvent) => {
      if (!ref.current?.contains(ev.target as Node)) onClose()
    }
    const onKey = (ev: KeyboardEvent) => {
      if (ev.key === 'Escape') {
        onClose()
        // Back to where the menu came from (the toolbar's button, or the focus it had).
        if (anchor.matches('button')) anchor.focus()
        else back?.focus?.()
        return
      }
      // Arrow keys move through the items (a menu's keys).
      const items = [...(ref.current?.querySelectorAll<HTMLElement>('button') || [])]
      const i = items.indexOf(document.activeElement as HTMLElement)
      if (i < 0 || !['ArrowDown', 'ArrowUp', 'ArrowLeft', 'ArrowRight', 'Home', 'End'].includes(ev.key)) return
      ev.preventDefault()
      const next = ev.key === 'Home' ? 0 : ev.key === 'End' ? items.length - 1 : ev.key === 'ArrowDown' || ev.key === 'ArrowRight' ? (i + 1) % items.length : (i - 1 + items.length) % items.length
      items[next]?.focus()
    }
    const onScroll = (ev: Event) => {
      if (!ref.current?.contains(ev.target as Node)) onClose()
    }
    document.addEventListener('pointerdown', onDown, true)
    document.addEventListener('keydown', onKey)
    window.addEventListener('resize', onClose)
    document.addEventListener('scroll', onScroll, true)
    return () => {
      document.removeEventListener('pointerdown', onDown, true)
      document.removeEventListener('keydown', onKey)
      window.removeEventListener('resize', onClose)
      document.removeEventListener('scroll', onScroll, true)
    }
  }, [anchor, onClose])

  const items: { a: MenuAction; label: string; icon: IconName; danger?: boolean }[] = []
  if (reactOnly) {
    // only the reactions
  } else if (allowed.reply) items.push({ a: 'reply', label: 'Reply', icon: 'reply' })
  if (!reactOnly) {
    if (allowed.edit) items.push({ a: 'edit', label: 'Edit', icon: 'edit' })
    if (allowed.copy) items.push({ a: 'copy', label: 'Copy text', icon: 'copy' })
    if (allowed.pin) items.push({ a: allowed.pin, label: allowed.pin === 'pin' ? 'Pin' : 'Unpin', icon: 'pin' })
    if (allowed.delete) items.push({ a: 'delete', label: 'Delete', icon: 'trash', danger: true })
  }

  return (
    <div
      ref={ref}
      role="menu"
      aria-label={reactOnly ? 'React' : 'Message actions'}
      className="fixed z-40 w-64 rounded-2xl border border-line bg-panel p-1.5 shadow-2xl motion-safe:animate-[pop_120ms_ease-out]"
      style={pos ? { top: pos.top, left: pos.left } : { top: -9999, left: -9999 }}
      data-message={m.id}
    >
      {allowed.react && (
        <div role="group" aria-label="React" className="flex justify-between px-0.5 pb-1">
          {REACTIONS.map((k) => {
            const on = mine.includes(k)
            return (
              <button
                key={k}
                type="button"
                role="menuitemcheckbox"
                aria-checked={on}
                aria-label={on ? `Remove ${k}` : `React ${k}`}
                onClick={() => onReact(k)}
                className={`flex size-10 items-center justify-center rounded-full text-xl transition-transform hover:scale-110 hover:bg-raised pointer-coarse:size-11 ${
                  on ? 'bg-accent-soft' : ''
                }`}
              >
                {k}
              </button>
            )
          })}
        </div>
      )}
      {items.length > 0 && (
        <div className={allowed.react ? 'border-t border-line pt-1' : ''}>
          {items.map((it) => (
            <button
              key={it.a}
              type="button"
              role="menuitem"
              onClick={(ev) => onAction(it.a, ev.shiftKey)}
              title={it.a === 'delete' ? 'Shift+click deletes without asking' : undefined}
              className={`flex min-h-11 w-full items-center gap-3 rounded-xl px-3 text-left text-sm hover:bg-raised ${
                it.danger ? 'text-red-600 dark:text-red-400' : ''
              }`}
            >
              <Icon name={it.icon} className="size-4" />
              {it.label}
            </button>
          ))}
        </div>
      )}
    </div>
  )
}
