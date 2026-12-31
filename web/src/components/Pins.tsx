// SPDX-License-Identifier: AGPL-3.0-or-later
//
// Pins.tsx: the small bar with a chat's pinned messages (spec §6.14): one
// line under the header. It opens to show each of them in full, for reading a
// Wi-Fi password without leaving where you are; a tap on one goes to it.

import { useEffect, useRef, useState } from 'react'
import { api } from '../lib/api'
import { has } from '../lib/features'
import { askJump, nameIn, setPinned, type Entry } from '../lib/store'
import { previewText } from '../lib/text'
import type { Message } from '../lib/types'
import { Icon, showError, toast } from './ui'

const enc = encodeURIComponent

export async function pinMessage(id: string, on: boolean) {
  try {
    await api(on ? 'PUT' : 'DELETE', `/messages/${enc(id)}/pin`)
    toast(on ? 'Pinned for everyone here' : 'Unpinned', 'info')
  } catch (err) {
    showError(err)
  }
}

export default function PinBar({ e }: { e: Entry }) {
  const conv = e.info.id
  const pins = e.info.pins || []
  const [open, setOpen] = useState(false)
  const ref = useRef<HTMLDivElement>(null)
  const key = pins.join()

  // Fetched when one is added: it may be older than what is loaded.
  useEffect(() => {
    if (!key) return setOpen(false)
    if (key.split(',').every((id) => e.pinned.has(id))) return
    let gone = false
    api<{ messages: Message[] }>('GET', `/conversations/${enc(conv)}/pins`)
      .then((r) => !gone && r && setPinned(conv, r.messages))
      .catch((err) => console.warn('pins', err)) // the bar stays away; the next change tries again
    return () => {
      gone = true
    }
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [conv, key])

  useEffect(() => {
    if (!open) return
    const onDown = (ev: PointerEvent) => !ref.current?.contains(ev.target as Node) && setOpen(false)
    const onKey = (ev: KeyboardEvent) => ev.key === 'Escape' && setOpen(false)
    document.addEventListener('pointerdown', onDown, true)
    document.addEventListener('keydown', onKey)
    return () => {
      document.removeEventListener('pointerdown', onDown, true)
      document.removeEventListener('keydown', onKey)
    }
  }, [open])

  // Ones from before I joined aren't mine to read.
  const list = pins.map((id) => e.msgs.get(id) || e.pinned.get(id)).filter((m): m is Message => !!m && !m.deleted)
  if (!list.length) return null
  return (
    <div ref={ref} className="relative z-20 shrink-0 border-b border-line">
      <button type="button" aria-expanded={open} onClick={() => setOpen(!open)} className="flex min-h-10 w-full items-center gap-2.5 px-4 py-1.5 text-left text-sm hover:bg-raised sm:px-6">
        <Icon name="pin" className="size-4 shrink-0 text-muted" />
        <span className="sr-only">Pinned: </span>
        <span className="min-w-0 flex-1 truncate">{open ? 'Pinned messages' : previewText(list[0])}</span>
        {list.length > 1 && !open && <span className="shrink-0 text-xs text-muted">{list.length} pinned</span>}
        <Icon name="chevronDown" className={`size-4 shrink-0 text-muted transition-transform ${open ? 'rotate-180' : ''}`} />
      </button>
      {open && (
        <ul className="absolute inset-x-0 top-full max-h-[50vh] overflow-y-auto border-b border-line bg-bg py-1 shadow-lg">
          {list.map((m) => (
            <li key={m.id} className="flex items-start gap-1 px-2 sm:px-4">
              <button
                type="button"
                title="Show in the chat"
                className="min-w-0 flex-1 rounded-xl px-2 py-2 text-left hover:bg-raised"
                onClick={() => {
                  setOpen(false)
                  askJump(conv, m.id)
                }}
              >
                <span className="block text-xs text-muted">{nameIn(e, m.from.addr)}</span>
                <span className="line-clamp-5 whitespace-pre-line break-words text-[15px] leading-snug">{previewText(m)}</span>
              </button>
              {has(e.info, 'pins') && (
                <button type="button" className="icon-btn size-10" aria-label={`Unpin ${previewText(m)}`} title="Unpin" onClick={() => void pinMessage(m.id, false)}>
                  <Icon name="close" className="size-4" />
                </button>
              )}
            </li>
          ))}
        </ul>
      )}
    </div>
  )
}
