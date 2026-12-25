// SPDX-License-Identifier: AGPL-3.0-or-later

package sfu

import (
	"cmp"
	"slices"
	"time"

	"github.com/pion/rtcp"
	"github.com/pion/webrtc/v4"
)

// What each listener gets (spec §6.9, "Weak connections"). Their link's
// estimate goes to sound first, with its repeats, and what is left is shared
// among the pictures they see. A publisher sends what its listeners
// with good links can take; for one who can't take that there is a small copy of
// the camera, if the publisher's app makes one, or no picture for now.

const (
	minPicture   = 50_000 // bits per second below which a picture is not worth its sound
	smallPicture = 150_000
	minTarget    = 50_000
	goodPicture  = 500_000 // whoever has room for this gets the whole picture, at the cost of a sharper one for others

	shareEvery  = 100 * time.Millisecond
	holdDown    = 700 * time.Millisecond // too much for this long, and it changes
	askAfter    = 400 * time.Millisecond // for a small copy
	holdSmall   = 2 * time.Second        // while the small copy is on its way
	holdUp      = 2 * time.Second
	holdUpMax   = 30 * time.Second
	flapWithin  = 15 * time.Second
	smallUnused = 15 * time.Second
	smallAgain  = 8 * time.Second // before a small copy may grow

	redFrom  = 0.03 // loss at which sound is repeated,
	redTwice = 0.10 // and repeated twice
	redHold  = 10 * time.Second
	redThin  = 120_000 // on a link narrower than this, never,
	redThick = 400_000 // and narrower than this, once at most
)

// feed is what a video slot carries.
type feed int

const (
	feedMain feed = iota
	feedSmall
	feedNone // paused: the listener's link has no room
)

// share divides what p's link carries. now and then is enough: it runs on
// the client's reports, at most ten times a second, and every second.
func (p *participant) share(now time.Time) {
	if p.down == nil {
		return
	}
	p.shareMu.Lock()
	if now.Sub(p.sharedAt) < shareEvery {
		p.shareMu.Unlock()
		return
	}
	p.sharedAt = now
	p.down.est.tick(now, p.down.audio.rate(now) > 0)
	st := p.down.est.state()
	st.known = st.known && p.down.sees()
	p.short.Store(false)
	var pics []*downTrack
	for _, d := range p.slotList() {
		if d.kind == webrtc.RTPCodecTypeVideo {
			if u := d.source(); u != nil && now.Sub(u.lastAt()) < videoStale {
				pics = append(pics, d)
			}
			continue
		}
		d.repeats(st, now)
	}
	changed := false
	if !st.known {
		for _, d := range pics {
			d.setAllow(d.fallback())
		}
	} else if len(pics) > 0 {
		changed = p.divide(pics, st, now)
	}
	p.shareMu.Unlock()
	for _, d := range pics {
		if u := d.source(); u != nil {
			u.owner.retarget(now, false)
		}
	}
	if changed {
		p.room.qualityChanged()
	}
}

func (p *participant) divide(pics []*downTrack, st linkState, now time.Time) (changed bool) {
	// Screens first, then what plays already, and then as they came.
	slices.SortStableFunc(pics, func(a, b *downTrack) int {
		if c := cmp.Compare(b.rank(), a.rank()); c != 0 {
			return c
		}
		return cmp.Compare(a.n, b.n)
	})
	left := st.bps*0.95 - p.down.audio.rate(now)
	total := left
	// On a link that loses many packets each picture goes twice, if both fit.
	twice := st.loss > lossyLink && left/2 > minPicture*float64(len(pics)) || p.down.doubling() && st.loss > lossyLink/2 && left/2 > minPicture*float64(len(pics))
	if p.down.double(twice); twice {
		left /= 2
	}
	n := len(pics)
	for n > 1 && left/float64(n) < minPicture {
		n--
	}
	need := make([]float64, len(pics))
	for i, d := range pics {
		need[i] = d.demand(now)
	}
	// Those who need less than an even part leave the rest to the others.
	got := make([]float64, len(pics))
	open := make([]int, n)
	for i := range open {
		open[i] = i
	}
	for len(open) > 0 {
		part := left / float64(len(open))
		rest := open[:0:0]
		for _, i := range open {
			if need[i] <= part {
				got[i] = need[i]
				left -= need[i]
			} else {
				rest = append(rest, i)
			}
		}
		if len(rest) == len(open) {
			for _, i := range rest {
				got[i] = part
			}
			break
		}
		open = rest
	}
	missing, used := 0.0, 0.0
	for i, d := range pics {
		c, more := d.decide(max(0, got[i]), st, now)
		changed = changed || c
		if more > 0 && missing == 0 {
			missing = more
		} else {
			used += min(got[i], need[i])
		}
	}
	short := missing > 0
	for i, d := range pics { // it holds the picture down, rather than its sender
		if u := d.source(); u != nil && got[i] < need[i] && u.in.rate(now) > 0.7*got[i] {
			short = true
		}
	}
	p.short.Store(short)
	if missing > 0 {
		pics := missing + used
		if twice {
			pics *= 2
		}
		p.down.probe(pics/0.95+st.bps-total/0.95, now)
	}
	return changed
}

// fallback is what a slot may have when the client reports only its losses.
func (d *downTrack) fallback() float64 {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.src == nil {
		return 0
	}
	t := d.src.target() * d.lossFactor
	if d.far > 0 {
		t = min(t, d.far)
	}
	return t
}

func (d *downTrack) setAllow(bps float64) {
	d.mu.Lock()
	d.allow = bps
	d.mu.Unlock()
}

func (d *downTrack) allowed() float64 {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.allow < 0 { // nothing decided yet
		if d.src == nil {
			return 0
		}
		return d.src.target()
	}
	return d.allow
}

func (d *downTrack) feeds() feed {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.feed
}

func (d *downTrack) rank() int {
	d.mu.Lock()
	defer d.mu.Unlock()
	r := 0
	if d.src != nil && d.src.source == 2 {
		r = 2
	}
	if d.feed != feedNone {
		r++
	}
	return r
}

// demand is the most the slot's picture could use soon.
func (d *downTrack) demand(now time.Time) float64 {
	d.mu.Lock()
	u, far := d.src, d.far
	d.mu.Unlock()
	if u == nil {
		return 0
	}
	t := min(u.target(), max(2*u.in.rate(now), 2*smallPicture))
	if far > 0 {
		t = min(t, far)
	}
	return t
}

// decide gives a slot its part and picks what it carries. more is the rate
// a better picture would need, 0 when it has the best there is.
func (d *downTrack) decide(allow float64, st linkState, now time.Time) (changed bool, more float64) {
	d.setAllow(allow)
	u := d.source()
	if u == nil {
		return false, 0
	}
	best := u.wanted()
	rate := u.in.rate(now)
	small := u.owner.smallCopy()
	d.mu.Lock()
	keep := d.feed == feedSmall
	ask := d.feed != feedMain || !d.turnAt.IsZero() && now.Sub(d.turnAt) > askAfter
	d.mu.Unlock()
	want := feedNone
	switch {
	case allow >= minPicture && (allow >= 0.8*best || rate <= 1.15*allow):
		want = feedMain
	case u.source == 1 && allow >= minPicture && u.owner.who.Small:
		if ask {
			u.owner.askSmall(allow, now)
		}
		if small != nil && now.Sub(small.lastAt()) < time.Second && small.in.rate(now) <= 1.3*allow {
			want = feedSmall
		}
	}
	if keep && want == feedMain { // until it changed
		u.owner.askSmall(smallPicture, now)
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.src != u {
		return false, 0
	}
	switch {
	case want == feedMain:
	case u.owner.who.Small && want == feedNone && u.source == 1:
		more = minPicture * 1.3
	case want == feedNone && best <= 1.3*minPicture || best <= allow:
		more = minPicture * 1.3
	default:
		more = min(rate, best) * 1.15
	}
	if want == d.feed {
		d.turnAt = time.Time{}
		return false, more
	}
	hold := holdDown
	switch {
	case want < d.feed: // better
		hold = max(holdUp, d.upHold)
		if d.feed == feedNone && want == feedSmall {
			hold = holdDown
		}
	case st.trial:
		return false, more
	case want == feedNone && u.source == 1 && u.owner.who.Small && allow >= minPicture:
		hold = holdSmall
	}
	if d.turnAt.IsZero() || d.turn != want {
		d.turn, d.turnAt = want, now
	}
	if now.Sub(d.turnAt) < hold {
		return false, more
	}
	if want > d.feed { // worse
		if now.Sub(d.upAt) < flapWithin {
			d.upHold = min(holdUpMax, max(holdUp, d.upHold)*2)
		} else {
			d.upHold = holdUp
		}
	} else {
		d.upAt = now
	}
	d.feed, d.turnAt = want, time.Time{}
	switch want {
	case feedNone:
		d.from, d.next = nil, nil
		d.p.down.paused(d.ssrc)
	case feedSmall:
		d.next = small
		go small.keyframe()
	default:
		d.next = u
		go u.keyframe()
	}
	return true, more
}

// repeats decides whether this listener's sound is sent more than once.
func (d *downTrack) repeats(st linkState, now time.Time) {
	d.mu.Lock()
	defer d.mu.Unlock()
	loss := st.loss
	if !st.known {
		loss = d.lost
	}
	most := 2
	if st.known {
		if st.full { // it lost them because it was full: more won't help
			loss = min(loss, st.inherent)
		}
		switch { // sound is a good part of what a narrow link carries
		case st.limited && st.bps < redThin:
			most = 0
		case st.limited && st.bps < redThick:
			most = 1
		}
	}
	n := 0
	switch {
	case loss > redTwice:
		n = min(2, most)
	case loss > redFrom:
		n = min(1, most)
	}
	if n >= d.red {
		if n > 0 {
			d.redAt = now
		}
	} else if now.Sub(d.redAt) < redHold && d.red <= most {
		n = d.red
	}
	if n == d.red {
		return
	}
	d.red, d.redAt = n, now
	if d.redPT == 0 { // it can't take RED: whole packets again
		d.p.down.repeat(d.ssrc, n)
	}
}

// ---- the publisher's side ----

func (u *upTrack) target() float64 {
	cfg := &u.owner.room.sfu.cfg
	return float64([3]int{cfg.AudioTarget, cfg.CameraTarget, cfg.ScreenTarget}[u.source])
}

// wanted is what the track's listeners can take: the best of them, or the
// least of those with room for a good picture, so that none of these has to
// make do with the small copy. It is the target when nobody listens yet.
func (u *upTrack) wanted() float64 {
	if u.small {
		u.owner.mu.Lock()
		defer u.owner.mu.Unlock()
		return float64(max(u.owner.smallOn, smallSteps[len(smallSteps)-1]) * 1000)
	}
	subs := u.listeners()
	if len(subs) == 0 {
		return u.target()
	}
	best, good := 0.0, u.target()
	for _, d := range subs {
		a := d.allowed()
		best = max(best, a)
		if a >= goodPicture {
			good = min(good, a)
		}
	}
	return max(minTarget, min(good, best))
}

func (p *participant) smallCopy() *upTrack {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.small
}

// smallSteps are the sizes a small copy comes in, in kbit/s.
var smallSteps = []int{150, 100, 75, 50}

// askSmall wants the small copy of p's camera for a while, for a listener
// with room for bps. There is one copy: it is made for the weakest of them.
func (p *participant) askSmall(bps float64, now time.Time) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.smallTx == nil {
		return
	}
	kbps := smallSteps[len(smallSteps)-1]
	for _, k := range smallSteps {
		if float64(k)*1000 <= bps {
			kbps = k
			break
		}
	}
	p.smallAt = now
	if p.smallLow == 0 || kbps < p.smallLow {
		p.smallLow = kbps
	}
	if p.smallOn == 0 || kbps < p.smallOn { // less at once, more after a while
		p.tellSmall(kbps, now)
	}
}

// tellSmall holds p.mu.
func (p *participant) tellSmall(kbps int, now time.Time) {
	p.smallOn, p.smallLow, p.smallSet = kbps, 0, now
	if p.sig != nil {
		p.sig.Send(frame(smallFrame{Op: "call.small", Call: p.room.id, SID: p.sid, KBPS: kbps}))
	}
}

func (p *participant) smallTick(now time.Time) {
	p.mu.Lock()
	defer p.mu.Unlock()
	switch {
	case p.smallOn == 0:
	case now.Sub(p.smallAt) > smallUnused:
		p.tellSmall(0, now)
	case now.Sub(p.smallSet) > smallAgain:
		if p.smallLow > p.smallOn {
			p.tellSmall(p.smallLow, now)
		}
		p.smallLow, p.smallSet = 0, now
	}
}

// retarget asks p's encoders (REMB, which libwebrtc honours as an upper
// bound alongside its own estimate) to stay under what p's listeners can
// take: every second, and at once when that changed by a tenth.
func (p *participant) retarget(now time.Time, always bool) {
	ups := p.published()
	if len(ups) == 0 {
		return
	}
	if p.link != nil || p.app != nil { // each track for itself: their server passes it on
		for _, u := range ups {
			ssrc := u.ssrc.Load()
			if ssrc == 0 || u.kind != webrtc.RTPCodecTypeVideo {
				continue
			}
			if t := u.wanted(); always || u.moved(t, now) {
				u.asked(t, now)
				_ = u.pc.WriteRTCP([]rtcp.Packet{&rtcp.ReceiverEstimatedMaximumBitrate{Bitrate: float32(t), SSRCs: []uint32{ssrc}}})
			}
		}
		return
	}
	var ssrcs []uint32
	total, moved := 0.0, always
	for _, u := range ups {
		ssrcs = append(ssrcs, u.ssrc.Load())
		t := u.target()
		if u.kind == webrtc.RTPCodecTypeVideo {
			t = u.wanted()
			moved = moved || u.moved(t, now)
		} else if in := u.in.rate(now); in > 0 {
			t = min(2*t, max(32_000, in*1.05))
		}
		total += t
	}
	if s := p.smallCopy(); s != nil && now.Sub(s.lastAt()) < videoStale {
		ssrcs = append(ssrcs, s.ssrc.Load())
		total += s.wanted()
	}
	if !moved {
		return
	}
	for _, u := range ups {
		if u.kind == webrtc.RTPCodecTypeVideo {
			u.asked(u.wanted(), now)
		}
	}
	_ = p.pc.WriteRTCP([]rtcp.Packet{&rtcp.ReceiverEstimatedMaximumBitrate{Bitrate: float32(total), SSRCs: ssrcs}})
}

func (u *upTrack) moved(t float64, now time.Time) bool {
	u.askMu.Lock()
	defer u.askMu.Unlock()
	return now.Sub(u.askAt) >= shareEvery && (t > 1.1*u.ask || t < 0.9*u.ask)
}

func (u *upTrack) asked(t float64, now time.Time) {
	u.askMu.Lock()
	u.ask, u.askAt = t, now
	u.askMu.Unlock()
}
