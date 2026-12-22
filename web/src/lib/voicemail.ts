// SPDX-License-Identifier: AGPL-3.0-or-later
//
// voicemail.ts: leaving a message when a call here isn't answered (spec
// §6.9). It is recorded in this browser and sent as an ordinary audio
// message in the chat, marked with the call it belongs to. The microphone
// is on only in the 'recording' phase, which the screen shows
// (components/Voicemail.tsx); every way out of that phase turns it off.

import { send } from './actions'
import { S, changed, sortedMsgs, type Entry } from './store'
import { Downsampler, WAV_RATE, loudness, wavFile } from './wav'
import type { Call, Message } from './types'

/** The longest message, in seconds. */
export const VM_MAX = 180

export const V = {
  /** offer: ask whether to; starting: waiting for the microphone; review: listen, redo or send. */
  phase: 'idle' as 'idle' | 'offer' | 'starting' | 'recording' | 'review',
  call: null as Call | null,
  seconds: 0,
  level: 0,
  /** Why recording stopped by itself, or couldn't start. */
  note: '',
  url: '',
}

let chunks: Int16Array[] = []
let samples = 0
/** Turns the microphone off; resolves when the last samples are in. */
let stopMic: (() => Promise<void>) | null = null
let run = 0

/** Whether this browser can record at all. */
export const canRecord = () => typeof AudioWorkletNode === 'function' && !!navigator.mediaDevices?.getUserMedia

/** May I leave a message about this call of mine? The server says whether they take them. */
export function mayLeave(c: Call | null | undefined): c is Call {
  return !!c?.takes_voicemail && canRecord()
}

/** The call's voicemail, if I left one already. */
export function leftFor(e: Entry, call: string): boolean {
  return sortedMsgs(e).some((m) => m.voicemail?.call === call) || e.pending.some((p) => p.voicemail?.call === call)
}

/** The newest call in a chat nobody answered: its row offers to leave a message. */
export function rowOffers(e: Entry | undefined, m: Message, mine: boolean): boolean {
  return !!e && mine && !m.deleted && m.n === e.info.last_n && mayLeave(m.call) && !leftFor(e, m.call.id)
}

/** They didn't answer: ask whether to leave a message. */
export function offerVoicemail(c: Call) {
  if (V.phase !== 'idle' || !mayLeave(c)) return
  V.phase = 'offer'
  V.call = c
  changed()
}

export async function startVoicemail(c: Call) {
  await silence()
  const mine = ++run
  forget()
  V.call = c
  V.phase = 'starting'
  V.note = ''
  for (const el of document.querySelectorAll('audio')) if (!el.srcObject) el.pause() // or it records itself
  changed()
  let stream: MediaStream | null = null
  let ctx: AudioContext | null = null
  const release = () => {
    stream?.getTracks().forEach((t) => t.stop())
    void ctx?.close().catch(() => {})
  }
  try {
    stream = await navigator.mediaDevices.getUserMedia({ audio: { echoCancellation: false, noiseSuppression: true, autoGainControl: true } })
    ctx = new AudioContext()
    await ctx.audioWorklet.addModule(new URL('./rec-worklet.js', import.meta.url))
    await ctx.resume()
  } catch {
    release()
    if (mine !== run) return
    V.phase = 'offer'
    V.note = 'Couldn’t use your microphone. Check the browser’s permission.'
    changed()
    return
  }
  if (mine !== run) return release() // closed while the browser asked
  const down = new Downsampler(ctx.sampleRate)
  const tap = new AudioWorkletNode(ctx, 'tap', { numberOfOutputs: 0 })
  const add = (c: Int16Array) => {
    const room = VM_MAX * WAV_RATE - samples
    if (room <= 0) return
    const part = c.length > room ? c.subarray(0, room) : c
    chunks.push(part)
    samples += part.length
    V.seconds = samples / WAV_RATE
    V.level = loudness(part)
    changed()
    if (samples >= VM_MAX * WAV_RATE) void finish('That’s the longest a message can be.')
  }
  let ended = () => {}
  const over = new Promise<void>((r) => (ended = r))
  tap.port.onmessage = (ev: MessageEvent<Float32Array | null>) => {
    if (ev.data) return add(down.push(ev.data))
    add(down.end())
    ended()
  }
  ctx.createMediaStreamSource(stream).connect(tap)
  stream.getAudioTracks()[0].onended = () => void finish('The microphone was disconnected.')
  stopMic = async () => {
    stopMic = null
    stream!.getTracks().forEach((t) => t.stop())
    tap.port.postMessage('stop')
    await Promise.race([over, new Promise((r) => setTimeout(r, 500))])
    release()
  }
  V.phase = 'recording'
  changed()
}

async function silence() {
  await stopMic?.()
}

/** Stop recording and offer to listen, redo or send. */
export async function finish(note = '') {
  if (V.phase !== 'recording') return
  V.phase = 'review'
  V.note = note
  V.level = 0
  changed()
  await silence()
  if (V.phase !== 'review') return
  if (samples < WAV_RATE / 2) {
    forget()
    V.phase = 'offer'
    V.note = note || 'That was too short to send.'
  } else V.url = URL.createObjectURL(blob())
  changed()
}

const blob = () => new Blob([wavFile(chunks)], { type: 'audio/wav' })

function forget() {
  if (V.url) URL.revokeObjectURL(V.url)
  V.url = ''
  V.seconds = 0
  V.level = 0
  chunks = []
  samples = 0
}

/** Close without sending. */
export function cancelVoicemail() {
  run++
  V.phase = 'idle'
  V.call = null
  V.note = ''
  forget()
  void silence()
  changed()
}

export function sendVoicemail() {
  const c = V.call
  if (!c || V.phase !== 'review' || !samples) return
  send({
    conv: c.conv,
    text: '',
    persist: true,
    file: new File([blob()], 'Voicemail.wav', { type: 'audio/wav' }),
    voicemail: { call: c.id, seconds: Math.max(1, Math.round(samples / WAV_RATE)) },
  })
  cancelVoicemail()
}

/** Out of sight the microphone is off: what was said so far waits to be heard and sent. */
export function wentAway() {
  if (V.phase === 'recording') void finish('Stopped because you left this page.')
  else if (V.phase === 'starting') {
    run++ // the microphone, if it comes, is let go of
    V.phase = 'offer'
    changed()
  }
}
document.addEventListener('visibilitychange', () => document.visibilityState === 'hidden' && wentAway())
addEventListener('pagehide', wentAway)

/** Sign-out, or a call that starts: never keep the microphone. */
export function callTookOver() {
  if (V.phase === 'recording') void finish('Stopped because of a call.')
  else if (V.phase === 'starting' || (V.phase === 'offer' && !S.convs.has(V.call?.conv || ''))) cancelVoicemail()
}
