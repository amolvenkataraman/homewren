// SPDX-License-Identifier: AGPL-3.0-or-later

package xmpp

import (
	"context"
	"encoding/json"
	"strings"

	"homewren/internal/hub"
	"homewren/internal/mirror"
	"homewren/internal/store"
)

// Presence among the server's people (spec §6.12, §14.3). An XMPP session
// that sent available presence is one of its person's devices: no <show> (or
// chat) is in use, away and xa are idle, dnd is do not disturb, and a client
// state indication of inactive is idle too. <presence type="unavailable"/>
// while connected hides the session. What other XMPP apps here see of a
// person is their combined presence from every device, HFCP apps included,
// from the resource "hfcp" (presenceRes). So is what contacts on other
// servers and gateways get, when they may know it (internal/mirror).

// presenceRes is the resource a person's combined presence comes from.
const presenceRes = "hfcp"

// local: a person's own session, not a remote contact's or a gateway's.
func (ss *session) local() bool { return !ss.remote && ss.comp == nil && ss.sink == nil }

func (ss *session) ident() hub.PresenceIdent {
	return hub.PresenceIdent{ID: ss.user.ID, Addr: ss.user.Addr}
}

// applyPresence updates this session's device in the person's presence from
// its latest <show>, its client state and whether it is available.
func (ss *session) applyPresence() {
	if !ss.local() {
		return
	}
	ss.mu.Lock()
	if ss.ended {
		ss.mu.Unlock()
		return
	}
	show, inactive, avail := ss.show, ss.inactive, ss.available
	ps := ss.pres
	if ps == nil && avail {
		ps = ss.srv.hub.Presence.Connect(ss.ident(), false)
		ss.pres = ps
	}
	ss.mu.Unlock()
	if ps == nil {
		return
	}
	ps.SetHidden(!avail)
	ps.SetDND(show == "dnd")
	ps.SetActive(!inactive && (show == "" || show == "chat"))
}

// presenceStanza is a person's combined presence for an XMPP app.
func (s *Server) presenceStanza(addr string, v hub.View, to string) *Element {
	p := E(nsClient, "presence", "from", s.userJID(addr)+"/"+presenceRes, "to", to)
	switch v.State {
	case hub.Offline:
		p.Set("type", "unavailable")
	case hub.Idle:
		p.Add(E(nsClient, "show").T("away"))
	case hub.DND:
		p.Add(E(nsClient, "show").T("dnd"))
	}
	return p
}

// appPresence is presenceStanza for one of the server's own apps. It says
// what calls are possible (XEP-0115): apps offer a call only to a contact
// whose capabilities they could look up. Contacts elsewhere who may see the
// presence get it too.
func (ss *session) appPresence(addr string, v hub.View, to string) *Element {
	return ss.srv.withCalls(ss.srv.presenceStanza(addr, v, to))
}

func (s *Server) withCalls(p *Element) *Element {
	if s.Calls != nil && p.Get("type") == "" && s.callable(parseJID(p.Get("from"))) {
		p.Add(E(nsCaps, "c", "hash", "sha-1", "node", capsNode, "ver", callCaps))
	}
	return p
}

// personAddr: presence of people only, not of bridges' own users.
func personAddr(addr string) bool { return addr != "" && !strings.ContainsAny(addr, "*@/") }

// presenceEvent turns a presence or presence.snapshot event into stanzas.
func (ss *session) presenceEvent(typ string, data json.RawMessage) {
	switch typ {
	case "presence":
		var d hub.Self
		if json.Unmarshal(data, &d) != nil {
			return
		}
		if d.Addr == ss.user.Addr {
			return
		}
		if personAddr(d.Addr) {
			ss.send(ss.appPresence(d.Addr, d.View, ss.full))
		}
	case "presence.snapshot":
		var snap hub.Snapshot
		if json.Unmarshal(data, &snap) != nil {
			return
		}
		for _, p := range snap.People {
			if personAddr(p.Addr) {
				ss.send(ss.appPresence(p.Addr, p.View, ss.full))
			}
		}
	}
}

// --- outside this server (spec §6.12, §14.3) ---

// UseMirror lets people's status go to contacts on other XMPP servers and to
// gateways, as far as m allows. Without it, none does.
func (s *Server) UseMirror(m *mirror.Mirror) {
	s.mirror.Store(m)
	if s.cfg.S2S {
		m.SetSender(store.ShareXMPP, s.sendStatuses)
	}
	m.SetBridgeHook(func(bridgeID, state string) {
		s.compMu.Lock()
		var c *compConn
		for _, x := range s.comps {
			if x.b.ID == bridgeID {
				c = x
			}
		}
		s.compMu.Unlock()
		if c != nil {
			c.ownerPresence(state)
		}
	})
}

// sendStatuses delivers combined presence to contacts at one domain.
func (s *Server) sendStatuses(ctx context.Context, domain string, sts []mirror.Status) error {
	if err := s.ensurePeer(ctx, domain); err != nil {
		return err
	}
	for _, st := range sts {
		s.sendRemote(s.withCalls(s.presenceStanza(st.As, hub.View{State: st.State}, st.To)))
	}
	return nil
}

// tellAgain sends a contact elsewhere the person's current presence, if they
// may know it: their server asked, or an app addressed them.
func (s *Server) tellAgain(ctx context.Context, u store.User, bare string) {
	if m := s.mirror.Load(); m != nil {
		m.Again(ctx, store.ShareXMPP, u.ID, u.Addr, bare)
	}
}

// visible reports whether a contact elsewhere may know the person is here.
func (s *Server) visible(ctx context.Context, userID, bare string) bool {
	m := s.mirror.Load()
	return m != nil && m.Visible(ctx, store.ShareXMPP, userID, bare)
}

// directed handles an app's own presence to an address on another server.
// Rooms there get it (joining one is the person's own doing), and so do
// subscription requests. A contact gets what the server says of the person,
// never this app's own word: it doesn't know about their other devices, or
// that they chose to be invisible.
func (ss *session) directed(el *Element, to jid) {
	s := ss.srv
	typ, bare := el.Get("type"), to.bare()
	ss.mu.Lock()
	room := ss.farRooms[bare]
	if el.Child(nsMUC, "x") != nil && typ == "" && to.resource != "" {
		if ss.farRooms == nil {
			ss.farRooms = map[string]bool{}
		}
		ss.farRooms[bare], room = true, true
	}
	if room && typ == "unavailable" {
		delete(ss.farRooms, bare)
	}
	ss.mu.Unlock()
	switch typ {
	case "", "unavailable":
		if !room {
			s.tellAgain(ss.ctx, ss.user, bare)
			return
		}
		if st, _ := s.hub.Presence.Status(ss.user.ID); st == hub.StatusInvisible {
			// In the room, but nothing about how they are.
			kept := el.Children[:0:0]
			for _, c := range el.Children {
				if n := c.Name(); n != "show" && n != "status" && n != "priority" {
					kept = append(kept, c)
				}
			}
			el.Children = kept
		}
	}
	ss.noteRemote(to)
	s.sendRemote(el)
}

// inFarRoom reports whether an app of the person's joined a room elsewhere.
func (s *Server) inFarRoom(userID, bare string) bool {
	for _, ss := range s.sessionsOf(userID) {
		ss.mu.Lock()
		in := ss.farRooms[bare]
		ss.mu.Unlock()
		if in {
			return true
		}
	}
	return false
}

// appPush: a push (XEP-0357) from a server this person's rules let in, to
// an account that is a push app server. Not while they are invisible.
func (s *Server) appPush(userID string, iq *Element, from jid) bool {
	st, _ := s.hub.Presence.Status(userID)
	return from.local == "" && iq.Get("type") == "set" && iq.Child(nsPubSub, "pubsub") != nil && st != hub.StatusInvisible
}

// ownerPresence tells a gateway its owner's combined presence, when it
// changed and only as far as its lock allows (offline otherwise).
func (c *compConn) ownerPresence(state string) {
	b := c.srv.st.BridgeByID(c.b.ID)
	if b == nil || b.Owner == nil {
		return
	}
	c.mu.Lock()
	same := c.told == state || (c.told == "" && state == hub.Offline)
	c.told = state
	c.mu.Unlock()
	if !same {
		c.send(c.srv.presenceStanza(c.srv.localpartOfAddr(*b.Owner), hub.View{State: state}, c.domain))
	}
}

// greet tells a gateway that just connected its owner's presence.
func (c *compConn) greet() {
	if m := c.srv.mirror.Load(); m != nil {
		if st, err := m.Owner(c.ctx, c.srv.st.BridgeByID(c.b.ID)); err == nil {
			c.ownerPresence(st)
		}
	}
}
