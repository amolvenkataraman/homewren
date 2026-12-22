// SPDX-License-Identifier: AGPL-3.0-or-later
//
// Recording.tsx: the mark that a call is being recorded, by whom (spec
// §6.9). It is on every view of the call for as long as the recording runs;
// nothing hides it. Who may record sees a button, and anyone in the call can
// stop it.

import { C, canRecord, toggleRecording } from '../lib/call'
import { isMe, personName } from '../lib/store'
import { recordedBy } from '../lib/recording'
import type { Call } from '../lib/types'
import { RoundButton } from './Call'
import { showError } from './ui'

const by = (addr: string) => recordedBy(personName(addr), isMe(addr))

function Dot({ className = 'size-2.5' }: { className?: string }) {
  return <span aria-hidden="true" className={`${className} inline-block shrink-0 rounded-full bg-red-500 ring-2 ring-red-500/35 motion-safe:animate-pulse`} />
}

/** On the call itself: the mark, and why the last recording ended. */
export function RecordingMark({ className = '' }: { className?: string }) {
  const r = C.recording
  return (
    <div role="status" aria-live="assertive" className={className}>
      {r ? (
        <span data-recording={r.id} className="mx-auto flex w-fit max-w-full items-center gap-2.5 rounded-full bg-red-950 py-1.5 pl-3.5 pr-4 text-sm text-white ring-1 ring-red-500/60">
          <Dot />
          <span className="min-w-0 truncate">
            <span className="font-semibold">Recording</span> <span className="text-white/80">· started by {isMe(r.by) ? 'you' : personName(r.by)}</span>
          </span>
        </span>
      ) : (
        C.recordingNote && <span className="mx-auto block w-fit max-w-full rounded-2xl bg-white/10 px-4 py-1.5 text-center text-sm text-white/90">{C.recordingNote}</span>
      )}
    </div>
  )
}

/** On a bar for a call that isn't on screen. */
export function RecordingBit() {
  if (!C.recording) return C.recordingNote ? <span role="status" className="min-w-0 truncate text-xs">{C.recordingNote}</span> : null
  return (
    <span data-recording={C.recording.id} className="inline-flex min-w-0 items-center gap-1.5 rounded-full bg-red-950 px-2.5 py-0.5 text-xs font-medium text-white">
      <Dot className="size-2" />
      <span className="truncate">{by(C.recording.by)}</span>
    </span>
  )
}

/** Before joining: this call is being recorded already. */
export function RecordedAlready({ call, className = '' }: { call: Call; className?: string }) {
  if (!call.recording) return null
  return (
    <span className={`inline-flex items-center gap-2 ${className}`}>
      <Dot className="size-2" /> This call is being recorded by {isMe(call.recording.by) ? 'you' : personName(call.recording.by)}
    </span>
  )
}

export function RecordButton({ size }: { size: 'sm' | 'lg' }) {
  if (!C.recording && !canRecord()) return null
  const on = !!C.recording && !C.recordingBusy
  return (
    <RoundButton
      size={size}
      label={C.recordingBusy ? 'Telling all…' : on ? 'Stop rec.' : 'Record'}
      icon="record"
      tone={on ? 'on' : 'plain'}
      pressed={on}
      onClick={() => toggleRecording().catch(showError)}
    />
  )
}
