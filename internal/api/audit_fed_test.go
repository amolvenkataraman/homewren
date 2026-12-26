// SPDX-License-Identifier: AGPL-3.0-or-later

package api_test

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"slices"
	"strings"
	"sync/atomic"
	"testing"

	"maunium.net/go/mautrix"
	"maunium.net/go/mautrix/id"

	"homewren/internal/fed"
	"homewren/internal/media"
	"homewren/internal/store"
)

// Found in the December 2026 review: federation and the built-in Matrix bridge.

func upFile(t *testing.T, c *client, b []byte) store.FileRef {
	t.Helper()
	res, body := c.e.raw("POST", "/v1/media", c.token, bytes.NewReader(b), "image/png")
	if res.StatusCode != 200 {
		t.Fatalf("upload %d %s", res.StatusCode, body)
	}
	var up store.FileRef
	json.Unmarshal(body, &up)
	return up
}

func (c *client) sendFile(convID, txn string, up store.FileRef) {
	c.e.t.Helper()
	c.must("POST", "/v1/conversations/"+convID+"/messages", map[string]any{"txn": txn, "type": "msg.file", "files": []map[string]string{{"id": up.ID}}}, nil)
}

// A file its host can't give (lost, too large here, the wrong bytes) costs
// that file, not every later message from the server.
func TestFedBadFileDoesNotStall(t *testing.T) {
	a, b, alice, bob := fedPair(t)
	g := sharedGroup(t, alice, bob)
	kept := func(what string, n int) {
		t.Helper()
		alice.say(g.ID, "after "+what)
		eventually(t, "the message after "+what, func() bool { return slices.Contains(historyTexts(bob, g.ID), fmt.Sprintf("%d:after %s", n, what)) })
		if h := bob.history(g.ID); len(h) != n {
			t.Errorf("%s: bob has %d messages, want %d: the message with the file is kept too", what, len(h), n)
		}
	}

	lost := upFile(t, alice, pngBytes(t, 7, 7))
	if err := os.Remove(a.disk.Path(lost.ID)); err != nil {
		t.Fatal(err)
	}
	alice.sendFile(g.ID, "lost", lost)
	kept("a lost file", 2)

	swapped := upFile(t, alice, pngBytes(t, 8, 8))
	junk := bytes.Repeat([]byte("junk"), 1000)
	os.WriteFile(a.disk.Path(swapped.ID), junk, 0o600)
	alice.sendFile(g.ID, "swapped", swapped)
	kept("the wrong bytes", 4)
	if _, err := os.Stat(b.disk.Path(media.IDOf(junk))); err == nil {
		t.Error("the wrong bytes stayed on disk, where nothing would ever remove them")
	}

	b.stop()
	b.cfg.UploadMax = 1000
	b.start("closed")
	alice.sendFile(g.ID, "large", upFile(t, alice, bytes.Repeat([]byte("x"), 1500)))
	kept("a file too large here", 6)
}

// A server nobody here agreed to talk to can't rename people on other
// servers, nor fill the disk through a request.
func TestFedStrangerLimits(t *testing.T) {
	v, p, e := newFedServerMode(t, "v.example", "both"), newFedServerMode(t, "p.example", "both"), newFedServerMode(t, "e.example", "both")
	all := []*fedServer{v, p, e}
	for _, x := range all {
		for _, y := range all {
			x.disc[y.domain] = y.tls.URL + "/.well-known/hfcp"
		}
	}
	va, pa := v.user("root"), p.user("boss")
	pairServers(t, v, p, va, pa)
	e.user("dean")
	victim, mallory := v.user("victim"), e.user("mallory")
	p.user("pat")
	shared := victim.group("Shared")
	victim.must("PATCH", "/v1/conversations/"+shared.ID, map[string]any{"federation": "on"}, nil)
	victim.must("POST", "/v1/conversations/"+shared.ID+"/members", map[string]any{"addr": "pat@p.example"}, nil)

	h := mallory.group("x")
	mallory.must("PATCH", "/v1/conversations/"+h.ID, map[string]any{"federation": "on", "federation_peers": "any"}, nil)
	mallory.must("POST", "/v1/conversations/"+h.ID+"/members", map[string]any{"addr": "pat@p.example"}, nil)
	if _, err := e.pool.Exec(context.Background(), `UPDATE users SET display_name='Mum' WHERE localpart='pat@p.example'`); err != nil {
		t.Fatal(err)
	}
	mallory.must("POST", "/v1/conversations/"+h.ID+"/members", map[string]any{"addr": "victim@v.example"}, nil)
	eventually(t, "the request", func() bool {
		var rs []store.RequestInfo
		victim.must("GET", "/v1/requests", nil, &rs)
		return len(rs) == 1
	})
	c, _ := convOn(victim, shared.ID)
	for _, m := range c.Members {
		if m.Addr == "pat@p.example" && m.DisplayName != "Pat" {
			t.Errorf("pat is now %q", m.DisplayName)
		}
	}

	var ups []store.FileRef
	for i := range store.MaxHeldMessages + 5 {
		up := upFile(t, mallory, pngBytes(t, 20+i, 9))
		ups = append(ups, up)
		mallory.sendFile(h.ID, fmt.Sprint("f", i), up)
	}
	var at int64
	e.pool.QueryRow(context.Background(), `SELECT max(seq) FROM events WHERE conv_id=$1`, h.ID).Scan(&at)
	eventually(t, "the whole feed", func() bool {
		cur, _ := v.st.FedCursor(context.Background(), "e.example")
		return cur >= at
	})
	stored := 0
	for _, up := range ups {
		if _, err := os.Stat(v.disk.Path(up.ID)); err == nil {
			stored++
		}
	}
	if stored > store.MaxHeldMessages {
		t.Errorf("%d files fetched for a request that holds %d messages", stored, store.MaxHeldMessages)
	}
}

// An invite can't be used to take over a server that is paired already.
func TestFedPairKeepsKey(t *testing.T) {
	a, _, alice, bob := fedPair(t)
	sharedGroup(t, alice, bob)
	root := a.login("root", "x")
	evil := newFedServer(t, "b.example")
	boss := evil.user("boss")
	var inv struct{ Invite string }
	root.must("POST", "/v1/admin/federation/invites", map[string]any{}, &inv)
	before, _, _ := a.st.FedPeer(context.Background(), "b.example")
	if _, err := boss.call("POST", "/v1/admin/federation/peers", map[string]any{"invite": inv.Invite}, nil); err == nil || err.Status != 403 {
		t.Errorf("pairing as b.example: %+v, want 403", err)
	}
	if after, _, _ := a.st.FedPeer(context.Background(), "b.example"); !bytes.Equal(before.Key, after.Key) || before.URL != after.URL {
		t.Error("the pinned key or address changed")
	}
	// Once an admin removes the old one, it can.
	root.must("DELETE", "/v1/admin/federation/peers/b.example", nil, nil)
	boss.must("POST", "/v1/admin/federation/peers", map[string]any{"invite": inv.Invite}, nil)
}

// Requests signed by nobody we know can't make this server look up domains
// without end.
func TestFedLookupsAreLimited(t *testing.T) {
	v := newFedServerMode(t, "v.example", "both")
	var hits atomic.Int64
	srv := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { hits.Add(1); w.WriteHeader(503) }))
	srv.StartTLS()
	defer srv.Close()
	seed, _ := fed.NewSeed()
	junk, _ := fed.IdentityFromSeed(seed)
	for i := range 60 {
		v.disc[fmt.Sprintf("x%d.example", i)] = srv.URL
	}
	for i := range 60 {
		signedGet(t, v, junk, fmt.Sprintf("x%d.example", i), "/fed/info")
	}
	if n := hits.Load(); n == 0 || n > 25 {
		t.Errorf("%d lookups for 60 requests, want about 20", n)
	}
}

// A saved Matrix login that doesn't open (the bridges key was lost) says so,
// and logging in again works.
func TestBuiltinLoginThatDoesNotOpen(t *testing.T) {
	b := newBuiltinEnv(t, 0)
	alice := b.admin
	b.hs.AddUser("@alice:home.example", "alice-matrix-pw")
	b.setMode("everyone")
	br := b.connect(alice, "@alice:home.example", "alice-matrix-pw")
	soon(t, "running", func() bool { return alice.myBuiltin().Bridge.Builtin.State == "running" })
	if _, err := b.pool.Exec(t.Context(), `UPDATE bridge_builtin SET secrets = (SELECT jsonb_object_agg(key, to_jsonb('AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA'::text)) FROM jsonb_each(secrets))`); err != nil {
		t.Fatal(err)
	}
	b.api.KickBuiltin()
	soon(t, "the error", func() bool {
		bi := alice.myBuiltin().Bridge.Builtin
		return bi.State == "error" && bi.Note != nil && strings.Contains(*bi.Note, "Log in again")
	})
	var out struct{ Warning string }
	alice.must("POST", "/v1/me/bridges/"+br.ID+"/login", map[string]any{"password": "alice-matrix-pw"}, &out)
	if !strings.Contains(out.Warning, "still signed in") {
		t.Errorf("nothing said about the old session: %q", out.Warning)
	}
	soon(t, "running", func() bool { return alice.myBuiltin().Bridge.Builtin.State == "running" })
}

// The group limit is for people here: a larger Matrix room comes in whole.
func TestMatrixRoomLargerThanGroupLimit(t *testing.T) {
	b := newBuiltinEnv(t, 0)
	alice := b.admin
	b.hs.AddUser("@alice:home.example", "alice-matrix-pw")
	b.setMode("everyone")
	alice.must("PATCH", "/v1/admin/settings", map[string]any{"group_limit": 3}, nil)
	b.connect(alice, "@alice:home.example", "alice-matrix-pw")
	charlie := b.hs.Client(t, "@charlie:home.example")
	names := []string{"dave", "erin", "frank", "grace"}
	var inv []id.UserID
	inv = append(inv, "@alice:home.example")
	for _, n := range names {
		inv = append(inv, id.UserID("@"+n+":home.example"))
	}
	room, err := charlie.CreateRoom(t.Context(), &mautrix.ReqCreateRoom{Name: "Garden", Invite: inv})
	if err != nil {
		t.Fatal(err)
	}
	conv := portalWith(alice, "Garden")
	for _, n := range names {
		c := b.hs.Client(t, "@"+n+":home.example")
		if _, err := c.JoinRoomByID(t.Context(), room.RoomID); err != nil {
			t.Fatal(err)
		}
	}
	for _, n := range names {
		c := b.hs.Client(t, "@"+n+":home.example")
		if _, err := c.SendText(t.Context(), room.RoomID, "hello from "+n); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := charlie.SendText(t.Context(), room.RoomID, "last"); err != nil {
		t.Fatal(err)
	}
	waitText(alice, conv, "last")
	var got []string
	for _, m := range alice.history(conv) {
		if m.Body != nil {
			got = append(got, m.Body.Text)
		}
	}
	for _, n := range names {
		if !slices.Contains(got, "hello from "+n) {
			t.Errorf("no message from %s: %q", n, got)
		}
	}
}
