// SPDX-License-Identifier: AGPL-3.0-or-later
//
// Browser check of the web client's layout: opening and closing the details
// panel (right) must never move the conversation list (left) or scroll the
// page sideways. Every animation frame is sampled, at many widths and zooms.
//
//   PLAYWRIGHT=/path/to/node_modules/playwright-core CHROME=/path/to/chrome \
//   APP=http://127.0.0.1:5173/ SERVER=http://127.0.0.1:18080 node tools/web-panel-check.mjs
//
// SERVER is a throwaway homewren in test mode with open registration (never a
// real one: the check makes two accounts on it). Exit code 1 on any failure.
import { createRequire } from 'node:module'
import { randomUUID } from 'node:crypto'

const { PLAYWRIGHT = 'playwright-core', CHROME, APP = 'http://127.0.0.1:5173/', SERVER = 'http://127.0.0.1:18080' } = process.env
const { chromium } = createRequire(import.meta.url)(PLAYWRIGHT)
const API = SERVER + '/v1'
const post = async (path, body, token) => {
  const r = await fetch(API + path, { method: 'POST', headers: { 'content-type': 'application/json', ...(token && { authorization: 'Bearer ' + token }) }, body: JSON.stringify(body) })
  if (!r.ok) throw new Error(`${path}: ${r.status} ${await r.text()}`)
  return r.json()
}

const id = randomUUID().slice(0, 8)
const password = randomUUID()
const [me, other] = [`alice-${id}`, `bob-${id}`]
for (const username of [me, other]) await post('/auth/register', { username, password, display_name: username.split('-')[0] })
const { token } = await post('/auth/login', { username: me, password, device_name: 'panel check' })
await post('/conversations', { type: 'direct', members: [other] }, token)

const browser = await chromium.launch({ executablePath: CHROME })
const page = await browser.newPage({ viewport: { width: 1280, height: 800 } })
await page.goto(APP)
await page.getByLabel('Server').fill(SERVER)
await page.getByLabel('Username').fill(me)
await page.getByLabel('Password').fill(password)
await page.waitForTimeout(500)
await page.getByRole('button', { name: 'Sign in' }).click()
const list = page.getByRole('complementary', { name: 'Conversations' })
await list.getByRole('button', { name: /^bob/i }).first().click()
await page.getByRole('button', { name: 'Conversation details' }).waitFor()

// Runs act() in the page and records the list's box and the page's sideways
// scroll on every frame for ms.
const sample = (act, ms = 450) =>
  page.evaluate(
    ([what, ms]) =>
      new Promise((done) => {
        const aside = document.querySelector('aside[aria-label="Conversations"]')
        const frames = []
        const t0 = performance.now()
        const read = () => {
          const r = aside.getBoundingClientRect()
          const scrolled = [document.scrollingElement, ...document.querySelectorAll('#root, #root > *, #root > * > *')].reduce((m, e) => Math.max(m, e.scrollLeft), 0)
          frames.push({ x: Math.round(r.left), w: Math.round(r.width), scrolled: Math.round(scrolled) })
        }
        read()
        if (what === 'escape') document.dispatchEvent(new KeyboardEvent('keydown', { key: 'Escape' }))
        else document.querySelector(`button[aria-label="${what}"]`).click()
        const tick = () => {
          read()
          if (performance.now() - t0 < ms) requestAnimationFrame(tick)
          else done(frames)
        }
        read()
        requestAnimationFrame(tick)
      }),
    [act, ms],
  )

let bad = 0
let frames = 0
const check = (where, fs) => {
  frames += fs.length
  const moved = Math.max(...fs.map((f) => Math.abs(f.x - fs[0].x)))
  const resized = Math.max(...fs.map((f) => Math.abs(f.w - fs[0].w)))
  const scrolled = Math.max(...fs.map((f) => f.scrolled))
  if (moved || resized || scrolled) {
    bad++
    console.log(`FAIL ${where}: list moved ${moved}px, resized ${resized}px, page scrolled ${scrolled}px sideways`)
  }
}
// Zoom is a smaller CSS viewport: 1920 px wide at 90 % to 200 %.
const widths = [640, 700, 768, 900, 1000, 1023, 1024, 1025, 1100, 1280, 1440, 1920, ...[0.9, 1.1, 1.25, 1.5, 1.75, 2].map((z) => Math.round(1920 / z))]
for (const width of widths) {
  await page.setViewportSize({ width, height: 800 })
  await page.waitForTimeout(80)
  check(`${width}px open`, await sample('Conversation details'))
  check(`${width}px close (button)`, await sample('Close panel'))
  check(`${width}px open again`, await sample('Conversation details', 60)) // closed again mid-animation
  check(`${width}px close (Escape)`, await sample('escape'))
}
// Resizing across the breakpoint with the panel open.
await page.setViewportSize({ width: 900, height: 800 })
await sample('Conversation details')
for (const width of [1000, 1023, 1024, 1200, 1024, 1023, 900]) {
  await page.setViewportSize({ width, height: 800 })
  const f = await page.evaluate(() => ({ x: document.querySelector('aside[aria-label="Conversations"]').getBoundingClientRect().left, s: document.scrollingElement.scrollLeft }))
  if (f.x || f.s) {
    bad++
    console.log(`FAIL resize to ${width}px: list at ${f.x}px, scrolled ${f.s}px`)
  }
}
await page.evaluate(async (api) => {
  const s = JSON.parse(localStorage.getItem('homewren.session') || 'null')
  if (s?.token) await fetch(api + '/auth/logout', { method: 'POST', headers: { authorization: 'Bearer ' + s.token } })
}, API)
await browser.close()
console.log(bad ? `${bad} failures` : `ok: ${widths.length} widths, ${frames} frames, the list never moved`)
process.exit(bad ? 1 : 0)
