// SPDX-License-Identifier: AGPL-3.0-or-later

package api_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"homewren/internal/config"
	"homewren/internal/push"
	"homewren/internal/sfu"
	"homewren/internal/store"
)

// fakeMedia stands in for the in-process SFU in the call state tests: the
// test says who is connected, and the presence callback fires as the SFU's
// would. Media itself is tested with real Pion clients (calls_media_test.go,
// internal/sfu).
type fakeMedia struct {
	mu       sync.Mutex
	rooms    map[string][]string // call -> connected devices
	closed   []string
	left     []string // "call/device" of sessions closed one by one
	presence func(string)
}

func newFakeMedia() *fakeMedia { return &fakeMedia{rooms: map[string][]string{}} }

func (f *fakeMedia) SetPresence(fn func(string)) { f.presence = fn }
func (f *fakeMedia) Join(string, sfu.Who, string, sfu.Signal) error {
	return errors.New("fake media: no sessions")
}
func (f *fakeMedia) Answer(string, string, string, string) error { return sfu.ErrNoSession }
func (f *fakeMedia) Candidate(string, string, string, sfu.ICECandidate) error {
	return sfu.ErrNoSession
}
func (f *fakeMedia) Mute(string, string, string, bool, bool, bool) error { return sfu.ErrNoSession }
func (f *fakeMedia) OfferLink(string, sfu.LinkOptions) (string, error) {
	return "", sfu.ErrNoSession
}
func (f *fakeMedia) LinkAnswer(string, string, string) error { return sfu.ErrNoSession }
func (f *fakeMedia) AcceptLink(string, sfu.LinkOptions, string) (string, error) {
	return "", sfu.ErrNoSession
}
func (f *fakeMedia) LinkUp(string, string) bool                { return false }
func (f *fakeMedia) WaitLink(context.Context, string, string)  {}
func (f *fakeMedia) CloseLink(string, string)                  {}
func (f *fakeMedia) Links(string) []string                     { return nil }
func (f *fakeMedia) DTMF(string, string, string, string) error { return sfu.ErrNoSession }
func (f *fakeMedia) AskRecording(context.Context, string, sfu.Recording) error {
	return sfu.ErrNoSession
}
func (f *fakeMedia) BeginRecording(string, string, sfu.Recorder) error      { return sfu.ErrNoSession }
func (f *fakeMedia) ConfirmRecording(string, string, string, string) error  { return sfu.ErrNoSession }
func (f *fakeMedia) StopRecording(string, string, string, string) bool      { return false }
func (f *fakeMedia) SetRecordingEnded(func(string, string, string, string)) {}
func (f *fakeMedia) SetRecordingHeard(func(string, string, []string))       {}
func (f *fakeMedia) Detach(sfu.Signal)                                      {}
func (f *fakeMedia) UDPPort() int                                           { return 7882 }
func (f *fakeMedia) TCPPort() int                                           { return 7881 }

func (f *fakeMedia) Leave(call, device, _, _ string) {
	f.mu.Lock()
	f.rooms[call] = slices.DeleteFunc(slices.Clone(f.rooms[call]), func(d string) bool { return d == device })
	f.left = append(f.left, call+"/"+device)
	f.mu.Unlock()
}

func (f *fakeMedia) Connected(call string) []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string{}, f.rooms[call]...)
}

func (f *fakeMedia) Sessions(call string) []sfu.Who {
	var out []sfu.Who
	for _, d := range f.Connected(call) {
		out = append(out, sfu.Who{Device: d})
	}
	return out
}

func (f *fakeMedia) Calls() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	var out []string
	for id, ds := range f.rooms {
		if len(ds) > 0 {
			out = append(out, id)
		}
	}
	return out
}

func (f *fakeMedia) CloseCall(call, _ string) {
	f.mu.Lock()
	delete(f.rooms, call)
	f.closed = append(f.closed, call)
	f.mu.Unlock()
}

// set says these devices are connected to the call now, and tells homewren,
// as the SFU does when a PeerConnection connects or goes.
func (f *fakeMedia) set(call string, devices ...*client) {
	ids := []string{}
	for _, u := range devices {
		ids = append(ids, u.device)
	}
	f.mu.Lock()
	f.rooms[call] = ids
	fn := f.presence
	f.mu.Unlock()
	if fn != nil {
		fn(call)
	}
}

func (f *fakeMedia) wasClosed(call string) bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.Contains(f.closed, call)
}

func (f *fakeMedia) wasLeft(call, device string) bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.Contains(f.left, call+"/"+device)
}

// callEnv is an env with the Calls profile on, its sweep running against a
// fake media server, and push recorded by a fake pusher.
func callEnv(t *testing.T, opts ...func(*config.Config)) (*env, *fakeMedia, *fakePusher) {
	t.Helper()
	med := newFakeMedia()
	e := newEnv(t, append([]func(*config.Config){func(c *config.Config) {
		c.Calls = true
		c.CallSweep = 25 * time.Millisecond
		c.CallEmptyGrace = 150 * time.Millisecond
	}}, opts...)...)
	ctx, cancel := context.WithCancel(context.Background())
	fake := &fakePusher{}
	e.api.EnablePush(ctx, fake, "test-vapid-key", push.Hosts{"push.example": true})
	e.api.EnableCalls(med)
	done := make(chan struct{})
	go func() { e.api.RunCalls(ctx); close(done) }()
	t.Cleanup(func() { cancel(); <-done })
	return e, med, fake
}

type callResp struct {
	Call  store.Call
	Media struct {
		V          int
		ICEServers []any `json:"ice_servers"`
	}
}

func (c *client) startCall(convID, kind string) callResp {
	c.e.t.Helper()
	var r callResp
	c.must("POST", "/v1/conversations/"+convID+"/call", map[string]string{"kind": kind}, &r)
	return r
}

func (c *client) joinCall(id string) callResp {
	c.e.t.Helper()
	var r callResp
	c.must("POST", "/v1/calls/"+id+"/join", nil, &r)
	return r
}

// waitEvent long-polls until an event of type typ about call id arrives after seq.
func (c *client) waitEvent(after int64, typ, id string) (store.Call, int64) {
	c.e.t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		r := c.poll(after, 1)
		for _, ev := range r.Events {
			if ev.Type != typ {
				continue
			}
			var k store.Call
			if err := json.Unmarshal(ev.Data, &k); err != nil {
				c.e.t.Fatal(err)
			}
			if k.ID == id {
				return k, ev.Seq
			}
		}
		after = r.Next
	}
	c.e.t.Fatalf("no %s for %s", typ, id)
	return store.Call{}, 0
}

// waitCall polls GET /call until cond holds for the call in progress.
func (c *client) waitCall(convID string, cond func(store.Call) bool) store.Call {
	c.e.t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	var k store.Call
	for time.Now().Before(deadline) {
		k = store.Call{}
		if _, err := c.call("GET", "/v1/conversations/"+convID+"/call", nil, &k); err == nil && k.ID != "" && cond(k) {
			return k
		}
		time.Sleep(10 * time.Millisecond)
	}
	c.e.t.Fatalf("call never reached the expected state; last %+v", k)
	return k
}

// noCall: GET /call answers 200 with null (no call in progress).
func (c *client) noCall(convID string) bool {
	c.e.t.Helper()
	res, b := c.e.raw("GET", "/v1/conversations/"+convID+"/call", c.token, nil, "")
	return res.StatusCode == 200 && strings.TrimSpace(string(b)) == "null"
}

func (c *client) seq() int64 {
	c.e.t.Helper()
	var r struct{ Seq int64 }
	c.must("GET", "/v1/sync?limit=1", nil, &r)
	return r.Seq
}

func (c *client) unread(convID string) int64 {
	c.e.t.Helper()
	var convs []store.Conversation
	c.must("GET", "/v1/conversations", nil, &convs)
	for _, cv := range convs {
		if cv.ID == convID {
			return *cv.Unread
		}
	}
	c.e.t.Fatalf("conversation %s not listed", convID)
	return 0
}

// lastCallMessage is the newest hfcp.call message in the conversation.
func (c *client) lastCallMessage(convID string) store.Message {
	c.e.t.Helper()
	h := c.history(convID)
	for i := len(h) - 1; i >= 0; i-- {
		if h[i].Type == "hfcp.call" {
			return h[i]
		}
	}
	c.e.t.Fatalf("no hfcp.call message in %s", convID)
	return store.Message{}
}

func subscribe(t *testing.T, cs ...*client) {
	for _, c := range cs {
		c.must("PUT", "/v1/push/subscription", subscription(t, "https://push.example/"+c.device), nil)
	}
}

func endpointsOf(calls []pushCall, typ string) []string {
	var out []string
	for _, c := range calls {
		if c.payload["type"] == typ {
			out = append(out, strings.TrimPrefix(c.endpoint, "https://push.example/"))
		}
	}
	slices.Sort(out)
	return out
}

func sorted(s ...string) []string {
	s = slices.Clone(s)
	slices.Sort(s)
	return s
}

// 37. Calls: discovery, starting rings the others (event and push), media
// is v2 (through homewren itself, no ICE servers).
func TestA37CallsStart(t *testing.T) {
	plain := newEnv(t)
	var disc struct{ Profiles []string }
	plain.call("GET", "/.well-known/hfcp", "", nil, &disc)
	if slices.Contains(disc.Profiles, "calls") {
		t.Fatalf("calls profile without calls enabled: %v", disc.Profiles)
	}
	pa, pb := plain.user("alice"), plain.user("bob")
	if st, err := pa.call("POST", "/v1/conversations/"+pa.direct(pb).ID+"/call", map[string]string{"kind": "audio"}, nil); st != 404 || err.Code != "not_found" {
		t.Fatalf("calls off: %d %+v", st, err)
	}

	e, _, fake := callEnv(t)
	e.call("GET", "/.well-known/hfcp", "", nil, &disc)
	if !slices.Contains(disc.Profiles, "calls") {
		t.Fatalf("discovery: %v", disc.Profiles)
	}
	alice, bob, carol := e.user("alice"), e.user("bob"), e.user("carol")
	alice2, bob2 := e.login("alice", "alice-phone"), e.login("bob", "bob-phone")
	subscribe(t, alice, alice2, bob, bob2, carol)
	d := alice.direct(bob)
	before := bob.seq()

	r := alice.startCall(d.ID, "video")
	k := r.Call
	if !strings.HasPrefix(k.ID, "k_") || len(k.ID) != 34 || k.Conv != d.ID || k.Kind != "video" || k.By != "alice" ||
		k.State != "ringing" || k.AnsweredAt != nil || k.EndedAt != nil || k.EndReason != nil || k.Participants == nil {
		t.Fatalf("started call: %+v", k)
	}

	// Media: Calls profile v2, negotiated on the WebSocket, with no ICE servers at all.
	if r.Media.V != 2 || r.Media.ICEServers == nil || len(r.Media.ICEServers) != 0 {
		t.Fatalf("media %+v", r.Media)
	}
	var calls map[string]any
	var full struct{ Calls map[string]any }
	e.call("GET", "/.well-known/hfcp", "", nil, &full)
	calls = full.Calls
	if calls["v"] != float64(2) || calls["udp"] != float64(7882) || calls["tcp"] != float64(7881) || calls["media_url"] != nil {
		t.Fatalf("discovery calls: %v", calls)
	}

	// call.started reaches bob; GET /call shows it.
	got, _ := bob.waitEvent(before, "call.started", k.ID)
	if got.State != "ringing" || got.By != "alice" || got.Kind != "video" {
		t.Fatalf("call.started: %+v", got)
	}
	var cur store.Call
	bob.must("GET", "/v1/conversations/"+d.ID+"/call", nil, &cur)
	if cur.ID != k.ID {
		t.Fatalf("GET call: %+v", cur)
	}

	// Push rings bob's two devices, not alice's and not carol (no member).
	pushes := fake.take(t, 2)
	if eps := endpointsOf(pushes, "call"); !slices.Equal(eps, sorted(bob.device, bob2.device)) {
		t.Fatalf("rang %v", eps)
	}
	for _, c := range pushes {
		p := c.payload
		if c.ttl != 45 || c.urgency != "high" || p["v"].(float64) != 1 || p["conv"] != d.ID || p["call"] != k.ID ||
			p["kind"] != "video" || len(p) != 5 || c.topic != push.Topic(k.ID) {
			t.Fatalf("call push: %+v", c)
		}
	}

	// Starting again (alice's other device) is a rejoin of the same call, not a new one.
	if r2 := alice2.startCall(d.ID, "audio"); r2.Call.ID != k.ID || r2.Call.Kind != "video" || r2.Call.State != "ringing" {
		t.Fatalf("caller restart: %+v", r2.Call)
	}
	fake.take(t, 0)

	// Bad kind.
	g := alice.group("Solo")
	if st, err := alice.call("POST", "/v1/conversations/"+g.ID+"/call", map[string]string{"kind": "smell"}, nil); st != 400 || err.Code != "bad_request" {
		t.Fatalf("bad kind: %d %+v", st, err)
	}
}

// 37. Two members starting at once end up in the same call.
func TestA37CallsConcurrentStart(t *testing.T) {
	e, med, _ := callEnv(t)
	alice, bob, carol := e.user("alice"), e.user("bob"), e.user("carol")
	g := alice.group("Family", bob, carol)
	for round := 0; round < 5; round++ {
		before := carol.seq()
		var wg sync.WaitGroup
		res := make([]callResp, 2)
		start := make(chan struct{})
		for i, c := range []*client{alice, bob} {
			wg.Add(1)
			go func() {
				defer wg.Done()
				<-start
				var r callResp
				if st, err := c.call("POST", "/v1/conversations/"+g.ID+"/call", map[string]string{"kind": "audio"}, &r); err != nil {
					t.Errorf("start: %d %+v", st, err)
				}
				res[i] = r
			}()
		}
		close(start)
		wg.Wait()
		if t.Failed() {
			return
		}
		if res[0].Call.ID == "" || res[0].Call.ID != res[1].Call.ID {
			t.Fatalf("round %d: two calls %s %s", round, res[0].Call.ID, res[1].Call.ID)
		}
		id := res[0].Call.ID
		med.set(id, alice, bob)
		var started int
		for _, ev := range carol.poll(before, 0).Events {
			if ev.Type == "call.started" {
				started++
			}
		}
		if started != 1 {
			t.Fatalf("round %d: %d call.started events", round, started)
		}
		// The second one answered it.
		k := carol.waitCall(g.ID, func(k store.Call) bool { return k.State == "active" })
		if k.AnsweredAt == nil {
			t.Fatalf("round %d: %+v", round, k)
		}
		var n int
		e.pool.QueryRow(context.Background(), `SELECT count(*) FROM calls WHERE conv_id=$1 AND state <> 'ended'`, g.ID).Scan(&n)
		if n != 1 {
			t.Fatalf("round %d: %d live calls", round, n)
		}
		caller := alice
		if k.By == "bob" {
			caller = bob
		}
		caller.must("POST", "/v1/calls/"+id+"/end", nil, nil)
		med.set(id) // the room is gone
		if !carol.noCall(g.ID) {
			t.Fatalf("round %d: call still in progress after end", round)
		}
	}
}

// 37. Answering on one device stops the user's other devices ringing:
// call.updated (active, with them as a participant) and a call.ended push.
func TestA37CallsJoinStopsRinging(t *testing.T) {
	e, med, fake := callEnv(t)
	alice, bob := e.user("alice"), e.user("bob")
	bob2 := e.login("bob", "bob-phone")
	subscribe(t, alice, bob, bob2)
	d := alice.direct(bob)
	k := alice.startCall(d.ID, "audio").Call
	med.set(k.ID, alice)
	fake.take(t, 2)
	before := bob2.seq()

	// A device that loads mid-ring finds the call in /sync.
	var snap struct{ Calls []store.Call }
	bob2.must("GET", "/v1/sync?limit=1", nil, &snap)
	if len(snap.Calls) != 1 || snap.Calls[0].ID != k.ID || snap.Calls[0].State != "ringing" || snap.Calls[0].Declined == nil {
		t.Fatalf("sync calls: %+v", snap.Calls)
	}

	r := bob.joinCall(k.ID)
	if r.Call.State != "active" || r.Call.AnsweredAt == nil || !slices.Contains(r.Call.Participants, "bob") {
		t.Fatalf("joined: %+v", r.Call)
	}
	if r.Media.V != 2 {
		t.Fatalf("bob's media: %+v", r.Media)
	}
	up, _ := bob2.waitEvent(before, "call.updated", k.ID)
	if up.State != "active" || !slices.Contains(up.Participants, "bob") || up.AnsweredAt == nil {
		t.Fatalf("call.updated: %+v", up)
	}
	calls := fake.take(t, 1)
	if eps := endpointsOf(calls, "call.ended"); !slices.Equal(eps, []string{bob2.device}) {
		t.Fatalf("stop-ringing push to %v", eps)
	}
	if p := calls[0].payload; p["conv"] != d.ID || p["call"] != k.ID || len(p) != 4 || calls[0].ttl != 45 {
		t.Fatalf("call.ended push: %+v", calls[0])
	}

	// Joining from a second device changes nothing and pushes nothing; its
	// media session is its own (one per device), so bob can be in the call twice.
	r2 := bob2.joinCall(k.ID)
	if r2.Call.ID != k.ID || r2.Call.State != "active" {
		t.Fatalf("second device: %+v", r2.Call)
	}
	fake.take(t, 0)
	med.set(k.ID, alice, bob, bob2)
	bob2.waitCall(d.ID, func(c store.Call) bool { return slices.Equal(c.Participants, []string{"alice", "bob"}) })
	// One of bob's devices leaving keeps bob in the call, and closes that device's media session.
	bob.must("POST", "/v1/calls/"+k.ID+"/leave", nil, nil)
	if !med.wasLeft(k.ID, bob.device) {
		t.Fatal("leave didn't close the device's media session")
	}
	if got := bob2.waitCall(d.ID, func(store.Call) bool { return true }); !slices.Equal(got.Participants, []string{"alice", "bob"}) {
		t.Fatalf("after one device left: %+v", got)
	}
	alice.must("POST", "/v1/calls/"+k.ID+"/end", nil, nil)
	bob2.must("GET", "/v1/sync?limit=1", nil, &snap)
	if snap.Calls == nil || len(snap.Calls) != 0 {
		t.Fatalf("sync calls after end: %+v", snap.Calls)
	}
}

// 37. Presence from the media server: participants, ringing → active, and an empty room
// ending the call with an hfcp.call message (numbered, searchable, unread
// only for whoever wasn't in it). A leave hint from the last one ends it at once.
func TestA37CallsPolling(t *testing.T) {
	e, med, fake := callEnv(t)
	alice, bob, carol := e.user("alice"), e.user("bob"), e.user("carol")
	subscribe(t, alice, bob, carol)
	g := alice.group("Family", bob, carol)
	k := alice.startCall(g.ID, "audio").Call
	fake.take(t, 2)
	before := carol.seq()

	med.set(k.ID, alice)
	got := carol.waitCall(g.ID, func(k store.Call) bool { return len(k.Participants) == 1 })
	if got.State != "ringing" || got.Participants[0] != "alice" || got.AnsweredAt != nil {
		t.Fatalf("caller connected: %+v", got)
	}
	carol.waitEvent(before, "call.updated", k.ID)

	med.set(k.ID, alice, bob) // bob connected without a join hint
	got = carol.waitCall(g.ID, func(k store.Call) bool { return k.State == "active" })
	if !slices.Equal(got.Participants, []string{"alice", "bob"}) || got.AnsweredAt == nil {
		t.Fatalf("active: %+v", got)
	}

	med.set(k.ID, bob)
	carol.waitCall(g.ID, func(k store.Call) bool { return slices.Equal(k.Participants, []string{"bob"}) })
	before = carol.seq()
	med.set(k.ID) // everyone left: ends after the grace
	ended, _ := carol.waitEvent(before, "call.ended", k.ID)
	if ended.State != "ended" || ended.EndReason == nil || *ended.EndReason != "hangup" || ended.EndedAt == nil || len(ended.Participants) != 0 {
		t.Fatalf("call.ended: %+v", ended)
	}
	if !carol.noCall(g.ID) {
		t.Fatal("GET call after end isn't null")
	}
	deadline := time.Now().Add(2 * time.Second)
	for !med.wasClosed(k.ID) && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	if !med.wasClosed(k.ID) {
		t.Fatal("media sessions not closed")
	}

	// The log message: a normal message from the caller.
	evs := carol.poll(before, 0).Events
	var msg store.Message
	for _, ev := range evs {
		if ev.Type == "msg.new" {
			msg = msgOf(t, ev)
		}
	}
	if msg.Type != "hfcp.call" || msg.From.Addr != "alice" || msg.Body != nil || msg.Fallback == nil ||
		!strings.HasPrefix(*msg.Fallback, "Voice call · ") || !strings.HasSuffix(*msg.Fallback, " s") || msg.N != 1 ||
		msg.Call == nil || msg.Call.ID != k.ID || msg.Call.State != "ended" || *msg.Call.EndReason != "hangup" {
		t.Fatalf("log message: %+v (call %+v)", msg, msg.Call)
	}
	if h := carol.lastCallMessage(g.ID); h.ID != msg.ID || h.Call == nil || h.Call.ID != k.ID {
		t.Fatalf("history: %+v", h)
	}
	if mine := alice.lastCallMessage(g.ID); mine.Txn != "" {
		t.Fatalf("server txn leaked: %q", mine.Txn)
	}
	if found := bob.search("voice call"); len(found) != 1 || found[0].ID != msg.ID {
		t.Fatalf("search: %+v", found)
	}
	// Bob was in the call, so it's read for him; carol wasn't.
	if u := bob.unread(g.ID); u != 0 {
		t.Fatalf("bob unread %d", u)
	}
	if u := carol.unread(g.ID); u != 1 {
		t.Fatalf("carol unread %d", u)
	}
	// Push: carol (never answered) gets call.ended and the message; bob gets only call.ended.
	calls := fake.take(t, 3)
	if eps := endpointsOf(calls, "msg"); !slices.Equal(eps, []string{carol.device}) {
		t.Fatalf("message push to %v", eps)
	}
	if eps := endpointsOf(calls, "call.ended"); !slices.Equal(eps, sorted(bob.device, carol.device)) {
		t.Fatalf("call.ended push to %v", eps)
	}

	// Leave: bob leaves (his session closes with the hint); then alice's hint
	// as the last one ends it at once.
	k = alice.startCall(g.ID, "video").Call
	med.set(k.ID, alice)
	bob.joinCall(k.ID)
	med.set(k.ID, alice, bob)
	carol.waitCall(g.ID, func(c store.Call) bool { return slices.Equal(c.Participants, []string{"alice", "bob"}) })
	bob.must("POST", "/v1/calls/"+k.ID+"/leave", nil, nil)
	if got := carol.waitCall(g.ID, func(store.Call) bool { return true }); got.ID != k.ID || !slices.Equal(got.Participants, []string{"alice"}) {
		t.Fatalf("after bob left: %+v", got)
	}
	before = carol.seq()
	alice.must("POST", "/v1/calls/"+k.ID+"/leave", nil, nil)
	if !carol.noCall(g.ID) {
		t.Fatal("leave by the last one didn't end it")
	}
	if ended, _ := carol.waitEvent(before, "call.ended", k.ID); *ended.EndReason != "hangup" {
		t.Fatalf("ended: %+v", ended)
	}
	if m := carol.lastCallMessage(g.ID); !strings.HasPrefix(*m.Fallback, "Video call · ") || m.N != 2 {
		t.Fatalf("second log message: %+v", m)
	}
}

// 37. Nobody answers within the (shortened) ring timeout: missed, unread.
func TestA37CallsMissed(t *testing.T) {
	e, med, fake := callEnv(t, func(c *config.Config) { c.CallRingTimeout = 300 * time.Millisecond })
	alice, bob := e.user("alice"), e.user("bob")
	subscribe(t, alice, bob)
	d := alice.direct(bob)
	before := bob.seq()
	k := alice.startCall(d.ID, "video").Call
	med.set(k.ID, alice)
	ended, _ := bob.waitEvent(before, "call.ended", k.ID)
	if *ended.EndReason != "missed" || ended.AnsweredAt != nil {
		t.Fatalf("ended: %+v", ended)
	}
	m := bob.lastCallMessage(d.ID)
	if *m.Fallback != "Missed video call" || m.Call.EndReason == nil || *m.Call.EndReason != "missed" {
		t.Fatalf("message: %+v", m)
	}
	if u := bob.unread(d.ID); u != 1 {
		t.Fatalf("missed call unread %d", u)
	}
	if u := alice.unread(d.ID); u != 0 {
		t.Fatalf("caller unread %d", u)
	}
	calls := fake.take(t, 3)
	for _, typ := range []string{"call", "call.ended", "msg"} {
		if eps := endpointsOf(calls, typ); !slices.Equal(eps, []string{bob.device}) {
			t.Fatalf("%s push to %v", typ, eps)
		}
	}
}

// 37. Declining: in a direct chat it ends the call; in a group it only
// stops your own devices ringing (until everyone has declined).
func TestA37CallsDecline(t *testing.T) {
	e, _, fake := callEnv(t)
	alice, bob, carol := e.user("alice"), e.user("bob"), e.user("carol")
	bob2 := e.login("bob", "bob-phone")
	subscribe(t, bob, bob2)
	d := alice.direct(bob)
	k := alice.startCall(d.ID, "audio").Call
	fake.take(t, 2)
	before := alice.seq()
	bob.must("POST", "/v1/calls/"+k.ID+"/decline", nil, nil)
	ended, _ := alice.waitEvent(before, "call.ended", k.ID)
	if *ended.EndReason != "declined" {
		t.Fatalf("direct decline: %+v", ended)
	}
	if m := alice.lastCallMessage(d.ID); *m.Fallback != "Declined voice call" {
		t.Fatalf("message %q", *m.Fallback)
	}
	if u := bob.unread(d.ID); u != 0 {
		t.Fatalf("declined call unread for bob: %d", u)
	}
	if !alice.noCall(d.ID) {
		t.Fatal("still in progress")
	}
	// Declining again is harmless.
	bob.must("POST", "/v1/calls/"+k.ID+"/decline", nil, nil)
	calls := fake.take(t, 1) // the end reaches bob's phone (no message push: bob saw it)
	if eps := endpointsOf(calls, "call.ended"); !slices.Equal(eps, []string{bob2.device}) {
		t.Fatalf("pushes: %+v", calls)
	}

	g := alice.group("Family", bob, carol)
	k = alice.startCall(g.ID, "video").Call
	fake.take(t, 2)
	if st, err := alice.call("POST", "/v1/calls/"+k.ID+"/decline", nil, nil); st != 400 || err.Code != "bad_request" {
		t.Fatalf("caller decline: %d %+v", st, err)
	}
	before = carol.seq()
	bob.must("POST", "/v1/calls/"+k.ID+"/decline", nil, nil)
	if got := carol.waitCall(g.ID, func(store.Call) bool { return true }); got.ID != k.ID || got.State != "ringing" || !slices.Equal(got.Declined, []string{"bob"}) {
		t.Fatalf("group decline ended the call: %+v", got)
	}
	// WebSocket-only devices learn of it too: call.updated with bob in declined.
	if up, _ := bob2.waitEvent(before, "call.updated", k.ID); !slices.Equal(up.Declined, []string{"bob"}) || up.State != "ringing" {
		t.Fatalf("decline call.updated: %+v", up)
	}
	if eps := endpointsOf(fake.take(t, 1), "call.ended"); !slices.Equal(eps, []string{bob2.device}) {
		t.Fatalf("group decline push to %v", eps)
	}
	before = alice.seq()
	carol.must("POST", "/v1/calls/"+k.ID+"/decline", nil, nil)
	if ended, _ := alice.waitEvent(before, "call.ended", k.ID); *ended.EndReason != "declined" {
		t.Fatalf("everyone declined: %+v", ended)
	}
	if m := alice.lastCallMessage(g.ID); *m.Fallback != "Declined video call" {
		t.Fatalf("message %q", *m.Fallback)
	}
}

// 37. Ending: the caller, or a group owner; nobody else.
func TestA37CallsEnd(t *testing.T) {
	e, med, _ := callEnv(t)
	alice, bob, carol := e.user("alice"), e.user("bob"), e.user("carol")
	d := alice.direct(bob)
	k := alice.startCall(d.ID, "audio").Call
	med.set(k.ID, alice)
	bob.joinCall(k.ID)
	med.set(k.ID, alice, bob)
	if st, err := bob.call("POST", "/v1/calls/"+k.ID+"/end", nil, nil); st != 403 || err.Code != "forbidden" {
		t.Fatalf("callee end in a direct chat: %d %+v", st, err)
	}
	before := bob.seq()
	alice.must("POST", "/v1/calls/"+k.ID+"/end", nil, nil)
	ended, _ := bob.waitEvent(before, "call.ended", k.ID)
	if *ended.EndReason != "hangup" || ended.AnsweredAt == nil {
		t.Fatalf("caller end: %+v", ended)
	}
	if m := bob.lastCallMessage(d.ID); !strings.HasPrefix(*m.Fallback, "Voice call · ") {
		t.Fatalf("message %q", *m.Fallback)
	}
	alice.must("POST", "/v1/calls/"+k.ID+"/end", nil, nil) // already ended: fine
	if st, _ := bob.call("POST", "/v1/calls/"+k.ID+"/join", nil, nil); st != 404 {
		t.Fatalf("join an ended call: %d", st)
	}

	g := alice.group("Family", bob, carol) // alice owns it
	k = bob.startCall(g.ID, "audio").Call
	if st, err := carol.call("POST", "/v1/calls/"+k.ID+"/end", nil, nil); st != 403 || err.Code != "forbidden" {
		t.Fatalf("member end: %d %+v", st, err)
	}
	before = carol.seq()
	alice.must("POST", "/v1/calls/"+k.ID+"/end", nil, nil)
	if ended, _ := carol.waitEvent(before, "call.ended", k.ID); *ended.EndReason != "missed" {
		t.Fatalf("owner end of an unanswered call: %+v", ended)
	}
	if m := carol.lastCallMessage(g.ID); *m.Fallback != "Missed voice call" || m.From.Addr != "bob" {
		t.Fatalf("message %+v", m)
	}
}

// 37. Members only: a non-member and a former member get not_found; a
// member who leaves the conversation mid-call loses their media session.
func TestA37CallsMembersOnly(t *testing.T) {
	e, med, _ := callEnv(t)
	alice, bob, carol, dave := e.user("alice"), e.user("bob"), e.user("carol"), e.user("dave")
	g := alice.group("Family", bob, carol)
	k := alice.startCall(g.ID, "audio").Call
	carol.joinCall(k.ID)
	med.set(k.ID, alice, carol)
	carol.waitCall(g.ID, func(c store.Call) bool { return slices.Contains(c.Participants, "carol") })
	alice.must("DELETE", "/v1/conversations/"+g.ID+"/members/carol", nil, nil)
	deadline := time.Now().Add(3 * time.Second)
	for !med.wasLeft(k.ID, carol.device) && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	if !med.wasLeft(k.ID, carol.device) {
		t.Fatal("a removed member kept their media session")
	}
	for _, u := range []*client{dave, carol} {
		for _, req := range [][2]string{
			{"GET", "/v1/conversations/" + g.ID + "/call"},
			{"POST", "/v1/conversations/" + g.ID + "/call"},
			{"POST", "/v1/calls/" + k.ID + "/join"},
			{"POST", "/v1/calls/" + k.ID + "/decline"},
			{"POST", "/v1/calls/" + k.ID + "/leave"},
			{"POST", "/v1/calls/" + k.ID + "/end"},
		} {
			st, err := u.call(req[0], req[1], map[string]string{"kind": "audio"}, nil)
			if st != 404 || err.Code != "not_found" {
				t.Fatalf("%s %s %s: %d %+v", u.user.Addr, req[0], req[1], st, err)
			}
		}
	}
	if st, _ := bob.call("POST", "/v1/calls/k_00000000000000000000000000000000/join", nil, nil); st != 404 {
		t.Fatalf("unknown call: %d", st)
	}
	if st, _ := bob.call("POST", "/v1/calls/nonsense/join", nil, nil); st != 404 {
		t.Fatalf("bad call id: %d", st)
	}
	if r := bob.joinCall(k.ID); r.Call.ID != k.ID {
		t.Fatalf("member join: %+v", r.Call)
	}
}

// 37. hfcp.* types are the server's: clients can't send or edit them.
func TestA37CallsReservedTypes(t *testing.T) {
	e, _, _ := callEnv(t)
	alice, bob := e.user("alice"), e.user("bob")
	d := alice.direct(bob)
	for i, typ := range []string{"hfcp.call", "hfcp.call.forged", "hfcp.x.y"} {
		st, err := alice.call("POST", "/v1/conversations/"+d.ID+"/messages", map[string]any{
			"txn": fmt.Sprintf("r%d", i), "type": typ, "fallback": "Missed voice call", "body": map[string]string{"text": "x"}}, nil)
		if st != 400 || err.Code != "bad_request" {
			t.Fatalf("send %s: %d %+v", typ, st, err)
		}
	}
	k := alice.startCall(d.ID, "audio").Call
	alice.must("POST", "/v1/calls/"+k.ID+"/end", nil, nil)
	m := alice.lastCallMessage(d.ID)
	if st, err := alice.call("PATCH", "/v1/messages/"+m.ID, map[string]any{"body": map[string]string{"text": "forged"}}, nil); st != 400 || err.Code != "bad_request" {
		t.Fatalf("edit hfcp.call: %d %+v", st, err)
	}
	// Deleting the log entry purges its call too.
	var tomb store.Message
	alice.must("DELETE", "/v1/messages/"+m.ID, nil, &tomb)
	if !tomb.Deleted || tomb.Call != nil || tomb.Fallback != nil {
		t.Fatalf("tombstone: %+v", tomb)
	}
}

// 37. A conversation with nobody else in it can't have a call.
func TestA37CallsAlone(t *testing.T) {
	e, _, _ := callEnv(t)
	alice, bob := e.user("alice"), e.user("bob")
	g := alice.group("Just me")
	if st, err := alice.call("POST", "/v1/conversations/"+g.ID+"/call", map[string]string{"kind": "audio"}, nil); st != 400 || err.Code != "bad_request" {
		t.Fatalf("alone: %d %+v", st, err)
	}
	g2 := alice.group("Was two", bob)
	bob.must("DELETE", "/v1/conversations/"+g2.ID+"/members/bob", nil, nil)
	if st, err := alice.call("POST", "/v1/conversations/"+g2.ID+"/call", map[string]string{"kind": "video"}, nil); st != 400 || err.Code != "bad_request" {
		t.Fatalf("everyone else left: %d %+v", st, err)
	}
}

// 37. A restart ends the calls in progress: their media died with the
// process. Answered ones as failed, unanswered ones as missed.
func TestA37CallsRestart(t *testing.T) {
	e, med, _ := callEnv(t)
	alice, bob, carol := e.user("alice"), e.user("bob"), e.user("carol")
	d := alice.direct(bob)
	k := alice.startCall(d.ID, "audio").Call
	bob.joinCall(k.ID)
	med.set(k.ID, alice, bob)
	bob.waitCall(d.ID, func(c store.Call) bool { return len(c.Participants) == 2 })
	g := alice.group("Family", carol)
	k2 := alice.startCall(g.ID, "video").Call
	before := bob.seq()

	// A second run of the sweep is what a restarted homewren does first.
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { e.api.RunCalls(ctx); close(done) }()
	defer func() { cancel(); <-done }()
	if ended, _ := bob.waitEvent(before, "call.ended", k.ID); *ended.EndReason != "failed" {
		t.Fatalf("answered call after a restart: %+v", ended)
	}
	if m := bob.lastCallMessage(d.ID); *m.Fallback != "Call failed" {
		t.Fatalf("message %q", *m.Fallback)
	}
	if ended, _ := carol.waitEvent(before, "call.ended", k2.ID); *ended.EndReason != "missed" {
		t.Fatalf("ringing call after a restart: %+v", ended)
	}
}
