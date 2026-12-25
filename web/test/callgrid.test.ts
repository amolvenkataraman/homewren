// SPDX-License-Identifier: AGPL-3.0-or-later
import { test } from 'node:test'
import assert from 'node:assert/strict'
import { phoneGrid, stageGrid } from '../src/lib/callgrid.ts'

// Three people used to leave an empty quarter: the last row must be filled or centred.
test('three people fill the call, with no empty quarter', () => {
  const s = stageGrid(3)
  assert.match(s.grid, /@3xl\/stage:grid-cols-3/, 'side by side when there is room')
  assert.equal(s.tile(0), '')
  assert.match(s.tile(2), /^col-span-2 @3xl\/stage:col-span-1$/, 'else the third is as wide as the two above')
  const p = phoneGrid(3)
  assert.equal(p.tile(2), 'col-span-2')
  assert.equal(p.tile(1), '')
})

test('a short last row is centred on the stage', () => {
  const starts = (n: number) => [...Array(n).keys()].map((i) => /col-start-(\d)/.exec(stageGrid(n).tile(i))?.[1] || '')
  assert.deepEqual(starts(5), ['', '', '', '2', ''])
  assert.deepEqual(starts(6), ['', '', '', '', '', ''])
  assert.deepEqual(starts(7), ['', '', '', '', '', '', '3'])
  assert.deepEqual(starts(8), ['', '', '', '', '', '', '2', ''])
})

test('one, two and four people as before', () => {
  assert.equal(stageGrid(1).grid, 'grid-cols-1')
  assert.equal(stageGrid(2).grid, 'grid-cols-2')
  assert.equal(stageGrid(4).grid, 'grid-cols-2')
  for (const n of [1, 2, 4]) for (let i = 0; i < n; i++) assert.equal(stageGrid(n).tile(i) + phoneGrid(n).tile(i), '')
})
