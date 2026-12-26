# HFCP protocol, draft v0.1

Status: draft for the reference prototype, revised 21 December 2026 (push, administration, thumbnails, calls, no third parties, bridges, bots and presence). Licence: CC BY 4.0 (this document), MIT (schemas in `schemas/`).
The key words MUST, SHOULD and MAY are as in RFC 2119. HFCP stands for Household Federated Communication Protocol.

> **The definition of the protocol is the [`hfcp`](https://github.com/amolvenkataraman/hfcp) repository.** This is the copy that Homewren's code comments and tests point at. The section numbers are the same, and it adds details of this server: "the reference server" here is Homewren. Where the two disagree about the protocol, `hfcp` is right. Changes go there first.

## 1. Design principles
1. **One server is the truth.** Clients are views. A client MAY drop its cache at any time and rebuild from the server.
2. **One transport:** HTTPS plus one WebSocket, JSON bodies, UTF-8.
3. **One sync primitive:** "give me everything after N". Clients, push and federation (§12) all use it.
4. **The host orders.** The server hosting a conversation assigns each message's number `n` and receive time. Client clocks are hints.
5. **Servers and clients are separate.** A server is an API only. Clients, web ones included, are hosted anywhere and connect to any server, the way mail clients connect to mail servers.
6. **Encrypted or nothing.** A server refuses any connection that wasn't encrypted from the client, except in an explicit test mode.
7. **Local first.** A server needs no domain, and every conversation is local only until its owner opens it to federation. Federation is per conversation and one way.
8. **Small core, optional profiles.** A minimal implementation does Core only.
9. **Graceful degradation.** Every non-text message carries fallback text; unknown types are shown as that text.
10. **A secure channel, not a wiretap.** Security here is opinionated. One company seeing the metadata of who you talk to, when and how often is worse than plaintext messages on a server in your own home. So inside the protocol (a client and its own server, and HFCP servers federating with each other), no company that would gain that view or that control is ever in the path. That rules out vendor push services, public or hosted STUN/TURN and media servers, telemetry, hosted AI and big-tech services, and "phone home" of any kind. A client connects to its server, calls included, and to nothing else. Infrastructure the operator chose is different: cloud hosting, a tunnel, a CDN or proxy in front of the server is a "pre-swallowed poison pill". It is controllable and replaceable, not a messaging company's terms of service, so it is allowed and shown to people as a warning (§5.4). Bridges to other networks (§10) obviously reach outside parties; they are separate, optional and labelled as such. Certificates from a public CA are fine.

## 2. Profiles
| Profile | Contents | Required |
|---|---|---|
| Core | Accounts, devices, conversations, messages, edits, deletes, reactions, read markers, event log, sync, discovery | Yes |
| Media | Uploads, content-addressed files, signed download URLs, thumbnails | SHOULD |
| Search | Server-side full-text and substring search | SHOULD |
| Push | Wake-ups with no message content, sent only to a push distributor the operator runs (UnifiedPush), never a vendor's push service | MAY |
| Admin | Account administration and server settings | MAY |
| Federation | A server domain, per-conversation federation, paired and open servers, one host per conversation, server-to-server sync (§12) | MAY |
| Calls | Voice and video calls in a conversation: ringing, joining, a call log; media through the server itself (version 2) | MAY |
| Lines | Phone numbers as first-class objects (relay phone or provider) | MAY |
| Bridges | A separate program, set up for one person, mirrors their chats on another network (§10) | MAY |
| Bots | Accounts driven by programs: commands, buttons, webhooks; read only what they need (§11) | MAY |
| Policy | Account trust levels, requests inbox (§6.10), children's accounts (§6.13), account limits (§6.15) | MAY |
| Presence | Online, idle, do not disturb and invisible, among the people on one server, and to people they chat with elsewhere over a yellow lock or better (§6.12) | MAY |
| XMPP | XMPP apps sign in as the server's users: chats, groups as rooms, archive, carbons, uploads; with open federation, contacts and rooms on other XMPP servers (§14) | MAY |

A server lists the profiles it implements in its discovery document.

### 2.1 Versions and features
Discovery (§4) carries the protocol `version` (`0.1`) and `features`, the features the server implements. Feature names are stable: new features get new names, and names are never reused or renamed.

| Feature | Covers | Required |
|---|---|---|
| `edit` | Editing your own messages | Base |
| `delete` | Deleting messages, purged everywhere | Base |
| `reactions` | Emoji reactions | Base |
| `replies` | Replies (`reply_to`) | Base |
| `read` | Read markers and unread counts | Base |
| `files` | Attachments | Base |
| `shared_history` | The `shared` history setting (§6.4) | Base |
| `ephemeral` | Messages that are never stored (`persist: false`) | Base |
| `later` | Messages sent at a chosen time (§7.1; this server only) | Optional |
| `search` | Server-side search | Optional |
| `pins` | Pinned messages (§6.14) | Optional |
| `calls` | Voice and video calls (§6.9) | Optional |
| `polls` | Polls (`msg.poll`, §6.5) | Optional |
| `bots` | Bots (§11) | Optional |
| `lists` | Shared lists (`msg.list`, §6.5) | Optional |

- Every server implements the base features. Optional features are the ones not every server can afford, such as calls, which relay media.
- **Per conversation.** A conversation's `features` (§6.2) are what every party in it supports:
  - this server's `features`;
  - narrowed by each HFCP server with members in it, to what that server carries across servers (`GET /fed/info`, §12.5). An older server lacks newer features, so a newer server degrades to what an older one supports. Federation v0.1 doesn't carry `ephemeral` or `shared_history`; it carries `calls` between servers that both list it (§12.11);
  - narrowed by each other network in it. XMPP: `edit`, `reactions`, `replies`, `read` and `files`, and in direct conversations `calls` (§14.14). Each bridge declares what it carries (§10.1); Matrix is a bridge.
  - `search` runs on this server's copy of the conversation, so other parties don't narrow it.
- Apps show a feature only when the conversation lists it. A new optional feature, or a new optional transport, slots into the same list.

## 3. Identifiers

### 3.1 Usernames and the server domain
- A **username** (localpart) is lowercase `[a-z0-9._-]{1,64}`, and not only dots (`..` means another folder in a URL path). It never contains `/` or `*`: those mark bridged addresses (§3.2), which therefore can't collide with a username.
- The **server domain** is optional. A server without one is fully local: it works on its own, and none of its addresses carry a domain.
- A domain is needed only to open conversations to federation (and, later, for the XMPP and Matrix front doors). It is the server's **identity**: paired servers MAY verify it when they pair, by fetching `https://<domain>/.well-known/hfcp` once, and open-tier servers are known by it (§12.1). It is **not** necessarily how the server is reached: server-to-server traffic MAY run entirely over a VPN, and the domain need not resolve to the server.
- A server MAY add, change or remove its domain only while none of its conversations has ever had federation turned on. After that the domain is fixed, because paired servers know the server and its users by it.

### 3.2 Addresses
- A **bare address** (`alice`) is a user of the server you are talking to.
- A **qualified address** (`alice@home.example`) names the user's server.
- A server MUST accept a bare address as one of its own users, and MUST accept its own users' qualified addresses when it has a domain. It MUST reject an address qualified with another domain unless it implements Federation.
- **Which form a server sends:**
  - Outside any conversation (`/v1/me`, the user directory, login): bare.
  - Inside a conversation whose federation is `off`: bare.
  - Inside a conversation whose federation is `on` or `locked`: qualified, for every member, including local ones.
- **Comparing addresses:** clients compare canonical forms. To canonicalize a bare address, append `@` and the server's domain from discovery; if the server has no domain, the bare form is canonical. People are shown by display name, so the two forms rarely matter to users.
- Mapping to other networks (once the server has a domain): XMPP `alice@home.example`, Matrix `@alice:home.example`.
- **Bridged addresses.** A person reached through a bridge (§10.3) is `<net>/<id>`: the bridge's network code, a `/`, and how that network names them, such as `matrix/bob:matrix.org`, `discord/80351110224678912` or `whatsapp/+15551234567`. A bridge's own user is `*<net>/<owner>`, such as `*discord/alice` (§10.1). Both are users of this server, and qualify like any other (`matrix/bob:matrix.org@home.example`: the server's domain after the last `@`). They are case-insensitive; the `id` is opaque to the server, and may contain `/` and `:` but not `@` or whitespace.
  - **To parse one**, whether or not the server has bridges (a server that implements Federation has to, §12.8):
    1. Split at the last `@`. What follows is the domain of the server the user belongs to; what precedes is the local part. A bare address has no `@` and is all local part.
    2. If the local part starts with `*`, it is a bridge's own user. Drop the `*` and split at the first `/`: the network code, then the owner's username.
    3. Otherwise, if it contains a `/`, it is a bridged person. Split at the first `/`: the network code, then the `id`, which may contain more `/`.
    4. Otherwise it is not a bridged address: it is a username (§3.1), which never contains `/` or `*`, or it carries another network's scheme, such as `xmpp:` (below).

    | Address | Network | `id` or owner | Domain |
    |---|---|---|---|
    | `matrix/bob:matrix.org@home.example` | `matrix` | `id` `bob:matrix.org` | `home.example` |
    | `*discord/alice@home.example` | `discord` | owner `alice` | `home.example` |
  - **In URLs** an address is one path segment, so its `/` is percent-encoded: `DELETE /conversations/{id}/members/matrix%2Fbob%3Amatrix.org`. Clients encode every address they put in a path.
  - **In XMPP** they are escaped with XEP-0106 (§14.3): `matrix\2fbob\3amatrix.org@home.example`, `*discord\2falice@home.example`.
  - **Typed by a person** in New chat, `<net>/<text>` asks the person's own bridge for that network to open the chat (§10.5).
- **People on other networks** are named by a network-qualified address: the network's URI scheme and their address, such as `xmpp:bob@example.com` (RFC 5122). People on HFCP servers keep the plain qualified form, so the same address can be both an HFCP and an XMPP contact, two separate people records. Servers accept `hfcp:bob@example.com` as input meaning HFCP only. Apps show the address without the scheme, next to the network's name (§6.2 `network`).

### 3.3 Object IDs
- A type prefix plus a UUIDv7 in lowercase hex without dashes: `u_` user, `d_` device, `c_` conversation, `m_` message, `k_` call, `b_` bridge, `i_` interaction (§11.5), `w_` webhook (§11.9), `o_` a request to open a bridged chat (§10.5).
- **Conversation IDs never carry a domain.** UUIDv7 makes them globally unique, and the hosting server is the conversation's `host` field. Adding a domain later changes no ID.
- **File content IDs:** `sha256:<64 hex>`.
- **Event sequence:** `seq` is a positive 64-bit integer, strictly increasing per server. Clients MUST treat it as opaque except for ordering.

## 4. Discovery
`GET /.well-known/hfcp`
```json
{ "hfcp": "0.1", "version": "0.1", "api": "https://chat.home.example/v1",
  "server": { "name": "homewren", "version": "0.1.0" },
  "domain": null,
  "registration": "closed",
  "push": { "vapid_key": "BN3x…", "hosts": ["ntfy.home.example"] },
  "profiles": ["core", "media", "search", "admin", "push", "calls", "bridges", "bots"],
  "calls": { "v": 2, "udp": 7882, "tcp": 7881, "recording": "anyone" },
  "third_party": { "refused": true, "list_version": "2026-12-15.1", "hosts": 289, "warnings": [] },
  "bots": { "create": "admins" },
  "xmpp": { "domain": "home.example", "groups": "groups.home.example", "ports": { "starttls": 5222, "direct_tls": 5223 }, "federates": false },
  "features": ["edit", "delete", "reactions", "replies", "read", "files", "shared_history", "ephemeral", "search", "calls", "bots"],
  "federation": { "key": "ed25519:9a3F…", "fingerprint": "3f1a:…", "url": "https://chat.home.example/v1",
                  "tiers": ["paired"], "features": ["edit", "delete", "reactions", "replies", "read", "files"] },
  "limits": { "group_size": 50, "upload_bytes": 26214400, "upload_quota_bytes": 2147483648 } }
```
`version` is the protocol version (the same as `hfcp`), and `features` the features the server implements (§2.1). `federation` (Federation profile) gives the server's federation key and its fingerprint, the URL other servers reach it at, the tiers it allows (`paired`, `open`) and the features it carries across servers (§12). `domain` is the server domain, or `null` for a fully local server. `registration` is `open` or `closed` (accounts made by the admin); clients hide sign-up when it is closed. Servers SHOULD default to `closed`, and the reference server refuses to start with it `open` on an address others can reach unless its operator opts in explicitly. `push.vapid_key` is the server's Web Push application server key (§6.7), present when the Push profile is. `group_size` is set by the admin (default 50). `calls` is present when the Calls profile is on (§6.9): `v` is the profile version (2: media through this server, negotiated on the WebSocket), `udp` and `tcp` the media ports, for information (the addresses come in each offer), and `recording` who may record a call (`anyone` in it, its `starter`, or `off`). `third_party` is described in §5.4. `bots` (Bots profile) says who may create bots (§11.1). Bridges belong to one person each, so discovery doesn't list them: a person's own are in `GET /me/bridges` (§10.1). `xmpp` (XMPP profile) gives the XMPP domain, the groups service, the ports XMPP apps (and, when `federates` is true, other XMPP servers) connect to (§14.1). A server in test mode adds `"insecure": true` (§5.1); clients MUST show a persistent warning when they see it. A server behind its own TLS-terminating proxy adds `"tls": {"proxy_pins": "ok"|"missing"|"unreadable"}`: anything but `ok` means `GET /tls-binding` carries no `spki` for the proxy, so clients will show TLS as ending before the server (red, §5.4); they SHOULD say it is the server's configuration (the proxy's certificate isn't pinned) rather than a third party.

**Finding a server.** A client starts from the address the user types, such as `chat.home.example` or `https://chat.home.example:8443`. Without a scheme it uses `https://`, and it MUST NOT fall back to `http://` on its own. It fetches `/.well-known/hfcp` from that origin and sends every later request to the absolute `api` URL; the WebSocket is `api` with `https` replaced by `wss`, plus `/ws`.

### 4.1 Addresses: one server, several ways to reach it
A server in someone's home should keep working for the people in that home when the internet is down. So a server MAY be reachable at several addresses at once: its public one, and **local** ones on the LAN or a VPN. They all lead to the same server, with the same accounts, tokens, events and `seq`; what makes them the same server is its long-term Ed25519 key (§5.4, §12.2), which signs `GET /tls-binding` on every address. Federation and bridges may be down without the internet; they fail on their own and never hold up local chats.

**Learning them.** `GET /addresses` (a person's token; bots and bridges get `forbidden`):
```json
{ "key": "ed25519:9a3F…", "fingerprint": "3f1a:…",
  "public": "https://chat.home.example", "api": "https://chat.home.example/v1",
  "addresses": [
    { "kind": "pinned", "url": "https://192.168.1.10:8443", "spki": ["sha256/…"], "cert_sha256": "4F:0A:…" },
    { "kind": "public_cert", "url": "https://chat.home.example", "connect": "192.168.1.10:443" } ] }
```
- `public` is the origin others reach the server at, or `null` when it has none (a loopback or test address); `api` is discovery's `api` there, the prefix of file URLs. A server without a public address still gives `api`, because its file URLs begin with it, though nobody can connect there. `key` and `fingerprint` are the server's identity.
- **`pinned`:** the server itself listens there with TLS 1.3 and its own certificate, normally self-signed, so no name, DNS or certificate authority is needed. `spki` lists the certificate's public-key hashes (the form of §5.4). `cert_sha256` is the SHA-256 of the whole certificate, as browsers show it, for a person to compare. The server terminates this TLS itself, so the channel-binding check (§5.4) works in full.
- **`public_cert`:** the server's normal name and publicly trusted certificate, reached at a local IP address (`connect`, `ip:port`). The client connects to that IP address, but keeps the name in `url` for SNI, `Host` and the whole certificate check, as if a local DNS server had answered. When `connect`'s port isn't the one in `public`, `url` carries it.
- **A VPN address is an address like any other.** A server MAY have no address that works from the public internet at all: its public name resolves only to a LAN or VPN address, or it has only `pinned` ones, and people sign in for the first time at home or on the VPN. Nothing in this protocol needs a forwarded port, except other servers reaching this one (§12).
- **`via`** (optional): the third-party list's entry (§5.4) for the company that runs the VPN an address belongs to (`"ts.net"`). While a client uses such an address it shows the lock of that entry's category. A VPN the operator runs themselves (WireGuard) is not a third party: no `via`, and no change to the lock.
- **`via_unknown`** (optional, `true`): the address is in `100.64.0.0/10`, which Tailscale and others use, and the server can't tell whose VPN it is (it runs in a container, for example). The lock is then `middleman`, and the client says that it is unknown, not that a company is there. A server that has the address on an interface of its own knows, and its operator can say that the VPN is their own.
- A client also goes by the address itself: a host name on its own third-party list (`box.tail1234.ts.net`) counts as `via` whatever the server says, and an address in `100.64.0.0/10` that the list doesn't have (typed at sign-in, say) counts as `via_unknown`.
- **Never in public.** Local addresses describe the inside of someone's home, so a server MUST NOT put them in discovery, `GET /tls-binding` or any other answer that needs no token. That includes the TLS handshake: a certificate the server makes for its own listener names no address, and doesn't depend on SNI. The listener answers only connections made to a local address it hands out (or, in a container, to a private one), never those to a public address of the same machine.
- Clients SHOULD read the list after signing in and on every reconnect, and replace what they kept. A client that signed in at an address with the server's own certificate takes `public` as the server's address once the list names the key it holds, whether or not the list has the address it used (a name on the router). It keeps that address as well, because it works.

**Discovery on a local address** answers with an `api` that works on that same address (`https://192.168.1.10:8443/v1` when asked at `https://192.168.1.10:8443`), so a client can sign in there with no internet.

**File URLs.** The server writes signed file URLs (§6.6) with its public address. A client connected elsewhere replaces that prefix (`api` in `GET /addresses`) with the `api` it is using; the path and query are what is signed, not the host. It MUST do this only for the server's own prefix.

**Trusting a `pinned` address.** A client MUST NOT accept a self-signed certificate merely because it was offered, and MUST NOT offer "continue anyway". It trusts one only when the public key matches a value obtained in one of these ways:
1. **Already signed in:** the `spki` in `GET /addresses`, read over a connection it already trusts.
2. **A pairing code**, shown by a device already signed in, on the account or admin screen, as a QR code or text to paste: `hfcppair1:` and the base64url (no padding) JSON `{"url", "key", "name"?}`, where `url` is an address of the server and `key` its long-term key. This holds only for a code the person pasted or scanned inside the client. One that arrives from outside it (a link, another app, the camera app) may come from anyone: the client MUST show the host and ask before it contacts it, and takes only `url` from it, as if typed.
3. **A person compared the fingerprint** of the server's key with the one shown on a device already signed in, or in the server's log at start.

In cases 2 and 3 the certificate is checked through the key, so there is one thing to compare and it is the same at every address: the client reads the certificate's SPKI in a handshake that it then abandons, connects again accepting only that SPKI, fetches `GET /tls-binding` and requires a statement signed by the key, with `tls: "server"`, a `spki` that lists the certificate and, where the client can read it, an equal channel binding. Only then does it send a username, password or token. It computes the fingerprint from the key itself, never from `fingerprint` in the answer. A key from 2 or 3 is **verified** (§5.4).

**Using them.** A signed-in client that knows several addresses:
- MUST, before it sends its token to a local address it has not checked on this network, ask `GET /tls-binding` there (no token) and run the check of §5.4 against the key it holds. A different key, a failed check or an unexpected certificate means that address isn't its server **here** (the same private IP address is someone else's printer on another network): it MUST NOT use the address, and doesn't treat it as the server having changed. On a `pinned` address the statement's `spki` MUST list the certificate it saw. When a `pinned` address shows another certificate than the list said, the client MAY find out whether it is the same server with a renewed one, by the steps of cases 2 and 3 above against the verified or first-use key it already holds, and use the address if they succeed. The same goes for moving back to the public address: when the statement there names another key, the client stays off it.
- MUST NOT add an address without a pinned server key, and MUST NOT replace its pinned key because of what an address answered.
- picks by itself: a local address that answers quickly first, the public one otherwise. It switches when the connection fails or the network changes, without signing out. It follows events from the last `seq` it applied (§8) and repeats unanswered sends with the same `txn` (§7), so nothing is lost or doubled.
- never moves to a less protected kind of connection: every address is `https` with a pinned key or a full certificate check. Being unable to reach the better one is no reason to accept anything else.
- SHOULD try local addresses only on networks that can be local (Wi-Fi, Ethernet, a VPN), and keep using a Wi-Fi network that has no internet for them, calls' media (§6.9) included, even when the system prefers another network. With a VPN up as well, it tries the Wi-Fi network directly first: when the internet at home is down, a tunnel that also carries the home's own addresses leads nowhere. A system or VPN that forbids going around it is no error of the server's: the client says that the VPN is in the way.
- keeps a call's media session across a switch (§6.9: `call.join` with the same `sid`), whose candidates cover the LAN and the VPN alike; when media can't move, the call ends with a clear message rather than in silence.
- keeps showing discovery's warnings (§5.4) while on a local address: a provider in front of the public address still carries what other people's devices send. Switching never makes those better.

**Browsers** can neither pin a certificate nor choose the IP address for a name. A web client can only use a `pinned` address after the person has opened it in a tab and accepted its certificate in the browser, which then remembers that exact certificate. It MUST show `cert_sha256` to compare first, MUST check the signature of `GET /tls-binding` against the server's key before sending the token, and shows amber on that address unless the person said they compared the certificate, since it can't see for itself who ends TLS. The better way at home is a local DNS record for the public name, which needs nothing from the client.

## 5. Transport and authentication

### 5.1 Encryption
- A server MUST refuse any request whose connection from the client wasn't encrypted, with `transport.insecure`. Two setups count as encrypted:
  - **TLS at the server.** TLS 1.3, with hybrid post-quantum key exchange (X25519MLKEM768) preferred.
  - **TLS at a reverse proxy.** The proxy terminates TLS and forwards plain HTTP. The server accepts plain HTTP only from configured proxy addresses, and only when the proxy reports the client's scheme as `https` (`X-Forwarded-Proto: https` or `Forwarded: proto=https`; every reported hop must be `https`). Proxy headers from any other address are ignored. The proxy-to-server hop SHOULD stay on the same machine or a private network.
  - A server MAY do both at once: a reverse proxy for its public address, and its own TLS 1.3 listener for local ones (§4.1). On its own listener it ignores proxy headers.
- Servers send `Strict-Transport-Security` on encrypted responses, except on a `pinned` address (§4.1), where it could stop a browser's user from accepting the certificate.
- **Test mode:** a server MAY serve plain HTTP only when its operator explicitly starts it that way for testing (the reference server: the `-insecure-plaintext-for-testing` command-line flag, deliberately not a config setting). It then announces `"insecure": true` in discovery.
- A health-check endpoint (the reference server's `/healthz`) MAY be exempt; it reveals nothing.

### 5.2 Web clients and CORS
Web clients run on their own origins, so servers MUST support CORS on every endpoint: answer preflights, allow the `Authorization`, `Content-Type`, `X-Filename` and `HFCP-Act-As` headers and the methods `GET`, `POST`, `PUT`, `PATCH` and `DELETE`, and accept cross-origin WebSocket upgrades. Because authentication uses bearer tokens and never cookies, allowing any origin exposes no ambient credentials. A server MAY restrict the allowed origins to the web clients its operator chooses.

### 5.3 Accounts and tokens
- `POST /v1/auth/register` `{username, password, display_name?}` → `201` User. Usernames follow §3.1 (lowercased); passwords are at least 8 characters. A taken username gives `conflict.username`. A server MAY disable registration (`forbidden`).
- `POST /v1/auth/login` `{username, password, device_name?, known_device?}` → `{token, device: {id, name}, user: User}`. Servers SHOULD rate-limit by client address (`rate_limited`).
- **Wrong passwords.** A server SHOULD make guessing slower after a few failures in a row, and MUST NOT let someone's guesses keep the account's owner out. The reference server counts failures by where they come from (a client address, or a known device), and makes only *unknown* places wait when several of them guess at one account. An address where the account was signed in during the last 60 days isn't unknown. Attempts count from the moment they arrive, not when they fail.
- **`known_device`** is the lowercase hex SHA-256 of a token this account got on this device before, also one that has ended. It shows that the person signed in here, so the attempt is counted for this device alone; that matters where a proxy or tunnel gives everyone the same address. It isn't a credential: the password is still needed. A client MAY keep it after signing out; servers ignore one they don't recognise.
- `POST /v1/auth/logout` revokes the current token and closes that device's connections. → `204`.
- Tokens are opaque bearer tokens: `Authorization: Bearer <token>`. Servers store only a hash.
- On a request that carries a token, `401` always means the token is missing, bad or revoked, so a client MAY sign out on it. Every other failure uses another status: a wrong current password on `POST /me/password` is `403` `auth.invalid` ("the current password is wrong").
- WebSocket clients send `{"op":"auth","token":…}` as the first frame (preferred), or pass `?token=`.
- A disabled account can't log in (`auth.disabled`), and disabling one revokes all its tokens.
- **Revoked sessions.** When a device's token is revoked (logout, `DELETE /me/devices/{id}`, an admin disabling the account or setting a new password), the server closes that device's WebSocket with code `1008` and reason `session revoked`, and answers every later request with `401 auth.required`. There is no event for it. The client then wipes its local data and returns to sign-in.
- **Your account:** `PATCH /me` `{display_name?, avatar?, voicemail?}` (avatar: a file id you uploaded, or `null`; `voicemail`: whether people here may leave you a message when you don't answer, §6.9, `true` until you turn it off; `GET /me` has it); `POST /me/password` `{old, new}` (ends every other session of the account); `GET /me/devices` lists your devices `{id, name, created_at, last_seen, current, platform}`; `DELETE /me/devices/{id}` revokes one.

### 5.4 Third parties
Principle 10 is enforced with a shared list and two actions.
- **The list.** [`third-party-hosts.json`](third-party-hosts.json) (MIT) names hosts by category. An entry matches that domain and every subdomain, and the most specific entry wins. Each category has an action and a level:
  - **`refuse`** is enforced like plaintext, and no setting turns it off. Categories: vendor push, hosted messaging and SMS APIs, messaging platforms run by one company (`platforms`: big tech, or chats that aren't end-to-end encrypted, such as WhatsApp, Telegram, Discord, Bluesky's chat service; `platforms-e2ee`: end-to-end encrypted, such as Signal, Wire, Threema, and matrix.org, the big public Matrix server run by one organisation), public STUN/TURN and hosted media (LiveKit Cloud included), telemetry and ads, code, font and avatar CDNs, hosted AI and translation, and big-tech services. Their level is `compromised`, except `platforms-e2ee`, which is `middleman`: Homewren never contacts them either, but a bridge to one, a household member's bridged account on one, or a bridged chat with people on one is amber, because the company sees who talks to whom and not what is said. **That holds only while the chat is end-to-end encrypted:** a bridged chat on such a host that isn't is `compromised`, because the company can then read it (§10.7). The owner's rule: one company is allowed when the chat is end-to-end encrypted (amber), and red when it isn't.
  - **`warn`** is allowed but shown to people. Its `level` says how much the provider can see, and so which lock it sets. **Anything that decrypts is red; a managed tunnel that keeps the encryption end to end is amber.**

    | Category | Level | What the provider can see | Examples |
    |---|---|---|---|
    | `relay` | `middleman` (amber) | Who connects, when and how much; not what's said. TLS passes through to the server | Tailscale (Funnel included), ZeroTier, NetBird, ngrok TCP endpoints (`tcp.ngrok.io`), bore |
    | `cloud` | `middleman` (amber) | The same, and it runs the hardware | AWS machines, Azure, DigitalOcean, Backblaze |
    | `relay-decrypting` | `compromised` (red) | Every message: it terminates TLS | Cloudflare Tunnel (`trycloudflare.com`, `cfargotunnel.com`), ngrok HTTP endpoints, localtunnel, Serveo, Pinggy |
    | `cloud-decrypting` | `compromised` (red) | Every message: it terminates TLS | Cloudflare's proxy (orange cloud), CloudFront, Akamai, Fastly, Azure Front Door, AWS load balancers |
    | `hosting` | `compromised` (red) | Every message to a server hosted there; for a web client, it serves (and could change) the code | GitHub Pages, Vercel, Netlify, Fly.io, Heroku |

    A warned category without a level is treated as `compromised` (fail closed). A rented VPS that passes TLS through by SNI is the operator's own machine on a `cloud` host, so it is amber; the same VPS terminating TLS (Caddy or Pangolin in front) belongs at red, and the checks below catch it.
  - `proxy_headers` lists request headers added by third-party proxies and tunnels that terminate TLS in front of a server. A proxy that decrypted the request adds them, so their action is `warn` and their level `compromised`. Any client can send them too, so a server counts them only on authenticated requests, and reports a proxy only when at least two devices, or one device repeatedly (three sightings over at least a minute), came through it within the hour. A deployment with its own reverse proxy SHOULD strip these headers from incoming requests (the reference `deploy/Caddyfile` does); a CDN in front of that proxy is then caught by the TLS-binding check below.
- **Changing the list.** A server MAY add entries (the reference server: Server administration, stored in its database) and MUST NOT remove built-in ones. An added entry never softens the built-in list: when a built-in entry for the host or a parent domain refuses, or shows red where the added one would show amber, the built-in one wins (the reference server refuses to store such an entry, `forbidden`). An added entry whose category the server doesn't know refuses (fail closed).
- **Matching.** Hosts are compared lowercase, without a port or trailing dots, with IDNA applied: the ideographic and full-width dots (`。`, `．`, `｡`) are dots, compatibility forms such as full-width letters are their plain ones, and a Unicode label matches its `xn--` form.
- **Endpoints.**
  - `GET /blocked-hosts` (no token needed) returns `{version, categories: {name: {action, level, why}}, hosts: [{host, category, action, level, custom?}]}`.
  - Admins use `PUT /admin/blocked-hosts/{host}` `{category, note?}` and `DELETE /admin/blocked-hosts/{host}`; built-in entries answer `forbidden`.
  - Discovery carries `"third_party": {"refused": true, "list_version": "…", "hosts": N, "warnings": [{about, host?, listed?, provider?, category, level, detected?, why}]}`. `about` is `server`, `media` or `push` for the server's own configured hosts, `peer` for a federated server reached through a warned host (§12.1), and `proxy` when requests arrive through a third-party proxy or tunnel. `level` is `middleman` or `compromised`. A `proxy` warning has category `cloud-decrypting`, level `compromised`, and `detected`: the request headers that showed it (`["Cf-Ray"]`). Clients take the worse of the warning's `level` and the level their own list gives its category, so a rewritten discovery document can't soften a category they know.
  - `GET /tls-binding` (no token needed) is the server's signed statement of where the TLS of *this* connection ended (below). Responses carry `Cache-Control: no-store`.
- **Servers MUST:**
  - never connect to a refused host. That covers push endpoints (§6.7), federated servers (§12.1), and every redirect.
  - refuse to start when their public URL is on a refused host.
  - refuse with `transport.third_party` (403) any request whose `Origin` is on a refused host.
  - report warned hosts and detected proxies in discovery `warnings`, with their level, and SHOULD log them.
  - answer `GET /tls-binding`.
- **Clients MUST:**
  - refuse to sign in to a server on a refused host.
  - refuse every request or socket to anything other than their server's origin (call media goes to the same server's media ports), and refuse refused hosts even then.
  - drop refused ICE servers (§6.9).
  - enforce the union of the built-in list they ship with and the server's `GET /blocked-hosts`.
  - before signing in to a server on a warned host, show who is in the path, and keep a visible indicator afterwards. The same applies to discovery `warnings`, and to a web client served from a warned host. When the provider decrypts, say so plainly: it can read every message, the password at sign-in and every file. It stays allowed, because the operator chose it.
  - **show a security lock** wherever someone is signed in (the conversation list and every conversation, and during calls). It has five levels. Tapping it explains the level and names every party in the path.

    | Level | Colour | Label | Shape | When |
    |---|---|---|---|---|
    | `local` | Dark green | Local only | A home mark | Everyone in the conversation is on this server, with no bridges and no bots that reach other hosts |
    | `secure` | Green | Secure | A closed lock | Encrypted to the person's own server (calls included), and federated only with paired HFCP servers (§12.1) |
    | `platform` | Yellow | Another network | A lock with a globe or link mark | Members on another network (XMPP, Matrix), a bridge to a network that isn't big tech, an unverified (open-tier) HFCP server, or a bot that sends to other hosts |
    | `middleman` | Amber | Third party in the path | A lock with a warning mark | Someone can see metadata, but not messages. A warned third party at level `middleman` in the path (a tunnel or cloud host that keeps TLS end to end): discovery `warnings`, a warned server or media host, or a federated server reached through one; or a bridge, account or remote server on an end-to-end encrypted service run by one company (`platforms-e2ee`: Signal, matrix.org) in a chat that is end-to-end encrypted. It sees who talks or connects, and when, not what's said |
    | `compromised` | Red | Not secure | An open lock | No encryption (a server in test mode, §5.1), a refused third party, a bridge to a big-tech platform, a bot or bridge that reaches refused hosts, a one-company service (`platforms-e2ee`) in a bridged chat that isn't end-to-end encrypted (§10.7), or a warned third party at level `compromised`: anything in the path that decrypts (a TLS-terminating tunnel, CDN or proxy, app hosting, a detected proxy, or the client's own check finding TLS terminated before the server). The decrypting ones stay allowed |

    - **The worst level wins:** `compromised`, then `middleman`, `platform`, `secure`, `local`.
    - **The account's lock** (the conversation list) comes from the client's own connection: `secure`, `middleman` (amber warnings, a user-installed certificate authority on the device) or `compromised` (a warning that decrypts, a failed TLS check, plaintext, a refused host). Since clients refuse plaintext and refused hosts, red for those normally appears on the refusal screen itself; a client that is somehow connected that way MUST stay red until it is not. Red through a provider that decrypts is a working session: the lock names the provider ("Not secure · Cloudflare") and its sheet says it can read every message.
    - **A conversation's lock** is the worse of the account's lock and the conversation's `security` (§6.2), which the server computes from the conversation's parties: other servers and networks (§12), bridges (§10.7) and bots (§11.8). A red conversation doesn't turn the rest of the app red.
    - **Loopback test-mode display exception.** A client MAY show a server in test mode (§5.1, `"insecure": true`) as a normal secure connection, with no test-mode banner and no red for the plain HTTP, when the server address's host, parsed from the URL and matched exactly, is a loopback address: `localhost`, `127.0.0.0/8` or `::1` (`[::1]`), and the discovery `api` is on loopback too (or https). Look-alike names (`localhost.example.com`, `127.0.0.1.nip.io`), `0.0.0.0` and URLs with userinfo never count. Loopback traffic never leaves the device (a phone reaches a laptop's server through `adb reverse` over the USB cable), which is why browsers also treat localhost as a secure context. This is a testing aid for the reference apps, not a security claim: the server still needs its test-mode flag, clients that refuse plain HTTP keep refusing it, there is no TLS for the client's own check (below) to examine, and every other reason the lock drops (third parties, refusals, other parties in the conversation) still applies.
    - Colour is never the only signal: each level has its own shape and label, so it reads without colour.
  - Web clients SHOULD also narrow their content security policy to the server's origin once it is known.
- **Detecting TLS termination.** Discovery passes through any proxy in front of the server, which could rewrite it, so the server signs what it knows with its long-term Ed25519 key (the federation key, §12.2; a server makes one whether or not federation is on).
  - `GET /tls-binding` → `{v: 1, key, fingerprint, host, tls, binding?, spki, time, sig}`. `tls` is `server` (the server terminated this connection's TLS itself), `proxy` (a trusted reverse proxy on the operator's own machine did, §5.1) or `none` (test mode). On a `pinned` local address (§4.1) it is `server`, and `spki` lists that address's own certificate. With `server`, `binding` is the connection's TLS 1.3 channel binding (RFC 9266 `tls-exporter`: label `EXPORTER-Channel-Binding`, empty context, 32 bytes), base64url; never with TLS 1.2 (a server that terminates TLS itself speaks only TLS 1.3). `spki` lists `sha256/<base64>` hashes of the SubjectPublicKeyInfo of the certificates the server or its own proxy serves (the reference server: `HOMEWREN_TLS_CERT`, and `HOMEWREN_TLS_PROXY_CERT` for the proxy's certificate files); with `proxy` it MUST NOT be empty. `host` is the Host the request named and `time` the server's Unix time, so a statement can't be replayed for another host or later. `sig` is Ed25519, base64url, over these lines:
    ```
    HFCP-TLS-v1
    <host, lowercased, as the request named it>
    <tls>
    <binding, or ->
    <spki, sorted, comma-separated, or ->
    <Unix time>
    ```
  - **Nonce.** A client SHOULD add `?nonce=`, 16 to 64 random base64url characters, new for each request. The server returns it as `nonce`, with `nonce_sig`: Ed25519 over the same lines with `HFCP-TLS-v2` as the first and the nonce added as the last. `sig` stays as it is, so older clients notice nothing; an older server ignores the parameter. A nonce that isn't in this form is `bad_request`.
  - **Clocks.** The server's clock can be years off: a small board without a battery clock starts in the past after a power cut, and without internet nothing sets it, which is when local access is needed. So a client accepts a statement as current when any of these holds: its `binding` equals the client's own; `nonce_sig` is valid for the nonce it just sent; on a `pinned` address (§4.1), the certificate it saw has a pin it already held and the statement lists it. Only failing all of them does it compare `time` with its own clock.
  - The client checks `sig` against a key it **already holds**: one pinned from a QR code on the admin's screen, or a fingerprint the person compared (verified), or failing that the key from its first successful check (first use). It never trusts `key` in the response on its own. **Once it holds a key, the check fails closed**: any statement it can't account for is `compromised` ("TLS ends before your server"), never unchecked:
    - a missing or invalid `sig`, a `host` other than the one it asked (ports and case aside), or, when nothing under "Clocks" shows that it is current, a `time` more than 5 minutes from its own clock;
    - `server` when its own connection isn't TLS 1.3, or without a `binding`;
    - `proxy` with an empty `spki` (or an empty pin in it), or when it asked over plain HTTP;
    - `none` when it asked over TLS (the server got plain HTTP from something in between), or an unknown `tls`.
    - `server`: the client computes the binding of its own connection. **Equal** means one TLS session from the device to the server: nothing in between decrypted it. **Different** means two sessions, so something terminated TLS: the lock is `compromised` ("TLS ends before your server"). A device that can't read its own connection's binding stays unchecked.
    - `proxy`: the client compares its leaf certificate's SPKI with `spki`. A different key means someone else terminated TLS: `compromised`. The same key is consistent with the operator's own proxy, but not proof (the operator may have given that key to a provider).
    - A statement whose `key` isn't the pinned key is `compromised` ("server key changed") until the person checks the fingerprint again or signs in afresh.
    - Only a match against a **verified** key may lower a host the list marks as decrypting to `middleman` for that device (an ngrok TLS endpoint on an `ngrok.app` name passes TLS through). A first-use key can raise the lock to red, never lower it: if the first contact already went through a decrypting proxy, the pinned key may be the proxy's own.
  - **Limits.**
    - Browsers expose neither the certificate nor the TLS exporter to scripts, so web clients can't run this check; they rely on the list and on the server's `proxy_headers` detection. A web client loaded through a decrypting proxy can't defend itself at all: the proxy serves its code.
    - Android exposes the exporter from Android 10 (API 29), for the platform's TLS sockets only; older devices compare nothing for `server` and fall back to the list.
    - Behind the operator's own reverse proxy (Caddy) there is no binding, only the SPKI comparison, which a provider holding the operator's own certificate key passes.
    - A proxy can block `GET /tls-binding`; that leaves the device unchecked, not green. A proxy can't forge a passing answer without the server's key.
    - `proxy_headers` detection is a heuristic: a provider might strip its headers, and a signed-in device (or two) can still send them, making everyone's lock red for up to an hour; an unauthenticated request never counts. It never makes a lock better.
    - A server behind its own proxy that doesn't publish that proxy's pins (`spki` empty) makes every device's check fail closed: the operator must configure them (the reference compose setup does).
    - The host list only knows provider names. An orange-cloud Cloudflare hostname is the operator's own domain; only the headers and the binding check reveal it.
    - None of this hides metadata from an amber provider: who connects, when and how much stay visible.
- **Bridges** (§10) are the bounded exception. A bridge MAY reach the network it bridges (WhatsApp's servers for a WhatsApp bridge) and nothing else on the list. Apart from a built-in bridge (§10.10), the server itself never does; a built-in bridge's connections are confined to the hosts in its `reaches`, refused ones only with an admin's approval, as for any bridge. Conversations through a bridge are marked as outside this guarantee. **Bots** (§11) are a second, smaller exception: a bot is a program its owner runs, and it may send what it reads to the hosts its owner declares (`reaches`). A bot that declares a refused host needs an admin's approval to join conversations, and those conversations show it.

## 6. Objects

### 6.1 User
`{ "id": "u_…", "addr": "alice", "display_name": "Alice", "avatar": "sha256:…" | null }`

`kind` is `person`, `bot` (§11) or `bridged` (§10); absent means `person`. A bot adds `bot: {owner, about, public, reads, reaches}`, and a bridged user adds `bridged: {net, remote}`. Apps mark bots and bridged people wherever they show a name.

`GET /me` adds `admin` (bool), `reach` (§6.10) and `child: true` for a child's account (§6.13). Clients show avatars with `avatar_url`, a signed thumbnail URL the server adds wherever it returns a User. Conversation members carry `avatar` and `avatar_url` too.

`addr` is in the form for its context (§3.2).

### 6.2 Conversation
```json
{ "id": "c_0193b0c4…", "type": "direct" | "group",
  "title": "Family" | null,
  "host": null,
  "federation": "off" | "on" | "locked",
  "history": "joined" | "shared",
  "federation_peers": "paired" | "any",
  "tier": "hfcp" | "external",
  "features": ["edit", "delete", "reactions", "replies", "read", "files", "shared_history", "ephemeral", "search"],
  "security": { "level": "local", "parties": [] },
  "members": [ { "addr": "alice", "display_name": "Alice", "role": "owner" | "member", "read_n": 41 } ],
  "last_n": 42, "created_at": "2026-12-14T19:00:00Z" }
```
- `host` is the hosting server's domain, or `null` when the server you are talking to hosts it.
- `members` lists current members, with each one's display name and read marker. Clients show people by display name, looking up a message's `from.addr` among the members.
- `GET /v1/conversations` adds `last_message` (the latest message the viewer can see, possibly a tombstone) and `unread` to each.
- A **direct** conversation has exactly two members, no title, and is unique per pair: creating it again returns the existing one. Both members are owners.
- A **group** has a title (optional) and at most `limits.group_size` members. Bridged people don't count, so a large room on another network can be a portal. The creator is its owner.
- A remote member (§12.8) adds `network` (`hfcp`, `xmpp`, or a bridge's `net`) and `trust` (`paired` or `open`).
- `members` entries carry the member's `kind` (§6.1), absent for people, and bridged members their `bridged` `{net, remote}`. A bridge's portal (§10.4), or a conversation with a bridge's own user, adds `bridges` (§10.7).
- `history` says what members can read: `joined` (default) means messages from when they joined; `shared` means the whole conversation. See §6.4.
- `federation_peers` says which servers a conversation open to federation admits people from: `paired` (default) or `any` (§12.4).
- `tier` is `hfcp` when everyone is on this server or on an HFCP server federating natively (§12), paired or open, whatever version it runs. It is `external` when anyone is reached through another network: XMPP server-to-server, a bridge (§10) or Matrix. A person on this server who uses an XMPP app is a member like any other and doesn't make a conversation external.
  - Apps MUST mark external conversations, subtly: a tint or a small mark on the conversation and its messages, quieter than the blue and green bubbles some phones use. They SHOULD name the networks in the conversation's details. The reference apps use four marks together: your own bubbles come in three tones: the full accent; a slightly discoloured step when the conversation is still `local` or `secure` but lacks features your server offers (an older server, §6.2 `features`); and a much more discoloured step, signalling a potential security risk, whenever `security.level` is not `local` or `secure`; a small network badge sits on each external person's avatar (never on yours), and a group's avatar counts them; the subtitle names the network ("on XMPP · frank@jabber.org", "3 people · on XMPP and WhatsApp too"), and list previews start with it; and the send button carries the same badge, named "Send over XMPP". None of them uses a lock colour.
- `calls_only: true` marks a direct chat with a bridged person that has calls and their log but no messages (§10.11).
- `features` lists what every party in the conversation supports (§2.1). Apps show a feature only when it is listed.
- `security` is the conversation's lock (§5.4), computed by the server: `{level, parties: [{kind, name, host?, level, why}]}`.
  - `level` is `local`, `secure`, `platform`, `middleman` or `compromised`, the worst of its parties' levels (`local` with none).
  - `kind` is `server` (an HFCP server), `network` (another network's server), `bridge`, `bot` or `proxy`. `name` is the server's domain or the bridge's or bot's name, `host` where it is reached, and `why` a sentence apps can show.
- The server recomputes `tier`, `features` and `security` whenever membership or a peer changes. Any change to them emits `conv.updated`: a membership change, or a peer that is paired, or that reports a different version or features.

### 6.3 Federation state of a conversation
Every conversation is local only when created. Opening it to federation is a deliberate, per-conversation choice.

| State | Remote members | Address form | Can move to |
|---|---|---|---|
| `off` (default) | Impossible | Bare | `on` |
| `on` | Allowed (servers the host federates with, §12.4) | Qualified | `locked` |
| `locked` | Removed, can't be added | Qualified (kept) | `on` |

- Only an owner can change the state, with `PATCH /v1/conversations/{id}` `{"federation": …}`. In v0.1 only groups can change state; a direct conversation with a remote user starts as `on` (Federation profile).
- `off` → `on` requires a server domain; without one the server answers `federation.no_domain`.
- There is no way back to `off`: once addresses have been shared with a domain, they keep it. `locked` makes the conversation local only again while keeping qualified addresses: every remote member is removed (§12.4).
- Each change emits `conv.updated`.

### 6.4 Membership and visibility
- Founding members join at the `seq` of `conv.created`. Added members join at the `seq` of their `member.added`, and leave at the `seq` of their `member.removed`.
- **Events:** a user receives an event only if they were a member when it was written. A new member's event stream starts at their `member.added`, whatever the history setting. An edit or deletion (`msg.edited`, `msg.deleted`) carries a whole message, so it also needs that the user can see that message under the rules below.
- **Messages** (history, search, `last_message`, file access, replying, reacting) follow the conversation's `history` setting:
  - `joined` (default): a member sees messages sent while they were a member.
  - `shared`: a member sees every message sent up to the time they left (all of them, while they are still a member), including messages from before they joined.
- Past members can still page the history they could see, but nothing sent after they left. They see those messages as they are now: an edit, a reaction or a deletion made later shows for them too.
- An owner changes the setting with `PATCH /v1/conversations/{id}` `{"history": …}`; it applies to the whole history at once (switching to `shared` reveals earlier messages to current members) and emits `conv.updated`. Direct conversations ignore it.
- Any member can add members and rename a group. An owner can remove anyone; anyone can remove themselves. `member.removed` is delivered to the removed user and is the last event they get for that conversation.
- **A group always has an owner here.** When its last owner on this server leaves or is removed, the person on this server who has been in it longest becomes one, and a `conv.updated` says so. Bridged people, bots and people on other servers don't inherit it.
- A new member's read marker starts at the conversation's current `last_n`.

### 6.5 Message
See `schemas/message.schema.json`. Example:
```json
{
  "id": "m_0193b0c5…",
  "conv": "c_0193b0c4…",
  "n": 912,
  "from": { "addr": "dad", "device": "d_0193b0a1…" },
  "ts": { "sent": "2026-12-14T19:02:11Z", "recv": "2026-12-14T19:02:11.284Z" },
  "type": "msg.text",
  "body": { "text": "Dinner at 7? @Asha",
            "spans": [ { "t": "mention", "s": 13, "e": 18, "addr": "asha" } ] },
  "reply_to": null,
  "files": [ { "id": "sha256:…", "mime": "image/jpeg", "size": 183224, "name": "IMG_2041.jpg",
               "w": 1600, "h": 1200, "url": "https://chat.home.example/v1/media/sha256:…?exp=…&sig=…&u=…" } ],
  "persist": true,
  "origin": null,
  "edited": false,
  "deleted": false,
  "reactions": { "👍": ["bob"] },
  "txn": "k3f9"
}
```
Rules:
- `txn` appears only on the viewer's own messages (any of their devices), wherever messages are served: the send response, events, history and `GET /messages/{id}`. A client matches it with `from.device` to replace its pending copy. Other members never see it.
- `type` is `msg.text` (needs non-empty `body.text`), `msg.file` (needs at least one file; `body` is an optional caption), or a namespaced extension type such as `org.example.poll`, which MUST include `fallback` (plain text). `fallback` is at most 16,000 code points. Types starting with `hfcp.` are reserved for messages the server writes (`hfcp.call` and `hfcp.recording`, §6.9, which have no `body`); clients can't send or edit them (`bad_request`).
- `body.text` is at most 16,000 code points. `body.spans` offsets count Unicode code points in `body.text`, and `e` is exclusive. Span types: `bold`, `italic`, `code`, `link` (with an `http`, `https` or `mailto` `href`), and `mention` (with `addr`). All the `href`s and `addr`s of a message together are at most 64 KiB. No HTML anywhere.
- At most 20 `files`. `reply_to` must be a message in the same conversation that the sender can see.
- `n` is assigned by the host, starts at 1 per conversation, and has no gaps, except one jump when the host was restored from a backup (§12.5). Deleted messages keep their `n`.
- `ts.recv` is authoritative; `ts.sent` is the client's claim.
- `origin` is set on bridged messages: `{ "net": "tel" | "xmpp" | "matrix" | "whatsapp" | …, "remote_id": "…", "remote_from": "…", "line": "+91…", "imported": true }` (`imported` only on backfilled messages, §10.4).
- A bot's messages may carry `actions` (buttons, §11.6), and its answers to commands carry `interaction` `{id, by, command?}` (§11.7). A private answer is an ephemeral message with `private: true`, delivered only to the person who asked.
- `voicemail` `{call, seconds}` marks a `msg.file` with one audio file as left when that call, in the same conversation, went unanswered. Bridges set it (§10.11), and so do apps for calls here (§6.9, Voicemail). Apps show it with the missed call.
- **Cards** are messages with parts that people change together. Each kind has its own `type`, a field of the same name with its parts, a feature (§2.1) and its own endpoints (§7).
  - The server writes a card's `fallback`, and writes it again with every change, so an app or server that doesn't know the kind shows text that is right. A `fallback` the sender gives is ignored.
  - Each change is made under a lock on the message, one after the other, and emits `msg.edited` with the message as it is now. `edited` stays `false`: nobody rewrote it. `PATCH /messages/{id}` is `bad_request`.
  - Cards have no `body` or `files`, and are always stored (`bad_request` otherwise). They are deleted like any message, with everything in them.
- **Polls** (`msg.poll`, feature `polls`) are cards. Sent with `poll: {question, options: [text], multiple?}`: a question of at most 300 characters and 2 to 12 different options of at most 100, one line each.
  - Served as `poll: {question, options: [{text, votes: [addr]}], multiple, closed}`. Votes are open, like reactions: everyone sees who chose what.
  - `POST /messages/{id}/vote` `{options: [0]}` sets the caller's whole choice, by the options' places from 0: more than one only with `multiple`, `[]` to take it back. Bots don't vote.
  - The sender or an owner closes it for good. A closed poll keeps its result and takes no votes (`forbidden`).
  - Between servers (§12.6): `poll_vote` and `poll_close`.
- **Changing a card.** Any current member may, unless its kind says otherwise. A change that changes nothing, such as a retry, writes no event.
- **Shared lists** (`msg.list`, feature `lists`) are cards. Sent with `list: {title, items?: [text]}`: a title of at most 100 characters and up to 200 items of at most 200, one line each.
  - Served as `list: {title, items: [{id, text, done}]}`, in the order they were added.
  - Changes name items, never the whole list, so people editing at the same time don't undo each other.
  - `POST /messages/{id}/items` `{item, text?, done?}` changes what it names. An `item` the list doesn't have is added when `text` is there: the client chooses its id (1 to 64 letters, digits, `-`, `_`), so a retry adds nothing.
  - `POST /messages/{id}/items/remove` `{items: [id], done?}` removes items. With `done: true` it takes only those still ticked: "clear ticked" leaves what someone has just unticked.
  - The host remembers removed ids, without their text, so an add that arrives late doesn't bring one back.
  - Between servers (§12.6): `list_put` and `list_remove`.
- **Ephemeral messages** (`persist: false`) are delivered to the conversation's devices connected over WebSocket (except the sending device) and are never stored, returned by history or search, or numbered (`n: 0`). In v0.1 they MUST NOT carry `files` (`bad_request`), because an uploaded file is already stored. `txn` still applies, held in memory for a short window (the reference server keeps it 2 minutes): a retry within it returns the original message (`200`) without delivering it again, and the same `txn` with other content gives `conflict.txn`.
- **Edits** (sender only) replace `body` and set `edited: true`. The server keeps earlier bodies as revisions, which clients can't read.
- **Deleting** (sender or an owner) purges the content: the server MUST discard `body`, `fallback`, `files`, `reactions` and every revision, and returns a tombstone (`deleted: true`, with those fields absent). Deleted means gone, not hidden.
- **Read markers and unread counts:** a member's `read_n` never decreases. Sending a message advances the sender's own `read_n` to it. `unread` counts messages above `read_n`, sent by others, not deleted, and visible to the member.

### 6.6 File
- **Upload:** `POST /v1/media` with the raw bytes as the body and a `Content-Type` header → `{ id: "sha256:…", mime, size, w?, h? }`. The same bytes give the same id, whoever uploads them. The server sniffs the type and trusts the declared one only if the sniff is inconclusive and the declared type can't be active content. It records width and height for PNG, JPEG, GIF and WebP. Files over `limits.upload_bytes` give `limit.upload_size`. A server MAY cap the bytes of files one account holds (`limits.upload_quota_bytes`, `0` for no cap; a file the account already holds costs nothing more); an upload past it gives `limit.upload_quota`.
- **Use:** a message lists files by id (and an optional `name`). The sender must have uploaded the file or be able to see a message that carries it; the server fills in `mime`, `size`, `w` and `h`.
- **Download:** `GET /v1/media/{id}` with a bearer token, if the user uploaded the file or can see a message that carries it. Avatars can be read by any user on the server.
- **Thumbnails:** for images the server can decode (JPEG, PNG, GIF, WebP) a file reference also carries `thumb`, a signed URL for `GET /v1/media/{id}?variant=thumb`: at most 640 px on the longest side, JPEG for opaque images and PNG for transparent ones, the first frame of an animation. Servers make thumbnails on first request and keep them. Images over 50 megapixels get no thumbnail.
- **Orientation:** `w` and `h` are the displayed size, after the JPEG EXIF orientation is applied; thumbnails are already rotated. The original file is served unchanged.
- **Signed URLs:** browsers can't send a bearer token from `<img>`, so whenever the server returns a file reference inside a message it adds `url`, a signed download URL (an HMAC over the file id, the variant, the viewing user and an expiry, valid 6 to 12 hours). A request with a valid signature needs no token. Signed URLs are generated when served and never stored. A file the viewer's account may not open (§6.13, §6.15) has `blocked: true` instead of `url` and `thumb`, and its download is `not_found`.
- **Garbage collection:** files that no message references are deleted 24 hours after their last upload.
- Downloads are served with `X-Content-Type-Options: nosniff`, a sandboxing `Content-Security-Policy`, and `Content-Disposition: inline` for images, `attachment` otherwise.

### 6.7 Push (Push profile)
Push wakes a device; it never carries message content. It goes only to a push distributor the server's operator runs, such as a UnifiedPush distributor (ntfy) on the home server, listed in discovery as `push.hosts`. Vendor push services (Google FCM, Apple, Mozilla, Microsoft WNS and the like, which browser Web Push always uses) are never used: they would route every wake-up, and its timing and metadata, through a third party (§1, principle 10). Without a configured distributor the profile is off, and clients rely on their own connection (§8) for delivery: Android keeps a foreground connection, and web clients notify while open.
- `PUT /push/subscription` `{endpoint, keys: {p256dh, auth}}` sets this device's push subscription (one per device) → `204`. The endpoint MUST be on one of `push.hosts`; anything else, vendor services included, is refused with `bad_request`. `DELETE /push/subscription` removes it. Logging out or revoking the device removes it too.
- When a message is stored, the server sends a push to every subscribed device of every member except the sender's devices. The payload is encrypted for the device (RFC 8291, `aes128gcm`) and signed with the server's VAPID key (RFC 8292). It holds only ids: `{"v":1,"type":"msg","conv":"c_…","id":"m_…","n":42}`. Edits, reactions and ephemeral messages don't push. For someone in do not disturb, every push adds `"quiet": true` and goes with `Urgency: normal` (§6.12). An `hfcp.call` message goes only to members who missed the call (§6.9), and calls send their own pushes.
- Headers: `TTL: 86400`, `Urgency: high`, and a `Topic` per conversation (the first 32 characters of base64url(SHA-256(conversation id)), since RFC 8030 limits topics to 32 base64url characters), so a device that was offline gets only the latest wake-up for each conversation. The VAPID JWT carries a `sub` contact (`mailto:` or `https:`) set by the operator; the encrypted body is at most 4096 bytes.
- `PUT /push/subscription` checks the endpoint (`https://`) and keys (a 65-byte P-256 point, a 16-byte auth secret) and answers `bad_request` otherwise. Other push service errors (429, 5xx) don't retry in v0.1; a subscription that fails 50 times in a row is dropped.
- The client fetches the message itself (`GET /messages/{id}`, with its own token) and shows the notification. It SHOULD skip the notification when that conversation is open on screen.
- A push service answering `404` or `410` means the subscription is gone; the server deletes it.
- Servers MUST refuse push endpoints that aren't `https://` or aren't on `push.hosts`, MUST refuse to list a vendor push service as a host, and MUST NOT send to loopback, link-local or private addresses unless the operator allows it (for a distributor on the home network; the reference server's `HOMEWREN_PUSH_HOSTS` and `HOMEWREN_PUSH_ALLOW_PRIVATE`).

### 6.8 Administration (Admin profile)
- An account is an **admin** or not. A server SHOULD NOT make the first account that signs up an admin when others can reach it (anyone could be first); the reference server makes admins from the command line (`homewren -create-admin <username>`), and makes the first sign-up an admin only on a loopback test setup.
- `GET /admin/users` → `[{id, addr, display_name, kind?, admin, disabled, reach, limits?, created_at, last_seen, devices}]`: this server's people and bots (`kind: "bot"`). Bridged people and bridges' own users are not accounts to manage here: an admin sees them with their bridges (§10.1, `GET /admin/bridges`). People on other servers aren't listed either.
- `POST /admin/users` `{username, password, display_name?, admin?, reach?, limits?}` → `201`. Works when registration is closed. What is left out of `reach` (§6.10) and `limits` (§6.15) comes from the server's `new_accounts`; an admin's account starts with `open` and no limits.
- `PATCH /admin/users/{addr}` `{display_name?, admin?, disabled?, password?, reach?, limits?}`. `limits` replaces the account's limits as a whole (§6.15). Disabling revokes the account's tokens and push subscriptions. A server MUST refuse to remove or disable its last admin (`forbidden`). Lowering `reach` makes the account leave every conversation now outside it, with `member.removed`; the answer lists them in `left: [{id, title}]`. Raising it changes nothing retroactively. Only people have a reach (`bad_request` for bots and bridged users). `admin`, `disabled` and `password` don't apply to bots either (`bad_request`): `PATCH /admin/bots/{addr}` manages those (§11).
- `GET /admin/settings` and `PATCH /admin/settings` `{registration: "open"|"closed", group_limit, call_recording: "anyone"|"starter"|"off", time_zone, new_accounts: {reach, limits}}`. `new_accounts` is what accounts made from then on start with, by sign-up or by an admin (`{reach: "open", limits: {}}` at first); it changes no account that exists. `time_zone` is the household's (an IANA name), for quiet hours (§6.13). Group limit is 2 to 500; lowering it doesn't remove anyone. `call_recording` says who may record a call (§6.9); on a call through a bridge (§10.11) the `starter` is the person here who is in it, also when the call came from outside. There is no setting that records calls by itself, and none that hides a recording from the people in it.
- Every other endpoint answers `forbidden` to non-admins.

### 6.9 Calls (Calls profile)
A call belongs to a conversation and has at most one at a time. Media never goes peer to peer: every participant connects to the **HFCP server itself**, which is the call's media server (a selective forwarding unit) and relays audio and video. There is no separate media server, STUN or TURN server: everything a call needs is in the server, and nothing else is in the path. So a call works through NAT and firewalls, members never learn each other's IP addresses, and group calls cost each phone one upload. Signalling (who is ringing, who joined, the call log) is plain HFCP, and so is media negotiation, over the HFCP WebSocket. This is the Calls profile **version 2** (`calls.v` in discovery, §4); version 1, which handed out tokens for a separate media server, is withdrawn.

**Call object** (`schemas/call.schema.json`)
```json
{ "id": "k_…", "conv": "c_…", "kind": "audio" | "video", "by": "alice",
  "state": "ringing" | "active" | "ended",
  "started_at": "…", "answered_at": "…" | null, "ended_at": "…" | null,
  "participants": ["alice", "bob"],
  "declined": ["carol"],
  "end_reason": null | "hangup" | "declined" | "missed" | "failed" }
```
`takes_voicemail: true` is there while, and after, nobody answered a call whose caller may leave a message (Voicemail, below). `recording: {by, since}` is there while the call is recorded, and `recorded: true` from then on, for good (Recording, below). A call through a bridge also has `line`, `remote` and, once transferred, `transfer` or `transferred_from` (§10.11).

`participants` are the members whose media is connected to the server right now, by address, each once even when a member is connected from several devices. `declined` lists the members who declined. `ringing`: started, nobody else has joined yet. `active`: someone other than the caller has joined (two or more people have been connected).

**Endpoints**
| Method and path | Body | Result |
|---|---|---|
| `POST /conversations/{id}/call` | `{kind}` | Starts a call, or joins the one in progress (its `kind` wins) → `200 {call, media}`. `bad_request` when nobody else is in the conversation |
| `GET /conversations/{id}/call` | | `200` with the call in progress, or `null` when there is none |
| `POST /calls/{id}/join` | | `{call, media}`: answer, rejoin, or join from another device. `not_found` once the call has ended |
| `POST /calls/{id}/decline` | | `204`. Adds you to `declined`. In a direct conversation this ends the call (`declined`); in a group the call goes on, unless every other member has now declined before anyone answered, which ends it as `declined`. The caller can't decline (`bad_request`) |
| `POST /calls/{id}/leave` | | `204`. This device hung up: its media session closes. In a direct call that was answered, the call ends once one of the two has left with all their devices |
| `POST /calls/{id}/end` | | `204`. Ends it for everyone: the caller, or an owner of a group (anyone else: `forbidden`). Ending an ended call does nothing |
| `POST /calls/{id}/recording` | | `200` with the Call once it is being recorded (Recording, below). From a device in the call. `forbidden` when the admin doesn't allow it, `conflict.call` when someone may not have been told, or it is recorded already, `limit.upload_quota` when there is no room |
| `DELETE /calls/{id}/recording` | | `204`. Stops it: anyone in the call may |

`media` is `{"v": 2, "ice_servers": []}` (`schemas/call-media.schema.json`): media is negotiated on the HFCP WebSocket as below, with no ICE servers at all. Members only: every call endpoint, and `call.join` on the WebSocket, answers `not_found` to someone who isn't a current member (including a held member, §6.10, and a former member of the conversation). Bots can't be in calls, and neither can bridges (`forbidden`), except a bridge an admin approved for calls, in the calls it carries and under the rules of §10.11.

**Media sessions** (`schemas/call-signal.schema.json`). A device that started, answered or joins a call sets up its media on its HFCP WebSocket (§8). Long-polling devices can't take part in calls.
- Every frame carries `call` (the call id) and `sid`, a random id the device chooses for this media session (8 to 64 characters of `A-Z a-z 0-9 _ -`).
- **One session per device per call.** `call.join` with a new `sid` replaces the device's previous session (which gets `call.closed` with `replaced`); the same `sid` again re-attaches the session to this socket after a reconnect, and the server re-sends anything unanswered.
- **The server always offers** (one WebRTC PeerConnection per session, unified plan, BUNDLE, rtcp-mux). Its first offer has three `recvonly` m-lines for what the device publishes, always at mids `0` (audio: microphone), `1` (video: camera) and `2` (video: screen). The device answers them `sendonly` and attaches its tracks to those transceivers (`replaceTrack`), so turning the camera on or off or sharing the screen never needs a new offer. Every other participant's track is a `sendonly` m-line in later offers. A device MUST answer every `call.offer` with `call.answer`.
- **Whose track is it?** `call.offer` and `call.roster` carry `tracks`, a map from this session's mids to `{device, addr, source}` (`source`: `mic`, `camera` or `screen`). The server reuses a mid for another person's track when someone leaves, without a new offer, so clients look the mid up in the latest map whenever they draw. Clients map tracks to members through `addr`, never by display name or stream id.
- Codecs: Opus and VP8. A call through a bridge (§10.11) carries one audio codec that the bridge's network also speaks, so nothing is transcoded: clients MUST accept Opus, PCMU, PCMA and G.722 in an offer, and an offer that changes the codec during a call. Header extensions the server reads: RFC 6464 audio levels and transport-wide congestion control. Besides them an offer may name RED for sound (`audio/red`, RFC 2198, with Opus inside) and RTX for pictures (RFC 4588): see Weak connections, below.

| Client → server | Fields | |
|---|---|---|
| `call.join` | `call`, `sid`, `notices?`, `small?` | Start or re-attach this device's session → `call.offer`. `notices: ["recording"]` says that this device tells its person when the call is recorded (Recording, below). `small: true` says that it can send a small copy of its camera (Weak connections, below) |
| `call.answer` | `call`, `sid`, `sdp` | The answer to the latest offer (at most 64 KiB) |
| `call.candidate` | `call`, `sid`, `candidate: {candidate, sdpMid, sdpMLineIndex}` | Optional trickled candidate (the server doesn't need them; at most 32) |
| `call.mute` | `call`, `sid`, `audio`, `video`, `screen` | What this device is sending now (booleans), for everyone's roster |
| `call.leave` | `call`, `sid` | This device hangs up its media now |
| `call.dtmf` | `call`, `sid`, `digits` | Dial-pad keys, 1 to 32 of `0-9 * # A-D`, in a call through a bridge only (§10.11) |
| `call.recording_ok` | `call`, `sid`, `id` | This device has told its person about the recording `id` |

| Server → client | Fields | |
|---|---|---|
| `call.offer` | `call`, `sid`, `sdp`, `tracks`, `small?` | A new offer: answer it. `small` is the mid for the small copy of the camera, for a device that said it can send one. Re-sent if no answer comes within 5 seconds; the session closes after 20 |
| `call.roster` | `call`, `sid`, `people: [{device, user, addr, audio, video, screen, connected}]`, `tracks` | Who is in the call's media (this device included) and what they send, whenever it changes |
| `call.speakers` | `call`, `sid`, `speakers: [device]` | Who is speaking, loudest first, whenever it changes (at most 4 times a second) |
| `call.quality` | `call`, `sid`, `you?`, `people: [{device, level}]`, `paused: [mid]`, `small: [mid]` | How well everyone is connected, whenever it changes (at most every 2 seconds, and at once when a picture is paused or comes back): Weak connections, below |
| `call.small` | `call`, `sid`, `kbps` | Send the small copy of the camera at up to this rate, or stop (`0`) |
| `call.recording` | `call`, `sid`, `id`, `state`, `by`, `since`, `reason?`, `who?` | The call is about to be recorded, or is (`on`), or no longer (`off`): see Recording |
| `call.closed` | `call`, `sid`, `reason` | The session is over: `ended` (the call ended), `replaced`, `removed` (no longer a member, or the device was signed out), `failed` (the connection failed or went unanswered), `limit` |

Errors come as the WebSocket's `error` frame (§8) with `call` and `sid` added: `not_found` (no such call or session, or not a member), `bad_request`, `forbidden`, `rate_limited` (the call is full, or too many sessions or ops). The socket stays open. A session whose socket closes keeps its media for 20 seconds, waiting for a `call.join` with the same `sid`.

**Limits.** The server limits sessions per call, per user and in total, and what one published track may send (the reference server: 12 per call, 4 per user, 64 in all; 200 kbit/s audio, 2.5 Mbit/s camera, 4 Mbit/s screen, with packets beyond that dropped before anyone else gets them). It also tells each device's encoder what to aim for (REMB): what those who receive it can take, where a weak connection doesn't count (below).

**Weak connections.** Sound comes first, a weak connection costs only the person who has it, and everything here runs between a device and the server: no other server helps.
- **What a connection carries** the server works out for each device from its transport-wide feedback. Pictures wait their turn at that rate, sound never waits.
- **Repeated sound.** While a device loses packets (the reference server: from 3 in 100, more from 10), the server sends it sound as RED: each packet carries the one or two before it. A device that didn't accept RED gets each packet again a little later, the same to the bit. In the other direction the server puts RED before Opus in its next offer, and an app whose WebRTC follows the offer's order then sends it. The server passes on, and records, plain Opus with the gaps filled. None of this happens on a connection that loses packets because it is full.
- **Repaired pictures.** Lost picture packets are asked for again (NACK) and come over RTX. On a connection that loses many, the server sends each picture twice when both fit.
- **Pictures are shared out by what fits.** One picture is made for everyone with a good connection (the reference server: room for 500 kbit/s), as good as the least of these can take, or for the best connected when nobody's is good. A listener whose connection can't take a picture gets the small copy of it, or none for now. `paused` in `call.quality` lists the mids it gets no picture on. An app SHOULD then say so over that picture ("Video paused, weak connection") rather than show a frozen one as if it were live. `small` lists the mids carrying the small copy. The picture comes back by itself.
- **The small copy.** For a device that said `small: true`, the first offer has one more `recvonly` video m-line, whose mid is `small` in `call.offer`. The device answers it `sendonly` and leaves it without a track until `call.small` asks for it, then sends its camera there too, small (the reference client: a quarter of the width and height, 15 pictures a second) and at no more than `kbps`. The server asks only while someone needs it.
- **Levels** are `3` good, `2` fair and `1` weak, measured by the server on each device's connection to it. `you` holds this device's `level`, `loss_in` and `loss_out` (the share of packets lost to and from it, before repairs), `rtt_ms`, and `kbps`, what its connection carries, while that limits what it gets. A device missing from `people` isn't known yet: apps show nothing rather than "good". People on other servers and in XMPP apps are never in it.

**Lifecycle**
- Starting a call writes `call.started` with the Call. Every member's devices ring, except the caller's. When two members start at once, the second start joins the first one's call.
- The server knows who is connected because it is the media server: a device counts once its media connection (ICE and DTLS) is up, and stops when it closes or fails. It writes `call.updated` when `participants`, `declined`, `answered_at`, `recording` or the state change, as they change; nothing is polled. A media connection from someone other than the caller answers the call, as a `join` does.
- Client hints count at once. A `join` by anyone but the caller sets `answered_at`, makes the call `active` and adds the joiner to `participants` immediately, before their media connects. A `leave` from the last device in the call ends it at once.
- A member who leaves the conversation, is removed or held (§6.10), whose account is disabled or whose device is signed out loses their media session within a couple of seconds (`call.closed` with `removed`).
- A call ends when everyone has left (no media connected for about 10 seconds), when it's ended, when it's declined as above, when nobody answers within **45 seconds** (`missed`), or when the server restarts during it (its media sessions die with it: `failed` for an answered call, `missed` otherwise). The server writes `call.ended` and closes every media session (`call.closed` with `ended`).
- **End reasons:** `hangup` for an answered call; `missed` when nobody but the caller ever joined, including when the caller hung up or ended it first; `declined`; `failed`.
- **Ringing stops** on a device on `call.updated` with `state: active` where its own address is in `participants` and this device isn't in the call (another device of the same user answered); when its own address appears in `declined` (declined on another device); on `call.ended`; or after its own `decline`.
- A device that starts or reloads during a call finds it in `GET /sync` (`calls`, §7), so it can ring.

**Call log.** Every call that ends adds a message to the conversation's history: type `hfcp.call`, no `body` (the field is absent), a `fallback`, and the Call as it ended under `call`. It is a normal message sent from the caller (from the device that started the call): numbered, delivered with `msg.new`, found by search through its `fallback`, deletable by the caller or an owner (which removes `call` too), and not editable. It never carries `txn`.
- The fallback is generic: "Voice call · 3 min", "Video call · 1 h 5 min", "Missed voice call", "Declined video call", "Call failed"; and "Voice call · 3 min · Recorded" when it was recorded. Clients SHOULD word call rows from `call` and `by` for the viewer: for a missed call the caller sees, say, "No answer" where the others see "Missed call".
- **Unread:** the message counts as read for the caller and for every member who joined or declined (their `read_n` moves to it, with `read.updated`), so it is unread only for members who missed the call. For the same reason its message push (§6.7) goes only to those members.

**Voicemail.** When a direct call between two people here goes unanswered, the caller may leave a message. The caller's own device records it and sends it to the same conversation as any other file: a `msg.file` with one audio file and `voicemail: {call, seconds}` (§6.5). So the limits, blocks and contact rules of any message apply, and nothing is recorded by the server.
- `takes_voicemail` on the Call says whether the person called takes messages: theirs to turn off (`PATCH /me` `{voicemail: false}`). It is absent for group calls, answered calls, calls through a bridge (which has its own voicemail, §10.11), people on other servers, and someone held (§6.10).
- The server refuses `voicemail` from anyone but the call's caller, and while the call is still going (`bad_request`), and when the person called doesn't take messages (`forbidden`).
- Clients SHOULD offer it when the call is declined or goes unanswered, and while it still rings (hanging up first, since a call that ended is what a message belongs to). They MUST have the microphone on only while a recording screen says so, let the person listen, record again and discard, and stop at 3 minutes. The file SHOULD be WAV, 16-bit PCM, 16 kHz, mono: every client can write it without a codec and every platform plays it.
- The callee has a missed call and then a message. Clients SHOULD show them as one notification and alert once.
- **Written down.** A server MAY turn voicemails into text, when its operator has set that up. It MUST do so itself: no sound and no text goes to any service. The message then has `transcript: {text, lang?}` (`lang`: ISO 639-1), and `msg.transcript` tells the clients that see it. The text belongs to the message: the same people see and find it, and deleting the message deletes it. It is not sent to other servers, which make their own if they want to, and clients can't set it. Clients SHOULD show it with the player, never instead of it: names above all are often misheard.

**Recording.** Someone in a call can have the server record its sound. The one promise: **the server records nobody whose device hasn't confirmed that it told them**, with a tone and a mark in their app or a tone on their phone line. The server enforces the confirmation, because a client can be old, broken or offline. It can't know that a person heard or saw it: a tab may be muted, the volume at zero, notifications off, or the app modified. And anyone in a call can record it on their own device, which no server can see; clients MUST NOT suggest otherwise.
- **Starting.** `POST /calls/{id}/recording`, from a device in the call, once it was answered. The server first sends every session in the call `call.recording` with `state: "on"`, an `id` for this recording, `by` (who started it) and `since`. A client MUST then sound a short tone to its person, on the output the call plays on, and show the mark. It answers `call.recording_ok` with that `id` only once the tone has sounded to its end and the mark is on screen (or in the ongoing-call notification, or, for a tab behind others, in its title), not when either was merely requested. Nothing is recorded until every session has answered. Servers SHOULD limit how often a person starts one, since each start sounds on every device (the reference server: 3 in a row, then one a minute; `rate_limited`).
- **Refusing.** The server MUST NOT record a call while any session in it didn't say `notices: ["recording"]` in its `call.join`, or hasn't confirmed this recording. A start then fails after 5 seconds (`conflict.call`), and everyone who saw the mark gets `state: "off"`. Clients that can't show the notice MUST NOT claim to.
- **Joining later.** The mark is on the Call, so an app MUST show it on its ringing and join screens. A device that joins, or comes back on a new socket (`call.join` with the same `sid`), is sent `call.recording` and has to confirm. Until it does, the server records silence, for everyone. After 10 seconds without a confirmation, or at once when the device doesn't have the notice, the recording ends. Every device confirms for itself, also a person's second one.
- **The mark** says that the call is being recorded and by whom, and stays for as long as it is: on the call screen, on the bar or window of a minimised call, in a browser tab's title (all that a tab behind others can show), and in a phone's ongoing-call notification, lock screen included. A client whose socket is down keeps the mark until it hears `off` or the call ends; a session that re-attaches is told `off` if that happened meanwhile. While `on` is unconfirmed the server repeats the frame every 2 seconds; a client answers each and sounds the tone once per `id`.
- **Ending.** Anyone in the call stops it (`DELETE`). It also ends with the call, and at a limit (the reference server: 3 hours, the starter's upload quota, or a disk that is nearly full). Everyone gets `call.recording` with `state: "off"` and `reason`: `stopped`, `unsupported`, `unconfirmed` or `server` (each with `who`; `server`: they are on another server, §12.11), `ended`, `max_length`, `quota`, `disk`, `codec`, `transfer` or `failed`. Clients SHOULD say why when nobody stopped it.
- **What is recorded** is what people send while unmuted: sound only, mixed into one Ogg Opus file. Camera and screen are never recorded.
- **Afterwards** the server adds a message to the conversation, sent from whoever started the recording: type `hfcp.recording`, no `body`, a `fallback`, `recording: {call, seconds}` and the file in `files`. It counts towards that person's uploads, and is deleted like any message. In a group, only people who had a confirmed session in the call while it was recorded get the file (`POST /calls/{id}/join` alone isn't that): for other members `files` is absent and the file is `not_found`, but they see that there is a recording. `recorded: true` stays on the call and on its `hfcp.call` message whatever happens to the file.
- When the server stops in the middle, what was recorded until then is added to the conversation when it is back.
- A server MUST NOT offer a way to record calls without the notice, to record every call, or to start one that nobody in the call asked for.

**Push.** `call.started` sends a push to the other members' devices: `{"v":1,"type":"call","conv":"c_…","call":"k_…","kind":"video"}`. A client then shows a full-screen incoming-call screen (checking `GET /conversations/{id}/call` first: pushes may arrive out of order). `{"v":1,"type":"call.ended","conv":"c_…","call":"k_…"}` goes to a user's other devices when they answer or decline on one, and to every member's devices except the caller's when the call ends, so phones stop ringing. Both have `Urgency: high`, `TTL: 45`, and a `Topic` per call rather than per conversation (derived from the call id as in §6.7), so a phone that was offline gets only the latest of the two.

**Transport.**
- **Media always goes through the server.** The HFCP server is a selective forwarding unit, so media goes device → server → devices, never device to device, and no other server is involved.
- **Encrypted on every hop.** Media is DTLS-SRTP between each device and the server, which is the trusted end, as it is for messages: the server can read call media just as it can read messages, and nobody else can. The DTLS fingerprints travel in the SDP over the HFCP WebSocket, so they are as authentic as the server's TLS.
- **No STUN or TURN.** The server is ICE-lite and offers only host candidates, at the addresses the operator configured (the server has no way to discover its public address, and doesn't try), on one UDP port shared by every call, and optionally ICE over TCP (the reference server: UDP 7882 and TCP 7881). A server with local addresses (§4.1) also offers its LAN and VPN addresses, so calls at home work without the internet. Clients MUST pass an empty ICE server list; they need no candidates of their own beyond their host addresses, and the server never sends them anyone else's.
- **Later.** A TURN relay inside the server itself (TCP/TLS on 443, for networks that block everything else) may be added; its ICE servers would then come only from this server.
- **Clients MUST NOT add public STUN or TURN servers.** Clients MUST NOT add public STUN or TURN servers, MUST drop any ICE server on a listed host (§5.4), and MUST override any library default that would add one (some SDKs fall back to Google's STUN servers when the server offers none).

### 6.10 Reach, contact rules and requests
- **Reach**, set by an admin per account (§6.8): `local` (people on this server), `verified` (also people on paired HFCP servers, §12.2), `servers` (also open-tier HFCP servers and XMPP, but no bridged networks) or `open` (bridged networks too). Each step holds the ones before it. The default is `open`. It limits both directions: an account is never in a conversation with a party outside its reach.
  - Outbound actions that would break it get `reach.denied` (403): starting a chat, adding a member (either way round), letting a bridge act for the account, a bridge portal with it. The message names the account when the caller is a household member.
  - Inbound contact from outside it is treated exactly like contact for an account that doesn't exist (§12.8, §14.10): the same status, code and message, with nothing written.
  - Lowering it makes the account leave the conversations outside it. A server whose member is in a replica where the host admits a party outside that member's reach makes the member leave (§12.4).
- **Contact rules**, per person and per network (`hfcp`, `xmpp`, or a bridge's `net`), decide who outside the household may start a conversation with them or add them to one, in this order: anyone on their list (an address, or an exact domain); people they already talk to (`contacts`, default true); people on paired servers (`paired`, HFCP only, default true); then `strangers`: `requests` (the default for `hfcp` and `xmpp`; on a bridge network, an invitation the bridge reports with `invited_by` is held as a request, §10.4), `refuse` (as if the account didn't exist) or `allow` (bridge networks only, and their default: the person set up that bridge themselves). A bridge's `net` appears in a person's rules once they have a bridge for it (§10.1). Household members are never subject to contact rules, and nothing a household member does goes through them.
- **Requests.** A stranger's first contact is held: the conversation exists, but the person's membership is a request. A held membership is not a membership to the API: no events, pushes, unread counts, calls or list entry, and reads and writes in it are `not_found`. The person sees it in `GET /requests`, with a short text preview, and accepts or declines it. Until they accept, the stranger learns nothing that differs from a delivered, unread message: no read markers, typing, presence (§6.12), profile or answer. A request holds at most 20 messages, and a person at most 50 pending requests (the oldest are declined).
  - Nobody else sees a held membership either: it is missing from member lists and snapshots (§12.5), and a stranger adding the person to a conversation writes nothing anyone else sees until they accept (then `member.added`). Typing, ephemeral messages and calls neither reach a held member nor come from one.
  - Accepting checks reach again: a request with someone outside the person's reach can't be accepted, and lowering reach refuses such pending requests.
- **Looking someone up says nothing about others.** An address finds only people on this server, public bots, the caller's own bots and bridges, and whomever the caller has shared a conversation with. Anyone else, such as another member's contact on a bridged network or their private bot, answers exactly as if nobody had that address. That holds for `GET /lookup`, for adding people, and for removing them (`not_found` for anyone who isn't a member).
- **Choosing the protocol.** `GET /lookup?addr=` (or `q=`) → `{addr, options: [{network, addr, trust, level, available, preferred?, display_name?, why?, code?, bridge?}]}` lists how an address can be reached. A bridged address (`<net>/<text>`) has a single option, through the person's own bridge for that network (`trust: "bridge"`, §10.5). Otherwise: `hfcp` first, then other networks. An option that can't be used says why (`code`: `reach.denied`, `not_hfcp`, `not_found`, `federation.unpaired`, `federation.unavailable`, `paired`, …). `preferred` marks the first available one. A paired server's domain is HFCP only. Apps let the person choose when more than one is available and send the chosen option's `addr`. A bridge, itself or acting for someone, can't look up (`forbidden`). A plain qualified address means HFCP, falling back to XMPP only when the domain clearly runs no HFCP server (§14.10). Lookups are rate-limited per account.
- **Endpoints:** `GET /me/contact-rules` → `{reach, networks: [{network, label, strangers, contacts, paired?, bridge?, reachable}], allow: [{network, match, created_at}]}`; `PATCH /me/contact-rules` `{networks: {<network>: {strangers?, contacts?, paired?}}}`; `PUT` and `DELETE /me/contact-rules/allow` `{network, match}` → `204` (at most 500 entries); `GET /requests` → `[{conv, from: {addr, display_name, network, trust}, at, count, preview}]`, newest first; `POST /requests/{conv}/accept` `{allow?: "addr" | "domain"}` → Conversation, plus an allowlist entry with `allow`; `POST /requests/{conv}/decline` → `204`.

### 6.11 External links serve the household
External links are HFCP federation (§12), XMPP server to server (§14.10), bridges (§10), components (§14.13) and gateways built on them. They carry conversations only for the household.
- **The rule.** A conversation with an external party is allowed only when it is hosted here and is either:
  - a direct conversation between one person on this server and that party, or
  - a group with an owner who is a person on this server (unheld, or with a pending request).

  An external party is someone on another server or network, or a bridged person. Such a group may hold several external parties, and they may talk to each other in it: a friend on Matrix and a brother on his own server can both be in your group (§10.6, §12.8).
- **What it rules out.** The server never carries:
  - a direct conversation between two external parties;
  - its own bridged people, bots or bridges' users in a conversation hosted elsewhere;
  - a group, hosted or owned elsewhere, that would relay between external parties through it.
- **Everywhere.** Every path that creates a conversation or adds a member enforces the rule. A household member gets `forbidden`, with the reason. An external party gets that path's answer for a missing user or room (`not_found`, `<service-unavailable/>`, `<item-not-found/>`).
- **Owners.** A group changes owner only when an owner leaves.
  - The last owner from this server can't leave while external members remain (`forbidden`). They lock the group (§6.3) or remove those members first.
  - When lowered reach makes that owner leave (§6.10), the external members are removed with them.
- **Unreachable accounts.** Bridged people, bots and bridges' own users can't be reached from any other server or network. To HFCP federation (§12.8) and XMPP (§14.10) they are accounts that don't exist.

### 6.12 Presence (Presence profile)
Presence says whether a person is around: online, idle ("Away"), do not disturb, or offline, as on Discord. Everyone on this server sees it; outside, only people you have an accepted chat with do, only over a connection whose lock is yellow or better, and only while your switch for it is on ("Outside this server", below).

- **States** others see: `online`, `idle`, `dnd` and `offline`. There is no "last seen" time, ever: only the current state.
- **Devices.** A device counts while it is connected: an HFCP app's WebSocket (§8), an XMPP session that sent available presence (§14.3), or a bridge's feed (below). Long-polling apps don't count. Each device is *in use* or *idle*: an app reports idle after 10 minutes with no input on that device, or as soon as it is in the background or the screen is locked, and in use again on input. A device starts in use.
- **Platform.** `POST /auth/login` takes `platform`: `mobile`, `desktop` or `web`. The presence op can set it for one socket. XMPP sessions are desktop. `GET /me/devices` returns each device's `platform`, or `null`.
- **The chosen status** (`status`) is stored per account and survives restarts and devices: `auto` (online or idle from activity, the default), `idle`, `dnd` or `invisible`, with an optional expiry `until`, after which it is `auto` again. Apps offer "for 30 minutes", "1 hour", "8 hours", "until tomorrow" and "until I change it".
- **Combining devices** gives what others see:
  - `offline` when no device is connected, or the status is `invisible`;
  - else `dnd` when the status is `dnd` or a device says so (an XMPP app's `dnd`);
  - else `idle` when the status is `idle` or no device is in use;
  - else `online`, with `mobile: true` when every device in use is a phone. Idle carries no phone mark.
- **Invisible** shows as offline to everyone, here and outside, and nothing sent anywhere tells the two apart, while the person still sees everyone and everything works.
- **Who sees it: the household.** Every person on this server sees the presence of every other person on this server, the same set the directory (`GET /users`) and the XMPP roster (§14.3) list. Bots never see presence, and a held request learns nothing (§6.10). Household members are never held, blocked or refused, so there are no exceptions among them; anyone can hide with `invisible`.
- **Bridges' own users** (`*<net>/<owner>`, §10.1) have presence too, seen only by their owner: `online` while the bridge is running, `offline` otherwise. Running means its feed is live (a WebSocket, or a long-poll in progress or ended less than a minute ago) or its component is connected (§14.13). The Bridge object's `connected` says the same.
- **Bridged people** (§10.3) have presence when their bridge reports it (`PUT /bridge/users/{addr}/presence`): only the network's state, as the bridge last said, for at most 10 minutes without a repeat and only while the bridge runs. It goes only to the bridge's owner and the people on this server who share a portal with them, in the same `presence` events and snapshot, under their `<net>/<id>` address; never on to other servers. Many networks (and Matrix servers with presence off) report nothing: then apps show nothing, not offline. When two bridges report the same person, the most present state wins.
- **People on other HFCP servers** have presence when their server reports it (§12.10): shown only to the people here it named who share an accepted conversation with them, in the same events and snapshot, under `user@domain`, for at most 10 minutes without a repeat. Unlisted, apps show nothing for them, not offline.
- **No presence**: bots have none, nor do XMPP contacts elsewhere in HFCP apps (XMPP apps here see it, §14.3). Apps show nothing for them, not offline.

**Outside this server.** A person's status also shows to people they talk to elsewhere, under rules the server applies afresh before anything is sent:
- **Over what.** Only a connection whose lock (§5.4) is `platform` (yellow) or better, never `middleman` (amber) or `compromised` (red):
  - an HFCP server: paired, answering `presence` in `GET /fed/info`, and yellow or better;
  - an XMPP server (§14.3);
  - a bridge or gateway, by the lock a new portal of it starts with (`level`, §10.1). It is told only its owner's status (§10.3), and only while it runs.
- **To whom.** Only people the person shares an accepted conversation with (neither side held, declined or gone) and whom their contact rules (§6.10) let in; on XMPP, only direct contacts. The lock of that conversation (`security.level`) must be yellow or better too: a chat with an amber or red path never makes the status go anywhere. Someone in another chat that qualifies still sees it.
- **Networks that choose the audience themselves** (a bridge: Matrix shows presence to everyone in a shared room): one portal with an amber or red lock, or one whose servers aren't known yet, stops the status for the whole network.
- **What.** One word: `online`, `idle`, `dnd` or `offline`, combined over all devices. Never `mobile`, a time, a device, the chosen status or its expiry. Someone invisible and someone offline look the same, whatever is asked.
- **When it stops** (the lock worsens, the switch goes off, the chat ends, the contact is blocked, the bridge is paused): whoever was told a status is told `offline` once, then nothing. If the first `offline` can't be delivered the server retries it for a bounded time (the reference server: one hour).
- **The switch** is per person, on by default. `GET /me/status-sharing` also lists where the status goes and why not.
- Nothing about it is stored except the switch. After a restart a server SHOULD first tell those who may still hold an old status `offline`, unless the person is back.

**Endpoints** (`schemas/presence.schema.json`)
| Method and path | Body | Result |
|---|---|---|
| `GET /presence` | | `{people: [{addr, state, mobile?}], me}`: everyone you may see who isn't offline (a person on this server who isn't listed is offline), and yourself |
| `GET /me/status` | | `me`: `{addr, state, mobile?, status, until}`, where `state` is what others see now and `until` is `null` without an expiry |
| `GET /me/status-sharing` | | `{enabled, connections: [{kind: "hfcp" \| "xmpp" \| "bridge", name, net?, level, shared, why?}]}`: the switch, and each server and bridge the person is connected to, with its lock, whether the status goes there now, and if not, why (a sentence for people) |
| `PUT /me/status-sharing` | `{enabled}` | the same |
| `PUT /me/status` | `{status, until?}` | `me`. `until` (RFC 3339) must be in the future and at most a year ahead (`bad_request`); it is ignored with `auto` |

Bots and bridges get `forbidden` from all of them.

**WebSocket** (§8)
- **Client → server:** `{"op":"presence", "active"?: bool, "platform"?: "mobile" | "desktop" | "web", "status"?: …, "until"?: …}`. `active` says whether this device is in use; `status` and `until` set the chosen status as `PUT /me/status` does. Clients send only changes: the server allows 20 at once, then one every 3 seconds (`rate_limited` with `retry_after`). Other errors: `bad_request`, and `forbidden` for bots and bridges. The socket stays open.
- **Watching.** A socket receives presence only after it has sent a `presence` op (any, even `{"op":"presence"}`), so apps that don't show presence cost nothing. It first gets `presence.snapshot`, whose `data` is what `GET /presence` returns, then `presence` events. A snapshot replaces everything the app knew. Apps send a presence op after every (re)connect, with their current `active` and `platform`.
- **Events** are ephemeral (§8): no `seq`, never stored, `conv: null`. `{"type":"presence","data":{addr, state, mobile?}}` goes to everyone who may see the change; about yourself it adds `status` and `until`, and your own devices get it at once when you change your status.
- **Cheap.** A change is sent only when what others see changes, after a short debounce (the reference server: 1 second), and going offline waits a little longer (8 seconds), so a reconnect shows nothing. Presence costs nothing per message. Nothing about it is in the event log, `seq`, history or the database, except the chosen status. Long-poll clients read `GET /presence` when they need it.

**Do not disturb** (your `status` or `state` is `dnd`):
- The server still wakes your devices, but every push carries `"quiet": true` and goes with `Urgency: normal` (§6.7). A quiet push makes the app sync; it shows no notification, plays no sound, and a call doesn't ring.
- Apps play no sounds and show no notifications. Incoming calls don't ring: they appear in the app, in the conversation, to join; missed calls appear as usual (§6.9).
- Unread counts don't change: mentions still count, silently.
- XMPP apps' own push (§14.9) is unchanged.

**XMPP** apps take part as devices and see the combined presence (§14.3).

### 6.13 Children's accounts (Policy profile)
An admin can mark an account as a child's and name its **guardians**, one to six people on this server. They decide who from outside the child may talk to, and when it is quiet. The child reads the same rules. All of it is enforced by the server at the same places as reach (§6.10), so it holds for HFCP, other servers, XMPP and bridges alike, whatever app the child uses.

- **Who, not what.** This section restricts an account; it never logs or reports what the child does. It gives nobody the text of a message, and tells the guardians no times and no counts: approvals name the person, the network and a group's title, never what was written, how much or when. The log below holds changes to the settings only. A server's admin can read everything on it, as for every account; apps MUST NOT tell a child otherwise.
- **The stage** sets the defaults, and a guardian can change each one:

| `stage` | Someone new from outside (`new_people`) | `group_people` | `paired` | `links` | `calls` | `files` | Quiet hours |
|---|---|---|---|---|---|---|---|
| `family` | nobody: refused, and nobody is asked | no | no | no | `close` | `close` | 20:00 to 07:00 |
| `approved` | the guardians are asked (`guardians`) | no | no | no | `everyone` | `everyone` | 21:00 to 07:00 |
| `groups` | the guardians are asked | yes | no | no | `everyone` | `everyone` | 22:00 to 07:00 |
| `near_adult` | the child decides (`child`), by their own contact rules (§6.10) | yes | yes | yes | `everyone` | `everyone` | none |

  `group_people`: people in a group the guardians approved may write to the child, and new people may join those groups. `paired`: people on paired servers (§12.2) need no approval. `links`: the child may make bots (§11) and bridges (§10.1). Choosing a stage sets the rules to its defaults; quiet hours change with it only while they are still the old stage's.
- **While it is a child's account** this policy takes the place of the account's `reach`, which can't be set, and the account can't be an admin or a guardian. People on this server are the household and always allowed. For that reason a server with a child's account takes no self-registration: `registration` in discovery is `closed`, whatever the setting. When it ends, the account gets the reach it had before.
- **Who counts as new:** people on other servers and networks; a bot that reaches other hosts (§11.1) or that a child runs. A grown-up household member's bot that reaches no host is that person's. The same address on HFCP and XMPP is one person to the policy.
- **Someone new contacting the child** is held like a request (§6.10), but for the guardians: it isn't in the child's `GET /requests`, the child can't accept it, and learns only that someone waits (`waiting`). The sender learns nothing either. This applies to a direct chat, to being added to a group elsewhere, and to a bridge's portal, invited or not (§10.4).
- **The child contacting someone new**, or anyone adding someone new to a conversation with the child (or the child to a conversation with someone new), gets `approval.needed` (403), and the guardians are asked. The child's server contacts no other server or bridge about the address first; `GET /lookup` answers with one option, not available, with that code. Someone on another server learns no more than reach would tell them (§6.10).
- **Someone new joining a conversation hosted elsewhere**, which this server can't prevent, hides the conversation from the child (as when removed, `member.removed`) until the guardians answer or the person is gone. Calls through a shared phone line (§10.11), transfers included, are held to the same rule.
- **Approvals.** `GET /approvals` → `[{child: {addr, display_name}, kind, conv?, title?, people: [{addr, display_name, network, trust}], asked_by?}]`, newest first, for the guardians, and for the admins when a child has no guardian left. `kind` is `person`, `group`, `paused` (someone joined) or `trusted` (the child asks for a trusted adult). `POST /approvals` `{child, conv | addr, kind?, decision: "approve" | "later" | "block"}` → `204`. Approving a group approves the people in it. `later` refuses for now: the child may ask again a day later, a stranger can't. Answering twice changes nothing. At most 50 questions a child wait at once.
- **Changing the rules** takes effect at once in the conversations the child already has: one with someone no longer allowed is hidden, and asked about, or left when they are blocked.
- **Calls** (`calls`) say who the child may have calls with, on every network; messages are untouched. `everyone`: whoever they may write to. `close`: people on this server and people marked `always`. `off`: nobody. Guardians and the trusted adult can always call the child and be called, whichever is set.
  - In a conversation with several people, a call is for the child when a guardian or the trusted adult started it, or when everyone else in the conversation is allowed. Otherwise the child can't start or join it (`calls.not_allowed`, 403), and it doesn't ring and isn't pushed or shown to their devices; the others' phones ring as usual.
  - Calling the child alone answers `calls.not_allowed`. Someone on another server reads only that they can't take calls right now, for quiet hours too. On the child's own phone line (§10.11) such a call is logged as missed and voicemail can take it; a call can't be passed to the child either.
  - XMPP apps can call each other directly in a room on another server, where this server isn't in the call. Unless `calls` is `everyone`, it doesn't pass the child's part of that on.
  - A call already going on goes on when the setting changes.
- **Attachments** (`files`) take the same three values, for photos, voice messages and files alike; text is untouched. The child can't send one to a conversation that a call would not be allowed in (`files.not_allowed`, 403).
  - One from someone outside the setting arrives as part of its message with `blocked: true` and without `url` (§6.6), and its download answers `not_found`. Apps SHOULD show that there is one and that it is blocked. What guardians and the trusted adult send always opens. Changing the setting back opens them again.
  - Voicemails and recordings of the child's own calls belong to the call, not to this setting.
- **Quiet hours** are in the household's time zone (`time_zone` in `GET /admin/settings`, an IANA name), with other times for Friday and Saturday nights if wanted. During them the child's account can't send, edit, react, press a bot's buttons or start or join a call (`quiet.hours`, 403), and nothing rings or is pushed to its devices, whatever app or server is used. Messages to the child are stored and there to read; deleting stays possible. Calling the child alone answers `quiet.hours` (`calls.not_allowed` to someone on another server); in a group the others ring and the child isn't told. A call already going on goes on.
  - **Never stopped:** guardians, the trusted adult and people marked `always`, both ways, and conversations in which everyone else is one of these.
  - A guardian can lift them until the end of the night (`stay_up`).
  - **Emergencies:** no HFCP server calls emergency numbers (§10.11). Apps SHOULD say so where they show quiet hours.
  - A message the child writes in another network's own app, relayed by a bridge, was sent already and isn't stopped.
- **The trusted adult.** Guardians can name up to two people as `trusted`: a grandparent, an aunt, a teacher. From then on nothing else silences them, so that it can't happen by accident or quietly: quiet hours, stages, `PUT` and `DELETE …/people`, an answer to an approval, and ending the child's account and starting it again leave them as they are (`forbidden` where a request asks for it).
  - **Removing one** is an act of its own: a guardian or an admin sends `DELETE /children/{addr}/trusted`, and it works at once. Someone from outside is blocked, and a call with them ends for the child; someone on this server is an ordinary member of the household again.
  - **The child is always told** who did it and when: `child.updated`, an entry in the log that later changes don't push out, and `trust_removed` in `GET /me/child` until there is a new trusted adult. Apps MUST show it without the child having to look for it.
  - **The child** can also remove them (`DELETE /me/child/trusted`), after which they are an ordinary approved person, and can ask for someone (`POST /me/child/trusted`): the guardians get an approval of kind `trusted`, answered with `kind: "trusted"` and `approve` or `later`. Someone blocked can't be asked for.
  - Their messages are not secret from the server's admin. An admin who unpairs or blocks a whole server, or disables an account, still cuts them off.
- **No secrets.** `GET /me/child` gives the child the stage, the rules, quiet hours, the guardians, who is approved, the answers to their own questions, and a log of who changed what and when. Blocks of strangers the child never heard of appear in it without a name.
- **Endpoints**, for people only (never bots or bridges):
  - `GET /children` → `[Child]`: the viewer's children; an admin gets all, with `mine` saying which are theirs. Child: `{addr, display_name, avatar_url?, stage, rules: {new_people, group_people, paired, links, calls, files}, quiet: {hours: {from, to, weekend?: {from, to}} | null, time_zone, now, until?, off_until?}, guardians: [{addr, display_name}], mine, people: [{addr, display_name, network, state, always?, trusted?, asked_by?, decided_by?, at?}], groups: [{conv, title, state}], waiting, trust_asks?: [{addr, display_name, network, state}], trust_removed?: {addr, display_name, by, at}, log: [{at, by, what, data}]}`. A person's `state` is `asked`, `approved`, `later` or `blocked`.
  - `PUT /children/{addr}` `{stage, guardians: [addr], time_zone?}`, admins only: marks the account, or changes its stage and guardians. `time_zone` is kept when the server has none yet.
  - `PATCH /children/{addr}` `{stage?, new_people?, group_people?, paired?, links?, calls?, files?, quiet?, stay_up?, time_zone?}` and `DELETE /children/{addr}`, guardians and admins.
  - `PUT /children/{addr}/people` `{addr, state, always?, trusted?}` and `DELETE` with `{addr}` (they are new again).
  - `DELETE /children/{addr}/trusted` `{addr}`, guardians and admins: removes a trusted adult.
  - `GET /me/child`; `POST` and `DELETE /me/child/trusted` `{addr}`; `GET /me` has `child: true`.
  - Someone who isn't a guardian or an admin gets `not_found`.

### 6.14 Pinned messages
Optional; feature `pins` (§2.1). Any current member pins a message for everyone in the conversation, or unpins it: an address, a Wi-Fi password, a timetable.
- `PUT /messages/{id}/pin` and `DELETE /messages/{id}/pin` → `204`. Bots can't. At most 20 per conversation (`bad_request`). The same again changes nothing.
- The Conversation has `pins`: the messages' ids, newest pin first, left out when there are none. Each change emits `conv.updated`.
- `GET /conversations/{id}/pins` → `{messages}`, in the same order: only those the caller can read (§6.4), so someone who joined later may see fewer than `pins` lists.
- Deleting a message unpins it, without another event: clients drop it when they see `msg.deleted`.
- **Across servers** the host keeps the pins. A replica takes them from `conv.updated`, leaving out messages it doesn't have.

### 6.15 Account limits (Policy profile)
An admin can take things away from any account, a grown-up's too. It is for people who aren't family: a friend's account sends from this server's address and name, and both suffer when it is used for spam. With reach (§6.10) an admin says who the account can talk to; with `limits` what it may do. The server enforces them for every app and network.

`limits` is an object on the account (§6.8). A key that is missing limits nothing:

| Key | Values | Meaning |
|---|---|---|
| `calls` | `home`, `off` | Calls only in conversations where everyone is on this server, or none |
| `files` | `home`, `off` | Attachments the same way, sent and opened |
| `links` | `off` | No bots (§11) or bridges (§10.1) of their own; the ones they have stop working until the limit is gone |
| `new_per_day` | 0 to 100000 | People outside this server they may write to first, or bring into a group, in 24 hours. 0: they can only answer |
| `per_hour` | 0 to 100000 | New messages in an hour to conversations that leave this server: someone elsewhere is in it, or it is hosted elsewhere or a bridge's. 0: none |

- `everyone` for `calls` and `files`, and `on` for `links`, are accepted and mean no limit.
- **Refusals** are `account.limited` (403) with a sentence for the person; past `per_hour` it is `rate_limited` (429) with `Retry-After`. An app shows the server's sentence. A message sent later (§7.1) is counted when it goes out, not when it is written.
- **New** means: no direct conversation with them, and not counted before. Someone who wrote first isn't new once their request is accepted. The server counts before it asks another server or a bridge about the address, so probing addresses costs the same as writing.
- **Calls** that a limit stops can't be started or joined (`account.limited`). They don't ring the account's devices, and aren't pushed or shown to them; the others in a group ring as usual. Calling the account alone answers `calls.not_allowed`; someone on another server reads only that they can't take calls right now. A call already going on goes on.
- **Attachments** a limit stops arrive as `blocked` (§6.6, §6.13).
- A bot's messages count as its owner's. A child's rules (§6.13) come on top of limits: both must allow it. Limits don't bend for guardians.
- **They are visible to the person:** `GET /me` has `reach`, and `limits` when there are any, and apps SHOULD show them. Like children's rules they restrict and never report: a server MUST NOT offer an admin a count or a list of what a limited account did because of this section.
- Changes take effect at once and nothing is removed: messages, chats and files stay. Lowering reach is different (§6.10).

## 7. Endpoints (Core, Media, Search)
All under the `api` base from discovery. Bodies are JSON unless noted. Push and Admin endpoints are in §6.7 and §6.8.

| Method and path | Body / query | Result |
|---|---|---|
| `POST /auth/register` | `{username, password, display_name?}` | `201` User |
| `POST /auth/login` | `{username, password, device_name?, platform?}` | `{token, device, user}`. `platform` is `mobile`, `desktop` or `web` (§6.12) |
| `POST /auth/logout` | | `204` |
| `GET /me` | | User, plus `admin` |
| `PATCH /me` | `{display_name?, avatar?, voicemail?}` | User |
| `POST /me/password` | `{old, new}` | `204`; every other session of the account ends (its devices are revoked, XMPP sessions included), as after an admin's reset; a wrong `old` is `403` `auth.invalid` |
| `GET /me/devices` | | `[{id, name, created_at, last_seen, current, platform}]` (`platform`: as declared at login, or `null`) |
| `DELETE /me/devices/{id}` | | `204` |
| `GET /users` | `q=` (prefix of username or name) | `[User]`, at most 50: this server's people and the bots you may use (§11.1); never bridged people or bridges' own users, yours included |
| `GET /presence` | | `{people, me}`: presence (§6.12) |
| `GET /me/status` | | Your chosen status (§6.12) |
| `PUT /me/status` | `{status, until?}` | Your chosen status (§6.12) |
| `GET /me/status-sharing` | | Where your status shows outside this server (§6.12) |
| `PUT /me/status-sharing` | `{enabled}` | The switch for it (§6.12) |
| `GET /sync` | `limit=50` (messages per conversation, max 200; a server MAY give fewer, one at least, when they are large: page back for the rest) | `{seq, now, conversations, messages: {conv: [Message]}, calls: [Call]}` (`now`: the server's clock, §8; `calls`: the calls in progress in your conversations, Calls profile) |
| `POST /conversations` | `{type, members: [addr], title?}` | `201` Conversation, or `200` with the existing direct one |
| `GET /conversations` | | `[Conversation + last_message + unread]`, most recent activity first |
| `GET /conversations/{id}` | | Conversation |
| `PATCH /conversations/{id}` | `{title?, federation?, history?, federation_peers?}` | Conversation |
| `POST /conversations/{id}/members` | `{addr}` | Conversation |
| `DELETE /conversations/{id}/members/{addr}` | | Conversation, or `204` when you removed yourself |
| `POST /conversations/{id}/messages` | `{txn, type, body?, fallback?, reply_to?, files?, persist?, sent?}`, or a card's own field (§6.5) | `201` Message; `200` with the original on a retry of the same `txn` |
| `GET /conversations/{id}/messages` | `before=n&limit=50` (max 200) | `{messages: […], more: bool}`, ascending by `n`; fewer than `limit` when they are large (`more` is then `true`) |
| `POST /conversations/{id}/later` | `{txn, at, type, body?, reply_to?, files?}` | `201` Later, or `200` on a retry (§7.1) |
| `GET /me/later` | | `{later: [Later]}` (§7.1) |
| `PATCH /later/{id}`, `DELETE /later/{id}` | `{at?, body?}` | Later; `204` (§7.1) |
| `POST /conversations/{id}/read` | `{n}` | `204` (never decreases) |
| `GET /messages/{id}` | | Message, if visible to you (§6.4); else `not_found`. Refreshes expired signed URLs and loads reply quotes |
| `PATCH /messages/{id}` | `{body}` | Message |
| `POST /messages/{id}/items` | `{item, text?, done?}` | Message: the list with that item changed or added (§6.5) |
| `POST /messages/{id}/items/remove` | `{items: [id], done?}` | Message: the list without them |
| `DELETE /messages/{id}` | | Tombstone |
| `PUT /messages/{id}/pin`, `DELETE /messages/{id}/pin` | | `204` (§6.14) |
| `GET /conversations/{id}/pins` | | `{messages: […]}`, newest pin first |
| `PUT /messages/{id}/reactions/{key}` | | `204` |
| `DELETE /messages/{id}/reactions/{key}` | | `204` |
| `POST /messages/{id}/vote` | `{options: [n]}` | Message: your choice in a poll (§6.5) |
| `POST /messages/{id}/close` | `{}` | Message: the poll, closed |
| `GET /events` | `after=seq&timeout=0..60` | `{next, now, events: [Event]}` |
| `GET /ws` | WebSocket upgrade | see §8 |
| `GET /addresses` | | `{key, fingerprint, public, addresses}`: the server's local addresses (§4.1); people only |
| `POST /media` | raw bytes | File |
| `GET /media/{id}` | bearer token, or `exp`, `sig`, `u` | bytes |
| `GET /search` | `q=&conv=?&from=?&has=?&after=?&before=?&similar=?&cursor=?&limit=20` (max 50) | `{messages: […], matches: […], next?}`, newest first |
| `GET /lookup` | `addr=` | `{addr, options}` (§6.10) |
| `GET /requests` | | `[{conv, from, at, count, preview}]` (§6.10) |
| `POST /requests/{conv}/accept` | `{allow?: "addr" \| "domain"}` | Conversation |
| `POST /requests/{conv}/decline` | | `204` |
| `GET /approvals`, `POST /approvals`, `GET /children`, `GET /me/child`, … | | Children's accounts (§6.13) |

- **Idempotent sends:** `txn` (1–128 bytes) is chosen by the client. The pair (device, `txn`) is unique: a retry with the same request returns the original message (`200`); reusing a `txn` for a different request gives `conflict.txn`.
- **Reactions:** `{key}` is one grapheme (normally one emoji), URL-encoded, at most 64 bytes. ZWJ sequences such as 👨‍👩‍👧‍👦 are 25 bytes. One person puts at most 20 different ones on a message (`bad_request` beyond).
- **Search** matches whole words (full-text, `simple` configuration, so names and mixed languages work, Devanagari included) or any substring (for partial words and transliterated spellings) in a message's `body.text`, its `fallback` and its `transcript` (§6.9), only in messages the viewer can see. Deleted and ephemeral messages are never found, and neither are the words a message had before an edit.
  - A search with no three letters or digits in a row ("ok", "le") finds words that begin with it instead of any substring. Scripts written without spaces (Chinese, Japanese, Thai) match anywhere. A search for punctuation only MAY look through the newest messages only.
  - **Filters**, each optional, and `q` too once there is one: `conv`; `from`, an address or `me` (someone unknown has written nothing); `has`: `image`, `video`, `audio`, `file` (any file that isn't only pictures), `link` or `voicemail`; `after` (from this time on) and `before` (before it), RFC 3339, by `ts.recv`.
  - **Other spellings.** With `similar=true`, exact matches come first and are followed by messages with words that sound or are written nearly the same, or the same in another script: "mysoer" finds Mysore, "dadaji" finds दादाजी, "schluessel" finds Schlüssel. How near is up to the server. Words in quotes, or a word left out with `-`, turn this off. An index for it MUST NOT hold words a person could read, and MUST lose a message's entries when it is deleted or edited.
  - `matches` has one object for each message, in the same order: `similar: true` on those written another way, and `marks`, what matched, as `[start, end)` pairs in code points of the text shown: `body.text`, or else `transcript.text`, or else `fallback`.
  - `next`, when there is more, goes into `cursor` with the same search for the next page. A page can be short, or empty, and still have a `next`.

### 7.1 Send later
Optional; feature `later` (§2.1). A person writes a message now and their own server sends it at a chosen time, whether their devices are on or not. Until then only its author sees it. It needs nothing of other servers, networks or apps: at its time it is an ordinary message.
- `POST /conversations/{id}/later` `{txn, at, type, body?, reply_to?, files?}` → `201` Later, or `200` with the first on a retry of the same `txn`. Only `msg.text` and `msg.file`, always stored; `at` is at most a year ahead; at most 100 waiting per person. Bots and bridges can't.
- **Later:** `{id, conv, at, state, error?, created_at, type, body?, reply_to?, files?}`. `state` is `waiting`, `sending`, or `failed` with the reason in `error`. A retry of the request may also find it `sent` or `cancelled`, without its content.
- `GET /me/later` → `{later: [Later]}`: what the caller has waiting, soonest first.
- `PATCH /later/{id}` `{at?, body?}` → Later. A time that has passed sends it now, also a `failed` one. Once sending was tried, `body` can't change (`conflict.later`): the host may have the message already.
- `DELETE /later/{id}` → `204`.
- While it is `sending`, or after it was sent, both are `conflict.later`.
- Each change writes the user-scoped event `later.updated` `{}`: fetch the list again. It never says what the message is.
- **Sent once.** The server sends it as the author's device, with the `txn` `later:` + its id (§6.5), so trying again after a crash or a lost answer finds the message that is there. Clients don't start their own `txn` with `later:`.
- **It moves no read marker.** Sending a message normally says that its author has read the chat (§6.5); this one doesn't. Between servers, the send to the host carries `later: true` (§12.6).
- **When it can't be sent.** Trouble that may pass (the host is away) is tried again, less and less often. A refusal (the author has left the chat) makes it `failed`, and so does being a day late, for instance because the server was off: the author then decides.
- **Deleted means gone:** the server drops the content once the message was sent or cancelled.

## 8. Events and sync
An event: `{ "seq": 48211, "type": "msg.new", "conv": "c_…", "at": "…", "data": { … } }`. `conv` is `null` for user-scoped events.

| Type | `data` |
|---|---|
| `conv.created` | Conversation (as created) |
| `conv.updated` | Conversation (as updated: title, federation, history or pins) |
| `member.added` | `{addr, by, display_name, role}` |
| `member.removed` | `{addr, by}` |
| `msg.new` | Message (current state) |
| `msg.edited` | Message (current state) |
| `msg.deleted` | Tombstone |
| `msg.transcript` | Message (current state): its `transcript` is there now (§6.9) |
| `reaction.added` / `reaction.removed` | `{message, key, addr}` |
| `read.updated` | `{addr, n}` |
| `call.started` / `call.updated` / `call.ended` | Call (§6.9) |
| `msg.status` | `{message, bridge, status, reason?}`: a bridge's delivery report (§10.4) |
| `commands.updated` | `{bot}`: a bot in the conversation changed its commands (§11.5) |
| `interaction.new` | Interaction (§11.5–11.6), to the bot only |
| `later.updated` | `{}`, user-scoped: the person's messages to send later changed (§7.1) |
| `lines.updated` | `{}`, user-scoped: the lines the person may call from changed (§10.11) |
| `bridge.open` | `{id, target, addr, by, expires_at, shared?}`, user-scoped, to the bridge only: its owner asks it to open a chat (§10.5) |
| `bridge.request` | `{conv, addr, accepted}`, user-scoped, to the bridge only: a person answered a portal's invitation (§10.4) |
| `request.new` | `{conv, from}`: user-scoped, a held first contact (§6.10), without message text |
| `request.removed` | `{conv, accepted}`: user-scoped; an accepted request is followed by `conv.created` for that person |
| `approval.new` | `{child}`: user-scoped, to a child's guardians: someone new waits for them (§6.13) |
| `child.updated` | `{child}`: user-scoped, to the child and its guardians: read the settings and approvals again (§6.13) |

- **Visibility:** as in §6.4.
- **Ordering guarantee:** events become visible in `seq` order. Once a client has seen `seq` N, no event with a lower `seq` appears later, so "everything after N" never misses anything. (The reference server takes `seq` from a counter row locked until commit.)
- **Message events carry current state.** `msg.new`, `msg.edited` and `msg.deleted` deliver the message as it is when the event is served, not as it was when written. Replaying old events can show a `msg.new` that is already edited or a tombstone, and clients MUST upsert messages by `id`. This keeps edited and deleted text out of the log.
- **The server's clock:** `now`, beside `events` and in the sync snapshot, is the server's time when it answered (RFC 3339). It can be far from the client's, above all without internet, so a client measures how old something is (whether a call that started is still ringing, §6.9) against it and not against its own clock. Older servers don't send it.
- **Starting point:** a new or wiped device calls `GET /sync` and follows from the `seq` it returns, rather than replaying from 0. The snapshot is consistent: everything up to that `seq` is in it, and nothing after.
- **A position from another history:** a server restored from a backup has lost what came after it, and goes on from there. If `after` is a position from the lost part, or past the server's latest `seq`, the server answers `events.resync` (409) to the long-poll, or as an `error` frame to `sync` and then sends nothing more until the next `sync`. The client MUST then call `GET /sync`, replace what it holds, and follow from the returned `seq`.
- **Restoring a server.** A server restored from a backup MUST NOT give a `seq` out a second time: before it serves anything it raises its counter past every `seq` it can have given out, and remembers the jump. A position inside the jump then belongs to the lost history, whichever client or server brings it, so nothing more is needed from them than the `seq` they already keep. `seq` stays below 2^53, exact in JavaScript. (The reference server jumps to the time in seconds times 2^20. It notices a restored dump by itself at start; after a disk snapshot the admin runs `homewren new-history` once.)

**Long-poll:** `GET /events?after=N&timeout=30` returns at once if events exist after N, or holds until one arrives or the timeout passes (then `events: []`). It returns at most 500 events, and MAY return fewer than there are, so that huge messages don't make a huge answer (Homewren ends a batch at about 4 MB): a client goes on from `next` until a batch is empty. A WebSocket sends such a rest at once, in further `events` frames. `next` is the `seq` to use next time (the last returned, or N when there are none).

**WebSocket frames (JSON text):**
- Client → server: `{"op":"auth","token":"…"}`, `{"op":"sync","after":N}`, `{"op":"typing","conv":"…","on":true}`, `{"op":"presence",…}` (§6.12), `{"op":"ping"}`, and the Calls profile's `call.join`, `call.answer`, `call.candidate`, `call.mute`, `call.leave` (§6.9).
- Server → client: `{"op":"events","next":N,"now":"…","events":[…]}`, `{"op":"ephemeral","event":{…}}`, `{"op":"pong"}`, `{"op":"error","error":{…}}`, and `call.offer`, `call.roster`, `call.speakers`, `call.quality`, `call.small`, `call.recording`, `call.closed` (§6.9) to the socket that joined the call's media.
- After `sync`, the server sends everything after N (in batches, then one frame even if empty, so the client knows it's current), and then pushes new events as they commit.
- **Op limits.** A server MAY limit how fast a socket sends ops. Past the limit it answers with a `rate_limited` error frame (not one per op), MAY drop `typing` ops silently (they are advisory), and MAY close a socket that keeps flooding. Apps send `typing` at most every few seconds per conversation. The reference server allows bursts of 120 ops and 30 a second, and 10 `typing` ops and 1 a second.
- Ephemeral events have no `seq` and are never stored: `{"type":"typing","conv":…,"at":…,"data":{"addr","on"}}` (sent to the other members), `{"type":"msg.new","conv":…,"at":…,"data":Message}` for `persist: false` messages and private bot answers, `{"type":"interaction.updated",…,"data":{id, state}}` to the person who invoked a bot (§11.7), and `presence` and `presence.snapshot` (`conv: null`) to sockets that watch presence (§6.12). Long-poll clients never receive them.

**Push:** see §6.7. Push payloads carry ids only, never content; the device fetches what it needs.

## 9. Errors
HTTP status plus `{"error":{"code":"…","message":"…"}}`.

| Code | HTTP | Meaning |
|---|---|---|
| `auth.required` | 401 | Missing or bad token |
| `auth.invalid` | 401 | Wrong username or password at login (`403` for a wrong current password, §5.3) |
| `not_found` | 404 | Unknown object, or not visible to you |
| `forbidden` | 403 | Not allowed (not the sender, not an owner, registration closed) |
| `policy.restricted` | 403 | Blocked by account trust policy (Policy profile) |
| `reach.denied` | 403 | Would put an account in a conversation with someone outside its reach (§6.10) |
| `approval.needed` | 403 | A child's guardians have to approve this person first; they have been asked (§6.13) |
| `quiet.hours` | 403 | A child's quiet hours stop this (§6.13) |
| `calls.not_allowed` | 403 | A child's guardians, or an admin's limits, don't allow this call (§6.13, §6.15) |
| `files.not_allowed` | 403 | A child's guardians don't allow this attachment (§6.13) |
| `account.limited` | 403 | An admin limited the account, and this is outside it (§6.15) |
| `limit.group_size` | 409 | The group would exceed the server's size limit |
| `limit.upload_size` | 413 | File too large |
| `limit.upload_quota` | 413 | The account's files would pass the server's per-account cap (§6.6) |
| `conflict.txn` | 409 | `txn` reused for a different request |
| `events.resync` | 409 | The event position is not in this server's history (it was restored from a backup): call `GET /sync` and follow from its `seq` (§8) |
| `conflict.username` | 409 | Username taken |
| `conflict.call` | 409 | The person is on another call, or the conversation has one in progress (§10.11) |
| `federation.no_domain` | 409 | Opening a conversation to federation needs a server domain |
| `federation.unpaired` | 403 | Not a server this one federates with: unknown, disabled, outside the allowed tiers, or a bad signature (§12.1, §12.3) |
| `federation.peer_not_allowed` | 403 | The conversation's `federation_peers` doesn't admit people from that server or network (§12.4) |
| `federation.unavailable` | 503 | The conversation's host can't be reached right now; retry (§12.4). A server that just failed to reach that host SHOULD answer at once rather than wait again |
| `bad_request` | 400 | Malformed or invalid input |
| `transport.insecure` | 403 | The connection wasn't encrypted (§5.1) |
| `transport.third_party` | 403 | A refused third party is in the path, such as a web client served by a big-tech service (§5.4) |
| `auth.disabled` | 403 | The account is disabled |
| `rate_limited` | 429 | Slow down. The error carries `retry_after` (seconds), and the response a `Retry-After` header |
| `bridge.act_as` | 403 | A bridge tried to act as someone other than its owner or its network's bridged users, or outside its own portals (§10.2) |
| `bridge.none` | 404 | You have no bridge for that network (§10.5) |
| `bridge.pending` | 403 | The bridge waits for an admin to approve the refused hosts it reaches (§10.1) |
| `bridge.offline` | 503 | Your bridge is paused, or didn't answer in time (§10.5) |
| `bridge.login` | 400 | The network refused the login, such as a wrong password (§10.10) |
| `bridge.not_found` | 404 | Your bridge found no such person or chat on its network (§10.5) |
| `bridge.not_allowed` | 403 | Your bridge's network, or the person there, doesn't allow that chat (§10.5) |
| `bridge.unreachable` | 502 | Your bridge can't reach its network right now (§10.5) |
| `bot.not_allowed` | 403 | You can't add this bot here, or it may not join yet (§11.1, §11.3) |
| `conflict.later` | 409 | A message to send later is being sent, was sent, or was tried already (§7.1) |
| `conflict.import` | 409 | Backfill is only possible before the portal's first live message (§10.4) |
| `internal` | 500 | Server error |

## 10. Bridges (Bridges profile)
A bridge connects one person's account on another network (WhatsApp, Signal, Discord, Matrix, SMS through a phone, IRC or anything else) to HFCP. It is usually a separate program, in any language; a server MAY also build bridges in (§10.10). Either way a bridge is set up for **one owner**: a person on this server. It uses the same client API (§7) and event feed (§8) as any app, with a few additions: it acts as its owner and as the people it brings in from its network, and the server remembers which remote chat, person and message each HFCP object stands for.

Design goals, so that a bridge is easy to write and hard to get wrong:
- **Nothing new to learn.** An HFCP client library is most of a bridge library. There is no second event format.
- **The bridge connects in; the server never connects out.** A bridge reads events after its last `seq`, like any client. A bridge that crashes resumes exactly where it stopped, and it can run behind NAT or on another machine. The server keeps no retry queues for it and opens no connections on its behalf (§5.4). A built-in bridge (§10.10) is the one exception: the server runs it, and it connects out to its network, only to the hosts in its `reaches`, while still talking to the server through this same API.
- **Nearly stateless.** The server stores each object's `remote_id`, so a bridge looks things up instead of keeping its own tables. A send's `txn` derived from the remote message ID makes every retry safe.
- **One owner.** A bridge is installed and set up for one person and works only for them. It sees, reads and writes only that person's chats on its network (its portals) and its own conversation with them, nothing else of the household. Consent is implicit: the owner set it up.
- **Later: many-to-many.** A bridge that serves several people, or one portal that several people's accounts share, is future work. Today each person runs their own bridge, and two household members in the same remote chat each have their own portal.

### 10.1 Setting up a bridge
- **The owner creates it:** `POST /me/bridges` `{net, name, federated, reaches?, about?, features?, transport?, domain?, allow_refused?}` → `201` `{bridge, token}`. The token is shown once. Only people on this server can (not bots, bridges or remote users), and only with `open` reach (§6.10; `reach.denied` otherwise). `federated` is required.
- **One bridge per network and person.** A person has at most one bridge for each `net`; a second is `conflict.username`, because its own user's address (below) is taken. Deleting the bridge frees it.
- **An admin can set one up for someone:** `POST /admin/bridges` `{owner, net, name, federated, …}` → `201` `{bridge, token}`. `owner` (a person on this server, with `open` reach) is required and becomes the bridge's owner.
- **Refused hosts need an admin.** A bridge whose `reaches` include a refused host (§5.4: `platforms`, `platforms-e2ee`, `bigtech`, …) is allowed, because bridges are the bounded exception of §5.4, but only once an admin approves it. Until then the Bridge object has `needs_approval: true` and its token gets `bridge.pending` (403) for every request.
  - An admin approves with `PATCH /admin/bridges/{id}` `{allow_refused: true}`. Setting it back to `false` pauses such a bridge again.
  - An admin who creates a bridge approves it by doing so: `POST /admin/bridges`, or their own with `POST /me/bridges` and `allow_refused: true` (apps confirm first and name the refused hosts). `allow_refused` from anyone else is `forbidden`.
  - An owner who isn't an admin and changes `reaches` clears `allow_refused`: a refused host needs approval again.
- **Managing it.** `GET /me/bridges` → `[Bridge]` lists the caller's bridges (not deleted ones). `PATCH /me/bridges/{id}` `{name?, about?, reaches?, features?, disabled?}` → Bridge; `disabled: true` pauses it (its token stops working until it is `false` again). `POST /me/bridges/{id}/token` → `{bridge, token}` issues a new token, and the old one stops working at once; the device stays the same. `DELETE /me/bridges/{id}` → `204` (below). Another person's bridge is `not_found`.
- **Admin oversight.** `GET /admin/bridges` lists every bridge, deleted ones included (`deleted: true`). `PATCH /admin/bridges/{id}` `{name?, reaches?, about?, disabled?, features?, allow_refused?, owner?}`, `POST /admin/bridges/{id}/token` and `DELETE /admin/bridges/{id}` work on any bridge. `owner` can be set only on a bridge that has none (one the migration left without, §10.9), and it must not already have a bridge for that `net`.
- **Deleting** a bridge (`DELETE /me/bridges/{id}` or `/admin/bridges/{id}`) → `204` removes its users from its portals and its own user from every conversation (each with `member.removed`, and `conv.updated` where the lock changes); messages already sent stay. Bridged users themselves stay, because other bridges may share them (§10.3).
- A change to a bridge's `name`, `reaches`, `features` or approval recomputes its conversations' `tier`, `features` and `security`, and emits `conv.updated` where they change.
- A **Bridge** object (`schemas/bridge.schema.json`): `{id: "b_…", net, name, about, owner, user, federated, reaches: [{host, category, action, level}], features, level, relays_household, disabled, allow_refused, needs_approval, note?, deleted?, created_at, transport, component?, connected}`, `builtin` for a built-in bridge (§10.10), and `device` when the bridge reads its own (§10.2). `owner` is the owner's address (`null` only for a bridge the migration left without one); `connected` says whether the bridge is running now: its feed or component connection is live (the presence of its own user, §6.12); `note` says why an admin must act on it. `level` is the lock (§5.4) a new portal on it starts with, before the bridge reports a chat's servers and encryption: the same value as lookup's `bridge.level` (§10.5), so apps don't work it out from `reaches` and `federated`.
- **`transport`** says how the bridge connects: `"http"` (the default, the client API with its token) or `"xmpp-component"`, an XMPP gateway on the component port (XEP-0114, §14.13), which also needs `domain`, its own subdomain of the XMPP domain (such as `telegram-alice.home.example`). A component's creation answers `201` `{bridge, secret}` instead of a token, the secret shown once; a new token for it answers `{bridge, secret}` with a new one and drops the live connection. The Bridge object carries `transport`, and for a component `component: {domain, connected}`.
- **`features`** are what the bridge carries across to its network (§2.1), such as `["edit", "delete", "reactions", "replies", "files"]` for a network without read receipts. Its conversations' `features` are narrowed to them (`search` excepted: it runs here). Default: `edit`, `delete`, `reactions`, `replies`, `read` and `files`. They are set at creation, and the bridge can declare them itself (§10.2).
- **`net`** is the network's code, lowercase `[a-z0-9-]{1,32}`: `whatsapp`, `signal`, `discord`, `matrix`, `telegram`, `tel`, `irc`. It is the first part of the addresses of the network's people (§10.3), messages carry it in `origin.net`, and contact rules are kept per `net` (§6.10).
- **`federated`** says whether the network is federated (Matrix, XMPP: each person chooses their server) or centralised (WhatsApp, Signal, Discord: one operator carries everything). It decides how apps show the conversation (§10.7).
- **`reaches`** lists the hosts the bridge connects to; wildcards such as `*.whatsapp.net` are allowed, and so are names without a dot and addresses (`localhost`, a homeserver on the LAN). The server checks each one against §5.4 and fills in its category, action and level (all `null` for an unlisted host).
  - The bridge is a separate process, so the server can't verify this list. It is the owner's (or admin's) statement, and apps say so.
  - For a federated network, `reaches` lists the servers the bridge itself connects to: the homeserver (or XMPP server) where the owner's account lives. It does not list every server taking part in a chat: a portal names those in `servers` (§10.4), and each becomes its own party in the lock (§10.7).
- **`relays_household`** says whether the bridge carries messages from household members other than its owner in its portals, labelled with their names (§10.6). The bridge declares it (§10.2); default `false`.
- **The bridge's own user** is `*<net>/<owner>`, for example `*discord/alice` (§3.2), with `kind: "bot"` and the bridge's `name` as its `display_name`. The owner talks to it to log the bridge in to the network and give it commands, in a direct conversation. It is a bot (§11) driven by the bridge token, `bot: {owner, about, public: false, reads: "all", reaches}`, and it exists only for its owner: for anyone else, adding it or starting a chat with it is `not_found`. `GET /users` doesn't list it, even to its owner: apps reach it from their bridge settings (Settings › Bridges) and the existing chat with it.
- **Messages for people.** Errors and `why` texts about bridges are full sentences that name the network by its label ("Matrix", "Discord"; the bridge's `name` for a network the server doesn't know) and point to the app's bridge settings ("Settings › Bridges"). Apps may replace the messages of `bridge.none`, `bridge.pending` and `bridge.offline` with their own and show the others as they are; a bridge's own `message` in an open-chat answer (§10.5) is shown as it is, so bridges write full sentences too.
- The reference server can also register bridges from a configuration file.

- **`allow_calls`** says whether an admin approved the bridge for calls (§10.11). `PATCH /admin/bridges/{id}` `{allow_calls}` sets it, and so does `allow_calls: true` when an admin creates a bridge; from anyone else it is `forbidden`. Default `false`. An owner who isn't an admin and changes `reaches` clears it, as with `allow_refused`. **`lines`** are the lines it calls from, with the people who may use each (§10.11).

### 10.2 The bridge token
- The bridge calls the API with `Authorization: Bearer <token>`. The server creates one device for it (`d_…`). Bridge tokens start with `hfcp_bridge_`, so secret scanners can spot them. A paused bridge, one waiting for approval (`bridge.pending`), or one whose owner's account is disabled can't use it.
- **What a bridge sees.** Exactly:
  - its **portals** (§10.4), while its owner is a current member, from their creation until the owner leaves. A portal held as the owner's pending request (§10.4) counts: the bridge posts the stranger's messages into it;
  - the conversations its own user is in (the owner's chat with it);
  - the events addressed to it: `bridge.open` (§10.5) and `bridge.request` (§10.4).

  Nothing else: not its owner's other conversations, nothing of other people's, and not another bridge's portals, even those with the same bridged people (§10.3). To the bridge, anything else doesn't exist (`not_found`). That holds for the feed (`GET /sync`, `GET /events`, `/ws`), `GET /conversations`, `GET /conversations/{id}`, history, `GET /messages/{id}` and search, with the visibility of §10.6. Acting as someone doesn't change it.
- **Acting as someone.** The header `HFCP-Act-As: <addr>` makes a request act as:
  - its **owner**, or
  - a **bridged user of its `net`** (§10.3).

  Anyone else is `bridge.act_as` (403). It works only in requests about one of the bridge's portals where its owner is a current, unheld member (acting as a bridged user, also one held as the owner's pending request), and in `POST /media`. Anything else is `bridge.act_as`.
  - Acting as its owner, only these: `POST /conversations/{id}/messages`, `POST /conversations/{id}/read`, adding and removing members, `PATCH /conversations/{id}`, `PATCH` and `DELETE /messages/{id}`, reactions, and `POST /media`. Anything else is `bridge.act_as`.
  - The header on `GET /sync`, `GET /events` and the `/bridge/…` endpoints is ignored: they always act as the bridge.
  - Without the header, requests act as the bridge's own user.
  - Another token sending the header gets `bridge.act_as`.
- **Endpoints a bridge can't use**, with or without the header (`forbidden`): `/auth/*`, `/me/password`, `/me/devices`, `/me/bridges`, `GET /users`, `GET /lookup`, the Push, Admin and Calls endpoints (§10.11 has the few call endpoints an approved bridge gets). It can't list or look up people.
- **What a bridge may put in a conversation.** Whoever it acts as, a bridge can create conversations with, add and remove only its owner, bridged users of its `net` and its own user (`bridge.act_as` otherwise). Household members other than the owner are the owner's to add (§10.6). It can rename a conversation but not change its `federation`, `federation_peers` or `history` (`forbidden`).
- **Files.** A bridge uploads with `POST /media` as itself, and may then send those files as anyone it acts as.
- `GET /bridge` returns the bridge's own Bridge object plus `device`, the device its token signs in as (so it learns its `net`, `owner`, `user` and the `from.device` of its own sends). `PATCH /bridge` `{features?, relays_household?}` declares what it carries (§10.1) → the same.
- Messages sent through the bridge have `from.addr` set to the acted-as user and `from.device` set to the bridge's device. That is how a bridge recognises its own echoes in the event feed. The bridge also sees `txn` on every message sent through its device (§6.5).
- **Rate limits.** Per-person limits don't apply to a bridge. A server SHOULD apply its own per-bridge limit, answering `rate_limited` with `retry_after` (§9) and a `Retry-After` header. The reference server allows bursts of 300 requests, then 50 a second (`HOMEWREN_BRIDGE_BURST`, `HOMEWREN_BRIDGE_RATE`).

### 10.3 Bridged users
- **Addresses.** A person on a bridged network is the user `<net>/<id>` (§3.2): `matrix/bob:matrix.org`, `discord/80351110224678912`, `whatsapp/+15551234567`.
  - The bridge chooses `id`: a stable way its network names the person. It is opaque to the server: 1 to 200 characters after the first `/`, with no whitespace, control characters or `@`. A leading `@` is dropped, so Matrix IDs lose theirs (`matrix/@bob:matrix.org` is accepted and means `matrix/bob:matrix.org`).
  - Addresses are case-insensitive: the server keeps them in lowercase. A network whose IDs are case-sensitive keeps the exact ID in `remote_id`.
  - Usernames never contain `/` or `*` (§3.1), so these addresses can't collide with people, bots or bridges' own users.
- **One person, one address.** A bridged user is shared by every bridge for that `net` on the server. When Alice and Dave each run a Matrix bridge, `matrix/bob:matrix.org` is the same user in Alice's portals and in Dave's.
  - A bridge acts as them only in its own portals (§10.2), so Dave's bridge can't post as Bob in Alice's chats, or see them.
  - Their profile (`display_name`, `avatar`, `remote`) is shared too: the last bridge to set it wins. Setting it writes no event, so it changes nothing else in another owner's conversations.
  - Which `remote_id` means them is **each bridge's own**. No bridge can point another owner's contact at someone else.
  - **A bridge knows only the people it wrote down** (`PUT`), or that its owner's earlier bridge for the `net` did. Anyone else is to it as if they didn't exist, also when another owner's bridge knows them: `not_found` when it looks, `bridge.act_as` when it acts as them or puts them in a portal.
- `PUT /bridge/users/{addr}` `{display_name, avatar?, remote?, remote_id?}` creates or updates a bridged user → User: `201` when they are new to this bridge, else `200`. A bridge puts a person before it uses them, whoever else may have.
  - `addr` is `<the bridge's net>/<id>` (`bad_request` otherwise). In a URL path its `/` is percent-encoded: `/bridge/users/matrix%2Fbob%3Amatrix.org`.
  - `remote_id` is the stable ID on the other network, by default the `id` part as sent. It is unique per bridge: `conflict.username` when the bridge gave it to another address.
  - `remote` is how people recognise them there, such as `+91 98765 43210` or `@bob:matrix.org`.
  - `avatar` is a file the bridge uploaded (`POST /media`).
- `PUT /bridge/users/{addr}/presence` `{state, mobile?}` → `204` reports what the network says about a bridged person's presence (§6.12): `state` is `online`, `idle`, `dnd` or `offline`; `mobile` only with `online`. The server keeps it in memory only and forgets it (the person shows nothing again) when the bridge's feed stops or after 10 minutes without a repeat, so a bridge repeats a state it still believes every few minutes. Per-bridge rate limits apply (§10.2).
- `GET /bridge/owner/presence?known=&timeout=` → `{state}` is all a bridge learns of its owner's presence: `online`, `idle`, `dnd`, or `offline`, also when they are invisible, when they don't share their status, or when the bridge's lock doesn't allow it (§6.12); the answer doesn't say which. With `known` (the state the bridge has) it waits until the state differs or `timeout` seconds pass (at most 55). A bridge MAY show it on the owner's own account on its network, and then:
  - shows no time, device or status text with it;
  - shows `offline` when it stops, loses touch with the server, or gets an error;
  - never learns or shows anyone else's presence.
- `GET /bridge/users/{addr}` → User, and `GET /bridge/users?remote_id=` → User, find one person the bridge knows (`not_found` otherwise). There is no list: a bridge can't learn other owners' contacts.
- Bridged users have `kind: "bridged"` and `bridged: {net, remote}` (§6.1).
  - They can't sign in, and have no devices or push.
  - `GET /users` doesn't list them, and nobody but a bridge adds them to a conversation (§10.5).
  - Other servers and networks can't reach them (§6.11).
  - Apps show the network's name next to theirs.

### 10.4 Portals: conversations that mirror a remote chat
- `POST /bridge/conversations` `{type, title?, members, remote_id, invited_by?, open?}` (`open`: §10.5) creates a conversation that mirrors one of the owner's remote chats.
  - Its owner is the bridge's owner. An `owner` field, if sent, must name them (`bridge.act_as` otherwise).
  - `members` are bridged users of the bridge's `net`, and the owner (listed or not).
  - A `direct` portal pairs the owner with one bridged user. A direct conversation that already exists between them becomes the portal.
  - `remote_id` is unique per bridge. Creating a portal returns `201` Conversation; creating it again with the same `remote_id` returns the existing conversation (`200`). Two people's bridges each have their own portal for a remote chat both are in.
- **Invitations.** When the remote chat began as an invitation to the owner's account (a Matrix invite, a message request), the bridge names the inviter, one of the portal's bridged members, in `invited_by`, and the owner's contact rules for the bridge's `net` decide (§6.10):
  - let in: an ordinary portal;
  - `strangers: requests`: the portal is created, but the owner's membership is held as a request from the inviter (`request.new`, `GET /requests`). The bridge sees the portal with `request: "pending"`, can post its bridged users' messages into it (held, like any request's) and can't act as the owner in it. When the owner answers, the bridge receives `bridge.request` `{conv, addr, accepted}`, user-scoped to it; a declined portal shows `request: "declined"` and leaves the bridge's view. Only then should the bridge accept the invitation on the remote network. As with any request, the inviter learns nothing from a decline: the bridge leaves the remote invitation unanswered rather than rejecting it;
  - refused: `reach.denied`, and nothing is created.
  - Without `invited_by`, a portal with a stranger in it is created only if the owner's rules let them in (`reach.denied` otherwise).
- `GET /bridge/conversations?remote_id=` → Conversation looks a portal up (with `request` while the owner's membership is held).
- **Membership.** The bridge keeps a portal's membership in step with the remote chat through the usual member endpoints, acting as the right user. It can add and remove only bridged users of its `net` and its owner.
- **Remote servers and encryption.** `PUT /bridge/conversations/{id}/servers` `{servers: ["matrix.org", "sam.example"], encrypted: true}` → Conversation reports which remote servers take part in a portal, and whether its remote chat is end-to-end encrypted. A Matrix bridge reports the room's servers, the owner's own homeserver included, and the room's `m.room.encryption` state, again whenever either changes. A bare list (`["matrix.org", "sam.example"]`) reports servers only and leaves `encrypted` unsaid. The portal's bridge entry in `bridges` carries `servers` and `encrypted` (absent when unsaid). Apps name the servers (§10.7), and changes emit `conv.updated`.
  - A bridge to a network where encryption is chosen per chat (Matrix) MUST report `encrypted` for each portal, and MUST say `false` unless it knows the chat is end-to-end encrypted.
- **Messages arriving from the remote network:** `POST /conversations/{id}/messages` with `HFCP-Act-As` and:
  - a `txn` derived from the remote message ID (for example `wa:3EB0C1…`), so retries never duplicate;
  - `origin: {net, remote_id, remote_from?, line?}`. The server checks that `origin.net` is the bridge's network (`bad_request` otherwise); `remote_id` is unique per conversation, and reusing it with another `txn` is `conflict.txn`. Only bridges send `origin` (`bad_request` from anyone else), and only backfill sets `imported`;
  - `sent`: the remote network's timestamp;
  - `reply_to` may be any message in the conversation that the bridge can read, even one from before the acting user joined: the remote sender saw it relayed.
- `GET /bridge/messages?conv=&remote_id=` → Message finds the HFCP message for a remote one, for replies, edits, reactions and deletes: a bridged message by its `origin.remote_id`, or a household message by the `remote_id` its delivery status reported.
- **Backfill.** `POST /bridge/conversations/{id}/import` `{messages: [{as, txn, type, body?, files?, origin, sent, reply_to?}]}` appends past messages in order, at most 100 per call → `{messages: [Message]}`, in the same order.
  - This works only while the conversation contains imported messages and nothing else. After that it fails with `conflict.import`.
  - `as` is a current member the bridge may act as. Each message needs `origin` with the bridge's `net`.
  - Imported messages are numbered like any others, emit `msg.new`, carry `origin.imported: true`, and don't push or count as unread.
  - A `txn` already imported returns the original, so a retried batch is safe.
- **Messages people send in a portal** reach the bridge as ordinary events, and it relays them to the remote network: the owner's as the owner's, other household members' labelled (§10.6). Edits, deletes, reactions and read markers work the same way.
- **Delivery status.** A bridge reports what happened to a relayed message with `POST /bridge/messages/{id}/status` `{status: "sent" | "failed", reason?, remote_id?}` → `204`, for a message it can read. This emits `msg.status` to the conversation, so the sender's app can show "Not delivered to WhatsApp". After `failed`, the message carries `undelivered` (the reason, possibly empty) for its sender, until a later `sent`; apps show it.
  - With `"sent"`, `remote_id` is the ID the message got on the remote network. The server keeps it per bridge, so the bridge can look the message up later (`GET /bridge/messages`) without its own table. It is set once: the same ID again is fine; another ID for the message, an ID another message in the conversation already has, or one for a message that came from the remote network is `conflict.txn`.
- **Moderation.** When the remote network removes a bridged user's message (a Matrix moderator's redaction, a group admin's delete), the bridge deletes it as itself: `DELETE /messages/{id}` without `HFCP-Act-As` works for a message from a bridged user in one of its own portals (`forbidden` for anything else, which follows the usual rules for the bridge's own user). A household member's message is never deleted this way.

### 10.5 Starting a chat: `net/…` in New chat
A person starts a bridged chat by typing a bridged address, such as `discord/80351110224678912` or `matrix/bob:matrix.org`, where they would type any address. The `/` is special: the part before it names the network, and the person's own bridge for that network owns what comes after it. The server asks that bridge to find the person or chat and open a portal. The text after the `/` is opaque to the server: the bridge decides what it means (a user, a channel, a phone number).
- **Lookup.** `GET /lookup?addr=matrix/bob:matrix.org` (§6.10) answers with one option for the network: `{network: "matrix", addr: "matrix/bob:matrix.org", trust: "bridge", level, available, preferred?, why, code?, bridge?: {id, name, net, user, level}}`.
  - `bridge` is the person's bridge for that `net`, and `level` the lock (§5.4) a new portal on it starts with: before the bridge reports a chat's servers and encryption, so a federated network fails closed (§10.7). Apps show it before the person sends, such as "via your Matrix bridge · amber".
  - `available: false` with `code`: `bridge.none` (no bridge for that network), `bridge.pending` (waiting for an admin), `bridge.offline` (paused), or `reach.denied` (the account's reach is below `open`).
  - Lookup doesn't ask the bridge, so it never says whether the remote person exists.
- **Opening.** `POST /conversations` `{target: "matrix/bob:matrix.org"}` → `200` Conversation:
  1. The server finds the caller's bridge for the `net` (`bridge.none`, 404, when there is none; `bridge.pending`, 403; `bridge.offline`, 503, when it is paused) and checks the caller's reach (`reach.denied`). A `target` that isn't `<net>/<text>` with 1 to 200 characters of text is `bad_request`.
  2. It writes `bridge.open` `{id: "o_…", target: "bob:matrix.org", addr: "matrix/bob:matrix.org", by: "alice", expires_at}` to the bridge's feed (user-scoped to the bridge) and waits for the answer, up to 20 seconds. `target` is the text after the `/` exactly as typed. (`shared: true` asks on behalf of someone allowed on one of its lines, §10.11.)
  3. The bridge resolves `target` on its network, finds or creates the portal (`POST /bridge/conversations`), and answers `POST /bridge/opens/{id}` → `204` with either `{conv: "c_…"}` or `{error: {code, message}}`. The `code` is one of `bridge.not_found` (no such person or chat there), `bridge.not_allowed` (the network or the person doesn't allow it, or the bridge can't open this kind of chat), `bridge.unreachable` (the bridge can't reach its network now), `reach.denied` or `bad_request` (the text means nothing on that network), and `message` is shown to the person.
  The bridge creates the portal with `open: "o_…"`, the id of the request it answers, in `POST /bridge/conversations`: the owner asked, so their contact rules for who may reach them (§6.10) don't apply, and the portal is an ordinary one even when they hold or refuse strangers on that network (their reach must still be `open`). `open` must name a waiting request of this bridge (`bad_request` otherwise) and can't be combined with `invited_by`. A portal made without it follows the rules as in §10.4.
  4. The person gets the Conversation, the bridge's error (`bridge.not_found` 404, `bridge.not_allowed` 403, `bridge.unreachable` 502, `reach.denied` 403, `bad_request` 400), or `bridge.offline` (503) when no answer came in time.
- `{addr}` answers a `shared` request instead of `{conv}` (§10.11).
- `conv` must be a portal of this bridge with the owner a current, unheld member (`bad_request` to the bridge otherwise). An answer to an unknown or expired request is `not_found`. A bridge SHOULD skip a `bridge.open` past `expires_at`: the person already had an answer.
- `POST /conversations` `{type: "direct", members: ["<net>/<id>"]}` from a person means the same as `target`. Otherwise people never put bridged users into conversations themselves (`forbidden`): only the bridge does, in its portals.

### 10.6 Rules that protect the household
- **No past messages.** A bridge and its users always see a conversation's history as `joined`, whatever the `history` setting (§6.4). A WhatsApp contact added to the family group never receives the family's earlier messages.
- **External links serve the household (§6.11).** A bridged person is in a conversation only when it is hosted here and is either a direct conversation with a household person or a group (or portal) that a household person owns. People on other servers can't reach bridged people.
- **Other household members in a bridged chat.** The owner can add household members (with `open` reach) to their group portals, when the bridge relays them (`relays_household`, §10.1; `forbidden` otherwise). The bridge never acts as them: their messages go out through the owner's account, **labelled with their name**: on Discord the webhook's username, on Matrix a `**Name**: text` prefix sent by the owner's account. The bridge reports `msg.status` for them as for any message. Apps MUST warn before adding someone to a portal that from then on their messages also go to that network, under the owner's account. Direct portals stay between the owner and one bridged user.
- **People from other HFCP servers in a bridged chat.** The owner can also add people from other servers to a group portal, when its federation is `on` and the usual rules let them in (§12.4).
  - The rules for household members above apply to them too: only when the bridge relays them (`relays_household`; `forbidden` otherwise), labelled with their name, and with a warning first.
  - They see the bridged people by name and can talk to them in that chat, but can't reach them outside it (§12.8).
  - Homewren doesn't check `relays_household` for people from other servers yet, only for household members.
- **Bounded reading.** A bridge reads only its own portals and its chat with its owner (§10.2). It can't list people, search other conversations, or act as anyone but its owner and the bridged users of its network.
- **Deletes.** Deleting a message in HFCP asks the bridge to delete it remotely where the network allows. Apps say that a remote copy may remain.

### 10.7 How apps show bridged conversations
- A bridge's portal, or the conversation with a bridge's own user, carries `bridges`: `[{id, net, name, federated, reaches, servers?, encrypted?, relays_household}]` (§6.2), and its messages carry `origin.net`. `servers` and `encrypted` appear on the portal's own bridge; `relays_household` (§10.6) lets any member's app explain why other household members can't be added to a portal. Its `features` are narrowed to what each of those bridges carries (§10.1).
- **The conversation's lock** (§5.4) is at least `platform`: messages leave the household's server for another network. Its `security.parties` (§6.2) list the bridge with `kind: "bridge"`, and the conversation's `tier` is `external`.
  - **Centralised network:** when the bridge reaches a refused host, that host's level: `middleman` for a platform whose chats are end-to-end encrypted (`platforms-e2ee`: Signal, Wire, Threema; the company sees metadata, not messages), `compromised` for any other (big tech such as WhatsApp's Meta, or chats the company can read, such as Telegram or Discord). A red host beats an amber one. `platform` when it reaches no refused host.
  - **Federated network:** `platform`, naming the remote servers from §10.4, because each person chose their server. Each server is its own party (`kind: "network"`), at the level of the list entry it falls under: `compromised` for big tech and for a one-company platform whose chats aren't end-to-end encrypted (`platforms`: `discord.com`, `slack.com`) or any other refused host; `middleman` for an end-to-end encrypted one (`platforms-e2ee`: `signal.org`, `matrix.org`). The bridge itself takes the level of the refused hosts it `reaches` in the same way: the homeserver where the owner's account lives counts, as well as the room's servers.
  - **Chats that aren't end-to-end encrypted.** A `platforms-e2ee` host is `middleman` only in a portal known to be end-to-end encrypted. In a portal whose bridge reported `encrypted: false`, or a federated bridge's portal that hasn't reported `encrypted` (fail closed: encryption there is chosen per chat), every `platforms-e2ee` host in its parties, the bridge's `reaches` and the remote servers alike, is `compromised`: that company can read every message. A centralised bridge's portal without `encrypted` keeps the category's level (`platforms-e2ee` platforms always encrypt). The conversation with the bridge's own user keeps the list's level.
  - **The phone network** (`net: "tel"`) is always `compromised`, whatever the bridge says it reaches: carriers on both ends can hear every call and read every text, and nothing there is end-to-end encrypted.
  - A bridge reached through a warned host takes that host's level (§5.4): `compromised` when the host decrypts the traffic (Cloudflare Tunnel, ngrok HTTP, hosting), `middleman` when it only passes encrypted traffic through (Tailscale, TCP tunnels). The same goes for a remote server on a warned host.
  - The account's own lock is unaffected. Only that conversation changes.
- Apps show the network on the conversation and beside bridged people's names.

### 10.8 Writing a bridge
The bridges repository (`homewren-bridges`, AGPL) holds:
- `discord`, a bridge that runs as a Discord bot account (never a user account: self-bots break Discord's terms). A linked channel is a group portal, and HFCP messages reach it through a channel webhook under the sender's name; a direct chat is a DM portal with the bot, where messages come from the bot with the sender's name in front;
- `loopback` (`homewren-bridges/loopback`), a reference bridge to an imaginary network, standard library only, written for bridge authors to copy;
- a conformance suite (`homewren-bridges/conformance`) that runs a real server and any bridge, drives the remote side through a small JSON remote control, and skips the features a bridge doesn't declare;
- Matrix, built into the reference server (§10.10); `homewren bridge matrix` runs the same code as an external bridge;
- the XMPP component port (§14.13), through which existing XMPP gateways such as Slidge plug in as bridges;
- `phone`, real phone numbers (`net: "tel"`): calls over SIP and texts, through Telnyx, Twilio, VoIP.ms or another SIP provider (§10.11);
- later, a WhatsApp bridge.

A bridge's main loop:
1. Call `GET /bridge` once to learn its `net` and `owner`, then `GET /sync`, then follow events after its last `seq`, storing that `seq` after handling each batch.
2. For each event in a portal that the bridge didn't send itself, relay it to the remote network (the owner's as theirs, others' labelled, §10.6) and report its status.
3. For each remote event, look up or create the bridged user (§10.3) and portal (§10.4). Then send with `HFCP-Act-As`, a `txn` from the remote ID, and `origin`.
4. For each `bridge.open`, resolve the target, open the portal and answer (§10.5).
5. On `rate_limited`, wait `retry_after` seconds and retry the same request (same `txn`).

**Catching up after a gap.** When the bridge, the server or the network's connection was down, a bridge SHOULD fetch the remote messages it missed and relay them in order, but no further back than a configured window (for a built-in bridge, the admin's `catchup_max_age`, §10.10) and up to a per-chat limit. If it stops early because of the window or the limit, it SHOULD say so once in the portal (for example "Some Matrix messages from 3 Mar 2027 10:00 UTC to 3 Mar 2027 14:30 UTC weren't brought over (catch-up limit)"), so nobody mistakes a gap for silence. While the server is unreachable, a bridge holds what it received from the network and doesn't mark it as handled there until the server accepted it.

### 10.9 Moving from the address-range model
An earlier draft had admin-registered bridges that owned an address range (a `prefix` such as `mx.` or `dc.`) and acted for every person who allowed them (`PUT /me/bridges/{id}`, `bridge.link`). A server moving to this model:
- renames each bridged user to `<net>/<id>`, the `id` being its `remote_id` (without a leading `@`, in lowercase); a second user of the same network with the same address keeps its own with `~2`, `~3` appended;
- gives each bridge an owner: the one person who allowed it. A bridge that nobody, or more than one person, allowed is paused with a `note`, until an admin names its owner (`PATCH /admin/bridges/{id}` `{owner, disabled: false}`). A person who allowed two bridges for one network keeps the first; the second is paused the same way;
- renames each bridge's own user to `*<net>/<owner>` (`*<net>/!<bridge id>` while it has none);
- treats bridges an admin registered as approved (`allow_refused: true`), and drops the grants.

### 10.10 Built-in bridges
A server MAY build bridges in, so that a household needs one program only. The reference server builds in Matrix (`net: "matrix"`, the owner's ordinary Matrix account as a client device, end-to-end encryption always on); every other network stays an external bridge. A built-in bridge is the same thing as any other: one owner, a Bridge object, a bridge token, portals, bridged users and every rule of §10.1–§10.8, approval of refused hosts included. What differs:
- **The server runs it.** It talks to the server through the bridge API of this section over a private local channel, never through the database. The reference server runs one worker process per network for everyone (a copy of its own binary, supervised, restarted with backoff and paused after repeated crashes), with one account, sync loop and encryption store per person inside it. What one account's network server sends MUST NOT stop, or change anything for, another account: encryption state (devices, trust, room members, sessions) is never shared between accounts, and a fault in one account stops or slows only that one.
- **Off until an admin turns it on.** `GET /admin/bridges/builtin` → `[{net, name, federated, about, mode, people, catchup_max_age, catchup_max_events, worker, bridges, unavailable?}]`. `PATCH /admin/bridges/builtin/{net}` `{mode?, people?, catchup_max_age?, catchup_max_events?}` → the same entry:
  - `mode` is `off` (the default: nobody can set it up, and existing ones stop), `everyone`, or `chosen` (only `people`, a list of addresses of people on this server).
  - Turning someone off stops their bridge without forgetting its account: the Bridge object's `builtin.state` is `off` and its token gets `bridge.offline`. Turning them back on resumes it without a new login.
  - `catchup_max_age` (seconds, 0 to 2592000; default 259200, 72 hours) and `catchup_max_events` (0 to 10000 a chat; default 1000) bound catching up after a gap (§10.8). 0 turns catching up off: the portal then only says that messages were missed.
  - `unavailable` says, to admins, why built-in bridges aren't there at all (a failed start, for example). The rest of the server works without them.
  - `worker` is `{state: idle | starting | running | paused, restarts, note?, since, crypto?}`. `POST /admin/bridges/builtin/{net}/restart` → the entry restarts a paused or stuck worker.
- **A person sets it up in their app, never in chat.** `GET /me/bridges/builtin` → `[{net, name, federated, about, available, why?, bridge}]` says whether the admin turned it on for the caller and gives their Bridge, or `null`.
  - `POST /me/bridges` `{builtin: "matrix", account: "@alice:example.org", homeserver?}` creates it (`201` `{bridge}`, no token: the server keeps it). `reaches` comes from the account (its server name, the client API host discovery finds, and `homeserver` if given); a refused host needs an admin's approval as usual (§10.1), and an admin creating their own approves it. `features`, `reaches` and `token` can't be changed by hand (`forbidden`).
  - `POST /me/bridges/{id}/login` `{password, homeserver?, recovery?}` → `{bridge, warning?}` signs the account in as a new device. Only when that has worked and is saved does the bridge change over and sign its previous device out, so a wrong password leaves a working bridge working. The password is used for that one request and kept nowhere. `recovery` (a recovery key or passphrase) verifies the device with the account's other devices; without it, `warning` says the device is unverified. A wrong password is `bridge.login` (400). The network's homeserver must use HTTPS. An account on a host refused at the `compromised` level (§5.4) is `bridge.not_allowed` (403), never `transport.third_party`, which apps read as the server itself being refused.
  - `POST /me/bridges/{id}/logout` → `{bridge}` signs the device out and forgets its keys; the portals stay. If the network can't be told, the answer is an error and the bridge goes on as before. `DELETE /me/bridges/{id}` signs out if it can and forgets everything the bridge kept either way.
  - Chat commands to the bridge's own user (§10.1) are limited to help and status; anything that looks like a login there is refused with a pointer to Settings › Bridges.
- **`builtin`** on the Bridge object: `{module, account, server, device, state, note?, verified}`, where `state` is `off` (the admin turned it off for the owner), `paused` (the worker is paused), `pending` (waiting for approval), `logged_out`, `starting`, `running` or `error`, and `note` says why in a sentence.
- **Secrets** (the network's access token and the key protecting the bridge's encryption store) are sealed at rest with a key in the server's data directory, bound to the bridge, and never logged or returned.
- **Encryption.** A built-in Matrix bridge refuses to run without end-to-end encryption. A message it can't decrypt yet appears as a placeholder that becomes the message when the key arrives; it doesn't move its sync position past a message still waiting for a key. A file whose key arrives late is posted as a new message, and the placeholder says so. Before it encrypts into a room it knows the room's whole member list; if it can't get it, it doesn't send.
- **Partial delivery.** When only some files of a message reach the network, the status is `failed` with a reason that says how many did; files that failed for a passing reason are retried first, without sending any twice.

### 10.11 Calls through a bridge
A bridge to a network that has voice calls (the phone network) can carry them, so people take and make those calls in the same app. The server knows nothing about phones: it lets one more party into the call's media, passes its audio through, and keeps track of who may use which line.

**Lines.** A line is something the bridge can call from and be called on, such as a phone number. The bridge declares its lines with `PATCH /bridge` `{lines: [{id, label}]}` (`id`: 1 to 64 of `a-z 0-9 + _ -`; `label`: what people see, up to 100 characters; at most 20). A line belongs to **one person**, the bridge's owner: its incoming calls and everything else on that network are theirs. A person's lines are named `<bridge id>/<line id>` everywhere else.

**Who and where.** A bridge may take part in a call only when all of this holds, checked again for as long as the call lasts:
- an admin approved it for calls (`allow_calls`, §10.1) and it declares the feature `calls`;
- the call is on one of its lines, in a **direct** conversation between a bridged person of its `net` and either its owner or someone allowed on that line (below);
- it takes part **as that bridged person**, never as its owner, itself or anyone else.

Everything else about calls stays closed to bridges (`forbidden`). A bridge sees `call.*` events only of the calls it carries. The feature `calls` appears in a bridged conversation only when its household member has a line to call from. Calls there are `audio` only (`bad_request` for `video`).

A leaked bridge token therefore can't join a household call and can't place a call: only a person's own device starts a call to the far side. A bridge MUST dial out only for a `call.started` whose `by` isn't the bridged person.

**People allowed on a line ("calls only").** An admin can let other household members call from a line. They can place calls from it and take calls transferred to them, nothing else: no texts, no incoming calls of the line, none of its owner's chats or call log.
- `PUT /admin/bridges/{id}/lines/{line}/people/{addr}` `{minutes_per_day?}` → Bridge, for a person here with `open` reach. Only an admin adds people; `minutes_per_day` (1 to 1440, or absent for no limit) caps their time on the line in any 24 hours.
- `DELETE` on the same path, or on `/me/bridges/{id}/lines/{line}/people/{addr}` for the line's owner, → Bridge. It applies at once: a call the person has on the line ends.
- The Bridge object, which only its owner, admins and the bridge see, has `lines: [{id, label, people: [{addr, minutes_per_day, since}]}]`.
- `GET /me/lines` → `[{id, net, label, owner, own, available, why?, minutes_per_day?, minutes_left?, people?}]` lists the lines the caller may call from, their own first (`people` only on their own). The user-scoped event `lines.updated` `{}` says to fetch it again.
- **Their own chat.** Someone allowed on a line opens a chat with an address there as anyone does (`POST /conversations` `{target}`, §10.5). When they have no bridge of their own for the network, the server asks the line's bridge with `shared: true` in `bridge.open`. The bridge resolves the address, creates the bridged person (`PUT /bridge/users`), but no portal, and answers `{addr: "<net>/<id>"}`. The server then makes a conversation of theirs with that person that is **calls only** (`calls_only: true` on the Conversation): sending in it is `forbidden`, and the bridge reads nothing in it but its calls. The line's owner isn't in it and can't see it, and it isn't the owner's own portal with the same address: two conversations, two call logs.
- If they later set up their own bridge for the network, their calls-only chats become its portals.
- A bridged person's profile is shared by everyone here (§10.3), so a bridge MUST NOT put anything private to its owner in it, such as the name in the owner's address book.

**Usage.** `GET /me/bridges/{id}/usage?days=` (its owner) and `GET /admin/bridges/{id}/usage?days=` → `[{day, line, addr, calls, seconds, cost?, currency?}]`: totals a day (UTC) for each person and line, at most 90 days. It doesn't say whom anyone called, but that isn't a secret from whoever runs the bridge: the bridge gets each number to dial it, and the network at the other end keeps its own records and bill. A server gives a bridge no more than it needs: `GET /bridge/calls` has no addresses, and once a call is over, its `call.*` events in the bridge's feed leave out the far side (`remote.addr` is `""`, and `by` and `participants` don't name it) unless the call was the owner's. `GET /me/lines/usage?days=` → the caller's own. Apps MUST tell someone allowed on a line, and the admin who adds them, that its owner and admins see these totals, that whoever runs the bridge can find the numbers, and that the phone company has them. The bridge reports what a call cost, as an estimate, with `PUT /bridge/calls/{id}/cost` `{amount, currency}` → `204`, during or after the call.

**The Call object** in these calls also has:
```json
{ "line":   { "id": "b_…/main", "label": "+1 415 555 0100" },
  "remote": { "addr": "tel/+14155550123", "state": "ringing", "reason": "…" },
  "transfer":         { "to": "bob", "call": "k_…", "mode": "ask", "state": "ringing" },
  "transferred_from": { "by": "alice", "call": "k_…", "mode": "ask", "state": "asking", "returned": false } }
```

`remote.state` is `calling` in a call the far side started and `voicemail` while it leaves a message (below); the others are for calls someone here placed.

**Endpoints for the bridge** (its token; no `HFCP-Act-As`)
| Method and path | Body | Result |
|---|---|---|
| `POST /bridge/conversations/{id}/call` | `{line, missed?}` | An incoming call, in one of its portals: starts it as the bridged person, so the owner's devices ring → `200 {call, media}`. When the owner is already on a call, the call comes back already `ended` (`missed`, `remote.state: "busy"`): the bridge gives the caller a busy signal, or takes a voicemail. The same (`remote.state` stays `calling`) while the portal waits in the owner's requests (§6.10): nothing rings, and the missed call and a voicemail wait there with it. With `missed: true` it is only logged, for a call the bridge can't take. `not_found` when the owner declined it. `conflict.call` when this conversation has one in progress. Rate-limited per bridge, separately for calls that ring and calls that are only logged: a flood of missed calls MUST NOT keep the next one from ringing. A bridge logs missed calls apart from ringing ones, and merges repeated ones from the same person |
| `POST /bridge/calls/{id}/progress` | `{state, reason?}` | `204`. How a call someone placed is going, or that the caller is leaving a voicemail (below) |
| `POST /bridge/calls/{id}/end` | `{reason?}` | `204`. The far side hung up or gave up. Ending an ended call does nothing |
| `GET /bridge/calls` | | `[{id, state, line, started_at}]`: the calls in progress that it carries. A bridge that restarts ends the ones it no longer holds |

**Calling out.** `POST /conversations/{id}/call` `{kind: "audio", line?}` starts the call. Without `line` it is the one last used in this conversation, else the caller's own, else the first they may use. `bridge.offline` (503) at once when its bridge isn't running, `forbidden` when the caller may not use the line or is out of minutes. `remote.state` starts as `dialing`. The bridge sees `call.started`, dials, and reports with `progress`:
- `ringing`: the far side is ringing.
- `answered`: it picked up. The call becomes `active` and `answered_at` is set. Only this answers it: the bridge's media connection by itself doesn't, so a bridge can connect early (and pass on a ringing tone or an announcement).
- `busy`, `no_answer`, `refused` or `failed`: the call ends, as `missed`, `missed`, `declined` and `failed`.

`reason` is a sentence for the caller, such as "This number isn't in service" (at most 200 characters). It stays in `remote.reason`, on the ended call too. A bridge that reports nothing within 15 seconds has lost the call: it ends as `failed`. Nobody answering ends it after 90 seconds.

**Being called.** The bridge starts the call and connects its media while the owner's devices ring. It learns the outcome from the call's events: `active` (answer the far side), or `call.ended` with `declined` or `missed`.

**Voicemail.** A bridge can take a message when a call isn't answered. After its own ring time it reports `progress` `{state: "voicemail"}`: `remote.state` becomes `voicemail`, devices stop ringing, and the call stays `ringing` for up to 15 minutes from its start, so the person can still pick up while the caller talks (they join as usual, and the bridge drops the recording). When the caller is done, the bridge ends the call, which is then `missed`. After a `declined` call, or one that came back `ended` (the owner was busy, or hasn't accepted this person yet), it can take a message as well; there is no call to pick up then.
- The bridge posts the recording as the bridged person: a `msg.file` with one audio file and `voicemail: {call, seconds}` (§6.5). Its `txn` MUST come from the call's id, so a retry never posts it twice. It MUST keep a finished recording until the server has it.
- The caller MUST be told they are being recorded. A bridge records only voicemail, never a call someone answered.

**Recording a call** (§6.9) through a bridge: the server records, and the bridge tells the person on the phone, who has no app. A bridge that can do so puts `notices: ["recording"]` in its `call.join`; without it such a call can't be recorded. On `call.recording` with `state: "on"` it MUST play a short tone to the far side, and answer `call.recording_ok` only once the tone has been sent in full. It repeats the tone every `tone_every` seconds (a field only bridges get: 15) until `off` or the end of the call. After it reconnects it plays the tone again before confirming. A bridge MUST NOT confirm while the far side can't hear it: not answered yet, on hold, or handed to another call. A call whose far side uses G.722 can't be recorded (`codec`). A transfer ends the recording (`transfer`), since the person who takes over wasn't told, and none can start until it is settled.

**Hanging up.** The call ends when either side is gone: at once on the `leave` of the person's last device, their `end` (here they may end a call the far side started), or the bridge's `end`; after the usual 10 seconds when the media of either side is lost, so a crashed phone never leaves a paid call running.

**Transferring.** The line's owner can hand a call in progress to someone allowed on that line; that person can hand it back to whoever gave it to them. Nobody else can be given a call (`forbidden`).
- `POST /calls/{id}/transfer` `{to, mode}` → Call. `conflict.call` when they are on another call, `bad_request` when the call isn't active, already has a transfer under way or was only lent by an `ask` that isn't complete. It starts a second call in **their** conversation with the same bridged person (made if needed, calls only), started by that bridged person, with `transferred_from`, so their devices ring and show who is calling and who passed it on.
  - `mode: "now"`: the first call ends right away (`transfer.state: "sent"`). When nobody answers, or they decline or their app never connects, a new call rings the person who transferred it (`transferred_from.returned: true`, and `transfer.state: "returned"` on the one nobody took). A returned call that nobody answers ends like any other.
  - `mode: "ask"`: the first call goes on, with the far side on hold. Once the other person answers (`transfer.state: "talking"`), the two household members talk. Then `POST /calls/{id}/transfer/complete` → `204` hands the call over and ends the first (as does simply leaving it), or `DELETE /calls/{id}/transfer` → `204` takes it back and ends the second. When they don't answer, decline or hang up, the first call just goes on (`transfer.state`: `no_answer`, `declined`, `failed`; `taken_back` after `DELETE`).
  - `transferred_from.state` is `asking` while the two talk, `done` once the call is theirs.
- **The bridge** keeps its connection to the far side through all of this and moves the audio between the calls: it joins the second call's media too (matched by `transferred_from.call`), and with `ask` passes audio between the two calls while the far side hears a hold tone. The far side MUST hear something, not silence, whenever nobody is connected to it. The two calls use the same `codec`. A bridge drops the far side only when no call carries it any more, waiting 5 seconds for a returned call when the last one was a transfer that nobody took.

**Media.** The bridge joins on its WebSocket with `call.join`, as any device does, and may add `codec`: `opus`, `G722`, `PCMU` or `PCMA`, the one its network's side of the call uses (`PCMU` until it says). The server offers only that audio codec to everyone in the call, sends new offers when it changes, and forwards the packets unchanged. In rosters and tracks the bridge's session appears as the bridged person.

**Dial pad.** `call.dtmf` from a person's device goes to the bridge's session as `{"op":"call.dtmf","call":"k_…","sid":"<the bridge's>","digits":"12#"}`; `not_found` when the bridge isn't in the call.

**Emergency numbers.** Apps MUST NOT offer to call or text emergency numbers (911, 112, 999 and the like) through a bridge and MUST say to use a phone instead: such a call may not carry a location or reach the right centre. A phone bridge MUST refuse them too.

## 11. Bots (Bots profile)
A bot is an account driven by a program, as on Discord. Examples: a weather lookup, a shared grocery list, reminders, or announcements from home automation. Anyone on the server can make one, if the admin allows it. Bots can be added to conversations and can offer commands and buttons. They use the client API and event feed, so any language and any HTTP library will do.

### 11.1 Creating and managing bots
- `POST /bots` `{username, display_name, about?, public?, reads?, reaches?}` → `201` `{bot, token}`.
  - The caller owns the bot. Only people on this server make bots (not bots, bridges or remote users).
  - `username` follows §3.1 and shares the namespace of people: a taken name is `conflict.username`.
  - Bot tokens start with `hfcp_bot_` and are shown once. A server MAY limit how many bots one person keeps (the reference server: 25).
- **A Bot object** (`GET /bots`, `GET /admin/bots`, and `bot` above) is the bot's User (§6.1) plus `{disabled, allow_refused, needs_approval, commands, created_at, deleted?}`. `needs_approval` is true while it reaches a refused host and no admin has set `allow_refused`.
- **Managing (owner only; anyone else gets `not_found`):**
  - `GET /bots` lists your bots.
  - `PATCH /bots/{addr}` `{display_name?, avatar?, about?, public?, reads?, reaches?}` → Bot. `avatar` is an image you or the bot uploaded, or `""` to remove it. A change to `display_name` or `reaches` recomputes its conversations' `security` and emits `conv.updated` where it changes.
  - `POST /bots/{addr}/token` → `{bot, token}` issues a new token; the old one stops working at once, and its connections close.
  - `DELETE /bots/{addr}` → `204` deletes the bot. It leaves every conversation (`member.removed`), its token, commands and webhooks go, and its messages stay under its name. Its username stays taken.
- **Who can make bots** is discovery's `bots.create`, which is `everyone`, `admins` (the default: a bot's webhook is a public URL) or `off`. The admin sets it with `PATCH /admin/settings` `{bots}`. Existing bots keep working.
- **Admin oversight.** `GET /admin/bots` lists every bot, deleted ones included. `PATCH /admin/bots/{addr}` `{disabled?, allow_refused?}` → Bot controls one:
  - `disabled: true` stops its token (its connections close). Disabling the bot's owner does the same to all of their bots, for as long as the owner is disabled. It stays in its conversations, silent, and can't be added anywhere until it is `false` again.
  - `allow_refused` approves a bot that reaches a refused host (below). Setting it back to `false` makes such a bot leave every conversation.
- A bot is a User with `kind: "bot"` and `bot: {owner, about, public, reads, reaches}` (§6.1).
- **Finding bots.** `GET /users` lists public bots and your own bots, never other people's private ones.
- **`public`.** `false` (the default) means only the owner can add the bot to conversations or start a direct conversation with it. `true` means anyone on the server can.
- **`reaches`** lists hosts the bot sends what it reads to, such as a weather API, in the form of §10.1 (wildcards, names without a dot and addresses allowed). It is the owner's statement; the server can't check it, and apps say so. The server fills in each host's `category`, `action` and `level` from §5.4.
  - A bot that reaches a refused host (a hosted AI service, say) can't join conversations until an admin sets `allow_refused` (`bot.not_allowed`, naming the host).
  - If a bot already in conversations comes to reach a refused host without that approval, it leaves all of them, and the answer lists them in `left: [{id, title}]` (as when an account's reach is lowered, §6.8).
  - Its conversations are then red (§11.8).

### 11.2 What a bot reads
Like Discord's message content setting, a bot sees only what it needs unless it declares more.
- **`reads: "mentions"` (the default).** In a group, the bot receives only:
  - messages that mention it (a `mention` span with its address);
  - replies to its messages;
  - its own messages;
  - its interactions (§11.5–11.6);
  - later edits and deletes of messages it received.

  Whether a message reaches the bot is decided when it is sent: an edit that adds a mention later doesn't send it. Ephemeral messages (§6.5) reach it only when they mention it.

  In a direct conversation with the bot, it receives every message.
- **`reads: "all"`.** The bot receives every message and event a member would.
- Either way, a bot receives conversation and membership events (`conv.created`, `conv.updated`, `member.added`, `member.removed`, `commands.updated`) and reactions to its own messages. A `mentions` bot in a group gets no other reactions, no read markers and no delivery reports. Typing indicators never reach a bot.
- Bots always see history as `joined` (§6.4), whatever the conversation's setting. History, search, `last_message`, `GET /messages/{id}`, reacting and file access apply the same filter as the feed.
- A bot's `reads` can change only while it is in no group (`forbidden` otherwise), so people never find that a bot they added now reads more.

### 11.3 Joining conversations
- **Adding a bot to a group** takes a conversation owner, using `POST /conversations/{id}/members`, and the bot must be public or theirs (`bot.not_allowed` otherwise). Whoever creates a group is its owner, so the same applies to the members of `POST /conversations`. Any member can add a person, but only owners can add bots, because a bot can take what it reads elsewhere.
- A disabled bot, a deleted one, or one waiting for approval (§11.1) can't be added (`bot.not_allowed`).
- **External links (§6.11).** A bot that reaches no host is a household agent. One that declares `reaches` sends what it reads elsewhere, so it is an external link: it joins and acts only in conversations hosted here that a local person owns (unheld), and that follow §6.11 (`bot.not_allowed` when adding it; elsewhere its requests answer `not_found` and its event feed leaves those conversations out).
- A bot's token is never a person's, even while the bot is being deleted.
- Apps MUST confirm before adding a bot that reads everything or reaches any host, and name those hosts. `member.added` carries the bot's `kind`, and `bot` with its `reads` and `reaches`.
- **What a bot can do in a conversation:** read as §11.2, send, edit and delete its own messages, react, mark read, show typing, and leave (`DELETE /conversations/{id}/members/{its own address}`). It can't add or remove others, create groups, or change a conversation's settings (`forbidden`). In a direct conversation both members are owners, but a bot still deletes only its own messages.
- **Direct conversations.** A bot can open one only with its owner, or with someone it currently shares a conversation with (`bot.not_allowed` otherwise), and never with another bot.
- **What bots can never do** (`forbidden`):
  - join or start calls (not in v0.1);
  - sign in with a password, sign out, or change account settings (`PATCH /me`, `/me/…`; `GET /me` works);
  - use the Push or Admin endpoints, even when their owner is an admin;
  - list people (`GET /users`), look addresses up (`GET /lookup`) or see requests (§6.10);
  - make or manage bots, invoke commands or press buttons;
  - act as anyone else.

### 11.4 Sending
- A bot sends with `POST /conversations/{id}/messages`, like anyone. Its messages may also carry `actions` (§11.6).
- It can show typing (`op: "typing"` over the WebSocket).
- Servers SHOULD rate-limit bots in each conversation and answer `rate_limited` with `retry_after` and a `Retry-After` header (§9). The reference server allows bursts of 5 messages, then 1 a second, per bot and conversation; sends, answers (§11.7) and webhook posts (§11.9) all count.

### 11.5 Commands
- **Declaring.** The bot or its owner sets its commands with `PUT /bots/{addr}/commands` `[{name, description, options: [{name, description, type, required?, choices?}]}]` (`schemas/bot-command.schema.json`) → the commands as stored. The list replaces the previous one.
  - `name` is `[a-z0-9_-]{1,32}`, unique in the bot; option names likewise, unique in the command. Descriptions are 1–100 characters.
  - A bot has at most 50 commands, each with at most 10 options.
  - Option types: `text`, `integer`, `number`, `boolean` and `user` (an address in the conversation). `choices` limits a `text`, `integer` or `number` option to `[{label, value}]`, at most 25, each value of the option's type.
  - Conversations that include the bot get `commands.updated` `{bot}`.
- **Listing.** `GET /conversations/{id}/commands` → `[{bot, name, description, options}]` for every bot in the conversation that is enabled and approved. Apps offer them when someone types `/`.
- **Invoking.** `POST /conversations/{id}/commands` `{txn, bot, name, options: {name: value}}` → `201` `{interaction: "i_…"}`.
  - The invoker must be a member, and the bot a current member. `txn` works as for sends: a retry returns the same interaction (`200`), and reusing it for a different request is `conflict.txn`.
  - The server checks the options against the declaration (`bad_request` if they don't fit): every required option is present, no unknown ones, each value has its type (`text` at most 2,000 characters, `integer` a whole number), choices are respected, and a `user` is a current member of the conversation. `user` values reach the bot as addresses in the conversation's form.
  - Nothing appears in the conversation yet.
- The bot receives `interaction.new`, delivered to it alone: `{id, kind: "command", conv, by, bot, command, options}` (`schemas/interaction.schema.json`).
- **Interactions are short-lived.** The server keeps them a day at most (their options hold what people typed); after that the event carries only `{id, conv, expired: true}`.

### 11.6 Buttons
- A bot's message may carry `actions`: up to 10 buttons, each `{id, label, style?}`. Anyone else sending `actions` gets `bad_request`, and so do ephemeral messages with them.
  - `style` is `default`, `primary` or `danger`.
  - `id` is `[A-Za-z0-9_-]{1,64}`, unique in the message; `label` is 1–80 characters.
  - The message's text MUST make sense without the buttons, for apps that don't show them.
  - Deleting the message removes its buttons with the rest of its content.
- **Pressing a button.** `POST /messages/{id}/actions/{action}` → `201` `{interaction}`.
  - The bot receives `interaction.new` with `kind: "action"`, plus `message` and `action`.
  - Anyone who can see the message and is a current member can press its buttons, except bots (`forbidden`). An unknown button, or one the bot has since removed, is `not_found`; a message whose bot has left is `bad_request`.

### 11.7 Answering an interaction
The bot answers with `POST /interactions/{id}/respond`, using its token, within 15 minutes of the interaction (`schemas/interaction.schema.json`). Only that interaction's bot, while still in the conversation, can answer; anything else, and a late answer, is `not_found`. The body is one of:
- **`{type: "message", message: {type, body?, fallback?, files?, actions?}, txn?}`** posts a message from the bot → `201` Message. It carries `interaction: {id, by, command?}`, so apps show "Asha used /weather" above it. A bot may answer more than once. `txn` works as for sends; without one the server uses the interaction's id, so a retried answer returns the original (`200`) and a second, different answer needs its own `txn`.
- **The same with `private: true`** sends an ephemeral message (§6.5) to the invoker's connected devices only → `201` Message with `private: true` and `n: 0`. It is never stored, can't carry files or buttons, and apps label it "Only you can see this".
- **`{type: "update", message: {body?, actions?}}`** answers a button by editing the message the button was on, for example to show a poll's results or remove the buttons (`actions: []`) → `200` Message, with `msg.edited`. It answers only `action` interactions (`bad_request` for commands).
- **`{type: "ack"}`** says "working on it" → `204`. The invoker's devices receive the ephemeral `interaction.updated` `{id, state: "working"}`.

A private answer and an ack reach the invoker only while they are still a member of the conversation and not held there (§6.10); otherwise a private answer is `not_found` and an ack reaches no one.

The invoker's app shows the interaction as pending. If neither a response nor an ack arrives within 10 seconds, it shows "<bot> didn't respond".

### 11.8 How apps show bots
- A bot badge on its name and avatar everywhere.
- A conversation with bots carries `bots`: `[{addr, name, owner, reads, reaches}]`, and the lock sheet lists them with their owner, what they read and what they reach.
  - A bot that reaches any host makes the conversation `platform`; one that reaches a warned host takes that host's level (§5.4): `middleman` when the host only passes encrypted traffic through, `compromised` when it decrypts it.
  - It makes the conversation `compromised` if any of those hosts is refused.
  - Bots appear in the conversation's `security.parties` with `kind: "bot"`.
  - A bot with no `reaches` (it runs at home and talks to nothing else) is listed as a party at level `local` and leaves the lock as it was.
  - Bots are users of this server: they don't change a conversation's `tier` or narrow its `features`.
- A command menu on `/`, buttons under bot messages, the "used /command" line, and the pending and "didn't respond" states.

### 11.9 Webhooks for simple scripts
A script, a cron job or a home-automation system can post as a bot without staying connected.
- **Creating one.** The owner or the bot: `POST /bots/{addr}/webhooks` `{conv}` → `201` `{id, conv, url, created_at}`.
  - The bot must already be in the conversation (`bad_request` otherwise). A bot has at most 100 webhooks.
  - The URL, `…/v1/hooks/{id}/{secret}`, holds a secret: anyone who has it can post. It is shown once; the server stores only a hash.
- **Posting.** `POST` to the URL, with no token, with JSON `{text, spans?, files?, txn?}` or a `text/plain` body → `204`. The message comes from the bot. `files` are ones the bot uploaded; `txn` makes a retry safe. An unknown webhook, a wrong secret, or a bot that is disabled or no longer in the conversation all answer `not_found`.
- **Managing.** `GET /bots/{addr}/webhooks` lists them (`{id, conv, created_at}`, without URLs) and `DELETE /bots/{addr}/webhooks/{id}` → `204` removes one. Removing the bot from the conversation deletes its webhooks there.
- **No outgoing webhooks.** The server never calls a bot. Bots connect in and receive events like any client, so the server never opens a connection to a third party for them (§5.4).

### 11.10 A whole bot
A complete weather bot in outline:
1. Make the bot: `POST /bots {"username":"weather","display_name":"Weather"}`. Keep the token.
2. Declare a command: `PUT /bots/weather/commands [{"name":"weather","description":"Forecast","options":[{"name":"city","description":"Which city","type":"text","required":true}]}]`.
3. Connect to `/ws`, send `{"op":"auth","token":"hfcp_bot_…"}`, then `{"op":"sync","after":N}`.
4. On each `interaction.new` event, look up the forecast and call `POST /interactions/{id}/respond {"type":"message","message":{"type":"msg.text","body":{"text":"Pune: 31°, clear"}}}`.

A weather service is a host the bot reaches, so its owner lists it in `reaches` and the conversation shows it. The reference household bot in the bridges repository (`homewren-bridges/bots/lists`) reaches nothing.

## 12. Federation (Federation profile)
Federation lets people on different HFCP servers share conversations. It keeps the core's rules: one server hosts each conversation and numbers its messages (principle 4), people's apps talk only to their own server, and servers sync with the same "everything after N" feed that apps use (principle 3). Nothing but the two servers is in the path (principle 10).

### 12.1 Tiers of trust
- A server chooses which tiers it allows (the reference server: `HOMEWREN_FEDERATION` = `off`, `closed`, `open` or `both`; default `off`). Federation needs a server domain (§3.1).
- **Paired (the closed tier).** The two servers' admins pair them once (§12.2). Each server pins the other's key, and the admins compare a six-digit code. The whole channel between the servers is verified end to end. A conversation federated only with paired servers is `secure` (§5.4).
- **Open.** Any HFCP server that allows the open tier MAY federate with another that does, without pairing, the way mail and XMPP servers do.
  - The server is identified by its domain. Its key is `federation.key` in `https://<domain>/.well-known/hfcp` (§4), fetched over TLS with a certificate valid for that domain from a public CA, and its URL is `federation.url`.
  - Servers cache an open peer's key for at most an hour. A request whose signature fails with a cached key makes the receiver fetch the key again, once.
  - Looking up an unknown server means a request to a domain the caller chose, so a receiver SHOULD limit how many an address can cause (the reference server: 20, then one every 10 seconds).
  - Anyone who controls the domain's web server can act as that server. So a conversation with an open-tier server is `platform` ("Unverified server", §5.4).
  - A server MUST NOT connect to an open-tier peer at a loopback, private, link-local, CGNAT or other non-public address, judged on the resolved address after DNS. Otherwise anyone with a domain could point it at the household's own network. Paired servers may use private addresses (a LAN or VPN), and so may the URL in an invite an admin pasted.
- **Upgrading.** Pairing with a server already known through the open tier upgrades it to paired in place. Conversations, people and the feed cursor stay as they are.
- **Third parties (§5.4) apply to peers.** A peer whose domain or URL is on a refused host is refused (`transport.third_party`). A peer reached through a warned host (a tunnel, cloud hosting) is allowed. It is listed in discovery `warnings` with `about: "peer"`, and its conversations are `middleman`. So is a peer whose answers show a third-party proxy in front of it.
- A server also stops pulling (§12.5) from servers of a tier it no longer allows, and a removed peer's address loses its permission to be private.
- A server answers a request from a tier it doesn't allow, or from a peer an admin disabled, with `federation.unpaired`.

### 12.2 Identity and pairing
- **Identity.** Each server has one long-term Ed25519 key. Discovery publishes it as `federation.key` (`ed25519:` plus the base64url public key) with a `fingerprint`: the first 16 bytes of its SHA-256, in groups of four hex digits. Key rotation comes later.
- **The domain is identity, not routing** (§3.1). A peer record holds the peer's domain, URL and key. The URL is the peer's API base, `https://…/v1`. It MAY be a VPN or LAN address. For paired servers, checking the domain is optional (the reference server: `HOMEWREN_FED_VERIFY_DOMAIN` fetches `https://<domain>/.well-known/hfcp` and compares the key), except when pairing with an older server (step 5). The comparison code is the trust anchor.
- **Pairing** (admins only):
  1. The admin of server A calls `POST /admin/federation/invites` → `201 {invite, url, domain, fingerprint, expires_at}`.
     - The invite is one string: `hfcpfed1:` plus base64url(JSON `{url, domain, key, secret}`).
     - The secret is 32 random bytes. The invite is valid once, for 24 hours. A keeps only a hash of the secret.
     - The admin gives it to B's admin by any means.
  2. B's admin calls `POST /admin/federation/peers` `{invite}` on B. B checks the invite's domain and URL against §5.4, then calls A's `POST /fed/pair` `{v: 2, secret, domain, url, key}` with its own domain, URL and key, signed with that key (§12.3).
  3. A checks the signature against the key in the body and that the invite is known, unused and not expired (`forbidden` otherwise). It answers `{v: 2, domain, url, key, commit}`, signed with its own key, and stores nothing yet. `commit` is the base64url SHA-256 over `hfcp-fed-commit-v1`, A's public key, B's public key and A's **nonce**: 16 bytes that nobody else can predict, the same for this invite and key until the invite is spent.
  4. B checks that the answer is signed by the key in the invite and names the same domain. Only now it picks its own random 16-byte nonce, and calls `POST /fed/pair` again with the same body plus `nonce` (base64url). A spends the invite, stores B, and answers `{domain, url, key, nonce}` with the nonce it committed to. B checks it against `commit` (`forbidden` if it differs) and stores A → `201` peer.
  5. Both admins now see the same **comparison code** (`sas`), six digits such as `482 913`: SHA-256 over `hfcp-fed-sas-v2`, A's public key, B's public key, the secret, A's nonce and B's nonce, its first four bytes as a big-endian number modulo 1,000,000. Each side adds a nonce, and A is bound to its own before it sees B's. So someone who intercepted the invite must settle on their keys and nonces before they can know a code, and has one chance in a million for both servers to show the same one. The admins read it to each other by phone or in person. Different codes mean someone in the middle used the invite: remove the peer and pair again.
     - **Older servers** know only one exchange: B's first request has no `v`, A answers it with `{domain, url, key, nonce}`, and the code is SHA-256 over `hfcp-fed-sas-v1`, the two public keys in byte order, the secret and that nonce. One side alone picks the nonce, so that code doesn't protect B. A server that meets an older one, on either side, therefore also requires that `https://<domain>/.well-known/hfcp` publishes the older server's key, and refuses to pair otherwise (`forbidden`). Servers that are paired already are not affected.
  6. **Pairing never replaces a key.** When either side already has a paired peer at that domain with another key, pairing fails (`forbidden`), so an invite can't be used to take over a known server's name. An admin removes the old peer first. A server checks that an invite is known and unused before it makes any request to the URL in the caller's body.
- **Peers.**
  - `GET /admin/federation/peers` → `[{domain, url, key, fingerprint, sas, trust, status, version, features, via, cursor, last_ok, last_error, warning?}]`. `trust` is `paired` or `open`; `via` names a third-party proxy seen in front of the peer.
  - `PATCH /admin/federation/peers/{domain}` `{status: "paired" | "disabled"}` pauses or resumes a peer. A disabled peer's requests get `federation.unpaired`, and it isn't pulled.
  - `DELETE /admin/federation/peers/{domain}` forgets a peer. Replicas of the conversations it hosts stay readable but stop changing, and writes in them fail.
- Without a domain these endpoints answer `federation.no_domain`. With federation off, or pairing outside the server's tiers, they answer `forbidden`.

### 12.3 Authentication between servers
- Server-to-server traffic is always TLS (§5.1), even when a server runs its client side in test mode. Anything else gets `transport.insecure`. Peers' certificates are checked normally. A server MAY trust extra roots for peers on private addresses (the reference server: `HOMEWREN_FED_CA`).
- **Every request is signed** with the sender's federation key. The signature is Ed25519 over these lines:
  ```
  HFCP-FED-v1 request
  <method>
  <path and query>
  <sender's domain>
  <receiver's domain>
  <Unix time>
  <hex SHA-256 of the body>
  ```
  The request carries `HFCP-Fed-From`, `HFCP-Fed-To`, `HFCP-Fed-Time`, `HFCP-Fed-Sig` (base64url) and `HFCP-Fed-Hash` (the last line: the hex SHA-256 of the body). The receiver refuses a time more than 5 minutes from its own, another receiver's domain, an unknown sender, or a bad signature, with `federation.unpaired`. It checks the headers and, with `HFCP-Fed-Hash`, the signature before reading the body, and MAY close the connection without reading it. A body with another hash is `bad_request`. Older servers don't send `HFCP-Fed-Hash`: the receiver then checks the signature once it has read the body (without a body, at once), and SHOULD limit how many files it takes in at a time that way. An unknown sender and a bad signature get the same answer, and nothing else is said before the signature is checked, so nobody can ask which servers or people a server knows. Bodies are at most 1 MiB, except `POST /fed/media` (up to `limits.upload_bytes`, streamed and checked against the signed hash once read); larger ones get `413`. Because the signature covers the body's hash, a receiver can stream a file to disk, and a sender can stream a file it has hashed first.
- **Every response is signed** too, in `HFCP-Fed-Sig`, over `HFCP-FED-v1 response`, the request's signature, the status and the hex SHA-256 of the body, one per line. The caller checks it with the same key. An answer can't be forged, or replayed for another request.
- **Why signatures and not mutual TLS.** TLS often ends at a reverse proxy in front of the server (§5.1), where a client certificate never reaches it. Signatures pass through the proxy and bind every message to the server's key.
- **Answers have limits too.** A caller reads at most 32 MiB of `GET /fed/events`, a file up to its own `limits.upload_bytes`, and 4 MiB of any other answer. It asks for no compression, so what is counted is what arrives. A larger answer counts as a failed request.
- Servers never follow redirects between each other.

### 12.4 Conversations across servers
- **One host.** A conversation is hosted by the server where it was created. The host assigns `n` and `ts.recv`, applies every rule (membership, owners, senders), and is the truth. Each other server with members keeps a **replica**: the same conversation id, `host` set to the host's domain (§6.2), and messages with the host's ids and `n`.
- **Who can join.**
  - Only a conversation whose federation is `on` (§6.3) accepts people from other servers (`forbidden` otherwise), and only from servers its host federates with (`federation.unpaired` otherwise).
  - `federation_peers` (§6.2) chooses the tiers. `paired` (the default) admits only people on paired HFCP servers. `any` also admits open-tier servers and other networks, such as XMPP contacts. Anyone else gets `federation.peer_not_allowed`.
  - An owner changes it with `PATCH /conversations/{id}` `{"federation_peers": …}`, which emits `conv.updated`. A family can keep "Family" paired-only while a hobby group is open to any server.
  - External links serve the household (§6.11).
  - Everyone's reach and contact rules apply too (§6.10). A host refuses to add someone outside a current local member's reach. Someone from another server adding a local person is subject to that person's contact rules, so it can be a request. A server whose member is in a replica where the host admits a party outside that member's reach makes the member leave (`remove_member`).
    - The same holds when a server first sees a replica: it checks each of its people's reach against every member already in it.
    - Their contact rules apply to whoever brought them in: the event's `by` when it names a member from another server, else the host's owner. A `by` that names one of the server's own people counts only if that person is an unheld member of the replica.
- **What a replica may be.** A server makes a replica only of a conversation with at least one member on the host's own server.
  - A direct replica is exactly one of its people with one person on the host.
  - A replica never holds the server's bridged people, bots or bridges' users (§6.11).
  - A replica never claims a pair's direct conversation unless its host is the other person's server. Starting a direct chat never reuses one that does.
- **Direct conversations** with someone on another server start `on`, hosted by the server of the person who started it, with `federation_peers` matching the other server's tier. A new group can't name people on other servers (`bad_request`). Create it, open it, then add them.
- **Locking** a conversation (`locked`) removes every remote member, each with `member.removed`. Nobody from another server can be added until it is `on` again.
- **Addresses** in these conversations are qualified for everyone (§3.2).
- **Apps talk only to their own server.**
  - In a replica, apps use the normal API for every write: sends, edits, deletes, reactions, read markers, adding and removing members, renaming and settings.
  - Their server forwards the write to the host (§12.6), waits until the host's feed has brought the result back (§12.5), then answers as it would for a local conversation.
  - Events reach apps as ordinary local events with their own server's `seq`. Apps need no federation code.
- **When the host can't be reached**, the write fails with `federation.unavailable` (503) after a few quick retries, and the app retries later. A send retried with the same `txn` never duplicates (§12.6).
- Calls cross servers as §12.11 says. Typing and ephemeral messages stay on one server in v0.1: an ephemeral message reaches only the members on the sender's server.

### 12.5 The feed
- `GET /fed/events?after=N&timeout=0..60` → `{next, events}`. A server serves another the events of conversations it hosts, written while at least one member on the caller's domain belonged (§6.4, applied to the caller's users together). An edit or deletion of a message from before the first of them joined isn't served, in a `shared` history too (§12.9). The types are `conv.created`, `conv.updated`, `member.added`, `member.removed`, `msg.new`, `msg.edited`, `msg.deleted`, `reaction.added`, `reaction.removed`, `read.updated`, `call.started`, `call.updated` and `call.ended`.
  - It long-polls like `GET /events` and returns at most 500 events (a caller refuses more), or fewer when they are large. `next` moves past events the caller can't see too.
  - **After a restore** (§8), a caller whose `after` is from the lost history gets `"restored": true` beside `next` and `events`, at once. A position past the host's latest `seq` gets `events.resync` (409): the host doesn't know yet that it was restored, and its admin must act.
    - The host's message numbers `n` jump too in conversations with members on other HFCP servers (the reference server: by 2^20), because replicas still hold the lost messages under the numbers that came next.
    - The caller, before it applies the events, fetches `GET /fed/conversations/{id}` for each replica from that host and takes over its settings and members. It keeps messages the host lost. A conversation the host no longer has stays readable, and no longer stands in the way of a new direct conversation between the same two people.
    - Servers that don't know `restored` still get everything written after the restore.
  - Message events carry the message's current state (§8), without signed URLs. Deleted means gone here too. Call events carry the call's current state too, so a server that was away never rings for a call that is over.
- **Pulling.** Each server pulls from each server it federates with, in a loop, and applies the events in order.
  - It stores the peer's cursor in the same transaction as each event it applies, so a restarted server resumes exactly where it stopped: nothing missed, nothing applied twice.
  - Disabled and removed peers aren't pulled.
  - **Open-tier servers** may be anyone. A server MAY stop pulling from one that shares no conversation with it (a declined request doesn't count) some time after the last contact, and MAY forget it. The reference server: 10 minutes, at most 100 such servers pulled from at once, and 1,000 remembered. A signed request from the server, or adding one of its people, starts it again. So a server that adds someone on another server MUST also send that server a request, such as the next pull, when it already knew the person.
  - After an answer that brought nothing new, it asks again a second after the last request at the earliest.
- **Applying.**
  - An event for a conversation it doesn't know makes the server fetch `GET /fed/conversations/{id}` (the conversation, if a current member is on the caller's domain). It creates the replica from it and writes a local `conv.created` for its members.
  - **Senders.** A new message's sender must be on the host's server. It may be one of the receiving server's own people only for a message that server forwarded (§12.6). In a group, a current member on a third server may also send. Anything else is forged and dropped.
  - **Own people's words.** What one of the receiving server's own people said is what they sent and edited there, not what the host repeats. Their new message is stored with the host's id, `n` and `ts.recv`, and its type, body, `fallback`, reply and files as they sent them. An `msg.edited` for a message of theirs changes it only when that server forwarded that very edit. The host may still delete the message, and says which reactions and read markers there are.
  - **Requests.** A replica whose local members are all held stores at most 20 messages per request (§6.10). Declined and refused ones store none.
  - Messages are upserted by id. `msg.new` stores the message with the host's `n` (a tombstone if it is already deleted). `msg.edited` replaces the body, except of a message by one of the receiving server's own people (next item). `msg.deleted` purges the body, files, reactions and revisions. Membership, reactions and read markers are mirrored.
  - Every change writes a local event, so apps see it.
  - A server accepts events only for conversations the sending server hosts.
  - **Names.** What a person is called comes from their own server. A name another server gives them is used only when the person isn't known here yet.
  - **The limits of §6.5 hold here too:** the type, `body`, `fallback` (also in an edit), and the files' count, names and sizes. `origin` is dropped. The type and size of a file the server has are what it found itself, not what the host says.
  - **An event that can't be applied** (malformed, or outside the limits of §6.5) is skipped and logged, so one bad event never holds up those after it. A failure on the receiving side, such as its database being away, is retried.
- `GET /fed/info` → `{version, features}`: the server's protocol version and the features it carries across servers (§2.1). Pulling servers fetch it when they start pulling and refresh it regularly (the reference server: every 6 hours).

### 12.6 Writes to the host
- `POST /fed/conversations/{id}/messages` `{as, txn, type, body?, fallback?, reply_to?, files?, sent?, later?}` → `201` `{message, seq}`, or `200` with the original on a retry.
  - `as` is the sender's username on the calling server, and they must be a current member. `later: true` is a message sent at a chosen time (§7.1): it leaves their read marker alone.
  - `txn` is the idempotency id. The calling server derives it from the sending device and its `txn` (the reference server: `f` plus hex of the first 20 bytes of SHA-256(device id, newline, txn)), so a retry after any failure, even a restart, returns the original.
- `POST /fed/conversations/{id}/actions` `{id, as, op, …}` → `{seq}` carries every other write:
  - `edit` `{message, body}`; `delete` `{message}`; `react` and `unreact` `{message, key}`; `pin` and `unpin` `{message}`; `read` `{n}`;
  - `add_member` `{addr}` and `remove_member` `{addr}`, with qualified addresses;
  - `update` `{title?, federation?, history?, federation_peers?}`;
  - the `call_` operations of §12.11;
  - a card's operations (§6.5), `{op, message, args}`: `args` is the JSON body of the endpoint that does the same (§7). Each kind names its operations.
  - `id` (1 to 128 bytes) makes retries safe. The host answers a repeated `id` with its first answer, for 7 days.
- The host checks each write as it would for its own users, and answers with the usual errors (§9). It refuses `origin` and `actions` on a message (`bad_request`), as those belong to bridges and bots, which don't cross servers.
- **The host's errors, passed on.** The calling server gives its app only codes about the request itself, with their own HTTP status: `bad_request`, `not_found`, `forbidden`, `policy.restricted`, `reach.denied`, `rate_limited`, `limit.*`, `conflict.txn`, `conflict.call`, `bot.not_allowed`, `federation.unpaired` and `federation.peer_not_allowed`. A 401, an `auth.*` code, `events.resync` or a 5xx becomes `federation.unavailable`, so no other server can end a session. Any other code becomes `bad_request`. Texts from another server (errors, version, features) are cut to a sensible length and to one line.
- `seq` is the host's event `seq` for the write, or 0 when nothing changed. The calling server pulls until its cursor reaches it before it answers its app.

### 12.7 Files
- Files flow to the host by upload, and from the host by fetch.
- Before it forwards a message with files, the sender's server uploads each one with `POST /fed/media`: the raw bytes, their `Content-Type`, and `HFCP-Fed-As: <username>` → File.
- A server that receives a message with files fetches each one that this host hasn't given it before with `GET /fed/media/{id}`, also when it has the same file from elsewhere, so the host can't tell. The files of its own people's messages it has already. The host allows it when a user on the caller's domain uploaded the file or can see a message that carries it. The server checks the hash, stores the file, and serves it to its own apps, which only ever download from their own server.
  - When the host doesn't have the file, refuses it, or sends other bytes, the message is kept without it: its file reference stays, without a `url`, and apps show that the file isn't available.
  - A request's files aren't fetched until it is accepted (§6.10). The server then fetches those of the messages it holds, and its apps get `msg.edited` with each message's current state. Declined and refused ones fetch none.
  - A server limits how much the files of one other server may take up (the reference server: `HOMEWREN_UPLOAD_QUOTA` for an open-tier server, ten times that for a paired one). Past the limit, messages are kept without their files.

### 12.8 People on other servers
- A server keeps one record for each remote person, made when they first appear (added to a conversation, or in a peer's feed). It holds their qualified address, their display name, the `network` that reaches them (`hfcp`, or `xmpp` for XMPP server-to-server contacts) and their server's `trust` (`paired` or `open`).
- Remote people can't sign in and aren't listed in `GET /users`. In conversations they are members, senders and reactors like anyone.
- `GET /fed/users/{username}?as=<qualified address>` → `{addr, display_name}` lets a server check that someone can be reached, on behalf of `as` (a person on the calling server), before adding them. Unknown, disabled, out-of-reach and refusing accounts answer the same `not_found` (§6.10). So do bridged people, bots and bridges' users (§6.11).
  - An `as` with a scheme (`:`) is `bad_request`.
  - Every answer takes at least a small fixed time (the reference server: 25 ms), so a missing account can't be told from a refusing one by its speed.
- **Adding someone here from another server** (`add_member`, §12.6):
  - An account the adder can't reach gets the same `not_found` a missing user gets, with nothing written. That covers refused, out-of-reach, disabled and bridged accounts and bots.
  - Adding people from third servers makes the host ask servers the adder chose, so the host MAY limit it (`rate_limited`; the reference server: 20 for each asking server, then one every 10 seconds).
  - A stranger's add is a held request that nobody else sees until it is accepted.
  - A conversation hosted here that stores messages only for full requests takes no more sends from other servers (`forbidden`). A server holds a stranger's first contact as a request on its side, whatever the calling server did.
- An XMPP contact's record is keyed `xmpp:<jid>` (§3.2), separate from an HFCP person with the same address.

#### Bridged addresses
A server that implements Federation MUST parse bridged addresses (§3.2), even if it implements no bridges:

| Form | Names |
|---|---|
| `<net>/<id>@domain` | A bridged person of the server at that domain |
| `*<net>/<owner>@domain` | A bridge's own user on the server at that domain |

It MUST recognise them as such, and MUST NOT mistake one for a username or for a malformed address.

**In shared conversations.** A group can hold a server's bridged people and people from other servers at the same time (§6.11, §10.6). For example, Alice's server bridges Matrix. Her group has Bob, who is on Matrix, and Charlie, who is on his own server. Charlie's server sees Bob as `matrix/bob:matrix.org@home.example`. So a server that implements Federation, for a conversation hosted elsewhere:
- MUST accept the host's bridged people as members, senders and reactors, like anyone else. It MUST NOT refuse the conversation, or drop an event, because one is in it.
- MUST give them to its apps with their display name and, as `network`, the network code from the address (§6.2), so that apps can show them as people on that network. The conversation's `tier` is `external`.
- needs no bridge for that network, and doesn't need to know the network code.

**Not reachable directly.** Being in the same conversation doesn't make a bridged person reachable. Someone on another server can't start a direct conversation with them, look them up or add them anywhere: they are `not_found` (§6.11). Apps SHOULD NOT offer to message them.

A bridged person is only ever in conversations that their own server hosts, so the domain in the address is the host's.

Running bridges (§10) and speaking XMPP (§14) are not required for federation.

Homewren takes in the host's bridged people as above, but still gives them `network: "hfcp"`, and leaves `tier` at `hfcp` when nobody else makes it `external`.

### 12.9 Not yet supported
- Typing and ephemeral messages between servers, and recording a call between servers (§12.11).
- Earlier history for people who join a `shared` group from another server: they see messages from when they joined.
- Avatars of remote people.
- Search of remote content beyond the local replica.
- Rotating a server's federation key, and moving a conversation to another host.

### 12.10 Presence between servers
A server that lists `presence` in `GET /fed/info` takes the status of the other server's people (§6.12). It is an optional feature between servers only, and doesn't narrow a conversation's `features` (§2.1).
- `POST /fed/presence` `{people: [{as, state, to: [username]}]}` → `204`, signed like every request (§12.3), at most 500 people and 500 names each.
  - `as` is one of the sender's own people (`user@domain`); anyone else's is `bad_request`, and nothing of the request is applied.
  - `state` is `online`, `idle`, `dnd` or `offline`. The sender never says more, not even that `offline` may mean invisible.
  - `to` names the people on the receiving server who may see it. The receiver shows it only to those of them who share an accepted conversation with `as`, and ignores the others without saying so.
- **Sending.** Only to a `paired` server, by the rules of §6.12. A state others hold is repeated every few minutes (the reference server: 4), since the receiver drops it after 10 minutes. A failed send is retried with the latest state.
- **Receiving.** In memory only. Pausing or removing a peer drops everything it reported.

### 12.11 Calls between servers
Everyone in a call uses only their own server, for signalling and for media (§6.9). The servers pass the call on to each other. A server that can lists `calls` in `GET /fed/info`; a conversation's `features` has `calls` when every server in it does, and a call is refused (`bad_request`) when one doesn't.

**The host holds the call.** The conversation's host creates it, says who is in it, and ends it. Every other server keeps a copy from the feed (§12.5) and gives its apps ordinary call events. The rules of a copy:
- The caller is a member on the host's server, one on a third server in a group, or one of the receiving server's own people who just asked to call through it. Anything else is forged and dropped.
- Its times are by the copying server's own clock, since its apps count from them.
- An ended call stays ended. The log message (`hfcp.call`) is written by the host and arrives as a message: one for each call, and what it says is what the receiving server's copy of the call says, whatever the host wrote.
- A server whose copy goes on without a media link asks `GET /fed/calls/{id}` (→ the Call; `not_found` without a member in the conversation) from time to time. It ends the copy itself when the host doesn't know the call, or can't be reached for a while (the reference server: 90 seconds).

**Asking the host.** Apps use the endpoints of §6.9 as always. Their server sends the host an action (§12.6): `call_start` `{kind}`, and `call_join`, `call_decline`, `call_leave`, `call_end` and `call_voicemail` `{call}`. The answer has `call` beside `seq`.
- `call_leave` is sent when the person's last device here left.
- `call_voicemail` is sent by the server of the person being called in a direct call, when they take voicemail (§6.9). The host then sets `takes_voicemail`. The voicemail is an ordinary message.

**The media link.** While someone on another server is in the call, that server has one WebRTC PeerConnection to the host. It carries each track once, however many people receive it. There are no links between two servers when neither is the host: the host passes everyone's tracks on.
- **Setup.** The server sends `POST /fed/calls/{id}/link` `{sdp}`, an offer with all its candidates, and gets `{sdp}`, the answer. Both requests and answers are signed (§12.3), which binds the DTLS fingerprints in them to the servers' keys. It isn't renegotiated. A new link from the same server replaces the old one.
- **Reachability.** Both ends run full ICE with host candidates only, on their media port, over UDP. **One of the two being reachable by the other is enough.** There is no STUN and no TURN (§6.9).
- **Addresses.** At most 16 candidates are used, and only IP addresses, never names. With an open-tier server neither end tells or uses an address that isn't public, for the reason in §12.1.
- **Slots.** The offer has 12 audio and 16 video transceivers, all `sendrecv`: Opus and VP8, as in §6.9. A track takes a free slot of its kind.
- **Marks.** Every RTP packet carries the header extension `urn:hfcp:params:rtp-hdrext:track`: two bytes, the number its sender gave that track, never 0. A receiver drops packets of a track that hasn't been announced, so a slot that changes hands never passes one person's sound off as another's.
- **Who is in it** crosses on the data channel the offerer opens, as JSON text: `{"op": "people", "people": [{id, addr, connected, audio, video, screen, tracks: [mic, camera, screen]}]}`. It is always the full list, sent when it changes. `id` is a number for each media session, `tracks` holds marks (0: none). Only the newest list matters, and a server that floods the other with them loses the link. `{"op": "bye"}` closes the link; unknown operations are ignored. Device ids never cross.
- **Who may be in it.** The host takes only addresses on the sending server's domain, the others only addresses on other servers than their own, and both only current members of the conversation. The host sends no media over a link until someone who may be in the call is `connected` to it at the other end, so a server never listens without its person showing as a participant, and closes the link when that server has nobody left in the conversation.
- **Bandwidth.** A server passes keyframe requests on, and tells the other how much of each video track its receivers can take, as for a device (REMB for that track). Sound and pictures are repeated and shared out over a link as they are to a device (§6.9, Weak connections), without small copies.
- **A broken link** is set up again while someone is in the call. When that fails for a while (the reference server: 30 seconds), the people there leave it, with `call.closed` `failed`.

**Recording.** A server can't ask the apps on another one to show that a call is recorded (§6.9), so in v0.1 a call with someone on another server isn't recorded. Starting it is `conflict.call`, and a recording in progress stops, with the reason `server`, when someone on another server joins.

## 13. Later profiles (outline only)
- **Call recording:** `call.recording` points to a stored file, and every participant sees a recording indicator.
- **Lines:** a `line` object (`{id, e164, backend: "relay" | "provider", status}`). SMS and MMS map to messages with `origin.net = "tel"`. Relayed calls use the Calls profile.

## 14. XMPP (XMPP profile)
XMPP is a second front door onto the same server, not a separate chat system. Existing XMPP apps (Conversations, Monal, Gajim, Dino) sign in as the server's own users, with the same password, and see the same conversations and history as HFCP apps. Everything they do goes through the same messages, events, `txn` idempotency and `seq` order as an HFCP client. Someone using an XMPP app is an ordinary member: nothing in a conversation marks them differently.

### 14.1 Turning it on
- XMPP needs a domain for addresses (`user@domain`): the server domain, or an XMPP-only one (the reference server: `HOMEWREN_XMPP=on`, `HOMEWREN_DOMAIN` or `HOMEWREN_XMPP_DOMAIN`). Without a domain the profile is off.
- **Encrypted or nothing (§5.1) applies.** Clients connect with TLS to the server itself: STARTTLS on the client port (5222), which the server marks `<required/>` and before which it offers no SASL, and direct TLS (XEP-0368, ALPN `xmpp-client`, 5223). Authentication over a plaintext stream is refused with `<encryption-required/>`. Only a server in test mode without a certificate allows it. The server uses its own TLS certificate, so an HTTP-only reverse proxy can't carry XMPP.
- DNS for clients: `_xmpp-client._tcp.<domain>` (5222) and `_xmpps-client._tcp.<domain>` (5223) SRV records, or the app's manual host and port.
- Discovery (§4) lists the `xmpp` profile and `"xmpp": {"domain": "home.example", "groups": "groups.home.example", "ports": {"starttls": 5222, "direct_tls": 5223}, "federates": false}`. With server-to-server XMPP (§14.10) `federates` is `true` and `ports` adds `server` (5269) and `server_direct_tls` (5270).

### 14.2 Accounts and sessions
- **SASL PLAIN** over TLS, checked against the account's password hash, and rate-limited by client address like `POST /auth/login`. `authcid` is the username, bare or as `user@domain`. Disabled accounts get `<account-disabled/>`. SCRAM is not offered: it would need SCRAM keys stored beside the argon2id hash.
- **Each resource is a device.** Binding a resource creates (or reuses) an HFCP device named `XMPP: <resource>`, which shows in `GET /me/devices`. Revoking it, disabling the account or setting a new password ends the XMPP session with `<not-authorized/>`. A new session for the same resource replaces the old one (`<conflict/>`).
- **Stream management** (XEP-0198 with resumption, `max` 300 s) and **client state indication** (XEP-0352) are offered, and **ping** (XEP-0199) is answered, so an app that keeps its own connection (F-Droid Conversations, like the HFCP Android app) stays cheap on battery. While a session waits to be resumed it keeps receiving, and on resume the server resends what wasn't acknowledged. A client sends XEP-0359 `origin-id` (or a stable `id`), so a resent message is the same `txn` and is stored once.

### 14.3 Addresses, roster and presence
- **JIDs ↔ addresses.** A user's JID is `<username>@<domain>`; resources are devices. A member of a federated conversation from another HFCP server, or a contact on another XMPP server (§14.10), appears by their qualified address.
- **Bridged addresses** (§3.2, §10.3) contain characters a JID's localpart can't: they are escaped with XEP-0106 (`\20` space, `\22` `"`, `\26` `&`, `\27` `'`, `\2f` `/`, `\3a` `:`, `\3c` `<`, `\3e` `>`, `\40` `@`, and `\5c` for a `\` that would start one of these). `matrix/bob:matrix.org` is `matrix\2fbob\3amatrix.org@<domain>`; a bridge's own user `*discord/alice` is `*discord\2falice@<domain>` (`*` needs no escaping). The server undoes the escaping in JIDs on its own domain, so either form names the same user. A bridged person of a component (§14.13) appears from their JID on the gateway instead.
- **Bridged people are reached through portals only.** A message from an XMPP app to a bridged person goes to the person's existing direct portal with them; with none, it is refused (`<not-allowed/>`, "open the chat from an HFCP app first"), because only a bridge opens portals (§10.5). Bridged people are never reachable from other servers (§6.11), over XMPP server-to-server either.
- **Roster** (`jabber:iq:roster`), derived and not stored: roster edits are accepted and change nothing.
  - **The household:** this server's people (not bots or bridged people), in the group `Household`, with `subscription="both"` and the display name.
  - **Others, without a group:** direct partners you really talk to (never a held, declined or refused request) and past direct partners whose accounts were disabled. Each has `subscription="both"` when it is an XMPP contact your contact rules let in (presence flows), else `"none"`.
  - Someone on another server joins it when you first exchange a message.
- **Presence** (§6.12) among the server's people. An XMPP session is one of its person's devices from its first available presence: no `<show>` (or `chat`) is in use, `away` and `xa` are idle, `dnd` is do not disturb, client state `inactive` (XEP-0352) is idle, and `<presence type="unavailable"/>` while connected hides that session (invisible, for it alone). XMPP apps here see every other person's combined presence (all their devices, HFCP apps included, and their chosen status) from the resource `hfcp`: `<presence from="bob@<domain>/hfcp">` with no `<show>` for online, `<show>away</show>` for idle, `<show>dnd</show>`, and `type="unavailable"` for offline or invisible. Probes are answered with it. A person's own XMPP sessions see each other's presence as sent. Bots, bridges' users and bridged people send none.
- **Presence to other XMPP servers** is the combined presence too, from the resource `hfcp`, under the rules of §6.12: to contacts who share a direct chat with the person and whom their contact rules let in (§6.10), over a lock of yellow or better, while the person's switch is on. Their probes are answered with it (a probe about someone whose status isn't shared with them gets no answer) and their subscription requests approved. An XMPP app's own presence isn't passed to them: no resource, priority, status text or time leaves. Presence from anyone else is dropped, as for an account that doesn't exist. Gateways (§14.13) get the owner's combined presence under the same rules: one with an amber or red lock gets none.
  - An iq request from outside to the full address of an app here is answered `<service-unavailable/>` unless the sender may see the person as present now, so a guessed resource can't tell who is around. Replies to the app's own requests, and rooms it joined, are unaffected.
- **vCards** (XEP-0054, `vcard-temp`): reading a user's vCard gives their display name (`FN`, `NICKNAME`). Setting your own is accepted and changes nothing: names are set in HFCP apps, and avatars aren't kept.

### 14.4 Direct conversations
- A `<message type="chat">` to `user@domain` goes to the direct conversation with that user, created on the first message.
- The server stamps every delivered message with `<stanza-id by="<your bare JID>" id="<message id>"/>` (XEP-0359). The message `id` attribute is the id the XMPP sender gave it (its `origin-id`, else `id`), or the message id for messages from HFCP apps. The server keeps the client's id beside the message (a `protocol_ids` mapping), so XMPP references by either id work.
- The client's id becomes the `txn` (`xmpp:<id>`), with the session's device.

| XMPP | HFCP |
|---|---|
| `<body>` | `msg.text` |
| `<body>` that is only one of the server's upload links, with or without OOB (XEP-0066) | `msg.file` with that file |
| Correction (XEP-0308) | Edit (`PATCH /messages/{id}`) |
| Retraction (XEP-0424, `urn:xmpp:message-retract:1` and the older fastening form) | Delete. The retraction's fallback body is not stored |
| Reactions (XEP-0444): the full set of your reactions | Reactions added and removed to match |
| Reply (XEP-0461) | `reply_to`; the quoted fallback text (XEP-0428) is dropped |
| `displayed` chat marker (XEP-0333) | Read marker up to that message |
| Chat states (XEP-0085): `composing` / others | Typing on / off (ephemeral) |

Going out, HFCP events become the same stanzas: `msg.new` a message (a file as its link in the body and an OOB element, extension and `hfcp.call` messages as their `fallback`), `msg.edited` a correction, `msg.deleted` a retraction (with a fallback body "This message was deleted."), `reaction.*` the reactor's full reaction set, and typing chat states. Read markers are not sent to XMPP apps.

### 14.5 Groups as rooms
- Each group is a multi-user chat room (XEP-0045) at `<conversation id>@groups.<domain>`: members-only, non-anonymous, persistent and hidden. Only current members can join (others get `<registration-required/>`) or send.
- Nicknames are display names, made unique within the room by adding the username. The server assigns them whatever nickname the client asks for (status `210`).
- Every member is shown as an occupant, owners with affiliation `owner`, with their real JID. Membership and title are changed in HFCP apps: room configuration and member changes from XMPP are `forbidden`. A `muc#admin` member-list query is answered.
- Group messages are `type="groupchat"` from `room/nick`, carrying `<stanza-id by="room">` (the message id). Your own messages are reflected to you with your id. References inside groups (reactions, retractions, replies) use the stanza-id. Private messages through a room are not supported (`not-acceptable`).
- **Bookmarks:** private XML storage (XEP-0049) with `storage:bookmarks` (XEP-0048) lists your groups with `autojoin="true"`. Stored bookmarks are accepted and ignored. When you are added to a group, connected sessions get a direct invitation (XEP-0249). MUC self-ping (XEP-0410) is answered.
- History on join is sent only when asked for with `maxstanzas` (at most 50). Clients use MAM instead.

### 14.6 Archive (MAM)
Message archive management (XEP-0313, `urn:xmpp:mam:2`) pages history with the visibility rules of §6.4. Your account's archive holds your direct conversations (filter `with` for one), and a room's archive holds its group. The archive supports `start`, `end`, RSM `max` (at most 100), `after` and `before` (an empty `before` gives the last page), and `before-id`/`after-id`. Result ids are message ids. Deleted messages are left out, and edited ones appear with their current text.

### 14.7 Carbons
Message carbons (XEP-0280): with carbons enabled, a message you send from another device appears as a `sent` carbon in your other XMPP sessions. That includes messages sent from an HFCP app, but not the session that sent it. Messages to you go to every session.

### 14.8 File upload
HTTP file upload (XEP-0363) is served by `upload.<domain>` over the server's HTTPS API. A slot is a random capability URL, `PUT` and `GET /v1/xmpp-upload/{slot}/{name}`. The `PUT` must arrive within 10 minutes, once, with the requested size, and it stores an ordinary content-addressed file owned by the uploader (§6.6). Files from HFCP apps reach XMPP apps as links of the same kind. Like every XMPP server's upload links, these links need no token: anyone given one can download the file until the file is garbage-collected. That is the usual XMPP trade-off, and it differs from HFCP's expiring signed URLs.

### 14.9 Push
- **Push (XEP-0357)** is offered only with server-to-server XMPP (§14.10), when `urn:xmpp:push:0` appears on the account's disco#info. `enable` registers an app server JID and node for the session's device. While that device has no live connection, each new message from someone else makes the server publish a notification to the app server over server-to-server XMPP, with the app's `publish-options` form (its secret) attached.
- **The notification carries only a count** (`urn:xmpp:push:summary`, `message-count`): no sender and no text. The app wakes and fetches over its own connection.
- **Vendor relays are refused.** `enable` to an app server on a refused host (§5.4) gets `<not-allowed/>`. The push list names the XMPP app servers that relay to Google's FCM or Apple's APNs (`p2.siacs.eu`, used by Conversations' Play Store build; `push.monal-im.org`; `push.tigase.im`; `push.chatsecure.org`) and the hosted UnifiedPush rewrite proxy `up.conversations.im`. Self-hosted app servers pass: Prosody's `mod_unified_push`, or the "up" rewrite proxy run by the household, with Conversations acting as a UnifiedPush distributor. Without server-to-server XMPP, `enable` to any other app server gets `<feature-not-implemented/>`.
- `disable` removes a registration (one node, or all of them for that app server). Revoking the device removes its registrations.
- The F-Droid build of Conversations uses no Google push: it keeps its own connection, which stream management, CSI and ping keep cheap.

### 14.10 Server to server
With open federation (the reference server: `HOMEWREN_FEDERATION=open` or `both`, §12.1) the server talks to other XMPP servers (RFC 6120), so its users reach contacts and rooms on jabber.org, Prosody, ejabberd and the like, and those contacts reach them.
- **Encrypted, authenticated, refused.** Every stream is TLS 1.2 or later: STARTTLS on 5269, which the server marks `<required/>`, or direct TLS (XEP-0368, ALPN `xmpp-server`) on 5270. Before any stanza the peer proves its domain, with **SASL EXTERNAL** if its certificate is valid for the domain under public CAs, else with **dialback** (XEP-0220). Dialback only ever runs inside TLS, and the server it asks to confirm a key must itself present a valid certificate for the domain (the XEP-0344 considerations). Every peer domain, and every host its SRV records name, goes through the third-party list (§5.4): refused ones are refused (`<not-allowed/>` to the sender, `<policy-violation/>` to incoming streams) and warned ones are logged. Like open-tier HFCP peers (§12.1), the server never dials a peer at a loopback, private or other non-public address.
- **Where peers are.** `_xmpps-server._tcp` and `_xmpp-server._tcp` SRV records, else the domain on 5269. The household publishes its own records for `<domain>` and `groups.<domain>`, and its certificate must cover both.
- **Contacts on other servers are remote people** (§12.8) with `network: "xmpp"` and `trust: "open"`. A chat with one is an ordinary direct conversation with federation `on` and `federation_peers: any`, made on the first message either way. An HFCP app chooses the protocol (§6.10 lookup) and names an XMPP contact `xmpp:user@domain` (§3.2). A plain address means HFCP: the server first looks for an HFCP server at the domain (§12.1), and treats the address as an XMPP contact only when the domain clearly runs none (its discovery document is missing or has no federation key). A domain whose HFCP server can't be reached right now gets the error, never an XMPP stand-in. `hfcp:` never falls back.
- **HFCP first, always.** A paired HFCP server's domain (§12.2) is reached only over HFCP federation with its pinned key. A server MUST NOT accept stanzas over XMPP for anyone at that domain, even an address it hasn't seen before, because an XMPP stream that authenticates as the domain proves less than the pairing did. On any other domain the HFCP and XMPP identities of an address are separate people; an XMPP app, which can't choose, reaches the HFCP one when it is known. HFCP apps see it like any other. Its `tier` is `external` and its lock `platform` ("Another network", §5.4). Its `features` are what XMPP carries: edits, reactions, replies, read markers and files. A retraction there is only a request, so `delete` is not among them.
- **Messages between servers use §14.4's mapping in both directions**, with the stanza ids of §14.4. The server only takes a contact's events off the feed once their server can be reached, so a message written while that server is down is delivered when it comes back. A first message to an unknown server that can't be reached fails at once with `<remote-server-not-found/>`.
- **Groups here.** An owner adds someone on another XMPP server to a group that is open to federation with `federation_peers: any` (§12.4), and that a household person owns (§6.11). They get a direct invitation (XEP-0249) and join the room from their own server like any MUC.
- **Rooms elsewhere.** An XMPP app here can join rooms on other servers and talk in them: the server passes their presence, messages and queries through. Those rooms are not HFCP conversations, so HFCP apps don't see them and the server keeps no copy. The app's presence in such a room is its own act: people there see it. While the person is `invisible`, the server takes its `<show>`, status and priority out.
- **Blocking** (XEP-0191, advertised on the server's disco#info with server-to-server on). Anyone on any XMPP server can write to the household, so each user can block a person (bare JID) or a whole server (domain). Stanzas from them are refused with `<service-unavailable/>` (presence is dropped) and never stored, and messages to them fail with `<not-acceptable/>` and `<blocked xmlns="urn:xmpp:blocking:errors"/>`. People on this server can't be blocked this way (`<not-allowed/>`): they are household members.
- **Strangers and reach** (§6.10). A message from someone the recipient's contact rules don't let in is held as a request, or refused. A refused message, one to an account outside its reach, and one to an account that doesn't exist all get the same `<service-unavailable/>`; presence to them is dropped, and iq (vCard, ping) gets `<service-unavailable/>`. A held request answers nothing. Bridged people, bots and bridges' users are accounts that don't exist (§6.11). Accounts below `open` reach send nothing over server-to-server XMPP (`<not-allowed/>`). Replies to what a person's own XMPP app sent (a room elsewhere, a query) are not first contact.
- Typing, chat states and presence (the combined one, §6.12, §14.3) cross between servers. So do calls (§14.14).

### 14.11 Not supported (yet)
- **End-to-end encryption (OMEMO, OpenPGP).** HFCP is plaintext at the server by design (TLS to the server). The server advertises no PEP, so apps publish no OMEMO device lists and send plain messages. A message carrying OMEMO, OpenPGP for XMPP or legacy PGP is refused with a `not-acceptable` error and a readable explanation. It is never stored as text. The same holds for messages from other servers.
- PEP and its users (XEP-0163, avatars XEP-0084, bookmarks 2 XEP-0402), blocking people on this server, delivery receipts (XEP-0184), in-band registration, SCRAM, MUC private messages, outgoing chat markers, stream management between servers, and bidirectional server streams (XEP-0288).

### 14.12 XMPP Compliance Suites
Status against XEP-0479 (XMPP Compliance Suites), Core, IM and Mobile at the Advanced Server level, for clients and between servers.

| XEP / RFC | Suite and level | Status |
|---|---|---|
| RFC 6120 core: client streams, STARTTLS, SASL, bind | Core | Done |
| RFC 6120 core: server-to-server, SASL EXTERNAL | Core | Done (§14.10) |
| RFC 7622 addresses | Core | Done (localparts are HFCP usernames) |
| RFC 7590 TLS | Core | Done (TLS 1.3 for clients, 1.2 or later between servers) |
| XEP-0030 Service Discovery | Core | Done |
| XEP-0115 Entity Capabilities | Core | Passed through in presence; people's combined presence carries the server's while calls are on (§14.14) |
| XEP-0114 Component Protocol | Core | Done: components are bridges (§14.13); off by default, loopback or LAN only |
| XEP-0163 PEP | Core (Advanced) | Deferred (no PEP, so no OMEMO device lists) |
| XEP-0220 Server Dialback (with XEP-0344) | Core | Done, inside TLS only |
| XEP-0368 SRV for XMPP over TLS (direct TLS) | Core | Done, for clients and servers |
| XEP-0288 Bidirectional server-to-server | Core (Advanced) | Deferred (one stream each way) |
| RFC 6121 IM (roster, presence, messages) | IM | Done; the roster is derived (§14.3) |
| XEP-0045 Multi-User Chat | IM | Done: HFCP groups as rooms; rooms elsewhere joined by pass-through (§14.10) |
| XEP-0249 Direct MUC Invitations | IM | Done (sent when you are added to a group) |
| XEP-0048 / XEP-0049 Bookmarks in private storage | IM | Done (derived from your groups) |
| XEP-0402 / XEP-0223 PEP bookmarks and private storage | IM | Deferred (needs PEP) |
| XEP-0054 vcard-temp | IM | Done: display names, read-only |
| XEP-0153 / XEP-0084 / XEP-0398 avatars | IM | Deferred |
| XEP-0191 Blocking | IM | Done for people and servers elsewhere (§14.10) |
| XEP-0280 Message Carbons | IM | Done |
| XEP-0313 Message Archive Management | IM (Advanced) | Done (user and room archives) |
| XEP-0359 Unique and Stable Stanza IDs | IM (Advanced) | Done |
| XEP-0363 HTTP File Upload | IM (Advanced) | Done |
| XEP-0410 MUC Self-Ping | IM (Advanced) | Done |
| XEP-0421 Occupant identifiers | IM (Advanced) | Deferred (rooms are non-anonymous; real JIDs are shown) |
| XEP-0157 Contact addresses | IM | Deferred |
| XEP-0198 Stream Management | Mobile | Done for clients, with resumption; not between servers |
| XEP-0352 Client State Indication | Mobile | Done (chat states and typing are held back while inactive; inactive is idle in presence, §6.12) |
| XEP-0357 Push Notifications | Mobile (Advanced) | Done with server-to-server XMPP, to app servers that pass the third-party list; count only (§14.9) |
| XEP-0199 Ping | (keep-alive) | Done |
| XEP-0308, XEP-0424, XEP-0444, XEP-0461, XEP-0333, XEP-0085, XEP-0066, XEP-0428 | (outside the suites) | Done as mapped in §14.4 |
| XEP-0166, 0167, 0176, 0320, 0338, 0353 Jingle calls | Calls | Done, for apps signed in here and contacts on other servers (§14.14) |
| XEP-0215 External Service Discovery | Calls | Done: the server's own media port, for address lookups only |

This table was compiled from XEP-0479's 2023 suites without network access. Check it against the latest revision.

### 14.13 Components (XEP-0114) are bridges
An XMPP gateway (Slidge's slidgram for Telegram, slidgnal for Signal, matteridge for Mattermost) connects as a component. To this server it is a bridge (§10) like any other, with one owner, a network, declared `reaches` and `features`, and a lock; its contacts are bridged users, never XMPP contacts.

- **Off by default.** The component port is closed unless the operator sets it. It listens on, and accepts connections from, the loopback only; a private (LAN) address only when the operator opts in (the reference server: `HOMEWREN_XMPP_COMPONENT_LAN=on`), and any address only with a further override. XEP-0114 streams are not encrypted, so the gateway belongs on the same machine.
- **Set up first.** Its owner creates the component as their bridge (`POST /me/bridges`, or an admin for them with `POST /admin/bridges`) with `"transport": "xmpp-component"` and its `domain` (§10.1); a gateway to a refused host waits for an admin's approval like any bridge. Only a registered, enabled component's domain is accepted (`<host-unknown/>` otherwise), and no server-to-server peer may claim a subdomain of the XMPP domain.
- **Handshake.** The server sends a fresh stream `id`; the component answers `<handshake/>` with the lowercase hex SHA-1 of `id` followed by the secret, as XEP-0114 requires. The server compares it in constant time and answers `<handshake/>`, or `<not-authorized/>`. Failed attempts are rate-limited. The server can't keep only a hash of the secret, because it must compute that digest: the reference server derives each secret from a key file outside the database and stores only a nonce and a hash, so a database copy alone can't connect.
- **One connection.** A new connection for a domain replaces the live one (`<conflict/>`). A new secret, pausing or deleting the bridge ends it. While no gateway is connected, household members' messages wait on the bridge's feed and are sent once it is back.
- **Who it may speak for.** Every stanza from the component is from its own domain. It may address the server (service discovery, ping), the upload service (§14.8; its files belong to the bridge's user), and the household's people, nothing else (`<not-allowed/>`). The server advertises XEP-0356 permission to send messages as people (`message`, `outgoing`) and nothing more: the roster is derived, and there is no PEP.
- **Its owner only.** A gateway works for its owner, and only while their reach is `open` (§10.1): nothing reaches anyone else from it, and nothing goes from anyone else to it. For anyone else, and for the owner below `open` reach, the gateway gets the same `<service-unavailable/>` (with no text) as for an account that doesn't exist, for its own stanzas and for privileged ones it claims are someone's (§6.10): it can't tell who is there. Service discovery of the gateway is allowed, so apps can show it; an iq result or error from the gateway reaches the owner's app only when that app asked it that iq. Pausing or deleting the bridge, or the owner's reach dropping below `open`, stops it at once: nothing more is relayed (new messages in its portals get `msg.status` `failed`), the gateway gets the owner's `unavailable` presence, the server leaves the rooms it joined for them, and their presence no longer goes to it. A gateway whose lock is amber or red never gets their presence at all (§6.12). Bridge networks let strangers in by default (§6.10), and the owner's own contact rules apply, to messages, subscriptions (accepted only for a contact the rules let in) and invitations.
- **Opening a chat.** `bridge.open` (§10.5) for a component opens the direct portal between the owner and the gateway contact whose JID localpart is the target (XEP-0106 escaped), such as `telegram/+15550100` for `+15550100@telegram.home.example`. The server answers for the gateway: it doesn't ask it whether the contact exists, so a wrong one shows as failed messages.
- **Invitations.** A gateway's invitation to a room (XEP-0249, or XEP-0045 mediated) is a portal answering an invitation (`invited_by`, §10.4): the inviting contact (or, when only the gateway or the room sent it, a stranger on the network) is judged by the person's contact rules. Allowed, the server joins; `requests`, the group portal waits in the person's Requests and the server joins the room only once they accept; `refuse`, nothing is made. A room's messages alone never make a portal: only a room the server joined for the person, from an invitation, the gateway's list of the person's rooms, or the person's own XMPP app.
- **External links (§6.11).** A gateway relays only for the household: once a portal has no local owner, nothing more goes between it and the network, either way.
- **Mapping.** A contact `+15550100@telegram.home.example` is the bridged user `telegram/+15550100` (`<net>/<JID localpart>`, or a readable part and a hash when the localpart doesn't fit §10.3; its remote id is the JID's localpart; a participant with no JID of its own is `room/nick`), shown to XMPP apps from the contact's gateway JID. A chat is a direct portal of the owner's per contact; a room on the gateway is a group portal per room. The server is the person's MUC client: it joins the room as `<person>@<domain>/homewren-gateway`, and the person's apps see an HFCP group (an XMPP app that tries to join the gateway's room directly is told so and invited to the HFCP group). Participants join the portal when they first speak.

| XMPP | HFCP |
|---|---|
| `<message type="chat">` from a contact | a message by the bridged user in the direct portal; `txn` and `origin.remote_id` from the stanza `id`; `<delay/>` gives the sent time |
| `<message type="groupchat">` from a room | a message in the group portal; the room's `<stanza-id/>` is the remote id |
| the room reflecting the server's own message | the household message's remote id (`msg.status` `sent`), so later references resolve |
| XEP-0356 privileged message from a person | the person's message, sent from the network's own app; not echoed back |
| XEP-0308 correction, XEP-0424 retraction, XEP-0444 reactions, XEP-0461 reply | edit, delete, reactions, `reply_to`, both ways, by remote id |
| XEP-0333 `displayed` | a person's read marker goes out on the newest bridged message they read |
| XEP-0184 receipt, error stanza on a relayed message | `msg.status` `sent` or `failed` |
| XEP-0363 upload to this server, XEP-0066 link | a file (§14.8); links to refused hosts (§5.4) are removed with a note |
| XEP-0085 chat states | typing in, and passed through from people's XMPP apps |
| presence, `subscribe` | passed to the owner's XMPP apps; a subscription is accepted both ways when the owner's contact rules let the contact in; the owner's combined presence goes to their gateways while their reach is `open` and the gateway's lock is yellow or better (§6.12) |
| the gateway's own messages and commands (XEP-0077, XEP-0050) | passed between the gateway and the person's XMPP apps, not stored |

- **Portal rules.** Everything the gateway sends goes through the bridge's portal rules (§10.4, §10.6): the bridge's device, `txn` and origin, its rate limit (the server reads more slowly rather than dropping), and its `features` (what it doesn't carry is dropped both ways). Only the owner's actions go out: another member's message gets `msg.status` `failed`, because the account is theirs (a component doesn't relay the household, `relays_household: false`).
- **The lock** (§10.7) comes from `reaches`, as for any bridge: a gateway to Signal (`signal.org`, end-to-end encrypted platform) is `middleman`, and apps say the messages are encrypted to the home server, never end to end; one to Telegram (`telegram.org`) is `compromised`.
- **Registration with the gateway.** The owner registers from their own XMPP app as usual (in-band registration or the gateway's ad-hoc commands, a chat with the gateway's JID): the server passes it through. People who use only HFCP apps can't do that yet; a later version may mirror the gateway's chat into the conversation with the bridge's own user, `*<net>/<owner>`.

### 14.14 Calls with XMPP apps
An XMPP app signed in here can call, and be called by, the server's other people, whichever app they use. So can contacts on other XMPP servers (§14.10). The app's call is an ordinary call (§6.9): it rings the other person's HFCP and XMPP apps, it is logged, and the same rules decide who may call whom. Direct conversations only.

- **The other end is the server.** To the app, every call is with `<them>@<domain>/hfcp`, the resource their presence comes from (§14.3). Its disco#info lists Jingle, RTP audio and video, ICE-UDP, DTLS and message initiation, and their presence carries the matching capabilities (XEP-0115), since apps offer calls only to a contact whose capabilities they could look up. So does the presence contacts on other servers may see. Sound and picture go to the server's media port, never to the other person's device, and the server decrypts them as it does every call's (§6.9).
- **Ringing** is Jingle Message Initiation (XEP-0353). An app's `<propose/>` starts the call. The server answers `<ringing/>`, then `<proceed/>` when somebody answers or `<reject/>` when they decline or nobody does. For a call to the person, each of their XMPP apps gets a `<propose/>` whose id is the call's, written as a UUID. When one of their apps answers or declines, the others get that as a carbon (XEP-0280). An app without carbons gets a `<retract/>`. A session-initiate without a `<propose/>` rings too, and is accepted when somebody answers.
- **The session** is Jingle (XEP-0166, 0167, 0176, 0320, 0338): one Opus content, and one VP8 content for a video call. A session without a DTLS fingerprint is refused. The media ports are the ones of §6.9, but the server runs full ICE here, because these apps have no way to say or learn that a peer is ICE-lite.
- **Without BUNDLE**, audio and video have a transport each. The server follows what a calling app offers. For an app it calls, it goes by the app's entity capabilities (Dino).
- **The other person's screen** takes the place of their camera, since these apps show one picture.
- **Nobody is left alone.** When the other person hangs up, the app's session ends. When they drop off without hanging up, they have 6 seconds to come back. When 40 seconds after the answer the two aren't both connected, the call ends with `connectivity-error`.
- **Where an app can be.** The server takes an app's UDP candidates at any unicast address, private ones too, except loopback, link-local and broadcast ones. Names (mDNS) are not looked up.
- **Addresses.** The server lists itself as a STUN service (XEP-0215), and its media port answers plain binding requests, and nothing else of STUN or TURN. HFCP apps never ask. Some XMPP apps ask their maker's server when the user's own names none, which would tell that server of every call. Dino still does so when every address of the server is private, because it ignores private addresses. Its user can only avoid that by using another app.
- **Contacts on other XMPP servers**, while server-to-server XMPP and calls are on. To them, the household person is again `<username>@<domain>/hfcp`, and the call goes through the household's server, which their app reaches directly. Nothing passes through their server but the signalling.
  - Direct conversations with them list `calls` among their features (§2.1). Any call an app here starts to a contact, or that is started in an HFCP app, is one call in that conversation: HFCP and XMPP apps here see it, and it is logged. Stanzas about calls are never passed on between an app here and one elsewhere, whichever resource they name, except in rooms elsewhere: the two would talk directly and tell each other where they are.
  - When both call each other at once, the lower id wins (XEP-0353 §4.1).
  - Only a contact whose messages would be let in at once can ring (§6.10). A call from a stranger, a blocked contact or to an account that doesn't exist all get the same `<service-unavailable/>`, and nothing is stored. Calling needs open reach.
  - The server neither tells such an app its private addresses nor sends anything to a private address the app names. So one end must be reachable from the internet: usually this server, with a public address in its media addresses and 7882/udp forwarded.
  - The first of the contact's apps to answer is the one in the call. Stanzas from their other apps about it are ignored.
  - Their `/hfcp` disco#info is answered only while a call with them is on, or if they may see the person's presence (§6.12).
- **Not carried in v0.1:** group calls, calls through a bridge or with someone on another HFCP server (these ring in HFCP apps only, and an app's `<propose/>` to one is rejected), ICE restart (an app that changes networks has to call again), adding a picture to a voice call (`content-reject`), and recording: these apps can't show that a call is recorded, so a call with one isn't (§6.9, `unsupported`).

## Appendix: changes from the first draft
- Search (§7, 25 December 2026): filters, other spellings and scripts (`similar`), `matches` with what to highlight, and pages; a server can write down voicemails (§6.9, `transcript`, `msg.transcript`).
- Review of 24 December 2026: limits on `fallback` and on links and mentions (§6.5); a group always has an owner (§6.4); bridged people don't count towards the group size (§6.1); disabling a person stops their bots (§11); pairing never replaces a key, and names come only from a person's own server (§12).
- Status outside the server (§6.12, 21 December 2026): over a yellow lock or better, to people with an accepted chat, with a per-person switch (`/me/status-sharing`); `POST /fed/presence` (§12.10) and the feature `presence` between servers; `GET /bridge/owner/presence` (§10.3); XMPP contacts elsewhere and gateways get the combined presence instead of an app's own (§14.3, §14.13). Before, presence never left the server.
- Presence (§6.12): online, idle, do not disturb, invisible and offline among the people on one server, Discord's model; a stored status with an expiry; `mobile` when only phones are in use; a `presence` WebSocket op and ephemeral `presence` and `presence.snapshot` events; `GET /presence`, `GET` and `PUT /me/status`; quiet pushes in do not disturb; XMPP apps as devices and the combined presence from the resource `hfcp`; bridges' `connected`. `GET /users` and `GET /admin/users` no longer list bridges' own users or bridged people.
- The Federation profile (§12), replacing the outline: two tiers (paired servers with pinned keys and a comparison code; open servers known by their domain's published key), Ed25519-signed requests and responses over TLS, one host per conversation with replicas elsewhere, a pull feed (`/fed/events`) with a saved cursor, forwarded writes with idempotency ids, files uploaded to and fetched from the host, `federation_peers` per conversation, and the errors `federation.unpaired`, `federation.peer_not_allowed` and `federation.unavailable`. Versions and features (§2.1): `version` and `features` in discovery, and per-conversation `features` as what every party supports. Conversation `tier` and `security`, and the five lock levels (`local`, `secure`, `platform`, `middleman`, `compromised`, §5.4). "Later profiles" is now §13.
- The XMPP profile (§14): XMPP apps as clients of the same core (JIDs map to addresses, groups to members-only rooms, MAM to history, carbons and uploads); TLS required; no OMEMO; server-to-server XMPP with open federation (SASL EXTERNAL or dialback inside TLS, contacts as remote people with `network: "xmpp"`, conversations `external`); XEP-0357 push to self-hosted app servers only, count-only, with the vendor relays (`p2.siacs.eu` and others) on the push list; a compliance table against XEP-0479.
- The Bridges (§10) and Bots (§11) profiles, written so anyone can build one: both reuse the client API and event feed, connect in rather than being called, and read only what they're part of. Bridges (originally admin-registered, owning an address prefix, and acting for people who allowed them; now one owner each, §10.9) act as their users, and keep remote IDs on the server (lookups, `txn` from remote IDs, backfill, delivery status). Bots have owners, commands, buttons, private answers and webhooks, and read only mentions unless they declare more. User `kind`, conversation `bridges`, the per-conversation lock, and `retry_after` on `rate_limited`. With the reference implementation: bridges declare the `features` they carry; `GET /bridge` and `PATCH /bridge`; a bridge's feed includes its portals from creation; exact responses for the `/bridge` endpoints, grants and backfill; which endpoints a bridge can use acting as a person; federated bridges name each remote server as a party.
- Third parties (§5.4): a shared list (`third-party-hosts.json`) with `refuse` categories, enforced like plaintext with `transport.third_party`, and `warn` categories (operator-chosen cloud, hosting, tunnels and proxies) shown to people via discovery `warnings`; `GET /blocked-hosts` and admin additions. Calls route all media through the server itself, with no STUN or TURN (§6.9).
- Principle 10, a secure channel and not a wiretap (§1): no third party inside the protocol. The Push profile goes only to the operator's own distributor (`push.hosts`), never to vendor push services, so browsers no longer use Web Push. Clients pass no ICE servers at all (§6.9).
- The server domain is optional; bare usernames mean local users; conversation IDs never carry a domain (§3).
- Federation is a per-conversation state, `off` by default and one way, with `locked` to go local only again (§6.3).
- `seq` order is guaranteed (§8), and message events carry current state, so deleted and edited text doesn't survive in the log.
- `GET /sync` gives new devices a starting point.
- Deleting purges revisions; ephemeral messages can't carry files and reach WebSocket clients only.
- Signed media URLs, shared ownership of identical uploads, and garbage collection of unreferenced files.
- Group limit 50 by default; reaction keys up to 64 bytes; substring search; new error codes `conflict.username`, `federation.no_domain` and `internal`.
- Servers and clients are separate: servers are API-only and support CORS; clients find a server from the address the user types (§4, §5.2).
- The Calls profile (§6.9). Version 2: the server is the media server (in the reference server, an SFU in the same binary), media is negotiated on the HFCP WebSocket (`call.*` frames), and presence comes from the media connections; version 1's media-server tokens (LiveKit) are withdrawn.
- Calls in practice: media tokens per device with `addr` and `user` participant attributes, `declined` on the Call, calls in progress in `GET /sync`, `GET …/call` answers `null` when there's none, the `hfcp.call` log message (no `body`, read for those who took part, searchable by `fallback`), per-call push topics, the `k_` id prefix and `schemas/call.schema.json`. A wrong current password is `403`, so `401` always means a bad token.
- Phase 0.5: the Push and Admin profiles (§6.7, §6.8), account self-service (§5.3), thumbnails and EXIF orientation (§6.6), `avatar_url`, and `push` in discovery. Login through an identity provider (OpenID Connect, e.g. Nilaya) is deferred.
- Revoked sessions are signalled by WebSocket close 1008 and 401, not a `session.revoked` event (§5.3).
- Client conveniences: `txn` on your own messages, `GET /messages/{id}`, the new member in `member.added`, and `registration` in discovery.
- Encryption is required: TLS at the server, or at a trusted reverse proxy that says so; plain HTTP only in an explicit test mode (§5.1).
- History is a per-conversation setting: `joined` (default, members see messages from when they joined) or `shared` (members see the whole conversation).

## Appendix: Sealed transport through decrypting proxies (Draft, not implemented)
**Status: draft, not implemented.** Nothing here is part of v0.1, and no client or server may rely on it yet. The reference server has a standalone prototype of the cryptography (`internal/sealed`) that nothing calls.

**Why.** A proxy that terminates TLS in front of the server (Cloudflare's proxy or Tunnel, ngrok HTTP) can read every message, so §5.4 shows it red. The sealed transport adds a second layer, from the app to its own server, inside TLS. The proxy then carries only ciphertext. It still sees metadata, so a sealed connection through it is amber, not green.

**What it protects, and what it can't.**
- **Protected:** message bodies and everything else in the API (requests, responses and events, including which endpoint is called), the password at sign-in, bearer tokens, and files.
- **Not protected:** IP addresses, when and how often a device connects, how long it stays connected, frame sizes (blunted by padding, not hidden), file sizes, the server's name, and the fact that HFCP is in use. The proxy can also block or delay traffic.
- **Calls.** Their signalling is part of the API (the WebSocket), so it would be sealed like everything else, which keeps a decrypting proxy from rewriting the DTLS fingerprints in the SDP. Media goes straight to the server's media ports, not through the proxy. Until this is implemented, calls through a decrypting proxy stay red.
- **A web client loaded through the decrypting proxy gets no protection**, because the proxy serves its code. Only a native app, or a web client served from somewhere else, benefits.

**Keys.**
- **Identity.** The server's identity is its long-term Ed25519 key (the federation key, §12.2), the same key that signs `GET /tls-binding` (§5.4).
- **Sealing key.** The server holds a separate X25519 sealing key in a certificate `{key: "x25519:…", not_before, not_after, sig}`. `sig` is the identity key's Ed25519 signature over `HFCP-SEAL-KEY-v1`, the key and the two times, one per line. The server rotates the sealing key (for example monthly) and overlaps old and new keys by a day. Devices never re-pair for a rotation.
- **Pinning.** A device pins the identity key in one of three ways:
  1. **A QR code on the admin's screen** (and on each person's own account screen on a device already signed in): `hfcppair1:` plus base64url JSON `{url, key, name}`. This is preferred.
  2. **Comparing a fingerprint** that the app shows with the one on the admin screen. The format is the same as the federation fingerprint, groups of four hex digits.
  3. **First use.** If the first contact already went through the decrypting proxy, a first-use pin may be the proxy's own key. A first-use pin therefore never makes the lock amber. The lock says "Sealed, key not verified" and stays red.
- **Downgrade protection.** A device that holds a verified pin and has seen sealing offered keeps using it. If the offer later disappears from discovery, the lock goes red ("sealing refused") and does not fall back silently.

**Channel.**
- **Offer.** Discovery adds `"sealed": {"url": "wss://…/v1/sealed", "suite": "Noise_NK_25519_AESGCM_SHA256", "cert": {…}}`. The proxy may rewrite this; the certificate is what the device trusts.
- **Handshake.** The device opens a WebSocket to `url`, with no token and binary frames only. It runs Noise NK (Noise Protocol Framework, revision 34) against the certified sealing key.
  - The prologue is `HFCP-SEALED-v1`, a newline, then the server's host name in lowercase.
  - Frame 1 is `-> e, es`, with an empty payload or a routing hint only: it is replayable and not forward secret.
  - Frame 2 is `<- e, ee`. Its payload carries the certificate's `not_after` and the server's limits.
  - One round trip gives keys in each direction with forward secrecy. Only the holder of the sealing key can complete the handshake.
- **Transport.**
  - Every later frame is one Noise transport message, at most 65,535 bytes.
  - The plaintext is a 4-byte length, the content, and zero padding up to the next size bucket: 256 bytes, then powers of two.
  - The content is JSON:
    - `{"id", "op": "http", "method", "path", "headers", "body"}` runs any existing API request and returns `{"id", "status", "headers", "body"}`. The device's bearer token travels here, never outside.
    - `{"op": "events", …}` carries the existing WebSocket protocol (§8) unchanged.
    - `{"op": "ping"}` is sent every 25 s. Proxies close idle WebSockets after about 100 s.
  - A device that reconnects does a fresh handshake.
- **Files.**
  - A request inside the channel (`{"op": "blob.put" | "blob.get", "file"?}`) returns a single-use ticket (32 random bytes) and a one-time 32-byte key.
  - The device then sends `PUT` or `GET` to `/v1/sealed/blob/{ticket}` outside the channel. The body is the file sealed with STREAM: AES-256-GCM in 64 KiB segments, with nonce = 7 zero bytes, a 4-byte segment counter and a last-segment flag.
  - Tickets expire after 5 minutes. Responses carry `Cache-Control: no-store`. The paths have no file extension, so CDNs don't cache them. The content address (the file's hash) never appears outside the channel, so the proxy can't match known files.
  - The server decrypts on upload and stores the file content-addressed as today (§6.6).
- **Suite.** X25519, AES-GCM, SHA-256 and HKDF are available in WebCrypto in current browsers (X25519 from Chrome 133, Firefox 130 and Safari 17) and in Go's standard library. ChaCha20-Poly1305 is not in WebCrypto. Android has X25519 in the platform only from API 33. Because NK uses only ephemeral keys on the device, a small bundled X25519 serves older phones; a timing leak would expose a key used once.

**How the lock reports it (§5.4).**
- **Amber "Through Cloudflare · messages sealed"** requires all of: the sealed channel is up, the sealing certificate is signed by a verified pin, and the app itself was not loaded through the decrypting proxy. The sheet says the provider can see who connects and when, not what's said.
- **Red "Not secure · Cloudflare"** applies in every other case. That includes sealed with a first-use key ("Sealed, key not verified"), and a web client served through the proxy ("Cloudflare serves this app's code").
- Sealing never makes a lock green, because the provider is still in the path.

**Server rules (proposed).**
- When the server detects a decrypting proxy (§5.4), it SHOULD refuse unsealed `POST /auth/login`, and MAY refuse all unsealed API requests except discovery, `GET /tls-binding`, `GET /blocked-hosts` and the sealed endpoints, with a new error `transport.unsealed`.
- The operator chooses `HOMEWREN_SEALED=off|offer|required`.

**Alternatives considered.**
- **Oblivious HTTP (RFC 9458, HPKE):** per-request only, with no streaming and no forward secrecy. Chunked OHTTP is not an RFC yet and is still not full duplex.
- **OSCORE and EDHOC (RFC 8613, RFC 9528):** CoAP and CBOR/COSE, with no browser libraries.
- **MLS as a two-party channel:** only an individual draft, and heavy.
- **TLS or WireGuard inside the WebSocket:** large stacks in the browser.
- **Precedents for Noise inside TLS:** Signal's contact discovery (Noise NK over a WebSocket, inside TLS that its front end terminates) and WhatsApp's transport (Noise Pipes).
