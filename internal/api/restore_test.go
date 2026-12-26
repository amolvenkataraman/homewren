// SPDX-License-Identifier: AGPL-3.0-or-later

package api_test

import (
	"context"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"homewren/internal/store"
)

// Restoring a server from a backup (spec §8, §12.5): nobody may silently
// miss what is written afterwards.

func dumpDB(t *testing.T, e *env) string {
	t.Helper()
	if _, err := exec.LookPath("pg_dump"); err != nil {
		t.Skip("no pg_dump")
	}
	p := filepath.Join(t.TempDir(), "homewren.dump")
	if out, err := exec.Command("pg_dump", "-Fc", "-f", p, e.cfg.DatabaseURL).CombinedOutput(); err != nil {
		if strings.Contains(string(out), "version mismatch") {
			t.Skip(string(out))
		}
		t.Fatalf("%v %s", err, out)
	}
	return p
}

// restoreDB puts a dump back with the plain Postgres tool, then does what
// homewren does at start.
func restoreDB(t *testing.T, e *env, p string) {
	t.Helper()
	if out, err := exec.Command("pg_restore", "--clean", "--if-exists", "--single-transaction", "-d", e.cfg.DatabaseURL, p).CombinedOutput(); err != nil {
		t.Fatalf("%v %s", err, out)
	}
	e.pool.Reset()
	started(t, e, true)
}

// started is homewren's own check at start; restored is what it should find.
func started(t *testing.T, e *env, restored bool) {
	t.Helper()
	got, err := store.CheckRestored(context.Background(), e.pool)
	if err != nil || got != restored {
		t.Fatalf("CheckRestored: %v %v, want %v", got, err, restored)
	}
}

// A phone that was ahead of the backup, and comes back after the server has
// gone on past its position, hears events.resync and misses nothing.
func TestRestoreClientOvertaken(t *testing.T) {
	e := newEnv(t)
	started(t, e, false)
	started(t, e, false)
	alice, bob := e.user("alice"), e.user("bob")
	c := alice.direct(bob)
	alice.say(c.ID, "m1")
	early := bob.poll(0, 0).Next
	bk := dumpDB(t, e)
	alice.say(c.ID, "lost-1")
	alice.say(c.ID, "lost-2")
	cur := bob.poll(0, 0).Next // bob's phone is up to here, then goes offline
	restoreDB(t, e, bk)
	started(t, e, false) // the next start is an ordinary one
	for _, x := range []string{"Dad is in hospital", "Room 412", "Call me"} {
		alice.say(c.ID, x)
	}
	if _, err := bob.call("GET", "/v1/events?after="+strconv.FormatInt(cur, 10), nil, nil); err == nil || err.Code != "events.resync" {
		t.Fatalf("a position from the lost history: %+v, want events.resync", err)
	}
	w := bob.ws(early)
	defer w.close()
	w.send(map[string]any{"op": "sync", "after": cur})
	if f := w.next(5 * time.Second); f.Op != "error" || f.Error == nil || f.Error.Code != "events.resync" {
		t.Fatalf("ws from the lost history: %+v", f)
	}
	var snap struct {
		Seq      int64
		Messages map[string][]store.Message
	}
	bob.must("GET", "/v1/sync", nil, &snap)
	if got := len(snap.Messages[c.ID]); got != 4 {
		t.Fatalf("sync after the restore has %d messages, want 4", got)
	}
	if snap.Seq <= cur || snap.Seq >= 1<<53 {
		t.Fatalf("seq %d after the restore, from %d", snap.Seq, cur)
	}
	bob.poll(snap.Seq, 0)

	// A phone that was behind the backup needs no resync: it just goes on.
	texts := ""
	for _, ev := range bob.poll(early, 0).Events {
		if ev.Type == "msg.new" {
			texts += msgOf(t, ev).Body.Text + "|"
		}
	}
	if texts != "Dad is in hospital|Room 412|Call me|" {
		t.Fatalf("a phone behind the backup got %q", texts)
	}

	// The same backup once more: positions from in between are lost too.
	restoreDB(t, e, bk)
	if _, err := bob.call("GET", "/v1/events?after="+strconv.FormatInt(snap.Seq+2, 10), nil, nil); err == nil || err.Code != "events.resync" {
		t.Fatalf("a position from the second lost history: %+v", err)
	}
}

// A paired server gets everything said after its partner was restored, keeps
// what the partner lost, and takes back memberships that went back.
func TestRestoreFederation(t *testing.T) {
	a, _, alice, bob := fedPair(t)
	started(t, a.env, false)
	a.user("ivan")
	g := sharedGroup(t, alice, bob)
	var d store.Conversation
	alice.must("POST", "/v1/conversations", map[string]any{"type": "direct", "members": []string{"bob@b.example"}}, &d)
	alice.say(g.ID, "m1")
	bk := dumpDB(t, a.env)
	for _, x := range []string{"lost-1", "lost-2", "lost-3"} {
		alice.say(g.ID, x)
	}
	alice.must("POST", "/v1/conversations/"+g.ID+"/members", map[string]any{"addr": "ivan"}, nil)
	alice.must("PATCH", "/v1/conversations/"+g.ID, map[string]any{"title": "Renamed"}, nil)
	late := alice.group("Late")
	alice.must("PATCH", "/v1/conversations/"+late.ID, map[string]any{"federation": "on"}, nil)
	alice.must("POST", "/v1/conversations/"+late.ID+"/members", map[string]any{"addr": "bob@b.example"}, nil)
	eventually(t, "bob is up to date", func() bool {
		c, _ := convOn(bob, g.ID)
		_, ok := convOn(bob, late.ID)
		return ok && c.Title != nil && *c.Title == "Renamed" && len(c.Members) == 3 && len(historyTexts(bob, g.ID)) == 4
	})
	a.stop()
	time.Sleep(200 * time.Millisecond)
	restoreDB(t, a.env, bk)
	a.start("closed")
	for _, x := range []string{"Dad is in hospital", "Room 412", "Call me"} {
		alice.say(g.ID, x)
	}
	alice.say(d.ID, "here too")
	eventually(t, "bob gets what was said after the restore", func() bool {
		h := strings.Join(historyTexts(bob, g.ID), " ")
		return strings.Contains(h, "Dad is in hospital") && strings.Contains(h, "Room 412") && strings.Contains(h, "Call me") &&
			strings.Contains(strings.Join(historyTexts(bob, d.ID), " "), "here too")
	})
	h := strings.Join(historyTexts(bob, g.ID), " ")
	if !strings.Contains(h, "lost-3") || strings.Index(h, "lost-3") > strings.Index(h, "Dad is") {
		t.Errorf("bob's history: %s", h)
	}
	c, _ := convOn(bob, g.ID)
	if c.Title == nil || *c.Title != "Family" || len(c.Members) != 2 {
		t.Errorf("bob's copy after the restore: %+v", c)
	}
	// And the other way: bob can still write there.
	bob.say(g.ID, "on my way")
	if h := strings.Join(historyTexts(alice, g.ID), " "); !strings.Contains(h, "on my way") {
		t.Errorf("alice's history: %s", h)
	}
}

// A restore homewren can't see (a disk snapshot): both admins are told, instead
// of silence, and homewren new-history repairs it.
func TestRestoreUnseen(t *testing.T) {
	a, b, alice, bob := fedPair(t)
	g := sharedGroup(t, alice, bob)
	ctx := context.Background()
	if _, err := b.pool.Exec(ctx, `UPDATE fed_peers SET cursor = cursor + 50`); err != nil { // B is ahead of A
		t.Fatal(err)
	}
	boss := b.login("boss", "x")
	lastError := func() string {
		var peers []struct {
			LastError *string `json:"last_error"`
		}
		boss.must("GET", "/v1/admin/federation/peers", nil, &peers)
		if len(peers) != 1 || peers[0].LastError == nil {
			return ""
		}
		return *peers[0].LastError
	}
	eventually(t, "B's admin sees it", func() bool { return strings.Contains(lastError(), "new-history") })
	if err := store.NewHistory(ctx, a.pool); err != nil {
		t.Fatal(err)
	}
	started(t, a.env, false)
	alice.say(g.ID, "hello again")
	eventually(t, "B catches up", func() bool {
		return strings.Contains(strings.Join(historyTexts(bob, g.ID), " "), "hello again") && lastError() == ""
	})
}
