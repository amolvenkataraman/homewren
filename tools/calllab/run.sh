#!/bin/bash
# SPDX-License-Identifier: AGPL-3.0-or-later
# run.sh LAB PORT PEERS [flags of the lab]: one call between headless Chromes.
# WAV and CAM are the microphone and the camera (a .y4m or .mjpeg file).
LAB=$1; P=$2; N=$3; shift 3
PROF=$(mktemp -d); trap 'rm -rf "$PROF"' EXIT
"$LAB" -port "$P" -n "$N" "$@" & L=$!
sleep 0.7; pids=()
for i in $(seq 0 $((N-1))); do
 google-chrome --headless=new --no-sandbox --disable-gpu --user-data-dir="$PROF/$i" --no-first-run --use-fake-ui-for-media-stream --use-fake-device-for-media-stream \
  ${WAV:+--use-file-for-fake-audio-capture="$WAV"} ${CAM:+--use-file-for-fake-video-capture="$CAM"} --autoplay-policy=no-user-gesture-required \
  --disable-features=WebRtcHideLocalIpsWithMdns --no-proxy-server "http://127.0.0.1:$((P+50))/?id=$i&base=$P&port=$((P+1+i))&secs=${SECS:-20}&warm=${WARM:-12}" >/dev/null 2>&1 & pids+=($!)
done
wait $L; for p in "${pids[@]}"; do kill "$p"; done 2>/dev/null; wait 2>/dev/null; sleep 0.5
