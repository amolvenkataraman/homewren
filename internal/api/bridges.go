// SPDX-License-Identifier: AGPL-3.0-or-later

package api

// Bridges profile (spec §10): people's own bridges and admin oversight, the
// bridge's own endpoints (/bridge/...), acting as its owner and bridged
// people (HCP-Act-As), opening chats (bridge.open) and the per-bridge rate
// limit. A bridge is a separate program set up for one owner that connects
// in with a token, like any app: the server never connects to it (§5.4).

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"math"
	"net/http"
	"strings"
	"sync"
	"time"

	"hcpd/internal/auth"
	"hcpd/internal/bridgehost"
	"hcpd/internal/herr"
	"hcpd/internal/ids"
	"hcpd/internal/store"
)

// ActAsHeader makes a bridge's request act as its owner or one of its
// network's bridged people (spec §10.2).
const ActAsHeader = "HCP-Act-As"

// bridgeTokenPrefix lets secret scanners spot bridge tokens (spec §10.2).
const bridgeTokenPrefix = "hcp_bridge_"

func newBridgeToken() (string, []byte, error) {
	b := make([]byte, 32)
	if _, err := rand.Read(b); err != nil {
		return "", nil, err
	}
	tok := bridgeTokenPrefix + base64.RawURLEncoding.EncodeToString(b)
	return tok, auth.HashToken(tok), nil
}

// --- rate limit: one token bucket per bridge (spec §10.2) ---

type bucket struct {
	tokens float64
	last   time.Time
}

// bridgeLimiter is keyed by bridge or bot id: few keys, no eviction needed.
type bridgeLimiter struct {
	mu    sync.Mutex
	burst float64
	rate  float64 // tokens a second
	b     map[string]*bucket
}

func newBridgeLimiter(burst int, rate float64) *bridgeLimiter {
	if burst <= 0 {
		burst = 300
	}
	if rate <= 0 {
		rate = 50
	}
	return &bridgeLimiter{burst: float64(burst), rate: rate, b: map[string]*bucket{}}
}

// take spends one token, or says how many seconds until one is available.
func (l *bridgeLimiter) take(id string) (bool, int) {
	l.mu.Lock()
	defer l.mu.Unlock()
	now := time.Now()
	b := l.b[id]
	if b == nil {
		b = &bucket{tokens: l.burst, last: now}
		l.b[id] = b
	}
	b.tokens = math.Min(l.burst, b.tokens+now.Sub(b.last).Seconds()*l.rate)
	b.last = now
	if b.tokens < 1 {
		return false, int(math.Ceil((1 - b.tokens) / l.rate))
	}
	b.tokens--
	return true, 0
}

// --- acting as users ---

// bridgeDenied are endpoints a bridge never uses, as itself or acting as
// anyone: sign-in, passwords, devices, push, admin, calls, bridges'
// management, the user directory and lookups (a bridge can't list or look
// up people, §10.2).
func bridgeDenied(pattern string) bool {
	_, path, _ := strings.Cut(pattern, " ")
	switch {
	case strings.HasPrefix(path, "/v1/auth/"), path == "/v1/me/password", strings.HasPrefix(path, "/v1/me/devices"),
		strings.HasPrefix(path, "/v1/push/"), strings.HasPrefix(path, "/v1/admin/"), strings.HasPrefix(path, "/v1/me/bridges"),
		strings.HasPrefix(path, "/v1/calls/"), path == "/v1/conversations/{id}/call", strings.HasPrefix(path, "/v1/me/lines"), path == "/v1/users", path == "/v1/lookup", path == "/v1/addresses":
		return true
	}
	return false
}

// ownerActs are what a bridge may do acting as its owner, and only in its
// portals where the owner is a current, unheld member (spec §10.2).
var ownerActs = map[string]bool{
	"POST /v1/conversations/{id}/messages":         true,
	"POST /v1/conversations/{id}/read":             true,
	"POST /v1/conversations/{id}/members":          true,
	"DELETE /v1/conversations/{id}/members/{addr}": true,
	"PATCH /v1/conversations/{id}":                 true,
	"PATCH /v1/messages/{id}":                      true,
	"DELETE /v1/messages/{id}":                     true,
	"PUT /v1/messages/{id}/reactions/{key}":        true,
	"DELETE /v1/messages/{id}/reactions/{key}":     true,
	"POST /v1/media":                               true,
}

// bridgeAct runs after authentication: it marks bridge principals, applies
// their rate limit, the endpoints they can't use and the owner's scope
// (spec §10.2), and resolves HCP-Act-As. The event feed doesn't change
// with it.
func (s *Server) bridgeAct(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		p := principal(r)
		hdr := strings.TrimSpace(r.Header.Get(ActAsHeader))
		b := s.st.BridgeOfUser(p.User.ID)
		private := bridgehost.IsPrivate(r)
		if private && (b == nil || b.Builtin == nil) {
			// hcpd's private socket is for its own bridge worker (§10.10).
			herr.Write(w, herr.Forbiddenf("only hcpd's built-in bridges use this socket"))
			return
		}
		if b == nil {
			if hdr != "" {
				herr.Write(w, herr.New(herr.BridgeActAs, "only a bridge can act as someone else"))
				return
			}
			next(w, r)
			return
		}
		if e := b.UseErr(); e != nil {
			herr.Write(w, e)
			return
		}
		// The built-in worker has its own lane (the private socket) outside
		// the bridges' rate budget (spec §10.10).
		if ok, wait := s.bridgeLimit.take(b.ID); !private && !ok {
			herr.Write(w, &herr.Error{Code: herr.RateLimited, Message: "this bridge is sending too fast", RetryAfter: wait})
			return
		}
		if bridgeDenied(r.Pattern) {
			herr.Write(w, herr.Forbiddenf("bridges can't use this endpoint"))
			return
		}
		np := *p
		np.Bridge = b
		ctx := r.Context()
		_, path, _ := strings.Cut(r.Pattern, " ")
		convID, err := s.routeConv(r)
		if err != nil {
			herr.Write(w, err)
			return
		}
		ignore := r.Pattern == "GET /v1/sync" || r.Pattern == "GET /v1/events" || strings.HasPrefix(path, "/v1/bridge")
		if hdr == "" || ignore {
			// As itself: only its portals while its owner is in them, and
			// the conversations its own user is in. Anything else doesn't
			// exist to it (§10.2).
			if convID != "" {
				if ok, err := s.st.BridgeMayView(ctx, s.st.Pool, b, convID); err != nil {
					herr.Write(w, err)
					return
				} else if !ok {
					herr.Write(w, herr.NotFoundf("no such conversation"))
					return
				}
				if !s.relayOK(w, r, convID) {
					return
				}
			}
			next(w, r.WithContext(auth.WithPrincipal(ctx, &np)))
			return
		}
		target, owner, err := s.st.ActAsTarget(ctx, b, hdr)
		if err != nil {
			herr.Write(w, err)
			return
		}
		if owner && !ownerActs[r.Pattern] {
			herr.Write(w, herr.New(herr.BridgeActAs, "acting as its owner, a bridge can only send, edit, delete, react, mark read and manage members in its portals"))
			return
		}
		// Only in its own portals with its owner in them (§10.2); uploads
		// belong to no conversation.
		if convID != "" || r.Pattern != "POST /v1/media" {
			ok := false
			if convID != "" {
				if ok, err = s.st.BridgeMayAct(ctx, b, convID, owner); err != nil {
					herr.Write(w, err)
					return
				}
			}
			if !ok {
				herr.Write(w, herr.New(herr.BridgeActAs, "a bridge acts as someone only in its own portals, while its owner is in them"))
				return
			}
			if !s.relayOK(w, r, convID) {
				return
			}
		}
		np.User = target
		np.ActAs = true
		next(w, r.WithContext(auth.WithPrincipal(ctx, &np)))
	}
}

// relayOK: external links serve the household (spec §6.11). A bridge never
// relays in a conversation without a local owner, or one hosted elsewhere;
// to it, such a conversation doesn't exist. (Leaving one is fine.)
func (s *Server) relayOK(w http.ResponseWriter, r *http.Request, convID string) bool {
	if r.Method == http.MethodDelete && strings.Contains(r.Pattern, "/members/") {
		return true
	}
	ok, err := s.st.ExternalRelayAllowed(r.Context(), s.st.Pool, convID)
	if err != nil {
		herr.Write(w, err)
		return false
	}
	if !ok {
		herr.Write(w, herr.NotFoundf("no such conversation"))
	}
	return ok
}

// routeConv is the conversation a request's route names: its {id} under
// /conversations, or the conversation of the message {id}. "" for routes
// about no conversation.
func (s *Server) routeConv(r *http.Request) (string, error) {
	_, path, _ := strings.Cut(r.Pattern, " ")
	switch {
	case strings.HasPrefix(path, "/v1/conversations/{id}"), strings.HasPrefix(path, "/v1/bridge/conversations/{id}"):
		return r.PathValue("id"), nil
	case strings.HasPrefix(path, "/v1/messages/{id}"), strings.HasPrefix(path, "/v1/bridge/messages/{id}"):
		c, _, _, err := s.st.MessageConv(r.Context(), r.PathValue("id"))
		if err != nil {
			return "", herr.NotFoundf("no such message")
		}
		return c, nil
	}
	return "", nil
}

// bridgeOnly wraps /bridge endpoints: the token must be a bridge's.
func (s *Server) bridgeOnly(h func(w http.ResponseWriter, r *http.Request, b *store.Bridge)) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		p := principal(r)
		if p.Bridge == nil {
			herr.Write(w, herr.Forbiddenf("only a bridge's token can use this endpoint"))
			return
		}
		h(w, r, p.Bridge)
	}
}

// --- creating and managing bridges (spec §10.1) ---

// createBridge creates a bridge for owner: by the owner (POST /me/bridges)
// or an admin (POST /admin/bridges, approve). An admin's own bridge is
// approved with allow_refused.
func (s *Server) createBridge(w http.ResponseWriter, r *http.Request, owner store.User, req *bridgeCreateReq, approve bool) {
	if req.Builtin != "" { // hcpd's own bridge (builtin.go)
		s.createBuiltin(w, r, owner, req, approve)
		return
	}
	if s.createComponentBridge(w, r, owner, req, approve) { // "transport": "xmpp-component" (components.go)
		return
	}
	tok, hash, err := newBridgeToken()
	if err != nil {
		herr.Write(w, err)
		return
	}
	b, err := s.st.CreateBridge(r.Context(), owner, req.BridgeInput, hash, approve)
	if err != nil {
		herr.Write(w, err)
		return
	}
	writeJSON(w, http.StatusCreated, map[string]any{"bridge": b, "token": tok})
}

func (s *Server) adminCreateBridge(w http.ResponseWriter, r *http.Request) {
	var req bridgeCreateReq
	if err := readJSON(w, r, &req); err != nil {
		herr.Write(w, err)
		return
	}
	if req.Prefix != "" {
		herr.Write(w, herr.BadRequestf("bridges have no prefix any more: they belong to one owner (spec §10.1)"))
		return
	}
	if req.Builtin != "" {
		herr.Write(w, herr.BadRequestf("people add built-in bridges themselves, with their own login (Settings › Bridges)"))
		return
	}
	owner, err := s.st.OwnerFor(r.Context(), req.Owner)
	if err != nil {
		herr.Write(w, err)
		return
	}
	s.createBridge(w, r, owner, &req, true)
}

func (s *Server) myCreateBridge(w http.ResponseWriter, r *http.Request) {
	var req bridgeCreateReq
	if err := readJSON(w, r, &req); err != nil {
		herr.Write(w, err)
		return
	}
	me := principal(r).User
	if req.Owner != "" || req.Prefix != "" {
		herr.Write(w, herr.BadRequestf("your bridge is yours: no owner or prefix (spec §10.1)"))
		return
	}
	approve := false
	if req.AllowRefused || req.AllowCalls {
		ok, err := s.st.IsAdmin(r.Context(), me.ID)
		if err != nil {
			herr.Write(w, err)
			return
		}
		if !ok {
			herr.Write(w, herr.Forbiddenf("Only an admin approves the refused hosts a bridge reaches, or its calls."))
			return
		}
		approve = req.AllowRefused
	}
	owner, err := s.st.OwnerFor(r.Context(), me.Addr)
	if err != nil {
		herr.Write(w, err)
		return
	}
	s.createBridge(w, r, owner, &req, approve)
}

func (s *Server) adminBridges(w http.ResponseWriter, r *http.Request) {
	bs, err := s.st.ListBridges(r.Context())
	if err != nil {
		herr.Write(w, err)
		return
	}
	if bs == nil {
		bs = []*store.Bridge{}
	}
	writeJSON(w, 200, s.st.LiveAll(bs))
}

func (s *Server) myBridges(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, 200, s.st.LiveAll(s.st.BridgesOf(principal(r).User.ID)))
}

func validBridgeID(w http.ResponseWriter, id string) bool {
	if !ids.ValidBridge(id) {
		herr.Write(w, herr.NotFoundf("no such bridge"))
		return false
	}
	return true
}

// bridgeTarget resolves {id} for /admin/bridges (any bridge) or
// /me/bridges (the caller's own).
func (s *Server) bridgeTarget(w http.ResponseWriter, r *http.Request, admin bool) (*store.Bridge, bool) {
	id := r.PathValue("id")
	if !validBridgeID(w, id) {
		return nil, false
	}
	if admin {
		b := s.st.BridgeByID(id)
		if b == nil || b.Deleted {
			herr.Write(w, herr.NotFoundf("no such bridge"))
			return nil, false
		}
		return b, true
	}
	b, err := s.st.OwnBridge(principal(r).User.ID, id)
	if err != nil {
		herr.Write(w, err)
		return nil, false
	}
	return b, true
}

func (s *Server) updateBridge(admin bool) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		b, ok := s.bridgeTarget(w, r, admin)
		if !ok {
			return
		}
		var up store.BridgeUpdate
		if err := readJSON(w, r, &up); err != nil {
			herr.Write(w, err)
			return
		}
		if up.RelaysHousehold != nil {
			herr.Write(w, herr.BadRequestf("the bridge declares relays_household itself (PATCH /bridge)"))
			return
		}
		if b.Builtin != nil && (up.Reaches != nil || up.Features != nil) {
			herr.Write(w, herr.Forbiddenf("hcpd sets a built-in bridge's hosts and features from its account (spec §10.10)"))
			return
		}
		nb, kill, err := s.st.UpdateBridge(r.Context(), b.ID, up, admin)
		if err != nil {
			herr.Write(w, err)
			return
		}
		if kill != "" {
			s.hub.KillDevice(nb.UserID, kill)
		}
		if nb.Builtin != nil {
			s.kickBuiltin()
		}
		writeJSON(w, 200, s.st.Live(nb))
	}
}

func (s *Server) bridgeToken(admin bool) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		b, ok := s.bridgeTarget(w, r, admin)
		if !ok {
			return
		}
		if s.st.IsComponent(b.ID) {
			s.rotateComponentSecret(w, r, b.ID) // a component gets a new secret (components.go)
			return
		}
		if b.Builtin != nil {
			herr.Write(w, herr.Forbiddenf("hcpd keeps a built-in bridge's token to itself (spec §10.10)"))
			return
		}
		tok, hash, err := newBridgeToken()
		if err != nil {
			herr.Write(w, err)
			return
		}
		nb, err := s.st.SetBridgeToken(r.Context(), b.ID, hash)
		if err != nil {
			herr.Write(w, err)
			return
		}
		s.hub.KillDevice(nb.UserID, nb.DeviceID) // sessions on the old token end
		writeJSON(w, 200, map[string]any{"bridge": nb, "token": tok})
	}
}

func (s *Server) deleteBridge(admin bool) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		b, ok := s.bridgeTarget(w, r, admin)
		if !ok {
			return
		}
		if b.Builtin != nil {
			s.builtinTeardown(r.Context(), b) // log its device out, forget its state (builtin.go)
		}
		nb, convs, err := s.st.DeleteBridge(r.Context(), b.ID)
		if err != nil {
			herr.Write(w, err)
			return
		}
		s.hub.KillDevice(nb.UserID, nb.DeviceID)
		if b.Builtin != nil {
			_ = s.st.ForgetBuiltin(r.Context(), b.ID)
			s.kickBuiltin()
		}
		for _, c := range convs {
			s.notify(r.Context(), c)
		}
		w.WriteHeader(http.StatusNoContent)
	}
}

// --- the bridge's own endpoints (spec §10.3, §10.4) ---

// bridgeSelfView is the bridge's own object plus its device: messages sent
// through the bridge carry it in from.device (spec §10.2).
type bridgeSelfView struct {
	*store.Bridge
	Device string `json:"device"`
}

func (s *Server) bridgeSelf(w http.ResponseWriter, r *http.Request, b *store.Bridge) {
	writeJSON(w, 200, bridgeSelfView{s.st.Live(b), b.DeviceID})
}

// bridgeDeclare is PATCH /bridge: the bridge declares the features it
// carries, which narrow its conversations' features, and whether it
// relays other household members, labelled (spec §10.1, §10.6).
func (s *Server) bridgeDeclare(w http.ResponseWriter, r *http.Request, b *store.Bridge) {
	var req struct {
		Features        *[]string          `json:"features"`
		RelaysHousehold *bool              `json:"relays_household"`
		Lines           *[]store.LineInput `json:"lines"`
	}
	if err := readJSON(w, r, &req); err != nil {
		herr.Write(w, err)
		return
	}
	out, _, err := s.st.UpdateBridge(r.Context(), b.ID, store.BridgeUpdate{Features: req.Features, RelaysHousehold: req.RelaysHousehold, Lines: req.Lines}, false)
	if err != nil {
		herr.Write(w, err)
		return
	}
	writeJSON(w, 200, bridgeSelfView{s.st.Live(out), out.DeviceID})
}

func (s *Server) bridgePutUser(w http.ResponseWriter, r *http.Request, b *store.Bridge) {
	var in store.BridgedUserInput
	if err := readJSON(w, r, &in); err != nil {
		herr.Write(w, err)
		return
	}
	u, created, err := s.st.PutBridgedUser(r.Context(), b, r.PathValue("addr"), in)
	if err != nil {
		herr.Write(w, err)
		return
	}
	status := 200
	if created {
		status = http.StatusCreated
	}
	writeJSON(w, status, u)
}

func (s *Server) bridgeUsers(w http.ResponseWriter, r *http.Request, b *store.Bridge) {
	q := r.URL.Query()
	if rid := q.Get("remote_id"); rid != "" {
		u, err := s.st.BridgedUserByRemote(r.Context(), b, rid)
		if err != nil {
			herr.Write(w, err)
			return
		}
		writeJSON(w, 200, u)
		return
	}
	herr.Write(w, herr.BadRequestf("remote_id is required: a bridge finds one person at a time (GET /bridge/users/{addr})"))
}

func (s *Server) bridgeUser(w http.ResponseWriter, r *http.Request, b *store.Bridge) {
	u, err := s.st.BridgedUser(r.Context(), b, r.PathValue("addr"))
	if err != nil {
		herr.Write(w, err)
		return
	}
	writeJSON(w, 200, u)
}

func (s *Server) bridgeCreatePortal(w http.ResponseWriter, r *http.Request, b *store.Bridge) {
	var in store.PortalInput
	if err := readJSON(w, r, &in); err != nil {
		herr.Write(w, err)
		return
	}
	// The owner (and the household members in it) need open reach, and the
	// owner's rule for the network must admit the bridged people (§6.10).
	how := store.PortalByBridge
	switch {
	case in.Open != "" && in.InvitedBy != "":
		herr.Write(w, herr.BadRequestf("a portal answers either an invitation (invited_by) or its owner's request (open)"))
		return
	case in.Open != "":
		if !s.st.OpenWaiting(in.Open, b.ID) {
			herr.Write(w, herr.BadRequestf("open names a waiting bridge.open request of this bridge"))
			return
		}
		how = store.PortalAsked
	case in.InvitedBy != "":
		how = store.PortalInvited
	}
	if b.Owner != nil {
		if err := s.st.CheckPortalReach(r.Context(), *b.Owner, in.Members, how); err != nil {
			herr.Write(w, err)
			return
		}
	}
	c, created, err := s.st.CreatePortal(r.Context(), b, in)
	if err != nil {
		herr.Write(w, err)
		return
	}
	status := 200
	if created {
		status = http.StatusCreated
	}
	s.notify(r.Context(), c.ID)
	writeJSON(w, status, c)
}

func (s *Server) bridgePortal(w http.ResponseWriter, r *http.Request, b *store.Bridge) {
	rid := r.URL.Query().Get("remote_id")
	if rid == "" {
		herr.Write(w, herr.BadRequestf("remote_id is required"))
		return
	}
	c, err := s.st.PortalByRemote(r.Context(), b, rid)
	if err != nil {
		herr.Write(w, err)
		return
	}
	writeJSON(w, 200, c)
}

// bridgeServers is PUT /bridge/conversations/{id}/servers (§10.4): either
// a bare list of servers, or {servers, encrypted?} to also say whether the
// remote chat is end-to-end encrypted. The bare list leaves it unsaid.
func (s *Server) bridgeServers(w http.ResponseWriter, r *http.Request, b *store.Bridge) {
	var raw json.RawMessage
	if err := readJSON(w, r, &raw); err != nil {
		herr.Write(w, err)
		return
	}
	var req struct {
		Servers   []string `json:"servers"`
		Encrypted *bool    `json:"encrypted"`
	}
	var err error
	if t := bytes.TrimSpace(raw); len(t) > 0 && t[0] == '[' {
		err = json.Unmarshal(t, &req.Servers)
	} else {
		err = json.Unmarshal(t, &req)
	}
	if err != nil {
		herr.Write(w, herr.BadRequestf("body: a list of servers, or {servers, encrypted}"))
		return
	}
	c, seq, err := s.st.SetPortalServers(r.Context(), b, r.PathValue("id"), req.Servers, req.Encrypted)
	if err != nil {
		herr.Write(w, err)
		return
	}
	if seq > 0 {
		s.notify(r.Context(), c.ID)
	}
	writeJSON(w, 200, c)
}

func (s *Server) bridgeImport(w http.ResponseWriter, r *http.Request, b *store.Bridge) {
	var req struct {
		Messages []store.ImportItem `json:"messages"`
	}
	r.Body = http.MaxBytesReader(w, r.Body, 8<<20)
	if err := readJSONLarge(r, &req); err != nil {
		herr.Write(w, err)
		return
	}
	convID := r.PathValue("id")
	msgs, seqs, err := s.st.ImportMessages(r.Context(), b, convID, req.Messages)
	if err != nil {
		herr.Write(w, err)
		return
	}
	if len(seqs) > 0 {
		s.notify(r.Context(), convID) // imported messages don't push (§10.4)
	}
	writeJSON(w, 200, map[string]any{"messages": msgs})
}

func (s *Server) bridgeMessage(w http.ResponseWriter, r *http.Request, b *store.Bridge) {
	q := r.URL.Query()
	if q.Get("conv") == "" || q.Get("remote_id") == "" {
		herr.Write(w, herr.BadRequestf("conv and remote_id are required"))
		return
	}
	m, err := s.st.MessageByRemote(r.Context(), b, q.Get("conv"), q.Get("remote_id"))
	if err != nil {
		herr.Write(w, err)
		return
	}
	writeJSON(w, 200, m)
}

func (s *Server) bridgeStatus(w http.ResponseWriter, r *http.Request, b *store.Bridge) {
	var req struct {
		Status   string  `json:"status"`
		Reason   *string `json:"reason"`
		RemoteID string  `json:"remote_id"`
	}
	if err := readJSON(w, r, &req); err != nil {
		herr.Write(w, err)
		return
	}
	conv, seq, err := s.st.MessageStatus(r.Context(), b, r.PathValue("id"), req.Status, req.Reason, req.RemoteID)
	if err != nil {
		herr.Write(w, err)
		return
	}
	if seq > 0 {
		s.notify(r.Context(), conv)
	}
	w.WriteHeader(http.StatusNoContent)
}

// bridgeCheckMembers: a bridge (as itself or acting as anyone) may put into
// a conversation only its owner, its network's people and its own user
// (§10.2). A person may put in no bridged people, no one else's bridge
// user, and other household members in a portal only when its bridge
// relays them (§10.5, §10.6). convID is "" when creating.
func (s *Server) bridgeCheckMembers(ctx context.Context, p *auth.Principal, convID string, addrs []string) error {
	if p.Bridge == nil {
		return s.st.CheckPeopleInclude(ctx, p.User, convID, addrs)
	}
	for _, a := range addrs {
		if err := s.st.BridgeMayInclude(ctx, p.Bridge, a); err != nil {
			return err
		}
	}
	return nil
}

// readJSONLarge decodes a body whose size the caller already limited.
func readJSONLarge(r *http.Request, v any) error {
	if err := json.NewDecoder(r.Body).Decode(v); err != nil {
		return herr.BadRequestf("malformed JSON: " + err.Error())
	}
	return nil
}
