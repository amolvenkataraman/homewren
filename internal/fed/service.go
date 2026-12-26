// SPDX-License-Identifier: AGPL-3.0-or-later

package fed

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"os"
	"regexp"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"
	"unicode"

	"homewren/internal/herr"
	"homewren/internal/ids"
	"homewren/internal/limit"
	"homewren/internal/media"
	"homewren/internal/safe"
	"homewren/internal/store"
	"homewren/internal/thirdparty"
)

// Modes (HOMEWREN_FEDERATION).
const (
	ModeOff    = "off"
	ModeClosed = "closed" // paired servers only
	ModeOpen   = "open"   // any HFCP server, authenticated by its domain
	ModeBoth   = "both"
)

// Options configure the service.
type Options struct {
	Domain       string // this server's domain (required)
	URL          string // this server's API base as peers reach it, https://…/v1
	Mode         string // closed | open | both
	RootCAs      *x509.CertPool
	VerifyDomain bool // check a pairing peer's domain via https://<domain>/.well-known/hfcp
	// DiscoveryURL gives the discovery URL of a domain (default
	// https://<domain>/.well-known/hfcp). Tests point it at local servers.
	DiscoveryURL func(domain string) string
	UploadMax    int64
	// FilesMax is how many bytes of files one open-tier server may have
	// stored here; a paired one, which an admin chose, ten times as many.
	// 0: no limit.
	FilesMax    int64
	PollTimeout time.Duration // long-poll wait per pull (default 25 s)
	OpenKeyTTL  time.Duration // how long an open peer's key is cached (default 1 h)
	// Acquaintance is how long an open-tier server that shares no conversation
	// with us is still pulled from after the last contact (default 10 min).
	Acquaintance time.Duration
	// OpenAllowPrivate lets open-tier connections reach loopback, private and
	// link-local addresses. Off in production: an open peer is anyone with a
	// domain, and its DNS must not steer this server into the household LAN.
	// Paired peers may always use private addresses (VPN, LAN). Tests set it.
	OpenAllowPrivate bool
}

// Service runs federation for one server.
type Service struct {
	// fallback, when set, reaches an address whose domain runs no HFCP server
	// over another network (the XMPP server's EnsureContact). SetFallback.
	fallback atomic.Pointer[FallbackFunc]

	st   *store.Store
	disk *media.Disk
	id   *Identity
	opt  Options
	http *http.Client

	// OnApplied is called after a peer's event changed something here (to
	// wake clients and send pushes).
	OnApplied func(*store.Applied)
	// ClientIP says where a request came from, also behind a proxy.
	ClientIP func(*http.Request) string

	// lookups bounds the discovery fetches that requests from servers not
	// verified yet can cause, for each address they come from.
	lookups *limit.Limiter

	fullMu sync.Mutex
	full   map[string]time.Time // peers whose files went over FilesMax, and when that was last logged

	down  downPeers // peers that couldn't be reached a moment ago (down.go)
	mu    sync.Mutex
	locks map[string]*sync.Mutex
	// private is the address (host:port) in each paired peer's URL, by domain:
	// the only ones this server will dial on a private network (see
	// Options.OpenAllowPrivate).
	private map[string]string
	loops   map[string]*pull
	ctx     context.Context

	wakeMu sync.Mutex
	wakeCh chan struct{}
}

// New makes the service. Call Start to begin pulling from peers.
func New(st *store.Store, disk *media.Disk, id *Identity, opt Options) *Service {
	if opt.PollTimeout == 0 {
		opt.PollTimeout = 25 * time.Second
	}
	if opt.Acquaintance == 0 {
		opt.Acquaintance = 10 * time.Minute
	}
	if opt.OpenKeyTTL == 0 {
		opt.OpenKeyTTL = time.Hour
	}
	if opt.DiscoveryURL == nil {
		opt.DiscoveryURL = func(d string) string { return "https://" + d + "/.well-known/hfcp" }
	}
	if opt.UploadMax == 0 {
		opt.UploadMax = 26214400
	}
	dialer := &net.Dialer{Timeout: dialTimeout, KeepAlive: 30 * time.Second}
	f := &Service{}
	tr := &http.Transport{
		DialContext:         thirdparty.DialContext(f.guardedDial(dialer)),
		TLSClientConfig:     &tls.Config{RootCAs: opt.RootCAs, MinVersion: tls.VersionTLS12},
		ForceAttemptHTTP2:   true,
		MaxIdleConnsPerHost: 4,
		IdleConnTimeout:     90 * time.Second,
		TLSHandshakeTimeout: 10 * time.Second,
		// The size limits below count what a peer sends, so nothing may grow
		// after it.
		DisableCompression: true,
	}
	*f = Service{st: st, disk: disk, id: id, opt: opt, private: map[string]string{},
		http: &http.Client{
			Transport: thirdparty.Transport(tr),
			// A signature covers one path; never follow a redirect.
			CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
		},
		locks: map[string]*sync.Mutex{}, loops: map[string]*pull{}, full: map[string]time.Time{}, wakeCh: make(chan struct{}),
		lookups:  limit.New(20, 10*time.Second),
		ClientIP: func(r *http.Request) string { return r.RemoteAddr }}
	return f
}

// guardedDial refuses connections to non-public addresses unless the host is
// a paired peer's (or the operator allowed it for open peers). The check runs
// on the resolved address, after DNS, so a rebinding answer can't slip past.
func (f *Service) guardedDial(d *net.Dialer) func(ctx context.Context, network, addr string) (net.Conn, error) {
	return func(ctx context.Context, network, addr string) (net.Conn, error) {
		host, _, err := net.SplitHostPort(addr)
		if err != nil {
			return nil, err
		}
		if f.opt.OpenAllowPrivate || f.isPaired(addr) {
			return d.DialContext(ctx, network, addr)
		}
		g := *d
		g.Control = func(_, address string, _ syscall.RawConn) error {
			ap, err := netip.ParseAddrPort(address)
			if err != nil || nonPublic(ap.Addr()) {
				return fmt.Errorf("federation: %s resolves to a non-public address; only paired servers may be on a private network", host)
			}
			return nil
		}
		return g.DialContext(ctx, network, addr)
	}
}

// allowPrivate records a paired peer's address, and returns what undoes that.
func (f *Service) allowPrivate(domain, rawURL string) (undo func()) {
	u, err := url.Parse(rawURL)
	if err != nil || u.Hostname() == "" {
		return func() {}
	}
	port := u.Port()
	if port == "" {
		port = "443"
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	old, had := f.private[domain]
	f.private[domain] = strings.ToLower(net.JoinHostPort(u.Hostname(), port))
	return func() {
		f.mu.Lock()
		defer f.mu.Unlock()
		if delete(f.private, domain); had {
			f.private[domain] = old
		}
	}
}

func (f *Service) isPaired(addr string) bool {
	addr = strings.ToLower(addr)
	f.mu.Lock()
	defer f.mu.Unlock()
	for _, a := range f.private {
		if a == addr {
			return true
		}
	}
	return false
}

// Forget stops pulling from a peer an admin removed, and takes back its
// permission to be on a private network.
func (f *Service) Forget(domain string) {
	f.StopLoop(domain)
	f.mu.Lock()
	delete(f.private, domain)
	f.mu.Unlock()
	f.http.CloseIdleConnections()
}

var nonPublicPrefixes = []netip.Prefix{
	netip.MustParsePrefix("100.64.0.0/10"), // CGNAT (also Tailscale)
	netip.MustParsePrefix("192.0.0.0/24"),
	netip.MustParsePrefix("198.18.0.0/15"),
	netip.MustParsePrefix("240.0.0.0/4"),
	netip.MustParsePrefix("64:ff9b::/96"), // NAT64
}

func nonPublic(a netip.Addr) bool {
	a = a.Unmap()
	if !a.IsValid() || a.IsLoopback() || a.IsPrivate() || a.IsUnspecified() ||
		a.IsLinkLocalUnicast() || a.IsLinkLocalMulticast() || a.IsMulticast() || a.IsInterfaceLocalMulticast() {
		return true
	}
	for _, p := range nonPublicPrefixes {
		if p.Contains(a.WithZone("")) {
			return true
		}
	}
	return false
}

// Identity is this server's federation key pair.
func (f *Service) Identity() *Identity { return f.id }

// Domain is this server's domain.
func (f *Service) Domain() string { return f.opt.Domain }

// URL is this server's API base for peers.
func (f *Service) URL() string { return f.opt.URL }

// Mode is closed, open or both.
func (f *Service) Mode() string { return f.opt.Mode }

func (f *Service) closedOK() bool { return f.opt.Mode == ModeClosed || f.opt.Mode == ModeBoth }
func (f *Service) openOK() bool   { return f.opt.Mode == ModeOpen || f.opt.Mode == ModeBoth }

// Start begins pulling from every enabled peer, until ctx ends. An open-tier
// server that shares no conversation with us is left until it is heard from.
func (f *Service) Start(ctx context.Context) error {
	f.mu.Lock()
	f.ctx = ctx
	f.mu.Unlock()
	peers, err := f.st.FedPeers(ctx)
	if err != nil {
		return err
	}
	for _, p := range peers {
		if p.Trust == store.TrustPaired {
			f.allowPrivate(p.Domain, p.URL)
		}
		if p.Status == "paired" {
			f.EnsureLoop(p.Domain)
		}
	}
	return nil
}

// pull is one peer's running loop.
type pull struct {
	cancel context.CancelFunc
	// For open-tier servers: when the server was last heard from or asked
	// about, and whether it shares no conversation with us, as of the last
	// round.
	heard  time.Time
	unsure bool
}

// Open-tier servers may be anyone, so pulling from them is limited: from
// those that share a conversation with us, and for Options.Acquaintance after
// the last contact from at most maxUnsure others, the latest first.
const maxUnsure = 100

// EnsureLoop starts the pull loop for a peer if it isn't running.
func (f *Service) EnsureLoop(domain string) { f.ensure(domain, time.Time{}) }

// Heard is EnsureLoop for a server that just wrote to us or that one of our
// people is about to write to: it may have news, even if we share no
// conversation yet.
func (f *Service) Heard(domain string) { f.ensure(domain, time.Now()) }

func (f *Service) ensure(domain string, heard time.Time) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.ctx == nil {
		return
	}
	if l := f.loops[domain]; l != nil {
		if heard.After(l.heard) {
			l.heard = heard
		}
		return
	}
	if !heard.IsZero() {
		f.makeRoom()
	}
	ctx, cancel := context.WithCancel(f.ctx)
	l := &pull{cancel: cancel, heard: heard, unsure: !heard.IsZero()}
	f.loops[domain] = l
	go func() {
		safe.Loop(ctx, "federation loop "+domain, func(ctx context.Context) { f.loop(ctx, domain, l) })
		f.mu.Lock()
		if f.loops[domain] == l {
			delete(f.loops, domain)
		}
		f.mu.Unlock()
		cancel()
	}()
}

// makeRoom stops the loop of the server heard from longest ago among those
// that share no conversation, when there are too many. The caller holds mu.
func (f *Service) makeRoom() {
	n, oldest := 0, ""
	for d, l := range f.loops {
		if l.unsure {
			n++
			if oldest == "" || l.heard.Before(f.loops[oldest].heard) {
				oldest = d
			}
		}
	}
	if n >= maxUnsure {
		f.loops[oldest].cancel()
		delete(f.loops, oldest)
	}
}

// goOn reports whether to go on pulling from a server: always from a paired
// one, from an open-tier one while there is a reason to. When there is none,
// its loop is gone the same moment, so the next Heard starts another.
func (f *Service) goOn(ctx context.Context, p store.FedPeer, l *pull) bool {
	domain, shares := p.Domain, p.Trust == store.TrustPaired
	var err error
	if !shares {
		shares, err = f.st.SharesConversation(ctx, domain)
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if err == nil {
		l.unsure = !shares
	}
	if err != nil || shares || time.Since(l.heard) < f.opt.Acquaintance {
		return true
	}
	if f.loops[domain] == l {
		delete(f.loops, domain)
	}
	return false
}

// StopLoop stops pulling from a peer (removed or disabled).
func (f *Service) StopLoop(domain string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if l := f.loops[domain]; l != nil {
		l.cancel()
		delete(f.loops, domain)
	}
}

func (f *Service) peerLock(domain string) *sync.Mutex {
	f.mu.Lock()
	defer f.mu.Unlock()
	l := f.locks[domain]
	if l == nil {
		l = &sync.Mutex{}
		f.locks[domain] = l
	}
	return l
}

// Wake tells long-polling peers that events committed.
func (f *Service) Wake() {
	f.wakeMu.Lock()
	close(f.wakeCh)
	f.wakeCh = make(chan struct{})
	f.wakeMu.Unlock()
}

// WakeCh is closed at the next Wake.
func (f *Service) WakeCh() <-chan struct{} {
	f.wakeMu.Lock()
	defer f.wakeMu.Unlock()
	return f.wakeCh
}

// --- requests ---

// Resp is a verified response from a peer.
type Resp struct {
	Status int
	Body   []byte
	Header http.Header
}

// Unavailable is federation.unavailable.
func Unavailable(msg string) *herr.Error {
	return &herr.Error{Code: store.CodeFedUnavailable, Message: msg, HTTP: http.StatusServiceUnavailable}
}

// peerCodes are the error codes of another server that mean the same to our
// people, with their status (spec §12.6).
var peerCodes = map[string]int{
	herr.BadRequest: 400, herr.NotFound: 404, herr.Forbidden: 403, herr.PolicyRestricted: 403, herr.RateLimited: 429,
	herr.GroupSize: 409, herr.UploadSize: 413, herr.UploadQuota: 413, herr.ConflictTxn: 409, herr.ConflictCall: 409,
	herr.BotNotAllowed:    403,
	store.CodeReachDenied: 403, store.CodeFedUnpaired: 403, store.CodePeerNotAllowed: 403,
}

// Err turns an error response into a protocol error. Only codes about the
// request itself keep their meaning. Anything about signing in (another
// server can't end a session here), about the connection to that server, or without a known
// code becomes federation.unavailable, or bad_request when that server
// wouldn't take the same request later either.
func (r *Resp) Err() error {
	if r.Status < 400 {
		return nil
	}
	var eb struct {
		Error struct {
			Code, Message string
			RetryAfter    int `json:"retry_after"`
		} `json:"error"`
	}
	json.Unmarshal(r.Body, &eb)
	msg := cleanText(eb.Error.Message, maxPeerText)
	if status, ok := peerCodes[eb.Error.Code]; ok {
		return &herr.Error{Code: eb.Error.Code, Message: msg, HTTP: status, RetryAfter: min(max(eb.Error.RetryAfter, 0), 3600)}
	}
	if msg == "" {
		msg = "no reason given"
	}
	msg = fmt.Sprintf("the other server answered %d: %s", r.Status, msg)
	if r.Status < 500 && r.Status != http.StatusUnauthorized && eb.Error.Code != herr.EventsResync && !strings.HasPrefix(eb.Error.Code, "auth.") {
		return herr.BadRequestf(msg)
	}
	return Unavailable(msg)
}

// result records how a pull went, for the admin's list of servers.
func (f *Service) result(ctx context.Context, domain string, err error) {
	if err != nil {
		err = errors.New(cleanText(err.Error(), 500))
	}
	f.st.FedPeerResult(context.WithoutCancel(ctx), domain, err)
}

// How much of an answer is read (spec §12.3). Files may be as large as
// uploads here.
const (
	maxAnswer = 4 << 20  // anything but the two below
	maxFeed   = 32 << 20 // GET /fed/events: older servers end a batch by count only
	maxEvents = 500      // and at most this many events
	// minGap is how long the pull loop waits before it asks again after an
	// answer that came at once and brought nothing.
	minGap = time.Second
)

// tooLarge: a peer's answer is over its limit.
type tooLarge struct{ why string }

func (e tooLarge) Error() string { return e.why }

// do sends one signed request to baseURL+path and verifies the signed answer
// with key. An answer of more than max bytes is an error.
func (f *Service) do(ctx context.Context, baseURL string, key ed25519.PublicKey, to, method, path string, body []byte, hdr http.Header, max int64) (*Resp, error) {
	if !strings.HasPrefix(baseURL, "https://") {
		return nil, errors.New("federation runs only over https://")
	}
	var rd io.Reader
	if body != nil {
		rd = bytes.NewReader(body)
	}
	req, err := http.NewRequestWithContext(ctx, method, strings.TrimRight(baseURL, "/")+path, rd)
	if err != nil {
		return nil, err
	}
	for k, v := range hdr {
		req.Header[k] = v
	}
	if body != nil && req.Header.Get("Content-Type") == "" {
		req.Header.Set("Content-Type", "application/json")
	}
	sig := f.id.SignRequest(req, body, f.opt.Domain, to)
	res, err := f.http.Do(req)
	f.down.note(to, err)
	if err != nil {
		return nil, err
	}
	defer res.Body.Close()
	if res.ContentLength > max {
		return nil, tooLarge{fmt.Sprintf("%s answered with %d bytes, more than the %d allowed here", to, res.ContentLength, max)}
	}
	b, err := io.ReadAll(io.LimitReader(res.Body, max+1))
	if err != nil {
		return nil, err
	}
	if int64(len(b)) > max {
		return nil, tooLarge{fmt.Sprintf("%s answered with more than the %d bytes allowed here", to, max)}
	}
	if err := VerifyResponse(key, sig, res.StatusCode, b, res.Header.Get(HdrSig)); err != nil {
		return nil, fmt.Errorf("%s answered without a valid signature (%d)", to, res.StatusCode)
	}
	return &Resp{Status: res.StatusCode, Body: b, Header: res.Header}, nil
}

// Do sends a signed request to a peer.
func (f *Service) Do(ctx context.Context, p store.FedPeer, method, path string, body []byte, hdr http.Header) (*Resp, error) {
	return f.do(ctx, p.URL, p.Key, p.Domain, method, path, body, hdr, maxAnswer)
}

// usablePeer returns the peer for a domain, fetching an open peer's key when
// the open tier is on.
func (f *Service) usablePeer(ctx context.Context, domain string) (store.FedPeer, error) {
	p, ok, err := f.st.FedPeer(ctx, domain)
	if err != nil {
		return p, err
	}
	if ok && p.Status != "paired" {
		return p, store.ErrUnpaired(domain + " is disabled on this server")
	}
	if ok && (p.Trust == store.TrustPaired || (p.KeyExpires != nil && time.Now().Before(*p.KeyExpires))) {
		return p, nil
	}
	if !f.openOK() {
		return p, store.ErrUnpaired(domain + " is not a paired server")
	}
	return f.openPeer(ctx, domain)
}

// Peer is a server this one may talk to now.
func (f *Service) Peer(ctx context.Context, domain string) (store.FedPeer, error) {
	return f.usablePeer(ctx, domain)
}

// PrivateOK: open-tier servers may be at private addresses (tests).
func (f *Service) PrivateOK() bool { return f.opt.OpenAllowPrivate }

// PublicAddr reports whether an address may be used with a server nobody paired.
func PublicAddr(a netip.Addr) bool { return !nonPublic(a) }

// Forward sends a write to the host of a conversation, retrying network
// failures and 5xx answers briefly. The idempotency id (txn or write id)
// in the body makes the retries safe.
func (f *Service) Forward(ctx context.Context, domain, method, path string, body []byte, hdr http.Header) (*Resp, error) {
	p, err := f.usablePeer(ctx, domain)
	if err != nil {
		return nil, err
	}
	if err := f.down.err(domain); err != nil {
		return nil, err
	}
	var last error
	for i, wait := range []time.Duration{0, 300 * time.Millisecond, time.Second} {
		if i > 0 {
			select {
			case <-ctx.Done():
				return nil, ctx.Err()
			case <-time.After(wait):
			}
		}
		rctx, cancel := context.WithTimeout(ctx, 15*time.Second)
		res, err := f.Do(rctx, p, method, path, body, hdr)
		cancel()
		if err == nil && res.Status < 500 {
			return res, nil
		}
		if err != nil {
			last = err
			var tp *thirdparty.Error
			if errors.As(err, &tp) {
				return nil, &herr.Error{Code: herr.TransportThirdParty, Message: tp.Error(), HTTP: 403}
			}
			if neverConnected(err) {
				break // no route, no name or no answer: asking again at once only keeps the person waiting
			}
		} else {
			last = res.Err()
		}
	}
	log.Printf("federation: %s %s on %s: %v", method, path, domain, last)
	if neverConnected(last) {
		return nil, offline(domain)
	}
	return nil, Unavailable(domain + " can't be reached right now; try again (" + last.Error() + ")")
}

// --- discovery, open tier and domain checks ---

type discovery struct {
	HFCP       string `json:"hfcp"`
	API        string `json:"api"`
	Domain     string `json:"domain"`
	Federation struct {
		Key string `json:"key"`
		URL string `json:"url"`
	} `json:"federation"`
}

// FallbackFunc reaches someone on another network by address.
type FallbackFunc func(ctx context.Context, addr string) (store.User, error)

// SetFallback sets how addresses on domains without an HFCP server are
// reached (nil: they aren't).
func (f *Service) SetFallback(fn FallbackFunc) {
	if fn == nil {
		f.fallback.Store(nil)
		return
	}
	f.fallback.Store(&fn)
}

// notHFCP marks an answer that shows a domain runs no HFCP server (its
// discovery is missing, not HFCP, or has no federation key), as opposed to
// one that can't be reached right now. Only the first may fall back to
// another network (Fallback).
type notHFCP struct{ error }

func (e notHFCP) Unwrap() error { return e.error }

// IsNotHFCP reports whether err says the domain runs no HFCP server.
func IsNotHFCP(err error) bool {
	var n notHFCP
	return errors.As(err, &n)
}

// fetchDiscovery reads a domain's discovery document over WebPKI TLS.
func (f *Service) fetchDiscovery(ctx context.Context, domain string) (*discovery, error) {
	u := f.opt.DiscoveryURL(domain)
	if !strings.HasPrefix(u, "https://") {
		return nil, errors.New("discovery must be https://")
	}
	ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, "GET", u, nil)
	if err != nil {
		return nil, err
	}
	res, err := f.http.Do(req)
	if err != nil {
		return nil, err
	}
	defer res.Body.Close()
	if res.StatusCode == 404 || res.StatusCode == 410 {
		return nil, notHFCP{fmt.Errorf("%s: discovery answered %d", domain, res.StatusCode)}
	}
	if res.StatusCode != 200 {
		return nil, fmt.Errorf("%s: discovery answered %d", domain, res.StatusCode)
	}
	var d discovery
	if err := json.NewDecoder(io.LimitReader(res.Body, 1<<20)).Decode(&d); err != nil || d.HFCP == "" {
		return nil, notHFCP{fmt.Errorf("%s: no HFCP discovery document", domain)}
	}
	if !strings.EqualFold(d.Domain, domain) {
		return nil, fmt.Errorf("%s: discovery names domain %q", domain, d.Domain)
	}
	return &d, nil
}

// verifyDomain checks that domain's discovery publishes key (optional at pairing).
func (f *Service) verifyDomain(ctx context.Context, domain string, key ed25519.PublicKey) error {
	d, err := f.fetchDiscovery(ctx, domain)
	if err != nil {
		return herr.BadRequestf("couldn't verify the domain: " + err.Error())
	}
	k, err := ParseKey(d.Federation.Key)
	if err != nil || !k.Equal(key) {
		return herr.BadRequestf(domain + " doesn't publish this server's federation key; the invite may not come from it")
	}
	return nil
}

// maxStrangers is how many open-tier servers without a shared conversation are
// remembered; the ones verified longest ago are forgotten first.
const maxStrangers = 1000

// openPeer learns an open-tier peer from its discovery document (spec
// §12.1): the key and federation URL published at
// https://<domain>/.well-known/hfcp, served with a certificate valid for the
// domain, cached for OpenKeyTTL.
func (f *Service) openPeer(ctx context.Context, domain string) (store.FedPeer, error) {
	if !store.ValidDomain(domain) || domain == f.opt.Domain {
		return store.FedPeer{}, store.ErrUnpaired("bad domain " + domain)
	}
	if err := thirdparty.Check(domain, "federate with"); err != nil {
		return store.FedPeer{}, &herr.Error{Code: herr.TransportThirdParty, Message: err.Error(), HTTP: 403}
	}
	if err := f.down.err(domain); err != nil {
		return store.FedPeer{}, err
	}
	d, err := f.fetchDiscovery(ctx, domain)
	f.down.note(domain, err)
	if neverConnected(err) {
		log.Printf("federation: %s: %v", domain, err)
		return store.FedPeer{}, offline(domain)
	}
	if err != nil {
		e := error(store.ErrUnpaired(domain + " can't be verified: " + err.Error()))
		if IsNotHFCP(err) {
			e = notHFCP{e}
		}
		return store.FedPeer{}, e
	}
	key, err := ParseKey(d.Federation.Key)
	if err != nil {
		return store.FedPeer{}, notHFCP{store.ErrUnpaired(domain + " doesn't federate (no federation key)")}
	}
	u := d.Federation.URL
	if u == "" {
		u = d.API
	}
	if !strings.HasPrefix(u, "https://") {
		return store.FedPeer{}, store.ErrUnpaired(domain + ": federation URL must be https://")
	}
	if err := thirdparty.CheckURL(u, "federate with"); err != nil {
		return store.FedPeer{}, &herr.Error{Code: herr.TransportThirdParty, Message: err.Error(), HTTP: 403}
	}
	exp := time.Now().Add(f.opt.OpenKeyTTL)
	p := store.FedPeer{Domain: domain, URL: u, Key: key, Trust: store.TrustOpen, KeyExpires: &exp, Status: "paired"}
	if err := f.st.SaveFedPeer(ctx, p); err != nil {
		return p, err
	}
	if err := f.st.PruneOpenPeers(ctx, domain, maxStrangers); err != nil {
		log.Printf("federation: forgetting open servers: %v", err)
	}
	p, _, err = f.st.FedPeer(ctx, domain) // a paired record wins over what we just learned
	return p, err
}

// errStranger is the one refusal for a request that names a server this one
// doesn't know and for one that a known server didn't sign, so that nobody
// can ask which servers those are.
func errStranger() error {
	return store.ErrUnpaired("this server doesn't federate with the server you name, or that server didn't sign this request")
}

// Authenticate checks an incoming server-to-server request: from a paired
// peer with its pinned key, or (open tier) from any HFCP server whose
// published key signed it. It needs no body: the request says what the body
// hashes to (HFCP-Fed-Hash) or has none, and the caller checks sum once the
// body is read. An older server's request says neither: sum is "", nothing is
// proven yet, and the caller has VerifyHash check the signature after reading.
func (f *Service) Authenticate(ctx context.Context, r *http.Request) (p store.FedPeer, sum string, err error) {
	if p, err = f.PeerFor(ctx, r); err != nil {
		return p, "", err
	}
	if sum = strings.ToLower(r.Header.Get(HdrHash)); sum == "" && r.ContentLength == 0 {
		sum = bodyHash(nil)
	}
	if sum == "" {
		return p, "", nil
	}
	p, err = f.VerifyHash(ctx, r, p, sum)
	return p, sum, err
}

// PeerFor is the half of Authenticate that needs no body: the request is
// signed, recent and addressed to us, and HFCP-Fed-From names a usable peer
// (paired, or an open-tier server). Callers read the body only after it.
func (f *Service) PeerFor(ctx context.Context, r *http.Request) (store.FedPeer, error) {
	from := strings.ToLower(r.Header.Get(HdrFrom))
	if from == "" || r.Header.Get(HdrSig) == "" {
		return store.FedPeer{}, store.ErrUnpaired("server-to-server requests must be signed")
	}
	if err := CheckEnvelope(r, f.opt.Domain); err != nil {
		return store.FedPeer{}, store.ErrUnpaired(err.Error())
	}
	p, ok, err := f.st.FedPeer(ctx, from)
	if err != nil {
		return p, err
	}
	known := ok && (p.Trust == store.TrustPaired || (p.KeyExpires != nil && time.Now().Before(*p.KeyExpires)))
	if !known && f.openOK() && !f.lookups.Allow(limit.IPKey(f.ClientIP(r))) {
		return store.FedPeer{}, &herr.Error{Code: herr.RateLimited, Message: "too many servers to verify, try again shortly", RetryAfter: 10}
	}
	p, err = f.usablePeer(ctx, from)
	if e := herr.As(err); e != nil && e.Code != store.CodeFedUnavailable {
		if !known && f.openOK() {
			log.Printf("federation: refused a request in the name of %s: %s", from, cleanText(e.Message, maxPeerText))
		}
		return p, errStranger()
	}
	return p, err
}

// VerifyHash is the other half: the signature over the body, given its
// sha256 (hex), with the key of the peer PeerFor found.
func (f *Service) VerifyHash(ctx context.Context, r *http.Request, p store.FedPeer, sum string) (store.FedPeer, error) {
	err := VerifyRequestHash(r, sum, p.Key, f.opt.Domain)
	if errors.Is(err, ErrBadSignature) && p.Trust == store.TrustOpen && f.openOK() {
		// The open peer may have a new key: refetch once.
		if !f.lookups.Allow(limit.IPKey(f.ClientIP(r))) {
			return p, errStranger()
		}
		var err2 error
		if p, err2 = f.openPeer(ctx, p.Domain); err2 == nil {
			err = VerifyRequestHash(r, sum, p.Key, f.opt.Domain)
		} else {
			err = err2
		}
	}
	if err != nil {
		return p, errStranger()
	}
	f.Heard(p.Domain)
	return p, nil
}

// --- pairing (closed tier, spec §12.2) ---

// CreateInvite makes a one-time invite, valid 24 hours.
func (f *Service) CreateInvite(ctx context.Context, adminID string) (Invite, time.Time, error) {
	secret, err := NewSeed()
	if err != nil {
		return Invite{}, time.Time{}, err
	}
	exp := time.Now().Add(24 * time.Hour).UTC().Truncate(time.Second)
	if err := f.st.CreateFedInvite(ctx, adminID, SecretHash(secret), exp); err != nil {
		return Invite{}, exp, err
	}
	return Invite{URL: f.opt.URL, Domain: f.opt.Domain, Key: KeyString(f.id.Pub), Secret: b64.EncodeToString(secret)}, exp, nil
}

// pairReq is the body of POST /fed/pair and of its answer. Pairing takes two
// of them (spec §12.2): the joiner asks, the inviter answers with a commit to
// its nonce; the joiner sends its own nonce, the inviter reveals the one it
// committed to. Neither side can then steer the comparison code.
type pairReq struct {
	V      int    `json:"v,omitempty"`      // pairV; absent from servers that know only the older, single exchange
	Commit string `json:"commit,omitempty"` // the inviter's first answer: Commit of its nonce, base64url
	Nonce  string `json:"nonce,omitempty"`  // 16 random bytes, base64url: the joiner's in its second request, the inviter's in its last answer
	Secret string `json:"secret"`
	Domain string `json:"domain"`
	URL    string `json:"url"`
	Key    string `json:"key"`
}

// pairV is the pairing exchange this server speaks.
const pairV = 2

// errOldPairing: the other server speaks only the older exchange, whose
// code one side alone decides, and its domain doesn't vouch for its key.
func errOldPairing(domain string, err error) error {
	why := err.Error()
	if e := herr.As(err); e != nil {
		why = e.Message
	}
	return herr.Forbiddenf(domain + " runs an older version, whose comparison code doesn't prove enough by itself, so its domain has to confirm its key, and that failed (" +
		cleanText(why, maxPeerText) + "). Update that server, then pair again")
}

// Pair uses another server's invite (the joining side): it contacts the
// inviting server, both pin each other's key, and both get the same
// comparison code.
func (f *Service) Pair(ctx context.Context, invite string) (store.FedPeer, error) {
	if !f.closedOK() {
		return store.FedPeer{}, herr.Forbiddenf("pairing is off: HOMEWREN_FEDERATION is " + f.opt.Mode)
	}
	inv, err := DecodeInvite(invite)
	if err != nil {
		return store.FedPeer{}, herr.BadRequestf(err.Error())
	}
	inv.Domain = strings.ToLower(inv.Domain)
	if !store.ValidDomain(inv.Domain) {
		return store.FedPeer{}, herr.BadRequestf("bad domain in invite")
	}
	if inv.Domain == f.opt.Domain {
		return store.FedPeer{}, herr.BadRequestf("that invite is from this server")
	}
	if err := thirdparty.Check(inv.Domain, "federate with"); err != nil {
		return store.FedPeer{}, &herr.Error{Code: herr.TransportThirdParty, Message: err.Error(), HTTP: 403}
	}
	if err := thirdparty.CheckURL(inv.URL, "federate with"); err != nil {
		var tp *thirdparty.Error
		if errors.As(err, &tp) {
			return store.FedPeer{}, &herr.Error{Code: herr.TransportThirdParty, Message: tp.Error(), HTTP: 403}
		}
		return store.FedPeer{}, herr.BadRequestf(err.Error())
	}
	key, _ := ParseKey(inv.Key)
	secret, _ := b64.DecodeString(inv.Secret)
	if err := f.st.FedPeerKeyOK(ctx, inv.Domain, key); err != nil {
		return store.FedPeer{}, err
	}
	if f.opt.VerifyDomain {
		if err := f.verifyDomain(ctx, inv.Domain, key); err != nil {
			return store.FedPeer{}, err
		}
	}
	// An admin pasted this invite, so its URL may be on the LAN or a VPN.
	undo := f.allowPrivate(inv.Domain, inv.URL)
	paired := false
	defer func() {
		if !paired {
			undo()
		}
	}()
	rctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	ask := func(nonce []byte) (pairReq, error) {
		body, _ := json.Marshal(pairReq{V: pairV, Nonce: b64.EncodeToString(nonce), Secret: inv.Secret, Domain: f.opt.Domain, URL: f.opt.URL, Key: KeyString(f.id.Pub)})
		var out pairReq
		res, err := f.do(rctx, inv.URL, key, inv.Domain, "POST", "/fed/pair", body, nil, maxAnswer)
		if err != nil {
			var tp *thirdparty.Error
			if errors.As(err, &tp) {
				return out, &herr.Error{Code: herr.TransportThirdParty, Message: tp.Error(), HTTP: 403}
			}
			return out, Unavailable("couldn't reach " + inv.Domain + ": " + err.Error())
		}
		if err := res.Err(); err != nil {
			return out, err
		}
		if err := json.Unmarshal(res.Body, &out); err != nil || out.Key != inv.Key || !strings.EqualFold(out.Domain, inv.Domain) {
			return out, herr.BadRequestf("the inviting server answered with a different identity")
		}
		return out, nil
	}
	out, err := ask(nil)
	if err != nil {
		return store.FedPeer{}, err
	}
	var code string
	if out.Commit == "" {
		// An older server: it alone chose what the code is made of, so the
		// code proves nothing to this side. Its domain has to.
		nonce, err := b64.DecodeString(out.Nonce)
		if err != nil || len(nonce) != nonceSize {
			return store.FedPeer{}, herr.BadRequestf("the inviting server's answer has no pairing nonce")
		}
		if err := f.verifyDomain(ctx, inv.Domain, key); err != nil {
			return store.FedPeer{}, errOldPairing(inv.Domain, err)
		}
		code = SAS(f.id.Pub, key, secret, nonce)
	} else {
		commit := out.Commit
		mine := make([]byte, nonceSize) // chosen after the commit arrived
		if _, err := rand.Read(mine); err != nil {
			return store.FedPeer{}, err
		}
		if out, err = ask(mine); err != nil {
			return store.FedPeer{}, err
		}
		theirs, err := b64.DecodeString(out.Nonce)
		if err != nil || len(theirs) != nonceSize || commit != Commit(key, f.id.Pub, theirs) {
			return store.FedPeer{}, herr.Forbiddenf("the inviting server changed its answer during pairing; someone may be in between. Make a new invite and try again")
		}
		code = SAS2(key, f.id.Pub, secret, theirs, mine)
	}
	p := store.FedPeer{Domain: inv.Domain, URL: inv.URL, Key: key, SAS: code, Trust: store.TrustPaired, Status: "paired"}
	if err := f.st.SaveFedPeer(ctx, p); err != nil {
		return p, err
	}
	paired = true
	f.EnsureLoop(p.Domain)
	p, _, err = f.st.FedPeer(ctx, p.Domain)
	return p, err
}

// cleanText makes text from another server fit to show, store and log: valid,
// on one line, without control characters, at most max characters.
func cleanText(s string, max int) string {
	s = strings.Map(func(r rune) rune {
		if !unicode.IsPrint(r) {
			return ' '
		}
		return r
	}, strings.ToValidUTF8(s, ""))
	s = strings.Join(strings.Fields(s), " ")
	if r := []rune(s); len(r) > max {
		s = string(r[:max]) + "…"
	}
	return s
}

// maxPeerText is how much of an error message from another server is kept.
const maxPeerText = 300

func errInvite() error { return herr.Forbiddenf("that invite is unknown, used or expired") }

// AcceptPair answers POST /fed/pair (the inviting side). The request is
// signed with the key it carries, which proves the sender holds it.
func (f *Service) AcceptPair(ctx context.Context, r *http.Request, body []byte) ([]byte, error) {
	if !f.closedOK() {
		return nil, store.ErrUnpaired("pairing is off on this server")
	}
	var req pairReq
	if err := json.Unmarshal(body, &req); err != nil {
		return nil, herr.BadRequestf("bad pairing request")
	}
	req.Domain = strings.ToLower(req.Domain)
	key, err := ParseKey(req.Key)
	if err != nil {
		return nil, herr.BadRequestf(err.Error())
	}
	if err := VerifyRequest(r, body, key, f.opt.Domain); err != nil || !strings.EqualFold(r.Header.Get(HdrFrom), req.Domain) {
		return nil, store.ErrUnpaired("the pairing request isn't signed by the key it carries")
	}
	if !store.ValidDomain(req.Domain) || req.Domain == f.opt.Domain || !strings.HasPrefix(req.URL, "https://") {
		return nil, herr.BadRequestf("a pairing request names another domain and an https:// URL")
	}
	if err := thirdparty.Check(req.Domain, "federate with"); err != nil {
		return nil, &herr.Error{Code: herr.TransportThirdParty, Message: err.Error(), HTTP: 403}
	}
	if err := thirdparty.CheckURL(req.URL, "federate with"); err != nil {
		return nil, &herr.Error{Code: herr.TransportThirdParty, Message: err.Error(), HTTP: 403}
	}
	secret, err := b64.DecodeString(req.Secret)
	if err != nil || len(secret) != 32 {
		return nil, herr.BadRequestf("bad secret")
	}
	// Before anything is fetched or spent for a stranger.
	if ok, err := f.st.FedInviteOpen(ctx, SecretHash(secret)); err != nil {
		return nil, err
	} else if !ok {
		return nil, errInvite()
	}
	if err := f.st.FedPeerKeyOK(ctx, req.Domain, key); err != nil {
		return nil, err
	}
	old := req.V < pairV
	if f.opt.VerifyDomain || old {
		if err := f.verifyDomain(ctx, req.Domain, key); err != nil {
			if old {
				err = errOldPairing(req.Domain, err)
			}
			return nil, err
		}
	}
	mine := f.id.pairNonce(secret, key)
	if !old && req.Nonce == "" {
		// The first request: nothing is stored or spent, only promised.
		return json.Marshal(pairReq{V: pairV, Commit: Commit(f.id.Pub, key, mine), Domain: f.opt.Domain, URL: f.opt.URL, Key: KeyString(f.id.Pub)})
	}
	var theirs []byte
	if !old {
		if theirs, err = b64.DecodeString(req.Nonce); err != nil || len(theirs) != nonceSize {
			return nil, herr.BadRequestf("bad pairing nonce")
		}
	}
	ok, err := f.st.UseFedInvite(ctx, SecretHash(secret), req.Domain)
	if err != nil {
		return nil, err
	}
	if !ok {
		return nil, errInvite()
	}
	// The invite is spent, so this nonce is revealed to nobody else.
	code := SAS2(f.id.Pub, key, secret, mine, theirs)
	if old {
		code = SAS(f.id.Pub, key, secret, mine)
	}
	p := store.FedPeer{Domain: req.Domain, URL: req.URL, Key: key, SAS: code, Trust: store.TrustPaired, Status: "paired"}
	if err := f.st.SaveFedPeer(ctx, p); err != nil {
		return nil, err
	}
	f.allowPrivate(p.Domain, p.URL)
	f.EnsureLoop(p.Domain)
	return json.Marshal(pairReq{Nonce: b64.EncodeToString(mine), Domain: f.opt.Domain, URL: f.opt.URL, Key: KeyString(f.id.Pub)})
}

// --- remote users ---

// EnsureRemoteUser makes sure a person on another HFCP server has a local
// row, asking their server (GET /fed/users/{username}) the first time. It
// returns ok=false when addr isn't a remote address.
//
// as is the qualified address of the person asking (spec §12.8), so the
// other server can apply its people's contact rules. An xmpp: address goes
// straight to the XMPP server; hfcp: never falls back to another network.
func (f *Service) EnsureRemoteUser(ctx context.Context, addr, as string) (store.User, bool, error) {
	ref, ok := f.st.ParseRemote(addr)
	if !ok {
		return store.User{}, false, nil
	}
	full, lp, dom := ref.Key, ref.LP, ref.Domain
	if u, ok, err := f.st.RemoteUser(ctx, full); err != nil || ok {
		if ok && ref.Network == store.NetworkHFCP {
			f.Heard(dom) // our next pull tells them we have something for them
		}
		return u, ok, err
	}
	if ref.Network == store.NetworkXMPP {
		fb := f.fallback.Load()
		if fb == nil {
			return store.User{}, true, herr.BadRequestf("this server doesn't federate over XMPP: " + ref.Addr)
		}
		u, err := (*fb)(ctx, ref.Addr)
		return u, true, err
	}
	p, err := f.usablePeer(ctx, dom)
	if err == nil {
		f.Heard(dom)
	} else {
		// No HFCP server there: someone on another network (XMPP), if this
		// server reaches one. A server that is only down is not a reason.
		if fb := f.fallback.Load(); fb != nil && IsNotHFCP(err) && !ref.Explicit {
			if u, ferr := (*fb)(ctx, ref.Addr); ferr == nil {
				return u, true, nil
			}
		}
		return store.User{}, true, err
	}
	if err := f.down.err(dom); err != nil {
		return store.User{}, true, err
	}
	rctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	res, err := f.Do(rctx, p, "GET", fedUserPath(lp, as), nil, nil)
	if err != nil {
		return store.User{}, true, Unavailable(dom + " can't be reached right now")
	}
	if res.Status == 404 {
		return store.User{}, true, herr.NotFoundf("no such user: " + full)
	}
	if err := res.Err(); err != nil {
		return store.User{}, true, err
	}
	var out struct {
		DisplayName string `json:"display_name"`
	}
	json.Unmarshal(res.Body, &out)
	u, err := f.st.EnsureRemoteUser(ctx, full, out.DisplayName)
	return u, true, err
}

// EnsureRemoteUserFor is EnsureRemoteUser on behalf of a person on another
// server (add_member, §12.6). Anyone new on a third server is a request to a
// domain that server chose, so it can cause only so many.
func (f *Service) EnsureRemoteUserFor(ctx context.Context, peer, addr, as string) error {
	if ref, ok := f.st.ParseRemote(addr); ok && ref.Domain != peer {
		if _, known, err := f.st.RemoteUser(ctx, ref.Key); err != nil {
			return err
		} else if !known && !f.lookups.Allow("peer "+peer) {
			return &herr.Error{Code: herr.RateLimited, Message: "your server asked for too many new people at once, try again shortly", RetryAfter: 10}
		}
	}
	_, _, err := f.EnsureRemoteUser(ctx, addr, as)
	return err
}

// --- pulling (spec §12.5) ---

// ProtocolVersion is the HFCP protocol version this server speaks.
const ProtocolVersion = "0.1"

// Info is GET /fed/info: what a server carries across servers.
type Info struct {
	Version  string   `json:"version"`
	Features []string `json:"features"`
}

// SendPresence tells a peer its people's friends' statuses (spec §12.10).
// The caller retries; a server that doesn't take them (404) has no business
// being asked again until it says so in /fed/info.
func (f *Service) SendPresence(ctx context.Context, domain string, body []byte) error {
	p, err := f.usablePeer(ctx, domain)
	if err != nil {
		return err
	}
	res, err := f.Do(ctx, p, "POST", "/fed/presence", body, nil)
	if err != nil {
		return err
	}
	if res.Status == http.StatusNotFound {
		return nil
	}
	return res.Err()
}

// featureRE is a feature's name (spec §2.1).
var featureRE = regexp.MustCompile(`^[a-z0-9][a-z0-9._-]{0,63}$`)

// refreshInfo learns a peer's version and federated features.
func (f *Service) refreshInfo(ctx context.Context, p store.FedPeer) error {
	rctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	res, err := f.Do(rctx, p, "GET", "/fed/info", nil, nil)
	if err != nil {
		return err
	}
	if err := res.Err(); err != nil {
		return err
	}
	var in Info
	if err := json.Unmarshal(res.Body, &in); err != nil {
		return err
	}
	features := []string{}
	for _, x := range in.Features {
		if featureRE.MatchString(x) && !slices.Contains(features, x) && len(features) < 64 {
			features = append(features, x)
		}
	}
	return f.st.SetFedPeerInfo(ctx, p.Domain, cleanText(in.Version, 32), features)
}

// InfoRefresh is how often a peer's features are refreshed.
const InfoRefresh = 6 * time.Hour

func (f *Service) loop(ctx context.Context, domain string, l *pull) {
	backoff := time.Second
	var lastInfo time.Time
	for ctx.Err() == nil {
		p, ok, err := f.st.FedPeer(ctx, domain)
		if err == nil && (!ok || p.Status != "paired" || p.Trust == store.TrustOpen && !f.openOK()) {
			return
		}
		if err == nil {
			if !f.goOn(ctx, p, l) {
				return
			}
			p, err = f.usablePeer(ctx, domain) // looks an open peer's key up again when it is an hour old
		}
		if err == nil && time.Since(lastInfo) > InfoRefresh {
			if ierr := f.refreshInfo(ctx, p); ierr != nil {
				log.Printf("federation: features of %s: %v", domain, ierr)
			} else {
				lastInfo = time.Now()
				// A signed round trip worked: the link is up even while the
				// first long poll below is still waiting for events.
				f.result(ctx, domain, nil)
			}
		}
		asked, brought := time.Now(), false
		if err == nil {
			var cur int64
			if cur, err = f.st.FedCursor(ctx, domain); err == nil {
				var fd feed
				if fd, err = f.fetch(ctx, p, cur, f.opt.PollTimeout); err == nil {
					pl := f.peerLock(domain)
					pl.Lock()
					err = f.applyLocked(ctx, p, fd)
					pl.Unlock()
					for _, e := range fd.Events {
						brought = brought || e.Seq > cur
					}
				}
			}
		}
		if ctx.Err() != nil {
			return
		}
		f.result(ctx, domain, err)
		if err == nil {
			backoff = time.Second
			if gap := min(minGap, f.opt.PollTimeout) - time.Since(asked); !brought && gap > 0 {
				select {
				case <-ctx.Done():
				case <-time.After(gap):
				}
			}
			continue
		}
		log.Printf("federation: pulling from %s: %v (retrying in %v)", domain, err, backoff)
		lastInfo = time.Time{} // it may come back updated
		select {
		case <-ctx.Done():
			return
		case <-time.After(backoff):
		}
		if backoff < 30*time.Second {
			backoff *= 2
		}
	}
}

type feed struct {
	Next   int64         `json:"next"`
	Events []store.Event `json:"events"`
	// Restored: our position was from before the peer was restored from a
	// backup, so what we copied since that backup may be gone there.
	Restored bool `json:"restored"`
}

func (f *Service) fetch(ctx context.Context, p store.FedPeer, after int64, wait time.Duration) (feed, error) {
	var fd feed
	rctx, cancel := context.WithTimeout(ctx, wait+20*time.Second)
	defer cancel()
	res, err := f.do(rctx, p.URL, p.Key, p.Domain, "GET", fmt.Sprintf("/fed/events?after=%d&timeout=%d", after, int(wait/time.Second)), nil, nil, maxFeed)
	if err != nil {
		return fd, err
	}
	if err := res.Err(); err != nil {
		return fd, err
	}
	// A third-party proxy or tunnel in front of the peer is a middleman (spec §5.4).
	f.st.SetFedPeerVia(ctx, p.Domain, thirdparty.ProxyIn(res.Header))
	if err := json.Unmarshal(res.Body, &fd); err != nil {
		return fd, err
	}
	if len(fd.Events) > maxEvents {
		return feed{}, fmt.Errorf("%s sent %d events at once, more than the %d allowed", p.Domain, len(fd.Events), maxEvents)
	}
	return fd, nil
}

// CatchUp pulls from a peer until this server has applied its feed up to
// target (the seq the peer gave for a write it accepted), so a forwarded
// write is visible here before the client gets its answer.
func (f *Service) CatchUp(ctx context.Context, domain string, target int64) error {
	if target <= 0 {
		return nil
	}
	p, err := f.usablePeer(ctx, domain)
	if err != nil {
		return err
	}
	l := f.peerLock(domain)
	l.Lock()
	defer l.Unlock()
	for i := 0; i < 5; i++ {
		cur, err := f.st.FedCursor(ctx, domain)
		if err != nil || cur >= target {
			return err
		}
		fd, err := f.fetch(ctx, p, cur, 0)
		if err != nil {
			return err
		}
		if err := f.applyLocked(ctx, p, fd); err != nil {
			return err
		}
	}
	return nil
}

// applyLocked applies a batch from the peer's feed; the caller holds the peer lock.
func (f *Service) applyLocked(ctx context.Context, p store.FedPeer, fd feed) error {
	cur, err := f.st.FedCursor(ctx, p.Domain)
	if err != nil {
		return err
	}
	if fd.Restored && fd.Next > cur {
		log.Printf("federation: %s was restored from a backup; comparing the conversations it hosts", p.Domain)
		if err := f.refreshReplicas(ctx, p); err != nil {
			return err // before the cursor moves: the next pull tries again
		}
	}
	for _, e := range fd.Events {
		if e.Seq <= cur {
			continue
		}
		if err := f.applyOne(ctx, p, e); err != nil {
			return err
		}
	}
	if fd.Next > cur {
		return f.st.SetFedCursor(ctx, p.Domain, fd.Next)
	}
	return nil
}

// refreshReplicas brings the replicas of a restored peer's conversations in
// line with it (spec §12.5): settings and members as they are there now.
// Messages it lost stay here, under the numbers they had.
func (f *Service) refreshReplicas(ctx context.Context, p store.FedPeer) error {
	convs, err := f.st.ReplicasOf(ctx, p.Domain)
	if err != nil {
		return err
	}
	for _, id := range convs {
		c, err := f.snapshot(ctx, p, id)
		if e := herr.As(err); e != nil && e.Code == herr.NotFound {
			log.Printf("federation: %s no longer has %s", p.Domain, id)
			if err := f.st.OrphanReplica(ctx, p.Domain, id); err != nil {
				return err
			}
			continue
		}
		if err != nil {
			return err
		}
		evs, err := f.st.ReplicaChanges(ctx, c)
		if err != nil {
			return err
		}
		for _, e := range evs {
			res, err := f.st.ApplyFedEvent(ctx, p.Domain, e)
			if err != nil && !skippable(err) {
				return err
			}
			if err != nil {
				log.Printf("federation: skipped %s of %s from %s: %v", e.Type, id, p.Domain, err)
				continue
			}
			f.notify(res)
		}
	}
	return nil
}

func (f *Service) notify(res *store.Applied) {
	if res != nil && res.Changed && f.OnApplied != nil {
		f.OnApplied(res)
	}
}

// skippable: errors about the event's content, which retrying can't fix.
func skippable(err error) bool {
	if e := herr.As(err); e != nil {
		return e.Code == herr.BadRequest || e.Code == herr.Forbidden || e.Code == herr.NotFound
	}
	var (
		syntax *json.SyntaxError
		typ    *json.UnmarshalTypeError
		when   *time.ParseError
		db     interface{ SQLState() string }
	)
	if errors.As(err, &db) { // values Postgres can't hold (22) or that break a rule (23)
		return strings.HasPrefix(db.SQLState(), "22") || strings.HasPrefix(db.SQLState(), "23")
	}
	return errors.As(err, &syntax) || errors.As(err, &typ) || errors.As(err, &when)
}

// noFile: this file will never come, so its message is kept without it.
type noFile struct{ why string }

func (e noFile) Error() string { return e.why }

// maxFetch is how many files of one message are fetched (spec §6.5).
const maxFetch = 20

func (f *Service) applyOne(ctx context.Context, p store.FedPeer, e store.Event) error {
	if e.Conv == nil {
		return f.st.SetFedCursor(ctx, p.Domain, e.Seq)
	}
	convID := *e.Conv
	if !ids.ValidConv(convID) {
		return f.st.SetFedCursor(ctx, p.Domain, e.Seq)
	}
	host, exists, err := f.st.ConvHost(ctx, convID)
	if err != nil {
		return err
	}
	if exists && (host == nil || *host != p.Domain) {
		log.Printf("federation: %s sent an event for %s, which it doesn't host; ignored", p.Domain, convID)
		return f.st.SetFedCursor(ctx, p.Domain, e.Seq)
	}
	if !exists {
		c, err := f.snapshot(ctx, p, convID)
		if err == nil {
			var res *store.Applied
			res, err = f.st.CreateReplica(ctx, p.Domain, c, triggerBy(e))
			f.notify(res)
		}
		if err != nil {
			if skippable(err) {
				return f.st.SetFedCursor(ctx, p.Domain, e.Seq)
			}
			return err
		}
	}
	if strings.HasPrefix(e.Type, "msg.") {
		var m store.Message
		if json.Unmarshal(e.Data, &m) == nil && !m.Deleted && len(m.Files) > 0 && !f.ours(m.From.Addr) {
			// Only once someone here really takes part (spec §12.7): the files of
			// a request come when it is accepted (FetchHeld).
			want, err := f.st.FedWantsFiles(ctx, convID)
			if err != nil {
				return err
			}
			for _, fr := range m.Files[:min(len(m.Files), maxFetch)] {
				if !want {
					break
				}
				err := f.fetchFile(ctx, p, fr.ID)
				var gone noFile
				if errors.As(err, &gone) {
					log.Printf("federation: %s has no file for message %q: %v", p.Domain, m.ID, err)
				} else if err != nil {
					return err
				}
			}
		}
	}
	res, err := f.st.ApplyFedEvent(ctx, p.Domain, e)
	if err != nil {
		if skippable(err) {
			log.Printf("federation: skipped %q %d from %s: %v", e.Type, e.Seq, p.Domain, err)
			return f.st.SetFedCursor(ctx, p.Domain, e.Seq)
		}
		return err
	}
	f.notify(res)
	return nil
}

// ours: an address on this server. Its people's files are here already.
func (f *Service) ours(addr string) bool {
	_, dom, _ := strings.Cut(strings.ToLower(strings.TrimSpace(addr)), "@")
	return dom == f.opt.Domain
}

// FetchHeld brings the files of a replica that weren't fetched while it was
// only a request (spec §12.7), after someone accepted it. It works in the
// background and tries again for about an hour when the host is away.
func (f *Service) FetchHeld(host, convID string) {
	f.mu.Lock()
	ctx := f.ctx
	f.mu.Unlock()
	if ctx == nil {
		return
	}
	go safe.Run("files of an accepted request", func() {
		var err error
		for _, wait := range []time.Duration{0, 10 * time.Second, time.Minute, 10 * time.Minute, time.Hour} {
			select {
			case <-ctx.Done():
				return
			case <-time.After(wait):
			}
			if err = f.fetchHeld(ctx, host, convID); err == nil {
				return
			}
		}
		log.Printf("federation: the files of %s from %s: %v", convID, host, err)
	})
}

func (f *Service) fetchHeld(ctx context.Context, host, convID string) error {
	missing, err := f.st.FedFilesMissing(ctx, convID)
	if err != nil || len(missing) == 0 {
		return err
	}
	p, err := f.usablePeer(ctx, host)
	if err != nil {
		return err
	}
	for _, m := range missing {
		if want, err := f.st.FedWantsFiles(ctx, convID); err != nil || !want {
			return err
		}
		for _, id := range m.Files[:min(len(m.Files), maxFetch)] {
			var gone noFile
			if err := f.fetchFile(ctx, p, id); err != nil && !errors.As(err, &gone) {
				return err
			}
		}
		res, err := f.st.AttachFedFiles(ctx, p.Domain, convID, m.Msg)
		if err != nil {
			return err
		}
		f.notify(res)
	}
	return nil
}

// triggerBy is who an event says brought someone in (member.added's by),
// for the replica it makes (spec §6.10): "" otherwise.
func triggerBy(e store.Event) string {
	if e.Type != "member.added" {
		return ""
	}
	var d struct {
		By string `json:"by"`
	}
	json.Unmarshal(e.Data, &d)
	return d.By
}

// snapshot fetches a conversation hosted by the peer.
func (f *Service) snapshot(ctx context.Context, p store.FedPeer, convID string) (*store.Conversation, error) {
	rctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	res, err := f.Do(rctx, p, "GET", "/fed/conversations/"+convID, nil, nil)
	if err != nil {
		return nil, err
	}
	if err := res.Err(); err != nil {
		return nil, err
	}
	var c store.Conversation
	if err := json.Unmarshal(res.Body, &c); err != nil {
		return nil, err
	}
	if c.ID != convID {
		return nil, herr.BadRequestf("snapshot of another conversation")
	}
	return &c, nil
}

// roomFor: a peer's files may take up size more bytes here (Options.FilesMax).
func (f *Service) roomFor(ctx context.Context, p store.FedPeer, size int64) error {
	most := f.opt.FilesMax
	if p.Trust == store.TrustPaired {
		most *= 10
	}
	if most <= 0 {
		return nil
	}
	used, err := f.st.FedFilesUsed(ctx, p.Domain)
	if err != nil || used+size <= most {
		return err
	}
	f.fullMu.Lock()
	defer f.fullMu.Unlock()
	if time.Since(f.full[p.Domain]) > 24*time.Hour {
		f.full[p.Domain] = time.Now()
		log.Printf("WARNING: files from %s take up %d MiB here, the most one server may have (HOMEWREN_UPLOAD_QUOTA). New ones aren't stored until some are deleted.", p.Domain, used>>20)
	}
	return noFile{"files from " + p.Domain + " take up as much room as one server may have here"}
}

// fetchFile downloads a file from the host (GET /fed/media/{id}) unless the
// host gave it to us before, and checks its hash. A file that is here for
// other reasons is asked for too, so the host learns nothing from being
// asked. The error is a noFile when asking again wouldn't help.
func (f *Service) fetchFile(ctx context.Context, p store.FedPeer, id string) error {
	if ok, err := f.st.HasFedFile(ctx, p.Domain, id); err != nil {
		return err
	} else if ok {
		if _, err := os.Stat(f.disk.Path(id)); err == nil {
			return nil
		}
	}
	if err := f.roomFor(ctx, p, 1); err != nil {
		return err
	}
	rctx, cancel := context.WithTimeout(ctx, 2*time.Minute)
	defer cancel()
	res, err := f.do(rctx, p.URL, p.Key, p.Domain, "GET", "/fed/media/"+id, nil, nil, max(f.opt.UploadMax, maxAnswer))
	var large tooLarge
	if errors.As(err, &large) {
		return noFile{large.why + " (HOMEWREN_UPLOAD_MAX)"}
	}
	if err != nil {
		return err
	}
	if err := res.Err(); err != nil {
		if res.Status == http.StatusNotFound || res.Status == http.StatusForbidden || res.Status == http.StatusRequestEntityTooLarge {
			return noFile{err.Error()}
		}
		return err
	}
	if int64(len(res.Body)) > f.opt.UploadMax {
		return noFile{fmt.Sprintf("%s is larger than this server takes (HOMEWREN_UPLOAD_MAX)", id)}
	}
	if media.IDOf(res.Body) != id { // before it touches the disk
		return noFile{"the wrong bytes for " + id}
	}
	if err := f.roomFor(ctx, p, int64(len(res.Body))); err != nil {
		return err
	}
	info, err := f.disk.Save(bytes.NewReader(res.Body), res.Header.Get("Content-Type"), f.opt.UploadMax)
	if err != nil {
		return err
	}
	defer f.disk.Keep(info.ID)
	return f.st.RecordFedFile(ctx, p.Domain, info)
}

// PushFile uploads a file one of this server's users is sending to a
// conversation hosted on the peer (POST /fed/media). Files flow to the host
// by upload and from the host by fetch.
func (f *Service) PushFile(ctx context.Context, domain, as, id string) error {
	info, ok, err := f.st.FileInfo(ctx, id)
	if err != nil {
		return err
	}
	if !ok {
		return herr.BadRequestf("unknown file " + id)
	}
	b, err := os.ReadFile(f.disk.Path(id))
	if err != nil {
		return herr.BadRequestf("unknown file " + id)
	}
	h := http.Header{}
	h.Set("Content-Type", info.Mime)
	h.Set(HdrAs, as)
	res, err := f.Forward(ctx, domain, "POST", "/fed/media", b, h)
	if err != nil {
		return err
	}
	return res.Err()
}

// fedUserPath is GET /fed/users/{username}?as=<asker>.
func fedUserPath(lp, as string) string {
	p := "/fed/users/" + url.PathEscape(lp)
	if as != "" {
		p += "?as=" + url.QueryEscape(as)
	}
	return p
}

// LookupResult is what an HFCP server says about one of its people (spec
// §6.10 lookup).
type LookupResult struct {
	Peer        store.FedPeer
	DisplayName string
}

// Lookup asks the HFCP server at an address's domain whether the person can
// be reached by as (GET /fed/users/{u}?as=), without creating anything here.
// Errors: IsNotHFCP for a domain that runs no HFCP server, federation.unpaired,
// federation.unavailable, not_found.
func (f *Service) Lookup(ctx context.Context, ref store.RemoteRef, as string) (LookupResult, error) {
	var out LookupResult
	p, err := f.usablePeer(ctx, ref.Domain)
	if err != nil {
		return out, err
	}
	out.Peer = p
	if err := f.down.err(ref.Domain); err != nil {
		return out, err
	}
	rctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	res, err := f.Do(rctx, p, "GET", fedUserPath(ref.LP, as), nil, nil)
	if err != nil {
		return out, Unavailable(ref.Domain + " can't be reached right now")
	}
	if res.Status == 404 {
		return out, herr.NotFoundf("no such user: " + ref.Addr)
	}
	if err := res.Err(); err != nil {
		return out, err
	}
	var u struct {
		DisplayName string `json:"display_name"`
	}
	json.Unmarshal(res.Body, &u)
	out.DisplayName = u.DisplayName
	return out, nil
}
