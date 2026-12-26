# loadtest

`go run ./tools/loadtest -base https://localhost:18443 -pid <homewren pid>` measures one homewren. Results and the method are in `docs/10-PERFORMANCE.md`.

## Bridges

The `bridge-*` scenarios (`bridges.go`) run the Discord bridge and the Matrix gateway from `../homewren-bridges` between homewren and two fake networks. Everything stays on loopback; nothing contacts Discord or a Matrix server.

- `homewren-bridges/discord/cmd/fakediscord`: fake Discords (Gateway, REST, CDN), one per bridge, with a control API.
- `homewren-bridges/matrix/fakehs`: a fake homeserver (`internal/fakes`) whose remote people are real mautrix clients, with Olm and Megolm in encrypted rooms.

The tool registers the household (alice, bob, charlie…), creates each owner's bridges with `POST /me/bridges`, and starts the bridges itself, pinned with `taskset` and `GOMAXPROCS=1`, so it can measure them and kill -9 them. Each message carries `t=<unix ns> k=<id>`: latency runs from asking the fake network to send until the other end has it, and `k` is how lost or duplicated messages are counted.

Build everything into one directory, add a certificate, and run `bridges.sh`. Each run gets a fresh throwaway database (`homewren_ltb`, plus `homewren_ltb_mx_<owner>` for the gateways' crypto stores) and drops it afterwards:

```
BUILD=/tmp/ltb; mkdir -p $BUILD
go build -o $BUILD/homewren ./cmd/homewren && go build -o $BUILD/loadtest ./tools/loadtest
(cd ../homewren-bridges/discord && go build -o $BUILD/homewren-discord ./cmd/homewren-discord && go build -o $BUILD/fakediscord ./cmd/fakediscord)
(cd ../homewren-bridges/matrix && CGO_ENABLED=0 go build -tags goolm -o $BUILD/hcp-matrix ./cmd/hcp-matrix && CGO_ENABLED=0 go build -tags goolm -o $BUILD/fakehs ./fakehs)
(cd $BUILD && ../path/to/homewren/tools/dev-cert.sh)

# <tag> <homewren cpu> <bridge cpus> <loadtest flags>
BUILD=$BUILD tools/loadtest/bridges.sh in-shared 2 2 -only bridge-inout -nets discord,matrix -rate 50 -dur 15s
BUILD=$BUILD tools/loadtest/bridges.sh in-own    2 3 -only bridge-inout -nets discord,matrix -rate 50 -dur 15s
BUILD=$BUILD OWNERS=9 tools/loadtest/bridges.sh owners 2 2 -only bridge-owners -chats 2 -remotes 3
BUILD=$BUILD tools/loadtest/bridges.sh e2ee 2 2 -only bridge-inout -nets matrix -encrypted
BUILD=$BUILD tools/loadtest/bridges.sh media 2 2 -only bridge-media -rate 2
BUILD=$BUILD tools/loadtest/bridges.sh mixed 2 2 -only bridge-mixed -rate 20
BUILD=$BUILD tools/loadtest/bridges.sh rec-d 2 2 -only bridge-recovery -nets discord -kill discord -rate 20 -dur 30s
# homewren's built-in Matrix bridge instead of hcp-matrix (one worker, homewren's child, pinned with homewren)
BUILD=$BUILD HOMEWREN_FLAGS=-insecure-plaintext-for-testing tools/loadtest/bridges.sh bi-100 2 2 -only bridge-inout -nets matrix -rate 100 -dur 15s -builtin-matrix
```

Scenarios: `bridge-in` (remote people flood the portals), `bridge-out` (household members post), `bridge-inout` (both, one after the other), `bridge-media` (files of `-sizes` both ways), `bridge-owners` (every owner's bridges idle, then bursts), `bridge-mixed` (the `send` and `fanout` scenarios while bridges carry traffic) and `bridge-recovery` (kill -9 a bridge, restart it, count lost and duplicated messages both ways). The script pins homewren to the second argument, fakediscord and fakehs to CPUs 0,6 and 1,7, and the tool to 4,5,10,11. It stops only the processes it started, by PID. Postgres is not pinned.
