// SPDX-License-Identifier: AGPL-3.0-or-later
//
// Service worker for the web client. This file is a template: the build
// (vite.config.ts) replaces the two placeholders below with the list of
// built files and a version. The dev server serves it with an empty list.
//
// It caches only this app's own shell (same origin, GET). It never touches
// cross-origin requests: the chat server's API, WebSocket and media are on
// another origin and always go straight to the network.

const SHELL = self.__SHELL__
const VERSION = self.__VERSION__
const CACHE = 'homewren-shell-' + VERSION

self.addEventListener('install', (event) => {
  event.waitUntil(
    (async () => {
      if (SHELL.length) {
        const cache = await caches.open(CACHE)
        await cache.addAll(SHELL)
      }
      await self.skipWaiting()
    })(),
  )
})

self.addEventListener('activate', (event) => {
  event.waitUntil(
    (async () => {
      for (const key of await caches.keys()) {
        // hcp-shell-: the name before the app was called Homewren.
        if (/^(homewren|hcp)-shell-/.test(key) && key !== CACHE) await caches.delete(key)
      }
      await self.clients.claim()
    })(),
  )
})

self.addEventListener('fetch', (event) => {
  const req = event.request
  if (req.method !== 'GET' || !SHELL.length) return
  const url = new URL(req.url)
  // Only our own origin. Never anything from the chat server (API, media).
  if (url.origin !== self.location.origin) return
  if (url.pathname.includes('/v1/') || url.pathname.includes('/.well-known/')) return

  // Page loads: network first (pick up new versions), cached shell offline.
  if (req.mode === 'navigate') {
    event.respondWith(
      fetch(req).catch(async () => (await caches.match('./', { ignoreSearch: true })) || Response.error()),
    )
    return
  }
  // Built assets have content hashes in their names: cache first.
  event.respondWith(
    (async () => {
      const hit = await caches.match(req)
      if (hit) return hit
      const res = await fetch(req)
      if (res.ok && res.type === 'basic') {
        const cache = await caches.open(CACHE)
        cache.put(req, res.clone())
      }
      return res
    })(),
  )
})


// ---------------------------------------------------------------------------
// Notifications. The page shows them itself while it's open (src/lib/notify.ts):
// its own connection to its own server got the event. There is no push
// handler: browser Web Push always routes through the browser vendor's push
// service, which HFCP never uses (spec §1, principle 10). This worker never
// sees a token and never talks to the chat server.
//
// A click focuses the app (or opens it) and asks it to open the conversation.
self.addEventListener('notificationclick', (event) => {
  event.notification.close()
  const conv = event.notification.data && event.notification.data.conv
  const target = new URL(conv ? './#/c/' + conv : './', self.registration.scope).href
  event.waitUntil(
    (async () => {
      const wins = await self.clients.matchAll({ type: 'window', includeUncontrolled: true })
      const win = wins.find((w) => w.url.startsWith(self.registration.scope))
      if (win) {
        await win.focus()
        win.postMessage({ type: 'homewren:open', conv })
        return
      }
      await self.clients.openWindow(target)
    })(),
  )
})
