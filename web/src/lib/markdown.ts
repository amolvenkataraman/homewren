// SPDX-License-Identifier: AGPL-3.0-or-later
//
// markdown.ts: Discord-style Markdown parser -> plain text + HFCP codepoint spans.
// No runtime imports so `npm test` runs it under plain Node.
//
// Supported syntax:
//   ```lang\n...\n```  fenced code block (verbatim)
//   `...`              inline code (verbatim)
//   ***...***          bold + italic
//   **...**            bold
//   *...*              italic
//   _..._              underline (single underscore, word-boundary only)
//   ~~...~~            strikethrough
//   ||...||            spoiler

import type { Span, SpanType } from './types'

const URL_RE = /^(?:https?:\/\/|mailto:)[^\s<>"]+/i
const WORD_CHAR = /[A-Za-z0-9_]/

function cpLen(s: string): number {
  let n = 0
  for (let i = 0; i < s.length; i++) {
    const c = s.charCodeAt(i)
    if (c >= 0xd800 && c <= 0xdbff && i + 1 < s.length) i++
    n++
  }
  return n
}

interface Out {
  buf: string
  cp: number
  spans: Span[]
}

function appendPlain(out: Out, s: string) {
  if (!s) return
  out.buf += s
  out.cp += cpLen(s)
}

function findClose(src: string, from: number, delim: string, allowNewline: boolean): number {
  let i = from
  while (i <= src.length - delim.length) {
    if (!allowNewline && src[i] === '\n') return -1
    if (src[i] === '\\' && i + 1 < src.length) {
      i += 2
      continue
    }
    if (src.startsWith(delim, i)) {
      // For single '*', don't match inside '**' unless we're looking for '**' or '***'.
      if (delim === '*' && src[i + 1] === '*') {
        // Skip past '**' if it opens a nested bold inside italic; otherwise check if this is the end of '***'.
        if (src[i + 2] === '*') return i
        i += 2
        continue
      }
      if (delim === '_' && src[i + 1] === '_') {
        i += 2
        continue
      }
      return i
    }
    i++
  }
  return -1
}

function parseInline(src: string, out: Out) {
  let i = 0
  while (i < src.length) {
    // 1. Escaped markdown punctuation: \* \_ \~ \| \`
    if (src[i] === '\\' && i + 1 < src.length && '*_~|`\\'.includes(src[i + 1])) {
      appendPlain(out, src[i + 1])
      i += 2
      continue
    }

    // 2. Fenced code block: ```[lang]\n...\n``` or ```...```
    if (src.startsWith('```', i)) {
      const close = src.indexOf('```', i + 3)
      if (close !== -1) {
        let inner = src.slice(i + 3, close)
        let lang: string | undefined
        const nl = inner.indexOf('\n')
        if (nl !== -1) {
          const firstLine = inner.slice(0, nl).trim()
          if (firstLine && /^[a-zA-Z0-9_+#.-]{1,32}$/.test(firstLine)) {
            lang = firstLine
            inner = inner.slice(nl + 1)
          } else if (firstLine === '') {
            inner = inner.slice(nl + 1)
          }
        }
        if (inner.endsWith('\n')) inner = inner.slice(0, -1)
        if (inner.length > 0) {
          const s = out.cp
          appendPlain(out, inner)
          const sp: Span = { t: 'codeblock', s, e: out.cp }
          if (lang) sp.lang = lang
          out.spans.push(sp)
          i = close + 3
          continue
        }
      }
    }

    // 3. Inline code: `...` (single line, verbatim)
    if (src[i] === '`') {
      const close = src.indexOf('`', i + 1)
      if (close > i + 1 && !src.slice(i + 1, close).includes('\n')) {
        const inner = src.slice(i + 1, close)
        const s = out.cp
        appendPlain(out, inner)
        out.spans.push({ t: 'code', s, e: out.cp })
        i = close + 1
        continue
      }
    }

    // 4. Protect URLs so underscores/stars inside URLs aren't parsed as formatting.
    if ((src[i] === 'h' || src[i] === 'H' || src[i] === 'm' || src[i] === 'M') && (i === 0 || /\s|[([{"'<]/.test(src[i - 1]))) {
      const m = URL_RE.exec(src.slice(i))
      if (m) {
        appendPlain(out, m[0])
        i += m[0].length
        continue
      }
    }

    // 5. Bold + Italic: ***...***
    if (src.startsWith('***', i) && src[i + 3] && !/\s/.test(src[i + 3])) {
      const close = findClose(src, i + 3, '***', true)
      if (close > i + 3 && !/\s/.test(src[close - 1])) {
        const s = out.cp
        parseInline(src.slice(i + 3, close), out)
        if (out.cp > s) {
          out.spans.push({ t: 'bold', s, e: out.cp })
          out.spans.push({ t: 'italic', s, e: out.cp })
        }
        i = close + 3
        continue
      }
    }

    // 6. Bold: **...**
    if (src.startsWith('**', i) && src[i + 2] && src[i + 2] !== '*' && !/\s/.test(src[i + 2])) {
      const close = findClose(src, i + 2, '**', true)
      if (close > i + 2 && !/\s/.test(src[close - 1])) {
        const s = out.cp
        parseInline(src.slice(i + 2, close), out)
        if (out.cp > s) out.spans.push({ t: 'bold', s, e: out.cp })
        i = close + 2
        continue
      }
    }

    // 7. Italic: *...*
    if (src[i] === '*' && src[i + 1] && src[i + 1] !== '*' && !/\s/.test(src[i + 1])) {
      const close = findClose(src, i + 1, '*', false)
      if (close > i + 1 && !/\s/.test(src[close - 1])) {
        const s = out.cp
        parseInline(src.slice(i + 1, close), out)
        if (out.cp > s) out.spans.push({ t: 'italic', s, e: out.cp })
        i = close + 1
        continue
      }
    }

    // 8. Single underline: _..._ (word-boundary only; ignores __double__ and foo_bar_baz)
    if (
      src[i] === '_' &&
      src[i + 1] &&
      src[i + 1] !== '_' &&
      !/\s/.test(src[i + 1]) &&
      (i === 0 || !WORD_CHAR.test(src[i - 1]))
    ) {
      const close = findClose(src, i + 1, '_', false)
      if (
        close > i + 1 &&
        !/\s/.test(src[close - 1]) &&
        src[close - 1] !== '_' &&
        (close + 1 >= src.length || !WORD_CHAR.test(src[close + 1]))
      ) {
        const s = out.cp
        parseInline(src.slice(i + 1, close), out)
        if (out.cp > s) out.spans.push({ t: 'underline', s, e: out.cp })
        i = close + 1
        continue
      }
    }

    // 9. Strikethrough: ~~...~~ and Spoiler: ||...||
    const pair: [string, SpanType] | null = src.startsWith('~~', i)
      ? ['~~', 'strike']
      : src.startsWith('||', i)
        ? ['||', 'spoiler']
        : null
    if (pair && src[i + 2] && src[i + 2] !== pair[0][0]) {
      const close = findClose(src, i + 2, pair[0], true)
      if (close > i + 2) {
        const s = out.cp
        parseInline(src.slice(i + 2, close), out)
        if (out.cp > s) out.spans.push({ t: pair[1], s, e: out.cp })
        i = close + 2
        continue
      }
    }

    // Plain character (handle surrogate pairs together)
    const c = src.charCodeAt(i)
    if (c >= 0xd800 && c <= 0xdbff && i + 1 < src.length) {
      out.buf += src.slice(i, i + 2)
      out.cp += 1
      i += 2
    } else {
      out.buf += src[i]
      out.cp += 1
      i += 1
    }
  }
}

export function parseMarkdown(input: string): { text: string; spans: Span[] } {
  const out: Out = { buf: '', cp: 0, spans: [] }
  parseInline(input, out)
  return { text: out.buf, spans: out.spans }
}
