// SPDX-License-Identifier: AGPL-3.0-or-later

package api_test

// Where features meet: each is tested on its own in its own file.

import (
	"context"
	"encoding/json"
	"slices"
	"strings"
	"testing"
	"time"

	"homewren/internal/store"
)

func (c *client) msg(id string) (m store.Message) {
	c.e.t.Helper()
	c.must("GET", "/v1/messages/"+id, nil, &m)
	return m
}

// A database dump holds what every feature stores. After it is put back,
// what may have been sent since isn't sent again.
func TestRestoreHousehold(t *testing.T) {
	e := newEnv(t)
	started(t, e, false)
	root, alice, bob := e.user("root"), e.user("alice"), e.user("bob")
	g := alice.group("Family", root, bob)
	poll := alice.ask(g.ID, "Dinner?", false, "Soup", "Pizza")
	bob.vote(poll.ID, 0)
	list := root.list(g.ID, "Shopping", "Milk", "Eggs")
	bob.item(list.ID, "1", map[string]any{"done": true})
	alice.pin("PUT", list.ID)
	root.kid(bob, "approved", alice)
	alice.quietNow(bob, false)
	root.limit(alice, map[string]any{"per_hour": 9})
	for in, text := range map[time.Duration]string{time.Second: "dinner is ready", time.Hour: "good night"} {
		alice.later(g.ID, text, in)
	}
	p := dumpDB(t, e)
	time.Sleep(1100 * time.Millisecond) // the first of the two is due now
	restoreDB(t, e, p)
	runLater(t, e.api)

	if got := votesOf(alice.msg(poll.ID)); got != "Soup=bob Pizza=" {
		t.Errorf("the poll: %s", got)
	}
	if got := itemsOf(alice.msg(list.ID)); got != "Milk*, Eggs" {
		t.Errorf("the list: %s", got)
	}
	if got := alice.pinIDs(g.ID); !slices.Equal(got, []string{list.ID}) {
		t.Errorf("pins: %v", got)
	}
	time.Sleep(500 * time.Millisecond)
	if ms := alice.history(g.ID); len(ms) != 2 {
		t.Errorf("sent again: %v", texts(ms))
	}
	w := alice.waiting()
	if len(w) != 2 || w[0].State != "failed" || !strings.Contains(w[0].Error, "restored") || w[1].State != "waiting" {
		t.Errorf("waiting messages: %+v", w)
	}
	var kids []store.Child
	if alice.must("GET", "/v1/children", nil, &kids); len(kids) != 1 || kids[0].Stage != "approved" {
		t.Errorf("the child's rules: %+v", kids)
	}
	var us []store.AdminUser
	root.must("GET", "/v1/admin/users", nil, &us)
	if i := slices.IndexFunc(us, func(u store.AdminUser) bool { return u.Addr == "alice" }); us[i].Limits.PerHour == nil || *us[i].Limits.PerHour != 9 {
		t.Errorf("alice's limits: %+v", us[i])
	}
}

// Quiet hours stop votes and pins, in chats hosted elsewhere too, and put
// scheduled messages off until they end.
func TestQuietHoursMeetTheRest(t *testing.T) {
	a, _, alice, bob := callPair(t)
	runLater(t, a.api)
	root := a.login("root", "root-2")
	charlie, dave := a.user("charlie"), a.user("dave")
	root.kid(alice, "approved", charlie)
	if err := charlie.person(alice, map[string]any{"addr": "bob@b.example", "state": "approved"}); err != nil {
		t.Fatal(err)
	}
	charlie.quietNow(alice, false)
	home := dave.group("Home", alice, charlie)
	far := bob.group("Band")
	bob.must("PATCH", "/v1/conversations/"+far.ID, map[string]any{"federation": "on"}, nil)
	bob.must("POST", "/v1/conversations/"+far.ID+"/members", map[string]any{"addr": "alice@a.example"}, nil)
	eventually(t, "the band", func() bool { c, ok := convOn(alice, far.ID); return ok && slices.Contains(c.Features, "polls") })
	polls := []store.Message{dave.ask(home.ID, "Film?", false, "One", "Two"), bob.ask(far.ID, "Song?", false, "One", "Two")}
	eventually(t, "the poll from afar", func() bool { return len(alice.history(far.ID)) > 0 })

	charlie.quietNow(alice, true)
	for _, p := range polls {
		if _, err := alice.vote(p.ID, 0); err == nil || err.Code != "quiet.hours" {
			t.Errorf("a vote in quiet hours: %+v", err)
		}
		if err := alice.pin("PUT", p.ID); err == nil || err.Code != "quiet.hours" {
			t.Errorf("a pin in quiet hours: %+v", err)
		}
	}
	// Writing it now is fine; it goes when they end.
	for _, conv := range []string{home.ID, far.ID} {
		alice.later(conv, "good morning", 0)
	}
	eventually(t, "both wait", func() bool {
		w := alice.waiting()
		return len(w) == 2 && strings.HasPrefix(w[0].Error, "Quiet hours until ") && strings.HasPrefix(w[1].Error, "Quiet hours until ")
	})
	if n := len(dave.history(home.ID)) + len(bob.history(far.ID)); n != 2 {
		t.Fatalf("%d messages, want the polls alone", n)
	}
	w := alice.waiting()[0]
	alice.must("PATCH", "/v1/later/"+w.ID, map[string]any{"body": map[string]string{"text": "good morning!"}}, nil) // it wasn't tried
	var until time.Time
	if err := a.pool.QueryRow(context.Background(), `SELECT min(next_try) FROM later WHERE state='waiting'`).Scan(&until); err != nil || time.Until(until) < 100*time.Minute || time.Until(until) > 121*time.Minute {
		t.Fatalf("next try %v (%v)", until, err)
	}
	charlie.quietNow(alice, false)
	eventually(t, "both went", func() bool { return len(dave.history(home.ID)) == 2 && len(bob.history(far.ID)) == 2 })
}

// An admin sees no time and no count of what a child does, on a shared phone
// line or in the list of accounts, nor any text anywhere.
func TestNothingOfAChildsDay(t *testing.T) {
	l := newLineEnv(t)
	l.allow(l.bob, 0)
	conv := l.open(l.bob)
	use := func(c *client, path string) (u []store.LineUsage) {
		t.Helper()
		c.must("GET", path, nil, &u)
		return
	}
	k, err := l.bob.tryCall(conv.ID)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := l.pool.Exec(context.Background(), `UPDATE calls SET answered_at=now() WHERE id=$1`, k.ID); err != nil {
		t.Fatal(err)
	}
	l.bob.hangUp(k.ID)
	line := "/v1/admin/bridges/" + l.b.bridge.ID + "/usage"
	seen := func() (at *time.Time) {
		var us []store.AdminUser
		l.alice.must("GET", "/v1/admin/users", nil, &us)
		for _, u := range us {
			if u.Addr == "bob" {
				at = u.LastSeen
			}
		}
		return
	}
	if u := use(l.alice, line); len(u) != 1 || u[0].Addr != "bob" || seen() == nil {
		t.Fatalf("a grown-up's: %+v, %v", u, seen())
	}

	l.alice.kid(l.bob, "near_adult", l.alice)
	secret := "the scarf is blue"
	l.bob.say(l.bob.direct(l.charlie).ID, secret)
	if u := use(l.alice, line); len(u) != 0 || seen() != nil {
		t.Errorf("a child's: %+v, %v", u, seen())
	}
	if u := use(l.bob, "/v1/me/lines/usage"); len(u) != 1 {
		t.Errorf("their own: %+v", u)
	}
	for _, path := range []string{"/v1/children", "/v1/approvals", "/v1/search?q=scarf&similar=true", "/v1/me/later"} {
		var r json.RawMessage
		l.alice.must("GET", path, nil, &r)
		if strings.Contains(string(r), "blue") {
			t.Errorf("%s: %s", path, r)
		}
	}
}
