// SPDX-License-Identifier: AGPL-3.0-or-later
//
// ui.tsx: small shared pieces: icons, avatars, modal dialogs, toasts and an
// in-page confirm (we never use alert/confirm/prompt).

import { useEffect, useRef, useState, useSyncExternalStore, type ReactNode } from 'react'
import { createPortal } from 'react-dom'
import { closed, opened } from '../lib/dialogs'
import { sentence } from '../lib/bridges'
import { hueFor, initials, safeMediaUrl } from '../lib/text'
import type { FileRef } from '../lib/types'

// ---------------------------------------------------------------------------
// Icons: 24×24 stroked paths, drawn for this app.

const circle = (x: number, y: number, r: number) => `M${x - r} ${y}a${r} ${r} 0 1 0 ${2 * r} 0a${r} ${r} 0 1 0 ${-2 * r} 0`

const PATHS = {
  send: 'M12 19V5M5.5 11.5 12 5l6.5 6.5',
  attach: 'M20.5 11.5 12.3 19.7a5 5 0 0 1-7.1-7.1l8.3-8.3a3.3 3.3 0 0 1 4.7 4.7l-8.3 8.3a1.7 1.7 0 0 1-2.4-2.4l7.6-7.6',
  back: 'M15 18l-6-6 6-6',
  more: 'M5 12h.01M12 12h.01M19 12h.01',
  close: 'M6 6l12 12M18 6 6 18',
  compose: 'M4 20h4L19 9l-4-4L4 16v4zM13.5 6.5l4 4',
  info: circle(12, 12, 9) + 'M12 16.5v-5M12 7.8h.01',
  search: circle(11, 11, 7) + 'M20 20l-4-4',
  logout: 'M9 21H5a2 2 0 0 1-2-2V5a2 2 0 0 1 2-2h4M16 17l5-5-5-5M21 12H9',
  globe: circle(12, 12, 9) + 'M3 12h18M12 3a14 14 0 0 1 0 18M12 3a14 14 0 0 0 0 18',
  clock: circle(12, 12, 9) + 'M12 7v5l3 2',
  lock: 'M7 11h10a2 2 0 0 1 2 2v6a2 2 0 0 1-2 2H7a2 2 0 0 1-2-2v-6a2 2 0 0 1 2-2zM8 11V7a4 4 0 0 1 8 0v4',
  // The security lock's other states: a warning mark inside, and an open shackle.
  // (a smaller lock with a warning triangle at its corner, readable at 14px)
  lockWarn: 'M12 10H5a2 2 0 0 0-2 2v7a2 2 0 0 0 2 2h5M5.5 10V6.5a4 4 0 0 1 8 0V9M17.5 12 23 22H12zM17.5 16v2.2M17.5 20.3h.01',
  lockOpen: 'M7 11h10a2 2 0 0 1 2 2v6a2 2 0 0 1-2 2H7a2 2 0 0 1-2-2v-6a2 2 0 0 1 2-2zM8 11V7a4 4 0 0 1 7.75-1.4',
  lockSlash: 'M7 11h10a2 2 0 0 1 2 2v6a2 2 0 0 1-2 2H7a2 2 0 0 1-2-2v-6a2 2 0 0 1 2-2zM8 11V7a4 4 0 0 1 8 0v4M3 3l18 18',
  // Who's in the path: a tunnel or relay, a cloud, a proxy (a box on the line), home.
  relay: 'M4 8h13M14 5l3 3-3 3M20 16H7M10 13l-3 3 3 3',
  cloud: 'M7 18h10a4 4 0 0 0 .6-7.95A6 6 0 0 0 6.1 9.2 4.5 4.5 0 0 0 7 18z',
  proxy: 'M3 12h5M16 12h5M8 8h8v8H8z',
  home: 'M3 11l9-7 9 7M5 10v10h14V10M10 20v-5h4v5',
  reply: 'M9 14 4 9l5-5M4 9h10a6 6 0 0 1 6 6v4',
  timer: circle(12, 13, 8) + 'M12 9v4l2.5 2.5M9.5 2h5',
  edit: 'M4 20h4L19 9l-4-4L4 16v4zM13.5 6.5l4 4',
  trash: 'M4 7h16M10 11v6M14 11v6M6 7l1 13h10l1-13M9 7V4h6v3',
  smile: circle(12, 12, 9) + 'M8 14.5s1.5 2 4 2 4-2 4-2M9 9.5h.01M15 9.5h.01',
  image: 'M4 5h16v14H4zM4 16l4.5-4.5 4 4L15 13l5 5' + circle(9, 9, 1.3),
  link: 'M10 14a4 4 0 0 0 5.7 0l3-3A4 4 0 0 0 13 5.3l-1 1M14 10a4 4 0 0 0-5.7 0l-3 3a4 4 0 0 0 5.7 5.7l1-1',
  file: 'M14 3H7a2 2 0 0 0-2 2v14a2 2 0 0 0 2 2h10a2 2 0 0 0 2-2V8zM14 3v5h5',
  plus: 'M12 5v14M5 12h14',
  check: 'M5 12.5l4.5 4.5L19 7.5',
  list: 'M4 6.5 5.5 8 8 5M4 16.5 5.5 18 8 15M12 7h8M12 17h8',
  alert: 'M12 3 2 20h20L12 3zM12 10v4M12 17h.01',
  users: circle(9, 8, 3.5) + 'M2.5 20a6.5 6.5 0 0 1 13 0M16 4.6a3.5 3.5 0 0 1 0 6.8M18 14a6.5 6.5 0 0 1 3.5 6',
  copy: 'M9 9h10a1 1 0 0 1 1 1v10a1 1 0 0 1-1 1H9a1 1 0 0 1-1-1V10a1 1 0 0 1 1-1zM5 15H4a1 1 0 0 1-1-1V4a1 1 0 0 1 1-1h10a1 1 0 0 1 1 1v1',
  server: 'M4 4h16v6H4zM4 14h16v6H4zM8 7h.01M8 17h.01',
  phone: 'M5 4h3.5l1.8 4.6-2.3 1.4a11 11 0 0 0 6 6l1.4-2.3L20 15.5V19a1.5 1.5 0 0 1-1.6 1.5A16.5 16.5 0 0 1 3.5 5.6 1.5 1.5 0 0 1 5 4z',
  // A keypad, a call passed on, and a tape reel pair (voicemail).
  keypad: 'M6 5h.01M12 5h.01M18 5h.01M6 11h.01M12 11h.01M18 11h.01M6 17h.01M12 17h.01M18 17h.01M12 22h.01',
  transfer: 'M4 8h15M15 4l4 4-4 4M20 16H5M9 12l-4 4 4 4',
  voicemail: circle(6, 12, 4) + circle(18, 12, 4) + 'M6 16h12',
  play: 'M7 4.5v15l12-7.5z',
  // Record: a dot in a ring.
  record: circle(12, 12, 9) + circle(12, 12, 3.5) + circle(12, 12, 1.5),
  pause: 'M8 5v14M16 5v14',
  phoneOff: 'M10.7 13.3a11 11 0 0 0 3.3 2.7l1.4-2.3L20 15.5V19a1.5 1.5 0 0 1-1.6 1.5A16.5 16.5 0 0 1 6.3 13.6M7.9 10.1 8 10l2.3-1.4L8.5 4H5a1.5 1.5 0 0 0-1.5 1.6 16.4 16.4 0 0 0 1.8 6.3M3 3l18 18',
  video: 'M3 7h12a1 1 0 0 1 1 1v8a1 1 0 0 1-1 1H3a1 1 0 0 1-1-1V8a1 1 0 0 1 1-1zM16 10.5l6-3.5v10l-6-3.5',
  videoOff: 'M10 7h5a1 1 0 0 1 1 1v5M16 10.5l6-3.5v10l-6-3.5M3 7a1 1 0 0 0-1 1v8a1 1 0 0 0 1 1h12M3 3l18 18',
  mic: 'M12 3a3 3 0 0 1 3 3v6a3 3 0 0 1-6 0V6a3 3 0 0 1 3-3zM5 11a7 7 0 0 0 14 0M12 18v3',
  micOff: 'M15 10V6a3 3 0 0 0-5.7-1.3M9 9v3a3 3 0 0 0 4.8 2.4M5 11a7 7 0 0 0 11.3 5.5M19 11a7 7 0 0 1-.6 2.8M12 18v3M3 3l18 18',
  screen: 'M3 4h18v12H3zM8 20h8M12 16v4',
  switchCam: 'M3 7h3l2-3h8l2 3h3v13H3zM9 13a3 3 0 0 1 5.2-2M15 13a3 3 0 0 1-5.2 2M14 9v2.2h-2.2M10 17v-2.2h2.2',
  user: circle(12, 8, 4) + 'M4 21a8 8 0 0 1 16 0',
  shield: 'M12 3 4 6v6c0 5 3.5 8 8 9 4.5-1 8-4 8-9V6z',
  speaker: 'M11 5 6 9H3v6h3l5 4zM15.5 8.5a5 5 0 0 1 0 7M18.5 5.5a9 9 0 0 1 0 13',
  bell: 'M6 16V11a6 6 0 0 1 12 0v5l2 2H4zM10 21h4',
  pin: 'M12 17v5M9 3h6l-.8 7 3.3 3.2V17h-11v-3.8L9.8 10z',
  download: 'M12 4v11M7 10.5l5 5 5-5M5 20h14',
  chevronDown: 'M6 9l6 6 6-6',
  chevronRight: 'M9 6l6 6-6 6',
  minimize: 'M4 14h6v6M20 10h-6V4M14 10l7-7M3 21l7-7',
  // Another network: two nodes joined (the chat leaves HFCP for XMPP, Matrix, a bridge).
  net: circle(5.5, 12, 2.5) + circle(18.5, 12, 2.5) + 'M8 12h8',
  bot: 'M5 9h14v10H5zM12 5v4M9 13.5h.01M15 13.5h.01M9.5 16.5h5',
  poll: 'M4 6h9M4 12h16M4 18h6',
  // The conversation lock's other shapes: with a house (local only) and with a link (another network).
  lockHome: 'M12 10H5a2 2 0 0 0-2 2v7a2 2 0 0 0 2 2h5M5.5 10V6.5a4 4 0 0 1 8 0V9M13 17.5l4.5-4 4.5 4M14.5 16.3V21h6v-4.7',
  lockLink: 'M12 10H5a2 2 0 0 0-2 2v7a2 2 0 0 0 2 2h5M5.5 10V6.5a4 4 0 0 1 8 0V9M16.5 14.5h-1a3 3 0 0 0 0 6h1M19.5 14.5h1a3 3 0 0 1 0 6h-1M16.5 17.5h3',
} as const
export type IconName = keyof typeof PATHS

export function Icon({ name, className = 'size-5', title }: { name: IconName; className?: string; title?: string }) {
  return (
    <svg
      viewBox="0 0 24 24"
      fill="none"
      stroke="currentColor"
      strokeWidth={name === 'more' || name === 'keypad' ? 3 : 2}
      strokeLinecap="round"
      strokeLinejoin="round"
      className={className}
      aria-hidden={title ? undefined : true}
      role={title ? 'img' : undefined}
    >
      {title && <title>{title}</title>}
      <path d={PATHS[name]} />
    </svg>
  )
}

// ---------------------------------------------------------------------------

/** A round avatar: the person's picture (signed thumbnail) or their initials. */
export function Avatar({
  name,
  seed,
  url,
  size = 'md',
}: {
  name: string
  seed: string
  url?: string | null
  size?: 'xs' | 'sm' | 'md' | 'lg' | 'xl' | '2xl'
}) {
  const cls = {
    xs: 'size-4 text-[0.5rem]',
    sm: 'size-8 text-xs',
    md: 'size-11 text-sm',
    lg: 'size-16 text-xl',
    xl: 'size-24 text-3xl',
    '2xl': 'size-32 text-5xl',
  }[size]
  const [broken, setBroken] = useState<string | null>(null)
  const src = safeMediaUrl(url)
  if (src && broken !== src) {
    return (
      <img
        src={src}
        alt=""
        aria-hidden="true"
        draggable={false}
        onError={() => setBroken(src)}
        className={`${cls} shrink-0 select-none rounded-full bg-raised object-cover`}
      />
    )
  }
  return (
    <span
      aria-hidden="true"
      className={`${cls} inline-flex shrink-0 select-none items-center justify-center rounded-full font-semibold text-white`}
      style={{ backgroundColor: `hsl(${hueFor(seed)} 48% 40%)` }}
    >
      {initials(name)}
    </span>
  )
}

export function Spinner({ className = 'size-5' }: { className?: string }) {
  return <span aria-hidden="true" className={`${className} inline-block animate-spin rounded-full border-2 border-current border-r-transparent motion-reduce:animate-none`} />
}

// ---------------------------------------------------------------------------
// Modal: a native <dialog> (focus trap, Escape and inert background for free).

export function Modal({
  open,
  onClose,
  label,
  children,
  className = '',
  size = 'md',
  center,
  head,
}: {
  open: boolean
  onClose: () => void
  label: string
  children: ReactNode
  className?: string
  size?: 'md' | 'lg' | 'xl'
  /** Title, X and tabs: stays while the rest scrolls. */
  head?: ReactNode
  /** In the middle, for a short question. Others hang from the top, so they don't jump when their content grows. */
  center?: boolean
}) {
  const width = { md: 'w-[min(100vw-1.5rem,28rem)]', lg: 'w-[min(100vw-1.5rem,36rem)]', xl: 'w-[min(100vw-1.5rem,60rem)]' }[size]
  const ref = useRef<HTMLDialogElement>(null)
  useEffect(() => {
    const d = ref.current
    if (!d) return
    if (open && !d.open) {
      d.showModal() // focuses the first button; React's autoFocus came too early, while it was hidden
      d.querySelector<HTMLElement>('[data-autofocus]')?.focus()
    }
    if (!open && d.open) d.close()
  }, [open])
  // Something shown only once is still on it (a new token): ask first.
  const tryClose = useRef(async () => true)
  tryClose.current = async () => {
    if (ref.current?.querySelector('[data-once]') && !(await confirmAction({ title: 'Close without copying it?', body: 'It is shown only this once. You can make a new one later.', action: 'Close', danger: true }))) return false
    onClose()
    return true
  }
  // The browser's Back closes the dialog, not the chat behind it.
  useEffect(() => {
    if (!open) return
    const id = opened(() => tryClose.current())
    return () => closed(id)
  }, [open])
  const downOutside = useRef(false)
  return (
    <dialog
      ref={ref}
      aria-label={label}
      onCancel={(e) => {
        e.preventDefault()
        void tryClose.current()
      }}
      onPointerDown={(e) => {
        downOutside.current = e.target === ref.current
      }}
      onClick={(e) => {
        // A click on the backdrop, not the end of selecting text inside.
        if (e.target === ref.current && downOutside.current) void tryClose.current()
      }}
      className={`${center ? 'm-auto max-h-[calc(100dvh-1.5rem)]' : 'mx-auto mb-auto mt-3 max-h-[calc(100dvh-1.5rem)] sm:mt-[8dvh] sm:max-h-[84dvh]'} ${width} flex-col overflow-hidden rounded-2xl border border-line bg-panel p-0 text-fg shadow-2xl backdrop:bg-black/50 open:flex motion-safe:animate-[pop_160ms_ease-out] ${className}`}
    >
      {open && head && <div className="shrink-0 px-5 pt-5 pb-4">{head}</div>}
      {/* The one thing that scrolls: what is inside sets no heights of its own.
          relative: else hidden labels inside it count towards the dialog's height. */}
      {open && <div className={`relative min-h-0 overflow-y-auto overscroll-contain px-5 pb-5 ${head ? 'pt-0.5' : 'pt-5'}`}>{children}</div>}
    </dialog>
  )
}

/** A dialog's own X: closes it as Escape does. */
export function CloseButton() {
  return (
    <button type="button" className="icon-btn -mr-2" onClick={(e) => e.currentTarget.closest('dialog')?.dispatchEvent(new Event('cancel', { cancelable: true }))} aria-label="Close">
      <Icon name="close" />
    </button>
  )
}

// ---------------------------------------------------------------------------
// Toasts

type Toast = { id: number; text: string; kind: 'error' | 'info' }
let toasts: Toast[] = []
let toastId = 0
const toastListeners = new Set<() => void>()
function emitToasts() {
  for (const fn of toastListeners) fn()
}

export function toast(text: string, kind: Toast['kind'] = 'error') {
  const id = ++toastId
  toasts = [...toasts.filter((t) => t.text !== text), { id, text, kind }].slice(-4)
  emitToasts()
  setTimeout(() => dismissToast(id), kind === 'error' ? 7000 : 4000)
}
export function showError(err: unknown) {
  toast(errorText(err), 'error')
}
/** An error as a sentence: the server's messages start in lower case (spec §9). */
export function errorText(err: unknown): string {
  return sentence((err as Error)?.message || String(err))
}

/** Copy to the clipboard. Browsers offer it only to https pages (and localhost), so say when it can't be done. */
export async function copyText(text: string, done = 'Copied.') {
  try {
    await navigator.clipboard.writeText(text)
    toast(done, 'info')
  } catch {
    toast('The browser didn’t allow copying here. Select the text and copy it yourself.')
  }
}

/**
 * Something above everything else, an open dialog included. It is a popover
 * inside the topmost dialog: outside it, the dialog would make it inert.
 */
export function Floating({ show, className, children, ...rest }: { show: string | number | false; className: string; children: ReactNode } & { role?: string; 'aria-live'?: 'polite' }) {
  const [host, setHost] = useState<Element | null>(null)
  const ref = useRef<HTMLDivElement>(null)
  useEffect(() => {
    const find = () => setHost([...document.querySelectorAll('dialog[open]')].at(-1) || null)
    find()
    const later = () => setTimeout(find)
    document.addEventListener('close', later, true)
    document.addEventListener('toggle', later, true)
    return () => {
      document.removeEventListener('close', later, true)
      document.removeEventListener('toggle', later, true)
    }
  }, [show])
  useEffect(() => {
    const el = ref.current
    // Its dialog may just have closed and left the page: find() puts this elsewhere, then this runs again.
    if (!el?.isConnected || typeof el.showPopover !== 'function') return
    if (el.matches(':popover-open')) el.hidePopover()
    if (show) el.showPopover() // shown again: back on top
  }, [show, host])
  return createPortal(
    <div ref={ref} popover="manual" className={`fixed m-0 border-0 bg-transparent p-0 text-fg [&:not(:popover-open)]:hidden ${className}`} {...rest}>
      {children}
    </div>,
    host || document.body,
  )
}
function dismissToast(id: number) {
  toasts = toasts.filter((t) => t.id !== id)
  emitToasts()
}

export function Toaster() {
  const list = useSyncExternalStore(
    (fn) => {
      toastListeners.add(fn)
      return () => toastListeners.delete(fn)
    },
    () => toasts,
  )
  return (
    <Floating show={list[list.length - 1]?.id || false} className="pointer-events-none inset-x-0 top-3 flex h-auto w-full max-w-none flex-col items-center gap-2 overflow-visible px-3" aria-live="polite">
      {list.map((t) => (
        <div
          key={t.id}
          role={t.kind === 'error' ? 'alert' : 'status'}
          className={`pointer-events-auto flex max-w-md items-start gap-3 rounded-xl border px-4 py-3 text-sm shadow-lg motion-safe:animate-[rise_180ms_ease-out] ${
            t.kind === 'error' ? 'border-red-500/40 bg-red-50 text-red-900 dark:bg-red-950 dark:text-red-100' : 'border-line bg-panel text-fg'
          }`}
        >
          <span className="flex-1 pt-0.5">{t.text}</span>
          <button type="button" onClick={() => dismissToast(t.id)} className="-m-2 rounded-lg p-2 opacity-70 hover:opacity-100" aria-label="Dismiss">
            <Icon name="close" className="size-4" />
          </button>
        </div>
      ))}
    </Floating>
  )
}

// ---------------------------------------------------------------------------
// Confirm: `await confirmAction({...})` resolves true or false.

type ConfirmReq = { title: string; body?: string; action: string; danger?: boolean; resolve: (v: boolean) => void }
let confirmReq: ConfirmReq | null = null
const confirmListeners = new Set<() => void>()

export function confirmAction(o: Omit<ConfirmReq, 'resolve'>): Promise<boolean> {
  return new Promise((resolve) => {
    confirmReq?.resolve(false)
    confirmReq = { ...o, resolve }
    for (const fn of confirmListeners) fn()
  })
}

export function ConfirmHost() {
  const req = useSyncExternalStore(
    (fn) => {
      confirmListeners.add(fn)
      return () => confirmListeners.delete(fn)
    },
    () => confirmReq,
  )
  const [shown, setShown] = useState<ConfirmReq | null>(null)
  useEffect(() => setShown(req), [req])
  const done = (v: boolean) => {
    const r = confirmReq
    confirmReq = null
    for (const fn of confirmListeners) fn()
    r?.resolve(v)
  }
  return (
    <Modal open={!!req} onClose={() => done(false)} label={shown?.title || 'Confirm'} center>
      {shown && (
        <>
          <h2 className="text-lg font-semibold">{shown.title}</h2>
          {shown.body && <p className="mt-2 text-sm text-muted">{shown.body}</p>}
          <div className="mt-5 flex justify-end gap-2">
            <button type="button" data-autofocus onClick={() => done(false)} className="btn-secondary">
              Cancel
            </button>
            <button type="button" onClick={() => done(true)} className={shown.danger ? 'btn-danger' : 'btn-primary'}>
              {shown.action}
            </button>
          </div>
        </>
      )}
    </Modal>
  )
}

// ---------------------------------------------------------------------------
// Image viewer: the full image (signed `url`) with download, prev and next.

type ViewerReq = { files: FileRef[]; index: number }
let viewerReq: ViewerReq | null = null
const viewerListeners = new Set<() => void>()
function setViewer(v: ViewerReq | null) {
  viewerReq = v
  for (const fn of viewerListeners) fn()
}
export function openViewer(files: FileRef[], index: number) {
  setViewer({ files, index })
}

export function ViewerHost() {
  const req = useSyncExternalStore(
    (fn) => {
      viewerListeners.add(fn)
      return () => viewerListeners.delete(fn)
    },
    () => viewerReq,
  )
  const ref = useRef<HTMLDialogElement>(null)
  useEffect(() => {
    const d = ref.current
    if (!d) return
    if (req && !d.open) {
      d.showModal()
      d.querySelector<HTMLElement>('[data-autofocus]')?.focus()
    }
    if (!req && d.open) d.close()
  }, [req])
  const viewing = !!req
  useEffect(() => {
    if (!viewing) return
    const id = opened(async () => (setViewer(null), true))
    return () => closed(id)
  }, [viewing])
  const f = req?.files[req.index]
  const url = safeMediaUrl(f?.url)
  const many = (req?.files.length || 0) > 1
  const go = (delta: number) => req && setViewer({ ...req, index: (req.index + delta + req.files.length) % req.files.length })
  return (
    <dialog
      ref={ref}
      aria-label="Photo viewer"
      onCancel={(e) => {
        e.preventDefault()
        setViewer(null)
      }}
      onKeyDown={(e) => {
        if (e.key === 'ArrowRight') go(1)
        if (e.key === 'ArrowLeft') go(-1)
      }}
      className="m-0 size-full max-h-none max-w-none bg-black/90 p-0 text-white backdrop:bg-black/80"
    >
      {req && f && (
        <div className="flex size-full flex-col">
          <div className="flex items-center gap-2 p-2">
            <span className="min-w-0 flex-1 truncate px-2 text-sm opacity-80">
              {f.name || 'Photo'}
              {many ? ` · ${req.index + 1} of ${req.files.length}` : ''}
            </span>
            {url && (
              <a href={url} download={f.name || true} target="_blank" rel="noopener noreferrer" className="inline-flex size-11 items-center justify-center rounded-full hover:bg-white/10" aria-label="Download">
                <Icon name="download" />
              </a>
            )}
            <button type="button" data-autofocus onClick={() => setViewer(null)} className="inline-flex size-11 items-center justify-center rounded-full hover:bg-white/10" aria-label="Close viewer">
              <Icon name="close" />
            </button>
          </div>
          <div className="relative flex min-h-0 flex-1 items-center justify-center p-2" onClick={(e) => e.target === e.currentTarget && setViewer(null)}>
            {url ? <img src={url} alt={f.name || 'Photo'} className="max-h-full max-w-full object-contain" /> : <p>This file isn’t available.</p>}
            {many && (
              <>
                <button type="button" onClick={() => go(-1)} className="absolute left-2 inline-flex size-11 items-center justify-center rounded-full bg-black/40 hover:bg-black/60" aria-label="Previous photo">
                  <Icon name="back" />
                </button>
                <button type="button" onClick={() => go(1)} className="absolute right-2 inline-flex size-11 rotate-180 items-center justify-center rounded-full bg-black/40 hover:bg-black/60" aria-label="Next photo">
                  <Icon name="back" />
                </button>
              </>
            )}
          </div>
        </div>
      )}
    </dialog>
  )
}
