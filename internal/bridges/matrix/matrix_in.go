// SPDX-License-Identifier: AGPL-3.0-or-later

package matrix

import (
	"context"
	"strings"
	"time"

	"maunium.net/go/mautrix"
	"maunium.net/go/mautrix/event"
	"maunium.net/go/mautrix/id"

	"homewren/internal/bridges/hfcp"
	"homewren/internal/bridges/matrix/format"
	"homewren/internal/bridges/matrix/mxid"
)

// This file handles what arrives from Matrix (one account's /sync) and
// writes it to homewren. Writes carry txn "mx:<event ID>" and origin.remote_id,
// so a replayed batch never duplicates anything.

func (g *Gateway) onMatrixEvent(a *account) mautrix.EventHandler {
	return func(ctx context.Context, evt *event.Event) {
		if evt.Type == event.EventEncrypted {
			return // the crypto helper decrypts it (keys.go)
		}
		if err := g.handleMatrix(ctx, a, evt); err != nil {
			if transient(err) {
				record(ctx, err)
				return
			}
			g.log.Warn("bridging a Matrix event failed", "event", evt.ID, "type", evt.Type.Type, "err", err)
		}
	}
}

func (g *Gateway) handleMatrix(ctx context.Context, a *account, evt *event.Event) error {
	src := evt.Mautrix.EventSource
	switch {
	case src&event.SourcePresence != 0:
		if evt.Type == event.EphemeralEventPresence {
			return g.onPresence(ctx, a, evt)
		}
		return nil
	case src&event.SourceInvite != 0:
		return nil // after the batch, in onInvites
	case src&event.SourceEphemeral != 0:
		if evt.Type == event.EphemeralEventReceipt {
			return g.onReceipt(ctx, evt)
		}
		return nil // typing: no bridge API in §10 yet
	case src&event.SourceJoin != 0 && src&event.SourceTimeline != 0:
	default:
		return nil
	}
	if evt.ID == "" {
		return nil
	}
	p := g.st.Portal(evt.RoomID.String())
	if p == nil {
		return nil
	}
	mu := g.roomLock(p.RoomID)
	mu.Lock()
	defer mu.Unlock()
	if seen, err := g.st.Seen(ctx, evt.ID.String()); err != nil || seen {
		return err
	}
	// Our own device's echo: the server marks it with our transaction ID.
	if evt.Sender == a.cli.UserID && evt.Unsigned.TransactionID != "" {
		return g.markHandled(evt.ID)
	}
	if evt.Timestamp < p.Created && evt.Type != event.StateMember {
		return g.markHandled(evt.ID) // history from before the portal (spec §10.6: joined history)
	}
	var err error
	switch evt.Type {
	case event.StateMember:
		err = g.onMember(ctx, a, p, evt)
	case event.EventMessage, event.EventSticker:
		err = g.onMessage(ctx, a, p, evt)
	case event.EventReaction:
		err = g.onReaction(ctx, a, p, evt)
	case event.EventRedaction:
		err = g.onRedaction(ctx, a, p, evt)
	case event.StateRoomName:
		err = g.onRoomName(ctx, a, p, evt)
	case event.StateEncryption:
		if !p.Encrypted {
			p.Encrypted = true
			if err = g.st.SavePortal(ctx, p); err == nil {
				err = g.refreshServers(ctx, p) // the lock follows the room's encryption (§10.7)
			}
		}
	}
	if err != nil {
		if transient(err) {
			return err
		}
		g.log.Warn("bridging a Matrix event failed", "event", evt.ID, "type", evt.Type.Type, "err", err)
	}
	return g.markHandled(evt.ID)
}

// markHandled notes that a Matrix event was handled. The note is saved with
// the /sync position at the end of the batch: a crash before that replays
// the batch, and every handler is safe to replay.
func (g *Gateway) markHandled(ev id.EventID) error {
	g.st.Note(markEvent, ev.String())
	return nil
}

// ensureGhost provisions a remote Matrix user as a bridged HFCP user (§10.3)
// and returns their address, "matrix/<localpart>:<server>" in lowercase, with
// the exact Matrix ID as remote_id. displayName "" keeps the known one.
func (g *Gateway) ensureGhost(ctx context.Context, a *account, room id.RoomID, userID id.UserID, displayName string) (string, error) {
	known := g.st.Ghost(userID.String())
	if known != nil && (displayName == "" || displayName == known.DisplayName) {
		return known.Addr, nil
	}
	addr, err := mxid.Addr(userID.String())
	if err != nil {
		return "", err
	}
	if known != nil {
		addr = known.Addr
	}
	if displayName == "" && known == nil && a != nil && room != "" {
		var mc event.MemberEventContent
		if err := a.cli.StateEvent(ctx, room, event.StateMember, userID.String(), &mc); err == nil {
			displayName = mc.Displayname
		}
	}
	if displayName == "" {
		if known != nil {
			displayName = known.DisplayName
		} else {
			displayName, _, _ = mxid.Split(userID.String())
		}
	}
	req := hfcp.BridgedUserRequest{DisplayName: displayName, RemoteID: userID.String(), Remote: userID.String()}
	u, err := g.hfcp.PutBridgedUser(ctx, addr, req)
	if hfcp.IsCode(err, "conflict.username") {
		// Another address already has this Matrix ID (homewren kept a "~2" one
		// when two IDs differed only in case, §10.9): use that one.
		if u, err = g.hfcp.BridgedUserByRemoteID(ctx, userID.String()); err == nil && u.Addr != "" {
			addr = hfcp.Bare(u.Addr)
			_, err = g.hfcp.PutBridgedUser(ctx, addr, req)
		}
	}
	if err != nil {
		return "", err
	}
	return addr, g.st.SaveGhost(ctx, &Ghost{UserID: userID.String(), Addr: addr, DisplayName: displayName})
}

// actor returns the HFCP address that a Matrix sender acts as: the owner
// (their own account, used from another device) or a bridged user. The
// second result is false when the sender can't be bridged. Callers hold
// the portal's lock.
func (g *Gateway) actor(ctx context.Context, a *account, p *Portal, sender id.UserID) (string, bool, error) {
	if sender == a.cli.UserID {
		return g.Owner(), true, nil
	}
	ghost, err := g.ensureGhost(ctx, a, id.RoomID(p.RoomID), sender, "")
	if err != nil {
		return "", false, err
	}
	if !p.Members[ghost] {
		if err := g.addMember(ctx, p, ghost); err != nil {
			return "", false, err
		}
	}
	return ghost, true, nil
}

// addMember adds a bridged user to a portal. Callers hold the portal's lock.
func (g *Gateway) addMember(ctx context.Context, p *Portal, addr string) error {
	if err := g.hfcp.AddMember(ctx, p.ConvID, p.Owner, addr); err != nil {
		return err
	}
	p.Members[addr] = true
	if err := g.st.SavePortal(ctx, p); err != nil {
		return err
	}
	return g.refreshServers(ctx, p)
}

func (g *Gateway) removeMember(ctx context.Context, p *Portal, actAs, addr string) error {
	if err := g.hfcp.RemoveMember(ctx, p.ConvID, actAs, addr); err != nil && !hfcp.IsCode(err, "not_found") {
		return err
	}
	delete(p.Members, addr)
	if err := g.st.SavePortal(ctx, p); err != nil {
		return err
	}
	return g.refreshServers(ctx, p)
}

// invite is a Matrix invitation to the owner's account, as its stripped
// state described it.
type invite struct {
	Inviter   string
	Direct    bool
	Name      string
	Encrypted bool
	TS        int64
}

// inviteOf reads an invitation from a room's stripped state (rooms.invite in
// /sync). ok is false if it isn't an invite for a.
func inviteOf(a *account, events []*event.Event) (*invite, bool) {
	inv := &invite{}
	ok := false
	for _, evt := range events {
		if evt.Content.Parsed == nil {
			_ = evt.Content.ParseRaw(evt.Type)
		}
		switch evt.Type {
		case event.StateMember:
			if evt.GetStateKey() == a.cli.UserID.String() && evt.Content.AsMember().Membership == event.MembershipInvite {
				inv.Inviter, inv.Direct, inv.TS, ok = evt.Sender.String(), evt.Content.AsMember().IsDirect, evt.Timestamp, true
			}
		case event.StateRoomName:
			inv.Name = evt.Content.AsRoomName().Name
		case event.StateEncryption:
			inv.Encrypted = evt.Content.AsEncryption().Algorithm != ""
		}
	}
	return inv, ok && inv.Inviter != ""
}

// onInvites handles the invitations in one /sync response, after its other
// events: each becomes a portal.
func (g *Gateway) onInvites(ctx context.Context, a *account, resp *mautrix.RespSync) error {
	for room, ir := range resp.Rooms.Invite {
		inv, ok := inviteOf(a, ir.State.Events)
		if !ok {
			continue
		}
		err := func() error {
			g.mu.Lock()
			defer g.mu.Unlock()
			return g.guard("an invitation", func() error { return g.onInvite(ctx, a, room, inv) })
		}()
		if err != nil {
			if transient(err) {
				return err
			}
			g.log.Warn("handling a Matrix invitation failed", "room", room, "err", err)
		}
	}
	return g.finishJoins(ctx, a)
}

// finishJoins joins the rooms onInvite accepted. A join that fails, or that
// a restart cuts short, is done again from the start by the next round, so a
// portal never stays without its members, name, encryption and servers.
func (g *Gateway) finishJoins(ctx context.Context, a *account) error {
	if a.joined {
		return nil
	}
	rooms, err := g.st.MarkedKeys(ctx, markJoin)
	if err != nil {
		return err
	}
	for _, room := range rooms {
		err := g.guard("joining a room", func() error {
			g.mu.Lock()
			defer g.mu.Unlock()
			mu := g.roomLock(room)
			mu.Lock()
			defer mu.Unlock()
			p := g.st.Portal(room)
			if p == nil || p.Request != "" {
				return nil
			}
			return g.joinPortal(ctx, a, p)
		})
		if err != nil {
			if transient(err) {
				return err
			}
			g.log.Warn("joining a Matrix room failed", "room", room, "err", err)
		}
		if _, err := g.st.Unmark(ctx, markJoin, room); err != nil {
			return err
		}
	}
	a.joined = true
	return nil
}

// joinLater marks an accepted invitation for finishJoins.
func (g *Gateway) joinLater(ctx context.Context, a *account, room string) error {
	a.joined = false
	return g.st.MarkNow(ctx, markJoin, room)
}

// onInvite handles an invitation to the owner's account. The portal is
// created with invited_by, so the owner's contact rules decide (spec
// §10.4): a normal portal (the account joins next, finishJoins), a request they
// accept or decline in HFCP (the account joins only after accepting), or a
// refusal (the invitation is left unanswered). Callers hold g.mu.
func (g *Gateway) onInvite(ctx context.Context, a *account, room id.RoomID, inv *invite) error {
	if refused, err := g.st.Marked(ctx, markInvite, room.String()); err != nil || refused {
		return err
	}
	if p := g.st.Portal(room.String()); p != nil {
		if p.Request != "" {
			return nil
		}
		return g.joinLater(ctx, a, p.RoomID)
	}
	ghost, err := g.ensureGhost(ctx, nil, room, id.UserID(inv.Inviter), "")
	if err != nil {
		return err
	}
	owner := g.Owner()
	req := hfcp.PortalRequest{Type: "group", Title: inv.Name, Members: []string{owner, ghost}, RemoteID: room.String(), InvitedBy: ghost}
	if inv.Direct {
		req.Type, req.Title = "direct", ""
	}
	conv, err := g.hfcp.CreatePortal(ctx, req)
	if hfcp.IsCode(err, "reach.denied") {
		// The owner's rules refuse this stranger. As in HFCP, the sender
		// learns nothing: the invitation is left unanswered, not rejected.
		g.log.Info("the owner's contact rules refuse this invitation", "room", room, "inviter", inv.Inviter)
		return g.st.MarkNow(ctx, markInvite, room.String())
	}
	if err != nil {
		return err
	}
	created := inv.TS
	if created == 0 {
		created = time.Now().UnixMilli()
	}
	p := &Portal{RoomID: room.String(), ConvID: conv.ID, Owner: owner, Direct: req.Type == "direct",
		Encrypted: inv.Encrypted, Title: req.Title, Members: map[string]bool{owner: true, ghost: true}, Created: created,
		Request: conv.Request}
	mu := g.roomLock(p.RoomID)
	mu.Lock()
	defer mu.Unlock()
	if err := g.st.SavePortal(ctx, p); err != nil {
		return err
	}
	if p.Request != "" {
		return g.refreshServers(ctx, p) // waits in the owner's Requests until they answer
	}
	return g.joinLater(ctx, a, p.RoomID)
}

// joinPortal joins a's account to a portal's room and brings the HFCP side
// up to date with the room: its members, name and encryption. Callers hold
// the portal's lock.
func (g *Gateway) joinPortal(ctx context.Context, a *account, p *Portal) error {
	room := id.RoomID(p.RoomID)
	done, err := g.joining(ctx, a) // offline until the room's servers are reported
	if err != nil {
		return err
	}
	defer done()
	if _, err := a.cli.JoinRoomByID(ctx, room); err != nil {
		return err
	}
	members, err := a.cli.JoinedMembers(ctx, room)
	if err != nil {
		return err
	}
	var name event.RoomNameEventContent
	if a.cli.StateEvent(ctx, room, event.StateRoomName, "", &name) == nil && !p.Direct && name.Name != "" && name.Name != p.Title {
		if err := g.hfcp.SetTitle(ctx, p.ConvID, p.Owner, name.Name); err != nil {
			return err
		}
		p.Title = name.Name
		if err := g.st.SavePortal(ctx, p); err != nil {
			return err
		}
	}
	var enc event.EncryptionEventContent
	if !p.Encrypted && a.cli.StateEvent(ctx, room, event.StateEncryption, "", &enc) == nil && enc.Algorithm != "" {
		p.Encrypted = true
		if err := g.st.SavePortal(ctx, p); err != nil {
			return err
		}
	}
	for uid, m := range members.Joined {
		if uid == a.cli.UserID {
			continue
		}
		ghost, err := g.ensureGhost(ctx, a, room, uid, m.DisplayName)
		if err != nil {
			return err
		}
		if !p.Members[ghost] {
			if err := g.addMember(ctx, p, ghost); err != nil {
				if transient(err) {
					return err
				}
				g.log.Warn("adding a Matrix member to a portal failed", "user", uid, "err", err)
			}
		}
	}
	return g.refreshServers(ctx, p)
}

func (g *Gateway) onMember(ctx context.Context, a *account, p *Portal, evt *event.Event) error {
	target := id.UserID(evt.GetStateKey())
	mc := evt.Content.AsMember()
	if target == a.cli.UserID {
		// The owner's own account: the portal is theirs, and stays theirs
		// in HFCP whatever their account does on Matrix.
		return nil
	}
	switch mc.Membership {
	case event.MembershipJoin:
		ghost, err := g.ensureGhost(ctx, a, evt.RoomID, target, mc.Displayname)
		if err != nil {
			return err
		}
		if !p.Members[ghost] {
			return g.addMember(ctx, p, ghost)
		}
	case event.MembershipLeave, event.MembershipBan:
		ghost := ""
		if gh := g.st.Ghost(target.String()); gh != nil {
			ghost = gh.Addr
		}
		if ghost == "" || !p.Members[ghost] {
			return nil
		}
		actAs := p.Owner
		if evt.Sender == target {
			actAs = ghost // left by themselves
		}
		return g.removeMember(ctx, p, actAs, ghost)
	}
	return nil
}

// mentionIn resolves Matrix pills to HFCP addresses: the owner's account to
// the owner, remote people to their bridged users.
func (g *Gateway) mentionIn(userID string) (string, bool) {
	if sa := g.st.Account(); sa != nil && sa.UserID == userID {
		return g.Owner(), true
	}
	if gh := g.st.Ghost(userID); gh != nil {
		return gh.Addr, true
	}
	return "", false
}

// msgFor finds the HFCP message for a Matrix event: in the store, or in homewren
// by remote ID (spec §10.4) if the store doesn't know it.
func (g *Gateway) msgFor(ctx context.Context, p *Portal, ev id.EventID) (*Link, string, error) {
	if ev == "" {
		return nil, "", nil
	}
	l, err := g.st.LinkByEvent(ctx, ev.String())
	if err != nil {
		return nil, "", err
	}
	if l != nil {
		return l, l.MsgID, nil
	}
	m, err := g.hfcp.MessageByRemoteID(ctx, p.ConvID, ev.String())
	if hfcp.IsCode(err, "not_found") {
		return nil, "", nil
	}
	if err != nil {
		return nil, "", err
	}
	return nil, m.ID, nil
}

func (g *Gateway) onMessage(ctx context.Context, a *account, p *Portal, evt *event.Event) error {
	content := evt.Content.AsMessage()
	who, ok, err := g.actor(ctx, a, p, evt.Sender)
	if err != nil || !ok {
		return err
	}
	if content.RelatesTo != nil && content.RelatesTo.Type == event.RelReplace {
		return g.onEdit(ctx, p, evt, content, who)
	}
	req := hfcp.SendRequest{
		Txn:    "mx:" + evt.ID.String(),
		Type:   "msg.text",
		Sent:   hfcp.FormatTime(evt.Timestamp),
		Origin: &hfcp.Origin{Net: Net, RemoteID: evt.ID.String(), RemoteFrom: evt.Sender.String()},
	}
	replyEv := content.RelatesTo.GetReplyTo()
	if replyEv == "" {
		replyEv = content.RelatesTo.GetThreadParent() // threads become replies to their root
	}
	if _, msgID, err := g.msgFor(ctx, p, replyEv); err != nil {
		return err
	} else {
		req.ReplyTo = msgID
	}
	isReply := content.RelatesTo.GetReplyTo() != ""
	switch {
	case evt.Type == event.EventSticker || content.MsgType == event.MsgImage || content.MsgType == event.MsgFile ||
		content.MsgType == event.MsgVideo || content.MsgType == event.MsgAudio:
		f, err := g.copyMedia(ctx, a, content)
		if err != nil {
			if transient(err) {
				return err
			}
			name := content.FileName
			if name == "" {
				name = content.Body
			}
			req.Body = &hfcp.Body{Text: "[A file that couldn't be copied from Matrix: " + name + "]"}
			break
		}
		req.Type = "msg.file"
		req.Files = []hfcp.File{*f}
		if content.FileName != "" && content.Body != "" && content.Body != content.FileName {
			text, spans := format.FromMatrix(content.Body, string(content.Format), content.FormattedBody, isReply, g.mentionIn)
			req.Body = &hfcp.Body{Text: text, Spans: spans}
		}
	case content.MsgType == event.MsgLocation:
		text := strings.TrimSpace(content.Body + "\n" + content.GeoURI)
		req.Body = &hfcp.Body{Text: text}
	default:
		text, spans := format.FromMatrix(content.Body, string(content.Format), content.FormattedBody, isReply, g.mentionIn)
		if content.MsgType == event.MsgEmote {
			text = "* " + text
			for i := range spans {
				spans[i].S += 2
				spans[i].E += 2
			}
		}
		req.Body = &hfcp.Body{Text: text, Spans: spans}
	}
	if req.Type == "msg.text" && (req.Body == nil || strings.TrimSpace(req.Body.Text) == "") {
		return nil
	}
	m, err := g.sendIn(ctx, p, who, req)
	if err != nil {
		return err
	}
	// Saved with the /sync position (SyncOnce): a crash before that replays
	// the event, and its txn makes homewren return the same message.
	g.st.NoteLink(&Link{EventID: evt.ID.String(), RoomID: p.RoomID, ConvID: p.ConvID, MsgID: m.ID, N: m.N, Sender: evt.Sender.String()})
	if g.st.BridgeDevice() == "" && m.From.Device != "" {
		_ = g.st.SetBridgeDevice(ctx, m.From.Device)
	}
	return nil
}

// sendIn posts a Matrix message to homewren. The txn and origin.remote_id both
// come from the event ID, so a replay returns the original. If the replay
// differs (a file that failed to copy the first time, or an event first
// posted as undecryptable), homewren answers conflict.txn (§10.4) and the
// message already stored for that event is the answer; a placeholder for
// an undecryptable event becomes the real message by an edit. An edit can't
// add a file: a file that was undecryptable is posted as a new message, and
// the placeholder says so.
func (g *Gateway) sendIn(ctx context.Context, p *Portal, who string, req hfcp.SendRequest) (*hfcp.Message, error) {
	m, err := g.hfcp.Send(ctx, p.ConvID, who, req)
	if hfcp.IsCode(err, "conflict.txn") && req.Origin != nil {
		old, err := g.hfcp.MessageByRemoteID(ctx, p.ConvID, req.Origin.RemoteID)
		if err != nil {
			return nil, err
		}
		if old.Body != nil && (old.Body.Text == undecryptable || old.Body.Text == fileFollows) && len(req.Files) > 0 {
			return g.lateFile(ctx, p, who, req, old)
		}
		if old.Body != nil && old.Body.Text == undecryptable && req.Body != nil && req.Body.Text != undecryptable && len(req.Files) == 0 {
			if err := g.st.MarkNow(ctx, markEcho, "edit:"+old.ID); err != nil {
				return nil, err
			}
			if _, err := g.hfcp.Edit(ctx, old.ID, who, *req.Body); err != nil {
				return nil, err
			}
		}
		return old, nil
	}
	return m, err
}

// fileFollows replaces the placeholder of a file whose key came late.
const fileFollows = "[An encrypted file from Matrix. Its key arrived late, so the file is posted below as a new message.]"

// lateFile posts a file whose room key arrived after its placeholder. Its
// txn and remote ID come from the event ID too, so a replay changes nothing.
func (g *Gateway) lateFile(ctx context.Context, p *Portal, who string, req hfcp.SendRequest, placeholder *hfcp.Message) (*hfcp.Message, error) {
	org := *req.Origin
	org.RemoteID += "/file"
	req.Origin, req.Txn = &org, req.Txn+"/file"
	m, err := g.hfcp.Send(ctx, p.ConvID, who, req)
	if hfcp.IsCode(err, "conflict.txn") {
		m, err = g.hfcp.MessageByRemoteID(ctx, p.ConvID, org.RemoteID)
	}
	if err != nil || placeholder.Body.Text == fileFollows {
		return m, err
	}
	if err := g.st.MarkNow(ctx, markEcho, "edit:"+placeholder.ID); err != nil {
		return nil, err
	}
	_, err = g.hfcp.Edit(ctx, placeholder.ID, who, hfcp.Body{Text: fileFollows})
	return m, err
}

// copyMedia downloads a Matrix file (decrypting an encrypted attachment) and
// uploads it to homewren.
func (g *Gateway) copyMedia(ctx context.Context, a *account, c *event.MessageEventContent) (*hfcp.File, error) {
	uriStr := c.URL
	if c.File != nil {
		uriStr = c.File.URL
	}
	uri, err := uriStr.Parse()
	if err != nil {
		return nil, err
	}
	release := mediaSlot()
	defer release()
	data, err := a.cli.DownloadBytes(ctx, uri)
	if err != nil {
		return nil, err
	}
	if c.File != nil {
		if err := c.File.DecryptInPlace(data); err != nil {
			return nil, err
		}
	}
	mime := ""
	if c.Info != nil {
		mime = c.Info.MimeType
	}
	f, err := g.hfcp.Upload(ctx, data, mime)
	if err != nil {
		return nil, err
	}
	name := c.FileName
	if name == "" {
		name = c.Body
	}
	return &hfcp.File{ID: f.ID, Name: name}, nil
}

// mediaSlots bounds the files the whole worker copies at once (each is held
// in memory while it passes through), shared by every account.
var mediaSlots = make(chan struct{}, 4)

func mediaSlot() func() {
	mediaSlots <- struct{}{}
	return func() { <-mediaSlots }
}

func (g *Gateway) onEdit(ctx context.Context, p *Portal, evt *event.Event, content *event.MessageEventContent, who string) error {
	l, msgID, err := g.msgFor(ctx, p, content.RelatesTo.EventID)
	if err != nil || msgID == "" {
		return err
	}
	nc := content.NewContent
	if nc == nil {
		nc = &event.MessageEventContent{Body: strings.TrimPrefix(content.Body, "* ")}
	}
	text, spans := format.FromMatrix(nc.Body, string(nc.Format), nc.FormattedBody, false, g.mentionIn)
	if strings.TrimSpace(text) == "" {
		return nil
	}
	if err := g.st.MarkNow(ctx, markEcho, "edit:"+msgID); err != nil {
		return err
	}
	if _, err := g.hfcp.Edit(ctx, msgID, who, hfcp.Body{Text: text, Spans: spans}); err != nil {
		return err
	}
	if l == nil {
		return nil
	}
	return g.st.AddEdit(ctx, l, evt.ID.String())
}

func (g *Gateway) onReaction(ctx context.Context, a *account, p *Portal, evt *event.Event) error {
	rel := evt.Content.AsReaction().RelatesTo
	if rel.Type != event.RelAnnotation || rel.Key == "" {
		return nil
	}
	_, msgID, err := g.msgFor(ctx, p, rel.EventID)
	if err != nil || msgID == "" {
		return err
	}
	who, ok, err := g.actor(ctx, a, p, evt.Sender)
	if err != nil || !ok {
		return err
	}
	if err := g.st.MarkNow(ctx, markEcho, "react+"+msgID+"|"+rel.Key+"|"+who); err != nil {
		return err
	}
	if err := g.hfcp.React(ctx, msgID, rel.Key, who); err != nil {
		if hfcp.IsCode(err, "bad_request") {
			return nil // not one grapheme (custom emoji, text): HFCP can't carry it
		}
		return err
	}
	return g.st.PutReaction(ctx, &Reaction{EventID: evt.ID.String(), RoomID: p.RoomID, MsgID: msgID, Key: rel.Key, Addr: who, Sender: evt.Sender.String()})
}

func (g *Gateway) onRedaction(ctx context.Context, a *account, p *Portal, evt *event.Event) error {
	target := evt.Redacts
	if target == "" {
		target = evt.Content.AsRedaction().Redacts
	}
	r, err := g.st.Reaction(ctx, target.String())
	if err != nil {
		return err
	}
	l, err := g.st.LinkByEvent(ctx, target.String())
	if err != nil {
		return err
	}
	switch {
	case r != nil:
		if r.Sender != evt.Sender.String() {
			return nil // removing someone else's reaction: not mirrored
		}
		if err := g.st.MarkNow(ctx, markEcho, "react-"+r.MsgID+"|"+r.Key+"|"+r.Addr); err != nil {
			return err
		}
		if err := g.hfcp.Unreact(ctx, r.MsgID, r.Key, r.Addr); err != nil && !hfcp.IsCode(err, "not_found") {
			return err
		}
		return g.st.DeleteReaction(ctx, r.EventID)
	case l != nil:
		who := ""
		if l.Sender == evt.Sender.String() {
			var ok bool
			if who, ok, err = g.actor(ctx, a, p, evt.Sender); err != nil || !ok {
				return err
			}
		} else if l.Sender == a.cli.UserID.String() || l.FromHFCP {
			// A moderator redacting someone else's message. A remote
			// person's message is deleted by the bridge itself (spec §10.4,
			// moderation); a household member's message stays in HFCP.
			return nil
		}
		if err := g.st.MarkNow(ctx, markEcho, "del:"+l.MsgID); err != nil {
			return err
		}
		if err := g.hfcp.Delete(ctx, l.MsgID, who); err != nil && !hfcp.IsCode(err, "not_found") {
			return err
		}
	}
	return nil
}

func (g *Gateway) onRoomName(ctx context.Context, a *account, p *Portal, evt *event.Event) error {
	name := evt.Content.AsRoomName().Name
	if p.Direct || name == p.Title || name == "" {
		return nil
	}
	who, ok, err := g.actor(ctx, a, p, evt.Sender)
	if err != nil || !ok {
		return err
	}
	p.Title = name
	if err := g.st.SavePortal(ctx, p); err != nil {
		return err
	}
	return g.hfcp.SetTitle(ctx, p.ConvID, who, name)
}

// onReceipt moves remote people's read markers in HFCP.
func (g *Gateway) onReceipt(ctx context.Context, evt *event.Event) error {
	p := g.st.Portal(evt.RoomID.String())
	if p == nil {
		return nil
	}
	mu := g.roomLock(p.RoomID)
	mu.Lock()
	defer mu.Unlock()
	for evID, receipts := range *evt.Content.AsReceipt() {
		l, err := g.st.LinkByEvent(ctx, evID.String())
		if err != nil {
			return err
		}
		if l == nil || l.N == 0 {
			continue
		}
		for uid := range receipts[event.ReceiptTypeRead] {
			gh := g.st.Ghost(uid.String())
			if gh == nil || !p.Members[gh.Addr] {
				continue
			}
			if err := g.hfcp.Read(ctx, p.ConvID, gh.Addr, l.N); err != nil {
				return err
			}
		}
	}
	return nil
}
