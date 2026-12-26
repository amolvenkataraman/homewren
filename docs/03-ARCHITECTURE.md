# Settings and internals

For the overview, read [`00-HOW-IT-WORKS.md`](00-HOW-IT-WORKS.md) first.

## Shape
One Go process: HTTP API, WebSocket hub and migration runner. One Postgres database. Files on disk under `HOMEWREN_DATA_DIR` (default `./data`). The server is **API-only**: web clients are separate static apps hosted anywhere, calling it cross-origin (CORS), like webmail and a mail server.

**Encryption is required.** The server either terminates TLS itself (TLS 1.3, `HOMEWREN_TLS_CERT`/`HOMEWREN_TLS_KEY`, reloaded on renewal) or sits behind a reverse proxy that does, in which case it accepts plain HTTP only from `HOMEWREN_TRUSTED_PROXIES` and only for requests the proxy reports as HTTPS. Anything else gets `transport.insecure`. Plain HTTP for testing needs the `-insecure-plaintext-for-testing` command-line flag (deliberately not an env variable). Later the server can split ALPN on 443 for XMPP.

## Config (env)
| Var | Default | Meaning |
|---|---|---|
| `DATABASE_URL` | (required) | Postgres connection string |
| `HOMEWREN_DOMAIN` | (empty) | Optional server domain, needed only to open conversations to federation. Stored in `server_meta`; it can change only while no conversation has ever had federation on |
| `HOMEWREN_LISTEN` | `:8443` (`127.0.0.1:8443` with `-insecure-plaintext-for-testing`) | Listen address. In test mode plain HTTP stays on the loopback unless this is set explicitly (a LAN test setup sets `0.0.0.0:8080`) |
| `HOMEWREN_TLS_CERT`, `HOMEWREN_TLS_KEY` | (none) | PEM certificate chain and key: serve TLS directly |
| `HOMEWREN_TRUSTED_PROXIES` | (none) | Comma-separated IPs or CIDRs of reverse proxies that terminate TLS. Required (with `HOMEWREN_PUBLIC_URL`) when there's no certificate |
| `HOMEWREN_TLS_PROXY_CERT` | (none) | Behind a proxy: the proxy's certificate file(s), comma-separated, reread within a minute. `GET /v1/tls-binding` pins their keys (spec §5.4). Without it every app shows a red lock: Homewren warns loudly at startup and discovery reports `tls.proxy_pins` (`missing` or `unreadable`) |
| `HOMEWREN_CORS_ORIGINS` | `*` | Web client origins allowed to call the API |
| `HOMEWREN_DATA_DIR` | `./data` | Media storage |
| `HOMEWREN_PUBLIC_URL` | `https://localhost:<port>` | The `https://` address clients use; in discovery and signed media URLs |
| `HOMEWREN_LOCAL_LISTEN` | off | Local access (spec §4.1, docs/12): a second TLS listener for the LAN and VPN, such as `:8443`, with Homewren's own certificate, so apps work at home without the internet. It answers only at the machine's LAN and VPN addresses (or `HOMEWREN_LOCAL_URLS`). Never forward this port |
| `HOMEWREN_LOCAL_URLS` | the machine's LAN and VPN addresses | The addresses people reach that listener at, comma-separated (`192.168.1.10,homewren.lan`), when Homewren can't see them itself (a container) |
| `HOMEWREN_LOCAL_CERT`, `HOMEWREN_LOCAL_KEY` | made by Homewren, kept in `HOMEWREN_DATA_DIR` | Certificate files of your own for that listener. Renew them with the same key (docs/12) |
| `HOMEWREN_LOCAL_VPN` | unset | `own`: you run the VPN behind this server's `100.64.0.0/10` addresses yourself. Needed only when Homewren can't see that VPN's interface (a container); apps otherwise show an amber lock there, because Tailscale uses the same range |
| `HOMEWREN_LOCAL_PROXY` | off | Where the reverse proxy answers for the public name on your network: `ip`, `ip:port` or `auto`, comma-separated. Phones connect there with the normal certificate, without DNS. Needs `HOMEWREN_PUBLIC_URL` |
| `HOMEWREN_ALLOW_REGISTER` | `false` | `true` opens self-registration (the default for the Admin › Settings value). On a public (non-loopback) `HOMEWREN_PUBLIC_URL`, Homewren refuses to start with registration open unless this is `true`, and then logs a warning; `false` closes a registration left open in Admin › Settings. On a public server the first account is **not** made admin: create it with `homewren -create-admin <name>`. Only when both `HOMEWREN_LISTEN` and `HOMEWREN_PUBLIC_URL` are this machine's own (`127.0.0.1`, `localhost`) does the first sign-up become the admin. Bots default to admins only (Admin › Settings) |
| `HOMEWREN_GROUP_LIMIT` | `50` | Cap on group size, set by the admin (lower it if you like) |
| `HOMEWREN_UPLOAD_MAX` | `26214400` | Max upload bytes |
| `HOMEWREN_UPLOAD_QUOTA` | `2147483648` (2 GiB) | Bytes of files one account may hold (each file counted once per account, a file already held costs nothing); `0` for no cap. Applies to paired servers' uploads for their people too. Files fetched from one other server may take up this much in all if nobody paired it, ten times this if it is paired. Past it: `limit.upload_quota` |
| `DATABASE_URL` `pool_max_conns` | `16` | Database connections; add `?pool_max_conns=N` to the URL to change it |
| `HOMEWREN_PUSH_HOSTS` | (none: push off) | Your own UnifiedPush distributor(s), `host` or `host:port`, comma-separated. Vendor push services (Google, Apple, Mozilla, Microsoft…) are refused |
| `HOMEWREN_AUTH_BURST` | `10` | Login and sign-up attempts per client address before rate limiting (refills one per 6 s) |
| `HOMEWREN_SPEECH_MODEL` | | Folder with a Whisper model: voicemails are then written down on this server, shown under the player and found by search (below, "Voicemail as text"). Unset: off |
| `HOMEWREN_CALLS` | `on` | The Calls profile (spec §6.9). Homewren is its own media server (`internal/sfu`, a Pion WebRTC SFU in the same process): no LiveKit, no TURN or STUN, no other server. `off` turns calls off |
| `HOMEWREN_MEDIA_UDP` | `:7882` | Calls: the one UDP port every call's media uses (ICE-lite, DTLS-SRTP). Open it in the firewall; it is not HTTP, so a reverse proxy doesn't carry it. Calls with people on other HFCP servers use it too, server to server: one of the two servers must be reachable at one of its `HOMEWREN_MEDIA_IPS` |
| `HOMEWREN_MEDIA_TCP` | `:7881` | Calls: ICE over TCP, for networks that block UDP; `off` to disable |
| `HOMEWREN_MEDIA_IPS` | the machine's IPv4 addresses | Calls: the addresses phones and browsers send media to, comma-separated, exactly as they can reach this machine (the LAN address; a public or VPN address if people call from outside). Homewren has no STUN, so it can't discover a public address itself: behind NAT, forward the two media ports and list the public address here. The addresses of local access (above) are added by themselves; Homewren warns at start when calls can't work at one of them |
| `HOMEWREN_CALL_MAX_PARTICIPANTS` | `12` | Calls: media sessions in one call (also 4 per user, and `HOMEWREN_MEDIA_MAX_SESSIONS` in all) |
| `HOMEWREN_MEDIA_MAX_SESSIONS` | `64` | Calls: media sessions on the server at once |
| `HOMEWREN_FEDERATION` | `off` | Federation between HFCP servers (spec §12): `closed` (paired servers only), `open` (any HFCP server that allows it, by its domain's published key), `both`. Needs `HOMEWREN_DOMAIN` and an `https` URL |
| `HOMEWREN_FED_URL` | `HOMEWREN_PUBLIC_URL` + `/v1` | The API base other servers reach this one at (`https://…/v1`); may be a VPN or LAN address |
| `HOMEWREN_FED_CA` | (none) | A PEM file of extra roots for peers' certificates (private CAs, dev certs) |
| `HOMEWREN_FED_VERIFY_DOMAIN` | `false` | At pairing, also check that `https://<peer domain>/.well-known/hfcp` publishes the peer's key |
| `HOMEWREN_XMPP` | `off` | `on` starts the XMPP front door (spec §14). Needs a domain (`HOMEWREN_DOMAIN` or `HOMEWREN_XMPP_DOMAIN`) and, outside test mode, `HOMEWREN_TLS_CERT`/`HOMEWREN_TLS_KEY`: XMPP clients connect with TLS to Homewren itself |
| `HOMEWREN_XMPP_DOMAIN` | `HOMEWREN_DOMAIN` | The XMPP domain: JIDs are `user@<it>`, groups are rooms at `groups.<it>`, uploads at `upload.<it>` |
| `HOMEWREN_XMPP_ADDR` | `:5222` | XMPP client port with STARTTLS (required before SASL); `off` to disable |
| `HOMEWREN_XMPP_TLS_ADDR` | `:5223` | XMPP direct TLS port (XEP-0368, ALPN `xmpp-client`); `off` to disable |
| `HOMEWREN_XMPP_S2S_ADDR` | `:5269` | With `HOMEWREN_XMPP=on` and `HOMEWREN_FEDERATION=open` or `both`: the port other XMPP servers connect to (STARTTLS required); `off` to disable. Needs `HOMEWREN_TLS_CERT` covering `<domain>` and `groups.<domain>` |
| `HOMEWREN_XMPP_S2S_TLS_ADDR` | `:5270` | Direct TLS port for other XMPP servers (XEP-0368, ALPN `xmpp-server`); `off` to disable |
| `HOMEWREN_XMPP_COMPONENT_LISTEN` | off | The component port for XMPP gateways (XEP-0114, spec §14.13), such as `127.0.0.1:5347`. Needs `HOMEWREN_XMPP=on`. Must be the loopback or `localhost` (a LAN address with `HOMEWREN_XMPP_COMPONENT_LAN=on`): component streams aren't encrypted. Only gateways registered as bridges connect; secrets derive from `component.key` in `HOMEWREN_DATA_DIR` |
| `HOMEWREN_XMPP_COMPONENT_LAN` | `off` | `on` lets the component port listen on, and accept, a private (LAN) address. Anyone on the LAN can read the traffic |
| `HOMEWREN_XMPP_COMPONENT_ANY_ADDRESS` | `off` | `on` lets the component port listen on, and accept, any address. Only behind your own encrypted tunnel |
| `HOMEWREN_BRIDGE_BURST`, `HOMEWREN_BRIDGE_RATE` | `300`, `50` | Requests each external bridge may make in a burst, and then each second |
| `HOMEWREN_PUSH_ALLOW_PRIVATE` | `false` | Let push go to a distributor at a private address |
| `HOMEWREN_PUSH_SUBJECT` | `HOMEWREN_PUBLIC_URL` | The contact address push requests carry |

Third parties are refused like plaintext (spec §5.4), and there is deliberately no setting for it. Admins can add hosts in Server administration.

Homewren warns at startup about any `HOMEWREN_*` variable it doesn't read (a typo such as `HOMEWREN_ALLOW_REGISTRATION`; the list is `internal/config/known.go`). `homewren -version` prints the release and the build's commit (from `-ldflags "-X main.revision=…"` or Go's VCS stamp), which discovery also reports as `server.version`. Startup logs each migration it applies; it refuses a database with migrations the binary doesn't know (an older binary on a newer schema) and warns when an applied migration file has changed.

Call timing is in `config.Config`, not the environment: ring for 45 s before a call is missed, and end a call 10 s after its last media session goes. Presence comes straight from the media connections (no polling); a 1 s sweep only handles those deadlines and drops the media of people who are no longer members.

**Calls, standalone or behind a reverse proxy.** Signalling is the API and its WebSocket (`/v1/ws`), so it goes wherever the API goes: straight to Homewren with `HOMEWREN_TLS_CERT`, or through a reverse proxy that terminates TLS (`HOMEWREN_TRUSTED_PROXIES`; the proxy must pass WebSockets). Media never goes through the proxy: devices send it straight to Homewren's media ports (`HOMEWREN_MEDIA_UDP`, `HOMEWREN_MEDIA_TCP`) at the addresses in `HOMEWREN_MEDIA_IPS`, encrypted with DTLS-SRTP whose fingerprints came over the TLS-protected WebSocket. So in both setups open UDP 7882 and TCP 7881 to Homewren itself, and set `HOMEWREN_MEDIA_IPS` to the address devices reach the machine at (in a container, the host's address, not the container's). A tunnel or proxy that carries only HTTP can't carry calls. Some numbers: a 3-person video call costs Homewren about 7% of one laptop core and ~48 MiB of memory in all (docs/10-PERFORMANCE.md).

One of a certificate, trusted proxies, or the test flag is required, or the server refuses to start.

## Upgrading from before the new names
On 26 December 2026 the protocol became HFCP and the server Homewren (docs/09). If your server's program is called `hcpd`, this is the way to the current one. Nothing works half and half, so do the server, the apps and the bridges in one go.
1. **Stop the server and the external bridges, then back up** the database and the data folder together. There is no way back without that backup.
2. **Rename the settings:** every `HCP_*` is now `HOMEWREN_*`, with the same meaning and values. `DATABASE_URL` keeps its name, and the database, its user and the data folder can keep theirs. Look for old names wherever the server is started: a systemd unit, an environment file, a Compose file. A setting left under its old name stops the start, and the message names each one.
3. **Put the new program in place.** It is called `homewren` instead of `hcpd`, also for its commands (`homewren new-history`).
4. **Start it.** It converts the database at the first start (`migrations/0140_hfcp.sql`). From then on `hcpd` refuses that database: to go back, restore the backup.
5. **Web app:** put the new `web/dist` in place of the old one, at the same address. People stay signed in.
6. **Android app:** everyone installs the new one and signs in again. It is a separate app to Android (`com.amolven.homewren`), so the old one doesn't update; remove it (`android/README.md`).
7. **Bridges:** install the new versions from `homewren-bridges`. The READMEs of the phone and Discord bridges say what to move. In their config files `hcp_url` is now `hfcp_url`, and in their environment `HCP_*` is `HOMEWREN_*`. Their tokens stay valid. XMPP gateways and the built-in Matrix bridge need nothing.
8. **Other servers:** a server on the new names and one on the old can't talk to each other, so both sides upgrade. Pairings are kept and work again once both have: the admins needn't pair again unless Admin › Federation still shows a problem then. An invite nobody has used yet has to be made again.

With the `docker-compose.yml` here there is one more thing: Postgres takes its user, password and database name only when its volume is new, and Compose finds volumes by the project's name, which is the folder's name unless you set it. So keep the old project name, and leave the old user and database in `DATABASE_URL` (`postgres://hcp:hcp@db:5432/hcp?sslmode=disable`).

## Storage
See `migrations/0001_init.sql`. Main tables:
- `users`, `devices` (token hash, last seen, revoked)
- `conversations` (type, title, host, `last_n`), `members` (role, `read_n`, joined/left `seq`)
- `messages` (id, conv, `n`, sender, device, `txn`, type, body JSONB, files JSONB, origin JSONB, deleted, edited, timestamps, generated `tsv`)
- `revisions` (old bodies), `reactions` (message, key, user)
- `event_seq` (one-row counter that hands out `seq`), `events` (seq, conv, type, data JSONB, created_at)
- `files` (content id, mime, size, dims), `uploads` (file, user: who may use it), `message_files` (links)
- `server_meta` (optional domain, media signing key)
- `conversations.federation` (`off` / `on` / `locked`); conversation IDs never embed a domain, and `host` is NULL for conversations this server hosts
- `messages.seq` (the seq of its `msg.new`), so history and search use the same membership ranges as events
- XMPP (`migrations/0007_xmpp.sql`): `xmpp_resources` (user, resource → device: each XMPP resource is an HFCP device), `xmpp_message_ids` (the XMPP side of `protocol_ids`: the id an XMPP client gave a message; our stanza-id is the message id), `xmpp_uploads` (HTTP upload slots and download links → files), `xmpp_remote_cursors` (how far each contact on another XMPP server has been sent their events), `xmpp_push` (XEP-0357 registrations per device: app server, node, secret options), `xmpp_blocks` (XEP-0191 block lists: JIDs and domains elsewhere)
- `calls` (`migrations/0003_calls.sql`: conversation, kind, caller and caller's device, state, times, current `participants`, everyone who `joined`, who `declined`; at most one not-ended call per conversation), and `messages.call_id` for the `hfcp.call` log message. Call mutations lock the conversation row, then the call row, then `event_seq`

Partition `messages` and `events` by month later (Postgres declarative partitioning); not needed for the prototype.

## Writing a message (one transaction)
```
BEGIN;
  -- idempotency
  SELECT … FROM messages WHERE device_id=$dev AND txn=$txn;      -- if found: COMMIT, return it (200)
  -- membership check
  SELECT 1 FROM members WHERE conv_id=$c AND user_id=$u AND left_seq IS NULL;
  -- number it
  UPDATE conversations SET last_n = last_n + 1 WHERE id=$c RETURNING last_n;   -- row lock serialises senders
  INSERT INTO messages (…, n, txn_hash) VALUES (…, $last_n, $hash);
  UPDATE members SET read_n = $last_n WHERE conv_id=$c AND user_id=$u AND left_seq IS NULL;  -- own messages are read
  UPDATE event_seq SET v = v + 1 RETURNING v;                    -- global row lock: commit order = seq order
  INSERT INTO events (seq, conv_id, type, data) VALUES ($v, $c, 'msg.new', '{"id": $msg_id}');
COMMIT;
hub.Notify(conv_id, seq)
```
The `UPDATE … RETURNING` row lock on the conversation keeps `n` gap-free under concurrency. The unique index on `(device_id, txn)` is the backstop for idempotency races (catch the unique violation, re-select, return 200, or `conflict.txn` if `txn_hash` differs).

**Why a counter row, not BIGSERIAL.** A sequence hands out values at insert time, so transaction A can take seq 100, B take 101, and B commit first. A client syncing in between sees 101, moves its cursor past it, and never gets 100. Taking `seq` from `event_seq` holds a row lock until commit, so events always commit in `seq` order. This serialises all event writes on the server, which is fine at household scale (thousands per second). **Lock order is always conversation row, then `event_seq`,** in every write path, to avoid deadlocks. Take `event_seq` as the last statement before `COMMIT` to keep the lock short.

**Every event write** (membership, edits, deletes, reactions, read markers) goes through one helper, `store.appendEvent(tx, …)`, that does the counter update and insert. Nothing else inserts into `events`.

**Message events hold only the id.** `msg.new`, `msg.edited` and `msg.deleted` store `{"id": …}`; when serving events the server loads current message state in one query and fills it in. Edited and deleted text therefore never stays in the log, and deleting a message also deletes its `revisions`.

## Event visibility query
A user sees an event if they were a member when it was written:
```sql
SELECT e.* FROM events e
WHERE e.seq > $after
  AND (e.user_id = $user
       OR EXISTS (SELECT 1 FROM members m
                  WHERE m.conv_id = e.conv_id AND m.user_id = $user
                    AND e.seq >= m.joined_seq
                    AND (m.left_seq IS NULL OR e.seq <= m.left_seq)))
ORDER BY e.seq LIMIT 500;
```
`EXISTS` rather than a join, because someone who left and rejoined has two member rows and a join would return their events twice.
`joined_seq` and `left_seq` are the `seq` of the `member.added` and `member.removed` events. User-scoped events with no conversation (like `session.revoked`) go in `events` with `conv_id NULL` and `user_id` set.

## Bootstrap (`GET /v1/sync`)
In one `REPEATABLE READ, READ ONLY` transaction: read `event_seq.v`, the user's conversations with unread counts, and the latest page of each. Because events commit in `seq` order, everything at or below that `seq` is in the snapshot, and the client follows `/v1/events` from it.

## Hub (in-memory)
- Holds open WebSockets and waiting long-polls, indexed by user.
- On commit, the writer calls `hub.Notify(convID, seq)`. The hub looks up current members of that conversation (cache, invalidated on membership change) and wakes their connections. Each connection then runs the visibility query from its cursor. This keeps the database the single source of truth; the hub only says "look".
- Ephemeral traffic (typing, `persist:false` messages) is fanned out directly by the hub to connected members and never stored.
- Use `LISTEN/NOTIFY` only if a second process is ever added. Not needed now.

## Media
- Store at `data/media/ab/cd/<sha256>`. Write to a temp file while hashing, then rename. Same hash means same file.
- Record MIME (sniff with `http.DetectContentType`, trust the header only if it agrees), size, and image dimensions via `image.DecodeConfig` (register png, jpeg, gif and webp decoders).
- Serve with `Content-Type`, `Cache-Control: private, max-age=31536000, immutable`, and `Content-Disposition: inline` for images, `attachment` otherwise.
- Each upload adds an `uploads (file, user)` row, so a second person uploading the same bytes owns it too.
- Signed URLs: `HMAC-SHA256(media_key, id|user|exp)`, valid for about an hour, added to file references when messages are served. `media_key` is random, generated at first start and kept in `server_meta`.
- Garbage collection: a periodic task deletes files that no `message_files` row references and that are older than 24 hours (rows and bytes on disk).

## Search
`internal/store/search.go` (spec §7). Who may see what is decided in one place, `visibleMsg`, for every kind of match; the lists and indexes before it only save time.
- **Exact matches.** First the newest 4,000 messages of the viewer's conversations are looked through: a common word fills a page from them. Then the word indexes: `messages.tsv` (a generated `tsvector`, `simple` config, so names, mixed languages and Devanagari work) and `pg_trgm` for substrings. Every search is planned for its own words.
- **Other spellings** (`internal/textfold`). Each word is turned into Latin letters (the scripts of India, Cyrillic, Greek, Arabic, Hebrew, Japanese kana, and pinyin for Chinese), folded to how it sounds, and stored as hashes in `message_words`, also with one letter left out and, for non-Latin words, as beginnings. A search looks up the same hashes, then compares the real words in Go. `textfold.Version` must go up when what `Index` returns changes: the index is then built again in the background.
- **Keeping it right.** The index follows the event log, just before each search and once a minute, and goes through older messages newest first after the update. A trigger deletes a message's entries in the transaction that deletes or edits it.
- **Size and speed** (1.2 million messages, 4 shared cores): about 600 MB more disk (0.5 KB a message) and 4 minutes in the background, once. Common, rare and misspelled words take 3 to 200 ms. See `09-DECISIONS.md`.

## Voicemail as text
Off unless `HOMEWREN_SPEECH_MODEL` is a folder with a Whisper model. `internal/speech` runs the model in plain Go, with a little assembly on x86-64 (AVX2). Homewren starts `homewren speech-worker` for it, a process of its own with a low priority and none of Homewren's environment, which ends a minute after the last voicemail; Homewren itself never holds the model.
- **The model** is the operator's to fetch, once, by hand: `sherpa-onnx-whisper-base.tar.bz2` (198 MB) or `-tiny` or `-small`, from the `asr-models` release of github.com/k2-fsa/sherpa-onnx. Homewren reads `*-encoder.onnx`, `*-decoder.onnx` and `*-tokens.txt`; the `int8` files can go. In a container, mount the folder.
- **What it takes** per voicemail of up to 30 seconds, one x86-64 core at 2.1 GHz: tiny 3 s and 210 MB of memory, base 6 s and 370 MB, small 20 s and 1.1 GB. On other processors there is no assembly yet: expect several times as long.
- Reads WAV, which every client here records. A voicemail in another format from a bridge has no text. Voicemails from before it was turned on are done too, newest first.

## Web client, XMPP and Matrix
See [`web/README.md`](../web/README.md), [`13-XMPP.md`](13-XMPP.md) and spec §10.10. The XMPP and bridge layers translate to the same core: they write through `internal/store` like the API does, and never insert into `events` themselves.
