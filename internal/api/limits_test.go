// SPDX-License-Identifier: AGPL-3.0-or-later

package api_test

// What an admin may take away from any account (spec §6.15): acceptance
// items LI* in docs/02-PROTOTYPE-TODAY.md. XMPP's are in
// internal/xmpp/limits_test.go.

import (
	"context"
	"fmt"
	"slices"
	"testing"
	"time"

	"homewren/internal/store"
)

func (admin *client) limit(c *client, limits map[string]any) store.AdminUser {
	admin.e.t.Helper()
	var out store.AdminUser
	admin.must("PATCH", "/v1/admin/users/"+c.user.Addr, map[string]any{"limits": limits}, &out)
	return out
}

func (c *client) trySay(conv, text string) *apiErr {
	c.e.t.Helper()
	_, err := c.call("POST", "/v1/conversations/"+conv+"/messages", map[string]any{"txn": text, "type": "msg.text", "body": map[string]string{"text": text}}, nil)
	return err
}

func (c *client) tryFile(conv, id string) *apiErr {
	c.e.t.Helper()
	_, err := c.call("POST", "/v1/conversations/"+conv+"/messages", map[string]any{"txn": fmt.Sprint("f", dbSeq.Add(1)), "type": "msg.file", "files": []map[string]string{{"id": id, "name": "a.png"}}}, nil)
	return err
}

// farGroup is a group of someone on another server with one of ours in it.
func farGroup(t *testing.T, by, c *client) store.Conversation {
	t.Helper()
	g := by.group("Band")
	by.must("PATCH", "/v1/conversations/"+g.ID, map[string]any{"federation": "on"}, nil)
	by.must("POST", "/v1/conversations/"+g.ID+"/members", map[string]any{"addr": c.user.Addr + "@a.example"}, nil)
	eventually(t, "the group from afar", func() bool { _, ok := convOn(c, g.ID); return ok })
	return g
}

func run(t *testing.T, f *fedServer, sql string, args ...any) {
	t.Helper()
	if _, err := f.st.Pool.Exec(context.Background(), sql, args...); err != nil {
		t.Fatal(err)
	}
}

// LI1: the reach "servers" is other servers without bridges.
func TestLI1ReachServers(t *testing.T) {
	a, b, d, root := reachTrio(t)
	alice := a.user("alice")
	b.user("bob")
	d.user("dave")
	setReach(t, root, "alice", "servers")
	for _, x := range []string{"bob@b.example", "dave@d.example"} {
		if _, err := directTo(alice, x); err != nil {
			t.Errorf("%s: %+v", x, err)
		}
	}
	_, err := alice.call("POST", "/v1/me/bridges", map[string]any{"net": "irc", "name": "IRC", "federated": true}, nil)
	errCode(t, err, store.CodeReachDenied)
	var rules store.ContactRules
	alice.must("GET", "/v1/me/contact-rules", nil, &rules)
	for _, n := range rules.Networks {
		if !n.Reachable {
			t.Errorf("%s isn't reachable", n.Network)
		}
	}
	if left := setReach(t, root, "alice", "verified").Left; len(left) != 1 {
		t.Errorf("left %+v, want the open-tier chat", left)
	}
}

// LI2: how many new people elsewhere an account may write to in a day.
func TestLI2NewPeople(t *testing.T) {
	a, b, _, root := reachTrio(t)
	alice, charlie := a.user("alice"), a.user("charlie")
	bob := b.user("bob")
	for _, n := range []string{"b1", "b2", "b3"} {
		b.user(n)
	}
	setLim := func(n any) { t.Helper(); root.limit(alice, map[string]any{"new_per_day": n}) }

	setLim(0) // may answer, not begin
	_, err := directTo(alice, "b1@b.example")
	errCode(t, err, store.CodeLimited)
	theirs, err := directTo(bob, "alice@a.example")
	if err != nil {
		t.Fatal(err)
	}
	bob.say(theirs.ID, "hello")
	eventually(t, "bob's hello", func() bool { return listed(alice, theirs.ID) })
	if err := alice.trySay(theirs.ID, "an answer"); err != nil {
		t.Errorf("an answer: %+v", err)
	}
	if _, err := directTo(alice, "charlie"); err != nil {
		t.Errorf("at home: %+v", err)
	}
	far := farGroup(t, bob, alice) // hosted elsewhere: this server decides before it asks
	_, err = alice.call("POST", "/v1/conversations/"+far.ID+"/members", map[string]any{"addr": "b1@b.example"}, nil)
	errCode(t, err, store.CodeLimited)

	setLim(2)
	for _, n := range []string{"b1", "b2", "b1"} { // the same person counts once
		if _, err := directTo(alice, n+"@b.example"); err != nil {
			t.Fatalf("%s: %+v", n, err)
		}
	}
	_, err = directTo(alice, "b3@b.example")
	errCode(t, err, store.CodeLimited)
	g := alice.group("Friends", charlie)
	alice.must("PATCH", "/v1/conversations/"+g.ID, map[string]any{"federation": "on"}, nil)
	_, err = alice.call("POST", "/v1/conversations/"+g.ID+"/members", map[string]any{"addr": "b3@b.example"}, nil)
	errCode(t, err, store.CodeLimited)
	alice.must("POST", "/v1/conversations/"+g.ID+"/members", map[string]any{"addr": "b2@b.example"}, nil)
	charlie.must("POST", "/v1/conversations/"+g.ID+"/members", map[string]any{"addr": "b3@b.example"}, nil) // not theirs to answer for

	run(t, a, `UPDATE outside_firsts SET at = at - interval '1 day'`)
	if _, err := directTo(alice, "b3@b.example"); err != nil {
		t.Errorf("the next day: %+v", err)
	}
	if out := root.limit(alice, map[string]any{}); out.Limits != (store.Limits{}) {
		t.Errorf("limits left: %+v", out.Limits)
	}
}

// LI3: how many messages an hour leave this server for an account, wherever
// the chat lives, its bots' included.
func TestLI3MessagesPerHour(t *testing.T) {
	a, b, _, root := reachTrio(t)
	alice, charlie, bob := a.user("alice"), a.user("charlie"), b.user("bob")
	home, near := alice.direct(charlie), farGroup(t, bob, alice)
	hosted, err := directTo(alice, "bob@b.example")
	if err != nil {
		t.Fatal(err)
	}
	root.limit(alice, map[string]any{"per_hour": 3})
	for i, conv := range []string{hosted.ID, near.ID, hosted.ID} {
		if err := alice.trySay(conv, "m"+string(rune('1'+i))); err != nil {
			t.Fatalf("message %d: %+v", i, err)
		}
	}
	for _, conv := range []string{hosted.ID, near.ID} {
		errCode(t, alice.trySay(conv, "one too many"), "rate_limited")
		_, err := alice.call("POST", "/v1/conversations/"+conv+"/messages", map[string]any{"txn": "e" + conv, "type": "msg.text", "body": map[string]string{"text": "x"}, "persist": false}, nil)
		errCode(t, err, "rate_limited")
	}
	if err := alice.trySay(hosted.ID, "m1"); err != nil { // a retry isn't another message
		t.Errorf("a retry: %+v", err)
	}
	if err := alice.trySay(home.ID, "at home there is no limit"); err != nil {
		t.Errorf("at home: %+v", err)
	}
	bob.say(near.ID, "others may")
	root.limit(alice, map[string]any{"per_hour": 0})
	errCode(t, alice.trySay(hosted.ID, "nothing"), store.CodeLimited)
	root.limit(alice, map[string]any{})
	if err := alice.trySay(hosted.ID, "free again"); err != nil {
		t.Errorf("without the limit: %+v", err)
	}
	if n := len(alice.history(hosted.ID)); n != 3 {
		t.Errorf("%d messages were sent, want 3", n)
	}
}

func (c *client) fileIn(t *testing.T, conv, id string) store.FileRef {
	t.Helper()
	for _, m := range c.history(conv) {
		for _, f := range m.Files {
			if f.ID == id {
				return f
			}
		}
	}
	t.Fatalf("%s has no file %s", conv, id)
	return store.FileRef{}
}

// LI4: attachments, both ways, for an account an admin limited and for a child.
func TestLI4Attachments(t *testing.T) {
	a, b, _, root := reachTrio(t)
	alice, charlie, bob := a.user("alice"), a.user("charlie"), b.user("bob")
	home := alice.direct(charlie)
	out, err := directTo(alice, "bob@b.example")
	if err != nil {
		t.Fatal(err)
	}
	mine, theirs, near := alice.upload(pngBytes(t, 8, 8), "image/png").ID, bob.upload(pngBytes(t, 9, 9), "image/png").ID, charlie.upload(pngBytes(t, 10, 10), "image/png").ID
	if err := bob.tryFile(out.ID, theirs); err != nil {
		t.Fatal(err)
	}
	if err := charlie.tryFile(home.ID, near); err != nil {
		t.Fatal(err)
	}
	eventually(t, "bob's picture", func() bool { return len(alice.history(out.ID)) == 1 })
	opens := func(id string) bool {
		res, _ := a.raw("GET", "/v1/media/"+id, alice.token, nil, "")
		return res.StatusCode == 200
	}
	eventually(t, "bob's picture's bytes", func() bool { return opens(theirs) })
	look := func(conv, id string, want bool) {
		t.Helper()
		f := alice.fileIn(t, conv, id)
		if (f.URL != "") != want || f.Blocked == want || opens(id) != want {
			t.Errorf("file from %s: %+v, opens %v, want %v", conv, f, opens(id), want)
		}
	}
	steps := []struct {
		rule            string
		sendOut, sendIn bool
	}{{"home", false, true}, {"off", false, false}, {"everyone", true, true}}
	try := func(code string, set func(rule string)) {
		t.Helper()
		for _, x := range steps {
			set(x.rule)
			for conv, may := range map[string]bool{out.ID: x.sendOut, home.ID: x.sendIn} {
				err := alice.tryFile(conv, mine)
				if may && err != nil {
					t.Errorf("%s: %+v", x.rule, err)
				} else if !may {
					errCode(t, err, code)
				}
			}
			look(out.ID, theirs, x.sendOut)
			look(home.ID, near, x.sendIn)
			if !x.sendOut { // nor passed on, or kept for later
				_, err := alice.call("POST", "/v1/conversations/"+home.ID+"/messages", map[string]any{"txn": "fwd" + x.rule + code, "type": "msg.file", "files": []map[string]string{{"id": theirs}}}, nil)
				if err == nil {
					t.Errorf("%s: a blocked picture was passed on", x.rule)
				}
				_, err = alice.call("POST", "/v1/conversations/"+out.ID+"/later", map[string]any{"txn": "l" + x.rule + code, "type": "msg.file", "files": []map[string]string{{"id": mine}}, "at": time.Now().Add(time.Hour)}, nil)
				errCode(t, err, code)
			}
		}
	}
	try(store.CodeLimited, func(rule string) { root.limit(alice, map[string]any{"files": rule}) })
	run(t, a, `DELETE FROM message_files WHERE file_id=$1`, mine)

	root.kid(alice, "approved", charlie)
	if err := charlie.person(alice, map[string]any{"addr": "bob@b.example", "state": "approved"}); err != nil {
		t.Fatal(err)
	}
	// A guardian's are always fine.
	steps[1].sendIn = true
	try(store.CodeFiles, func(rule string) {
		if rule == "home" {
			rule = "close"
		}
		if c := charlie.patchKid(alice, map[string]any{"files": rule}); c.Rules.Files != rule {
			t.Fatalf("rules %+v", c.Rules)
		}
	})
	charlie.patchKid(alice, map[string]any{"files": "close"})
	if err := charlie.person(alice, map[string]any{"addr": "bob@b.example", "state": "approved", "always": true}); err != nil {
		t.Fatal(err)
	}
	look(out.ID, theirs, true)
}

// LI5: calls, for any account.
func TestLI5Calls(t *testing.T) {
	a, _, alice, bob := callPair(t)
	root, charlie := a.login("root", "root-2"), a.user("charlie")
	home := alice.direct(charlie)
	out, err := directTo(alice, "bob@b.example")
	if err != nil {
		t.Fatal(err)
	}
	callsOffered(t, out.ID, alice, bob)
	try := func(by *client, conv string, may bool) {
		t.Helper()
		k, err := by.tryCall(conv)
		if err == nil {
			by.hangUp(k.ID)
		}
		if (err == nil) != may {
			t.Errorf("%s calling in %s: %+v, want %v", by.user.Addr, conv, err, may)
		}
	}
	root.limit(alice, map[string]any{"calls": "home"})
	try(alice, home.ID, true)
	try(charlie, home.ID, true)
	try(alice, out.ID, false)
	try(bob, out.ID, false)
	root.limit(alice, map[string]any{"calls": "off"})
	try(alice, home.ID, false)
	try(charlie, home.ID, false)
	try(charlie, charlie.group("Three", alice, root).ID, true) // the others' call: alice isn't rung
	if types := eventTypes(alice, 0); slices.Contains(types[len(types)-1:], "call.started") {
		t.Errorf("it rang alice: %v", types)
	}
	root.limit(alice, map[string]any{})
	try(alice, out.ID, true)
}

// LI6: bots and bridges of their own, what is new accounts' default, and who
// may say so.
func TestLI6LinksAndDefaults(t *testing.T) {
	e := newEnv(t)
	root, alice, bob := e.user("root"), e.user("alice"), e.user("bob")
	bot, _ := e.makeBot(alice, map[string]any{"username": "helper", "display_name": "Helper", "reads": "all"})
	br := e.myBridge(alice, map[string]any{"net": "irc", "name": "IRC", "federated": true})
	root.limit(alice, map[string]any{"links": "off"})
	if st, err := bot.call("GET", "/v1/me", nil, nil); err == nil {
		t.Errorf("the bot still works: %d", st)
	}
	if _, err := br.call("GET", "/v1/events?after=0", "", nil, nil); err == nil {
		t.Error("the bridge still works")
	}
	for path, body := range map[string]map[string]any{"/v1/bots": {"username": "other", "display_name": "Other", "reads": "mentions"},
		"/v1/me/bridges": {"net": "sms", "name": "SMS", "federated": true}} {
		_, err := alice.call("POST", path, body, nil)
		errCode(t, err, store.CodeLimited)
	}
	root.limit(alice, map[string]any{"links": "on"})
	bot.must("GET", "/v1/me", nil, nil)

	for _, bad := range []map[string]any{{"calls": "sometimes"}, {"links": "home"}, {"per_hour": -1}} {
		_, err := root.call("PATCH", "/v1/admin/users/bob", map[string]any{"limits": bad}, nil)
		errCode(t, err, "bad_request")
	}
	if _, err := bob.call("PATCH", "/v1/admin/users/bob", map[string]any{"limits": map[string]any{}}, nil); err == nil {
		t.Error("anyone can lift limits")
	}

	friend := map[string]any{"reach": "local", "limits": map[string]any{"links": "off", "per_hour": 30}}
	root.must("PATCH", "/v1/admin/settings", map[string]any{"new_accounts": friend}, nil)
	made := func(name string, more map[string]any) (u store.AdminUser) {
		t.Helper()
		body := map[string]any{"username": name, "password": "password-" + name}
		for k, v := range more {
			body[k] = v
		}
		root.must("POST", "/v1/admin/users", body, &u)
		return
	}
	if u := made("dave", nil); u.Reach != "local" || u.Limits.Links != "off" || *u.Limits.PerHour != 30 {
		t.Errorf("a new account: %+v", u)
	}
	if u := made("erin", map[string]any{"reach": "open", "limits": map[string]any{}}); u.Reach != "open" || u.Limits != (store.Limits{}) {
		t.Errorf("a family member: %+v", u)
	}
	if u := made("frank", map[string]any{"admin": true}); u.Reach != "open" || u.Limits != (store.Limits{}) {
		t.Errorf("an admin: %+v", u)
	}
	e.register("grace")
	var me store.Me
	e.loginWith("grace", "password-grace").must("GET", "/v1/me", nil, &me)
	if me.Reach != "local" || me.Limits == nil || *me.Limits.PerHour != 30 {
		t.Errorf("someone who signed up: %+v", me)
	}
}
