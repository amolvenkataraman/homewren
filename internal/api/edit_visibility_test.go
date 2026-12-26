// SPDX-License-Identifier: AGPL-3.0-or-later

package api_test

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"homewren/internal/store"
)

type J = map[string]any

func eventsJSON(evs []store.Event) string {
	b, _ := json.Marshal(evs)
	return string(b)
}

// An edit or deletion of an old message follows the history rule of reading
// it (spec §6.4): someone who joined later, and can't see the message, gets
// neither its text nor its files through the event.
func TestEditOfOldMessageStaysHidden(t *testing.T) {
	e := newEnv(t)
	alice, bob, dave := e.user("alice"), e.user("bob"), e.user("dave")
	all, _ := e.makeBot(alice, J{"username": "abot", "display_name": "A", "reads": "all", "public": true})
	g := alice.group("G", bob)
	f := alice.upload([]byte("the plan"), "text/plain")
	var party store.Message
	alice.must("POST", "/v1/conversations/"+g.ID+"/messages", J{"txn": "f", "type": "msg.file", "files": []J{{"id": f.ID, "name": "party.txt"}}, "body": J{"text": "SURPRISE party for dave"}}, &party)
	gone := alice.say(g.ID, "never mind")
	alice.must("POST", "/v1/conversations/"+g.ID+"/members", J{"addr": "dave"}, nil)
	alice.must("POST", "/v1/conversations/"+g.ID+"/members", J{"addr": "abot"}, nil)
	seen := alice.say(g.ID, "welcome")
	w := dave.ws(dave.poll(0, 0).Next)
	defer w.close()
	edit := func(id, text string) {
		alice.must("PATCH", "/v1/messages/"+id, J{"body": J{"text": text}}, nil)
	}
	edit(party.ID, "SURPRISE party for dave, 7pm")
	alice.must("DELETE", "/v1/messages/"+gone.ID, nil, nil)
	edit(seen.ID, "welcome dave")
	for _, c := range []*client{dave, all} {
		evs := eventsJSON(c.poll(0, 0).Events)
		if strings.Contains(evs, "SURPRISE") || strings.Contains(evs, gone.ID) {
			t.Errorf("%s got a message from before they joined: %s", c.user.Addr, evs)
		}
		if !strings.Contains(evs, "welcome dave") {
			t.Errorf("%s missed the edit of a message they can see: %s", c.user.Addr, evs)
		}
	}
	for {
		fr, ok := w.try(500 * time.Millisecond)
		if !ok {
			break
		}
		if s := eventsJSON(fr.Events); strings.Contains(s, "SURPRISE") {
			t.Errorf("dave's socket got a message from before he joined: %s", s)
		}
	}
	// Bob was there: he sees it all.
	if evs := eventsJSON(bob.poll(0, 0).Events); !strings.Contains(evs, "7pm") || !strings.Contains(evs, `"msg.deleted"`) {
		t.Errorf("bob's events: %s", evs)
	}
	// With shared history dave reads old messages, so their edits reach him; a bot never does (§11.2).
	alice.must("PATCH", "/v1/conversations/"+g.ID, J{"history": "shared"}, nil)
	edit(party.ID, "SURPRISE party, 8pm")
	if evs := eventsJSON(dave.poll(0, 0).Events); !strings.Contains(evs, "8pm") {
		t.Errorf("dave misses the edit in a shared history: %s", evs)
	}
	if evs := eventsJSON(all.poll(0, 0).Events); strings.Contains(evs, "8pm") {
		t.Errorf("the bot got it: %s", evs)
	}
}

// The same between servers: a server's feed has no edits of messages from
// before its people joined (§12.5), whatever the history setting (§12.9).
func TestEditOfOldMessageStaysOnItsServer(t *testing.T) {
	a, _, alice, bob := fedPair(t)
	g := alice.group("Family")
	alice.must("PATCH", "/v1/conversations/"+g.ID, J{"federation": "on"}, nil)
	old := alice.say(g.ID, "door code 1234")
	gone := alice.say(g.ID, "oops")
	alice.must("POST", "/v1/conversations/"+g.ID+"/members", J{"addr": "bob@b.example"}, nil)
	eventually(t, "bob is in", func() bool { return listed(bob, g.ID) })
	hi := alice.say(g.ID, "hi bob")
	for _, history := range []string{"joined", "shared"} {
		alice.must("PATCH", "/v1/conversations/"+g.ID, J{"history": history}, nil)
		alice.must("PATCH", "/v1/messages/"+old.ID, J{"body": J{"text": "door code 9999 " + history}}, nil)
	}
	alice.must("DELETE", "/v1/messages/"+gone.ID, nil, nil)
	alice.must("PATCH", "/v1/messages/"+hi.ID, J{"body": J{"text": "hello bob"}}, nil)
	evs, _, err := a.st.FedEventsAfter(context.Background(), "b.example", 0, 500)
	if s := eventsJSON(evs); err != nil || strings.Contains(s, "door code") || strings.Contains(s, gone.ID) || !strings.Contains(s, "hello bob") {
		t.Errorf("feed to b.example (%v): %s", err, s)
	}
	eventually(t, "bob sees the edit of a message he has", func() bool {
		return strings.Contains(strings.Join(historyTexts(bob, g.ID), " "), "hello bob")
	})
	if h := historyTexts(bob, g.ID); len(h) != 1 {
		t.Errorf("bob's history: %v", h)
	}
}
