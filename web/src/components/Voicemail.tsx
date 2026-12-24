// SPDX-License-Identifier: AGPL-3.0-or-later
//
// Voicemail.tsx: leaving a message after a call here wasn't answered (spec
// §6.9): the offer, the recorder and listening to it before it goes. While
// the microphone is on, this dialog is on screen with a running clock.

import { useEffect, useState } from 'react'
import { api, updateSessionUser } from '../lib/api'
import { S, nameIn, personName, setMe, useStore } from '../lib/store'
import { V, VM_MAX, cancelVoicemail, finish, sendVoicemail, startVoicemail } from '../lib/voicemail'
import { others } from '../lib/store'
import type { User } from '../lib/types'
import { AudioRow } from './Phone'
import { Icon, Modal, Spinner, showError } from './ui'

const clock = (s: number) => `${Math.floor(s / 60)}:${String(Math.floor(s % 60)).padStart(2, '0')}`

export function VoicemailHost() {
  useStore()
  const c = V.call
  const e = c ? S.convs.get(c.conv) : undefined
  const other = e ? others(e)[0] : undefined
  const name = other && e ? nameIn(e, other.addr) : other ? personName(other.addr) : 'them'
  const recording = V.phase === 'recording'
  // Escape or a click outside: a recording stops and stays; nothing is lost by accident.
  const close = () => {
    if (recording) void finish()
    else if (V.phase !== 'review') cancelVoicemail()
  }
  return (
    <Modal open={V.phase !== 'idle'} onClose={close} label={`Leave ${name} a message`}>
      {c && (
        <>
          <h2 className="text-lg font-semibold">
            {V.phase === 'offer'
              ? c.end_reason === 'declined'
                ? `${name} declined the call`
                : `${name} didn’t answer`
              : recording
                ? 'Recording your message'
                : V.phase === 'starting'
                  ? 'Starting the microphone…'
                  : `Your message for ${name}`}
          </h2>
          {V.note && (
            <p role="status" className="mt-2 text-sm text-muted">
              {V.note}
            </p>
          )}
          {V.phase === 'offer' && (
            <>
              {!V.note && <p className="mt-1.5 text-sm text-muted">Leave a voice message, up to 3 minutes. You can listen to it before it goes.</p>}
              <div className="mt-5 flex justify-end gap-2">
                <button type="button" className="btn-secondary" onClick={cancelVoicemail}>
                  Not now
                </button>
                <button type="button" className="btn-primary" autoFocus data-autofocus onClick={() => void startVoicemail(c)}>
                  <Icon name="mic" className="size-4" /> {V.note ? 'Try again' : 'Leave a message'}
                </button>
              </div>
            </>
          )}
          {V.phase === 'starting' && (
            <div className="mt-6 flex items-center justify-between">
              <Spinner />
              <button type="button" className="btn-secondary" onClick={cancelVoicemail}>
                Cancel
              </button>
            </div>
          )}
          {recording && (
            <>
              <div className="mt-5 flex items-center gap-3">
                <span className="size-3 shrink-0 rounded-full bg-red-600" aria-hidden="true" />
                <span className="text-2xl font-semibold tabular-nums" role="timer">
                  {clock(V.seconds)}
                </span>
                <Meter level={V.level} />
                <span className="text-sm tabular-nums text-muted">{clock(VM_MAX)}</span>
              </div>
              <div className="mt-6 flex justify-end gap-2">
                <button type="button" className="btn-secondary" onClick={cancelVoicemail}>
                  Cancel
                </button>
                <button type="button" className="btn-primary" autoFocus data-autofocus onClick={() => void finish()}>
                  <span className="size-3 rounded-[2px] bg-white" aria-hidden="true" /> Stop
                </button>
              </div>
            </>
          )}
          {V.phase === 'review' && (
            <>
              <div className="mt-4 rounded-xl bg-raised px-3 py-2">
                {V.url ? <AudioRow url={V.url} seconds={V.seconds} name="Voicemail" what="message" wide /> : <Spinner />}
              </div>
              <div className="mt-5 flex flex-wrap items-center justify-end gap-2">
                <button type="button" className="btn-secondary mr-auto" onClick={cancelVoicemail}>
                  Discard
                </button>
                <button type="button" className="btn-secondary" onClick={() => void startVoicemail(c)}>
                  Redo
                </button>
                <button type="button" className="btn-primary" autoFocus data-autofocus onClick={sendVoicemail} disabled={!V.url}>
                  <Icon name="send" className="size-4" /> Send
                </button>
              </div>
            </>
          )}
        </>
      )}
    </Modal>
  )
}

/** The microphone's level: thirty bars, the newest on the right. */
function Meter({ level }: { level: number }) {
  const [bars, setBars] = useState<number[]>(() => Array(30).fill(0))
  useEffect(() => setBars((b) => [...b.slice(1), level]), [V.seconds]) // eslint-disable-line react-hooks/exhaustive-deps
  return (
    <svg viewBox="0 0 120 32" preserveAspectRatio="none" className="h-8 min-w-0 flex-1 text-accent" aria-hidden="true">
      {bars.map((v, i) => {
        const h = Math.max(2, v * 30)
        return <rect key={i} x={i * 4} y={16 - h / 2} width={2.4} height={h} rx={1} fill="currentColor" />
      })}
    </svg>
  )
}

/** Settings › Calls: whether people may leave me a message. */
export function VoicemailSwitch() {
  useStore()
  const [busy, setBusy] = useState(false)
  const on = S.me?.voicemail
  if (on === undefined) return null // an older server
  async function toggle() {
    setBusy(true)
    try {
      const me = await api<User>('PATCH', '/me', { body: { voicemail: !on } })
      setMe(me)
      updateSessionUser({ ...S.me!, ...me })
    } catch (err) {
      showError(err)
    } finally {
      setBusy(false)
    }
  }
  return (
    <div className="flex items-center gap-3 rounded-xl bg-raised p-3">
      <Icon name="voicemail" className="size-5 shrink-0 text-muted" />
      <span className="min-w-0 flex-1 text-sm">
        <span className="block font-medium" id="voicemail-label">
          {on ? 'People can leave you voicemail' : 'Voicemail is off'}
        </span>
        <span className="block text-xs text-muted">
          {on ? 'When you don’t answer a call from someone here, they can leave a voice message in your chat.' : 'People here can’t leave a voice message when you don’t answer. Phone numbers have their own voicemail.'}
        </span>
      </span>
      <button type="button" className={on ? 'btn-secondary' : 'btn-primary'} onClick={toggle} disabled={busy} aria-pressed={on} aria-describedby="voicemail-label">
        {busy && <Spinner className="size-4" />}
        {on ? 'Turn off' : 'Turn on'}
      </button>
    </div>
  )
}
