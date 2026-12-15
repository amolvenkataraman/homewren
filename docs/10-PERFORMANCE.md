# Performance

Measured 2026-12-14 with `tools/loadtest` on the dev laptop (Intel i7-9750H, 6 cores / 12 threads, 32 GB, NVMe; Postgres 16 in Podman on the same machine). hcpd ran over TLS 1.3 (self-signed P-256 certificate), pinned with `taskset` and `GOMAXPROCS` to 1, 2 or 4 cores; the load generator ran on other cores. Postgres was not pinned, so the message figures include its CPU time outside hcpd's limit.

## Results

| Scenario | 1 core | 2 cores | 4 cores |
|---|---|---|---|
| Download, 16 clients, one 20 MB file | 9.6 Gbit/s | 18.3 Gbit/s | 26 to 28 Gbit/s |
| Upload, 8 clients, distinct 4 MB files (hashed and written to disk) | 1.6 to 1.7 Gbit/s | 2.8 Gbit/s | 3.1 to 3.5 Gbit/s |
| Send, 32 clients, nobody listening | 580 to 610 msg/s (hcpd at 40% CPU) | 650 msg/s | 510 to 640 msg/s |
| Fan-out: 50-member group, 100 open WebSockets, 8 senders | 12,400 to 13,300 deliveries/s, ~50 Mbit/s of event frames | — | 18,200 deliveries/s, 68 Mbit/s; delivery p50 52 ms, p99 81 ms |
| Login storm, 48 at once (argon2id, 64 MiB each) | 7 logins/s | — | 20 logins/s |
| Idle WebSockets | 2,000 to 5,000 open at 0.0% CPU | | |

Per CPU-second of hcpd time: about 9.7 Gbit of downloads, 2 Gbit of uploads, 1,400 messages written, or 17,000 WebSocket deliveries.

Sending is bound by Postgres (one transaction per message with the `event_seq` row lock), not by hcpd's CPU; more cores don't help it. Uploads are bound by SHA-256 and the disk write. Downloads are mostly TLS encryption.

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
Measured 2026-12-14 on the same laptop, hcpd not pinned: a 3-person group video call in three headless Chromium browsers (Alice, Bob, Charlie; Chromium's fake camera from a 640×480 file or its built-in pattern, and its fake microphone), media through hcpd's own SFU on the loopback, UDP. Each browser sends one Opus and one VP8 stream and receives the other two of each.

| | |
|---|---|
| hcpd CPU (`top`, six 5-second samples) | 5.4% to 8.9% of one core, average 6.9% |
| hcpd memory (RSS, whole process, after the call tests) | 47.7 MiB |
| Each browser received, ~45 s in | ~3,640 audio and 2,500 to 3,300 video packets, 1,080 to 1,270 decoded frames |

The fake camera's low bitrate makes this a floor, not a ceiling: real cameras at 720p send several times as much video, and an SFU's CPU grows with packets forwarded (people × (people − 1) streams). The Go tests (`internal/sfu`, `TestA37CallsMedia*`) forward synthetic RTP at about 50 audio and 225 video packets a second per person with 96 to 99% delivered, over UDP and over ICE-TCP.

## Fixes the load test led to

- **Password hashes are capped at 2 at a time** (`internal/auth`). Each argon2id hash takes 64 MiB, and 48 simultaneous logins pushed hcpd to 3.66 GB, enough to kill a small home server. With the cap the peak is 337 MB and throughput drops only from 22 to 20 logins/s on 4 cores, because each hash already uses 2 cores. Stored hashes with absurd cost parameters (memory over 1 GiB, more than 16 passes) are rejected instead of run.
- **Freed hash memory goes back to the OS** 5 seconds after the last hash. Before this, hcpd stayed at about 280 MB after a burst indefinitely.
- **WebSocket wakes are coalesced** for 10 ms, so a busy group costs one events query per socket per batch rather than per message.
- **The database pool defaults to 16 connections** (pgx's default is 4 on a 4-core box). Override it with `?pool_max_conns=N` in `DATABASE_URL`.

After the last two, fan-out on 4 cores went from 4,800 to 18,200 deliveries/s and delivery p99 from 280 ms to 81 ms.

## Running it

```
podman exec hcp-db psql -U hcp -c "CREATE DATABASE hcp_load"
tools/dev-cert.sh
GOMAXPROCS=1 HCP_AUTH_BURST=100000 HCP_LISTEN=127.0.0.1:18443 HCP_TLS_CERT=cert.pem HCP_TLS_KEY=key.pem \
  DATABASE_URL='postgres://hcp:hcp@localhost:5432/hcp_load?sslmode=disable' taskset -c 0 ./hcpd &
taskset -c 6-11 go run ./tools/loadtest -base https://localhost:18443 -pid $! -dur 15s
```

Use a throwaway database: the test creates hundreds of accounts. `HCP_AUTH_BURST` lifts the login rate limit so it can. Scenarios are picked with `-only logins,send,fanout,upload,download,idle`.
