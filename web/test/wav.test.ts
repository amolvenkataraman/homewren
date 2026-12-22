// SPDX-License-Identifier: AGPL-3.0-or-later
import { test } from 'node:test'
import assert from 'node:assert/strict'
import { Downsampler, WAV_RATE, loudness, wavFile } from '../src/lib/wav.ts'

const sine = (hz: number, rate: number, secs: number) => Float32Array.from({ length: rate * secs }, (_, i) => 0.5 * Math.sin((2 * Math.PI * hz * i) / rate))
/** Amplitude of one frequency in 16 kHz samples, away from the ends. */
function amp(s: Int16Array, hz: number) {
  let re = 0
  let im = 0
  const from = 2000
  const n = 8000
  for (let i = from; i < from + n; i++) {
    re += s[i] * Math.cos((2 * Math.PI * hz * i) / WAV_RATE)
    im += s[i] * Math.sin((2 * Math.PI * hz * i) / WAV_RATE)
  }
  return (2 * Math.hypot(re, im)) / n / 32767
}
function convert(x: Float32Array, rate: number, piece: number) {
  const d = new Downsampler(rate)
  const out: number[] = []
  for (let i = 0; i < x.length; i += piece) out.push(...d.push(x.subarray(i, i + piece)))
  out.push(...d.end())
  return Int16Array.from(out)
}

test('speech frequencies pass, higher ones do not fold down', () => {
  for (const rate of [48000, 44100, 16000, 8000]) {
    const x = convert(sine(1000, rate, 1), rate, 2048)
    assert.ok(Math.abs(x.length - WAV_RATE) <= 2, `${rate}: ${x.length} samples`)
    assert.ok(Math.abs(amp(x, 1000) - 0.5) < 0.01, `${rate}: ${amp(x, 1000)}`)
  }
  const high = convert(sine(11000, 48000, 1), 48000, 2048)
  assert.ok(amp(high, 5000) < 0.005, `11 kHz folds to 5 kHz at ${amp(high, 5000)}`)
})

test('the pieces it comes in make no difference', () => {
  const x = sine(440, 44100, 1)
  assert.deepEqual(convert(x, 44100, 128), convert(x, 44100, 44100))
})

test('a WAV file', () => {
  const b = new DataView(wavFile([Int16Array.of(1, -2), Int16Array.of(300)]))
  const s = (at: number, n: number) => String.fromCharCode(...new Uint8Array(b.buffer, at, n))
  assert.deepEqual([s(0, 4), s(8, 8), s(36, 4)], ['RIFF', 'WAVEfmt ', 'data'])
  assert.deepEqual([b.getUint32(4, true), b.getUint32(24, true), b.getUint32(40, true), b.byteLength], [42, 16000, 6, 50])
  assert.deepEqual([b.getInt16(44, true), b.getInt16(46, true), b.getInt16(48, true)], [1, -2, 300])
})

test('loudness', () => {
  assert.equal(loudness(new Int16Array(10)), 0)
  assert.equal(loudness(new Int16Array(0)), 0)
  assert.ok(loudness(Int16Array.from({ length: 100 }, () => 16000)) > 0.8)
})
