# Phase 0: the core prototype

> **History.** Finished in December 2026. Kept for its numbered acceptance tests, which the integration tests refer to. For how things work now, read [`00-HOW-IT-WORKS.md`](00-HOW-IT-WORKS.md).

Budget: 3–5 days (the original one-day plan was too tight for 18 acceptance tests and a PWA). Testing runs locally on the dev laptop; phones come later.

## Goal
When Phase 0 is done: **two accounts chat from different devices in a browser, history survives a refresh and a reconnect, and images work.** Native HFCP only. No XMPP, Matrix, federation or calls yet.

## In scope
1. Go server (`cmd/homewren`) with config from env, startup migrations, health endpoint.
2. Accounts and devices: register (prototype only, can be disabled by env), login, logout, `GET /v1/me`, a local user directory.
3. Conversations: direct (deduplicated per pair) and group (up to `HOMEWREN_GROUP_LIMIT` members, default 50, enforced with `limit.group_size`), list with last message and unread count, add and remove members, rename.
4. Messages: send (idempotent by `txn`), history paging (`before=n`), reply, edit (keeps revisions), delete (tombstone, purges text and revisions), reactions, read markers.
5. Event log: global `seq` from the `event_seq` counter (commit order = seq order), `GET /v1/sync` snapshot, `GET /v1/events?after=N&timeout=30` long-poll, and the same over WebSocket.
6. Ephemeral messages (`persist: false`) and typing indicators through the in-memory hub only.
7. Media: upload (images up to 25 MB), stored by SHA-256 on disk, served with correct `Content-Type`; width and height recorded for images; signed URLs in served messages; `uploads` ownership; 24-hour GC of unreferenced files.
8. Search: `GET /v1/search?q=` over the user's own conversations (Postgres full-text plus `pg_trgm` substring matching).
9. Discovery: `GET /.well-known/hfcp` returning API base, version and feature list.
10. Web client (PWA) in `web/`, a separate React + Tailwind app that connects to any server address: login, conversation list, chat view, composer with image attach, reply, edit, delete, reactions, unread badges, search box, live updates over WebSocket with long-poll fallback, installable manifest, a warning banner for servers in test mode.
11. `docker-compose.yml` with Postgres, the server and Caddy terminating TLS; a `Dockerfile` (multi-stage, distroless).
12. Encryption required: TLS directly or via a trusted reverse proxy; plain HTTP only with the `-insecure-plaintext-for-testing` flag. API-only with CORS.

## Out of scope today
Push notifications (stub the interface only), Nilaya OIDC, thumbnails beyond recording dimensions, admin UI, federation, XMPP, Matrix, bridges, calls, phone numbers, partitioning, rate limiting beyond a simple per-IP login limit.

SMS through your own phone (the former stretch goal) moved to the Lines phase; see `04-ROADMAP.md`.

## Build order
1. Skeleton: config, migration runner, `/healthz`, docker compose. Commit.
2. Users, devices, tokens, auth middleware. Tests.
3. Conversations and membership. Tests.
4. Messages and the event log in one transaction (see `docs/03-ARCHITECTURE.md`, "Writing a message"). Tests.
5. `/v1/events` long-poll, then the hub and WebSocket. Tests.
6. Edits, deletes, reactions, read markers. Tests.
7. Media and search. Tests.
8. Web client.
9. Acceptance pass (below). Fix what fails.

## Acceptance tests (each becomes an integration test where possible)
1. Register `alice` and `bob`; log in as each from two different devices (four tokens).
2. Alice creates a direct chat with Bob; creating it again returns the same conversation.
3. Alice sends "hi" with `txn: "t1"`; sending again with the same `txn` from the same device returns the identical message (same `id`, same `n`), and only one row exists.
4. Bob's two devices both receive the `msg.new` event: one over WebSocket within 1 second, the other via long-poll.
5. Messages get `n` = 1, 2, 3… with no gaps under 20 concurrent sends from 4 devices.
6. Bob pages history with `before` and `limit` and gets exactly the expected messages in order.
7. Alice edits message 1: Bob receives `msg.edited`, history shows the new text, and the revisions table holds the old one.
8. Alice deletes message 2: it becomes a tombstone (`deleted: true`, no body) for everyone, and `n` stays reserved.
9. Bob reacts 👍 then removes it; both events arrive and the final state has no reaction.
10. Bob marks read up to `n=3`; Alice's conversation list shows Bob's read marker, and Bob's unread count is 0.
11. An ephemeral message (`persist: false`) reaches online devices and never appears in history, search or the database.
12. Typing indicators arrive over WebSocket and never in `/v1/events`.
13. Alice uploads a PNG; the response has `sha256:` id, size, MIME, width and height; uploading the same file again returns the same id; Bob can download it.
14. A group with Alice, Bob and Carol works; with `HOMEWREN_GROUP_LIMIT=10` in the test, adding an 11th member fails with `limit.group_size`; Carol removed from the group stops receiving its events and can't read new history.
15. Search for a word Alice sent returns that message for Bob, and returns nothing for Dave, who isn't in the conversation.
16. Kill the WebSocket, send three messages, reconnect with the last `seq`: exactly those three events arrive, in order.
17. In the browser: refresh mid-conversation and everything is still there; the PWA installs from desktop Chrome on `http://localhost:5173` (a secure context). Installing on Android needs the client hosted over HTTPS and is deferred until phones can reach it.
18. `GET /.well-known/hfcp` returns the discovery document.

Added after the feasibility review:

19. **Seq ordering under concurrent commits:** with transaction A holding its event insert open (test hook or a manual transaction) while B commits, a long-poll client never receives B's `seq` before A's, and no event is ever skipped. Run 200 concurrent writes of mixed types and check that every client's received `seq` list is strictly increasing with no holes compared with the table.
20. **Deleted means gone:** after Alice edits then deletes a message, replaying `/v1/events?after=0` as Bob shows only the tombstone for it (no old text in any event), and `revisions` has no rows for it.
21. **Bootstrap:** a fresh device calls `GET /v1/sync`, then `/v1/events?after=<seq>`, and ends up with exactly the same state as a device that was online throughout.
22. **Ephemeral with files** is rejected with `bad_request`.
23. **Shared upload:** Bob uploads the same bytes Alice uploaded, gets the same id, and can download it before it's referenced anywhere. An unreferenced file older than 24 hours is removed by GC.
24. **Signed media URL:** the `url` in a served message downloads without a token; a tampered or expired one returns 403.
25. **Hindi and partial search:** "खाना" and the partial "khan" (from "khana") both find their messages.
26. **Family emoji reaction** 👨‍👩‍👧‍👦 is accepted; a 65-byte key is rejected.
27. **Domain and federation states:** with no domain, addresses are bare and opening a group to federation fails with `federation.no_domain`. With a domain, an owner opens a group (`on`): its members' addresses become qualified and `conv.updated` arrives; going back to `off` fails; `locked` works and keeps qualified addresses; a non-owner can't change it. Restarting with a different domain then refuses to start, while a server whose conversations were never opened can change its domain freely.
28. **Bare and qualified input:** with a domain set, adding `bob` and `bob@<domain>` both work; `bob@elsewhere.example` is rejected.
29. **History setting:** in a `joined` group, Dave added after five messages sees none of them in history or search; after the owner switches to `shared` he sees all five, gets `conv.updated`, and still receives no events from before he joined; a non-owner can't change it.
30. **Cross-origin:** CORS preflights and headers, cross-origin WebSockets, and a restricted origin list.
31. **Encryption required:** behind a trusted proxy, requests without `X-Forwarded-Proto: https` (or with any `http` hop) get `transport.insecure`, WebSockets included; headers from untrusted addresses are ignored; the binary refuses to start without a certificate, trusted proxies or the test flag.
32. **Client conveniences:** `txn` is echoed only on the viewer's own messages (response, events, history, GET); `GET /v1/messages/{id}` enforces visibility; `member.added` carries `display_name` and `role`; discovery reports `registration`.
37. **Calls** (Calls profile v2: Homewren is the media server; tests against a fake media layer, plus real Pion clients sending RTP through Homewren's in-process SFU over its WebSocket): discovery lists `calls` with `{"v": 2, "udp", "tcp"}`; starting a call writes `call.started` and pushes `{"type":"call"}` with `TTL: 45` to the other members' devices only; the answer's `media` is `{"v": 2, "ice_servers": []}`, with no token; `/sync` lists calls in progress and `GET …/call` is `null` without one; one user on two devices is one participant, and one device leaving keeps them in; two members starting at once share one call; answering on one device makes the call active and stops the user's other devices ringing (`call.updated`, a `call.ended` push); a device's media connecting sets `participants` and moves ringing to active; with real media, three members each receive the other two's audio and video, a fourth person who isn't a member is refused (`not_found`), a member removed from the conversation loses their media session (`removed`), and ending the call closes every session (`ended`); a server restart ends calls left over as `failed` (answered) or `missed`; an emptied room ends the call with `call.ended` and an `hfcp.call` message ("Voice call · 3 min", numbered, searchable, unread only for members who weren't in it); nobody answering within the (shortened) ring time gives "Missed video call"; declining ends a direct call but not a group call, where it adds the decliner to `declined` (`call.updated`); only the caller or a group owner can end a call; non-members and former members get `not_found`; clients can't send or edit `hfcp.*` messages; a conversation with nobody else can't have a call.

Federation between HFCP servers (Phase 2, spec §12; integration tests `TestA40…TestA49` in `internal/api/federation_test.go`, two in-process servers with separate databases talking over real TLS):

- **A40. Pairing:** discovery publishes the federation key and URL; an admin's invite, paired from the other server, gives both admins the same six-digit code and pinned keys (B pins the key A publishes); the invite can't be reused; a non-admin can't make one; a peer on a refused host is refused with `transport.third_party`; a peer URL on a warned host pairs but shows in discovery `warnings` with `about: "peer"`; disabling and removing a peer work.
- **A41. Unpaired and open:** an unpaired server's signed request and a forged signature both get `federation.unpaired`; plaintext server-to-server requests are refused; remote members can't join an `off` group, come from an unpaired server, or be unknown there, and a new group can't name one. With `HOMEWREN_FEDERATION=both` on two more servers, an open-tier person is refused in a `paired` conversation (`federation.peer_not_allowed`), joins once the owner sets `federation_peers: any`, shows as an unverified `platform` party, and messages flow; the peer is listed with `trust: open`; pairing later upgrades it and the lock becomes `secure`. A closed-mode server refuses the open tier.
- **A42. A group across servers:** an owner opens a group and adds `bob@b.example`; it appears on B as a replica (`host: a.example`) with qualified addresses, `tier: hfcp`, `security.level: secure` naming the peer, and `features` = what both servers carry (no ephemeral; calls when both have them on); a peer advertising fewer features narrows them; a local conversation is `local` with every feature; renames cross both ways; only owners change `federation_peers`.
- **A43. Messages both ways:** messages sent on A and B get the host's `n`, in order, with the same ids on both servers; B's apps get them as B's own events; unread counts and search work on the replica; ephemeral messages stay local; calls in a replica are refused while calls are off there.
- **A44. Edit, delete, react, read:** bob edits his message from B (and can't edit alice's); reactions are added and removed both ways; read markers cross both ways; deletes from either side leave no bodies, revisions or reactions on either server, and no deleted text in B's event log.
- **A45. Files:** B fetches the file of an A-hosted message and serves it itself; a file bob sends from B is uploaded to A and downloads there; a file nobody shared with B's users isn't served to B.
- **A46. Lock:** locking removes bob on both sides; he can't write or be re-added; the history he could see stays readable; reopening lets him back.
- **A47. Direct with a remote user:** a direct conversation started on B with `alice@a.example` is hosted by B and starts `on`; creating it again returns it; A gets a replica; alice's reply is numbered by B; alice asking for a direct conversation with bob finds the same one.
- **A48. Idempotent retries:** a send retried with the same `txn` returns the original; so does a retry after B "crashed" between A accepting the message and B storing it (A holds one copy); reusing a `txn` for a different message is `conflict.txn`; repeated deletes are harmless.
- **A49. Restart:** with B stopped, messages sent on A wait; after B restarts it catches up from its saved cursor, exactly once, and the cursor moves.

XMPP front door (Phase 3, spec §14; integration tests `TestA50…TestA59` in `internal/xmpp/xmpp_test.go`):

- **A50. TLS required:** the client port offers only STARTTLS (`<required/>`), and SASL before it fails with `<encryption-required/>`. Direct TLS (XEP-0368) on the second port offers SASL PLAIN.
- **A51. Auth and bind:** a wrong password or unknown user is `<not-authorized/>`; `alice` and `alice@<domain>` both work. The bound resource shows in `GET /v1/me/devices` as `XMPP: <resource>`, and reconnecting with the same resource reuses the device. Ping (XEP-0199) answers. SASL attempts are rate-limited per address.
- **A52. Roster, discovery, presence:** the roster is the household with display names (`subscription="both"`). Server disco lists carbons, ping and private storage; the account lists MAM. Nothing advertises push, PEP, OMEMO or blocking. Presence flows between two XMPP users.
- **A53. Direct both ways:** a message from an XMPP client lands in the HFCP direct conversation, and a resend with the same id stores nothing new. An HFCP app's message reaches the XMPP client with `stanza-id` = message id. An OMEMO payload is refused with `not-acceptable` and not stored.
- **A54. Correct, retract, react:** XEP-0308 edits, XEP-0424 deletes (its fallback body isn't stored), XEP-0444 sets reactions; HFCP reactions, edits and deletes reach XMPP as reactions, corrections and retractions referencing the client's own id.
- **A55. Groups as rooms:** bookmarks (private storage) list the group with autojoin. Joining gives occupants with real JIDs, self-presence (110, 210, 100) and the subject. A groupchat message is reflected with the room's stanza-id and stored in the group, and an HFCP group message reaches the room. A non-member gets `registration-required` and can't send.
- **A56. MAM:** the user archive pages a direct conversation with RSM (`<before/>`, `before`, `after`, `max`) and `complete`. The room archive serves group messages from `room/nick`.
- **A57. Carbons:** with two XMPP sessions, a message sent from one is a `sent` carbon on the other (not echoed to the sender), and a message sent from the HFCP API reaches both.
- **A58. Stream management:** `<r/>`/`<a h>` count stanzas. After the connection drops, `<resume>` resends what wasn't acknowledged, including what arrived meanwhile. Another user can't resume the session.
- **A59. Upload and push:** an XEP-0363 slot accepts one `PUT`, its link sent as a message becomes an HFCP `msg.file`, an HFCP file reaches XMPP as an OOB link, and oversize requests are refused. XEP-0357 `enable` to `p2.siacs.eu` or `up.conversations.im` is `not-allowed` (§5.4).

XMPP server to server (spec §14.10; `TestXS1…TestXS9` in `internal/xmpp/s2s_test.go`, two in-process servers over TLS):

- **XS1. Certificates:** with valid certificates the streams authenticate with SASL EXTERNAL. An XMPP app on one server and an XMPP app (and the HFCP app) on the other talk both ways; a correction arrives as an edit. The conversation is `tier: "external"` with lock `platform`. A vCard query and presence cross between the servers.
- **XS2. Dialback:** without client certificates the servers fall back to dialback (XEP-0220), and messages flow both ways.
- **XS3. Remote member in a group:** after the group is opened (`federation_peers: any`) and the contact added, they get an invitation, join the room from their own server, and messages flow both ways.
- **XS4. Refused peers:** a message to a domain on the third-party list is refused with `not-allowed` before any connection.
- **XS5. Push:** `enable` to a self-hosted app server; nothing is pushed while the app is connected; after it disconnects, a new message publishes a notification with the count and the app's secret, and no sender or text.
- **XS6. No private peers:** a peer that resolves to a loopback address is never dialled; the first message fails with `remote-server-not-found`.
- **XS7. Blocking:** after blocking a contact elsewhere (XEP-0191), their messages are refused with `service-unavailable` and not stored, writing to them fails, a household member can't be blocked, and unblocking restores both ways.
- **XS8. A paired server's domain stays on HFCP:** once a server has paired with an HFCP server's domain, an XMPP stream authenticated as that domain can't deliver anything for anyone there, and no remote person is created.
- **XS9. HFCP apps start XMPP chats:** an HFCP app opens a direct chat with an address at a domain that runs no HFCP server, and the person's XMPP app gets the message; an address at a domain whose HFCP server is down is refused, not taken as an XMPP contact.

XMPP components are bridges (spec §14.13; `TestXC1…TestXC12` in `internal/xmpp/component_test.go`, with a fake gateway speaking XEP-0114; no real Slidge):

- **XC1. Handshake:** an unregistered domain gets `host-unknown`; a wrong secret `not-authorized`; the right one `<handshake/>` and the XEP-0356 advertisement (`message`/`outgoing` only); the admin list shows the component connected.
- **XC2. Registration:** `POST /admin/bridges` with an `owner`, `"transport": "xmpp-component"` and a subdomain returns the secret once and no token, its own user `*<net>/<owner>`; the database holds only a hash; a domain outside the XMPP domain, the XMPP domain itself, the groups domain, a missing domain, an unknown transport, a taken domain and non-admins are refused; a new secret drops the live connection and the old one stops working; the server's disco#items lists the gateway.
- **XC3. Direct chats:** a contact's message becomes a message by a bridged user (`kind: "bridged"`, `bridged.net`, display name from the nick) in a direct portal, with `origin.remote_id` from the stanza id; a resend stores nothing; no `xmpp:` user is created; the person's XMPP app sees it from the contact's gateway JID; their answers from an HFCP app and from their XMPP app reach the gateway from their own JID with the HFCP message id; chat states pass through; nothing the contact sent is echoed back.
- **XC4. Edits, retractions, reactions, replies:** both ways, by remote id; read markers go out as `displayed` on the newest bridged message read; an error stanza for a relayed message gives `msg.status` `failed`.
- **XC5. Lock:** a gateway reaching `signal.org` is `middleman`, its party saying "encrypted to the home server"; one reaching `telegram.org` is `compromised`; both `external`.
- **XC6. Its owner only, and act-as:** a contact's message to anyone but the gateway's owner is `service-unavailable` and makes no portal; their XMPP app can discover the gateway but registering is `forbidden`; for the owner a privileged (XEP-0356) message and reaction from the network's own app are stored as theirs and not echoed back; once the owner's reach drops below `open` they are refused; a stanza from another domain is `not-allowed`.
- **XC7. Reach:** a `local` account can't have a bridge (`reach.denied`); a contact's message to it gets the same `service-unavailable` as one to nobody, with no portal; its XMPP app can't use the gateway (`not-allowed`).
- **XC8. Replaced connection:** a second connection ends the first with `conflict` and takes over; a message written while no gateway is connected is sent when it comes back, once; pausing the bridge ends the connection and refuses new ones.
- **XC9. Groups:** on connecting, the server lists the person's rooms on the gateway, asks each room's name, joins as `<person>@<domain>/homewren-gateway` and makes a group portal with that title (`compromised`); participants become bridged members when they speak; the person's messages go to the room as `groupchat`; the room's reflection isn't stored again and its `stanza-id` becomes the message's remote id, so reactions resolve both ways; an XMPP app joining the gateway's room directly is told the group is an HFCP group.
- **XC10. Registering with the gateway:** XEP-0077 and ad-hoc commands from the person's XMPP app reach the gateway from their full JID and the answers come back; the gateway's own chat (login prompts) reaches the XMPP app and isn't stored.
- **XC11. Files:** the gateway gets an upload slot from this server, and its link becomes an HFCP `msg.file`; links to refused hosts in a body are replaced with a note.
- **XC12. Off by default:** no component port without `HOMEWREN_XMPP_COMPONENT_LISTEN`; it must be the loopback or `localhost`, a LAN address only with `HOMEWREN_XMPP_COMPONENT_LAN=on` (and connections from the LAN only then), never `:5347`, `0.0.0.0` or a public address unless `HOMEWREN_XMPP_COMPONENT_ANY_ADDRESS=on`; it needs `HOMEWREN_XMPP=on`; a server without it never answers a component handshake.

A manual check against a real Slidge (not automated, needs Slidge installed; see the README, "XMPP gateways (Slidge…)"): register the gateway, start slidgram pointing at `127.0.0.1:5347` with the secret, allow it in the app, register from Conversations or Gajim, then send and receive in a 1:1 chat and a group.

Reach, contact rules and requests (spec §6.10; `TestRE*`/`TestRQ*` in `internal/api/reach_test.go` and `internal/xmpp/reach_test.go`):

- **RE1. Lookup:** a bare address gives one local option; a paired domain gives HFCP `secure` and XMPP unavailable (`paired`); an open domain running both gives HFCP (preferred) and `xmpp:` options; an unknown person there is `not_found` on HFCP; a domain with no HFCP server gives XMPP preferred; with `local` reach every remote option is `reach.denied`; a bad address is `bad_request`.
- **RE2. Picking the protocol:** against a domain running an HFCP server and XMPP, `bob@d` and `xmpp:bob@d` make two separate direct chats whose members carry `network`, and the other side sees two chats; `hfcp:` never falls back to XMPP.
- **RE3. Outbound reach:** `local` can't start a chat with a remote person; `verified` can with a paired one and not an open-tier one; a group with a `local` member can't take a remote member (`reach.denied` naming them), and a `local` account can't join a group with remote people; a `local` account can't grant a bridge; only admins set reach.
- **RE4. Inbound reach over HFCP:** `/fed/users` answers an out-of-reach account exactly like a nonexistent one; a `verified` account is reachable from a paired server and not from an open-tier one.
- **RE5. Inbound reach over XMPP:** a message to a `local` account gets the same `service-unavailable` as one to a nonexistent account; ping and vCard get `service-unavailable`; presence gets nothing; the account itself can't send over XMPP (`not-allowed`).
- **RE6. Lowering reach:** the account leaves conversations now out of reach (hosted here and replicas), `left` lists them, and the other server sees `member.removed`.
- **RE7. Migration:** existing XMPP contacts and the `addr`/`by` of their events get the `xmpp:` key; HFCP people and local accounts are untouched; reach defaults to `open`.
- **RQ1. XMPP stranger:** the sender gets no error; the chat is in `/requests` with a preview and `request.new`, not in the list; no presence or vCard; accepting shows it with the message and answers flow; declining hides it and later messages aren't stored; at most 20 messages are held.
- **RQ2. HFCP stranger:** an open-tier person's chat is a request with `request.new` and no message events; writes and read markers fail while held; accepting writes `conv.created` and `request.removed`, and answers reach the stranger; a declined request stays hidden and can't be accepted.
- **RQ3. Rules:** refusing strangers looks like no account to a server that hasn't met the person; an allowlisted address, a domain entry and a paired person get through; a contact gets through with `paired: false`; once refused, a stranger's chat is invisible; bad rules are `bad_request`. Over XMPP, an allowlisted JID is delivered and `strangers: refuse` answers like a nonexistent account.
- **RQ4. Groups:** an open-tier host adding someone is a request; accepting with `allow: "addr"` lets that host's next group straight in; a household member's add never is; a replica that admits someone outside a local member's reach makes that member leave on both servers.

Security review fixes, part 1 (spec §6.10, §6.11, §12, §14; `TestSEC1…` in `internal/api/security_test.go` and `internal/xmpp/security_test.go`):

- **SEC1-C1. Replica hijack:** a stranger server's snapshot of two household members, of a household member with a paired server's person, of a group without the host's people, or of a "direct" that isn't a pair is refused. A replica holding the pair's direct key is never reused for the household's own chat. In a direct replica, messages "from" our people (not forwarded by us) or from a third server are dropped, and the host's person's are stored.
- **SEC1-H1. Bridged people and bots unreachable:** over HFCP, a bridged person and a bridge's user answer exactly like a missing user, and a replica never takes in one of this server's bridged people. Over XMPP, even after a ping, a message, ping or vCard to a bridged person or a bot gets the missing-account answer, presence is dropped, and nothing reaches them.
- **SEC1-H2. Reach on accept:** after an admin lowers reach, a stranger's request from outside it can't be accepted and is gone from `/requests`.
- **SEC1-H3. First sight of a replica:** a verified-reach member added to a group that already holds an open-tier stranger is refused and leaves on the host.
- **SEC1-H4. Remote adds look like nobody:** a remote adder gets the same 404 for an out-of-reach, refusing or disabled account as for a missing one. A stranger's add of a household person shows no one else anything until they accept, then everyone (the host and the adder's server) sees them. A household member still gets `reach.denied`.
- **SEC1-M2. Held members get no typing, ephemeral messages or calls,** and send none.
- **SEC1-M3. Roster:** household people under "Household" with `both`; a bridged direct partner without that group; bots and held strangers absent.
- **SEC1-M4. Request cap over HFCP:** a stranger's 25 messages leave 20 in the replica.
- **SEC1-Low.** `/fed/users` refuses an `as` with a scheme, and a missing user takes at least the floor time. A bridge can't use `/lookup`, itself or acting as someone.
- **SEC1 §6.11. External links serve the household:** a direct chat between a bridged person and a remote one, or between two remote people, is refused. A bridged person can't own a group. The last household owner can't leave a federated group with remote members until it is locked.

Security review fixes, part 2 (spec §5.4, §6.11, §10.7, §11, §14.13; `TestSEC2…` in `internal/api/sec2_test.go`, `internal/api/proxy_internal_test.go`, `internal/xmpp/sec2_test.go`, `internal/thirdparty`, `internal/tlsbind`, `internal/sealed`; Android `SecurityLockTest`):

- **SEC2-M1. Portal server levels:** a bridged room with people on `discord.com` is red, on `signal.org` or `matrix.org` amber while the room is end-to-end encrypted and red when it isn't (or the bridge hasn't said, for a federated bridge), on a big-tech server red. A Matrix account on matrix.org follows the same rule (owner, 2026-12-15).
- **SEC2-M5. Gateway invitations:** an invitation from an allowed contact joins; with `requests` the portal waits in Requests and the server joins only after Accept; with `refuse` nothing is made; a room's messages alone make no portal.
- **SEC2-M6. Owner below open reach:** once an admin lowers the gateway owner's reach, the gateway gets `unavailable` at once, their presence no longer goes to it, and its messages to them are refused like ones to nobody.
- **SEC2-M7. No enumeration:** a person without a grant, below `open`, or missing all answer `service-unavailable` with no text.
- **SEC2 component LOWs:** an iq result nobody asked for is dropped; a refused stranger's `subscribe` isn't accepted; mixed-case links to refused hosts are removed.
- **SEC2-M8. Proxy sighting:** an unauthenticated `Cf-Ray` changes no lock; one signed-in device once doesn't either; two devices, or one device three times over a minute, do. `deploy/Caddyfile` strips every listed proxy header.
- **SEC2-M9. Admin entries:** an entry softer than a built-in one (on the host or a parent) is `forbidden`; an unknown category refuses; full-width and Unicode-dot forms of a refused host match it.
- **SEC2-M10. TLS check fails closed:** with a pinned key, a stripped or invalid signature, another host, a time 5 minutes off, `server` over TLS 1.2 or without a binding, `proxy` without pins, and `none` over TLS are red, in Go and on Android.
- **SEC2 padding:** a message just under the limit pads to the top bucket.
- **SEC2-M11. Bot row lock:** changing a bot's reads and adding it to a group wait for each other's lock on the bot's row.
- **SEC2 bot LOWs:** a deleted bot's token can't act as a person; a private answer and an ack don't reach someone who left; a failed sign-in as a bot takes as long as one as a person.
- **SEC2 §6.11 external relay:** a bridge gets `not_found` for a portal whose owner declined and its feed leaves it out; a component relays nothing, either way, for a group with no local owner; a bot with `reaches` can't act in a group no household person owns, and a bot without them can.

Bridges profile (spec §10; one owner per bridge since 2026-12-15, docs/09-DECISIONS.md; `TestB1…TestB25` in `internal/api/bridges_test.go` and `bridges_owner_test.go` with a fake bridge; the bridges' own end-to-end tests are in `internal/bridges/matrix` and `homewren-bridges/discord`, and the shared suite in `homewren-bridges/conformance`):

- **B1. Setting up:** an admin sets up a bridge for a named owner (`POST /admin/bridges {owner, …}`) and gets its token once; its own user is `*<net>/<owner>`, a bot whose `bot.owner` is the owner; a second bridge for the same owner and network is `conflict.username`; a missing owner, a `prefix`, a missing `federated` or a non-admin are refused; usernames containing `/` or `*` are refused for people, admin-made accounts and bots; others can't see, look up or add `*discord/alice`, and it isn't in `GET /users`; discovery lists the `bridges` profile but no bridges; `GET /me/bridges` lists only your own, `GET /admin/bridges` all; another person's bridge is `not_found`; the owner's new token replaces the old at once; a paused bridge is refused until resumed; deleting frees the network for a new bridge.
- **B2. Bridged people:** `PUT /bridge/users/discord%2F1001` creates (`201`) then updates (`200`) `discord/1001` with `kind: "bridged"` and `bridged: {net, remote}`; `GET /bridge/users/{addr}` and `?remote_id=` find one person, and there is no listing; `remote_id` is unique per network; another network, `*…`, whitespace, `@` inside, or an empty id are refused; case and a leading `@` don't make a new person; bridged people can't sign in and aren't in `GET /users`.
- **B3. Acting as:** `HFCP-Act-As` works only in the bridge's own portals while its owner is a current, unheld member: as the owner (portal actions only) or a bridged person of its network; never as another household member, never outside a portal (`GET /me` included), never after the owner left; another token sending the header gets `bridge.act_as`; the denied endpoints (auth, password, devices, admin, calls, `/users`, `/me/bridges`, `/lookup`) are `forbidden` for the bridge; it can't put other people in a portal, or name another owner.
- **B4. Portals:** `POST /bridge/conversations` (owner implicit) creates (`201`) then returns (`200`) a portal by `remote_id`; it is `tier: "external"`, its lock is `compromised` with a party `kind: "bridge"` naming discord.com, its `features` are narrowed to what the bridge declares (no `read`, `search` kept), and `bridges` lists it; a direct portal pairs its owner with exactly one bridged user, and the owner opening a direct chat with that user finds the portal.
- **B5. Remote messages:** a send with `origin` and a `txn` from the remote id carries `origin` and `sent`; a retry returns the same message; reusing `remote_id` is `conflict.txn`; another network's `origin` or a person's `origin` is refused; a bridged user who joined later may reply to an earlier message; lookup by remote id; edits, reactions, read and deletes as the bridged user.
- **B6. The bridge's feed:** covers its portals, not others; it wakes on WebSocket; it sees `from.device` and `txn` of what it sent; search is bounded to what it can read.
- **B7. Household protection and labelled relay:** people can't add bridged people to household chats or create groups with them (`forbidden`), nor add someone else's bridge user (`not_found`); another household member joins a portal only once the bridge declares `relays_household` (`PATCH /bridge`; `forbidden` before, and the owner can't set it); the bridge then gets their messages to relay; once the owner leaves, the bridge sees nothing more of the portal.
- **B8. Backfill:** imported messages come before the first live one, carry `origin.imported`, don't count as unread, a retried batch returns the originals, and importing after a live message is `conflict.import`.
- **B9. Delivery status:** `POST /bridge/messages/{id}/status` emits `msg.status` to the conversation.
- **B10. Rate limits:** past its burst a bridge gets `rate_limited` with `retry_after` and a `Retry-After` header.
- **B11. Deleting a bridge:** its bridged people leave its portals with `member.removed`, its token stops working, messages stay, the bridged people stay (shared), and a new bridge for the network takes `*<net>/<owner>` again.
- **B12. Lock levels:** a federated bridge names each remote server; a big-tech server makes it `compromised`; a bridge or server behind a decrypting tunnel (ngrok HTTP) is `compromised` and behind a passthrough one (Tailscale) `middleman`; changing `reaches` recomputes the lock with `conv.updated`.
- **B13. Files:** the bridge uploads and sends files as its users; it downloads what people send in its portals and nothing from conversations it isn't in.
- **B15. The bridge's device:** `GET /bridge` and `PATCH /bridge` name the device in `from.device` of the bridge's sends.
- **B16. Remote IDs of household messages:** a `sent` status with `remote_id` lets the bridge find the household's message by it; the same ID again is fine; another ID, an ID a bridged message has, a bridged message, or `failed` with an ID are refused.
- **B17. Moderation deletes:** the bridge, as itself, deletes a bridged user's message in its portal (people see `msg.deleted`); not a household member's message, and not in another owner's portal, though the bridged person is the same.
- **B18. Invitations as requests:** a portal with `invited_by` is ordinary by default; with `strangers: requests` for the bridge's network the owner's membership is held (`GET /requests`, `request: "pending"` for the bridge, which can't act as them in it), accepting or declining sends `bridge.request` to the bridge, and a declined portal shows to it only as `request: "declined"`; without `invited_by` such a portal is `reach.denied`; with `refuse` nothing is created.
- **B19. Owner scoping:** the bridge's feed, `/sync`, `/conversations`, search and reads show only its owner's portals: never another household member's direct chats or groups (`not_found` by id).
- **B20. Starting a chat with `net/…`:** `POST /conversations {target: "discord/<id>"}` (or a direct chat with `discord/<id>`) writes `bridge.open` to the owner's bridge only and returns the portal it opens; again returns the same one; the bridge's `bridge.not_found` (404), `bridge.not_allowed` (403), `bridge.unreachable` (502) and `bad_request` reach the person with its message; no answer in time is `bridge.offline` (503); no bridge for the network is `bridge.none` (404); a pending bridge is `bridge.pending` (403); a malformed target is `bad_request`; the owner's contact rules still apply (`reach.denied`); bridges can't open chats. The answer endpoint takes only a waiting request of the same bridge (`not_found` otherwise, answered once), a portal of its own with the owner in it, or a listed error code.
- **B21. Lookup of `net/…`:** one option with `trust: "bridge"`, the owner's bridge (id, name, user, level), and the lock a new portal starts with (federated networks fail closed); `bridge.none` without a bridge, `bridge.offline` when paused, `reach.denied` below open reach; `q` works as `addr`; plain names still look up local people.
- **B22. Shared bridged people:** two owners' bridges for one network use the same `matrix/dave:remote.example`, but neither can post as Dave, the owner, or anyone in the other's portal, nor read it; each sees only its own portal; `remote_id` belongs to the network.
- **B23. Approval:** a person's bridge reaching a refused host waits (`needs_approval`, its token gets `bridge.pending`, lookup and open-chat say `bridge.pending`) until an admin sets `allow_refused`; only admins may; the owner changing `reaches` needs approval again; unrefused hosts need none; an admin's own bridge is approved with `allow_refused` at creation and pending without it.
- **B24. `%2F` in paths:** `PUT`/`GET /bridge/users/matrix%2Fbob%3Aexample.org` and removing members by escaped address work for the bridge and the owner; an unescaped `/` is another route.
- **B25. Migration 0015:** on a database from before it, a bridge with exactly one granting person gets them as owner and `*<net>/<owner>`; one with none or several, or a second one for the same owner and network, is paused without an owner, with a note and `*<net>/!<id>`; `mx.`/`dc.`/`sg.` people become `matrix/…`, `discord/…`, `signal/…`, a second person with the same address keeps `~2`, and `bridge_grants` is gone; the server loads it and an admin can name an owner.

Bots profile (spec §11; `TestBOT1…TestBOT9` in `internal/api/bots_test.go` with a bot that is just an HTTP client holding its token; the household bot's own end-to-end test is in `homewren-bridges/bots/lists`):

- **BOT1. Making bots:** `POST /bots` returns the bot once with an `hfcp_bot_` token; the bot is a User with `kind: "bot"` and `bot.owner`; taken names, names with `/` or `*` (bridged addresses) and bad `reads` are refused; a bot can't sign in with a password; only the owner manages it, and a new token replaces the old at once; `GET /users` shows public bots and your own, not other people's private ones; discovery lists the `bots` profile, the `bots` feature and `bots.create`; `everyone`, `admins` and `off` are enforced; a bot's token is `forbidden` on account, admin, push, people, request and bot-management endpoints.
- **BOT2. Joining:** only a group's owner adds a bot, and a private bot only its owner; `member.added` carries the bot's `reads` and `reaches`; a bot can't add, remove, rename, create groups or call, can leave, opens direct chats only with its owner or people it shares a conversation with, and deletes only its own messages; a bot that reaches a refused host waits for an admin's `allow_refused`, makes its conversations red, and leaves them when the approval is taken back or when its owner adds a refused host.
- **BOT3. What a bot reads:** a `mentions` bot in a group gets messages that mention it, replies to it, its own messages and their edits and deletes, reactions only to its own messages, conversation and membership events, and no read markers or typing; an edit adding a mention later doesn't send the message; history, search, `GET /messages/{id}`, reactions and `last_message` follow the same filter; shared history stays hidden; in a direct chat it reads everything; a `reads: "all"` bot reads every message from when it joined; `reads` can't change while it is in a group.
- **BOT4. Commands:** bad declarations are refused; `commands.updated` reaches the conversation; `GET /conversations/{id}/commands` lists them; options are checked (required, types, choices, a `user` in the conversation, no unknown ones); `interaction.new` reaches the bot alone; a retried `txn` returns the same interaction and a reused one is `conflict.txn`; only that bot answers; `ack` sends `interaction.updated` to the invoker; a private answer reaches only the invoker and isn't stored; an answer carries `interaction` and a retry returns it; after 15 minutes the answer is `not_found`, and after a day the event keeps only its id.
- **BOT5. Buttons:** only bots send `actions`, and bad ones are refused; people press them and the bot gets `interaction.new` with `kind: "action"`; bots can't press; `update` edits the message and can remove the buttons; deleting the message purges them.
- **BOT6. Lock:** a bot that reaches nothing is a `local` party and leaves the lock `local`; reaching a host is `platform`, a passthrough relay `middleman`, a decrypting tunnel `compromised`; `bots` lists them; changing `reaches` emits `conv.updated`; bots don't change `tier` or narrow `features`.
- **BOT7. Rate limits:** past a burst of 5 messages in a conversation, a bot gets `rate_limited` with `retry_after` and `Retry-After`; another conversation has its own budget, and it recovers after a second.
- **BOT8. Webhooks:** a webhook needs the bot in the conversation; JSON and `text/plain` posts appear from the bot; a wrong secret is `not_found`; listing hides URLs; removing the bot from the conversation deletes its webhooks there.
- **BOT9. Admin and deleting:** `GET /admin/bots` is for admins; disabling stops the token while the bot stays, silent, and can't be added elsewhere; deleting makes it leave with `member.removed` and `conv.updated`, its token stops, its messages stay, its name stays taken and it can't be added again.

Presence profile (spec §6.12; `TestP1…TestP6` in `internal/api/presence_test.go`, `TestA52`/`TestA52b` in `internal/xmpp/xmpp_test.go`, unit tests in `internal/hub/presence_test.go`):

- **P1. Basics:** a socket that sends a presence op gets `presence.snapshot`; another person's socket connecting shows them online, `active: false` idle, closing it offline after the linger, and a reconnect within it shows nothing; `GET /presence` agrees; nothing about presence is in the event log.
- **P2. Status:** `PUT /me/status` dnd, idle and invisible win over activity (invisible shows offline but still sees everyone); your own devices get `status` at once, others never see it; another device reads it; an expiry returns to automatic; the WebSocket op sets it too; bad statuses and expiries are `bad_request`.
- **P3. Mobile:** a device that logged in with `platform: "mobile"` shows `mobile: true` while only phones are in use; a computer in use makes it plain online; idle has no phone mark; a bad platform is `bad_request`.
- **P4. Visibility:** bots and bridges get `forbidden` (REST and op); a bridge's own user is online to its owner only while its feed polls, and `connected` on the Bridge object follows; the directory and `GET /admin/users` list no bridge accounts or bridged people.
- **P5. Ops:** a bad platform is `bad_request`; a burst of presence ops is `rate_limited`.
- **P6. Quiet pushes:** a person in do not disturb gets pushes with `quiet: true` and normal urgency, others unchanged, and normal pushes again after.
- **A52b. XMPP:** XMPP `away`/`xa`, `dnd`, CSI inactive and unavailable map to idle, dnd, idle and offline for HFCP apps; HFCP activity and chosen status reach XMPP apps from `<user>@<domain>/hfcp`, and probes are answered with it.

Status outside the server (spec §6.12, §10.3, §12.10, §14.3; `TestMS1…TestMS7` in `internal/api/mirror_test.go`, `TestMX1`/`TestMX2` in `internal/xmpp/mirror_test.go`, `TestOwnerPresenceOut…` in `internal/bridges/matrix/presence_out_test.go`):

- **MS1. States:** online, idle, dnd and offline reach a paired server; invisible sends the same as offline.
- **MS2. The lock worsens:** a proxy seen in front of the peer (amber or red) gets one `offline` and nothing after.
- **MS3. Never over red:** a connection that is red from the start never gets anything; nor does a chat with a bad path.
- **MS4. The switch and strangers:** switching off sends `offline` once; no accepted chat, no status.
- **MS5. Retry and stop:** a failed send is repeated with the latest state; stopping the server says offline.
- **MS6. Between two servers:** Bob sees Alice's status, only people in a chat with her do, and a server can't report anyone else's people.
- **MS7. Bridges:** a bridge learns its owner's status only if its lock allows it.
- **MX1. XMPP contacts elsewhere** see the combined presence from the resource `hfcp`; invisible is `unavailable`; the switch works.
- **MX2. Gateways:** a yellow gateway gets its owner's combined presence, a red one never.
- **Matrix:** states map to `online`, `unavailable` and `offline`; a room with a listed server silences it; stopping, and starting after a crash, says offline.

Children's accounts (spec §6.13; `internal/api/children_test.go`, `internal/xmpp/children_test.go`, `internal/store/quiet_test.go`):
- **KD1. Marking:** only an admin marks an account, with a stage and guardians; a guardian changes it and nobody else can; the child reads the rules and the log; self-registration is closed; it can be ended.
- **KD2. A stranger writes** (HFCP, XMPP): the guardians are asked without the text, the child hears only that someone waits; approve, not now, block; family only asks nobody.
- **KD3. The child writes to someone new** (HFCP, XMPP): `approval.needed`, and no other server is contacted before the yes.
- **KD4. Groups:** adding someone new beside a child, or a child beside someone new, needs approval; a group elsewhere waits; someone joining there hides it until answered.
- **KD5. Stages:** friends of approved groups, paired servers, near-adult; a stricter stage closes what it no longer allows.
- **KD6. Bridges and bots:** a portal waits, invited or not; opening one asks; a bridge can't add anyone new; bots that reach out need approval.
- **KD7. Quiet hours:** no sending, editing, reacting or calling, nothing rings or is pushed, here and across servers; guardians and "always" people excepted; lifted for a night; weekends and clock changes.
- **KD8. Trusted adult:** no ordinary setting blocks or silences them, by any route; a guardian or admin removes them at once by a separate request; the child is told who and when, whatever changes later, and can ask for someone else.
- **KD9. Existing chats** are hidden, asked about and come back whole.
- **KD10. A shared phone line:** a child calls, and is passed, only approved numbers.
- **KD11. Calls** with everyone, only home and always reachable people, or off: starting, ringing and joining, here, across servers, over XMPP and on a phone line. Guardians and the trusted adult always get through, and messages aren't affected.

Account limits (spec §6.15; `internal/api/limits_test.go`, `internal/xmpp/limits_test.go`):
- **LI1. Reach `servers`:** other servers and XMPP, but no bridge, either way round.
- **LI2. New people a day:** counted before another server is asked; people already known, and answers, are free; 0 means only answering.
- **LI3. Messages an hour** outside, here and in chats hosted elsewhere, a bot's as its owner's; chats at home aren't counted.
- **LI4. Attachments** at home only or not at all, for any account and for a child: sending, opening, the signed link, the blocked mark, and back again.
- **LI5. Calls** at home only or not at all: starting, ringing and joining.
- **LI6. Bots and bridges off,** wrong values, and what new accounts start with.
- **LI7. XMPP:** the same limits for someone using an XMPP app.

## Definition of done
All acceptance tests pass, `go vet` and `go test ./...` are clean, `docker compose up` (or `podman-compose up` on the dev laptop) starts a working server from scratch, and the README says how to run it.
