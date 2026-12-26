// SPDX-License-Identifier: AGPL-3.0-or-later

package api

// Built-in bridges (spec §10.10). homewren runs the Matrix bridge itself, in a
// worker process started from its own binary (internal/bridgehost). Each
// person's Matrix bridge is still an ordinary §10 bridge with one owner,
// created in Settings › Bridges with a form: homewren computes the hosts it
// reaches from the account, logs it in through the worker (the password is
// used once, never stored), and keeps the access token and Olm pickle key
// sealed with the bridges key file. The admin turns each built-in network
// off (default), on for everyone, or on for chosen people.

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"net/url"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"

	"homewren/internal/bridgehost"
	"homewren/internal/bridges/matrix/mxid"
	"homewren/internal/herr"
	"homewren/internal/safe"
	"homewren/internal/store"
	"homewren/internal/thirdparty"
)

// builtinNet is a network homewren can bridge itself.
type builtinNet struct {
	Net       string `json:"net"`
	Name      string `json:"name"`
	Federated bool   `json:"federated"`
	About     string `json:"about"`
}

// builtinNets are the built-in networks. Every other bridge is external.
var builtinNets = []builtinNet{{
	Net: "matrix", Name: "Matrix", Federated: true,
	About: "Your own Matrix account, run by this server: its rooms and direct chats appear in the app, end-to-end encrypted rooms included.",
}}

func builtinByNet(net string) *builtinNet {
	for i := range builtinNets {
		if builtinNets[i].Net == net {
			return &builtinNets[i]
		}
	}
	return nil
}

// BuiltinOptions configures StartBuiltin.
type BuiltinOptions struct {
	Exe         string   // homewren's binary; default os.Executable
	Args        []string // worker arguments (tests)
	Env         []string // worker environment (tests)
	DSN         string   // DATABASE_URL
	SyncTimeout time.Duration
	Log         *slog.Logger
	// Crash-loop rule overrides (tests).
	CrashMax   int
	BackoffMin time.Duration
	BackoffMax time.Duration
}

// builtinState is the server's side of the built-in bridges.
type builtinState struct {
	on     bool
	why    string // when not on, for everyone
	detail string // when not on because starting failed: why, for admins
	sealer *bridgehost.Sealer
	hosts  map[string]*bridgehost.Host
	srv    *http.Server
	locks  sync.Map // bridge id → *sync.Mutex: one login or logout at a time
	log    *slog.Logger
}

// BridgesKeyFile is the sealing key for built-in bridges' secrets.
func BridgesKeyFile(dataDir string) string { return filepath.Join(dataDir, bridgehost.KeyFileName) }

// BridgesSocket is homewren's private API socket for its bridge worker.
func BridgesSocket(dataDir string) string { return filepath.Join(dataDir, "run", "bridges.sock") }

// StartBuiltin starts the built-in bridges' host: the private socket and a
// supervisor per network. Without a data directory built-in bridges stay
// unavailable. An error leaves them unavailable too, with the reason shown
// to admins; the server runs on without them.
func (s *Server) StartBuiltin(ctx context.Context, opt BuiltinOptions) (err error) {
	defer func() {
		if err != nil {
			s.builtin.why = "This server's built-in bridges couldn't start. An admin can see why in Settings › Bridges."
			s.builtin.detail = "Built-in bridges couldn't start, so none run (everything else does). Fix this and restart homewren: " + err.Error()
		}
	}()
	b := &s.builtin
	b.log = opt.Log
	if b.log == nil {
		b.log = slog.Default()
	}
	if s.cfg.DataDir == "" {
		b.why = "This server has no data directory (HOMEWREN_DATA_DIR), so it can't keep built-in bridges' keys."
		return nil
	}
	sealer, err := bridgehost.LoadSealer(BridgesKeyFile(s.cfg.DataDir))
	if err != nil {
		return err
	}
	sock := BridgesSocket(s.cfg.DataDir)
	l, err := bridgehost.Listen(sock)
	if err != nil {
		return fmt.Errorf("bridges socket: %w", err)
	}
	b.srv = &http.Server{Handler: s, ConnContext: bridgehost.MarkPrivate, ReadHeaderTimeout: 10 * time.Second}
	go func() {
		defer safe.Recover("built-in bridges socket")
		_ = b.srv.Serve(l)
	}()
	go func() {
		<-ctx.Done()
		sctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = b.srv.Shutdown(sctx)
	}()
	b.sealer = sealer
	b.hosts = map[string]*bridgehost.Host{}
	for _, n := range builtinNets {
		schema := "bridge_" + n.Net
		h := bridgehost.New(bridgehost.Config{
			Net: n.Net, Exe: opt.Exe, Args: opt.Args, Env: opt.Env, Socket: sock,
			DB: func(ctx context.Context) (bridgehost.DBAccess, error) {
				return bridgehost.PrepareDB(ctx, s.st.Pool, opt.DSN, schema)
			},
			AccountDB: func(ctx context.Context, acc bridgehost.DBAccess, bridgeID string) error {
				return bridgehost.PrepareAccount(ctx, s.st.Pool, acc, schema, bridgeID)
			},
			TestMode: s.cfg.Insecure, SyncTimeout: opt.SyncTimeout, Log: b.log,
			CrashMax: opt.CrashMax, BackoffMin: opt.BackoffMin, BackoffMax: opt.BackoffMax,
		}, builtinSource{s})
		b.hosts[n.Net] = h
		go safe.Loop(ctx, "built-in bridge host "+n.Net, h.Run) // a panic restarts the supervisor, never homewren
	}
	s.st.SetBuiltinState(func(br *store.Bridge) (string, string) {
		h := b.hosts[br.Builtin.Module]
		if h == nil {
			return "", ""
		}
		if st := h.Status(); st.State == bridgehost.WorkerPaused {
			return "paused", st.Note
		}
		return h.BridgeState(br.ID)
	})
	b.on = true
	b.log.Info("built-in bridges ready", "networks", len(builtinNets), "socket", sock)
	return nil
}

// kickBuiltin asks the hosts to compare what runs with what should.
func (s *Server) kickBuiltin() {
	for _, h := range s.builtin.hosts {
		h.Kick()
	}
}

const noteSealed = "Its saved login doesn't open with this server's bridges key. Log in again."

// builtinSource is the Server as the hosts' Source.
type builtinSource struct{ s *Server }

func (src builtinSource) Wants(ctx context.Context, net string) ([]bridgehost.Want, error) {
	s := src.s
	modes, err := s.st.BuiltinModes(ctx)
	if err != nil {
		return nil, err
	}
	m := store.BuiltinModeOf(modes, net)
	var out []bridgehost.Want
	for _, b := range s.st.BuiltinBridges(net) {
		if !b.Usable() || b.Owner == nil {
			continue
		}
		w := bridgehost.Want{Bridge: b.ID, Owner: *b.Owner, Scope: scopeOf(b),
			Catchup: bridgehost.Catchup{MaxAgeSeconds: m.CatchupMaxAge, MaxEvents: m.CatchupMaxEvents}}
		if b.Builtin.Device != nil && b.Builtin.Server != nil {
			acct, err := s.openAccount(ctx, b)
			var bad *badSecretError
			if err != nil && !errors.As(err, &bad) {
				// The database didn't answer: nothing is known about any
				// bridge now. What runs keeps running, and the host asks again.
				return nil, fmt.Errorf("reading bridge %s's saved login: %w", b.ID, err)
			}
			if err != nil {
				if b.Builtin.Note == nil || *b.Builtin.Note != noteSealed {
					s.builtin.log.Warn("a built-in bridge's secrets don't open", "bridge", b.ID, "err", err)
					_ = s.st.SetBuiltinNote(ctx, b.ID, noteSealed)
				}
				continue
			}
			w.Account = acct
		}
		out = append(out, w)
	}
	return out, nil
}

func (src builtinSource) Token(ctx context.Context, bridgeID string) (string, error) {
	tok, hash, err := newBridgeToken()
	if err != nil {
		return "", err
	}
	nb, err := src.s.st.SetBridgeToken(ctx, bridgeID, hash)
	if err != nil {
		return "", err
	}
	src.s.hub.KillDevice(nb.UserID, nb.DeviceID) // the old token's feed ends
	return tok, nil
}

func (src builtinSource) State(bridgeID, state, note string) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	switch state {
	case "running":
		_ = src.s.st.SetBuiltinNote(ctx, bridgeID, "")
	case "error":
		_ = src.s.st.SetBuiltinNote(ctx, bridgeID, note)
	}
}

func scopeOf(b *store.Bridge) bridgehost.Scope {
	sc := bridgehost.Scope{AllowRefused: b.AllowRefused, Hosts: []string{}}
	for _, r := range b.Reaches {
		sc.Hosts = append(sc.Hosts, r.Host)
	}
	return sc
}

// Sealed secrets' fields.
const (
	secretToken  = "access_token"
	secretPickle = "pickle_key"
)

// badSecretError: a saved secret is there but doesn't open with bridges.key.
type badSecretError struct{ err error }

func (e *badSecretError) Error() string { return e.err.Error() }
func (e *badSecretError) Unwrap() error { return e.err }

// openAccount unseals a bridge's account. A badSecretError means only a new
// login helps; any other error is the database's and may pass.
func (s *Server) openAccount(ctx context.Context, b *store.Bridge) (*bridgehost.Account, error) {
	sec, err := s.st.BuiltinSecrets(ctx, b.ID)
	if err != nil {
		return nil, err
	}
	tok, err := s.builtin.sealer.Open(b.ID, secretToken, sec[secretToken])
	if err != nil {
		return nil, &badSecretError{err}
	}
	pk, err := s.builtin.sealer.Open(b.ID, secretPickle, sec[secretPickle])
	if err != nil {
		return nil, &badSecretError{err}
	}
	return &bridgehost.Account{UserID: *b.Builtin.Account, DeviceID: *b.Builtin.Device, Homeserver: *b.Builtin.Server,
		AccessToken: string(tok), PickleKey: pk, Verified: b.Builtin.Verified}, nil
}

// --- the admin's switch ---

type builtinAdminView struct {
	builtinNet
	Mode   string          `json:"mode"`
	People []builtinPerson `json:"people"`
	// Catch-up after an outage (spec §10.8): seconds back, events a room.
	CatchupMaxAge    int                `json:"catchup_max_age"`
	CatchupMaxEvents int                `json:"catchup_max_events"`
	Worker           *bridgehost.Status `json:"worker"`
	Count            int                `json:"bridges"`
	Why              string             `json:"unavailable,omitempty"`
}

type builtinPerson struct {
	Addr        string `json:"addr"`
	DisplayName string `json:"display_name"`
}

func (s *Server) builtinAdminView(ctx context.Context, n *builtinNet, modes map[string]store.BuiltinMode) (builtinAdminView, error) {
	m := store.BuiltinModeOf(modes, n.Net)
	v := builtinAdminView{builtinNet: *n, Mode: m.Mode, People: []builtinPerson{}, Why: s.builtin.why,
		CatchupMaxAge: m.CatchupMaxAge, CatchupMaxEvents: m.CatchupMaxEvents}
	if s.builtin.detail != "" {
		v.Why = s.builtin.detail
	}
	if len(m.People) > 0 {
		us, err := s.st.UsersByID(ctx, m.People)
		if err != nil {
			return v, err
		}
		for _, u := range us {
			v.People = append(v.People, builtinPerson{u.Addr, u.DisplayName})
		}
	}
	if h := s.builtin.hosts[n.Net]; h != nil {
		st := h.Status()
		v.Worker = &st
	}
	v.Count = len(s.st.BuiltinBridges(n.Net))
	return v, nil
}

func (s *Server) adminBuiltin(w http.ResponseWriter, r *http.Request) {
	modes, err := s.st.BuiltinModes(r.Context())
	if err != nil {
		herr.Write(w, err)
		return
	}
	out := []builtinAdminView{}
	for i := range builtinNets {
		v, err := s.builtinAdminView(r.Context(), &builtinNets[i], modes)
		if err != nil {
			herr.Write(w, err)
			return
		}
		out = append(out, v)
	}
	writeJSON(w, 200, out)
}

func (s *Server) adminBuiltinNet(w http.ResponseWriter, r *http.Request) (*builtinNet, bool) {
	n := builtinByNet(r.PathValue("net"))
	if n == nil {
		herr.Write(w, herr.NotFoundf("no such built-in network"))
		return nil, false
	}
	return n, true
}

func (s *Server) writeBuiltinNet(w http.ResponseWriter, r *http.Request, n *builtinNet) {
	modes, err := s.st.BuiltinModes(r.Context())
	if err != nil {
		herr.Write(w, err)
		return
	}
	v, err := s.builtinAdminView(r.Context(), n, modes)
	if err != nil {
		herr.Write(w, err)
		return
	}
	writeJSON(w, 200, v)
}

// adminSetBuiltin is PATCH /admin/bridges/builtin/{net} {mode?, people?,
// catchup_max_age?, catchup_max_events?}.
func (s *Server) adminSetBuiltin(w http.ResponseWriter, r *http.Request) {
	n, ok := s.adminBuiltinNet(w, r)
	if !ok {
		return
	}
	var req struct {
		Mode             *string   `json:"mode"`
		People           *[]string `json:"people"`
		CatchupMaxAge    *int      `json:"catchup_max_age"`
		CatchupMaxEvents *int      `json:"catchup_max_events"`
	}
	if err := readJSON(w, r, &req); err != nil {
		herr.Write(w, err)
		return
	}
	up := store.BuiltinUpdate{Mode: req.Mode, CatchupMaxAge: req.CatchupMaxAge, CatchupMaxEvents: req.CatchupMaxEvents}
	if req.People != nil {
		up.People = []string{}
		for _, a := range *req.People {
			u, err := s.st.OwnerFor(r.Context(), a)
			if err != nil {
				herr.Write(w, err)
				return
			}
			if !slices.Contains(up.People, u.ID) {
				up.People = append(up.People, u.ID)
			}
		}
	}
	before := s.st.BuiltinBridges(n.Net)
	if err := s.st.SetBuiltinMode(r.Context(), n.Net, up); err != nil {
		herr.Write(w, err)
		return
	}
	// Bridges that stopped working: their feeds end (their accounts stay).
	for _, b := range before {
		if nb := s.st.BridgeByID(b.ID); nb != nil && b.Usable() && !nb.Usable() {
			s.hub.KillDevice(nb.UserID, nb.DeviceID)
		}
	}
	s.kickBuiltin()
	s.writeBuiltinNet(w, r, n)
}

// adminRestartBuiltin is POST /admin/bridges/builtin/{net}/restart.
func (s *Server) adminRestartBuiltin(w http.ResponseWriter, r *http.Request) {
	n, ok := s.adminBuiltinNet(w, r)
	if !ok {
		return
	}
	if h := s.builtin.hosts[n.Net]; h != nil {
		h.Restart()
	}
	s.writeBuiltinNet(w, r, n)
}

// --- a person's built-in bridges ---

type builtinMineView struct {
	builtinNet
	Available bool          `json:"available"`
	Why       string        `json:"why,omitempty"`
	Bridge    *store.Bridge `json:"bridge"`
}

// myBuiltin is GET /me/bridges/builtin: the built-in networks, whether the
// admin turned each on for the caller, and their bridge for it.
func (s *Server) myBuiltin(w http.ResponseWriter, r *http.Request) {
	me := principal(r).User
	modes, err := s.st.BuiltinModes(r.Context())
	if err != nil {
		herr.Write(w, err)
		return
	}
	out := []builtinMineView{}
	for _, n := range builtinNets {
		v := builtinMineView{builtinNet: n}
		switch {
		case !s.builtin.on:
			v.Why = s.builtin.why
			if v.Why == "" {
				v.Why = "This server doesn't run built-in bridges."
			}
		case !store.BuiltinModeOf(modes, n.Net).Allowed(me.ID):
			v.Why = "An admin hasn't turned on the built-in " + n.Name + " bridge for you."
		default:
			v.Available = true
		}
		if b := s.st.BridgeOfOwner(me.ID, n.Net); b != nil && b.Builtin != nil {
			v.Bridge = s.st.Live(b)
		}
		out = append(out, v)
	}
	writeJSON(w, 200, out)
}

// builtinCreateFields are POST /me/bridges' fields for a built-in bridge.
type builtinCreateFields struct {
	Builtin    string `json:"builtin"`    // the network: "matrix"
	Account    string `json:"account"`    // @alice:example.org
	Homeserver string `json:"homeserver"` // optional: its client API URL
}

// builtinReaches returns the hosts a Matrix account reaches: its server
// name (discovery, and the server holding the account) and its client API.
func builtinReaches(account, homeserver string, testMode bool) ([]string, error) {
	kind, user, err := mxid.ParseTarget(strings.TrimSpace(account))
	if err != nil || kind != mxid.TargetUser {
		return nil, herr.BadRequestf("account is a Matrix ID, such as @alice:example.org")
	}
	hosts := []string{hostOnly(mxid.Server(user))}
	if homeserver != "" {
		u, err := url.Parse(strings.TrimSpace(homeserver))
		if err != nil || u.Host == "" {
			return nil, herr.BadRequestf("homeserver is a URL, such as https://matrix.example.org")
		}
		if u.Scheme != "https" && !(testMode && u.Scheme == "http" && isLoopback(u.Hostname())) {
			return nil, herr.BadRequestf("the homeserver address must start with https://: Matrix logins and messages never cross the network unencrypted")
		}
		if h := strings.ToLower(u.Hostname()); !slices.Contains(hosts, h) {
			hosts = append(hosts, h)
		}
	}
	for _, h := range hosts {
		if e, ok := thirdparty.Match(h); ok && e.Action == thirdparty.Refuse && e.Level == thirdparty.Compromised {
			return nil, herr.New(herr.BridgeNotAllowed, h+" is on HFCP's refused list ("+e.Category+", spec §5.4): a bridge there would show that company everything.")
		}
	}
	return hosts, nil
}

func hostOnly(server string) string {
	if h, _, err := net.SplitHostPort(server); err == nil {
		return strings.ToLower(strings.Trim(h, "[]"))
	}
	return strings.ToLower(server)
}

func isLoopback(h string) bool {
	if strings.EqualFold(h, "localhost") {
		return true
	}
	ip := net.ParseIP(h)
	return ip != nil && ip.IsLoopback()
}

// createBuiltin is POST /me/bridges with "builtin": the person's built-in
// bridge, not yet logged in. An admin creating their own may approve a
// refused host (matrix.org) in the same step (allow_refused).
func (s *Server) createBuiltin(w http.ResponseWriter, r *http.Request, owner store.User, req *bridgeCreateReq, approve bool) {
	n := builtinByNet(req.Builtin)
	if n == nil {
		herr.Write(w, herr.BadRequestf("there is no built-in "+req.Builtin+" bridge"))
		return
	}
	if !s.builtin.on {
		herr.Write(w, herr.New(herr.BridgeNotAllowed, s.builtin.why))
		return
	}
	modes, err := s.st.BuiltinModes(r.Context())
	if err != nil {
		herr.Write(w, err)
		return
	}
	if !store.BuiltinModeOf(modes, n.Net).Allowed(owner.ID) {
		herr.Write(w, herr.New(herr.BridgeNotAllowed, "An admin hasn't turned on the built-in "+n.Name+" bridge for you."))
		return
	}
	if req.Net != "" && req.Net != n.Net || len(req.Reaches) > 0 || req.Features != nil || req.Transport != "" {
		herr.Write(w, herr.BadRequestf("a built-in bridge takes builtin, account, homeserver, and optionally name and about"))
		return
	}
	hosts, err := builtinReaches(req.Account, req.Homeserver, s.cfg.Insecure)
	if err != nil {
		herr.Write(w, err)
		return
	}
	fed := n.Federated
	in := store.BridgeInput{Net: n.Net, Name: req.Name, About: req.About, Federated: &fed, Reaches: hosts}
	if in.Name == "" {
		in.Name = n.Name
	}
	_, user, _ := mxid.ParseTarget(strings.TrimSpace(req.Account))
	b, err := s.st.CreateBuiltinBridge(r.Context(), owner, in, n.Net, user, strings.TrimRight(strings.TrimSpace(req.Homeserver), "/"), approve)
	if err != nil {
		herr.Write(w, err)
		return
	}
	s.kickBuiltin()
	writeJSON(w, http.StatusCreated, map[string]any{"bridge": s.st.Live(b)})
}

func (s *Server) builtinLock(id string) *sync.Mutex {
	m, _ := s.builtin.locks.LoadOrStore(id, &sync.Mutex{})
	return m.(*sync.Mutex)
}

func (s *Server) myBuiltinTarget(w http.ResponseWriter, r *http.Request) (*store.Bridge, *bridgehost.Host, bool) {
	b, ok := s.bridgeTarget(w, r, false)
	if !ok {
		return nil, nil, false
	}
	if b.Builtin == nil {
		herr.Write(w, herr.BadRequestf("this isn't a built-in bridge: it logs in by itself"))
		return nil, nil, false
	}
	h := s.builtin.hosts[b.Builtin.Module]
	if h == nil {
		herr.Write(w, herr.New(herr.BridgeOffline, "This server doesn't run built-in bridges now."))
		return nil, nil, false
	}
	return b, h, true
}

func callErr(m *bridgehost.Msg, err error) error {
	if err != nil {
		if errors.Is(err, bridgehost.ErrWorkerDown) {
			return herr.New(herr.BridgeOffline, "The bridge worker isn't running: "+err.Error())
		}
		return herr.New(herr.BridgeOffline, "The bridge worker didn't answer in time.")
	}
	if m.OK {
		return nil
	}
	if m.Error == nil {
		return herr.New(herr.Internal, "the bridge worker failed")
	}
	switch m.Error.Code {
	case herr.BadRequest, herr.BridgeLogin, herr.BridgeNotAllowed, herr.BridgeUnreachable, herr.BridgePending:
		return herr.New(m.Error.Code, m.Error.Message)
	case herr.TransportThirdParty:
		// The Matrix side is refused, not this server: apps treat
		// transport.third_party as "the server itself is refused".
		return herr.New(herr.BridgeNotAllowed, m.Error.Message)
	}
	return herr.New(herr.BridgeUnreachable, m.Error.Message)
}

// builtinLogin is POST /me/bridges/{id}/login {password, homeserver?,
// recovery?}: log the person's account in as a new device. The password
// lives in this request and the worker's memory only.
func (s *Server) builtinLogin(w http.ResponseWriter, r *http.Request) {
	b, h, ok := s.myBuiltinTarget(w, r)
	if !ok {
		return
	}
	var req struct {
		Password   string `json:"password"`
		Homeserver string `json:"homeserver"`
		Recovery   string `json:"recovery"`
	}
	if err := readJSON(w, r, &req); err != nil {
		herr.Write(w, err)
		return
	}
	defer func() { req.Password, req.Recovery = "", "" }()
	if req.Password == "" {
		herr.Write(w, herr.BadRequestf("password is required"))
		return
	}
	mu := s.builtinLock(b.ID)
	mu.Lock()
	defer mu.Unlock()
	ctx, cancel := context.WithTimeout(r.Context(), 3*time.Minute)
	defer cancel()
	if b = s.st.BridgeByID(b.ID); b == nil || b.Deleted {
		herr.Write(w, herr.NotFoundf("no such bridge"))
		return
	}
	if b.Builtin.Account == nil {
		herr.Write(w, herr.BadRequestf("this bridge has no account: delete it and add it again"))
		return
	}
	user := *b.Builtin.Account
	// The homeserver given now, else the one given at setup or found at
	// the last login (else the worker discovers it).
	if req.Homeserver == "" && b.Builtin.Server != nil {
		req.Homeserver = *b.Builtin.Server
	}
	// The login's hosts: the account's, and the homeserver given now.
	if req.Homeserver != "" {
		hosts, err := builtinReaches(user, req.Homeserver, s.cfg.Insecure)
		if err != nil {
			herr.Write(w, err)
			return
		}
		if nb, err := s.addReaches(ctx, b, hosts); err != nil {
			herr.Write(w, err)
			return
		} else {
			b = nb
		}
	}
	if e := b.UseErr(); e != nil {
		herr.Write(w, e)
		return
	}
	// A new login replaces the old device, which runs on until the new one
	// is logged in and saved: a wrong password costs nothing.
	var old *bridgehost.Account
	var lost string
	if b.Builtin.Device != nil {
		var err error
		var bad *badSecretError
		if old, err = s.openAccount(ctx, b); err != nil && !errors.As(err, &bad) {
			herr.Write(w, err)
			return
		}
		if bad != nil { // nothing here can sign it out any more
			lost = *b.Builtin.Device
		}
	}
	pickle := make([]byte, 32)
	if _, err := rand.Read(pickle); err != nil {
		herr.Write(w, err)
		return
	}
	var res *bridgehost.Msg
	for try := 0; ; try++ {
		sc := scopeOf(b)
		m, err := h.Call(ctx, &bridgehost.Msg{Type: "login", Bridge: b.ID, Owner: *b.Owner, Scope: &sc, Account: old,
			Login: &bridgehost.Login{User: user, Homeserver: req.Homeserver, Password: req.Password, Recovery: req.Recovery, PickleKey: pickle}})
		if err == nil && !m.OK && m.Error != nil && m.Error.Code == "bridge.reaches" && len(m.Hosts) > 0 && try == 0 {
			// Discovery named another host: it joins the bridge's reaches
			// (an admin approves it first if it is refused).
			for _, hst := range m.Hosts {
				if e, ok := thirdparty.Match(hst); ok && e.Action == thirdparty.Refuse && e.Level == thirdparty.Compromised {
					herr.Write(w, herr.New(herr.BridgeNotAllowed, hst+" is on HFCP's refused list ("+e.Category+", spec §5.4)."))
					return
				}
			}
			nb, err := s.addReaches(ctx, b, m.Hosts)
			if err != nil {
				herr.Write(w, err)
				return
			}
			b = nb
			if e := b.UseErr(); e != nil {
				herr.Write(w, e)
				return
			}
			continue
		}
		if err := callErr(m, err); err != nil {
			herr.Write(w, err)
			return
		}
		res = m
		break
	}
	a := res.Account
	if a == nil || a.AccessToken == "" {
		herr.Write(w, herr.New(herr.Internal, "the bridge worker returned no account"))
		return
	}
	// Discovery may have named a homeserver host the bridge must reach.
	if u, err := url.Parse(a.Homeserver); err == nil && u.Hostname() != "" && !scopeOf(b).InScope(u.Hostname()) {
		if nb, err := s.addReaches(ctx, b, []string{strings.ToLower(u.Hostname())}); err == nil {
			b = nb
		}
	}
	sealed := map[string]string{
		secretToken:  s.builtin.sealer.Seal(b.ID, secretToken, []byte(a.AccessToken)),
		secretPickle: s.builtin.sealer.Seal(b.ID, secretPickle, pickle),
	}
	if err := s.st.SetBuiltinAccount(ctx, b.ID, &store.BuiltinAccount{Account: a.UserID, Server: a.Homeserver, Device: a.DeviceID, Secrets: sealed, Verified: a.Verified}); err != nil {
		// The old device is still the bridge's: take the new one back.
		s.replaceDevice(b, h, a)
		herr.Write(w, err)
		return
	}
	a.AccessToken = ""
	s.kickBuiltin()
	if old != nil && old.DeviceID != a.DeviceID {
		s.replaceDevice(b, h, old)
	}
	out := map[string]any{"bridge": s.st.Live(s.st.BridgeByID(b.ID))}
	switch {
	case req.Recovery != "" && !a.Verified:
		out["warning"] = "Logged in, but the recovery key or passphrase didn't verify the new device. Verify it from another Matrix app, or log in again with the right key."
	case !a.Verified:
		out["warning"] = "Logged in. Without a recovery key or passphrase the new device isn't verified: other Matrix apps may mark it, and older encrypted messages stay unreadable here. Verify it from another Matrix app, or log in again with the key."
	}
	if lost != "" {
		w, _ := out["warning"].(string)
		out["warning"] = strings.TrimSpace(w + " The session from before, " + lost + ", is still signed in on your account: remove it in another Matrix app.")
	}
	writeJSON(w, 200, out)
}

// addReaches adds hosts to a built-in bridge's reaches. Approval of
// refused hosts stays only if the new ones aren't refused.
func (s *Server) addReaches(ctx context.Context, b *store.Bridge, hosts []string) (*store.Bridge, error) {
	cur := []string{}
	for _, r := range b.Reaches {
		cur = append(cur, r.Host)
	}
	changed := false
	approve := b.AllowRefused
	for _, h := range hosts {
		h = strings.ToLower(h)
		if slices.Contains(cur, h) {
			continue
		}
		cur = append(cur, h)
		changed = true
		if e, ok := thirdparty.Match(h); ok && e.Action == thirdparty.Refuse {
			approve = false
		}
	}
	if !changed {
		return b, nil
	}
	sort.Strings(cur[1:])
	return s.st.SetBuiltinReaches(ctx, b.ID, cur, approve)
}

// replaceDevice logs a device the bridge no longer uses out, best effort:
// the worker forgets its keys either way.
func (s *Server) replaceDevice(b *store.Bridge, h *bridgehost.Host, a *bridgehost.Account) {
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	sc := scopeOf(b)
	res, err := h.Call(ctx, &bridgehost.Msg{Type: "logout", Bridge: b.ID, Account: a, Scope: &sc, Force: true})
	if err := callErr(res, err); err != nil {
		s.builtin.log.Warn("logging a replaced Matrix device out failed; its owner can remove it in another Matrix app", "bridge", b.ID, "device", a.DeviceID, "err", err)
	}
}

// builtinLogoutDevice logs the bridge's device out of the network and
// forgets its secrets.
func (s *Server) builtinLogoutDevice(ctx context.Context, b *store.Bridge, h *bridgehost.Host) error {
	m := &bridgehost.Msg{Type: "logout", Bridge: b.ID}
	if b.Builtin.Device != nil {
		acct, err := s.openAccount(ctx, b)
		var bad *badSecretError
		switch {
		case err == nil:
			sc := scopeOf(b)
			m.Account, m.Scope = acct, &sc
		case !errors.As(err, &bad):
			return err // the database: try again, or the device would stay logged in unseen
		}
	}
	res, err := h.Call(ctx, m)
	if err := callErr(res, err); err != nil {
		return err
	}
	if err := s.st.SetBuiltinAccount(ctx, b.ID, nil); err != nil {
		return err
	}
	s.kickBuiltin()
	return nil
}

// builtinLogout is POST /me/bridges/{id}/logout: the device leaves the
// person's Matrix account; portals stay, waiting for a new login.
func (s *Server) builtinLogout(w http.ResponseWriter, r *http.Request) {
	b, h, ok := s.myBuiltinTarget(w, r)
	if !ok {
		return
	}
	mu := s.builtinLock(b.ID)
	mu.Lock()
	defer mu.Unlock()
	ctx, cancel := context.WithTimeout(r.Context(), 2*time.Minute)
	defer cancel()
	if b.Builtin.Device == nil {
		writeJSON(w, 200, map[string]any{"bridge": s.st.Live(b)})
		return
	}
	if err := s.builtinLogoutDevice(ctx, b, h); err != nil {
		herr.Write(w, err)
		return
	}
	writeJSON(w, 200, map[string]any{"bridge": s.st.Live(s.st.BridgeByID(b.ID))})
}

// builtinTeardown runs before a built-in bridge is deleted: its device is
// logged out (best effort) and the worker forgets its state.
func (s *Server) builtinTeardown(ctx context.Context, b *store.Bridge) {
	h := s.builtin.hosts[b.Builtin.Module]
	if h == nil {
		return
	}
	ctx, cancel := context.WithTimeout(ctx, 2*time.Minute)
	defer cancel()
	m := &bridgehost.Msg{Type: "forget", Bridge: b.ID}
	if b.Builtin.Device != nil {
		if acct, err := s.openAccount(ctx, b); err == nil {
			sc := scopeOf(b)
			m.Account, m.Scope = acct, &sc
		} else {
			s.builtin.log.Warn("a deleted bridge's device can't be logged out", "bridge", b.ID, "err", err)
		}
	}
	res, err := h.Call(ctx, m)
	if err := callErr(res, err); err != nil {
		s.builtin.log.Warn("the worker couldn't forget a deleted bridge's state", "bridge", b.ID, "err", err)
	}
}

// builtinRoutes registers the built-in bridges' endpoints.
func (s *Server) builtinRoutes(a func(http.HandlerFunc) http.HandlerFunc) {
	m := s.mux
	m.HandleFunc("GET /v1/admin/bridges/builtin", a(s.requireAdmin(s.adminBuiltin)))
	m.HandleFunc("PATCH /v1/admin/bridges/builtin/{net}", a(s.requireAdmin(s.adminSetBuiltin)))
	m.HandleFunc("POST /v1/admin/bridges/builtin/{net}/restart", a(s.requireAdmin(s.adminRestartBuiltin)))
	m.HandleFunc("GET /v1/me/bridges/builtin", a(s.myBuiltin))
	m.HandleFunc("POST /v1/me/bridges/{id}/login", a(s.builtinLogin))
	m.HandleFunc("POST /v1/me/bridges/{id}/logout", a(s.builtinLogout))
}
