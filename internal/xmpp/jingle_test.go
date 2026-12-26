// SPDX-License-Identifier: AGPL-3.0-or-later

package xmpp_test

import (
	"context"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/pion/ice/v4"
	"github.com/pion/webrtc/v4"
	"github.com/pion/webrtc/v4/pkg/media"

	"homewren/internal/sfu"
	"homewren/internal/store"
	"homewren/internal/xmpp"
)

// Calls with XMPP apps (spec §14.14). The apps are real XMPP connections
// that speak Jingle, with Pion for their sound and picture.

const (
	jmiNS  = "urn:xmpp:jingle-message:0"
	jinNS  = "urn:xmpp:jingle:1"
	rtpNS  = "urn:xmpp:jingle:apps:rtp:1"
	callID = "0b1f8f0e-7c1c-4a44-9e39-5d2f6f1d2a01"
)

func newCallEnv(t *testing.T) *env {
	t.Helper()
	e := newEnv(t)
	e.callsOn()
	return e
}

func (e *env) callsOn() {
	t := e.t
	t.Helper()
	m, err := sfu.New(sfu.Config{UDP: "127.0.0.1:0", IPs: []string{"127.0.0.1"}}, nil)
	if err != nil {
		t.Fatal(err)
	}
	e.api.EnableCalls(m)
	e.xs.UseCalls(e.api.XMPPCalls())
	e.api.OnCallLeft = e.xs.CallLeft
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { e.api.RunCalls(ctx); close(done) }()
	t.Cleanup(func() { cancel(); <-done; m.Close() })
}

// phone is an XMPP app in a call.
type phone struct {
	*xc
	video, split bool
	sid          string
	pcs          []*webrtc.PeerConnection
	audioIn      atomic.Int64
	videoIn      atomic.Int64
	names        []string
}

func (e *env) phone(user, res, caps string, video, split bool) *phone {
	e.t.Helper()
	p := &phone{xc: e.login(user, res), video: video, split: split, names: []string{"audio", "video"}}
	p.iq("set", "", `<enable xmlns='urn:xmpp:carbons:2'/>`)
	p.sendf(`<presence><c xmlns='http://jabber.org/protocol/caps' hash='sha-1' node='%s' ver='x'/></presence>`, caps)
	return p
}

// media opens the app's connections and starts sending.
func (p *phone) media() {
	p.t.Helper()
	kinds := []string{webrtc.MimeTypeOpus}
	if p.video {
		kinds = append(kinds, webrtc.MimeTypeVP8)
	}
	for i, mime := range kinds {
		if i == 0 || p.split {
			se := webrtc.SettingEngine{}
			se.SetICEMulticastDNSMode(ice.MulticastDNSModeDisabled)
			se.SetIncludeLoopbackCandidate(true)
			se.SetNetworkTypes([]webrtc.NetworkType{webrtc.NetworkTypeUDP4})
			me := &webrtc.MediaEngine{}
			if err := me.RegisterDefaultCodecs(); err != nil {
				p.t.Fatal(err)
			}
			pc, err := webrtc.NewAPI(webrtc.WithSettingEngine(se), webrtc.WithMediaEngine(me)).NewPeerConnection(webrtc.Configuration{})
			if err != nil {
				p.t.Fatal(err)
			}
			p.t.Cleanup(func() { pc.Close() })
			pc.OnTrack(func(tr *webrtc.TrackRemote, _ *webrtc.RTPReceiver) {
				n := &p.audioIn
				if tr.Kind() == webrtc.RTPCodecTypeVideo {
					n = &p.videoIn
				}
				for {
					if _, _, err := tr.ReadRTP(); err != nil {
						return
					}
					n.Add(1)
				}
			})
			p.pcs = append(p.pcs, pc)
		}
		tr, err := webrtc.NewTrackLocalStaticSample(webrtc.RTPCodecCapability{MimeType: mime}, "t"+p.names[i], "app")
		if err != nil {
			p.t.Fatal(err)
		}
		if _, err := p.pcs[len(p.pcs)-1].AddTrack(tr); err != nil {
			p.t.Fatal(err)
		}
		done := make(chan struct{})
		p.t.Cleanup(func() { close(done) })
		go func() {
			tick := time.NewTicker(20 * time.Millisecond)
			defer tick.Stop()
			for {
				select {
				case <-done:
					return
				case <-tick.C:
					_ = tr.WriteSample(media.Sample{Data: make([]byte, 200), Duration: 20 * time.Millisecond}) // zeros: a VP8 keyframe
				}
			}
		}()
	}
}

func (p *phone) describe(answer bool) []string {
	p.t.Helper()
	var out []string
	for _, pc := range p.pcs {
		var d webrtc.SessionDescription
		var err error
		if answer {
			d, err = pc.CreateAnswer(nil)
		} else {
			d, err = pc.CreateOffer(nil)
		}
		if err != nil {
			p.t.Fatal(err)
		}
		ready := webrtc.GatheringCompletePromise(pc)
		if err := pc.SetLocalDescription(d); err != nil {
			p.t.Fatal(err)
		}
		<-ready
		out = append(out, pc.LocalDescription().SDP)
	}
	return out
}

func (p *phone) apply(typ webrtc.SDPType, j *xmpp.Element, initiator bool, mids ...string) {
	p.t.Helper()
	texts, bundled, err := xmpp.JingleToSDP(j, initiator, mids...)
	if err != nil {
		p.t.Fatalf("%v: %s", err, j)
	}
	if p.video && bundled == p.split {
		p.t.Errorf("bundled %v for an app that splits: %v", bundled, p.split)
	}
	for i, pc := range p.pcs {
		if err := pc.SetRemoteDescription(webrtc.SessionDescription{Type: typ, SDP: texts[i]}); err != nil {
			p.t.Fatalf("%v\n%s", err, texts[i])
		}
	}
}

func (p *phone) jingle(peer, action, inner string) {
	p.t.Helper()
	if r := p.iq("set", peer, `<jingle xmlns='`+jinNS+`' action='`+action+`' sid='`+p.sid+`'>`+inner+`</jingle>`); r.Get("type") != "result" {
		p.t.Fatalf("%s: %s", action, r)
	}
}

func (p *phone) propose(to string) {
	p.t.Helper()
	d := `<description xmlns='` + rtpNS + `' media='audio'/>`
	if p.video {
		d += `<description xmlns='` + rtpNS + `' media='video'/>`
	}
	p.sendf(`<message type='chat' to='%s' id='m1'><propose xmlns='%s' id='%s'>%s</propose><store xmlns='urn:xmpp:hints'/></message>`, to, jmiNS, p.sid, d)
}

func (p *phone) say(to, what string) {
	p.t.Helper()
	p.sendf(`<message type='chat' to='%s' id='m2'><%s xmlns='%s' id='%s'/><store xmlns='urn:xmpp:hints'/></message>`, to, what, jmiNS, p.sid)
}

// hear waits for a message of the call's initiation from the server.
func (p *phone) hear(what string) *xmpp.Element {
	p.t.Helper()
	return p.expect(what, func(el *xmpp.Element) bool {
		m := el.Child(jmiNS, what)
		return el.Name() == "message" && m != nil && (p.sid == "" || m.Get("id") == p.sid)
	})
}

// jin waits for a Jingle request and answers it.
func (p *phone) jin(action string) *xmpp.Element {
	p.t.Helper()
	el := p.expect(action, func(el *xmpp.Element) bool {
		j := el.Child(jinNS, "jingle")
		return el.Name() == "iq" && j != nil && j.Get("action") == action
	})
	p.sendf(`<iq type='result' to='%s' id='%s'/>`, el.Get("from"), el.Get("id"))
	return el.Child(jinNS, "jingle")
}

// start is the app's session after "proceed".
func (p *phone) start(peer string) {
	p.t.Helper()
	p.media()
	inner, err := xmpp.SDPToJingle(p.describe(false), p.contents(), !p.split)
	if err != nil {
		p.t.Fatal(err)
	}
	p.jingle(peer, "session-initiate", inner)
	p.apply(webrtc.SDPTypeAnswer, p.jin("session-accept"), false, p.mids()...)
}

func (p *phone) contents() []string {
	if p.video {
		return p.names
	}
	return p.names[:1]
}

// mids are Pion's own, whatever the app calls its contents.
func (p *phone) mids() []string {
	switch {
	case p.split:
		return []string{"0", "0"}
	case p.video:
		return []string{"0", "1"}
	}
	return []string{"0"}
}

// pickUp answers a ringing app: proceed, then the server's session.
func (p *phone) pickUp(peer string) {
	p.t.Helper()
	p.say(peer, "proceed")
	j := p.jin("session-initiate")
	if j.Get("sid") != p.sid {
		p.t.Fatalf("session %s, rang as %s", j.Get("sid"), p.sid)
	}
	p.media()
	p.apply(webrtc.SDPTypeOffer, j, true)
	inner, err := xmpp.SDPToJingle(p.describe(true), []string{"0", "1"}[:len(p.contents())], !p.split)
	if err != nil {
		p.t.Fatal(err)
	}
	p.jingle(peer, "session-accept", inner)
}

func (p *phone) hears() bool { return p.audioIn.Load() > 50 && (!p.video || p.videoIn.Load() > 50) }

func (h *hfcp) lastCall(conv string) *store.Call {
	h.e.t.Helper()
	ms := h.history(conv)
	for i := len(ms) - 1; i >= 0; i-- {
		if ms[i].Call != nil {
			return ms[i].Call
		}
	}
	return nil
}

func (h *hfcp) convs() []store.Conversation {
	h.e.t.Helper()
	var out struct {
		Conversations []store.Conversation `json:"conversations"`
	}
	if code := h.call("GET", "/v1/sync", nil, &out); code != 200 {
		h.e.t.Fatalf("sync: %d", code)
	}
	return out.Conversations
}

func (h *hfcp) current(conv string) *store.Call {
	var c *store.Call
	h.call("GET", "/v1/conversations/"+conv+"/call", nil, &c)
	return c
}

// Two XMPP apps call each other through the server: every mix of apps that
// bundle and ones that don't, with and without a picture.
func TestJingleCall(t *testing.T) {
	for _, x := range []struct {
		name                  string
		video, splitA, splitB bool
	}{
		{"voice", false, false, false},
		{"video", true, false, false},
		{"video from Dino", true, true, false},
		{"video to Dino", true, false, true},
	} {
		t.Run(x.name, func(t *testing.T) {
			e := newCallEnv(t)
			alice := e.user("alice")
			e.user("bob")
			conv := alice.direct("bob").ID
			caps := func(split bool) string {
				if split {
					return "https://dino.im"
				}
				return "https://conversations.im"
			}
			a, b := e.phone("alice", "a1", caps(x.splitA), x.video, x.splitA), e.phone("bob", "b1", caps(x.splitB), x.video, x.splitB)
			b2 := e.phone("bob", "b2", "https://conversations.im", x.video, false)
			a.sid = callID
			a.propose("bob@" + domain)
			if m := a.hear("ringing"); m.Get("from") != "bob@"+domain+"/hfcp" || m.Get("to") != a.jid {
				t.Fatalf("ringing: %s", m)
			}
			in := b.hear("propose")
			if in.Get("from") != "alice@"+domain+"/hfcp" {
				t.Fatalf("rings from %s", in)
			}
			if n := strings.Count(in.String(), "<description"); n != map[bool]int{false: 1, true: 2}[x.video] {
				t.Fatalf("offers: %s", in)
			}
			b.sid = in.Child(jmiNS, "propose").Get("id")
			b2.sid = b.sid
			b2.hear("propose")
			b.pickUp("alice@" + domain + "/hfcp")
			// Bob's other app hears that he answered, as a carbon of his own message.
			b2.expect("answered elsewhere", func(el *xmpp.Element) bool {
				return el.Child("urn:xmpp:carbons:2", "sent") != nil && strings.Contains(el.String(), "<proceed")
			})
			if m := a.hear("proceed"); m.Get("from") != "bob@"+domain+"/hfcp" {
				t.Fatalf("proceed: %s", m)
			}
			a.start("bob@" + domain + "/hfcp")
			waitFor(t, "sound and picture both ways", func() bool { return a.hears() && b.hears() })
			waitFor(t, "both in the call", func() bool {
				c := alice.current(conv)
				return c != nil && c.State == "active" && len(c.Participants) == 2
			})
			// One hangs up: the other app is told, and the call is over.
			a.jingle("bob@"+domain+"/hfcp", "session-terminate", `<reason><success/></reason>`)
			b.jin("session-terminate")
			waitFor(t, "the log entry", func() bool {
				c := alice.lastCall(conv)
				return c != nil && c.State == "ended" && *c.EndReason == "hangup"
			})
		})
	}
}

// XMPP and HFCP apps ring each other; declining, giving up and answering in
// another app reach the XMPP app.
func TestJingleWithHFCPApps(t *testing.T) {
	e := newCallEnv(t)
	alice, bob := e.user("alice"), e.user("bob")
	conv := alice.direct("bob").ID
	a := e.phone("alice", "a1", "https://conversations.im", false, false)
	call := func(h *hfcp, verb string) {
		t.Helper()
		c := h.current(conv)
		if c == nil {
			t.Fatal("no call")
		}
		if code := h.call("POST", "/v1/calls/"+c.ID+"/"+verb, nil, nil); code >= 300 {
			t.Fatalf("%s: %d", verb, code)
		}
	}
	ended := func(reason string) {
		t.Helper()
		waitFor(t, "ended "+reason, func() bool {
			c := alice.lastCall(conv)
			return alice.current(conv) == nil && c != nil && *c.EndReason == reason
		})
	}

	// Bob declines in an HFCP app.
	a.sid = "call-0001"
	a.propose("bob@" + domain)
	a.hear("ringing")
	call(bob, "decline")
	a.hear("reject")
	ended("declined")

	// Alice gives up.
	a.sid = "call-0002"
	a.propose("bob@" + domain)
	a.hear("ringing")
	a.say("bob@"+domain, "retract")
	ended("missed")

	// Bob answers and hangs up before the session is set up.
	a.sid = "call-0003"
	a.propose("bob@" + domain)
	a.hear("ringing")
	call(bob, "join")
	a.hear("proceed")
	call(bob, "leave")
	a.hear("finish")
	ended("hangup")

	// Bob calls from an HFCP app: Alice declines, then he gives up, then she answers in an HFCP app.
	ring := func() {
		t.Helper()
		a.sid = ""
		if code := bob.call("POST", "/v1/conversations/"+conv+"/call", map[string]string{"kind": "audio"}, nil); code != 200 {
			t.Fatalf("start: %d", code)
		}
		a.sid = a.hear("propose").Child(jmiNS, "propose").Get("id")
	}
	ring()
	a.say("bob@"+domain+"/hfcp", "reject")
	ended("declined")
	ring()
	call(bob, "end")
	a.hear("retract")
	ended("missed")
	ring()
	call(alice, "join")
	a.expect("answered elsewhere", func(el *xmpp.Element) bool {
		return el.Child("urn:xmpp:carbons:2", "sent") != nil && strings.Contains(el.String(), "<proceed")
	})
	call(bob, "end")
	ended("hangup")

	// An app that disappears doesn't leave a call ringing.
	a.sid = "call-0004"
	a.propose("bob@" + domain)
	a.hear("ringing")
	a.send(`</stream:stream>`)
	a.nc.Close()
	ended("missed")
}

// What the other end can't be, and what apps look for.
func TestJingleRefused(t *testing.T) {
	e := newCallEnv(t)
	e.user("alice")
	e.user("bob")
	a := e.phone("alice", "a1", "https://conversations.im", false, false)
	peer := "bob@" + domain + "/hfcp"
	if q := a.iq("get", peer, `<query xmlns='http://jabber.org/protocol/disco#info'/>`); !strings.Contains(q.String(), jinNS) || !strings.Contains(q.String(), jmiNS) {
		t.Errorf("features: %s", q)
	}
	if q := a.iq("get", domain, `<services xmlns='urn:xmpp:extdisco:2'/>`); !strings.Contains(q.String(), `type="stun"`) || !strings.Contains(q.String(), "127.0.0.1") {
		t.Errorf("services: %s", q)
	}
	// Unknown people, no sound, an unknown session.
	a.sid = "call-0001"
	a.propose("zed@" + domain)
	a.hear("reject")
	a.sendf(`<message type='chat' to='bob@%s' id='m1'><propose xmlns='%s' id='%s'><description xmlns='%s' media='video'/></propose></message>`, domain, jmiNS, a.sid, rtpNS)
	a.hear("reject")
	if r := a.iq("set", peer, `<jingle xmlns='`+jinNS+`' action='session-terminate' sid='nope-1'/>`); !strings.Contains(r.String(), "unknown-session") {
		t.Errorf("unknown session: %s", r)
	}
	// Without a fingerprint it wouldn't be encrypted: refused, and nobody rings.
	a.jingle(peer, "session-initiate", `<content creator='initiator' name='voice'><description xmlns='`+rtpNS+`' media='audio'><payload-type id='111' name='opus' clockrate='48000' channels='2'/></description><transport xmlns='urn:xmpp:jingle:transports:ice-udp:1' ufrag='abcd' pwd='abcdabcdabcdabcdabcdab'/></content>`)
	a.jin("session-terminate")
}

// Nobody is left in a call alone: not when the other end never connects,
// not when it hangs up first, and not when an app answers and does nothing.
func TestJingleAlone(t *testing.T) {
	defer xmpp.SetCallWaits(2*time.Second, time.Second)()
	e := newCallEnv(t)
	alice, bob := e.user("alice"), e.user("bob")
	conv := alice.direct("bob").ID
	a := e.phone("alice", "a1", "https://conversations.im", false, false)
	peer := "bob@" + domain + "/hfcp"
	over := func() {
		t.Helper()
		waitFor(t, "the end", func() bool { return alice.current(conv) == nil })
	}
	join := func(verb string) {
		t.Helper()
		if code := bob.call("POST", "/v1/calls/"+alice.current(conv).ID+"/"+verb, nil, nil); code >= 300 {
			t.Fatalf("%s: %d", verb, code)
		}
	}

	// Bob answers in an HFCP app that never connects.
	a.sid = "call-0001"
	a.propose("bob@" + domain)
	a.hear("ringing")
	join("join")
	a.hear("proceed")
	a.start(peer)
	if j := a.jin("session-terminate"); !strings.Contains(j.String(), "connectivity-error") {
		t.Errorf("why: %s", j)
	}
	over()

	// He hangs up before connecting: no waiting then.
	xmpp.SetCallWaits(time.Minute, time.Minute)
	a = e.phone("alice", "a2", "https://conversations.im", false, false)
	a.sid = "call-0002"
	a.propose("bob@" + domain)
	a.hear("ringing")
	join("join")
	a.hear("proceed")
	a.start(peer)
	waitFor(t, "alice connected", func() bool { c := alice.current(conv); return c != nil && len(c.Participants) > 0 })
	join("leave")
	a.jin("session-terminate")
	over()

	// Alice's app says it answers a call and then nothing.
	xmpp.SetCallWaits(2*time.Second, time.Second)
	if code := bob.call("POST", "/v1/conversations/"+conv+"/call", map[string]string{"kind": "audio"}, nil); code != 200 {
		t.Fatalf("start: %d", code)
	}
	a.sid = ""
	a.sid = a.hear("propose").Child(jmiNS, "propose").Get("id")
	a.say(peer, "proceed")
	a.jin("session-initiate")
	a.jin("session-terminate")
}

// A phone number, or someone on another server, can't be called from an XMPP
// app; and presence says who can.
func TestJingleReach(t *testing.T) {
	e := newCallEnv(t)
	e.user("alice")
	bob := e.user("bob")
	a := e.phone("alice", "a1", "https://conversations.im", false, false)
	b := e.phone("bob", "b1", "https://conversations.im", false, false)
	_ = b
	p := a.expect("bob's presence", func(el *xmpp.Element) bool {
		return el.Name() == "presence" && el.Get("from") == "bob@"+domain+"/hfcp" && el.Get("type") == ""
	})
	c := p.Child("http://jabber.org/protocol/caps", "c")
	if c == nil || c.Get("ver") == "" || c.Get("hash") != "sha-1" {
		t.Fatalf("capabilities: %s", p)
	}
	node := c.Get("node") + "#" + c.Get("ver")
	if q := a.iq("get", "bob@"+domain+"/hfcp", `<query xmlns='http://jabber.org/protocol/disco#info' node='`+node+`'/>`); !strings.Contains(q.String(), node) || !strings.Contains(q.String(), jinNS) {
		t.Errorf("features: %s", q)
	}
	for i, to := range []string{`tel\2f+14155550123`, `carol\40other.test`} {
		a.sid = "call-000" + string(rune('1'+i))
		a.propose(to + "@" + domain)
		a.hear("reject")
		if q := a.iq("get", to+"@"+domain+"/hfcp", `<query xmlns='http://jabber.org/protocol/disco#info'/>`); strings.Contains(q.String(), jinNS) {
			t.Errorf("%s offers calls: %s", to, q)
		}
	}
	_ = bob
}

// Calls with a contact on another XMPP server: here, two of these servers
// that know each other only over XMPP. Every mix of apps, and HFCP apps too.
func TestJingleAcrossServers(t *testing.T) {
	ea, eb, _ := pair(t, "a.test", "b.test")
	ea.callsOn()
	eb.callsOn()
	alice, bob := ea.user("alice"), eb.user("bob")
	a, b := ea.phone("alice", "a1", "https://conversations.im", true, false), eb.phone("bob", "b1", "https://dino.im", true, true)
	alice.allow("xmpp", "b.test")
	bob.allow("xmpp", "a.test")
	// They have a conversation, so an HFCP app can call from it.
	a.send(`<message type='chat' to='bob@b.test' id='h1'><body>hi</body></message>`)
	b.expect("hi", func(el *xmpp.Element) bool { return el.ChildText("", "body") == "hi" })
	b.send(`<message type='chat' to='alice@a.test' id='h2'><body>hey</body></message>`)
	a.expect("hey", func(el *xmpp.Element) bool { return el.ChildText("", "body") == "hey" })
	conv := func(h *hfcp) string {
		t.Helper()
		for _, c := range h.convs() {
			if c.Type == "direct" {
				if !strings.Contains(strings.Join(c.Features, " "), "calls") {
					t.Errorf("no calls among %v", c.Features)
				}
				return c.ID
			}
		}
		t.Fatal("no conversation")
		return ""
	}
	ca, cb := conv(alice), conv(bob)
	ended := func(reason string) {
		t.Helper()
		for h, c := range map[*hfcp]string{alice: ca, bob: cb} {
			waitFor(t, "ended "+reason, func() bool {
				k := h.lastCall(c)
				return h.current(c) == nil && k != nil && *k.EndReason == reason
			})
		}
	}

	// App to app, with a picture; Bob's doesn't bundle.
	a.sid = callID
	a.propose("bob@b.test")
	a.hear("ringing")
	in := b.hear("propose")
	if in.Get("from") != "alice@a.test/hfcp" {
		t.Fatalf("rings from %s", in)
	}
	b.sid = in.Child(jmiNS, "propose").Get("id")
	b.pickUp("alice@a.test/hfcp")
	a.hear("proceed")
	a.start("bob@b.test/hfcp")
	waitFor(t, "sound and picture both ways", func() bool { return a.hears() && b.hears() })
	b.jingle("alice@a.test/hfcp", "session-terminate", `<reason><success/></reason>`)
	a.jin("session-terminate")
	ended("hangup")
	for _, m := range bob.history(cb) { // one log entry, ours; not the other server's as text
		if m.Call == nil && strings.Contains(body(m), "call") {
			t.Errorf("text %q", body(m))
		}
	}

	// From an HFCP app; Bob declines.
	if code := alice.call("POST", "/v1/conversations/"+ca+"/call", map[string]string{"kind": "audio"}, nil); code != 200 {
		t.Fatalf("start: %d", code)
	}
	b.sid = ""
	b.sid = b.hear("propose").Child(jmiNS, "propose").Get("id")
	b.say("alice@a.test/hfcp", "reject")
	ended("declined")

	// Alice gives up.
	a.sid = "call-0009"
	a.propose("bob@b.test")
	a.hear("ringing")
	b.sid = ""
	b.sid = b.hear("propose").Child(jmiNS, "propose").Get("id")
	a.say("bob@b.test", "retract")
	b.hear("retract")
	ended("missed")

	// Blocked: nobody rings, and it looks as if Bob weren't there.
	b.iq("set", "", `<block xmlns='urn:xmpp:blocking'><item jid='alice@a.test'/></block>`)
	a.sid = "call-0010"
	a.propose("bob@b.test")
	a.hear("reject") // their server says nobody is there
	b.sid = ""
	b.quiet(time.Second, func(el *xmpp.Element) bool { return el.Child(jmiNS, "propose") != nil })
}

// linked is two servers whose Alice and Bob let each other in.
func linked(t *testing.T) (ea, eb *env, alice, bob *hfcp) {
	ea, eb, _ = pair(t, "a.test", "b.test")
	ea.callsOn()
	eb.callsOn()
	alice, bob = ea.user("alice"), eb.user("bob")
	alice.allow("xmpp", "b.test")
	bob.allow("xmpp", "a.test")
	return
}

const conversations = "https://conversations.im"

// Apps that name each other's devices still call through the servers, and
// never learn the other's own address.
func TestJingleNoDirect(t *testing.T) {
	ea, eb, _, _ := linked(t)
	a, b := ea.phone("alice", "a1", conversations, false, false), eb.phone("bob", "b1", conversations, false, false)
	direct := func(el *xmpp.Element) bool { return strings.Contains(el.Get("from"), "/a1") }
	a.sid = callID
	a.propose("bob@b.test/b1")
	a.hear("ringing")
	if m := b.expect("a ring", func(el *xmpp.Element) bool { return el.Child(jmiNS, "propose") != nil }); direct(m) {
		t.Errorf("told where alice is: %s", m)
	}
	b.say("alice@a.test/hfcp", "ringing")
	a.say("bob@b.test/b1", "retract")
	b.hear("retract")
	// What belongs to no call goes nowhere either.
	a.say("bob@b.test/b1", "finish")
	if r := a.iq("set", "bob@b.test/b1", `<jingle xmlns='`+jinNS+`' action='session-info' sid='nope-1'/>`); r.Get("type") != "error" {
		t.Errorf("a session nobody has: %s", r)
	}
	b.quiet(time.Second, func(el *xmpp.Element) bool { return el.Name() != "presence" && direct(el) })
}

// Calling each other at once makes one call, not two that end each other.
func TestJingleBothCall(t *testing.T) {
	ea, eb, alice, _ := linked(t)
	a, b := ea.phone("alice", "a1", conversations, false, false), eb.phone("bob", "b1", conversations, false, false)
	b.send(`<message type='chat' to='alice@a.test' id='h2'><body>hey</body></message>`)
	a.expect("hey", func(el *xmpp.Element) bool { return el.ChildText("", "body") == "hey" })
	conv := alice.convs()[0].ID
	a.sid, b.sid = "call-aaaa", "call-bbbb"
	a.propose("bob@b.test")
	b.propose("alice@a.test")
	a.hear("proceed")
	b.hear("proceed")
	done := make(chan struct{})
	go func() { defer close(done); a.start("bob@b.test/hfcp") }()
	b.start("alice@a.test/hfcp")
	<-done
	waitFor(t, "sound both ways", func() bool { return a.hears() && b.hears() })
	if c := alice.current(conv); c == nil || c.State != "active" {
		t.Errorf("call: %+v", c)
	}
}

// Someone Bob's rules don't let in can't make his apps ring.
func TestJingleStranger(t *testing.T) {
	ea, eb, _ := pair(t, "a.test", "b.test")
	ea.callsOn()
	eb.callsOn()
	ea.user("mallory")
	bob := eb.user("bob")
	m, b := ea.phone("mallory", "m1", "https://conversations.im", false, false), eb.phone("bob", "b1", "https://conversations.im", false, false)
	m.sid = callID
	m.propose("bob@b.test")
	b.quiet(3*time.Second, func(el *xmpp.Element) bool { return el.Child(jmiNS, "propose") != nil })
	if n := len(bob.convs()); n != 0 {
		t.Errorf("%d conversations", n)
	}
}
