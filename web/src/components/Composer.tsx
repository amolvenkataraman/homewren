// SPDX-License-Identifier: AGPL-3.0-or-later
//
// Composer.tsx: the message box. A rounded pill that grows with the text,
// an attach button, a send button, a reply/edit banner above it, and a
// "disappearing" toggle that sends persist:false (not saved anywhere).
//
// Enter sends, Shift+Enter adds a line, Escape cancels a reply or edit, and
// ArrowUp in an empty box edits your last message. Typing indicators go out
// while you type (at most every 3 s) and stop after 4 s idle or on send.

import { useEffect, useLayoutEffect, useRef, useState, type ChangeEvent, type ClipboardEvent, type KeyboardEvent } from 'react'
import { editMessage, send } from '../lib/actions'
import { S, changed, nameIn, type Entry } from '../lib/store'
import { sendTyping } from '../lib/sync'
import { fmtBytes, previewText } from '../lib/text'
import type { Message } from '../lib/types'
import { has } from '../lib/features'
import { sendGlyph, sendLabel } from '../lib/marks'
import { Icon, showError, toast } from './ui'
import { NetBadge, RING } from './Marks'
import { entryNetworks } from './Tier'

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
  const canFiles = has(e.info, 'files')
  const ephemeral = ephemeralOn && canEphemeral
  const ta = useRef<HTMLTextAreaElement>(null)
  const fileInput = useRef<HTMLInputElement>(null)
  const textRef = useRef(text)
  textRef.current = text
  const stash = useRef('') // the draft put aside while editing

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
      if (body !== (m.body?.text || '')) editMessage(m, body).catch(showError)
      setMode(null)
      return
    }
    if (!body && !file) return
    send({
      conv,
      text: body,
      replyTo: mode?.kind === 'reply' ? mode.m.id : undefined,
      persist: !ephemeral,
      file: file?.file,
      previewUrl: file?.previewUrl, // the pending row owns it now
    })
    setText('')
    e.draft = ''
    clearFile(false)
    setMode(null)
    stopTyping()
    onSent()
  }

  function onKeyDown(ev: KeyboardEvent<HTMLTextAreaElement>) {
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
    if (ev.target.value.trim() && mode?.kind !== 'edit') noteTyping()
    else stopTyping()
  }

  function onPaste(ev: ClipboardEvent<HTMLTextAreaElement>) {
    const f = ev.clipboardData?.files?.[0]
    if (f && canFiles) {
      ev.preventDefault()
      attach(f)
    }
  }

  function toggleEphemeral() {
    const next = !ephemeral
    if (next && file) return toast('Remove the attachment first: disappearing messages can’t carry files.')
    setEphemeral(next)
    e.ephemeralMode = next
    changed()
    ta.current?.focus()
  }

  const canSend = mode?.kind === 'edit' ? !!text.trim() : !!(text.trim() || file)
  // External chats: "Send over XMPP", with the network's badge on the button (lib/marks.ts).
  const nets = entryNetworks(e)
  const glyph = sendGlyph(e, nets)
  return (
    <div className="shrink-0 px-2 pb-[max(0.5rem,env(safe-area-inset-bottom))] pt-1 sm:px-4 sm:pb-4">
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
            onBlur={stopTyping}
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
