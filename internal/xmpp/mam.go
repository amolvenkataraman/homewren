// SPDX-License-Identifier: AGPL-3.0-or-later

package xmpp

import (
	"strconv"
	"time"

	"homewren/internal/store"
)

// mamIQ answers a message archive query (XEP-0313) from history paging: the
// user's archive holds their direct conversations, a room's archive its group.
// Visibility follows §6.4; result ids are message ids (also our stanza-ids).
func (ss *session) mamIQ(iq, q *Element, convID string) {
	s := ss.srv
	if iq.Get("type") == "get" {
		form := E(nsData, "x", "type", "form").Add(
			E(nsData, "field", "var", "FORM_TYPE", "type", "hidden").Add(E(nsData, "value").T(nsMAM)),
			E(nsData, "field", "var", "with", "type", "jid-single"),
			E(nsData, "field", "var", "start", "type", "text-single"),
			E(nsData, "field", "var", "end", "type", "text-single"),
			E(nsData, "field", "var", "before-id", "type", "text-single"),
			E(nsData, "field", "var", "after-id", "type", "text-single"))
		ss.result(iq, E(nsMAM, "query").Add(form))
		return
	}
	aq := store.ArchiveQuery{Conv: convID, Max: 50}
	fields := map[string]string{}
	if x := q.Child(nsData, "x"); x != nil {
		for _, f := range x.Children {
			if f.Name() == "field" {
				fields[f.Get("var")] = f.ChildText(nsData, "value")
			}
		}
	}
	parseT := func(v string) (*time.Time, bool) {
		if v == "" {
			return nil, true
		}
		t, err := time.Parse(time.RFC3339Nano, v)
		if err != nil {
			return nil, false
		}
		return &t, true
	}
	var ok1, ok2 bool
	aq.Start, ok1 = parseT(fields["start"])
	aq.End, ok2 = parseT(fields["end"])
	if !ok1 || !ok2 {
		ss.iqErr(iq, "modify", "bad-request", "bad timestamp")
		return
	}
	aq.After, aq.Before = fields["after-id"], fields["before-id"]
	if set := q.Child(nsRSM, "set"); set != nil {
		if m := set.ChildText(nsRSM, "max"); m != "" {
			if n, err := strconv.Atoi(m); err == nil && n >= 0 {
				aq.Max = n
			}
		}
		if a := set.Child(nsRSM, "after"); a != nil && a.Text != "" {
			aq.After = a.Text
		}
		if b := set.Child(nsRSM, "before"); b != nil {
			if b.Text == "" {
				aq.LastPage = true
			} else {
				aq.Before = b.Text
			}
		}
	}
	if aq.Max == 0 {
		aq.Max = 1 // a count-only query; we answer with one item at most
	}
	empty := false
	if w := fields["with"]; w != "" && convID == "" {
		j := parseJID(w)
		if j.domain != s.cfg.Domain {
			empty = true
		} else if u, err := s.st.UserByLocalpart(ss.ctx, j.user()); err != nil {
			empty = true
		} else {
			aq.WithUser = u.ID
		}
	}
	var msgs []*store.Message
	complete := true
	if !empty {
		var err error
		if msgs, complete, err = s.st.Archive(ss.ctx, ss.user.ID, aq); err != nil {
			ss.iqErr(iq, "cancel", "item-not-found", "unknown message id")
			return
		}
	}
	b := ss.newBatch()
	var idList []string
	for _, m := range msgs {
		idList = append(idList, m.ID)
		if m.ReplyTo != nil {
			idList = append(idList, *m.ReplyTo)
		}
	}
	b.loadXIDs(idList)
	from := ss.bare
	if convID != "" {
		from = s.roomJID(convID)
	}
	queryID := q.Get("queryid")
	for _, m := range msgs {
		c := b.conv(m.Conv)
		if c == nil {
			continue
		}
		inner := b.messageStanza(m, c)
		inner.Set("to", ss.bare)
		if c.Type == "direct" && s.localpartOfAddr(m.From.Addr) == ss.user.Addr {
			inner.Set("to", s.userJID(otherMember(c, ss.user.Addr)))
		}
		ss.send(E(nsClient, "message", "from", from, "to", ss.full).Add(
			E(nsMAM, "result", "queryid", queryID, "id", m.ID).Add(
				E(nsForward, "forwarded").Add(
					E(nsDelay, "delay", "stamp", m.TS.Recv.UTC().Format("2006-01-02T15:04:05.000Z")),
					inner))))
	}
	fin := E(nsMAM, "fin")
	if complete {
		fin.Set("complete", "true")
	}
	set := E(nsRSM, "set")
	if len(msgs) > 0 {
		set.Add(E(nsRSM, "first").T(msgs[0].ID), E(nsRSM, "last").T(msgs[len(msgs)-1].ID))
	} else {
		set.Add(E(nsRSM, "count").T("0"))
	}
	ss.result(iq, fin.Add(set))
}
