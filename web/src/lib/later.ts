// SPDX-License-Identifier: AGPL-3.0-or-later
//
// later.ts: the times "Send later" offers and how they read (spec §7.1), in
// this device's time zone. No runtime imports, so `npm test` can run it under
// plain Node.

const at = (now: Date, days: number, hour: number) => new Date(now.getFullYear(), now.getMonth(), now.getDate() + days, hour)

/** The usual choices; ones too close to now are left out. */
export function quickTimes(now: Date): { label: string; at: Date }[] {
  const evening = at(now, 0, 18)
  const monday = at(now, (8 - now.getDay()) % 7 || 7, 8)
  const list = [{ label: 'In an hour', at: new Date(Math.ceil((+now + 3600_000) / 300_000) * 300_000) }]
  if (+evening - +now > 2 * 3600_000) list.push({ label: 'This evening', at: evening })
  list.push({ label: 'Tomorrow morning', at: at(now, 1, 8) })
  if (+monday !== +at(now, 1, 8)) list.push({ label: 'Monday morning', at: monday })
  return list
}

/** For <input type="datetime-local">: this device's time, to the minute. */
export function toInput(d: Date): string {
  const p = (n: number) => String(n).padStart(2, '0')
  return `${d.getFullYear()}-${p(d.getMonth() + 1)}-${p(d.getDate())}T${p(d.getHours())}:${p(d.getMinutes())}`
}

/** What is wrong with a chosen time, or ''. */
export function timeError(value: string, now: Date): string {
  const d = new Date(value)
  if (!value || isNaN(+d)) return 'Choose a day and a time.'
  if (+d <= +now) return 'That time has passed.'
  if (+d - +now > 365 * 86400_000) return 'That is more than a year away.'
  return ''
}

/** "today 18:00", "tomorrow 08:00", "Sat, Jan 9, 08:00". */
export function fmtWhen(iso: string, now: Date, locale?: string): string {
  const d = new Date(iso)
  const time = d.toLocaleTimeString(locale, { hour: 'numeric', minute: '2-digit' })
  const same = (days: number) => at(now, days, 0).toDateString() === d.toDateString()
  if (same(0)) return `today ${time}`
  if (same(1)) return `tomorrow ${time}`
  return `${d.toLocaleDateString(locale, { weekday: 'short', month: 'short', day: 'numeric' })}, ${time}`
}
