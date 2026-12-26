// SPDX-License-Identifier: AGPL-3.0-or-later

package api_test

import (
	"context"
	"fmt"
	"net/url"
	"strings"
	"sync"
	"testing"
	"time"

	"homewren/internal/store"
)

// A held or declined person is no member for anything but their request
// (spec §6.10): their read marker isn't stored, and nobody hears of it.
func TestHeldPersonHasNoReadMarker(t *testing.T) {
	a, _, d, root := reachTrio(t)
	alice, dave := a.user("alice"), d.user("dave")
	g := root.group("Club")
	root.must("PATCH", "/v1/conversations/"+g.ID, J{"federation": "on", "federation_peers": "any"}, nil)
	root.must("POST", "/v1/conversations/"+g.ID+"/members", J{"addr": "dave@d.example"}, nil)
	eventually(t, "dave in", func() bool { return listed(dave, g.ID) || len(requestsOf(dave)) == 1 })
	if len(requestsOf(dave)) == 1 {
		dave.must("POST", "/v1/requests/"+g.ID+"/accept", nil, nil)
	}
	dave.must("POST", "/v1/conversations/"+g.ID+"/members", J{"addr": "alice@a.example"}, nil)
	eventually(t, "request", func() bool { return len(requestsOf(alice)) == 1 })
	root.say(g.ID, "one")
	mark := root.poll(0, 0).Next
	read := func(what string, n int) {
		if st, err := alice.call("POST", "/v1/conversations/"+g.ID+"/read", J{"n": n}, nil); err == nil || err.Code != "not_found" {
			t.Errorf("%s alice marks as read: %d %+v, want not_found", what, st, err)
		}
	}
	read("held", 1)
	root.say(g.ID, "two")
	alice.must("POST", "/v1/requests/"+g.ID+"/decline", nil, nil)
	read("declined", 2)
	if evs := eventsJSON(root.poll(mark, 0).Events); strings.Contains(evs, "alice") {
		t.Errorf("root hears of alice: %s", evs)
	}
	fe, _, _ := a.st.FedEventsAfter(context.Background(), "d.example", mark, 500)
	if s := eventsJSON(fe); strings.Contains(s, "alice") {
		t.Errorf("d.example hears of alice: %s", s)
	}
}

// What someone writes while being removed counts only if it came first.
func TestNoWritesAfterRemoval(t *testing.T) {
	e := newEnv(t)
	alice, bob := e.user("alice"), e.user("bob")
	ctx := context.Background()
	for _, what := range []string{"send", "edit", "react", "delete"} {
		g := alice.group("G", bob)
		m := bob.say(g.ID, "bob's own")
		// Hold the conversation, so the removal is certain to be first in line.
		tx, err := e.pool.Begin(ctx)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := tx.Exec(ctx, `SELECT 1 FROM conversations WHERE id=$1 FOR NO KEY UPDATE`, g.ID); err != nil {
			t.Fatal(err)
		}
		var wg sync.WaitGroup
		wg.Add(2)
		go func() {
			defer wg.Done()
			alice.must("DELETE", "/v1/conversations/"+g.ID+"/members/bob", nil, nil)
		}()
		time.Sleep(200 * time.Millisecond)
		go func() {
			defer wg.Done()
			var err *apiErr
			switch what {
			case "send":
				_, err = bob.call("POST", "/v1/conversations/"+g.ID+"/messages", J{"txn": "late", "type": "msg.text", "body": J{"text": "late"}}, nil)
			case "edit":
				_, err = bob.call("PATCH", "/v1/messages/"+m.ID, J{"body": J{"text": "late"}}, nil)
			case "react":
				_, err = bob.call("PUT", "/v1/messages/"+m.ID+"/reactions/"+url.PathEscape("👍"), nil, nil)
			case "delete":
				_, err = bob.call("DELETE", "/v1/messages/"+m.ID, nil, nil)
			}
			if err == nil || err.Code != "not_found" {
				t.Errorf("%s while being removed: %+v, want not_found", what, err)
			}
		}()
		time.Sleep(200 * time.Millisecond)
		tx.Commit(ctx)
		wg.Wait()
		var after int
		if err := e.pool.QueryRow(ctx, `SELECT count(*) FROM events WHERE conv_id=$1 AND seq > (SELECT left_seq FROM members WHERE conv_id=$1 AND user_id=$2)`, g.ID, bob.user.ID).Scan(&after); err != nil || after != 0 {
			t.Errorf("%s: %d events after bob's removal (%v)", what, after, err)
		}
	}
}

// One person puts at most 20 different reactions on a message (spec §7).
func TestReactionLimit(t *testing.T) {
	e := newEnv(t)
	alice, bob := e.user("alice"), e.user("bob")
	c := alice.direct(bob)
	m := alice.say(c.ID, "hi")
	path := func(i int) string {
		return "/v1/messages/" + m.ID + "/reactions/" + url.PathEscape(string(rune(0x1F600+i)))
	}
	for i := 0; i < store.MaxReactions; i++ {
		bob.must("PUT", path(i), nil, nil)
	}
	if st, err := bob.call("PUT", path(store.MaxReactions), nil, nil); err == nil || err.Code != "bad_request" {
		t.Fatalf("one more: %d %+v", st, err)
	}
	bob.must("PUT", path(0), nil, nil) // one they already have
	alice.must("PUT", path(40), nil, nil)
	bob.must("DELETE", path(0), nil, nil)
	bob.must("PUT", path(40), nil, nil)
}

// reply_to of a message that isn't stored is checked like any other (§6.5).
func TestEphemeralReplyIsChecked(t *testing.T) {
	e := newEnv(t)
	alice, bob, carol := e.user("alice"), e.user("bob"), e.user("carol")
	c, other := alice.direct(bob), bob.direct(carol)
	mine, theirs := alice.say(c.ID, "here"), bob.say(other.ID, "elsewhere")
	send := func(txn, to string) *apiErr {
		_, err := alice.call("POST", "/v1/conversations/"+c.ID+"/messages",
			J{"txn": txn, "type": "msg.text", "persist": false, "body": J{"text": "x"}, "reply_to": to}, nil)
		return err
	}
	for i, id := range []string{theirs.ID, "m_00000000000000000000000000000000"} {
		if err := send(fmt.Sprint("bad", i), id); err == nil || err.Code != "bad_request" {
			t.Errorf("reply to %s: %+v, want bad_request", id, err)
		}
	}
	if err := send("good", mine.ID); err != nil {
		t.Errorf("a proper reply: %+v", err)
	}
}
