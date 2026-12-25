// SPDX-License-Identifier: AGPL-3.0-or-later

package sfu

import (
	"bytes"
	"encoding/json"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/pion/interceptor"
	"github.com/pion/rtp"
	"github.com/pion/webrtc/v4"
)

func TestRed(t *testing.T) {
	parts := []redPart{{pt: 111, back: 1920, b: []byte("one")}, {pt: 111, back: 960, b: bytes.Repeat([]byte("2"), 700)}, {pt: 111, b: []byte("three")}}
	b := redJoin(parts)
	got, ok := redSplit(b)
	if !ok || len(got) != 3 {
		t.Fatalf("%v %+v", ok, got)
	}
	for i, p := range got {
		if p.pt != parts[i].pt || p.back != parts[i].back || !bytes.Equal(p.b, parts[i].b) {
			t.Errorf("part %d: %+v", i, p)
		}
	}
	for n := range 14 { // cut short: the headers or the first parts are missing
		if _, ok := redSplit(b[:n]); ok {
			t.Errorf("read %d bytes of it", n)
		}
	}
	if _, ok := redSplit(bytes.Repeat([]byte{0xef, 0, 0, 0}, 50)); ok {
		t.Error("read a packet of headers")
	}
}

func FuzzRedSplit(f *testing.F) {
	f.Add([]byte{0xef, 0x0f, 0, 3, 111, 1, 2, 3, 4})
	f.Fuzz(func(t *testing.T, b []byte) {
		if parts, ok := redSplit(b); ok && !bytes.Equal(redJoin(parts), b) && b[0]&0x80 != 0 && parts[len(parts)-1].pt < 0x80 {
			t.Errorf("%x came back as %x", b, redJoin(parts))
		}
	})
}

func TestSeqWindow(t *testing.T) {
	var w seqWindow
	for _, c := range []struct {
		seq  uint16
		want bool
	}{{65534, true}, {65534, false}, {1, true}, {0, true}, {65535, true}, {0, false}, {100, true}, {99, true}, {1, false}, {101, true},
		{50000, false}, {50001, true}, {50002, true}, {50001, false}} {
		if got := w.add(c.seq); got != c.want {
			t.Errorf("%d: %v", c.seq, got)
		}
	}
}

// Sound that arrives with repeats is passed on in order, once each, as plain
// sound, with what was lost on the way filled in.
func TestSpeakersRepeats(t *testing.T) {
	u, d, w := slotOn(0)
	red := func(n uint16) *rtp.Packet {
		p := []redPart{{pt: 111, back: 1920, b: []byte{byte(n - 2)}}, {pt: 111, back: 960, b: []byte{byte(n - 1)}}, {pt: 111, b: []byte{byte(n)}}}
		return &rtp.Packet{Header: rtp.Header{SequenceNumber: n, Timestamp: uint32(n) * 960, PayloadType: 63}, Payload: redJoin(p)}
	}
	d.pt = 111
	for _, n := range []uint16{100, 101, 104, 105, 106, 109} { // 102, 103, 107 and 108 are lost
		u.packet(red(n))
	}
	u.packet(&rtp.Packet{Header: rtp.Header{SequenceNumber: 110, Timestamp: 110 * 960, PayloadType: 111}, Payload: []byte{110}})
	got := w.sent()
	want := byte(98)
	for _, p := range got {
		if p.PayloadType != 111 || len(p.Payload) != 1 || p.Payload[0] != want || p.Timestamp != uint32(want)*960+got[0].Timestamp-98*960 || p.SequenceNumber != got[0].SequenceNumber+uint16(want-98) {
			t.Fatalf("got %+v, want sound %d", p, want)
		}
		want++
	}
	if want != 111 {
		t.Errorf("stops at %d", want-1)
	}
}

// A listener that loses packets gets each piece of sound with the ones before
// it; one that doesn't gets it plain.
func TestListenersRepeats(t *testing.T) {
	u, d, w := slotOn(0)
	d.pt, d.redPT = 111, 63
	now := time.Now()
	say := func(n int) {
		u.packet(&rtp.Packet{Header: rtp.Header{SequenceNumber: uint16(n), Timestamp: uint32(n) * 960, PayloadType: 111}, Payload: []byte{byte(n)}})
	}
	last := func() rtp.Packet { s := w.sent(); return s[len(s)-1] }
	say(1)
	d.repeats(linkState{known: true, bps: 2e6, loss: 0.01}, now)
	say(2)
	if p := last(); p.PayloadType != 111 || len(p.Payload) != 1 {
		t.Errorf("a good link: %+v", p)
	}
	d.repeats(linkState{known: true, bps: 2e6, loss: 0.2}, now)
	say(3)
	parts, ok := redSplit(last().Payload)
	if last().PayloadType != 63 || !ok || len(parts) != 3 || parts[0].b[0] != 1 || parts[1].b[0] != 2 || parts[2].b[0] != 3 || parts[0].back != 1920 {
		t.Errorf("a bad link: %+v", last())
	}
	// Full, not bad: repeats would make it worse.
	d.repeats(linkState{known: true, bps: 100_000, loss: 0.2, limited: true, full: true}, now)
	if say(4); last().PayloadType != 111 {
		t.Errorf("a full link: %+v", last())
	}
	d.repeats(linkState{known: true, bps: 2e6, loss: 0.05}, now)
	d.repeats(linkState{known: true, bps: 2e6}, now.Add(redHold/2))
	if d.red != 1 {
		t.Error("stops at once")
	}
	if d.repeats(linkState{known: true, bps: 2e6}, now.Add(2*redHold)); d.red != 0 {
		t.Error("doesn't stop")
	}
}

// hop is the wire under a downlink.
type hop struct {
	mu   sync.Mutex
	pkts [][]byte
	at   []time.Time
}

func (h *hop) Write(hd *rtp.Header, b []byte, _ interceptor.Attributes) (int, error) {
	raw, _ := hd.Marshal()
	h.mu.Lock()
	defer h.mu.Unlock()
	h.pkts, h.at = append(h.pkts, append(raw, b...)), append(h.at, time.Now())
	return len(b), nil
}

func (h *hop) of(ssrc uint32) (out []rtp.Packet, raw [][]byte) {
	h.mu.Lock()
	defer h.mu.Unlock()
	for _, b := range h.pkts {
		var p rtp.Packet
		if p.Unmarshal(b) == nil && p.SSRC == ssrc {
			out, raw = append(out, p), append(raw, b)
		}
	}
	return
}

func testDownlink(t *testing.T) (d *downlink, sound, picture interceptor.RTPWriter, h *hop) {
	d = &downlink{est: newEstimator(), streams: map[uint32]*downStream{}}
	h = &hop{}
	ext := []interceptor.RTPHeaderExtension{{URI: "http://www.ietf.org/id/draft-holmer-rmcat-transport-wide-cc-extensions-01", ID: 3}}
	sound = d.BindLocalStream(&interceptor.StreamInfo{SSRC: 1, MimeType: webrtc.MimeTypeOpus, RTPHeaderExtensions: ext}, h)
	picture = d.BindLocalStream(&interceptor.StreamInfo{SSRC: 2, SSRCRetransmission: 3, PayloadTypeRetransmission: 97, MimeType: webrtc.MimeTypeVP8, RTPHeaderExtensions: ext}, h)
	t.Cleanup(func() { d.Close() })
	return
}

// A client that can't take RED gets the same packet again, the same to the
// bit: anything else under the same number would break the encryption.
func TestRepeatsAreTheSamePacket(t *testing.T) {
	d, sound, _, h := testDownlink(t)
	d.repeat(1, 2)
	b := []byte("hello")
	hd := &rtp.Header{Version: 2, SSRC: 1, SequenceNumber: 5}
	_, _ = sound.Write(hd, b, nil)
	copy(b, "other") // the caller may use its buffer again
	hd2 := &rtp.Header{Version: 2, SSRC: 1, SequenceNumber: 6}
	_, _ = sound.Write(hd2, b, nil)
	waitFor(t, "the repeats", time.Second, func() bool { _, raw := h.of(1); return len(raw) == 6 })
	_, raw := h.of(1)
	by := map[string]int{}
	for _, r := range raw {
		by[string(r)]++
	}
	if len(by) != 2 {
		t.Errorf("%d different packets under 2 numbers", len(by))
	}
}

// On a narrow link sound leaves at once and pictures wait their turn, a
// repair gets a number of its own, and a paused picture is let go.
func TestSoundBeforePictures(t *testing.T) {
	d, sound, picture, h := testDownlink(t)
	now := time.Now()
	d.est.bps, d.est.heardAt, d.est.limited = 200_000, now, now
	for i := range 40 { // 48 kB: two seconds of this link
		_, _ = picture.Write(&rtp.Header{Version: 2, SSRC: 2, SequenceNumber: uint16(i)}, make([]byte, 1200), nil)
	}
	_, _ = sound.Write(&rtp.Header{Version: 2, SSRC: 1}, []byte("hello"), nil)
	if s, _ := h.of(1); len(s) != 1 {
		t.Fatal("sound has to wait")
	}
	if v, _ := h.of(2); len(v) > 4 {
		t.Fatalf("%d pictures at once", len(v))
	}
	time.Sleep(200 * time.Millisecond)
	v, _ := h.of(2)
	if len(v) < 3 || len(v) > 20 {
		t.Errorf("%d packets in 0.2 s at 200 kbit/s", len(v))
	}
	_, _ = picture.Write(&rtp.Header{Version: 2, SSRC: 3, SequenceNumber: 900}, append([]byte{0, 1}, "again"...), nil)
	_, _ = picture.Write(&rtp.Header{Version: 2, SSRC: 3, SequenceNumber: 900}, append([]byte{0, 2}, "again"...), nil)
	waitFor(t, "the repairs", 2*time.Second, func() bool { r, _ := h.of(3); return len(r) == 2 })
	if r, _ := h.of(3); r[0].SequenceNumber == r[1].SequenceNumber {
		t.Error("two repairs under one number")
	}
	d.paused(2)
	time.Sleep(20 * time.Millisecond)
	v, _ = h.of(2)
	time.Sleep(150 * time.Millisecond)
	_, _ = picture.Write(&rtp.Header{Version: 2, SSRC: 3, SequenceNumber: 901}, append([]byte{0, 3}, "again"...), nil)
	time.Sleep(50 * time.Millisecond)
	if v2, _ := h.of(2); len(v2) != len(v) || len(v2) == 40 {
		t.Errorf("%d packets after it was paused at %d", len(v2), len(v))
	}
	if r, _ := h.of(3); len(r) != 2 {
		t.Error("repairs what it gave up")
	}
}

// Pictures sent and nothing heard for a while: the link is worse than thought.
func TestSilenceCounts(t *testing.T) {
	e, now := newEstimator(), time.Now()
	e.tick(now, true)
	if e.bps != estStart {
		t.Error("a client that never reports is not silent")
	}
	e.heardAt = now.Add(-3 * time.Second)
	e.tick(now, true)
	if e.bps >= estStart {
		t.Error("still", e.bps)
	}
}

type heardQuality struct {
	mu   sync.Mutex
	last qualityFrame
}

// qualitySignal passes frames on and keeps the last call.quality.
type qualitySignal struct {
	Signal
	q heardQuality
}

func (s *qualitySignal) Send(b []byte) bool {
	var f qualityFrame
	if json.Unmarshal(b, &f) == nil && f.Op == "call.quality" {
		s.q.mu.Lock()
		s.q.last = f
		s.q.mu.Unlock()
	}
	return s.Signal.Send(b)
}

func (s *qualitySignal) quality() qualityFrame {
	s.q.mu.Lock()
	defer s.q.mu.Unlock()
	return s.q.last
}

// One person's weak link costs them the picture, not the sound, and costs
// nobody else anything.
func TestWeakListenerOnlyPausesTheirs(t *testing.T) {
	const call = "k_weak"
	s, _ := newTestSFU(t, Config{})
	alice, bob, carol := newPeer(t, s, call, "alice"), newPeer(t, s, call, "bob"), newPeer(t, s, call, "carol")
	sig := map[*peer]*qualitySignal{}
	for _, p := range []*peer{alice, bob, carol} {
		sig[p] = &qualitySignal{Signal: p.sig}
		if err := s.Join(call, p.who, p.sid, sig[p]); err != nil {
			t.Fatal(err)
		}
	}
	alice.send(30)
	defer alice.stop()
	waitFor(t, "both see alice", 10*time.Second, func() bool { return hears(bob, "alice", 20, 60) && hears(carol, "alice", 20, 60) })

	stop, weak := make(chan struct{}), s.room(call).get("d_bob")
	var once, done sync.WaitGroup
	once.Add(1)
	done.Add(1)
	go func() {
		defer done.Done()
		first := true
		for {
			weak.down.est.mu.Lock()
			weak.down.est.bps, weak.down.est.limited = 80_000, time.Now()
			weak.down.est.mu.Unlock()
			if first {
				first = false
				once.Done()
			}
			select {
			case <-stop:
				return
			case <-time.After(20 * time.Millisecond):
			}
		}
	}()
	once.Wait()
	waitFor(t, "bob is told", 6*time.Second, func() bool {
		q := sig[bob].quality()
		return len(q.Paused) == 1 && q.You != nil && q.You.Level == qualityPoor
	})
	time.Sleep(300 * time.Millisecond)
	b0, c0 := bob.received(), carol.received()
	time.Sleep(time.Second)
	b1, c1 := bob.received(), carol.received()
	if n := b1["alice/camera"] - b0["alice/camera"]; n > 40 {
		t.Errorf("bob still gets %d packets of pictures a second", n)
	}
	if n := b1["alice/mic"] - b0["alice/mic"]; n < 35 {
		t.Errorf("bob gets %d packets of sound a second", n)
	}
	if n := c1["alice/camera"] - c0["alice/camera"]; n < 60 {
		t.Errorf("carol gets only %d packets of pictures a second", n)
	}
	u := s.room(call).get("d_alice").published()
	for _, u := range u {
		if u.source == 1 && u.wanted() < 0.9*u.target() {
			t.Errorf("alice is asked for %.0f, for bob's sake", u.wanted())
		}
	}
	if q := sig[carol].quality(); len(q.Paused) != 0 || !slices.ContainsFunc(q.People, func(l levelOf) bool { return l.Device == "d_bob" && l.Level == qualityPoor }) {
		t.Errorf("carol is told %+v", q)
	}
	close(stop)
	done.Wait()
	weak.down.est.mu.Lock()
	weak.down.est.bps, weak.down.est.limited, weak.down.est.link = 3_000_000, time.Time{}, 0
	weak.down.est.mu.Unlock()
	waitFor(t, "bob's picture comes back", 10*time.Second, func() bool { return len(sig[bob].quality().Paused) == 0 })
	n := bob.received()["alice/camera"]
	waitFor(t, "and plays", 5*time.Second, func() bool { return bob.received()["alice/camera"] > n+60 })
}

// A small copy of the camera is asked for only while somebody needs it, and
// is as small as the weakest of them needs.
func TestSmallCopyIsAskedFor(t *testing.T) {
	cfg := Config{}
	cfg.defaults()
	r := &room{sfu: &SFU{cfg: cfg}, id: "k"}
	sig := &chanSignal{c: make(chan []byte, 16)}
	p := &participant{room: r, sig: sig, smallTx: &webrtc.RTPTransceiver{}}
	now := time.Now()
	told := func() (all []int) {
		for {
			select {
			case b := <-sig.c:
				var f smallFrame
				if err := json.Unmarshal(b, &f); err != nil || f.Op != "call.small" {
					t.Fatalf("%s", b)
				}
				all = append(all, f.KBPS)
			default:
				return
			}
		}
	}
	p.askSmall(200_000, now)
	p.askSmall(90_000, now)
	p.askSmall(130_000, now)
	if got := told(); !slices.Equal(got, []int{150, 75}) {
		t.Errorf("asked for %v", got)
	}
	for i := range 20 { // the weakest went: more, after a while
		now = now.Add(time.Second)
		p.askSmall(130_000, now)
		p.smallTick(now)
		if i < 6 && len(told()) > 0 {
			t.Errorf("grows after %d s", i+1)
		}
	}
	if p.smallOn != 100 {
		t.Errorf("it is %d", p.smallOn)
	}
	told()
	for range 20 {
		now = now.Add(time.Second)
		p.smallTick(now)
	}
	if got := told(); !slices.Equal(got, []int{0}) {
		t.Errorf("unused: %v", got)
	}
	(&participant{room: r, sig: sig}).askSmall(90_000, now)
	if got := told(); got != nil {
		t.Errorf("asked an app that can't: %v", got)
	}
}

// Of those with room for a good picture the weakest sets its size; one with
// little room sets nothing.
func TestWhoSetsThePicture(t *testing.T) {
	u, d, _ := slotOn(1)
	for _, c := range []struct {
		allow []float64
		want  float64
	}{
		{[]float64{1_500_000, 60_000}, 1_500_000},
		{[]float64{1_500_000, 700_000, 60_000}, 700_000},
		{[]float64{400_000, 60_000}, 400_000},
		{[]float64{1_500_000, 499_000}, 1_500_000},
		{[]float64{10_000}, minTarget},
	} {
		subs := []*downTrack{}
		for _, a := range c.allow {
			x := newDownTrack(d.p, d.kind, 0)
			x.setSource(u)
			x.setAllow(a)
			subs = append(subs, x)
		}
		u.subs.Store(&subs)
		if got := u.wanted(); got != c.want {
			t.Errorf("%v: %.0f, want %.0f", c.allow, got, c.want)
		}
	}
}

// Browsers send packets again that arrived already, to see what their link
// carries: only a repair of what is missing goes on.
func TestRepairsAreWantedOnce(t *testing.T) {
	r := &repairer{missing: map[uint16]*missingPacket{}}
	now := time.Now()
	for _, seq := range []uint16{65533, 65534, 1, 2} { // 65535 and 0 got lost
		r.got(seq, now)
	}
	for _, c := range []struct {
		seq  uint16
		want bool
	}{{65534, false}, {2, false}, {0, true}, {0, false}, {65535, true}, {65535, false}, {3, true}, {3, false}} {
		if got := r.wants(c.seq); got != c.want {
			t.Errorf("%d: %v", c.seq, got)
		} else if got {
			r.got(c.seq, now)
		}
	}
}
