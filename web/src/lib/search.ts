// SPDX-License-Identifier: AGPL-3.0-or-later
//
// search.ts: what is typed in the search box, and what comes back (spec §7,
// GET /search). `from:Alice has:picture mango` is the text "mango" and two
// filters, which the box then shows as chips. No imports from the store, so
// it can be tested on its own.

export type HasKind = 'image' | 'video' | 'file' | 'link' | 'voicemail'

export interface Filters {
  /** An address, or "me". */
  from?: string
  conv?: string
  has?: HasKind
  /** From this day on, and before this day: local midnights, as days "2026-12-24". */
  after?: string
  before?: string
}
export type FilterKey = 'from' | 'in' | 'has' | 'when'

export interface Choice {
  id: string
  name: string
  /** Other things it may be called, such as the username. */
  also?: string
}

export const HAS: { id: HasKind; name: string; also: string }[] = [
  { id: 'image', name: 'Picture', also: 'image photo pictures photos images pic' },
  { id: 'video', name: 'Video', also: 'videos film' },
  { id: 'file', name: 'File', also: 'files document documents attachment pdf' },
  { id: 'link', name: 'Link', also: 'links url website' },
  { id: 'voicemail', name: 'Voicemail', also: 'voicemails voice' },
]

const pad = (n: number) => String(n).padStart(2, '0')
export const dayOf = (d: Date) => `${d.getFullYear()}-${pad(d.getMonth() + 1)}-${pad(d.getDate())}`
/** The day n days after day. */
export function addDays(day: string, n: number): string {
  const [y, m, d] = day.split('-').map(Number)
  return dayOf(new Date(y, m - 1, d + n))
}
/** Local midnight at the start of a day, as the server wants it. */
export function instant(day: string): string {
  const [y, m, d] = day.split('-').map(Number)
  return new Date(y, m - 1, d).toISOString()
}

const MONTHS = ['january', 'february', 'march', 'april', 'may', 'june', 'july', 'august', 'september', 'october', 'november', 'december']
const WEEKDAYS = ['sunday', 'monday', 'tuesday', 'wednesday', 'thursday', 'friday', 'saturday']

/** "2025", "2025-03", "2025-03-09", "march", "yesterday", "monday": the first day and the day after the last. */
export function parseDay(s: string, now: Date): { start: string; end: string } | null {
  const t = s.toLowerCase()
  const today = dayOf(now)
  const span = (start: string, days: number) => ({ start, end: addDays(start, days) })
  if (t === 'today') return span(today, 1)
  if (t === 'yesterday') return span(addDays(today, -1), 1)
  const wd = t.length >= 3 ? WEEKDAYS.findIndex((x) => x.startsWith(t)) : -1
  if (wd >= 0) return span(addDays(today, -((now.getDay() - wd + 7) % 7)), 1) // the last one, today included
  const month = (y: number, m: number) => ({ start: dayOf(new Date(y, m, 1)), end: dayOf(new Date(y, m + 1, 1)) })
  const mi = t.length >= 3 ? MONTHS.findIndex((x) => x.startsWith(t)) : -1
  if (mi >= 0) return month(now.getFullYear() - (mi > now.getMonth() ? 1 : 0), mi)
  const m = /^(\d{4})(?:-(\d{1,2})(?:-(\d{1,2}))?)?$/.exec(t)
  if (!m) return null
  const [y, mo, d] = [Number(m[1]), Number(m[2] || 0), Number(m[3] || 0)]
  if (y < 1970 || y > 2200 || mo > 12) return null
  if (!mo) return { start: `${y}-01-01`, end: `${y + 1}-01-01` }
  if (!d) return month(y, mo - 1)
  const day = dayOf(new Date(y, mo - 1, d))
  return day === `${y}-${pad(mo)}-${pad(d)}` ? span(day, 1) : null
}

const fold = (s: string) => s.normalize('NFKD').replace(/\p{M}/gu, '').toLowerCase().trim()

/** The choices whose name, or a word of it, begins with q; whole names first. */
export function matchChoices<T extends Choice>(all: T[], q: string): T[] {
  const f = fold(q)
  if (!f) return all
  const words = (c: T) => [c.name, ...c.name.split(/\s+/), ...(c.also || '').split(/\s+/)].map(fold)
  const hit = all.filter((c) => words(c).some((w) => w.startsWith(f)))
  return hit.sort((a, b) => Number(words(b).includes(f)) - Number(words(a).includes(f)))
}

const KEYS: Record<string, FilterKey> = { from: 'from', in: 'in', has: 'has', with: 'has', before: 'when', after: 'when', since: 'when', on: 'when' }
const TOKEN = /(^|\s)(from|in|has|with|before|after|since|on):("[^"]*"?|\S*)(\s|$)/i

export interface Parsed {
  /** What to search for, without the filters. */
  text: string
  filters: Filters
  /** A filter being typed, or one that means nothing (yet): offer choices. */
  open: { key: FilterKey; q: string } | null
}

/**
 * Take the filters out of what was typed. One counts once it is finished (a
 * space after it, or enter) and names something; until then it is `open`.
 */
export function parseSearch(typed: string, given: Filters, lists: { people: Choice[]; convs: Choice[] }, now: Date, enter = false): Parsed {
  const filters = { ...given }
  let open: Parsed['open'] = null
  let kept = ''
  let rest = typed
  for (let m = TOKEN.exec(rest); m; m = TOKEN.exec(rest)) {
    const word = m[2].toLowerCase()
    const key = KEYS[word]
    const quoted = m[3].startsWith('"')
    const v = m[3].replace(/"/g, '')
    const done = !!v && (enter || (quoted ? /^".*"$/.test(m[3]) : m[4] !== ''))
    let ok = false
    if (done && key === 'from') {
      const c = matchChoices(lists.people, v)
      if ((ok = c.length > 0)) filters.from = c[0].id
    } else if (done && key === 'in') {
      const c = matchChoices(lists.convs, v)
      if ((ok = c.length > 0)) filters.conv = c[0].id
    } else if (done && key === 'has') {
      const c = matchChoices(HAS, v)
      if ((ok = c.length > 0)) filters.has = c[0].id
    } else if (done) {
      const d = parseDay(v, now)
      if ((ok = !!d) && d) {
        if (word === 'before') filters.before = d.start
        else filters.after = d.start
        if (word === 'on') filters.before = d.end
      }
    }
    if (!ok && !open) open = { key, q: v }
    kept += rest.slice(0, m.index) + ' '
    rest = m[4] + rest.slice(m.index + m[0].length)
  }
  const text = (kept + rest).replace(/\s+/g, ' ')
  return { text: open || typed.endsWith(' ') ? text.trimStart() : text.trim(), filters, open }
}

export const hasFilters = (f: Filters) => !!(f.from || f.conv || f.has || f.after || f.before)

/** What a search asks the server for. */
export function searchQuery(text: string, f: Filters, cursor?: string): Record<string, string | number | undefined> {
  return {
    q: text.trim() || undefined,
    from: f.from,
    conv: f.conv,
    has: f.has,
    after: f.after && instant(f.after),
    before: f.before && instant(f.before),
    similar: text.trim() ? 'true' : undefined,
    cursor,
    limit: 30,
  }
}

export interface Match {
  similar?: boolean
  marks?: [number, number][]
}
export interface Group<T> {
  day: string
  hits: { m: T; match: Match }[]
}

/** Results by day, exact ones and those written another way apart. */
export function groupByDay<T extends { ts?: { recv?: string } }>(messages: T[], matches: Match[]): { exact: Group<T>[]; similar: Group<T>[] } {
  const out = { exact: [] as Group<T>[], similar: [] as Group<T>[] }
  messages.forEach((m, i) => {
    const match = matches[i] || {}
    const list = match.similar ? out.similar : out.exact
    const day = dayOf(new Date(m.ts?.recv || 0))
    if (list[list.length - 1]?.day !== day) list.push({ day, hits: [] })
    list[list.length - 1].hits.push({ m, match })
  })
  return out
}

/**
 * A text cut into marked and plain pieces, starting a little before the first
 * mark when that is far in. Marks count code points (spec §7).
 */
export function pieces(text: string, marks: [number, number][] = [], lead = 40): { t: string; on: boolean }[] {
  const cps = Array.from(text.replace(/\s/g, ' '))
  let at = 0
  const out: { t: string; on: boolean }[] = []
  if (marks.length && marks[0][0] > lead * 1.5) {
    at = marks[0][0] - lead
    const sp = cps.indexOf(' ', at)
    if (sp >= 0 && sp < marks[0][0]) at = sp + 1
    out.push({ t: '…', on: false })
  }
  for (const [s, e] of marks) {
    if (s < at || e > cps.length || s >= e) continue
    if (s > at) out.push({ t: cps.slice(at, s).join(''), on: false })
    out.push({ t: cps.slice(s, e).join(''), on: true })
    at = e
  }
  if (at < cps.length) out.push({ t: cps.slice(at).join(''), on: false })
  return out
}

/** "since Dec 24", "before 2025", "Dec 24", "December", "2025". */
export function whenLabel(f: Filters, now: Date): string {
  const fmt = (day: string) => {
    const [y, m, d] = day.split('-').map(Number)
    return new Intl.DateTimeFormat(undefined, { day: 'numeric', month: 'short', ...(y !== now.getFullYear() && { year: 'numeric' }) }).format(new Date(y, m - 1, d))
  }
  if (f.after && f.before) {
    if (f.before === addDays(f.after, 1)) return f.after === dayOf(now) ? 'Today' : f.after === addDays(dayOf(now), -1) ? 'Yesterday' : fmt(f.after)
    return `${fmt(f.after)} – ${fmt(addDays(f.before, -1))}`
  }
  if (f.after) return `Since ${fmt(f.after)}`
  if (f.before) return `Before ${fmt(f.before)}`
  return ''
}
