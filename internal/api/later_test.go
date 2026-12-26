// SPDX-License-Identifier: AGPL-3.0-or-later

package api_test

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"homewren/internal/api"
	"homewren/internal/store"
)

// Send later (spec §7.1).

// runLater runs a server's send loop until the test ends or stop is called.
func runLater(t *testing.T, srv *api.Server) (stop func()) {
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { defer close(done); srv.RunLater(ctx) }()
	stop = func() { cancel(); <-done }
	t.Cleanup(stop)
	return stop
}

func laterBody(txn, text string, at time.Time) map[string]any {
	return map[string]any{"txn": txn, "at": at, "type": "msg.text", "body": map[string]string{"text": text}}
}

func (c *client) later(convID, text string, in time.Duration) store.Later {
	c.e.t.Helper()
	var l store.Later
	c.must("POST", "/v1/conversations/"+convID+"/later", laterBody(fmt.Sprintf("t%d", txnN.Add(1)), text, time.Now().Add(in)), &l)
	return l
}

func (c *client) waiting() []store.Later {
	c.e.t.Helper()
	var r struct{ Later []store.Later }
	c.must("GET", "/v1/me/later", nil, &r)
	return r.Later
}

func texts(ms []store.Message) (out []string) {
	for _, m := range ms {
		if m.Body != nil {
			out = append(out, m.Body.Text)
		}
	}
	return out
}

func TestLater(t *testing.T) {
	e := newEnv(t)
	runLater(t, e.api)
	alice, bob, eve := e.user("alice"), e.user("bob"), e.user("eve")
	d := alice.direct(bob)
	if !slices.Contains(d.Features, "later") {
		t.Fatalf("features: %v", d.Features)
	}
	bob.say(d.ID, "unread")

	// Kept to its author until its time, and then an ordinary message.
	at := bob.seq()
	l := alice.later(d.ID, "Happy birthday!", 1500*time.Millisecond)
	if w := alice.waiting(); len(w) != 1 || w[0].ID != l.ID || w[0].State != "waiting" || w[0].Body.Text != "Happy birthday!" {
		t.Fatalf("waiting: %+v", w)
	}
	if len(bob.waiting()) != 0 || len(bob.poll(at, 0).Events) != 0 || len(bob.history(d.ID)) != 1 {
		t.Fatal("bob can tell that a message is waiting")
	}
	var m store.Message
	eventually(t, "the message is sent", func() bool {
		for _, h := range bob.history(d.ID) {
			if h.From.Addr == "alice" {
				m = h
			}
		}
		return m.ID != ""
	})
	if m.TS.Recv.Before(l.At) || m.TS.Recv.Sub(l.At) > 5*time.Second || m.Body.Text != "Happy birthday!" {
		t.Fatalf("sent at %v, wanted %v: %+v", m.TS.Recv, l.At, m)
	}
	eventually(t, "nothing waits", func() bool { return len(alice.waiting()) == 0 })
	// It says nothing about what alice has read.
	if n := alice.unread(d.ID); n != 1 {
		t.Fatalf("alice's unread: %d", n)
	}

	// Another time and text; cancelled; sent now.
	far := alice.later(d.ID, "draft", time.Hour)
	var ch store.Later
	alice.must("PATCH", "/v1/later/"+far.ID, map[string]any{"body": map[string]string{"text": "final"}, "at": time.Now().Add(2 * time.Hour)}, &ch)
	if ch.Body.Text != "final" || time.Until(ch.At) < 110*time.Minute {
		t.Fatalf("changed: %+v", ch)
	}
	gone := alice.later(d.ID, "Regret this", time.Hour)
	for _, method := range []string{"PATCH", "DELETE"} {
		if _, err := eve.call(method, "/v1/later/"+gone.ID, map[string]any{"at": time.Now()}, nil); err == nil || err.Code != "not_found" {
			t.Fatalf("eve's %s: %+v", method, err)
		}
	}
	alice.must("DELETE", "/v1/later/"+gone.ID, nil, nil)
	alice.must("PATCH", "/v1/later/"+far.ID, map[string]any{"at": time.Now()}, nil)
	eventually(t, "sent now", func() bool { return slices.Contains(texts(bob.history(d.ID)), "final") })
	eventually(t, "nothing waits", func() bool { return len(alice.waiting()) == 0 })

	// Deleted means gone: nothing of what was sent or cancelled is kept here.
	var left int
	if err := e.pool.QueryRow(t.Context(), `SELECT (SELECT count(*) FROM later WHERE content IS NOT NULL OR txn_hash IS NOT NULL)
		+ (SELECT count(*) FROM events WHERE data::text LIKE '%Regret%')`).Scan(&left); err != nil || left != 0 {
		t.Fatalf("left behind: %d %v", left, err)
	}

	// What isn't allowed.
	if _, err := eve.call("POST", "/v1/conversations/"+d.ID+"/later", laterBody("x", "hi", time.Now().Add(time.Hour)), nil); err == nil || err.Code != "not_found" {
		t.Fatalf("eve writes later: %+v", err)
	}
	for what, body := range map[string]map[string]any{
		"no time":      {"txn": "a", "type": "msg.text", "body": map[string]string{"text": "x"}},
		"two years":    laterBody("b", "x", time.Now().Add(2*365*24*time.Hour)),
		"empty":        laterBody("c", " ", time.Now().Add(time.Hour)),
		"disappearing": {"txn": "d", "at": time.Now().Add(time.Hour), "persist": false, "type": "msg.text", "body": map[string]string{"text": "x"}},
	} {
		if _, err := alice.call("POST", "/v1/conversations/"+d.ID+"/later", body, nil); err == nil || err.Code != "bad_request" {
			t.Fatalf("%s: %+v", what, err)
		}
	}
}

// A retried request makes one waiting message, also after it was sent.
func TestLaterTxn(t *testing.T) {
	e := newEnv(t)
	alice, bob := e.user("alice"), e.user("bob")
	d := alice.direct(bob)
	at := time.Now().Add(time.Second)
	path := "/v1/conversations/" + d.ID + "/later"
	var wg sync.WaitGroup
	for range 5 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if _, err := alice.call("POST", path, laterBody("same", "once", at), nil); err != nil {
				t.Errorf("%+v", err)
			}
		}()
	}
	wg.Wait()
	if n := len(alice.waiting()); n != 1 {
		t.Fatalf("%d waiting", n)
	}
	if _, err := alice.call("POST", path, laterBody("same", "other", at), nil); err == nil || err.Code != "conflict.txn" {
		t.Fatalf("other text: %+v", err)
	}
	runLater(t, e.api)
	eventually(t, "sent", func() bool { return len(bob.history(d.ID)) == 1 })
	eventually(t, "done", func() bool { return len(alice.waiting()) == 0 })
	var l store.Later
	if st, err := alice.call("POST", path, laterBody("same", "once", at), &l); st != 200 || err != nil || l.State != "sent" {
		t.Fatalf("retry after sending: %d %+v %+v", st, err, l)
	}
	time.Sleep(300 * time.Millisecond)
	if n := len(bob.history(d.ID)); n != 1 {
		t.Fatalf("%d messages", n)
	}
}

// Stopped and started again: what waited goes out, and what was cut off
// between storing the message and noting it isn't sent twice.
func TestLaterRestart(t *testing.T) {
	e := newEnv(t)
	alice, bob := e.user("alice"), e.user("bob")
	d := alice.direct(bob)
	stop := runLater(t, e.api)
	alice.later(d.ID, "one", 700*time.Millisecond)
	alice.later(d.ID, "two", 800*time.Millisecond)
	stop()
	time.Sleep(900 * time.Millisecond) // the server is off when they are due

	// "one" was stored, and the server stopped before it could note that.
	jobs, err := e.st.DueLater(t.Context(), 1)
	if err != nil || len(jobs) != 1 || jobs[0].Input.Body.Text != "one" {
		t.Fatalf("due: %+v %v", jobs, err)
	}
	if _, _, _, err := e.st.Send(t.Context(), jobs[0].User, jobs[0].DeviceID, jobs[0].Conv, jobs[0].Input); err != nil {
		t.Fatal(err)
	}
	if _, err := alice.call("DELETE", "/v1/later/"+jobs[0].ID, nil, nil); err == nil || err.Code != "conflict.later" {
		t.Fatalf("cancelled while it was being sent: %+v", err)
	}

	runLater(t, e.api)
	eventually(t, "both are done", func() bool { return len(alice.waiting()) == 0 })
	if got := texts(bob.history(d.ID)); !slices.Equal(got, []string{"one", "two"}) {
		t.Fatalf("bob got %v", got)
	}
}

// Refused for good: the author sees why, keeps the text, and can delete it.
func TestLaterFails(t *testing.T) {
	e := newEnv(t)
	alice, bob := e.user("alice"), e.user("bob")
	g := alice.group("Family", bob)
	l := bob.later(g.ID, "too late", 300*time.Millisecond)
	old := alice.later(g.ID, "dinner is ready", time.Hour)
	bob.must("DELETE", "/v1/conversations/"+g.ID+"/members/bob", nil, nil)
	if _, err := e.pool.Exec(t.Context(), `UPDATE later SET at=now()-interval '2 days', next_try=now()-interval '2 days' WHERE id=$1`, old.ID); err != nil {
		t.Fatal(err)
	}
	runLater(t, e.api)
	for _, c := range []*client{alice, bob} {
		eventually(t, c.user.Addr+"'s message failed", func() bool {
			w := c.waiting()
			return len(w) == 1 && w[0].State == "failed" && w[0].Error != "" && w[0].Body != nil
		})
	}
	if got := alice.history(g.ID); len(got) != 0 {
		t.Fatalf("sent anyway: %v", texts(got))
	}
	bob.must("DELETE", "/v1/later/"+l.ID, nil, nil)
	// Alice sends hers after all.
	alice.must("PATCH", "/v1/later/"+old.ID, map[string]any{"at": time.Now()}, nil)
	eventually(t, "sent after all", func() bool { return len(alice.history(g.ID)) == 1 })
}

// A waiting message's file isn't swept away as unused.
func TestLaterKeepsFile(t *testing.T) {
	e := newEnv(t)
	alice, bob := e.user("alice"), e.user("bob")
	d := alice.direct(bob)
	f := alice.upload([]byte("timetable"), "text/plain")
	var l store.Later
	alice.must("POST", "/v1/conversations/"+d.ID+"/later", map[string]any{"txn": "f", "at": time.Now().Add(time.Hour), "type": "msg.file",
		"files": []map[string]string{{"id": f.ID, "name": "timetable.txt"}}}, &l)
	if ids, err := e.st.CollectGarbage(t.Context(), 0); err != nil || slices.Contains(ids, f.ID) {
		t.Fatalf("collected %v %v", ids, err)
	}
	runLater(t, e.api)
	alice.must("PATCH", "/v1/later/"+l.ID, map[string]any{"at": time.Now()}, nil)
	eventually(t, "the file arrives", func() bool {
		h := bob.history(d.ID)
		return len(h) == 1 && len(h[0].Files) == 1 && h[0].Files[0].Name == "timetable.txt"
	})
}

// In a chat hosted elsewhere it goes through the host, once, also when that
// server was away at the time.
func TestLaterAcrossServers(t *testing.T) {
	a, b, alice, bob := fedPair(t)
	g := sharedGroup(t, alice, bob)
	alice.say(g.ID, "unread")
	eventually(t, "bob has it", func() bool { return len(bob.history(g.ID)) == 1 })
	runLater(t, b.api)
	bob.later(g.ID, "from B", 200*time.Millisecond)
	eventually(t, "alice has it", func() bool { return slices.Contains(texts(alice.history(g.ID)), "from B") })
	eventually(t, "bob has it", func() bool { return slices.Contains(texts(bob.history(g.ID)), "from B") })
	eventually(t, "nothing waits", func() bool { return len(bob.waiting()) == 0 })
	if n := bob.unread(g.ID); n != 1 {
		t.Fatalf("bob's unread: %d", n)
	}
	for _, mb := range func() []store.Member { c, _ := convOn(alice, g.ID); return c.Members }() {
		if mb.Addr == "bob@b.example" && mb.ReadN != 0 {
			t.Fatalf("alice sees that bob read up to %d", mb.ReadN)
		}
	}

	// The host takes it but its answers are lost: it waits for another try,
	// with the same text, and that finds the same message.
	var lose atomic.Bool
	lose.Store(true)
	a.tls.Config.Handler = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if lose.Load() && strings.HasSuffix(r.URL.Path, "/messages") {
			a.api.ServeHTTP(httptest.NewRecorder(), r)
			panic(http.ErrAbortHandler)
		}
		a.api.ServeHTTP(w, r)
	})
	l := bob.later(g.ID, "once", 0)
	eventually(t, "the first try fails", func() bool {
		w := bob.waiting()
		return len(w) == 1 && w[0].State == "waiting" && w[0].Error != ""
	})
	if _, err := bob.call("PATCH", "/v1/later/"+l.ID, map[string]any{"body": map[string]string{"text": "twice"}}, nil); err == nil || err.Code != "conflict.later" {
		t.Fatalf("another text after a try: %+v", err)
	}
	lose.Store(false)
	bob.must("PATCH", "/v1/later/"+l.ID, map[string]any{"at": time.Now()}, nil)
	eventually(t, "nothing waits", func() bool { return len(bob.waiting()) == 0 })
	for _, c := range []*client{alice, bob} {
		eventually(t, "everyone has it once", func() bool { return slices.Equal(texts(c.history(g.ID)), []string{"unread", "from B", "once"}) })
	}
}

func TestLaterBots(t *testing.T) {
	e := newEnv(t)
	alice := e.user("alice")
	bot, _ := e.makeBot(alice, map[string]any{"username": "helper", "display_name": "Helper"})
	for _, r := range [][2]string{{"GET", "/v1/me/later"}, {"PATCH", "/v1/later/l_x"}, {"POST", "/v1/conversations/c_x/later"}} {
		if _, err := bot.call(r[0], r[1], map[string]any{}, nil); err == nil || err.Code != "forbidden" {
			t.Fatalf("%v: %+v", r, err)
		}
	}
}
