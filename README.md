# Homewren: a household chat server

Chat and calls for a household, on a server of its own. One server in your house holds every message, and phones and laptops are windows onto it. It's one program and one Postgres database.

**Homewren** is the server and its apps; the apps are called just "Chat" in a browser tab and on a phone. They speak **HFCP** (Household Federated Communication Protocol), an open protocol that anyone can implement and that has its own repository, [`hfcp`](https://github.com/amolvenkataraman/hfcp).

**A secure channel, not a wiretap.** Your devices talk to your server and nothing else: no Google, Apple or Mozilla push relays, no STUN or TURN servers, no CDNs, analytics or telemetry. Calls too: Homewren is its own media server.

**What it does**
- Chats and groups with replies, edits, reactions, files, search and disappearing messages, on the web and Android
- Voice and video calls, voicemail, and recording that everyone in the call is told about
- Online, away and do not disturb; requests from strangers; a limit for each account on who it can talk to
- A lock on every chat that says who else could see it
- Works at home when the internet is out
- Optional, off until you turn it on: other HFCP servers, XMPP apps and servers, Matrix (built in), bots, and external bridges for phone numbers (Telnyx, Twilio, VoIP.ms) and Discord, in the `homewren-bridges` repo

Everything above is built and tested. Phone numbers have been tested only against stand-ins for the phone companies so far.

## Read next
| | |
|---|---|
| [`docs/00-HOW-IT-WORKS.md`](docs/00-HOW-IT-WORKS.md) | **Start here:** the whole system in a few pages |
| [`docs/03-ARCHITECTURE.md`](docs/03-ARCHITECTURE.md) | Every setting, [upgrading from before the new names](docs/03-ARCHITECTURE.md#upgrading-from-before-the-new-names), the tables, how writes stay in order |
| [`docs/12-LOCAL-ACCESS.md`](docs/12-LOCAL-ACCESS.md) | Using it at home without the internet |
| [`docs/13-XMPP.md`](docs/13-XMPP.md), [`docs/06-PHONE.md`](docs/06-PHONE.md), [`docs/11-MATRIX-CUTOVER.md`](docs/11-MATRIX-CUTOVER.md) | XMPP, phone numbers, moving from the old Matrix gateway |
| [`web/README.md`](web/README.md), [`android/README.md`](android/README.md) | The apps |
| [`spec/PROTOCOL-v0.1.md`](spec/PROTOCOL-v0.1.md) | This server's copy of the protocol (CC BY 4.0) and its [schemas](spec/schemas) (MIT). The definition is in the [`hfcp`](https://github.com/amolvenkataraman/hfcp) repository |
| [`docs/01-PROJECT.md`](docs/01-PROJECT.md), [`docs/09-DECISIONS.md`](docs/09-DECISIONS.md) | Why it is this way |

## Compliance
Homewren ships no compliance features: no scanning, no intercept hooks, no ID or age checks, no mandated retention. Its bot, bridge and admin APIs are open, so an operator can build what their jurisdiction requires. Compliance is the job of whoever runs the server; the developers take no part in it and no liability for it (see the AGPL's warranty and liability sections).

Parental controls are a different thing: children's accounts restrict what a child's account can do (who can reach them, which networks, calls, attachments, quiet hours; spec §6.13), and an admin can limit any account, such as a friend's (spec §6.15). They don't log or report. The web client has the screens for them; the Android app doesn't yet.

## Run it
Homewren accepts only encrypted connections. Either put it behind a reverse proxy that has the certificate:
```
DATABASE_URL=postgres://… HOMEWREN_PUBLIC_URL=https://chat.example.org HOMEWREN_TRUSTED_PROXIES=127.0.0.1 HOMEWREN_LISTEN=127.0.0.1:8443 \
HOMEWREN_TLS_PROXY_CERT=/etc/ssl/chat.example.org/fullchain.pem ./homewren
```
`HOMEWREN_TLS_PROXY_CERT` is the certificate your proxy uses (not its key), in a place Homewren can read. Without it the phone app shows a red lock on every chat, because it can't tell your proxy from a company that decrypts. Or give Homewren a certificate of its own (`HOMEWREN_TLS_CERT`, `HOMEWREN_TLS_KEY`). Then:
1. **Make the admin:** `echo 'a good password' | ./homewren -create-admin alice`, with the same settings. Admins make the other accounts in the web app.
2. **Open UDP 7882 and TCP 7881** to Homewren itself for calls, and set `HOMEWREN_MEDIA_IPS` to the addresses your devices reach the machine at. A proxy doesn't carry them.
3. **Put the web app** (`web/dist`) on any HTTPS web server and enter your server's address.
4. **Back up** the database and `HOMEWREN_DATA_DIR` together. Keep that folder somewhere permanent: it holds uploads and keys.

`docker compose up -d` starts Postgres, Homewren and Caddy with a local certificate, to try it out (`curl -k https://localhost:8443/.well-known/hfcp`).

## Work on it
Go 1.24+, Postgres 16, Node 20.19+:
```
docker compose up -d db
export DATABASE_URL='postgres://homewren:homewren@localhost:5432/homewren?sslmode=disable'
go run ./cmd/homewren -insecure-plaintext-for-testing # plain HTTP on 127.0.0.1:8443, for testing only
cd web && npm ci && npm run dev                       # http://localhost:5173
go test ./...                                         # integration tests need DATABASE_URL
```
In that test mode the first person to sign up is the admin (start with `HOMEWREN_ALLOW_REGISTER=true`), because nobody else can reach the server. For calls on one laptop set `HOMEWREN_MEDIA_IPS=127.0.0.1`. `tools/dev-cert.sh` makes a certificate for testing with TLS. The working rules are in [`CLAUDE.md`](CLAUDE.md).

## Other HFCP servers
Two households can share conversations (spec §12). Each server needs a domain, which is its name and needn't point at it, and an `https` address the other can reach, a VPN address included:
```
HOMEWREN_DOMAIN=a.example HOMEWREN_FEDERATION=closed HOMEWREN_FED_URL=https://10.0.0.2:8443/v1 …
```
- **Pair:** one admin makes an invite (Admin › Federation) and sends it to the other, who pastes it on their server. Both see a six-digit code: read it to each other. `HOMEWREN_FED_CA` trusts a private certificate authority. A paired server's key never changes by itself: if a server was set up anew, remove it first, then pair again.
- **Open tier** (`HOMEWREN_FEDERATION=open` or `both`): any HFCP server that proves its domain. These show as "Unverified", and join only conversations whose owner allows any server.
- **Use it:** a direct chat with `bob@b.example` just works. For a group, its owner opens it to federation first. Locking a conversation removes everyone from other servers.

## Licence
AGPL-3.0-or-later. The spec is CC BY 4.0, and its schemas and host list MIT.
