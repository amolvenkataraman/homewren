# How it all works

A tour of the whole system in one sitting. **Homewren** is the server and its apps, which people see as "Chat". **HFCP** is the protocol they speak, and other servers and apps can speak it too. The exact rules are in [`spec/PROTOCOL-v0.1.md`](../spec/PROTOCOL-v0.1.md); settings and tables are in [`03-ARCHITECTURE.md`](03-ARCHITECTURE.md); the reasons are in [`09-DECISIONS.md`](09-DECISIONS.md).

## The pieces
```
 phone app ─┐
 web app  ──┼── HTTPS + WebSocket ──►  homewren  ──►  Postgres (messages, people, events)
 XMPP app ──┘   (calls: UDP 7882)       │    └─►  HOMEWREN_DATA_DIR (files, recordings, keys)
                                        │
          ┌─────────────────────────────┼───────────────────────────┐
   other HFCP servers, XMPP servers   built-in Matrix bridge   external bridges
   (off until you turn it on)        (a second homewren process)  (phone numbers, Discord: homewren-bridges repo)
```
- **Homewren** is one program. It serves only the API: the web app is separate files on any web server, like webmail beside a mail server.
- **The server holds the truth.** Apps keep a copy to show you, and ask what they missed when they reconnect.
- **Nobody else is in the path.** No Google or Apple push, no STUN or TURN servers, no CDN, no analytics. Homewren refuses hosts on [a list](../spec/third-party-hosts.json) or warns about them, and the apps show it as the colour of the lock.

## What happens when you send a message
1. The app shows it at once and posts it with a random `txn`. If the reply is lost it posts again with the same `txn`, and the server returns the message it already has. Nothing is ever doubled.
2. In one database transaction the server checks that you're a member, gives the message the conversation's next number (`n`), and appends an **event** to the log with the server's next number (`seq`).
3. After the commit, the **hub** (in memory) nudges every member's open connection. Each connection reads the log from where it was. The nudge carries no data, so a lost one costs nothing.
4. A phone with no open connection gets a push through your own distributor, if you run one, holding only ids. The Android app normally keeps its own connection instead.

Everything else works the same way: edits, reactions, read markers, people joining and calls are all events. An event names the message rather than holding its text, so a deleted message is really gone. Typing and "disappearing" messages only pass through the hub and are never stored.

**Catching up** is one question: "what came after `seq` N?" A new device first asks for a snapshot (`/sync`) and goes on from there.

## Who may see and do what
- **Signing in** gives a device its own token. The server keeps only its hash, and you can end any session from Settings. Passwords are stored with argon2id. Guessing is slowed for each address and each account.
- **You see** what was sent while you were in a conversation, or all of it if its history is "shared". Every read goes through that one rule: history, search, events, files. If you leave, what you could see stays readable in its current state, later edits included.
- **Owners** of a group add and remove people. If the last owner leaves, the person who has been there longest takes over.
- **Admins** manage accounts, settings, and which bridges and bots may run. The first admin is made on the server with `homewren -create-admin <name>`.
- **Reach** is set for each account: only this server, also paired servers, also other servers, or everyone, bridged networks too. Messages from strangers wait as requests.
- **Limits** can be set on any account, for a friend rather than family: calls and attachments only at home or not at all, no bots or bridges, a number of new people outside a day and of messages outside an hour. The person sees them in Settings. New accounts can start with some.
- **Children's accounts** have guardians, who say yes to anyone new from outside, on every network, and set quiet hours and who the child can have calls and exchange attachments with. The child reads the same rules. Guardians see who, never what was written, how much or when.

## The lock
Each conversation shows the worst thing on its path:

| Colour | Meaning |
|---|---|
| Green | Stays on this server, or on one it is paired with |
| Yellow | Another network or an unverified server, but no single company sees it all |
| Amber | A company can see who talks and when (a tunnel, matrix.org) |
| Red | A company can read or control it (phone carriers, Discord, WhatsApp) |

**Every chat red on the phone ("TLS ends before your server")?** If Homewren is behind a reverse proxy, one setting is probably missing. The phone checks that the certificate it got is your proxy's, so tell Homewren which one that is: set `HOMEWREN_TLS_PROXY_CERT` to the proxy's certificate file (not its key), in a place Homewren can read. Homewren's log says at start whether it could.

## Calls
Homewren is the media server too (an SFU: it passes each person's sound and picture to the others). Joining goes over the WebSocket; the media goes straight to UDP 7882 (or TCP 7881), encrypted. Devices must therefore reach one of the addresses in `HOMEWREN_MEDIA_IPS` directly: at home, over your VPN, or through a forwarded port.
- **Not answered** after 45 seconds is a missed call, and the caller can leave a voicemail.
- **Recording** happens on the server. Nothing is recorded until every device in the call has shown the notice and played the sound.
- **Between HFCP servers**, each side's people connect to their own server, and one encrypted link joins the two.
- **With XMPP apps**, Homewren speaks their call protocol (Jingle), one to one.
- **Phone numbers** come through the phone bridge, below.

## Other servers and networks
All of this is off until an admin turns it on.
- **HFCP federation:** the server a conversation was made on is its *host* and numbers its messages. The others keep a copy, send writes to the host and follow its event log. *Paired* servers exchanged an invite and pinned each other's keys. The *open* tier accepts any server that proves its domain.
- **XMPP:** XMPP apps sign in as your people, and other XMPP servers can be reached ([`13-XMPP.md`](13-XMPP.md)).
- **Bridges** connect one person's account on another network. Contacts there appear as people, and each chat becomes a conversation. A bridge is a program with its own token that can touch only its own conversations. **Matrix** ships inside Homewren and runs as a separate, supervised process with its keys sealed on disk. Matrix encryption ends there, on your server. **Phone numbers** and **Discord** are in the `homewren-bridges` repo, with a guide each.
- **Bots** are accounts run by programs. By default they read only messages that mention them, replies to them, and their commands (`/`).

## Without the internet
Phones also know the server's home addresses. They learn them, and the key of Homewren's own certificate, while signed in, so they switch over by themselves when the public address fails: [`12-LOCAL-ACCESS.md`](12-LOCAL-ACCESS.md).

## Running it
- **Start:** [`README.md`](../README.md). **All settings:** [`03-ARCHITECTURE.md`](03-ARCHITECTURE.md).
- **Ports:** the HTTPS port (through your proxy), and UDP 7882 with TCP 7881 for calls straight to Homewren. Federation uses the HTTPS port. XMPP needs 5222, 5223 and 5269 if you turn it on.
- **Back up the database and `HOMEWREN_DATA_DIR` together.** The folder holds uploads and recordings, and also `bridges.key` and `component.key`. Without `bridges.key` everyone must log in to Matrix again; without `component.key` XMPP gateways need new secrets. Keep it off `/tmp`.
- **Restoring:** put both back, then start Homewren. It notices a restored `pg_dump` by itself, so phones and paired servers that were ahead of the backup catch up instead of silently missing messages. After a disk snapshot or a copied Postgres folder it can't tell: run `homewren new-history` once before starting it.
- **Updating:** replace the binary and restart. Database changes are applied at start, and an older binary refuses a newer database, so back up first. Coming from the version called `hcpd`, there is more to do: [Upgrading from before the new names](03-ARCHITECTURE.md#upgrading-from-before-the-new-names).

## Where to look in the code
| Question | Place |
|---|---|
| Which routes exist, and who may call them | `internal/api/server.go` (`New`) |
| What a write does, all SQL | `internal/store`, one file for each subject |
| Who gets told about a change | `store.appendEvent`, then `Server.notify`, `internal/hub` |
| Signing in, tokens, rate limits | `internal/auth`, `internal/limit` |
| Calls: rules, media, recording | `internal/store/calls.go`, `internal/sfu`, `internal/callrec` |
| Other HFCP servers | `internal/fed` (keys, requests, following logs), `internal/store/fed.go` |
| XMPP | `internal/xmpp` |
| Matrix and how built-in bridges run | `internal/bridges/matrix`, `internal/bridgehost` |
| Refused and warned companies | `spec/third-party-hosts.json`, `internal/thirdparty` |
| Web app, Android app | [`web/README.md`](../web/README.md), [`android/README.md`](../android/README.md) |

The rules that keep it correct (lock order, event order, what is never stored) are in [`CLAUDE.md`](../CLAUDE.md).
