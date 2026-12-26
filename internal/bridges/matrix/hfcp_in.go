// SPDX-License-Identifier: AGPL-3.0-or-later

package matrix

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"maunium.net/go/mautrix"
	"maunium.net/go/mautrix/crypto/attachment"
	"maunium.net/go/mautrix/event"
	"maunium.net/go/mautrix/id"

	"homewren/internal/bridges/hfcp"
	"homewren/internal/bridges/matrix/format"
)

// This file relays homewren's event feed (spec §8, as a bridge §10.2) to Matrix,
// sending as the owner's account: the owner's messages as theirs, other
// household members' labelled with their names (§10.6). Matrix transaction
// IDs are derived from the HFCP message ID or the event's seq, so a replayed
// event never sends twice.

func (g *Gateway) handleHFCP(ctx context.Context, ev hfcp.Event) error {
	switch ev.Type {
	case "bridge.open":
		g.mu.Lock()
		defer g.mu.Unlock()
		return g.onOpen(ctx, ev)
	case "bridge.request":
		g.mu.Lock()
		defer g.mu.Unlock()
		return g.onRequest(ctx, ev)
	}
	p := g.st.PortalByConv(ev.Conv)
	if p == nil {
		if ev.Type == "msg.new" && ev.Conv != "" {
			g.mu.Lock()
			defer g.mu.Unlock()
			return g.onOwnerChat(ctx, ev) // the owner's commands (owner.go)
		}
		return nil
	}
	mu := g.roomLock(p.RoomID)
	mu.Lock()
	defer mu.Unlock()
	switch ev.Type {
	case "msg.new":
		return g.hfcpNew(ctx, p, ev)
	case "msg.edited":
		return g.hfcpEdited(ctx, p, ev)
	case "msg.deleted":
		return g.hfcpDeleted(ctx, p, ev)
	case "reaction.added":
		return g.hfcpReaction(ctx, p, ev, true)
	case "reaction.removed":
		return g.hfcpReaction(ctx, p, ev, false)
	case "read.updated":
		return g.hfcpRead(ctx, p, ev)
	case "member.added":
		return g.hfcpMember(ctx, p, ev, true)
	case "member.removed":
		return g.hfcpMember(ctx, p, ev, false)
	case "conv.updated":
		return g.hfcpConvUpdated(ctx, p, ev)
	}
	return nil
}

// onRequest: the owner of a portal created from a Matrix invitation
// accepted it (their account joins the room) or declined it (the
// invitation stays unanswered) in HFCP (bridge.request, spec §10.4).
func (g *Gateway) onRequest(ctx context.Context, ev hfcp.Event) error {
	var rd hfcp.RequestData
	if err := json.Unmarshal(ev.Data, &rd); err != nil {
		return err
	}
	p := g.st.PortalByConv(rd.Conv)
	if p == nil || p.Request != "pending" || hfcp.Bare(rd.Addr) != p.Owner {
		return nil
	}
	mu := g.roomLock(p.RoomID)
	mu.Lock()
	defer mu.Unlock()
	if !rd.Accepted {
		// Declined: as with any HFCP request, the sender learns nothing, so
		// the Matrix invitation is left unanswered.
		p.Request = "declined"
		return g.st.SavePortal(ctx, p)
	}
	a := g.ownerAcct()
	if a == nil {
		return nil
	}
	if err := g.joinPortal(ctx, a, p); err != nil {
		return err
	}
	p.Request = ""
	return g.st.SavePortal(ctx, p)
}

// status reports a relay result to homewren; failures to report are logged only.
// remoteID is the Matrix event a sent message became (§10.4).
func (g *Gateway) status(ctx context.Context, msgID, status, reason string, remoteID ...string) {
	rid := ""
	if len(remoteID) > 0 {
		rid = remoteID[0]
	}
	if err := g.hfcp.Status(ctx, msgID, status, reason, rid); err != nil {
		g.log.Warn("reporting delivery status failed", "msg", msgID, "err", err)
	}
}

// mentionOut resolves a mention in an HFCP message to a Matrix pill: a
// bridged user, or the owner's own account. Other household members aren't
// on Matrix, so their mentions stay plain text.
func (g *Gateway) mentionOut(addr string) (string, string, bool) {
	addr = hfcp.Bare(addr)
	var uid, name string
	if isGhost(addr) {
		if gh := g.st.GhostByAddr(addr); gh != nil {
			uid, name = gh.UserID, gh.DisplayName
		}
	} else if addr == g.Owner() {
		if sa := g.st.Account(); sa != nil {
			uid, name = sa.UserID, addr
		}
	}
	return uid, name, uid != ""
}

// labelled puts a household member's name in front of a message the
// owner's account relays for them (§10.6): "Name: text" in the plain body,
// with the name in bold in the formatted one. Spans move along.
func labelled(name, text string, spans []hfcp.Span) (string, []hfcp.Span) {
	n := utf8.RuneCountInString(name)
	out := []hfcp.Span{{T: "bold", S: 0, E: n}}
	if text == "" {
		return name, out
	}
	shift := n + 2 // ": "
	for _, sp := range spans {
		sp.S += shift
		sp.E += shift
		out = append(out, sp)
	}
	return name + ": " + text, out
}

// nameOf returns a household member's display name in a conversation, for
// the label of a message relayed for them. Their address stands in when the
// conversation doesn't say.
func (g *Gateway) nameOf(ctx context.Context, conv, addr string) (string, error) {
	c, err := g.hfcp.GetConversation(ctx, conv)
	if err != nil {
		if transient(err) {
			return "", err
		}
		return addr, nil
	}
	for _, m := range c.Members {
		if hfcp.Bare(m.Addr) == addr && strings.TrimSpace(m.DisplayName) != "" {
			return strings.TrimSpace(m.DisplayName), nil
		}
	}
	return addr, nil
}

// notLoggedIn is the delivery status while the owner has no working Matrix
// account.
func (g *Gateway) notLoggedIn() string {
	return "Not sent to Matrix: the Matrix bridge isn't logged in. " + g.Owner() + " can log it in in Settings › Bridges."
}

// txnPrefix starts every transaction id sent to Matrix. It must never change:
// after a restart, what may have been sent already is sent again, and the
// homeserver knows it by this id.
const txnPrefix = "hcp."

func (g *Gateway) hfcpNew(ctx context.Context, p *Portal, ev hfcp.Event) error {
	var m hfcp.Message
	if err := json.Unmarshal(ev.Data, &m); err != nil {
		return err
	}
	bridgeDevice := g.st.BridgeDevice()
	kl, err := g.st.LinkByMsg(ctx, m.ID)
	if err != nil {
		return err
	}
	known := kl != nil
	// A message whose further files are still going out (below): the link
	// holds what went already.
	var ids []string
	if known {
		part, err := g.st.Marked(ctx, markPart, m.ID)
		if err != nil {
			return err
		}
		if part {
			known, ids = false, append([]string{kl.EventID}, kl.Extra...)
		}
	}
	switch {
	case known, m.Deleted:
		return nil
	case m.Origin != nil && m.Origin.Net == Net:
		return nil // came from Matrix
	case bridgeDevice != "" && m.From.Device == bridgeDevice, m.Txn != "":
		return nil // sent through this bridge: homewren shows a bridge the txn of its own sends only (§10.2)
	case m.Persist != nil && !*m.Persist:
		return nil
	case strings.HasPrefix(m.Type, "hfcp."):
		return nil // server-written messages such as calls
	}
	addr := hfcp.Bare(m.From.Addr)
	if isGhost(addr) || addr == g.bot() {
		return nil
	}
	a := g.ownerAcct()
	if a == nil {
		g.status(ctx, m.ID, "failed", g.notLoggedIn())
		return nil
	}
	// Another household member's message goes out through the owner's
	// account, labelled with their name (§10.6).
	label := ""
	if addr != g.Owner() {
		var err error
		if label, err = g.nameOf(ctx, p.ConvID, addr); err != nil {
			return err
		}
	}
	if err := g.ensureJoined(ctx, p, a); err != nil {
		return g.sendFailed(ctx, m.ID, err)
	}
	if err := g.prepareEncrypted(ctx, p, a); err != nil {
		return g.sendFailed(ctx, m.ID, err)
	}
	var reply *event.RelatesTo
	if m.ReplyTo != "" {
		rl, err := g.st.LinkByMsg(ctx, m.ReplyTo)
		if err != nil {
			return err
		}
		if rl != nil {
			reply = (&event.RelatesTo{}).SetReplyTo(id.EventID(rl.EventID))
		}
	}
	text, spans := "", []hfcp.Span(nil)
	if m.Body != nil {
		text, spans = m.Body.Text, m.Body.Spans
	} else if m.Fallback != "" {
		text = m.Fallback // extension types carry a plain text fallback
	}
	if label != "" && len(m.Files) == 0 && strings.TrimSpace(text) == "" {
		return nil
	}
	render := func(text string, spans []hfcp.Span) (string, string, []string) {
		if label != "" {
			text, spans = labelled(label, text, spans)
		}
		return format.ToMatrix(text, spans, g.mentionOut)
	}
	body, html, mentions := render(text, spans)
	link := func() *Link {
		return &Link{EventID: ids[0], Extra: ids[1:], RoomID: p.RoomID, ConvID: p.ConvID,
			MsgID: m.ID, N: m.N, Sender: a.cli.UserID.String(), Label: label, FromHFCP: true}
	}
	// notAll handles a failure on the way: a transient one is retried from
	// where it stopped; a permanent one ends the message, and its sender
	// hears whether part of it arrived.
	notAll := func(err error) error {
		if transient(err) || len(ids) == 0 {
			return g.sendFailed(ctx, m.ID, err)
		}
		if _, err := g.st.Unmark(ctx, markPart, m.ID); err != nil {
			return err
		}
		g.st.NoteLink(link())
		g.status(ctx, m.ID, "failed", fmt.Sprintf("Only %d of %d files reached Matrix; it refused the next one: %v", len(ids), len(m.Files), err))
		return nil
	}
	contents := make([]*event.MessageEventContent, len(ids), len(m.Files)+1) // what went already isn't needed
	for i, f := range m.Files {
		if i < len(ids) {
			continue
		}
		c, err := g.fileContent(ctx, p, a, f)
		if err != nil {
			return notAll(err)
		}
		// A caption (MSC2530): body is the caption, filename the name. A
		// labelled file carries the name as (or before) its caption.
		cb, ch := body, html
		if i > 0 {
			cb, ch, _ = render("", nil)
		}
		if cb != "" {
			c.Body = cb
			if ch != "" {
				c.Format, c.FormattedBody = event.FormatHTML, ch
			}
		}
		contents = append(contents, c)
	}
	if len(contents) == 0 {
		if strings.TrimSpace(body) == "" {
			return nil
		}
		c := &event.MessageEventContent{MsgType: event.MsgText, Body: body, Mentions: &event.Mentions{}}
		if html != "" {
			c.Format, c.FormattedBody = event.FormatHTML, html
		}
		for _, u := range mentions {
			c.Mentions.Add(id.UserID(u))
		}
		contents = append(contents, c)
	}
	for i, c := range contents {
		if i < len(ids) {
			continue
		}
		if i == 0 {
			c.RelatesTo = reply
		}
		txn := txnPrefix + m.ID
		if i > 0 {
			txn += ".f" + strconv.Itoa(i)
		}
		resp, err := a.cli.SendMessageEvent(ctx, id.RoomID(p.RoomID), event.EventMessage, c, mautrix.ReqSendEvent{TransactionID: txn})
		if err != nil {
			return notAll(err)
		}
		ids = append(ids, resp.EventID.String())
		if len(contents) > 1 {
			// Kept at once: the homeserver remembers a transaction only for
			// a while, and a retry must not send this file again.
			if err := g.st.MarkNow(ctx, markPart, m.ID); err != nil {
				return err
			}
			if err := g.st.PutLink(ctx, link()); err != nil {
				return err
			}
		}
	}
	if len(contents) > 1 {
		if _, err := g.st.Unmark(ctx, markPart, m.ID); err != nil {
			return err
		}
	}
	// Saved with the batch's feed position (PollHFCP): a crash before that
	// replays this message with the same txn, which the homeserver answers
	// with the same event.
	g.st.NoteLink(link())
	g.status(ctx, m.ID, "sent", "", ids[0])
	return nil
}

// sendFailed reports a permanent failure, or returns a transient one for retry.
func (g *Gateway) sendFailed(ctx context.Context, msgID string, err error) error {
	if transient(err) {
		return err
	}
	g.status(ctx, msgID, "failed", "Matrix refused it: "+err.Error())
	return nil
}

// fileContent copies an HFCP file to the account's homeserver, encrypting it
// first when the room is encrypted.
func (g *Gateway) fileContent(ctx context.Context, p *Portal, a *account, f hfcp.File) (*event.MessageEventContent, error) {
	data, err := g.hfcp.Download(ctx, f.ID)
	if err != nil {
		return nil, err
	}
	mime := f.Mime
	if mime == "" {
		mime = "application/octet-stream"
	}
	name := f.Name
	if name == "" {
		name = "file"
	}
	c := &event.MessageEventContent{Body: name, FileName: name, Info: &event.FileInfo{MimeType: mime, Size: len(data), Width: f.W, Height: f.H}}
	switch {
	case strings.HasPrefix(mime, "image/"):
		c.MsgType = event.MsgImage
	case strings.HasPrefix(mime, "video/"):
		c.MsgType = event.MsgVideo
	case strings.HasPrefix(mime, "audio/"):
		c.MsgType = event.MsgAudio
	default:
		c.MsgType = event.MsgFile
	}
	upType := mime
	var ef *attachment.EncryptedFile
	if p.Encrypted {
		ef = attachment.NewEncryptedFile()
		ef.EncryptInPlace(data)
		upType = "application/octet-stream"
	}
	up, err := a.cli.UploadMedia(ctx, mautrix.ReqUploadMedia{ContentBytes: data, ContentType: upType, FileName: name})
	if err != nil {
		return nil, err
	}
	if ef != nil {
		c.File = &event.EncryptedFileInfo{EncryptedFile: *ef, URL: up.ContentURI.CUString()}
	} else {
		c.URL = up.ContentURI.CUString()
	}
	return c, nil
}

// prepareEncrypted makes sure, before anything is sent into an encrypted
// room, that the account's state store knows the room is encrypted (so the
// send is never plaintext) and knows its members (so the room key reaches
// every device). The /sync that would teach it both may not have run yet,
// and a store moved from an external gateway may know only some members. A
// room key made for a list that wasn't complete isn't used again.
func (g *Gateway) prepareEncrypted(ctx context.Context, p *Portal, a *account) error {
	if !p.Encrypted || a.cli.Crypto == nil || a.cli.StateStore == nil {
		return nil
	}
	room := id.RoomID(p.RoomID)
	if enc, err := a.cli.StateStore.IsEncrypted(ctx, room); err != nil {
		return err
	} else if !enc {
		if err := a.cli.StateStore.SetEncryptionEvent(ctx, room, &event.EncryptionEventContent{Algorithm: id.AlgorithmMegolmV1}); err != nil {
			return err
		}
	}
	if done, err := a.cli.StateStore.HasFetchedMembers(ctx, room); err != nil || done {
		return err // complete, and kept so by /sync
	}
	if err := a.helper.Machine().CryptoStore.RemoveOutboundGroupSession(ctx, room); err != nil {
		return err
	}
	return g.fetchMembers(ctx, a, room)
}

// fetchMembers fetches a room's whole member list into the state store.
func (g *Gateway) fetchMembers(ctx context.Context, a *account, room id.RoomID) error {
	var resp struct {
		Chunk []*event.Event `json:"chunk"`
	}
	if _, err := a.cli.MakeRequest(ctx, http.MethodGet, a.cli.BuildClientURL("v3", "rooms", room, "members"), nil, &resp); err != nil {
		return fmt.Errorf("fetching the room's members: %w", err)
	}
	var members []*event.Event
	self := false
	for _, evt := range cleanEvents(resp.Chunk) {
		if evt.Type.Type != event.StateMember.Type || evt.StateKey == nil {
			continue
		}
		evt.Type.Class = event.StateEventType
		if err := evt.Content.ParseRaw(evt.Type); err != nil && !errors.Is(err, event.ErrContentAlreadyParsed) {
			return fmt.Errorf("the homeserver's member list can't be read: %w", errRetry)
		}
		self = self || *evt.StateKey == a.cli.UserID.String() && evt.Content.AsMember().Membership == event.MembershipJoin
		members = append(members, evt)
	}
	if !self {
		return fmt.Errorf("the homeserver's member list leaves out this account: %w", errRetry)
	}
	return a.cli.StateStore.ReplaceCachedMembers(ctx, room, members)
}

// ensureJoined makes sure the owner's account is in the room.
func (g *Gateway) ensureJoined(ctx context.Context, p *Portal, a *account) error {
	if a.cli.StateStore != nil {
		if m, err := a.cli.StateStore.GetMember(ctx, id.RoomID(p.RoomID), a.cli.UserID); err == nil && m != nil && m.Membership == event.MembershipJoin {
			return nil
		}
	}
	done, err := g.joining(ctx, a)
	if err != nil {
		return err
	}
	defer done()
	_, err = a.cli.JoinRoomByID(ctx, id.RoomID(p.RoomID))
	return err
}

// takeEcho reports (and forgets) whether a change the bridge made in homewren
// on Matrix's behalf is coming back.
func (g *Gateway) takeEcho(ctx context.Context, key string) (bool, error) {
	return g.st.Unmark(ctx, markEcho, key)
}

func (g *Gateway) hfcpEdited(ctx context.Context, p *Portal, ev hfcp.Event) error {
	var m hfcp.Message
	if err := json.Unmarshal(ev.Data, &m); err != nil {
		return err
	}
	addr := hfcp.Bare(m.From.Addr)
	echo, err := g.takeEcho(ctx, "edit:"+m.ID)
	if err != nil || echo || isGhost(addr) || addr == g.bot() || m.Deleted || m.Body == nil || len(m.Files) > 0 {
		return err // file captions aren't edited on Matrix
	}
	l, err := g.st.LinkByMsg(ctx, m.ID)
	if err != nil || l == nil {
		return err
	}
	a := g.ownerAcct()
	if a == nil || l.Sender != a.cli.UserID.String() {
		return nil
	}
	if err := g.prepareEncrypted(ctx, p, a); err != nil {
		return err
	}
	text, spans := m.Body.Text, m.Body.Spans
	if addr != g.Owner() { // relayed for another household member: keep the label
		label := l.Label
		if label == "" {
			if label, err = g.nameOf(ctx, p.ConvID, addr); err != nil {
				return err
			}
		}
		text, spans = labelled(label, text, spans)
	}
	body, html, mentions := format.ToMatrix(text, spans, g.mentionOut)
	nc := &event.MessageEventContent{MsgType: event.MsgText, Body: body, Mentions: &event.Mentions{}}
	if html != "" {
		nc.Format, nc.FormattedBody = event.FormatHTML, html
	}
	for _, u := range mentions {
		nc.Mentions.Add(id.UserID(u))
	}
	c := &event.MessageEventContent{MsgType: event.MsgText, Body: "* " + body, NewContent: nc,
		RelatesTo: (&event.RelatesTo{}).SetReplace(id.EventID(l.EventID)), Mentions: &event.Mentions{}}
	if html != "" {
		c.Format, c.FormattedBody = event.FormatHTML, "* "+html
	}
	resp, err := a.cli.SendMessageEvent(ctx, id.RoomID(p.RoomID), event.EventMessage, c,
		mautrix.ReqSendEvent{TransactionID: txnPrefix + "e." + strconv.FormatInt(ev.Seq, 10)})
	if err != nil {
		return err
	}
	return g.st.AddEdit(ctx, l, resp.EventID.String())
}

func (g *Gateway) hfcpDeleted(ctx context.Context, p *Portal, ev hfcp.Event) error {
	var m hfcp.Message
	if err := json.Unmarshal(ev.Data, &m); err != nil {
		return err
	}
	echo, err := g.takeEcho(ctx, "del:"+m.ID)
	if err != nil || echo {
		return err
	}
	l, err := g.st.LinkByMsg(ctx, m.ID)
	if err != nil || l == nil {
		return err
	}
	// The owner's account redacts: its own events (the owner's messages and
	// those relayed labelled), and someone else's where it has the power to.
	a := g.ownerAcct()
	if a == nil {
		return nil
	}
	targets := append([]string{l.EventID}, l.Extra...)
	targets = append(targets, l.Edits...)
	for _, t := range targets {
		_, err := a.cli.RedactEvent(ctx, id.RoomID(p.RoomID), id.EventID(t),
			mautrix.ReqRedact{TxnID: txnPrefix + "d." + shortHash(t), Reason: "Deleted in HFCP"})
		if err != nil {
			if transient(err) {
				return err
			}
			g.log.Warn("redacting on Matrix failed", "event", t, "err", err)
		}
	}
	return nil
}

// hfcpReaction relays the owner's reactions. Other household members'
// reactions are dropped: a Matrix reaction can't carry a label, and sending
// it as the owner's would put words in the owner's mouth.
func (g *Gateway) hfcpReaction(ctx context.Context, p *Portal, ev hfcp.Event, added bool) error {
	var rd hfcp.ReactionData
	if err := json.Unmarshal(ev.Data, &rd); err != nil {
		return err
	}
	addr := hfcp.Bare(rd.Addr)
	if addr != g.Owner() {
		return nil
	}
	sign := "react-"
	if added {
		sign = "react+"
	}
	echo, err := g.takeEcho(ctx, sign+rd.Message+"|"+rd.Key+"|"+addr)
	if err != nil || echo {
		return err
	}
	l, err := g.st.LinkByMsg(ctx, rd.Message)
	if err != nil || l == nil {
		return err
	}
	r, err := g.st.ReactionFor(ctx, rd.Message, rd.Key, addr)
	if err != nil {
		return err
	}
	a := g.ownerAcct()
	if a == nil {
		return nil
	}
	if !added {
		if r == nil {
			return nil
		}
		if _, err := a.cli.RedactEvent(ctx, id.RoomID(p.RoomID), id.EventID(r.EventID),
			mautrix.ReqRedact{TxnID: txnPrefix + "u." + strconv.FormatInt(ev.Seq, 10)}); err != nil {
			return err
		}
		return g.st.DeleteReaction(ctx, r.EventID)
	}
	if r != nil {
		return nil
	}
	content := &event.ReactionEventContent{RelatesTo: event.RelatesTo{Type: event.RelAnnotation, EventID: id.EventID(l.EventID), Key: rd.Key}}
	evType, payload := event.EventReaction, any(content)
	if p.Encrypted {
		// mautrix-go sends reactions in the clear even in encrypted rooms;
		// encrypt them here, and keep the emoji out of the cleartext
		// relation (the server only needs the event it relates to).
		if err := g.prepareEncrypted(ctx, p, a); err != nil {
			return err
		}
		enc, err := a.cli.Crypto.Encrypt(ctx, id.RoomID(p.RoomID), event.EventReaction, content)
		if err != nil {
			return err
		}
		if enc.RelatesTo != nil {
			enc.RelatesTo.Key = ""
		}
		evType, payload = event.EventEncrypted, enc
	}
	resp, err := a.cli.SendMessageEvent(ctx, id.RoomID(p.RoomID), evType, payload,
		mautrix.ReqSendEvent{TransactionID: txnPrefix + "r." + strconv.FormatInt(ev.Seq, 10)})
	if err != nil {
		return err
	}
	return g.st.PutReaction(ctx, &Reaction{EventID: resp.EventID.String(), RoomID: p.RoomID, MsgID: rd.Message, Key: rd.Key, Addr: addr, Sender: a.cli.UserID.String()})
}

// hfcpRead relays the owner's read marker as a Matrix read receipt.
func (g *Gateway) hfcpRead(ctx context.Context, p *Portal, ev hfcp.Event) error {
	var rd hfcp.ReadData
	if err := json.Unmarshal(ev.Data, &rd); err != nil {
		return err
	}
	if hfcp.Bare(rd.Addr) != g.Owner() {
		return nil
	}
	a := g.ownerAcct()
	if a == nil {
		return nil
	}
	l, err := g.st.LatestLinkUpTo(ctx, p.ConvID, rd.N)
	if err != nil || l == nil {
		return err
	}
	return a.cli.SendReceipt(ctx, id.RoomID(p.RoomID), id.EventID(l.EventID), event.ReceiptTypeRead, nil)
}

func (g *Gateway) hfcpMember(ctx context.Context, p *Portal, ev hfcp.Event, added bool) error {
	var md hfcp.MemberData
	if err := json.Unmarshal(ev.Data, &md); err != nil {
		return err
	}
	addr := hfcp.Bare(md.Addr)
	if addr == g.bot() || added == p.Members[addr] {
		return nil // already mirrored (or our own change coming back)
	}
	if added {
		p.Members[addr] = true
	} else {
		delete(p.Members, addr)
	}
	if err := g.st.SavePortal(ctx, p); err != nil {
		return err
	}
	room := id.RoomID(p.RoomID)
	a := g.ownerAcct()
	switch {
	case a == nil:
		return nil
	case isGhost(addr):
		uid := ""
		if gh := g.st.GhostByAddr(addr); gh != nil {
			uid = gh.UserID
		}
		if uid == "" {
			return nil
		}
		var err error
		if added {
			_, err = a.cli.InviteUser(ctx, room, &mautrix.ReqInviteUser{UserID: id.UserID(uid)})
		} else {
			_, err = a.cli.KickUser(ctx, room, &mautrix.ReqKickUser{UserID: id.UserID(uid), Reason: "Removed in HFCP"})
		}
		if err != nil {
			return err
		}
	case addr == g.Owner():
		if added {
			if err := g.ensureJoined(ctx, p, a); err != nil {
				return err
			}
		} else if _, err := a.cli.LeaveRoom(ctx, room); err != nil {
			return err
		}
	default:
		// Another household member, added by the owner: nothing changes on
		// Matrix. Their messages go out through the owner's account,
		// labelled (§10.6).
		return nil
	}
	return g.refreshServers(ctx, p)
}

func (g *Gateway) hfcpConvUpdated(ctx context.Context, p *Portal, ev hfcp.Event) error {
	var c hfcp.Conversation
	if err := json.Unmarshal(ev.Data, &c); err != nil {
		return err
	}
	if p.Direct || c.Title == p.Title {
		return nil
	}
	p.Title = c.Title
	if err := g.st.SavePortal(ctx, p); err != nil {
		return err
	}
	a := g.ownerAcct()
	if a == nil {
		return nil
	}
	_, err := a.cli.SendStateEvent(ctx, id.RoomID(p.RoomID), event.StateRoomName, "", &event.RoomNameEventContent{Name: c.Title})
	return err
}

// StartDirect opens a Matrix DM between the owner's account and a remote
// Matrix user, and its HFCP portal, or returns the one that exists.
func (g *Gateway) StartDirect(ctx context.Context, remote id.UserID) (string, error) {
	g.mu.Lock()
	defer g.mu.Unlock()
	a := g.ownerAcct()
	if a == nil {
		return "", errNoAccount
	}
	return g.openDirect(ctx, a, remote, "", "")
}

// openDirect finds the owner's direct portal with remote or creates one: a
// new encrypted DM room that invites them. openID is the bridge.open
// request it answers, if any: the owner asked for this chat, so homewren
// doesn't apply their rules for strangers (§10.5). Callers hold g.mu.
func (g *Gateway) openDirect(ctx context.Context, a *account, remote id.UserID, displayName, openID string) (string, error) {
	ghost, err := g.ensureGhost(ctx, nil, "", remote, displayName)
	if err != nil {
		return "", err
	}
	owner := g.Owner()
	for _, p := range g.st.Portals() {
		if p.Direct && p.Request == "" && p.Members[ghost] {
			return p.ConvID, nil
		}
	}
	req := &mautrix.ReqCreateRoom{Preset: "trusted_private_chat", IsDirect: true, Invite: []id.UserID{remote},
		InitialState: []*event.Event{{
			Type:    event.StateEncryption,
			Content: event.Content{Parsed: &event.EncryptionEventContent{Algorithm: id.AlgorithmMegolmV1}},
		}}}
	resp, err := a.cli.CreateRoom(ctx, req)
	if err != nil {
		return "", err
	}
	conv, err := g.hfcp.CreatePortal(ctx, hfcp.PortalRequest{Type: "direct", Members: []string{owner, ghost}, RemoteID: resp.RoomID.String(), Open: openID})
	if err != nil {
		return "", err
	}
	p := &Portal{RoomID: resp.RoomID.String(), ConvID: conv.ID, Owner: owner, Direct: true, Encrypted: true,
		Members: map[string]bool{owner: true, ghost: true}, Created: time.Now().UnixMilli()}
	mu := g.roomLock(p.RoomID)
	mu.Lock()
	defer mu.Unlock()
	if err := g.st.SavePortal(ctx, p); err != nil {
		return "", err
	}
	return conv.ID, g.refreshServers(ctx, p)
}
