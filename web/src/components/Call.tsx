// SPDX-License-Identifier: AGPL-3.0-or-later
//
// Call.tsx: the incoming-call screen, the in-call stage (tiles and
// controls), the minimised in-call bar and call-log rows.

import { useEffect, useRef, useState, type ReactNode } from 'react'
import {
  C,
  accept,
  callText,
  callsAvailable,
  localPeer,
  canShareScreen,
  checkCall,
  decline,
  hangUp,
  leaveMessage,
  participantAddr,
  participants,
  setMinimized,
  startCall,
  switchCamera,
  toggleCamera,
  toggleMic,
  toggleScreen,
  unlockAudio,
} from '../lib/call'
import type { Peer } from '../lib/call'
import { S, avatarOf, changed, convTitle, isMe, nameIn, personName, useStore } from '../lib/store'
import { fmtTime } from '../lib/text'
import { mayLeave, rowOffers, startVoicemail } from '../lib/voicemail'
import { ringNotification } from '../lib/notify'
import type { Call, Message } from '../lib/types'
import { Avatar, Floating, Icon, showError, type IconName } from './ui'
import { qualityText, type Level } from '../lib/quality'
import { SecurityLock } from './ThirdParty'
import { usePhone } from './usePhone'
import { has, isExternal } from '../lib/features'
import { callsStop } from '../lib/children'
import { limitStops } from '../lib/limits'
import { stageGrid } from '../lib/callgrid'
import { isBridged, remoteText, transferredText } from '../lib/phone'
import { RecordButton, RecordedAlready, RecordingBit, RecordingMark } from './Recording'
import { InCallPad, PhoneCallButton, TransferBar, TransferDialog, canTransfer } from './Phone'

/** Re-render every second (for durations). */
export function useNow(ms = 1000) {
  const [now, setNow] = useState(Date.now())
  useEffect(() => {
    const t = setInterval(() => setNow(Date.now()), ms)
    return () => clearInterval(t)
  }, [ms])
  return now
}

export function duration(since: number, now: number) {
  const s = Math.max(0, Math.floor((now - since) / 1000))
  const h = Math.floor(s / 3600)
  const mm = String(Math.floor((s % 3600) / 60)).padStart(h ? 2 : 1, '0')
  const ss = String(s % 60).padStart(2, '0')
  return h ? `${h}:${mm}:${ss}` : `${mm}:${ss}`
}

export const inCall = () => C.phase === 'outgoing' || C.phase === 'connecting' || C.phase === 'live'

// ---------------------------------------------------------------------------

/** Full-screen "X is calling" with Decline / Accept. */
export function IncomingCall({ onOpen }: { onOpen: (conv: string) => void }) {
  useStore()
  // While it rings and Chat is in the background, a local notification
  // rings too; it closes when ringing stops (answered, declined, ended).
  const ringingId = C.phase === 'incoming' ? C.call?.id : undefined
  useEffect(() => {
    const call = C.call
    if (!ringingId || !call) return
    const { caller, group } = callerOf(call)
    return ringNotification(call, caller, group)
  }, [ringingId])
  if (C.phase !== 'incoming' || !C.call) return null
  const call = C.call
  const { caller, group } = callerOf(call)
  const video = call.kind === 'video'
  const act = (fn: () => Promise<void>) => () => fn().catch(showError)
  // Answering opens the call's conversation, where the call view lives.
  const answer = (video: boolean) => {
    onOpen(call.conv)
    return accept(video)
  }
  return (
    <TopLayer label={`Incoming ${video ? 'video' : 'voice'} call from ${caller}`}>
      <div className="w-full max-w-sm rounded-3xl bg-[#15181d] p-6 text-center text-white shadow-2xl max-md:flex max-md:size-full max-md:max-w-none max-md:flex-col max-md:rounded-none max-md:bg-linear-to-b max-md:from-[#1e293b] max-md:to-[#0b1120] max-md:px-6 max-md:pb-[calc(env(safe-area-inset-bottom)+3rem)] max-md:pt-[calc(env(safe-area-inset-top)+16vh)] max-md:shadow-none">
        <div className="mx-auto w-fit rounded-full ring-4 ring-emerald-400/40 motion-safe:animate-pulse">
          <span className="block md:hidden">
            <Avatar name={caller} seed={call.by} url={avatarOf(call.by)} size="2xl" />
          </span>
          <span className="block max-md:hidden">
            <Avatar name={caller} seed={call.by} url={avatarOf(call.by)} size="xl" />
          </span>
        </div>
        <p className="mt-4 text-xl font-semibold max-md:mt-6 max-md:text-3xl">{caller}</p>
        <p className="mt-1 text-sm text-white/70 max-md:text-base">
          Incoming {video ? 'video' : 'voice'} call{group ? ` · ${group}` : call.line ? ` · ${call.line.label}` : ''}
        </p>
        {call.transferred_from && <p className="mt-2 text-sm font-medium text-emerald-300 max-md:text-base">{transferredText(call, personName)}</p>}
        <RecordedAlready call={call} className="mt-3 text-sm font-medium text-red-200 max-md:justify-center max-md:text-base" />
        <div className="mt-6 flex items-start justify-center gap-6 max-md:mt-auto max-md:gap-8">
          <RoundButton label="Decline" icon="phoneOff" tone="red" onClick={act(decline)} />
          <RoundButton label={video ? 'Voice only' : 'Accept'} icon="phone" tone="green" onClick={act(() => answer(false))} />
          {video && <RoundButton label="Video" icon="video" tone="green" onClick={act(() => answer(true))} />}
        </div>
      </div>
    </TopLayer>
  )
}

/**
 * A call for us that didn't ring, because of do not disturb (§6.12) or
 * because we're in another one. A quiet bar, no sound; it goes when the call is answered
 * elsewhere, declined, ends (and is then logged as missed) or dismissed.
 */
export function QuietCall({ onOpen }: { onOpen: (conv: string) => void }) {
  useStore()
  const call = C.quietCall
  if (!call || C.phase === 'incoming') return null
  const busy = C.phase !== 'idle'
  const { caller, group } = callerOf(call)
  const video = call.kind === 'video'
  return (
    <Floating show={call.id} role="status" className="left-1/2 top-3 w-max max-w-[calc(100vw-1.5rem)] -translate-x-1/2">
      <div className="flex items-center gap-3 rounded-2xl border border-line bg-panel py-2 pl-4 pr-2 shadow-xl">
      <Icon name={video ? 'video' : 'phone'} className="size-4 shrink-0 text-muted" />
      <span className="min-w-0 text-sm">
        <span className="block truncate font-medium">
          {caller} is calling{group ? ` · ${group}` : ''}
        </span>
        <span className="block truncate text-xs text-muted">{busy ? 'You’re in another call' : 'Not ringing: you’re in do not disturb'}</span>
        <RecordedAlready call={call} className="text-xs" />
      </span>
      <button
        type="button"
        className="btn-primary min-h-9 px-3 text-sm"
        onClick={() => {
          C.quietCall = null
          onOpen(call.conv)
          void (busy ? hangUp() : Promise.resolve()).then(() => accept(false, call)).catch(showError)
        }}
      >
        {busy ? 'Hang up and answer' : 'Join'}
      </button>
      <button
        type="button"
        className="icon-btn size-9"
        aria-label="Dismiss"
        title="Dismiss"
        onClick={() => {
          C.quietCall = null
          changed()
        }}
      >
        <Icon name="close" className="size-4" />
      </button>
      </div>
    </Floating>
  )
}

function callerOf(call: Call) {
  const e = S.convs.get(call.conv)
  return { caller: e ? nameIn(e, call.by) : personName(call.by), group: e?.info.type === 'group' ? convTitle(e) : '' }
}

/**
 * A modal <dialog> so the ringing screen lands in the top layer, above
 * (and not made inert by) any dialog that's already open. Escape doesn't
 * dismiss it: ignoring a call is Decline or letting it ring out.
 */
function TopLayer({ label, children }: { label: string; children: ReactNode }) {
  const ref = useRef<HTMLDialogElement>(null)
  useEffect(() => {
    const d = ref.current
    if (d && !d.open) {
      d.showModal()
      // On the dialog, not a button: someone typing when a call comes in
      // must not decline or accept it with the space bar.
      d.focus()
    }
    return () => d?.close()
  }, [])
  return (
    <dialog
      ref={ref}
      tabIndex={-1}
      role="alertdialog"
      aria-label={label}
      onCancel={(e) => e.preventDefault()}
      className="m-0 hidden size-full outline-none max-h-none max-w-none items-center justify-center bg-transparent p-4 open:flex max-md:p-0 backdrop:bg-black/70 backdrop:backdrop-blur-sm motion-safe:animate-[pop_160ms_ease-out]"
    >
      {children}
    </dialog>
  )
}

export function RoundButton({
  label,
  icon,
  tone,
  onClick,
  pressed,
  autoFocus,
  small,
  size = small ? 'sm' : 'md',
}: {
  label: string
  icon: IconName
  tone: 'red' | 'green' | 'plain' | 'on'
  onClick: () => void
  pressed?: boolean
  autoFocus?: boolean
  small?: boolean
  /** sm 48px, md 56px, lg 64px (phone call controls), xl 76px (hang up). */
  size?: 'sm' | 'md' | 'lg' | 'xl'
}) {
  const box = { sm: 'size-12', md: 'size-14', lg: 'size-16', xl: 'size-[4.75rem]' }[size]
  const glyph = { sm: 'size-5', md: 'size-6', lg: 'size-7', xl: 'size-8' }[size]
  const colours = {
    red: 'bg-red-600 hover:bg-red-500 text-white',
    green: 'bg-emerald-600 hover:bg-emerald-500 text-white',
    plain: 'bg-white/10 hover:bg-white/20 text-white',
    on: 'bg-white text-[#0f1115] hover:bg-white/90',
  }[tone]
  return (
    <span className="flex flex-col items-center gap-1.5">
      <button
        type="button"
        onClick={onClick}
        aria-label={label}
        aria-pressed={pressed}
        autoFocus={autoFocus}
        className={`inline-flex ${box} items-center justify-center rounded-full transition-colors focus-visible:outline-white ${colours}`}
      >
        <Icon name={icon} className={glyph} />
      </button>
      <span className={`${size === 'lg' || size === 'xl' ? 'text-sm' : 'text-xs'} text-white/70`}>{label}</span>
    </span>
  )
}

// ---------------------------------------------------------------------------

/**
 * One label per media-server participant (a device): the member's name; a
 * person in the call from two devices gets "(2)"; this device is "You".
 */
export function labelsFor(e: ReturnType<typeof S.convs.get>, people: Peer[]): Map<string, string> {
  const labels = new Map<string, string>()
  const seen = new Map<string, number>()
  for (const p of people) {
    const addr = participantAddr(p)
    const mine = !!addr && isMe(addr)
    // Our own other devices are numbered among themselves, not with this one.
    const key = p.isLocal ? '' : mine ? '\u0000me' : (addr ?? `?${p.identity}`)
    const n = (seen.get(key) || 0) + 1
    seen.set(key, n)
    let label: string
    if (p.isLocal) label = 'You'
    else if (mine) label = n > 1 ? `You (other device ${n})` : 'You (other device)'
    else label = (addr && e ? nameIn(e, addr) : addr ? personName(addr) : '') || 'Someone'
    if (!mine && !p.isLocal && n > 1) label += ` (${n})`
    labels.set(p.identity, label)
  }
  return labels
}

// ---------------------------------------------------------------------------

/** One line on how the call is going. */
export function callStatus(now: number): string {
  if (C.phase === 'live') return duration(C.since || now, now)
  if (C.call && isBridged(C.call) && C.phase === 'outgoing') return remoteText(C.call)
  return C.phase === 'outgoing' ? 'Ringing…' : 'Connecting…'
}

/** The in-call view, shown above the chat of the conversation in the call. */
export function CallStage() {
  useStore()
  const now = useNow()
  const [pad, setPad] = useState(false)
  const [xfer, setXfer] = useState(false)
  if (!inCall()) return null
  const e = S.convs.get(C.conv)
  const people = participants()
  const lp = localPeer()
  const status = callStatus(now)
  const bridged = isBridged(C.call)
  const title = e ? convTitle(e) : 'Call'
  const labels = labelsFor(e, people)
  const tiles: { key: string; p: Peer; screen: boolean; label: string }[] = []
  for (const p of people) {
    const label = labels.get(p.identity) || 'Someone'
    tiles.push({ key: p.identity, p, screen: false, label })
    if (p.isScreenShareEnabled) tiles.push({ key: `${p.identity}-screen`, p, screen: true, label })
  }
  const grid = stageGrid(tiles.length)
  const act = (fn: () => Promise<void>) => () => fn().catch(showError)

  return (
    <section aria-label={`Call: ${title}`} className="hidden h-[min(62dvh,34rem)] md:flex shrink-0 flex-col bg-[#0b0d10] text-white">
      <div className="flex items-center gap-2 px-4 pt-3 text-sm">
        <Icon name={C.kind === 'video' ? 'video' : 'phone'} className="size-4 text-emerald-400" />
        <span className="min-w-0 truncate font-medium">{title}</span>
        <span className="shrink-0 tabular-nums text-white/60" aria-live="polite">
          · {status}
        </span>
        <QualityMark level={lp?.quality} />
        <span className="ml-auto flex min-w-0 shrink-0">
          <SecurityLock place="call" conv={S.convs.get(C.conv)?.info} />
        </span>
        {C.audioBlocked && (
          <button type="button" onClick={act(unlockAudio)} className="shrink-0 rounded-full bg-amber-400 px-3 py-1 text-xs font-semibold text-amber-950">
            Tap to hear the call
          </button>
        )}
      </div>
      <RecordingMark className={C.recording || C.recordingNote ? 'px-4 pt-2' : ''} />
      {C.error && <p className="px-4 pt-1 text-xs text-amber-300">{C.error}</p>}
      {/* The keypad stands beside the people: below them, its last rows were out of reach on a laptop's screen. */}
      <div className="flex min-h-0 flex-1">
      <div className="flex min-h-0 min-w-0 flex-1 flex-col @container/stage">
      <div className={`grid min-h-0 flex-1 auto-rows-fr gap-2 p-3 ${grid.grid}`}>
        {tiles.length === 0 && (
          <div className="flex items-center justify-center text-white/60">
            <span className="motion-safe:animate-pulse">Connecting…</span>
          </div>
        )}
        {tiles.map((t, i) => (
          <Tile key={t.key} className={grid.tile(i)} p={t.p} screen={t.screen} label={t.label} ringing={C.phase === 'outgoing' && !bridged} />
        ))}
      </div>
      </div>
      {pad && bridged && (
        <div className="shrink-0 overflow-y-auto px-4 py-2">
          <InCallPad compact />
        </div>
      )}
      </div>
      {bridged && (
        <div className="px-4 pb-3">
          <TransferBar />
        </div>
      )}
      <div className="flex flex-wrap items-start justify-center gap-4 px-4 pb-4">
        <RoundButton small label={lp?.isMicrophoneEnabled === false ? 'Unmute' : 'Mute'} icon={lp?.isMicrophoneEnabled === false ? 'micOff' : 'mic'} tone={lp?.isMicrophoneEnabled === false ? 'on' : 'plain'} pressed={lp?.isMicrophoneEnabled === false} onClick={act(toggleMic)} />
        {bridged && <RoundButton small label="Keypad" icon="keypad" tone={pad ? 'on' : 'plain'} pressed={pad} onClick={() => setPad((v) => !v)} />}
        {bridged && canTransfer() && <RoundButton small label="Transfer" icon="transfer" tone="plain" onClick={() => setXfer(true)} />}
        {!bridged && <RoundButton small label={lp?.isCameraEnabled ? 'Camera off' : 'Camera on'} icon={lp?.isCameraEnabled ? 'video' : 'videoOff'} tone={lp?.isCameraEnabled ? 'plain' : 'on'} pressed={!lp?.isCameraEnabled} onClick={act(toggleCamera)} />}
        {lp?.isCameraEnabled && C.cameras > 1 && <RoundButton small label="Switch" icon="switchCam" tone="plain" onClick={act(switchCamera)} />}
        {!bridged && canShareScreen() && <RoundButton small label={lp?.isScreenShareEnabled ? 'Stop sharing' : 'Share screen'} icon="screen" tone={lp?.isScreenShareEnabled ? 'on' : 'plain'} pressed={!!lp?.isScreenShareEnabled} onClick={act(toggleScreen)} />}
        <RecordButton size="sm" />
        {C.phase === 'outgoing' && mayLeave(C.call) && <RoundButton small label="Leave a message" icon="voicemail" tone="plain" onClick={act(leaveMessage)} />}
        <RoundButton small label={bridged ? 'Hang up' : 'Leave'} icon="phoneOff" tone="red" onClick={act(() => hangUp())} />
      </div>
      <TransferDialog open={xfer} onClose={() => setXfer(false)} />
    </section>
  )
}

function Tile({ p, screen, label, ringing, className }: { className: string; p: Peer; screen: boolean; label: string; ringing: boolean }) {
  const addr = participantAddr(p) || p.identity
  const name = label
  const track = screen ? p.screen : p.camera
  const speaking = p.isSpeaking && !screen
  const micOff = !screen && !p.isMicrophoneEnabled
  return (
    <div
      className={`relative flex min-h-0 items-center justify-center overflow-hidden rounded-2xl bg-[#1d2128] transition-shadow ${className} ${
        speaking ? 'ring-[3px] ring-emerald-400' : 'ring-0'
      }`}
    >
      {track ? (
        <>
          <VideoView track={track} mirror={p.isLocal && !screen} contain={screen} />
          {(screen ? p.screenPaused : p.cameraPaused) && <PausedPicture p={p} label={name} />}
        </>
      ) : (
        <div className="flex flex-col items-center gap-2">
          <Avatar name={isMe(addr) ? S.me?.display_name || 'You' : name.replace(/ \(\d+\)$/, '')} seed={addr} url={avatarOf(addr)} size="lg" />
          {ringing && !p.isLocal && <span className="text-xs text-white/60">Ringing…</span>}
        </div>
      )}
      <span className="absolute bottom-2 left-2 flex items-center gap-1 rounded-full bg-black/55 px-2 py-0.5 text-xs">
        {micOff && <Icon name="micOff" className="size-3.5 text-red-400" title="Muted" />}
        {screen ? `${name} (screen)` : name}
        {!p.isLocal && !screen && <QualityMark level={p.quality} whose={name} />}
      </span>
    </div>
  )
}

/**
 * How good a connection is, as three bars. Ours is always there, with words
 * when it isn't good; somebody else's (`whose`) only when it isn't.
 */
export function QualityMark({ level, whose }: { level?: Level; whose?: string }) {
  if (!level || (whose && level === 3)) return null
  const text = qualityText(level, whose)
  const tone = { 3: 'text-white/60', 2: 'text-amber-300', 1: 'text-red-400' }[level]
  return (
    <span className={`inline-flex shrink-0 items-center gap-1.5 ${tone}`} title={text}>
      <svg viewBox="0 0 12 12" className="size-3 fill-current" role="img" aria-label={text}>
        <rect x="0" y="8" width="3" height="4" rx="1" />
        <rect x="4.5" y="4" width="3" height="8" rx="1" opacity={level > 1 ? 1 : 0.3} />
        <rect x="9" y="0" width="3" height="12" rx="1" opacity={level > 2 ? 1 : 0.3} />
      </svg>
      {!whose && level < 3 && (
        <span aria-hidden className="text-xs">
          {text}
        </span>
      )}
    </span>
  )
}

/** Over a picture our connection has no room for: who it is, and why it stands still. The sound goes on. */
export function PausedPicture({ p, label }: { p: Peer; label: string }) {
  const addr = participantAddr(p) || p.identity
  return (
    <span className="absolute inset-0 flex flex-col items-center justify-center gap-3 bg-[#1d2128] text-center">
      <Avatar name={label.replace(/ \(\d+\)$/, '')} seed={addr} url={avatarOf(addr)} size="lg" />
      <span className="px-3 text-sm text-white/70" role="status">
        Video paused, weak connection
      </span>
    </span>
  )
}

export function VideoView({ track, mirror, contain }: { track: MediaStreamTrack; mirror: boolean; contain: boolean }) {
  const ref = useRef<HTMLVideoElement>(null)
  useEffect(() => {
    const el = ref.current
    if (!el) return
    el.srcObject = new MediaStream([track])
    el.play().catch(() => {})
    return () => {
      el.srcObject = null
    }
  }, [track])
  return (
    <video
      ref={ref}
      autoPlay
      playsInline
      muted
      className={`size-full ${contain ? 'object-contain' : 'object-cover'}`}
      style={mirror ? { transform: 'scaleX(-1)' } : undefined}
    />
  )
}

// ---------------------------------------------------------------------------

/** A slim bar while in a call but looking at another conversation (or the list). */
export function CallBar({ current, onReturn }: { current: string | null; onReturn: (conv: string) => void }) {
  useStore()
  const now = useNow()
  const phone = usePhone()
  if (phone && inCall() && C.minimized) {
    const st = callStatus(now)
    return (
      <button
        type="button"
        onClick={() => {
          onReturn(C.conv)
          setMinimized(false)
        }}
        className="flex w-full items-center justify-center gap-2 bg-emerald-600 px-3 pb-1.5 pt-[calc(env(safe-area-inset-top)+0.375rem)] text-sm font-medium text-white"
      >
        <Icon name={C.kind === 'video' ? 'video' : 'phone'} className="size-4 shrink-0" />
        {C.recording || C.recordingNote ? <RecordingBit /> : 'Tap to return to call'} <span className="shrink-0 tabular-nums text-white/85">· {st}</span>
        {(C.recording || C.recordingNote) && <span className="sr-only"> (tap to return to call)</span>}
      </button>
    )
  }
  if (phone || !inCall() || current === C.conv) return null
  const e = S.convs.get(C.conv)
  const muted = localPeer()?.isMicrophoneEnabled === false
  const status = callStatus(now)
  return (
    <div className="flex items-center gap-2 bg-emerald-700 px-3 py-1 text-sm text-white">
      <Icon name={C.kind === 'video' ? 'video' : 'phone'} className="size-4 shrink-0" />
      <button type="button" onClick={() => onReturn(C.conv)} className="min-h-10 min-w-0 flex-1 truncate text-left font-medium hover:underline">
        {e ? convTitle(e) : 'Call'} <span className="tabular-nums font-normal text-white/80">· {status}</span>
        <span className="sr-only"> (return to call)</span>
      </button>
      <RecordingBit />
      <button type="button" onClick={() => toggleMic().catch(showError)} aria-pressed={muted} aria-label={muted ? 'Unmute' : 'Mute'} className="inline-flex size-10 items-center justify-center rounded-full hover:bg-white/15">
        <Icon name={muted ? 'micOff' : 'mic'} className="size-5" />
      </button>
      <button type="button" onClick={() => hangUp().catch(showError)} aria-label="Leave call" className="inline-flex size-10 items-center justify-center rounded-full bg-red-600 hover:bg-red-500">
        <Icon name="phoneOff" className="size-5" />
      </button>
    </div>
  )
}

// ---------------------------------------------------------------------------

/** Voice / video buttons in the conversation header (or "Join" if a call is on). */
export function CallButtons({ conv }: { conv: string }) {
  useStore()
  useEffect(() => {
    void checkCall(conv)
  }, [conv])
  if (!callsAvailable() || !has(S.convs.get(conv)?.info, 'calls')) return null
  const ongoing = S.calls.get(conv)
  const mine = inCall() && C.conv === conv
  const busy = C.phase !== 'idle'
  if (ongoing && !mine && ongoing.state !== 'ended' && !(C.phase === 'incoming' && C.call?.id === ongoing.id)) {
    return (
      <button
        type="button"
        disabled={busy}
        onClick={() => accept(ongoing.kind === 'video', ongoing).catch(showError)}
        title={ongoing.recording ? `This call is being recorded by ${isMe(ongoing.recording.by) ? 'you' : personName(ongoing.recording.by)}` : undefined}
        className="inline-flex min-h-10 items-center gap-1.5 rounded-full bg-emerald-600 px-3 text-sm font-medium text-white hover:bg-emerald-500 disabled:opacity-50"
      >
        <Icon name={ongoing.kind === 'video' ? 'video' : 'phone'} className="size-4" /> {ongoing.remote?.state === 'voicemail' ? 'Pick up' : <span>Join<span className="hidden @md/head:inline"> call</span></span>}
      </button>
    )
  }
  // Through a bridge: voice only, from one of my lines (§10.11).
  if (isExternal(S.convs.get(conv)?.info)) return <PhoneCallButton conv={conv} disabled={busy} />
  return (
    <>
      <button type="button" className="icon-btn" disabled={busy} onClick={() => startCall(conv, 'audio').catch(showError)} aria-label="Start voice call" title="Voice call">
        <Icon name="phone" />
      </button>
      <button type="button" className="icon-btn" disabled={busy} onClick={() => startCall(conv, 'video').catch(showError)} aria-label="Start video call" title="Video call">
        <Icon name="video" />
      </button>
    </>
  )
}

/** hfcp.call messages: a centred call-log row, not a bubble. */
export function CallLogRow({ m }: { m: Message }) {
  const call = m.call
  const kind = call?.kind === 'video' ? 'video' : 'audio'
  const { text, missed } = callText(m)
  const e = S.convs.get(m.conv)
  const offer = rowOffers(e, m, !!call && isMe(call.by)) && C.phase === 'idle'
  const unanswered = !!call && call.end_reason !== 'hangup'
  const icon: IconName = unanswered ? 'phoneOff' : kind === 'video' ? 'video' : 'phone'
  return (
    <li id={`m-${m.id}`} data-n={m.n > 0 ? m.n : undefined} className="my-3 flex justify-center px-3">
      <span className="inline-flex max-w-full items-center gap-2 rounded-full border border-line bg-panel py-1 pl-3 pr-1 text-sm shadow-sm">
        <Icon name={icon} className={`size-4 shrink-0 ${missed ? 'text-red-600 dark:text-red-400' : 'text-muted'}`} />
        <span className={`${missed ? 'font-medium text-red-700 dark:text-red-300' : ''}`}>{m.deleted ? 'Call' : text}</span>
        <span className="shrink-0 text-xs text-muted">{fmtTime(m.ts.recv)}</span>
        {callsAvailable() && has(e?.info, 'calls') && !m.deleted && !callsStop(S.child, (e?.info.members || []).filter((x) => !isMe(x.addr))) && !limitStops(S.me?.limits?.calls, (e?.info.members || []).filter((x) => !isMe(x.addr))) ? (
          <>
            {offer && (
              <button type="button" onClick={() => void startVoicemail(call!)} className="inline-flex min-h-8 items-center whitespace-nowrap rounded-full px-2.5 text-xs font-semibold text-accent hover:bg-accent-soft dark:text-[#8db4ff]">
                Leave a message
              </button>
            )}
            <button
              type="button"
              disabled={C.phase !== 'idle'}
              onClick={() => startCall(m.conv, kind).catch(showError)}
              className={`${offer ? 'hidden sm:inline-flex' : 'inline-flex'} min-h-8 items-center whitespace-nowrap rounded-full px-2.5 text-xs font-semibold text-accent hover:bg-accent-soft disabled:opacity-50 dark:text-[#8db4ff]`}
            >
              {call && isMe(call.by) ? 'Call again' : 'Call back'}
            </button>
          </>
        ) : (
          <span className="w-2" />
        )}
      </span>
    </li>
  )
}
