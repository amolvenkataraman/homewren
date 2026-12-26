// SPDX-License-Identifier: AGPL-3.0-or-later

package matrix

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"runtime/debug"
	"strings"
	"sync"
	"time"

	"maunium.net/go/mautrix"
	"maunium.net/go/mautrix/crypto/olm"
	"maunium.net/go/mautrix/id"

	"homewren/internal/bridgehost"
	"homewren/internal/bridges/hfcp"
	"homewren/internal/bridges/matrix/mxid"
	"homewren/internal/thirdparty"
)

// Version is the worker's protocol version.
const Version = "homewren-matrix/1"

// worker runs every person's Matrix bridge in one process (spec §10.10):
// one Gateway each, sharing the HTTP connection pools and the pool for the
// bridge's own tables. Everything of a person's encryption is their own (db.go).
type worker struct {
	conn  *bridgehost.Conn
	log   *slog.Logger
	db    *DB
	tr    http.RoundTripper
	api   string
	apiHC *http.Client
	test  bool
	sync  time.Duration

	mu   sync.Mutex
	run  map[string]*running
	tail map[string]chan struct{} // a bridge's last run, closed when it has ended
}

type running struct {
	msg    bridgehost.Msg
	cancel context.CancelFunc
	done   chan struct{}
}

// RunWorker is `homewren bridge-worker matrix`: it reads control messages from
// in and answers on out until in closes (homewren stops it) or ctx ends.
func RunWorker(ctx context.Context, in io.Reader, out io.Writer, log *slog.Logger) error {
	mautrix.OnPanic = func(what string, v any, stack []byte) {
		log.Error("panic in mautrix (contained)", "in", what, "panic", v, "stack", string(stack))
	}
	conn := bridgehost.NewConn(in, out)
	hello, err := conn.Recv()
	if err != nil {
		return fmt.Errorf("reading hello: %w", err)
	}
	if hello.Type != "hello" {
		return fmt.Errorf("expected hello, got %q", hello.Type)
	}
	w := &worker{conn: conn, log: log, test: hello.TestMode, run: map[string]*running{}, tail: map[string]chan struct{}{},
		sync: time.Duration(hello.SyncTimeout) * time.Millisecond}
	if w.sync <= 0 {
		w.sync = 30 * time.Second
	}
	switch {
	case strings.HasPrefix(hello.APISocket, "http://") || strings.HasPrefix(hello.APISocket, "https://"):
		if !hello.TestMode {
			return errors.New("homewren's API must be its private socket")
		}
		w.api, w.apiHC = strings.TrimRight(hello.APISocket, "/")+"/v1", &http.Client{Transport: thirdparty.Transport(&http.Transport{Proxy: nil}), Timeout: 2 * time.Minute}
	default:
		w.api, w.apiHC = bridgehost.SocketAPI, bridgehost.SocketClient(hello.APISocket)
	}
	if w.db, err = OpenDB(hello.DBDSN); err != nil {
		return err
	}
	defer w.db.Close()
	if err := w.db.Main.PingContext(ctx); err != nil {
		return fmt.Errorf("the bridge's database: %w", err)
	}
	if olm.Driver != "goolm" {
		return fmt.Errorf("no end-to-end encryption (Olm driver %q)", olm.Driver)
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
			if !ok { // homewren closed our stdin: stop cleanly
				w.stopAll()
				calls.Wait()
				return nil
			}
			switch m.Type {
			case "start":
				w.start(ctx, m)
			case "stop":
				w.halt(m.Bridge)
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
		w.log.Warn("answering homewren failed", "err", serr)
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
	st, err := OpenStore(ctx, w.db.Main, m.Bridge, m.Owner)
	if err != nil {
		return nil, err
	}
	bridge := m.Bridge
	cfg := Config{
		BridgeID:    bridge,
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
	h := hfcp.New(w.api, m.Token, w.apiHC)
	return New(cfg, h, st), nil
}

// start runs (or re-runs) a person's bridge. It never waits: the run it
// replaces ends on its own time, and the new one waits for that.
func (w *worker) start(ctx context.Context, m *bridgehost.Msg) {
	w.mu.Lock()
	defer w.mu.Unlock()
	if old := w.run[m.Bridge]; old != nil {
		if sameStart(&old.msg, m) {
			return
		}
		old.cancel()
	}
	before := w.tail[m.Bridge]
	rctx, cancel := context.WithCancel(ctx)
	r := &running{msg: *m, cancel: cancel, done: make(chan struct{})}
	w.run[m.Bridge], w.tail[m.Bridge] = r, r.done
	go func() {
		defer close(r.done)
		defer cancel()
		if before != nil {
			<-before
		}
		backoff := time.Second
		for rctx.Err() == nil {
			began := time.Now()
			err := w.runBridge(rctx, m)
			if rctx.Err() != nil {
				return
			}
			w.log.Warn("a Matrix bridge isn't running; trying again", "bridge", m.Bridge, "err", err, "in", backoff)
			w.state(m.Bridge, StateError, err.Error())
			if time.Since(began) > 10*time.Minute {
				backoff = time.Second
			}
			select {
			case <-rctx.Done():
				return
			case <-time.After(backoff):
			}
			backoff = min(backoff*2, 5*time.Minute)
		}
	}()
}

// runBridge starts a person's bridge and runs it until ctx ends or it
// can't go on. A panic is that bridge's error, nobody else's.
func (w *worker) runBridge(ctx context.Context, m *bridgehost.Msg) (err error) {
	defer func() {
		if v := recover(); v != nil {
			w.log.Error("panic in a Matrix bridge (contained)", "bridge", m.Bridge, "panic", v, "stack", string(debug.Stack()))
			err = errors.New("the bridge met an internal error; it is started again")
		}
	}()
	if m.Account == nil {
		return errors.New("not logged in")
	}
	g, err := w.gateway(ctx, m)
	if err != nil {
		return err
	}
	defer g.Close()
	acct := m.Account
	if sa := g.st.Account(); sa == nil || sa.DeviceID != acct.DeviceID || sa.UserID != acct.UserID {
		sa = &Account{UserID: acct.UserID, DeviceID: acct.DeviceID, Homeserver: acct.Homeserver, Created: time.Now().UnixMilli()}
		if err := g.st.SaveAccount(ctx, sa); err != nil {
			return err
		}
	} else if sa.Homeserver != acct.Homeserver {
		sa.Homeserver = acct.Homeserver
		if err := g.st.SaveAccount(ctx, sa); err != nil {
			return err
		}
	}
	cr, err := w.db.CryptoFor(ctx, m.Bridge, acct.DeviceID)
	if err != nil {
		return err
	}
	defer cr.Close()
	g.cfg.Crypto = cr
	if _, err := g.Hello(ctx); err != nil {
		return fmt.Errorf("homewren: %w", err)
	}
	if err := g.LoadRefused(ctx); err != nil {
		return fmt.Errorf("homewren's third-party list: %w", err)
	}
	if err := g.checkHomeserver(acct.Homeserver, acct.UserID); err != nil {
		return err
	}
	// From here on the device's keys change: the gateway it was imported
	// from, if any, can't take it back (importer.go, Undo).
	if err := g.st.MarkNow(ctx, markRan, acct.DeviceID); err != nil {
		return err
	}
	if err := g.Start(ctx, Creds{AccessToken: acct.AccessToken, PickleKey: acct.PickleKey}); err != nil {
		return err
	}
	err = g.Run(ctx)
	// Stopping: the account shows nothing for its owner any more (§6.12).
	octx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	g.ShowOffline(octx)
	return err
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
		a.Account.Homeserver != b.Account.Homeserver || a.Account.AccessToken != b.Account.AccessToken ||
		!bytes.Equal(a.Account.PickleKey, b.Account.PickleKey)) {
		return false
	}
	return true
}

// halt tells a person's bridge to stop, without waiting for it. It returns
// the channel that closes when it has (nil: it never ran).
func (w *worker) halt(bridge string) chan struct{} {
	w.mu.Lock()
	defer w.mu.Unlock()
	if r := w.run[bridge]; r != nil {
		r.cancel()
		delete(w.run, bridge)
	}
	return w.tail[bridge]
}

// stop stops a person's bridge and waits until it has stopped.
func (w *worker) stop(bridge string) {
	done := w.halt(bridge)
	if done == nil {
		return
	}
	select {
	case <-done:
	case <-time.After(15 * time.Second):
		w.log.Warn("a Matrix bridge didn't stop in time", "bridge", bridge)
	}
}

// runningDevice is the device a person's bridge runs as now, or "".
func (w *worker) runningDevice(bridge string) string {
	w.mu.Lock()
	defer w.mu.Unlock()
	if r := w.run[bridge]; r != nil && r.msg.Account != nil {
		return r.msg.Account.DeviceID
	}
	return ""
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
	defer func() {
		if v := recover(); v != nil {
			w.log.Error("panic answering homewren (contained)", "request", m.Type, "bridge", m.Bridge, "panic", v, "stack", string(debug.Stack()))
			w.reply(m, &callError{code: "internal", msg: "The bridge met an internal error."}, nil)
		}
	}()
	switch m.Type {
	case "login":
		acct, err := w.login(ctx, m)
		w.reply(m, err, func(r *bridgehost.Msg) { r.Account = acct })
	case "logout":
		w.reply(m, w.logout(ctx, m), nil)
	case "forget":
		w.stop(m.Bridge)
		if m.Account != nil { // log its device out first, if that can be done
			m.Force = true
			if err := w.logout(ctx, m); err != nil {
				w.log.Warn("logging a deleted bridge's device out failed", "bridge", m.Bridge, "err", err)
			}
		}
		w.reply(m, w.db.ForgetBridge(ctx, m.Bridge), nil)
	}
}

// login logs a new device in for a person (Settings › Bridges). The
// password is used once and dropped; the access token goes back to homewren,
// which seals it, then starts the bridge as the new device and logs the old
// one out. Until then the bridge runs on as the old device (m.Account), so a
// wrong password, or any later failure here, costs nothing.
func (w *worker) login(ctx context.Context, m *bridgehost.Msg) (*bridgehost.Account, error) {
	l := m.Login
	if l == nil || l.User == "" || l.Password == "" || len(l.PickleKey) < 16 {
		return nil, &callError{code: "bad_request", msg: "a Matrix ID and password are required"}
	}
	kind, user, err := mxid.ParseTarget(l.User)
	if err != nil || kind != mxid.TargetUser {
		return nil, &callError{code: "bad_request", msg: "that isn't a Matrix ID: it looks like @alice:example.org"}
	}
	g, err := w.gateway(ctx, m)
	if err != nil {
		return nil, err
	}
	defer g.Close()
	if _, err := g.Hello(ctx); err != nil {
		return nil, fmt.Errorf("homewren: %w", err)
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
	keep := ""
	if m.Account != nil {
		keep = m.Account.DeviceID
	}
	if dev := w.runningDevice(m.Bridge); dev != "" && dev != keep {
		w.stop(m.Bridge) // it runs as a device homewren no longer has
	}
	cr, err := w.db.SpareCrypto(ctx, m.Bridge, keep)
	if err == nil {
		defer cr.Close()
		g.cfg.Crypto = cr
		err = g.StartAs(ctx, &Account{UserID: res.UserID, DeviceID: res.DeviceID, Homeserver: res.Homeserver}, Creds{AccessToken: res.AccessToken, PickleKey: l.PickleKey})
	}
	if err != nil {
		w.logoutQuietly(ctx, g, res)
		_ = w.db.ForgetDevice(ctx, m.Bridge, res.DeviceID)
		return nil, fmt.Errorf("the new device's encryption couldn't start: %w", err)
	}
	if l.Recovery != "" {
		if err := g.Verify(ctx, strings.TrimSpace(l.Recovery)); err != nil {
			w.log.Info("cross-signing the new device failed", "bridge", m.Bridge, "err", err)
			l.Recovery = ""
			return acct, nil // logged in; homewren notes that verification failed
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

// logout logs a device out of Matrix and forgets its Olm state. Portals
// stay. The bridge stops if it runs as that device. If the homeserver can't
// be reached nothing is forgotten, and homewren starts the bridge again
// (bridgehost.Host.handle), unless m.Force asks to forget it anyway: a new
// login or a deleted bridge replaced it.
func (w *worker) logout(ctx context.Context, m *bridgehost.Msg) error {
	device := ""
	if m.Account != nil {
		device = m.Account.DeviceID
	}
	if device == "" || w.runningDevice(m.Bridge) == device {
		w.stop(m.Bridge)
	}
	var gone error
	if m.Account != nil && m.Account.AccessToken != "" && m.Scope != nil {
		cl := bridgehost.ScopedClient(w.tr, *m.Scope, time.Minute)
		cli, err := mautrix.NewClient(m.Account.Homeserver, id.UserID(m.Account.UserID), m.Account.AccessToken)
		if err == nil {
			cli.Client, cli.ExternalClient = cl, cl
			cli.ResponseSizeLimit = maxAnswer
			if _, err := cli.Logout(ctx); err != nil && !errors.Is(err, mautrix.MUnknownToken) {
				if unreachable(err) {
					gone = &callError{code: "bridge.unreachable", msg: "The Matrix homeserver can't be reached, so the device is still logged in. Try again later."}
				}
				w.log.Warn("Matrix logout", "bridge", m.Bridge, "err", err)
			}
		}
	}
	if gone != nil && !m.Force {
		return gone
	}
	if _, err := w.db.Main.ExecContext(ctx, `DELETE FROM accounts WHERE bridge_id=$1 AND ($2 = '' OR device_id=$2)`, m.Bridge, device); err != nil {
		return err
	}
	if err := w.db.ForgetDevice(ctx, m.Bridge, device); err != nil {
		return err
	}
	return gone
}
