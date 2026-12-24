// SPDX-License-Identifier: AGPL-3.0-or-later
//
// NewConversation.tsx: a direct chat with one person, or a group.

import { useEffect, useState } from 'react'
import { createConversation } from '../lib/actions'
import { S, openSettings, sameAddr } from '../lib/store'
import type { User } from '../lib/types'
import { CloseButton, Icon, Modal, Spinner } from './ui'
import PeoplePicker from './PeoplePicker'
import { confirmAgentAdd } from './Agents'

export default function NewConversation({ open, onClose, onCreated }: { open: boolean; onClose: () => void; onCreated: (id: string) => void }) {
  const [type, setType] = useState<'direct' | 'group'>('direct')
  const [picked, setPicked] = useState<User[]>([])
  const [title, setTitle] = useState('')
  const [busy, setBusy] = useState(false)
  const [error, setError] = useState('')
  // `net/…` typed: the bridge row opens the chat itself.
  const [viaBridge, setViaBridge] = useState(false)

  useEffect(() => {
    if (open) {
      setType('direct')
      setPicked([])
      setTitle('')
      setError('')
    }
  }, [open])

  const limit = S.disc?.limits?.group_size
  async function pick(u: User) {
    setError('')
    // Adding a bot or someone from another network: say what it means first.
    const adding = !picked.some((x) => sameAddr(x.addr, u.addr))
    if (adding && !(await confirmAgentAdd(u))) return
    if (type === 'direct') {
      setPicked((p) => (p.length === 1 && sameAddr(p[0].addr, u.addr) ? [] : [u]))
      return
    }
    setPicked((p) => (p.some((x) => sameAddr(x.addr, u.addr)) ? p.filter((x) => !sameAddr(x.addr, u.addr)) : [...p, u]))
  }

  async function create() {
    setBusy(true)
    setError('')
    try {
      const e = await createConversation(
        type,
        picked.map((u) => u.addr),
        title,
      )
      if (e) onCreated(e.info.id)
    } catch (err) {
      setError((err as Error).message)
    } finally {
      setBusy(false)
    }
  }

  const ready = type === 'direct' ? picked.length === 1 : picked.length >= 1
  return (
    <Modal open={open} onClose={onClose} label="New conversation">
      <div className="flex items-center justify-between">
        <h2 className="text-lg font-semibold">New conversation</h2>
        <CloseButton />
      </div>

      <div role="radiogroup" aria-label="Kind of conversation" className="mt-4 grid grid-cols-2 gap-1 rounded-xl bg-raised p-1">
        {(['direct', 'group'] as const).map((t) => (
          <button
            key={t}
            type="button"
            role="radio"
            aria-checked={type === t}
            tabIndex={type === t ? 0 : -1}
            onKeyDown={(e) => {
              if (!e.key.startsWith('Arrow')) return
              e.preventDefault()
              const other = e.currentTarget.nextElementSibling || e.currentTarget.previousElementSibling
              ;(other as HTMLElement).click()
              ;(other as HTMLElement).focus()
            }}
            onClick={() => {
              setType(t)
              if (t === 'direct') setPicked((p) => p.slice(0, 1))
            }}
            className={`min-h-10 rounded-lg text-sm font-medium transition-colors ${type === t ? 'bg-panel text-fg shadow-sm' : 'text-muted hover:text-fg'}`}
          >
            {t === 'direct' ? 'Direct message' : 'Group'}
          </button>
        ))}
      </div>

      {type === 'group' && (
        <div className="mt-4">
          <label htmlFor="group-title" className="label">
            Group name
          </label>
          <input id="group-title" className="field" value={title} onChange={(e) => setTitle(e.target.value)} placeholder="Family" maxLength={200} />
        </div>
      )}

      {type === 'group' && picked.length > 0 && (
        <ul className="mt-4 flex flex-wrap gap-1.5" aria-label="Chosen people">
          {picked.map((u) => (
            <li key={u.id}>
              <button
                type="button"
                onClick={() => pick(u)}
                className="inline-flex min-h-9 items-center gap-1 rounded-full bg-accent-soft py-1 pl-3 pr-2 text-sm"
                aria-label={`Remove ${u.display_name || u.addr}`}
              >
                {u.display_name || u.addr}
                <Icon name="close" className="size-3.5" />
              </button>
            </li>
          ))}
        </ul>
      )}

      <div className="mt-4">
        <PeoplePicker
          selected={picked.map((u) => u.addr)}
          onPick={pick}
          label={type === 'direct' ? 'Who do you want to message?' : 'Add people'}
          autoFocus
          bridged={type === 'direct' ? 'open' : 'group'}
          onOpened={onCreated}
          onBridgedMode={setViaBridge}
          onSettings={() => {
            onClose()
            openSettings('bridges')
          }}
        />
      </div>
      {type === 'group' && limit && <p className="mt-2 text-xs text-muted">Groups can have up to {limit} people.</p>}

      {error && (
        <p role="alert" className="mt-3 rounded-xl bg-red-50 px-3 py-2 text-sm text-red-800 dark:bg-red-950 dark:text-red-100">
          {error}
        </p>
      )}

      <div className="mt-5 flex justify-end gap-2">
        <button type="button" className="btn-secondary" onClick={onClose}>
          Cancel
        </button>
        {!(viaBridge && type === 'direct') && (
          <button type="button" className="btn-primary" disabled={!ready || busy} onClick={create}>
            {busy && <Spinner className="size-4" />}
            {type === 'direct' ? 'Start chat' : 'Create group'}
          </button>
        )}
      </div>
    </Modal>
  )
}
