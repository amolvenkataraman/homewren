// SPDX-License-Identifier: AGPL-3.0-or-later
//
// Requests.tsx: message requests from people outside the household that
// your contact rules hold first (spec §6.10). Nothing reaches the sender
// until you accept: no read marker, typing or answer.

import { useState } from 'react'
import { api } from '../lib/api'
import { S, refreshRequests, useStore } from '../lib/store'
import { displayAddr, requestLine, type RequestInfo } from '../lib/reach'
import { networkLabel } from '../lib/features'
import { fmtListTime } from '../lib/text'
import { Avatar, Icon, Modal, Spinner, showError } from './ui'

export function RequestsButton({ onOpenConv }: { onOpenConv: (id: string) => void }) {
  useStore()
  const [open, setOpen] = useState(false)
  const n = S.requests.length
  if (!n) return null
  return (
    <>
      <button
        type="button"
        onClick={() => setOpen(true)}
        className="flex min-h-11 w-full items-center gap-3 rounded-xl px-3 text-left text-sm hover:bg-raised"
      >
        <Icon name="user" className="size-5 text-muted" />
        <span className="flex-1 font-medium">Message requests</span>
        <span className="rounded-full bg-accent-soft px-2 py-0.5 text-xs font-semibold">{n}</span>
      </button>
      <RequestsDialog
        open={open}
        onClose={() => setOpen(false)}
        onAccepted={(id) => {
          setOpen(false)
          onOpenConv(id)
        }}
      />
    </>
  )
}

function RequestsDialog({ open, onClose, onAccepted }: { open: boolean; onClose: () => void; onAccepted: (id: string) => void }) {
  useStore()
  return (
    <Modal open={open} onClose={onClose} label="Message requests">
      <div className="flex items-center justify-between">
        <h2 className="text-lg font-semibold">Message requests</h2>
        <button type="button" className="icon-btn -mr-2" onClick={onClose} aria-label="Close">
          <Icon name="close" />
        </button>
      </div>
      <p className="mt-1 text-sm text-muted">
        People you don't talk to yet. They can't tell whether you've seen their messages until you accept.
      </p>
      <ul className="mt-4 space-y-2">
        {S.requests.map((r) => (
          <RequestRow key={r.conv.id} r={r} onAccepted={onAccepted} />
        ))}
        {!S.requests.length && <li className="py-6 text-center text-sm text-muted">No requests.</li>}
      </ul>
    </Modal>
  )
}

function RequestRow({ r, onAccepted }: { r: RequestInfo; onAccepted: (id: string) => void }) {
  const [busy, setBusy] = useState('')
  const name = r.from.display_name || displayAddr(r.from.addr)
  const domain = displayAddr(r.from.addr).split('@')[1] || ''

  async function act(what: 'accept' | 'decline', allow?: 'addr' | 'domain') {
    setBusy(what + (allow || ''))
    try {
      await api('POST', `/requests/${encodeURIComponent(r.conv.id)}/${what}`, what === 'accept' && allow ? { body: { allow } } : {})
      await refreshRequests()
      if (what === 'accept') onAccepted(r.conv.id)
    } catch (err) {
      showError(err)
    } finally {
      setBusy('')
    }
  }

  return (
    <li className="rounded-xl border border-line p-3">
      <div className="flex items-start gap-3">
        <Avatar name={name} seed={r.from.addr} size="sm" />
        <div className="min-w-0 flex-1">
          <p className="flex items-center gap-2 text-sm font-medium">
            <span className="truncate">{name}</span>
            {r.from.network && <span className="rounded-full bg-raised px-2 py-0.5 text-xs text-muted">{networkLabel(r.from.network)}</span>}
          </p>
          <p className="truncate text-xs text-muted">
            {displayAddr(r.from.addr)} · {fmtListTime(r.at)}
            {r.conv.type === 'group' && r.conv.title ? ` · ${r.conv.title}` : ''}
          </p>
          <p className="mt-1.5 line-clamp-3 text-sm">{requestLine(r)}</p>
        </div>
      </div>
      <div className="mt-3 flex flex-wrap justify-end gap-2">
        <button type="button" className="btn-secondary" disabled={!!busy} onClick={() => act('decline')}>
          {busy === 'decline' && <Spinner className="size-4" />}
          Decline
        </button>
        {domain && (
          <button type="button" className="btn-secondary" disabled={!!busy} onClick={() => act('accept', 'addr')} title={`Always let ${displayAddr(r.from.addr)} message you`}>
            {busy === 'acceptaddr' && <Spinner className="size-4" />}
            Accept and allow
          </button>
        )}
        <button type="button" className="btn-primary" disabled={!!busy} onClick={() => act('accept')}>
          {busy === 'accept' && <Spinner className="size-4" />}
          Accept
        </button>
      </div>
    </li>
  )
}
