// SPDX-License-Identifier: AGPL-3.0-or-later

// Package api is the HTTP and WebSocket surface of the protocol (spec §4-§9).
package api

import (
	"context"
	"encoding/json"
	"log"
	"net/http"
	"net/netip"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"homewren/internal/auth"
	"homewren/internal/bridgehost"
	"homewren/internal/config"
	"homewren/internal/fed"
	"homewren/internal/herr"
	"homewren/internal/hub"
	"homewren/internal/limit"
	"homewren/internal/localaccess"
	"homewren/internal/media"
	"homewren/internal/mirror"
	"homewren/internal/push"
	"homewren/internal/store"
	"homewren/internal/thirdparty"
)

// Version is the server version in discovery: the release, plus the build's
// commit when known (cmd/homewren sets it from -ldflags or the Go build info).
var Version = "0.1.0"

type Server struct {
	cfg      config.Config
	st       *store.Store
	hub      *hub.Hub
	disk     *media.Disk
	recs     recordings
	limit    *limiter
	fails    *limit.Backoff // backoff after wrong passwords, shared with XMPP (LoginBackoff)
	places   placesNoted    // where people's sessions were used today (notePlace)
	unproven unproven       // fed/media uploads from older servers (fedUpload)
	fedEdits [64]sync.Mutex // edits forwarded to hosts, by message (forward)
	mux      *http.ServeMux

	// OnCallLeft hears that someone hung up, not just dropped off (xmpp.Server.CallLeft).
	OnCallLeft func(call, user string)

	pusher    Pusher // nil: Push profile off
	vapidKey  string
	pushQ     chan pushJob
	pushHosts push.Hosts // the operator's own push services; see push.Hosts

	media      Media         // the in-process SFU; nil: Calls profile off (calls_v2.go)
	fedCalls   fedCalls      // calls hosted on other servers (fed_calls.go)
	linkLimit  *limiter      // media links other servers ask for
	callWake   chan struct{} // a call started: sweep now
	laterWake  chan struct{} // a message to send later was written or changed (later.go)
	laterSlots chan struct{}
	callSinks  sync.Map // *wsConn → *callSink: each WebSocket's media frames

	proxySeen atomic.Pointer[proxySighting] // a third-party proxy or tunnel seen in request headers (spec §5.4, warn)
	proxies   proxyTracker                  // authenticated proxy sightings, before they become proxySeen
	tlsBind   tlsBinder                     // GET /tls-binding: signed proof of where TLS ends (tlsbinding.go)

	fed      *fed.Service // nil: Federation profile off (federation.go)
	fedAhead sync.Map     // domains told in the log that they are ahead of this database (fedEvents)

	bridgeLimit       *limit.Limiter // Bridges profile: each bridge's request budget (bridges.go)
	recordLimit       *limiter       // recordings each person may start (recording.go)
	bridgeCallLimit   *limiter       // incoming calls each bridge may start (bridge_calls.go)
	bridgeMissedLimit *limiter       // and those it may log that ring nobody
	botLimit          *limit.Limiter // Bots profile: each bot's sends per conversation (bots.go)
	openTimeout       time.Duration  // Bridges profile: how long open-chat waits for a bridge (bridges_open.go)

	reach reachState // reach, contact rules, requests and lookup (reach.go)

	closing   chan struct{} // closed by BeginShutdown (events.go)
	closeOnce sync.Once

	builtin builtinState // built-in bridges (builtin.go)

	local  *localaccess.Access // LAN and VPN addresses (addresses.go); nil: none
	mirror *mirror.Mirror      // people's status on other servers and networks (mirror.go)
}

// New wires the routes. The server is API-only: web clients are hosted
// elsewhere and call it cross-origin (CORS), like webmail and a mail server.
func New(cfg config.Config, st *store.Store, h *hub.Hub, disk *media.Disk) *Server {
	burst := cfg.AuthBurst
	if burst <= 0 {
		burst = 10
	}
	s := &Server{cfg: cfg, st: st, hub: h, disk: disk, limit: newLimiter(burst, 6*time.Second), fails: limit.NewBackoff(), mux: http.NewServeMux(), closing: make(chan struct{}),
		laterWake: make(chan struct{}, 1), laterSlots: make(chan struct{}, laterAtOnce),
		bridgeLimit: newBridgeLimit(cfg), botLimit: limit.New(botBurst, botRefill),
		recordLimit: newLimiter(recordBurst, recordRefill), linkLimit: newLimiter(linkBurst, linkRefill), bridgeCallLimit: newLimiter(bridgeCallBurst, bridgeCallRefill), bridgeMissedLimit: newLimiter(bridgeMissedBurst, bridgeCallRefill)}
	s.setFeatures()              // spec §2.1 (federation.go)
	s.loadPresence()             // spec §6.12 (presence.go)
	s.mirror = mirror.New(st, h) // works once RunMirror is called (mirror.go)
	// A peer's features or trust changed: wake the members of the
	// conversations that got conv.updated, and peers pulling this server.
	st.SetConvsUpdated(func(ids []string) {
		for _, id := range ids {
			s.notify(context.Background(), id)
			s.fedRevealed(id)
		}
	})
	// fedRoute sends writes in conversations hosted elsewhere to their host (federation.go).
	// bridgeAct resolves bridges' HFCP-Act-As (bridges.go); botGate keeps
	// bots' tokens to what bots may do (bots.go).
	a := func(fn http.HandlerFunc) http.HandlerFunc {
		return auth.Middleware(st, s.notePlace(s.noteProxy(s.bridgeAct(s.botGate(s.fedRoute(fn))))))
	}
	m := s.mux
	m.HandleFunc("GET /healthz", s.healthz)
	m.HandleFunc("GET /.well-known/hfcp", s.discovery)
	m.HandleFunc("POST /v1/auth/register", s.register)
	m.HandleFunc("POST /v1/auth/login", s.login)
	m.HandleFunc("POST /v1/auth/logout", a(s.logout))
	m.HandleFunc("GET /v1/me", a(s.me))
	m.HandleFunc("PATCH /v1/me", a(s.updateMe))
	m.HandleFunc("POST /v1/me/password", a(s.changePassword))
	m.HandleFunc("GET /v1/me/devices", a(s.myDevices))
	m.HandleFunc("DELETE /v1/me/devices/{id}", a(s.revokeMyDevice))
	m.HandleFunc("GET /v1/admin/users", a(s.requireAdmin(s.adminUsers)))
	m.HandleFunc("POST /v1/admin/users", a(s.requireAdmin(s.adminCreateUser)))
	m.HandleFunc("PATCH /v1/admin/users/{addr}", a(s.requireAdmin(s.adminUpdateUser)))
	m.HandleFunc("GET /v1/admin/settings", a(s.requireAdmin(s.adminSettings)))
	m.HandleFunc("PUT /v1/admin/blocked-hosts/{host}", a(s.requireAdmin(s.addBlockedHost)))
	m.HandleFunc("DELETE /v1/admin/blocked-hosts/{host}", a(s.requireAdmin(s.removeBlockedHost)))
	m.HandleFunc("GET /v1/blocked-hosts", s.blockedHosts)
	m.HandleFunc("GET /v1/tls-binding", s.tlsBinding)
	m.HandleFunc("GET /v1/addresses", a(s.addresses)) // local access (addresses.go)
	m.HandleFunc("PATCH /v1/admin/settings", a(s.requireAdmin(s.adminUpdateSettings)))
	m.HandleFunc("GET /v1/users", a(s.users))
	// Presence profile (spec §6.12, presence.go).
	m.HandleFunc("GET /v1/presence", a(s.presence))
	m.HandleFunc("GET /v1/me/status", a(s.myStatus))
	m.HandleFunc("PUT /v1/me/status", a(s.putStatus))
	m.HandleFunc("GET /v1/me/status-sharing", a(s.statusSharing)) // mirror.go
	m.HandleFunc("PUT /v1/me/status-sharing", a(s.putStatusSharing))
	// Reach, contact rules, requests and choosing the protocol (spec §6.10, reach.go).
	m.HandleFunc("GET /v1/lookup", a(s.lookup))
	m.HandleFunc("GET /v1/me/contact-rules", a(s.contactRules))
	m.HandleFunc("PATCH /v1/me/contact-rules", a(s.updateContactRules))
	m.HandleFunc("PUT /v1/me/contact-rules/allow", a(s.allowContact(true)))
	m.HandleFunc("DELETE /v1/me/contact-rules/allow", a(s.allowContact(false)))
	m.HandleFunc("GET /v1/requests", a(s.requests))
	m.HandleFunc("POST /v1/requests/{conv}/accept", a(s.acceptRequest))
	m.HandleFunc("POST /v1/requests/{conv}/decline", a(s.declineRequest))
	s.childRoutes(a) // children's accounts (spec §6.13, children.go)
	m.HandleFunc("GET /v1/sync", a(s.sync))
	m.HandleFunc("POST /v1/conversations", a(s.createConv))
	m.HandleFunc("GET /v1/conversations", a(s.listConvs))
	m.HandleFunc("GET /v1/conversations/{id}", a(s.getConv))
	m.HandleFunc("PATCH /v1/conversations/{id}", a(s.updateConv))
	m.HandleFunc("POST /v1/conversations/{id}/members", a(s.addMember))
	m.HandleFunc("DELETE /v1/conversations/{id}/members/{addr}", a(s.removeMember))
	m.HandleFunc("POST /v1/conversations/{id}/messages", a(s.send))
	m.HandleFunc("GET /v1/conversations/{id}/messages", a(s.history))
	m.HandleFunc("POST /v1/conversations/{id}/read", a(s.read))
	m.HandleFunc("GET /v1/messages/{id}", a(s.getMessage))
	m.HandleFunc("PATCH /v1/messages/{id}", a(s.edit))
	m.HandleFunc("DELETE /v1/messages/{id}", a(s.del))
	m.HandleFunc("PUT /v1/messages/{id}/reactions/{key}", a(s.react(true)))
	m.HandleFunc("DELETE /v1/messages/{id}/reactions/{key}", a(s.react(false)))
	m.HandleFunc("PUT /v1/messages/{id}/pin", a(s.pin(true)))
	m.HandleFunc("DELETE /v1/messages/{id}/pin", a(s.pin(false)))
	m.HandleFunc("GET /v1/conversations/{id}/pins", a(s.pinned))
	s.cardRoutes(a) // cards.go
	m.HandleFunc("GET /v1/events", a(s.events))
	m.HandleFunc("GET /v1/ws", s.ws)
	m.HandleFunc("POST /v1/media", a(s.upload))
	m.HandleFunc("GET /v1/media/{id}", s.download)
	m.HandleFunc("GET /v1/search", a(s.search))
	m.HandleFunc("POST /v1/conversations/{id}/later", a(s.addLater))
	m.HandleFunc("GET /v1/me/later", a(s.listLater))
	m.HandleFunc("PATCH /v1/later/{id}", a(s.changeLater))
	m.HandleFunc("DELETE /v1/later/{id}", a(s.cancelLater))
	// Federation profile (spec §12): admin pairing and the server-to-server API (federation.go).
	m.HandleFunc("POST /v1/admin/federation/invites", a(s.requireAdmin(s.fedCreateInvite)))
	m.HandleFunc("GET /v1/admin/federation/peers", a(s.requireAdmin(s.fedListPeers)))
	m.HandleFunc("POST /v1/admin/federation/peers", a(s.requireAdmin(s.fedAddPeer)))
	m.HandleFunc("PATCH /v1/admin/federation/peers/{domain}", a(s.requireAdmin(s.fedPatchPeer)))
	m.HandleFunc("DELETE /v1/admin/federation/peers/{domain}", a(s.requireAdmin(s.fedDeletePeer)))
	m.HandleFunc("POST /v1/fed/pair", s.fedPair)
	m.HandleFunc("GET /v1/fed/info", s.fedIn(s.fedInfo))
	m.HandleFunc("POST /v1/fed/presence", s.fedIn(s.fedPresence)) // mirror.go
	m.HandleFunc("GET /v1/fed/users/{username}", s.fedIn(s.fedUser))
	m.HandleFunc("GET /v1/fed/events", s.fedIn(s.fedEvents))
	m.HandleFunc("GET /v1/fed/conversations/{id}", s.fedIn(s.fedConv))
	m.HandleFunc("POST /v1/fed/conversations/{id}/messages", s.fedIn(s.fedSend))
	m.HandleFunc("POST /v1/fed/conversations/{id}/actions", s.fedIn(s.fedAction))
	m.HandleFunc("GET /v1/fed/calls/{id}", s.fedIn(s.fedCallState)) // fed_calls.go
	m.HandleFunc("POST /v1/fed/calls/{id}/link", s.fedIn(s.fedLink))
	m.HandleFunc("POST /v1/fed/media", s.fedUpload) // streams the file; authenticates itself
	m.HandleFunc("GET /v1/fed/media/{id}", s.fedIn(s.fedDownload))
	m.HandleFunc("PUT /v1/push/subscription", a(s.setPushSub))
	m.HandleFunc("DELETE /v1/push/subscription", a(s.delPushSub))
	m.HandleFunc("POST /v1/conversations/{id}/call", a(s.startCall))
	m.HandleFunc("GET /v1/conversations/{id}/call", a(s.getCall))
	m.HandleFunc("POST /v1/calls/{id}/join", a(s.joinCall))
	m.HandleFunc("POST /v1/calls/{id}/decline", a(s.callAction(s.declineCall)))
	m.HandleFunc("POST /v1/calls/{id}/leave", a(s.callAction(s.leaveCall)))
	m.HandleFunc("POST /v1/calls/{id}/recording", a(s.startRecording))
	m.HandleFunc("DELETE /v1/calls/{id}/recording", a(s.stopRecording))
	m.HandleFunc("POST /v1/calls/{id}/end", a(s.callAction(s.endCall)))
	// Bridges profile (spec §10, bridges.go).
	m.HandleFunc("POST /v1/admin/bridges", a(s.requireAdmin(s.adminCreateBridge)))
	m.HandleFunc("GET /v1/admin/bridges", a(s.requireAdmin(s.adminBridges)))
	m.HandleFunc("PATCH /v1/admin/bridges/{id}", a(s.requireAdmin(s.updateBridge(true))))
	m.HandleFunc("POST /v1/admin/bridges/{id}/token", a(s.requireAdmin(s.bridgeToken(true))))
	m.HandleFunc("DELETE /v1/admin/bridges/{id}", a(s.requireAdmin(s.deleteBridge(true))))
	m.HandleFunc("GET /v1/me/bridges", a(s.myBridges))
	m.HandleFunc("POST /v1/me/bridges", a(s.myCreateBridge))
	m.HandleFunc("PATCH /v1/me/bridges/{id}", a(s.updateBridge(false)))
	m.HandleFunc("POST /v1/me/bridges/{id}/token", a(s.bridgeToken(false)))
	m.HandleFunc("DELETE /v1/me/bridges/{id}", a(s.deleteBridge(false)))
	s.builtinRoutes(a) // built-in bridges (builtin.go)
	m.HandleFunc("GET /v1/bridge", a(s.bridgeOnly(s.bridgeSelf)))
	m.HandleFunc("PATCH /v1/bridge", a(s.bridgeOnly(s.bridgeDeclare)))
	m.HandleFunc("PUT /v1/bridge/users/{addr}", a(s.bridgeOnly(s.bridgePutUser)))
	m.HandleFunc("GET /v1/bridge/users/{addr}", a(s.bridgeOnly(s.bridgeUser)))
	m.HandleFunc("PUT /v1/bridge/users/{addr}/presence", a(s.bridgeOnly(s.bridgePresence))) // bridge_presence.go
	m.HandleFunc("GET /v1/bridge/owner/presence", a(s.bridgeOnly(s.bridgeOwnerPresence)))   // mirror.go
	m.HandleFunc("GET /v1/bridge/users", a(s.bridgeOnly(s.bridgeUsers)))
	m.HandleFunc("POST /v1/bridge/conversations", a(s.bridgeOnly(s.bridgeCreatePortal)))
	m.HandleFunc("GET /v1/bridge/conversations", a(s.bridgeOnly(s.bridgePortal)))
	m.HandleFunc("PUT /v1/bridge/conversations/{id}/servers", a(s.bridgeOnly(s.bridgeServers)))
	m.HandleFunc("POST /v1/bridge/conversations/{id}/import", a(s.bridgeOnly(s.bridgeImport)))
	m.HandleFunc("GET /v1/bridge/messages", a(s.bridgeOnly(s.bridgeMessage)))
	m.HandleFunc("POST /v1/bridge/messages/{id}/status", a(s.bridgeOnly(s.bridgeStatus)))
	s.bridgeCallRoutes(a) // calls through a bridge (bridge_calls.go)
	m.HandleFunc("POST /v1/bridge/opens/{id}", a(s.bridgeOnly(s.bridgeOpened)))
	// Bots profile (spec §11, bots.go).
	m.HandleFunc("POST /v1/bots", a(s.createBot))
	m.HandleFunc("GET /v1/bots", a(s.myBots))
	m.HandleFunc("PATCH /v1/bots/{addr}", a(s.updateBot))
	m.HandleFunc("POST /v1/bots/{addr}/token", a(s.botToken))
	m.HandleFunc("DELETE /v1/bots/{addr}", a(s.deleteBot))
	m.HandleFunc("PUT /v1/bots/{addr}/commands", a(s.setCommands))
	m.HandleFunc("POST /v1/bots/{addr}/webhooks", a(s.createWebhook))
	m.HandleFunc("GET /v1/bots/{addr}/webhooks", a(s.listWebhooks))
	m.HandleFunc("DELETE /v1/bots/{addr}/webhooks/{hook}", a(s.deleteWebhook))
	m.HandleFunc("GET /v1/admin/bots", a(s.requireAdmin(s.adminBots)))
	m.HandleFunc("PATCH /v1/admin/bots/{addr}", a(s.requireAdmin(s.adminUpdateBot)))
	m.HandleFunc("GET /v1/conversations/{id}/commands", a(s.convCommands))
	m.HandleFunc("POST /v1/conversations/{id}/commands", a(s.invoke))
	m.HandleFunc("POST /v1/messages/{id}/actions/{action}", a(s.press))
	m.HandleFunc("POST /v1/interactions/{id}/respond", a(s.respond))
	m.HandleFunc("POST /v1/hooks/{id}/{secret}", s.postWebhook)
	m.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) { herr.Write(w, herr.NotFoundf("no such endpoint")) })
	return s
}

// allowedOrigin returns the value for Access-Control-Allow-Origin, or "".
func (s *Server) allowedOrigin(origin string) string {
	for _, o := range s.cfg.CORSOrigins {
		if o == "*" {
			return "*"
		}
		if o == origin {
			return origin
		}
	}
	return ""
}

// cors adds CORS headers for allowed origins and answers preflights.
// Bearer tokens (never cookies) carry auth, so allowing any origin exposes no
// ambient credentials.
func (s *Server) cors(w http.ResponseWriter, r *http.Request) bool {
	origin := r.Header.Get("Origin")
	if origin == "" {
		return false
	}
	h := w.Header()
	h.Add("Vary", "Origin")
	allow := s.allowedOrigin(origin)
	if allow == "" {
		return false
	}
	h.Set("Access-Control-Allow-Origin", allow)
	h.Set("Access-Control-Expose-Headers", "Accept-Ranges, Content-Range, Content-Length")
	if r.Method == http.MethodOptions && r.Header.Get("Access-Control-Request-Method") != "" {
		h.Set("Access-Control-Allow-Methods", "GET, POST, PUT, PATCH, DELETE")
		h.Set("Access-Control-Allow-Headers", "Authorization, Content-Type, X-Filename, HFCP-Act-As, Range")
		h.Set("Access-Control-Max-Age", "600")
		w.WriteHeader(http.StatusNoContent)
		return true
	}
	return false
}

func (s *Server) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	defer func() {
		if v := recover(); v != nil {
			if v == http.ErrAbortHandler {
				panic(v)
			}
			log.Printf("panic: %s %s: %v", r.Method, r.URL.Path, v)
			herr.Write(w, herr.New(herr.Internal, "internal error"))
		}
	}()
	secure := s.secure(r)
	if !secure && !s.cfg.Insecure && r.URL.Path != "/healthz" {
		herr.Write(w, herr.New(herr.TransportInsecure, "this server only accepts encrypted (HTTPS) connections"))
		return
	}
	if secure && !onLocal(r) { // on a self-signed address it could stop a browser from accepting the certificate (§5.1)
		w.Header().Set("Strict-Transport-Security", "max-age=31536000")
	}
	// Third parties: refused like plaintext, or noted as a warning (spec §5.4).
	if r.URL.Path != "/healthz" {
		if err := s.checkThirdParty(r); err != nil {
			herr.Write(w, err)
			return
		}
	}
	if s.cors(w, r) {
		return
	}
	bodyDeadline(w, r) // deadline.go
	r, done := finishWrites(r)
	defer done()
	s.mux.ServeHTTP(w, r)
}

// --- helpers ---

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	json.NewEncoder(w).Encode(v)
}

func readJSON(w http.ResponseWriter, r *http.Request, v any) error {
	r.Body = http.MaxBytesReader(w, r.Body, 1<<20)
	if err := json.NewDecoder(r.Body).Decode(v); err != nil {
		return herr.BadRequestf("malformed JSON: " + err.Error())
	}
	return nil
}

func intParam(r *http.Request, name string, def, min, max int64) (int64, error) {
	v := r.URL.Query().Get(name)
	if v == "" {
		return def, nil
	}
	n, err := strconv.ParseInt(v, 10, 64)
	if err != nil || n < min {
		return 0, herr.BadRequestf("bad " + name)
	}
	if n > max {
		n = max
	}
	return n, nil
}

func principal(r *http.Request) *auth.Principal { return auth.From(r.Context()) }

// notify wakes the current members of a conversation plus any extra users
// (a removed member must still see their member.removed).
func (s *Server) notify(ctx context.Context, convID string, extra ...string) {
	users, err := s.st.MemberIDs(context.WithoutCancel(ctx), convID)
	if err != nil {
		log.Printf("notify %s: %v", convID, err)
	}
	s.hub.Wake(append(users, extra...)...)
	s.fedWake()
}

// remoteAddr is the TCP peer.
func remoteAddr(r *http.Request) (netip.Addr, bool) {
	ap, err := netip.ParseAddrPort(r.RemoteAddr)
	if err != nil {
		return netip.Addr{}, false
	}
	return ap.Addr().Unmap(), true
}

func (s *Server) trusted(a netip.Addr) bool {
	for _, p := range s.cfg.TrustedProxies {
		if p.Contains(a) {
			return true
		}
	}
	return false
}

// secure: the client's connection was encrypted, either directly (TLS here)
// or to a trusted reverse proxy that says so. The proxy-to-server hop may be
// plain HTTP; it must be local.
func (s *Server) secure(r *http.Request) bool {
	if r.TLS != nil || bridgehost.IsPrivate(r) { // TLS, or homewren's own private socket (§10.10)
		return true
	}
	a, ok := remoteAddr(r)
	if !ok || !s.trusted(a) {
		return false
	}
	protos := r.Header.Values("X-Forwarded-Proto")
	for _, f := range r.Header.Values("Forwarded") {
		for _, part := range strings.FieldsFunc(f, func(c rune) bool { return c == ';' || c == ',' }) {
			if k, v, ok := strings.Cut(strings.TrimSpace(part), "="); ok && strings.EqualFold(k, "proto") {
				protos = append(protos, strings.Trim(v, `"`))
			}
		}
	}
	if len(protos) == 0 {
		return false
	}
	for _, v := range protos {
		for _, p := range strings.Split(v, ",") {
			if !strings.EqualFold(strings.TrimSpace(p), "https") {
				return false // every hop the proxies report must have been HTTPS
			}
		}
	}
	return true
}

// clientIP is the TCP peer, or behind trusted proxies the right-most
// X-Forwarded-For address that isn't itself a trusted proxy.
func (s *Server) clientIP(r *http.Request) string {
	a, ok := remoteAddr(r)
	if !ok {
		return r.RemoteAddr
	}
	if s.trusted(a) && !onLocal(r) { // nobody proxies to the local TLS listener: a header there is a claim
		var hops []string
		for _, v := range r.Header.Values("X-Forwarded-For") {
			hops = append(hops, strings.Split(v, ",")...)
		}
		for i := len(hops) - 1; i >= 0; i-- {
			h, err := netip.ParseAddr(strings.TrimSpace(hops[i]))
			if err != nil {
				break
			}
			if !s.trusted(h.Unmap()) {
				return h.Unmap().String()
			}
		}
	}
	return a.String()
}

// placesNoted remembers which places were written down today, so that isn't
// done on every request.
type placesNoted struct {
	mu  sync.Mutex
	day int64
	m   map[string]bool
}

// notePlace writes down, once a day, that a person's session is in use at
// this address: from there they can sign in whatever strangers guess elsewhere
// (signInPlace). Bots and bridges have no password.
func (s *Server) notePlace(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		p := principal(r)
		if p.User.Kind == "" && s.st.BridgeOfUser(p.User.ID) == nil && !bridgehost.IsPrivate(r) {
			place := limit.IPKey(s.clientIP(r))
			if s.places.first(p.User.ID+" "+place, time.Now().Unix()/86400) {
				s.st.NotePlace(r.Context(), p.User.ID, place)
			}
		}
		next(w, r)
	}
}

func (n *placesNoted) first(k string, day int64) bool {
	n.mu.Lock()
	defer n.mu.Unlock()
	if n.day != day || len(n.m) >= limit.DefaultMax {
		n.day, n.m = day, map[string]bool{}
	}
	if n.m[k] {
		return false
	}
	n.m[k] = true
	return true
}

// limiter is a token bucket per key (internal/limit: stale buckets are
// evicted, never the whole map).
type limiter = limit.Limiter

func newLimiter(burst int, refill time.Duration) *limiter { return limit.New(burst, refill) }

// LoginBackoff is the per-account backoff after wrong passwords; the XMPP
// front door shares it, so guesses count against an account whichever way
// they come.
func (s *Server) LoginBackoff() *limit.Backoff { return s.fails }

// --- discovery and health ---

func (s *Server) healthz(w http.ResponseWriter, r *http.Request) {
	if err := s.st.Pool.Ping(r.Context()); err != nil {
		http.Error(w, "database unavailable", http.StatusServiceUnavailable)
		return
	}
	w.Write([]byte("ok\n"))
}

func (s *Server) discovery(w http.ResponseWriter, r *http.Request) {
	var domain *string
	if s.cfg.Domain != "" {
		domain = &s.cfg.Domain
	}
	d := map[string]any{
		"hfcp":   "0.1",
		"api":    s.apiFor(r),
		"server": map[string]string{"name": "homewren", "version": Version},
		"domain": domain,
		"limits": map[string]any{"group_size": s.st.Settings().GroupLimit, "upload_bytes": s.cfg.UploadMax, "upload_quota_bytes": s.cfg.UploadQuota},
	}
	d["registration"] = "closed"
	if s.st.RegistrationOpen() {
		d["registration"] = "open"
	}
	profiles := []string{"core", "media", "search", "admin"}
	if s.pusher != nil {
		profiles = append(profiles, "push")
		d["push"] = map[string]any{"vapid_key": s.vapidKey, "hosts": s.pushHostList()}
	}
	if s.media != nil {
		profiles = append(profiles, "calls")
		d["calls"] = s.callsDiscovery() // v2: media through homewren itself, negotiated on the WebSocket
	}
	if x := s.xmppDiscovery(); x != nil {
		profiles = append(profiles, "xmpp")
		d["xmpp"] = x
	}
	profiles = append(profiles, "presence")
	profiles = append(profiles, "bridges")
	profiles = append(profiles, "bots")
	d["bots"] = s.botsDiscovery()
	d["profiles"] = profiles
	s.fedDiscovery(d)
	d["third_party"] = map[string]any{"refused": true, "list_version": thirdparty.Version(), "hosts": len(thirdparty.All()), "warnings": s.thirdPartyWarnings()}
	if s.cfg.Insecure {
		d["insecure"] = true // clients should warn: test mode, no encryption
	}
	if st, _ := s.ProxyPinState(); st != "" {
		d["tls"] = map[string]string{"proxy_pins": st} // spec §5.4: why a lock is red
	}
	writeJSON(w, 200, d)
}
