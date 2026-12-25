// SPDX-License-Identifier: AGPL-3.0-or-later

package xmpp

// Reach and contact rules over XMPP (spec §6.10, §14.10). Strangers on other
// servers are held or refused by the store's rules; what a person's own XMPP
// app started (a room elsewhere, a query) is answered like any reply.

import (
	"context"
	"sync"
	"time"

	"hcpd/internal/store"
)

// talkLog remembers which remote bare JIDs a user's own sessions sent
// something to recently: their answers (room presence, iq results) are
// replies, not first contact.
type talkLog struct {
	mu sync.Mutex
	m  map[string]map[string]time.Time // user id -> bare JID -> last sent
}

const talkTTL = 24 * time.Hour

func (t *talkLog) note(userID, bare string) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.m == nil {
		t.m = map[string]map[string]time.Time{}
	}
	if t.m[userID] == nil {
		if len(t.m) > 10000 {
			t.m = map[string]map[string]time.Time{}
		}
		t.m[userID] = map[string]time.Time{}
	}
	u := t.m[userID]
	if len(u) > 1000 {
		for k, at := range u {
			if time.Since(at) > talkTTL {
				delete(u, k)
			}
		}
	}
	u[bare] = time.Now()
}

func (t *talkLog) has(userID, bare string) bool {
	t.mu.Lock()
	defer t.mu.Unlock()
	at, ok := t.m[userID][bare]
	return ok && time.Since(at) < talkTTL
}

// noteRemote records that this local session wrote to a remote JID.
func (ss *session) noteRemote(to jid) {
	if !ss.remote {
		ss.srv.talked.note(ss.user.ID, to.bare())
	}
}

// reachOpen reports whether a local user may talk over server-to-server
// XMPP at all: only with open reach.
func (s *Server) reachOpen(ctx context.Context, userID string) bool {
	r, err := s.st.UserReach(ctx, userID)
	return err == nil && r == store.ReachOpen
}

// farOK is reachOpen for one address elsewhere. A child whose guardians
// decide (spec §6.13) sends nothing past the conversations of this server,
// not even a query, except to people already approved; and nobody's quiet
// hours end at a room on another server.
func (s *Server) farOK(ctx context.Context, userID string, to jid) bool {
	if !s.reachOpen(ctx, userID) || s.st.QuietNow(ctx, userID) {
		return false
	}
	if !s.st.Guarded(ctx, userID) {
		return true
	}
	ok, _, err := s.st.ChildAdmits(ctx, userID, "xmpp:"+to.bare())
	return err == nil && ok && to.local != ""
}

const callsClosedText = "Your guardians limit your calls, so they only work inside your own server's conversations."

const reachClosedText = "Your account can only talk to people on this server or on paired servers."
