// SPDX-License-Identifier: AGPL-3.0-or-later
//
// Later.tsx: write now, send later (spec §7.1): the dialog that picks a
// time, and the line above the message box with what is waiting in this chat.
// Only its author sees either.

import { useEffect, useState } from 'react'
import { upload } from '../lib/actions'
import { api } from '../lib/api'
import type { Mention } from '../lib/botcmd'
import { mentionsOf } from '../lib/botcmd'
import { fmtWhen, quickTimes, timeError, toInput } from '../lib/later'
import { S, loadLater, useStore, type Entry } from '../lib/store'
import { makeBody, uuid } from '../lib/text'
import type { FileRef, Later } from '../lib/types'
import { CloseButton, Icon, Modal, Spinner, confirmAction, errorText, showError, toast } from './ui'

const enc = encodeURIComponent

export function LaterDialog({
  conv,
  edit,
  draft,
  onClose,
  onDone,
}: {
  conv: string
  /** One that waits already. */
  edit?: Later
  /** What is in the message box. */
  draft?: { text: string; mentions: Mention[]; replyTo?: string; file?: File }
  onClose: () => void
  onDone?: () => void
}) {
  const [now] = useState(() => new Date())
  const quick = quickTimes(now)
  const was = edit?.body?.text || ''
  const [text, setText] = useState(edit ? was : draft?.text || '')
  const [when, setWhen] = useState(() => (edit && +new Date(edit.at) > +now ? toInput(new Date(edit.at)) : edit ? '' : toInput(quick[quick.length > 2 ? 1 : 0].at)))
  const [busy, setBusy] = useState(false)
  const [error, setError] = useState('')
  const [txn, setTxn] = useState(uuid)
  const [sent, setSent] = useState<FileRef | null>(null) // uploaded already, by a try that then failed
  const fileName = draft?.file?.name || edit?.files?.[0]?.name || (edit?.files?.length ? 'File' : '')
  // Anything changed is another message; the same one again is a retry.
  const change = (fn: () => void) => {
    fn()
    setError('')
    setTxn(uuid())
  }

  async function save() {
    const t = text.trim()
    if (!t && !fileName) return setError('Write the message first.')
    const bad = timeError(when, new Date())
    if (bad) return setError(bad)
    const at = new Date(when).toISOString()
    const body = t ? makeBody(t, edit ? mentionsOf(edit.body) : draft?.mentions) : undefined
    setBusy(true)
    try {
      if (edit) await api('PATCH', `/later/${enc(edit.id)}`, { body: { at, ...(t !== was && { body: body || { text: '' } }) } })
      else {
        let file = sent
        if (draft?.file && !file) {
          file = await upload(draft.file)
          setSent(file)
        }
        await api('POST', `/conversations/${enc(conv)}/later`, {
          body: { txn, at, type: file ? 'msg.file' : 'msg.text', body, reply_to: draft?.replyTo, ...(file && { files: [{ id: file.id, name: draft!.file!.name }] }) },
        })
      }
      await loadLater()
      onDone?.()
      onClose()
    } catch (err) {
      setError(errorText(err))
    } finally {
      setBusy(false)
    }
  }

  return (
    <Modal open onClose={onClose} label="Send later">
      <form
        onSubmit={(ev) => {
          ev.preventDefault()
          void save()
        }}
      >
        <div className="mb-3 flex items-center justify-between">
          <h2 className="text-lg font-semibold">Send later</h2>
          <CloseButton />
        </div>
        <label className="label" htmlFor="later-text">
          {fileName ? 'Caption' : 'Message'}
        </label>
        <textarea id="later-text" data-autofocus className="field" rows={3} value={text} onChange={(ev) => change(() => setText(ev.target.value))} />
        {fileName && (
          <p className="mt-2 flex items-center gap-2 text-sm text-muted">
            <Icon name="attach" className="size-4" /> <span className="truncate">{fileName}</span>
          </p>
        )}
        <fieldset className="mt-4">
          <legend className="label">When</legend>
          <div className="mb-2 flex flex-wrap gap-2">
            {quick.map((q) => {
              const on = when === toInput(q.at)
              return (
                <button
                  key={q.label}
                  type="button"
                  aria-pressed={on}
                  onClick={() => change(() => setWhen(toInput(q.at)))}
                  className={`min-h-9 rounded-full border px-3 text-sm ${on ? 'border-accent bg-accent-soft font-medium' : 'border-line hover:bg-raised'}`}
                >
                  {q.label}
                </button>
              )
            })}
          </div>
          <input type="datetime-local" className="field" aria-label="Day and time" value={when} min={toInput(now)} onChange={(ev) => change(() => setWhen(ev.target.value))} />
        </fieldset>
        {error && (
          <p role="alert" className="mt-2 text-sm text-red-600 dark:text-red-400">
            {error}
          </p>
        )}
        <div className="mt-4 flex items-center justify-between gap-3">
          <p className="text-xs text-muted">Your server sends it, also when this device is off.</p>
          <button type="submit" className="btn-primary shrink-0" disabled={busy}>
            {busy && <Spinner className="size-4" />} {edit ? 'Save' : 'Send later'}
          </button>
        </div>
      </form>
    </Modal>
  )
}

/** One quiet line above the message box; it opens to change, send or delete. */
export function LaterLine({ e }: { e: Entry }) {
  useStore()
  const conv = e.info.id
  const list = S.later.filter((l) => l.conv === conv)
  const [open, setOpen] = useState(false)
  const [edit, setEdit] = useState<Later | null>(null)
  const none = !list.length
  useEffect(() => {
    if (none) setOpen(false)
  }, [none])
  const now = new Date()
  async function run(l: Later, method: 'PATCH' | 'DELETE', body?: unknown) {
    try {
      await api(method, `/later/${enc(l.id)}`, body ? { body } : undefined)
      if (method === 'DELETE') toast('Deleted. It won’t be sent.', 'info')
    } catch (err) {
      showError(err)
    }
    void loadLater()
  }
  const failed = list.some((l) => l.state === 'failed')
  const text = (l: Later) => l.body?.text || l.files?.[0]?.name || 'File'
  return (
    <>
      {edit && <LaterDialog conv={conv} edit={edit} onClose={() => setEdit(null)} />}
      {!none && (
        <div className="mx-1 mb-1.5 rounded-xl bg-raised text-sm">
          <button type="button" aria-expanded={open} onClick={() => setOpen(!open)} className="flex min-h-10 w-full items-center gap-2 rounded-xl px-3 text-left">
            <Icon name="clock" className={`size-4 shrink-0 ${failed ? 'text-red-600 dark:text-red-400' : 'text-muted'}`} />
            <span className="min-w-0 flex-1 truncate">
              {open ? 'To send later' : failed ? 'A message to send later wasn’t sent' : list.length === 1 ? `Sends ${fmtWhen(list[0].at, now)} · ${text(list[0])}` : `${list.length} messages to send later, next ${fmtWhen(list[0].at, now)}`}
            </span>
            <Icon name="chevronDown" className={`size-4 shrink-0 text-muted transition-transform ${open ? '' : 'rotate-180'}`} />
          </button>
          {open && (
            <ul className="max-h-[40vh] overflow-y-auto pb-1.5">
              {list.map((l) => (
                <li key={l.id} className="border-t border-line px-3 py-2">
                  <p className={`text-xs ${l.state === 'failed' ? 'text-red-600 dark:text-red-400' : 'text-muted'}`}>
                    {l.state === 'failed' ? `Not sent: ${l.error}` : l.state === 'sending' ? 'Sending…' : l.error ? `Waiting. ${l.error}` : `Sends ${fmtWhen(l.at, now)}`}
                  </p>
                  <p className="mt-0.5 line-clamp-3 whitespace-pre-line break-words">{text(l)}</p>
                  {l.state !== 'sending' && (
                    <p className="-mb-1 -ml-2 mt-0.5 flex text-[13px] font-medium text-muted [&>button]:min-h-9 [&>button]:px-2 [&>button:hover]:text-fg [&>button:hover]:underline">
                      <button type="button" onClick={() => setEdit(l)}>
                        Change
                      </button>
                      <button type="button" onClick={() => void run(l, 'PATCH', { at: new Date().toISOString() })}>
                        Send now
                      </button>
                      <button
                        type="button"
                        onClick={async () => {
                          if (await confirmAction({ title: 'Delete this message?', body: 'It won’t be sent.', action: 'Delete', danger: true })) void run(l, 'DELETE')
                        }}
                      >
                        Delete
                      </button>
                    </p>
                  )}
                </li>
              ))}
            </ul>
          )}
        </div>
      )}
    </>
  )
}
