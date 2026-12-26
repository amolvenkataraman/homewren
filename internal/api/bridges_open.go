// SPDX-License-Identifier: AGPL-3.0-or-later

package api

// Opening a bridged chat from HFCP (spec §10.5). A person types
// "<net>/<text>" in New chat; the "/" belongs to their own bridge for that
// network. POST /conversations {target} writes bridge.open to the bridge's
// feed and waits, up to 20 seconds, for the bridge to answer with
// POST /bridge/opens/{id}: the portal it opened, or an error the person
// sees. Waiting is in memory: homewren is one process, and a request lost to a
// restart is simply answered bridge.offline (the bridge's answer then gets
// not_found, which it ignores).

import (
	"net/http"
	"strings"
	"time"
	"unicode/utf8"

	"homewren/internal/herr"
	"homewren/internal/ids"
	"homewren/internal/store"
)

// defaultOpenTimeout is how long a person's open-chat request waits for
// their bridge (spec §10.5: 20 seconds).
const defaultOpenTimeout = 20 * time.Second

// SetBridgeOpenTimeout changes how long open-chat waits for a bridge
// (tests use a short one).
func (s *Server) SetBridgeOpenTimeout(d time.Duration) { s.openTimeout = d }

// splitTarget parses "<net>/<text>" as typed: the network code (any case)
// and the text after the first "/", exactly as typed (opaque, §10.5).
func splitTarget(raw string) (net, text string, ok bool) {
	t := strings.TrimSpace(raw)
	net, text, ok = strings.Cut(t, "/")
	net = strings.ToLower(net)
	if !ok || !ids.ValidNet(net) || text == "" || utf8.RuneCountInString(text) > ids.MaxBridgedID || !utf8.ValidString(text) {
		return "", "", false
	}
	return net, text, true
}

// errNoBridge is bridge.none for a network.
func errNoBridge(net string) *herr.Error {
	return herr.New(herr.BridgeNone, noBridgeText(net))
}

func noBridgeText(net string) string {
	return "You have no " + store.NetLabel(net, nil) + " bridge. Set one up in Settings › Bridges."
}

// openBridged is POST /conversations {target}: ask the person's bridge for
// the network to open the chat, and answer with the portal.
func (s *Server) openBridged(w http.ResponseWriter, r *http.Request, target string) {
	p := principal(r)
	if p.Bridge != nil || p.ActAs || p.Bot != nil {
		herr.Write(w, herr.Forbiddenf("Only people open bridged chats."))
		return
	}
	me := p.User
	net, text, ok := splitTarget(target)
	if !ok {
		herr.Write(w, herr.BadRequestf("Type the network, a slash and who to reach, such as matrix/bob:matrix.org (1 to 200 characters after the slash)."))
		return
	}
	b := s.st.BridgeOfOwner(me.ID, net)
	shared := false
	if b == nil {
		// Someone allowed on another person's line opens a calls-only chat (§10.11).
		b = s.st.SharedBridge(me.ID, net)
		shared = b != nil
	}
	if b == nil {
		herr.Write(w, errNoBridge(net))
		return
	}
	if e := b.UseErr(); e != nil {
		herr.Write(w, e)
		return
	}
	ctx := r.Context()
	if reach, err := s.st.UserReach(ctx, me.ID); err != nil {
		herr.Write(w, err)
		return
	} else if reach != store.ReachOpen {
		herr.Write(w, store.ErrReach("Your account can only talk to "+store.ReachName(reach)+", so it can't use bridges."))
		return
	}
	if err := s.st.ChildMayContact(ctx, me.ID, net+"/"+text); err != nil { // spec §6.13
		herr.Write(w, err)
		return
	}
	if err := s.st.CheckNew(ctx, me.ID, net+"/"+text); err != nil { // spec §6.15
		herr.Write(w, err)
		return
	}
	timeout := s.openTimeout
	if timeout <= 0 {
		timeout = defaultOpenTimeout
	}
	req := store.OpenRequest{ID: ids.New(ids.Open), Target: text, Addr: net + "/" + text, By: me.Addr, Shared: shared,
		ExpiresAt: time.Now().Add(timeout).UTC().Truncate(time.Second)}
	wait := s.st.WaitOpen(req.ID, b.ID)
	defer s.st.DoneOpen(req.ID)
	if _, err := s.st.AskBridgeOpen(ctx, b, req); err != nil {
		herr.Write(w, err)
		return
	}
	s.hub.Wake(b.UserID)
	t := time.NewTimer(timeout)
	defer t.Stop()
	select {
	case a := <-wait:
		if a.Err != nil {
			herr.Write(w, a.Err)
			return
		}
		if shared {
			var err error
			if a.Conv, err = s.st.OpenedShared(ctx, b, me, a.Addr); err != nil {
				herr.Write(w, err)
				return
			}
			s.notify(ctx, a.Conv)
		}
		c, err := s.st.GetConversation(ctx, me.ID, a.Conv)
		if err != nil {
			herr.Write(w, err)
			return
		}
		writeJSON(w, http.StatusOK, c)
	case <-t.C:
		herr.Write(w, herr.New(herr.BridgeOffline, "Your "+b.Name+" bridge didn't answer. It may be offline; try again later."))
	case <-ctx.Done():
	}
}

// openErrors are the codes a bridge may answer bridge.open with (§10.5).
var openErrors = map[string]bool{herr.BridgeNotFound: true, herr.BridgeNotAllowed: true, herr.BridgeUnreachable: true,
	herr.BadRequest: true, store.CodeReachDenied: true}

// bridgeOpened is POST /bridge/opens/{id}: the bridge's answer to
// bridge.open, {conv} or {error: {code, message}}.
func (s *Server) bridgeOpened(w http.ResponseWriter, r *http.Request, b *store.Bridge) {
	id := r.PathValue("id")
	if !ids.ValidOpen(id) {
		herr.Write(w, herr.NotFoundf("no such request"))
		return
	}
	var req struct {
		Conv  string `json:"conv"`
		Addr  string `json:"addr"` // a shared request's answer (§10.11)
		Error *struct {
			Code    string `json:"code"`
			Message string `json:"message"`
		} `json:"error"`
	}
	if err := readJSON(w, r, &req); err != nil {
		herr.Write(w, err)
		return
	}
	if !s.st.OpenWaiting(id, b.ID) {
		herr.Write(w, herr.NotFoundf("no such request, or it expired"))
		return
	}
	var a store.OpenAnswer
	switch {
	case req.Error != nil && req.Conv == "":
		if !openErrors[req.Error.Code] {
			herr.Write(w, herr.BadRequestf("error.code is bridge.not_found, bridge.not_allowed, bridge.unreachable, bad_request or reach.denied"))
			return
		}
		msg := strings.TrimSpace(req.Error.Message)
		if msg == "" || utf8.RuneCountInString(msg) > 500 {
			msg = "Your " + b.Name + " bridge couldn't open that chat."
		}
		a.Err = herr.New(req.Error.Code, msg)
		if req.Error.Code == store.CodeReachDenied {
			a.Err = store.ErrReach(msg)
		}
	case req.Error == nil && req.Conv != "":
		if err := s.st.OpenedPortal(r.Context(), b, req.Conv); err != nil {
			herr.Write(w, err)
			return
		}
		a.Conv = req.Conv
	case req.Error == nil && req.Addr != "": // a shared request: someone on its network
		if _, isOwner, err := s.st.ActAsTarget(r.Context(), b, req.Addr); err != nil || isOwner {
			herr.Write(w, herr.BadRequestf("addr must be someone on this bridge's network (PUT /bridge/users first)"))
			return
		}
		a.Addr = req.Addr
	default:
		herr.Write(w, herr.BadRequestf("answer with conv, addr or error"))
		return
	}
	if !s.st.AnswerOpen(id, b.ID, a) {
		herr.Write(w, herr.NotFoundf("no such request, or it expired"))
		return
	}
	w.WriteHeader(http.StatusNoContent)
}
