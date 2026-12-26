# Web app

React, TypeScript and Tailwind, built with Vite into static files. It works with any HFCP server: you type the address at sign-in. The server never serves it.

```
nvm use 22 && npm ci
npm run dev          # http://localhost:5173
npm test             # unit tests of the plain logic in src/lib
npm run build        # type-checks, then writes dist/
```
Put `dist/` on any web server, over HTTPS: browsers give the microphone, camera and installing only to HTTPS pages (and `localhost`).

## How it works
- **State** is one object in memory (`lib/store.ts`), rebuilt from `/sync` when the page loads. Components read it with `useStore()` and are redrawn after `changed()`. Only the sign-in and small settings are saved in the browser.
- **Live updates** (`lib/sync.ts`): one WebSocket that follows the event log from the last `seq` seen, or long-polling if WebSockets don't get through. Seeing an event twice does no harm.
- **Sending** (`lib/actions.ts`): a message appears at once as *pending* and is retried with the same `txn` until the server has it. Unsent texts survive a reload (`lib/outbox.ts`).
- **Calls** (`lib/call.ts`): WebRTC to the server only. Signalling uses the same WebSocket.
- **It talks to its server and nothing else.** `lib/guard.ts` blocks every other host at run time and narrows the page's content security policy once the server is known.
- **Your text is text.** Messages become React elements (`lib/text.tsx`), never HTML.

## Where things are
| Screen | File in `src/components` |
|---|---|
| Conversation list, account menu | `Sidebar.tsx` |
| Search: the box, filters and results | `Search.tsx` (what typed text means: `lib/search.ts`) |
| A chat: scrolling, day marks, the header | `ChatView.tsx`, `Message.tsx`, `MessageMenu.tsx` |
| The message box, `/` commands, `@` mentions | `Composer.tsx`, `BotTools.tsx` |
| The details panel | `InfoPanel.tsx` |
| Calls, phone calls, recording, voicemail | `Call.tsx`, `PhoneCall.tsx`, `Phone.tsx`, `Recording.tsx`, `Voicemail.tsx` |
| Settings, administration, bridges and bots | `Account.tsx`, `Admin.tsx`, `Bridges.tsx`, `Agents.tsx` |
| Locks and warnings | `ThirdParty.tsx`, `Tier.tsx`, `Marks.tsx` |
| Buttons, dialogs, menus, icons | `ui.tsx` |

## Rules
- No UI kit, state library, CDN, inline script or style, or `dangerouslySetInnerHTML`.
- Logic that can be tested without a browser goes in `src/lib` with a test in `test/`.
- Check a layout change at phone, tablet and desktop widths, in light and dark. `tools/web-panel-check.mjs` measures the details panel at many widths. Inside a chat, use container widths (`@3xl/chat`, `@xl/head`), because the panel makes the chat narrower than the window.
