#!/bin/bash
# SPDX-License-Identifier: AGPL-3.0-or-later
# One bridge load-test run in a fresh throwaway database. Usage:
#   BUILD=<dir> bridges.sh <tag> <hcpd cpu> <bridge cpus> <loadtest flags...>
# HCPD_FLAGS adds hcpd flags (the built-in Matrix bridge against the loopback
# fakehs needs -insecure-plaintext-for-testing; hcpd still serves TLS).
# Starts hcpd (TLS, GOMAXPROCS=1, pinned), fakediscord and fakehs (cores 0-1),
# runs the loadtest (cores 4-5), then stops everything it started by PID and
# drops the databases.
set -u
B=${BUILD:?set BUILD to the directory with the binaries and cert.pem/key.pem}
TAG=$1; HCPD_CPU=$2; BR_CPUS=$3; shift 3
DB=hcp_ltb
OWNERS=${OWNERS:-1}
PSQL="podman exec hcp-db psql -U hcp -q -v ON_ERROR_STOP=1"
MXDBS=""
for o in alice bob charlie dave eve frank grace heidi ivan; do MXDBS="$MXDBS hcp_ltb_mx_$o"; done
dropdbs() { for d in $DB $MXDBS; do $PSQL -c "DROP DATABASE IF EXISTS $d WITH (FORCE)" >/dev/null 2>&1; done; }
dropdbs
$PSQL -c "CREATE DATABASE $DB" >/dev/null
n=0; for d in $MXDBS; do n=$((n+1)); [ $n -le $OWNERS ] && $PSQL -c "CREATE DATABASE $d" >/dev/null; done
RUN=$B/runs/$TAG; rm -rf $RUN; mkdir -p $RUN/data $RUN/work
cd $RUN
HCP_CALLS=off HCP_ALLOW_REGISTER=true GOMAXPROCS=1 HCP_AUTH_BURST=100000 HCP_BRIDGE_RATE=${HCP_BRIDGE_RATE:-100000} HCP_BRIDGE_BURST=${HCP_BRIDGE_BURST:-100000} \
  HCP_LISTEN=127.0.0.1:18443 HCP_PUBLIC_URL=https://127.0.0.1:18443 HCP_DATA_DIR=$RUN/data \
  HCP_TLS_CERT=$B/cert.pem HCP_TLS_KEY=$B/key.pem \
  DATABASE_URL="postgres://hcp:hcp@localhost:5432/$DB?sslmode=disable" taskset -c $HCPD_CPU $B/hcpd ${HCPD_FLAGS:-} >$RUN/hcpd.log 2>&1 &
HCPD=$!
taskset -c 0,6 $B/fakediscord -listen 127.0.0.1:18501 >$RUN/fakediscord.log 2>&1 &
FD=$!
taskset -c 1,7 $B/fakehs -listen 127.0.0.1:18502 >$RUN/fakehs.log 2>&1 &
FH=$!
for i in $(seq 100); do curl -sfk https://127.0.0.1:18443/healthz >/dev/null && curl -s 127.0.0.1:18502/info >/dev/null && break; sleep 0.2; done
sleep 1
taskset -c 4,5,10,11 $B/loadtest -base https://127.0.0.1:18443 -pid $HCPD -tag "$TAG" -bin $B -work $RUN/work -cacert $B/cert.pem \
  -bridge-cpus "$BR_CPUS" -owners $OWNERS -crypto-db 'postgres://hcp:hcp@localhost:5432/hcp_ltb_mx_%s?sslmode=disable' "$@" 2>&1 > $RUN/loadtest.log 2>&1
grep -E 'RESULT|panic|goroutine 1 ' $RUN/loadtest.log
# Bridges a crashed loadtest left behind (its own children, by PID).
for p in $(cat $RUN/work/pids 2>/dev/null); do
  c=$(ps -o comm= -p $p 2>/dev/null); case "$c" in hcp-discord|hcp-matrix) kill -9 $p;; esac
done
for p in $HCPD $FD $FH; do kill $p 2>/dev/null; done
wait $HCPD $FD $FH 2>/dev/null
dropdbs
