// SPDX-License-Identifier: AGPL-3.0-or-later

package api_test

import (
	"bytes"
	"context"
	"encoding/json"
	"sync"
	"testing"
	"time"

	"github.com/coder/websocket"
	"github.com/pion/rtp"
	"github.com/pion/webrtc/v4"

	"homewren/internal/config"
	"homewren/internal/store"
)

// rawPeer is one side of a bridge's call that sends and receives raw
// packets of whatever codec the server offers.
type rawPeer struct {
	*mediaPeer
	mu   sync.Mutex
	got  map[uint8][][]byte // payloads by payload type
	dtmf string
}

func newRawPeer(t *testing.T, c *client, call, codec string, pub webrtc.RTPCodecCapability) *rawPeer {
	t.Helper()
	p := &rawPeer{got: map[uint8][][]byte{}}
	pc, err := webrtc.NewPeerConnection(webrtc.Configuration{ICEServers: []webrtc.ICEServer{}})
	if err != nil {
		t.Fatal(err)
	}
	ctx, stop := context.WithCancel(context.Background())
	p.mediaPeer = &mediaPeer{t: t, c: c, call: call, sid: "sid-raw-" + c.token[len(c.token)-6:], ctx: ctx, stop: stop, pc: pc}
	p.audio, _ = webrtc.NewTrackLocalStaticRTP(pub, "mic", "me")
	if _, err := pc.AddTrack(p.audio); err != nil {
		t.Fatal(err)
	}
	pc.OnTrack(func(tr *webrtc.TrackRemote, _ *webrtc.RTPReceiver) {
		for {
			pkt, _, err := tr.ReadRTP()
			if err != nil {
				return
			}
			p.mu.Lock()
			p.got[pkt.PayloadType] = append(p.got[pkt.PayloadType], bytes.Clone(pkt.Payload))
			p.mu.Unlock()
		}
	})
	ws, _, err := websocket.Dial(ctx, "ws"+c.e.srv.URL[4:]+"/v1/ws", nil)
	if err != nil {
		t.Fatal(err)
	}
	ws.SetReadLimit(1 << 20)
	p.ws = ws
	p.send(map[string]any{"op": "auth", "token": c.token})
	t.Cleanup(func() { ws.CloseNow(); stop(); pc.Close() })
	go p.loop()
	join := map[string]any{"op": "call.join", "call": call, "sid": p.sid, "notices": []string{"recording"}}
	if codec != "" {
		join["codec"] = codec
	}
	p.send(join)
	return p
}

func (p *rawPeer) loop() {
	for {
		_, b, err := p.ws.Read(p.ctx)
		if err != nil {
			return
		}
		var f struct {
			Op, SDP, Digits string
			recNotice
		}
		_ = json.Unmarshal(b, &f)
		switch f.Op {
		case "call.offer":
			if p.pc.SetRemoteDescription(webrtc.SessionDescription{Type: webrtc.SDPTypeOffer, SDP: f.SDP}) != nil {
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
		case "call.recording":
			p.noticed(f.recNotice)
		case "call.dtmf":
			p.mu.Lock()
			p.dtmf += f.Digits
			p.mu.Unlock()
		}
	}
}

func (p *rawPeer) talk(b byte) {
	go func() {
		for n := 0; p.ctx.Err() == nil; n++ {
			_ = p.audio.WriteRTP(&rtp.Packet{Header: rtp.Header{Version: 2, SequenceNumber: uint16(n), Timestamp: uint32(n * 160)}, Payload: bytes.Repeat([]byte{b}, 160)})
			time.Sleep(20 * time.Millisecond)
		}
	}()
}

func (p *rawPeer) heard(pt uint8, b byte) int {
	p.mu.Lock()
	defer p.mu.Unlock()
	n := 0
	for _, pl := range p.got[pt] {
		if len(pl) == 160 && pl[0] == b && pl[159] == b {
			n++
		}
	}
	return n
}

// A call through a bridge carries the bridge's codec both ways, unchanged,
// and dial-pad keys reach the bridge.
func TestBridgeCallMedia(t *testing.T) {
	for _, tc := range []struct {
		codec string
		pt    uint8
		mime  string
	}{{"", 0, webrtc.MimeTypePCMU}, {"PCMA", 8, webrtc.MimeTypePCMA}, {"G722", 9, webrtc.MimeTypeG722}} {
		t.Run("codec "+tc.codec, func(t *testing.T) {
			e, m := mediaEnv(t, func(c *config.Config) { c.CallEmptyGrace = 10 * time.Second })
			pub := webrtc.RTPCodecCapability{MimeType: tc.mime, ClockRate: 8000}
			alice := e.user("alice")
			b := phoneBridge(e, alice)
			b.putUser(friend, "+1 415 555 0123", "+14155550123")
			conv := b.portal("direct", "", "alice", "+14155550123", friend)
			var r callResp
			b.must("POST", "/v1/bridge/conversations/"+conv.ID+"/call", "", map[string]string{"line": "us"}, &r)
			alice.joinCall(r.Call.ID)
			far := newRawPeer(t, &client{e: e, token: b.token, user: store.User{Addr: "bridge"}}, r.Call.ID, tc.codec, pub)
			mediaWait(t, "the bridge connected", 10*time.Second, func() bool { return len(m.Connected(r.Call.ID)) == 1 })
			near := newRawPeer(t, alice, r.Call.ID, "", pub)
			mediaWait(t, "both connected", 10*time.Second, func() bool { return len(m.Connected(r.Call.ID)) == 2 })
			far.talk(0x11)
			near.talk(0x22)
			mediaWait(t, "audio both ways", 10*time.Second, func() bool { return near.heard(tc.pt, 0x11) > 20 && far.heard(tc.pt, 0x22) > 20 })
			near.send(map[string]any{"op": "call.dtmf", "call": r.Call.ID, "sid": near.sid, "digits": "12#"})
			mediaWait(t, "keys", 5*time.Second, func() bool { far.mu.Lock(); defer far.mu.Unlock(); return far.dtmf == "12#" })
		})
	}
}
