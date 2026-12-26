// SPDX-License-Identifier: AGPL-3.0-or-later

package xmpp

import (
	"strings"
	"time"
	"unicode/utf8"

	"homewren/internal/herr"
	"homewren/internal/ids"
	"homewren/internal/store"
)

// handleMessage maps an incoming message onto the conversation it addresses:
// a user's bare JID is the direct conversation (created on first message), a
// room JID is the group.
func (ss *session) handleMessage(el *Element) {
	s := ss.srv
	to := parseJID(el.Get("to"))
	typ := el.Get("type")
	if typ == "error" {
		return
	}
	if m := el.ChildNS(nsJMI); m != nil && ss.callsOK() && ss.forCalls(to) {
		ss.callMessage(el, m, to)
		return
	}
	if encrypted(el) {
		ss.msgErr(el, "modify", "not-acceptable",
			"This server does not accept end-to-end encrypted messages (OMEMO or OpenPGP): it keeps your household's history readable to its members. Turn encryption off for this chat to send.")
		return
	}
	var conv *store.ConvBrief
	switch {
	case to.domain == s.cfg.MUCDomain:
		if to.resource != "" {
			ss.msgErr(el, "modify", "not-acceptable", "private messages in groups are not supported: message the person directly")
			return
		}
		c, err := s.st.ConvBrief(ss.ctx, to.local)
		if err != nil || c.Type != "group" {
			ss.msgErr(el, "cancel", "item-not-found", "")
			return
		}
		if _, ok := c.Member(ss.user.ID); !ok {
			ss.msgErr(el, "auth", "forbidden", "you are not a member of this group")
			return
		}
		conv = c
	case to.domain == s.cfg.Domain && to.local != "":
		lp := to.user()
		if lp == ss.user.Addr {
			ss.msgErr(el, "cancel", "not-acceptable", "messages to yourself are not supported")
			return
		}
		if err := ss.mayWrite(lp); err != nil {
			ss.storeErr(el, err)
			return
		}
		if !hasContent(el) {
			// A chat state or marker to someone you have no conversation with yet.
			if el.Child(nsChatSt, "") == nil {
				return
			}
		}
		id, err := ss.directWith(lp)
		if err == nil {
			conv, err = s.st.ConvBrief(ss.ctx, id)
		}
		if err != nil {
			ss.storeErr(el, err)
			return
		}
	case to.domain == "" || to.domain == s.cfg.Domain:
		return // to the server itself: nothing to do
	default:
		if ss.remote {
			ss.msgErr(el, "cancel", "remote-server-not-found", "")
			return
		}
		ss.toRemoteMessage(el, to)
		return
	}
	ss.messageTo(el, conv)
}

// mayWrite: this person may write to (or call) someone on this server.
func (ss *session) mayWrite(lp string) error {
	s := ss.srv
	if ss.remote { // the contact rules were checked when the stanza came in (fromRemote)
		return nil
	}
	// Someone on a bridged network is reached through a portal the person's
	// own bridge opened (spec §10.5): an existing direct chat, or none. The
	// answer is the same whether anyone here knows them.
	if ids.IsBridgedForm(lp) {
		if id, err := s.st.ExistingDirect(ss.ctx, ss.user, lp); err != nil || id == "" {
			return &herr.Error{Code: "not_allowed", HTTP: 403, Message: "open the chat with " + lp + " from an HFCP app first (New chat)"}
		}
		return nil
	}
	if _, err := s.st.VisibleUser(ss.ctx, ss.user.ID, lp); err != nil {
		return herr.NotFoundf("")
	}
	return s.st.CheckPeopleInclude(ss.ctx, ss.user, "", []string{lp})
}

// directWith is the direct conversation with someone here, made if needed.
func (ss *session) directWith(lp string) (string, error) {
	me, with := ss.user, lp
	if ss.remote { // a contact elsewhere: it is the household person's conversation (§6.11)
		u, err := ss.srv.st.UserByLocalpart(ss.ctx, lp)
		if err != nil {
			return "", err
		}
		me, with = u, "xmpp:"+ss.user.Addr
	}
	c, created, _, err := ss.srv.st.CreateConversation(ss.ctx, me, "direct", []string{with}, nil)
	if err != nil {
		return "", err
	}
	if created {
		ss.srv.wake(ss.ctx, c.ID)
	}
	return c.ID, nil
}

func hasContent(el *Element) bool {
	return el.Child("", "body") != nil || el.Child(nsCorrect, "replace") != nil || el.Child(nsRetract, "retract") != nil ||
		el.Child(nsFasten, "apply-to") != nil || el.Child(nsReact, "reactions") != nil || el.Child(nsMarkers, "displayed") != nil
}

// encrypted: OMEMO (legacy and v2), OpenPGP for XMPP, or legacy PGP.
func encrypted(el *Element) bool {
	return el.ChildNS(nsOMEMO) != nil || el.ChildNS(nsOMEMO2) != nil || el.ChildNS(nsOX) != nil || el.ChildNS(nsPGP) != nil
}

func (ss *session) msgErr(el *Element, typ, cond, text string) {
	e := E(nsClient, "message", "type", "error", "id", el.Get("id"), "to", ss.replyTo(el), "from", el.Get("to"))
	ss.send(e.Add(stanzaError(typ, cond, text)))
}

func (ss *session) storeErr(el *Element, err error) {
	if e := herr.As(err); e != nil {
		switch e.Code {
		case herr.NotFound:
			ss.msgErr(el, "cancel", "item-not-found", e.Message)
		case herr.Forbidden:
			ss.msgErr(el, "auth", "forbidden", e.Message)
		case herr.BadRequest, herr.ConflictTxn:
			ss.msgErr(el, "modify", "bad-request", e.Message)
		default:
			ss.msgErr(el, "cancel", "not-allowed", e.Message)
		}
		return
	}
	logf("message from %s: %v", ss.full, err)
	ss.msgErr(el, "wait", "internal-server-error", "")
}

// messageTo applies one message stanza to a conversation.
func (ss *session) messageTo(el *Element, conv *store.ConvBrief) {
	s := ss.srv
	ref := func(id string) *store.Message {
		if id == "" {
			return nil
		}
		m, err := s.st.ResolveXMPPRef(ss.ctx, ss.user.ID, conv.ID, id)
		if err != nil {
			return nil
		}
		return m
	}
	body, hasBody := bodyOf(el)
	// Correction (XEP-0308) -> edit.
	if r := el.Child(nsCorrect, "replace"); r != nil {
		m := ref(r.Get("id"))
		if m == nil {
			ss.msgErr(el, "cancel", "item-not-found", "the corrected message is unknown")
			return
		}
		if _, _, err := s.st.Edit(ss.ctx, ss.user, m.ID, &store.Body{Text: body}); err != nil {
			ss.storeErr(el, err)
			return
		}
		ss.compDid("edit", m.ID)
		s.wake(ss.ctx, conv.ID)
		return
	}
	// Retraction (XEP-0424, current and the older fastening form) -> delete.
	retractID := ""
	if r := el.Child(nsRetract, "retract"); r != nil {
		retractID = r.Get("id")
	} else if a := el.Child(nsFasten, "apply-to"); a != nil && a.Child(nsRetract0, "retract") != nil {
		retractID = a.Get("id")
	}
	if retractID != "" {
		m := ref(retractID)
		if m == nil {
			ss.msgErr(el, "cancel", "item-not-found", "the retracted message is unknown")
			return
		}
		if _, _, err := s.st.Delete(ss.ctx, ss.user, m.ID); err != nil {
			ss.storeErr(el, err)
			return
		}
		ss.compDid("del", m.ID)
		s.wake(ss.ctx, conv.ID)
		return
	}
	// Reactions (XEP-0444): the full set of this user's reactions.
	if r := el.Child(nsReact, "reactions"); r != nil {
		m := ref(r.Get("id"))
		if m == nil {
			ss.msgErr(el, "cancel", "item-not-found", "the message is unknown")
			return
		}
		want := map[string]bool{}
		for _, c := range r.Children {
			if c.Name() == "reaction" && store.ValidReactionKey(c.Text) {
				want[c.Text] = true
			}
		}
		have := map[string]bool{}
		for k, who := range m.Reactions {
			for _, a := range who {
				if s.localpartOfAddr(a) == ss.user.Addr {
					have[k] = true
				}
			}
		}
		changed := false
		for k := range want {
			if !have[k] {
				if _, seq, err := s.st.React(ss.ctx, ss.user, m.ID, k, true); err == nil && seq > 0 {
					changed = true
				}
			}
		}
		for k := range have {
			if !want[k] {
				if _, seq, err := s.st.React(ss.ctx, ss.user, m.ID, k, false); err == nil && seq > 0 {
					changed = true
				}
			}
		}
		if changed {
			ss.compDid("react", m.ID)
			s.wake(ss.ctx, conv.ID)
		}
		return
	}
	// Chat markers (XEP-0333): displayed -> read marker.
	if d := el.Child(nsMarkers, "displayed"); d != nil {
		if m := ref(d.Get("id")); m != nil {
			if seq, err := s.st.MarkRead(ss.ctx, ss.user, conv.ID, m.N); err == nil && seq > 0 {
				ss.compDid("read", conv.ID)
				s.wake(ss.ctx, conv.ID)
			}
		}
		if !hasBody {
			return
		}
	}
	// Chat states (XEP-0085) -> typing.
	if cs := el.ChildNS(nsChatSt); cs != nil && !hasBody {
		ss.typingIn(conv.ID, cs.Name() == "composing")
		return
	}
	if !hasBody {
		return
	}
	// A new message. Replies (XEP-0461) drop their quoted fallback.
	in := &store.SendInput{Type: "msg.text"}
	if rp := el.Child(nsReply, "reply"); rp != nil {
		if m := ref(rp.Get("id")); m != nil {
			in.ReplyTo = &m.ID
			body = stripFallback(el, body, nsReply)
		}
	}
	clientID := el.Get("id")
	for _, c := range el.Children {
		if c.NS() == nsSID && c.Name() == "origin-id" && c.Get("id") != "" {
			clientID = c.Get("id")
		}
	}
	if clientID == "" {
		clientID = randID(12)
	}
	in.Txn = "xmpp:" + clientID
	if len(in.Txn) > 128 {
		in.Txn = in.Txn[:128]
	}
	now := time.Now().UTC()
	in.Sent = &now
	if ss.comp != nil {
		ss.comp.adjust(in, conv.ID, &clientID) // a gateway's message: the bridge's txn and origin
	}
	if f := ss.uploadedFile(el, body); f != nil {
		in.Type = "msg.file"
		in.Files = []store.FileRef{*f}
	} else {
		if strings.TrimSpace(body) == "" {
			return
		}
		if utf8.RuneCountInString(body) > 16000 {
			ss.msgErr(el, "modify", "not-acceptable", "message is too long")
			return
		}
		in.Body = &store.Body{Text: body}
	}
	in.XMPPID = clientID // stored with the message (no session sees it without the id)
	m, created, _, err := s.st.Send(ss.ctx, ss.user, ss.device, conv.ID, in)
	if err != nil {
		ss.storeErr(el, err)
		return
	}
	if created {
		s.wake(ss.ctx, conv.ID)
		if s.OnMsg != nil {
			s.OnMsg(conv.ID, m.ID, ss.user.ID, m.N)
		}
	}
}

func bodyOf(el *Element) (string, bool) {
	for _, c := range el.Children {
		if c.Name() == "body" && (c.NS() == nsClient || c.NS() == "") {
			return c.Text, true
		}
	}
	return "", false
}

// stripFallback removes the body range a fallback element marks for ns (XEP-0428).
func stripFallback(el *Element, body, ns string) string {
	for _, f := range el.Children {
		if f.NS() != nsFallback || f.Name() != "fallback" || f.Get("for") != ns {
			continue
		}
		b := f.Child(nsFallback, "body")
		if b == nil {
			continue
		}
		start, end := int(parseH(b.Get("start"))), int(parseH(b.Get("end")))
		r := []rune(body)
		if start < 0 || end > len(r) || start >= end {
			continue
		}
		return strings.TrimSpace(string(r[:start]) + string(r[end:]))
	}
	return body
}

// typingIn relays an XMPP chat state to the conversation's other members, as
// the WebSocket typing op does.
func (ss *session) typingIn(convID string, on bool) {
	addr, others, err := ss.srv.st.Typing(ss.ctx, ss.user, convID)
	if err != nil {
		return
	}
	frame := typingFrame(convID, addr, on)
	ss.srv.hub.Ephemeral(others, ss.device, frame)
}
