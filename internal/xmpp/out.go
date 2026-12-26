// SPDX-License-Identifier: AGPL-3.0-or-later

package xmpp

import (
	"encoding/json"
	"strings"
	"time"

	"homewren/internal/hub"
	"homewren/internal/store"
)

// batch caches what translating a run of events needs.
type batch struct {
	ss    *session
	convs map[string]*store.ConvBrief
	xids  map[string]string // message id -> the id its XMPP sender gave it
}

func (ss *session) newBatch() *batch {
	return &batch{ss: ss, convs: map[string]*store.ConvBrief{}, xids: map[string]string{}}
}

func (b *batch) conv(id string) *store.ConvBrief {
	if c, ok := b.convs[id]; ok {
		return c
	}
	c, err := b.ss.srv.st.ConvBrief(b.ss.ctx, id)
	if err != nil {
		c = nil
	}
	b.convs[id] = c
	return c
}

func (b *batch) loadXIDs(ids []string) {
	var want []string
	for _, id := range ids {
		if _, ok := b.xids[id]; !ok && id != "" {
			want = append(want, id)
		}
	}
	if len(want) == 0 {
		return
	}
	m, err := b.ss.srv.st.XMPPIDs(b.ss.ctx, want)
	if err != nil {
		return
	}
	for _, id := range want {
		b.xids[id] = m[id] // "" when the message didn't come from XMPP
	}
}

// xid is the id attribute XMPP clients know a message by: the one its XMPP
// sender chose, or else the HFCP message id (which is also its stanza-id).
func (b *batch) xid(msgID string) string {
	if x := b.xids[msgID]; x != "" {
		return x
	}
	return msgID
}

// ref is how XMPP references a message in this conversation: groups use the
// stanza-id (the message id), direct chats the message's id attribute.
func (b *batch) ref(c *store.ConvBrief, msgID string) string {
	if c.Type == "group" {
		return msgID
	}
	return b.xid(msgID)
}

// nicks are display names, made unique within a room.
func roomNicks(c *store.ConvBrief) map[string]string {
	count := map[string]int{}
	for _, m := range c.Members {
		count[m.DisplayName]++
	}
	out := map[string]string{}
	for _, m := range c.Members {
		n := m.DisplayName
		if count[n] > 1 || strings.TrimSpace(n) == "" {
			n = strings.TrimSpace(n + " (" + m.Localpart + ")")
		}
		out[m.Localpart] = n
	}
	return out
}

func nickOf(c *store.ConvBrief, lp string) string {
	if n, ok := roomNicks(c)[lp]; ok {
		return n
	}
	return lp
}

// otherMember is the other side of a direct conversation.
func otherMember(c *store.ConvBrief, lp string) string {
	for _, m := range c.Members {
		if m.Localpart != lp {
			return m.Localpart
		}
	}
	return lp
}

// messageStanza renders a message as the session's user sees it.
func (b *batch) messageStanza(m *store.Message, c *store.ConvBrief) *Element {
	ss := b.ss
	s := ss.srv
	sender := s.localpartOfAddr(m.From.Addr)
	var el *Element
	if c.Type == "group" {
		room := s.roomJID(c.ID)
		el = E(nsClient, "message", "type", "groupchat", "from", room+"/"+nickOf(c, sender), "to", ss.full, "id", b.xid(m.ID))
		el.Add(E(nsSID, "stanza-id", "by", room, "id", m.ID))
	} else {
		to := ss.full
		if sender == ss.user.Addr {
			to = s.userJID(otherMember(c, sender))
		}
		el = E(nsClient, "message", "type", "chat", "from", s.userJID(sender), "to", to, "id", b.xid(m.ID))
		el.Add(E(nsSID, "stanza-id", "by", ss.bare, "id", m.ID))
	}
	text := ""
	if m.Body != nil {
		text = m.Body.Text
	} else if m.Fallback != nil {
		text = *m.Fallback
	}
	var urls []string
	for _, f := range m.Files {
		if u := s.fileLink(ss.ctx, f); u != "" {
			urls = append(urls, u)
		}
	}
	if len(urls) > 0 {
		if text == "" {
			text = strings.Join(urls, "\n")
		} else {
			text = text + "\n" + strings.Join(urls, "\n")
		}
	}
	if text == "" && len(m.Files) > 0 && m.Files[0].Blocked {
		text = "(an attachment your account may not open)"
	}
	if text == "" {
		text = "(message)"
	}
	el.Add(E(nsClient, "body").T(text))
	if len(urls) > 0 {
		el.Add(E(nsOOB, "x").Add(E(nsOOB, "url").T(urls[0])))
	}
	if m.ReplyTo != nil {
		el.Add(E(nsReply, "reply", "id", b.ref(c, *m.ReplyTo)))
	}
	if m.Persist {
		el.Add(E(nsMarkers, "markable"))
	}
	return el
}

// carbon wraps a message the user sent from another device (XEP-0280).
func (ss *session) carbon(inner *Element) *Element {
	return E(nsClient, "message", "type", inner.Get("type"), "from", ss.bare, "to", ss.full).Add(
		E(nsCarbons, "sent").Add(E(nsForward, "forwarded").Add(inner)))
}

// route sends a stanza about conversation c that was caused by sender:
// in groups to joined sessions only (the sender's own included, as MUC
// reflects); in direct chats as is when someone else caused it, and as a sent
// carbon when the user did (skipSelf: not to the device that did it).
func (ss *session) route(c *store.ConvBrief, senderLP, device string, el *Element) {
	ss.mu.Lock()
	_, joined := ss.rooms[c.ID]
	carbons := ss.carbons
	ss.mu.Unlock()
	if c.Type == "group" {
		if joined {
			ss.send(el)
		}
		return
	}
	if senderLP != ss.user.Addr {
		ss.send(el)
		return
	}
	if carbons && device != ss.device {
		ss.send(ss.carbon(el))
	}
}

func (ss *session) deliverMessage(m *store.Message, b *batch, _ bool) {
	if b == nil {
		b = ss.newBatch()
	}
	c := b.conv(m.Conv)
	if c == nil || m.Deleted {
		return
	}
	ids := []string{m.ID}
	if m.ReplyTo != nil {
		ids = append(ids, *m.ReplyTo)
	}
	b.loadXIDs(ids)
	el := b.messageStanza(m, c)
	sender := ss.srv.localpartOfAddr(m.From.Addr)
	if c.Type == "group" {
		ss.route(c, sender, m.From.Device, el)
		return
	}
	if sender == ss.user.Addr {
		el.Set("to", ss.srv.userJID(otherMember(c, sender)))
	}
	ss.route(c, sender, m.From.Device, el)
}

// deliver translates committed events into stanzas.
func (ss *session) deliver(evs []store.Event) {
	if len(evs) == 0 {
		return
	}
	b := ss.newBatch()
	for _, ev := range evs {
		if ev.Conv == nil {
			continue
		}
		c := b.conv(*ev.Conv)
		if c == nil {
			continue
		}
		switch ev.Type {
		case "msg.new":
			var m store.Message
			if json.Unmarshal(ev.Data, &m) == nil {
				if ss.remote && m.Call != nil && ss.offered(m.Call.ID) {
					continue // our log of a call their app has its own of
				}
				ss.deliverMessage(&m, b, true)
			}
		case "msg.edited":
			var m store.Message
			if json.Unmarshal(ev.Data, &m) != nil || m.Deleted || m.Body == nil {
				continue
			}
			b.loadXIDs([]string{m.ID})
			el := b.messageStanza(&m, c)
			el.Set("id", randID(9))
			el.Add(E(nsCorrect, "replace", "id", b.xid(m.ID)))
			ss.route(c, ss.srv.localpartOfAddr(m.From.Addr), "", el)
		case "msg.deleted":
			var m store.Message
			if json.Unmarshal(ev.Data, &m) != nil {
				continue
			}
			b.loadXIDs([]string{m.ID})
			ref := b.ref(c, m.ID)
			sender := ss.srv.localpartOfAddr(m.From.Addr)
			el := ss.bare2(c, sender)
			el.Add(E(nsRetract, "retract", "id", ref),
				E(nsFasten, "apply-to", "id", ref).Add(E(nsRetract0, "retract")),
				E(nsFallback, "fallback", "for", nsRetract),
				E(nsClient, "body").T("This message was deleted."),
				E("urn:xmpp:hints", "store"))
			ss.route(c, sender, "", el)
		case "reaction.added", "reaction.removed":
			var d struct{ Message, Addr string }
			if json.Unmarshal(ev.Data, &d) != nil {
				continue
			}
			m, err := ss.srv.st.Message(ss.ctx, ss.user.ID, d.Message)
			if err != nil || m.Deleted {
				continue
			}
			who := ss.srv.localpartOfAddr(d.Addr)
			b.loadXIDs([]string{m.ID})
			r := E(nsReact, "reactions", "id", b.ref(c, m.ID))
			for k, addrs := range m.Reactions {
				for _, a := range addrs {
					if ss.srv.localpartOfAddr(a) == who {
						r.Add(E(nsReact, "reaction").T(k))
					}
				}
			}
			el := ss.bare2(c, who)
			el.Add(r, E("urn:xmpp:hints", "store"))
			ss.route(c, who, "", el)
		case "call.started", "call.updated", "call.ended":
			var k store.Call
			if json.Unmarshal(ev.Data, &k) == nil {
				ss.callEvent(ev.Type, &k, c)
			}
		case "conv.updated":
			if c.Type == "group" && ss.joined(c.ID) {
				ss.send(ss.subject(c))
			}
		case "conv.created", "member.added":
			if c.Type != "group" {
				continue
			}
			var d struct {
				Addr string `json:"addr"`
				By   string `json:"by"`
			}
			json.Unmarshal(ev.Data, &d)
			if ev.Type == "conv.created" || ss.srv.localpartOfAddr(d.Addr) == ss.user.Addr {
				if !ss.joined(c.ID) {
					ss.send(ss.invite(c, d.By))
				}
			} else if ss.joined(c.ID) {
				lp := ss.srv.localpartOfAddr(d.Addr)
				if mb, ok := memberByLP(c, lp); ok {
					ss.send(ss.occupantPresence(c, mb, ""))
				}
			}
		case "member.removed":
			if c.Type != "group" || !ss.joined(c.ID) {
				continue
			}
			var d struct{ Addr string }
			json.Unmarshal(ev.Data, &d)
			lp := ss.srv.localpartOfAddr(d.Addr)
			if lp == ss.user.Addr {
				ss.mu.Lock()
				nick := ss.rooms[c.ID]
				delete(ss.rooms, c.ID)
				ss.mu.Unlock()
				ss.send(E(nsClient, "presence", "type", "unavailable", "from", ss.srv.roomJID(c.ID)+"/"+nick, "to", ss.full).Add(
					E(nsMUCUser, "x").Add(E(nsMUCUser, "item", "affiliation", "none", "role", "none"),
						E(nsMUCUser, "status", "code", "110"), E(nsMUCUser, "status", "code", "321"))))
			} else {
				ss.send(E(nsClient, "presence", "type", "unavailable", "from", ss.srv.roomJID(c.ID)+"/"+lp, "to", ss.full).Add(
					E(nsMUCUser, "x").Add(E(nsMUCUser, "item", "affiliation", "none", "role", "none"), E(nsMUCUser, "status", "code", "321"))))
			}
		}
	}
}

// bare2 starts a message stanza from a member about conversation c.
func (ss *session) bare2(c *store.ConvBrief, senderLP string) *Element {
	s := ss.srv
	if c.Type == "group" {
		return E(nsClient, "message", "type", "groupchat", "id", randID(9), "from", s.roomJID(c.ID)+"/"+nickOf(c, senderLP), "to", ss.full)
	}
	if senderLP == ss.user.Addr {
		return E(nsClient, "message", "type", "chat", "id", randID(9), "from", ss.bare, "to", s.userJID(otherMember(c, senderLP)))
	}
	return E(nsClient, "message", "type", "chat", "id", randID(9), "from", s.userJID(senderLP), "to", ss.full)
}

func (ss *session) joined(convID string) bool {
	ss.mu.Lock()
	defer ss.mu.Unlock()
	_, ok := ss.rooms[convID]
	return ok
}

func memberByLP(c *store.ConvBrief, lp string) (store.BriefMember, bool) {
	for _, m := range c.Members {
		if m.Localpart == lp {
			return m, true
		}
	}
	return store.BriefMember{}, false
}

// typingOut relays HFCP typing to XMPP as chat states (XEP-0085).
func (ss *session) typingOut(convID, lp string, on bool) {
	c, err := ss.srv.st.ConvBrief(ss.ctx, convID)
	if err != nil {
		return
	}
	state := "paused"
	if on {
		state = "composing"
	}
	if c.Type == "group" {
		if !ss.joined(c.ID) {
			return
		}
		ss.send(E(nsClient, "message", "type", "groupchat", "from", ss.srv.roomJID(c.ID)+"/"+nickOf(c, lp), "to", ss.full).Add(E(nsChatSt, state)))
		return
	}
	ss.send(E(nsClient, "message", "type", "chat", "from", ss.srv.userJID(lp), "to", ss.full).Add(E(nsChatSt, state)))
}

// typingFrame is the WebSocket ephemeral typing frame (spec §8).
func typingFrame(convID, addr string, on bool) []byte {
	b, _ := json.Marshal(map[string]any{"op": "ephemeral", "event": map[string]any{
		"type": "typing", "conv": convID, "at": time.Now().UTC(), "data": map[string]any{"addr": addr, "on": on}}})
	return b
}

// --- presence among local users ---

func (ss *session) handlePresence(el *Element) {
	s := ss.srv
	to := parseJID(el.Get("to"))
	typ := el.Get("type")
	if to.domain == s.cfg.MUCDomain && to.local != "" {
		ss.roomPresence(el, to, typ)
		return
	}
	if el.Get("to") == "" {
		switch typ {
		case "":
			p := E(nsClient, "presence")
			for _, c := range el.Children {
				if c.NS() == nsClient || c.NS() == "" || c.NS() == "http://jabber.org/protocol/caps" {
					p.Add(c)
				}
			}
			ss.mu.Lock()
			first := !ss.available
			ss.available = true
			ss.presence = p
			ss.show = el.ChildText("", "show")
			ss.mu.Unlock()
			ss.applyPresence() // this session is one of the person's devices (presence.go)
			ss.broadcastPresence(p)
			if first {
				// The person's other XMPP sessions, as they are, and
				// everyone else's combined presence, as a snapshot.
				for _, o := range s.sessionsOf(ss.user.ID) {
					if o == ss {
						continue
					}
					o.mu.Lock()
					op, avail := o.presence, o.available
					o.mu.Unlock()
					if avail && op != nil {
						ss.send(copyPresence(op, o.full, ss.full))
					}
				}
				if ss.local() {
					s.hub.Presence.Watch(ss.sub, ss.ident())
				}
			}
		case "unavailable":
			ss.mu.Lock()
			was := ss.available
			ss.available = false
			ss.rooms = map[string]string{}
			ss.mu.Unlock()
			s.hub.Presence.Unwatch(ss.sub)
			ss.applyPresence() // connected but hidden: invisible for this session
			if was {
				ss.broadcastPresence(E(nsClient, "presence", "type", "unavailable"))
			}
		}
		return
	}
	if to.domain != s.cfg.Domain {
		// Directed presence to another server: rooms there, subscriptions.
		if s.cfg.S2S && !ss.remote && to.domain != "" && s.checkPeer(to.domain) == nil {
			switch {
			case s.farOK(ss.ctx, ss.user.ID, to):
				ss.directed(el, to) // presence.go
			case typ == "subscribe": // a child adding a contact: their guardians are asked
				_ = s.st.ChildMayContact(ss.ctx, ss.user.ID, "xmpp:"+to.bare())
			}
		}
		return
	}
	if to.local == "" {
		return
	}
	switch typ {
	case "subscribe":
		// Everyone on the server sees everyone (the household roster).
		ss.send(E(nsClient, "presence", "type", "subscribed", "from", to.bare(), "to", ss.bare))
		fallthrough
	case "probe":
		u, err := s.st.UserByLocalpart(ss.ctx, to.user())
		if err != nil {
			return
		}
		if u.ID != ss.user.ID {
			// Another person: their combined presence (spec §6.12), if
			// they are a person and not offline.
			if v := s.hub.Presence.Shown(u.ID); personAddr(u.Addr) && v.State != hub.Offline {
				ss.send(ss.appPresence(u.Addr, v, ss.full))
			}
			return
		}
		for _, o := range s.sessionsOf(u.ID) {
			o.mu.Lock()
			op, avail := o.presence, o.available
			o.mu.Unlock()
			if avail && op != nil {
				ss.send(copyPresence(op, o.full, ss.full))
			}
		}
	}
}

func copyPresence(p *Element, from, to string) *Element {
	c := E(nsClient, "presence", "from", from, "to", to)
	if t := p.Get("type"); t != "" {
		c.Set("type", t)
	}
	c.Children = p.Children
	return c
}

// broadcastPresence sends a session's own presence to the person's other
// sessions. Other people, here and elsewhere, and gateways get the person's
// combined presence instead (presence.go), never a session's own.
func (ss *session) broadcastPresence(p *Element) {
	for _, o := range ss.srv.sessionsOf(ss.user.ID) {
		if o == ss {
			continue
		}
		o.send(copyPresence(p, ss.full, o.full))
	}
}
