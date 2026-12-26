# calllab: a call over a bad link

One homewren media server (`internal/sfu`, no database) and a few headless Chromes in a real call. Everyone's media goes through a small UDP relay on this machine. Peer 1's relay loses, delays or squeezes packets, in both directions and in the same pattern for the same `-seed`. It measures what each browser really plays, from its own statistics.

```
go build -o /tmp/lab ./tools/calllab
WAV=speech.wav CAM=cam.y4m tools/calllab/run.sh /tmp/lab 28700 2 -delay 30ms -seed 1 -loss 0.1
WAV=speech.wav CAM=cam.y4m tools/calllab/run.sh /tmp/lab 28700 3 -delay 30ms -seed 1 -rate 400000
```

`run.sh LAB PORT PEERS flags…` starts `google-chrome`. `WAV` is played as the microphone and `CAM` as the camera (a `.y4m` or `.mjpeg` file); without them Chrome beeps and shows its test picture. `WARM` (12) seconds pass before `SECS` (20) are measured. It prints one line of JSON per peer, and one for the link:

- `concealedPct`: the share of the speech the browser had to make up. Below 2 nobody notices, from 10 words get lost.
- `stillPct`: the share of the time in which the picture stood still for 0.4 s or longer. It is also 100 while the server pauses the picture, which `quality.paused` shows.
- `quality`: the last `call.quality` frame (spec §6.9), from servers that send one.

Peer 1 listening to peer 0 is the way to someone on a bad link. Peer 0 listening to peer 1 is the way from them. With 3 peers, peer 2 shows whether the others notice.

**What it isn't.** The losses are random, and the relay's queue is a simple one: a real mobile connection changes from second to second. Browsers and server share the machine's processors, so a busy machine makes everything worse. Compare versions in turn, on the same seeds, several times.
