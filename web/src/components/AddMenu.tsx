// SPDX-License-Identifier: AGPL-3.0-or-later
//
// AddMenu.tsx: the one "+" beside the attach button: everything else a
// message can be. The composer says what is in it; with nothing to offer
// there is no button.

import { useEffect, useRef, useState, type ReactElement } from 'react'
import { Icon, type IconName } from './ui'

export interface AddItem {
  icon: IconName
  label: string
  /** What it opens; the composer shows it, outside its own form. */
  dialog: (close: () => void) => ReactElement
}

export default function AddMenu({ items, disabled, onPick }: { items: AddItem[]; disabled?: boolean; onPick: (label: string) => void }) {
  const [open, setOpen] = useState(false)
  const box = useRef<HTMLDivElement>(null)
  const button = useRef<HTMLButtonElement>(null)

  useEffect(() => {
    if (!open) return
    box.current?.querySelector<HTMLElement>('[role=menuitem]')?.focus()
    const onDown = (ev: PointerEvent) => {
      if (!box.current?.contains(ev.target as Node)) setOpen(false)
    }
    const onKey = (ev: KeyboardEvent) => {
      if (ev.key === 'Escape') {
        setOpen(false)
        button.current?.focus()
      }
      if (ev.key !== 'ArrowDown' && ev.key !== 'ArrowUp') return
      const all = [...(box.current?.querySelectorAll<HTMLElement>('[role=menuitem]') || [])]
      const i = all.indexOf(document.activeElement as HTMLElement)
      ev.preventDefault()
      all[(i + (ev.key === 'ArrowDown' ? 1 : -1) + all.length) % all.length]?.focus()
    }
    document.addEventListener('pointerdown', onDown, true)
    document.addEventListener('keydown', onKey)
    return () => {
      document.removeEventListener('pointerdown', onDown, true)
      document.removeEventListener('keydown', onKey)
    }
  }, [open])

  if (!items.length) return null
  return (
    <div ref={box} className="relative">
      <button
        ref={button}
        type="button"
        className={`icon-btn ${open ? 'bg-raised text-fg' : ''}`}
        onClick={() => setOpen((o) => !o)}
        disabled={disabled}
        aria-haspopup="menu"
        aria-expanded={open}
        aria-label="Add something else"
        title="Add something else"
      >
        <Icon name="plus" />
      </button>
      {open && (
        <div role="menu" aria-label="Add" className="absolute bottom-full left-0 z-30 mb-2 w-56 rounded-2xl border border-line bg-panel p-1.5 shadow-2xl motion-safe:animate-[pop_120ms_ease-out]">
          {items.map((it) => (
            <button
              key={it.label}
              type="button"
              role="menuitem"
              className="flex min-h-11 w-full items-center gap-3 rounded-xl px-3 text-left text-sm hover:bg-raised"
              onClick={() => {
                setOpen(false)
                onPick(it.label)
              }}
            >
              <Icon name={it.icon} className="size-[18px] text-muted" />
              {it.label}
            </button>
          ))}
        </div>
      )}
    </div>
  )
}
