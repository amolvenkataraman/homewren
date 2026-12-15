# hcpd: a household chat server

The reference server for **HCP**, an open chat protocol for households (working name): one server in your house holds every message, and phones and laptops are windows onto it. No domain needed; federation is opened per conversation.

**A secure channel, not a wiretap.** Your devices talk to your server and nothing else: no Google, Apple or Mozilla push relays, no public STUN servers, no CDNs, analytics or telemetry. Calls too: hcpd is its own media server, in the same single binary. The app runs on de-Googled phones.

- **Protocol:** [`spec/PROTOCOL-v0.1.md`](spec/PROTOCOL-v0.1.md) (CC BY 4.0) and [`spec/schemas/`](spec/schemas) (MIT)
- **Why and how:** [`docs/`](docs) — start with `01-PROJECT.md`; decisions are logged in `09-DECISIONS.md`
- **Web client:** [`web/`](web), a separate app that connects to any HCP server
- **App:** [`android/`](android), Kotlin Multiplatform with Compose (Android now, iOS later), texts and calls, no Google services
- **Licence:** AGPL-3.0-or-later (server)

Status: Phase 1 (calls and the app), plus XMPP apps as clients and XMPP server-to-server (Phase 3; see below). Federation between HCP servers (Phase 2; see below). No Matrix or bridges yet. Performance: [`docs/10-PERFORMANCE.md`](docs/10-PERFORMANCE.md).

## Compliance
HCP ships no compliance features: no scanning, no intercept hooks, no ID or age checks, no mandated retention. Its bot, bridge and admin APIs are open, so an operator can build what their jurisdiction requires. Compliance is the job of whoever runs the server; the developers take no part in it and no liability for it (see the AGPL's warranty and liability sections).

Parental controls are a different thing and are part of HCP: they restrict what a child's account can do (who can reach them, which networks, calls, quiet hours). They don't log or report.

## Run it

Everything, encrypted, from scratch (Postgres, hcpd, and Caddy terminating TLS with a local CA; its config is [`deploy/Caddyfile`](deploy/Caddyfile)):
```
docker compose up -d          # or podman-compose up -d
curl -k https://localhost:8443/.well-known/hcp     # hcpd
```
Browsers must trust Caddy's local CA. Calls need nothing else: hcpd carries their media itself on UDP 7882 (and ICE over TCP on 7881), published by the compose file. Set `HCP_MEDIA_IPS` to the server's LAN address so phones at home can reach it (and to a public address, with both ports forwarded, for calls from outside). There is no STUN or TURN. Postgres and the TLS proxy are yours to run however you like; the compose file is a convenience for now.

For development (Go 1.24+, Postgres 16):
```
docker compose up -d db
export DATABASE_URL='postgres://hcp:hcp@localhost:5432/hcp?sslmode=disable'
go run ./cmd/hcpd -insecure-plaintext-for-testing          # plain HTTP on :8443, local testing only
tools/dev-cert.sh && HCP_TLS_CERT=cert.pem HCP_TLS_KEY=key.pem go run ./cmd/hcpd   # TLS
go test ./...                                              # integration tests need DATABASE_URL
```
Calls are on by default and need no other program: hcpd listens for media on UDP `:7882` and TCP `:7881` and announces the machine's IPv4 addresses. For calls on one laptop, `HCP_MEDIA_IPS=127.0.0.1`; `HCP_CALLS=off` turns them off. Media settings are in [`docs/03-ARCHITECTURE.md`](docs/03-ARCHITECTURE.md).

hcpd refuses unencrypted connections. Give it a certificate (`HCP_TLS_CERT`, `HCP_TLS_KEY`), or put it behind a reverse proxy that terminates TLS and list the proxy in `HCP_TRUSTED_PROXIES` (with `HCP_PUBLIC_URL`). The `-insecure-plaintext-for-testing` flag exists for local testing only. All settings are in [`docs/03-ARCHITECTURE.md`](docs/03-ARCHITECTURE.md).

## Federation with other HCP servers
Two households can share conversations across their servers (spec §12). Each server needs a domain and an `https` URL the other can reach (a VPN or LAN address is fine: the domain is identity, not routing):
```
HCP_DOMAIN=a.example HCP_FEDERATION=closed HCP_FED_URL=https://10.0.0.2:8443/v1 … go run ./cmd/hcpd
```
- **Pair** (closed tier): an admin makes an invite (web admin → Federation, or `POST /v1/admin/federation/invites`) and sends it to the other admin, who pastes it on their server (`POST /v1/admin/federation/peers {invite}`). Both see a six-digit code; read it to each other. `HCP_FED_CA` trusts a private CA for the peer's certificate.
- **Open** tier: `HCP_FEDERATION=open` (or `both`) federates with any HCP server that allows it, by the key its domain publishes. Those servers show as "Unverified", and join only conversations whose owner allows any server.
- **Use it:** an owner opens a group to federation, then adds `bob@b.example`. A direct conversation with `bob@b.example` just works. Locking a conversation removes everyone from other servers.
- **Two servers on one laptop:** `tools/dev-cert.sh`, then run two hcpd processes with separate databases, `HCP_TLS_CERT`/`HCP_TLS_KEY`/`HCP_FED_CA` all pointing at the dev cert, `HCP_DOMAIN=a.example` / `b.example`, `HCP_LISTEN=:18471` / `:18472` and matching `HCP_PUBLIC_URL=https://localhost:1847x`.

## XMPP apps (Conversations, Monal, Gajim, Dino)
hcpd can also speak XMPP, so existing XMPP apps sign in as your server's users and chat with people on HCP apps: same conversations, same history (spec §14). Turn it on with a domain and hcpd's own certificate (XMPP can't go through an HTTP-only proxy):
```
HCP_DOMAIN=home.example HCP_XMPP=on HCP_TLS_CERT=cert.pem HCP_TLS_KEY=key.pem go run ./cmd/hcpd
# ports: 5222 (STARTTLS, required) and 5223 (direct TLS); change with HCP_XMPP_ADDR / HCP_XMPP_TLS_ADDR
```
The certificate must cover `home.example` (apps check the XMPP domain, not the host name they dial). Uploads go over the HTTPS API, so `HCP_PUBLIC_URL` must be reachable by the phones. DNS lets apps find the server on their own:
```
_xmpp-client._tcp.home.example.  SRV 0 5 5222 chat.home.example.
_xmpps-client._tcp.home.example. SRV 0 5 5223 chat.home.example.
```
- **Account:** your HCP username and password, as `you@home.example`. Without DNS, set the host and port by hand: in Conversations, "Hostname" and "Port" under advanced account settings (enable "Show advanced settings"); in Gajim, Accounts → your account → Connection → custom host and port; Dino has no manual host setting, so add the SRV records. Each app shows up as a device (`XMPP: <resource>`) in HCP's device list.
- **Contacts:** everyone on your server is in your roster. Groups appear as rooms (`<conversation id>@groups.home.example`), joined automatically from bookmarks.
- **Encryption:** turn OMEMO off for HCP contacts. The server keeps history readable to your household by design and refuses encrypted messages with an explanation. Without PEP, apps usually fall back to plain on their own.
- **Push:** use F-Droid Conversations, which keeps its own connection. The Play Store build's push server (`p2.siacs.eu`) relays through Google and is refused, and so is the hosted `up.conversations.im`. With server-to-server on (below), push to a self-hosted app server works (Prosody's `mod_unified_push`, or the "up" proxy you run), and notifications carry only a count.
- **Other XMPP servers:** with `HCP_FEDERATION=open` (or `both`), hcpd also talks to other XMPP servers, so you can chat with `friend@jabber.org` and join rooms elsewhere. Those chats show as "Another network" (yellow lock) in HCP apps. It needs TLS everywhere, a certificate covering `home.example` and `groups.home.example`, port 5269 (and 5270 for direct TLS, `HCP_XMPP_S2S_ADDR` / `HCP_XMPP_S2S_TLS_ADDR`) reachable from the internet, and DNS:
  ```
  _xmpp-server._tcp.home.example.         SRV 0 5 5269 chat.home.example.
  _xmpps-server._tcp.home.example.        SRV 0 5 5270 chat.home.example.
  _xmpp-server._tcp.groups.home.example.  SRV 0 5 5269 chat.home.example.
  ```
  To add someone from another XMPP server to a group, open the group to federation with "any server" first. An HCP app can start a chat with an XMPP contact once they're known here (they wrote first, or you wrote from an XMPP app). Block spammers from your XMPP app (XEP-0191): a person, or a whole server.
- **Not yet:** avatars, end-to-end encryption.

The web client:
```
cd web && npm ci && npm run dev     # http://localhost:5173, then enter your server's address
```

## XMPP gateways (Slidge: Telegram, Signal, Mattermost)
hcpd accepts XMPP gateways such as [Slidge](https://slidge.im)'s slidgram (Telegram), slidgnal (Signal) and matteridge (Mattermost) as XMPP components (XEP-0114). Each one is a **bridge** (spec §10, §14.13): its contacts become bridged users, every household member must allow it before it can reach them, and HCP apps show its lock (Telegram red; Signal amber, "encrypted to the home server", never end to end). Slidcord (Discord) is refused: it is a self-bot against Discord's terms. This is tested against a fake gateway only so far, not a real Slidge.

1. Turn on the component port, on the loopback (`HCP_XMPP=on` is needed):
   ```
   HCP_XMPP_COMPONENT_LISTEN=127.0.0.1:5347
   ```
2. Register the gateway as a bridge, as an admin. The `domain` is its own subdomain of your XMPP domain; `reaches` is what it connects to:
   ```
   curl -H "Authorization: Bearer $ADMIN" -d '{"net":"telegram","prefix":"tg.","name":"Telegram","federated":false,
     "reaches":["telegram.org"],"transport":"xmpp-component","domain":"telegram.home.example"}' https://chat.home.example/v1/admin/bridges
   ```
   The answer's `secret` is shown once. `POST /v1/admin/bridges/{id}/token` makes a new one (and drops the gateway's connection).
3. Run the gateway on the same machine, for example slidgram's config:
   ```
   jid = telegram.home.example
   secret = hcp_component_…
   server = 127.0.0.1
   port = 5347
   user-jid-validator = .*@home\.example
   upload-service = upload.home.example
   ```
   Don't set `use-attachment-original-urls`: hcpd removes links to refused hosts such as Telegram's, so files should come through your server's upload. Slidge may ask for XEP-0356 privileges; hcpd grants only sending messages as people who allowed it.
4. Each person allows the gateway in the HCP app (Networks), then registers with it from an XMPP app (Conversations, Gajim): find `telegram.home.example` in the server's services and run "Register", or send `register` to it in a chat. hcpd passes this through but stores none of it. Their Telegram chats then appear in the HCP app; groups appear as HCP groups (hcpd joins them for the person).

People who use only HCP apps can't register with a gateway yet; they need an XMPP app once.

**Security notes.**
- **The secret** is the gateway's whole credential: it can send as any contact on its network, and as people who allowed it. Keep it in the gateway's config only (readable by its user). The database stores a hash and a nonce; the secret is derived from `component.key` in `HCP_DATA_DIR`, so back that file up with the database and keep both private.
- **Keep the port on the loopback.** Component streams are plaintext. hcpd refuses LAN addresses unless `HCP_XMPP_COMPONENT_LAN=on` (anyone on the LAN could read the traffic) and public ones unless `HCP_XMPP_COMPONENT_ANY_ADDRESS=on`; put the gateway on the same machine.
- **What the gateway sees:** every message in its portals, both ways, in plaintext, and the presence of people who allowed it. It sees nothing from conversations it isn't in, and a household member's other chats never reach it. The network behind it (Telegram, Signal) sees what that network always sees; that is why HCP apps show the lock.
- **Only the account's owner writes through it.** Someone else added to a portal can read it but their messages aren't sent: the remote account belongs to one person.
