// SPDX-License-Identifier: AGPL-3.0-or-later

package matrix

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"

	_ "github.com/jackc/pgx/v5/stdlib" // database/sql driver "pgx" for the worker's schema
	"maunium.net/go/mautrix"
	"maunium.net/go/mautrix/id"

	"hcpd/internal/bridgehost"
	"hcpd/internal/bridges/hcp"
	"hcpd/internal/bridges/matrix/mxid"
	"hcpd/internal/thirdparty"
)

// Version is the worker's protocol version.
const Version = "hcpd-matrix/1"

// worker runs every person's Matrix bridge in one process (spec §10.10):
// one Gateway each, sharing the connection pools, the database pool and
// the room-state store.
type worker struct {
	conn   *bridgehost.Conn
	log    *slog.Logger
	db     *sql.DB
	crypto *Crypto
	tr     http.RoundTripper
	api    string
	apiHC  *http.Client
	test   bool
	sync   time.Duration

	mu  sync.Mutex
	run map[string]*running
}

type running struct {
	gw     *Gateway
	msg    bridgehost.Msg
	cancel context.CancelFunc
	done   chan struct{}
}

// RunWorker is `hcpd bridge-worker matrix`: it reads control messages from
// in and answers on out until in closes (hcpd stops it) or ctx ends.
func RunWorker(ctx context.Context, in io.Reader, out io.Writer, log *slog.Logger) error {
	conn := bridgehost.NewConn(in, out)
	hello, err := conn.Recv()
	if err != nil {
		return fmt.Errorf("reading hello: %w", err)
	}
	if hello.Type != "hello" {
		return fmt.Errorf("expected hello, got %q", hello.Type)
	}
	w := &worker{conn: conn, log: log, test: hello.TestMode, run: map[string]*running{},
		sync: time.Duration(hello.SyncTimeout) * time.Millisecond}
	if w.sync <= 0 {
		w.sync = 30 * time.Second
	}
	switch {
	case strings.HasPrefix(hello.APISocket, "http://") || strings.HasPrefix(hello.APISocket, "https://"):
		if !hello.TestMode {
			return errors.New("hcpd's API must be its private socket")
		}
		w.api, w.apiHC = strings.TrimRight(hello.APISocket, "/")+"/v1", &http.Client{Transport: thirdparty.Transport(&http.Transport{Proxy: nil}), Timeout: 2 * time.Minute}
	default:
		w.api, w.apiHC = bridgehost.SocketAPI, bridgehost.SocketClient(hello.APISocket)
	}
	if w.db, err = sql.Open("pgx", hello.DBDSN); err != nil {
		return err
	}
	defer w.db.Close()
	w.db.SetMaxOpenConns(16)
	w.db.SetMaxIdleConns(4)
	w.db.SetConnMaxIdleTime(5 * time.Minute)
	if w.crypto, err = NewCrypto(ctx, w.db); err != nil {
		return fmt.Errorf("end-to-end encryption: %w", err)
	}
	w.tr = bridgehost.NewTransport(&bridgehost.Dialer{AllowLoopback: hello.TestMode})
	log.Info("Matrix bridge worker ready", "encryption", "on (goolm)")
	if err := conn.Send(&bridgehost.Msg{Type: "ready", Version: Version, Crypto: "goolm"}); err != nil {
		return err
	}
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	msgs := make(chan *bridgehost.Msg)
	go func() {
		defer close(msgs)
		for {
			m, err := conn.Recv()
			if err != nil {
				return
			}
			select {
			case msgs <- m:
			case <-ctx.Done():
				return
			}
		}
	}()
	var calls sync.WaitGroup
	for {
		select {
		case <-ctx.Done():
			w.stopAll()
			return ctx.Err()
		case m, ok := <-msgs:
			if !ok { // hcpd closed our stdin: stop cleanly
				w.stopAll()
				calls.Wait()
				return nil
			}
			switch m.Type {
			case "start":
				w.start(ctx, m)
			case "stop":
				w.stop(m.Bridge)
			case "ping":
				w.reply(m, nil, nil)
			case "login", "logout", "forget":
				calls.Add(1)
				go func() {
					defer calls.Done()
					w.call(ctx, m)
				}()
			}
		}
	}
}

func (w *worker) reply(m *bridgehost.Msg, err error, fill func(r *bridgehost.Msg)) {
	r := &bridgehost.Msg{Type: "result", ID: m.ID, Bridge: m.Bridge, OK: err == nil}
	if err != nil {
		var ce *callError
		if errors.As(err, &ce) {
			r.Error = &bridgehost.MsgError{Code: ce.code, Message: ce.msg}
			r.Hosts = ce.hosts
		} else {
			r.Error = &bridgehost.MsgError{Code: "bridge.unreachable", Message: err.Error()}
		}
	}
	if fill != nil && err == nil {
		fill(r)
	}
	if serr := w.conn.Send(r); serr != nil {
		w.log.Warn("answering hcpd failed", "err", serr)
	}
}

type callError struct {
	code, msg string
	hosts     []string
}

func (e *callError) Error() string { return e.msg }

func (w *worker) state(bridge, state, note string) {
	_ = w.conn.Send(&bridgehost.Msg{Type: "state", Bridge: bridge, State: state, Note: note})
}

// gateway builds a person's Gateway for a start or login message.
func (w *worker) gateway(ctx context.Context, m *bridgehost.Msg) (*Gateway, error) {
	if m.Scope == nil || m.Token == "" || m.Bridge == "" {
		return nil, errors.New("incomplete start message")
	}
	st, err := OpenStore(ctx, w.db, m.Bridge, m.Owner)
	if err != nil {
		return nil, err
	}
	bridge := m.Bridge
	cfg := Config{
		BridgeID:    bridge,
		Crypto:      w.crypto,
		HTTPClient:  bridgehost.ScopedClient(w.tr, *m.Scope, w.sync+time.Minute),
		SyncTimeout: w.sync,
		TestMode:    w.test,
		Log:         w.log.With("bridge", bridge),
		OnState:     func(state, note string) { w.state(bridge, state, note) },
	}
	if m.Catchup != nil {
		cfg.CatchupMaxAge = time.Duration(m.Catchup.MaxAgeSeconds) * time.Second
		cfg.Backfill = m.Catchup.MaxEvents
		cfg.NoCatchup = m.Catchup.MaxAgeSeconds == 0 || m.Catchup.MaxEvents == 0
	}
	h := hcp.New(w.api, m.Token, w.apiHC)
	g := New(cfg, h, st, w.db)
	return g, nil
}

// start runs (or re-runs) a person's bridge.
func (w *worker) start(ctx context.Context, m *bridgehost.Msg) {
	w.mu.Lock()
	old := w.run[m.Bridge]
	w.mu.Unlock()
	if old != nil {
		if sameStart(&old.msg, m) {
			return
		}
		w.stop(m.Bridge)
	}
	fail := func(err error) {
		w.log.Warn("starting a Matrix bridge failed", "bridge", m.Bridge, "err", err)
		w.state(m.Bridge, StateError, err.Error())
	}
	if m.Account == nil {
		fail(errors.New("not logged in"))
		return
	}
	g, err := w.gateway(ctx, m)
	if err != nil {
		fail(err)
		return
	}
	if sa := g.st.Account(); sa == nil || sa.DeviceID != m.Account.DeviceID || sa.UserID != m.Account.UserID {
		if err := g.st.SaveAccount(ctx, &Account{UserID: m.Account.UserID, DeviceID: m.Account.DeviceID,
			Homeserver: m.Account.Homeserver, Created: time.Now().UnixMilli()}); err != nil {
			fail(err)
			return
		}
	} else if sa.Homeserver != m.Account.Homeserver {
		sa.Homeserver = m.Account.Homeserver
		if err := g.st.SaveAccount(ctx, sa); err != nil {
			fail(err)
			return
		}
	}
	rctx, cancel := context.WithCancel(ctx)
	r := &running{gw: g, msg: *m, cancel: cancel, done: make(chan struct{})}
	w.mu.Lock()
	w.run[m.Bridge] = r
	w.mu.Unlock()
	go func() {
		defer close(r.done)
		defer func() {
			if v := recover(); v != nil {
				w.log.Error("a Matrix bridge panicked; stopping it", "bridge", m.Bridge, "panic", v)
				w.state(m.Bridge, StateError, "The bridge stopped after an internal error; it restarts with the worker.")
			}
		}()
		backoff := time.Second
		for rctx.Err() == nil {
			err := w.boot(rctx, g, m)
			if err == nil {
				break
			}
			w.state(m.Bridge, StateError, err.Error())
			select {
			case <-rctx.Done():
				return
			case <-time.After(backoff):
			}
			backoff = min(backoff*2, 5*time.Minute)
		}
		if rctx.Err() != nil {
			return
		}
		_ = g.Run(rctx)
	}()
}

// boot greets hcpd and starts the account.
func (w *worker) boot(ctx context.Context, g *Gateway, m *bridgehost.Msg) error {
	if _, err := g.Hello(ctx); err != nil {
		return fmt.Errorf("hcpd: %w", err)
	}
	if err := g.LoadRefused(ctx); err != nil {
		return fmt.Errorf("hcpd's third-party list: %w", err)
	}
	if err := g.checkHomeserver(m.Account.Homeserver, m.Account.UserID); err != nil {
		return err
	}
	return g.Start(ctx, Creds{AccessToken: m.Account.AccessToken, PickleKey: m.Account.PickleKey})
}

func sameStart(a, b *bridgehost.Msg) bool {
	if a.Token != b.Token || a.Owner != b.Owner || (a.Scope == nil) != (b.Scope == nil) || (a.Account == nil) != (b.Account == nil) {
		return false
	}
	if (a.Catchup == nil) != (b.Catchup == nil) || (a.Catchup != nil && *a.Catchup != *b.Catchup) {
		return false
	}
	if a.Scope != nil && (a.Scope.AllowRefused != b.Scope.AllowRefused || strings.Join(a.Scope.Hosts, ",") != strings.Join(b.Scope.Hosts, ",")) {
		return false
	}
	if a.Account != nil && (a.Account.UserID != b.Account.UserID || a.Account.DeviceID != b.Account.DeviceID ||
		a.Account.Homeserver != b.Account.Homeserver || a.Account.AccessToken != b.Account.AccessToken) {
		return false
	}
	return true
}

func (w *worker) stop(bridge string) {
	w.mu.Lock()
	r := w.run[bridge]
	delete(w.run, bridge)
	w.mu.Unlock()
	if r == nil {
		return
	}
	r.cancel()
	select {
	case <-r.done:
	case <-time.After(15 * time.Second):
		w.log.Warn("a Matrix bridge didn't stop in time", "bridge", bridge)
	}
	octx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	r.gw.ShowOffline(octx)
	cancel()
	r.gw.Close()
}

func (w *worker) stopAll() {
	w.mu.Lock()
	ids := make([]string, 0, len(w.run))
	for id := range w.run {
		ids = append(ids, id)
	}
	w.mu.Unlock()
	var wg sync.WaitGroup
	for _, id := range ids {
		wg.Add(1)
		go func() {
			defer wg.Done()
			w.stop(id)
		}()
	}
	wg.Wait()
}

func (w *worker) call(ctx context.Context, m *bridgehost.Msg) {
	ctx, cancel := context.WithTimeout(ctx, 3*time.Minute)
	defer cancel()
	switch m.Type {
	case "login":
		acct, err := w.login(ctx, m)
		w.reply(m, err, func(r *bridgehost.Msg) { r.Account = acct })
	case "logout":
		w.reply(m, w.logout(ctx, m), nil)
	case "forget":
		w.stop(m.Bridge)
		w.reply(m, ForgetBridge(ctx, w.db, m.Bridge), nil)
	}
}

// login logs a new device in for a person (Settings › Bridges). The
// password is used once and dropped; the access token goes back to hcpd,
// which seals it.
func (w *worker) login(ctx context.Context, m *bridgehost.Msg) (*bridgehost.Account, error) {
	l := m.Login
	if l == nil || l.User == "" || l.Password == "" || len(l.PickleKey) < 16 {
		return nil, &callError{code: "bad_request", msg: "a Matrix ID and password are required"}
	}
	kind, user, err := mxid.ParseTarget(l.User)
	if err != nil || kind != mxid.TargetUser {
		return nil, &callError{code: "bad_request", msg: "that isn't a Matrix ID: it looks like @alice:example.org"}
	}
	w.stop(m.Bridge)
	g, err := w.gateway(ctx, m)
	if err != nil {
		return nil, err
	}
	defer g.Close()
	if _, err := g.Hello(ctx); err != nil {
		return nil, fmt.Errorf("hcpd: %w", err)
	}
	if err := g.LoadRefused(ctx); err != nil {
		return nil, err
	}
	hs := strings.TrimRight(strings.TrimSpace(l.Homeserver), "/")
	if hs == "" {
		server := mxid.Server(user)
		if !m.Scope.InScope(serverHost(server)) {
			return nil, &callError{code: "bridge.reaches", msg: "the bridge must reach " + serverHost(server), hosts: []string{serverHost(server)}}
		}
		if hs, err = g.Discover(ctx, server); err != nil {
			return nil, &callError{code: "bad_request", msg: err.Error()}
		}
	}
	u, err := CheckHomeserverURL(hs, w.test)
	if err != nil {
		return nil, &callError{code: "bad_request", msg: err.Error()}
	}
	if !m.Scope.InScope(u.Hostname()) {
		return nil, &callError{code: "bridge.reaches", msg: "the bridge must reach " + u.Hostname(), hosts: []string{u.Hostname()}}
	}
	res, err := g.Login(ctx, hs, user, l.Password)
	l.Password = ""
	if err != nil {
		switch {
		case errors.Is(err, mautrix.MForbidden):
			return nil, &callError{code: "bridge.login", msg: "Matrix didn't accept that Matrix ID and password."}
		case errors.Is(err, bridgehost.ErrOutOfScope):
			return nil, &callError{code: "bridge.not_allowed", msg: err.Error()}
		case unreachable(err):
			return nil, &callError{code: "bridge.unreachable", msg: "The Matrix homeserver can't be reached: " + err.Error()}
		}
		return nil, &callError{code: "bridge.login", msg: "Matrix refused the login: " + err.Error()}
	}
	acct := &bridgehost.Account{UserID: res.UserID, DeviceID: res.DeviceID, Homeserver: res.Homeserver, AccessToken: res.AccessToken, PickleKey: l.PickleKey}
	// A new device: a fresh Olm account replaces any earlier one.
	if err := ForgetCrypto(ctx, w.db, m.Bridge); err != nil {
		return nil, err
	}
	if err := g.st.SaveAccount(ctx, &Account{UserID: res.UserID, DeviceID: res.DeviceID, Homeserver: res.Homeserver, Created: time.Now().UnixMilli()}); err != nil {
		return nil, err
	}
	if err := g.Start(ctx, Creds{AccessToken: res.AccessToken, PickleKey: l.PickleKey}); err != nil {
		w.logoutQuietly(ctx, g, res)
		return nil, fmt.Errorf("the new device's encryption couldn't start: %w", err)
	}
	if l.Recovery != "" {
		if err := g.Verify(ctx, strings.TrimSpace(l.Recovery)); err != nil {
			w.log.Info("cross-signing the new device failed", "bridge", m.Bridge, "err", err)
			l.Recovery = ""
			return acct, nil // logged in; hcpd notes that verification failed
		}
		acct.Verified = true
	}
	l.Recovery = ""
	return acct, nil
}

func (w *worker) logoutQuietly(ctx context.Context, g *Gateway, res *LoginResult) {
	cli, err := g.newClient(res.Homeserver, id.UserID(res.UserID), res.AccessToken)
	if err == nil {
		_, _ = cli.Logout(ctx)
	}
}

// logout logs the bridge's device out of Matrix and forgets the account's
// Olm state. Portals stay.
func (w *worker) logout(ctx context.Context, m *bridgehost.Msg) error {
	w.stop(m.Bridge)
	if m.Account != nil && m.Account.AccessToken != "" && m.Scope != nil {
		cl := bridgehost.ScopedClient(w.tr, *m.Scope, time.Minute)
		if _, err := url.Parse(m.Account.Homeserver); err == nil {
			cli, err := mautrix.NewClient(m.Account.Homeserver, id.UserID(m.Account.UserID), m.Account.AccessToken)
			if err == nil {
				cli.Client, cli.ExternalClient = cl, cl
				if _, err := cli.Logout(ctx); err != nil && !errors.Is(err, mautrix.MUnknownToken) {
					if unreachable(err) {
						return &callError{code: "bridge.unreachable", msg: "The Matrix homeserver can't be reached, so the device is still logged in. Try again later."}
					}
					w.log.Warn("Matrix logout", "bridge", m.Bridge, "err", err)
				}
			}
		}
	}
	if _, err := w.db.ExecContext(ctx, `DELETE FROM accounts WHERE bridge_id=$1`, m.Bridge); err != nil {
		return err
	}
	return ForgetCrypto(ctx, w.db, m.Bridge)
}
