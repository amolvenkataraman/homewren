// SPDX-License-Identifier: AGPL-3.0-or-later

// Package matrix is homewren's built-in Matrix bridge (spec §10.10). For each
// person who set it up, it runs their ordinary Matrix account as a client
// device and connects their Matrix rooms to HFCP portals through the same
// Bridges API an external bridge uses (spec §10): every request goes to
// homewren with that person's bridge token, never to homewren's database. A bridge
// has exactly one owner (§10.1): other household members in the owner's
// portals are relayed through the owner's account, labelled (§10.6).
//
// It runs inside the bridge worker (worker.go), a process homewren starts from
// its own binary, with one Gateway per person. The worker shares the HTTP
// connection pools, the database pool and the room-state store between
// them; each Gateway has its own Matrix client, Olm machine, sync loop,
// feed loop and state.
//
// Concurrency: work in one portal (in either direction) is serialised by
// that portal's lock, so it stays in order; different portals run in
// parallel. Creating portals, the owner's commands and logging in take the
// gateway's lock first.
package matrix

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/url"
	"sort"
	"strings"
	"sync"
	"time"

	"maunium.net/go/mautrix"
	"maunium.net/go/mautrix/crypto/cryptohelper"
	"maunium.net/go/mautrix/event"
	"maunium.net/go/mautrix/id"

	"homewren/internal/bridges/hfcp"
	"homewren/internal/bridges/matrix/mxid"
)

// Net is the network name in origin.net (spec §10.1).
const Net = "matrix"

// Features are what the bridge carries to Matrix (spec §10.1): everything
// HFCP's defaults name, read markers included.
var Features = []string{"edit", "delete", "reactions", "replies", "read", "files"}

// Config configures one person's Gateway.
type Config struct {
	BridgeID    string        // the HFCP bridge (the crypto store's account id)
	DeviceName  string        // shown in the person's Matrix device list
	Crypto      *Crypto       // the account's end-to-end encryption; required to Start
	HTTPClient  *http.Client  // for Matrix requests: scoped to this person's hosts (bridgehost.Scope)
	SyncTimeout time.Duration // long-poll time for /sync and /events
	TestMode    bool          // homewren runs in test mode: an http:// loopback homeserver is allowed
	Log         *slog.Logger
	// KeyWait is how long the /sync position is held for an event whose
	// room key hasn't arrived (default 10 minutes).
	KeyWait time.Duration
	// Catch-up after an outage (spec §10.8, backfill.go): missed events no
	// older than CatchupMaxAge (default 72 hours), at most Backfill a room
	// (default 1000). NoCatchup turns it off (the admin set 0).
	CatchupMaxAge time.Duration
	Backfill      int
	NoCatchup     bool
	// OnState hears the account's state changes (the worker tells homewren).
	OnState func(state, note string)

	testStep func(loop string) // tests: runs before each step of a loop
}

// Account states reported to homewren (spec §10.10).
const (
	StateRunning = "running"
	StateError   = "error"
)

func (g *Gateway) notifyState(state string) {
	if g.cfg.OnState == nil {
		return
	}
	note := ""
	if sa := g.st.Account(); sa != nil {
		note = sa.Problem
	}
	g.cfg.OnState(state, note)
}

// notifyFault tells the owner that their bridge met an internal error and
// is retrying more slowly (clean.go).
func (g *Gateway) notifyFault() {
	if g.cfg.OnState != nil {
		g.cfg.OnState(StateError, "The bridge met an internal error handling what Matrix sent, and keeps retrying. An admin can see the error in homewren's log.")
	}
}

// Creds are an account's secrets, which homewren keeps sealed (spec §10.10)
// and hands to the worker: never stored by the bridge itself.
type Creds struct {
	AccessToken string
	PickleKey   []byte
}

// Gateway connects one person's Matrix account and HFCP.
type Gateway struct {
	cfg  Config
	hfcp *hfcp.Client
	st   *Store
	log  *slog.Logger

	mu       sync.Mutex // creating portals, commands, logging in and out
	rooms    sync.Map   // room ID → *sync.Mutex: work in one portal, in order
	idMu     sync.Mutex
	owner    string // the owner's HFCP address (GET /bridge)
	botUser  string // the bridge's own user, *matrix/<owner>
	acctMu   sync.RWMutex
	acct     *account // the owner's Matrix account, once started
	botMu    sync.Mutex
	botChats map[string]bool // conversation → it is the owner's chat with botUser
	blocked  *hfcp.BlockedList
	pres     presenceCache // bridged people's presence (presence.go)
	show     ownerShow     // the owner's, on Matrix (presence_out.go)
}

type account struct {
	cli    *mautrix.Client
	syncer *mautrix.DefaultSyncer
	helper *cryptohelper.CryptoHelper
	since  string // the /sync position in memory (the saved one may lag, see keys.go)
	keys   *keyWaits
	synced bool
	joined bool // no accepted invitation is waiting to be joined (finishJoins)
}

// New makes a Gateway over a bridge's store. Call Hello, then Start.
func New(cfg Config, h *hfcp.Client, st *Store) *Gateway {
	if cfg.DeviceName == "" {
		cfg.DeviceName = "Homewren (built in)"
	}
	if cfg.SyncTimeout == 0 {
		cfg.SyncTimeout = 30 * time.Second
	}
	if cfg.Log == nil {
		cfg.Log = slog.New(slog.NewTextHandler(io.Discard, nil))
	}
	if cfg.KeyWait == 0 {
		cfg.KeyWait = 10 * time.Minute
	}
	if cfg.Backfill == 0 {
		cfg.Backfill = 1000
	}
	if cfg.CatchupMaxAge == 0 {
		cfg.CatchupMaxAge = 72 * time.Hour
	}
	return &Gateway{cfg: cfg, hfcp: h, st: st, log: cfg.Log, botChats: map[string]bool{}}
}

// roomLock returns the lock for work in one portal.
func (g *Gateway) roomLock(room string) *sync.Mutex {
	m, _ := g.rooms.LoadOrStore(room, &sync.Mutex{})
	return m.(*sync.Mutex)
}

// Hello learns the bridge's own registration (GET /bridge): its owner, its
// own user and its device. It checks that the token belongs to a Matrix
// bridge and declares what the bridge carries (PATCH /bridge).
func (g *Gateway) Hello(ctx context.Context) (*hfcp.Bridge, error) {
	b, err := g.hfcp.Self(ctx)
	if err != nil {
		return nil, err
	}
	if b.Net != Net {
		return nil, fmt.Errorf("this HFCP bridge is registered for %q, not %q", b.Net, Net)
	}
	if b.Owner == "" {
		return nil, errors.New("this HFCP bridge has no owner: an admin must name one (PATCH /admin/bridges/{id} {owner})")
	}
	g.idMu.Lock()
	g.owner, g.botUser = hfcp.Bare(b.Owner), hfcp.Bare(b.User)
	g.idMu.Unlock()
	if !equalStrings(b.Features, Features) || !b.RelaysHousehold {
		if b, err = g.hfcp.Declare(ctx, Features, true); err != nil {
			return nil, fmt.Errorf("declaring features: %w", err)
		}
	}
	if b.Device != "" {
		err = g.st.SetBridgeDevice(ctx, b.Device)
	}
	return b, err
}

// Owner returns the owner's HFCP address, known after Hello.
func (g *Gateway) Owner() string {
	g.idMu.Lock()
	defer g.idMu.Unlock()
	return g.owner
}

func (g *Gateway) bot() string {
	g.idMu.Lock()
	defer g.idMu.Unlock()
	return g.botUser
}

// LoadRefused fetches homewren's third-party list, which decides where
// accounts may live (see hostRefused).
func (g *Gateway) LoadRefused(ctx context.Context) error {
	l, err := g.hfcp.BlockedHosts(ctx)
	if err != nil {
		return err
	}
	g.blocked = l
	return nil
}

// hostRefused returns the list entry that keeps an account off host, or
// nil. A refused host is allowed only when it is run by one company whose
// chats are end-to-end encrypted (level middleman, platforms-e2ee: the
// owner's rule of 2026-12-15 puts matrix.org there). Every other refused
// host and any entry whose category the list doesn't describe stays
// refused (fail closed). homewren's approval of the bridge is checked again by
// the scoped transport (spec §10.10).
func (g *Gateway) hostRefused(host string) *hfcp.BlockedHost {
	if g.blocked == nil {
		return &hfcp.BlockedHost{Host: host, Category: "unknown", Action: "refuse"} // no list: fail closed
	}
	host = strings.ToLower(strings.TrimSuffix(host, "."))
	for i, e := range g.blocked.Hosts {
		h := strings.ToLower(e.Host)
		if host != h && !strings.HasSuffix(host, "."+h) {
			continue
		}
		c, known := g.blocked.Categories[e.Category]
		switch {
		case !known:
			return &g.blocked.Hosts[i]
		case e.Action != "refuse" && c.Action != "refuse":
			continue
		case e.Level == "middleman" && c.Level == "middleman" && c.Action == "refuse":
			continue
		default:
			return &g.blocked.Hosts[i]
		}
	}
	return nil
}

// CheckHomeserverURL is the rule for a homeserver's client API URL (review
// finding 4): https only; plain http only for a loopback host while homewren
// runs in test mode.
func CheckHomeserverURL(raw string, testMode bool) (*url.URL, error) {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || u.Host == "" || u.User != nil {
		return nil, fmt.Errorf("%q isn't a homeserver address", raw)
	}
	switch u.Scheme {
	case "https":
	case "http":
		if !testMode || !isLoopbackHost(u.Hostname()) {
			return nil, fmt.Errorf("the homeserver address must start with https:// (%s doesn't): Matrix logins and messages never cross the network unencrypted", raw)
		}
	default:
		return nil, fmt.Errorf("the homeserver address must start with https://")
	}
	return u, nil
}

func isLoopbackHost(h string) bool {
	if strings.EqualFold(h, "localhost") {
		return true
	}
	ip := net.ParseIP(h)
	return ip != nil && ip.IsLoopback()
}

// checkHomeserver applies the rules for where accounts may live.
func (g *Gateway) checkHomeserver(hsURL, userID string) error {
	u, err := CheckHomeserverURL(hsURL, g.cfg.TestMode)
	if err != nil {
		return err
	}
	server := mxid.Server(userID)
	if sh, _, err := net.SplitHostPort(server); err == nil {
		server = sh
	}
	for _, h := range []string{u.Hostname(), server} {
		if h == "" {
			continue
		}
		if e := g.hostRefused(h); e != nil {
			return fmt.Errorf("%s is on HFCP's refused list as %s (%s, spec §5.4): an account there would show that company everything", h, e.Host, e.Category)
		}
	}
	return nil
}

func (g *Gateway) newClient(hsURL string, userID id.UserID, token string) (*mautrix.Client, error) {
	cli, err := mautrix.NewClient(hsURL, userID, token)
	if err != nil {
		return nil, err
	}
	if g.cfg.HTTPClient == nil {
		return nil, errors.New("no scoped HTTP client for Matrix")
	}
	cli.Client = g.cfg.HTTPClient
	cli.ExternalClient = g.cfg.HTTPClient // never mautrix's http.DefaultClient fallback
	cli.UserAgent = "homewren-matrix/0.1"
	cli.ResponseSizeLimit = maxAnswer
	return cli, nil
}

func randomPassword() string {
	b := make([]byte, 24)
	if _, err := rand.Read(b); err != nil {
		panic(err)
	}
	return base64.RawURLEncoding.EncodeToString(b)
}

// NewPickleKey returns a fresh pickle key for an account's Olm state.
func NewPickleKey() []byte {
	b := make([]byte, 32)
	if _, err := rand.Read(b); err != nil {
		panic(err)
	}
	return b
}

// LoginResult is a new device's credentials and identity.
type LoginResult struct {
	UserID, DeviceID, Homeserver, AccessToken string
}

// Register creates a new Matrix account for the owner with a registration
// token, using their HFCP username as the localpart (tests and the owner's
// own Tuwunel). The random password is discarded.
func (g *Gateway) Register(ctx context.Context, hsURL, regToken string) (*LoginResult, error) {
	addr := g.Owner()
	if addr == "" {
		return nil, errNoOwner
	}
	if err := g.checkHomeserver(hsURL, ""); err != nil {
		return nil, err
	}
	cli, err := g.newClient(hsURL, "", "")
	if err != nil {
		return nil, err
	}
	req := &mautrix.ReqRegister[any]{Username: addr, Password: randomPassword(), InitialDeviceDisplayName: g.cfg.DeviceName}
	var resp *mautrix.RespRegister
	for step := 0; step < 4; step++ {
		var uia *mautrix.RespUserInteractive
		resp, uia, err = cli.Register(ctx, req)
		if err == nil && resp != nil {
			break
		}
		if uia == nil {
			return nil, fmt.Errorf("register: %w", err)
		}
		stage := nextStage(uia)
		switch stage {
		case "m.login.registration_token":
			req.Auth = map[string]any{"type": stage, "token": regToken, "session": uia.Session}
		case "m.login.dummy":
			req.Auth = map[string]any{"type": stage, "session": uia.Session}
		default:
			return nil, fmt.Errorf("register: the server wants %q, which the bridge can't do", stage)
		}
	}
	if resp == nil {
		return nil, errors.New("register: too many steps")
	}
	return &LoginResult{UserID: resp.UserID.String(), DeviceID: resp.DeviceID.String(), Homeserver: hsURL, AccessToken: resp.AccessToken}, nil
}

var errNoOwner = errors.New("the bridge's owner isn't known yet (GET /bridge)")

// nextStage picks the first unfinished stage of a flow the bridge can do.
func nextStage(uia *mautrix.RespUserInteractive) string {
	done := map[string]bool{}
	for _, c := range uia.Completed {
		done[c] = true
	}
	for _, f := range uia.Flows {
		ok := true
		for _, s := range f.Stages {
			if s != "m.login.registration_token" && s != "m.login.dummy" {
				ok = false
			}
		}
		if !ok {
			continue
		}
		for _, s := range f.Stages {
			if !done[string(s)] {
				return string(s)
			}
		}
	}
	if len(uia.Flows) > 0 && len(uia.Flows[0].Stages) > 0 {
		return string(uia.Flows[0].Stages[0])
	}
	return ""
}

// Login logs the owner's existing Matrix account in as a new device. The
// password is used once and never stored; the caller (homewren) seals the
// access token.
func (g *Gateway) Login(ctx context.Context, hsURL, userID, password string) (*LoginResult, error) {
	if g.Owner() == "" {
		return nil, errNoOwner
	}
	if err := g.checkHomeserver(hsURL, userID); err != nil {
		return nil, err
	}
	cli, err := g.newClient(hsURL, "", "")
	if err != nil {
		return nil, err
	}
	resp, err := cli.Login(ctx, &mautrix.ReqLogin{
		Type:                     mautrix.AuthTypePassword,
		Identifier:               mautrix.UserIdentifier{Type: mautrix.IdentifierTypeUser, User: userID},
		Password:                 password,
		InitialDeviceDisplayName: g.cfg.DeviceName,
	})
	if err != nil {
		return nil, err
	}
	return &LoginResult{UserID: resp.UserID.String(), DeviceID: resp.DeviceID.String(), Homeserver: hsURL, AccessToken: resp.AccessToken}, nil
}

// Discover finds a server's client API through .well-known/matrix/client,
// falling back to https://<server>. The answer must be https (review
// finding 4) unless it is a loopback host in test mode.
func (g *Gateway) Discover(ctx context.Context, server string) (string, error) {
	if g.cfg.HTTPClient == nil {
		return "", errors.New("no scoped HTTP client for Matrix")
	}
	wk, err := mautrix.DiscoverClientAPIWithClient(ctx, g.cfg.HTTPClient, server)
	if err != nil && !errors.Is(err, mautrix.MNotFound) {
		var me mautrix.HTTPError
		if !errors.As(err, &me) || me.Response == nil || me.Response.StatusCode != http.StatusNotFound {
			g.log.Info("Matrix discovery failed; trying the server name", "server", server, "err", err)
		}
	}
	base := "https://" + server
	if wk != nil && wk.Homeserver.BaseURL != "" {
		base = strings.TrimRight(wk.Homeserver.BaseURL, "/")
	}
	if _, err := CheckHomeserverURL(base, g.cfg.TestMode); err != nil {
		return "", fmt.Errorf("%s's discovery names %s: %w", server, base, err)
	}
	return base, nil
}

// Start begins running the owner's stored account with its credentials:
// a client, its Olm machine (always: built in, crypto is never off), and
// handlers. The caller runs Run. It replaces an account started before.
func (g *Gateway) Start(ctx context.Context, c Creds) error {
	sa := g.st.Account()
	if sa == nil {
		return errNoAccount
	}
	return g.StartAs(ctx, sa, c)
}

// StartAs is Start for an account that isn't stored (a login in progress).
func (g *Gateway) StartAs(ctx context.Context, sa *Account, c Creds) error {
	if g.cfg.Crypto == nil {
		return errors.New("no end-to-end encryption: the built-in Matrix bridge refuses to run without it")
	}
	cli, err := g.newClient(sa.Homeserver, id.UserID(sa.UserID), c.AccessToken)
	if err != nil {
		return err
	}
	cli.DeviceID = id.DeviceID(sa.DeviceID)
	cli.StateStore = g.cfg.Crypto.State
	syncer, ok := cli.Syncer.(*mautrix.DefaultSyncer)
	if !ok {
		return errors.New("unexpected syncer")
	}
	a := &account{cli: cli, syncer: syncer, since: sa.NextBatch, keys: newKeyWaits()}
	syncer.OnEvent(cli.StateStoreSyncHandler)
	syncer.OnEventType(event.EventEncrypted, g.trackEncrypted(a)) // before the helper's handler (keys.go)
	helper, err := g.cfg.Crypto.Attach(ctx, cli, g.cfg.BridgeID, c.PickleKey)
	if err != nil {
		return fmt.Errorf("encryption: %w", err)
	}
	a.helper = helper
	helper.CustomPostDecrypt = g.onDecrypted(a)
	helper.DecryptErrorCallback = g.onDecryptError(a)
	syncer.OnEvent(g.onMatrixEvent(a))
	g.log.Info("Matrix account started", "owner", g.Owner(), "user", sa.UserID, "device", sa.DeviceID, "encryption", "on (goolm)")
	g.acctMu.Lock()
	old := g.acct
	g.acct = a
	g.acctMu.Unlock()
	if old != nil {
		old.close()
	}
	return nil
}

func (a *account) close() {
	if a.helper != nil {
		a.helper.Close() // the crypto store is unmanaged: closes nothing shared
	}
}

// Stop stops the account (its sync loop ends at the next round).
func (g *Gateway) Stop() {
	g.acctMu.Lock()
	a := g.acct
	g.acct = nil
	g.acctMu.Unlock()
	if a != nil {
		a.close()
	}
}

// Close stops the account.
func (g *Gateway) Close() { g.Stop() }

// account returns the running account, healthy or not.
func (g *Gateway) account() *account {
	g.acctMu.RLock()
	defer g.acctMu.RUnlock()
	return g.acct
}

// ownerAcct returns the owner's Matrix account if it is running and
// healthy (Matrix hasn't signed it out).
func (g *Gateway) ownerAcct() *account {
	a := g.account()
	if a == nil {
		return nil
	}
	sa := g.st.Account()
	if sa == nil || sa.Problem != "" || sa.DeviceID != a.cli.DeviceID.String() {
		return nil
	}
	return a
}

// isGhost reports whether addr is a bridged Matrix user (matrix/…).
func isGhost(addr string) bool { return mxid.IsAddr(addr) }

// syncRun collects handler errors during one /sync response.
type syncRun struct {
	mu   sync.Mutex
	err  error
	done bool // the batch is handled: later handlers run on their own (keys.go)
}

type runKey struct{}

func record(ctx context.Context, err error) {
	if run, ok := ctx.Value(runKey{}).(*syncRun); ok {
		run.mu.Lock()
		if run.err == nil {
			run.err = err
		}
		run.mu.Unlock()
	}
}

// initialFilter keeps a first /sync small: one timeline event per room.
const initialFilter = `{"room":{"timeline":{"limit":1}}}`

// errNoAccount: the owner hasn't logged in to Matrix (or Matrix signed the
// device out), so there is nothing to sync.
var errNoAccount = errors.New("the owner has no working Matrix account")

// SyncOnce runs one /sync for the owner's account and handles what it
// returns: to-device and key events first, then every room, rooms in
// parallel and each room's events in order. A room whose timeline came
// back limited (after a long outage) is filled in from /messages first
// (backfill.go). The sync position is saved only if every handler
// succeeded (or failed permanently), so a transient failure replays the
// batch; replays are safe because every write is keyed by the Matrix event
// ID. While an event waits for its room key, the saved position stays
// before it (keys.go).
func (g *Gateway) SyncOnce(ctx context.Context, timeout time.Duration) error {
	a := g.ownerAcct()
	if a == nil {
		return errNoAccount
	}
	since := a.since
	filter := ""
	if since == "" {
		filter = initialFilter
	}
	said := g.syncPresence()
	resp, err := a.cli.SyncRequest(ctx, int(timeout.Milliseconds()), since, filter, false, said)
	g.afterSync(ctx, a, said)
	if err != nil {
		if errors.Is(err, mautrix.MUnknownToken) {
			_ = g.st.SetProblem(ctx, a.cli.DeviceID.String(), "Matrix signed this device out. Log in again in Settings › Bridges.")
			g.notifyState(StateError)
		}
		return err
	}
	if resp == nil {
		return errors.New("the homeserver sent an empty /sync answer")
	}
	cleanSync(resp)
	run := &syncRun{}
	rctx := context.WithValue(ctx, runKey{}, run)
	if err := g.fillGaps(rctx, a, resp); err != nil {
		return err
	}
	err = g.process(rctx, a, resp, since)
	run.finish()
	if err != nil {
		return err
	}
	if run.err != nil {
		return run.err
	}
	if err := g.onInvites(ctx, a, resp); err != nil {
		return err
	}
	if err := g.st.SaveSync(ctx, a.cli.DeviceID.String(), a.keys.safeWith(resp.NextBatch, g.cfg.KeyWait)); err != nil {
		return err
	}
	a.since = resp.NextBatch // only this account's sync loop touches it
	if !a.synced {
		a.synced = true
		g.log.Info("Matrix /sync working", "owner", g.Owner(), "joined_rooms", len(resp.Rooms.Join), "invites", len(resp.Rooms.Invite))
		g.notifyState(StateRunning)
	}
	return nil
}

// process dispatches one /sync response: everything but the rooms through
// the syncer (the Olm machine reads to-device events and device lists
// there), then each joined room's events, rooms in parallel.
func (g *Gateway) process(ctx context.Context, a *account, resp *mautrix.RespSync, since string) error {
	rooms := resp.Rooms
	resp.Rooms = mautrix.RespSyncRooms{}
	err := a.syncer.ProcessResponse(ctx, resp, since)
	resp.Rooms = rooms
	if err != nil {
		return &panicError{"mautrix's sync handling", err} // the only error it returns is a panic's
	}
	ctx = context.WithValue(ctx, mautrix.SyncTokenContextKey, since)
	var wg sync.WaitGroup
	sem := make(chan struct{}, 8)
	for roomID, rd := range rooms.Join {
		if g.st.Portal(roomID.String()) == nil && hasMembership(rd) {
			g.roomsChanged()
		}
		wg.Add(1)
		sem <- struct{}{}
		go func() {
			defer wg.Done()
			defer func() { <-sem }()
			defer func() {
				if v := recover(); v != nil {
					record(ctx, fmt.Errorf("panic in room %s: %v", roomID, v))
				}
			}()
			g.dispatch(ctx, a, roomID, rd.State.Events, event.SourceJoin|event.SourceState)
			g.dispatch(ctx, a, roomID, rd.Timeline.Events, event.SourceJoin|event.SourceTimeline)
			g.dispatch(ctx, a, roomID, rd.Ephemeral.Events, event.SourceJoin|event.SourceEphemeral)
		}()
	}
	wg.Wait()
	for roomID, rd := range rooms.Invite {
		g.dispatch(ctx, a, roomID, rd.State.Events, event.SourceInvite|event.SourceState)
	}
	for roomID, rd := range rooms.Leave {
		g.dispatch(ctx, a, roomID, rd.State.Events, event.SourceLeave|event.SourceState)
		g.dispatch(ctx, a, roomID, rd.Timeline.Events, event.SourceLeave|event.SourceTimeline)
	}
	return nil
}

func hasMembership(rd *mautrix.SyncJoinedRoom) bool {
	for _, evs := range [][]*event.Event{rd.State.Events, rd.Timeline.Events} {
		for _, e := range evs {
			if e.Type.Type == event.StateMember.Type {
				return true
			}
		}
	}
	return false
}

// dispatch hands a room's events to the syncer's handlers in order, as
// mautrix's own ProcessResponse does.
func (g *Gateway) dispatch(ctx context.Context, a *account, roomID id.RoomID, evs []*event.Event, source event.Source) {
	for _, evt := range evs {
		if g.guard("a Matrix event ("+evt.Type.Type+")", func() error { g.dispatchOne(ctx, a, roomID, evt, source); return nil }) != nil {
			a.keys.done(evt.ID) // it can't be bridged: skip it, and don't hold the position for it
			_ = g.markHandled(evt.ID)
		}
	}
}

func (g *Gateway) dispatchOne(ctx context.Context, a *account, roomID id.RoomID, evt *event.Event, source event.Source) {
	evt.RoomID = roomID
	switch {
	case evt.StateKey != nil:
		evt.Type.Class = event.StateEventType
	case source&event.SourceEphemeral != 0:
		evt.Type.Class = event.EphemeralEventType
	default:
		evt.Type.Class = event.MessageEventType
	}
	if err := evt.Content.ParseRaw(evt.Type); err != nil && !errors.Is(err, event.ErrContentAlreadyParsed) {
		if !a.syncer.ParseErrorHandler(evt, err) {
			return
		}
	}
	evt.Mautrix.EventSource = source
	a.syncer.Dispatch(ctx, evt)
}

// feedBatch is how many feed events are relayed at once.
const feedBatch = 100

// PollHFCP reads one batch of homewren's event feed and relays it to Matrix:
// events of one conversation in order, conversations in parallel (load
// test finding: serial relaying capped a bridge near 100 messages a
// second). The position is saved once per batch, with the batch's links.
// A transient error saves nothing new: the batch replays, safely, because
// every write is keyed (message ID, feed seq).
func (g *Gateway) PollHFCP(ctx context.Context, timeout int) error {
	cursor, started := g.st.Cursor()
	if !started {
		// A new bridge starts at the current position, not at seq 0 (spec §8).
		seq, err := g.hfcp.SyncSeq(ctx)
		if err != nil {
			return err
		}
		if err := g.st.SaveFeed(ctx, seq); err != nil {
			return err
		}
		cursor = seq
	}
	events, next, err := g.hfcp.Events(ctx, cursor, timeout)
	if hfcp.IsCode(err, "events.resync") {
		// homewren's events end before our position (it was restored from a
		// backup, spec §8): follow again from its current seq. Nothing
		// between exists there any more.
		seq, serr := g.hfcp.SyncSeq(ctx)
		if serr != nil {
			return serr
		}
		g.log.Warn("homewren's event feed is behind the bridge's position (restored from a backup?): following again from its current seq", "was", cursor, "now", seq)
		return g.st.SaveFeed(ctx, seq)
	}
	if err != nil {
		return err
	}
	if len(events) == 0 {
		if next > cursor {
			return g.st.SaveFeed(ctx, next)
		}
		return nil
	}
	// Group by conversation, keeping order; events about no portal (open
	// requests, the owner's chat) form one group of their own.
	groups := map[string][]hfcp.Event{}
	var order []string
	for _, ev := range events {
		k := ev.Conv
		if ev.Type == "bridge.open" || ev.Type == "bridge.request" || g.st.PortalByConv(ev.Conv) == nil {
			k = ""
		}
		if _, ok := groups[k]; !ok {
			order = append(order, k)
		}
		groups[k] = append(groups[k], ev)
	}
	var wg sync.WaitGroup
	var emu sync.Mutex
	var firstErr error
	sem := make(chan struct{}, 8)
	for _, k := range order {
		evs := groups[k]
		wg.Add(1)
		sem <- struct{}{}
		go func() {
			defer wg.Done()
			defer func() { <-sem }()
			defer func() {
				if v := recover(); v != nil {
					emu.Lock()
					if firstErr == nil {
						firstErr = fmt.Errorf("panic relaying conversation %s: %v", k, v)
					}
					emu.Unlock()
				}
			}()
			for _, ev := range evs {
				if err := g.guard("relaying an HFCP event ("+ev.Type+")", func() error { return g.handleHFCP(ctx, ev) }); err != nil {
					if transient(err) {
						emu.Lock()
						if firstErr == nil {
							firstErr = err
						}
						emu.Unlock()
						return
					}
					g.log.Warn("relaying an HFCP event failed", "seq", ev.Seq, "type", ev.Type, "err", err)
					if pe := (*panicError)(nil); ev.Type == "msg.new" && errors.As(err, &pe) {
						var m hfcp.Message
						if json.Unmarshal(ev.Data, &m) == nil && m.ID != "" {
							g.status(ctx, m.ID, "failed", "The bridge met an internal error sending this to Matrix.")
						}
					}
				}
			}
		}()
	}
	wg.Wait()
	if firstErr != nil {
		return firstErr
	}
	last := events[len(events)-1].Seq
	if next > last {
		last = next
	}
	return g.st.SaveFeed(ctx, last)
}

// Run syncs the owner's Matrix account and the HFCP feed until ctx ends. The
// Matrix side waits while there is no account.
func (g *Gateway) Run(ctx context.Context) error {
	if g.Owner() == "" {
		if _, err := g.Hello(ctx); err != nil {
			return fmt.Errorf("hfcp: %w", err)
		}
	}
	var wg sync.WaitGroup
	loop := func(name string, step func() error) {
		defer wg.Done()
		backoff := time.Second
		fault := false
		for ctx.Err() == nil {
			err := g.guard("the "+name+" loop", func() error {
				if g.cfg.testStep != nil {
					g.cfg.testStep(name)
				}
				return step()
			})
			if err != nil {
				if ctx.Err() != nil {
					return
				}
				var pe *panicError
				if errors.As(err, &pe) && !fault {
					fault = true
					g.notifyFault()
				}
				if errors.Is(err, errNoAccount) {
					select {
					case <-time.After(time.Second):
					case <-ctx.Done():
						return
					}
					continue
				}
				g.log.Warn("sync failed; retrying", "owner", g.Owner(), "loop", name, "err", err, "in", backoff)
				select {
				case <-time.After(backoff):
				case <-ctx.Done():
					return
				}
				backoff = min(backoff*2, 5*time.Minute)
				continue
			}
			if fault {
				fault = false
				g.notifyState(StateRunning)
			}
			backoff = time.Second
		}
	}
	wg.Add(4)
	go loop("owner status", func() error { return g.ShowOwner(ctx, int(g.cfg.SyncTimeout.Seconds())) })
	go loop("matrix", func() error { return g.SyncOnce(ctx, g.cfg.SyncTimeout) })
	go loop("hfcp", func() error { return g.PollHFCP(ctx, int(g.cfg.SyncTimeout.Seconds())) })
	go func() {
		defer wg.Done()
		t := time.NewTicker(6 * time.Hour)
		defer t.Stop()
		for {
			if err := g.guard("pruning", func() error { return g.st.Prune(ctx) }); err != nil && ctx.Err() == nil {
				g.log.Warn("pruning old links", "err", err)
			}
			select {
			case <-ctx.Done():
				return
			case <-t.C:
			}
		}
	}()
	wg.Add(1)
	go func() {
		defer wg.Done()
		t := time.NewTicker(time.Minute)
		defer t.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-t.C:
				_ = g.guard("presence", func() error { g.refreshPresence(ctx); return nil })
			}
		}
	}()
	wg.Wait()
	return ctx.Err()
}

// errRetry marks a failure that may go away on retry.
var errRetry = errors.New("trying again later")

// transient reports whether an error may go away on retry.
func transient(err error) bool {
	var he *hfcp.Error
	if errors.As(err, &he) {
		return he.Transient()
	}
	var me mautrix.HTTPError
	if errors.As(err, &me) {
		if me.Response == nil {
			return true
		}
		return me.Response.StatusCode == http.StatusTooManyRequests || me.Response.StatusCode >= 500
	}
	var ne net.Error
	if errors.As(err, &ne) {
		return true
	}
	return errors.Is(err, errRetry) || errors.Is(err, context.DeadlineExceeded) || errors.Is(err, io.ErrUnexpectedEOF) || errors.Is(err, sql.ErrConnDone)
}

func shortHash(parts ...string) string {
	h := sha256.New()
	for _, p := range parts {
		h.Write([]byte(p))
		h.Write([]byte{0})
	}
	return hex.EncodeToString(h.Sum(nil))[:16]
}

// matrixID returns the Matrix user ID behind an HFCP member address: a
// bridged user's, or the owner's own account.
func (g *Gateway) matrixID(addr string) string {
	if isGhost(addr) {
		if gh := g.st.GhostByAddr(addr); gh != nil {
			return gh.UserID
		}
		return ""
	}
	if addr == g.Owner() {
		if sa := g.st.Account(); sa != nil {
			return sa.UserID
		}
	}
	return ""
}

// refreshServers recomputes and reports a portal's Matrix servers (§10.4).
// Callers hold the portal's lock.
func (g *Gateway) refreshServers(ctx context.Context, p *Portal) error {
	set := map[string]bool{}
	// The owner's own homeserver always counts, joined yet or not: a
	// one-company server holding the account is in the path (§10.7).
	if sa := g.st.Account(); sa != nil {
		set[serverHost(mxid.Server(sa.UserID))] = true
	}
	for addr := range p.Members {
		if uid := g.matrixID(addr); uid != "" {
			set[serverHost(mxid.Server(uid))] = true
		}
	}
	delete(set, "")
	servers := make([]string, 0, len(set))
	for s := range set {
		servers = append(servers, s)
	}
	sort.Strings(servers)
	enc := p.Encrypted
	if equalStrings(servers, p.Servers) && p.ReportedEncrypted != nil && *p.ReportedEncrypted == enc {
		return nil
	}
	if _, err := g.hfcp.PutServers(ctx, p.ConvID, servers, enc); err != nil {
		return err
	}
	p.Servers, p.ReportedEncrypted = servers, &enc
	return g.st.SavePortal(ctx, p)
}

// serverHost is a Matrix server name without its port: the lock names
// hosts (spec §10.7).
func serverHost(server string) string {
	if h, _, err := net.SplitHostPort(server); err == nil {
		return strings.Trim(h, "[]")
	}
	return server
}

func equalStrings(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}
