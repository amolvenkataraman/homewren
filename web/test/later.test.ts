// SPDX-License-Identifier: AGPL-3.0-or-later
import { test } from 'node:test'
import assert from 'node:assert/strict'
import { fmtWhen, quickTimes, timeError, toInput } from '../src/lib/later.ts'

const labels = (now: Date) => quickTimes(now).map((q) => `${q.label} ${toInput(q.at)}`)

test('quick times: round, in the future, none twice', () => {
  // A Friday.
  assert.deepEqual(labels(new Date(2026, 11, 25, 9, 2)), ['In an hour 2026-12-25T10:05', 'This evening 2026-12-25T18:00', 'Tomorrow morning 2026-12-26T08:00', 'Monday morning 2026-12-28T08:00'])
  // Late on a Sunday: no evening left, and tomorrow is Monday.
  assert.deepEqual(labels(new Date(2026, 11, 27, 22, 0)), ['In an hour 2026-12-27T23:00', 'Tomorrow morning 2026-12-28T08:00'])
  // On a Monday, "Monday" is next week's.
  assert.equal(labels(new Date(2026, 11, 28, 7, 0)).at(-1), 'Monday morning 2027-01-04T08:00')
})

test('a chosen time must be there, ahead, and within a year', () => {
  const now = new Date(2026, 11, 25, 9, 0)
  assert.equal(timeError('2026-12-25T09:01', now), '')
  for (const bad of ['', 'x', '2026-12-25T09:00', '2028-01-01T00:00']) assert.ok(timeError(bad, now), bad)
})

test('when it goes, in words', () => {
  const now = new Date(2026, 11, 31, 9, 0)
  assert.match(fmtWhen(new Date(2026, 11, 31, 18, 0).toISOString(), now, 'en-GB'), /^today 18:00$/)
  assert.match(fmtWhen(new Date(2027, 0, 1, 8, 0).toISOString(), now, 'en-GB'), /^tomorrow 0?8:00$/)
  assert.match(fmtWhen(new Date(2027, 0, 9, 8, 0).toISOString(), now, 'en-US'), /^Sat, Jan 9, 8:00/)
})
