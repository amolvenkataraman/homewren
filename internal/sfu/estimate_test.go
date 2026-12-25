// SPDX-License-Identifier: AGPL-3.0-or-later

package sfu

import (
	"math/rand/v2"
	"testing"
	"time"

	"github.com/pion/rtcp"
)

// simLink is a client behind a link, in made-up time: packets wait in its
// queue, take a while, get lost, and are reported on every 100 ms.
type simLink struct {
	bps   float64 // 0: no limit
	loss  float64
	queue time.Duration // longer than this and packets are dropped

	r      *rand.Rand
	free   time.Time
	start  time.Time
	seq    uint16
	first  uint16
	got    []int64 // arrival by packet, 0: lost
	fbs    []simReport
	next   time.Time
	arrive float64 // bytes
	waited time.Duration
}

type simReport struct {
	at time.Time
	fb *rtcp.TransportLayerCC
}

func (l *simLink) send(e *estimator, size int, now time.Time) {
	e.sent(l.seq, size, false, now)
	l.seq++
	if l.r.Float64() < l.loss {
		l.got = append(l.got, 0)
		return
	}
	at := now
	if l.bps > 0 {
		if l.free.Before(now) {
			l.free = now
		}
		if l.free.Sub(now) > l.queue {
			l.got = append(l.got, 0)
			return
		}
		l.free = l.free.Add(time.Duration(float64(size) * 8 / l.bps * 1e9))
		at = l.free
	}
	l.waited = at.Sub(now)
	l.arrive += float64(size)
	l.got = append(l.got, at.Add(30*time.Millisecond).Sub(l.start).Microseconds()+5_000_000)
}

func (l *simLink) report(e *estimator, now time.Time) {
	for len(l.fbs) > 0 && !l.fbs[0].at.After(now) {
		e.feedback(l.fbs[0].fb, now)
		l.fbs = l.fbs[1:]
	}
	if now.Before(l.next) || len(l.got) == 0 {
		return
	}
	l.next = now.Add(100 * time.Millisecond)
	here := now.Sub(l.start).Microseconds() + 5_000_000
	n := 0
	for n < len(l.got) && l.got[n] <= here {
		n++
	}
	if n == 0 {
		return
	}
	fb := &rtcp.TransportLayerCC{BaseSequenceNumber: l.first, PacketStatusCount: uint16(n)}
	var last int64
	for _, a := range l.got[:n] {
		s := uint16(rtcp.TypeTCCPacketNotReceived)
		if a != 0 {
			s = rtcp.TypeTCCPacketReceivedLargeDelta
			if last == 0 {
				fb.ReferenceTime = uint32(a / 64000)
				last = a / 64000 * 64000
			}
			fb.RecvDeltas = append(fb.RecvDeltas, &rtcp.RecvDelta{Type: s, Delta: a - last})
			last = a
		}
		fb.PacketChunks = append(fb.PacketChunks, &rtcp.RunLengthChunk{PacketStatusSymbol: s, RunLength: 1})
	}
	l.got, l.first = l.got[n:], l.first+uint16(n)
	l.fbs = append(l.fbs, simReport{now.Add(30 * time.Millisecond), fb})
}

// call runs sound (56 kbit/s) and a camera that follows the estimate, up to
// source, over the link. It returns the estimate and the longest a packet
// waited, over the last three seconds.
func (l *simLink) call(e *estimator, source float64, from, to time.Duration) (float64, time.Duration) {
	credit, probed := 0.0, 0.0
	wait, sum, n := time.Duration(0), 0.0, 0.0
	for t := from; t < to; t += 5 * time.Millisecond {
		now := l.start.Add(t)
		if t%(20*time.Millisecond) == 0 {
			l.send(e, 140, now)
		}
		bps, _ := e.rate()
		credit += (min(source, bps*0.95-56_000) / 8) * 0.005
		for ; credit > 1200; credit -= 1200 {
			l.send(e, 1200, now)
		}
		e.ask(source+56_000, now)
		for probed += max(0, e.probing(now)-min(source, bps*0.95)-56_000) / 8 * 0.005; probed > 300; probed -= 300 {
			l.send(e, 300, now)
		}
		l.report(e, now)
		if t > to-3*time.Second {
			wait = max(wait, l.waited)
			sum, n = sum+bps, n+1
		}
	}
	return sum / n, wait
}

func newSim(bps, loss float64) *simLink {
	return &simLink{bps: bps, loss: loss, queue: 300 * time.Millisecond, r: rand.New(rand.NewPCG(1, 2)), start: time.Unix(1_700_000_000, 0)}
}

func TestEstimate(t *testing.T) {
	for _, c := range []struct {
		name      string
		bps, loss float64
		queue     time.Duration
		min, max  float64
	}{
		{"wide", 0, 0, 0, 1_400_000, estMax},
		{"wide, loses a tenth", 0, 0.1, 0, 1_400_000, estMax},
		{"wide, loses a third", 0, 0.3, 0, 1_400_000, estMax},
		{"300k", 300_000, 0, 300 * time.Millisecond, 200_000, 330_000},
		{"300k and lossy", 300_000, 0.1, 300 * time.Millisecond, 180_000, 330_000 / 0.9}, // what is lost doesn't fill it,
		{"150k", 150_000, 0, 300 * time.Millisecond, 100_000, 165_000},
		{"300k with hardly a queue", 300_000, 0, 40 * time.Millisecond, 150_000, 420_000},
		{"1M, long queue", 1_000_000, 0, 2 * time.Second, 700_000, 1_100_000},
	} {
		l, e := newSim(c.bps, c.loss), newEstimator()
		l.queue = c.queue
		from := time.Duration(0)
		for _, to := range []time.Duration{10, 20, 30, 40} {
			got, wait := l.call(e, 1_500_000, from, to*time.Second)
			from = to * time.Second
			t.Logf("%-22s %2ds: %7.0f, waits %v", c.name, to, got, wait)
			if got < c.min || got > c.max {
				t.Errorf("%s after %ds: %.0f bit/s, want %.0f to %.0f", c.name, to, got, c.min, c.max)
			}
			if wait > 250*time.Millisecond {
				t.Errorf("%s after %ds: packets wait %v", c.name, to, wait)
			}
		}
	}
}

// A phone that walks out of the Wi-Fi and back: less at once, more again soon.
func TestEstimateFollowsTheLink(t *testing.T) {
	l, e := newSim(3_000_000, 0), newEstimator()
	if got, _ := l.call(e, 1_500_000, 0, 10*time.Second); got < 1_400_000 {
		t.Errorf("at first %.0f", got)
	}
	l.bps = 200_000
	if got, wait := l.call(e, 1_500_000, 10*time.Second, 15*time.Second); got > 220_000 || wait > 250*time.Millisecond {
		t.Errorf("5 s after it got worse: %.0f, waits %v", got, wait)
	}
	l.call(e, 1_500_000, 15*time.Second, 40*time.Second)
	l.bps = 3_000_000
	if got, _ := l.call(e, 1_500_000, 40*time.Second, 55*time.Second); got < 1_000_000 {
		t.Errorf("15 s after it got better: %.0f", got)
	}
}
