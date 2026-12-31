// SPDX-License-Identifier: AGPL-3.0-or-later

import test from 'node:test'
import assert from 'node:assert/strict'
import { parseMarkdown } from '../src/lib/markdown.ts'

test('bold, italic, bold+italic, underline, strike, spoiler', () => {
  const r = parseMarkdown('**bold** *italic* ***both*** _under_ ~~gone~~ ||secret||')
  assert.equal(r.text, 'bold italic both under gone secret')
  assert.deepEqual(r.spans, [
    { t: 'bold', s: 0, e: 4 },
    { t: 'italic', s: 5, e: 11 },
    { t: 'bold', s: 12, e: 16 },
    { t: 'italic', s: 12, e: 16 },
    { t: 'underline', s: 17, e: 22 },
    { t: 'strike', s: 23, e: 27 },
    { t: 'spoiler', s: 28, e: 34 },
  ])
})

test('single underline ignores snake_case and URLs with underscores', () => {
  const r = parseMarkdown('foo_bar_baz https://example.com/a_b_c _ok_')
  assert.equal(r.text, 'foo_bar_baz https://example.com/a_b_c ok')
  assert.deepEqual(r.spans, [{ t: 'underline', s: 38, e: 40 }])
})

test('inline code and fenced code block keep inner markdown verbatim', () => {
  const r = parseMarkdown('run `**not bold**` then\n```ts\nconst _x_ = 1\n```')
  assert.equal(r.text, 'run **not bold** then\nconst _x_ = 1')
  assert.deepEqual(r.spans, [
    { t: 'code', s: 4, e: 16 },
    { t: 'codeblock', s: 22, e: 35, lang: 'ts' },
  ])
})
