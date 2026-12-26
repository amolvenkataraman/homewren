// SPDX-License-Identifier: AGPL-3.0-or-later

package api_test

import (
	"context"
	"fmt"
	"io"
	"log/slog"
	"os"
	"strings"
	"syscall"
	"testing"
	"time"

	"maunium.net/go/mautrix"
	"maunium.net/go/mautrix/id"

	"homewren/internal/api"
	"homewren/internal/bridgehost"
	"homewren/internal/bridges/matrix"
	"homewren/internal/bridges/matrix/fakes"
	"homewren/internal/store"
)

// The built-in Matrix bridge end to end: the real worker process (this test
// binary, started by homewren's host as it starts itself), the private socket,
// the restricted database role, a fake homeserver.

// runTestWorker is TestMain's worker mode: homewren's host starts this binary
// with HOMEWREN_TEST_WORKER set, and it runs the Matrix worker instead of tests.
func runTestWorker() bool {
	if os.Getenv("HOMEWREN_TEST_WORKER") != "matrix" {
		return false
	}
	log := slog.New(slog.NewTextHandler(os.Stderr, &slog.HandlerOptions{Level: slog.LevelWarn}))
	if err := matrix.RunWorker(context.Background(), os.Stdin, os.Stdout, log); err != nil {
		log.Error("worker", "err", err)
		os.Exit(1)
	}
	os.Exit(0)
	return true
}

type builtinEnv struct {
	*env
	hs    *fakes.Homeserver
	admin *client
}

func newBuiltinEnv(t *testing.T, crashMax int) *builtinEnv {
	t.Helper()
	e := newEnv(t)
	hs := fakes.NewHomeserver(t, "home.example")
	ctx, cancel := context.WithCancel(context.Background())
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	quiet := slog.New(slog.NewTextHandler(io.Discard, nil))
	if os.Getenv("HOMEWREN_TEST_VERBOSE") != "" {
		quiet = slog.Default()
	}
	if err := e.api.StartBuiltin(ctx, api.BuiltinOptions{
		Exe: exe, Args: []string{"-test.run=^$"}, Env: []string{"HOMEWREN_TEST_WORKER=matrix"},
		DSN: e.cfg.DatabaseURL, SyncTimeout: 500 * time.Millisecond, Log: quiet,
		CrashMax: crashMax, BackoffMin: 50 * time.Millisecond, BackoffMax: 200 * time.Millisecond,
	}); err != nil {
		t.Fatal(err)
	}
	dbName := e.cfg.DatabaseURL[strings.LastIndex(e.cfg.DatabaseURL, "/")+1:]
	if i := strings.IndexByte(dbName, '?'); i >= 0 {
		dbName = dbName[:i]
	}
	t.Cleanup(func() {
		cancel()
		time.Sleep(200 * time.Millisecond) // the worker sees its stdin close
		_ = bridgehost.DropRole(context.Background(), e.pool, dbName, "bridge_matrix")
	})
	b := &builtinEnv{env: e, hs: hs}
	b.admin = e.user("alice") // the first person is an admin
	return b
}

// soon waits up to 20 seconds (a worker start includes encryption setup).
func soon(t *testing.T, what string, ok func() bool) {
	t.Helper()
	for deadline := time.Now().Add(20 * time.Second); time.Now().Before(deadline); time.Sleep(50 * time.Millisecond) {
		if ok() {
			return
		}
	}
	t.Fatalf("timed out waiting for %s", what)
}

type builtinMine struct {
	Net       string        `json:"net"`
	Available bool          `json:"available"`
	Why       string        `json:"why"`
	Bridge    *store.Bridge `json:"bridge"`
}

func (c *client) myBuiltin() builtinMine {
	var out []builtinMine
	c.must("GET", "/v1/me/bridges/builtin", nil, &out)
	if len(out) != 1 || out[0].Net != "matrix" {
		c.e.t.Fatalf("built-in networks %+v", out)
	}
	return out[0]
}

// connect sets up and logs in a person's built-in Matrix bridge.
func (b *builtinEnv) connect(c *client, mxUser, password string) *store.Bridge {
	b.t.Helper()
	var created struct {
		Bridge store.Bridge `json:"bridge"`
		Token  string       `json:"token"`
	}
	c.must("POST", "/v1/me/bridges", map[string]any{"builtin": "matrix", "account": mxUser, "homeserver": b.hs.Server.URL}, &created)
	if created.Token != "" || created.Bridge.Builtin == nil {
		b.t.Fatalf("created %+v (a built-in bridge's token stays with homewren)", created)
	}
	var res struct {
		Bridge  store.Bridge `json:"bridge"`
		Warning string       `json:"warning"`
	}
	c.must("POST", "/v1/me/bridges/"+created.Bridge.ID+"/login", map[string]any{"password": password}, &res)
	if res.Bridge.Builtin == nil || res.Bridge.Builtin.Device == nil {
		b.t.Fatalf("after login %+v", res.Bridge)
	}
	soon(b.t, c.user.Addr+"'s bridge running", func() bool {
		m := c.myBuiltin()
		return m.Bridge != nil && m.Bridge.Builtin.State == "running"
	})
	return &res.Bridge
}

// portalWith waits for c's portal for a Matrix room and returns its id.
func portalWith(c *client, title string) string {
	var id string
	soon(c.e.t, "a portal "+title, func() bool {
		var list []store.Conversation
		c.must("GET", "/v1/conversations", nil, &list)
		for _, cv := range list {
			if cv.Title != nil && *cv.Title == title {
				id = cv.ID
				return true
			}
		}
		return false
	})
	return id
}

func waitText(c *client, conv, text string) {
	soon(c.e.t, "“"+text+"”", func() bool {
		for _, m := range c.history(conv) {
			if m.Body != nil && m.Body.Text == text {
				return true
			}
		}
		return false
	})
}

func (b *builtinEnv) setMode(mode string, people ...string) {
	b.t.Helper()
	body := map[string]any{"mode": mode}
	if people != nil {
		body["people"] = people
	}
	b.admin.must("PATCH", "/v1/admin/bridges/builtin/matrix", body, nil)
}

func TestBuiltinMatrix(t *testing.T) {
	b := newBuiltinEnv(t, 0)
	alice, admin := b.admin, b.admin
	bob := b.user("bob")
	dave := b.user("dave")
	b.hs.AddUser("@alice:home.example", "alice-matrix-pw")
	b.hs.AddUser("@bob:home.example", "bob-matrix-pw")

	// Off by default: nobody can set it up.
	if m := alice.myBuiltin(); m.Available || m.Why == "" {
		t.Fatalf("off by default: %+v", m)
	}
	if _, err := alice.call("POST", "/v1/me/bridges", map[string]any{"builtin": "matrix", "account": "@alice:home.example", "homeserver": b.hs.Server.URL}, nil); err == nil || err.Status != 403 {
		t.Fatalf("created while off: %+v", err)
	}
	// Only admins switch it.
	if _, err := bob.call("PATCH", "/v1/admin/bridges/builtin/matrix", map[string]any{"mode": "everyone"}, nil); err == nil {
		t.Fatal("a non-admin switched the built-in bridge on")
	}

	// Chosen people: Alice only.
	b.setMode("chosen", "alice")
	if !alice.myBuiltin().Available || bob.myBuiltin().Available {
		t.Fatal("chosen: alice should have it, bob not")
	}
	var cr struct {
		Bridge store.Bridge `json:"bridge"`
	}
	alice.must("POST", "/v1/me/bridges", map[string]any{"builtin": "matrix", "account": "@alice:home.example", "homeserver": b.hs.Server.URL}, &cr)
	// A wrong password is bridge.login, and nothing is kept.
	if _, err := alice.call("POST", "/v1/me/bridges/"+cr.Bridge.ID+"/login", map[string]any{"password": "wrong"}, nil); err == nil || err.Code != "bridge.login" {
		t.Fatalf("wrong password: %+v", err)
	}
	if m := alice.myBuiltin(); m.Bridge == nil || m.Bridge.Builtin.Device != nil || m.Bridge.Builtin.State != "logged_out" {
		t.Fatalf("after a wrong password %+v", m.Bridge)
	}
	var res struct {
		Bridge  store.Bridge `json:"bridge"`
		Warning string       `json:"warning"`
	}
	alice.must("POST", "/v1/me/bridges/"+cr.Bridge.ID+"/login", map[string]any{"password": "alice-matrix-pw"}, &res)
	if res.Warning == "" {
		t.Fatal("no warning for an unverified device")
	}
	soon(t, "alice's bridge running", func() bool { return alice.myBuiltin().Bridge.Builtin.State == "running" })
	aliceBridge := alice.myBuiltin().Bridge

	// The worker's database role reaches its schema only.
	var role string
	var readsUsers, readsOwn bool
	if err := b.pool.QueryRow(t.Context(), `SELECT tableowner FROM pg_tables WHERE schemaname='bridge_matrix' AND tablename='accounts'`).Scan(&role); err != nil {
		t.Fatal(err)
	}
	if err := b.pool.QueryRow(t.Context(), `SELECT has_table_privilege($1, 'public.users', 'SELECT'), has_table_privilege($1, 'bridge_matrix.accounts', 'SELECT')`, role).Scan(&readsUsers, &readsOwn); err != nil {
		t.Fatal(err)
	}
	if !strings.HasSuffix(role, "_bridge_matrix") || readsUsers || !readsOwn {
		t.Fatalf("worker role %s: reads users %v, its own tables %v", role, readsUsers, readsOwn)
	}

	// Built-in bridges' tokens, reaches and features aren't the person's.
	if _, err := alice.call("POST", "/v1/me/bridges/"+aliceBridge.ID+"/token", nil, nil); err == nil || err.Status != 403 {
		t.Fatalf("token: %+v", err)
	}
	if _, err := alice.call("PATCH", "/v1/me/bridges/"+aliceBridge.ID, map[string]any{"reaches": []string{"evil.example"}}, nil); err == nil || err.Status != 403 {
		t.Fatalf("reaches: %+v", err)
	}

	// Charlie on Matrix writes to Alice: a portal, the message.
	charlie := b.hs.Client(t, "@charlie:home.example")
	room, err := charlie.CreateRoom(t.Context(), &mautrix.ReqCreateRoom{Name: "Garden", Invite: []id.UserID{"@alice:home.example", "@bob:home.example"}})
	if err != nil {
		t.Fatal(err)
	}
	aConv := portalWith(alice, "Garden")
	if _, err := charlie.SendText(t.Context(), room.RoomID, "tomatoes are in"); err != nil {
		t.Fatal(err)
	}
	waitText(alice, aConv, "tomatoes are in")

	// Alice answers from HFCP: it reaches Matrix.
	alice.say(aConv, "lovely")
	soon(t, "alice's reply on Matrix", func() bool {
		for _, ev := range b.hs.Timeline(room.RoomID.String()) {
			if ev.Sender == "@alice:home.example" && strings.Contains(fmt.Sprint(ev.Content), "lovely") {
				return true
			}
		}
		return false
	})

	// Presence comes in: Alice sees Charlie online; Dave (no portal) doesn't.
	b.hs.SetPresence("@charlie:home.example", "online")
	soon(t, "charlie's presence", func() bool {
		var p struct {
			People []struct{ Addr, State string } `json:"people"`
		}
		alice.must("GET", "/v1/presence", nil, &p)
		for _, x := range p.People {
			if x.Addr == "matrix/charlie:home.example" && x.State == "online" {
				return true
			}
		}
		return false
	})
	var dp struct {
		People []struct{ Addr string } `json:"people"`
	}
	dave.must("GET", "/v1/presence", nil, &dp)
	for _, x := range dp.People {
		if strings.HasPrefix(x.Addr, "matrix/") {
			t.Fatalf("dave sees %s", x.Addr)
		}
	}

	// Everyone: Bob sets his up too, in the same worker.
	pid := b.api.BuiltinWorkerPID("matrix")
	b.setMode("everyone")
	b.connect(bob, "@bob:home.example", "bob-matrix-pw")
	if p := b.api.BuiltinWorkerPID("matrix"); p != pid {
		t.Fatalf("a second person started another worker (%d, %d)", pid, p)
	}
	bConv := portalWith(bob, "Garden")
	if _, err := charlie.SendText(t.Context(), room.RoomID, "both of you"); err != nil {
		t.Fatal(err)
	}
	waitText(alice, aConv, "both of you")
	waitText(bob, bConv, "both of you")

	// Admin turns Bob off (chosen: Alice): his bridge stops, his account stays.
	b.setMode("chosen", "alice")
	soon(t, "bob's bridge off", func() bool {
		m := bob.myBuiltin()
		return m.Bridge != nil && m.Bridge.Builtin.State == "off" && m.Bridge.Builtin.Device != nil
	})
	if _, err := charlie.SendText(t.Context(), room.RoomID, "only alice"); err != nil {
		t.Fatal(err)
	}
	waitText(alice, aConv, "only alice")
	// Back on: it resumes without a login, and catches up.
	b.setMode("everyone")
	soon(t, "bob's bridge back", func() bool { return bob.myBuiltin().Bridge.Builtin.State == "running" })
	waitText(bob, bConv, "only alice")

	// The worker crashes: homewren restarts it and nothing is lost.
	pid = b.api.BuiltinWorkerPID("matrix")
	if err := syscall.Kill(pid, syscall.SIGKILL); err != nil {
		t.Fatal(err)
	}
	if _, err := charlie.SendText(t.Context(), room.RoomID, "after the crash"); err != nil {
		t.Fatal(err)
	}
	waitText(alice, aConv, "after the crash")
	waitText(bob, bConv, "after the crash")
	var nets []struct {
		Worker *bridgehost.Status `json:"worker"`
		Count  int                `json:"bridges"`
	}
	admin.must("GET", "/v1/admin/bridges/builtin", nil, &nets)
	if len(nets) != 1 || nets[0].Worker == nil || nets[0].Worker.Restarts < 1 || nets[0].Count != 2 {
		t.Fatalf("admin view %+v", nets)
	}
	if b.api.BuiltinWorkerPID("matrix") == pid {
		t.Fatal("same pid after a crash")
	}

	// Log out: the device goes, the portal stays.
	bob.must("POST", "/v1/me/bridges/"+bob.myBuiltin().Bridge.ID+"/logout", nil, nil)
	if m := bob.myBuiltin(); m.Bridge.Builtin.Device != nil || m.Bridge.Builtin.State != "logged_out" {
		t.Fatalf("after logout %+v", m.Bridge.Builtin)
	}
	// Delete: everything the bridge kept is gone.
	alice.must("DELETE", "/v1/me/bridges/"+aliceBridge.ID, nil, nil)
	var n int
	schemas := bridgehost.AccountSchemas("bridge_matrix", aliceBridge.ID)
	if err := b.pool.QueryRow(t.Context(), `SELECT (SELECT count(*) FROM bridge_matrix.accounts WHERE bridge_id=$1) + (SELECT count(*) FROM pg_tables WHERE schemaname = ANY($2))`, aliceBridge.ID, schemas[:]).Scan(&n); err != nil {
		t.Fatal(err)
	}
	if n != 0 {
		t.Fatalf("%d rows left after deleting the bridge", n)
	}
	if m := alice.myBuiltin(); m.Bridge != nil {
		t.Fatalf("still a bridge %+v", m.Bridge)
	}
}

// A worker that keeps crashing is paused until an admin restarts it.
func TestBuiltinCrashLoopPauses(t *testing.T) {
	b := newBuiltinEnv(t, 2)
	b.hs.AddUser("@alice:home.example", "alice-matrix-pw")
	b.setMode("everyone")
	b.connect(b.admin, "@alice:home.example", "alice-matrix-pw")
	type netView struct {
		Worker *bridgehost.Status `json:"worker"`
	}
	paused := func() bool {
		var nets []netView
		b.admin.must("GET", "/v1/admin/bridges/builtin", nil, &nets)
		return nets[0].Worker != nil && nets[0].Worker.State == bridgehost.WorkerPaused
	}
	for i := 0; i < 6 && !paused(); i++ {
		var pid int
		soon(t, "a worker", func() bool { pid = b.api.BuiltinWorkerPID("matrix"); return pid != 0 || paused() })
		if pid != 0 {
			_ = syscall.Kill(pid, syscall.SIGKILL)
			soon(t, "the worker gone", func() bool { return b.api.BuiltinWorkerPID("matrix") != pid })
		}
	}
	soon(t, "paused", paused)
	if st := b.admin.myBuiltin().Bridge.Builtin.State; st != "paused" {
		t.Fatalf("bridge state while paused: %s", st)
	}
	b.admin.must("POST", "/v1/admin/bridges/builtin/matrix/restart", nil, nil)
	soon(t, "running again", func() bool { return b.admin.myBuiltin().Bridge.Builtin.State == "running" })
}

// Catch-up settings are the admin's, bounded.
func TestBuiltinCatchupSettings(t *testing.T) {
	b := newBuiltinEnv(t, 0)
	var v struct {
		MaxAge    int `json:"catchup_max_age"`
		MaxEvents int `json:"catchup_max_events"`
	}
	var list []map[string]any
	b.admin.must("GET", "/v1/admin/bridges/builtin", nil, &list)
	if list[0]["catchup_max_age"].(float64) != 259200 || list[0]["catchup_max_events"].(float64) != 1000 {
		t.Fatalf("defaults %+v", list[0])
	}
	b.admin.must("PATCH", "/v1/admin/bridges/builtin/matrix", map[string]any{"catchup_max_age": 3600, "catchup_max_events": 50}, &v)
	if v.MaxAge != 3600 || v.MaxEvents != 50 {
		t.Fatalf("after PATCH %+v", v)
	}
	if _, err := b.admin.call("PATCH", "/v1/admin/bridges/builtin/matrix", map[string]any{"catchup_max_age": 31 * 86400}, nil); err == nil || err.Code != "bad_request" {
		t.Fatalf("31 days: %+v", err)
	}
}

// matrixSays sends a message from Charlie and waits for it in HFCP.
func (b *builtinEnv) matrixSays(c *client, charlie *mautrix.Client, room id.RoomID, conv, text string) {
	b.t.Helper()
	if _, err := charlie.SendText(b.t.Context(), room, text); err != nil {
		b.t.Fatal(err)
	}
	waitText(c, conv, text)
}

// A wrong password on a new login costs nothing: the working device stays
// logged in and running (review 2026-12-21, finding 5). A right one
// replaces it.
func TestBuiltinLoginAgain(t *testing.T) {
	b := newBuiltinEnv(t, 0)
	alice := b.admin
	b.hs.AddUser("@alice:home.example", "alice-matrix-pw")
	b.setMode("everyone")
	br := b.connect(alice, "@alice:home.example", "alice-matrix-pw")
	charlie := b.hs.Client(t, "@charlie:home.example")
	room, err := charlie.CreateRoom(t.Context(), &mautrix.ReqCreateRoom{Name: "Garden", Invite: []id.UserID{"@alice:home.example"}})
	if err != nil {
		t.Fatal(err)
	}
	conv := portalWith(alice, "Garden")
	if _, err := alice.call("POST", "/v1/me/bridges/"+br.ID+"/login", map[string]any{"password": "wrong"}, nil); err == nil || err.Code != "bridge.login" {
		t.Fatalf("wrong password: %+v", err)
	}
	m := alice.myBuiltin().Bridge
	if m.Builtin.Device == nil || *m.Builtin.Device != *br.Builtin.Device {
		t.Fatalf("a wrong password cost the working device: %+v", m.Builtin)
	}
	b.matrixSays(alice, charlie, room.RoomID, conv, "still here")

	alice.must("POST", "/v1/me/bridges/"+br.ID+"/login", map[string]any{"password": "alice-matrix-pw"}, nil)
	m = alice.myBuiltin().Bridge
	if m.Builtin.Device == nil || *m.Builtin.Device == *br.Builtin.Device {
		t.Fatalf("no new device after a new login: %+v", m.Builtin)
	}
	b.matrixSays(alice, charlie, room.RoomID, conv, "on the new device")
	soon(t, "the old device logged out", func() bool { return b.hs.Devices("@alice:home.example") == 1 })
}

// A logout the homeserver doesn't confirm leaves the bridge as it was, and
// really running, not just shown so (finding 6).
func TestBuiltinLogoutFails(t *testing.T) {
	b := newBuiltinEnv(t, 0)
	alice := b.admin
	b.hs.AddUser("@alice:home.example", "alice-matrix-pw")
	b.setMode("everyone")
	br := b.connect(alice, "@alice:home.example", "alice-matrix-pw")
	charlie := b.hs.Client(t, "@charlie:home.example")
	room, err := charlie.CreateRoom(t.Context(), &mautrix.ReqCreateRoom{Name: "Garden", Invite: []id.UserID{"@alice:home.example"}})
	if err != nil {
		t.Fatal(err)
	}
	conv := portalWith(alice, "Garden")
	b.hs.SetDown(true)
	if _, err := alice.call("POST", "/v1/me/bridges/"+br.ID+"/logout", nil, nil); err == nil {
		t.Fatal("a logout the homeserver never saw was reported as done")
	}
	b.hs.SetDown(false)
	if m := alice.myBuiltin().Bridge; m.Builtin.Device == nil {
		t.Fatalf("after a failed logout %+v", m.Builtin)
	}
	b.matrixSays(alice, charlie, room.RoomID, conv, "after the failed logout")
}

// Built-in bridges that can't start don't stop homewren; admins see why, others
// only that they can't (finding 11).
func TestBuiltinSetupError(t *testing.T) {
	e := newEnv(t)
	if err := os.WriteFile(api.BridgesKeyFile(e.cfg.DataDir), []byte("not a key"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := e.api.StartBuiltin(t.Context(), api.BuiltinOptions{DSN: e.cfg.DatabaseURL}); err == nil {
		t.Fatal("started with a damaged key file")
	}
	alice, bob := e.user("alice"), e.user("bob")
	if m := bob.myBuiltin(); m.Available || m.Why == "" || strings.Contains(m.Why, bridgehost.KeyFileName) {
		t.Fatalf("bob sees %+v", m)
	}
	var nets []struct {
		Why string `json:"unavailable"`
	}
	alice.must("GET", "/v1/admin/bridges/builtin", nil, &nets)
	if len(nets) != 1 || !strings.Contains(nets[0].Why, bridgehost.KeyFileName) {
		t.Fatalf("the admin sees %+v", nets)
	}
}

// A database hiccup while reading the saved login isn't "log in again"
// (finding 13).
func TestBuiltinSecretsBlip(t *testing.T) {
	b := newBuiltinEnv(t, 0)
	alice := b.admin
	b.hs.AddUser("@alice:home.example", "alice-matrix-pw")
	b.setMode("everyone")
	b.connect(alice, "@alice:home.example", "alice-matrix-pw")
	if _, err := b.pool.Exec(t.Context(), `ALTER TABLE bridge_builtin RENAME COLUMN secrets TO secrets_away`); err != nil {
		t.Fatal(err)
	}
	b.api.KickBuiltin()
	time.Sleep(500 * time.Millisecond)
	if _, err := b.pool.Exec(t.Context(), `ALTER TABLE bridge_builtin RENAME COLUMN secrets_away TO secrets`); err != nil {
		t.Fatal(err)
	}
	m := alice.myBuiltin().Bridge.Builtin
	if m.State != "running" || m.Note != nil {
		t.Fatalf("after a database hiccup %+v", m)
	}
	b.api.KickBuiltin()
	time.Sleep(200 * time.Millisecond)
	if m := alice.myBuiltin().Bridge.Builtin; m.State != "running" {
		t.Fatalf("later %+v", m)
	}
}
