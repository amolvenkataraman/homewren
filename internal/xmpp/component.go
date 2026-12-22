// SPDX-License-Identifier: AGPL-3.0-or-later

package xmpp

// Components (XEP-0114) are bridges (spec §14.13). An XMPP gateway such as
// Slidge (slidgram for Telegram, slidgnal for Signal, matteridge for
// Mattermost) connects to the component port, off by default and on the
// loopback only (the LAN only when the operator opts in), and proves a secret with the XEP-0114 handshake. It
// must first be registered as a bridge (POST /admin/bridges with
// "transport": "xmpp-component"), so it has a network, a range, declared
// reaches and features, and a lock (§10.7).
//
// The component's JIDs never become plain XMPP contacts: a contact
// (+15550100@telegram.home.example) is a bridged user of that bridge, a chat
// is a direct portal, and a room on the component is a group portal. What
// they send enters through the bridge's portal rules (the person's grant,
// reach and contact rules, origin, txn, household protection, the rate
// limit, features), and what household members write in a portal goes out
// as stanzas from their own JIDs, taken off the bridge's event feed like
// any bridge's (so nothing is lost while the gateway is down).
//
// For rooms, the server is the member's MUC client: it joins each room on
// the gateway as <person>@<domain>/hcpd-gateway, and people's XMPP apps
// see the group as an ordinary HCP group on groups.<domain>.

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"encoding/xml"
	"errors"
	"net"
	"net/netip"
	"net/url"
	"regexp"
	"strings"
	"sync"
	"time"

	"hcpd/internal/herr"
	"hcpd/internal/hub"
	"hcpd/internal/ids"
	"hcpd/internal/limit"
	"hcpd/internal/store"
	"hcpd/internal/thirdparty"
)

const (
	nsComponent  = "jabber:component:accept"
	nsPrivilege  = "urn:xmpp:privilege:2"
	nsPrivilege1 = "urn:xmpp:privilege:1"
	nsReceipts   = "urn:xmpp:receipts"
	nsNick       = "http://jabber.org/protocol/nick"
	nsOccupantID = "urn:xmpp:occupant-id:0"

	// compResource is the resource the server joins gateway rooms with,
	// as the member's MUC client.
	compResource = "hcpd-gateway"
)

// --- the listener ---

// ServeComponentListener accepts XMPP components (XEP-0114) on l.
func (s *Server) ServeComponentListener(ctx context.Context, l net.Listener) error {
	return s.accept(ctx, l, func(c net.Conn) { s.serveComponent(ctx, c) })
}

// localPeer: the loopback, or with lan a private (LAN) address too.
func localPeer(a net.Addr, lan bool) bool {
	ap, err := netip.ParseAddrPort(a.String())
	if err != nil {
		return false
	}
	ip := ap.Addr().Unmap()
	return ip.IsLoopback() || (lan && (ip.IsPrivate() || ip.IsLinkLocalUnicast()))
}

// compConn is one connected component.
type compConn struct {
	*xconn
	b      *store.Bridge
	domain string
	ctx    context.Context
	cancel context.CancelFunc
	sub    *hub.Sub
	cursor int64
	self   *session // the bridge's own user: upload slots
	bucket compBucket

	mu      sync.Mutex
	rooms   map[string]*compRoom      // person id|room bare JID
	pending map[string]func(*Element) // iqs the server sent, by id
	asked   map[string]time.Time      // iqs people's apps sent the gateway, by full JID|id
	echo    map[string]time.Time      // actions applied from the gateway, not to relay back
	ended   bool
}

// compRoom is a room on the gateway that the server joined for a person.
type compRoom struct {
	owner     store.User
	room      string // bare JID
	conv      string // the group portal
	title     string
	nick      string // ours, as the room assigned it
	state     int
	tries     int // join attempts since the last success
	since     time.Time
	last      *time.Time        // newest stored message: history since then on rejoin
	occupants map[string]string // nick -> the participant's remote_id
	members   map[string]bool   // bridged users known to be in the portal
	byInvite  bool              // a new room the gateway invited the person to
	inviter   string            // who invited them (a contact's remote id), "" for the gateway
}

const (
	roomNone = iota
	roomJoining
	roomJoined
	roomFailed
)

func (s *Server) serveComponent(ctx context.Context, nc net.Conn) {
	defer nc.Close()
	host, _, _ := net.SplitHostPort(nc.RemoteAddr().String())
	if !s.cfg.ComponentAnyAddress && !localPeer(nc.RemoteAddr(), s.cfg.ComponentLAN) {
		logf("component connection from %s refused: not the loopback (or the LAN, with HCP_XMPP_COMPONENT_LAN=on)", host)
		return
	}
	x := &xconn{srv: s, nc: nc, rd: NewReader(nc)}
	defer x.close()
	// Before the handshake: 30 s in all, small elements only (finding 3).
	x.rd.SetMax(s.cfg.PreAuthStanza)
	nc.SetReadDeadline(time.Now().Add(min(30*time.Second, s.cfg.PreAuthTime)))
	hdr, err := x.rd.Next()
	if err != nil || hdr.XMLName.Space != nsStream || hdr.Name() != "stream" {
		return
	}
	dom := strings.ToLower(hdr.Get("to"))
	id := randID(12)
	var b strings.Builder
	b.WriteString(`<?xml version='1.0'?><stream:stream xmlns:stream="http://etherx.jabber.org/streams" xmlns="jabber:component:accept" id="` + id + `" from="`)
	b.WriteString(escAttr(dom))
	b.WriteString(`">`)
	if x.writeString(b.String()) != nil {
		return
	}
	if streamNS(hdr) != nsComponent {
		x.streamError("invalid-namespace", "components use jabber:component:accept")
		return
	}
	br, err := s.st.ComponentBridge(ctx, dom)
	if err != nil || br == nil || !s.componentDomainOK(dom) {
		x.streamError("host-unknown", "no component is registered for "+dom+": register it as a bridge first (POST /v1/admin/bridges with transport xmpp-component)")
		return
	}
	el, err := x.rd.Next()
	if err != nil {
		return
	}
	if el.Name() != "handshake" {
		x.streamError("not-authorized", "send the handshake first")
		return
	}
	if !s.limit.Allow("component|" + limit.IPKey(host)) {
		x.streamError("policy-violation", "too many attempts, try again shortly")
		return
	}
	ok, err := s.st.CheckComponentHandshake(ctx, dom, id, el.Text, s.cfg.ComponentKeyFile)
	if err != nil {
		logf("component %s: %v", dom, err)
	}
	if ok == nil {
		x.streamError("not-authorized", "")
		return
	}
	if ok.Disabled {
		x.streamError("not-authorized", "this gateway is paused")
		return
	}
	if x.writeString("<handshake/>") != nil {
		return
	}
	x.rd.SetMax(0)
	c := &compConn{xconn: x, b: ok, domain: dom, rooms: map[string]*compRoom{}, pending: map[string]func(*Element){}, asked: map[string]time.Time{},
		echo: map[string]time.Time{}, bucket: newCompBucket(s.cfg.ComponentBurst, s.cfg.ComponentRate)}
	c.run(ctx)
}

// streamNS is the default namespace a stream header declared.
func streamNS(hdr *Element) string {
	for _, a := range hdr.Attr {
		if (a.Name.Space == "" && a.Name.Local == "xmlns") || (a.Name.Space == "xmlns" && a.Name.Local == "") {
			return a.Value
		}
	}
	return ""
}

func escAttr(s string) string {
	r := strings.NewReplacer("&", "&amp;", "<", "&lt;", ">", "&gt;", `"`, "&quot;", "'", "&apos;")
	return r.Replace(s)
}

// componentDomainOK: a component domain is a subdomain of the XMPP domain
// and none of the server's own.
func (s *Server) componentDomainOK(d string) bool {
	return d != "" && !s.ours(d) && strings.HasSuffix(d, "."+s.cfg.Domain)
}

// maybeComponent: a domain that could be a component's (a subdomain of
// this server's that the server doesn't answer for itself).
func (s *Server) maybeComponent(d string) bool { return s.componentDomainOK(d) }

func (s *Server) liveComponent(domain string) *compConn {
	s.compMu.Lock()
	defer s.compMu.Unlock()
	return s.comps[domain]
}

func (c *compConn) run(parent context.Context) {
	s := c.srv
	c.ctx, c.cancel = context.WithCancel(context.WithoutCancel(parent))
	go func() {
		select {
		case <-parent.Done():
			c.end("system-shutdown", "")
		case <-c.ctx.Done():
		}
	}()
	// One live connection per component: a new one replaces the old.
	s.compMu.Lock()
	old := s.comps[c.domain]
	s.comps[c.domain] = c
	s.compMu.Unlock()
	if old != nil {
		old.end("conflict", "replaced by a new connection")
	}
	store.SetComponentConnected(c.b.ID, true)
	// The bridge's own user is present while the gateway is connected (spec §6.12).
	var ps *hub.PresenceSession
	if c.b.OwnerID != "" {
		ps = s.hub.Presence.Connect(hub.PresenceIdent{ID: c.b.UserID, Addr: c.b.User, Owner: c.b.OwnerID}, true)
	}
	logf("component %s connected (bridge %s, %s)", c.domain, c.b.ID, c.b.Name)
	c.sub = s.hub.Subscribe(c.b.UserID, c.b.DeviceID, false)
	c.cursor, _ = s.st.ComponentCursor(c.ctx, c.b.ID)
	bu := store.User{ID: c.b.UserID, Addr: c.b.User, DisplayName: c.b.Name}
	c.self = &session{srv: s, user: bu, device: c.b.DeviceID, bare: c.domain, full: c.domain, rooms: map[string]string{},
		ctx: c.ctx, sink: c.send}
	defer func() {
		s.compMu.Lock()
		current := s.comps[c.domain] == c
		if current {
			delete(s.comps, c.domain)
		}
		s.compMu.Unlock()
		if current {
			store.SetComponentConnected(c.b.ID, false)
		}
		s.hub.Unsubscribe(c.sub)
		ps.Close()
		c.end("", "")
		logf("component %s disconnected", c.domain)
	}()
	c.advertise()
	go func() {
		defer catch("component "+c.domain+" events", func() { c.end("internal-server-error", "") })
		c.loop()
	}()
	s.goSafe("component "+c.domain+" rejoin", c.rejoin)
	for {
		el, err := c.next()
		if err != nil {
			return
		}
		if c.isEnded() {
			return
		}
		c.bucket.wait(c.ctx)
		el.renamespace(nsComponent, nsClient)
		switch el.Name() {
		case "iq", "message", "presence":
			c.handle(el)
		default:
			c.streamError("unsupported-stanza-type", "")
			return
		}
	}
}

func (c *compConn) isEnded() bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.ended
}

// end closes the connection (with a stream error when cond is set).
func (c *compConn) end(cond, text string) {
	c.mu.Lock()
	if c.ended {
		c.mu.Unlock()
		return
	}
	c.ended = true
	c.mu.Unlock()
	if cond != "" {
		c.streamError(cond, text)
	} else {
		c.close()
	}
	if c.cancel != nil {
		c.cancel()
	}
}

// send writes a stanza to the component.
func (c *compConn) send(el *Element) { c.write(el.BytesIn(nsComponent)) }

// advertise tells the gateway what it may do for people (XEP-0356): send
// messages as them, so what they write in the network's own app appears
// as theirs. hcpd still accepts that only for people who allowed the
// bridge. No roster or PEP permissions: the roster is derived here.
func (c *compConn) advertise() {
	c.send(E(nsClient, "message", "from", c.srv.cfg.Domain, "to", c.domain, "id", randID(9)).Add(
		E(nsPrivilege, "privilege").Add(E(nsPrivilege, "perm", "access", "message", "type", "outgoing"))))
}

// expect registers a callback for the answer to an iq the server sends;
// it gets nil after 20 s without one.
func (c *compConn) expect(id string, fn func(*Element)) {
	c.mu.Lock()
	c.pending[id] = fn
	c.mu.Unlock()
	time.AfterFunc(20*time.Second, func() {
		c.mu.Lock()
		f := c.pending[id]
		delete(c.pending, id)
		c.mu.Unlock()
		if f != nil {
			f(nil)
		}
	})
}

func (c *compConn) answered(el *Element) bool {
	c.mu.Lock()
	f := c.pending[el.Get("id")]
	delete(c.pending, el.Get("id"))
	c.mu.Unlock()
	if f == nil {
		return false
	}
	f(el)
	return true
}

func (c *compConn) personJID(p store.User, room bool) string {
	j := p.Addr + "@" + c.srv.cfg.Domain
	if room {
		j += "/" + compResource
	}
	return j
}

func (c *compConn) carries(feature string) bool {
	b := c.srv.st.BridgeByID(c.b.ID)
	if b == nil {
		return false
	}
	for _, f := range b.Features {
		if f == feature {
			return true
		}
	}
	return false
}

// noteEcho records an action applied from the gateway (as a person), so
// the feed doesn't relay it back.
func (c *compConn) noteEcho(key string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	for k, at := range c.echo {
		if time.Since(at) > time.Minute {
			delete(c.echo, k)
		}
	}
	c.echo[key] = time.Now()
}

func (c *compConn) takeEcho(key string) bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	if at, ok := c.echo[key]; ok && time.Since(at) < time.Minute {
		delete(c.echo, key)
		return true
	}
	return false
}

// bounce answers a stanza from the component with an error.
func (c *compConn) bounce(el *Element, typ, cond, text string) {
	if t := el.Get("type"); t == "error" || t == "result" {
		return
	}
	c.send(E(nsClient, el.Name(), "type", "error", "id", el.Get("id"), "from", el.Get("to"), "to", el.Get("from")).Add(
		stanzaError(typ, cond, text)))
}

// --- the rate limit (a bridge's, spec §10.2): backpressure, not drops ---

type compBucket struct {
	burst, rate, tokens float64
	last                time.Time
}

func newCompBucket(burst int, rate float64) compBucket {
	if burst <= 0 {
		burst = 300
	}
	if rate <= 0 {
		rate = 50
	}
	return compBucket{burst: float64(burst), rate: rate, tokens: float64(burst), last: time.Now()}
}

// wait takes a token, sleeping until one is available: a component that
// sends too fast is read more slowly.
func (b *compBucket) wait(ctx context.Context) {
	now := time.Now()
	b.tokens += now.Sub(b.last).Seconds() * b.rate
	if b.tokens > b.burst {
		b.tokens = b.burst
	}
	b.last = now
	if b.tokens < 1 {
		d := time.Duration((1 - b.tokens) / b.rate * float64(time.Second))
		t := time.NewTimer(d)
		select {
		case <-t.C:
		case <-ctx.Done():
			t.Stop()
		}
		b.tokens = 1
		b.last = time.Now()
	}
	b.tokens--
}

// --- stanzas from the component ---

func (c *compConn) handle(el *Element) {
	s := c.srv
	from, to := parseJID(el.Get("from")), parseJID(el.Get("to"))
	if from.domain != c.domain {
		// A component speaks only for its own domain.
		c.bounce(el, "modify", "not-allowed", "a component sends only from its own domain, "+c.domain)
		return
	}
	switch {
	case el.Name() == "iq" && (el.Get("type") == "result" || el.Get("type") == "error") && c.answered(el):
	case to.domain == s.cfg.Domain && to.local == "":
		c.toServer(el)
	case to.domain == s.cfg.UploadDomain && to.local == "":
		// HTTP upload (XEP-0363) for the gateway: files it uploads belong
		// to the bridge's own user, which may send them as its users (§10.2).
		if el.Name() == "iq" && (el.Get("type") == "get" || el.Get("type") == "set") && len(el.Children) > 0 {
			c.self.uploadIQ(el, el.Children[0])
		}
	case to.domain == s.cfg.Domain:
		c.toPerson(el, from, to)
	default:
		c.bounce(el, "cancel", "not-allowed", "a gateway talks only to this household's people")
	}
}

// toServer answers what the gateway asks the server itself, and takes
// privileged messages (XEP-0356).
func (c *compConn) toServer(el *Element) {
	s := c.srv
	switch el.Name() {
	case "iq":
		typ := el.Get("type")
		if typ != "get" && typ != "set" {
			return
		}
		if len(el.Children) == 0 {
			c.bounce(el, "modify", "bad-request", "")
			return
		}
		q := el.Children[0]
		res := E(nsClient, "iq", "type", "result", "id", el.Get("id"), "from", el.Get("to"), "to", el.Get("from"))
		switch q.NS() + " " + q.Name() {
		case nsPing + " ping":
			c.send(res)
		case nsDiscoI + " query":
			if q.Get("node") != "" {
				c.bounce(el, "cancel", "item-not-found", "")
				return
			}
			c.send(res.Add(serverInfo(s.cfg.S2S)))
		case nsDiscoIt + " query":
			c.send(res.Add(E(nsDiscoIt, "query").Add(
				E(nsDiscoIt, "item", "jid", s.cfg.MUCDomain, "name", "Groups"),
				E(nsDiscoIt, "item", "jid", s.cfg.UploadDomain, "name", "File upload"))))
		default:
			c.bounce(el, "cancel", "service-unavailable", "")
		}
	case "message":
		for _, ns := range []string{nsPrivilege, nsPrivilege1} {
			if p := el.Child(ns, "privilege"); p != nil {
				if m := p.Child(nsForward, "forwarded").Child("", "message"); m != nil {
					c.privileged(el, m)
				}
				return
			}
		}
	}
}

// toPerson handles a stanza for a household member.
func (c *compConn) toPerson(el *Element, from, to jid) {
	s := c.srv
	name, typ := el.Name(), el.Get("type")
	p, err := s.st.LocalPerson(c.ctx, to.local)
	if err != nil {
		if name != "presence" {
			c.bounce(el, "cancel", "service-unavailable", "")
		}
		return
	}
	// Answers to what the person's own XMPP app asked the gateway: only
	// those (a result nobody asked for goes nowhere).
	if name == "iq" && (typ == "result" || typ == "error") {
		if c.tookAsked(el.Get("to"), el.Get("id")) {
			for _, ss := range s.sessionsOf(p.ID) {
				if ss.full == el.Get("to") {
					ss.send(el)
				}
			}
		}
		return
	}
	// Everything else needs the person's consent (§10.5) and open reach.
	// Without them the person looks like nobody (§6.10): the same answer
	// as for a missing account, naming no one.
	if !c.mayReach(p) {
		if name != "presence" {
			c.bounce(el, "cancel", "service-unavailable", "")
		}
		return
	}
	switch name {
	case "iq":
		if to.resource == compResource {
			c.bounce(el, "cancel", "service-unavailable", "")
			return
		}
		if to.resource != "" {
			for _, ss := range s.sessionsOf(p.ID) {
				if ss.full == el.Get("to") {
					ss.send(el)
					return
				}
			}
			c.bounce(el, "cancel", "service-unavailable", "")
			return
		}
		if len(el.Children) == 0 {
			c.bounce(el, "modify", "bad-request", "")
			return
		}
		q := el.Children[0]
		res := E(nsClient, "iq", "type", "result", "id", el.Get("id"), "from", el.Get("to"), "to", el.Get("from"))
		switch {
		case q.NS() == nsPing:
			c.send(res)
		case q.NS() == nsDiscoI && typ == "get":
			c.send(res.Add(accountInfo(false)))
		case q.NS() == nsVCard && typ == "get":
			c.send(res.Add(vcard(p)))
		default:
			c.bounce(el, "cancel", "service-unavailable", "")
		}
	case "presence":
		if from.resource != "" && (el.Child(nsMUCUser, "x") != nil || c.room(p, from.bare(), false) != nil) {
			c.roomPresence(p, el, from)
			return
		}
		switch typ {
		case "subscribe":
			// The roster is derived: a contact of the person's linked
			// account is welcome, both ways, when their contact rules let
			// that contact in (§6.10). Anyone else gets no answer.
			if from.local == "" || !c.welcome(p, from) {
				return
			}
			c.send(E(nsClient, "presence", "type", "subscribed", "from", c.personJID(p, false), "to", from.bare()))
			c.send(E(nsClient, "presence", "type", "subscribe", "from", c.personJID(p, false), "to", from.bare()))
		case "probe", "subscribed", "unsubscribe", "unsubscribed":
		default:
			// Contacts' presence goes to the person's XMPP apps as it is.
			for _, ss := range s.sessionsOf(p.ID) {
				ss.send(copyPresence(el, el.Get("from"), ss.full))
			}
		}
	case "message":
		if typ == "groupchat" || (from.resource != "" && c.room(p, from.bare(), false) != nil) {
			c.roomMessage(p, el, from)
			return
		}
		if room := inviteRoom(el, from); room != "" {
			if parseJID(room).domain == c.domain {
				c.invited(p, room, inviterOf(el, from, room, c.domain))
			}
			return
		}
		if from.local == "" {
			// The gateway itself (registration prompts, login codes, its
			// commands): to the person's XMPP apps, not stored.
			for _, ss := range s.sessionsOf(p.ID) {
				m := &Element{XMLName: el.XMLName, Attr: append([]xml.Attr(nil), el.Attr...), Children: el.Children, Text: el.Text}
				ss.send(m.Set("to", ss.full))
			}
			return
		}
		c.contactMessage(p, el, from)
	}
}

// inviteRoom returns the room of an invitation (XEP-0249 direct, or a
// XEP-0045 mediated one from the room).
func inviteRoom(el *Element, from jid) string {
	if x := el.Child(nsConfInv, "x"); x != nil && x.Get("jid") != "" {
		return parseJID(x.Get("jid")).bare()
	}
	if x := el.Child(nsMUCUser, "x"); x != nil && x.Child(nsMUCUser, "invite") != nil && from.local != "" {
		return from.bare()
	}
	return ""
}

// inviterOf is the contact on the gateway who sent an invitation to room:
// the sender of a direct one (XEP-0249), or the invite's from in a mediated
// one (XEP-0045). "" when the gateway or the room itself sent it.
func inviterOf(el *Element, from jid, room, domain string) string {
	if x := el.Child(nsMUCUser, "x"); x != nil {
		if inv := x.Child(nsMUCUser, "invite"); inv != nil {
			if j := parseJID(inv.Get("from")); j.domain == domain && j.local != "" && j.bare() != room {
				return j.local
			}
		}
	}
	if el.Child(nsConfInv, "x") != nil && from.local != "" && from.bare() != room {
		return from.local
	}
	return ""
}

// invited takes a gateway's invitation to a room for person p. A room that
// already has a portal is joined again; a new one follows p's contact rules
// for the network (§6.10, as a bridge's invited_by, §10.4): the inviter
// (or, when only the gateway sent it, a stranger on the network) may be
// allowed, held as a request (the portal waits in p's Requests and the
// server joins the room once they accept), or refused (nothing is made).
func (c *compConn) invited(p store.User, room, inviter string) {
	r := c.room(p, room, true)
	c.mu.Lock()
	known := r.conv != ""
	if !known {
		r.inviter, r.byInvite = inviter, true
	}
	c.mu.Unlock()
	c.goJoin(p, room, "")
}

// mayReach: p is the bridge's owner and their reach is open, so the
// gateway may reach them (and they it). A gateway works for its owner only
// (spec §10.1, §14.13).
func (c *compConn) mayReach(p store.User) bool {
	return c.srv.st.IsOwner(p.ID, c.b.ID) && c.srv.reachOpen(c.ctx, p.ID)
}

// welcome reports whether p's contact rules let a contact on the gateway in
// (a subscription is accepted only then).
func (c *compConn) welcome(p store.User, contact jid) bool {
	s := c.srv
	if pc, err := s.st.PortalByRemote(c.ctx, c.b, "chat|"+p.ID+"|"+contact.bare()); err == nil {
		hold, _, err := s.st.HeldState(c.ctx, pc.ID, p.ID)
		return err == nil && hold == ""
	}
	u, err := s.compUser(c.ctx, c.b, c.domain, contact.local, contact.local, "")
	if err != nil {
		return false
	}
	d, err := s.st.Decide(c.ctx, p.ID, u.ID)
	return err == nil && d == store.Allow
}

// tookAsked reports whether a person's session (full JID) asked the
// gateway the iq with this id, and forgets it.
func (c *compConn) tookAsked(full, id string) bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	k := full + "|" + id
	at, ok := c.asked[k]
	delete(c.asked, k)
	return ok && time.Since(at) < 2*time.Minute
}

// noteAsked records an iq a person's session sends the gateway.
func (c *compConn) noteAsked(full, id string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if len(c.asked) > 1000 {
		for k, at := range c.asked {
			if time.Since(at) > 2*time.Minute {
				delete(c.asked, k)
			}
		}
	}
	c.asked[full+"|"+id] = time.Now()
}

// --- contacts and direct portals ---

// compUser finds or makes the bridged user for a remote ID on a
// component's network, keeping its display name up to date.
func (s *Server) compUser(ctx context.Context, b *store.Bridge, domain, rid, label, nick string) (store.User, error) {
	u, err := s.st.BridgedUserByRemote(ctx, b, rid)
	if err == nil {
		if nick != "" && nick != u.DisplayName {
			u2, _, err := s.st.PutBridgedUser(ctx, b, u.Addr, store.BridgedUserInput{DisplayName: nick, RemoteID: rid, Remote: label})
			if err == nil {
				u = u2
			}
		}
		return u, nil
	}
	if e := herr.As(err); e == nil || e.Code != herr.NotFound {
		return u, err
	}
	name := strings.TrimSpace(nick)
	if name == "" {
		name = label
	}
	if r := []rune(name); len(r) > 100 {
		name = string(r[:100])
	}
	in := store.BridgedUserInput{DisplayName: name, RemoteID: rid, Remote: label}
	local := strings.ReplaceAll(rid, "/", "-") // a participant without a JID: room/nick
	u, _, err = s.st.PutBridgedUser(ctx, b, store.ComponentUsername(b.Net, local, false), in)
	if err != nil {
		u, _, err = s.st.PutBridgedUser(ctx, b, store.ComponentUsername(b.Net, local, true), in)
	}
	if err == nil {
		s.compJIDs.Delete(u.Addr)
	}
	return u, err
}

// compDirect finds or makes the direct portal between person p and a
// contact on a component's domain. invited: the contact wrote first, so
// p's contact rules may hold it as a request (§6.10); otherwise p started
// it. It returns nil (no error) when the portal is held and full, or
// declined.
func (s *Server) compDirect(ctx context.Context, b *store.Bridge, domain string, p store.User, contact jid, nick string, invited bool) (*store.ConvBrief, error) {
	rid := "chat|" + p.ID + "|" + contact.bare()
	var convID string
	if c, err := s.st.PortalByRemote(ctx, b, rid); err == nil {
		convID = c.ID
	} else if e := herr.As(err); e == nil || e.Code != herr.NotFound {
		return nil, err
	}
	u, err := s.compUser(ctx, b, domain, contact.local, contact.local, nick)
	if err != nil {
		return nil, err
	}
	if convID == "" {
		// Not invited: the owner wrote first (from an app, or by opening
		// the chat, §10.5), so it is theirs to ask.
		how := store.PortalAsked
		if invited {
			how = store.PortalInvited
		}
		if err := s.st.CheckPortalReach(ctx, p.Addr, []string{u.Addr}, how); err != nil {
			return nil, err
		}
		in := store.PortalInput{Type: "direct", Members: []string{p.Addr, u.Addr}, RemoteID: rid, Owner: p.Addr}
		if invited {
			in.InvitedBy = u.Addr
		}
		c, created, err := s.st.CreatePortal(ctx, b, in)
		if err != nil {
			return nil, err
		}
		convID = c.ID
		if created {
			s.wake(ctx, convID)
			s.hub.Wake(p.ID) // a held portal: request.new
		}
	}
	switch hold, _, err := s.st.HeldState(ctx, convID, p.ID); {
	case err != nil:
		return nil, err
	case hold == store.HoldDeclined || hold == store.HoldRefused:
		return nil, nil
	case hold == store.HoldRequest:
		if n, err := s.st.HeldCount(ctx, convID, p.ID); err != nil || n >= store.MaxHeldMessages {
			return nil, err
		}
	}
	return s.st.ConvBrief(ctx, convID)
}

// contactMessage takes a message from a contact on the gateway to person p.
func (c *compConn) contactMessage(p store.User, el *Element, from jid) {
	s := c.srv
	typ := el.Get("type")
	if typ == "error" {
		c.failed(el)
		return
	}
	if r := el.Child(nsReceipts, "received"); r != nil {
		c.delivered(r.Get("id"))
	}
	if encrypted(el) {
		c.bounce(el, "modify", "not-acceptable", "This server does not accept end-to-end encrypted messages.")
		return
	}
	content := hasContent(el)
	if !content && el.ChildNS(nsChatSt) == nil {
		return
	}
	if !c.narrow(el) {
		return
	}
	var brief *store.ConvBrief
	var err error
	if content {
		brief, err = s.compDirect(c.ctx, c.b, c.domain, p, from, el.ChildText(nsNick, "nick"), true)
	} else if pc, e := s.st.PortalByRemote(c.ctx, c.b, "chat|"+p.ID+"|"+from.bare()); e == nil {
		brief, err = s.st.ConvBrief(c.ctx, pc.ID) // typing in a chat that exists
	} else {
		return
	}
	if err != nil {
		if e := herr.As(err); e == nil || (e.Code != store.CodeReachDenied && e.Code != herr.BridgeActAs) {
			logf("component %s: message for %s: %v", c.domain, p.Addr, err)
		}
		// Refused by reach or contact rules: as if nobody were there.
		c.bounce(el, "cancel", "service-unavailable", "")
		return
	}
	if brief == nil {
		return
	}
	u, err := s.st.BridgedUserByRemote(c.ctx, c.b, from.local)
	if err != nil {
		return
	}
	c.sanitize(el)
	c.actor(u, remoteIDOf(el, ""), delayOf(el)).messageTo(el, brief)
}

// privileged takes a message the gateway sends as a person (XEP-0356):
// what they wrote in the network's own app. Only people who allowed the
// bridge to act for them (§10.5), and only in its portals.
func (c *compConn) privileged(outer, m *Element) {
	s := c.srv
	from, to := parseJID(m.Get("from")), parseJID(m.Get("to"))
	if from.domain != s.cfg.Domain || to.domain != c.domain || to.local == "" {
		c.bounce(outer, "auth", "forbidden", "a privileged message is from a person here to a contact on the gateway")
		return
	}
	// A missing account, one that didn't allow the bridge, and one whose
	// reach doesn't cover it all answer the same, naming no one (§6.10).
	p, err := s.st.LocalPerson(c.ctx, from.local)
	if err != nil || !c.mayReach(p) {
		c.bounce(outer, "cancel", "service-unavailable", "")
		return
	}
	if m.Get("type") == "groupchat" || encrypted(m) || !hasContent(m) || !c.narrow(m) {
		return
	}
	brief, err := s.compDirect(c.ctx, c.b, c.domain, p, to, "", false)
	if err != nil || brief == nil {
		return
	}
	c.sanitize(m)
	c.actor(p, remoteIDOf(m, ""), delayOf(m)).messageTo(m, brief)
}

// actor is a session that applies stanzas as user u through the bridge's
// device, with the bridge's txn and origin (§10.4). Errors go back to the
// component.
func (c *compConn) actor(u store.User, remoteID string, sent *time.Time) *session {
	ss := &session{srv: c.srv, user: u, device: c.b.DeviceID, bare: c.personJID(u, false), full: c.personJID(u, false),
		rooms: map[string]string{}, ctx: c.ctx, sink: c.send}
	ss.comp = &compCtx{b: c.b, remoteID: remoteID, sent: sent, did: func(kind, id string) { c.noteEcho(kind + "|" + id) }}
	return ss
}

// compCtx changes how messageTo stores a stanza from a component.
type compCtx struct {
	b        *store.Bridge
	remoteID string     // the network's id for a new message
	sent     *time.Time // the network's time (a delayed message)
	did      func(kind, id string)
}

// adjust makes a send a bridge's: a txn per portal from the remote id
// (Telegram's message ids are per chat), origin with the bridge's
// network, and the bridge's uploads allowed.
func (cc *compCtx) adjust(in *store.SendInput, convID string, clientID *string) {
	if cc.remoteID != "" {
		*clientID = cc.remoteID
	}
	in.Txn = compTxn(convID, *clientID)
	in.Origin = &store.Origin{Net: cc.b.Net, RemoteID: *clientID}
	in.BridgeUser = cc.b.UserID
	if cc.sent != nil {
		in.Sent = cc.sent
	}
}

func compTxn(convID, id string) string {
	t := "xc:" + convID + ":" + id
	if len(t) > 128 {
		h := sha256.Sum256([]byte(id))
		t = "xc:" + convID + ":" + hex.EncodeToString(h[:16])
	}
	return t
}

// compDid tells the component what an actor did, so it isn't echoed.
func (ss *session) compDid(kind, id string) {
	if ss.comp != nil && ss.comp.did != nil {
		ss.comp.did(kind, id)
	}
}

// remoteIDOf is the id the network gave a message: in rooms the room's
// stanza-id, otherwise the stanza's id or origin-id.
func remoteIDOf(el *Element, room string) string {
	if room != "" {
		for _, ch := range el.Children {
			if ch.NS() == nsSID && ch.Name() == "stanza-id" && ch.Get("by") == room && ch.Get("id") != "" {
				return ch.Get("id")
			}
		}
	}
	if id := el.Get("id"); id != "" {
		return id
	}
	for _, ch := range el.Children {
		if ch.NS() == nsSID && ch.Name() == "origin-id" && ch.Get("id") != "" {
			return ch.Get("id")
		}
	}
	return ""
}

// delayOf is a delayed message's original time (XEP-0203).
func delayOf(el *Element) *time.Time {
	if d := el.Child(nsDelay, "delay"); d != nil {
		if t, err := time.Parse(time.RFC3339, d.Get("stamp")); err == nil {
			t = t.UTC()
			return &t
		}
	}
	return nil
}

// narrow drops what the bridge doesn't carry (its features, §10.1).
func (c *compConn) narrow(el *Element) bool {
	switch {
	case el.Child(nsCorrect, "replace") != nil:
		return c.carries(store.FeatEdit)
	case el.Child(nsRetract, "retract") != nil || el.Child(nsFasten, "apply-to") != nil:
		return c.carries(store.FeatDelete)
	case el.Child(nsReact, "reactions") != nil:
		return c.carries(store.FeatReactions)
	}
	if el.Child(nsMarkers, "displayed") != nil && !c.carries(store.FeatRead) {
		removeChild(el, nsMarkers, "displayed")
	}
	if el.Child(nsReply, "reply") != nil && !c.carries(store.FeatReplies) {
		removeChild(el, nsReply, "reply")
	}
	return true
}

func removeChild(el *Element, ns, name string) {
	out := el.Children[:0]
	for _, ch := range el.Children {
		if !(ch.NS() == ns && ch.Name() == name) {
			out = append(out, ch)
		}
	}
	el.Children = out
}

var linkRE = regexp.MustCompile(`(?i)https?://[^\s<>"]+`)

// sanitize keeps links to refused hosts (§5.4) out of the household: a
// gateway that passes the network's own file URLs (Slidge's
// use-attachment-original-urls) would send apps there. Such links become
// a note; the gateway should upload files to this server instead.
func (c *compConn) sanitize(el *Element) {
	refused := func(raw string) (string, bool) {
		u, err := url.Parse(raw)
		if err != nil || u.Hostname() == "" {
			return "", false
		}
		if thirdparty.Check(u.Hostname(), "link to") != nil {
			return u.Hostname(), true
		}
		return "", false
	}
	if oob := el.Child(nsOOB, "x"); oob != nil {
		if _, bad := refused(strings.TrimSpace(oob.ChildText(nsOOB, "url"))); bad {
			removeChild(el, nsOOB, "x")
		}
	}
	for _, ch := range el.Children {
		if ch.Name() == "body" && (ch.NS() == nsClient || ch.NS() == "") {
			ch.Text = linkRE.ReplaceAllStringFunc(ch.Text, func(l string) string {
				if host, bad := refused(l); bad {
					return "[a link to " + host + ", a refused third party, was removed]"
				}
				return l
			})
		}
	}
}

// failed reports a message the network refused (an error stanza for a
// message the server relayed).
func (c *compConn) failed(el *Element) {
	id := el.Get("id")
	if !ids.ValidMessage(id) {
		return
	}
	reason := "not delivered to " + c.b.Name
	if e := el.Child("", "error"); e != nil {
		if t := e.ChildText(nsStanzas, "text"); t != "" {
			reason += ": " + t
		} else if len(e.Children) > 0 {
			reason += " (" + e.Children[0].Name() + ")"
		}
	}
	if r := []rune(reason); len(r) > 500 {
		reason = string(r[:500])
	}
	if conv, seq, err := c.srv.st.MessageStatus(c.ctx, c.b, id, "failed", &reason, ""); err == nil && seq > 0 {
		c.srv.wake(c.ctx, conv)
	}
}

// delivered reports a receipt (XEP-0184) for a relayed message.
func (c *compConn) delivered(id string) {
	if !ids.ValidMessage(id) {
		return
	}
	if conv, seq, err := c.srv.st.MessageStatus(c.ctx, c.b, id, "sent", nil, ""); err == nil && seq > 0 {
		c.srv.wake(c.ctx, conv)
	}
}

// --- rooms ---

func roomKey(p store.User, room string) string { return p.ID + "|" + room }

// room returns the server's state for a person's room on the gateway (nil
// if unknown and !create).
func (c *compConn) room(p store.User, room string, create bool) *compRoom {
	c.mu.Lock()
	defer c.mu.Unlock()
	r := c.rooms[roomKey(p, room)]
	if r == nil && create {
		r = &compRoom{owner: p, room: room, occupants: map[string]string{}, members: map[string]bool{}}
		c.rooms[roomKey(p, room)] = r
	}
	return r
}

// groupPortal finds the group portal of a person's room, or with create
// makes it (only when the server joins the room for them: a room's
// messages alone never make one). A new room the gateway invited them to
// follows their contact rules (invited): the portal may be held as a
// request, or refused.
func (c *compConn) groupPortal(p store.User, r *compRoom, create bool) (*store.ConvBrief, error) {
	s := c.srv
	c.mu.Lock()
	conv, title, byInvite, inviter := r.conv, r.title, r.byInvite, r.inviter
	c.mu.Unlock()
	if conv == "" {
		rid := "muc|" + p.ID + "|" + r.room
		if pc, err := s.st.PortalByRemote(c.ctx, c.b, rid); err == nil {
			conv = pc.ID
		} else if e := herr.As(err); e == nil || e.Code != herr.NotFound {
			return nil, err
		} else if !create {
			return nil, err
		} else {
			if err := s.st.CheckPortalReach(c.ctx, p.Addr, nil, store.PortalByBridge); err != nil {
				return nil, err
			}
			if title == "" {
				title = parseJID(r.room).local
			}
			if rr := []rune(title); len(rr) > 100 {
				title = string(rr[:100])
			}
			in := store.PortalInput{Type: "group", Title: &title, Members: []string{p.Addr}, RemoteID: rid, Owner: p.Addr}
			if byInvite && inviter != "" {
				u, err := s.compUser(c.ctx, c.b, c.domain, inviter, inviter, "")
				if err != nil {
					return nil, err
				}
				in.Members, in.InvitedBy = append(in.Members, u.Addr), u.Addr
			} else if byInvite {
				in.InvitedByNetwork = true // the gateway's own invitation: someone on the network
			}
			pc, created, err := s.st.CreatePortal(c.ctx, c.b, in)
			if err != nil {
				return nil, err
			}
			conv = pc.ID
			if created {
				s.wake(c.ctx, conv)
			}
		}
		c.mu.Lock()
		r.conv = conv
		c.mu.Unlock()
	}
	return s.st.ConvBrief(c.ctx, conv)
}

// join makes the server join a room on the gateway for person p (once
// they allowed the bridge): it asks the room's name, makes the group
// portal, and sends the join presence.
func (c *compConn) join(p store.User, room, title string) {
	s := c.srv
	if !c.mayReach(p) {
		return
	}
	r := c.room(p, room, true)
	c.mu.Lock()
	if r.state == roomJoined || (r.state == roomJoining && time.Since(r.since) < 30*time.Second) {
		c.mu.Unlock()
		return
	}
	if r.tries++; r.tries > 3 {
		r.state = roomFailed
		c.mu.Unlock()
		logf("component %s: %s couldn't join %s", c.domain, p.Addr, room)
		return
	}
	r.state, r.since = roomJoining, time.Now()
	if title != "" {
		r.title = title
	}
	c.mu.Unlock()
	id := randID(9)
	c.expect(id, func(res *Element) {
		if res != nil && res.Get("type") == "result" {
			if idn := res.Child(nsDiscoI, "query").Child(nsDiscoI, "identity"); idn != nil && strings.TrimSpace(idn.Get("name")) != "" {
				c.mu.Lock()
				r.title = strings.TrimSpace(idn.Get("name")) // the room's own name beats a list's
				c.mu.Unlock()
			}
		}
		brief, err := c.groupPortal(p, r, true)
		if err != nil {
			if e := herr.As(err); e == nil || e.Code != store.CodeReachDenied {
				logf("component %s: group portal for %s in %s: %v", c.domain, p.Addr, room, err)
			}
			c.mu.Lock()
			r.state = roomFailed
			c.mu.Unlock()
			return
		}
		if hold, _, err := s.st.HeldState(c.ctx, brief.ID, p.ID); err != nil || hold != "" {
			// A request (or declined): the server joins once it is accepted.
			c.mu.Lock()
			r.state, r.tries = roomNone, 0
			c.mu.Unlock()
			return
		}
		hist := E(nsMUC, "history", "maxstanzas", "0")
		c.mu.Lock()
		if r.last != nil {
			hist = E(nsMUC, "history", "since", r.last.UTC().Format(time.RFC3339))
		}
		c.mu.Unlock()
		nick := p.DisplayName
		if strings.TrimSpace(nick) == "" {
			nick = p.Addr
		}
		c.send(E(nsClient, "presence", "from", c.personJID(p, true), "to", room+"/"+nick).Add(E(nsMUC, "x").Add(hist)))
	})
	c.send(E(nsClient, "iq", "type", "get", "id", id, "from", c.personJID(p, true), "to", room).Add(E(nsDiscoI, "query")))
}

func mucStatus(x *Element, code string) bool {
	for _, st := range x.Children {
		if st.Name() == "status" && st.Get("code") == code {
			return true
		}
	}
	return false
}

// roomPresence tracks the server's own membership and the occupants.
func (c *compConn) roomPresence(p store.User, el *Element, from jid) {
	r := c.room(p, from.bare(), true)
	x := el.Child(nsMUCUser, "x")
	self := x != nil && mucStatus(x, "110")
	c.mu.Lock()
	defer c.mu.Unlock()
	switch el.Get("type") {
	case "error":
		if r.state != roomJoined {
			r.state = roomFailed
			logf("component %s: joining %s for %s failed", c.domain, r.room, p.Addr)
		}
		go c.wake()
		return
	case "unavailable":
		if self {
			r.state = roomNone
		}
		return
	}
	if self {
		r.nick, r.state, r.tries = from.resource, roomJoined, 0
		go c.wake()
	}
	if item := x.Child(nsMUCUser, "item"); item != nil && item.Get("jid") != "" {
		if j := parseJID(item.Get("jid")); j.domain == c.domain && j.local != "" {
			r.occupants[from.resource] = j.local
			return
		}
	}
	if oid := el.Child(nsOccupantID, "occupant-id"); oid != nil && oid.Get("id") != "" {
		r.occupants[from.resource] = parseJID(r.room).local + "/" + oid.Get("id")
	}
}

// roomMessage takes a groupchat message from a room the server joined for p.
func (c *compConn) roomMessage(p store.User, el *Element, from jid) {
	s := c.srv
	room := from.bare()
	r := c.room(p, room, true)
	if el.Get("type") == "error" {
		c.failed(el)
		return
	}
	if from.resource == "" || el.Get("type") != "groupchat" {
		return // the room's own messages (status, subject without a sender) and private messages
	}
	if encrypted(el) || (el.Child("", "subject") != nil && !hasContent(el)) {
		return
	}
	if !hasContent(el) && el.ChildNS(nsChatSt) == nil {
		return
	}
	if !c.narrow(el) {
		return
	}
	brief, err := c.groupPortal(p, r, false)
	if err != nil {
		if e := herr.As(err); e == nil || e.Code != herr.NotFound {
			logf("component %s: group portal for %s: %v", c.domain, p.Addr, err)
		}
		return // a room the server never joined for p
	}
	if hold, _, err := s.st.HeldState(c.ctx, brief.ID, p.ID); err != nil || hold != "" {
		return // held: nothing flows in before p accepts
	}
	if ok, err := s.st.ExternalRelayAllowed(c.ctx, s.st.Pool, brief.ID); err != nil || !ok {
		return // no local owner any more (§6.11)
	}
	c.mu.Lock()
	ours := r.nick != "" && from.resource == r.nick
	occ := r.occupants[from.resource]
	c.mu.Unlock()
	rid := remoteIDOf(el, room)
	var actor store.User
	if ours {
		// The room reflects what the server sent for p: remember the
		// room's id for it, so later references resolve.
		for _, cand := range []string{originID(el), el.Get("id")} {
			if !ids.ValidMessage(cand) {
				continue
			}
			if m, err := s.st.Message(c.ctx, c.b.UserID, cand); err == nil && m.Conv == brief.ID {
				if rid != "" && rid != cand {
					if conv, seq, err := s.st.MessageStatus(c.ctx, c.b, cand, "sent", nil, rid); err == nil && seq > 0 {
						s.wake(c.ctx, conv)
					}
					s.st.RecordXMPPID(c.ctx, cand, brief.ID, rid)
				}
				return
			}
		}
		actor = p // p wrote this in the network's own app
	} else {
		label := from.resource
		prid := occ
		if prid == "" {
			prid = parseJID(room).local + "/" + from.resource
		}
		u, err := s.compUser(c.ctx, c.b, c.domain, prid, label, from.resource)
		if err != nil {
			logf("component %s: participant %s: %v", c.domain, from.resource, err)
			return
		}
		c.mu.Lock()
		known := r.members[u.ID]
		c.mu.Unlock()
		if !known {
			if _, ok := brief.Member(u.ID); !ok {
				if _, _, err := s.st.AddMember(c.ctx, p, brief.ID, u.Addr); err != nil {
					logf("component %s: adding %s to %s: %v", c.domain, u.Addr, brief.ID, err)
					return
				}
				s.wake(c.ctx, brief.ID)
				if brief, err = s.st.ConvBrief(c.ctx, brief.ID); err != nil {
					return
				}
			}
			c.mu.Lock()
			r.members[u.ID] = true
			c.mu.Unlock()
		}
		actor = u
	}
	c.sanitize(el)
	c.actor(actor, rid, delayOf(el)).messageTo(el, brief)
}

func originID(el *Element) string {
	for _, ch := range el.Children {
		if ch.NS() == nsSID && ch.Name() == "origin-id" {
			return ch.Get("id")
		}
	}
	return ""
}

// rejoin, after connecting: the rooms of existing group portals (with the
// history missed meanwhile), then each person's rooms the gateway lists.
func (c *compConn) rejoin() {
	s := c.srv
	ps, err := s.st.ComponentGroupPortals(c.ctx, c.b)
	if err != nil {
		logf("component %s: portals: %v", c.domain, err)
	}
	for _, pt := range ps {
		parts := strings.SplitN(pt.RemoteID, "|", 3)
		if len(parts) != 3 || parts[0] != "muc" {
			continue
		}
		p, kind, err := s.st.LocalUserByID(c.ctx, parts[1])
		if err != nil || kind != "person" {
			continue
		}
		r := c.room(p, parts[2], true)
		c.mu.Lock()
		r.conv, r.last = pt.Conv, pt.Last
		c.mu.Unlock()
		c.join(p, parts[2], "")
	}
	people, err := s.st.Owners(c.ctx, c.b.ID)
	if err != nil {
		return
	}
	for _, p := range people {
		c.discoverRooms(p)
	}
}

// discoverRooms asks the gateway, as person p, for its items: on Slidge
// these are p's groups, which the server joins for p.
func (c *compConn) discoverRooms(p store.User) {
	if !c.srv.st.IsOwner(p.ID, c.b.ID) {
		return
	}
	id := randID(9)
	c.expect(id, func(res *Element) {
		if res == nil || res.Get("type") != "result" {
			return
		}
		for _, it := range res.Child(nsDiscoIt, "query").Children {
			j := parseJID(it.Get("jid"))
			if it.Name() == "item" && j.local != "" && j.domain == c.domain && j.resource == "" && it.Get("node") == "" {
				c.goJoin(p, j.bare(), it.Get("name"))
			}
		}
	})
	c.send(E(nsClient, "iq", "type", "get", "id", id, "from", c.personJID(p, true), "to", c.domain).Add(E(nsDiscoIt, "query")))
}

// --- the bridge's feed, out to the component ---

// goJoin and goOpen run join and open in goroutines that survive a panic.
func (c *compConn) goJoin(p store.User, room, title string) {
	c.srv.goSafe("component "+c.domain+" join", func() { c.join(p, room, title) })
}

func (c *compConn) goOpen(d store.OpenRequest) {
	c.srv.goSafe("component "+c.domain+" open", func() { c.open(d) })
}

func (c *compConn) wake() {
	select {
	case c.sub.Wake <- struct{}{}:
	default:
	}
}

func (c *compConn) loop() {
	ping := time.NewTicker(4 * time.Minute)
	defer ping.Stop()
	c.pump()
	for {
		select {
		case <-c.ctx.Done():
			return
		case <-c.sub.Kill:
			c.end("not-authorized", "this gateway's secret changed, or it was paused or deleted")
			return
		case <-c.sub.Wake:
			t := time.NewTimer(10 * time.Millisecond)
			select {
			case <-t.C:
			case <-c.ctx.Done():
				t.Stop()
				return
			}
			c.pump()
		case <-ping.C:
			c.send(E(nsClient, "iq", "type", "get", "id", randID(9), "from", c.srv.cfg.Domain, "to", c.domain).Add(E(nsPing, "ping")))
		}
	}
}

var errWait = errors.New("waiting for a room")

func (c *compConn) pump() {
	s := c.srv
	for {
		evs, err := s.st.EventsAfter(c.ctx, c.b.UserID, c.cursor, 500)
		if err != nil {
			if c.ctx.Err() == nil {
				logf("component %s: events: %v", c.domain, err)
			}
			return
		}
		ob := &outBatch{c: c, portals: map[string]*portalRef{}, people: map[string]*store.User{}}
		done := c.cursor
		for _, ev := range evs {
			if err := ob.relay(ev); errors.Is(err, errWait) {
				// A room is being joined: try again shortly.
				time.AfterFunc(2*time.Second, c.wake)
				break
			}
			done = ev.Seq
		}
		if done > c.cursor {
			c.cursor = done
			if err := s.st.SetComponentCursor(c.ctx, c.b.ID, done); err != nil && c.ctx.Err() == nil {
				logf("component %s: cursor: %v", c.domain, err)
			}
		}
		if len(evs) < 500 || done != evs[len(evs)-1].Seq {
			return
		}
	}
}

type portalRef struct {
	ok     bool
	group  bool
	owner  string // person id
	target string // the contact's or the room's bare JID
}

type outBatch struct {
	c       *compConn
	portals map[string]*portalRef
	people  map[string]*store.User
	ok      map[string]bool // conv -> its owner's relay may go out now
}

// allowed: the portal's owner still allows the bridge with open reach, and
// the conversation still has a local owner (§6.11), checked once a batch.
func (ob *outBatch) allowed(owner store.User, convID string) bool {
	if v, ok := ob.ok[convID]; ok {
		return v
	}
	v := ob.c.mayReach(owner)
	if v {
		ok, err := ob.c.srv.st.ExternalRelayAllowed(ob.c.ctx, ob.c.srv.st.Pool, convID)
		v = err == nil && ok
	}
	if ob.ok == nil {
		ob.ok = map[string]bool{}
	}
	ob.ok[convID] = v
	return v
}

func byOwnerAddr(s *Server, owner *store.User, addr string) bool {
	return s.localpartOfAddr(addr) == owner.Addr
}

// forget ends what the gateway knows of person p: they go offline for it,
// and the server leaves the rooms it joined for them.
func (c *compConn) forget(p store.User) {
	c.send(E(nsClient, "presence", "type", "unavailable", "from", c.personJID(p, false), "to", c.domain))
	c.mu.Lock()
	var leave []*compRoom
	for k, r := range c.rooms {
		if r.owner.ID == p.ID {
			if r.state == roomJoined || r.state == roomJoining {
				leave = append(leave, r)
			}
			delete(c.rooms, k)
		}
	}
	c.mu.Unlock()
	for _, r := range leave {
		nick := r.nick
		if nick == "" {
			nick = p.DisplayName
		}
		c.send(E(nsClient, "presence", "type", "unavailable", "from", c.personJID(p, true), "to", r.room+"/"+nick))
	}
}

func (ob *outBatch) portal(convID string) *portalRef {
	if p, ok := ob.portals[convID]; ok {
		return p
	}
	p := &portalRef{}
	ob.portals[convID] = p
	bid, rid, _, err := ob.c.srv.st.PortalOf(ob.c.ctx, convID)
	if err != nil || bid != ob.c.b.ID {
		return p
	}
	parts := strings.SplitN(rid, "|", 3)
	if len(parts) != 3 || (parts[0] != "chat" && parts[0] != "muc") {
		return p
	}
	p.ok, p.group, p.owner, p.target = true, parts[0] == "muc", parts[1], parts[2]
	return p
}

func (ob *outBatch) person(id string) *store.User {
	if u, ok := ob.people[id]; ok {
		return u
	}
	var out *store.User
	if u, kind, err := ob.c.srv.st.LocalUserByID(ob.c.ctx, id); err == nil && kind == "person" {
		out = &u
	}
	ob.people[id] = out
	return out
}

// open answers bridge.open: the direct portal between the owner and the
// gateway's contact named by the target (a JID localpart).
func (c *compConn) open(d store.OpenRequest) {
	s := c.srv
	ans := store.OpenAnswer{}
	owners, _ := s.st.Owners(c.ctx, c.b.ID)
	local := escapeLocal(strings.ToLower(strings.TrimSpace(d.Target)))
	switch {
	case len(owners) == 0 || !c.mayReach(owners[0]):
		ans.Err = herr.New(herr.BridgeNotAllowed, "The "+c.b.Name+" gateway can't work for you now.")
	case local == "" || len(local) > 1023:
		ans.Err = herr.New(herr.BridgeNotFound, "That isn't an address on "+c.b.Name+".")
	default:
		brief, err := s.compDirect(c.ctx, c.b, c.domain, owners[0], jid{local: local, domain: c.domain}, "", false)
		switch {
		case err != nil:
			if e := herr.As(err); e != nil && e.Code == store.CodeReachDenied {
				ans.Err = e
			} else {
				ans.Err = herr.New(herr.BridgeUnreachable, "The "+c.b.Name+" gateway couldn't open that chat.")
			}
		case brief == nil:
			ans.Err = herr.New(herr.BridgeNotAllowed, "You declined this chat before.")
		default:
			ans.Conv = brief.ID
		}
	}
	s.st.AnswerOpen(d.ID, c.b.ID, ans)
}

// relay sends one event of the bridge's feed to the gateway, when a
// household member did it in one of the bridge's portals: their messages,
// edits, deletes, reactions and read markers. What the bridge's own users
// did came from the gateway and goes nowhere.
func (ob *outBatch) relay(ev store.Event) error {
	c := ob.c
	s := c.srv
	if ev.Conv == nil {
		switch ev.Type {
		case "bridge.open":
			// The owner opened a chat with <net>/<localpart> (spec §10.5):
			// a direct portal with that JID on the gateway.
			var d store.OpenRequest
			if json.Unmarshal(ev.Data, &d) != nil || time.Now().After(d.ExpiresAt) {
				return nil
			}
			c.goOpen(d)
		case "bridge.request":
			// The person accepted a held portal: join its room now.
			var d struct {
				Conv     string `json:"conv"`
				Accepted bool   `json:"accepted"`
			}
			if json.Unmarshal(ev.Data, &d) == nil && d.Accepted {
				if pr := ob.portal(d.Conv); pr.ok && pr.group {
					if owner := ob.person(pr.owner); owner != nil {
						r := c.room(*owner, pr.target, true)
						c.mu.Lock()
						r.state, r.tries = roomNone, 0
						c.mu.Unlock()
						c.goJoin(*owner, pr.target, "")
					}
				}
			}
		}
		return nil
	}
	pr := ob.portal(*ev.Conv)
	if !pr.ok {
		return nil
	}
	owner := ob.person(pr.owner)
	if owner == nil {
		return nil
	}
	if !ob.allowed(*owner, *ev.Conv) {
		// The person took the grant back, or their reach no longer covers
		// the network, or the portal has no local owner (§6.11): nothing of
		// theirs goes out. Their new messages fail visibly.
		if ev.Type == "msg.new" {
			var m store.Message
			if json.Unmarshal(ev.Data, &m) == nil && !m.Deleted && m.From.Device != c.b.DeviceID && byOwnerAddr(s, owner, m.From.Addr) {
				reason := "not sent: " + owner.DisplayName + " no longer lets " + c.b.Name + " act for them"
				if conv, seq, err := s.st.MessageStatus(c.ctx, c.b, m.ID, "failed", &reason, ""); err == nil && seq > 0 {
					s.wake(c.ctx, conv)
				}
			}
		}
		return nil
	}
	var r *compRoom
	ready := func() error {
		if !pr.group {
			return nil
		}
		r = c.room(*owner, pr.target, true)
		c.mu.Lock()
		state := r.state
		c.mu.Unlock()
		switch state {
		case roomJoined:
			return nil
		case roomFailed:
			return errors.New(c.b.Name + " didn't let " + owner.DisplayName + " into this group")
		}
		c.goJoin(*owner, pr.target, "") // joins once; retries a stale attempt
		return errWait
	}
	typ, from := "chat", c.personJID(*owner, false)
	if pr.group {
		typ, from = "groupchat", c.personJID(*owner, true)
	}
	start := func() *Element {
		return E(nsClient, "message", "type", typ, "id", randID(9), "from", from, "to", pr.target)
	}
	byOwner := func(addr string) bool { return s.localpartOfAddr(addr) == owner.Addr }
	switch ev.Type {
	case "msg.new":
		var m store.Message
		if json.Unmarshal(ev.Data, &m) != nil || m.Deleted {
			return nil
		}
		if m.From.Device == c.b.DeviceID {
			return nil // it came from the gateway
		}
		if !byOwner(m.From.Addr) {
			if store.NetOf(s.localpartOfAddr(m.From.Addr)) != c.b.Net {
				reason := "only " + owner.DisplayName + "'s own messages reach " + c.b.Name + ": the account is theirs"
				s.st.MessageStatus(c.ctx, c.b, m.ID, "failed", &reason, "")
				s.wake(c.ctx, *ev.Conv)
			}
			return nil
		}
		if err := ready(); err != nil {
			if errors.Is(err, errWait) {
				return err
			}
			reason := err.Error()
			s.st.MessageStatus(c.ctx, c.b, m.ID, "failed", &reason, "")
			s.wake(c.ctx, *ev.Conv)
			return nil
		}
		c.send(ob.message(&m, typ, from, pr.target))
	case "msg.edited":
		var m store.Message
		if json.Unmarshal(ev.Data, &m) != nil || m.Deleted || m.Body == nil || c.takeEcho("edit|"+m.ID) ||
			!byOwner(m.From.Addr) || !c.carries(store.FeatEdit) || ready() != nil {
			return nil
		}
		el := start().Add(E(nsClient, "body").T(m.Body.Text), E(nsCorrect, "replace", "id", s.st.MessageRemoteRef(c.ctx, c.b, m.ID)))
		c.send(el)
	case "msg.deleted":
		var m store.Message
		if json.Unmarshal(ev.Data, &m) != nil || c.takeEcho("del|"+m.ID) || !byOwner(m.From.Addr) || !c.carries(store.FeatDelete) || ready() != nil {
			return nil
		}
		ref := s.st.MessageRemoteRef(c.ctx, c.b, m.ID)
		c.send(start().Add(E(nsRetract, "retract", "id", ref), E(nsFallback, "fallback", "for", nsRetract),
			E(nsClient, "body").T("This message was deleted."), E("urn:xmpp:hints", "store")))
	case "reaction.added", "reaction.removed":
		var d struct{ Message, Addr string }
		if json.Unmarshal(ev.Data, &d) != nil || c.takeEcho("react|"+d.Message) || !byOwner(d.Addr) || !c.carries(store.FeatReactions) || ready() != nil {
			return nil
		}
		m, err := s.st.Message(c.ctx, c.b.UserID, d.Message)
		if err != nil || m.Deleted {
			return nil
		}
		re := E(nsReact, "reactions", "id", s.st.MessageRemoteRef(c.ctx, c.b, m.ID))
		for k, who := range m.Reactions {
			for _, a := range who {
				if byOwner(a) {
					re.Add(E(nsReact, "reaction").T(k))
				}
			}
		}
		c.send(start().Add(re, E("urn:xmpp:hints", "store")))
	case "read.updated":
		var d struct {
			Addr string `json:"addr"`
			N    int64  `json:"n"`
		}
		if json.Unmarshal(ev.Data, &d) != nil || c.takeEcho("read|"+*ev.Conv) || !byOwner(d.Addr) || !c.carries(store.FeatRead) || ready() != nil {
			return nil
		}
		id, err := s.st.LastBridgedMessage(c.ctx, c.b, *ev.Conv, d.N)
		if err != nil || id == "" {
			return nil
		}
		c.send(start().Add(E(nsMarkers, "displayed", "id", s.st.MessageRemoteRef(c.ctx, c.b, id))))
	}
	return nil
}

// message renders a household member's message for the gateway.
func (ob *outBatch) message(m *store.Message, typ, from, to string) *Element {
	c := ob.c
	s := c.srv
	el := E(nsClient, "message", "type", typ, "id", m.ID, "from", from, "to", to)
	text := ""
	if m.Body != nil {
		text = m.Body.Text
	} else if m.Fallback != nil {
		text = *m.Fallback
	}
	var urls []string
	if c.carries(store.FeatFiles) {
		for _, f := range m.Files {
			if u := s.fileLink(c.ctx, f); u != "" {
				urls = append(urls, u)
			}
		}
	}
	if len(urls) > 0 {
		if text == "" {
			text = strings.Join(urls, "\n")
		} else {
			text += "\n" + strings.Join(urls, "\n")
		}
	}
	if text == "" {
		text = "(message)"
	}
	el.Add(E(nsClient, "body").T(text))
	if len(urls) > 0 {
		el.Add(E(nsOOB, "x").Add(E(nsOOB, "url").T(urls[0])))
	}
	if m.ReplyTo != nil && c.carries(store.FeatReplies) {
		el.Add(E(nsReply, "reply", "id", s.st.MessageRemoteRef(c.ctx, c.b, *m.ReplyTo)))
	}
	el.Add(E(nsSID, "origin-id", "id", m.ID), E(nsMarkers, "markable"), E(nsReceipts, "request"))
	return el
}

// --- routing from people's XMPP apps to a component ---

// componentRoute handles a stanza a local session sends to a component's
// domain (true), or leaves it to the usual routing (false).
func (s *Server) componentRoute(ss *session, el *Element) bool {
	to := parseJID(el.Get("to"))
	if ss.remote || !s.maybeComponent(to.domain) {
		return false
	}
	b, err := s.st.ComponentBridge(ss.ctx, to.domain)
	if err != nil || b == nil {
		return false
	}
	name, typ := el.Name(), el.Get("type")
	fail := func(errType, cond, text string) {
		switch name {
		case "iq":
			ss.iqErr(el, errType, cond, text)
		case "message":
			ss.msgErr(el, errType, cond, text)
		case "presence":
			ss.send(E(nsClient, "presence", "type", "error", "from", el.Get("to"), "to", ss.full).Add(stanzaError(errType, cond, text)))
		}
	}
	if typ == "error" || typ == "result" {
		if c := s.liveComponent(to.domain); c != nil {
			c.send(el)
		}
		return true
	}
	disco := name == "iq" && typ == "get" && len(el.Children) > 0 &&
		(el.Children[0].NS() == nsDiscoI || el.Children[0].NS() == nsDiscoIt)
	if !disco {
		switch ok, err := s.st.IsOwner(ss.user.ID, b.ID), error(nil); {
		case b.Disabled:
			fail("cancel", "service-unavailable", b.Name+" is paused")
			return true
		case !s.reachOpen(ss.ctx, ss.user.ID):
			fail("cancel", "not-allowed", reachClosedText)
			return true
		case err != nil || !ok:
			fail("auth", "forbidden", "Allow "+b.Name+" first: Networks in the HCP app. It lets the gateway act for you.")
			return true
		}
	}
	c := s.liveComponent(to.domain)
	switch name {
	case "message":
		if typ == "groupchat" {
			fail("modify", "not-acceptable", "This group is an HCP group here: write in it from your bookmarks (groups."+s.cfg.Domain+").")
			return true
		}
		if to.local != "" && hasContent(el) && (c == nil || c.room(ss.user, to.bare(), false) == nil) {
			// A chat with a contact: stored in the direct portal, then
			// relayed from the feed like any household message.
			if encrypted(el) {
				fail("modify", "not-acceptable", "This server does not accept end-to-end encrypted messages.")
				return true
			}
			brief, err := s.compDirect(ss.ctx, b, to.domain, ss.user, jid{local: to.local, domain: to.domain}, "", false)
			if err != nil || brief == nil {
				if e := herr.As(err); e != nil {
					fail("cancel", "not-allowed", e.Message)
				} else {
					fail("wait", "internal-server-error", "")
				}
				return true
			}
			ss.messageTo(el, brief)
			return true
		}
	case "presence":
		if to.local != "" && to.resource != "" && typ == "" && el.Child(nsMUC, "x") != nil {
			// Joining a gateway room from an XMPP app: the server joins it
			// for the person, and the group appears as an HCP group.
			if c == nil {
				fail("wait", "remote-server-timeout", b.Name+" isn't connected")
				return true
			}
			c.goJoin(ss.user, to.bare(), "")
			fail("modify", "not-acceptable", "This group is mirrored as an HCP group: an invitation to it follows.")
			return true
		}
	}
	if c == nil {
		fail("wait", "remote-server-timeout", b.Name+" isn't connected")
		return true
	}
	if name == "iq" {
		c.noteAsked(ss.full, el.Get("id")) // only its answer comes back to this app
	}
	c.send(el) // the gateway's own commands, registration, disco, chat states
	return true
}

// presenceToComponents sends a person's presence to the gateways they
// allowed (a gateway may show it on the network).
func (s *Server) presenceToComponents(ss *session, p *Element) {
	if ss.remote {
		return
	}
	s.compMu.Lock()
	list := make([]*compConn, 0, len(s.comps))
	for _, c := range s.comps {
		list = append(list, c)
	}
	s.compMu.Unlock()
	for _, c := range list {
		if s.st.IsOwner(ss.user.ID, c.b.ID) && s.reachOpen(ss.ctx, ss.user.ID) {
			c.send(copyPresence(p, ss.full, c.domain))
		}
	}
}

// compJID is the JID a component's bridged user has on the gateway's
// domain (spec §14.13): their messages show from it, as the gateway's do.
func (s *Server) compJID(lp string) (string, bool) {
	if v, ok := s.compJIDs.Load(lp); ok {
		j := v.(string)
		return j, j != ""
	}
	var onComponent bool
	net := store.NetOf(lp)
	for _, b := range s.st.ActiveBridges() {
		if b.Component != nil && net != "" && b.Net == net {
			onComponent = true
			break
		}
	}
	if !onComponent {
		// Not a bridged person of a gateway's network (for now: a gateway
		// set up later clears the cache by mapping its users).
		return "", false
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	j, ok := s.st.ComponentJID(ctx, lp)
	if !ok {
		j = ""
	}
	s.compJIDs.Store(lp, j)
	return j, ok
}
