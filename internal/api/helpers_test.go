// SPDX-License-Identifier: AGPL-3.0-or-later

package api_test

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/coder/websocket"
	"github.com/jackc/pgx/v5/pgxpool"

	"homewren/internal/api"
	"homewren/internal/config"
	"homewren/internal/hub"
	"homewren/internal/media"
	"homewren/internal/mirror"
	"homewren/internal/store"
	"homewren/migrations"
)

// Integration tests need DATABASE_URL pointing at a Postgres where the user may
// create databases. Each test gets a fresh database cloned from a migrated template.

var (
	adminURL string
	tmplName = fmt.Sprintf("homewren_test_template_%d", os.Getpid()) // per run: parallel runs must not share one
	dbSeq    atomic.Int64
)

func TestMain(m *testing.M) {
	if runTestWorker() { // builtin_test.go: homewren's host started this binary as its Matrix worker
		return
	}
	if len(os.Args) == 3 && os.Args[1] == "speech-worker" { // transcripts_test.go
		fakeSpeech(os.Args[2])
		return
	}
	adminURL = os.Getenv("DATABASE_URL")
	if adminURL == "" {
		fmt.Println("DATABASE_URL not set: skipping integration tests")
		os.Exit(0)
	}
	ctx := context.Background()
	admin, err := pgxpool.New(ctx, adminURL)
	if err != nil {
		panic(err)
	}
	admin.Exec(ctx, `DROP DATABASE IF EXISTS `+tmplName+` WITH (FORCE)`)
	if _, err := admin.Exec(ctx, `CREATE DATABASE `+tmplName); err != nil {
		panic(err)
	}
	tp, err := pgxpool.New(ctx, dbURL(tmplName))
	if err != nil {
		panic(err)
	}
	if err := store.Migrate(ctx, tp, migrations.FS); err != nil {
		panic(err)
	}
	tp.Close()
	code := m.Run()
	admin.Exec(ctx, `DROP DATABASE IF EXISTS `+tmplName+` WITH (FORCE)`)
	admin.Close()
	os.Exit(code)
}

func dbURL(name string) string {
	u, _ := url.Parse(adminURL)
	u.Path = "/" + name
	return u.String()
}

type env struct {
	t    *testing.T
	cfg  config.Config
	pool *pgxpool.Pool
	st   *store.Store
	srv  *httptest.Server
	disk *media.Disk
	api  *api.Server
	hub  *hub.Hub
}

// testHub is a hub whose presence changes go out quickly (spec §6.12).
func testHub() *hub.Hub {
	h := hub.New()
	h.Presence.SetTimings(20*time.Millisecond, 150*time.Millisecond, 300*time.Millisecond)
	return h
}

// runMirror runs a server's status mirror (spec §6.12) with short timings.
func runMirror(ctx context.Context, a *api.Server) {
	a.Mirror().SetTimings(mirror.Timings{Settle: 10 * time.Millisecond, Recheck: 100 * time.Millisecond, Sweep: 500 * time.Millisecond,
		Refresh: time.Minute, Retry: 100 * time.Millisecond, GiveUp: time.Minute, Cleanup: time.Hour})
	go a.Mirror().Run(ctx)
}

func newEnv(t *testing.T, opts ...func(*config.Config)) *env {
	t.Helper()
	ctx := context.Background()
	name := fmt.Sprintf("homewren_test_%d_%d", os.Getpid(), dbSeq.Add(1))
	admin, err := pgxpool.New(ctx, adminURL)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := admin.Exec(ctx, `CREATE DATABASE `+name+` TEMPLATE `+tmplName); err != nil {
		t.Fatal(err)
	}
	pool, err := pgxpool.New(ctx, dbURL(name))
	if err != nil {
		t.Fatal(err)
	}
	cfg := config.Config{DatabaseURL: dbURL(name), DataDir: t.TempDir(), AllowRegister: true, GroupLimit: 50, UploadMax: 26214400, AuthBurst: 1000, CORSOrigins: []string{"*"}, Insecure: true}
	for _, o := range opts {
		o(&cfg)
	}
	st := store.New(pool, cfg.Domain, cfg.GroupLimit)
	if cfg.AllowRegister {
		st.Defaults.Registration = "open"
	}
	st.Defaults.Bots = "everyone" // tests make bots as anyone; the server's default is admins
	disk, err := media.NewDisk(cfg.DataDir)
	if err != nil {
		t.Fatal(err)
	}
	e := &env{t: t, cfg: cfg, pool: pool, st: st, disk: disk}
	e.srv = httptest.NewUnstartedServer(nil)
	e.srv.Start()
	e.cfg.PublicURL = e.srv.URL
	st.FirstUserAdmin = true
	if err := st.Init(ctx, e.cfg.PublicURL); err != nil {
		t.Fatal(err)
	}
	e.hub = testHub()
	e.api = api.New(e.cfg, st, e.hub, disk)
	e.srv.Config.Handler = e.api
	mctx, stopMirror := context.WithCancel(ctx)
	runMirror(mctx, e.api)
	t.Cleanup(func() {
		stopMirror()
		e.srv.CloseClientConnections()
		e.srv.Close()
		pool.Close()
		admin.Exec(context.Background(), `DROP DATABASE IF EXISTS `+name+` WITH (FORCE)`)
		admin.Close()
	})
	return e
}

// --- a tiny API client ---

type client struct {
	e      *env
	token  string
	device string
	user   store.User
}

type apiErr struct {
	Status int
	Code   string
	Msg    string
}

func (e *env) raw(method, path, token string, body io.Reader, ctype string) (*http.Response, []byte) {
	e.t.Helper()
	req, err := http.NewRequest(method, e.srv.URL+path, body)
	if err != nil {
		e.t.Fatal(err)
	}
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	if ctype != "" {
		req.Header.Set("Content-Type", ctype)
	}
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		e.t.Fatal(err)
	}
	defer res.Body.Close()
	b, _ := io.ReadAll(res.Body)
	return res, b
}

// call does a JSON request and decodes into out; it returns the status and any protocol error.
func (e *env) call(method, path, token string, in, out any) (int, *apiErr) {
	e.t.Helper()
	var body io.Reader
	if in != nil {
		b, _ := json.Marshal(in)
		body = bytes.NewReader(b)
	}
	res, b := e.raw(method, path, token, body, "application/json")
	if res.StatusCode >= 400 {
		var eb struct {
			Error struct{ Code, Message string } `json:"error"`
		}
		json.Unmarshal(b, &eb)
		return res.StatusCode, &apiErr{res.StatusCode, eb.Error.Code, eb.Error.Message}
	}
	if out != nil && len(b) > 0 {
		if err := json.Unmarshal(b, out); err != nil {
			e.t.Fatalf("%s %s: decode %q: %v", method, path, b, err)
		}
	}
	return res.StatusCode, nil
}

func (c *client) call(method, path string, in, out any) (int, *apiErr) {
	c.e.t.Helper()
	return c.e.call(method, path, c.token, in, out)
}

// must fails the test on any error and returns the status.
func (c *client) must(method, path string, in, out any) int {
	c.e.t.Helper()
	st, err := c.call(method, path, in, out)
	if err != nil {
		c.e.t.Fatalf("%s %s: %d %s: %s", method, path, err.Status, err.Code, err.Msg)
	}
	return st
}

func (e *env) register(name string) {
	e.t.Helper()
	if _, err := e.call("POST", "/v1/auth/register", "", map[string]string{"username": name, "password": "password-" + name, "display_name": strings.ToUpper(name[:1]) + name[1:]}, nil); err != nil {
		e.t.Fatalf("register %s: %+v", name, err)
	}
}

func (e *env) login(name, device string) *client {
	e.t.Helper()
	var out struct {
		Token  string              `json:"token"`
		Device struct{ ID string } `json:"device"`
		User   store.User          `json:"user"`
	}
	if _, err := e.call("POST", "/v1/auth/login", "", map[string]string{"username": name, "password": "password-" + name, "device_name": device}, &out); err != nil {
		e.t.Fatalf("login %s: %+v", name, err)
	}
	return &client{e: e, token: out.Token, device: out.Device.ID, user: out.User}
}

// user registers and logs in one device.
func (e *env) user(name string) *client {
	e.register(name)
	return e.login(name, name+"-1")
}

func (c *client) direct(other *client) store.Conversation {
	var conv store.Conversation
	c.must("POST", "/v1/conversations", map[string]any{"type": "direct", "members": []string{other.user.Addr}}, &conv)
	return conv
}

func (c *client) group(title string, others ...*client) store.Conversation {
	addrs := []string{}
	for _, o := range others {
		addrs = append(addrs, o.user.Addr)
	}
	var conv store.Conversation
	c.must("POST", "/v1/conversations", map[string]any{"type": "group", "title": title, "members": addrs}, &conv)
	return conv
}

var txnN atomic.Int64

func (c *client) say(convID, text string) store.Message {
	c.e.t.Helper()
	var m store.Message
	c.must("POST", "/v1/conversations/"+convID+"/messages",
		map[string]any{"txn": fmt.Sprintf("t%d", txnN.Add(1)), "type": "msg.text", "body": map[string]string{"text": text}}, &m)
	return m
}

type eventsResp struct {
	Next   int64         `json:"next"`
	Events []store.Event `json:"events"`
}

func (c *client) poll(after int64, timeout int) eventsResp {
	c.e.t.Helper()
	var r eventsResp
	c.must("GET", fmt.Sprintf("/v1/events?after=%d&timeout=%d", after, timeout), nil, &r)
	return r
}

func (c *client) history(convID string) []store.Message {
	c.e.t.Helper()
	var r struct{ Messages []store.Message }
	c.must("GET", "/v1/conversations/"+convID+"/messages?limit=200", nil, &r)
	return r.Messages
}

func (c *client) search(q string) []store.Message {
	c.e.t.Helper()
	var r struct{ Messages []store.Message }
	c.must("GET", "/v1/search?q="+url.QueryEscape(q), nil, &r)
	return r.Messages
}

// --- WebSocket client ---

type wsClient struct {
	t    *testing.T
	c    *websocket.Conn
	ctx  context.Context
	stop context.CancelFunc
}

type frame struct {
	Op     string          `json:"op"`
	Next   int64           `json:"next"`
	Events []store.Event   `json:"events"`
	Event  json.RawMessage `json:"event"`
	Error  *struct{ Code string }
}

func (c *client) ws(after int64) *wsClient {
	c.e.t.Helper()
	ctx, stop := context.WithCancel(context.Background())
	u := "ws" + strings.TrimPrefix(c.e.srv.URL, "http") + "/v1/ws"
	conn, _, err := websocket.Dial(ctx, u, nil)
	if err != nil {
		c.e.t.Fatal(err)
	}
	w := &wsClient{t: c.e.t, c: conn, ctx: ctx, stop: stop}
	w.send(map[string]any{"op": "auth", "token": c.token})
	w.send(map[string]any{"op": "sync", "after": after})
	f := w.next(5 * time.Second) // the initial batch (possibly empty)
	if f.Op != "events" {
		c.e.t.Fatalf("expected initial events frame, got %+v", f)
	}
	c.e.t.Cleanup(w.close)
	return w
}

func (w *wsClient) send(v any) {
	b, _ := json.Marshal(v)
	if err := w.c.Write(w.ctx, websocket.MessageText, b); err != nil {
		w.t.Fatal(err)
	}
}

// next reads one frame or fails after d.
func (w *wsClient) next(d time.Duration) frame {
	w.t.Helper()
	f, ok := w.try(d)
	if !ok {
		w.t.Fatalf("no WebSocket frame within %v", d)
	}
	return f
}

func (w *wsClient) try(d time.Duration) (frame, bool) {
	ctx, cancel := context.WithTimeout(w.ctx, d)
	defer cancel()
	_, b, err := w.c.Read(ctx)
	if err != nil {
		return frame{}, false
	}
	var f frame
	if err := json.Unmarshal(b, &f); err != nil {
		w.t.Fatalf("bad frame %q", b)
	}
	return f, true
}

func (w *wsClient) close() {
	w.c.Close(websocket.StatusNormalClosure, "")
	w.stop()
}

func types(evs []store.Event) []string {
	out := make([]string, len(evs))
	for i, e := range evs {
		out[i] = e.Type
	}
	return out
}

func msgOf(t *testing.T, e store.Event) store.Message {
	t.Helper()
	var m store.Message
	if err := json.Unmarshal(e.Data, &m); err != nil {
		t.Fatal(err)
	}
	return m
}
