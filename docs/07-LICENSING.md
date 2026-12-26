# Licensing

| Part | Licence | Why |
|---|---|---|
| Homewren, the reference server and web app (`cmd/`, `internal/`, `web/`, `migrations/`) | AGPL-3.0-or-later, with a commercial licence available | Free for families; companies that won't use AGPL pay |
| Protocol spec prose (`spec/*.md`, and the `hfcp` repository) | CC BY 4.0 | Anyone can implement and quote it |
| Schemas and the third-party list (`spec/schemas/`, `spec/third-party-hosts.json`) | MIT | Even proprietary implementations can adopt the protocol without touching the AGPL |
| SDKs and conformance suite (future `sdk/`, `conformance/`) | Apache-2.0 | The same, plus a patent grant |
| Bridge repo for ToS-risky networks | AGPL-3.0 (separate repository) | Can reuse mautrix and Slidge code, which are AGPL |

Add a patent non-assertion pledge for the protocol (anyone implementing the spec won't be sued by the project over patents it holds).

## Gotchas
1. **Contributor licence agreement from the first outside contribution.** Selling commercial licences only works if the project owns, or is licensed to relicense, every line. Use a CLA (or copyright assignment). Without it, an outside contributor's AGPL code can't go into the commercial edition.
2. **Trademark the protocol name**, HFCP, so that "HFCP-compatible" means "passes the conformance suite".
3. **AI-generated code:** copyright offices have taken the position that purely machine-generated material isn't protected. Keep meaningful human design, review and editing, and keep commit history that shows it, so the licensing stays enforceable.
4. **Don't copy AGPL code** (mautrix, Slidge) into the Apache-licensed SDKs or conformance suite.
5. Libraries in use are compatible with AGPL: mautrix-go (MPL-2.0), whatsmeow (MPL-2.0, bridge repo only), mellium/xmpp (BSD-2), pgx (MIT), coder/websocket (ISC), Pion WebRTC (MIT; the calls' media server inside Homewren), the WebRTC SDK for Android (`io.github.webrtc-sdk:android`, BSD-3), Complement (Apache-2.0, test only).
