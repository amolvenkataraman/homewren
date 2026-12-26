// SPDX-License-Identifier: AGPL-3.0-or-later

package xmpp

import (
	"context"
	"encoding/json"
	"strconv"
	"strings"
	"time"

	"homewren/internal/store"
)

// Push notifications (XEP-0357). An XMPP app on a phone registers an app
// server; when the app's connection is gone and a message arrives, this
// server publishes a wake-up to that app server over server-to-server
// XMPP, and the app reconnects to fetch it. The notification carries only
// a count: no sender, no text. App servers that relay to Google's or
// Apple's push services (p2.siacs.eu, up.conversations.im, …) are on the
// third-party list and refused at enable time; self-hosted ones (Prosody's
// mod_unified_push, the "up" proxy) pass.

// startPushes resumes every registration at startup.
func (s *Server) startPushes(ctx context.Context) error {
	regs, err := s.st.XMPPPushes(ctx, "")
	if err != nil {
		return err
	}
	for _, r := range regs {
		s.watchPush(r)
	}
	return nil
}

func pushKey(r store.XMPPPush) string { return r.DeviceID + "|" + r.JID + "|" + r.Node }

// watchPush starts (or restarts, with new options) a registration's watcher.
func (s *Server) watchPush(r store.XMPPPush) {
	s.s2sMu.Lock()
	if s.pushes == nil {
		s.pushes = map[string]context.CancelFunc{}
	}
	if c := s.pushes[pushKey(r)]; c != nil {
		c()
	}
	ctx, cancel := context.WithCancel(context.Background())
	s.pushes[pushKey(r)] = cancel
	s.s2sMu.Unlock()
	s.goSafe("push watcher "+r.JID, func() { s.runPush(ctx, r) })
}

// unwatchPush stops a device's watchers for an app server (node "" = all).
func (s *Server) unwatchPush(deviceID, jid, node string) {
	s.s2sMu.Lock()
	defer s.s2sMu.Unlock()
	for k, c := range s.pushes {
		if strings.HasPrefix(k, deviceID+"|"+jid+"|") && (node == "" || k == deviceID+"|"+jid+"|"+node) {
			c()
			delete(s.pushes, k)
		}
	}
}

// Online reports whether a user has a live XMPP connection here.
func (s *Server) Online(userID string) bool {
	for _, ss := range s.sessionsOf(userID) {
		ss.mu.Lock()
		live := ss.conn != nil
		ss.mu.Unlock()
		if live {
			return true
		}
	}
	return false
}

// online reports whether a device has a live XMPP connection here.
func (s *Server) online(userID, deviceID string) bool {
	for _, ss := range s.sessionsOf(userID) {
		ss.mu.Lock()
		live := ss.device == deviceID && ss.conn != nil
		ss.mu.Unlock()
		if live {
			return true
		}
	}
	return false
}

func (s *Server) runPush(ctx context.Context, r store.XMPPPush) {
	var lp string
	if err := s.st.Pool.QueryRow(ctx, `SELECT localpart FROM users WHERE id=$1`, r.UserID).Scan(&lp); err != nil {
		return
	}
	sub := s.hub.Subscribe(r.UserID, r.DeviceID, true)
	defer s.hub.Unsubscribe(sub)
	cursor, err := s.st.CurrentSeq(ctx)
	if err != nil {
		return
	}
	count := 0
	more := false // the last batch wasn't all there is
	for {
		if !more {
			select {
			case <-ctx.Done():
				return
			case <-sub.Kill:
				return
			case <-sub.Wake:
			}
			time.Sleep(200 * time.Millisecond) // let a live connection take it first
		}
		var evs []store.Event
		evs, more, err = s.st.EventsAfter(ctx, r.UserID, cursor, 500)
		if err != nil || len(evs) == 0 {
			continue
		}
		cursor = evs[len(evs)-1].Seq
		if s.online(r.UserID, r.DeviceID) {
			count = 0
			continue
		}
		n := 0
		for _, ev := range evs {
			if ev.Type != "msg.new" {
				continue
			}
			var m store.Message
			if json.Unmarshal(ev.Data, &m) != nil || m.Type == "msg.system" {
				continue
			}
			if a := m.From.Addr; a == lp || a == lp+"@"+s.cfg.Domain {
				continue
			}
			n++
		}
		if n == 0 {
			continue
		}
		count += n
		s.publishPush(r, count)
	}
}

// publishPush sends the XEP-0357 notification to the app server.
func (s *Server) publishPush(r store.XMPPPush, count int) {
	form := E(nsData, "x", "type", "submit").Add(
		E(nsData, "field", "var", "FORM_TYPE").Add(E(nsData, "value").T("urn:xmpp:push:summary")),
		E(nsData, "field", "var", "message-count").Add(E(nsData, "value").T(strconv.Itoa(count))))
	pub := E(nsPubSub, "pubsub").Add(E(nsPubSub, "publish", "node", r.Node).Add(
		E(nsPubSub, "item").Add(E(nsPush, "notification").Add(form))))
	if r.Options != "" {
		if opts, err := NewReader(strings.NewReader(r.Options)).Next(); err == nil {
			pub.Add(E(nsPubSub, "publish-options").Add(opts))
		}
	}
	s.sendRemote(E(nsClient, "iq", "type", "set", "id", randID(8), "from", s.cfg.Domain, "to", r.JID).Add(pub))
}
