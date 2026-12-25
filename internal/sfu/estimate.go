// SPDX-License-Identifier: AGPL-3.0-or-later

package sfu

import (
	"sync"
	"time"

	"github.com/pion/rtcp"
)

// estimator works out what one client's link can carry, from what its
// browser says arrived and when (transport-wide feedback, one report for
// every packet).
//
// A link that is too full first delays packets, then drops them. So: when
// even the quickest packet of the last quarter second took clearly longer
// than the quickest ever, a queue is standing, and what arrives while it
// stands is what the link carries. Loss without a queue is either a link
// that drops instead of queueing, or a bad radio; sending less for a second
// tells which.
type estimator struct {
	mu   sync.Mutex
	hist [histLen]sentPacket // by transport-wide sequence number
	win  []arrival           // reports of the last window, in sending order

	refLast uint32 // to unwrap the feedback's 24-bit clock
	refBase int64
	heardAt time.Time // the last feedback; zero: never
	bases   [2]int64  // quickest way across, in microseconds of two clocks: last and this period
	baseAt  time.Time

	bps     float64 // the estimate
	limited time.Time
	link    float64 // what arrived when a queue last stood
	queue   time.Duration
	cutAt   time.Time
	grewAt  time.Time

	lossy     float64 // share of packets the link loses, at first sending
	inherent  float64 // the part sending less doesn't cure
	trialAt   time.Time
	trialLoss float64
	trialBps  float64
	trialGot  float64 // what arrived before it

	want       float64 // more would be used if the link had it
	probeUntil time.Time
	probeBps   float64
	probeAt    time.Time
	probeWait  time.Duration
}

const (
	histLen    = 4096
	estStart   = 1_000_000
	estMin     = 40_000
	estMax     = 30_000_000
	queueLimit = 50 * time.Millisecond
	basePeriod = 10 * time.Second
	estWindow  = 1500 * time.Millisecond
	probeLen   = 300 * time.Millisecond
	probeFirst = 3 * time.Second
	probeMax   = 24 * time.Second
	feedbackIn = 1500 * time.Millisecond // sending without a word for this long is a bad sign
)

type sentPacket struct {
	at   time.Time
	size int32
	seq  uint16
	open bool // sent and not reported on yet
	rep  bool // sent again a little later, whatever happens
}

type arrival struct {
	sent time.Time
	at   int64 // microseconds, the receiver's clock
	size int32
	lost bool
	rep  bool
}

func newEstimator() *estimator {
	return &estimator{bps: estStart, probeWait: probeFirst}
}

// sent notes a packet as it leaves; size is what it takes on the wire.
func (e *estimator) sent(seq uint16, size int, rep bool, now time.Time) {
	e.mu.Lock()
	e.hist[seq%histLen] = sentPacket{at: now, size: int32(size), seq: seq, open: true, rep: rep}
	e.mu.Unlock()
}

// feedback takes one report. It returns false when it had nothing new.
func (e *estimator) feedback(fb *rtcp.TransportLayerCC, now time.Time) bool {
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.heardAt.IsZero() {
		e.refLast = fb.ReferenceTime
	}
	diff := int32(fb.ReferenceTime<<8-e.refLast<<8) >> 8 // 24 bits, signed
	e.refBase += int64(diff)
	e.refLast = fb.ReferenceTime
	at := e.refBase * 64_000
	seq, left, delta, news := fb.BaseSequenceNumber, int(fb.PacketStatusCount), 0, false
	note := func(symbol uint16) bool {
		if left == 0 {
			return false
		}
		left--
		s := &e.hist[seq%histLen]
		mine := s.open && s.seq == seq
		seq++
		got := symbol == rtcp.TypeTCCPacketReceivedSmallDelta || symbol == rtcp.TypeTCCPacketReceivedLargeDelta
		if got {
			if delta >= len(fb.RecvDeltas) {
				return false
			}
			at += fb.RecvDeltas[delta].Delta
			delta++
		}
		if mine {
			s.open, news = false, true
			e.win = append(e.win, arrival{sent: s.at, at: at, size: s.size, lost: !got, rep: s.rep})
		}
		return true
	}
	for _, c := range fb.PacketChunks {
		switch c := c.(type) {
		case *rtcp.RunLengthChunk:
			for range c.RunLength {
				if !note(c.PacketStatusSymbol) {
					break
				}
			}
		case *rtcp.StatusVectorChunk:
			for _, s := range c.SymbolList {
				if !note(s) {
					break
				}
			}
		}
	}
	if !news {
		return false
	}
	e.heardAt = now
	e.update(now)
	return true
}

func (e *estimator) update(now time.Time) {
	keep := 0
	for keep < len(e.win) && now.Sub(e.win[keep].sent) > estWindow {
		keep++
	}
	e.win = append(e.win[:0], e.win[keep:]...)
	var newest int64
	for _, a := range e.win {
		if !a.lost {
			newest = max(newest, a.at)
		}
	}
	if newest == 0 {
		return
	}
	const none = int64(1) << 62
	probing := now.Before(e.probeUntil.Add(100 * time.Millisecond))
	span := int64(250_000)
	if probing { // it fills the link on purpose: see that at once
		span = 80_000
	}
	way := func(a arrival) int64 { return a.at - a.sent.UnixMicro() }
	recent, bytes, first := none, 0.0, newest
	var all, lost, sentBytes int
	for _, a := range e.win {
		if a.lost {
			all, lost, sentBytes = all+1, lost+1, sentBytes+int(a.size)
			continue
		}
		if newest-a.at <= span {
			recent = min(recent, way(a))
		}
		if newest-a.at <= 500_000 {
			bytes += float64(a.size)
			first = min(first, a.at)
		}
	}
	// The quickest of the last ten to twenty seconds.
	if e.baseAt.IsZero() {
		e.bases, e.baseAt = [2]int64{none, none}, now
	} else if now.Sub(e.baseAt) > basePeriod {
		e.bases[0], e.bases[1], e.baseAt = e.bases[1], none, now
	}
	e.bases[1] = min(e.bases[1], recent)
	base := min(e.bases[0], e.bases[1])
	e.queue = time.Duration(recent-base) * time.Microsecond
	for _, a := range e.win {
		if a.lost {
			continue
		}
		all, sentBytes = all+1, sentBytes+int(a.size)
		if a.rep && way(a) > recent+15_000 { // the first of its copies didn't make it
			lost++
		}
	}
	if all >= 20 {
		l := float64(lost) / float64(all)
		e.lossy += (l - e.lossy) * 0.3
	}
	// What arrived since the queue was last empty is what the link carries.
	carries := 0.0
	if e.queue > queueLimit {
		var since int64
		n, busy := 0, 0.0
		for _, a := range e.win {
			switch {
			case a.lost:
			case since == 0 || way(a)-base < 15_000:
				since, n, busy = a.at, 0, 0
			case a.at > since:
				n, busy = n+1, busy+float64(a.size)
			}
		}
		if took := newest - since; n >= 5 && took >= 80_000 {
			carries = busy * 8 / float64(took) * 1e6
		}
	}
	arrived := bytes * 8 / max(0.25, float64(newest-first)/1e6+0.01)
	sending := float64(sentBytes) * 8 / estWindow.Seconds()

	dt := min(0.25, now.Sub(e.grewAt).Seconds())
	e.grewAt = now
	switch {
	case e.queue > queueLimit:
		f, stall := 0.85, 200*time.Millisecond
		if e.link == 0 { // never full yet: sooner taken for full
			stall = 100 * time.Millisecond
		}
		if e.queue > 200*time.Millisecond {
			f = 0.7
		}
		if carries == 0 {
			carries = arrived
		}
		switch {
		case probing || now.Sub(e.probeAt) < time.Second: // it was the probe
			e.bps = max(e.bps*0.95, min(carries, e.probeBps)*f)
		case sending < 0.7*e.bps && e.queue < stall && e.lossy < 0.1: // we didn't fill it: others did, or it stalled
			if now.Sub(e.cutAt) > 300*time.Millisecond {
				e.bps = min(e.bps, max(e.bps*0.9, carries*f))
				e.cutAt = now
			}
		default:
			e.bps, e.link = min(e.bps, carries*f), carries
			e.cutAt = now
		}
		if probing {
			e.probeUntil = now.Add(-time.Second)
			e.probeWait = min(probeMax, e.probeWait*2)
		}
		e.limited, e.trialAt = now, time.Time{}
	case !e.trialAt.IsZero():
		if now.Sub(e.trialAt) < 2*time.Second {
			break
		}
		e.trialAt = time.Time{}
		if e.lossy > e.trialLoss*0.7 { // it loses as much with less on it
			e.inherent, e.bps = max(e.lossy, e.trialLoss), max(e.bps, e.trialBps)
		} else { // it drops what doesn't fit instead of delaying it
			e.limited, e.link = now, e.trialGot
			e.bps = max(e.bps, e.trialGot*0.85)
		}
	case e.lossy > e.inherent*1.3+0.08 && all >= 30:
		e.trialAt, e.trialLoss, e.trialBps, e.trialGot = now, e.lossy, e.bps, arrived
		e.bps = min(e.bps, max(sending, arrived)*0.6)
	default:
		if probing {
			if e.probeUntil.Before(now) { // over, and no queue
				if t := min(e.probeBps, arrived/(1-min(0.5, e.lossy))); t > e.bps {
					e.bps, e.probeWait = t, probeFirst
				}
				e.probeUntil = time.Time{}
			}
			break
		}
		// Grow while what we have is used: slowly near where the link was full.
		if sending < 0.6*e.bps {
			break
		}
		g := 0.25
		if e.link > 0 && e.bps > 0.8*e.link && e.bps < 1.15*e.link {
			g = 0.06
		}
		e.bps = min(e.bps*(1+g*dt), max(e.bps, 1.6*sending+30_000))
	}
	if e.lossy < e.inherent {
		e.inherent += (e.lossy - e.inherent) * 0.05
	}
	e.bps = min(estMax, max(estMin, e.bps))
}

// tick: silence from a client we are sending to counts against its link.
func (e *estimator) tick(now time.Time, sending bool) {
	e.mu.Lock()
	defer e.mu.Unlock()
	if sending && !e.heardAt.IsZero() && now.Sub(e.heardAt) > feedbackIn && now.Sub(e.cutAt) > time.Second {
		e.bps, e.cutAt, e.limited = max(estMin, e.bps*0.7), now, now
	}
}

// ask says how much could be used, and starts a probe for it when it's time:
// the caller sends padding at the rate returned until the probe ends.
func (e *estimator) ask(want float64, now time.Time) {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.want = want
	if want <= e.bps || e.heardAt.IsZero() || e.queue > queueLimit/2 || !e.trialAt.IsZero() ||
		now.Sub(e.cutAt) < probeFirst || now.Sub(e.probeAt) < e.probeWait {
		return
	}
	e.probeAt, e.probeUntil, e.probeBps = now, now.Add(probeLen), min(want*1.1, e.bps*1.5)
}

// probing is the rate to fill up to now, 0 when there's no probe.
func (e *estimator) probing(now time.Time) float64 {
	e.mu.Lock()
	defer e.mu.Unlock()
	if now.Before(e.probeUntil) {
		return e.probeBps
	}
	return 0
}

// rate is the estimate; false while the client tells us nothing.
func (e *estimator) rate() (float64, bool) {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.bps, !e.heardAt.IsZero()
}

// pace is how fast packets may leave: well above the rate on a link that
// isn't known to be narrow, just above it on one that is.
func (e *estimator) pace(now time.Time) (float64, bool) {
	e.mu.Lock()
	defer e.mu.Unlock()
	f := 2.5
	if !e.limited.IsZero() && now.Sub(e.limited) < time.Minute {
		f = 1.25
	}
	if e.queue > queueLimit { // let it empty
		f = 0.8
	}
	return max(e.bps, e.probeBpsAt(now)) * f, !e.heardAt.IsZero()
}

func (e *estimator) probeBpsAt(now time.Time) float64 {
	if now.Before(e.probeUntil) {
		return e.probeBps
	}
	return 0
}

type linkState struct {
	bps      float64
	loss     float64
	queue    time.Duration
	known    bool
	limited  bool    // it was full within the last half minute
	full     bool    // or the last few seconds
	inherent float64 // the loss that is not from being full
	trial    bool    // sending less for a moment, to see what the loss does
}

func (e *estimator) state() linkState {
	e.mu.Lock()
	defer e.mu.Unlock()
	since := time.Hour
	if !e.limited.IsZero() {
		since = time.Since(e.limited)
	}
	return linkState{bps: e.bps, loss: e.lossy, inherent: e.inherent, queue: e.queue, known: !e.heardAt.IsZero(),
		limited: since < 30*time.Second, full: since < 4*time.Second, trial: !e.trialAt.IsZero()}
}
