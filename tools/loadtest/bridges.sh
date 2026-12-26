#!/bin/bash
# SPDX-License-Identifier: AGPL-3.0-or-later
# One bridge load-test run in a fresh throwaway database. Usage:
#   BUILD=<dir> bridges.sh <tag> <homewren cpu> <bridge cpus> <loadtest flags...>
# HOMEWREN_FLAGS adds homewren flags (the built-in Matrix bridge against the loopback
# fakehs needs -insecure-plaintext-for-testing; homewren still serves TLS).
# Starts homewren (TLS, GOMAXPROCS=1, pinned), fakediscord and fakehs (cores 0-1),
# runs the loadtest (cores 4-5), then stops everything it started by PID and
# drops the databases.
set -u
B=${BUILD:?set BUILD to the directory with the binaries and cert.pem/key.pem}
TAG=$1; HOMEWREN_CPU=$2; BR_CPUS=$3; shift 3
DB=homewren_ltb
OWNERS=${OWNERS:-1}
PSQL="podman exec homewren-db psql -U homewren -q -v ON_ERROR_STOP=1"
MXDBS=""
for o in alice bob charlie dave eve frank grace heidi ivan; do MXDBS="$MXDBS homewren_ltb_mx_$o"; done
dropdbs() { for d in $DB $MXDBS; do $PSQL -c "DROP DATABASE IF EXISTS $d WITH (FORCE)" >/dev/null 2>&1; done; }
dropdbs
$PSQL -c "CREATE DATABASE $DB" >/dev/null
n=0; for d in $MXDBS; do n=$((n+1)); [ $n -le $OWNERS ] && $PSQL -c "CREATE DATABASE $d" >/dev/null; done
RUN=$B/runs/$TAG; rm -rf $RUN; mkdir -p $RUN/data $RUN/work
cd $RUN
HOMEWREN_CALLS=off HOMEWREN_ALLOW_REGISTER=true GOMAXPROCS=1 HOMEWREN_AUTH_BURST=100000 HOMEWREN_BRIDGE_RATE=${HOMEWREN_BRIDGE_RATE:-100000} HOMEWREN_BRIDGE_BURST=${HOMEWREN_BRIDGE_BURST:-100000} \
  HOMEWREN_LISTEN=127.0.0.1:18443 HOMEWREN_PUBLIC_URL=https://127.0.0.1:18443 HOMEWREN_DATA_DIR=$RUN/data \
  HOMEWREN_TLS_CERT=$B/cert.pem HOMEWREN_TLS_KEY=$B/key.pem \
  DATABASE_URL="postgres://homewren:homewren@localhost:5432/$DB?sslmode=disable" taskset -c $HOMEWREN_CPU $B/homewren ${HOMEWREN_FLAGS:-} >$RUN/homewren.log 2>&1 &
SERVER=$!
taskset -c 0,6 $B/fakediscord -listen 127.0.0.1:18501 >$RUN/fakediscord.log 2>&1 &
FD=$!
taskset -c 1,7 $B/fakehs -listen 127.0.0.1:18502 >$RUN/fakehs.log 2>&1 &
FH=$!
for i in $(seq 100); do curl -sfk https://127.0.0.1:18443/healthz >/dev/null && curl -s 127.0.0.1:18502/info >/dev/null && break; sleep 0.2; done
sleep 1
taskset -c 4,5,10,11 $B/loadtest -base https://127.0.0.1:18443 -pid $SERVER -tag "$TAG" -bin $B -work $RUN/work -cacert $B/cert.pem \
  -bridge-cpus "$BR_CPUS" -owners $OWNERS -crypto-db 'postgres://homewren:homewren@localhost:5432/homewren_ltb_mx_%s?sslmode=disable' "$@" 2>&1 > $RUN/loadtest.log 2>&1
grep -E 'RESULT|panic|goroutine 1 ' $RUN/loadtest.log
# Bridges a crashed loadtest left behind (its own children, by PID).
for p in $(cat $RUN/work/pids 2>/dev/null); do
  c=$(ps -o comm= -p $p 2>/dev/null); case "$c" in homewren-discord|hcp-matrix) kill -9 $p;; esac
done
for p in $SERVER $FD $FH; do kill $p 2>/dev/null; done
wait $SERVER $FD $FH 2>/dev/null
dropdbs
