// SPDX-License-Identifier: AGPL-3.0-or-later
// First: wrap the page's network APIs before any other module can use them.
import './lib/guard-install'
// Then: api.ts reads the session as it loads.
import './lib/storedkeys'
import { StrictMode } from 'react'
import { createRoot } from 'react-dom/client'
import '@fontsource-variable/inter'
import './index.css'
import App from './App'
import { watchForUpdates } from './lib/update'

createRoot(document.getElementById('root')!).render(
  <StrictMode>
    <App />
  </StrictMode>,
)

// The service worker caches only this app's own files (see src/sw.js). A new
// deployment shows "New version available" (lib/update.ts).
if ('serviceWorker' in navigator && window.isSecureContext) {
  window.addEventListener('load', () => {
    watchForUpdates(navigator.serviceWorker, {
      addEventListener: (t, fn) => document.addEventListener(t, fn),
      setInterval: (fn, ms) => window.setInterval(fn, ms),
      visible: () => document.visibilityState === 'visible',
    }).catch((err) => console.warn('service worker', err))
  })
}
