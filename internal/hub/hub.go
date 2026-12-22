// SPDX-License-Identifier: AGPL-3.0-or-later

// Package hub wakes open WebSockets and long-polls when new events commit, and
// fans out ephemeral traffic (typing, persist:false messages, presence) that is
// never stored. The database stays the source of truth: a wake only says "look".
package hub

import (
	"sync"
	"sync/atomic"
)

// Sub is one waiting connection or long-poll.
type Sub struct {
	User   string
	Device string
	Wake   chan struct{} // buffered 1: "there may be new events"
	Eph    chan []byte   // ephemeral frames (WebSocket only)
	Kill   chan struct{} // closed when the device's session is revoked
	wsOnly bool
	killed bool
}

type Hub struct {
	mu      sync.Mutex
	subs    map[string]map[*Sub]struct{} // by user ID
	viewers map[*Sub]struct{}            // connections that receive presence (presence.go)

	// Presence is everyone's presence, in memory only (spec §6.12).
	Presence *Presence

	onWake atomic.Pointer[func()] // SetOnWake
}

// SetOnWake sets a function called whenever events committed. It must not
// block or call back into the hub.
func (h *Hub) SetOnWake(fn func()) { h.onWake.Store(&fn) }

func New() *Hub {
	h := &Hub{subs: map[string]map[*Sub]struct{}{}, viewers: map[*Sub]struct{}{}}
	h.Presence = newPresence(h)
	return h
}

// Subscribe registers a waiter. Subscribe before reading events, so a commit
// between the read and the wait still wakes it. ws marks WebSocket subscribers,
// which also receive ephemeral frames.
func (h *Hub) Subscribe(user, device string, ws bool) *Sub {
	s := &Sub{User: user, Device: device, Wake: make(chan struct{}, 1), Kill: make(chan struct{}), wsOnly: ws}
	if ws {
		s.Eph = make(chan []byte, 64)
	}
	h.mu.Lock()
	if h.subs[user] == nil {
		h.subs[user] = map[*Sub]struct{}{}
	}
	h.subs[user][s] = struct{}{}
	h.mu.Unlock()
	return s
}

// Unsubscribe removes a waiter.
func (h *Hub) Unsubscribe(s *Sub) {
	h.mu.Lock()
	delete(h.subs[s.User], s)
	delete(h.viewers, s)
	if len(h.subs[s.User]) == 0 {
		delete(h.subs, s.User)
	}
	h.mu.Unlock()
}

// Wake tells every connection of these users to check for new events.
func (h *Hub) Wake(users ...string) {
	if fn := h.onWake.Load(); fn != nil {
		(*fn)()
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	for _, u := range users {
		for s := range h.subs[u] {
			select {
			case s.Wake <- struct{}{}:
			default: // already pending
			}
		}
	}
}

// Ephemeral sends a frame to the WebSocket connections of these users,
// except the device skip. Slow connections drop frames rather than block.
func (h *Hub) Ephemeral(users []string, skipDevice string, frame []byte) {
	h.mu.Lock()
	defer h.mu.Unlock()
	for _, u := range users {
		for s := range h.subs[u] {
			if !s.wsOnly || s.Device == skipDevice {
				continue
			}
			select {
			case s.Eph <- frame:
			default:
			}
		}
	}
}

// KillDevice ends every connection of a revoked device.
func (h *Hub) KillDevice(user, device string) {
	h.mu.Lock()
	defer h.mu.Unlock()
	for s := range h.subs[user] {
		if s.Device == device && !s.killed {
			s.killed = true
			close(s.Kill)
		}
	}
}
