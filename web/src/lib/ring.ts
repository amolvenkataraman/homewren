// SPDX-License-Identifier: AGPL-3.0-or-later
//
// ring.ts: ring tones made with WebAudio (no audio files, nothing fetched).
// "incoming" is a soft two-note chime every 2 s; "ringback" (what the
// caller hears while it rings) is a quiet low tone every 4 s.
//
// Browsers only let a page make sound after the user has interacted with
// it; if that hasn't happened the incoming-call screen still shows, silently.

let ctx: AudioContext | null = null
let timer: ReturnType<typeof setInterval> | undefined

function tone(c: AudioContext, freq: number, at: number, dur: number, gain: number, to: AudioNode = c.destination) {
  const osc = c.createOscillator()
  const g = c.createGain()
  osc.type = 'sine'
  osc.frequency.value = freq
  g.gain.setValueAtTime(0, at)
  g.gain.linearRampToValueAtTime(gain, at + 0.02)
  g.gain.exponentialRampToValueAtTime(0.0001, at + dur)
  osc.connect(g).connect(to)
  osc.start(at)
  osc.stop(at + dur + 0.05)
  return osc
}

export function startRing(kind: 'incoming' | 'ringback') {
  stopRing()
  try {
    ctx = new AudioContext()
  } catch {
    return
  }
  const c = ctx
  void c.resume().catch(() => {})
  const play = () => {
    if (c.state !== 'running') return
    const t = c.currentTime + 0.02
    if (kind === 'incoming') {
      tone(c, 880, t, 0.25, 0.18)
      tone(c, 1174.7, t + 0.22, 0.4, 0.16)
      tone(c, 880, t + 0.75, 0.25, 0.14)
      tone(c, 1174.7, t + 0.97, 0.4, 0.12)
    } else {
      tone(c, 440, t, 1.2, 0.05)
      tone(c, 480, t, 1.2, 0.05)
    }
  }
  // The context may start suspended; play as soon as it runs.
  setTimeout(play, 50)
  timer = setInterval(play, kind === 'incoming' ? 2000 : 4000)
}

let dings: AudioContext | null = null
let via: { node: MediaStreamAudioDestinationNode; el: HTMLAudioElement } | null = null

type Sink = { setSinkId?: (id: string) => Promise<void> }

/** Where to play so that it comes out where the call does (sinkId, '' the default). */
async function output(c: AudioContext, sinkId: string): Promise<AudioNode> {
  const own = c as AudioContext & Sink
  if (own.setSinkId) {
    // A speaker that was unplugged: the call plays on the default one now.
    await own.setSinkId(sinkId).catch(() => own.setSinkId!(''))
    return c.destination
  }
  if (!sinkId) return c.destination
  // Browsers that can only choose the output of an <audio> element.
  if (!via) {
    via = { node: c.createMediaStreamDestination(), el: new Audio() }
    via.el.srcObject = via.node.stream
  }
  const el = via.el as HTMLAudioElement & Sink
  await el.setSinkId?.(sinkId).catch(() => el.setSinkId!(''))
  await via.el.play()
  return via.node
}

/**
 * The tone for a recording that starts (or ends, lower and once), on the
 * call's output. Resolves once it has sounded to the end, to whether it did:
 * a page the browser keeps silent must not say that its person was told
 * (§6.9).
 */
export async function recordingTone(kind: 'start' | 'end', sinkId = ''): Promise<boolean> {
  try {
    const c = (dings ??= new AudioContext())
    if (c.state !== 'running') await Promise.race([c.resume(), new Promise((r) => setTimeout(r, 500))])
    if (c.state !== 'running') return false
    const to = await output(c, sinkId)
    const t = c.currentTime + 0.02
    if (kind === 'start') tone(c, 988, t, 0.35, 0.3, to)
    const last = kind === 'start' ? tone(c, 988, t + 0.3, 0.5, 0.3, to) : tone(c, 494, t, 0.4, 0.2, to)
    const ended = new Promise<boolean>((r) => last.addEventListener('ended', () => r(true)))
    if (!(await Promise.race([ended, new Promise<boolean>((r) => setTimeout(() => r(false), 3000))]))) return false
    // What was played still has to reach the ear (long with Bluetooth).
    await new Promise((r) => setTimeout(r, 1000 * Math.min(c.outputLatency || 0, 1)))
    return c.state === 'running'
  } catch {
    return false
  }
}

export function stopRing() {
  clearInterval(timer)
  timer = undefined
  if (ctx) {
    void ctx.close().catch(() => {})
    ctx = null
  }
}
