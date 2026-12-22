// SPDX-License-Identifier: AGPL-3.0-or-later
//
// wav.ts: turns microphone samples into the file a voicemail is sent as
// (spec §6.9): WAV, 16-bit PCM, 16 kHz, mono. Every browser, Android and iOS
// plays it with nothing to install, which no compressed format recorded by
// browsers can say; three minutes are 5.8 MB.
//
// No imports, so `npm test` runs it under plain Node.

export const WAV_RATE = 16000

/** Half the filter's length, in output samples. */
const HALF = 16

/** Changes samples from the microphone's rate to 16 kHz as they come, with a low-pass filter first (windowed sinc) so nothing aliases. */
export class Downsampler {
  private step: number
  private half: number
  private cut: number
  private buf: Float32Array = new Float32Array(0)
  /** Position in `buf` of the next output sample. */
  private pos: number

  constructor(from: number, to = WAV_RATE) {
    this.step = from / to
    this.cut = Math.min(1, to / from) * 0.94
    this.half = Math.ceil(HALF * Math.max(1, this.step))
    this.buf = new Float32Array(this.half) // silence before the start
    this.pos = this.half
  }

  push(input: Float32Array): Int16Array {
    const buf = new Float32Array(this.buf.length + input.length)
    buf.set(this.buf)
    buf.set(input, this.buf.length)
    const out: number[] = []
    let pos = this.pos
    for (; pos + this.half < buf.length; pos += this.step) out.push(this.at(buf, pos))
    const keep = Math.max(0, Math.floor(pos) - this.half)
    this.buf = buf.slice(keep)
    this.pos = pos - keep
    return Int16Array.from(out)
  }

  /** The last few samples, still inside the filter. */
  end(): Int16Array {
    return this.push(new Float32Array(this.half + 1))
  }

  private at(buf: Float32Array, pos: number): number {
    const from = Math.max(0, Math.ceil(pos - this.half))
    const to = Math.min(buf.length - 1, Math.floor(pos + this.half))
    let sum = 0
    let norm = 0
    for (let i = from; i <= to; i++) {
      const x = i - pos
      const s = x * this.cut * Math.PI
      const w = (s === 0 ? 1 : Math.sin(s) / s) * (0.5 + 0.5 * Math.cos((Math.PI * x) / (this.half + 1)))
      sum += buf[i] * w
      norm += w
    }
    return Math.max(-32768, Math.min(32767, Math.round((sum / norm) * 32767)))
  }
}

/** A WAV file from 16-bit mono samples. */
export function wavFile(chunks: Int16Array[], rate = WAV_RATE): ArrayBuffer {
  const n = chunks.reduce((a, c) => a + c.length, 0)
  const b = new ArrayBuffer(44 + n * 2)
  const v = new DataView(b)
  const text = (at: number, s: string) => [...s].forEach((c, i) => v.setUint8(at + i, c.charCodeAt(0)))
  text(0, 'RIFF')
  v.setUint32(4, 36 + n * 2, true)
  text(8, 'WAVEfmt ')
  v.setUint32(16, 16, true)
  v.setUint16(20, 1, true) // PCM
  v.setUint16(22, 1, true) // mono
  v.setUint32(24, rate, true)
  v.setUint32(28, rate * 2, true)
  v.setUint16(32, 2, true)
  v.setUint16(34, 16, true)
  text(36, 'data')
  v.setUint32(40, n * 2, true)
  let at = 44
  for (const c of chunks) for (const s of c) (v.setInt16(at, s, true), (at += 2))
  return b
}

/** How loud a piece is, 0 to 1 on a scale that suits a meter (−50 dB to 0). */
export function loudness(c: Int16Array): number {
  if (!c.length) return 0
  let sum = 0
  for (const s of c) sum += s * s
  const db = 20 * Math.log10(Math.sqrt(sum / c.length) / 32768 || 1e-9)
  return Math.max(0, Math.min(1, (db + 50) / 50))
}
