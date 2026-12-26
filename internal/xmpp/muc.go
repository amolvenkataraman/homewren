// SPDX-License-Identifier: AGPL-3.0-or-later

package xmpp

import (
	"strconv"

	"homewren/internal/ids"
	"homewren/internal/store"
)

// HFCP groups are multi-user chat rooms (XEP-0045) at <conversation id>@MUCDomain:
// members-only, non-anonymous and persistent. Every member is shown as an
// occupant, with their display name as nickname.

func (ss *session) occupantPresence(c *store.ConvBrief, m store.BriefMember, nick string) *Element {
	if nick == "" {
		nick = nickOf(c, m.Localpart)
	}
	aff, role := "member", "participant"
	if m.Role == "owner" {
		aff, role = "owner", "moderator"
	}
	return E(nsClient, "presence", "from", ss.srv.roomJID(c.ID)+"/"+nick, "to", ss.full).Add(
		E(nsMUCUser, "x").Add(E(nsMUCUser, "item", "affiliation", aff, "role", role, "jid", ss.srv.userJID(m.Localpart))))
}

func (ss *session) subject(c *store.ConvBrief) *Element {
	title := "Group"
	if c.Title != nil {
		title = *c.Title
	}
	return E(nsClient, "message", "type", "groupchat", "from", ss.srv.roomJID(c.ID), "to", ss.full, "id", randID(9)).Add(
		E(nsClient, "subject").T(title))
}

// invite is a direct invitation (XEP-0249), so clients join groups the user
// was added to without reconnecting.
func (ss *session) invite(c *store.ConvBrief, byAddr string) *Element {
	from := ss.srv.roomJID(c.ID)
	if byAddr != "" {
		from = ss.srv.userJID(ss.srv.localpartOfAddr(byAddr))
	}
	title := "Group"
	if c.Title != nil {
		title = *c.Title
	}
	return E(nsClient, "message", "from", from, "to", ss.full, "id", randID(9)).Add(
		E(nsConfInv, "x", "jid", ss.srv.roomJID(c.ID), "reason", "You are a member of "+title))
}

func (ss *session) presenceErr(el *Element, typ, cond, text string) {
	ss.send(E(nsClient, "presence", "type", "error", "from", el.Get("to"), "to", ss.replyTo(el)).Add(
		E(nsMUC, "x"), stanzaError(typ, cond, text)))
}

func (ss *session) roomPresence(el *Element, to jid, typ string) {
	convID := to.local
	if typ == "unavailable" {
		ss.mu.Lock()
		nick, ok := ss.rooms[convID]
		delete(ss.rooms, convID)
		ss.mu.Unlock()
		if ok {
			ss.send(E(nsClient, "presence", "type", "unavailable", "from", ss.srv.roomJID(convID)+"/"+nick, "to", ss.full).Add(
				E(nsMUCUser, "x").Add(E(nsMUCUser, "item", "affiliation", "member", "role", "none"), E(nsMUCUser, "status", "code", "110"))))
		}
		return
	}
	if typ != "" {
		return
	}
	if to.resource == "" {
		ss.presenceErr(el, "modify", "jid-malformed", "join with a nickname")
		return
	}
	if !ids.ValidConv(convID) {
		ss.presenceErr(el, "cancel", "item-not-found", "")
		return
	}
	c, err := ss.srv.st.ConvBrief(ss.ctx, convID)
	if err != nil || c.Type != "group" {
		ss.presenceErr(el, "cancel", "item-not-found", "")
		return
	}
	me, ok := c.Member(ss.user.ID)
	if !ok {
		ss.presenceErr(el, "auth", "registration-required", "only members of this group can join")
		return
	}
	nicks := roomNicks(c)
	myNick := nicks[me.Localpart]
	for _, m := range c.Members {
		if m.UserID != ss.user.ID {
			ss.send(ss.occupantPresence(c, m, nicks[m.Localpart]))
		}
	}
	self := ss.occupantPresence(c, me, myNick)
	x := self.Child(nsMUCUser, "x")
	x.Add(E(nsMUCUser, "status", "code", "100"), E(nsMUCUser, "status", "code", "170"))
	if to.resource != myNick {
		x.Add(E(nsMUCUser, "status", "code", "210"))
	}
	x.Add(E(nsMUCUser, "status", "code", "110"))
	ss.send(self)
	// History only when asked for (clients that do MAM ask for none).
	if h := el.Child(nsMUC, "x").Child(nsMUC, "history"); h != nil {
		if n, err := strconv.Atoi(h.Get("maxstanzas")); err == nil && n > 0 {
			if n > 50 {
				n = 50
			}
			msgs, _, err := ss.srv.st.Archive(ss.ctx, ss.user.ID, store.ArchiveQuery{Conv: c.ID, LastPage: true, Max: n})
			if err == nil {
				b := ss.newBatch()
				b.convs[c.ID] = c
				for _, m := range msgs {
					b.loadXIDs([]string{m.ID})
					st := b.messageStanza(m, c)
					st.Add(E(nsDelay, "delay", "from", ss.srv.roomJID(c.ID), "stamp", m.TS.Recv.Format("2006-01-02T15:04:05.000Z")))
					ss.send(st)
				}
			}
		}
	}
	ss.send(ss.subject(c))
	ss.mu.Lock()
	ss.rooms[c.ID] = myNick
	ss.mu.Unlock()
}

// roomIQ answers iqs to the groups service and its rooms.
func (ss *session) roomIQ(iq, q *Element, to jid) {
	s := ss.srv
	key := q.NS() + " " + q.Name()
	if to.local == "" {
		switch key {
		case nsDiscoI + " query":
			ss.result(iq, features(E(nsDiscoI, "query").Add(identity("conference", "text", "Groups")), nsDiscoI, nsDiscoIt, nsMUC))
		case nsDiscoIt + " query":
			groups, err := s.st.XMPPGroups(ss.ctx, ss.user.ID)
			if err != nil {
				ss.iqErr(iq, "wait", "internal-server-error", "")
				return
			}
			r := E(nsDiscoIt, "query")
			for _, g := range groups {
				name := "Group"
				if g.Title != nil {
					name = *g.Title
				}
				r.Add(E(nsDiscoIt, "item", "jid", s.roomJID(g.ID), "name", name))
			}
			ss.result(iq, r)
		default:
			ss.iqErr(iq, "cancel", "service-unavailable", "")
		}
		return
	}
	var c *store.ConvBrief
	if ids.ValidConv(to.local) {
		c, _ = s.st.ConvBrief(ss.ctx, to.local)
	}
	if c == nil || c.Type != "group" {
		ss.iqErr(iq, "cancel", "item-not-found", "")
		return
	}
	if _, ok := c.Member(ss.user.ID); !ok {
		ss.iqErr(iq, "cancel", "item-not-found", "") // hidden, members-only
		return
	}
	if to.resource != "" {
		// Self-ping (XEP-0410): are we still joined?
		ss.mu.Lock()
		nick, joined := ss.rooms[c.ID]
		ss.mu.Unlock()
		if key == nsPing+" ping" && joined && nick == to.resource {
			ss.result(iq)
		} else if joined {
			ss.iqErr(iq, "cancel", "feature-not-implemented", "")
		} else {
			ss.iqErr(iq, "modify", "not-acceptable", "not joined")
		}
		return
	}
	switch key {
	case nsDiscoI + " query":
		name := "Group"
		if c.Title != nil {
			name = *c.Title
		}
		ss.result(iq, features(E(nsDiscoI, "query").Add(identity("conference", "text", name)),
			nsDiscoI, nsMUC, "muc_membersonly", "muc_nonanonymous", "muc_persistent", "muc_hidden", "muc_unmoderated", nsMAM, nsSID))
	case nsDiscoIt + " query":
		ss.result(iq, E(nsDiscoIt, "query"))
	case nsMAM + " query":
		ss.mamIQ(iq, q, c.ID)
	case nsPing + " ping":
		ss.result(iq)
	case nsMUCAdmin + " query":
		if iq.Get("type") != "get" {
			ss.iqErr(iq, "auth", "forbidden", "manage members in an HFCP app")
			return
		}
		want := q.Child(nsMUCAdmin, "item").Get("affiliation")
		r := E(nsMUCAdmin, "query")
		for _, m := range c.Members {
			aff := "member"
			if m.Role == "owner" {
				aff = "owner"
			}
			if want == "" || want == aff {
				r.Add(E(nsMUCAdmin, "item", "affiliation", aff, "jid", s.userJID(m.Localpart), "nick", nickOf(c, m.Localpart)))
			}
		}
		ss.result(iq, r)
	case nsMUCOwner + " query":
		ss.iqErr(iq, "auth", "forbidden", "change group settings in an HFCP app")
	default:
		ss.iqErr(iq, "cancel", "service-unavailable", "")
	}
}
