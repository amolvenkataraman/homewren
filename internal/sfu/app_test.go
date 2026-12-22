// SPDX-License-Identifier: AGPL-3.0-or-later

package sfu

import (
	"net"
	"net/netip"
	"strings"
	"testing"
	"time"

	"github.com/pion/stun/v4"
	"github.com/pion/webrtc/v4"
)

// app is an XMPP app: one PeerConnection, or one each for sound and picture.
type app struct{ pcs []*peer }

func newApp(t *testing.T, s *SFU, call, name string, video, split bool) *app {
	if !split {
		return &app{[]*peer{newPeerWith(t, s, call, name, true, video)}}
	}
	return &app{[]*peer{newPeerWith(t, s, call, name, true, false), newPeerWith(t, s, call, name, false, true)}}
}

func (a *app) local(t *testing.T, make func(*webrtc.PeerConnection) (webrtc.SessionDescription, error)) (out []string) {
	t.Helper()
	for _, p := range a.pcs {
		d, err := make(p.pc)
		if err != nil {
			t.Fatal(err)
		}
		done := webrtc.GatheringCompletePromise(p.pc)
		if err := p.pc.SetLocalDescription(d); err != nil {
			t.Fatal(err)
		}
		<-done
		out = append(out, p.pc.LocalDescription().SDP)
	}
	return out
}

func (a *app) remote(t *testing.T, typ webrtc.SDPType, texts []string) {
	t.Helper()
	for i, p := range a.pcs {
		if err := p.pc.SetRemoteDescription(webrtc.SessionDescription{Type: typ, SDP: texts[i]}); err != nil {
			t.Fatal(err)
		}
	}
}

// join connects the app: it offers, or this server does.
func (a *app) join(t *testing.T, s *SFU, call string, video, offers bool) {
	t.Helper()
	p := a.pcs[0]
	m := AppMedia{Video: video, Split: len(a.pcs) == 2}
	if offers {
		m.Offer = a.local(t, func(pc *webrtc.PeerConnection) (webrtc.SessionDescription, error) { return pc.CreateOffer(nil) })
	}
	out, err := s.JoinApp(call, p.who, p.sid, p.sig, m)
	if err != nil {
		t.Fatal(err)
	}
	for _, text := range out {
		if strings.Contains(text, "ice-lite") {
			t.Error("ICE-lite with an XMPP app: neither side might pick a path")
		}
	}
	if offers {
		a.remote(t, webrtc.SDPTypeAnswer, out)
		return
	}
	a.remote(t, webrtc.SDPTypeOffer, out)
	ans := a.local(t, func(pc *webrtc.PeerConnection) (webrtc.SessionDescription, error) { return pc.CreateAnswer(nil) })
	if err := s.AnswerApp(call, p.who.Device, p.sid, ans); err != nil {
		t.Fatal(err)
	}
}

func (a *app) send() {
	for _, p := range a.pcs {
		p.send(20)
	}
}

// got is the packets of sound and picture the app received.
func (a *app) got() (audio, video int64) {
	for i, p := range a.pcs {
		p.mu.Lock()
		for _, tx := range p.pc.GetTransceivers() {
			if c := p.got[tx.Mid()]; c != nil {
				if tx.Kind() == webrtc.RTPCodecTypeAudio && i == 0 {
					audio += c.Load()
				} else {
					video += c.Load()
				}
			}
		}
		p.mu.Unlock()
	}
	return
}

func TestAppCalls(t *testing.T) {
	for _, x := range []struct {
		name                 string
		video, split, offers bool
	}{
		{"audio, the app calls", false, false, true},
		{"audio, we call", false, false, false},
		{"video, the app calls", true, false, true},
		{"video, we call", true, false, false},
		{"video in two parts, the app calls", true, true, true},
		{"video in two parts, we call", true, true, false},
	} {
		t.Run(x.name, func(t *testing.T) {
			t.Parallel()
			s, _ := newTestSFU(t, Config{})
			call := "k_app"
			bob := newPeer(t, s, call, "bob")
			if err := bob.join(); err != nil {
				t.Fatal(err)
			}
			a := newApp(t, s, call, "alice", x.video, x.split)
			a.join(t, s, call, x.video, x.offers)
			bob.send(20)
			a.send()
			waitFor(t, "sound and picture both ways", 15*time.Second, func() bool {
				au, vi := a.got()
				return au > 50 && (vi > 90 || !x.video) && hears(bob, "alice", 50, map[bool]int64{true: 90}[x.video])
			})
			if len(s.Connected(call)) != 2 {
				t.Errorf("connected: %v", s.Connected(call))
			}
			// Muting there and hanging up here reach nothing they shouldn't.
			if err := s.Mute(call, bob.who.Device, bob.sid, false, false, false); err != nil {
				t.Fatal(err)
			}
			s.Leave(call, "d_alice", "", ReasonEnded)
			waitFor(t, "the app gone", 5*time.Second, func() bool { return len(s.Connected(call)) == 1 })
			bob.stop()
			for _, p := range a.pcs {
				p.stop()
			}
		})
	}
}

// Two XMPP apps talk to each other through the server.
func TestAppToApp(t *testing.T) {
	s, _ := newTestSFU(t, Config{})
	a, b := newApp(t, s, "k_two", "alice", true, false), newApp(t, s, "k_two", "bob", true, true)
	a.join(t, s, "k_two", true, true)
	b.join(t, s, "k_two", true, false)
	a.send()
	b.send()
	waitFor(t, "both ways", 15*time.Second, func() bool {
		a1, v1 := a.got()
		a2, v2 := b.got()
		return a1 > 50 && v1 > 90 && a2 > 50 && v2 > 90
	})
}

// The media port says which address it sees someone at, and calls still work.
func TestSTUNAnswer(t *testing.T) {
	s, _ := newTestSFU(t, Config{})
	c, err := net.Dial("udp4", s.udp.LocalAddr().String())
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	req := stun.MustBuild(stun.TransactionID, stun.BindingRequest)
	if _, err := c.Write(req.Raw); err != nil {
		t.Fatal(err)
	}
	b := make([]byte, 500)
	c.SetReadDeadline(time.Now().Add(3 * time.Second))
	n, err := c.Read(b)
	if err != nil {
		t.Fatal(err)
	}
	res := &stun.Message{Raw: b[:n]}
	var at stun.XORMappedAddress
	if err := res.Decode(); err != nil || res.Type != stun.BindingSuccess || res.TransactionID != req.TransactionID || at.GetFrom(res) != nil {
		t.Fatalf("answer: %v %v", err, res)
	}
	if at.String() != c.LocalAddr().String() {
		t.Errorf("told %s, is %s", at, c.LocalAddr())
	}
	// Anything else isn't answered: allocations (TURN), checks for a call that isn't there.
	for _, m := range []*stun.Message{
		stun.MustBuild(stun.TransactionID, stun.NewType(stun.MethodAllocate, stun.ClassRequest)),
		stun.MustBuild(stun.TransactionID, stun.BindingRequest, stun.NewUsername("a:b")),
	} {
		c.Write(m.Raw)
	}
	c.Write([]byte{0, 1, 0, 200, 0x21, 0x12, 0xa4, 0x42, 1, 2, 3, 4, 5, 6, 7, 8, 9, 10, 11, 12})
	c.SetReadDeadline(time.Now().Add(300 * time.Millisecond))
	if n, err := c.Read(b); err == nil {
		t.Errorf("answered: % x", b[:n])
	}
}

// An app can be on the LAN, but can't point the server at itself or its wire.
func TestAppAddresses(t *testing.T) {
	s := &SFU{cfg: Config{IPs: []string{"192.168.1.2"}}}
	for a, want := range map[string]bool{"192.168.1.9": true, "100.64.0.3": true, "203.0.113.5": true, "fd00::5": true, "127.0.0.1": false,
		"::1": false, "::ffff:127.0.0.1": false, "169.254.169.254": false, "fe80::1": false, "255.255.255.255": false} {
		if got := s.appAddr(netip.MustParseAddr(a)); got != want {
			t.Errorf("%s: %v", a, got)
		}
	}
}

// An app elsewhere is told no private address of this server's, and its own
// private addresses are not used.
func TestAppPublicOnly(t *testing.T) {
	s, _ := newTestSFU(t, Config{})
	p := newPeerWith(t, s, "k_far", "alice", true, false)
	out, err := s.JoinApp("k_far", p.who, p.sid, p.sig, AppMedia{Public: true})
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(out[0], "a=candidate") {
		t.Errorf("told:\n%s", out[0])
	}
	a, err := s.session("k_far", p.who.Device, p.sid)
	if err != nil {
		t.Fatal(err)
	}
	for ip, want := range map[string]bool{"192.168.1.9": false, "10.0.0.1": false, "127.0.0.1": false, "100.64.0.3": false, "fd00::5": false, "8.8.4.4": true} {
		if got := linkCandidate("1 1 udp 1 "+ip+" 4000 typ host", a.app.addr); got != want {
			t.Errorf("%s: %v", ip, got)
		}
	}
}
