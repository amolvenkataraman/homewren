// SPDX-License-Identifier: AGPL-3.0-or-later

package api_test

import (
	"fmt"
	"strings"
	"sync"
	"testing"

	"homewren/internal/store"
)

// Shared lists (spec §6.5).

func (c *client) list(convID, title string, items ...string) store.Message {
	c.e.t.Helper()
	var m store.Message
	c.must("POST", "/v1/conversations/"+convID+"/messages", map[string]any{"txn": fmt.Sprintf("t%d", txnN.Add(1)), "type": "msg.list",
		"list": map[string]any{"title": title, "items": items}}, &m)
	return m
}

func (c *client) item(list, id string, change map[string]any) (store.Message, *apiErr) {
	in := map[string]any{"item": id}
	for k, v := range change {
		in[k] = v
	}
	var m store.Message
	_, err := c.call("POST", "/v1/messages/"+list+"/items", in, &m)
	return m, err
}

func (c *client) removeItems(list string, ticked bool, ids ...string) (store.Message, *apiErr) {
	var m store.Message
	_, err := c.call("POST", "/v1/messages/"+list+"/items/remove", map[string]any{"items": ids, "done": ticked}, &m)
	return m, err
}

// itemsOf is "Milk, Eggs*": the items, ticked ones starred.
func itemsOf(m store.Message) string {
	if m.List == nil {
		return "no list"
	}
	out := []string{}
	for _, it := range m.List.Items {
		if it.Done {
			it.Text += "*"
		}
		out = append(out, it.Text)
	}
	return strings.Join(out, ", ")
}

func TestLists(t *testing.T) {
	e := newEnv(t)
	alice, bob, eve := e.user("alice"), e.user("bob"), e.user("eve")
	g := alice.group("Family", bob)
	l := alice.list(g.ID, "Shopping", "Milk", " Eggs ")
	if itemsOf(l) != "Milk, Eggs" || *l.Fallback != "List: Shopping\n☐ Milk\n☐ Eggs" {
		t.Fatalf("new list: %s %q", itemsOf(l), *l.Fallback)
	}
	milk, eggs := l.List.Items[0].ID, l.List.Items[1].ID

	at := alice.seq()
	bob.item(l.ID, "b1", map[string]any{"text": "Bread"})
	m, err := bob.item(l.ID, milk, map[string]any{"done": true})
	if err != nil || itemsOf(m) != "Milk*, Eggs, Bread" || *m.Fallback != "List: Shopping\n☐ Eggs\n☐ Bread\n☑ Milk" || m.Edited {
		t.Fatalf("bob's changes: %s %+v", itemsOf(m), err)
	}
	if evs := alice.poll(at, 0).Events; len(evs) != 2 || evs[1].Type != "msg.edited" || itemsOf(msgOf(t, evs[1])) != "Milk*, Eggs, Bread" {
		t.Fatalf("alice's events: %v", types(evs))
	}
	// The same again: no event.
	at = alice.seq()
	bob.item(l.ID, "b1", map[string]any{"text": "Bread"})
	bob.item(l.ID, milk, map[string]any{"done": true})
	if alice.seq() != at {
		t.Fatal("a retry wrote an event")
	}

	// Clearing what was ticked leaves one that was unticked meanwhile.
	bob.item(l.ID, eggs, map[string]any{"done": true})
	alice.item(l.ID, milk, map[string]any{"done": false})
	if m, err := bob.removeItems(l.ID, true, milk, eggs); err != nil || itemsOf(m) != "Milk, Bread" {
		t.Fatalf("clear ticked: %s %+v", itemsOf(m), err)
	}
	// An add that arrives again after its item was removed doesn't bring it back.
	alice.removeItems(l.ID, false, "b1")
	if m, err := bob.item(l.ID, "b1", map[string]any{"text": "Bread"}); err != nil || itemsOf(m) != "Milk" {
		t.Fatalf("a late retry: %s %+v", itemsOf(m), err)
	}
	if m, err := bob.item(l.ID, milk, map[string]any{"text": "Oat milk"}); err != nil || itemsOf(m) != "Oat milk" {
		t.Fatalf("rename: %s %+v", itemsOf(m), err)
	}

	// What isn't allowed.
	for _, bad := range []map[string]any{{}, {"text": ""}, {"text": "two\nlines"}, {"text": strings.Repeat("x", 201)}} {
		if _, err := bob.item(l.ID, "c1", bad); err == nil || err.Code != "bad_request" {
			t.Fatalf("item %v: %+v", bad, err)
		}
	}
	if _, err := bob.item(l.ID, "not an id", map[string]any{"text": "x"}); err == nil || err.Code != "bad_request" {
		t.Fatalf("bad id: %+v", err)
	}
	if _, err := bob.item(l.ID, "nope", map[string]any{"done": true}); err == nil || err.Code != "not_found" {
		t.Fatalf("ticking nothing: %+v", err)
	}
	if _, err := eve.item(l.ID, "e1", map[string]any{"text": "x"}); err == nil || err.Code != "not_found" {
		t.Fatalf("a stranger: %+v", err)
	}

	// Removed items leave no text behind, and a deleted list nothing at all.
	var card string
	if err := e.pool.QueryRow(t.Context(), `SELECT card::text FROM messages WHERE id=$1`, l.ID).Scan(&card); err != nil || strings.Contains(card, "Bread") || strings.Contains(card, "Eggs") {
		t.Fatalf("removed items: %s %v", card, err)
	}
	alice.must("DELETE", "/v1/messages/"+l.ID, nil, nil)
	var left int
	if err := e.pool.QueryRow(t.Context(), `SELECT count(*) FROM messages WHERE id=$1 AND (card IS NOT NULL OR fallback IS NOT NULL)`, l.ID).Scan(&left); err != nil || left != 0 {
		t.Fatalf("left behind: %d %v", left, err)
	}
}

// Everyone adding, ticking and clearing at once: nothing anyone added is lost.
func TestListEditedAtOnce(t *testing.T) {
	e := newEnv(t)
	alice, bob, carol := e.user("alice"), e.user("bob"), e.user("carol")
	g := alice.group("Family", bob, carol)
	l := alice.list(g.ID, "Shopping", "0", "1", "2", "3", "4", "5", "6", "7", "8", "9")
	var wg sync.WaitGroup
	for _, c := range []*client{alice, bob} {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for i := range 20 {
				if _, err := c.item(l.ID, fmt.Sprintf("%s-%d", c.user.Addr, i), map[string]any{"text": fmt.Sprintf("%s %d", c.user.Addr, i)}); err != nil {
					t.Errorf("add: %+v", err)
				}
			}
		}()
	}
	wg.Add(1)
	go func() {
		defer wg.Done()
		for _, it := range l.List.Items {
			carol.item(l.ID, it.ID, map[string]any{"done": true})
			carol.removeItems(l.ID, true, it.ID)
		}
	}()
	wg.Wait()
	var m store.Message
	carol.must("GET", "/v1/messages/"+l.ID, nil, &m)
	got := map[string]bool{}
	for _, it := range m.List.Items {
		got[it.Text] = true
	}
	for _, who := range []string{"alice", "bob"} {
		for i := range 20 {
			if !got[fmt.Sprintf("%s %d", who, i)] {
				t.Errorf("%s's item %d was lost", who, i)
			}
		}
	}
	if len(m.List.Items) != 40 {
		t.Fatalf("%d items: %s", len(m.List.Items), itemsOf(m))
	}
}

func TestListsAcrossServers(t *testing.T) {
	_, _, alice, bob := fedPair(t)
	g := sharedGroup(t, alice, bob)
	see := func(c *client, id, want string) {
		t.Helper()
		eventually(t, want, func() bool {
			var m store.Message
			_, err := c.call("GET", "/v1/messages/"+id, nil, &m)
			return err == nil && itemsOf(m) == want
		})
	}
	l := alice.list(g.ID, "Party", "Cake")
	see(bob, l.ID, "Cake")
	if m, err := bob.item(l.ID, "b1", map[string]any{"text": "Candles"}); err != nil || itemsOf(m) != "Cake, Candles" {
		t.Fatalf("bob adds: %s %+v", itemsOf(m), err)
	}
	see(alice, l.ID, "Cake, Candles")
	alice.item(l.ID, "b1", map[string]any{"done": true})
	see(bob, l.ID, "Cake, Candles*")
	if m, err := bob.removeItems(l.ID, true, "b1"); err != nil || itemsOf(m) != "Cake" {
		t.Fatalf("bob clears: %s %+v", itemsOf(m), err)
	}
	see(alice, l.ID, "Cake")
	alice.must("DELETE", "/v1/messages/"+l.ID, nil, nil)
	for _, e := range []*env{alice.e, bob.e} {
		eventually(t, "the list is gone from "+e.srv.URL, func() bool {
			var left int
			e.pool.QueryRow(t.Context(), `SELECT count(*) FROM messages WHERE id=$1 AND card IS NOT NULL`, l.ID).Scan(&left)
			return left == 0
		})
	}
}
