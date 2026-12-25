// SPDX-License-Identifier: AGPL-3.0-or-later

package api_test

import (
	"context"
	"strings"
	"testing"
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
