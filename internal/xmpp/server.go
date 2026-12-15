// SPDX-License-Identifier: AGPL-3.0-or-later

// Package xmpp is the XMPP front door (spec §14): existing XMPP apps
// (Conversations, Monal, Gajim, Dino) sign in as clients of this server's
// users and chat through the same core as HCP apps. It is a hand-rolled
// RFC 6120/6121 server on encoding/xml (see docs/09-DECISIONS.md): every
// message goes through internal/store and the hub, so XMPP sessions are
// devices like any other, and each XMPP identifier maps onto an HCP one.
//
// There is no server-to-server XMPP and no end-to-end encryption (OMEMO) in
// this phase, and no XEP-0357 push: the usual app servers relay to Google or
// Apple, which principle 10 forbids.
package xmpp

import (
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"encoding/base64"
	"errors"
	"fmt"
	"log"
	"net"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"hcpd/internal/hub"
	"hcpd/internal/media"
	"hcpd/internal/store"
)

// Config is the XMPP listener's configuration.
type Config struct {
	Domain       string      // the XMPP domain: JIDs are user@Domain
	MUCDomain    string      // groups as rooms: <conversation id>@MUCDomain (default groups.<Domain>)
	UploadDomain string      // HTTP upload service (default upload.<Domain>)
	Addr         string      // client port with STARTTLS (5222); "" = off
	TLSAddr      string      // direct TLS port (XEP-0368, 5223); "" = off
	TLS          *tls.Config // the server's certificate; nil only in test mode
	Insecure     bool        // test mode: allow authentication without TLS when TLS is nil
	PublicURL    string      // the HTTPS API base, for upload slots
	UploadMax    int64
	AuthBurst    int           // SASL attempts per client address before rate limiting
	ResumeFor    time.Duration // how long a stream-management session waits to be resumed (default 5 min)

	// Server-to-server XMPP (spec §14.10): on when the server federates openly
	// (HCP_FEDERATION open or both). Peers authenticate with certificates
	// (SASL EXTERNAL) or dialback (XEP-0220); every dial and every peer
	// domain goes through the third-party checks (§5.4).
	S2S             bool
	S2SAddr         string                                            // server port with STARTTLS (5269); "" = off
	S2STLSAddr      string                                            // direct TLS server port (XEP-0368, 5270); "" = off
	S2SRoots        *x509.CertPool                                    // roots for peers' certificates; nil = the system's (WebPKI)
	S2SResolve      func(ctx context.Context, domain string) []Target // where a domain's server listens; nil = DNS SRV
	S2SAllowPrivate bool                                              // dial peers at loopback/private addresses (tests); never for open federation
	S2SNoClientCert bool                                              // don't offer our certificate to peers, so they use dialback

	// Components (XEP-0114, spec §14.13): gateways registered as bridges.
	ComponentAddr       string  // the component port (5347); "" = off (the default)
	ComponentKeyFile    string  // the key components' secrets derive from (outside the database)
	ComponentLAN        bool    // accept components from the LAN too, not just the loopback (HCP_XMPP_COMPONENT_LAN)
	ComponentAnyAddress bool    // accept components from anywhere (HCP_XMPP_COMPONENT_ANY_ADDRESS)
	ComponentBurst      int     // a component's stanza budget (default 300)
	ComponentRate       float64 // and refill per second (default 50)
}

// Target is one place a server domain listens.
type Target struct {
	Addr   string // host:port
	Direct bool   // TLS from the first byte (xmpps-server)
}

// OnMessage is called after an XMPP client stored a new message, to queue
// HCP push wake-ups for the other members' devices.
type OnMessage func(convID, msgID, senderID string, n int64)

// Server accepts XMPP client connections.
type Server struct {
	cfg     Config
	st      *store.Store
	hub     *hub.Hub
	talked  talkLog // remote JIDs users' own sessions wrote to (reach.go)
	disk    *media.Disk
	limit   *limiter
	linkKey []byte
	OnMsg   OnMessage

	mu       sync.Mutex
	sessions map[string]map[*session]struct{} // by user id: bound sessions (attached or waiting to resume)
	smIDs    map[string]*session              // resumable sessions by stream-management id
	links    sync.Map                         // file id -> download slot already recorded

	s2sMu   sync.Mutex
	outs    map[string]*outConn           // outgoing server connections by "from|to"
	remotes map[string]*session           // remote XMPP contacts by bare JID: deliver their events
	dbKey   []byte                        // dialback secret
	pending map[string]chan bool          // dialback verifications waiting, by stream id
	pushes  map[string]context.CancelFunc // XEP-0357 watchers by device|app server|node

	compMu   sync.Mutex
	comps    map[string]*compConn // live components by domain (component.go)
	compJIDs sync.Map             // localpart -> a component user's JID ("" for none)

	// Counters of authenticated incoming server streams, by method.
	S2SExternal, S2SDialback atomic.Int64
}

// New prepares a server. Call Serve or ServeListener to accept connections.
func New(ctx context.Context, cfg Config, st *store.Store, h *hub.Hub, disk *media.Disk) (*Server, error) {
	if cfg.Domain == "" {
		return nil, errors.New("xmpp: a domain is required")
	}
	if cfg.TLS == nil && !cfg.Insecure {
		return nil, errors.New("xmpp: TLS is required")
	}
	if cfg.MUCDomain == "" {
		cfg.MUCDomain = "groups." + cfg.Domain
	}
	if cfg.UploadDomain == "" {
		cfg.UploadDomain = "upload." + cfg.Domain
	}
	if cfg.AuthBurst <= 0 {
		cfg.AuthBurst = 10
	}
	if cfg.ResumeFor <= 0 {
		cfg.ResumeFor = 5 * time.Minute
	}
	if cfg.TLS != nil {
		cfg.TLS = cfg.TLS.Clone()
		cfg.TLS.NextProtos = []string{"xmpp-client"}
	}
	key, err := st.Secret(ctx, "xmpp_link_key", func() ([]byte, error) {
		b := make([]byte, 32)
		_, err := rand.Read(b)
		return b, err
	})
	if err != nil {
		return nil, err
	}
	s := &Server{cfg: cfg, st: st, hub: h, disk: disk, limit: newLimiter(cfg.AuthBurst, 6*time.Second), linkKey: key,
		sessions: map[string]map[*session]struct{}{}, smIDs: map[string]*session{},
		outs: map[string]*outConn{}, remotes: map[string]*session{}, pending: map[string]chan bool{}, comps: map[string]*compConn{}}
	s.dbKey = make([]byte, 32)
	rand.Read(s.dbKey)
	if cfg.S2S {
		if cfg.TLS == nil {
			return nil, errors.New("xmpp: server-to-server needs a TLS certificate")
		}
		if err := s.startRemotes(ctx); err != nil {
			return nil, err
		}
		go s.watchRemotes(ctx)
		if err := s.startPushes(ctx); err != nil {
			return nil, err
		}
	}
	// A gateway works for its owner only while their reach is open
	// (§14.13): below it, it forgets them at once.
	st.SetReachChanged(func(userID, reach string) {
		if reach == store.ReachOpen {
			return
		}
		s.compMu.Lock()
		var list []*compConn
		for _, c := range s.comps {
			if c.b.OwnerID == userID {
				list = append(list, c)
			}
		}
		s.compMu.Unlock()
		if len(list) == 0 {
			return
		}
		p, kind, err := st.LocalUserByID(context.Background(), userID)
		if err != nil || kind != "person" {
			return
		}
		for _, c := range list {
			c.forget(p)
		}
	})
	return s, nil
}

// Serve listens on the configured ports until ctx ends.
func (s *Server) Serve(ctx context.Context) error {
	errc := make(chan error, 5)
	n := 0
	for _, l := range []struct {
		addr        string
		direct, s2s bool
	}{{s.cfg.Addr, false, false}, {s.cfg.TLSAddr, true, false}, {s.cfg.S2SAddr, false, true}, {s.cfg.S2STLSAddr, true, true}} {
		if l.addr == "" || (l.direct && s.cfg.TLS == nil) || (l.s2s && !s.cfg.S2S) {
			continue
		}
		ln, err := net.Listen("tcp", l.addr)
		if err != nil {
			return err
		}
		n++
		go func(direct, s2s bool) {
			if s2s {
				errc <- s.ServeS2SListener(ctx, ln, direct)
			} else {
				errc <- s.ServeListener(ctx, ln, direct)
			}
		}(l.direct, l.s2s)
	}
	if s.cfg.ComponentAddr != "" {
		ln, err := net.Listen("tcp", s.cfg.ComponentAddr)
		if err != nil {
			return err
		}
		n++
		go func() { errc <- s.ServeComponentListener(ctx, ln) }()
	}
	if n == 0 {
		return errors.New("xmpp: no port to listen on")
	}
	return <-errc
}

// ServeListener accepts connections on l. direct means TLS from the first
// byte (XEP-0368); otherwise clients upgrade with STARTTLS.
func (s *Server) ServeListener(ctx context.Context, l net.Listener, direct bool) error {
	return s.accept(ctx, l, func(c net.Conn) { s.serveConn(ctx, c, direct) })
}

// ServeS2SListener accepts connections from other XMPP servers on l.
func (s *Server) ServeS2SListener(ctx context.Context, l net.Listener, direct bool) error {
	return s.accept(ctx, l, func(c net.Conn) { s.serveS2S(ctx, c, direct) })
}

func (s *Server) accept(ctx context.Context, l net.Listener, serve func(net.Conn)) error {
	go func() { <-ctx.Done(); l.Close() }()
	for {
		c, err := l.Accept()
		if err != nil {
			if ctx.Err() != nil {
				return nil
			}
			var ne net.Error
			if errors.As(err, &ne) && ne.Timeout() {
				time.Sleep(100 * time.Millisecond)
				continue
			}
			return err
		}
		go serve(c)
	}
}

// --- JIDs ---

// jid is a parsed address.
type jid struct{ local, domain, resource string }

func parseJID(s string) jid {
	var j jid
	rest := s
	if i := strings.IndexByte(rest, '/'); i >= 0 {
		j.resource = rest[i+1:]
		rest = rest[:i]
	}
	if i := strings.IndexByte(rest, '@'); i >= 0 {
		j.local = strings.ToLower(rest[:i])
		rest = rest[i+1:]
	}
	j.domain = strings.ToLower(rest)
	return j
}

func (j jid) bare() string {
	if j.local == "" {
		return j.domain
	}
	return j.local + "@" + j.domain
}

// user is the localpart as an HCP username or bridged address: JID
// escaping undone (XEP-0106), for JIDs on this server's domain.
func (j jid) user() string { return unescapeLocal(j.local) }

func (s *Server) userJID(localpart string) string {
	if strings.HasPrefix(localpart, "xmpp:") {
		return store.StripScheme(localpart) // an XMPP contact: their own JID
	}
	if i := strings.LastIndexByte(localpart, '@'); i >= 0 {
		return escapeLocal(localpart[:i]) + "@" + localpart[i+1:] // a federated member's qualified address
	}
	if j, ok := s.compJID(localpart); ok {
		return j // a component's bridged user: their JID on the gateway (§14.13)
	}
	return escapeLocal(localpart) + "@" + s.cfg.Domain
}

// jidEscapes are the characters XEP-0106 escapes in a JID's localpart.
// Bridged addresses need them: matrix/bob:matrix.org is the JID
// matrix\2fbob\3amatrix.org (spec §3.2, §14.3). "*" needs none.
const jidEscapes = " \"&'/:<>@"

// escapeLocal applies XEP-0106 to a localpart. A backslash is escaped only
// where it would start an escape sequence.
func escapeLocal(lp string) string {
	if !strings.ContainsAny(lp, jidEscapes+"\\") {
		return lp
	}
	var b strings.Builder
	for i := 0; i < len(lp); i++ {
		c := lp[i]
		switch {
		case strings.IndexByte(jidEscapes, c) >= 0:
			fmt.Fprintf(&b, "\\%02x", c)
		case c == '\\' && escapeAt(lp, i):
			b.WriteString(`\5c`)
		default:
			b.WriteByte(c)
		}
	}
	return b.String()
}

// escapeAt reports whether s has an escape sequence (\20 … \5c) at i.
func escapeAt(s string, i int) bool {
	if i+3 > len(s) || s[i] != '\\' {
		return false
	}
	switch strings.ToLower(s[i+1 : i+3]) {
	case "20", "22", "26", "27", "2f", "3a", "3c", "3e", "40", "5c":
		return true
	}
	return false
}

// unescapeLocal undoes XEP-0106.
func unescapeLocal(lp string) string {
	if !strings.Contains(lp, `\`) {
		return lp
	}
	var b strings.Builder
	for i := 0; i < len(lp); i++ {
		if escapeAt(lp, i) {
			v, _ := strconv.ParseUint(lp[i+1:i+3], 16, 8)
			b.WriteByte(byte(v))
			i += 2
			continue
		}
		b.WriteByte(lp[i])
	}
	return b.String()
}

func (s *Server) roomJID(convID string) string { return convID + "@" + s.cfg.MUCDomain }

// localpartOfAddr maps an HCP address (bare, or qualified with this server's
// domain) to a localpart; remote addresses come back unchanged.
func (s *Server) localpartOfAddr(addr string) string {
	if lp, dom, ok := strings.Cut(addr, "@"); ok && (dom == s.st.Domain || dom == s.cfg.Domain) {
		return lp
	}
	return store.StripScheme(addr) // an XMPP contact's key is xmpp:<bare JID> (spec §3.2)
}

// --- registry ---

func (s *Server) register(ss *session) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.sessions[ss.user.ID] == nil {
		s.sessions[ss.user.ID] = map[*session]struct{}{}
	}
	s.sessions[ss.user.ID][ss] = struct{}{}
}

func (s *Server) unregister(ss *session) {
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.sessions[ss.user.ID], ss)
	if len(s.sessions[ss.user.ID]) == 0 {
		delete(s.sessions, ss.user.ID)
	}
	if ss.smID != "" && s.smIDs[ss.smID] == ss {
		delete(s.smIDs, ss.smID)
	}
}

// sessionsOf returns a user's bound sessions.
func (s *Server) sessionsOf(userID string) []*session {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]*session, 0, len(s.sessions[userID]))
	for ss := range s.sessions[userID] {
		out = append(out, ss)
	}
	return out
}

// allSessions returns every bound session.
func (s *Server) allSessions() []*session {
	s.mu.Lock()
	defer s.mu.Unlock()
	var out []*session
	for _, m := range s.sessions {
		for ss := range m {
			out = append(out, ss)
		}
	}
	return out
}

// --- helpers ---

func randID(n int) string {
	b := make([]byte, n)
	rand.Read(b)
	return base64.RawURLEncoding.EncodeToString(b)
}

func (s *Server) mac(parts ...string) string {
	m := hmac.New(sha256.New, s.linkKey)
	for _, p := range parts {
		m.Write([]byte(p))
		m.Write([]byte{0})
	}
	return base64.RawURLEncoding.EncodeToString(m.Sum(nil)[:18])
}

func logf(format string, args ...any) { log.Printf("xmpp: "+format, args...) }

// limiter is a per-address token bucket for SASL attempts.
type limiter struct {
	mu     sync.Mutex
	burst  float64
	refill time.Duration
	b      map[string]*bucket
}

type bucket struct {
	tokens float64
	last   time.Time
}

func newLimiter(burst int, refill time.Duration) *limiter {
	return &limiter{burst: float64(burst), refill: refill, b: map[string]*bucket{}}
}

func (l *limiter) allow(key string) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	now := time.Now()
	if len(l.b) > 10000 {
		l.b = map[string]*bucket{}
	}
	b := l.b[key]
	if b == nil {
		b = &bucket{tokens: l.burst, last: now}
		l.b[key] = b
	}
	b.tokens += float64(now.Sub(b.last)) / float64(l.refill)
	if b.tokens > l.burst {
		b.tokens = l.burst
	}
	b.last = now
	if b.tokens < 1 {
		return false
	}
	b.tokens--
	return true
}
