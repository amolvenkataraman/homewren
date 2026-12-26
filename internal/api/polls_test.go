// SPDX-License-Identifier: AGPL-3.0-or-later

package api_test

import (
	"fmt"
	"strings"
	"sync"
	"testing"

	"homewren/internal/store"
)

// Polls (spec §6.5).

func (c *client) ask(convID, question string, multiple bool, options ...string) store.Message {
	c.e.t.Helper()
	var m store.Message
	c.must("POST", "/v1/conversations/"+convID+"/messages", map[string]any{"txn": fmt.Sprintf("t%d", txnN.Add(1)), "type": "msg.poll",
		"poll": map[string]any{"question": question, "options": options, "multiple": multiple}}, &m)
	return m
}

func (c *client) vote(id string, options ...int) (store.Message, *apiErr) {
	c.e.t.Helper()
	if options == nil {
		options = []int{}
	}
	var m store.Message
	_, err := c.call("POST", "/v1/messages/"+id+"/vote", map[string]any{"options": options}, &m)
	return m, err
}

// votesOf is "Dosa=alice,bob Pizza=" for a poll.
func votesOf(m store.Message) string {
	if m.Poll == nil {
		return "no poll"
	}
	var out []string
	for _, o := range m.Poll.Options {
		out = append(out, o.Text+"="+strings.Join(o.Votes, ","))
	}
	return strings.Join(out, " ")
}

func TestPolls(t *testing.T) {
	e := newEnv(t)
	alice, bob, carol, eve := e.user("alice"), e.user("bob"), e.user("carol"), e.user("eve")
	g := alice.group("Family", bob, carol)
	if !strings.Contains(strings.Join(g.Features, " "), "polls") {
		t.Fatalf("features: %v", g.Features)
	}
	p := bob.ask(g.ID, " Dinner on Saturday? ", false, "Dosa", "Pizza")
	if p.Type != "msg.poll" || p.Poll == nil || p.Poll.Question != "Dinner on Saturday?" || votesOf(p) != "Dosa= Pizza=" ||
		p.Fallback == nil || *p.Fallback != "Poll: Dinner on Saturday?\n• Dosa\n• Pizza" {
		t.Fatalf("new poll: %+v %v", p, p.Poll)
	}

	at := carol.seq()
	if m, err := alice.vote(p.ID, 0); err != nil || votesOf(m) != "Dosa=alice Pizza=" || m.Edited {
		t.Fatalf("vote: %+v %+v", m, err)
	}
	evs := carol.poll(at, 0).Events
	if len(evs) != 1 || evs[0].Type != "msg.edited" || votesOf(msgOf(t, evs[0])) != "Dosa=alice Pizza=" {
		t.Fatalf("carol's events: %v", types(evs))
	}
	// Changing one's mind, and the same again (a retry): no event.
	bob.vote(p.ID, 0)
	if m, _ := bob.vote(p.ID, 1); votesOf(m) != "Dosa=alice Pizza=bob" || *m.Fallback != "Poll: Dinner on Saturday?\n• Dosa (1)\n• Pizza (1)" {
		t.Fatalf("changed vote: %s %q", votesOf(m), *m.Fallback)
	}
	at = alice.seq()
	if _, err := bob.vote(p.ID, 1); err != nil || alice.seq() != at {
		t.Fatalf("the same vote again: %+v, seq %d to %d", err, at, alice.seq())
	}
	if m, _ := bob.vote(p.ID); votesOf(m) != "Dosa=alice Pizza=" {
		t.Fatalf("taken back: %s", votesOf(m))
	}

	// What isn't allowed.
	for _, o := range [][]int{{0, 1}, {2}, {-1}} {
		if _, err := alice.vote(p.ID, o...); err == nil || err.Code != "bad_request" {
			t.Fatalf("vote %v: %+v", o, err)
		}
	}
	if _, err := eve.vote(p.ID, 0); err == nil || err.Code != "not_found" {
		t.Fatalf("a stranger's vote: %+v", err)
	}
	if _, err := bob.vote(bob.say(g.ID, "hi").ID, 0); err == nil || err.Code != "bad_request" {
		t.Fatalf("a vote on a text: %+v", err)
	}
	if _, err := bob.call("PATCH", "/v1/messages/"+p.ID, map[string]any{"body": map[string]string{"text": "x"}}, nil); err == nil || err.Code != "bad_request" {
		t.Fatalf("editing a poll: %+v", err)
	}
	for _, bad := range []any{nil, map[string]any{"question": "?", "options": []string{"one"}}, map[string]any{"question": "", "options": []string{"a", "b"}},
		map[string]any{"question": "?", "options": []string{"a", "A "}}, map[string]any{"question": "?", "options": []string{"a", strings.Repeat("b", 101)}}} {
		if _, err := bob.call("POST", "/v1/conversations/"+g.ID+"/messages", map[string]any{"txn": "bad", "type": "msg.poll", "fallback": "x", "poll": bad}, nil); err == nil || err.Code != "bad_request" {
			t.Fatalf("poll %v: %+v", bad, err)
		}
	}

	// Closing: who asked, or an owner. The result stays.
	if _, err := carol.call("POST", "/v1/messages/"+p.ID+"/close", map[string]any{}, nil); err == nil || err.Code != "forbidden" {
		t.Fatalf("carol closed bob's poll: %+v", err)
	}
	var m store.Message
	alice.must("POST", "/v1/messages/"+p.ID+"/close", map[string]any{}, &m)
	if !m.Poll.Closed || votesOf(m) != "Dosa=alice Pizza=" || !strings.HasPrefix(*m.Fallback, "Poll: Dinner on Saturday? (closed)") {
		t.Fatalf("closed: %+v", m.Poll)
	}
	bob.must("POST", "/v1/messages/"+p.ID+"/close", map[string]any{}, nil) // again: fine
	if _, err := carol.vote(p.ID, 0); err == nil || err.Code != "forbidden" {
		t.Fatalf("vote after closing: %+v", err)
	}
	if got := carol.search("dosa"); len(got) != 1 || got[0].ID != p.ID {
		t.Fatalf("search: %d", len(got))
	}
}

// Everyone voting at the same moment: no vote is lost.
func TestPollVotesAtOnce(t *testing.T) {
	e := newEnv(t)
	owner := e.user("owner")
	var all []*client
	for i := range 8 {
		all = append(all, e.user(fmt.Sprintf("p%d", i)))
	}
	g := owner.group("Big", all...)
	p := owner.ask(g.ID, "Which days?", true, "Sat", "Sun", "Mon")
	var wg sync.WaitGroup
	for _, c := range all {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if _, err := c.vote(p.ID, 0, 2); err != nil {
				t.Errorf("vote: %+v", err)
			}
		}()
	}
	wg.Wait()
	var m store.Message
	owner.must("GET", "/v1/messages/"+p.ID, nil, &m)
	if len(m.Poll.Options[0].Votes) != 8 || len(m.Poll.Options[1].Votes) != 0 || len(m.Poll.Options[2].Votes) != 8 {
		t.Fatalf("votes: %s", votesOf(m))
	}
}

// Deleted means gone: the question, the options and the votes.
func TestPollDeleted(t *testing.T) {
	e := newEnv(t)
	alice, bob := e.user("alice"), e.user("bob")
	g := alice.group("Family", bob)
	p := bob.ask(g.ID, "Secret question?", false, "Yes", "No")
	alice.vote(p.ID, 0)
	bob.must("DELETE", "/v1/messages/"+p.ID, nil, nil)
	if _, err := alice.vote(p.ID, 1); err == nil || err.Code != "bad_request" {
		t.Fatalf("vote on a deleted poll: %+v", err)
	}
	var left int
	if err := e.pool.QueryRow(t.Context(), `SELECT (SELECT count(*) FROM messages m WHERE m.id=$1 AND (m.card IS NOT NULL OR m.fallback IS NOT NULL))
		+ (SELECT count(*) FROM events v WHERE v.data::text LIKE '%Secret%')`, p.ID).Scan(&left); err != nil || left != 0 {
		t.Fatalf("left behind: %d %v", left, err)
	}
	for _, ev := range alice.poll(0, 0).Events {
		if strings.Contains(string(ev.Data), "Secret") {
			t.Fatalf("still served: %s", ev.Data)
		}
	}
}

// A retried send is one poll; the same txn with other options is refused.
func TestPollTxn(t *testing.T) {
	e := newEnv(t)
	alice := e.user("alice")
	g := alice.group("Me")
	send := func(options ...string) (int, *apiErr) {
		return alice.call("POST", "/v1/conversations/"+g.ID+"/messages", map[string]any{"txn": "p1", "type": "msg.poll", "poll": map[string]any{"question": "Q", "options": options}}, nil)
	}
	if st, err := send("a", "b"); st != 201 || err != nil {
		t.Fatal(st, err)
	}
	if st, _ := send("a", "b"); st != 200 {
		t.Fatalf("retry: %d", st)
	}
	if _, err := send("a", "c"); err == nil || err.Code != "conflict.txn" {
		t.Fatalf("other options: %+v", err)
	}
}

// Polls work across paired servers, from both sides.
func TestPollsAcrossServers(t *testing.T) {
	a, _, alice, bob := fedPair(t)
	g := sharedGroup(t, alice, bob)
	eventually(t, "both servers' features list polls", func() bool {
		ca, _ := convOn(alice, g.ID)
		cb, _ := convOn(bob, g.ID)
		return strings.Contains(strings.Join(ca.Features, " "), "polls") && strings.Contains(strings.Join(cb.Features, " "), "polls")
	})
	see := func(c *client, id, want string) {
		t.Helper()
		var m store.Message
		eventually(t, want, func() bool {
			m = store.Message{}
			_, err := c.call("GET", "/v1/messages/"+id, nil, &m)
			return err == nil && votesOf(m) == want
		})
	}
	// Asked on the host's server.
	p := alice.ask(g.ID, "Dinner?", false, "Dosa", "Pizza")
	see(bob, p.ID, "Dosa= Pizza=")
	if m, err := bob.vote(p.ID, 1); err != nil || votesOf(m) != "Dosa= Pizza=bob@b.example" {
		t.Fatalf("bob's vote: %s %+v", votesOf(m), err)
	}
	see(alice, p.ID, "Dosa= Pizza=bob@b.example")
	alice.vote(p.ID, 0)
	see(bob, p.ID, "Dosa=alice@a.example Pizza=bob@b.example")
	if _, err := bob.vote(p.ID, 0, 1); err == nil || err.Code != "bad_request" {
		t.Fatalf("two choices: %+v", err)
	}
	// Asked on the other server, which closes it too.
	q := bob.ask(g.ID, "Film?", true, "One", "Two")
	if q.Poll == nil {
		t.Fatalf("bob's poll: %+v", q)
	}
	see(alice, q.ID, "One= Two=")
	alice.vote(q.ID, 0, 1)
	see(bob, q.ID, "One=alice@a.example Two=alice@a.example")
	var m store.Message
	bob.must("POST", "/v1/messages/"+q.ID+"/close", map[string]any{}, &m)
	if !m.Poll.Closed {
		t.Fatal("bob couldn't close his poll")
	}
	alice.must("GET", "/v1/messages/"+q.ID, nil, &m)
	if !m.Poll.Closed {
		t.Fatal("still open at its host")
	}
	// Gone on both.
	bob.must("DELETE", "/v1/messages/"+q.ID, nil, nil)
	alice.must("GET", "/v1/messages/"+q.ID, nil, &m)
	var left int
	if err := a.pool.QueryRow(t.Context(), `SELECT count(*) FROM messages WHERE id=$1 AND card IS NOT NULL`, q.ID).Scan(&left); err != nil || left != 0 {
		t.Fatalf("left on the host: %d %v", left, err)
	}
	if err := bob.e.pool.QueryRow(t.Context(), `SELECT count(*) FROM messages WHERE id=$1 AND card IS NOT NULL`, q.ID).Scan(&left); err != nil || left != 0 {
		t.Fatalf("left on the replica: %d %v", left, err)
	}
}
