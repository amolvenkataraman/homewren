// SPDX-License-Identifier: AGPL-3.0-or-later
//
// Composer.tsx: the message box. A rounded pill that grows with the text,
// an attach button, a send button, a reply/edit banner above it, and a
// "disappearing" toggle that sends persist:false (not saved anywhere).
//
// Enter sends, Shift+Enter adds a line, Escape cancels a reply or edit, and
// ArrowUp in an empty box edits your last message. `/` lists the bots'
// commands and `@` the people here (lib/botcmd.ts). Typing indicators go out
// while you type (at most every 3 s) and stop after 4 s idle or on send.

import { useEffect, useId, useLayoutEffect, useRef, useState, type ChangeEvent, type ClipboardEvent, type KeyboardEvent } from 'react'
import { editMessage, send } from '../lib/actions'
import { S, changed, nameIn, others, type Entry } from '../lib/store'
import { sendTyping } from '../lib/sync'
import { fmtBytes, previewText } from '../lib/text'
import type { Message } from '../lib/types'
import { has } from '../lib/features'
import { sendGlyph, sendLabel } from '../lib/marks'
import { filesStop } from '../lib/children'
import { limitStops } from '../lib/limits'
import { Icon, showError, toast } from './ui'
import { NetBadge, RING } from './Marks'
import { entryNetworks } from './Tier'
import { ListDialog } from './List'
import AddMenu, { type AddItem } from './AddMenu'
import { CommandForm, InteractionLines, Suggestions, type Suggestion } from './BotTools'
import { PollDialog } from './Poll'
import { matchCommands, matchPeople, mentionsOf, typingAt, type BotCommand, type Mention } from '../lib/botcmd'
import { commandsIn, runCommand } from '../lib/interactions'
import { LaterDialog, LaterLine } from './Later'

export type ComposerMode = { kind: 'reply' | 'edit'; m: Message } | null

export default function Composer({
  e,
  mode,
  setMode,
  focusTick,
  onSent,
  onEditLast,
}: {
  e: Entry
  mode: ComposerMode
  setMode: (m: ComposerMode) => void
  focusTick: number
  onSent: () => void
  onEditLast: () => void
}) {
  const conv = e.info.id
  const [text, setText] = useState(e.draft)
  const [file, setFile] = useState<{ file: File; previewUrl?: string } | null>(null)
  const [ephemeralOn, setEphemeral] = useState(e.ephemeralMode)
  // Features every party supports (lib/features.ts): no toggle or attach button otherwise.
  const canEphemeral = has(e.info, 'ephemeral')
  const rest = others(e)
  const canFiles = has(e.info, 'files') && !filesStop(S.child, rest) && !limitStops(S.me?.limits?.files, rest)
  const ephemeral = ephemeralOn && canEphemeral
  const ta = useRef<HTMLTextAreaElement>(null)
  const fileInput = useRef<HTMLInputElement>(null)
  const textRef = useRef(text)
  textRef.current = text
  const stash = useRef('') // the draft put aside while editing

  // ---- commands and mentions ----
  const menuId = useId()
  const [caret, setCaret] = useState(0)
  const [cmds, setCmds] = useState<BotCommand[]>([])
  const [cmd, setCmd] = useState<BotCommand | null>(null)
  const [at, setAt] = useState(0)
  const [shut, setShut] = useState('') // Escape closed the menu for this text
  const mentions = useRef<Mention[]>([])
  const asked = mode?.kind === 'edit' || text === shut ? null : typingAt(text, caret)
  const wantCommands = asked?.kind === 'command'
  useEffect(() => {
    if (!wantCommands) return
    let live = true
    commandsIn(conv).then((l) => live && setCmds(l), () => {})
    return () => {
      live = false
    }
  }, [wantCommands, conv])
  const menu: Suggestion[] = !asked
    ? []
    : asked.kind === 'command'
      ? matchCommands(cmds, asked.q).map((c) => ({ key: `${c.bot}/${c.name}`, command: c }))
      : matchPeople(others(e), asked.q).map((m) => ({ key: m.addr, member: m }))
  const sel = Math.min(at, menu.length - 1)

  function pick(s: Suggestion) {
    setAt(0)
    if (s.command) {
      setText('')
      if (s.command.options?.length) setCmd(s.command)
      else runCommand(conv, s.command, {}).catch(showError)
      return
    }
    if (asked?.kind !== 'mention') return
    const name = nameIn(e, s.member!.addr)
    mentions.current = [...mentions.current, { name, addr: s.member!.addr }]
    const next = `${text.slice(0, asked.from)}@${name} `
    setText(next + text.slice(caret).replace(/^ /, ''))
    setCaret(next.length)
    putCaret.current = next.length
  }
  // At once with the new text: a fast typist's next letter mustn't land at the end of the box.
  const putCaret = useRef(-1)
  useLayoutEffect(() => {
    if (putCaret.current < 0) return
    ta.current?.setSelectionRange(putCaret.current, putCaret.current)
    putCaret.current = -1
  }, [text])

  // Keep the draft when switching conversations (not the text being edited).
  const editingRef = useRef(false)
  editingRef.current = mode?.kind === 'edit'
  useEffect(
    () => () => {
      e.draft = editingRef.current ? stash.current : textRef.current
    },
    [e],
  )

  // Grow with the text, up to a limit.
  useLayoutEffect(() => {
    const el = ta.current
    if (!el) return
    el.style.height = 'auto'
    el.style.height = `${Math.min(el.scrollHeight, 180)}px`
  }, [text])

  // Entering edit mode loads the message text; leaving restores the draft.
  const editingId = mode?.kind === 'edit' ? mode.m.id : null
  const prevEditing = useRef<string | null>(null)
  useEffect(() => {
    if (editingId && prevEditing.current !== editingId) {
      if (!prevEditing.current) stash.current = textRef.current
      setText(mode!.m.body?.text || '')
    } else if (!editingId && prevEditing.current) {
      setText(stash.current)
      stash.current = ''
    }
    prevEditing.current = editingId
  }, [editingId, mode])

  useEffect(() => {
    if (focusTick) ta.current?.focus()
  }, [focusTick])

  // ---- typing indicators ----
  const typing = useRef({ on: false, sentAt: 0, idle: undefined as ReturnType<typeof setTimeout> | undefined })
  const stopTyping = () => {
    const t = typing.current
    clearTimeout(t.idle)
    if (t.on) sendTyping(conv, false)
    t.on = false
  }
  const noteTyping = () => {
    const t = typing.current
    const now = Date.now()
    if (!t.on || now - t.sentAt > 3000) {
      sendTyping(conv, true)
      t.on = true
      t.sentAt = now
    }
    clearTimeout(t.idle)
    t.idle = setTimeout(stopTyping, 4000)
  }
  useEffect(() => () => stopTyping(), []) // eslint-disable-line react-hooks/exhaustive-deps

  // ---- attachments ----
  function attach(f: File | undefined | null) {
    if (!f || !canFiles) return
    if (ephemeral) return toast('Disappearing messages can’t carry files.')
    const limit = S.disc?.limits?.upload_bytes
    if (limit && f.size > limit) return toast(`That file is too big (limit ${fmtBytes(limit)}).`)
    if (file?.previewUrl) URL.revokeObjectURL(file.previewUrl)
    setFile({ file: f, previewUrl: f.type.startsWith('image/') ? URL.createObjectURL(f) : undefined })
    ta.current?.focus()
  }
  function clearFile(revoke: boolean) {
    if (revoke && file?.previewUrl) URL.revokeObjectURL(file.previewUrl)
    setFile(null)
    if (fileInput.current) fileInput.current.value = ''
  }

  // ---- send ----
  function submit() {
    const body = text.trim()
    if (mode?.kind === 'edit') {
      if (!body) return toast('A message can’t be empty. Delete it instead.')
      const m = mode.m
      if (body !== (m.body?.text || '')) editMessage(m, body, mentionsOf(m.body)).catch(showError)
      setMode(null)
      return
    }
    if (!body && !file) return
    send({
      conv,
      text: body,
      mentions: mentions.current,
      replyTo: mode?.kind === 'reply' ? mode.m.id : undefined,
      persist: !ephemeral,
      file: file?.file,
      previewUrl: file?.previewUrl, // the pending row owns it now
    })
    clearFile(false)
    emptied()
    onSent()
  }
  function emptied() {
    setText('')
    mentions.current = []
    e.draft = ''
    setMode(null)
    stopTyping()
  }

  function onKeyDown(ev: KeyboardEvent<HTMLTextAreaElement>) {
    if (menu.length && !ev.nativeEvent.isComposing) {
      const step = ev.key === 'ArrowDown' ? 1 : ev.key === 'ArrowUp' ? -1 : 0
      if (step) {
        ev.preventDefault()
        return setAt((sel + step + menu.length) % menu.length)
      }
      if ((ev.key === 'Enter' && !ev.shiftKey) || ev.key === 'Tab') {
        ev.preventDefault()
        return pick(menu[sel])
      }
      if (ev.key === 'Escape') {
        ev.preventDefault()
        return setShut(text)
      }
    }
    if ((ev.ctrlKey || ev.metaKey) && ev.key.toLowerCase() === 'v' && canFiles && (window as unknown as { __TAURI_INTERNALS__?: unknown }).__TAURI_INTERNALS__) {
      tryAsyncClipboardImage()
    }
    if (ev.key === 'Enter' && ev.shiftKey && !text.trim() && !ev.nativeEvent.isComposing) {
      ev.preventDefault()
      return
    }
    if (ev.key === 'Enter' && !ev.shiftKey && !ev.nativeEvent.isComposing) {
      ev.preventDefault()
      submit()
    } else if (ev.key === 'Escape' && mode) {
      ev.preventDefault()
      setMode(null)
    } else if (ev.key === 'ArrowUp' && !text && !mode && !file) {
      ev.preventDefault()
      onEditLast()
    }
  }

  function onChange(ev: ChangeEvent<HTMLTextAreaElement>) {
    setText(ev.target.value)
    setCaret(ev.target.selectionStart)
    setAt(0)
    setShut('')
    if (ev.target.value.trim() && mode?.kind !== 'edit') noteTyping()
    else stopTyping()
  }

  function attachPastedFile(raw: File) {
    let f = raw
    if (!f.name && f.type) {
      const ext = f.type.split('/')[1]?.split(';')[0]?.replace(/[^a-z0-9]/gi, '') || 'bin'
      f = new File([f], `pasted.${ext}`, { type: f.type })
    }
    attachRef.current(f)
  }

  function fileFromDataTransfer(cd: DataTransfer | null | undefined): File | null {
    if (!cd) return null
    if (cd.files?.length) return cd.files[0]
    if (cd.items) {
      for (const item of Array.from(cd.items)) {
        if (item.kind === 'file') {
          const f = item.getAsFile()
          if (f) return f
        }
      }
    }
    // Some Linux apps / WebKitGTK put copied images in text/html as data:image/... URIs.
    const html = cd.getData?.('text/html') || ''
    const m = /<img[^>]+src=["'](data:image\/([a-z0-9+.-]+);base64,([^"']+))["']/i.exec(html)
    if (m) {
      try {
        const mime = `image/${m[2].toLowerCase()}`
        const bin = atob(m[3])
        const bytes = new Uint8Array(bin.length)
        for (let i = 0; i < bin.length; i++) bytes[i] = bin.charCodeAt(i)
        const ext = m[2].replace(/[^a-z0-9]/gi, '') || 'png'
        return new File([bytes], `pasted.${ext}`, { type: mime })
      } catch {
        // Ignore malformed data URI.
      }
    }
    return null
  }

  function tryAsyncClipboardImage() {
    // 1. Inside Tauri desktop: read directly from OS clipboard (fixes WebKitGTK on Linux).
    const tauriInvoke = (window as unknown as { __TAURI_INTERNALS__?: { invoke?: (cmd: string) => Promise<{ width: number; height: number; rgba: number[] } | null> } })
      .__TAURI_INTERNALS__?.invoke
    if (tauriInvoke) {
      void tauriInvoke('read_clipboard_image')
        .then((img) => {
          if (!img || !img.width || !img.height || !img.rgba?.length) return
          const canvas = document.createElement('canvas')
          canvas.width = img.width
          canvas.height = img.height
          const ctx = canvas.getContext('2d')
          if (!ctx) return
          const data = new ImageData(new Uint8ClampedArray(img.rgba), img.width, img.height)
          ctx.putImageData(data, 0, 0)
          canvas.toBlob((blob) => {
            if (blob) attachPastedFile(new File([blob], 'pasted.png', { type: 'image/png' }))
          }, 'image/png')
        })
        .catch(() => {})
      return
    }
    // 2. Standard browser Async Clipboard API fallback.
    if (!navigator.clipboard?.read) return
    void navigator.clipboard
      .read()
      .then(async (items) => {
        for (const item of items) {
          const imgType = item.types.find((t) => t.startsWith('image/'))
          if (!imgType) continue
          const blob = await item.getType(imgType)
          const ext = imgType.split('/')[1]?.split(';')[0]?.replace(/[^a-z0-9]/gi, '') || 'png'
          attachPastedFile(new File([blob], `pasted.${ext}`, { type: imgType }))
          return
        }
      })
      .catch(() => {})
  }

  function onPaste(ev: ClipboardEvent<HTMLTextAreaElement>) {
    if (!canFiles) return
    const f = fileFromDataTransfer(ev.clipboardData)
    if (f) {
      ev.preventDefault()
      attachPastedFile(f)
      return
    }
    // WebKitGTK (Tauri on Linux) often leaves clipboardData empty for copied images.
    if (!ev.clipboardData?.getData('text/plain')) {
      tryAsyncClipboardImage()
    }
  }

  // Files dropped or pasted anywhere on the open chat are attached (App.tsx keeps the browser from opening them).
  const [dropping, setDropping] = useState(false)
  const attachRef = useRef(attach)
  attachRef.current = attach
  useEffect(() => {
    if (!canFiles) return
    const files = (ev: DragEvent) => !!ev.dataTransfer?.types.includes('Files') && !document.querySelector('dialog[open]')
    const over = (ev: DragEvent) => files(ev) && setDropping(true)
    const leave = (ev: DragEvent) => !ev.relatedTarget && setDropping(false)
    const drop = (ev: DragEvent) => {
      setDropping(false)
      if (!files(ev)) return
      ev.preventDefault()
      if (ev.dataTransfer!.files.length > 1) toast('One file at a time: the first one was attached.', 'info')
      attachRef.current(ev.dataTransfer!.files[0])
    }
    const onWinPaste = (ev: globalThis.ClipboardEvent) => {
      if (document.querySelector('dialog[open]')) return
      const target = ev.target as HTMLElement | null
      if (target && (target.tagName === 'TEXTAREA' || target.tagName === 'INPUT' || target.isContentEditable)) return
      const f = fileFromDataTransfer(ev.clipboardData)
      if (f) {
        ev.preventDefault()
        attachPastedFile(f)
      } else if (!ev.clipboardData?.getData('text/plain')) {
        tryAsyncClipboardImage()
      }
    }
    window.addEventListener('dragover', over)
    window.addEventListener('dragleave', leave)
    window.addEventListener('drop', drop)
    window.addEventListener('paste', onWinPaste)
    return () => {
      window.removeEventListener('dragover', over)
      window.removeEventListener('dragleave', leave)
      window.removeEventListener('drop', drop)
      window.removeEventListener('paste', onWinPaste)
    }
  }, [canFiles])

  function toggleEphemeral() {
    const next = !ephemeral
    if (next && file) return toast('Remove the attachment first: disappearing messages can’t carry files.')
    setEphemeral(next)
    e.ephemeralMode = next
    changed()
    ta.current?.focus()
  }

  // ---- the "+" menu ----
  const adds: AddItem[] = []
  if (has(e.info, 'lists')) adds.push({ icon: 'list', label: 'List', dialog: (close) => <ListDialog conv={conv} onClose={close} onSent={onSent} /> })
  const [adding, setAdding] = useState('') // the label of the one that is open
  if (has(e.info, 'polls')) adds.push({ icon: 'poll', label: 'Poll', dialog: (close) => <PollDialog conv={conv} onClose={close} onSent={onSent} /> })

  if (has(e.info, 'later'))
    adds.push({
      icon: 'clock',
      label: 'Send later',
      dialog: (close) => (
        <LaterDialog
          conv={conv}
          draft={{ text: text.trim(), mentions: mentions.current, replyTo: mode?.kind === 'reply' ? mode.m.id : undefined, file: file?.file }}
          onClose={close}
          onDone={() => {
            clearFile(true)
            emptied()
          }}
        />
      ),
    })

  const canSend = mode?.kind === 'edit' ? !!text.trim() : !!(text.trim() || file)
  // External chats: "Send over XMPP", with the network's badge on the button (lib/marks.ts).
  const nets = entryNetworks(e)
  const glyph = sendGlyph(e, nets)
  return (
    <div className="relative shrink-0 px-2 pb-[max(0.5rem,env(safe-area-inset-bottom))] pt-1 sm:px-4 sm:pb-4">
      {menu.length > 0 && <Suggestions e={e} list={menu} at={sel} onPick={pick} id={menuId} />}
      {dropping && (
        <div className="mx-1 mb-1.5 flex min-h-14 items-center justify-center gap-2 rounded-xl border-2 border-dashed border-accent bg-accent-soft text-sm font-medium" aria-hidden="true">
          <Icon name="attach" className="size-4" /> Drop to attach
        </div>
      )}
      <InteractionLines e={e} />
      {cmd && (
        <CommandForm
          key={cmd.bot + cmd.name}
          e={e}
          cmd={cmd}
          onClose={() => {
            setCmd(null)
            ta.current?.focus()
          }}
        />
      )}
      <LaterLine e={e} />
      {adds.find((a) => a.label === adding)?.dialog(() => setAdding(''))}
      {mode && (
        <div className="mx-1 mb-1.5 flex items-center gap-2 rounded-xl bg-raised py-1 pl-3 pr-1 text-sm motion-safe:animate-[rise_140ms_ease-out]">
          <Icon name={mode.kind === 'reply' ? 'reply' : 'edit'} className="size-4 shrink-0 text-muted" />
          <span className="min-w-0 flex-1">
            <span className="block text-xs font-semibold">{mode.kind === 'reply' ? `Replying to ${nameIn(e, mode.m.from.addr)}` : 'Editing message'}</span>
            <span className="block truncate text-muted">{previewText(mode.m)}</span>
          </span>
          <button type="button" className="icon-btn size-10" onClick={() => setMode(null)} aria-label={mode.kind === 'reply' ? 'Cancel reply' : 'Cancel edit'}>
            <Icon name="close" className="size-4" />
          </button>
        </div>
      )}
      {file && (
        <div className="mx-1 mb-1.5 flex items-center gap-3 rounded-xl bg-raised p-1.5 pr-1 text-sm">
          {file.previewUrl ? (
            <img src={file.previewUrl} alt="" className="size-12 rounded-lg object-cover" />
          ) : (
            <span className="flex size-12 items-center justify-center rounded-lg bg-panel">
              <Icon name="file" />
            </span>
          )}
          <span className="min-w-0 flex-1">
            <span className="block truncate font-medium">{file.file.name}</span>
            <span className="block text-xs text-muted">{fmtBytes(file.file.size)} · add a caption below if you like</span>
          </span>
          <button type="button" className="icon-btn size-10" onClick={() => clearFile(true)} aria-label="Remove attachment">
            <Icon name="close" className="size-4" />
          </button>
        </div>
      )}
      <form
        className="flex items-end gap-1.5"
        onSubmit={(ev) => {
          ev.preventDefault()
          submit()
        }}
      >
        {canFiles ? (
          <>
            <button
              type="button"
              className="icon-btn"
              onClick={() => fileInput.current?.click()}
              disabled={ephemeral || mode?.kind === 'edit'}
              aria-label="Attach a photo or file"
              title={ephemeral ? 'Disappearing messages can’t carry files' : 'Attach a photo or file'}
            >
              <Icon name="attach" />
            </button>
            <input ref={fileInput} type="file" className="hidden" onChange={(ev) => attach(ev.target.files?.[0])} tabIndex={-1} aria-hidden="true" />
          </>
        ) : null}
        <AddMenu items={adds} disabled={ephemeral || mode?.kind === 'edit'} onPick={setAdding} />
        <div
          className={`flex min-h-11 min-w-0 flex-1 items-end rounded-[22px] border bg-panel transition-colors focus-within:border-accent ${
            ephemeral ? 'border-2 border-dashed border-accent' : 'border-line'
          }`}
        >
          <textarea
            ref={ta}
            rows={1}
            value={text}
            onChange={onChange}
            onKeyDown={onKeyDown}
            onPaste={onPaste}
            onSelect={(ev) => setCaret(ev.currentTarget.selectionStart)}
            onBlur={() => {
              stopTyping()
              setShut(text)
            }}
            aria-controls={menu.length ? menuId : undefined}
            aria-autocomplete="list"
            aria-activedescendant={menu.length ? `${menuId}-${sel}` : undefined}
            placeholder={mode?.kind === 'edit' ? 'Edit message' : ephemeral ? 'Disappearing message (not saved)' : file ? 'Add a caption' : 'Message'}
            aria-label="Message"
            className={`max-h-[180px] min-h-11 flex-1 resize-none bg-transparent py-2.5 pl-4 ${canEphemeral ? '' : 'pr-4'} leading-6 text-fg placeholder:text-muted focus:outline-none`}
          />
          {canEphemeral && (
            <button
              type="button"
              onClick={toggleEphemeral}
              aria-pressed={ephemeral}
              aria-label="Disappearing message"
              title={ephemeral ? 'Disappearing: on (not saved anywhere)' : 'Disappearing: off'}
              disabled={mode?.kind === 'edit'}
              className={`m-0.5 inline-flex size-10 shrink-0 items-center justify-center rounded-full transition-colors disabled:opacity-40 ${
                ephemeral ? 'bg-accent text-white' : 'text-muted hover:bg-raised hover:text-fg'
              }`}
            >
              <Icon name="timer" className="size-[18px]" />
            </button>
          )}
        </div>
        <button
          type="submit"
          disabled={!canSend}
          aria-label={mode?.kind === 'edit' ? 'Save edit' : sendLabel(e, nets)}
          className="relative inline-flex size-11 shrink-0 items-center justify-center rounded-full bg-accent text-white transition-[background-color,transform] hover:bg-accent-hover active:scale-95 disabled:bg-raised disabled:text-muted"
        >
          <Icon name={mode?.kind === 'edit' ? 'check' : 'send'} />
          {glyph && <NetBadge mark={{ kind: 'glyph', glyph }} size="send" ring={RING.bg} />}
        </button>
      </form>
    </div>
  )
}
