// SPDX-License-Identifier: AGPL-3.0-or-later

package callrec

import (
	"bytes"
	"encoding/binary"
	"math"
	"math/rand/v2"
	"os"
	"path/filepath"
	"sort"
	"testing"
	"time"

	"github.com/pion/opus"

	"hcpd/internal/callrec/callrectest"
)

type sent struct {
	src any
	pt  uint8
	seq uint16
	ts  uint32
	p   []byte
	at  time.Time
}

// tone is a person saying one note from..to, sent as they'd send it.
func tone(t *testing.T, src any, pt uint8, f float64, t0 time.Time, from, to time.Duration) []sent {
	t.Helper()
	e, err := opus.NewEncoder(opus.WithSampleRate(rate), opus.WithChannels(1), opus.WithBitrate(32000))
	if err != nil {
		t.Fatal(err)
	}
	var out []sent
	for i := 0; from+time.Duration(i)*20*time.Millisecond < to; i++ {
		s := sent{src: src, pt: pt, seq: uint16(65500 + i), at: t0.Add(from + time.Duration(i)*20*time.Millisecond)}
		if pt == ptOpus {
			s.ts = uint32(i*frameLen) - 5000 // wraps
			pcm := make([]byte, 2*frameLen)
			for j := range frameLen {
				binary.LittleEndian.PutUint16(pcm[2*j:], uint16(int16(8000*math.Sin(2*math.Pi*f*float64(i*frameLen+j)/rate))))
			}
			buf := make([]byte, 1500)
			n, err := e.Encode(pcm, buf)
			if err != nil {
				t.Fatal(err)
			}
			s.p = buf[:n]
		} else {
			s.ts = uint32(i * 160)
			table := &ulaw
			if pt == ptPCMA {
				table = &alaw
			}
			for j := range 160 {
				v := 8000 * math.Sin(2*math.Pi*f*float64(i*160+j)/8000)
				best := 0
				for k, x := range table {
					if math.Abs(float64(x)-v) < math.Abs(float64(table[best])-v) {
						best = k
					}
				}
				s.p = append(s.p, byte(best))
			}
		}
		out = append(out, s)
	}
	return out
}

// play delivers packets in order of arrival, mixing as the clock goes.
func play(r *Recorder, t0 time.Time, length time.Duration, pk []sent) {
	sort.SliceStable(pk, func(i, j int) bool { return pk[i].at.Before(pk[j].at) })
	for at := time.Duration(0); at <= length; at += 40 * time.Millisecond {
		now := t0.Add(at)
		for len(pk) > 0 && !pk[0].at.After(now) {
			r.Packet(pk[0].src, pk[0].pt, pk[0].seq, pk[0].ts, pk[0].p, pk[0].at)
			pk = pk[1:]
		}
		r.mixTo(now.Add(-lag))
	}
	r.mixTo(t0.Add(length))
	_ = r.ogg.flush(flagLast)
}

func TestMix(t *testing.T) {
	const length = 6 * time.Second
	for _, net := range []string{"clean", "jitter and loss"} {
		t.Run(net, func(t *testing.T) {
			t0 := time.Unix(1000, 0)
			var file bytes.Buffer
			r, err := newRecorder(&file, Options{}, t0)
			if err != nil {
				t.Fatal(err)
			}
			pk := tone(t, "alice", ptOpus, 500, t0, 0, 3*time.Second)
			pk = append(pk, tone(t, "bob", ptPCMU, 1100, t0, 2*time.Second, 5*time.Second)...)
			pk = append(pk, tone(t, "charlie", ptPCMA, 1700, t0, 4*time.Second, 5*time.Second)...)
			if net != "clean" {
				rnd := rand.New(rand.NewPCG(1, 2))
				keep := pk[:0]
				for _, p := range pk {
					if rnd.Float64() < 0.03 {
						continue
					}
					p.at = p.at.Add(time.Duration(rnd.IntN(90)) * time.Millisecond) // reorders too
					keep = append(keep, p)
				}
				pk = keep
			}
			play(r, t0, length, pk)
			pcm := callrectest.Decode(t, file.Bytes())
			if len(pcm) != int(samples(length)) {
				t.Fatalf("%d samples, want %d", len(pcm), samples(length))
			}
			// Everyone is there when they spoke, and only then.
			for _, c := range []struct {
				f        float64
				from, to float64
			}{{500, 0, 3}, {1100, 2, 5}, {1700, 4, 5}} {
				for at := 0.0; at < 6; at += 0.25 {
					got := callrectest.Strength(pcm[int(at*rate):int((at+0.25)*rate)], c.f)
					in, out := at >= c.from+0.25 && at+0.25 <= c.to-0.25, at+0.25 <= c.from-0.25 || at >= c.to+0.25
					if in && got < 0.2 || out && got > 0.02 {
						t.Errorf("%v Hz at %.2f s: %.3f", c.f, at, got)
					}
				}
			}
		})
	}
}

// A long call on a sender whose clock runs 0.1% fast stays in time.
func TestDrift(t *testing.T) {
	t0 := time.Unix(1000, 0)
	s := &source{}
	for i := range 50 * 1800 { // 30 minutes
		at := time.Duration(float64(i) * 0.999 * float64(20*time.Millisecond))
		s.add(ptOpus, uint16(i), uint32(i*frameLen), []byte{0xf8, 0, 0}, samples(at))
		if off := abs(s.pos - samples(at)); off > maxSkew {
			t.Fatalf("%d samples off after %v", off, at)
		}
		s.queue = s.queue[:0]
	}
	_ = t0
}

func TestLimitsAndRecover(t *testing.T) {
	path := filepath.Join(t.TempDir(), "rec")
	f, err := os.Create(path)
	if err != nil {
		t.Fatal(err)
	}
	hit := make(chan string, 2)
	r, err := New(f, Options{MaxLength: 1500 * time.Millisecond, OnLimit: func(why string) { hit <- why }})
	if err != nil {
		t.Fatal(err)
	}
	select {
	case why := <-hit:
		if why != LimitLength {
			t.Fatal(why)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("no limit")
	}
	if d := r.Stop(); d != 1500*time.Millisecond {
		t.Fatalf("recorded %v", d)
	}
	f.Close()
	b, _ := os.ReadFile(path)
	if n := len(callrectest.Decode(t, b)); n != 1.5*rate {
		t.Fatalf("%d samples", n)
	}
	// Cut off in the middle of its last page, as by a power cut.
	if err := os.WriteFile(path, b[:len(b)-30], 0o600); err != nil {
		t.Fatal(err)
	}
	d, err := Recover(path)
	if err != nil || d < 990*time.Millisecond || d > time.Second {
		t.Fatalf("recovered %v, %v", d, err)
	}
	b, _ = os.ReadFile(path)
	if n := len(callrectest.Decode(t, b)); n != rate {
		t.Fatalf("%d samples after recovery", n)
	}
	if err := os.WriteFile(path, b[:60], 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := Recover(path); err != ErrEmpty {
		t.Fatalf("an empty one: %v", err)
	}
}

func BenchmarkMinuteOfTwo(b *testing.B) {
	t0 := time.Unix(1000, 0)
	t := &testing.T{}
	pk := append(tone(t, "a", ptOpus, 500, t0, 0, time.Minute), tone(t, "b", ptOpus, 900, t0, 0, time.Minute)...)
	for b.Loop() {
		r, _ := newRecorder(&bytes.Buffer{}, Options{}, t0)
		play(r, t0, time.Minute, append([]sent(nil), pk...))
	}
}
