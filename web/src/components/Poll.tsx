// SPDX-License-Identifier: AGPL-3.0-or-later
//
// Poll.tsx: a poll in the chat, and the dialog that asks one (spec §6.5).
// A tap on a choice votes; the same tap takes it back.

import { useState } from 'react'
import { amOwner, avatarOf, isMe, nameIn, personName, type Entry } from '../lib/store'
import { MAX_OPTIONS, choose, pollRows, readOptions, voters } from '../lib/poll'
import { uuid } from '../lib/text'
import type { Message } from '../lib/types'
import { changeCard, sendCard } from './Cards'
import { Avatar, CloseButton, Icon, Modal, Spinner, confirmAction, errorText, showError } from './ui'

const FACES = 5

export function PollCard({ m, e }: { m: Message; e: Entry }) {
  const p = m.poll!
  const [busy, setBusy] = useState(false)
  const people = voters(p)
  async function run(path: string, body: unknown) {
    setBusy(true)
    try {
      await changeCard(m, path, body)
    } catch (err) {
      showError(err)
    } finally {
      setBusy(false)
    }
  }
  async function close() {
    if (await confirmAction({ title: 'Close this poll?', body: 'Nobody can vote after that. The result stays here.', action: 'Close poll' })) void run('close', {})
  }
  return (
    <div role="group" aria-label={`Poll: ${p.question}`} aria-busy={busy}>
      <p className="text-xs text-muted">{p.closed ? 'Poll · closed' : p.multiple ? 'Poll · choose any' : 'Poll · choose one'}</p>
      <p className="mt-0.5 break-words font-semibold">{p.question}</p>
      <div className="-mx-1.5 mt-2 flex flex-col gap-1.5">
        {pollRows(p, isMe).map((o, i) => {
          const names = o.votes.map((a) => nameIn(e, a)).join(', ')
          return (
            <button
              key={i}
              type="button"
              role={p.multiple ? 'checkbox' : 'radio'}
              aria-checked={o.mine}
              aria-label={`${o.text}, ${o.votes.length === 1 ? '1 vote' : `${o.votes.length} votes`}${names ? `: ${names}` : ''}`}
              title={names || undefined}
              disabled={p.closed || busy}
              onClick={() => run('vote', { options: choose(p, isMe, i) })}
              className={`relative flex min-h-11 w-full items-center gap-2.5 overflow-hidden rounded-xl border px-2.5 py-1.5 text-left transition-colors ${
                o.mine ? 'border-accent' : 'border-line'
              } ${p.closed ? '' : 'hover:border-accent'}`}
            >
              <span aria-hidden="true" className={`absolute inset-y-0 left-0 transition-[width] duration-300 ${o.mine || o.won ? 'bg-accent-soft' : 'bg-raised'}`} style={{ width: `${o.share}%` }} />
              {p.closed ? (
                <Icon name="check" className={`relative size-4 shrink-0 ${o.won ? 'text-accent dark:text-[#8db4ff]' : 'invisible'}`} />
              ) : (
                <span
                  aria-hidden="true"
                  className={`relative flex size-[18px] shrink-0 items-center justify-center border-2 ${p.multiple ? 'rounded-[5px]' : 'rounded-full'} ${o.mine ? 'border-accent bg-accent text-white' : 'border-muted/60 bg-panel'}`}
                >
                  {o.mine && <Icon name="check" className="size-3" />}
                </span>
              )}
              <span className={`relative min-w-0 flex-1 break-words ${o.won ? 'font-semibold' : ''}`}>{o.text}</span>
              {o.votes.length > 0 && (
                <span aria-hidden="true" className="relative flex shrink-0 items-center gap-1.5">
                  <span className="flex -space-x-1.5">
                    {o.votes.slice(0, FACES).map((a) => (
                      <span key={a} className="flex rounded-full ring-2 ring-panel [&>*]:size-5">
                        <Avatar name={isMe(a) ? personName(a) : nameIn(e, a)} seed={a} url={avatarOf(a)} size="xs" />
                      </span>
                    ))}
                  </span>
                  <span className="min-w-3 text-right text-sm tabular-nums text-muted">{o.votes.length}</span>
                </span>
              )}
            </button>
          )
        })}
      </div>
      <p className="mt-2 flex min-h-6 items-center justify-between text-xs text-muted">
        <span>{people === 0 ? 'No votes yet' : people === 1 ? '1 person voted' : `${people} people voted`}</span>
        {!p.closed && (isMe(m.from.addr) || amOwner(e)) && (
          <button type="button" className="-my-2 min-h-9 px-1 font-medium hover:text-fg hover:underline" disabled={busy} onClick={close}>
            Close poll
          </button>
        )}
      </p>
    </div>
  )
}

export function PollDialog({ conv, onClose, onSent }: { conv: string; onClose: () => void; onSent: () => void }) {
  const [question, setQuestion] = useState('')
  const [options, setOptions] = useState(['', ''])
  const [multiple, setMultiple] = useState(false)
  const [busy, setBusy] = useState(false)
  const [error, setError] = useState('')
  const [txn, setTxn] = useState(uuid)
  // Anything typed is another poll; the same one sent again is a retry.
  const edit = (fn: () => void) => {
    fn()
    setError('')
    setTxn(uuid())
  }
  // There is always an empty last line to type the next choice in.
  const setOption = (i: number, v: string) =>
    edit(() =>
      setOptions((l) => {
        const next = l.map((o, at) => (at === i ? v : o))
        if (next[next.length - 1].trim() && next.length < MAX_OPTIONS) next.push('')
        return next
      }),
    )
  async function ask() {
    const r = readOptions(options)
    if (!question.trim()) return setError('Write the question first.')
    if (r.error) return setError(r.error)
    setBusy(true)
    try {
      await sendCard(conv, txn, 'msg.poll', { poll: { question: question.trim(), options: r.options, multiple } })
      onSent()
      onClose()
    } catch (err) {
      setError(errorText(err))
    } finally {
      setBusy(false)
    }
  }
  return (
    <Modal open onClose={onClose} label="New poll">
      <form
        onSubmit={(ev) => {
          ev.preventDefault()
          void ask()
        }}
      >
        <div className="mb-3 flex items-center justify-between">
          <h2 className="text-lg font-semibold">New poll</h2>
          <CloseButton />
        </div>
        <label className="label" htmlFor="poll-q">
          Question
        </label>
        <input id="poll-q" data-autofocus className="field" maxLength={300} value={question} onChange={(ev) => edit(() => setQuestion(ev.target.value))} placeholder="Dinner on Saturday?" autoComplete="off" />
        <fieldset className="mt-4">
          <legend className="label">Choices</legend>
          <div className="flex flex-col gap-2">
            {options.map((o, i) => (
              <input key={i} className="field" maxLength={100} value={o} onChange={(ev) => setOption(i, ev.target.value)} aria-label={`Choice ${i + 1}`} placeholder={i < 2 ? `Choice ${i + 1}` : 'Another choice'} autoComplete="off" />
            ))}
          </div>
        </fieldset>
        <label className="mt-4 flex min-h-11 items-center gap-3 text-sm">
          <input type="checkbox" className="size-5 accent-accent" checked={multiple} onChange={(ev) => edit(() => setMultiple(ev.target.checked))} />
          People can choose more than one
        </label>
        {error && (
          <p role="alert" className="mt-2 text-sm text-red-600 dark:text-red-400">
            {error}
          </p>
        )}
        <div className="mt-4 flex items-center justify-between gap-3">
          <p className="text-xs text-muted">Everyone here sees who chose what.</p>
          <button type="submit" className="btn-primary" disabled={busy}>
            {busy && <Spinner className="size-4" />} Ask
          </button>
        </div>
      </form>
    </Modal>
  )
}
