// SPDX-License-Identifier: AGPL-3.0-or-later

package api_test

import (
	"bytes"
	"context"
	"encoding/binary"
	"math"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/pion/opus"
	"github.com/pion/rtp"
	"github.com/pion/webrtc/v4"

	"homewren/internal/api"
	"homewren/internal/callrec/callrectest"
	"homewren/internal/config"
	"homewren/internal/sfu"
	"homewren/internal/store"
)

// Call recording end to end (spec §6.9): real clients, real Opus, and the
// recording listened to: each person is a tone of their own.

type recNotice struct {
	ID, State, By, Reason, Who string
	ToneEvery                  int `json:"tone_every"`
}

func (p *mediaPeer) noticed(n recNotice) {
	p.mu.Lock()
	p.notices = append(p.notices, n)
	quiet := p.mute
	p.mu.Unlock()
	if n.State == "on" && !quiet {
		p.send(map[string]any{"op": "call.recording_ok", "call": p.call, "sid": p.sid, "id": n.ID})
	}
}

func (p *mediaPeer) lastNotice() recNotice {
	p.mu.Lock()
	defer p.mu.Unlock()
	if len(p.notices) == 0 {
		return recNotice{}
	}
	return p.notices[len(p.notices)-1]
}

// sing sends a tone, as Opus.
func (p *mediaPeer) sing(f float64) {
	e, err := opus.NewEncoder(opus.WithSampleRate(48000), opus.WithChannels(1), opus.WithBitrate(32000))
	if err != nil {
		p.t.Fatal(err)
	}
	go func() {
		tick := time.NewTicker(20 * time.Millisecond)
		defer tick.Stop()
		pcm, buf := make([]byte, 1920), make([]byte, 1500)
		for i := 0; ; i++ {
			select {
			case <-p.sending:
				return
			case <-p.ctx.Done():
				return
			case <-tick.C:
			}
			for j := range 960 {
				binary.LittleEndian.PutUint16(pcm[2*j:], uint16(int16(8000*math.Sin(2*math.Pi*f*float64(i*960+j)/48000))))
			}
			n, err := e.Encode(pcm, buf)
			if err != nil {
				return
			}
			_ = p.audio.WriteRTP(&rtp.Packet{Header: rtp.Header{Version: 2, SequenceNumber: uint16(i), Timestamp: uint32(i * 960)}, Payload: bytes.Clone(buf[:n])})
		}
	}()
}

type recRig struct {
	*env
	t      *testing.T
	m      *sfu.SFU
	conv   store.Conversation
	call   string
	people []*client
	peers  []*mediaPeer
}

var recTones = []float64{500, 900, 1500}

// recCall is a call all of these people are in, each singing their tone.
func recCall(t *testing.T, e *env, m *sfu.SFU, conv store.Conversation, people ...*client) *recRig {
	t.Helper()
	r := &recRig{env: e, t: t, m: m, conv: conv, people: people}
	r.call = people[0].startCall(conv.ID, "audio").Call.ID
	for i, c := range people {
		if i > 0 {
			c.joinCall(r.call)
		}
		p := newMediaPeer(t, c, r.call)
		p.join()
		p.sing(recTones[i])
		r.peers = append(r.peers, p)
	}
	mediaWait(t, "everyone connected", 10*time.Second, func() bool { return len(m.Connected(r.call)) == len(people) })
	return r
}

// waitOff is the notice that ended a recording, once it arrived: it comes
// over the socket, which nothing orders against an answer over HTTP.
func (p *mediaPeer) waitOff() (n recNotice) {
	p.t.Helper()
	mediaWait(p.t, "the end of the notice", 5*time.Second, func() bool { n = p.lastNotice(); return n.State == "off" })
	return n
}

func (r *recRig) path() string { return "/v1/calls/" + r.call + "/recording" }

func (c *client) recording(convID string) *store.Message {
	h := c.history(convID)
	for i := len(h) - 1; i >= 0; i-- {
		if h[i].Type == "hfcp.recording" {
			return &h[i]
		}
	}
	return nil
}

// listen downloads a recording and says which tones are in each half second.
func (c *client) listen(m *store.Message) (length time.Duration, who [][]int) {
	c.e.t.Helper()
	res, b := c.e.raw("GET", "/v1/media/"+m.Files[0].ID, c.token, nil, "")
	if res.StatusCode != 200 || res.Header.Get("Content-Type") != "audio/ogg" {
		c.e.t.Fatalf("download: %d %s", res.StatusCode, res.Header.Get("Content-Type"))
	}
	pcm := callrectest.Decode(c.e.t, b)
	for i := 0; i+24000 <= len(pcm); i += 24000 {
		in := []int{}
		for k, f := range recTones {
			if callrectest.Strength(pcm[i:i+24000], f) > 0.1 {
				in = append(in, k)
			}
		}
		who = append(who, in)
	}
	return time.Duration(len(pcm)) * time.Second / 48000, who
}

func (c *client) waitRecording(convID string) *store.Message {
	c.e.t.Helper()
	var m *store.Message
	mediaWait(c.e.t, "the recording in the chat", 10*time.Second, func() bool { m = c.recording(convID); return m != nil })
	return m
}

func count(who [][]int, want ...int) (n int) {
	for _, w := range who {
		if slices.Equal(w, want) {
			n++
		}
	}
	return
}

func TestRecordCall(t *testing.T) {
	e, m := mediaEnv(t, func(c *config.Config) { c.CallEmptyGrace = 5 * time.Second })
	alice, bob, charlie, dave, erin := e.user("alice"), e.user("bob"), e.user("charlie"), e.user("dave"), e.user("erin")
	r := recCall(t, e, m, alice.group("Family", bob, charlie, dave, erin), alice, bob)

	// Only from a device in the call.
	if st, err := charlie.call("POST", r.path(), nil, nil); st != 400 {
		t.Fatalf("from outside the call: %d %+v", st, err)
	}
	var k store.Call
	bob.must("POST", r.path(), nil, &k)
	if k.Recording == nil || k.Recording.By != "bob" || !k.Recorded {
		t.Fatalf("call: %+v", k)
	}
	for _, p := range r.peers {
		if n := p.lastNotice(); n.State != "on" || n.By != "bob" {
			t.Fatalf("notice: %+v", n)
		}
	}
	// Whoever is still ringing sees it before joining.
	if c := charlie.waitCall(r.conv.ID, func(c store.Call) bool { return c.Recording != nil }); c.Recording.By != "bob" {
		t.Fatalf("%+v", c)
	}
	if st, err := alice.call("POST", r.path(), nil, nil); st != 409 {
		t.Fatalf("twice: %d %+v", st, err)
	}
	time.Sleep(2 * time.Second)

	// Charlie joins with an app that doesn't confirm at first: silence
	// until it does, and then all three.
	charlie.joinCall(r.call)
	pc := newMediaPeer(t, charlie, r.call)
	pc.mute = true
	pc.join()
	pc.sing(recTones[2])
	mediaWait(t, "charlie connected", 10*time.Second, func() bool { return len(m.Connected(r.call)) == 3 })
	time.Sleep(1500 * time.Millisecond)
	pc.mu.Lock()
	pc.mute = false
	pc.mu.Unlock()
	pc.noticed(pc.lastNotice())
	time.Sleep(2 * time.Second)

	// Anyone in the call stops it, not only who started it.
	// Dave says that he joins and never connects: that's not being in it.
	dave.joinCall(r.call)
	if st, _ := dave.call("DELETE", r.path(), nil, nil); st != 404 {
		t.Fatalf("stopped from outside: %d", st)
	}
	alice.must("DELETE", r.path(), nil, nil)
	msg := alice.waitRecording(r.conv.ID)
	if n := pc.waitOff(); n.Reason != "stopped" || n.Who != "alice" {
		t.Fatalf("notice: %+v", n)
	}
	erin.joinCall(r.call) // once it is over
	if msg.From.Addr != "bob" || msg.Recording.Call != r.call || len(msg.Files) != 1 || msg.Files[0].Mime != "audio/ogg" {
		t.Fatalf("message: %+v", msg)
	}
	length, who := charlie.listen(charlie.recording(r.conv.ID))
	t.Log(length, who)
	if n := count(who, 0, 1); n < 3 {
		t.Errorf("alice and bob: %d half seconds", n)
	}
	if n := count(who); n < 2 {
		t.Errorf("silence before charlie knew: %d half seconds", n)
	}
	if n := count(who, 0, 1, 2); n < 3 {
		t.Errorf("all three: %d half seconds", n)
	}
	if n := count(who, 2) + count(who, 0, 2) + count(who, 1, 2); n > 1 {
		t.Errorf("charlie without the others: %v", who)
	}
	if ms := *msg.Files[0].DurationMS; math.Abs(float64(ms)-float64(length.Milliseconds())) > 1 || length > 9*time.Second {
		t.Errorf("length %v, message says %d ms", length, ms)
	}

	// Dave and Erin weren't in the call: they see that there is one, and
	// can't hear it.
	for _, c := range []*client{dave, erin} {
		if d := c.recording(r.conv.ID); d == nil || d.Files != nil || d.Recording == nil {
			t.Errorf("%s sees %+v", c.user.Addr, d)
		}
		if res, _ := e.raw("GET", "/v1/media/"+msg.Files[0].ID, c.token, nil, ""); res.StatusCode != 404 {
			t.Errorf("%s downloads: %d", c.user.Addr, res.StatusCode)
		}
		if _, err := c.call("POST", "/v1/conversations/"+r.conv.ID+"/messages", map[string]any{"txn": "x", "type": "msg.file",
			"files": []map[string]string{{"id": msg.Files[0].ID, "name": "a"}}}, nil); err == nil {
			t.Errorf("%s could send it on", c.user.Addr)
		}
	}

	// Deleted like any message; the call still says it was recorded.
	bob.must("DELETE", "/v1/messages/"+msg.ID, nil, nil)
	if res, _ := e.raw("GET", "/v1/media/"+msg.Files[0].ID, charlie.token, nil, ""); res.StatusCode != 404 {
		t.Fatalf("after deleting: %d", res.StatusCode)
	}
	alice.must("POST", "/v1/calls/"+r.call+"/end", nil, nil)
	if c := dave.lastCallMessage(r.conv.ID); !c.Call.Recorded || c.Call.Recording != nil || !bytes.HasSuffix([]byte(*c.Fallback), []byte("Recorded")) {
		t.Fatalf("log: %+v %q", c.Call, *c.Fallback)
	}
}

func TestRecordRefusals(t *testing.T) {
	e, m := mediaEnv(t, func(c *config.Config) { c.CallEmptyGrace = 5 * time.Second })
	alice, bob, charlie := e.user("alice"), e.user("bob"), e.user("charlie")
	r := recCall(t, e, m, alice.group("Family", bob, charlie), alice, bob)
	set := func(v string) { alice.must("PATCH", "/v1/admin/settings", map[string]string{"call_recording": v}, nil) }
	refused := func(what string, c *client, status int) {
		t.Helper()
		if st, err := c.call("POST", r.path(), nil, nil); st != status {
			t.Fatalf("%s: %d %+v", what, st, err)
		}
	}
	set("off")
	refused("off", alice, 403)
	set("starter")
	refused("not the starter", bob, 403)
	if st, _ := alice.call("PATCH", "/v1/admin/settings", map[string]string{"call_recording": "always"}, nil); st != 400 {
		t.Fatal("there is no recording everything")
	}
	// Bob's app doesn't confirm.
	r.peers[1].mu.Lock()
	r.peers[1].mute = true
	r.peers[1].mu.Unlock()
	refused("unconfirmed", alice, 409)
	r.peers[1].mu.Lock()
	r.peers[1].mute = false
	r.peers[1].mu.Unlock()
	alice.must("POST", r.path(), nil, nil)
	time.Sleep(time.Second)

	// An old app joins: it ends, and is kept; and can't start again.
	charlie.joinCall(r.call)
	old := newMediaPeer(t, charlie, r.call)
	old.old = true
	old.join()
	_, who := alice.listen(alice.waitRecording(r.conv.ID))
	if n := r.peers[0].waitOff(); n.Reason != "unsupported" || n.Who != "charlie" {
		t.Fatalf("%+v", n)
	}
	if count(who, 0, 1) < 1 {
		t.Fatalf("heard %v", who)
	}
	refused("an old app is in it", alice, 409)
	if c := bob.waitCall(r.conv.ID, func(c store.Call) bool { return c.Recording == nil }); !c.Recorded {
		t.Fatalf("%+v", c)
	}
}

// The call ends while recording, and separately the server dies: what was
// recorded is in the chat.
func TestRecordingSurvives(t *testing.T) {
	e, m := mediaEnv(t)
	alice, bob := e.user("alice"), e.user("bob")
	r := recCall(t, e, m, alice.direct(bob), alice, bob)
	alice.must("POST", r.path(), nil, nil)
	time.Sleep(1500 * time.Millisecond)
	alice.must("POST", "/v1/calls/"+r.call+"/end", nil, nil)
	first := bob.waitRecording(r.conv.ID)
	if length, who := bob.listen(first); length < 1200*time.Millisecond || count(who, 0, 1) < 1 {
		t.Fatalf("%v %v", length, who)
	}
	if files, _ := filepath.Glob(filepath.Join(e.cfg.DataDir, "recordings", "*")); len(files) != 0 {
		t.Fatalf("left over: %v", files)
	}

	r = recCall(t, e, m, r.conv, alice, bob)
	alice.must("POST", r.path(), nil, nil)
	time.Sleep(3200 * time.Millisecond)
	// Another homewren starts on the same data, as after a crash: it never heard
	// of this recording, and only finds its file and row.
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	next := api.New(e.cfg, e.st, testHub(), e.disk)
	next.EnableCalls(newFakeMedia())
	stray := filepath.Join(e.cfg.DataDir, "recordings", "r_stray.ogg")
	if err := os.WriteFile(stray, []byte("OggS"), 0o600); err != nil {
		t.Fatal(err)
	}
	go next.RunCalls(ctx)
	mediaWait(t, "a second recording", 10*time.Second, func() bool { return bob.recording(r.conv.ID).ID != first.ID })
	length, who := bob.listen(bob.recording(r.conv.ID))
	t.Log(length, who)
	if length < 2*time.Second || count(who, 0, 1) < 3 {
		t.Fatalf("%v %v", length, who)
	}
	if c := bob.lastCallMessage(r.conv.ID); !c.Call.Recorded || *c.Call.EndReason != "failed" {
		t.Fatalf("%+v", c.Call)
	}
	mediaWait(t, "the stray file gone", 5*time.Second, func() bool { _, err := os.Stat(stray); return os.IsNotExist(err) })
}

func TestRecordingQuota(t *testing.T) {
	e, m := mediaEnv(t, func(c *config.Config) { c.UploadQuota = 1<<20 + 60 })
	alice, bob := e.user("alice"), e.user("bob")
	r := recCall(t, e, m, alice.direct(bob), alice, bob)
	bob.audioFile("some sound of bob's that fills his quota, so that no recording fits any more")
	if _, err := bob.call("POST", r.path(), nil, nil); err == nil || err.Code != "limit.upload_quota" {
		t.Fatalf("%+v", err)
	}
	alice.must("POST", r.path(), nil, nil)
}

// A phone call: the bridge says the person on the phone heard the tone.
func TestRecordPhoneCall(t *testing.T) {
	e, m := mediaEnv(t, func(c *config.Config) { c.CallEmptyGrace = 10 * time.Second })
	alice := e.user("alice")
	b := phoneBridge(e, alice)
	b.putUser(friend, "+1 415 555 0123", "+14155550123")
	conv := b.portal("direct", "", "alice", "+14155550123", friend)
	var k callResp
	b.must("POST", "/v1/bridge/conversations/"+conv.ID+"/call", "", map[string]string{"line": "us"}, &k)
	alice.joinCall(k.Call.ID)
	pcmu := webrtc.RTPCodecCapability{MimeType: webrtc.MimeTypePCMU, ClockRate: 8000}
	far := newRawPeer(t, &client{e: e, token: b.token, user: store.User{Addr: "bridge"}}, k.Call.ID, "PCMU", pcmu)
	near := newRawPeer(t, alice, k.Call.ID, "", pcmu)
	mediaWait(t, "both connected", 10*time.Second, func() bool { return len(m.Connected(k.Call.ID)) == 2 })
	square := func(p *rawPeer, half int) { // a square wave: 8000/(2*half) Hz
		go func() {
			for n := 0; p.ctx.Err() == nil; n++ {
				pl := make([]byte, 160)
				for i := range pl {
					pl[i] = 0x20
					if (n*160+i)/half%2 == 1 {
						pl[i] = 0xa0
					}
				}
				_ = p.audio.WriteRTP(&rtp.Packet{Header: rtp.Header{Version: 2, SequenceNumber: uint16(n), Timestamp: uint32(n * 160)}, Payload: pl})
				time.Sleep(20 * time.Millisecond)
			}
		}()
	}
	square(near, 8) // 500 Hz
	far.mediaPeer.mu.Lock()
	far.mediaPeer.mute = true // it can't play the tone
	far.mediaPeer.mu.Unlock()
	path := "/v1/calls/" + k.Call.ID + "/recording"
	if st, err := alice.call("POST", path, nil, nil); st != 409 {
		t.Fatalf("without the tone: %d %+v", st, err)
	}
	far.waitOff()
	far.mediaPeer.mu.Lock()
	far.mediaPeer.mute = false
	far.mediaPeer.mu.Unlock()
	// The admin leaves it to whoever started the call. The caller is on the
	// phone: here that is Alice, who answered.
	alice.must("PATCH", "/v1/admin/settings", map[string]string{"call_recording": "starter"}, nil)
	alice.must("POST", path, nil, nil)
	if n := far.lastNotice(); n.State != "on" || n.ToneEvery != 15 {
		t.Fatalf("the bridge got %+v", n)
	}
	time.Sleep(1500 * time.Millisecond)
	far.send(map[string]any{"op": "call.join", "call": k.Call.ID, "sid": far.sid, "codec": "G722", "notices": []string{"recording"}})
	msg := alice.waitRecording(conv.ID)
	if n := near.waitOff(); n.Reason != "codec" {
		t.Fatalf("%+v", n)
	}
	if _, who := alice.listen(msg); count(who, 0)+count(who, 0, 2) < 2 {
		t.Fatalf("heard %v", who)
	}
	// The bridge learns that there is a message, and gets no file to send on.
	var h struct{ Messages []store.Message }
	b.must("GET", "/v1/conversations/"+conv.ID+"/messages", "", nil, &h)
	for _, m := range h.Messages {
		if len(m.Files) > 0 {
			t.Fatalf("the bridge got the recording: %+v", m)
		}
	}
}

// Every start sounds a tone on every device: nobody can do that all day.
func TestRecordingStartsAreLimited(t *testing.T) {
	e, m := mediaEnv(t, func(c *config.Config) { c.CallEmptyGrace = 5 * time.Second })
	alice, bob := e.user("alice"), e.user("bob")
	r := recCall(t, e, m, alice.direct(bob), alice, bob)
	n := 0
	for ; n < 10; n++ {
		if _, err := alice.call("POST", r.path(), nil, nil); err != nil {
			if err.Code != "rate_limited" {
				t.Fatalf("%+v", err)
			}
			break
		}
		alice.must("DELETE", r.path(), nil, nil)
		alice.waitCall(r.conv.ID, func(c store.Call) bool { return c.Recording == nil })
	}
	if n < 2 || n > 5 {
		t.Fatalf("%d starts in a row", n)
	}
	bob.must("POST", r.path(), nil, nil) // his own allowance
}

// The disk dies under a recording: everyone is told, what there was is
// kept, and the call goes on.
func TestRecordingBreaks(t *testing.T) {
	e, m := mediaEnv(t, func(c *config.Config) { c.CallEmptyGrace = 5 * time.Second })
	alice, bob := e.user("alice"), e.user("bob")
	r := recCall(t, e, m, alice.direct(bob), alice, bob)
	alice.must("POST", r.path(), nil, nil)
	time.Sleep(3200 * time.Millisecond)
	e.api.BreakRecordings()
	for _, p := range r.peers {
		if n := p.waitOff(); n.Reason != "failed" {
			t.Fatalf("%+v", n)
		}
	}
	if length, who := bob.listen(bob.waitRecording(r.conv.ID)); length < 2*time.Second || count(who, 0, 1) < 3 {
		t.Fatalf("%v %v", length, who)
	}
	if n := len(m.Connected(r.call)); n != 2 {
		t.Fatalf("%d still in the call", n)
	}
}
