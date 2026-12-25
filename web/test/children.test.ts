// SPDX-License-Identifier: AGPL-3.0-or-later
// Unit tests for lib/children.ts (npm test).

import { test } from 'node:test'
import assert from 'node:assert/strict'
import { alwaysReachable, approvalText, callsStop, clock, logText, orList, quietStops, quietText, ruleLines, type Approval, type Child } from '../src/lib/children.ts'

const meera = { addr: 'meera', display_name: 'Meera' }
const leo = { addr: 'leo', display_name: 'Leo' }
const dave = { addr: 'dave@d.example', display_name: 'Dave', network: 'hcp' }
const child = (extra: Partial<Child> = {}): Child => ({
  ...leo,
  stage: 'approved',
  rules: { new_people: 'guardians', group_people: false, paired: false, links: false, calls: 'everyone', files: 'everyone' },
  quiet: { hours: { from: '21:00', to: '07:00' }, time_zone: 'UTC', now: true, until: '2026-12-25T07:00:00Z' },
  guardians: [meera],
  mine: true,
  people: [],
  groups: [],
  waiting: 0,
  log: [],
  ...extra,
})
const ask = (extra: Partial<Approval>): Approval => ({ child: leo, kind: 'person', people: [dave], ...extra })

test('names in a sentence', () => {
  assert.equal(orList([]), 'an admin')
  assert.equal(orList(['Meera']), 'Meera')
  assert.equal(orList(['Meera', 'Arjun', 'Paati']), 'Meera, Arjun or Paati')
})

test('quiet hours are shown in the household zone', () => {
  assert.match(clock('2026-12-25T06:00:00Z', 'Europe/Paris', 'en-GB'), /^0?7:00$/)
  assert.match(clock('2026-12-25T06:00:00Z', 'Local', 'en-GB'), /^\d?\d:\d\d$/)
  assert.equal(quietText(null), 'None')
  assert.match(quietText({ from: '21:00', to: '07:00' }, 'en-US'), /^9:00.PM to 7:00.AM$/)
  assert.match(quietText({ from: '21:00', to: '07:00', weekend: { from: '22:00', to: '08:00' } }, 'en-GB'), /^21:00 to 0?7:00 · Friday and Saturday 22:00 to 0?8:00$/)
})

test('quiet hours stop a chat unless everyone in it is always reachable', () => {
  const c = child({ people: [{ ...dave, addr: 'aunt@x.example', state: 'approved', always: true, trusted: true }] })
  assert.deepEqual(alwaysReachable(c).map((p) => p.addr), ['meera', 'aunt@x.example'])
  assert.equal(quietStops(c, ['meera']), false)
  assert.equal(quietStops(c, ['xmpp:aunt@x.example']), false)
  assert.equal(quietStops(c, ['meera', 'arjun']), true)
  assert.equal(quietStops(child({ quiet: { ...c.quiet, now: false } }), ['arjun']), false)
  assert.equal(quietStops(null, ['arjun']), false)
})

test('calls: everyone, people close to the child, or nobody; guardians and trusted adults always', () => {
  const kid = (calls: Child['rules']['calls']) =>
    child({
      rules: { ...child().rules, calls },
      people: [
        { ...dave, state: 'approved' },
        { addr: 'aunt@x.example', display_name: 'Aunt', state: 'approved', always: true },
        { addr: 'coach@x.example', display_name: 'Coach', state: 'approved', trusted: true },
      ],
    })
  const at = (addr: string, network = 'hcp') => ({ addr, network })
  const home = [{ addr: 'meera@a.example' }, { addr: 'arjun' }]
  assert.equal(callsStop(null, [at(dave.addr)]), false)
  assert.equal(callsStop(kid('everyone'), [at(dave.addr)]), false)
  assert.equal(callsStop(kid('close'), [at(dave.addr)]), true)
  assert.equal(callsStop(kid('close'), [...home, at('xmpp:aunt@x.example', 'xmpp')]), false)
  assert.equal(callsStop(kid('close'), [...home, at(dave.addr)]), true)
  assert.equal(callsStop(kid('off'), home), true)
  assert.equal(callsStop(kid('off'), [at('aunt@x.example')]), true)
  assert.equal(callsStop(kid('off'), [home[0], at('coach@x.example'), { addr: 'helper', kind: 'bot' }]), false)
  assert.ok(ruleLines(kid('off')).includes('Calls are off, except with Meera and Coach.'))
})

test('approvals say who asks and never what was written', () => {
  assert.equal(approvalText(ask({})), 'Dave wants to chat with Leo')
  assert.equal(approvalText(ask({ asked_by: leo })), 'Leo wants to chat with Dave')
  assert.equal(approvalText(ask({ asked_by: { addr: 'arjun', display_name: 'Arjun' } })), 'Arjun wants to add Dave to a group with Leo')
  assert.equal(approvalText(ask({ kind: 'group', title: 'Chess' })), 'Leo was added to Chess with Dave')
  assert.equal(approvalText(ask({ kind: 'trusted', asked_by: leo })), 'Leo asks for Dave as a trusted adult')
  assert.match(approvalText(ask({ kind: 'paused', title: 'Chess' })), /^Dave joined Chess that Leo is in/)
})

test('the child reads who decides', () => {
  assert.ok(ruleLines(child()).some((x) => x.includes('Meera has to say yes')))
  assert.ok(ruleLines(child({ rules: { new_people: 'child', group_people: true, paired: true, links: true, calls: 'everyone', files: 'everyone' } })).includes('You decide yourself who from outside can write to you.'))
})

test('the log in words', () => {
  const l = (what: string, data: Record<string, unknown>) => logText({ at: '', by: meera, what, data })
  assert.equal(l('stage', { stage: 'groups' }), 'chose Friends of approved groups')
  assert.equal(l('person', { addr: 'xmpp:dave@d.example', name: '', state: 'blocked' }), 'blocked dave@d.example')
  assert.equal(l('person', { addr: 'arjun', name: 'Arjun', state: 'approved', always: true }), 'approved Arjun, always reachable')
  assert.equal(l('person', { state: 'later' }), 'said not now to someone')
  assert.equal(l('quiet', { quiet: null }), 'turned quiet hours off')
  assert.equal(l('untrusted', { addr: 'anu@d.example', name: 'Anu', state: 'blocked' }), 'removed Anu as a trusted adult, and blocked them')
  assert.equal(l('untrusted', { addr: 'paati', name: 'Paati' }), 'removed Paati as a trusted adult')
  assert.equal(l('rules', { calls: 'off' }), 'changed the rules: calls off')
  assert.equal(l('something_new', {}), 'something_new')
})
