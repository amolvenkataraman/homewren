// SPDX-License-Identifier: AGPL-3.0-or-later

package xmpp

import (
	"context"
	"strings"
)

// Blocking (XEP-0191), for people and servers elsewhere: with open
// federation anyone on any XMPP server can write to the household, so each
// user can shut out a person (bare JID) or a whole server (domain). People
// on this server can't be blocked here: they are household members.

const nsBlocking = "urn:xmpp:blocking"

func (ss *session) blockingIQ(iq, q *Element) {
	s := ss.srv
	typ := iq.Get("type")
	switch {
	case q.Name() == "blocklist" && typ == "get":
		list, err := s.st.XMPPBlocks(ss.ctx, ss.user.ID)
		if err != nil {
			ss.iqErr(iq, "wait", "internal-server-error", "")
			return
		}
		r := E(nsBlocking, "blocklist")
		for _, j := range list {
			r.Add(E(nsBlocking, "item", "jid", j))
		}
		ss.result(iq, r)
	case (q.Name() == "block" || q.Name() == "unblock") && typ == "set":
		var jids []string
		for _, it := range q.Children {
			if it.Name() != "item" {
				continue
			}
			j := parseJID(strings.ToLower(it.Get("jid")))
			if j.domain == "" {
				ss.iqErr(iq, "modify", "jid-malformed", "")
				return
			}
			if s.ours(j.domain) {
				ss.iqErr(iq, "cancel", "not-allowed", "people on this server can't be blocked here")
				return
			}
			jids = append(jids, j.bare())
		}
		var err error
		if q.Name() == "block" {
			if len(jids) == 0 {
				ss.iqErr(iq, "modify", "bad-request", "")
				return
			}
			err = s.st.XMPPBlock(ss.ctx, ss.user.ID, jids)
		} else {
			err = s.st.XMPPUnblock(ss.ctx, ss.user.ID, jids)
		}
		if err != nil {
			ss.iqErr(iq, "wait", "internal-server-error", "")
			return
		}
		ss.result(iq)
		// Tell the user's other sessions (a "block push").
		for _, o := range s.sessionsOf(ss.user.ID) {
			if o == ss {
				continue
			}
			push := E(nsBlocking, q.Name())
			for _, j := range jids {
				push.Add(E(nsBlocking, "item", "jid", j))
			}
			o.send(E(nsClient, "iq", "type", "set", "id", randID(8), "to", o.full).Add(push))
		}
	default:
		ss.iqErr(iq, "modify", "bad-request", "")
	}
}

// blocked reports whether a local user blocked a remote sender.
func (s *Server) blocked(ctx context.Context, userID string, from jid) bool {
	b, err := s.st.XMPPBlocked(ctx, userID, from.bare(), from.domain)
	return err == nil && b
}
