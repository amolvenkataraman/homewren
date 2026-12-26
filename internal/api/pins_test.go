// SPDX-License-Identifier: AGPL-3.0-or-later

package api_test

import (
	"fmt"
	"slices"
	"strings"
	"sync"
	"testing"

	"homewren/internal/store"
)

// Pinned messages (spec §6.14).

func (c *client) pin(method, id string) *apiErr {
	_, err := c.call(method, "/v1/messages/"+id+"/pin", nil, nil)
	return err
}

func (c *client) pinned(convID string) (texts []string) {
	c.e.t.Helper()
	var r struct{ Messages []store.Message }
	c.must("GET", "/v1/conversations/"+convID+"/pins", nil, &r)
	for _, m := range r.Messages {
		texts = append(texts, m.Body.Text)
	}
	return texts
}

func (c *client) pinIDs(convID string) []string {
	conv, _ := convOn(c, convID)
	return conv.Pins
}

func TestPins(t *testing.T) {
	e := newEnv(t)
	alice, bob, eve := e.user("alice"), e.user("bob"), e.user("eve")
	g := alice.group("Family", bob)
	if !slices.Contains(g.Features, "pins") {
		t.Fatalf("features: %v", g.Features)
	}
	wifi, school := bob.say(g.ID, "Wi-Fi: mango"), alice.say(g.ID, "PE on Tuesday")
	at := alice.seq()
	if err := bob.pin("PUT", wifi.ID); err != nil {
		t.Fatal(err)
	}
	if evs := alice.poll(at, 0).Events; len(evs) != 1 || evs[0].Type != "conv.updated" || !strings.Contains(string(evs[0].Data), `"pins": ["`+wifi.ID) && !strings.Contains(string(evs[0].Data), `"pins":["`+wifi.ID) {
		t.Fatalf("events: %v %s", types(evs), evs[0].Data)
	}
	at = alice.seq()
	if err := alice.pin("PUT", wifi.ID); err != nil || alice.seq() != at {
		t.Fatalf("pinned again: %+v", err)
	}
	alice.pin("PUT", school.ID)
	if got := bob.pinned(g.ID); !slices.Equal(got, []string{"PE on Tuesday", "Wi-Fi: mango"}) {
		t.Fatalf("pinned: %v", got)
	}
	if got := bob.pinIDs(g.ID); !slices.Equal(got, []string{school.ID, wifi.ID}) {
		t.Fatalf("pins of the conversation: %v", got)
	}
	if err := eve.pin("PUT", wifi.ID); err == nil || err.Code != "not_found" {
		t.Fatalf("a stranger pinned: %+v", err)
	}
	if _, err := eve.call("GET", "/v1/conversations/"+g.ID+"/pins", nil, nil); err == nil || err.Code != "not_found" {
		t.Fatalf("a stranger reads pins: %+v", err)
	}

	// Someone who joins later doesn't read what was pinned before them.
	carol := e.user("carol")
	alice.must("POST", "/v1/conversations/"+g.ID+"/members", map[string]string{"addr": "carol"}, nil)
	if got := carol.pinned(g.ID); len(got) != 0 {
		t.Fatalf("carol reads %v", got)
	}
	if err := carol.pin("DELETE", wifi.ID); err == nil || err.Code != "not_found" {
		t.Fatalf("carol unpins what she can't see: %+v", err)
	}

	// Unpinned by hand, and by deleting the message.
	bob.pin("DELETE", school.ID)
	bob.must("DELETE", "/v1/messages/"+wifi.ID, nil, nil)
	if got := bob.pinned(g.ID); len(got) != 0 || len(bob.pinIDs(g.ID)) != 0 {
		t.Fatalf("still pinned: %v", got)
	}
	if err := bob.pin("PUT", wifi.ID); err == nil || err.Code != "bad_request" {
		t.Fatalf("pinned a deleted message: %+v", err)
	}

	for i := range 20 {
		bob.pin("PUT", bob.say(g.ID, fmt.Sprint(i)).ID)
	}
	if err := bob.pin("PUT", bob.say(g.ID, "one too many").ID); err == nil || err.Code != "bad_request" {
		t.Fatalf("21 pins: %+v", err)
	}
}

// A message pinned at the moment it is deleted doesn't stay pinned.
func TestPinWhileDeleting(t *testing.T) {
	e := newEnv(t)
	alice, bob := e.user("alice"), e.user("bob")
	g := alice.group("Family", bob)
	for range 20 {
		m := alice.say(g.ID, "x")
		var wg sync.WaitGroup
		wg.Add(2)
		go func() { defer wg.Done(); bob.pin("PUT", m.ID) }()
		go func() { defer wg.Done(); alice.call("DELETE", "/v1/messages/"+m.ID, nil, nil) }()
		wg.Wait()
	}
	var n int
	if err := e.pool.QueryRow(t.Context(), `SELECT count(*) FROM pins`).Scan(&n); err != nil || n != 0 {
		t.Fatalf("%d pins of deleted messages: %v", n, err)
	}
}

func TestPinsAcrossServers(t *testing.T) {
	_, _, alice, bob := fedPair(t)
	g := sharedGroup(t, alice, bob)
	see := func(c *client, want ...string) {
		t.Helper()
		eventually(t, fmt.Sprint(want), func() bool { return slices.Equal(c.pinned(g.ID), want) })
	}
	one, two := alice.say(g.ID, "one"), bob.say(g.ID, "two")
	alice.pin("PUT", one.ID)
	see(bob, "one")
	if err := bob.pin("PUT", two.ID); err != nil {
		t.Fatalf("bob pins: %+v", err)
	}
	see(alice, "two", "one")
	see(bob, "two", "one")
	if got := bob.pinIDs(g.ID); !slices.Equal(got, []string{two.ID, one.ID}) {
		t.Fatalf("bob's order: %v", got)
	}
	bob.pin("DELETE", one.ID)
	see(alice, "two")
	bob.must("DELETE", "/v1/messages/"+two.ID, nil, nil)
	see(alice)
	see(bob)
}
