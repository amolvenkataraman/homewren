# Performance

Measured 2026-12-14 with `tools/loadtest` on the dev laptop (Intel i7-9750H, 6 cores / 12 threads, 32 GB, NVMe; Postgres 16 in Podman on the same machine). homewren ran over TLS 1.3 (self-signed P-256 certificate), pinned with `taskset` and `GOMAXPROCS` to 1, 2 or 4 cores; the load generator ran on other cores. Postgres was not pinned, so the message figures include its CPU time outside homewren's limit.

## Results

| Scenario | 1 core | 2 cores | 4 cores |
|---|---|---|---|
| Download, 16 clients, one 20 MB file | 9.6 Gbit/s | 18.3 Gbit/s | 26 to 28 Gbit/s |
| Upload, 8 clients, distinct 4 MB files (hashed and written to disk) | 1.6 to 1.7 Gbit/s | 2.8 Gbit/s | 3.1 to 3.5 Gbit/s |
| Send, 32 clients, nobody listening | 580 to 610 msg/s (homewren at 40% CPU) | 650 msg/s | 510 to 640 msg/s |
| Fan-out: 50-member group, 100 open WebSockets, 8 senders | 12,400 to 13,300 deliveries/s, ~50 Mbit/s of event frames | — | 18,200 deliveries/s, 68 Mbit/s; delivery p50 52 ms, p99 81 ms |
| Login storm, 48 at once (argon2id, 64 MiB each) | 7 logins/s | — | 20 logins/s |
| Idle WebSockets | 2,000 to 5,000 open at 0.0% CPU | | |

Per CPU-second of homewren time: about 9.7 Gbit of downloads, 2 Gbit of uploads, 1,400 messages written, or 17,000 WebSocket deliveries.

Sending is bound by Postgres (one transaction per message with the `event_seq` row lock), not by homewren's CPU; more cores don't help it. Uploads are bound by SHA-256 and the disk write. Downloads are mostly TLS encryption.

The 2- and 4-core send and fan-out figures were taken before the two fixes below.

## Memory

| State | RSS |
|---|---|
| Just started | 80 MB |
| After a load scenario ends | 30 to 40 MB |
| Peak while sending, fanning out or transferring files | 170 to 275 MB |
| Each open idle WebSocket | 4 to 33 KB (two runs; at most ~160 MB for 5,000) |
| Peak during the login storm | 337 MB (was 3.66 GB before the hash cap) |

## Calls (in-process SFU)
Measured 2026-12-14 on the same laptop, homewren not pinned: a 3-person group video call in three headless Chromium browsers (Alice, Bob, Charlie; Chromium's fake camera from a 640×480 file or its built-in pattern, and its fake microphone), media through homewren's own SFU on the loopback, UDP. Each browser sends one Opus and one VP8 stream and receives the other two of each.

| | |
|---|---|
| homewren CPU (`top`, six 5-second samples) | 5.4% to 8.9% of one core, average 6.9% |
| homewren memory (RSS, whole process, after the call tests) | 47.7 MiB |
| Each browser received, ~45 s in | ~3,640 audio and 2,500 to 3,300 video packets, 1,080 to 1,270 decoded frames |

The fake camera's low bitrate makes this a floor, not a ceiling: real cameras at 720p send several times as much video, and an SFU's CPU grows with packets forwarded (people × (people − 1) streams). The Go tests (`internal/sfu`, `TestA37CallsMedia*`) forward synthetic RTP at about 50 audio and 225 video packets a second per person with 96 to 99% delivered, over UDP and over ICE-TCP.

## Fixes the load test led to

- **Password hashes are capped at 2 at a time** (`internal/auth`). Each argon2id hash takes 64 MiB, and 48 simultaneous logins pushed homewren to 3.66 GB, enough to kill a small home server. With the cap the peak is 337 MB and throughput drops only from 22 to 20 logins/s on 4 cores, because each hash already uses 2 cores. Stored hashes with absurd cost parameters (memory over 1 GiB, more than 16 passes) are rejected instead of run.
- **Freed hash memory goes back to the OS** 5 seconds after the last hash. Before this, homewren stayed at about 280 MB after a burst indefinitely.
- **WebSocket wakes are coalesced** for 10 ms, so a busy group costs one events query per socket per batch rather than per message.
- **The database pool defaults to 16 connections** (pgx's default is 4 on a 4-core box). Override it with `?pool_max_conns=N` in `DATABASE_URL`.

After the last two, fan-out on 4 cores went from 4,800 to 18,200 deliveries/s and delivery p99 from 280 ms to 81 ms.

## Running it

```
podman exec homewren-db psql -U hfcp -c "CREATE DATABASE hfcp_load"
tools/dev-cert.sh
GOMAXPROCS=1 HOMEWREN_AUTH_BURST=100000 HOMEWREN_LISTEN=127.0.0.1:18443 HOMEWREN_TLS_CERT=cert.pem HOMEWREN_TLS_KEY=key.pem \
  DATABASE_URL='postgres://homewren:homewren@localhost:5432/homewren_load?sslmode=disable' taskset -c 0 ./homewren &
taskset -c 6-11 go run ./tools/loadtest -base https://localhost:18443 -pid $! -dur 15s
```

Use a throwaway database: the test creates hundreds of accounts. `HOMEWREN_AUTH_BURST` lifts the login rate limit so it can. Scenarios are picked with `-only logins,send,fanout,upload,download,idle`.

## Bridges

Measured 2026-12-15 on the same laptop (load average 2 to 4 from other work), with `tools/loadtest`'s `bridge-*` scenarios (`tools/loadtest/bridges.go`, how to rerun in `tools/loadtest/README.md`). The Discord bridge and the Matrix gateway (`../homewren-bridges`, the gateway built with `-tags goolm`) ran between homewren and two fake networks: `fakediscord` (Gateway, REST, CDN) and a fake homeserver whose remote people are real mautrix clients, with Olm/Megolm in encrypted rooms. Everything was on loopback; nothing contacted Discord or a Matrix server.

**Method.** homewren over TLS 1.3 (self-signed P-256), `GOMAXPROCS=1`, pinned to CPU 2. Each bridge process `GOMAXPROCS=1`, pinned either to the same CPU 2 (**shared**: homewren and every bridge on one core) or to CPU 3 (**own core**). The fakes ran on CPUs 0,6 and 1,7, the load tool on 4,5,10,11, Postgres unpinned. Every run had a fresh throwaway database. homewren's bridge rate limit was raised (`HOMEWREN_BRIDGE_RATE`/`HOMEWREN_BRIDGE_BURST` = 100000) except where noted. Each portal had its owner plus 2 household members holding WebSockets, and 5 remote people. Messages carry `t=<send time> k=<id>`: latency is from asking the fake network (or homewren) to send until the owner's WebSocket (or the fake network) has it, and `k` counts lost and duplicated messages. CPU is from `top` (TIME+), RSS from `ps`. "ms/msg" is CPU time per message relayed.

Across every run below, 0 messages were duplicated. The only losses were to the homewren race described under fixes, before it was fixed.

### Capacity: one owner, Discord and Matrix at once (4 portals each)

Offered is per network for 15 s; msg/s is both networks together.

| Offered per net | | In, shared | In, own core | Out, shared | Out, own core |
|---|---|---|---|---|---|
| 50/s | msg/s | 100 | 100 | 100 | 100 |
| | p50 / p99 | 16 / 58 ms | 16 / 63 ms | 20 / 48 ms | 15 / 35 ms |
| 100/s | msg/s | 199 | 199 | 187 | 194 |
| | p50 / p99 | 71 / 291 ms | 68 / 335 ms | 143 ms / 1.1 s | 93 / 472 ms |
| 200/s | msg/s | 195 | 175 | 126 | 143 |
| | p50 / p99 | 6.7 / 16 s | 9.5 / 19 s | 15 / 32 s | 15 / 26 s |

CPU per message at 100/s, shared:

| Direction | homewren | Discord bridge | Matrix gateway |
|---|---|---|---|
| In | 1.36 ms | 0.58 ms | 1.39 ms |
| Out | 1.56 ms | 0.47 ms | 2.23 ms |

At 100/s per network the core is about 45% busy. RSS:

- homewren: 27 to 28 MB.
- Discord bridge: 16 MB.
- Matrix gateway: 18 to 23 MB.

Each bridge tops out near 100 msg/s per direction, and **it is not CPU that stops it**. At 200/s offered the shared core is still half idle: homewren 27%, Discord 6%, Matrix 16%. Each bridge relays one message at a time. Every message is one round trip to homewren, including its Postgres commit, plus the bridge's own synced write, so roughly 10 ms each, whatever the CPU. A core of its own doesn't help for the same reason.

### Matrix: encrypted rooms vs unencrypted (Matrix only)

| Rate, placement | Plain in | E2EE in | Plain out | E2EE out |
|---|---|---|---|---|
| 50/s, shared: msg/s | 50 | 50 | 50 | 50 |
| p50 / p99 | 18 / 39 ms | 21 / 90 ms | 17 / 34 ms | 20 / 99 ms |
| gateway ms/msg | 2.97 | 3.00 | 6.08 | 5.08 |
| 100/s, shared: msg/s | 100 | 86 | 99 | 100 |
| p50 / p99 | 31 / 93 ms | 682 ms / 3.0 s | 149 / 425 ms | 64 / 183 ms |
| gateway ms/msg | 2.33 | 2.51 | 3.11 | 2.29 |
| 100/s, own core: msg/s | 100 | 90 | 100 | 100 |
| p50 / p99 | 36 / 263 ms | 457 ms / 2.2 s | 53 / 109 ms | 50 / 177 ms |

Megolm adds almost no CPU per message. Its cost shows as a queue: at 100/s, encrypted inbound reaches 86 to 90 msg/s and latency grows. The homeserver counted only `m.room.encrypted` events in the encrypted rooms, from both sides; no plaintext message was seen. At low rates, ms/msg includes the fixed cost of /sync and the feed polls, so it reads high. A first set of encrypted runs was discarded: the fake's remote clients, other than the room's creator, didn't know the rooms were encrypted and sent 80% of the inbound messages in plaintext. The fake was fixed, and the table above is from the rerun.

### Media (2 files/s per network for 15 s, each direction)

All files arrived, with no duplicates.

| Size | In p50 / p99 | Out p50 / p99 | homewren ms/file in / out | Discord ms/file in / out | Matrix ms/file in / out | Bridge RSS peak (D / M) |
|---|---|---|---|---|---|---|
| 100 KB, shared | 44 / 97 ms | 11 / 24 ms | 8.5 / 7.0 | 4.0 / 1.3 | 4.0 / 3.3 | 15 / 17 MB |
| 500 KB, shared | 50 / 72 ms | 14 / 24 ms | 9.2 / 12.3 | 5.7 / 3.0 | 5.7 / 4.0 | 18 / 20 MB |
| 2 MB, shared | 74 / 94 ms | 23 / 35 ms | 14.8 / 24.5 | 11.0 / 6.3 | 9.7 / 7.0 | 26 / 27 MB |
| 2 MB, own core | 75 / 97 ms | 17 / 31 ms | 19.8 / 27.3 | 11.3 / 6.0 | 11.7 / 7.0 | 24 / 31 MB |
| 2 MB, Matrix E2EE, shared | 61 / 161 ms | 24 / 40 ms | 11.7 / 28.7 | — | 13.0 / 13.7 | 28 MB |

A bridge holds each file in memory while relaying it, so RSS grows by about the file size plus a copy. homewren's 2 MB uploads stay well under its own limits.

### Many owners: 9 people, each with a Discord bridge and a Matrix gateway (18 processes, 36 portals)

| | Discord bridge (each) | Matrix gateway (each) | homewren |
|---|---|---|---|
| Idle CPU over 60 s | 0 to 10 ms (≤ 0.02%) | 10 to 40 ms (0.02 to 0.07%) | 0% |
| Idle RSS | 13.6 to 13.8 MB | 15.7 to 16.2 MB | 35 MB with the 18 bridges, against 24 MB for the same 9 people without bridges: about 0.6 MB per bridge feed and its portals |
| All 9 | 124 MB | 144 MB | |

Bursts: every 10 s, each of the 36 portals took 10 messages in and 3 out within a second.

| | In | Out | homewren | Discord | Matrix |
|---|---|---|---|---|---|
| Shared | 1080 of 1080, p50 602 ms, p99 1.4 s | 216 of 216, p50 320 ms, p99 612 ms | 1.48 ms/msg | 0.66 ms/msg | 0.82 ms/msg |
| Own core | 1080 of 1080, p50 651 ms, p99 1.2 s | 216 of 216, p50 328 ms, p99 645 ms | 1.55 ms/msg | 0.66 ms/msg | 0.82 ms/msg |

Before the homewren race fix (below), 8 and 5 of the 1080 were lost.

### Mixed: the household's own load while bridges carry 20 msg/s per network each way

| | Solo household (same day) | With bridges, shared | With bridges, own core |
|---|---|---|---|
| Send, 32 clients | 576 msg/s | 471 msg/s | 516 msg/s |
| Fan-out, 50 members × 2 sockets | 14,526 deliveries/s | 14,554 deliveries/s | 13,448 deliveries/s |

Every bridged message arrived (2,400 of 2,400 each way), but **the bridges were starved**. Bridged latency was:

- p50: about 61 s
- p99: about 99 s

The backlog drained 8 to 9 s after the household scenarios ended. Meanwhile homewren was at 81% and the bridges at 0 to 1% CPU. Each bridge is one sequential client among 30 to 40 concurrent ones, so it gets a small share of homewren's single core. A first set of mixed runs stopped counting before the backlog drained and was redone.

### Recovery: kill -9 a bridge under load (one owner, 4 portals, traffic both ways)

| Bridge, rate, downtime | In: sent, lost, duplicated | In caught up | Out: sent, lost, duplicated | Out caught up |
|---|---|---|---|---|
| Discord, 20/s, 5 s | 600, 0, 0 | 1.9 s after restart | 600, 0, 0 | 1.8 s |
| Matrix, 20/s, 5 s | 600, 0, 0 | 1.2 s | 600, 0, 0 | 1.2 s |
| Discord, 50/s, 10 s | 1500, 0, 0 | 5.5 s | 1500, 0, 0 | 4.6 s |
| Matrix, 50/s, 10 s | 1500, 0, 0 | 4.7 s | 1500, 0, 0 | 4.7 s |

Inbound is checked from HFCP's history and outbound from the fake network's channel, by `k`. Before the catch-up fix (below), the Discord bridge lost every message said in Discord while it was down: 102 of 300 in a 20/s smoke test.

### homewren's default bridge rate limit

The defaults are `HOMEWREN_BRIDGE_RATE=50`, `HOMEWREN_BRIDGE_BURST=300`. With 100 msg/s offered into one Discord bridge, it relays **27 msg/s**: p50 18 s, p99 41 s, no loss. Two things cause this:

- The bridge's own `/events` long-poll spends the same budget as its sends, so a busy bridge pays about 2 requests per message.
- `retry_after` is in whole seconds, so a throttled bridge sleeps a full second at a time.

### Compared with no bridges

| | Native (no bridges) | Bridged |
|---|---|---|
| homewren CPU per message | 0.7 ms (about 1,400 written per CPU-second) | 1.4 to 2.3 ms |
| Bridge process CPU per message | — | 0.5 to 2.3 ms more |
| Capacity on one core | 576 msg/s from 32 clients | about 100 msg/s per bridge per direction (serial) |

The bridged homewren cost covers the act-as request, the bridge's feed and three WebSocket deliveries.

### Built-in Matrix bridge (homewren's own worker, one core)

The same Matrix scenarios, rerun on 2026-12-15 against the Matrix bridge built into homewren (spec §10.10), in place of the external gateway. `tools/loadtest/bridges.sh … -builtin-matrix` with `HOMEWREN_FLAGS=-insecure-plaintext-for-testing` (homewren still serves TLS; the flag only lets the worker reach the loopback `fakehs`). homewren was pinned to CPU 2 and its worker, its child, inherits that pin: **homewren and the bridge share one core**. One worker serves every owner. It talks to homewren over the private Unix socket, outside the bridge rate budget. Other conditions were as above: 4 portals, 3 household WebSockets each, 5 remote people. Every message arrived exactly once.

| Offered (Matrix only) | In: msg/s, p50 / p99 | Out: msg/s, p50 / p99 | Worker ms/msg in / out | homewren ms/msg in / out |
|---|---|---|---|---|
| 50/s, plain | 50, 17 / 349 ms | 50, 7 / 17 ms | 1.09 / 1.39 | 2.24 / 3.04 |
| 100/s, plain | 100, 9 / 23 ms | 100, 14 / 110 ms | 1.01 / 1.39 | 1.77 / 2.76 |
| 200/s, plain | 200, 17 / 36 ms | 199, 20 / 59 ms | 0.78 / 0.87 | 1.44 / 1.86 |
| 50/s, E2EE | 50, 21 / 39 ms | 50, 10 / 71 ms | 1.88 / 2.55 | 2.17 / 3.29 |
| 100/s, E2EE | 100, 19 / 61 ms | 100, 19 / 143 ms | 1.52 / 2.39 | 1.65 / 2.61 |

Compared with the external gateway (tables above):
- **Throughput.** Plain traffic reaches 200 msg/s each way on the shared core. The gateway stopped near 100 msg/s, because it relayed one message at a time. Encrypted inbound at 100/s keeps up: 100 msg/s, p99 61 ms. The gateway managed 86 msg/s, p99 3.0 s. Rooms run in parallel (one lock per room) and each batch's state is one write.
- **CPU.** The worker spends 0.8 to 2.6 ms per message, against the gateway's 2.3 to 6.1 ms. At 200/s the core is about 45% busy (homewren 28 to 36%, worker 15 to 17%).
- **Memory.** Worker RSS is 24 to 25 MB under load (the gateway: 18 to 24 MB). homewren stays at 27 to 29 MB.

| Scenario | Built-in worker | External gateway (above) |
|---|---|---|
| Recovery, 20/s, kill -9 the worker | 600 in and 600 out, 0 lost, 0 duplicated. homewren restarts it after its 1 s backoff, and it caught up at once | 600 and 600, 0 lost, caught up 1.2 s after its restart |
| Mixed, 20/s each way under the household's load | 1,200 of 1,200 each way. Latency p50 42 s / 46 s, p99 52 s / 55 s (in / out). Drained 0.2 s after the household load ended | p50 about 61 s, p99 about 99 s, drained after 8 to 9 s |
| Idle, 1 account (2 portals), 60 s | 10 ms CPU (0.02%), RSS 21.5 MB | 10 to 40 ms, 15.7 to 16.2 MB per gateway |
| Idle, 9 accounts (18 portals), 60 s | 440 ms CPU (0.73%), RSS 27.7 MB, all in one process | 9 gateways, 144 MB together |
| Bursts, 9 accounts | in 540 of 540, p50 62 ms, p99 164 ms. out 108 of 108, p99 211 ms | in p50 602 ms, p99 1.4 s (with Discord too) |

- **Per account when idle:** about 0.8 MB of RSS and about 0.09% of a core (50 ms a minute, mostly its /sync long-poll against the fake) after the first. The first costs the worker's base of about 21 MB.
- **Under the household's full load** the bridge is still starved: homewren's core is saturated and the worker is one more client of it. The rate-limit exemption removes the throttling but can't add CPU. With homewren on one core, a household that needs bridged messages to stay prompt during heavy local traffic needs a second core.

### Bottlenecks found and fixed

1. **Discord bridge state rewrote the whole file, with fsync, on every change** (`homewren-bridges/discord/state/state.go`). The file grows by about 250 bytes per bridged message, so each write got slower.

   | Mappings | Time per write |
   |---|---|
   | 100 | 9.5 ms |
   | 10,000 | 27 ms |
   | 100,000 | 199 ms |

   Before the fix, at 100/s offered on the shared core, inbound relayed 82 msg/s with p50 468 ms, p99 3.2 s and 3.7 ms/msg. At 400/s it fell to 40 msg/s at 10.8 ms/msg.

   Now the state is a snapshot plus an append-only journal (`<state>.journal`, 0600):
   - one synced line per change;
   - folded into the snapshot past 1 MiB;
   - a torn last line is dropped;
   - the v1 file still migrates.

   After: 100 msg/s at 0.58 ms/msg, p50 under 100 ms.
2. **The Matrix gateway saved its whole store after every event** (`homewren-bridges/matrix/internal/gateway/{gateway,hfcp_in,matrix_in}.go`, `internal/store/store.go`). Now:
   - the feed cursor is saved once per batch;
   - message links and handled markers are noted in memory (`Store.Note`) and saved with the batch position;
   - an echo is taken only when one exists.

   Replays are safe because every write is keyed by an event ID or txn. Before, at 100/s: inbound 51 msg/s at 5.0 ms/msg; outbound 21 msg/s at 14 ms/msg, p50 16.8 s. After: 100 and 99 msg/s, at 2.3 and 3.1 ms/msg.
3. **Discord lost messages said while the bridge was down** (`homewren-bridges/discord/bridge/discord.go`, `discordapi/rest.go`). A new Gateway session replays nothing. On READY the bridge now fetches each portal's messages after the newest one it relayed (REST, up to 1,000 per channel) and relays them in order, skipping repeats. The recovery runs above show no losses and no duplicates.
4. **homewren answered 500 when two bridges met the same new person at once** (`internal/store/bridges.go`, `PutBridgedUser`): a check-then-insert race on `users_localpart_key`. Two household members in one Discord server hit it. It now tries once more and finds the row. Test: `TestB2BridgedUserRace`.
5. **The Discord bridge dropped a message on any 500** (`homewren-bridges/discord/hfcp/client.go`). Server errors are now tried 3 more times, after 0.5, 1 and 2 s. Every bridge write is idempotent (txn or PUT). `ensureMember` (`bridge/discord.go`) now treats "already a member" after such a retry as success. Tests: `TestRetryServerErrors`, `TestEnsureMemberAfterCommittedRetry`.

### Not run

- No CPU profile of homewren's bridged-message path.
- No kill -9 of homewren itself under bridge load.
- No recovery test with all 9 owners at once.
- No load of edits, deletes or reactions.
- Only 1-core placements, with no multi-core homewren.

### Running it

See `tools/loadtest/README.md`. It covers building the binaries, `tools/loadtest/bridges.sh` (pinning, throwaway databases, cleanup by PID) and an example per scenario.
