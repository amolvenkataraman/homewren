# Project brief

## One paragraph
A chat server for a household that's as easy to host as a website: one HTTPS port, one hostname, and no federation needed to start. Your own server is the single source of truth for every message, and phones and laptops are thin windows onto it. Federation is optional and paired: each outside server must be approved, and each account gets its own reach (parental controls). The server also speaks XMPP and Matrix, and through bridges it reaches the big messengers, so one app can talk to everyone while every message lands in your own archive.

It's two things:
1. **An open protocol, HFCP** (Household Federated Communication Protocol), defined in its own repository. Anyone can implement it, including other servers (an XMPP server, Matrix server, Mattermost or Rocket.Chat could add it as a client API).
2. **Homewren**, its reference server and apps (AGPL-3.0, with a commercial licence available). The server implements HFCP and also XMPP, Matrix and bridges.

## Why
- **Discord:** messages sit readable on someone else's servers.
- **WhatsApp:** the phone is the source of truth; backup and multi-device are afterthoughts.
- **Matrix:** zero-trust design that copies every room to every server in it. Heavy for a family. Federation is on by default.
- **XMPP:** the best of the bunch, but old, uneven across apps, and a pile of ports and DNS records (Snikket needs about 9 ports plus a UDP range).
- The open protocols are hard to host **because they treat federation as mandatory**. Make federation optional and what's left is an ordinary web app.

## Trust model (the opinionated part)
- **Chats should be end-to-end encrypted. The disagreement is where the end is.** Here, the end is where your ownership ends, not where the device type changes. A server in your house runs code you can audit on hardware you can touch. It's your device, and more trustworthy than a phone, which can be lost, stolen, searched or dropped in a lake.
- Analogy: on a 1,000 km trip where the last 500 km are a war zone, you take a Humvee for those 500 and something fast for the open road. Traffic between devices you don't own is the war zone. Between your server and your phone, over post-quantum TLS, it's open road.
- **Consequences:**
  - The server decrypts, stores, indexes and archives everything. Phones cache little and can be wiped remotely.
  - Transport is TLS with hybrid post-quantum key exchange (X25519MLKEM768, the default in Go 1.24+).
  - When talking to encrypted networks (Matrix, OMEMO, Autocrypt), the server is a real device on the user's behalf: it holds the keys and stores plaintext.
  - Optional end-to-end encrypted chats are a future feature, not the default.
  - The server admin can read everything. That is the household model, by design.
- **Where the model stops:** messages to plaintext networks land readable on their servers (show that in the UI), and a compromised running server exposes everything (keep the exposed surface small).

## Families and parental controls
- Federation is not all-or-nothing. Every outside server must be **paired** (Nilaya Link / Kith pairing), and **every account has its own reach**.
- A trust ladder for children (example ages): about 9, parents, grandparents, aunts, uncles and approved cousins → about 11, plus approved friends → about 13, any paired server → about 15, open federation with a requests inbox → adult, full account.
- Policy is enforced on the server for every protocol at once, so a modified client can't get around it.
- **Reach** (who they can talk to) is separate from **reading** (what parents see). Reach is built: children's accounts with four stages, guardians' approvals, quiet hours, a setting for calls and a trusted adult whom ordinary controls don't silence, and whose removal the child is always told of (spec §6.13). Parents are shown no messages; the admin can read everything, as for everyone. A channel the admin can't read either (a kids' helpline) would need the optional end-to-end encrypted chats.
- Prior art: Snikket's "limited" accounts block sending to other servers but still receive from them.

## Decisions already made
- **Language:** Go core, single static binary. Plugins and bridges run as separate processes over the bridge API, in any language. The relay-phone app is Kotlin.
- **Storage:** Postgres. One queryable messages table plus side tables, partitioned by month later. Backups are the admin's job (it's Postgres); Nilaya will ship its own backup suite.
- **Federation:** one host server per conversation holds the truth and numbers the messages. No event graph or consensus. A light availability story ("host handoff") is a later idea.
- **Order of work:** usable as a family app first. Core server and PWA, push, then our own Android app; then federation between HFCP servers and XMPP; then the WhatsApp bridge, lines and calls. Matrix as a full homeserver comes last. See `04-ROADMAP.md`.
- **History is a per-conversation setting:** `joined` (default; members read from when they joined) or `shared` (members read the whole conversation).
- **Domains are optional; federation is per conversation.** Without a domain the server is fully local and usernames are bare (`alice`). A domain is the server's identity for federation, verified at pairing, and need not route to it: server-to-server traffic can run over a VPN. Each conversation starts local only (`off`); an owner can open it (`on`), which qualifies every address in it with the domain and can't be undone, and later `lock` it to local only again. See spec §3 and §6.3.
- **Where it runs:** on the same machine as Nilaya by default, with its own Postgres database (not shared tables), but nothing should depend on that.
- **Group size:** capped at 50 by default, set by the admin (`HOMEWREN_GROUP_LIMIT`), and lower is fine. Not for large communities: "a 200-person chat is public in practice; use Discord."
- **Disappearing messages:** a space saver, not a security feature. `persist: false` means delivered to online devices and never written to disk (so no attachments in v0.1).
- **Deleting a message purges it:** the text and all edit revisions are removed from the database. Deleted means gone, not hidden from members.
- **Calls:** go through the server first (SFU, so recording is possible). Peer-to-peer is a later option. Recording calls with loved ones is a deliberate feature.
- **Login:** password login in the prototype; Nilaya login (OIDC) later.
- **Ports:** HTTPS plus WebSocket only. Native XMPP apps need raw TLS (direct TLS on 443 with ALPN or 5222), which an HTTP-only reverse proxy can't carry. That's accepted. The one-port story is complete for native and Matrix clients.

## Non-goals
- Large communities, zero-trust deployments, high availability, peer-to-peer calls (at first), corporate compliance.

## Ecosystem context
- Part of **Nilaya** (the owner's self-hosted "super app", Python). Will use Nilaya login and Nilaya Link / Kith for server pairing and trust levels (Open / Known / Paired / Kin).
- Earlier Kith research had planned to manage chat only through allowlists. This project supersedes that for chat: Kith becomes this server's policy engine.

## Closest prior art (don't claim to be first at these)
- ejabberd has bridged XMPP and Matrix since 24.02 and joins Matrix rooms since 25.03 (unencrypted only).
- Rocket.Chat shipped built-in Matrix federation in June 2026 (needs MongoDB and a paid add-on to federate).
- Campfire (ONCE) proves a one-command single-domain chat server is possible (no federation, no other protocols).
- Beeper bridges everything into one inbox, but for one person and tied to a Beeper account.
- **No project combines a family server, bridges to everything, a server-side archive and per-account trust.**
