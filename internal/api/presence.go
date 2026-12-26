// SPDX-License-Identifier: AGPL-3.0-or-later

package api

import (
	"context"
	"encoding/json"
	"log"
	"net/http"
	"time"

	"homewren/internal/auth"
	"homewren/internal/herr"
	"homewren/internal/hub"
)

// Presence (spec §6.12): online, idle, do not disturb or offline, among the
// people on this server (mirror.go shows it further). Live presence is in memory (hub.Presence) and
// travels as ephemeral events; only the status a person chose is stored.

// maxStatusFor is how far ahead a status's expiry may be.
const maxStatusFor = 366 * 24 * time.Hour

// loadPresence restores stored statuses and tells the store how to answer
// whether a bridge is connected.
func (s *Server) loadPresence() {
	s.st.SetBridgeLive(func(userID string) bool { return s.hub.Presence.Shown(userID).State != hub.Offline })
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	sts, err := s.st.UserStatuses(ctx)
	if err != nil {
		log.Printf("presence: loading statuses: %v", err)
		return
	}
	for _, u := range sts {
		var until time.Time
		if u.Until != nil {
			until = *u.Until
		}
		s.hub.Presence.LoadStatus(u.UserID, u.Status, until)
	}
}

// presenceIdent is whose presence a connection carries, or ok false for
// accounts that have none (bots).
func (s *Server) presenceIdent(p *auth.Principal) (hub.PresenceIdent, bool) {
	if b := s.st.BridgeOfUser(p.User.ID); b != nil {
		if b.OwnerID == "" {
			return hub.PresenceIdent{}, false
		}
		return hub.PresenceIdent{ID: b.UserID, Addr: b.User, Owner: b.OwnerID}, true
	}
	if p.User.Kind != "" || p.Bridge != nil || p.Bot != nil {
		return hub.PresenceIdent{}, false
	}
	return hub.PresenceIdent{ID: p.User.ID, Addr: p.User.Addr}, true
}

// isPerson: presence is for people; bots and bridges get forbidden.
func (s *Server) isPerson(p *auth.Principal) bool {
	return p.Bridge == nil && p.Bot == nil && p.User.Kind == "" && s.st.BridgeOfUser(p.User.ID) == nil
}

func validStatus(st string) bool {
	switch st {
	case hub.StatusAuto, hub.StatusIdle, hub.StatusDND, hub.StatusInvisible:
		return true
	}
	return false
}

func validPlatform(p string) bool {
	switch p {
	case "", "mobile", "desktop", "web":
		return true
	}
	return false
}

// setStatus validates, stores and applies a person's chosen status.
func (s *Server) setStatus(ctx context.Context, p *auth.Principal, status string, until *time.Time) (hub.Self, error) {
	if !validStatus(status) {
		return hub.Self{}, herr.BadRequestf("status is auto, idle, dnd or invisible")
	}
	if status == hub.StatusAuto {
		until = nil
	}
	if until != nil {
		if !until.After(time.Now()) {
			return hub.Self{}, herr.BadRequestf("until must be in the future")
		}
		if until.After(time.Now().Add(maxStatusFor)) {
			return hub.Self{}, herr.BadRequestf("until is at most a year ahead")
		}
		u := until.UTC().Truncate(time.Second)
		until = &u
	}
	if err := s.st.SetUserStatus(ctx, p.User.ID, status, until); err != nil {
		return hub.Self{}, err
	}
	var t time.Time
	if until != nil {
		t = *until
	}
	return s.hub.Presence.SetStatus(hub.PresenceIdent{ID: p.User.ID, Addr: p.User.Addr}, status, t), nil
}

// presence is GET /v1/presence: everyone on this server the caller may see
// who isn't offline, and the caller's own status.
func (s *Server) presence(w http.ResponseWriter, r *http.Request) {
	p := principal(r)
	if !s.isPerson(p) {
		herr.Write(w, herr.Forbiddenf("presence is for people"))
		return
	}
	writeJSON(w, 200, s.hub.Presence.Snapshot(hub.PresenceIdent{ID: p.User.ID, Addr: p.User.Addr}))
}

// myStatus is GET /v1/me/status.
func (s *Server) myStatus(w http.ResponseWriter, r *http.Request) {
	p := principal(r)
	if !s.isPerson(p) {
		herr.Write(w, herr.Forbiddenf("presence is for people"))
		return
	}
	writeJSON(w, 200, s.hub.Presence.Snapshot(hub.PresenceIdent{ID: p.User.ID, Addr: p.User.Addr}).Me)
}

// putStatus is PUT /v1/me/status {status, until?}.
func (s *Server) putStatus(w http.ResponseWriter, r *http.Request) {
	p := principal(r)
	if !s.isPerson(p) {
		herr.Write(w, herr.Forbiddenf("presence is for people"))
		return
	}
	var req struct {
		Status string     `json:"status"`
		Until  *time.Time `json:"until"`
	}
	if err := readJSON(w, r, &req); err != nil {
		herr.Write(w, err)
		return
	}
	self, err := s.setStatus(r.Context(), p, req.Status, req.Until)
	if err != nil {
		herr.Write(w, err)
		return
	}
	writeJSON(w, 200, self)
}

// --- the WebSocket op ---

// wsPresence is one socket's presence: its device session, whether it
// watches, and its op budget.
type wsPresence struct {
	ident    hub.PresenceIdent
	person   bool
	sess     *hub.PresenceSession
	watching bool
	platform bool // the device's platform is known
	tokens   float64
	last     time.Time
}

const (
	presenceBurst  = 20
	presenceRefill = 3 * time.Second
)

func (wp *wsPresence) allow() (bool, int) {
	now := time.Now()
	if wp.last.IsZero() {
		wp.tokens = presenceBurst
	} else {
		wp.tokens += float64(now.Sub(wp.last)) / float64(presenceRefill)
		if wp.tokens > presenceBurst {
			wp.tokens = presenceBurst
		}
	}
	wp.last = now
	if wp.tokens < 1 {
		return false, int(presenceRefill.Seconds())
	}
	wp.tokens--
	return true, 0
}

// presenceOp handles {"op":"presence", active?, platform?, status?, until?}.
// Any presence op makes the socket watch presence, starting with a snapshot.
func (s *Server) presenceOp(ctx context.Context, wc *wsConn, p *auth.Principal, sub *hub.Sub, wp *wsPresence, raw []byte) error {
	if !wp.person {
		return wc.send(ctx, wsError(herr.Forbidden, "presence is for people"))
	}
	if ok, retry := wp.allow(); !ok {
		return wc.send(ctx, map[string]any{"op": "error", "error": map[string]any{
			"code": herr.RateLimited, "message": "too many presence ops; send only changes", "retry_after": retry}})
	}
	var req struct {
		Active   *bool      `json:"active"`
		Platform *string    `json:"platform"`
		Status   *string    `json:"status"`
		Until    *time.Time `json:"until"`
	}
	if json.Unmarshal(raw, &req) != nil {
		return wc.send(ctx, wsError(herr.BadRequest, "malformed presence op"))
	}
	if req.Platform != nil {
		if !validPlatform(*req.Platform) {
			return wc.send(ctx, wsError(herr.BadRequest, "platform is mobile, desktop or web"))
		}
		wp.sess.SetMobile(*req.Platform == "mobile")
		wp.platform = true
	} else if !wp.platform {
		// Once per socket: what the device said at login.
		wp.platform = true
		if pf, err := s.st.DevicePlatform(ctx, p.DeviceID); err == nil && pf == "mobile" {
			wp.sess.SetMobile(true)
		}
	}
	if req.Active != nil {
		wp.sess.SetActive(*req.Active)
	}
	if req.Status != nil {
		if _, err := s.setStatus(ctx, p, *req.Status, req.Until); err != nil {
			if e := herr.As(err); e != nil {
				return wc.send(ctx, wsError(e.Code, e.Message))
			}
			return err
		}
	}
	if !wp.watching {
		wp.watching = true
		s.hub.Presence.Watch(sub, wp.ident)
	}
	return nil
}

// quietPayload marks a push for someone in do not disturb: the app wakes and
// syncs but doesn't notify or ring (spec §6.12).
func quietPayload(payload []byte) []byte {
	var m map[string]any
	if json.Unmarshal(payload, &m) != nil {
		return payload
	}
	m["quiet"] = true
	b, _ := json.Marshal(m)
	return b
}
