// SPDX-License-Identifier: AGPL-3.0-or-later
//
// Vite config for the web client. The client is a standalone static app:
// it talks to whatever HFCP server the user names on the login screen, so
// there is no dev proxy. Run the server on :8080 and `npm run dev` on :5173
// to exercise the real cross-origin path.
import { readFileSync } from 'node:fs'
import { defineConfig, type Plugin } from 'vite'
import react from '@vitejs/plugin-react'
import tailwindcss from '@tailwindcss/vite'

// The page's Content-Security-Policy. Only added to the production build:
// the dev server needs inline scripts and styles for hot reload.
const CSP = [
  "default-src 'self'",
  "script-src 'self'",
  "style-src 'self'",
  "img-src * blob: data:",
  // Call audio and video play from MediaStreams (srcObject; mediastream: in some browsers).
  // Voicemail and other audio files come from the person's server, as images do.
  "media-src * blob: mediastream:",
  "connect-src * ws: wss:",
  "font-src 'self'",
  "manifest-src 'self'",
  "worker-src 'self'",
  "object-src 'none'",
  "base-uri 'none'",
].join('; ')

function cspMeta(): Plugin {
  return {
    name: 'homewren-csp-meta',
    apply: 'build',
    // Right after <meta charset>, before anything that loads.
    transformIndexHtml: (html) =>
      html.replace(/(<meta charset="utf-8" \/>)/, `$1\n    <meta http-equiv="Content-Security-Policy" content="${CSP}" />`),
  }
}

// sw.js comes from the template in src/sw.js. The build fills in the list of
// built files to precache, so the app shell works offline after install. The
// dev server serves it with an empty list (pass-through), which is enough
// for Chrome to offer installation on http://localhost:5173.
function swSource(shell: string[], version: string): string {
  return readFileSync(new URL('./src/sw.js', import.meta.url), 'utf8')
    .replace('self.__SHELL__', JSON.stringify(shell))
    .replace('self.__VERSION__', JSON.stringify(version))
}

function serviceWorker(): Plugin {
  return {
    name: 'homewren-service-worker',
    configureServer(server) {
      server.middlewares.use('/sw.js', (_req, res) => {
        res.setHeader('Content-Type', 'text/javascript')
        res.setHeader('Cache-Control', 'no-cache')
        res.end(swSource([], 'dev'))
      })
    },
    generateBundle(_opts, bundle) {
      const files = Object.keys(bundle).filter((f) => !f.endsWith('.map'))
      const statics = ['manifest.webmanifest', 'icon.svg', 'icon-192.png', 'icon-512.png', 'icon-maskable-512.png']
      const shell = ['./', ...files.map((f) => './' + f), ...statics.map((f) => './' + f)]
      const version = Date.now().toString(36)
      this.emitFile({ type: 'asset', fileName: 'sw.js', source: swSource(shell, version) })
    },
  }
}

export default defineConfig({
  // Relative base: the built app works from any path on any static host.
  base: './',
  plugins: [react(), tailwindcss(), cspMeta(), serviceWorker()],
  build: {
    outDir: 'dist',
    // Never inline assets as data: URIs (fonts would fall foul of the CSP).
    assetsInlineLimit: 0,
    chunkSizeWarningLimit: 700,
    sourcemap: false,
  },
  // The third-party list is bundled from ../spec (src/lib/thirdparty.ts); the
  // dev server may read it there.
  server: { port: 5173, strictPort: true, fs: { allow: ['.', '../spec/third-party-hosts.json'] } },
  preview: { port: 5173, strictPort: true },
})
