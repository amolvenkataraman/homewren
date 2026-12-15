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

function tone(c: AudioContext, freq: number, at: number, dur: number, gain: number) {
  const osc = c.createOscillator()
  const g = c.createGain()
  osc.type = 'sine'
  osc.frequency.value = freq
  g.gain.setValueAtTime(0, at)
  g.gain.linearRampToValueAtTime(gain, at + 0.02)
  g.gain.exponentialRampToValueAtTime(0.0001, at + dur)
  osc.connect(g).connect(c.destination)
  osc.start(at)
  osc.stop(at + dur + 0.05)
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

export function stopRing() {
  clearInterval(timer)
  timer = undefined
  if (ctx) {
    void ctx.close().catch(() => {})
    ctx = null
  }
}
