// SPDX-License-Identifier: AGPL-3.0-or-later

package api_test

import (
	"context"
	"encoding/json"
	"slices"
	"strings"
	"testing"
	"time"

	"homewren/internal/store"
)

// Calls through a bridge (spec §10.11). Alice owns the line; Bob is allowed
// on it; Charlie isn't. "tel" stands for any network with calls: the server
// knows nothing about phones.

const friend = "tel/+14155550123"

type lineEnv struct {
	*env
	med                 *fakeMedia
	alice, bob, charlie *client
	b                   *fakeBridge
	dev                 *client // the bridge's own device, for fakeMedia
	portal              store.Conversation
}

func (l *lineEnv) line() string { return l.b.bridge.ID + "/us" }

// phoneBridge registers a bridge with one line, allowed to carry calls.
func phoneBridge(e *env, admin *client) *fakeBridge {
	e.t.Helper()
	b := e.registerBridge(admin, map[string]any{"owner": "alice", "net": "tel", "name": "Phone", "federated": false,
		"reaches": []string{"sip.telnyx.com"}, "allow_calls": true})
	b.must("PATCH", "/v1/bridge", "", map[string]any{"features": []string{"calls", "files", "read"},
		"lines": []map[string]string{{"id": "us", "label": "+1 415 555 0100"}, {"id": "ca", "label": "+1 604 555 0100"}}}, nil)
	return b
}

func newLineEnv(t *testing.T) *lineEnv {
	t.Helper()
	e, med, _ := callEnv(t)
	l := &lineEnv{env: e, med: med, alice: e.user("alice"), bob: e.user("bob"), charlie: e.user("charlie")}
	l.b = phoneBridge(e, l.alice)
	l.b.serveOpens(func(o store.OpenRequest) map[string]any {
		if !o.Shared {
			return map[string]any{"error": map[string]string{"code": "bridge.not_found", "message": "Not in this test."}}
		}
		return map[string]any{"addr": "tel/" + o.Target}
	})
	l.b.putUser(friend, "+1 415 555 0123", "+14155550123")
	l.portal = l.b.portal("direct", "", "alice", "+14155550123", friend)
	var self struct{ Device string }
	l.b.must("GET", "/v1/bridge", "", nil, &self)
	l.dev = &client{device: self.Device}
	bc := &client{e: e, token: l.b.token, user: store.User{Addr: "bridge"}}
	bc.ws(0) // its feed is live, so calls can go out
	mediaWait(t, "the bridge's feed", 5*time.Second, func() bool { return e.st.Live(e.st.BridgeByID(l.b.bridge.ID)).Connected })
	return l
}

func (l *lineEnv) allow(c *client, minutes int) {
	l.t.Helper()
	body := map[string]any{}
	if minutes > 0 {
		body["minutes_per_day"] = minutes
	}
	l.alice.must("PUT", l.people(c), body, nil)
}

func (l *lineEnv) people(c *client) string {
	return "/v1/admin/bridges/" + l.b.bridge.ID + "/lines/us/people/" + c.user.Addr
}

func (l *lineEnv) open(c *client) store.Conversation {
	l.t.Helper()
	var conv store.Conversation
	c.must("POST", "/v1/conversations", map[string]string{"target": friend}, &conv)
	return conv
}

func (l *lineEnv) incoming() store.Call {
	l.t.Helper()
	var r callResp
	l.b.must("POST", "/v1/bridge/conversations/"+l.portal.ID+"/call", "", map[string]string{"line": "us"}, &r)
	return r.Call
}

// answered is an incoming call Alice picked up.
func (l *lineEnv) answered() store.Call {
	l.t.Helper()
	k := l.incoming()
	l.alice.joinCall(k.ID)
	l.med.set(k.ID, l.dev, l.alice)
	return l.wait(l.alice, k.ID, func(c store.Call) bool { return c.State == "active" })
}

func (l *lineEnv) progress(id, state string) {
	l.t.Helper()
	l.b.must("POST", "/v1/bridge/calls/"+id+"/progress", "", map[string]string{"state": state}, nil)
}

// get reads a call as stored (what every view is made of).
func (l *lineEnv) get(id string) store.Call {
	l.t.Helper()
	c, err := l.st.CallByID(context.Background(), id)
	if err != nil {
		l.t.Fatal(err)
	}
	return *c
}

func (l *lineEnv) wait(_ *client, id string, ok func(store.Call) bool) store.Call {
	l.t.Helper()
	var c store.Call
	for end := time.Now().Add(5 * time.Second); time.Now().Before(end); time.Sleep(10 * time.Millisecond) {
		if c = l.get(id); ok(c) {
			return c
		}
	}
	l.t.Fatalf("call %s never got there: %s", id, dump(c))
	return c
}

func dump(v any) string { b, _ := json.Marshal(v); return string(b) }

func ended(c store.Call) bool { return c.State == "ended" }

// callIn waits for the live call in a conversation.
func (l *lineEnv) callIn(conv string) store.Call {
	l.t.Helper()
	var id string
	for end := time.Now().Add(5 * time.Second); time.Now().Before(end); time.Sleep(10 * time.Millisecond) {
		if l.pool.QueryRow(context.Background(), `SELECT id FROM calls WHERE conv_id=$1 AND state <> 'ended'`, conv).Scan(&id) == nil {
			return l.get(id)
		}
	}
	l.t.Fatal("no live call in " + conv)
	return store.Call{}
}

func (l *lineEnv) refused(c *client, method, path string, body any, code string) {
	l.t.Helper()
	if _, err := c.call(method, path, body, nil); err == nil || err.Code != code {
		l.t.Fatalf("%s %s as %s: %+v, want %s", method, path, c.user.Addr, err, code)
	}
}

func (l *lineEnv) bridgeRefused(method, path string, body any, code string) {
	l.t.Helper()
	if _, err := l.b.call(method, path, "", body, nil); err == nil || err.Code != code {
		l.t.Fatalf("bridge %s %s: %+v, want %s", method, path, err, code)
	}
}

func TestBridgeCallOut(t *testing.T) {
	l := newLineEnv(t)
	if l.portal.Security.Level != "compromised" || !slices.Contains(l.portal.Features, "calls") {
		t.Fatalf("portal: %s %v", l.portal.Security.Level, l.portal.Features)
	}
	path := "/v1/conversations/" + l.portal.ID + "/call"
	l.refused(l.alice, "POST", path, map[string]string{"kind": "video"}, "bad_request")
	l.refused(l.alice, "POST", path, map[string]string{"kind": "audio", "line": "b_x/us"}, "forbidden")
	k := l.alice.startCall(l.portal.ID, "audio").Call
	if k.Line == nil || k.Line.ID != l.line() || k.Remote.State != "dialing" || k.Remote.Addr != friend {
		t.Fatalf("started: %s", dump(k))
	}
	// The bridge's media alone doesn't answer it.
	l.med.set(k.ID, l.dev, l.alice)
	l.progress(k.ID, "ringing")
	time.Sleep(100 * time.Millisecond)
	if c := l.get(k.ID); c.State != "ringing" || c.Remote.State != "ringing" {
		t.Fatalf("before the answer: %s", dump(c))
	}
	l.progress(k.ID, "answered")
	c := l.wait(l.alice, k.ID, func(c store.Call) bool { return c.State == "active" })
	if c.AnsweredAt == nil || !slices.Contains(c.Participants, friend) {
		t.Fatalf("answered: %s", dump(c))
	}
	l.b.must("PUT", "/v1/bridge/calls/"+k.ID+"/cost", "", map[string]any{"amount": 0.01, "currency": "USD"}, nil)
	l.alice.must("POST", "/v1/calls/"+k.ID+"/leave", nil, nil)
	if c := l.get(k.ID); c.State != "ended" || *c.EndReason != "hangup" {
		t.Fatalf("hung up: %s", dump(c))
	}
	var u []store.LineUsage
	l.alice.must("GET", "/v1/me/bridges/"+l.b.bridge.ID+"/usage", nil, &u)
	if len(u) != 1 || u[0].Addr != "alice" || u[0].Calls != 1 || u[0].Cost == nil || *u[0].Cost != 0.01 {
		t.Fatalf("usage: %s", dump(u))
	}

	// Busy, with a reason, ends it and shows in the log.
	k = l.alice.startCall(l.portal.ID, "audio").Call
	l.b.must("POST", "/v1/bridge/calls/"+k.ID+"/progress", "", map[string]string{"state": "busy", "reason": "The line is busy."}, nil)
	if c := l.get(k.ID); !ended(c) || c.Remote.State != "busy" || c.Remote.Reason != "The line is busy." {
		t.Fatalf("busy: %s", dump(c))
	}
	// Both ends lost: the far side is never left on a paid call.
	k = l.alice.startCall(l.portal.ID, "audio").Call
	l.med.set(k.ID, l.dev, l.alice)
	l.progress(k.ID, "answered")
	l.med.set(k.ID, l.dev) // Alice's phone crashed
	l.wait(l.alice, k.ID, ended)
}

func TestBridgeCallIn(t *testing.T) {
	l := newLineEnv(t)
	k := l.answered()
	if k.By != friend || k.Remote.State != "calling" {
		t.Fatalf("incoming: %s", dump(k))
	}
	l.b.must("POST", "/v1/bridge/calls/"+k.ID+"/end", "", nil, nil)
	if c := l.get(k.ID); !ended(c) || *c.EndReason != "hangup" {
		t.Fatalf("far side hung up: %s", dump(c))
	}
	k = l.incoming()
	l.alice.must("POST", "/v1/calls/"+k.ID+"/decline", nil, nil)
	if c := l.get(k.ID); !ended(c) || *c.EndReason != "declined" {
		t.Fatalf("declined: %s", dump(c))
	}
	// While Alice is on another call the bridge gets it back ended.
	g := l.alice.group("Family", l.bob)
	fam := l.alice.startCall(g.ID, "audio").Call
	k = l.incoming()
	if !ended(k) || k.Remote.State != "busy" {
		t.Fatalf("busy owner: %s", dump(k))
	}
	l.alice.must("POST", "/v1/calls/"+fam.ID+"/leave", nil, nil)
	// A live call already here.
	k = l.incoming()
	l.bridgeRefused("POST", "/v1/bridge/conversations/"+l.portal.ID+"/call", map[string]string{"line": "us"}, "conflict.call")
	l.bridgeRefused("POST", "/v1/bridge/conversations/"+g.ID+"/call", map[string]string{"line": "us"}, "not_found")
}

// wav uploads a short recording as the bridge.
func (l *lineEnv) wav() string {
	l.t.Helper()
	wav := append([]byte("RIFF\x24\x00\x00\x00WAVEfmt \x10\x00\x00\x00\x01\x00\x01\x00\x40\x1f\x00\x00\x80\x3e\x00\x00\x02\x00\x10\x00data\x00\x00\x00\x00"), 0)
	res, body := l.raw("POST", "/v1/media", l.b.token, strings.NewReader(string(wav)), "audio/wav")
	var f struct{ ID, Mime string }
	if err := json.Unmarshal(body, &f); err != nil || res.StatusCode > 201 {
		l.t.Fatalf("upload: %d %s", res.StatusCode, body)
	}
	return f.ID
}

func TestBridgeVoicemail(t *testing.T) {
	l := newLineEnv(t)
	k := l.incoming()
	l.med.set(k.ID, l.dev)
	l.progress(k.ID, "voicemail")
	time.Sleep(300 * time.Millisecond) // over the empty grace: it stays open while the bridge is in it
	if c := l.get(k.ID); c.State != "ringing" || c.Remote.State != "voicemail" {
		t.Fatalf("recording: %s", dump(c))
	}
	l.b.must("POST", "/v1/bridge/calls/"+k.ID+"/end", "", nil, nil)
	if c := l.get(k.ID); *c.EndReason != "missed" {
		t.Fatalf("after voicemail: %s", dump(c))
	}
	f := l.wav()
	msg := map[string]any{"txn": "vm:" + k.ID, "type": "msg.file", "files": []map[string]string{{"id": f, "name": "voicemail.wav"}},
		"origin": map[string]string{"net": "tel", "remote_id": "vm-1"}, "voicemail": map[string]any{"call": k.ID, "seconds": 7}}
	var m, again store.Message
	send := "/v1/conversations/" + l.portal.ID + "/messages"
	l.b.must("POST", send, friend, msg, &m)
	l.b.must("POST", send, friend, msg, &again)
	if m.Voicemail == nil || m.Voicemail.Call != k.ID || m.Voicemail.Seconds != 7 || again.ID != m.ID {
		t.Fatalf("voicemail: %s then %s", dump(m), dump(again))
	}
	hs := l.alice.history(l.portal.ID)
	if v := hs[len(hs)-1].Voicemail; v == nil && hs[0].Voicemail == nil {
		t.Fatalf("history has no voicemail: %s", dump(hs))
	}
	msg["txn"], msg["voicemail"] = "vm:other", map[string]any{"call": "k_" + strings.Repeat("0", 32), "seconds": 1}
	if _, err := l.b.call("POST", send, friend, msg, nil); err == nil || err.Code != "bad_request" {
		t.Fatalf("voicemail of no call: %+v", err)
	}
	// Picking up while the caller talks.
	k = l.incoming()
	l.progress(k.ID, "voicemail")
	l.alice.joinCall(k.ID)
	l.med.set(k.ID, l.dev, l.alice)
	l.wait(l.alice, k.ID, func(c store.Call) bool { return c.State == "active" })
}

func TestLinePeople(t *testing.T) {
	l := newLineEnv(t)
	// Only an admin grants; Charlie has nothing.
	l.refused(l.bob, "PUT", l.people(l.bob), map[string]any{}, "forbidden")
	l.refused(l.charlie, "POST", "/v1/conversations", map[string]string{"target": friend}, "bridge.none")
	l.allow(l.bob, 0)
	var lines []store.LineView
	l.bob.must("GET", "/v1/me/lines", nil, &lines)
	if len(lines) != 1 || lines[0].ID != l.line() || lines[0].Own || lines[0].Owner != "alice" || lines[0].People != nil {
		t.Fatalf("bob's lines: %s", dump(lines))
	}
	conv := l.open(l.bob)
	if conv.ID == l.portal.ID || !conv.CallsOnly || !slices.Contains(conv.Features, "calls") || slices.Contains(conv.Features, "files") {
		t.Fatalf("bob's chat: %s", dump(conv))
	}
	if again := l.open(l.bob); again.ID != conv.ID {
		t.Fatal("a second chat with the same person")
	}
	// Calls only: no texts, by any door, and nothing of Alice's.
	l.refused(l.bob, "POST", "/v1/conversations/"+conv.ID+"/messages", map[string]any{"txn": "t1", "type": "msg.text", "body": map[string]string{"text": "hi"}}, "forbidden")
	if _, err := l.b.call("POST", "/v1/conversations/"+conv.ID+"/messages", friend, map[string]any{"txn": "t2", "type": "msg.text", "body": map[string]string{"text": "hi"},
		"origin": map[string]string{"net": "tel", "remote_id": "x"}}, nil); err == nil {
		t.Fatal("the bridge wrote in a calls-only chat")
	}
	l.refused(l.bob, "GET", "/v1/conversations/"+l.portal.ID+"/messages", nil, "not_found")
	l.refused(l.alice, "GET", "/v1/conversations/"+conv.ID+"/messages", nil, "not_found")
	l.refused(l.bob, "GET", "/v1/me/bridges/"+l.b.bridge.ID+"/usage", nil, "not_found")

	// Both on calls at once, each in their own chat.
	kb := l.bob.startCall(conv.ID, "audio").Call
	ka := l.alice.startCall(l.portal.ID, "audio").Call
	l.med.set(kb.ID, l.dev, l.bob)
	l.med.set(ka.ID, l.dev, l.alice)
	l.progress(kb.ID, "answered")
	l.progress(ka.ID, "answered")
	if a, b := l.get(ka.ID), l.get(kb.ID); a.State != "active" || b.State != "active" {
		t.Fatalf("at once: %s %s", dump(a), dump(b))
	}
	l.refused(l.charlie, "POST", "/v1/calls/"+kb.ID+"/join", nil, "not_found")
	l.refused(l.alice, "POST", "/v1/calls/"+kb.ID+"/join", nil, "not_found")

	// The owner takes Bob off: his call ends at once, hers goes on.
	l.alice.must("DELETE", "/v1/me/bridges/"+l.b.bridge.ID+"/lines/us/people/bob", nil, nil)
	if a, b := l.get(ka.ID), l.get(kb.ID); a.State != "active" || b.State != "ended" {
		t.Fatalf("revoked: %s %s", dump(a), dump(b))
	}
	l.refused(l.bob, "POST", "/v1/conversations/"+conv.ID+"/call", map[string]string{"kind": "audio"}, "forbidden")
	var c store.Conversation
	l.bob.must("GET", "/v1/conversations/"+conv.ID, nil, &c)
	if slices.Contains(c.Features, "calls") {
		t.Fatalf("still callable: %v", c.Features)
	}
	// The owner can't put Bob back herself by the owner's route.
	if st, _ := l.alice.call("PUT", "/v1/me/bridges/"+l.b.bridge.ID+"/lines/us/people/bob", map[string]any{}, nil); st < 400 {
		t.Fatalf("owner route granted: %d", st)
	}
	var u []store.LineUsage
	l.alice.must("GET", "/v1/admin/bridges/"+l.b.bridge.ID+"/usage", nil, &u)
	if len(u) != 2 || strings.Contains(dump(u), "0123") {
		t.Fatalf("usage: %s", dump(u))
	}
}

func TestLineMinutes(t *testing.T) {
	l := newLineEnv(t)
	l.allow(l.bob, 1)
	conv := l.open(l.bob)
	k := l.bob.startCall(conv.ID, "audio").Call
	l.med.set(k.ID, l.dev, l.bob)
	l.progress(k.ID, "answered")
	if _, err := l.pool.Exec(context.Background(), `UPDATE calls SET answered_at = now() - interval '61 seconds', started_at = now() - interval '70 seconds' WHERE id=$1`, k.ID); err != nil {
		t.Fatal(err)
	}
	if c := l.wait(l.bob, k.ID, ended); !strings.Contains(c.Remote.Reason, "minutes") {
		t.Fatalf("over the cap: %s", dump(c))
	}
	l.refused(l.bob, "POST", "/v1/conversations/"+conv.ID+"/call", map[string]string{"kind": "audio"}, "forbidden")
}

func (l *lineEnv) transfer(c *client, id, to, mode string) {
	l.t.Helper()
	c.must("POST", "/v1/calls/"+id+"/transfer", map[string]string{"to": to, "mode": mode}, nil)
}

func TestTransferNow(t *testing.T) {
	l := newLineEnv(t)
	l.allow(l.bob, 0)
	k1 := l.answered()
	l.refused(l.alice, "POST", "/v1/calls/"+k1.ID+"/transfer", map[string]string{"to": "charlie", "mode": "now"}, "forbidden")
	l.transfer(l.alice, k1.ID, "bob", "now")
	if c := l.get(k1.ID); !ended(c) || c.Transfer == nil || c.Transfer.State != "sent" {
		t.Fatalf("first: %s", dump(c))
	}
	bobConv := l.open(l.bob)
	k2 := l.callIn(bobConv.ID)
	if k2.From == nil || k2.From.By != "alice" || k2.From.Call != k1.ID || k2.By != friend {
		t.Fatalf("second: %s", dump(k2))
	}
	l.bob.joinCall(k2.ID)
	l.med.set(k2.ID, l.dev, l.bob)
	l.wait(l.bob, k2.ID, func(c store.Call) bool { return c.State == "active" })
	// Bob hands it back to Alice, and to nobody else.
	l.allow(l.charlie, 0)
	l.refused(l.bob, "POST", "/v1/calls/"+k2.ID+"/transfer", map[string]string{"to": "charlie", "mode": "now"}, "forbidden")
	l.transfer(l.bob, k2.ID, "alice", "now")
	k3 := l.callIn(l.portal.ID)
	l.alice.joinCall(k3.ID)
	l.med.set(k3.ID, l.dev, l.alice)
	l.wait(l.alice, k3.ID, func(c store.Call) bool { return c.State == "active" })

	// Nobody takes it: it comes back to Alice, once.
	l.transfer(l.alice, k3.ID, "bob", "now")
	k4 := l.callIn(bobConv.ID)
	l.bob.must("POST", "/v1/calls/"+k4.ID+"/decline", nil, nil)
	k5 := l.callIn(l.portal.ID)
	if !k5.From.Returned || l.get(k4.ID).Transfer.State != "returned" {
		t.Fatalf("returned: %s", dump(k5))
	}
	l.alice.must("POST", "/v1/calls/"+k5.ID+"/decline", nil, nil)
	time.Sleep(200 * time.Millisecond)
	var live int
	_ = l.pool.QueryRow(context.Background(), `SELECT count(*) FROM calls WHERE state <> 'ended'`).Scan(&live)
	if live != 0 {
		t.Fatalf("%d calls still live", live)
	}
}

func TestTransferAsk(t *testing.T) {
	l := newLineEnv(t)
	l.allow(l.bob, 0)
	bobConv := l.open(l.bob)
	k1 := l.answered()
	xfer := func() store.Call {
		l.transfer(l.alice, k1.ID, "bob", "ask")
		return l.callIn(bobConv.ID)
	}
	state := func(want string) {
		t.Helper()
		l.wait(l.alice, k1.ID, func(c store.Call) bool { return c.State == "active" && c.Transfer.State == want })
	}
	k2 := xfer()
	l.refused(l.alice, "POST", "/v1/calls/"+k1.ID+"/transfer", map[string]string{"to": "bob", "mode": "ask"}, "bad_request")
	l.bob.must("POST", "/v1/calls/"+k2.ID+"/decline", nil, nil)
	state("declined")

	k2 = xfer()
	l.bob.joinCall(k2.ID)
	l.med.set(k2.ID, l.dev, l.bob)
	state("talking")
	l.alice.must("DELETE", "/v1/calls/"+k1.ID+"/transfer", nil, nil)
	state("taken_back")
	l.wait(l.bob, k2.ID, ended)

	k2 = xfer()
	l.bob.joinCall(k2.ID)
	l.med.set(k2.ID, l.dev, l.bob)
	state("talking")
	l.alice.must("POST", "/v1/calls/"+k1.ID+"/transfer/complete", nil, nil)
	if a, b := l.get(k1.ID), l.get(k2.ID); !ended(a) || a.Transfer.State != "done" || b.State != "active" || b.From.State != "done" {
		t.Fatalf("complete: %s %s", dump(a), dump(b))
	}
	// Taken off the line mid-call: over at once, and it doesn't bounce.
	l.alice.must("DELETE", l.people(l.bob), nil, nil)
	if c := l.get(k2.ID); !ended(c) {
		t.Fatalf("revoked: %s", dump(c))
	}
}

// The far side hanging up during the consult ends both calls.
func TestTransferAskFarSideGone(t *testing.T) {
	l := newLineEnv(t)
	l.allow(l.bob, 0)
	bobConv := l.open(l.bob)
	k1 := l.answered()
	l.transfer(l.alice, k1.ID, "bob", "ask")
	k2 := l.callIn(bobConv.ID)
	l.bob.joinCall(k2.ID)
	l.med.set(k2.ID, l.dev, l.bob)
	l.wait(l.alice, k1.ID, func(c store.Call) bool { return c.Transfer.State == "talking" })
	l.b.must("POST", "/v1/bridge/calls/"+k1.ID+"/end", "", nil, nil)
	l.wait(l.bob, k2.ID, ended)
	l.wait(l.alice, k1.ID, ended)
}

// What a stolen bridge token can't do.
func TestBridgeCallLimits(t *testing.T) {
	l := newLineEnv(t)
	g := l.alice.group("Family", l.bob)
	fam := l.alice.startCall(g.ID, "audio").Call
	bc := &client{e: l.env, token: l.b.token, user: store.User{Addr: "bridge"}}
	if code := wsCallJoin(t, bc, fam.ID); code != "forbidden" {
		t.Fatalf("family call: %q", code)
	}
	l.bridgeRefused("POST", "/v1/conversations/"+l.portal.ID+"/call", map[string]string{"kind": "audio"}, "forbidden")
	l.bridgeRefused("POST", "/v1/bridge/calls/"+fam.ID+"/end", nil, "not_found")
	l.bridgeRefused("POST", "/v1/calls/"+fam.ID+"/end", nil, "forbidden")
	var evs eventsResp
	l.b.must("GET", "/v1/events?after=0", "", nil, &evs)
	for _, ev := range evs.Events {
		if strings.HasPrefix(ev.Type, "call.") && strings.Contains(string(ev.Data), fam.ID) {
			t.Fatal("the bridge sees a household call")
		}
	}
	l.alice.must("POST", "/v1/calls/"+fam.ID+"/leave", nil, nil)
	// Its owner without admin rights can't allow it, and no longer allowed means no calls.
	l.alice.must("PATCH", "/v1/admin/bridges/"+l.b.bridge.ID, map[string]any{"allow_calls": false}, nil)
	l.b.must("PATCH", "/v1/bridge", "", map[string]any{"allow_calls": true}, nil) // ignored: only an admin allows it
	l.bridgeRefused("POST", "/v1/bridge/conversations/"+l.portal.ID+"/call", map[string]string{"line": "us"}, "forbidden")
	l.refused(l.alice, "POST", "/v1/conversations/"+l.portal.ID+"/call", map[string]string{"kind": "audio"}, "forbidden")
	l.alice.must("PATCH", "/v1/admin/bridges/"+l.b.bridge.ID, map[string]any{"allow_calls": true}, nil)
	n := 0
	for range 15 {
		var r callResp
		_, err := l.b.call("POST", "/v1/bridge/conversations/"+l.portal.ID+"/call", "", map[string]string{"line": "us"}, &r)
		if err != nil {
			if err.Code != "rate_limited" {
				t.Fatalf("limit: %+v", err)
			}
			break
		}
		n++
		l.b.must("POST", "/v1/bridge/calls/"+r.Call.ID+"/end", "", nil, nil)
	}
	if n >= 15 {
		t.Fatal("no limit on incoming calls")
	}
}

// Calls that ring nobody, however many, don't keep the next one from
// ringing. They have a limit of their own.
func TestMissedCallsDontUseUpRinging(t *testing.T) {
	l := newLineEnv(t)
	path := "/v1/bridge/conversations/" + l.portal.ID + "/call"
	for range 2 * ringBurst {
		l.b.must("POST", path, "", map[string]any{"line": "us", "missed": true}, nil)
	}
	g := l.alice.group("Family", l.bob)
	fam := l.alice.startCall(g.ID, "audio").Call
	for range 5 { // Alice is on a call
		var r callResp
		l.b.must("POST", path, "", map[string]string{"line": "us"}, &r)
		if !ended(r.Call) {
			t.Fatalf("busy: %s", dump(r.Call))
		}
	}
	l.alice.must("POST", "/v1/calls/"+fam.ID+"/leave", nil, nil)
	for i := range ringBurst {
		var r callResp
		l.b.must("POST", path, "", map[string]string{"line": "us"}, &r)
		if r.Call.State != "ringing" {
			t.Fatalf("call %d: %s", i, dump(r.Call))
		}
		l.b.must("POST", "/v1/bridge/calls/"+r.Call.ID+"/end", "", nil, nil)
	}
	l.bridgeRefused("POST", path, map[string]string{"line": "us"}, "rate_limited")
	n := 0
	for ; n < 100; n++ {
		if _, err := l.b.call("POST", path, "", map[string]any{"line": "us", "missed": true}, nil); err != nil {
			if err.Code != "rate_limited" {
				t.Fatal(err)
			}
			break
		}
	}
	if n == 100 {
		t.Error("no limit on missed calls")
	}
}

const ringBurst = 10 // calls a bridge may start at once

const caller = "tel/+16045550142"

// A stranger whose first contact waits in Alice's requests: the call is
// logged there as missed, the bridge can leave the voicemail with it, and
// nothing rings. Once declined, there is no such portal.
func TestBridgeCallFromStranger(t *testing.T) {
	l := newLineEnv(t)
	l.alice.must("PATCH", "/v1/me/contact-rules", map[string]any{"networks": map[string]any{"tel": map[string]any{"strangers": "requests"}}}, nil)
	l.b.putUser(caller, "+1 604 555 0142", "+16045550142")
	var p store.Conversation
	l.b.must("POST", "/v1/bridge/conversations", "", map[string]any{"type": "direct", "remote_id": "+16045550142", "members": []string{caller}, "invited_by": caller}, &p)
	path := "/v1/bridge/conversations/" + p.ID + "/call"
	var r callResp
	l.b.must("POST", path, "", map[string]string{"line": "us"}, &r)
	if !ended(r.Call) || *r.Call.EndReason != "missed" {
		t.Fatalf("held: %s", dump(r.Call))
	}
	var evs eventsResp
	l.alice.must("GET", "/v1/events?after=0", nil, &evs)
	for _, ev := range evs.Events {
		if strings.HasPrefix(ev.Type, "call.") {
			t.Errorf("Alice's devices heard %s", ev.Type)
		}
	}
	vm := l.wav()
	l.b.must("POST", "/v1/conversations/"+p.ID+"/messages", caller, map[string]any{"txn": "vm1", "type": "msg.file",
		"files": []any{map[string]any{"id": vm, "name": "Voicemail.wav", "mime": "audio/wav"}}, "voicemail": map[string]any{"call": r.Call.ID, "seconds": 1}}, nil)
	var reqs []struct {
		Conv    store.Conversation
		Count   int
		Preview []struct{ Text string }
	}
	l.alice.must("GET", "/v1/requests", nil, &reqs)
	if len(reqs) != 1 || reqs[0].Count != 2 || !strings.Contains(dump(reqs[0].Preview), "issed") {
		t.Fatalf("request: %s", dump(reqs))
	}
	l.alice.must("POST", "/v1/requests/"+p.ID+"/decline", nil, nil)
	l.bridgeRefused("POST", path, map[string]string{"line": "us"}, "not_found")

	// A call the bridge can't take (its line is full, say).
	l.b.must("POST", "/v1/bridge/conversations/"+l.portal.ID+"/call", "", map[string]any{"line": "us", "missed": true}, &r)
	if !ended(r.Call) || *r.Call.EndReason != "missed" {
		t.Fatalf("missed: %s", dump(r.Call))
	}
	if n := l.alice.unread(l.portal.ID); n != 1 {
		t.Errorf("unread %d", n)
	}
}

// The bridge needs a number to dial it, and after that keeps no window on
// whom the others on its line call.
func TestBridgeForgetsNumbers(t *testing.T) {
	l := newLineEnv(t)
	l.allow(l.bob, 0)
	conv := l.open(l.bob)
	k := l.bob.startCall(conv.ID, "audio").Call
	var live []map[string]any
	l.b.must("GET", "/v1/bridge/calls", "", nil, &live)
	if len(live) != 1 || live[0]["id"] != k.ID || live[0]["line"] != l.line() || strings.Contains(dump(live), "4155550123") || strings.Contains(dump(live), "bob") {
		t.Errorf("calls: %s", dump(live))
	}
	numbers := func() (n, calls int) {
		for _, e := range l.b.poll(0).Events {
			if strings.HasPrefix(e.Type, "call.") {
				calls++
				n += strings.Count(string(e.Data), "4155550123")
			}
		}
		return n, calls
	}
	if n, _ := numbers(); n == 0 {
		t.Fatal("the bridge can't dial")
	}
	l.bob.must("POST", "/v1/calls/"+k.ID+"/leave", nil, nil)
	l.wait(l.bob, k.ID, ended)
	if n, calls := numbers(); n != 0 || calls == 0 {
		t.Errorf("%d numbers in %d events", n, calls)
	}
	// Alice's own calls stay as they are.
	k = l.incoming()
	l.b.must("POST", "/v1/bridge/calls/"+k.ID+"/end", "", nil, nil)
	if n, _ := numbers(); n == 0 {
		t.Error("the owner's call lost its number")
	}
}
