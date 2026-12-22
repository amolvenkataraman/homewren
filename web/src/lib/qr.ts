// SPDX-License-Identifier: AGPL-3.0-or-later
//
// qr.ts: a small QR code encoder (ISO/IEC 18004) for pairing codes: byte
// mode, error correction level M, versions 1 to 15. Written here so no
// library or service ever sees the code.

// Per version, level M: [error correction bytes per block, blocks of group 1, data bytes in each, blocks of group 2].
// Group 2 blocks hold one data byte more.
const M: [number, number, number, number][] = [
  [10, 1, 16, 0], [16, 1, 28, 0], [26, 1, 44, 0], [18, 2, 32, 0], [24, 2, 43, 0],
  [16, 4, 27, 0], [18, 4, 31, 0], [22, 2, 38, 2], [22, 3, 36, 2], [26, 4, 43, 1],
  [30, 1, 50, 4], [22, 6, 36, 2], [22, 8, 37, 1], [24, 4, 40, 5], [24, 5, 41, 5],
]
const ALIGN: number[][] = [
  [], [6, 18], [6, 22], [6, 26], [6, 30], [6, 34], [6, 22, 38], [6, 24, 42], [6, 26, 46], [6, 28, 50],
  [6, 30, 54], [6, 32, 58], [6, 34, 62], [6, 26, 46, 66], [6, 26, 48, 70],
]

const EXP = new Uint8Array(512)
const LOG = new Uint8Array(256)
for (let i = 0, x = 1; i < 255; i++) {
  EXP[i] = EXP[i + 255] = x
  LOG[x] = i
  x = x & 128 ? (x << 1) ^ 0x11d : x << 1
}
const mul = (a: number, b: number) => (a && b ? EXP[LOG[a] + LOG[b]] : 0)

/** Reed-Solomon error correction bytes for one block. */
function ecc(data: number[], n: number): number[] {
  let gen = [1]
  for (let i = 0; i < n; i++) {
    const next: number[] = new Array(gen.length + 1).fill(0)
    gen.forEach((g, j) => {
      next[j] ^= g
      next[j + 1] ^= mul(g, EXP[i])
    })
    gen = next
  }
  const rem: number[] = [...data, ...new Array(n).fill(0)]
  for (let i = 0; i < data.length; i++) {
    const f = rem[i]
    if (f) gen.forEach((g, j) => (rem[i + j] ^= mul(g, f)))
  }
  return rem.slice(data.length)
}

/** Version and format information with their check bits. */
function bch(value: number, poly: number, bits: number): number {
  let r = value << bits
  for (let i = 31; i >= bits; i--) if ((r >>> i) & 1) r ^= poly << (i - bits)
  return (value << bits) | r
}

const MASKS: ((r: number, c: number) => boolean)[] = [
  (r, c) => (r + c) % 2 === 0,
  (r) => r % 2 === 0,
  (_, c) => c % 3 === 0,
  (r, c) => (r + c) % 3 === 0,
  (r, c) => ((r >> 1) + Math.floor(c / 3)) % 2 === 0,
  (r, c) => ((r * c) % 2) + ((r * c) % 3) === 0,
  (r, c) => (((r * c) % 2) + ((r * c) % 3)) % 2 === 0,
  (r, c) => (((r + c) % 2) + ((r * c) % 3)) % 2 === 0,
]

/** The QR code for text as rows of dark modules (no quiet zone). Throws when it is too long. */
export function qr(text: string): boolean[][] {
  const bytes = new TextEncoder().encode(text)
  let v = 1
  let capacity = 0
  for (; v <= M.length; v++) {
    const [, b1, d1, b2] = M[v - 1]
    capacity = b1 * d1 + b2 * (d1 + 1)
    if (4 + (v < 10 ? 8 : 16) + bytes.length * 8 <= capacity * 8) break
  }
  if (v > M.length) throw new Error('Too long for a QR code.')

  // Data bits: mode, length, bytes, terminator, padding.
  const bits: number[] = []
  const put = (n: number, len: number) => {
    for (let i = len - 1; i >= 0; i--) bits.push((n >> i) & 1)
  }
  put(4, 4)
  put(bytes.length, v < 10 ? 8 : 16)
  for (const b of bytes) put(b, 8)
  put(0, Math.min(4, capacity * 8 - bits.length))
  while (bits.length % 8) bits.push(0)
  const data: number[] = []
  for (let i = 0; i < bits.length; i += 8) data.push(parseInt(bits.slice(i, i + 8).join(''), 2))
  for (let pad = 0xec; data.length < capacity; pad ^= 0xec ^ 0x11) data.push(pad)

  // Blocks, interleaved.
  const [ne, b1, d1, b2] = M[v - 1]
  const blocks: number[][] = []
  for (let i = 0, at = 0; i < b1 + b2; i++) {
    const n = i < b1 ? d1 : d1 + 1
    blocks.push(data.slice(at, at + n))
    at += n
  }
  const checks = blocks.map((b) => ecc(b, ne))
  const stream: number[] = []
  for (let i = 0; i <= d1; i++) for (const b of blocks) if (i < b.length) stream.push(b[i])
  for (let i = 0; i < ne; i++) for (const c of checks) stream.push(c[i])

  // The fixed patterns.
  const size = 17 + 4 * v
  const grid = (): boolean[][] => Array.from({ length: size }, () => new Array<boolean>(size).fill(false))
  const dark = grid()
  const fixed = grid()
  const set = (r: number, c: number, on: boolean) => {
    if (r < 0 || c < 0 || r >= size || c >= size) return
    dark[r][c] = on
    fixed[r][c] = true
  }
  for (let i = 0; i < size; i++) {
    set(6, i, i % 2 === 0)
    set(i, 6, i % 2 === 0)
  }
  for (const [r0, c0] of [[0, 0], [0, size - 7], [size - 7, 0]])
    for (let r = -1; r <= 7; r++)
      for (let c = -1; c <= 7; c++) {
        const ring = Math.max(Math.abs(r - 3), Math.abs(c - 3))
        set(r0 + r, c0 + c, ring !== 2 && ring <= 3)
      }
  const al = ALIGN[v - 1]
  for (const r0 of al)
    for (const c0 of al) {
      if ((r0 === 6 && (c0 === 6 || c0 === size - 7)) || (r0 === size - 7 && c0 === 6)) continue // the finders
      for (let r = -2; r <= 2; r++) for (let c = -2; c <= 2; c++) set(r0 + r, c0 + c, Math.max(Math.abs(r), Math.abs(c)) !== 1)
    }
  const format = (mask: number) => {
    const f = bch(mask, 0x537, 10) ^ 0x5412 // level M is 00
    for (let i = 0; i < 15; i++) {
      const on = ((f >> i) & 1) === 1
      // Around the top left finder, then split between the other two.
      if (i < 6) set(i, 8, on)
      else if (i < 8) set(i + 1, 8, on)
      else if (i === 8) set(8, 7, on)
      else set(8, 14 - i, on)
      if (i < 8) set(8, size - 1 - i, on)
      else set(size - 15 + i, 8, on)
    }
    set(size - 8, 8, true)
  }
  format(0)
  if (v >= 7) {
    const f = bch(v, 0x1f25, 12)
    for (let i = 0; i < 18; i++) {
      const on = ((f >> i) & 1) === 1
      const a = Math.floor(i / 3)
      const b = size - 11 + (i % 3)
      set(a, b, on)
      set(b, a, on)
    }
  }

  // The data, two columns at a time from the right, up and down.
  let k = 0
  for (let right = size - 1, up = true; right > 0; right -= 2, up = !up) {
    if (right === 6) right = 5
    for (let i = 0; i < size; i++) {
      const r = up ? size - 1 - i : i
      for (const c of [right, right - 1]) {
        if (fixed[r][c]) continue
        dark[r][c] = k < stream.length * 8 && ((stream[k >> 3] >> (7 - (k & 7))) & 1) === 1
        k++
      }
    }
  }

  // The mask that reads best.
  let best = dark
  let least = Infinity
  MASKS.forEach((m, i) => {
    format(i)
    const out = dark.map((row, r) => row.map((on, c) => (fixed[r][c] ? on : on !== m(r, c))))
    const p = penalty(out)
    if (p < least) {
      least = p
      best = out
    }
  })
  return best
}

function penalty(q: boolean[][]): number {
  const n = q.length
  let p = 0
  let on = 0
  const lines = [...q, ...q.map((_, c) => q.map((row) => row[c]))]
  for (const l of lines) {
    for (let i = 0, run = 0; i < n; i++) {
      run = i && l[i] === l[i - 1] ? run + 1 : 1
      if (run === 5) p += 3
      else if (run > 5) p++
    }
    const s = l.map((x) => (x ? '1' : '0')).join('')
    for (const bad of ['10111010000', '00001011101']) for (let i = s.indexOf(bad); i >= 0; i = s.indexOf(bad, i + 1)) p += 40
  }
  for (let r = 0; r < n; r++)
    for (let c = 0; c < n; c++) {
      if (q[r][c]) on++
      if (r && c && q[r][c] === q[r - 1][c] && q[r][c] === q[r][c - 1] && q[r][c] === q[r - 1][c - 1]) p += 3
    }
  return p + Math.floor(Math.abs((on * 20) / (n * n) - 10)) * 10
}
