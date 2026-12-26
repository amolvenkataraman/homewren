// SPDX-License-Identifier: AGPL-3.0-or-later

package callrec

import (
	"bytes"
	"encoding/binary"
	"math"
	"testing"
	"time"

	"github.com/pion/opus"

	"homewren/internal/callrec/callrectest"
)

// writer is a disk that misbehaves after the first page.
type writer struct {
	bytes.Buffer
	n     int
	write func()
}

func (w *writer) Write(b []byte) (int, error) {
	if w.n++; w.n > 2 {
		w.write()
	}
	return w.Buffer.Write(b)
}

// feed sends a tone in real time and returns the longest a packet took.
func feed(t *testing.T, r *Recorder, length time.Duration) (longest time.Duration) {
	t.Helper()
	pk := tone(t, "alice", ptOpus, 500, time.Now(), 0, length)
	tick := time.NewTicker(20 * time.Millisecond)
	defer tick.Stop()
	done := make(chan struct{})
	go func() {
		defer close(done)
		for _, p := range pk {
			<-tick.C
			at := time.Now()
			r.Packet(p.src, p.pt, p.seq, p.ts, p.p, at)
			longest = max(longest, time.Since(at))
		}
	}()
	select {
	case <-done:
	case <-time.After(length + 5*time.Second):
		t.Fatal("the call's sound is stuck in the recorder")
	}
	return longest
}

// The call never waits for the disk, and nothing is lost while it is only slow.
func TestSlowDisk(t *testing.T) {
	w := &writer{write: func() { time.Sleep(700 * time.Millisecond) }}
	r, err := New(w, Options{})
	if err != nil {
		t.Fatal(err)
	}
	if d := feed(t, r, 4*time.Second); d > 50*time.Millisecond {
		t.Errorf("a packet of the call waited %v", d)
	}
	if d := r.Stop(); d < 3900*time.Millisecond {
		t.Errorf("recorded %v of 4 s", d)
	}
	pcm := callrectest.Decode(t, w.Bytes())
	for at := 0.5; at < 3.5; at += 0.25 {
		if s := callrectest.Strength(pcm[int(at*rate):int((at+0.25)*rate)], 500); s < 0.2 {
			t.Errorf("at %.2f s: %.2f", at, s)
		}
	}
}

// A disk that hangs costs recorded sound, never memory without end or the call's.
func TestStuckDisk(t *testing.T) {
	free := make(chan struct{})
	w := &writer{write: func() { <-free }}
	r, err := New(w, Options{})
	if err != nil {
		t.Fatal(err)
	}
	time.Sleep(1500 * time.Millisecond)
	at := time.Now()
	for i := range 100_000 {
		r.Packet(i%20, ptPCMU, uint16(i), uint32(i*160), make([]byte, 160), time.Now())
	}
	if d := time.Since(at); d > 2*time.Second {
		t.Errorf("100,000 packets took %v", d)
	}
	r.mu.Lock()
	n := len(r.in)
	r.mu.Unlock()
	if n > maxQueue {
		t.Errorf("%d packets wait", n)
	}
	close(free)
	r.Stop()
}

// A recorder that dies says so; the call goes on.
func TestRecorderPanics(t *testing.T) {
	hit := make(chan string, 2)
	w := &writer{write: func() { panic("a bug") }}
	r, err := New(w, Options{OnLimit: func(why string) { hit <- why }})
	if err != nil {
		t.Fatal(err)
	}
	feed(t, r, 2*time.Second)
	select {
	case why := <-hit:
		if why != LimitFailed {
			t.Fatal(why)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("nobody was told")
	}
	r.Stop()
	if len(hit) > 0 {
		t.Fatal("told twice")
	}
	if !r.Failed() {
		t.Fatal("it doesn't know that it failed")
	}
}

// Overlapping packets can't make the server decode much more than there is
// to hear: here 120 ms packets that each add a few samples, 1500 a second.
func TestDecodeAmplification(t *testing.T) {
	e, err := opus.NewEncoder(opus.WithSampleRate(rate), opus.WithChannels(1), opus.WithBitrate(16000))
	if err != nil {
		t.Fatal(err)
	}
	pcm := make([]byte, 2*frameLen)
	for i := range frameLen {
		binary.LittleEndian.PutUint16(pcm[2*i:], uint16(int16(8000*math.Sin(float64(i)/15))))
	}
	buf := make([]byte, 1500)
	n, err := e.Encode(pcm, buf)
	if err != nil {
		t.Fatal(err)
	}
	long := []byte{buf[0]&^3 | 3, 6} // six of that frame in one packet
	for range 6 {
		long = append(long, buf[1:n]...)
	}
	if d := duration(ptOpus, long); d != 5760 {
		t.Fatalf("%d samples", d)
	}
	const secs = 5
	t0 := time.Unix(1000, 0)
	r, err := newRecorder(&bytes.Buffer{}, Options{}, t0)
	if err != nil {
		t.Fatal(err)
	}
	var pk []sent
	for i := range 1500 * secs {
		pk = append(pk, sent{src: "mallory", pt: ptOpus, seq: uint16(i), ts: uint32(i * rate / 1500), p: long, at: t0.Add(time.Duration(i) * time.Second / 1500)})
	}
	at := time.Now()
	play(r, t0, secs*time.Second, pk)
	t.Logf("%d s of overlapping packets took %v", secs, time.Since(at))
	if got := r.decoded; got > (secs+2)*rate {
		t.Errorf("decoded %.1f s for %d s of one person", float64(got)/rate, secs)
	}
}
