// SPDX-License-Identifier: AGPL-3.0-or-later
//
// List.tsx: a shared list in the chat, and the dialog that starts one (spec
// §6.5). Every change names one item, so people editing at once don't undo
// each other; it shows at once and is taken back if the server refuses it.

import { useState } from 'react'
import { shownItems, toItems, type ItemChange } from '../lib/list'
import { uuid } from '../lib/text'
import type { Message } from '../lib/types'
import { changeCard, sendCard } from './Cards'
import { CloseButton, Icon, Modal, Spinner, errorText, showError } from './ui'

export function ListCard({ m }: { m: Message }) {
  const l = m.list!
  const [mine, setMine] = useState<ReadonlyMap<string, ItemChange>>(new Map())
  const [adding, setAdding] = useState('')
  const [editing, setEditing] = useState(false)
  const items = shownItems(l.items, mine)
  const ticked = items.filter((i) => i.done)

  /** Show the changes, send them, and leave the rest to the server's answer. */
  async function change(changes: [string, ItemChange][], send: () => Promise<void>): Promise<boolean> {
    setMine((o) => new Map([...o, ...changes]))
    try {
      await send()
      return true
    } catch (err) {
      showError(err)
      return false
    } finally {
      // Only what is still ours: a later change to the same item has its own.
      setMine((o) => new Map([...o].filter(([id, c]) => !changes.some(([i, x]) => i === id && x === c))))
    }
  }
  const put = (id: string, c: ItemChange) => change([[id, c]], () => changeCard(m, 'items', { item: id, ...c }))
  const remove = (ids: string[], done: boolean) =>
    change(
      ids.map((id) => [id, { gone: true }]),
      () => changeCard(m, 'items/remove', { items: ids, done }),
    )
  async function add(text: string) {
    setAdding('')
    // One after the other: the list keeps the order they were typed in.
    for (const t of toItems(text)) if (!(await put(uuid(), { text: t }))) setAdding((now) => now || t)
  }

  return (
    <div role="group" aria-label={`List: ${l.title}`}>
      <div className="flex min-h-6 items-baseline justify-between gap-3">
        <p className="min-w-0 break-words font-semibold">{l.title}</p>
        {items.length > 0 && (
          <button type="button" aria-pressed={editing} className="-my-2 min-h-9 shrink-0 px-1 text-xs font-medium text-muted hover:text-fg hover:underline" onClick={() => setEditing(!editing)}>
            {editing ? 'Done' : 'Edit'}
          </button>
        )}
      </div>
      <ul className="-mx-2 mt-1">
        {items.map((i) => (
          <li key={i.id}>
            {editing ? (
              <div className="flex items-center gap-1 py-0.5 pl-2">
                <input
                  className="min-h-9 min-w-0 flex-1 rounded-lg border border-line bg-bg px-2.5 text-[15px]"
                  aria-label={`Change ${i.text}`}
                  defaultValue={i.text}
                  maxLength={200}
                  onFocus={(ev) => (ev.target.dataset.was = ev.target.value)}
                  onBlur={(ev) => {
                    // Only what I changed: someone else may have reworded it meanwhile.
                    const text = ev.target.value.trim()
                    if (text && text !== ev.target.dataset.was) void put(i.id, { text })
                    else ev.target.value = i.text
                  }}
                  onKeyDown={(ev) => ev.key === 'Enter' && ev.currentTarget.blur()}
                />
                <button type="button" className="flex size-9 shrink-0 items-center justify-center rounded-full text-muted hover:bg-raised hover:text-fg" aria-label={`Remove ${i.text}`} onClick={() => remove([i.id], false)}>
                  <Icon name="close" className="size-4" />
                </button>
              </div>
            ) : (
              <label className="flex min-h-9 cursor-pointer items-center gap-2.5 rounded-lg px-2 py-1 hover:bg-raised">
                <input type="checkbox" className="size-[18px] shrink-0 accent-accent" checked={i.done} onChange={(ev) => put(i.id, { done: ev.target.checked })} />
                <span className={`min-w-0 break-words ${i.done ? 'text-muted line-through' : ''}`}>{i.text}</span>
              </label>
            )}
          </li>
        ))}
      </ul>
      <form
        className="-mx-2 flex items-center gap-2.5 px-2"
        onSubmit={(ev) => {
          ev.preventDefault()
          void add(adding)
        }}
      >
        <Icon name="plus" className="size-[18px] shrink-0 text-muted" />
        <input
          className="min-h-9 min-w-0 flex-1 bg-transparent text-[15px] placeholder:text-muted focus:outline-none"
          value={adding}
          maxLength={200}
          onChange={(ev) => setAdding(ev.target.value)}
          onPaste={(ev) => {
            const text = ev.clipboardData.getData('text')
            if (adding || toItems(text).length < 2) return
            ev.preventDefault()
            void add(text)
          }}
          aria-label={`Add to ${l.title}`}
          placeholder="Add an item"
          autoComplete="off"
          enterKeyHint="done"
        />
        {ticked.length > 0 && !adding && (
          <button type="button" className="min-h-9 shrink-0 px-1 text-xs font-medium text-muted hover:text-fg hover:underline" onClick={() => remove(ticked.map((i) => i.id), true)}>
            Clear ticked
          </button>
        )}
      </form>
    </div>
  )
}

export function ListDialog({ conv, onClose, onSent }: { conv: string; onClose: () => void; onSent: () => void }) {
  const [title, setTitle] = useState('')
  const [items, setItems] = useState('')
  const [busy, setBusy] = useState(false)
  const [error, setError] = useState('')
  const [txn, setTxn] = useState(uuid)
  // Anything typed is another list; the same one sent again is a retry.
  const edit = (fn: () => void) => {
    fn()
    setError('')
    setTxn(uuid())
  }
  async function send() {
    if (!title.trim()) return setError('Give the list a name first.')
    setBusy(true)
    try {
      await sendCard(conv, txn, 'msg.list', { list: { title: title.trim(), items: toItems(items) } })
      onSent()
      onClose()
    } catch (err) {
      setError(errorText(err))
    } finally {
      setBusy(false)
    }
  }
  return (
    <Modal open onClose={onClose} label="New list">
      <form
        onSubmit={(ev) => {
          ev.preventDefault()
          void send()
        }}
      >
        <div className="mb-3 flex items-center justify-between">
          <h2 className="text-lg font-semibold">New list</h2>
          <CloseButton />
        </div>
        <label className="label" htmlFor="list-title">
          Name
        </label>
        <input id="list-title" data-autofocus className="field" maxLength={100} value={title} onChange={(ev) => edit(() => setTitle(ev.target.value))} placeholder="Shopping" autoComplete="off" />
        <label className="label mt-4" htmlFor="list-items">
          Items, one per line
        </label>
        <textarea id="list-items" className="field" rows={5} value={items} onChange={(ev) => edit(() => setItems(ev.target.value))} placeholder={'Milk\nEggs'} />
        {error && (
          <p role="alert" className="mt-2 text-sm text-red-600 dark:text-red-400">
            {error}
          </p>
        )}
        <div className="mt-4 flex items-center justify-between gap-3">
          <p className="text-xs text-muted">Everyone here can add to it and tick things off.</p>
          <button type="submit" className="btn-primary" disabled={busy}>
            {busy && <Spinner className="size-4" />} Send
          </button>
        </div>
      </form>
    </Modal>
  )
}
