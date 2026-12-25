// SPDX-License-Identifier: AGPL-3.0-or-later
import { test } from 'node:test'
import assert from 'node:assert/strict'
import { groupByDay, matchChoices, parseDay, parseSearch, pieces, searchQuery, type Filters } from '../src/lib/search.ts'

const now = new Date(2026, 11, 25, 9, 30) // a Friday
const people = [{ id: 'me', name: 'Me', also: 'meera' }, { id: 'paati', name: 'Paati', also: 'paati' }, { id: 'arjun', name: 'Arjun Rao', also: 'arjun' }, { id: 'jose', name: 'José', also: 'jl' }]
const convs = [{ id: 'c_1', name: 'Family' }, { id: 'c_2', name: 'Chennai in February' }]
const parse = (s: string, given: Filters = {}, enter = false) => parseSearch(s, given, { people, convs }, now, enter)

test('filters are taken out of what is typed once they are finished', () => {
  assert.deepEqual(parse('from:Paati '), { text: '', filters: { from: 'paati' }, open: null })
  assert.deepEqual(parse('mango from:paa has:picture chutney'), { text: 'mango chutney', filters: { from: 'paati', has: 'image' }, open: null })
  assert.deepEqual(parse('from:me in:"Chennai in" fees'), { text: 'fees', filters: { from: 'me', conv: 'c_2' }, open: null })
  assert.deepEqual(parse('from:jose x').filters, { from: 'jose' })
  assert.deepEqual(parse('from:rao', {}, true).filters, { from: 'arjun' })
  assert.deepEqual(parse('hi before:2026-12-01 x').filters, { before: '2026-12-01' })
  assert.deepEqual(parse('on:yesterday x').filters, { after: '2026-12-24', before: '2026-12-25' })
  assert.deepEqual(parse('since:2025 x', { has: 'link' }).filters, { has: 'link', after: '2025-01-01' })
})

test('until then the box offers choices, and searches for the rest', () => {
  assert.deepEqual(parse('mango from:pa'), { text: 'mango ', filters: {}, open: { key: 'from', q: 'pa' } })
  assert.deepEqual(parse('has:'), { text: '', filters: {}, open: { key: 'has', q: '' } })
  assert.deepEqual(parse('from:zoe mango').open, { key: 'from', q: 'zoe' })
  assert.deepEqual(parse('after:someday x').open, { key: 'when', q: 'someday' })
})

test('ordinary text stays as it is typed', () => {
  for (const s of ['see you at 7', 'time: 10:30', 'https://x.org/from:me', 'infrom:paati x', 'two  words'.replace('  ', ' '), 'trailing '])
    assert.deepEqual(parse(s), { text: s, filters: {}, open: null })
})

test('days', () => {
  assert.deepEqual(parseDay('today', now), { start: '2026-12-25', end: '2026-12-26' })
  assert.deepEqual(parseDay('fri', now), { start: '2026-12-25', end: '2026-12-26' })
  assert.deepEqual(parseDay('Monday', now), { start: '2026-12-21', end: '2026-12-22' })
  assert.deepEqual(parseDay('march', now), { start: '2026-03-01', end: '2026-04-01' })
  assert.deepEqual(parseDay('december', now), { start: '2026-12-01', end: '2027-01-01' })
  assert.deepEqual(parseDay('jan', new Date(2027, 0, 5)), { start: '2027-01-01', end: '2027-02-01' })
  assert.deepEqual(parseDay('2025-3', now), { start: '2025-03-01', end: '2025-04-01' })
  assert.deepEqual(parseDay('2024-02-29', now), { start: '2024-02-29', end: '2024-03-01' })
  for (const bad of ['2025-02-30', '2025-13', '12', 'soon', '']) assert.equal(parseDay(bad, now), null, bad)
})

test('people: whole names before beginnings', () => {
  const all = [{ id: '1', name: 'Leonora' }, { id: '2', name: 'Leo' }]
  assert.deepEqual(matchChoices(all, 'leo').map((c) => c.id), ['2', '1'])
})

test('what the server is asked', () => {
  const q = searchQuery('mango ', { from: 'paati', after: '2026-12-24' })
  assert.equal(q.q, 'mango')
  assert.equal(q.similar, 'true')
  assert.equal(q.after, new Date(2026, 11, 24).toISOString())
  assert.equal(searchQuery('', { has: 'link' }).similar, undefined)
})

test('results by day, other spellings apart', () => {
  const m = (id: string, d: number, h: number) => ({ id, ts: { recv: new Date(2026, 11, d, h).toISOString() } })
  const g = groupByDay([m('a', 25, 9), m('b', 25, 1), m('c', 24, 23), m('d', 25, 8)], [{}, {}, {}, { similar: true }])
  assert.deepEqual(g.exact.map((x) => [x.day, x.hits.map((h) => h.m.id)]), [['2026-12-25', ['a', 'b']], ['2026-12-24', ['c']]])
  assert.deepEqual(g.similar.map((x) => x.day), ['2026-12-25'])
})

test('marked pieces: code points, and a long text starts near the first', () => {
  assert.deepEqual(pieces('👍 the house', [[6, 11]]), [{ t: '👍 the ', on: false }, { t: 'house', on: true }])
  const long = 'word '.repeat(40) + 'house here'
  const p = pieces(long, [[200, 205]])
  assert.equal(p[0].t, '…')
  assert.ok(p[1].t.length <= 40 && p[1].t.startsWith('word'))
  assert.deepEqual(p.slice(2), [{ t: 'house', on: true }, { t: ' here', on: false }])
  assert.deepEqual(pieces('abc', [[2, 9]]), [{ t: 'abc', on: false }])
})
