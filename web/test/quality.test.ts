// SPDX-License-Identifier: AGPL-3.0-or-later
import { test } from 'node:test'
import assert from 'node:assert/strict'
import { qualityText, readQuality, smallEncoding } from '../src/lib/quality.ts'

test('a call.quality frame', () => {
  assert.deepEqual(readQuality({ you: { level: 1 }, people: [{ device: 'd_1', level: 3 }, { device: 'd_2', level: 1 }], paused: ['5'] }), {
    you: 1,
    people: { d_1: 3, d_2: 1 },
    paused: ['5'],
  })
})

test('what it doesn’t say, or says oddly, is unknown rather than good', () => {
  assert.deepEqual(readQuality({}), { you: undefined, people: {}, paused: [] })
  assert.deepEqual(readQuality({ you: { level: 9 }, people: [null, { device: 'd_1', level: 'good' }, { level: 3 }], paused: [5, '6'] }), { you: undefined, people: {}, paused: ['6'] })
})

test('words and sizes', () => {
  assert.equal(qualityText(3), 'Good connection')
  assert.equal(qualityText(1, 'Grace'), 'Grace: weak connection')
  assert.equal(smallEncoding(75).maxBitrate, 75000)
  assert.equal(smallEncoding(1e9).maxBitrate, 300000)
})
