// SPDX-License-Identifier: AGPL-3.0-or-later
//
// children.ts: children's accounts (spec §6.13): the words for stages,
// rules, quiet hours, approvals and the log. Pure helpers, unit-tested in
// test/children.test.ts; the screens are in components/Children.tsx.

import { displayAddr } from './reach.ts'

export type Stage = 'family' | 'approved' | 'groups' | 'near_adult'

export interface Person {
  addr: string
  display_name: string
  network?: string
}

export interface ChildPerson extends Person {
  state: 'asked' | 'approved' | 'later' | 'blocked'
  /** Always reachable: quiet hours don't stop them, and calls stay open to them unless calls are off. */
  always?: boolean
  /** Quiet hours, stages and blocks don't touch them; a guardian can only take them away openly. */
  trusted?: boolean
  asked_by?: Person
  decided_by?: Person
  at?: string
}

export interface ChildRules {
  new_people: 'nobody' | 'guardians' | 'child'
  group_people: boolean
  paired: boolean
  links: boolean
  /** Who they may have calls with; guardians and trusted adults always. */
  calls: CallRule
  /** The same for attachments, sent and opened. */
  files: CallRule
}

export type CallRule = 'everyone' | 'close' | 'off'

export interface QuietTimes {
  from: string
  to: string
  weekend?: { from: string; to: string }
}

export interface ChildLog {
  at: string
  by: Person | null
  what: string
  data: Record<string, unknown>
}

/** GET /children, GET /me/child. */
export interface Child {
  addr: string
  display_name: string
  avatar_url?: string
  stage: Stage
  rules: ChildRules
  quiet: { hours: QuietTimes | null; time_zone: string; now: boolean; until?: string; off_until?: string }
  guardians: Person[]
  /** I am one of the guardians (an admin sees every child). */
  mine: boolean
  people: ChildPerson[]
  groups: { conv: string; title: string | null; state: string }[]
  waiting: number
  /** Whom the child asked for as their trusted adult. */
  trust_asks?: (Person & { state: 'asked' | 'later' })[]
  /** The last trusted adult someone else took away, until there is a new one. */
  trust_removed?: Person & { by: Person | null; at: string }
  log: ChildLog[]
}

/** GET /approvals: someone new for a child, waiting for a guardian. */
export interface Approval {
  child: Person
  kind: 'person' | 'group' | 'paused' | 'trusted'
  conv?: string
  title?: string | null
  people: Person[]
  asked_by?: Person
}

export const STAGES: { stage: Stage; name: string; text: string }[] = [
  { stage: 'family', name: 'Family only', text: 'People on this server, and nobody else.' },
  { stage: 'approved', name: 'Approved contacts', text: 'Everyone new waits for a guardian.' },
  { stage: 'groups', name: 'Friends of approved groups', text: 'Also people from groups you approved.' },
  { stage: 'near_adult', name: 'Near-adult', text: 'They decide for themselves. No quiet hours.' },
]

export const CALLS: { calls: CallRule; name: string }[] = [
  { calls: 'everyone', name: 'Everyone they can write to' },
  { calls: 'close', name: 'Home and always reachable' },
  { calls: 'off', name: 'Off' },
]

export const stageName = (s: Stage | string) => STAGES.find((x) => x.stage === s)?.name || s

/** "Meera", "Meera or Arjun", "Meera, Arjun or Paati". */
export function orList(names: string[], word = 'or'): string {
  if (names.length < 2) return names[0] || 'an admin'
  return `${names.slice(0, -1).join(', ')} ${word} ${names[names.length - 1]}`
}

export const nameOf = (p: Person) => p.display_name || displayAddr(p.addr)

/** A clock time of the household, as this browser writes times. */
export function clock(iso: string | undefined, timeZone: string, locale?: string): string {
  if (!iso) return ''
  const opts: Intl.DateTimeFormatOptions = { hour: 'numeric', minute: '2-digit' }
  try {
    return new Intl.DateTimeFormat(locale, { ...opts, timeZone }).format(new Date(iso))
  } catch {
    return new Intl.DateTimeFormat(locale, opts).format(new Date(iso)) // a zone this browser doesn't know ("Local")
  }
}

const hm = (t: string, locale?: string) => clock(`2000-01-01T${t}:00Z`, 'UTC', locale)

/** "21:00 to 07:00 · Friday and Saturday 22:00 to 08:00". */
export function quietText(q: QuietTimes | null, locale?: string): string {
  if (!q) return 'None'
  const span = (x: { from: string; to: string }) => `${hm(x.from, locale)} to ${hm(x.to, locale)}`
  return span(q) + (q.weekend ? ` · Friday and Saturday ${span(q.weekend)}` : '')
}

/** Who quiet hours never stop: guardians, trusted adults, "always" people. */
export function alwaysReachable(c: Child): Person[] {
  const out: Person[] = [...c.guardians]
  for (const p of c.people) if ((p.always || p.trusted) && !out.some((x) => x.addr === p.addr)) out.push(p)
  return out
}

/** May the child write in a conversation with these others in quiet hours? The server decides; this only picks what to show. */
export function quietStops(c: Child | null, others: string[]): boolean {
  if (!c?.quiet.now) return false
  const free = new Set(alwaysReachable(c).map((p) => bare(p.addr)))
  return !others.length || others.some((a) => !free.has(bare(a)))
}
const bare = (a: string) => displayAddr(a.toLowerCase())

/** A member as the child's settings write them: people at home by their name alone. */
export const memberKey = (m: CallMember) => (atHome(m) ? bare(m.addr).split('@')[0] : bare(m.addr))
export type CallMember = { addr: string; network?: string; bridged?: unknown; kind?: string }
const atHome = (m: CallMember) => !m.network && !m.bridged

/** May the child start a call with these others? The server decides; this only picks what to show. */
export function callsStop(c: Child | null, others: CallMember[]): boolean {
  return ruleStops(c, c?.rules.calls, others)
}

/** The same for sending attachments. */
export function filesStop(c: Child | null, others: CallMember[]): boolean {
  return ruleStops(c, c?.rules.files, others)
}

function ruleStops(c: Child | null, rule: CallRule | undefined, others: CallMember[]): boolean {
  if (!c || !rule || rule === 'everyone') return false
  const close = rule === 'close'
  const free = new Set(c.guardians.map((p) => bare(p.addr)))
  for (const p of c.people) if (p.trusted || (close && p.always)) free.add(bare(p.addr))
  return others.some((m) => m.kind !== 'bot' && !(close && atHome(m)) && !free.has(memberKey(m)))
}

/** What an approval asks, in one line. */
export function approvalText(a: Approval): string {
  const child = nameOf(a.child)
  const who = a.people.map(nameOf)
  const some = who.length > 3 ? `${who.slice(0, 2).join(', ')} and ${who.length - 2} others` : orList(who, 'and')
  if (a.kind === 'trusted') return `${child} asks for ${some} as a trusted adult`
  if (a.kind === 'group') return `${child} was added to ${a.title || 'a group'} with ${some}`
  if (a.kind === 'paused') return `${some} joined ${a.title || 'a group'} that ${child} is in. It's hidden from ${child} until you answer.`
  if (a.asked_by && a.asked_by.addr !== a.child.addr) return `${nameOf(a.asked_by)} wants to add ${some} to a group with ${child}`
  if (a.asked_by) return `${child} wants to chat with ${some}`
  return `${some} wants to chat with ${child}`
}

/** The rules a stage or a guardian set, as the child reads them. */
export function ruleLines(c: Child): string[] {
  const g = orList(c.guardians.map(nameOf))
  const out = ['You can always talk to everyone at home.']
  if (c.rules.new_people === 'nobody') out.push(`People from outside can't write to you, unless ${g} added them.`)
  else if (c.rules.new_people === 'guardians') out.push(`Someone new from outside? ${g} has to say yes first.`)
  else out.push('You decide yourself who from outside can write to you.')
  if (c.rules.new_people !== 'child') {
    if (c.rules.group_people) out.push(`People from groups ${g} approved can write to you.`)
    if (c.rules.paired) out.push('People on servers paired with ours can write to you.')
  }
  if (c.rules.calls === 'close') out.push('You can have calls with people at home and people you can always reach.')
  if (c.rules.calls === 'off') out.push(`Calls are off, except with ${orList([...c.guardians, ...c.people.filter((p) => p.trusted)].map(nameOf), 'and')}.`)
  if (c.rules.files === 'close') out.push('You can send and open attachments with people at home and people you can always reach.')
  if (c.rules.files === 'off') out.push(`Attachments are off, except with ${orList([...c.guardians, ...c.people.filter((p) => p.trusted)].map(nameOf), 'and')}.`)
  out.push(c.rules.links ? 'You can connect bots and other networks.' : 'Bots and other networks are off for your account.')
  return out
}

const s = (v: unknown) => (typeof v === 'string' ? v : '')

/** One line of the log: what someone changed. */
export function logText(l: ChildLog): string {
  const d = l.data || {}
  const who = s(d.name) || displayAddr(s(d.addr)) || 'someone'
  switch (l.what) {
    case 'marked':
      return `made this a child's account: ${stageName(s(d.stage))}`
    case 'unmarked':
      return "ended the child's account"
    case 'stage':
      return `chose ${stageName(s(d.stage))}`
    case 'guardians':
      return `set the guardians: ${orList((d.names as string[]) || [], 'and')}`
    case 'quiet':
      return d.quiet ? `set quiet hours: ${quietText(d.quiet as QuietTimes)}` : 'turned quiet hours off'
    case 'stay_up':
      return d.on ? 'lifted quiet hours for the night' : 'put quiet hours back'
    case 'rules': {
      const out: string[] = []
      if (d.new_people) out.push(({ nobody: 'nobody new', guardians: 'new people wait for a yes', child: 'the child decides about new people' } as Record<string, string>)[s(d.new_people)] || '')
      if ('group_people' in d) out.push(`people from approved groups ${d.group_people ? 'allowed' : 'not allowed'}`)
      if ('paired' in d) out.push(`paired servers ${d.paired ? 'allowed' : 'not allowed'}`)
      if ('links' in d) out.push(`bots and other networks ${d.links ? 'allowed' : 'not allowed'}`)
      if (d.calls) out.push(({ everyone: 'calls with everyone they can write to', close: 'calls only at home and with people always reachable', off: 'calls off' } as Record<string, string>)[s(d.calls)] || '')
      if (d.files) out.push(({ everyone: 'attachments with everyone they can write to', close: 'attachments only at home and with people always reachable', off: 'attachments off' } as Record<string, string>)[s(d.files)] || '')
      return `changed the rules: ${out.join(', ')}`
    }
    case 'group':
      return `${verdict(s(d.state))} the group ${s(d.title) || ''}`.trim()
    case 'untrusted':
      return `removed ${who} as a trusted adult` + (d.state === 'blocked' ? ', and blocked them' : '')
    case 'trust_later':
      return `said not now to ${who} as a trusted adult`
    case 'person':
      if (d.state === 'forgotten') return `removed ${who}`
      if (d.trusted) return `added ${who} as a trusted adult`
      return `${verdict(s(d.state))} ${who}` + (d.always ? ', always reachable' : '')
  }
  return l.what
}

function verdict(state: string): string {
  return ({ approved: 'approved', blocked: 'blocked', later: 'said not now to' } as Record<string, string>)[state] || state
}
