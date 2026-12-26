// SPDX-License-Identifier: AGPL-3.0-or-later

package api_test

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"homewren/internal/push"
)

// Presence (spec §6.12) among people on this server.

type presEvent struct {
	Type string          `json:"type"`
	Conv *string         `json:"conv"`
	Data json.RawMessage `json:"data"`
}

type presData struct {
	Addr   string  `json:"addr"`
	State  string  `json:"state"`
	Mobile bool    `json:"mobile"`
	Status string  `json:"status"`
	Until  *string `json:"until"`
}

type presSnap struct {
	People []presData `json:"people"`
	Me     presData   `json:"me"`
}

// pws reads a WebSocket in the background, so waiting for a frame with a
// timeout doesn't close the connection (a read whose context ends does).
type pws struct {
	*wsClient
	ch chan frame
}

func (c *client) pws(after int64) *pws {
	c.e.t.Helper()
	w := &pws{wsClient: c.ws(after), ch: make(chan frame, 256)}
	go func() {
		defer close(w.ch)
		for {
			_, b, err := w.c.Read(w.ctx)
			if err != nil {
				return
			}
			var f frame
			json.Unmarshal(b, &f)
			w.ch <- f
		}
	}()
	return w
}

func (w *pws) try(d time.Duration) (frame, bool) {
	select {
	case f, ok := <-w.ch:
		return f, ok
	case <-time.After(d):
		return frame{}, false
	}
}

func (w *pws) next(d time.Duration) frame {
	w.t.Helper()
	f, ok := w.try(d)
	if !ok {
		w.t.Fatalf("no WebSocket frame within %v", d)
	}
	return f
}

// presence waits for an ephemeral event of type typ that matches ok.
func (w *pws) presence(typ string, ok func(json.RawMessage) bool) json.RawMessage {
	w.t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		f, got := w.try(time.Until(deadline))
		if !got {
			break
		}
		if f.Op == "error" {
			w.t.Fatalf("error frame: %+v", f.Error)
		}
		if f.Op != "ephemeral" {
			continue
		}
		var ev presEvent
		json.Unmarshal(f.Event, &ev)
		if ev.Type == typ && ev.Conv == nil && (ok == nil || ok(ev.Data)) {
			return ev.Data
		}
	}
	w.t.Fatalf("no %s event", typ)
	return nil
}

// of waits for a presence event about addr in state.
func (w *pws) of(addr, state string) presData {
	w.t.Helper()
	var d presData
	json.Unmarshal(w.presence("presence", func(b json.RawMessage) bool {
		json.Unmarshal(b, &d)
		return d.Addr == addr && d.State == state
	}), &d)
	return d
}

// quietFor checks no presence event about addr arrives for d.
func (w *pws) quietFor(addr string, d time.Duration) {
	w.t.Helper()
	end := time.Now().Add(d)
	for time.Now().Before(end) {
		f, got := w.try(time.Until(end))
		if !got {
			return
		}
		var ev presEvent
		json.Unmarshal(f.Event, &ev)
		var pd presData
		json.Unmarshal(ev.Data, &pd)
		if f.Op == "ephemeral" && ev.Type == "presence" && pd.Addr == addr {
			w.t.Fatalf("unexpected presence of %s: %s", addr, ev.Data)
		}
	}
}

func snapOf(b json.RawMessage) presSnap {
	var s presSnap
	json.Unmarshal(b, &s)
	return s
}

func (s presSnap) state(addr string) string {
	for _, p := range s.People {
		if p.Addr == addr {
			return p.State
		}
	}
	return "offline"
}

// P1. A connected socket is online, idle when it says so, offline after it
// closes (after the linger); the snapshot and GET /v1/presence agree;
// nothing is stored in the event log.
func TestP1PresenceBasics(t *testing.T) {
	e := newEnv(t)
	alice, bob := e.user("alice"), e.user("bob")
	before := bob.poll(0, 0).Next

	bw := bob.pws(before)
	bw.send(map[string]any{"op": "presence", "active": true})
	snap := snapOf(bw.presence("presence.snapshot", nil))
	if snap.Me.Addr != "bob" || snap.Me.Status != "auto" || snap.state("alice") != "offline" {
		t.Fatalf("snapshot %+v", snap)
	}

	aw := alice.pws(before)
	bw.of("alice", "online")
	aw.send(map[string]any{"op": "presence", "active": false})
	bw.of("alice", "idle")
	aw.send(map[string]any{"op": "presence", "active": true})
	bw.of("alice", "online")

	var p presSnap
	bob.must("GET", "/v1/presence", nil, &p)
	if p.state("alice") != "online" || p.Me.Addr != "bob" || p.Me.State != "online" {
		t.Fatalf("GET /v1/presence %+v", p)
	}

	// A reconnect within the linger shows nothing; a real disconnect, offline.
	aw.close()
	aw = alice.pws(before)
	bw.quietFor("alice", 250*time.Millisecond)
	aw.close()
	bw.of("alice", "offline")

	// Ephemeral: no presence in the event log.
	for _, ev := range bob.poll(before, 0).Events {
		if strings.HasPrefix(ev.Type, "presence") {
			t.Fatalf("presence stored as an event: %+v", ev)
		}
	}
}

// P2. The stored status: dnd, idle and invisible win over activity, survive
// across devices and expire back to automatic.
func TestP2Status(t *testing.T) {
	e := newEnv(t)
	alice, bob := e.user("alice"), e.user("bob")
	bw := bob.pws(0)
	bw.send(map[string]any{"op": "presence"})
	bw.presence("presence.snapshot", nil)
	aw := alice.pws(0)
	aw.send(map[string]any{"op": "presence", "active": true})
	aw.presence("presence.snapshot", nil)
	bw.of("alice", "online")

	var self presData
	alice.must("PUT", "/v1/me/status", map[string]any{"status": "dnd"}, &self)
	if self.Status != "dnd" || self.State != "dnd" || self.Until != nil {
		t.Fatalf("PUT dnd: %+v", self)
	}
	// Alice's own devices hear at once, with the status.
	var mine presData
	json.Unmarshal(aw.presence("presence", func(b json.RawMessage) bool {
		var d presData
		json.Unmarshal(b, &d)
		return d.Addr == "alice" && d.Status == "dnd"
	}), &mine)
	if mine.Addr != "alice" || mine.Status != "dnd" {
		t.Fatalf("self event %+v", mine)
	}
	got := bw.of("alice", "dnd")
	if got.Status != "" {
		t.Fatalf("others see alice's chosen status: %+v", got)
	}
	// Another device of Alice's sees it too.
	alice2 := e.login("alice", "alice-2")
	alice2.must("GET", "/v1/me/status", nil, &self)
	if self.Status != "dnd" {
		t.Fatalf("second device %+v", self)
	}

	alice.must("PUT", "/v1/me/status", map[string]any{"status": "invisible"}, &self)
	if self.State != "offline" || self.Status != "invisible" {
		t.Fatalf("invisible %+v", self)
	}
	bw.of("alice", "offline")
	// Invisible still sees everyone.
	var p presSnap
	alice.must("GET", "/v1/presence", nil, &p)
	if p.state("bob") != "online" {
		t.Fatalf("invisible alice sees %+v", p)
	}

	alice.must("PUT", "/v1/me/status", map[string]any{"status": "idle"}, nil)
	bw.of("alice", "idle")

	// An expiry brings back automatic.
	until := time.Now().Add(1500 * time.Millisecond).UTC().Format(time.RFC3339Nano)
	alice.must("PUT", "/v1/me/status", map[string]any{"status": "dnd", "until": until}, &self)
	if self.Until == nil {
		t.Fatalf("until lost: %+v", self)
	}
	bw.of("alice", "dnd")
	bw.of("alice", "online")
	alice.must("GET", "/v1/me/status", nil, &self)
	if self.Status != "auto" || self.Until != nil {
		t.Fatalf("after expiry %+v", self)
	}

	// The WebSocket op sets it too.
	aw.send(map[string]any{"op": "presence", "status": "dnd"})
	bw.of("alice", "dnd")
	aw.send(map[string]any{"op": "presence", "status": "auto"})
	bw.of("alice", "online")

	// Errors.
	for _, body := range []map[string]any{
		{"status": "busy"},
		{"status": "dnd", "until": time.Now().Add(-time.Minute).Format(time.RFC3339)},
		{"status": "dnd", "until": time.Now().Add(400 * 24 * time.Hour).Format(time.RFC3339)},
	} {
		if _, err := alice.call("PUT", "/v1/me/status", body, nil); err == nil || err.Code != "bad_request" {
			t.Fatalf("%v: %+v", body, err)
		}
	}
}

// P3. Mobile: online with only phones in use; any computer in use makes it
// plain online; idle carries no phone mark.
func TestP3Mobile(t *testing.T) {
	e := newEnv(t)
	e.user("alice")
	bob := e.user("bob")
	var out struct{ Token string }
	e.call("POST", "/v1/auth/login", "", map[string]string{"username": "alice", "password": "password-alice", "device_name": "Pixel", "platform": "mobile"}, &out)
	phone := &client{e: e, token: out.Token}
	if _, err := e.call("POST", "/v1/auth/login", "", map[string]string{"username": "alice", "password": "password-alice", "platform": "toaster"}, nil); err == nil || err.Code != "bad_request" {
		t.Fatalf("bad platform: %+v", err)
	}
	var devs []struct{ Name, Platform string }
	phone.must("GET", "/v1/me/devices", nil, &devs)
	if devs[0].Platform == "" && devs[1].Platform == "" {
		t.Fatalf("platform not kept: %+v", devs)
	}

	bw := bob.pws(0)
	bw.send(map[string]any{"op": "presence"})
	bw.presence("presence.snapshot", nil)

	pw := phone.pws(0)
	pw.send(map[string]any{"op": "presence", "active": true}) // platform from login
	if d := bw.of("alice", "online"); !d.Mobile {
		t.Fatalf("phone only: %+v", d)
	}
	lap := e.login("alice", "laptop").pws(0)
	lap.send(map[string]any{"op": "presence", "active": true, "platform": "desktop"})
	if d := bw.of("alice", "online"); d.Mobile {
		t.Fatalf("laptop in use: %+v", d)
	}
	lap.send(map[string]any{"op": "presence", "active": false})
	if d := bw.of("alice", "online"); !d.Mobile {
		t.Fatalf("laptop idle, phone in use: %+v", d)
	}
	pw.send(map[string]any{"op": "presence", "active": false})
	if d := bw.of("alice", "idle"); d.Mobile {
		t.Fatalf("idle with a phone mark: %+v", d)
	}
}

// P4. Who sees presence: people on this server; never bots or bridges;
// a bridge's own user only to its owner, online while its feed is live.
func TestP4Visibility(t *testing.T) {
	e := newEnv(t)
	alice, bob := e.user("alice"), e.user("bob")
	var bot struct{ Token string }
	alice.must("POST", "/v1/bots", map[string]any{"username": "helper", "display_name": "Helper"}, &bot)
	botc := &client{e: e, token: bot.Token}
	for _, ep := range [][2]string{{"GET", "/v1/presence"}, {"GET", "/v1/me/status"}, {"PUT", "/v1/me/status"}} {
		if _, err := botc.call(ep[0], ep[1], map[string]any{"status": "dnd"}, nil); err == nil || err.Code != "forbidden" {
			t.Fatalf("bot %s %s: %+v", ep[0], ep[1], err)
		}
	}
	bws := botc.pws(0)
	bws.send(map[string]any{"op": "presence"})
	if f := bws.next(5 * time.Second); f.Op != "error" || f.Error.Code != "forbidden" {
		t.Fatalf("bot op: %+v", f)
	}

	var made struct {
		Bridge struct {
			ID, User  string
			Connected bool
		}
		Token string
	}
	alice.must("POST", "/v1/me/bridges", map[string]any{"net": "discord", "name": "Discord", "federated": false}, &made)
	if made.Bridge.Connected {
		t.Fatalf("new bridge connected: %+v", made.Bridge)
	}
	br := &client{e: e, token: made.Token}
	if _, err := br.call("GET", "/v1/presence", nil, nil); err == nil || err.Code != "forbidden" {
		t.Fatalf("bridge presence: %+v", err)
	}

	aw := alice.pws(0)
	aw.send(map[string]any{"op": "presence"})
	aw.presence("presence.snapshot", nil)
	bw := bob.pws(0)
	bw.send(map[string]any{"op": "presence"})
	bw.presence("presence.snapshot", nil)

	// The bridge polls its feed: it is running, to Alice only.
	ctx, cancel := context.WithCancel(context.Background())
	go func() {
		for ctx.Err() == nil {
			e.call("GET", "/v1/events?after=0&timeout=1", made.Token, nil, nil)
		}
	}()
	aw.of(made.Bridge.User, "online")
	var mine []struct{ Connected bool }
	alice.must("GET", "/v1/me/bridges", nil, &mine)
	if len(mine) != 1 || !mine[0].Connected {
		t.Fatalf("bridge not running: %+v", mine)
	}
	var p presSnap
	bob.must("GET", "/v1/presence", nil, &p)
	for _, x := range p.People {
		if strings.HasPrefix(x.Addr, "*") {
			t.Fatalf("bob sees %+v", x)
		}
	}
	bw.quietFor(made.Bridge.User, 200*time.Millisecond)
	cancel()
	aw.of(made.Bridge.User, "offline")
	alice.must("GET", "/v1/me/bridges", nil, &mine)
	if mine[0].Connected {
		t.Fatalf("stopped bridge still running: %+v", mine)
	}

	// The directory and the admin list hold people (and bots), not
	// bridges' users or bridged people.
	var dir []struct{ Addr string }
	alice.must("GET", "/v1/users?q=", nil, &dir)
	var admin []struct{ Addr, Kind string }
	alice.must("GET", "/v1/admin/users", nil, &admin)
	for _, u := range append(dir, func() (o []struct{ Addr string }) {
		for _, a := range admin {
			o = append(o, struct{ Addr string }{a.Addr})
		}
		return
	}()...) {
		if strings.ContainsAny(u.Addr, "*/") {
			t.Fatalf("lists %s", u.Addr)
		}
	}
	if len(admin) != 3 { // alice, bob and the bot
		t.Fatalf("admin users %+v", admin)
	}
}

// P5. Ops are rate-limited and checked.
func TestP5Ops(t *testing.T) {
	e := newEnv(t)
	alice := e.user("alice")
	aw := alice.pws(0)
	aw.send(map[string]any{"op": "presence", "platform": "fridge"})
	if f := aw.next(5 * time.Second); f.Op != "error" || f.Error.Code != "bad_request" {
		t.Fatalf("bad platform: %+v", f)
	}
	limited := false
	for i := 0; i < 40 && !limited; i++ {
		aw.send(map[string]any{"op": "presence", "active": i%2 == 0})
		for {
			f, ok := aw.try(30 * time.Millisecond)
			if !ok {
				break
			}
			if f.Op == "error" && f.Error.Code == "rate_limited" {
				limited = true
			}
		}
	}
	if !limited {
		t.Fatal("40 presence ops in a burst were all accepted")
	}
}

// P6. Do not disturb: pushes still go, but quiet (no notification, no ring)
// and not urgent; others' pushes are unchanged.
func TestP6QuietPush(t *testing.T) {
	e := newEnv(t)
	fake := &fakePusher{}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	e.api.EnablePush(ctx, fake, "test-vapid-key", push.Hosts{"push.example": true})
	alice, bob, charlie := e.user("alice"), e.user("bob"), e.user("charlie")
	bob.must("PUT", "/v1/push/subscription", subscription(t, "https://push.example/bob"), nil)
	charlie.must("PUT", "/v1/push/subscription", subscription(t, "https://push.example/charlie"), nil)
	g := alice.group("Dinner", bob, charlie)
	fake.take(t, 0)

	bob.must("PUT", "/v1/me/status", map[string]any{"status": "dnd"}, nil)
	alice.say(g.ID, "7pm?")
	calls := fake.take(t, 2)
	for _, c := range calls {
		quiet, _ := c.payload["quiet"].(bool)
		switch c.endpoint {
		case "https://push.example/bob":
			if !quiet || c.urgency != "normal" || c.payload["type"] != "msg" {
				t.Fatalf("bob's push %+v", c)
			}
		default:
			if quiet || c.urgency == "normal" {
				t.Fatalf("charlie's push %+v", c)
			}
		}
	}
	bob.must("PUT", "/v1/me/status", map[string]any{"status": "auto"}, nil)
	alice.say(g.ID, "or 8?")
	for _, c := range fake.take(t, 2) {
		if _, ok := c.payload["quiet"]; ok {
			t.Fatalf("quiet after dnd ended: %+v", c)
		}
	}
}
