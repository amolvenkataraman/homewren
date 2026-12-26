# CLAUDE.md: working rules for this repo

## What this is
**Homewren**: a chat server for a household, with its web and Android apps. One server in your house holds every message, and phones and laptops are thin windows onto it. It speaks **HFCP** (Household Federated Communication Protocol), an open protocol defined in its own repo, `amolvenkataraman/hfcp`. Read `docs/00-HOW-IT-WORKS.md` for how it works and `docs/01-PROJECT.md` for the why. Decisions that changed the original handoff are logged in `docs/09-DECISIONS.md`.

**Which name where:** HFCP is the protocol: everything on the wire, other servers, "an HFCP app". Homewren is this implementation: the program `homewren`, the `HOMEWREN_*` settings, `com.amolven.homewren`. People see neither: the app is called "Chat" in the browser tab and on the phone.

## Stack (decided, don't relitigate)
- **Go 1.24+** (the dev laptop has 1.27.5 in `~/.local/go`), one static binary. Use the stdlib `net/http` router (Go 1.22+ method and path patterns). Don't add a web framework.
- **Postgres 16+** through `github.com/jackc/pgx/v5`. No ORM. Write plain SQL in `internal/store`.
- **WebSocket:** `github.com/coder/websocket`.
- **Passwords:** argon2id (`golang.org/x/crypto/argon2`).
- **IDs:** UUIDv7 (`github.com/google/uuid`), rendered with a type prefix (`u_`, `d_`, `c_`, `m_`, `k_` call). See the spec.
- **Web client:** a separate app, never served by Homewren (server and client are separate, like a mail server and webmail). React + TypeScript + Tailwind CSS v4, built with Vite in `web/`. Keep dependencies minimal: no UI kit or state library. No inline scripts or styles in the build, no CDN, no `dangerouslySetInnerHTML`.
- **Migrations:** numbered SQL files in `migrations/`, applied at startup by a tiny runner (a `schema_migrations` table). No migration framework. One exception: each Matrix account has its own two schemas (`bridge_matrix_<hash>_a` and `_b`, `internal/bridgehost/account.go`), where mautrix runs its own upgrades for its crypto and state tables (they follow its version). Never put a mautrix table in a schema accounts share. The bridge's own tables, in schema `bridge_matrix`, are in numbered migrations (0018, 0019).

## Layout
```
cmd/homewren/main.go      entrypoint: config, migrations, HTTP server
internal/config           env-based config
internal/store            all SQL; one file per aggregate (users, convs, messages, events, media)
internal/auth             password hashing, sessions/tokens, middleware
internal/api              HTTP handlers, JSON in/out, error mapping
internal/hub              in-memory fan-out of new events to open WebSockets and long-polls
internal/mirror           people's status outside this server (spec §6.12): decided by store.StatusSharing, yellow lock or better
internal/media            content-addressed blob storage on disk
web/                      the separate PWA web client (React + Tailwind, Vite); not part of the Go build
internal/localaccess      local access (spec §4.1): LAN and VPN addresses, the local listener's own certificate
internal/tlscert          TLS certificate loading and reloading
deploy/, docker-compose.yml, Dockerfile   container setup (Caddy terminates TLS in compose)
migrations/               SQL
spec/                     protocol spec and JSON Schemas (licensed separately, see docs/07)
docs/                     project docs (start with 00-HOW-IT-WORKS.md; 03 has every setting; 10 the load tests)
internal/push             Web Push (RFC 8291 encryption, VAPID)
internal/sfu              the calls' media server, in-process (Pion WebRTC SFU: ICE-lite, host candidates only)
internal/sfu/share.go     what each listener's link carries (spec §6.9, Weak connections): estimate.go, downlink.go, red.go, repair.go, quality.go
internal/sfu/link.go      calls between servers (spec §12.11): one media link per server to the call's host; internal/api/fed_calls.go keeps it
internal/xmpp/jingle.go    calls with XMPP apps (spec §14.14); internal/sfu/app.go is their media, internal/api/xmpp_calls.go the way into calls
internal/callrec          call recordings (spec §6.9): decode, mix, one Ogg Opus file; internal/sfu/recording.go decides when sound may reach it
internal/textfold         search's other spellings and scripts: words as hashes of how they sound (docs/03, Search)
internal/speech           voicemails as text, off by default: Whisper in plain Go, in a process of its own (`homewren speech-worker`)
internal/store/cards.go   messages people change together (spec §6.5): one file per kind, here and in internal/api
internal/thirdparty       the third-party refusal list (spec §5.4), built from spec/third-party-hosts.json
internal/bridgehost       built-in bridges (spec §10.10): worker supervision, private socket, sealed secrets, scoped outbound dialer
internal/bridges/<net>    built-in bridge modules (matrix); they talk to homewren only through the §10 API (internal/bridges/hfcp)
third_party/mautrix       trimmed, patched copy of mautrix-go (goolm only, no cgo); see its HOMEWREN-PATCHES.md
tools/calllab             calls over a bad link, between headless Chromes: what is really heard and seen
tools/loadtest            load generator: throughput, fan-out, bandwidth, memory
android/                  Kotlin/Compose app (texts and calls); see android/README.md
```

## Rules
- **A secure channel, not a wiretap (the owner's non-negotiable, forever).** One company seeing who you message is worse than plaintext on a server in your home. Inside the protocol (a client and its own server, HFCP server to HFCP server) no company that gains that view or control is ever in the path: never Google Play Services/FCM, browser Web Push, public STUN/TURN or hosted media (LiveKit Cloud included), telemetry, crash reporting, code/font CDNs, hosted AI or big-tech services. Push goes only to the operator's own UnifiedPush distributor (`HOMEWREN_PUSH_HOSTS`). Calls route all media through Homewren's own in-process SFU (`internal/sfu`) with an empty ICE list: no separate media server, no STUN or TURN server (its own media port only answers XMPP apps that ask for their address, spec §14.14), nothing but the one binary (the owner's rule: libraries yes, other servers no). Operator-chosen cloud hosting, tunnels and proxies are allowed but shown: amber when the encryption passes through untouched (Tailscale, TCP/TLS passthrough), red when the provider decrypts (Cloudflare Tunnel or proxy, ngrok HTTP, any TLS-terminating CDN). Anything that decrypts is red. Bridges (WhatsApp, carrier lines) are outside the protocol; public CA certificates are fine. Spec §1 principle 10.
- **No compliance machinery (the owner's rule).** Neither HFCP nor Homewren has features whose purpose is complying with government rules: no content or client-side scanning, no lawful-intercept hooks or key escrow, no ID or age verification, no mandated retention or logging, no reporting to authorities, no geo-blocking. The APIs (bots, bridges, admin) are open enough for an operator to build what they need; compliance is the job of whoever runs the server, and the developers take no part or liability in it. Ordinary household admin tools (moderation, deleting accounts, reach limits) are fine, and **parental controls are wanted**: account restrictions (who can contact a child, reach, bridges, federation, calls, quiet hours), never logging or monitoring features.
- **Third parties: refuse or warn (spec §5.4).** The canonical list is `spec/third-party-hosts.json`; each category's `action` is `refuse` (enforced like plaintext, `transport.third_party`, never configurable away) or `warn` (allowed, reported in discovery `warnings`, shown by clients). It is embedded via `homewren/spec` and enforced by `internal/thirdparty`; clients bundle it too. Every outbound HTTP client in Homewren goes through `thirdparty.Transport`/`DialContext`. Admins can only add entries (`blocked_hosts` table). Add offenders to the list, not to code; audit new libraries for built-in hosts (WebRTC SDKs often fall back to Google STUN when given no ICE servers); run `tools/check-third-party.py` on built artifacts.
- **The spec is the contract.** The definition is the `hfcp` repo (`amolvenkataraman/hfcp`), which knows nothing of this server. `spec/PROTOCOL-v0.1.md` is this repo's copy, with the same section numbers and details of this server added; code comments and tests point at it. If code and spec disagree, either fix the code or change the spec, and say which in the commit message.
- **Protocol changes go to the `hfcp` repo first, then here:** the copy, `spec/schemas/` and the code, in one change. Keep names of this server (settings, paths, limits it chose) out of the `hfcp` repo. The old claude.ai artifact of the spec isn't updated any more.
- **Addresses depend on context.** Store localparts only; render bare addresses outside conversations and in `off` conversations, qualified ones in `on`/`locked` conversations (spec §3.2). Accept bare usernames everywhere.
- **A write outlives its client.** Requests other than GET run on a context that a dropped connection doesn't cancel (`internal/api/deadline.go`), so what is stored is always announced.
- **Every write is idempotent.** Message sends carry `txn`; the pair (device, txn) is unique, and a retry returns the original message.
- **The host assigns order.** Never trust client timestamps for ordering. Per-conversation `n` and global event `seq` come from the database inside one transaction.
- **Events commit in seq order.** `seq` comes only from the `event_seq` counter row via `store.appendEvent`; never a sequence, never a direct insert into `events`. Lock order: conversation row, then `event_seq`, taken last. Lock conversation and message rows with `FOR NO KEY UPDATE`, never `FOR UPDATE`: event and message inserts take foreign-key `KEY SHARE` locks after `event_seq`, and `FOR UPDATE` blocks those (a real deadlock the tests caught).
- **Deleted means gone.** Message events store only the message id and are filled in with current state when served. Deleting a message also deletes its revisions.
- **Ephemeral means not stored.** `persist: false` messages never touch Postgres and can't carry files. They go through the hub only.
- **Values from users are text.** The web client renders user content as React text (never `dangerouslySetInnerHTML`); message spans become React elements.
- **Encrypted or refused.** Every request must arrive over TLS, or from a trusted proxy that reports HTTPS (`Server.secure`). Plain HTTP only with the `-insecure-plaintext-for-testing` flag; never make that an env variable or config default.
- **API-only, cross-origin.** CORS on every endpoint; auth is bearer tokens, never cookies.
- **Errors** use the shape `{"error":{"code":"…","message":"…"}}` with the codes listed in the spec.
- **Tests:** `go test ./...` runs unit tests. Integration tests need `DATABASE_URL`, and `docker compose up -d db` provides one. Every acceptance test in `docs/02-PROTOTYPE-TODAY.md` should have a matching integration test.
- **Built-in bridges** (spec §10.10) run as a supervised copy of Homewren (`homewren bridge-worker <net>`) and use only the §10 bridge API over Homewren's private socket, never Homewren's tables. Every outbound connection goes through `bridgehost`'s scoped dialer (the bridge's `reaches`, §5.4); never `http.DefaultClient`, `http.Get` or `net.Dial` in `internal/bridges` or `internal/bridgehost`. Off by default; an admin turns each network on. Every other bridge stays external (`homewren-bridges`).
- **Keep it boring.** No microservices, no message queue, no Redis, no sidecars (calls included). One process, one database, files on disk.
- **Licence header:** Go files are AGPL-3.0-or-later (add an SPDX line). Files in `spec/` are CC BY 4.0 (prose) or MIT (schemas and `third-party-hosts.json`).

## Commands
```
export PATH=$HOME/.local/go/bin:$PATH        # Go on the dev laptop
docker compose up -d db                       # Postgres for dev (podman-compose on the dev laptop)
DATABASE_URL=postgres://homewren:homewren@localhost:5432/homewren?sslmode=disable go run ./cmd/homewren -insecure-plaintext-for-testing   # local testing only
tools/dev-cert.sh && HOMEWREN_TLS_CERT=cert.pem HOMEWREN_TLS_KEY=key.pem DATABASE_URL=… go run ./cmd/homewren   # TLS on :8443
DATABASE_URL=postgres://homewren:homewren@localhost:5432/homewren?sslmode=disable go test ./...
cd web && nvm use 22 && npm ci && npm run dev   # web client on :5173 (Vite 8 needs Node 20.19+); enter the server address at login
```
