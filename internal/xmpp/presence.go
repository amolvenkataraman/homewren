// SPDX-License-Identifier: AGPL-3.0-or-later

package xmpp

import (
	"encoding/json"
	"strings"

	"hcpd/internal/hub"
)

// Presence among the server's people (spec §6.12, §14.3). An XMPP session
// that sent available presence is one of its person's devices: no <show> (or
// chat) is in use, away and xa are idle, dnd is do not disturb, and a client
// state indication of inactive is idle too. <presence type="unavailable"/>
// while connected hides the session. What other XMPP apps here see of a
// person is their combined presence from every device, HCP apps included,
// from the resource "hcp" (presenceRes); nothing of it leaves the server.

// presenceRes is the resource a person's combined presence comes from.
const presenceRes = "hcp"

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
			ss.noteSelf(d.Status)
			return
		}
		if personAddr(d.Addr) {
			ss.send(ss.srv.presenceStanza(d.Addr, d.View, ss.full))
		}
	case "presence.snapshot":
		var snap hub.Snapshot
		if json.Unmarshal(data, &snap) != nil {
			return
		}
		ss.noteSelf(snap.Me.Status)
		for _, p := range snap.People {
			if personAddr(p.Addr) {
				ss.send(ss.srv.presenceStanza(p.Addr, p.View, ss.full))
			}
		}
	}
}

// noteSelf follows the person's chosen status: becoming invisible, or
// visible again, re-sends this session's presence to contacts on other
// servers (unavailable while invisible).
func (ss *session) noteSelf(status string) {
	inv := status == hub.StatusInvisible
	ss.mu.Lock()
	changed := inv != ss.invisible
	ss.invisible = inv
	p, avail := ss.presence, ss.available
	ss.mu.Unlock()
	if changed && avail && p != nil {
		ss.remotePresence(p)
	}
}

// remotePresence sends this session's own presence to contacts on other XMPP
// servers who share a chat with the person (as before presence existed), or
// unavailable while the person is invisible. The combined presence never
// goes there.
func (ss *session) remotePresence(p *Element) {
	if !ss.srv.cfg.S2S || ss.remote {
		return
	}
	if st, _ := ss.srv.hub.Presence.Status(ss.user.ID); st == hub.StatusInvisible && p.Get("type") == "" {
		p = E(nsClient, "presence", "type", "unavailable")
	}
	partners, err := ss.srv.st.XMPPRemotePartners(ss.ctx, ss.user.ID)
	if err != nil {
		return
	}
	for _, a := range partners {
		ss.srv.sendRemote(copyPresence(p, ss.full, a))
	}
}
