// SPDX-License-Identifier: AGPL-3.0-or-later

package api_test

import (
	"context"
	"encoding/json"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/coder/websocket"
	"github.com/pion/ice/v4"
	"github.com/pion/rtcp"
	"github.com/pion/rtp"
	"github.com/pion/webrtc/v4"

	"homewren/internal/config"
	"homewren/internal/sfu"
	"homewren/internal/store"
)

// Calls profile v2 end to end: real Pion clients negotiate over homewren's
// WebSocket, send RTP to homewren's in-process SFU, and receive each other's.

// mediaEnv is an env with the real SFU on a loopback UDP port.
func mediaEnv(t *testing.T, opts ...func(*config.Config)) (*env, *sfu.SFU) {
	t.Helper()
	e := newEnv(t, append([]func(*config.Config){func(c *config.Config) {
		c.Calls = true
		c.CallSweep = 50 * time.Millisecond
		c.CallEmptyGrace = 300 * time.Millisecond
	}}, opts...)...)
	m, err := sfu.New(sfu.Config{UDP: "127.0.0.1:0", IPs: []string{"127.0.0.1"}}, nil)
	if err != nil {
		t.Fatal(err)
	}
	e.api.EnableCalls(m)
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { e.api.RunCalls(ctx); close(done) }()
	t.Cleanup(func() { cancel(); <-done; m.Close() })
	return e, m
}

// mediaPeer is one device in a call: its HFCP WebSocket and a plain Pion
// PeerConnection with no ICE servers, as the spec requires.
type mediaPeer struct {
	t     *testing.T
	c     *client
	call  string
	sid   string
	ws    *websocket.Conn
	ctx   context.Context
	stop  context.CancelFunc
	pc    *webrtc.PeerConnection
	audio *webrtc.TrackLocalStaticRTP
	video *webrtc.TrackLocalStaticRTP

	mu      sync.Mutex
	tracks  map[string]sfu.TrackInfo
	people  []map[string]any
	closed  string
	errors  []string
	got     map[string]*atomic.Int64
	keyReq  atomic.Bool
	sentA   atomic.Int64
	sentV   atomic.Int64
	sending chan struct{}

	// How this app treats call.recording (recording_test.go).
	old     bool // it doesn't know it
	mute    bool // it knows it, and never confirms
	notices []recNotice
}

func newMediaPeer(t *testing.T, c *client, call string) *mediaPeer {
	t.Helper()
	se := webrtc.SettingEngine{}
	se.SetIncludeLoopbackCandidate(true)
	se.SetNetworkTypes([]webrtc.NetworkType{webrtc.NetworkTypeUDP4})
	se.SetICEMulticastDNSMode(ice.MulticastDNSModeDisabled)
	m := &webrtc.MediaEngine{}
	if err := m.RegisterDefaultCodecs(); err != nil {
		t.Fatal(err)
	}
	pc, err := webrtc.NewAPI(webrtc.WithMediaEngine(m), webrtc.WithSettingEngine(se)).NewPeerConnection(webrtc.Configuration{ICEServers: []webrtc.ICEServer{}})
	if err != nil {
		t.Fatal(err)
	}
	ctx, stop := context.WithCancel(context.Background())
	p := &mediaPeer{t: t, c: c, call: call, sid: "sid-" + c.device[2:14], ctx: ctx, stop: stop, pc: pc,
		got: map[string]*atomic.Int64{}, sending: make(chan struct{})}
	p.audio, _ = webrtc.NewTrackLocalStaticRTP(webrtc.RTPCodecCapability{MimeType: webrtc.MimeTypeOpus, ClockRate: 48000, Channels: 2}, "mic", "me")
	p.video, _ = webrtc.NewTrackLocalStaticRTP(webrtc.RTPCodecCapability{MimeType: webrtc.MimeTypeVP8, ClockRate: 90000}, "camera", "me")
	for _, tr := range []*webrtc.TrackLocalStaticRTP{p.audio, p.video} {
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
		mid := ""
		for _, tx := range pc.GetTransceivers() {
			if tx.Receiver() == recv {
				mid = tx.Mid()
			}
		}
		n := &atomic.Int64{}
		p.mu.Lock()
		p.got[mid] = n
		p.mu.Unlock()
		for {
			if _, _, err := tr.ReadRTP(); err != nil {
				return
			}
			n.Add(1)
		}
	})
	u := "ws" + strings.TrimPrefix(c.e.srv.URL, "http") + "/v1/ws"
	ws, _, err := websocket.Dial(ctx, u, nil)
	if err != nil {
		t.Fatal(err)
	}
	ws.SetReadLimit(1 << 20)
	p.ws = ws
	p.send(map[string]any{"op": "auth", "token": c.token})
	t.Cleanup(p.close)
	go p.readLoop()
	return p
}

func (p *mediaPeer) close() {
	select {
	case <-p.sending:
	default:
		close(p.sending)
	}
	p.ws.Close(websocket.StatusNormalClosure, "")
	p.stop()
	p.pc.Close()
}

func (p *mediaPeer) send(v any) {
	b, _ := json.Marshal(v)
	_ = p.ws.Write(p.ctx, websocket.MessageText, b)
}

func (p *mediaPeer) join() {
	op := map[string]any{"op": "call.join", "call": p.call, "sid": p.sid}
	if !p.old {
		op["notices"] = []string{"recording"}
	}
	p.send(op)
}

func (p *mediaPeer) readLoop() {
	for {
		_, b, err := p.ws.Read(p.ctx)
		if err != nil {
			return
		}
		var f struct {
			Op     string                   `json:"op"`
			SDP    string                   `json:"sdp"`
			Tracks map[string]sfu.TrackInfo `json:"tracks"`
			People []map[string]any         `json:"people"`
			Reason string                   `json:"reason"`
			Error  *struct{ Code string }   `json:"error"`
			recNotice
		}
		if json.Unmarshal(b, &f) != nil {
			continue
		}
		switch f.Op {
		case "call.offer":
			p.mu.Lock()
			p.tracks = f.Tracks
			p.mu.Unlock()
			if err := p.pc.SetRemoteDescription(webrtc.SessionDescription{Type: webrtc.SDPTypeOffer, SDP: f.SDP}); err != nil {
				p.t.Errorf("offer: %v", err)
				continue
			}
			ans, err := p.pc.CreateAnswer(nil)
			if err != nil {
				p.t.Errorf("answer: %v", err)
				continue
			}
			g := webrtc.GatheringCompletePromise(p.pc)
			_ = p.pc.SetLocalDescription(ans)
			<-g
			p.send(map[string]any{"op": "call.answer", "call": p.call, "sid": p.sid, "sdp": p.pc.LocalDescription().SDP})
		case "call.roster":
			p.mu.Lock()
			p.tracks, p.people = f.Tracks, f.People
			p.mu.Unlock()
		case "call.recording":
			f.recNotice.Reason = f.Reason
			p.noticed(f.recNotice)
		case "call.closed":
			p.mu.Lock()
			p.closed = f.Reason
			p.mu.Unlock()
		case "error":
			p.mu.Lock()
			p.errors = append(p.errors, f.Error.Code)
			p.mu.Unlock()
		}
	}
}

// publish sends 50 audio packets and 30 three-packet VP8 frames a second.
func (p *mediaPeer) publish() {
	go func() {
		tick := time.NewTicker(20 * time.Millisecond)
		defer tick.Stop()
		var as, vs uint16
		var at, vt uint32
		frame := 0
		for n := 0; ; n++ {
			select {
			case <-p.sending:
				return
			case <-tick.C:
			}
			if p.audio.WriteRTP(&rtp.Packet{Header: rtp.Header{Version: 2, SequenceNumber: as, Timestamp: at}, Payload: make([]byte, 80)}) == nil {
				p.sentA.Add(1)
			}
			as++
			at += 960
			frames := 1 + n%2
			for f := 0; f < frames; f++ {
				key := frame%30 == 0 || p.keyReq.Swap(false)
				for k := 0; k < 3; k++ {
					pl := make([]byte, 1000)
					if k == 0 {
						pl[0] = 0x10
					}
					if !key {
						pl[1] = 0x01
					}
					if p.video.WriteRTP(&rtp.Packet{Header: rtp.Header{Version: 2, SequenceNumber: vs, Timestamp: vt, Marker: k == 2}, Payload: pl}) == nil {
						p.sentV.Add(1)
					}
					vs++
				}
				vt += 3000
				frame++
			}
		}
	}()
}

func (p *mediaPeer) stopPublishing() {
	select {
	case <-p.sending:
	default:
		close(p.sending)
	}
}

// from sums what arrived from one person, per source.
func (p *mediaPeer) from(addr string) (audio, video int64) {
	p.mu.Lock()
	defer p.mu.Unlock()
	for mid, n := range p.got {
		if ti, ok := p.tracks[mid]; ok && ti.Addr == addr {
			if ti.Source == sfu.SourceMic {
				audio += n.Load()
			} else {
				video += n.Load()
			}
		}
	}
	return
}

func (p *mediaPeer) closedReason() string {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.closed
}

func (p *mediaPeer) errorCodes() []string {
	p.mu.Lock()
	defer p.mu.Unlock()
	return slices.Clone(p.errors)
}

func mediaWait(t *testing.T, what string, d time.Duration, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(d)
	for !cond() {
		if time.Now().After(deadline) {
			t.Fatalf("timed out: %s", what)
		}
		time.Sleep(20 * time.Millisecond)
	}
}

// 37. A three-person video call through homewren: real RTP from each member
// reaches the other two, presence comes from the media connections (no
// polling, no hints needed), and ending the call closes everyone's session.
func TestA37CallsMediaFlows(t *testing.T) {
	e, m := mediaEnv(t)
	alice, bob, charlie, dave := e.user("alice"), e.user("bob"), e.user("charlie"), e.user("dave")
	g := alice.group("Family", bob, charlie)
	k := alice.startCall(g.ID, "video").Call
	bob.joinCall(k.ID) // charlie doesn't answer by REST: connecting media is joining

	pa, pb, pc := newMediaPeer(t, alice, k.ID), newMediaPeer(t, bob, k.ID), newMediaPeer(t, charlie, k.ID)
	for _, p := range []*mediaPeer{pa, pb, pc} {
		p.join()
	}
	mediaWait(t, "three media connections", 10*time.Second, func() bool { return len(m.Connected(k.ID)) == 3 })
	got := charlie.waitCall(g.ID, func(c store.Call) bool { return len(c.Participants) == 3 })
	if got.State != "active" || !slices.Equal(got.Participants, []string{"alice", "bob", "charlie"}) {
		t.Fatalf("call from presence: %+v", got)
	}

	// A non-member can't get a media session.
	pd := newMediaPeer(t, dave, k.ID)
	pd.join()
	mediaWait(t, "dave refused", 5*time.Second, func() bool { return slices.Contains(pd.errorCodes(), "not_found") })

	for _, p := range []*mediaPeer{pa, pb, pc} {
		p.publish()
	}
	time.Sleep(3 * time.Second)
	for _, p := range []*mediaPeer{pa, pb, pc} {
		p.stopPublishing()
	}
	time.Sleep(300 * time.Millisecond)
	peers := map[string]*mediaPeer{"alice": pa, "bob": pb, "charlie": pc}
	for name, p := range peers {
		for other, o := range peers {
			a, v := p.from(other)
			if name == other {
				if a+v != 0 {
					t.Errorf("%s got its own media back", name)
				}
				continue
			}
			sa, sv := o.sentA.Load(), o.sentV.Load()
			t.Logf("%s ← %s: audio %d/%d, video %d/%d packets", name, other, a, sa, v, sv)
			if a < sa*95/100 || v < sv*90/100 || sa < 100 {
				t.Errorf("%s ← %s: audio %d/%d, video %d/%d", name, other, a, sa, v, sv)
			}
		}
	}

	// Charlie is removed from the group: his media session closes.
	alice.must("DELETE", "/v1/conversations/"+g.ID+"/members/charlie", nil, nil)
	mediaWait(t, "charlie's session closed", 5*time.Second, func() bool { return pc.closedReason() == sfu.ReasonRemoved })
	mediaWait(t, "two left", 5*time.Second, func() bool { return len(m.Connected(k.ID)) == 2 })

	// Ending the call closes the others'.
	alice.must("POST", "/v1/calls/"+k.ID+"/end", nil, nil)
	mediaWait(t, "sessions closed on end", 5*time.Second, func() bool {
		return pb.closedReason() == sfu.ReasonEnded && len(m.Calls()) == 0
	})
}

// 37. Hanging up: the last media connection going ends the call after the
// grace, with the log message, and nobody needs to send a hint.
func TestA37CallsMediaHangup(t *testing.T) {
	e, m := mediaEnv(t)
	alice, bob := e.user("alice"), e.user("bob")
	d := alice.direct(bob)
	k := alice.startCall(d.ID, "audio").Call
	pa, pb := newMediaPeer(t, alice, k.ID), newMediaPeer(t, bob, k.ID)
	pa.join()
	pb.join()
	bob.waitCall(d.ID, func(c store.Call) bool { return c.State == "active" && len(c.Participants) == 2 })
	before := bob.seq()
	pa.send(map[string]any{"op": "call.leave", "call": k.ID, "sid": pa.sid})
	pb.close() // bob's app just goes away
	ended, _ := bob.waitEvent(before, "call.ended", k.ID)
	if *ended.EndReason != "hangup" {
		t.Fatalf("ended: %+v", ended)
	}
	if msg := bob.lastCallMessage(d.ID); !strings.HasPrefix(*msg.Fallback, "Voice call · ") {
		t.Fatalf("log: %q", *msg.Fallback)
	}
	mediaWait(t, "no rooms", 5*time.Second, func() bool { return len(m.Calls()) == 0 })
}
