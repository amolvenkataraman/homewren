// SPDX-License-Identifier: AGPL-3.0-or-later
//
// PhoneCall.tsx: on phones (below md), a call takes the whole screen, like a
// phone's own call screen. Desktop keeps the in-chat stage (Call.tsx).
//  - 1:1 voice: the other person's big avatar, name and status; large round
//    controls at the bottom (Mute, Speaker where the browser can pick an
//    output, Video), Hang up centred below them.
//  - 1:1 video: their video fills the screen; yours is a draggable picture in
//    picture that snaps to a corner. Tapping the video shows or hides the
//    controls (they hide by themselves after 4 s).
//  - Group: a grid (2 stacked, 3–4 in 2×2, more in a scrolling 2-column
//    grid), the active speaker ringed.
//  - The chevron (or Escape) collapses it to "Tap to return to call" over
//    the chat (CallBar). When the call ends: "Call ended · 2:14" for 1.5 s.
// It's a modal <dialog>, so focus stays inside and the chat behind is inert.

import { useEffect, useRef, useState, type KeyboardEvent, type PointerEvent, type ReactNode } from 'react'
import {
  C,
  canPickSpeaker,
  hangUp,
  leaveMessage,
  localPeer,
  participantAddr,
  participants,
  setMinimized,
  switchCamera,
  toggleCamera,
  toggleMic,
  toggleSpeaker,
  unlockAudio,
} from '../lib/call'
import type { Peer } from '../lib/call'
import { S, avatarOf, convTitle, isMe, others, useStore } from '../lib/store'
import { PausedPicture, QualityMark, RoundButton, VideoView, callStatus, duration, inCall, labelsFor, useNow } from './Call'
import { SecurityLock } from './ThirdParty'
import { mayLeave } from '../lib/voicemail'
import { Avatar, Icon, showError } from './ui'
import { usePhone } from './usePhone'
import { isBridged } from '../lib/phone'
import { RecordButton, RecordingMark } from './Recording'
import { InCallPad, TransferBar, TransferDialog, canTransfer } from './Phone'

const BG = 'bg-linear-to-b from-[#1e293b] to-[#0b1120]'
const act = (fn: () => Promise<void>) => () => {
  fn().catch(showError)
}

function camera(p: Peer | null | undefined): MediaStreamTrack | undefined {
  return p?.camera
}

/** Mounted once in the app shell; shows itself on phones during a call. */
export function PhoneCall({ onReturn }: { onReturn: (conv: string) => void }) {
  useStore()
  const phone = usePhone()
  const now = useNow()
  if (!phone) return null
  if (inCall() && !C.minimized)
    return (
      <Screen
        label={`Call: ${titleOf(C.conv)}`}
        onEscape={() => {
          onReturn(C.conv)
          setMinimized(true)
        }}
      >
        <CallScreen now={now} onCollapse={() => (onReturn(C.conv), setMinimized(true))} />
      </Screen>
    )
  if (!inCall() && C.ended) return <Ended />
  return null
}

function titleOf(conv: string) {
  const e = S.convs.get(conv)
  return e ? convTitle(e) : 'Call'
}

function Screen({ label, onEscape, children }: { label: string; onEscape: () => void; children: ReactNode }) {
  const ref = useRef<HTMLDialogElement>(null)
  useEffect(() => {
    const d = ref.current
    if (d && !d.open) d.showModal()
    return () => d?.close()
  }, [])
  return (
    <dialog
      ref={ref}
      aria-label={label}
      onCancel={(e) => {
        e.preventDefault()
        onEscape()
      }}
      className={`m-0 size-full max-h-none max-w-none overflow-hidden border-0 p-0 text-white open:flex ${BG}`}
    >
      <div className="relative flex size-full flex-col">{children}</div>
    </dialog>
  )
}

/** The person (1:1) or group the call is with: big avatar, name, a status line. */
function Who({ conv, status, line }: { conv: string; status: string; line?: string }) {
  const e = S.convs.get(conv)
  const other = e && e.info.type !== 'group' ? others(e)[0] : undefined
  const name = other?.display_name || titleOf(conv)
  return (
    <div className="flex flex-col items-center px-6 pt-[14vh] text-center">
      <Avatar name={name} seed={other?.addr || conv} url={other ? avatarOf(other.addr) : undefined} size="2xl" />
      <h2 className="mt-6 max-w-full truncate text-3xl font-semibold">{name}</h2>
      <p className="mt-2 text-base tabular-nums text-white/70" aria-live="polite">
        {status}
      </p>
      {line && <p className="mt-1 text-sm text-white/50">From {line}</p>}
    </div>
  )
}

function Ended() {
  const ended = C.ended!
  const ref = useRef<HTMLDialogElement>(null)
  useEffect(() => {
    const d = ref.current
    if (d && !d.open) d.showModal()
    return () => d?.close()
  }, [])
  return (
    <dialog ref={ref} aria-label="Call ended" className={`m-0 size-full max-h-none max-w-none border-0 p-0 text-white open:flex ${BG}`}>
      <div className="flex size-full flex-col pt-[env(safe-area-inset-top)]">
        <Who conv={ended.conv} status={ended.why || (ended.ms ? `Call ended · ${duration(0, ended.ms)}` : 'Call ended')} />
      </div>
    </dialog>
  )
}

function CallScreen({ now, onCollapse }: { now: number; onCollapse: () => void }) {
  const e = S.convs.get(C.conv)
  const group = e?.info.type === 'group'
  const people = participants()
  const lp = localPeer()
  const labels = labelsFor(e, people)
  const remote = people.find((p) => !p.isLocal && !isMe(participantAddr(p)))
  const remoteVideo = camera(remote)
  const localVideo = camera(lp)
  const videoCall = C.kind === 'video' || !!lp?.isCameraEnabled
  const bridged = isBridged(C.call)
  const status = C.phase === 'connecting' && (!C.call || isMe(C.call.by)) ? 'Calling…' : callStatus(now)
  const [pad, setPad] = useState(false)
  const [xfer, setXfer] = useState(false)
  const fill = !group && !!remoteVideo // their video fills the screen

  // Over full-screen video the controls hide after 4 s; a tap brings them back.
  const [shown, setShown] = useState(true)
  const timer = useRef<ReturnType<typeof setTimeout>>(undefined)
  const poke = () => {
    setShown(true)
    clearTimeout(timer.current)
    timer.current = setTimeout(() => setShown(false), 4000)
  }
  useEffect(() => {
    if (fill) poke()
    else {
      clearTimeout(timer.current)
      setShown(true)
    }
    return () => clearTimeout(timer.current)
  }, [fill])
  const visible = !fill || shown

  const muted = lp?.isMicrophoneEnabled === false
  const camOn = !!lp?.isCameraEnabled
  const controls = (
    <div
      className={`z-20 px-4 pb-[calc(env(safe-area-inset-bottom)+1.75rem)] transition-opacity duration-300 ${
        fill ? 'absolute inset-x-0 bottom-0 bg-linear-to-t from-black/75 via-black/35 to-transparent pt-16' : 'relative mt-auto pt-4'
      } ${visible ? 'opacity-100' : 'pointer-events-none opacity-0'}`}
      onFocusCapture={fill ? poke : undefined}
      onClick={(ev) => ev.stopPropagation()}
    >
      {C.error && <p className="mb-3 text-center text-xs text-amber-300">{C.error}</p>}
      {bridged && (
        <div className="mb-5">
          <TransferBar />
        </div>
      )}
      <div className={`flex items-start justify-center max-[379px]:gap-2 ${bridged ? 'gap-4' : 'gap-7'}`}>
        <RoundButton size="lg" label="Mute" icon={muted ? 'micOff' : 'mic'} tone={muted ? 'on' : 'plain'} pressed={muted} onClick={act(toggleMic)} />
        {videoCall ? (
          <>
            <RoundButton size="lg" label="Camera" icon={camOn ? 'video' : 'videoOff'} tone={camOn ? 'plain' : 'on'} pressed={!camOn} onClick={act(toggleCamera)} />
            {camOn && C.cameras > 1 && <RoundButton size="lg" label="Flip" icon="switchCam" tone="plain" onClick={act(switchCamera)} />}
          </>
        ) : (
          <>
            {canPickSpeaker() && <RoundButton size="lg" label="Speaker" icon="speaker" tone={C.speaker ? 'on' : 'plain'} pressed={C.speaker} onClick={act(toggleSpeaker)} />}
            {bridged ? (
              <>
                <RoundButton size="lg" label="Keypad" icon="keypad" tone={pad ? 'on' : 'plain'} pressed={pad} onClick={() => setPad((v) => !v)} />
                {canTransfer() && <RoundButton size="lg" label="Transfer" icon="transfer" tone="plain" onClick={() => setXfer(true)} />}
              </>
            ) : (
              <RoundButton size="lg" label="Video" icon="video" tone="plain" onClick={act(toggleCamera)} />
            )}
            {C.phase === 'outgoing' && mayLeave(C.call) && <RoundButton size="lg" label="Message" icon="voicemail" tone="plain" onClick={act(leaveMessage)} />}
          </>
        )}
      </div>
      <div className="mt-6 grid grid-cols-[repeat(3,5.75rem)] items-center justify-center justify-items-center">
        <span>
          <RecordButton size="lg" />
        </span>
        <RoundButton size="xl" label="Hang up" icon="phoneOff" tone="red" onClick={act(() => hangUp())} />
      </div>
    </div>
  )

  const top = (
    <div
      className={`absolute inset-x-0 top-0 z-20 flex items-start gap-2 px-3 pb-8 pt-[calc(env(safe-area-inset-top)+0.75rem)] transition-opacity duration-300 ${
        fill ? 'bg-linear-to-b from-black/65 to-transparent' : ''
      } ${visible ? 'opacity-100' : 'pointer-events-none opacity-0'}`}
      onFocusCapture={fill ? poke : undefined}
      onClick={(ev) => ev.stopPropagation()}
    >
      <button type="button" onClick={onCollapse} aria-label="Back to chat" className="inline-flex size-11 shrink-0 items-center justify-center rounded-full hover:bg-white/10">
        <Icon name="chevronDown" className="size-6" />
      </button>
      <div className="min-w-0 flex-1 pt-1.5">
        {(fill || group) && (
          <>
            <p className="truncate text-lg font-semibold leading-tight">
              {group ? `${titleOf(C.conv)} · ${people.length} ${people.length === 1 ? 'person' : 'people'}` : labels.get(remote!.identity)}
            </p>
            <p className="text-sm tabular-nums text-white/75" aria-live="polite">
              {status}
            </p>
          </>
        )}
      </div>
      <div className="flex shrink-0 flex-col items-end gap-2 pt-2">
        <SecurityLock place="call" conv={S.convs.get(C.conv)?.info} />
        <QualityMark level={lp?.quality} />
        {C.audioBlocked && (
          <button type="button" onClick={act(unlockAudio)} className="rounded-full bg-amber-400 px-3 py-1 text-xs font-semibold text-amber-950">
            Tap to hear the call
          </button>
        )}
      </div>
    </div>
  )

  // Always there while recording, also when the controls over a video hide.
  const recording = (C.recording || C.recordingNote) && <RecordingMark className="pointer-events-none absolute inset-x-0 top-[calc(env(safe-area-inset-top)+4.25rem)] z-30 px-4" />

  if (group) {
    const n = people.length
    const grid = n <= 1 ? 'grid-cols-1' : n === 2 ? 'grid-cols-1 grid-rows-2' : n <= 4 ? 'grid-cols-2 grid-rows-2' : 'grid-cols-2 auto-rows-[minmax(11rem,1fr)] overflow-y-auto'
    return (
      <>
        {top}
        {recording}
        <div className={`grid min-h-0 flex-1 gap-2 px-2 pb-1 ${recording ? 'pt-[calc(env(safe-area-inset-top)+7.25rem)]' : 'pt-[calc(env(safe-area-inset-top)+5.25rem)]'} ${grid}`}>
          {people.map((p) => (
            <GroupTile key={p.identity} p={p} label={labels.get(p.identity) || 'Someone'} />
          ))}
        </div>
        {controls}
      </>
    )
  }

  return (
    <>
      {fill ? (
        <button type="button" className="absolute inset-0 block size-full cursor-default" onClick={() => (shown ? setShown(false) : poke())} aria-label={shown ? 'Hide call controls' : 'Show call controls'}>
          <VideoView track={remoteVideo!} mirror={false} contain={false} />
          {remote?.cameraPaused && <PausedPicture p={remote} label={labels.get(remote.identity) || 'Someone'} />}
        </button>
      ) : (
        <>
          {pad && bridged ? (
            <div className={`px-6 ${recording ? 'pt-[calc(env(safe-area-inset-top)+7rem)]' : 'pt-[calc(env(safe-area-inset-top)+4.5rem)]'}`}>
              <InCallPad onClose={() => setPad(false)} />
            </div>
          ) : (
            <Who conv={C.conv} status={status} line={C.call?.line?.label} />
          )}
          <TransferDialog open={xfer} onClose={() => setXfer(false)} />
        </>
      )}
      {top}
      {recording}
      {localVideo && <Pip track={localVideo} />}
      {controls}
    </>
  )
}

function GroupTile({ p, label }: { p: Peer; label: string }) {
  const track = camera(p)
  const addr = participantAddr(p) || p.identity
  return (
    <div className={`relative flex min-h-0 items-center justify-center overflow-hidden rounded-2xl bg-white/5 ${p.isSpeaking ? 'ring-[3px] ring-emerald-400' : ''}`}>
      {track && <VideoView track={track} mirror={p.isLocal} contain={false} />}
      {track && p.cameraPaused && <PausedPicture p={p} label={label} />}
      {!track && <Avatar name={label.replace(/ \(\d+\)$/, '')} seed={addr} url={avatarOf(addr)} size="lg" />}
      <span className="absolute bottom-2 left-2 flex items-center gap-1 rounded-full bg-black/55 px-2 py-0.5 text-xs">
        {!p.isMicrophoneEnabled && <Icon name="micOff" className="size-3.5 text-red-400" title="Muted" />}
        {label}
        {!p.isLocal && <QualityMark level={p.quality} whose={label} />}
      </span>
    </div>
  )
}

// Your own camera: a small picture in picture, dragged to any corner (or
// moved with the arrow keys), where it snaps.
type Corner = 'tl' | 'tr' | 'bl' | 'br'
const CORNER: Record<Corner, string> = {
  tl: 'left-3 top-[calc(env(safe-area-inset-top)+4.75rem)]',
  tr: 'right-3 top-[calc(env(safe-area-inset-top)+4.75rem)]',
  bl: 'left-3 bottom-[calc(env(safe-area-inset-bottom)+17rem)]',
  br: 'right-3 bottom-[calc(env(safe-area-inset-bottom)+17rem)]',
}
function Pip({ track }: { track: MediaStreamTrack }) {
  const [corner, setCorner] = useState<Corner>('tr')
  const [drag, setDrag] = useState<{ x: number; y: number } | null>(null)
  const start = useRef<{ x: number; y: number } | null>(null)
  const ref = useRef<HTMLDivElement>(null)
  const down = (ev: PointerEvent<HTMLDivElement>) => {
    ev.currentTarget.setPointerCapture(ev.pointerId)
    start.current = { x: ev.clientX, y: ev.clientY }
    setDrag({ x: 0, y: 0 })
  }
  const move = (ev: PointerEvent<HTMLDivElement>) => {
    if (start.current) setDrag({ x: ev.clientX - start.current.x, y: ev.clientY - start.current.y })
  }
  const up = () => {
    const r = ref.current?.getBoundingClientRect()
    start.current = null
    setDrag(null)
    if (!r) return
    const v = r.top + r.height / 2 < innerHeight / 2 ? 't' : 'b'
    const h = r.left + r.width / 2 < innerWidth / 2 ? 'l' : 'r'
    setCorner(`${v}${h}` as Corner)
  }
  const key = (ev: KeyboardEvent<HTMLDivElement>) => {
    const [v, h] = corner.split('') as ['t' | 'b', 'l' | 'r']
    const next = { ArrowUp: `t${h}`, ArrowDown: `b${h}`, ArrowLeft: `${v}l`, ArrowRight: `${v}r` }[ev.key] as Corner | undefined
    if (next) {
      ev.preventDefault()
      setCorner(next)
    }
  }
  return (
    <div
      ref={ref}
      role="group"
      tabIndex={0}
      aria-label="Your camera (arrow keys move it)"
      onPointerDown={down}
      onPointerMove={move}
      onPointerUp={up}
      onPointerCancel={up}
      onKeyDown={key}
      className={`absolute z-10 aspect-[3/4] w-[28%] cursor-grab touch-none overflow-hidden rounded-2xl bg-black shadow-xl ring-1 ring-white/25 focus-visible:outline-2 focus-visible:outline-white ${CORNER[corner]}`}
      style={drag ? { transform: `translate(${drag.x}px, ${drag.y}px)` } : undefined}
    >
      <VideoView track={track} mirror contain={false} />
    </div>
  )
}
