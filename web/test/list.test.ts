// SPDX-License-Identifier: AGPL-3.0-or-later
import { test } from 'node:test'
import assert from 'node:assert/strict'
import { shownItems, toItems } from '../src/lib/list.ts'

const items = [
  { id: '1', text: 'Milk', done: true },
  { id: '2', text: 'Eggs', done: false },
  { id: '3', text: 'Bread', done: false },
]
const show = (mine: [string, object][]) => shownItems(items, new Map(mine)).map((i) => i.text + (i.done ? '*' : ''))

test('ticked items go last, the rest keep their order', () => {
  assert.deepEqual(show([]), ['Eggs', 'Bread', 'Milk*'])
})

test('my changes show at once, on top of what the server has', () => {
  assert.deepEqual(show([['2', { done: true }], ['1', { done: false }]]), ['Milk', 'Bread', 'Eggs*'])
  assert.deepEqual(show([['2', { text: 'Six eggs' }], ['3', { gone: true }]]), ['Six eggs', 'Milk*'])
  assert.deepEqual(show([['n', { text: 'Rice' }]]), ['Eggs', 'Bread', 'Rice', 'Milk*'])
})

test('a tick on an item someone removed meanwhile adds nothing', () => {
  assert.deepEqual(show([['gone', { done: true }]]), ['Eggs', 'Bread', 'Milk*'])
})

test('an item I added that has arrived is there once', () => {
  assert.deepEqual(show([['3', { text: 'Bread' }]]), ['Eggs', 'Bread', 'Milk*'])
})

test('pasted lines become items, without bullets', () => {
  assert.deepEqual(toItems('- Milk\r\n\n * Eggs \n[ ] Bread\n☐ Rice\n7-up'), ['Milk', 'Eggs', 'Bread', 'Rice', '7-up'])
})
