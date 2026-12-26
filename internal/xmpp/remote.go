// SPDX-License-Identifier: AGPL-3.0-or-later

package xmpp

import (
	"context"
	"errors"
	"strings"
	"time"

	"homewren/internal/herr"
	"homewren/internal/ids"
	"homewren/internal/store"
)

// Remote XMPP contacts. A person on another XMPP server is a remote user
// (store.UpsertRemoteUser, network "xmpp", trust "open"), so they can be a
// member of direct conversations and groups like anyone. Each has a remote
// session here: it follows their events like a device and sends them to
// their server, and it applies what their server sends through the same
// code as a local session. A conversation with such a member is one that
// reaches another network; the federation layer marks it so.

// startRemotes resumes delivery to every remote XMPP contact with a conversation here.
func (s *Server) startRemotes(ctx context.Context) error {
	users, err := s.st.XMPPRemoteContacts(ctx)
	if err != nil {
		return err
	}
	for _, u := range users {
		if _, err := s.startRemote(ctx, u); err != nil {
			return err
		}
	}
	return nil
}

// watchRemotes picks up remote XMPP contacts added to conversations by
// other paths (an HFCP app adding someone@their.server) and starts
// delivering to them.
func (s *Server) watchRemotes(ctx context.Context) {
	t := time.NewTicker(10 * time.Second)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			if err := s.startRemotes(ctx); err != nil && ctx.Err() == nil {
				logf("remote contacts: %v", err)
			}
		}
	}
}

// EnsureContact makes sure a person on another XMPP server (a bare JID) has
// a local row (key xmpp:<jid>, spec §3.2) and that their events go to their
// server. The HFCP API calls it for xmpp: addresses, and for plain ones at
// domains that run no HFCP server.
func (s *Server) EnsureContact(ctx context.Context, addr string) (store.User, error) {
	if !s.cfg.S2S {
		return store.User{}, herr.BadRequestf("this server doesn't federate over XMPP: " + addr)
	}
	r, err := s.remote(ctx, store.StripScheme(addr))
	if err != nil {
		return store.User{}, herr.BadRequestf(err.Error())
	}
	return r.user, nil
}

// Probe checks that an XMPP server answers for a domain (for the HFCP API's
// lookup): not refused, not a paired HFCP server, and reachable.
func (s *Server) Probe(ctx context.Context, domain string) error {
	if !s.cfg.S2S {
		return errors.New("this server doesn't federate over XMPP")
	}
	if s.ours(domain) {
		return errors.New("that is this server")
	}
	if err := s.checkPeer(domain); err != nil {
		return err
	}
	if p, ok, err := s.st.FedPeer(ctx, domain); err != nil {
		return err
	} else if ok && p.Trust == store.TrustPaired {
		return errors.New(domain + " is a paired HFCP server")
	}
	return s.ensurePeer(ctx, domain)
}

var (
	errAddress  = errors.New("this address can't be used here: usernames are a-z, 0-9, dot, underscore and hyphen")
	errStranger = errors.New("not a member or contact here")
	errTooMany  = errors.New("too many contacts on that server")
)

// remoteAllowed applies the checks every remote contact must pass.
func (s *Server) remoteAllowed(ctx context.Context, j jid) error {
	if j.local == "" || !ids.ValidLocalpart(j.local) || s.ours(j.domain) {
		return errAddress
	}
	if err := s.checkPeer(j.domain); err != nil {
		return err
	}
	// A paired HFCP server's domain speaks only through its pinned key: an
	// XMPP stream that authenticates as that domain (WebPKI or dialback) is
	// weaker, so it can't speak for anyone there, not even an address
	// nobody here has seen yet.
	if p, ok, err := s.st.FedPeer(ctx, j.domain); err != nil {
		return err
	} else if ok && p.Trust == store.TrustPaired {
		return errors.New(j.domain + " is a paired HFCP server: its people are reached over HFCP federation only")
	}
	return nil
}

// known returns the remote session of a contact this server already has a
// row for (a member of a conversation here, or someone a person here wrote
// to or accepted), and errStranger for anyone else. Stanzas to the groups
// service and to the bare domain use it, so a stranger's server can't make
// this one create users, devices and session goroutines (finding 5).
func (s *Server) known(ctx context.Context, bare string) (*session, error) {
	bare = strings.ToLower(bare)
	s.s2sMu.Lock()
	r := s.remotes[bare]
	s.s2sMu.Unlock()
	if r != nil {
		return r, nil
	}
	j := parseJID(bare)
	if err := s.remoteAllowed(ctx, j); err != nil {
		return nil, err
	}
	u, ok, err := s.st.RemoteUser(ctx, "xmpp:"+bare)
	if err != nil {
		return nil, err
	}
	if !ok {
		return nil, errStranger
	}
	return s.startRemote(ctx, u)
}

// remotesAt counts the remote contacts followed at an XMPP domain.
func (s *Server) remotesAt(domain string) int {
	s.s2sMu.Lock()
	defer s.s2sMu.Unlock()
	n := 0
	for _, r := range s.remotes {
		if parseJID(r.bare).domain == domain {
			n++
		}
	}
	return n
}

// remote returns the remote session of a contact's bare JID, creating the
// remote user on first contact.
func (s *Server) remote(ctx context.Context, bare string) (*session, error) {
	bare = strings.ToLower(bare)
	s.s2sMu.Lock()
	r := s.remotes[bare]
	s.s2sMu.Unlock()
	if r != nil {
		return r, nil
	}
	j := parseJID(bare)
	if err := s.remoteAllowed(ctx, j); err != nil {
		return nil, err
	}
	// Each new contact is a user, a device and a goroutine: cap them per
	// server, so one hostile domain can't fill this one (finding 5).
	if s.remotesAt(j.domain) >= s.cfg.S2SMaxPerDomain {
		u, ok, err := s.st.RemoteUser(ctx, "xmpp:"+bare)
		if err != nil {
			return nil, err
		}
		if !ok {
			logf("new contact %s refused: %d contacts at %s already (cap %d)", bare, s.remotesAt(j.domain), j.domain, s.cfg.S2SMaxPerDomain)
			return nil, errTooMany
		}
		return s.startRemote(ctx, u) // known already: not a new one
	}
	// Elsewhere the same address can also be someone on an HFCP server: that
	// is a separate person record (spec §3.2), so XMPP never touches it.
	u, err := s.st.UpsertRemoteUser(ctx, store.RemoteUser{Addr: bare, Network: store.NetworkXMPP, Trust: store.TrustOpen})
	if err != nil {
		return nil, err
	}
	return s.startRemote(ctx, u)
}

func (s *Server) startRemote(ctx context.Context, u store.User) (*session, error) {
	s.s2sMu.Lock()
	defer s.s2sMu.Unlock()
	// The row's key is xmpp:<bare JID> (spec §3.2); the session speaks JIDs,
	// as localpartOfAddr renders every address.
	bare := store.StripScheme(u.Addr)
	u.Addr = bare
	if r := s.remotes[bare]; r != nil {
		return r, nil
	}
	dev, err := s.st.FedDevice(ctx, u.ID)
	if err != nil {
		return nil, err
	}
	ss := &session{srv: s, user: u, device: dev, bare: bare, full: bare, rooms: map[string]string{},
		roomTo: map[string]string{}, remote: true, born: time.Now()}
	ss.ctx, ss.cancel = context.WithCancel(context.Background())
	ss.sink = func(el *Element) {
		if j := parseJID(el.Get("from")); j.domain == s.cfg.MUCDomain {
			ss.mu.Lock()
			if full := ss.roomTo[j.local]; full != "" {
				el.Set("to", full)
			}
			ss.mu.Unlock()
		}
		s.sendRemote(el)
	}
	ss.sub = s.hub.Subscribe(u.ID, dev, true)
	seq, ok, err := s.st.XMPPRemoteCursor(ctx, u.ID)
	if err != nil {
		return nil, err
	}
	if !ok {
		if seq, err = s.st.XMPPRemoteStart(ctx, u.ID); err != nil {
			return nil, err
		}
	}
	ss.cursor = seq
	s.remotes[bare] = ss
	go ss.runSafe()
	return ss, nil
}

// dropRemote stops following a remote contact's events (their device was
// revoked); the next stanza from them starts again.
func (s *Server) dropRemote(ss *session) {
	s.s2sMu.Lock()
	if s.remotes[ss.bare] == ss {
		delete(s.remotes, ss.bare)
	}
	s.s2sMu.Unlock()
	s.hub.Unsubscribe(ss.sub)
	ss.dropCalls()
	ss.cancel()
}

// fromRemote handles a stanza another server sent us.
func (s *Server) fromRemote(ctx context.Context, el *Element) {
	from, to := parseJID(el.Get("from")), parseJID(el.Get("to"))
	if from.domain == "" || s.checkPeer(from.domain) != nil {
		return
	}
	name, typ := el.Name(), el.Get("type")
	bounce := func(errType, cond, text string) {
		if typ == "error" || typ == "result" {
			return
		}
		e := E(nsClient, name, "type", "error", "id", el.Get("id"), "from", el.Get("to"), "to", el.Get("from"))
		s.sendRemote(e.Add(stanzaError(errType, cond, text)))
	}
	switch {
	case to.domain == s.cfg.MUCDomain:
		// Only people who are already members or contacts here (finding 5).
		r, err := s.known(ctx, from.bare())
		if errors.Is(err, errStranger) {
			if name == "iq" && typ == "get" && len(el.Children) > 0 && el.Children[0].NS() == nsPing {
				s.sendRemote(E(nsClient, "iq", "type", "result", "id", el.Get("id"), "from", el.Get("to"), "to", el.Get("from")))
				return
			}
			bounce("auth", "registration-required", "only members of a group can use it")
			return
		}
		if err != nil {
			bounce("cancel", "not-allowed", err.Error())
			return
		}
		switch name {
		case "presence":
			if to.local != "" && typ == "" {
				r.mu.Lock()
				r.roomTo[to.local] = el.Get("from")
				r.mu.Unlock()
			}
			r.handlePresence(el)
			r.mu.Lock()
			if _, in := r.rooms[to.local]; !in { // refused, or it left
				delete(r.roomTo, to.local)
			}
			r.mu.Unlock()
		case "message":
			r.handleMessage(el)
		case "iq":
			r.handleIQ(el)
		}
	case to.domain == s.cfg.Domain && to.local == "":
		if name == "iq" && (typ == "get" || typ == "set") && len(el.Children) > 0 {
			q := el.Children[0]
			switch q.NS() + " " + q.Name() {
			case nsPing + " ping", nsDiscoI + " query", nsDiscoIt + " query", nsVersion + " query":
				if r, err := s.known(ctx, from.bare()); err == nil {
					r.handleIQ(el)
					return
				}
				if q.NS() == nsPing {
					s.sendRemote(E(nsClient, "iq", "type", "result", "id", el.Get("id"), "from", s.cfg.Domain, "to", el.Get("from")))
					return
				}
			}
			bounce("cancel", "service-unavailable", "")
		}
	case to.domain == s.cfg.Domain:
		// Reach and contact rules (spec §6.10, §14.10). Someone the person
		// doesn't let in, someone they blocked, and an account that doesn't
		// exist all look the same (RFC 6121 §8.5.2.1): messages and iq get
		// <service-unavailable/>, presence is dropped.
		gone := func() {
			if name != "presence" {
				bounce("cancel", "service-unavailable", "")
			}
		}
		lu, err := s.st.UserByLocalpart(ctx, to.user())
		if err != nil || s.blocked(ctx, lu.ID, from) {
			gone()
			return
		}
		d, err := s.st.DecideXMPP(ctx, lu.ID, from.bare(), from.domain)
		if err != nil {
			d = store.Refuse
		}
		// What the person's own XMPP app started (a room elsewhere, a
		// query) is answered like any reply.
		talked := d != store.Allow && s.talked.has(lu.ID, from.bare()) && s.farOK(ctx, lu.ID, from)
		if d == store.Refuse && !talked {
			gone()
			return
		}
		m := el.ChildNS(nsJMI)
		jingle := name == "iq" && typ == "set" && el.Child(nsJingle, "jingle") != nil
		if s.Calls != nil && personAddr(lu.Addr) && !s.inFarRoom(lu.ID, from.bare()) &&
			(name == "message" && m != nil || jingle || to.resource == presenceRes && (name == "iq" || name == "message" && typ == "error")) {
			// Everything about calls ends here, never at one of the person's
			// apps: the two would talk directly, and tell each other where they are.
			if d != store.Allow || to.resource != "" && to.resource != presenceRes {
				gone()
				return
			}
			s.callFromRemote(ctx, el, m, lu, from, to, gone)
			return
		}
		switch {
		case name == "message" && typ != "groupchat" && typ != "error" && el.Child(nsMUCUser, "x") == nil &&
			(hasContent(el) || el.ChildNS(nsChatSt) != nil):
			if d == store.Refuse {
				gone()
				return
			}
			if d == store.Request && !hasContent(el) {
				return // a stranger's chat states: nothing to hold
			}
			r, err := s.remote(ctx, from.bare())
			if err != nil {
				bounce("cancel", "not-allowed", err.Error())
				return
			}
			if encrypted(el) {
				r.msgErr(el, "modify", "not-acceptable", "This server does not accept end-to-end encrypted messages (OMEMO or OpenPGP). Turn encryption off for this chat to send.")
				return
			}
			var c *store.Conversation
			var created bool
			if d == store.Request {
				c, created, err = s.st.CreateHeldDirect(ctx, lu, "xmpp:"+r.user.Addr, store.HoldRequest, r.user.ID)
			} else {
				c, created, _, err = s.st.CreateConversation(ctx, lu, "direct", []string{"xmpp:" + r.user.Addr}, nil)
			}
			if err != nil {
				r.storeErr(el, err)
				return
			}
			// A held conversation: stored, up to a cap, and nothing goes
			// back. A declined one: dropped. Either way the sender sees what
			// a delivered, unread message looks like.
			switch hold, _, err := s.st.HeldState(ctx, c.ID, lu.ID); {
			case err != nil:
				r.storeErr(el, err)
				return
			case hold == store.HoldDeclined || hold == store.HoldRefused:
				return
			case hold == store.HoldRequest:
				if !hasContent(el) {
					return
				}
				if n, err := s.st.HeldCount(ctx, c.ID, lu.ID); err != nil || n >= store.MaxHeldMessages {
					return
				}
			}
			if created {
				s.wake(ctx, c.ID)
			}
			brief, err := s.st.ConvBrief(ctx, c.ID)
			if err != nil {
				r.storeErr(el, err)
				return
			}
			r.messageTo(el, brief)
			if created && d == store.Request {
				s.hub.Wake(lu.ID) // request.new
			}
		case name == "presence" && typ == "subscribe":
			if d == store.Allow {
				s.sendRemote(E(nsClient, "presence", "type", "subscribed", "from", to.bare(), "to", from.bare()))
				s.tellAgain(ctx, lu, from.bare())
			}
		case name == "presence" && typ == "probe":
			if d != store.Allow {
				return
			}
			// The combined presence, or nothing for someone who may not know it.
			s.tellAgain(ctx, lu, from.bare())
		case d != store.Allow && !talked:
			gone() // no vCard, ping or anything else for strangers
			return
		case name == "presence" && (typ == "subscribed" || typ == "unsubscribe" || typ == "unsubscribed"):
		case name == "iq" && to.resource == "":
			if typ == "get" || typ == "set" {
				if len(el.Children) > 0 && el.Children[0].NS() == nsPing {
					s.sendRemote(E(nsClient, "iq", "type", "result", "id", el.Get("id"), "from", el.Get("to"), "to", el.Get("from")))
					return
				}
				if len(el.Children) > 0 && el.Children[0].NS() == nsVCard && typ == "get" {
					s.sendRemote(E(nsClient, "iq", "type", "result", "id", el.Get("id"), "from", el.Get("to"), "to", el.Get("from")).Add(vcard(lu)))
					return
				}
				bounce("cancel", "service-unavailable", "")
			}
		case name == "iq" && (typ == "get" || typ == "set") && !s.visible(ctx, lu.ID, from.bare()) && !s.inFarRoom(lu.ID, from.bare()) && !s.appPush(lu.ID, el, from):
			// An app's answer would give away that the person is here
			// (RFC 6121 §8.5.3.2.3): the same as when they aren't.
			gone()
		default:
			// Presence from contacts, rooms on other servers, their messages
			// and iq traffic: straight to the session(s) addressed.
			delivered := false
			for _, ss := range s.sessionsOf(lu.ID) {
				if to.resource == "" || ss.full == el.Get("to") || ss.resource == to.resource {
					ss.send(el)
					delivered = true
				}
			}
			if !delivered && name == "iq" {
				bounce("cancel", "service-unavailable", "")
			}
		}
	default:
		bounce("cancel", "item-not-found", "")
	}
}

// toRemoteMessage handles a local session's message to another server:
// a chat to a contact's bare JID is a direct conversation (so HFCP apps see
// it too); everything else (rooms on other servers, private messages) is
// passed through.
func (ss *session) toRemoteMessage(el *Element, to jid) {
	s := ss.srv
	if err := s.checkPeer(to.domain); err != nil {
		ss.msgErr(el, "cancel", "not-allowed", err.Error())
		return
	}
	typ := el.Get("type")
	if s.blocked(ss.ctx, ss.user.ID, to) {
		e := E(nsClient, "message", "type", "error", "id", el.Get("id"), "from", el.Get("to"), "to", ss.replyTo(el)).
			Add(stanzaError("cancel", "not-acceptable", "you blocked "+to.bare()))
		e.Child("", "error").Add(E("urn:xmpp:blocking:errors", "blocked"))
		ss.send(e)
		return
	}
	direct := to.local != "" && to.resource == "" && typ != "groupchat" && el.Child(nsMUCUser, "x") == nil && el.Child(nsConfInv, "x") == nil
	// Someone known on an HFCP server: the conversation federates over HFCP
	// (an XMPP app can't choose; the HFCP person wins, spec §14.10).
	if direct {
		n, err := s.st.RemoteNetwork(ss.ctx, to.bare())
		if err != nil {
			ss.storeErr(el, err)
			return
		}
		if n == store.NetworkHFCP {
			if hasContent(el) {
				ss.toConversation(el, to.bare())
			}
			return
		}
	}
	if !s.cfg.S2S {
		if hasContent(el) {
			ss.msgErr(el, "cancel", "remote-server-not-found", "this server does not federate over XMPP")
		}
		return
	}
	// Server-to-server XMPP needs open reach (spec §6.10).
	if !s.reachOpen(ss.ctx, ss.user.ID) {
		ss.msgErr(el, "cancel", "not-allowed", reachClosedText)
		return
	}
	key := "xmpp:" + to.bare()
	if direct { // a child: only people approved, before their server hears anything
		if err := s.st.ChildMayContact(ss.ctx, ss.user.ID, key); err != nil {
			ss.storeErr(el, err)
			return
		}
	} else if !s.farOK(ss.ctx, ss.user.ID, to) {
		ss.msgErr(el, "cancel", "not-allowed", reachClosedText)
		return
	}
	if el.ChildNS(nsJMI) != nil && !s.st.CallsOpen(ss.ctx, ss.user.ID) { // a call past this server (spec §6.13)
		ss.msgErr(el, "cancel", "not-allowed", callsClosedText)
		return
	}
	ss.noteRemote(to)
	if !direct {
		s.sendRemote(el)
		return
	}
	n, err := s.st.RemoteNetwork(ss.ctx, key)
	if err != nil {
		ss.storeErr(el, err)
		return
	}
	if !hasContent(el) && el.ChildNS(nsChatSt) == nil {
		if s.farOK(ss.ctx, ss.user.ID, to) {
			s.sendRemote(el)
		}
		return
	}
	if n == "" {
		// First contact: make sure their server answers before opening a
		// conversation, so a mistyped address fails at once.
		ctx, cancel := context.WithTimeout(ss.ctx, 30*time.Second)
		err := s.ensurePeer(ctx, to.domain)
		cancel()
		if err != nil {
			ss.msgErr(el, "cancel", "remote-server-not-found", to.domain+" can't be reached: "+err.Error())
			return
		}
	}
	if _, err := s.remote(ss.ctx, to.bare()); err != nil {
		ss.msgErr(el, "cancel", "not-allowed", err.Error())
		return
	}
	ss.toConversation(el, key)
}

// toConversation stores a local session's chat to someone elsewhere in their
// direct conversation, made on the first message.
func (ss *session) toConversation(el *Element, addr string) {
	s := ss.srv
	c, created, _, err := s.st.CreateConversation(ss.ctx, ss.user, "direct", []string{addr}, nil)
	if err != nil {
		if e := herr.As(err); e != nil {
			ss.msgErr(el, "cancel", "not-allowed", e.Message)
		} else {
			ss.storeErr(el, err)
		}
		return
	}
	if created {
		s.wake(ss.ctx, c.ID)
	}
	brief, err := s.st.ConvBrief(ss.ctx, c.ID)
	if err != nil {
		ss.storeErr(el, err)
		return
	}
	ss.messageTo(el, brief)
}
