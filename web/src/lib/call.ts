// SPDX-License-Identifier: AGPL-3.0-or-later
//
// call.ts: voice and video calls (spec §6.9, Calls profile v2).
//
// Signalling is plain HFCP: call.started / call.updated / call.ended events
// and a few REST calls. Media goes through the HFCP server itself, which is
// the call's media server (an SFU inside homewren): one browser-native
// RTCPeerConnection with no ICE servers at all, negotiated over our HFCP
// WebSocket (call.* frames, sync.ts). The server always offers; mids 0, 1
// and 2 carry what we send (microphone, camera, screen), the rest carry
// everyone else, and `tracks` says whose is which.
//
// One call at a time on this device. Phases:
//   idle → outgoing (we started it; ringing until someone joins) → live
//   idle → incoming (someone else started it; we ring) → connecting → live
// Ringing stops on call.updated showing that another of our devices
// answered, on call.ended, or when we decline.

import { api, getSession } from './api'
import { S, changed, isMe, onCallEvent, onMyPresence, personName, quiet, serverNow } from './store'
import { recordingTone, startRing, stopRing } from './ring'
import { endedText, isStarter, mayRecord, type Recording, type RecordingFrame, markedTitle } from './recording'
import { onCallSignal, sendCallOp } from './sync'
import { failure, isBridged } from './phone'
import { callTookOver, mayLeave, offerVoicemail, startVoicemail } from './voicemail'
import { readQuality, smallEncoding, type Level, type Quality } from './quality'
import type { Call, Message } from './types'

export type Phase = 'idle' | 'incoming' | 'connecting' | 'outgoing' | 'live'

/** Someone in the call (a device), as the screens draw them. */
export type Peer = {
  /** The device id ("local" for this one). */
  identity: string
  isLocal: boolean
  /** The member's address in this conversation (spec §3.2). */
  addr?: string
  isSpeaking: boolean
  isMicrophoneEnabled: boolean
  isCameraEnabled: boolean
  isScreenShareEnabled: boolean
  camera?: MediaStreamTrack
  screen?: MediaStreamTrack
  /** How well they are connected to the server (§6.9). */
  quality?: Level
  /** Our connection has no room for their picture now. */
  cameraPaused?: boolean
  screenPaused?: boolean
}

export const C = {
  phase: 'idle' as Phase,
  call: null as Call | null,
  conv: '',
  kind: 'audio' as Call['kind'],
  /** When the call became live here (for the duration shown). */
  since: 0,
  /** The browser blocked audio playback until the user clicks. */
  audioBlocked: false,
  cameras: 0,
  error: '',
  /** Phone layout: the full-screen call view is collapsed to a bar over the chat. */
  minimized: false,
  /** Sound goes to the second audio output (the loudspeaker, where the browser can pick one). */
  speaker: false,
  /** Just ended (shown as "Call ended · 2:14" for a moment on phones). `why`: a call through a bridge that got no answer. */
  ended: null as null | { conv: string; kind: Call['kind']; ms: number; why?: string },
  /** Dial-pad keys sent in this call. */
  keys: '',
  /** This call is being recorded, by whom. Shown until the server says it's over, also while we're offline (§6.9). */
  recording: null as Recording | null,
  /** Why the last recording ended, for a moment. */
  recordingNote: '',
  /** Asked to record; everyone is being told. */
  recordingBusy: false,
  /** A call for us that didn't ring because of do not disturb (§6.12): shown quietly. */
  quietCall: null as Call | null,
}

const enc = encodeURIComponent

/** Whether the server offers calls (discovery lists the profile, version 2). */
export function callsAvailable(): boolean {
  return !!S.disc?.profiles?.includes('calls') && (S.disc?.calls?.v ?? 2) >= 2
}

function emit() {
  changed()
}

// ---- the media session ----

type TrackInfo = { device: string; addr: string; source: 'mic' | 'camera' | 'screen' }
type RosterEntry = { device: string; user: string; addr: string; audio: boolean; video: boolean; screen: boolean; connected: boolean }

/** The media session of the call we're in. */
type Media = {
  call: string
  sid: string
  pc: RTCPeerConnection
  mic: MediaStreamTrack | null
  cam: MediaStreamTrack | null
  screen: MediaStreamTrack | null
  micOn: boolean
  /** Remote tracks by mid. */
  remote: Map<string, MediaStreamTrack>
  audioEls: Map<string, HTMLAudioElement>
  tracks: Record<string, TrackInfo>
  roster: RosterEntry[]
  speakers: string[]
  quality: Quality
  /** The mid for the small copy of our camera, and how big the server wants it now (kbit/s; 0: not at all). */
  smallMid: string
  small: number
  /** A clone of our camera for it: a track sent twice takes the lower frame rate and size of the two. */
  smallCam: MediaStreamTrack | null
  smallOf: MediaStreamTrack | null
  /** Offers are handled one at a time. */
  queue: Promise<void>
  connected: () => void
  failed: (e: Error) => void
  /** Someone else has been in the call with us. */
  met: boolean
  sinkId: string
}

let M: Media | null = null

function newSid(): string {
  const b = new Uint8Array(12)
  crypto.getRandomValues(b)
  return 'w' + [...b].map((x) => x.toString(16).padStart(2, '0')).join('')
}

function myDevice(): string {
  return getSession()?.deviceId || ''
}

// eslint-disable-next-line @typescript-eslint/no-explicit-any
onCallSignal((f: any) => {
  const m = M
  if (!m || f.call !== m.call || f.sid !== m.sid) return
  switch (f.op) {
    case 'call.offer':
      if (f.tracks) m.tracks = f.tracks
      if (typeof f.small === 'string') m.smallMid = f.small
      m.queue = m.queue.then(() => answer(m, String(f.sdp || ''))).catch((e) => {
        if (M !== m) return // hung up meanwhile
        console.warn('call setup', e)
        m.failed(new Error('The call’s sound couldn’t be set up.'))
      })
      break
    case 'call.roster':
      m.tracks = f.tracks || {}
      m.roster = Array.isArray(f.people) ? f.people : []
      onRoster()
      emit()
      break
    case 'call.speakers':
      m.speakers = Array.isArray(f.speakers) ? f.speakers : []
      emit()
      break
    case 'call.quality':
      m.quality = readQuality(f)
      emit()
      break
    case 'call.small':
      m.small = Number(f.kbps) || 0
      m.queue = m.queue.then(() => sendSmall(m)).catch((e) => console.warn('small picture', e))
      break
    case 'call.recording':
      void onRecording(m, f)
      break
    case 'call.closed':
      if (f.reason === 'replaced') void teardownAndReset() // this device joined again elsewhere (another tab)
      else void hangUp(f.reason !== 'ended')
      break
    case 'error':
      m.failed(new Error(f.error?.message || 'The call failed.'))
      break
  }
}, () => {
  // The socket is back: re-attach the media session (the server re-sends what we missed).
  const m = M
  if (m) join(m)
})

// ---- being recorded (§6.9) ----

/** Join, saying that this app tells its person about a recording, and can send a small copy of its camera. */
const join = (m: Media) => sendCallOp({ op: 'call.join', call: m.call, sid: m.sid, notices: ['recording'], small: true })

let noteTimer: ReturnType<typeof setTimeout> | undefined
let told = '' // the recording whose tone this person heard
let telling = '' // the one whose tone sounds now

/** The tab's title carries the mark too, for a call in a tab behind others. */
const showTitle = () => {
  document.title = markedTitle(document.title, !!C.recording)
}

/** Whether the mark for this recording is on the page, in a place that is shown (Recording.tsx). */
const markShown = (id: string) =>
  [...document.querySelectorAll(`[data-recording="${CSS.escape(id)}"]`)].some((el) => (el.checkVisibility ? el.checkVisibility({ opacityProperty: true, visibilityProperty: true }) : el.getClientRects().length > 0))

/**
 * The server records nothing until this device confirms, so confirming is a
 * promise: the tone sounded to its end and the mark is on the page and in
 * the tab's title. Until it does, the server asks again every two seconds.
 */
async function onRecording(m: Media, f: RecordingFrame) {
  if (f.state === 'off') {
    if (C.recording?.id !== f.id) return
    C.recording = null
    showTitle()
    const who = f.who || ''
    C.recordingNote = endedText(f.reason, who ? personName(who) : '', !!who && isMe(who))
    clearTimeout(noteTimer)
    noteTimer = setTimeout(() => {
      C.recordingNote = ''
      emit()
    }, 8000)
    void recordingTone('end', m.sinkId)
    emit()
    return
  }
  if (C.recording?.id !== f.id) {
    C.recording = { id: f.id, by: f.by || '', since: f.since ? Date.parse(f.since) : Date.now() }
    showTitle()
    C.recordingNote = ''
    emit()
  }
  if (told !== f.id) {
    if (telling === f.id) return // asked again while it sounds
    telling = f.id
    const heard = await recordingTone('start', m.sinkId)
    telling = ''
    if (!heard) {
      C.audioBlocked = true // a tap lets this page make sound; the server asks again
      emit()
      return
    }
    told = f.id
  }
  if (M === m && C.recording?.id === f.id && markShown(f.id)) sendCallOp({ op: 'call.recording_ok', call: m.call, sid: m.sid, id: f.id })
}

/** Whether to offer "Record" in this call. */
export const canRecord = () => !!C.call && C.phase === 'live' && C.call.state === 'active' && mayRecord(S.disc?.calls?.recording, isStarter(C.call, isMe))

/** Record the call, or stop (anyone in it may). */
export async function toggleRecording() {
  const id = C.call?.id
  if (!id || C.recordingBusy) return
  if (C.recording) return void (await api('DELETE', `/calls/${enc(id)}/recording`))
  C.recordingBusy = true
  emit()
  try {
    await api('POST', `/calls/${enc(id)}/recording`)
  } finally {
    C.recordingBusy = false
    emit()
  }
}

/** Apply the server's offer: our three sending transceivers, then answer. */
async function answer(m: Media, sdp: string) {
  if (M !== m) return
  await m.pc.setRemoteDescription({ type: 'offer', sdp })
  const sending: Record<string, MediaStreamTrack | null> = { '0': m.mic, '1': m.cam, '2': m.screen }
  if (m.smallMid) sending[m.smallMid] = m.smallCam
  for (const t of m.pc.getTransceivers()) {
    if (t.mid === null || !(t.mid in sending)) continue
    if (t.direction !== 'sendonly') t.direction = 'sendonly'
    if (t.sender.track !== sending[t.mid]) await t.sender.replaceTrack(sending[t.mid])
  }
  const ans = await m.pc.createAnswer()
  await m.pc.setLocalDescription(ans)
  sendCallOp({ op: 'call.answer', call: m.call, sid: m.sid, sdp: m.pc.localDescription?.sdp || ans.sdp })
}

function sender(m: Media, mid: string): RTCRtpSender | undefined {
  return m.pc.getTransceivers().find((t) => t.mid === mid)?.sender
}

/** The camera, on its two mids. */
async function sendCamera(m: Media) {
  await sender(m, '1')?.replaceTrack(m.cam)
  await sendSmall(m)
}

/** The small copy of our camera, for those whose connection has no room for the whole (§6.9): sent only while the server asks. */
async function sendSmall(m: Media) {
  const s = m.smallMid ? sender(m, m.smallMid) : undefined
  if (M !== m || !s) return
  const want = m.small && m.cam ? m.cam : null
  if (want) {
    const p = s.getParameters()
    if (p.encodings?.[0]) {
      Object.assign(p.encodings[0], smallEncoding(m.small))
      await s.setParameters(p)
    }
  }
  if (want && m.smallCam && m.smallOf === want) return
  const old = m.smallCam
  m.smallOf = want
  m.smallCam = want ? want.clone() : null
  await s.replaceTrack(m.smallCam)
  old?.stop()
  if (M !== m) m.smallCam?.stop() // hung up meanwhile
}

function sendMute(m: Media) {
  sendCallOp({ op: 'call.mute', call: m.call, sid: m.sid, audio: !!m.mic && m.micOn, video: !!m.cam, screen: !!m.screen })
  emit()
}

/**
 * A direct call is over once the other person is gone. They get a moment to
 * come back, and longer to arrive: someone who just answered may still be
 * asked for their microphone.
 */
let hangUpLater: ReturnType<typeof setTimeout> | undefined
function watchAlone() {
  const m = M
  if (!m || C.phase !== 'live' || isBridged(C.call) || S.convs.get(C.conv)?.info.type !== 'direct') return
  clearTimeout(hangUpLater)
  if (othersInRoom() > 0) {
    m.met = true
    return
  }
  hangUpLater = setTimeout(() => {
    if (M === m && othersInRoom() === 0) void hangUp()
  }, m.met ? 1500 : 30_000)
}

function onRoster() {
  // Through a bridge the far side's state is the server's to say (§10.11):
  // its bridge is in the room before anyone answers, and comes and goes
  // when the call is passed on.
  if (isBridged(C.call)) return
  // Our own other devices joining doesn't mean anyone answered.
  if (C.phase === 'outgoing' && othersInRoom() > 0) goLive()
  watchAlone()
}

/** The call was hung up, or replaced, while it was still being set up. */
class Cancelled extends Error {}

/** Counts calls set up or left on this device, so that what an earlier one was waiting for can tell it is too late. */
let attempt = 0

/** A hidden box for remote audio elements (they play wherever they are). */
function audioBox(): HTMLElement {
  let el = document.getElementById('homewren-call-audio')
  if (!el) {
    el = document.createElement('div')
    el.id = 'homewren-call-audio'
    el.hidden = true
    document.body.append(el)
  }
  return el
}

async function connect(j: Joined, video: boolean) {
  if (j.media?.v !== 2) throw new Error('This server uses an older kind of calls. Update the server.')
  const m: Media = {
    call: j.call.id,
    sid: newSid(),
    // No STUN or TURN, ever (spec §6.9): media goes only to our own server.
    pc: new RTCPeerConnection({ iceServers: [], bundlePolicy: 'max-bundle', rtcpMuxPolicy: 'require' }),
    mic: null,
    cam: null,
    screen: null,
    micOn: true,
    remote: new Map(),
    audioEls: new Map(),
    tracks: {},
    roster: [],
    speakers: [],
    quality: { people: {}, paused: [] },
    smallMid: '',
    small: 0,
    smallCam: null,
    smallOf: null,
    queue: Promise.resolve(),
    connected: () => {},
    failed: () => {},
    met: false,
    sinkId: '',
  }
  M = m
  let setupError = ''
  try {
    m.mic = (await navigator.mediaDevices.getUserMedia({ audio: { echoCancellation: true, noiseSuppression: true, autoGainControl: true } })).getAudioTracks()[0] || null
  } catch {
    setupError = 'Couldn’t use your microphone. Check the browser’s permission.'
  }
  if (video && M === m) {
    try {
      m.cam = await openCamera()
    } catch {
      setupError = 'Couldn’t use your camera. Check the browser’s permission.'
    }
  }
  if (M !== m) {
    // Hung up while the browser was asking: let go of what it gave us.
    m.mic?.stop()
    m.cam?.stop()
    throw new Cancelled()
  }
  if (setupError) C.error = setupError
  m.pc.ontrack = (ev) => {
    const mid = ev.transceiver.mid
    if (mid === null) return
    m.remote.set(mid, ev.track)
    if (ev.track.kind === 'audio' && !m.audioEls.has(mid)) {
      const el = document.createElement('audio')
      el.autoplay = true
      el.srcObject = new MediaStream([ev.track])
      if (m.sinkId && 'setSinkId' in el) void (el as HTMLAudioElement & { setSinkId: (id: string) => Promise<void> }).setSinkId(m.sinkId).catch(() => {})
      audioBox().append(el)
      m.audioEls.set(mid, el)
      el.play().catch(() => {
        C.audioBlocked = true
        emit()
      })
    }
    ev.track.onunmute = emit
    ev.track.onmute = emit
    emit()
  }
  const up = new Promise<void>((resolve, reject) => {
    m.connected = resolve
    m.failed = reject
    m.pc.onconnectionstatechange = () => {
      const st = m.pc.connectionState
      if (st === 'connected') resolve()
      if (st === 'failed') {
        reject(new Error('The call’s media couldn’t connect to your server.'))
        if (M === m && C.phase === 'live') void hangUp()
      }
    }
  })
  up.catch(() => {}) // handled below, or no longer wanted
  if (!join(m)) throw new Error('Calls need a live connection to your server. Try again in a moment.')
  let timer: ReturnType<typeof setTimeout> | undefined
  try {
    await Promise.race([up, new Promise<never>((_, reject) => (timer = setTimeout(() => reject(new Error('Your server didn’t answer the call setup.')), 20000)))])
  } finally {
    clearTimeout(timer)
  }
  if (M !== m) throw new Cancelled()
  m.failed = (e) => {
    if (M !== m) return
    C.error = e.message
    emit()
  }
  sendMute(m)
  C.cameras = await countCameras()
  emit()
}

async function openCamera(deviceId?: string): Promise<MediaStreamTrack | null> {
  const s = await navigator.mediaDevices.getUserMedia({
    video: deviceId ? { deviceId: { exact: deviceId }, width: { ideal: 1280 }, height: { ideal: 720 } } : { width: { ideal: 1280 }, height: { ideal: 720 }, facingMode: 'user' },
  })
  return s.getVideoTracks()[0] || null
}

async function countCameras(): Promise<number> {
  try {
    return (await navigator.mediaDevices.enumerateDevices()).filter((d) => d.kind === 'videoinput').length
  } catch {
    return 0
  }
}

async function teardown() {
  const m = M
  M = null
  attempt++
  clearTimeout(hangUpLater)
  if (!m) return
  m.failed(new Cancelled()) // still being set up: stop waiting
  sendCallOp({ op: 'call.leave', call: m.call, sid: m.sid })
  for (const t of [m.mic, m.cam, m.smallCam, m.screen]) t?.stop()
  m.pc.ontrack = null
  m.pc.onconnectionstatechange = null
  m.pc.close()
}

async function teardownAndReset() {
  await teardown()
  reset()
}

let endedTimer: ReturnType<typeof setTimeout> | undefined
function reset() {
  stopRing()
  releaseWakeLock()
  if (C.conv && C.phase !== 'idle' && C.phase !== 'incoming') {
    const why = C.call && !C.since ? failure(C.call) : null
    C.ended = { conv: C.conv, kind: C.kind, ms: C.since ? Date.now() - C.since : 0, ...(why ? { why } : {}) }
    clearTimeout(endedTimer)
    endedTimer = setTimeout(() => {
      C.ended = null
      emit()
    }, why ? 5000 : 1500)
  }
  C.keys = ''
  C.recording = null
  showTitle()
  C.recordingNote = ''
  C.minimized = false
  C.speaker = false
  C.phase = 'idle'
  C.call = null
  C.conv = ''
  C.since = 0
  C.audioBlocked = false
  C.cameras = 0
  C.error = ''
  document.getElementById('homewren-call-audio')?.replaceChildren()
  emit()
  // Someone called meanwhile and still waits: now it rings.
  const next = C.quietCall
  if (next && !quiet() && shouldRing(next)) {
    C.quietCall = null
    ring(next)
  }
}

// ---- events ----

const RING_FOR = 45_000

/** The call this device started, until someone answers or we hang up. */
let calling = ''

/**
 * Should this device ring for a call? Not for our own calls (from any of
 * our devices), not once we're in it on another device or declined it, and
 * not for one older than the ring timeout (found in /sync after a reload).
 */
function shouldRing(c: Call): boolean {
  if (c.state !== 'ringing' || isMe(c.by)) return false
  // The caller is leaving a message: shown in the chat, no longer ringing (§10.11).
  if (c.remote?.state === 'voicemail') return false
  if (c.participants?.some((a) => isMe(a)) || c.declined?.some((a) => isMe(a))) return false
  const age = serverNow() - Date.parse(c.started_at)
  return !(age > RING_FOR)
}

function ring(c: Call) {
  C.phase = 'incoming'
  C.call = c
  C.conv = c.conv
  C.kind = c.kind
  callTookOver() // a message being recorded waits
  startRing('incoming')
  emit()
}

onCallEvent((type, c) => {
  if (type === 'call.started' || type === 'call.sync') {
    if (C.call?.id === c.id || !shouldRing(c)) return
    // In another call, or answering one: shown quietly (QuietCall).
    if (C.phase !== 'idle') {
      C.quietCall = c
      emit()
      return
    }
    // Do not disturb (§6.12): no ringing and no call screen. The call shows
    // quietly in the app (QuietCall) and in its chat ("Join call"); a missed
    // call is logged as usual.
    if (quiet()) {
      C.quietCall = c
      emit()
      return
    }
    ring(c)
    return
  }
  if (C.quietCall?.id === c.id) {
    C.quietCall = type === 'call.ended' || c.participants.some((a) => isMe(a)) || c.declined?.some((a) => isMe(a)) ? null : c
    emit()
  }
  // Nobody answered a call from this device: offer to leave a message
  // (§6.9). Not tied to C.call: the media may have closed just before.
  if (type === 'call.ended' && c.id === calling) {
    calling = ''
    if (c.end_reason === 'missed' || c.end_reason === 'declined')
      void Promise.resolve(C.call?.id === c.id ? hangUp(false) : undefined).then(() => {
        if (C.phase !== 'idle' || !mayLeave(c)) return
        C.ended = null // the offer says it
        offerVoicemail(c)
      })
  }
  if (!C.call || C.call.id !== c.id) return
  C.call = c
  if (type === 'call.ended') {
    if (C.phase === 'incoming') reset()
    else void hangUp(false)
    return
  }
  // call.updated
  if (C.phase === 'incoming') {
    if (c.remote?.state === 'voicemail') {
      reset()
      return
    }
    // Answered or declined on another of our devices (in a group, others
    // declining doesn't stop us ringing).
    if (c.participants.some((a) => isMe(a)) || c.declined?.some((a) => isMe(a))) {
      reset()
      return
    }
  }
  if (C.phase === 'outgoing' && c.state === 'active') goLive()
  emit()
})

// Do not disturb turned on while a call rings (or became known just after
// it): stop ringing and show it quietly instead.
onMyPresence(() => {
  if (C.phase !== 'incoming' || !C.call || !quiet()) return
  const c = C.call
  reset()
  C.quietCall = c
  emit()
})

function goLive() {
  stopRing()
  void keepAwake()
  C.phase = 'live'
  calling = ''
  C.since ||= Date.now()
  watchAlone()
  emit()
}

// ---- actions ----

type Joined = { call: Call; media: { v: number; ice_servers: unknown[] } }

/** Start a call in a conversation, or join the one in progress there. */
export async function startCall(conv: string, kind: Call['kind'], line?: string) {
  if (C.phase !== 'idle') throw new Error('You’re already in a call.')
  callTookOver()
  C.phase = 'connecting'
  C.conv = conv
  C.kind = kind
  const me = ++attempt
  emit()
  try {
    const r = await api<Joined>('POST', `/conversations/${enc(conv)}/call`, { body: { kind, ...(line ? { line } : {}) } })
    if (me !== attempt) return leaveQuietly(r.call.id)
    C.call = r.call
    C.kind = r.call.kind
    if (isMe(r.call.by) && r.call.state === 'ringing') calling = r.call.id
    await connect(r, r.call.kind === 'video')
    // Events may have come meanwhile: C.call is the newest word (or null: it ended).
    const now = C.call as Call | null
    if (!now) return
    if (isBridged(now)) {
      // The bridge plays the ringing itself.
      if (now.state === 'active') goLive()
      else {
        C.phase = 'outgoing'
        emit()
      }
    } else if (now.state === 'active' || othersInRoom() > 0) goLive()
    else {
      C.phase = 'outgoing'
      startRing('ringback')
      emit()
    }
  } catch (err) {
    if (me !== attempt) return // hung up while connecting
    await failed()
    throw err
  }
}

/** Cancelled before the server's answer came: it has us in the call now, so say that we left. */
function leaveQuietly(id: string) {
  if (C.call?.id !== id) void api('POST', `/calls/${enc(id)}/leave`).catch(() => {})
}

/** Join a call that's ringing here, or rejoin one in progress. */
export async function accept(withVideo: boolean, call: Call | null = C.call) {
  if (!call) return
  callTookOver()
  stopRing()
  C.phase = 'connecting'
  C.call = call
  C.conv = call.conv
  C.kind = call.kind
  if (C.quietCall?.id === call.id) C.quietCall = null
  const me = ++attempt
  emit()
  try {
    const r = await api<Joined>('POST', `/calls/${enc(call.id)}/join`)
    if (me !== attempt) return leaveQuietly(r.call.id)
    C.call = r.call
    await connect(r, withVideo)
    if (me !== attempt) return
    goLive()
  } catch (err) {
    if (me !== attempt) return // hung up while connecting
    await failed()
    throw err
  }
}

// ---- calls through a bridge (§10.11) ----

/** Press a dial-pad key in the call. */
export function pressKey(k: string) {
  const m = M
  if (!m || !isBridged(C.call)) return
  C.keys += k
  sendCallOp({ op: 'call.dtmf', call: m.call, sid: m.sid, digits: k })
  emit()
}

/** Pass the call to someone: 'now', or 'ask' them first with the caller on hold. */
export async function transferCall(to: string, mode: 'now' | 'ask') {
  const id = C.call?.id
  if (!id) return
  const c = await api<Call>('POST', `/calls/${enc(id)}/transfer`, { body: { to, mode } })
  if (C.call?.id === id && c.state !== 'ended') {
    C.call = c
    emit()
  }
}
/** Asked and agreed: hand the call over. */
export async function completeTransfer() {
  if (C.call) await api('POST', `/calls/${enc(C.call.id)}/transfer/complete`)
}
/** Take the caller back. */
export async function cancelTransfer() {
  if (C.call) await api('DELETE', `/calls/${enc(C.call.id)}/transfer`)
}

export async function decline() {
  const id = C.call?.id
  reset()
  if (id) await api('POST', `/calls/${enc(id)}/decline`).catch(() => {})
}

/** They aren't answering: hang up and leave a message instead (§6.9). */
export async function leaveMessage() {
  const c = C.call
  if (!c || C.phase !== 'outgoing') return
  await hangUp()
  C.ended = null
  await startVoicemail(c)
}

/** Leave the call (and tell the server, unless it already ended). */
export async function hangUp(tell = true) {
  const id = C.call?.id
  if (tell) calling = '' // our own doing
  await teardown()
  reset()
  if (tell && id) await api('POST', `/calls/${enc(id)}/leave`).catch(() => {})
}

/** Joining failed (no microphone, no connection…): leave on the server too. */
async function failed() {
  const id = C.call?.id
  calling = ''
  await teardown()
  reset()
  if (id) await api('POST', `/calls/${enc(id)}/leave`).catch(() => {})
}

/** Phones: collapse the full-screen call to a bar over the chat, or bring it back. */
export function setMinimized(v: boolean) {
  C.minimized = v
  emit()
}

export async function toggleMic() {
  const m = M
  if (!m) return
  if (!m.mic) {
    try {
      m.mic = (await navigator.mediaDevices.getUserMedia({ audio: true })).getAudioTracks()[0] || null
      await sender(m, '0')?.replaceTrack(m.mic)
      m.micOn = true
    } catch {
      C.error = 'Couldn’t use your microphone. Check the browser’s permission.'
    }
  } else {
    m.micOn = !m.micOn
    m.mic.enabled = m.micOn
  }
  sendMute(m)
}

export async function toggleCamera() {
  const m = M
  if (!m) return
  if (m.cam) {
    m.cam.stop()
    m.cam = null
    await sendCamera(m)
  } else {
    try {
      m.cam = await openCamera()
      await sendCamera(m)
    } catch {
      C.error = 'Couldn’t use your camera. Check the browser’s permission.'
    }
  }
  if (!C.cameras) C.cameras = await countCameras()
  sendMute(m)
}

export async function switchCamera() {
  const m = M
  if (!m?.cam) return
  const cams = (await navigator.mediaDevices.enumerateDevices()).filter((d) => d.kind === 'videoinput')
  if (cams.length < 2) return
  const cur = m.cam.getSettings().deviceId
  const i = cams.findIndex((d) => d.deviceId === cur)
  const next = await openCamera(cams[(i + 1) % cams.length].deviceId)
  m.cam.stop()
  m.cam = next
  await sendCamera(m)
  emit()
}

export async function toggleScreen() {
  const m = M
  if (!m) return
  if (m.screen) {
    m.screen.stop()
    m.screen = null
    await sender(m, '2')?.replaceTrack(null)
  } else {
    const s = await navigator.mediaDevices.getDisplayMedia({ video: true, audio: false })
    const t = s.getVideoTracks()[0]
    if (!t) return
    t.contentHint = 'detail'
    t.onended = () => {
      if (M === m && m.screen === t) void toggleScreen()
    }
    m.screen = t
    await sender(m, '2')?.replaceTrack(t)
  }
  sendMute(m)
}

/** Whether this browser can choose where call audio plays (setSinkId). */
export const canPickSpeaker = () => typeof HTMLMediaElement !== 'undefined' && 'setSinkId' in HTMLMediaElement.prototype

/** Loudspeaker on/off: switch between the first two audio outputs, if there are two. */
export async function toggleSpeaker() {
  const m = M
  if (!m || !canPickSpeaker()) return
  const outs = (await navigator.mediaDevices.enumerateDevices()).filter((d) => d.kind === 'audiooutput')
  if (outs.length < 2) {
    C.error = 'This device has only one audio output.'
    emit()
    return
  }
  const next = !C.speaker
  m.sinkId = outs[next ? 1 : 0].deviceId
  for (const el of m.audioEls.values()) await (el as HTMLAudioElement & { setSinkId: (id: string) => Promise<void> }).setSinkId(m.sinkId)
  C.speaker = next
  emit()
}

// Keep the screen on during a call (Screen Wake Lock API, where available).
let wakeLock: { release: () => Promise<void> } | null = null
async function keepAwake() {
  const wl = (navigator as Navigator & { wakeLock?: { request: (t: 'screen') => Promise<{ release: () => Promise<void> }> } }).wakeLock
  if (!wl || wakeLock || document.visibilityState !== 'visible') return
  try {
    wakeLock = await wl.request('screen')
  } catch {
    wakeLock = null // denied (battery saver, not visible): the call goes on regardless
  }
}
function releaseWakeLock() {
  const w = wakeLock
  wakeLock = null
  void w?.release().catch(() => {})
}
// The lock is dropped when the page is hidden; take it again on return.
if (typeof document !== 'undefined')
  document.addEventListener('visibilitychange', () => {
    if (document.visibilityState === 'visible' && C.phase === 'live') {
      wakeLock = null
      void keepAwake()
    }
  })

export async function unlockAudio() {
  const m = M
  if (m) for (const el of m.audioEls.values()) await el.play().catch(() => {})
  C.audioBlocked = false
  emit()
}

/**
 * Which member a peer is (spec §6.9): the server's roster says, by `addr`.
 * Never matched by display name.
 */
export function participantAddr(p: Peer): string | undefined {
  return p.isLocal ? S.me?.addr : p.addr
}

function fmtDuration(ms: number): string {
  const s = Math.max(0, Math.round(ms / 1000))
  if (s < 60) return `${s} s`
  const min = Math.round(s / 60)
  if (min < 60) return `${min} min`
  return `${Math.floor(min / 60)} h ${min % 60} min`
}

/**
 * A call-log row worded for whoever is reading it (spec §6.9): the server's
 * fallback is generic, so build the text from `call` and `by`. `missed`
 * marks rows to show in red (calls this person missed).
 */
export function callText(m: Message): { text: string; missed: boolean } {
  const c = m.call
  if (!c) return { text: m.fallback || 'Call', missed: false }
  const video = c.kind === 'video'
  const Kind = video ? 'Video call' : 'Voice call'
  const kind = video ? 'video call' : 'voice call'
  const caller = isMe(c.by)
  const iDeclined = !!c.declined?.some((a) => isMe(a))
  const started = Date.parse(c.started_at)
  const ended = c.ended_at ? Date.parse(c.ended_at) : NaN
  const rec = c.recorded ? ' · Recorded' : ''
  if (caller && failure(c)) return { text: `${Kind} · ${failure(c)!.replace(/\.$/, '')}`, missed: false }
  // Passed on: whoever took it has the rest in their own log.
  if (c.transfer && (c.transfer.state === 'sent' || c.transfer.state === 'done')) {
    const from = c.answered_at ? Date.parse(c.answered_at) : started
    return { text: `${Kind} · ${fmtDuration(ended - from)} · Passed to ${personName(c.transfer.to)}${rec}`, missed: false }
  }
  switch (c.end_reason) {
    case 'failed':
      return { text: `${Kind} failed`, missed: false }
    case 'declined':
      if (caller) return { text: `${Kind} · Declined`, missed: false }
      if (iDeclined) return { text: `You declined a ${kind}`, missed: false }
      return { text: `Missed ${kind}`, missed: true }
    case 'missed':
      if (caller) {
        // Hung up before the ring timeout: cancelled; otherwise nobody answered.
        const cancelled = ended - started < RING_FOR - 2000
        return { text: `${Kind} · ${cancelled ? 'Cancelled' : 'No answer'}`, missed: false }
      }
      if (iDeclined) return { text: `You declined a ${kind}`, missed: false }
      return { text: `Missed ${kind}`, missed: true }
    default: {
      const from = c.answered_at ? Date.parse(c.answered_at) : started
      return { text: (Number.isFinite(ended) ? `${Kind} · ${fmtDuration(ended - from)}` : Kind) + rec, missed: false }
    }
  }
}

/** Remote participants who are other people (not our own other devices). */
function othersInRoom(): number {
  const m = M
  if (!m) return 0
  return m.roster.filter((r) => r.connected && r.device !== myDevice() && !isMe(r.addr)).length
}

/** On opening a conversation: is there a call in progress we don't know about? */
export async function checkCall(conv: string) {
  if (!callsAvailable() || S.calls.has(conv)) return
  try {
    const c = await api<Call>('GET', `/conversations/${enc(conv)}/call`)
    if (c && c.state !== 'ended' && !S.calls.has(conv)) {
      S.calls.set(conv, c)
      emit()
    }
  } catch {
    // offline: checked again next time the chat opens
  }
}

/** This device in the call, or null. */
export function localPeer(): Peer | null {
  const m = M
  if (!m) return null
  const me = myDevice()
  return {
    identity: 'local',
    isLocal: true,
    addr: S.me?.addr,
    isSpeaking: m.speakers.includes(me) && m.micOn,
    isMicrophoneEnabled: !!m.mic && m.micOn,
    isCameraEnabled: !!m.cam,
    isScreenShareEnabled: !!m.screen,
    camera: m.cam || undefined,
    screen: m.screen || undefined,
    quality: m.quality.you,
  }
}

/** Everyone in the call, us first. */
export function participants(): Peer[] {
  const m = M
  const me = localPeer()
  if (!m || !me) return []
  const out: Peer[] = [me]
  const paused = (device: string, source: TrackInfo['source']) => m.quality.paused.some((mid) => m.tracks[mid]?.device === device && m.tracks[mid]?.source === source)
  const trackOf = (device: string, source: TrackInfo['source']) => {
    for (const [mid, info] of Object.entries(m.tracks)) {
      if (info.device === device && info.source === source) {
        const t = m.remote.get(mid)
        if (t && t.readyState === 'live') return t
      }
    }
    return undefined
  }
  for (const r of m.roster) {
    if (r.device === myDevice() || !r.connected) continue
    const cam = r.video ? trackOf(r.device, 'camera') : undefined
    const scr = r.screen ? trackOf(r.device, 'screen') : undefined
    out.push({
      identity: r.device,
      isLocal: false,
      addr: r.addr,
      isSpeaking: m.speakers.includes(r.device),
      isMicrophoneEnabled: r.audio,
      isCameraEnabled: !!cam,
      isScreenShareEnabled: !!scr,
      camera: cam,
      screen: scr,
      quality: m.quality.people[r.device],
      cameraPaused: paused(r.device, 'camera'),
      screenPaused: paused(r.device, 'screen'),
    })
  }
  return out
}

export const canShareScreen = () => typeof navigator.mediaDevices?.getDisplayMedia === 'function' && !window.matchMedia('(pointer: coarse)').matches
