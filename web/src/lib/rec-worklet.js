// SPDX-License-Identifier: AGPL-3.0-or-later
// Hands the microphone's samples to the page, mixed to one channel (voicemail.ts).
class Tap extends AudioWorkletProcessor {
  constructor() {
    super()
    this.buf = new Float32Array(2048)
    this.n = 0
    this.port.onmessage = () => {
      this.port.postMessage(this.buf.slice(0, this.n)) // the rest, then the end
      this.port.postMessage(null)
      this.done = true
    }
  }
  process(inputs) {
    const chans = inputs[0]
    if (chans.length) {
      for (let i = 0; i < chans[0].length; i++) {
        let s = 0
        for (const c of chans) s += c[i]
        this.buf[this.n++] = s / chans.length
        if (this.n === this.buf.length) {
          this.port.postMessage(this.buf.slice())
          this.n = 0
        }
      }
    }
    return !this.done
  }
}
registerProcessor('tap', Tap)
