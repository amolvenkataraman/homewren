// SPDX-License-Identifier: AGPL-3.0-or-later
import { test } from 'node:test'
import assert from 'node:assert/strict'

// Just enough WebAudio: time passes when the test says so.
class FakeContext {
  static last: FakeContext
  state = 'running'
  currentTime = 0
  sinkId = ''
  destination = {}
  oscs: { end: number; ended: (() => void)[] }[] = []
  constructor() {
    FakeContext.last = this
  }
  async resume() {}
  async close() {}
  async setSinkId(id: string) {
    this.sinkId = id
  }
  createGain() {
    return { gain: { setValueAtTime() {}, linearRampToValueAtTime() {}, exponentialRampToValueAtTime() {} }, connect: (x: unknown) => x }
  }
  createOscillator() {
    const o = { end: Infinity, ended: [] as (() => void)[] }
    this.oscs.push(o)
    return { frequency: { value: 0 }, connect: (x: unknown) => x, start() {}, stop: (at: number) => (o.end = at), addEventListener: (_: string, f: () => void) => o.ended.push(f) }
  }
  pass(to: number) {
    this.currentTime = to
    for (const o of this.oscs) if (o.end <= to) o.ended.splice(0).forEach((f) => f())
  }
}
;(globalThis as Record<string, unknown>).AudioContext = FakeContext
const { recordingTone } = await import('../src/lib/ring.ts')
const settle = () => new Promise((r) => setTimeout(r, 20))

test('a recording’s tone counts once it has sounded, on the call’s output', async () => {
  let heard: boolean | undefined
  void recordingTone('start', 'headset').then((h) => (heard = h))
  await settle()
  const c = FakeContext.last
  assert.equal(c.sinkId, 'headset')
  assert.equal(heard, undefined, 'only scheduled')
  c.pass(0.5)
  await settle()
  assert.equal(heard, undefined, 'the second note is still to come')
  c.pass(1)
  await settle()
  assert.equal(heard, true)
})

test('a tone the browser cut short wasn’t heard', async () => {
  let heard: boolean | undefined
  void recordingTone('start', '').then((h) => (heard = h))
  await settle()
  const c = FakeContext.last
  c.state = 'suspended'
  c.pass(5)
  await settle()
  assert.equal(heard, false)
})

test('an unplugged speaker: the tone plays on the default output', async () => {
  const proto = FakeContext.prototype
  const real = proto.setSinkId
  proto.setSinkId = async function (id: string) {
    if (id === 'gone') throw new Error('NotFoundError')
    this.sinkId = id
  }
  const c = FakeContext.last
  c.state = 'running' // the test before left it suspended
  let heard: boolean | undefined
  void recordingTone('start', 'gone').then((h) => (heard = h))
  await settle()
  c.pass(c.currentTime + 2)
  await settle()
  proto.setSinkId = real
  assert.equal(heard, true)
  assert.equal(c.sinkId, '')
})
