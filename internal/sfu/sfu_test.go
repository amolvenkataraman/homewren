// SPDX-License-Identifier: AGPL-3.0-or-later

package sfu

import (
	"encoding/json"
	"fmt"
	"slices"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/pion/ice/v4"
	"github.com/pion/rtcp"
	"github.com/pion/rtp"
	"github.com/pion/sdp/v3"
	"github.com/pion/webrtc/v4"
)

// chanSignal stands in for a WebSocket.
type chanSignal struct{ c chan []byte }

func (s *chanSignal) Send(b []byte) bool {
	select {
	case s.c <- b:
		return true
	default:
		return false
	}
}

// presenceLog records the SFU's presence callbacks.
type presenceLog struct {
	mu    sync.Mutex
	calls []string
}

func (p *presenceLog) note(id string) {
	p.mu.Lock()
	p.calls = append(p.calls, id)
	p.mu.Unlock()
}

func newTestSFU(t *testing.T, cfg Config) (*SFU, *presenceLog) {
	t.Helper()
	if cfg.UDP == "" {
		cfg.UDP = "127.0.0.1:0"
	}
	if cfg.IPs == nil {
		cfg.IPs = []string{"127.0.0.1"}
	}
	pl := &presenceLog{}
	s, err := New(cfg, pl.note)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(s.Close)
	return s, pl
}

// peer is a test participant: a plain Pion client that publishes Opus-like
// audio and VP8-like video and counts what it receives, per mid.
type peer struct {
	t      *testing.T
	s      *SFU
	call   string
	who    Who
	sid    string
	sig    *chanSignal
	pc     *webrtc.PeerConnection
	audio  *webrtc.TrackLocalStaticRTP
	video  *webrtc.TrackLocalStaticRTP
	levelX uint8

	mu       sync.Mutex
	tracks   map[string]TrackInfo // latest mid map
	roster   []rosterEntry
	speakers []string
	closed   string
	offers   int
	got      map[string]*atomic.Int64 // mid -> packets
	keyReq   atomic.Bool
	onAsk    bool // keyframes only when asked, after the first
	stopSend chan struct{}
	sentA    atomic.Int64
	notices  chan recordingFrame // call.recording frames, when it wants them
	sentV    atomic.Int64
}

func newPeer(t *testing.T, s *SFU, call, name string, nets ...webrtc.NetworkType) *peer {
	t.Helper()
	return newPeerWith(t, s, call, name, true, true, nets...)
}

func newPeerWith(t *testing.T, s *SFU, call, name string, audio, video bool, nets ...webrtc.NetworkType) *peer {
	t.Helper()
	if len(nets) == 0 {
		nets = []webrtc.NetworkType{webrtc.NetworkTypeUDP4}
	}
	se := webrtc.SettingEngine{}
	se.SetICEMulticastDNSMode(ice.MulticastDNSModeDisabled)
	se.SetIncludeLoopbackCandidate(true)
	se.SetNetworkTypes(nets)
	m := &webrtc.MediaEngine{}
	if err := m.RegisterDefaultCodecs(); err != nil {
		t.Fatal(err)
	}
	if err := m.RegisterHeaderExtension(webrtc.RTPHeaderExtensionCapability{URI: sdp.AudioLevelURI}, webrtc.RTPCodecTypeAudio); err != nil {
		t.Fatal(err)
	}
	api := webrtc.NewAPI(webrtc.WithMediaEngine(m), webrtc.WithSettingEngine(se))
	pc, err := api.NewPeerConnection(webrtc.Configuration{}) // no ICE servers, as the spec requires
	if err != nil {
		t.Fatal(err)
	}
	p := &peer{t: t, s: s, call: call, who: Who{Device: "d_" + name, User: "u_" + name, Addr: name},
		sid: "sid-" + name + "-0001", sig: &chanSignal{c: make(chan []byte, 512)}, pc: pc,
		got: map[string]*atomic.Int64{}, stopSend: make(chan struct{})}
	p.audio, _ = webrtc.NewTrackLocalStaticRTP(webrtc.RTPCodecCapability{MimeType: webrtc.MimeTypeOpus, ClockRate: 48000, Channels: 2}, "mic", name)
	p.video, _ = webrtc.NewTrackLocalStaticRTP(webrtc.RTPCodecCapability{MimeType: webrtc.MimeTypeVP8, ClockRate: 90000}, "camera", name)
	for i, tr := range []*webrtc.TrackLocalStaticRTP{p.audio, p.video} {
		if i == 0 && !audio || i == 1 && !video {
			continue
		}
		snd, err := pc.AddTrack(tr)
		if err != nil {
			t.Fatal(err)
		}
		go func() {
			for {
				pkts, _, err := snd.ReadRTCP()
				if err != nil {
					return
				}
				for _, k := range pkts {
					if _, ok := k.(*rtcp.PictureLossIndication); ok {
						p.keyReq.Store(true)
					}
				}
			}
		}()
	}
	pc.OnTrack(func(tr *webrtc.TrackRemote, recv *webrtc.RTPReceiver) {
		var mid string
		for _, tx := range pc.GetTransceivers() {
			if tx.Receiver() == recv {
				mid = tx.Mid()
			}
		}
		p.mu.Lock()
		c := p.got[mid]
		if c == nil {
			c = &atomic.Int64{}
			p.got[mid] = c
		}
		p.mu.Unlock()
		for {
			if _, _, err := tr.ReadRTP(); err != nil {
				return
			}
			c.Add(1)
		}
	})
	t.Cleanup(func() { pc.Close() })
	go p.signalLoop()
	return p
}

func (p *peer) join() error { return p.s.Join(p.call, p.who, p.sid, p.sig) }

func (p *peer) signalLoop() {
	for b := range p.sig.c {
		var f struct {
			Op       string               `json:"op"`
			SDP      string               `json:"sdp"`
			Tracks   map[string]TrackInfo `json:"tracks"`
			People   []rosterEntry        `json:"people"`
			Speakers []string             `json:"speakers"`
			Reason   string               `json:"reason"`
		}
		if err := json.Unmarshal(b, &f); err != nil {
			p.t.Errorf("bad frame %s", b)
			continue
		}
		switch f.Op {
		case "call.offer":
			p.mu.Lock()
			p.tracks = f.Tracks
			p.offers++
			p.mu.Unlock()
			if err := p.answerOffer(f.SDP); err != nil && p.pc.SignalingState() != webrtc.SignalingStateClosed { // closed: the test is over
				p.t.Errorf("%s answering: %v", p.who.Addr, err)
			}
		case "call.roster":
			p.mu.Lock()
			p.tracks, p.roster = f.Tracks, f.People
			p.mu.Unlock()
		case "call.speakers":
			p.mu.Lock()
			p.speakers = f.Speakers
			p.mu.Unlock()
		case "call.recording":
			var rf recordingFrame
			_ = json.Unmarshal(b, &rf)
			if p.notices != nil {
				p.notices <- rf
			}
		case "call.closed":
			p.mu.Lock()
			p.closed = f.Reason
			p.mu.Unlock()
		}
	}
}

func (p *peer) answerOffer(offer string) error {
	if err := p.pc.SetRemoteDescription(webrtc.SessionDescription{Type: webrtc.SDPTypeOffer, SDP: offer}); err != nil {
		return err
	}
	ans, err := p.pc.CreateAnswer(nil)
	if err != nil {
		return err
	}
	done := webrtc.GatheringCompletePromise(p.pc)
	if err := p.pc.SetLocalDescription(ans); err != nil {
		return err
	}
	<-done
	for _, tx := range p.pc.GetTransceivers() {
		if s := tx.Sender(); s != nil && tx.Kind() == webrtc.RTPCodecTypeAudio {
			for _, e := range s.GetParameters().HeaderExtensions {
				if e.URI == sdp.AudioLevelURI {
					p.mu.Lock()
					p.levelX = uint8(e.ID)
					p.mu.Unlock()
				}
			}
		}
	}
	return p.s.Answer(p.call, p.who.Device, p.sid, p.pc.LocalDescription().SDP)
}

// send publishes 50 audio packets and 30 video frames (3 packets each,
// ~1 Mbit/s) a second until stopped. level is the RFC 6464 level to tag
// audio with (0 loudest, 127 silent).
func (p *peer) send(level uint8) {
	go func() {
		tick := time.NewTicker(20 * time.Millisecond)
		defer tick.Stop()
		var aseq, vseq uint16
		var ats, vts uint32
		frame := 0
		for n := 0; ; n++ {
			select {
			case <-p.stopSend:
				return
			case <-tick.C:
			}
			ap := &rtp.Packet{Header: rtp.Header{Version: 2, SequenceNumber: aseq, Timestamp: ats}, Payload: make([]byte, 80)}
			p.mu.Lock()
			lx := p.levelX
			p.mu.Unlock()
			if lx != 0 {
				_ = ap.Header.SetExtension(lx, []byte{0x80 | level})
			}
			if p.audio.WriteRTP(ap) == nil {
				p.sentA.Add(1)
			}
			aseq++
			ats += 960
			// 30 fps on a 20 ms tick: 3 frames every 2 ticks.
			frames := 1
			if n%2 == 1 {
				frames = 2
			}
			for f := 0; f < frames; f++ {
				key := frame == 0 || !p.onAsk && frame%30 == 0 || p.keyReq.Swap(false)
				for k := 0; k < 3; k++ {
					payload := make([]byte, 1100)
					payload[0] = 0x00 // X=0, N=0, S=0, PID=0
					if k == 0 {
						payload[0] = 0x10 // S: start of the frame's first partition
					}
					if key {
						payload[1] = 0x00 // P=0: keyframe
					} else {
						payload[1] = 0x01
					}
					vp := &rtp.Packet{Header: rtp.Header{Version: 2, SequenceNumber: vseq, Timestamp: vts, Marker: k == 2}, Payload: payload}
					if p.video.WriteRTP(vp) == nil {
						p.sentV.Add(1)
					}
					vseq++
				}
				vts += 3000
				frame++
			}
		}
	}()
}

func (p *peer) stop() {
	select {
	case <-p.stopSend:
	default:
		close(p.stopSend)
	}
}

// received sums packets per publisher and source from the mid map.
func (p *peer) received() map[string]int64 {
	p.mu.Lock()
	defer p.mu.Unlock()
	out := map[string]int64{}
	for mid, c := range p.got {
		if ti, ok := p.tracks[mid]; ok {
			out[ti.Addr+"/"+ti.Source] += c.Load()
		}
	}
	return out
}

func (p *peer) state() (closed string, roster []rosterEntry, speakers []string, offers int) {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.closed, slices.Clone(p.roster), slices.Clone(p.speakers), p.offers
}

func waitFor(t *testing.T, what string, d time.Duration, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(d)
	for time.Now().Before(deadline) {
		if cond() {
			return
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatalf("timed out waiting for %s", what)
}

func connectedSet(s *SFU, call string) []string {
	c := s.Connected(call)
	slices.Sort(c)
	return c
}

// Three people in a call: each one's audio and video reach the other two
// through the SFU, and nobody gets their own media back.
func TestThreeWayRTP(t *testing.T) {
	s, pl := newTestSFU(t, Config{})
	const call = "k_three"
	names := []string{"alice", "bob", "charlie"}
	var peers []*peer
	for _, n := range names {
		p := newPeer(t, s, call, n)
		if err := p.join(); err != nil {
			t.Fatal(err)
		}
		peers = append(peers, p)
	}
	waitFor(t, "all three connected", 10*time.Second, func() bool { return len(s.Connected(call)) == 3 })
	pl.mu.Lock()
	if len(pl.calls) == 0 || pl.calls[0] != call {
		t.Errorf("presence callbacks: %v", pl.calls)
	}
	pl.mu.Unlock()
	for _, p := range peers {
		p.send(30) // all speaking
	}
	time.Sleep(4 * time.Second)
	for _, p := range peers {
		p.stop()
	}
	time.Sleep(300 * time.Millisecond)

	for _, p := range peers {
		got := p.received()
		for _, o := range peers {
			if o == p {
				if got[o.who.Addr+"/mic"] != 0 || got[o.who.Addr+"/camera"] != 0 {
					t.Errorf("%s got its own media back: %v", p.who.Addr, got)
				}
				continue
			}
			a, v := got[o.who.Addr+"/mic"], got[o.who.Addr+"/camera"]
			sa, sv := o.sentA.Load(), o.sentV.Load()
			t.Logf("%s ← %s: audio %d/%d, video %d/%d", p.who.Addr, o.who.Addr, a, sa, v, sv)
			// Audio flows from the start; video from the first keyframe after subscribing.
			if a < sa*90/100 {
				t.Errorf("%s got %d of %s's %d audio packets", p.who.Addr, a, o.who.Addr, sa)
			}
			if v < sv*80/100 {
				t.Errorf("%s got %d of %s's %d video packets", p.who.Addr, v, o.who.Addr, sv)
			}
		}
		_, roster, speakers, _ := p.state()
		if len(roster) != 3 {
			t.Errorf("%s roster: %+v", p.who.Addr, roster)
		}
		if len(speakers) == 0 {
			t.Errorf("%s saw no active speakers", p.who.Addr)
		}
	}
	st := s.Stats()
	t.Logf("stats: %+v", st)
	if st.PacketsOut < st.PacketsIn { // each packet goes to two others
		t.Errorf("stats: out %d < in %d", st.PacketsOut, st.PacketsIn)
	}
}

// Leaving frees the leaver's slots; the next person to publish reuses them
// without a new offer, and still gets through (continuous numbering, keyframe).
func TestLeaveAndSlotReuse(t *testing.T) {
	s, _ := newTestSFU(t, Config{})
	const call = "k_reuse"
	alice := newPeer(t, s, call, "alice")
	bob := newPeer(t, s, call, "bob")
	for _, p := range []*peer{alice, bob} {
		if err := p.join(); err != nil {
			t.Fatal(err)
		}
		p.send(100)
	}
	waitFor(t, "alice hears bob", 10*time.Second, func() bool { return alice.received()["bob/mic"] > 20 })
	bob.stop()
	s.Leave(call, bob.who.Device, bob.sid, ReasonLeft)
	waitFor(t, "bob gone", 5*time.Second, func() bool { return len(s.Connected(call)) == 1 })
	_, _, _, offersBefore := alice.state()

	charlie := newPeer(t, s, call, "charlie")
	if err := charlie.join(); err != nil {
		t.Fatal(err)
	}
	charlie.send(100)
	waitFor(t, "alice gets charlie's audio and video", 10*time.Second, func() bool {
		g := alice.received()
		return g["charlie/mic"] > 50 && g["charlie/camera"] > 50
	})
	if _, _, _, offers := alice.state(); offers != offersBefore {
		t.Errorf("alice got %d new offers; slots should have been reused", offers-offersBefore)
	}
	alice.stop()
	charlie.stop()
}

// Limits: per call and per user.
func TestLimits(t *testing.T) {
	s, _ := newTestSFU(t, Config{MaxPerCall: 2, MaxPerUser: 1})
	a := newPeer(t, s, "k_lim", "alice")
	b := newPeer(t, s, "k_lim", "bob")
	c := newPeer(t, s, "k_lim", "charlie")
	if err := a.join(); err != nil {
		t.Fatal(err)
	}
	if err := b.join(); err != nil {
		t.Fatal(err)
	}
	if err := c.join(); err != ErrLimit {
		t.Fatalf("third in a call of two: %v", err)
	}
	a2 := newPeer(t, s, "k_other", "alice")
	a2.who.Device = "d_alice2"
	if err := a2.join(); err != ErrLimit {
		t.Fatalf("second session for a user limited to one: %v", err)
	}
	if err := s.Join("k_lim", Who{Device: "d_x", User: "u_x"}, "short", &chanSignal{c: make(chan []byte, 1)}); err != ErrBadSID {
		t.Fatalf("bad sid: %v", err)
	}
}

// A second join from the same device replaces the first session; the same
// sid re-attaches instead.
func TestReplaceAndReattach(t *testing.T) {
	s, _ := newTestSFU(t, Config{})
	a := newPeer(t, s, "k_rep", "alice")
	if err := a.join(); err != nil {
		t.Fatal(err)
	}
	waitFor(t, "connected", 10*time.Second, func() bool { return len(s.Connected("k_rep")) == 1 })
	// Same sid from "another socket": the outstanding state is re-sent, no new session.
	sig2 := &chanSignal{c: make(chan []byte, 16)}
	if err := s.Join("k_rep", a.who, a.sid, sig2); err != nil {
		t.Fatal(err)
	}
	if len(s.Connected("k_rep")) != 1 {
		t.Fatal("re-attach dropped the session")
	}
	select {
	case b := <-sig2.c:
		t.Logf("re-attach frame: %.60s", b)
	case <-time.After(2 * time.Second):
		t.Fatal("nothing sent to the re-attached socket")
	}
	// A new sid replaces it.
	a2 := newPeer(t, s, "k_rep", "alice")
	a2.sid = "sid-alice-0002"
	if err := a2.join(); err != nil {
		t.Fatal(err)
	}
	waitFor(t, "the new session connected", 10*time.Second, func() bool {
		return len(s.Connected("k_rep")) == 1 && s.rooms["k_rep"] != nil && s.rooms["k_rep"].get("d_alice").sid == a2.sid
	})
	s.Detach(sig2)
	s.CloseCall("k_rep", ReasonEnded)
	waitFor(t, "closed", 5*time.Second, func() bool { c, _, _, _ := a2.state(); return c == ReasonEnded })
	if len(s.Calls()) != 0 {
		t.Errorf("rooms left: %v", s.Calls())
	}
}

func TestVP8Keyframe(t *testing.T) {
	cases := []struct {
		b    []byte
		want bool
	}{
		{[]byte{0x10, 0x00}, true},
		{[]byte{0x10, 0x01}, false},
		{[]byte{0x00, 0x00}, false},                  // not the start of a frame
		{[]byte{0x90, 0x80, 0x81, 0x23, 0x00}, true}, // X, I with 15-bit picture id
		{[]byte{0x90, 0xe0, 0x05, 0x01, 0x02, 0x01}, false},
		{nil, false},
	}
	for i, c := range cases {
		if got := vp8Keyframe(c.b); got != c.want {
			t.Errorf("%d: %x → %v", i, c.b, got)
		}
	}
	_ = fmt.Sprint()
}

// ICE over TCP, for networks that block UDP: a client that can only use TCP
// still gets media through the server's TCP port.
func TestICETCP(t *testing.T) {
	s, _ := newTestSFU(t, Config{TCP: "127.0.0.1:0"})
	if s.TCPPort() == 0 {
		t.Fatal("no TCP port")
	}
	const call = "k_tcp"
	var peers []*peer
	for _, n := range []string{"alice", "bob"} {
		p := newPeer(t, s, call, n, webrtc.NetworkTypeTCP4)
		if err := p.join(); err != nil {
			t.Fatal(err)
		}
		peers = append(peers, p)
	}
	waitFor(t, "both connected over TCP", 15*time.Second, func() bool { return len(s.Connected(call)) == 2 })
	for _, p := range peers {
		p.send(30)
	}
	time.Sleep(3 * time.Second)
	for _, p := range peers {
		p.stop()
	}
	time.Sleep(300 * time.Millisecond)
	for i, p := range peers {
		o := peers[1-i]
		got := p.received()
		a, v := got[o.who.Addr+"/mic"], got[o.who.Addr+"/camera"]
		t.Logf("%s ← %s over TCP: audio %d/%d, video %d/%d", p.who.Addr, o.who.Addr, a, o.sentA.Load(), v, o.sentV.Load())
		if a < o.sentA.Load()*80/100 || v < o.sentV.Load()*70/100 {
			t.Errorf("%s got too little of %s's media over TCP", p.who.Addr, o.who.Addr)
		}
		pair, err := p.pc.SCTP().Transport().ICETransport().GetSelectedCandidatePair()
		if err != nil || pair == nil || pair.Remote.Protocol != webrtc.ICEProtocolTCP || pair.Remote.Port != uint16(s.TCPPort()) {
			t.Errorf("%s: selected pair %v (%v), want TCP to port %d", p.who.Addr, pair, err, s.TCPPort())
		}
	}
}

// Two people who turn something on at the same moment get a slot each: one
// slot for both would leave one of them unseen or unheard.
func TestSlotsAtOnce(t *testing.T) {
	s, _ := newTestSFU(t, Config{})
	r := &room{sfu: s, id: "k_test"}
	for i := range 200 {
		p, err := newParticipant(s, Who{Device: "d_test"}, "sid", nil)
		if err != nil {
			t.Fatal(err)
		}
		p.room = r
		var ups [4]*upTrack
		var wg sync.WaitGroup
		for j := range ups {
			ups[j] = bareUpTrack(&participant{room: r}, 1, webrtc.RTPCodecTypeVideo, nil)
			wg.Add(1)
			go func() {
				defer wg.Done()
				p.subscribe(ups[j])
			}()
		}
		wg.Wait()
		has := map[*upTrack]bool{}
		for _, d := range p.slotList() {
			has[d.source()] = true
		}
		p.pc.Close()
		if len(has) != len(ups) || has[nil] {
			t.Fatalf("try %d: %d of %d have a slot", i, len(has), len(ups))
		}
	}
}
