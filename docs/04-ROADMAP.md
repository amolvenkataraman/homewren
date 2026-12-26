# Roadmap

## Where it stands (25 December 2026)
- **Done:** phases 0 to 3, bridges and bots (4), phone numbers through a provider (5), call recording (6), and Matrix as a built-in bridge to an existing account (7).
- **Children's accounts** (spec §6.13): server, web and Android apps.
- **Account limits** (spec §6.15), polls, lists, pinned messages, sending later, and search that forgives typos: server, web and Android apps.
- **Only on the web app:** making and managing bots, pairing with other servers, adding accounts and resetting passwords.
- **Next:** calls and notifications on a real phone (`android/TESTING_ON_PHONE.md`), a real phone number and real XMPP apps to test with.
- **Later, or not planned:** WhatsApp, Signal and Telegram bridges, SMS through your own phone, a desktop app, being a full Matrix homeserver (7a, 7b).

The plan below is as it was made.

Estimates assume part-time work with coding agents. The slow part is interop with real apps, not writing code, so every phase is gated by an existing test suite.

Reordered on 14 December 2026 (four passes, last one by the owner): **make it usable as a family app first, with calls.** Calls and the Android app (texts and calls, no SMS) come right after the core; Nilaya login (OIDC) is deferred, standard accounts only for now. After the core and push, our own Android app; then federation between HFCP servers and XMPP; then the WhatsApp bridge, lines and calls; Matrix as a full homeserver last. Estimates are the review's (part-time, rough); the original estimates are in brackets.

| Phase | Scope | Estimate | Gate |
|---|---|---|---|
| 0 | Core prototype: native HFCP, web PWA client (see `02-PROTOTYPE-TODAY.md`). Includes the optional domain, per-conversation federation states (no remote servers yet) and the history setting | 3–5 days (1 day) | Acceptance tests |
| 0.5 | Admin page, account settings, thumbnails, push to a self-hosted UnifiedPush distributor only (browser Web Push removed: it relays through vendors). HTTPS for phones (a domain and reverse proxy, self-hosted WireGuard, or the LAN). *Done.* Nilaya OIDC login deferred | 2–3 weeks (1–2 weeks) | Manual and integration tests |
| 1 | **Calls** (voice and video, 1:1 and group) with the media server inside Homewren itself (an SFU built on the Pion library; no LiveKit, STUN or TURN, no other server), in the web client and the app; and our own **app** (Kotlin Multiplatform with Compose Multiplatform; Android built now, iOS later by contributors; sideloaded, runs on de-Googled phones, no third-party services, Nilaya design system): texts first, then calls. Background delivery by a foreground service; UnifiedPush with a self-hosted distributor later. **The family can switch after this.** | 2–3 months | A few weeks of family use on the owner's phone |
| 2 | Federation between HFCP servers: domain verification at pairing (Kith), pinned-key mutual TLS that can run entirely over WireGuard, host-owned conversations, remote members only in conversations with federation `on`, `locked` removing them; the Policy profile (trust ladder, requests inbox) | 2–3 months (1–2 months) | Two-server integration tests |
| 3 | XMPP: client support so Conversations, Monal, Gajim and Dino work (roster, MAM, carbons, stream management, HTTP upload, XEP-0357 push, MUC, direct TLS on 443 via ALPN), then XMPP server-to-server for `on` conversations | 4–6 months (2–3 months) | XMPP Interop Testing, side-by-side runs against Prosody |
| 4 | Bridges and Bots profiles (spec §10–11) in Homewren and the apps; an example bot; a reference `loopback` bridge and a bridge conformance suite in the separate AGPL bridge repo; then a WhatsApp bridge, starting with a 2–3 day spike on reusing mautrix bridgev2 connectors | 1–2 months | Per-bridge tests |
| 5 | Lines: SMS through your own phone, relay-phone texts, provider numbers, Telegram built in, XEP-0114 component port so Slidge gateways plug in | 1–2 months (about 1 month) | Per-backend tests |
| 6 | Call recording with a visible indicator (*done*, spec §6.9), relay-phone call audio (basic calls moved to Phase 1) | 1–2 months | Manual |
| 7 | Matrix through the household's own Tuwunel: an `hcp-matrix` gateway in the bridges repo (mautrix-go appservice plus Matrix encryption at the boundary; Homewren stays plaintext), adopting the owner's existing Matrix account and rooms. No Matrix apps used. See docs/09 | 5–8 weeks | Two test homeservers, then the real one |
| 7a | Matrix client API (Element, Element X) | 4–6 months (2–3 months) | Complement (client tests) |
| 7b | Matrix federation as a full homeserver in Go | 12+ months (4–6 months) | Complement (federation tests) |

Totals: the family can switch after Phase 1, about 3–4 months in; the full vision is about 2.5–3 years (originally about 15 months).

## Risks, in order
1. Matrix federation (state resolution, room versions, edge cases). Now last, so it delays nothing else.
2. XMPP interop now comes early: four client apps, each with quirks, gate Phase 2.
3. WhatsApp bans and protocol changes. Use an older account on a real phone, and keep the family able to fall back to the WhatsApp app.
4. Relay-phone call audio: reading call audio needs system privileges, and there's no public API to inject audio into a cellular call.
5. Push: an iPhone gets PWA push only when the PWA is installed to the home screen (iOS 16.4+); Android is fine.
6. Bridge breakage when platforms change protocols (Instagram did in July 2026).
7. Scope creep: hold the line at core, push and the Android app until the family is using it.
