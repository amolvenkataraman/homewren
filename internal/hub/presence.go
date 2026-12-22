// SPDX-License-Identifier: AGPL-3.0-or-later

package hub

import (
	"encoding/json"
	"slices"
	"sync"
	"time"
)

// Presence (spec §6.12) is kept in memory only: which of a person's devices
// are connected, and whether each is in use. What a person chose (automatic,
// idle, dnd, invisible) is stored by the API and mirrored here, so no
// question about presence ever needs the database. Changes go out as
// ephemeral events, debounced, and only to the connections that asked for
// them (Watch), so a client that ignores presence costs nothing, and a
// message costs nothing.

// Presence states as others see them.
const (
	Online  = "online"
	Idle    = "idle"
	DND     = "dnd"
	Offline = "offline"
)

// Stored statuses: what a person chose. Auto is the absence of a choice.
const (
	StatusAuto      = "auto"
	StatusIdle      = "idle"
	StatusDND       = "dnd"
	StatusInvisible = "invisible"
)

// PresenceIdent names whose presence a session carries.
type PresenceIdent struct {
	ID    string // user id
	Addr  string // localpart
	Owner string // a bridge's own user: its owner's user id, the only person who sees it
}

// View is a person's presence as others see it.
type View struct {
	State  string `json:"state"`
	Mobile bool   `json:"mobile,omitempty"` // online, and only phones are in use
}

// Person is one entry in a snapshot.
type Person struct {
	Addr string `json:"addr"`
	View
}

// Self is what a person's own devices see of themselves.
type Self struct {
	Addr string `json:"addr"`
	View
	Status string     `json:"status"`
	Until  *time.Time `json:"until"`
}

// Snapshot is GET /v1/presence and the presence.snapshot event.
type Snapshot struct {
	People []Person `json:"people"`
	Me     Self     `json:"me"`
}

type pUser struct {
	PresenceIdent
	status   string
	until    time.Time // zero: no expiry
	expiry   *time.Timer
	sessions map[*PresenceSession]struct{}
	shown    View // last sent to others
	timer    *time.Timer
	timerAt  time.Time
	lastLeft time.Time // a session closed or hid

	bridged  map[string]*bridgedReport // a bridged person: reports by bridge id (presence_bridged.go)
	audience map[string]bool           // a bridged person: who saw the last change
	audDirty bool                      // a bridged person: the audience changed, not (only) the state
}

// PresenceSession is one connected device: a WebSocket, an XMPP session, or
// a bridge's feed.
type PresenceSession struct {
	p      *Presence
	u      *pUser
	active bool // in use (not idle, not in the background)
	hidden bool // connected but not present (XMPP unavailable)
	dnd    bool // the device itself says do not disturb (XMPP show=dnd)
	mobile bool // a phone
	closed bool
}

type pollSess struct {
	s *PresenceSession
	n int
	t *time.Timer
}

// Presence tracks every user's presence. One per hub.
type Presence struct {
	h     *Hub
	mu    sync.Mutex
	users map[string]*pUser
	polls map[string]*pollSess // long-polling bridges, by device

	debounce time.Duration // any change waits this long before going out
	linger   time.Duration // going offline waits this long (reconnects)
	pollHold time.Duration // a long-poll feed counts this long after a poll ends
	now      func() time.Time

	onShown func(PresenceIdent) // SetOnShown
}

// SetOnShown sets a function told when what others see of a person changed
// (after the debounce; never for bridges' users or people from elsewhere).
// It is called with the presence lock held: it must not call back.
func (p *Presence) SetOnShown(fn func(PresenceIdent)) {
	p.mu.Lock()
	p.onShown = fn
	p.mu.Unlock()
}

func newPresence(h *Hub) *Presence {
	return &Presence{h: h, users: map[string]*pUser{}, polls: map[string]*pollSess{},
		debounce: time.Second, linger: 8 * time.Second, pollHold: 60 * time.Second, now: time.Now}
}

// SetTimings changes the debounce, the offline linger and how long a
// long-poll feed counts after it ends (tests use short ones).
func (p *Presence) SetTimings(debounce, linger, pollHold time.Duration) {
	p.mu.Lock()
	p.debounce, p.linger, p.pollHold = debounce, linger, pollHold
	p.mu.Unlock()
}

func (p *Presence) user(id PresenceIdent) *pUser {
	u := p.users[id.ID]
	if u == nil {
		u = &pUser{PresenceIdent: id, status: StatusAuto, sessions: map[*PresenceSession]struct{}{}, shown: View{State: Offline}}
		p.users[id.ID] = u
	}
	if id.Addr != "" {
		u.Addr = id.Addr
	}
	if id.Owner != "" {
		u.Owner = id.Owner
	}
	return u
}

// --- sessions ---

// Connect adds a connected device. active says whether it is in use now.
func (p *Presence) Connect(id PresenceIdent, active bool) *PresenceSession {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.connectLocked(id, active)
}

func (p *Presence) connectLocked(id PresenceIdent, active bool) *PresenceSession {
	u := p.user(id)
	s := &PresenceSession{p: p, u: u, active: active}
	u.sessions[s] = struct{}{}
	p.schedule(u)
	return s
}

func (s *PresenceSession) set(f func()) {
	if s == nil {
		return
	}
	s.p.mu.Lock()
	defer s.p.mu.Unlock()
	if s.closed {
		return
	}
	wasHidden := s.hidden
	f()
	if s.hidden && !wasHidden {
		s.u.lastLeft = s.p.now()
	}
	s.p.schedule(s.u)
}

// SetActive reports whether the device is in use (input within 10 minutes
// and in the foreground) or idle.
func (s *PresenceSession) SetActive(on bool) { s.set(func() { s.active = on }) }

// SetHidden makes a connected device count as absent (or present again).
func (s *PresenceSession) SetHidden(on bool) { s.set(func() { s.hidden = on }) }

// SetDND marks the device itself as do not disturb.
func (s *PresenceSession) SetDND(on bool) { s.set(func() { s.dnd = on }) }

// SetMobile marks the device as a phone.
func (s *PresenceSession) SetMobile(on bool) { s.set(func() { s.mobile = on }) }

// Close removes the device.
func (s *PresenceSession) Close() {
	if s == nil {
		return
	}
	s.p.mu.Lock()
	defer s.p.mu.Unlock()
	s.closeLocked()
}

func (s *PresenceSession) closeLocked() {
	if s.closed {
		return
	}
	s.closed = true
	delete(s.u.sessions, s)
	s.u.lastLeft = s.p.now()
	s.p.schedule(s.u)
}

// Poll counts a long-poll feed (a bridge's) as a connected device while it
// polls and for a while after, so polling again keeps it present. Call the
// returned function when the poll ends.
func (p *Presence) Poll(id PresenceIdent, device string) func() {
	p.mu.Lock()
	ps := p.polls[device]
	if ps == nil {
		ps = &pollSess{s: p.connectLocked(id, true)}
		p.polls[device] = ps
	}
	ps.n++
	if ps.t != nil {
		ps.t.Stop()
		ps.t = nil
	}
	p.mu.Unlock()
	var once sync.Once
	return func() {
		once.Do(func() {
			p.mu.Lock()
			defer p.mu.Unlock()
			ps.n--
			if ps.n > 0 {
				return
			}
			ps.t = time.AfterFunc(p.pollHold, func() {
				p.mu.Lock()
				defer p.mu.Unlock()
				if ps.n == 0 && p.polls[device] == ps {
					delete(p.polls, device)
					ps.s.closeLocked()
				}
			})
		})
	}
}

// --- stored status ---

func (u *pUser) effStatus(now time.Time) (string, time.Time) {
	if !u.until.IsZero() && !now.Before(u.until) {
		return StatusAuto, time.Time{}
	}
	return u.status, u.until
}

// SetStatus records what a person chose (already stored by the caller), tells
// their own devices at once and the others after the debounce.
func (p *Presence) SetStatus(id PresenceIdent, status string, until time.Time) Self {
	p.mu.Lock()
	defer p.mu.Unlock()
	u := p.user(id)
	p.setStatusLocked(u, status, until)
	self := p.selfLocked(u)
	p.h.presenceSelf(u.ID, eventFrame("presence", self))
	p.schedule(u)
	p.gc(u)
	return self
}

// LoadStatus restores a stored status at startup, without telling anyone.
func (p *Presence) LoadStatus(userID, status string, until time.Time) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.setStatusLocked(p.user(PresenceIdent{ID: userID}), status, until)
}

func (p *Presence) setStatusLocked(u *pUser, status string, until time.Time) {
	if status == StatusAuto {
		until = time.Time{}
	}
	u.status, u.until = status, until
	if u.expiry != nil {
		u.expiry.Stop()
		u.expiry = nil
	}
	if !until.IsZero() {
		id := u.ID
		u.expiry = time.AfterFunc(until.Sub(p.now()), func() { p.expire(id, until) })
	}
}

func (p *Presence) expire(userID string, until time.Time) {
	p.mu.Lock()
	defer p.mu.Unlock()
	u := p.users[userID]
	if u == nil || !u.until.Equal(until) {
		return
	}
	u.status, u.until, u.expiry = StatusAuto, time.Time{}, nil
	p.h.presenceSelf(u.ID, eventFrame("presence", p.selfLocked(u)))
	p.schedule(u)
	p.gc(u)
}

// Status is what the person chose, with its expiry (zero: none).
func (p *Presence) Status(userID string) (string, time.Time) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if u := p.users[userID]; u != nil {
		return u.effStatus(p.now())
	}
	return StatusAuto, time.Time{}
}

// Quiet reports whether the person is in do not disturb: chosen, or said by
// one of their connected devices. Notifying pushes go out silent then.
func (p *Presence) Quiet(userID string) bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	u := p.users[userID]
	if u == nil {
		return false
	}
	if st, _ := u.effStatus(p.now()); st == StatusDND {
		return true
	}
	for s := range u.sessions {
		if s.dnd && !s.hidden {
			return true
		}
	}
	return false
}

// Shown is a user's presence as others see it now (after the debounce).
func (p *Presence) Shown(userID string) View {
	p.mu.Lock()
	defer p.mu.Unlock()
	if u := p.users[userID]; u != nil {
		return u.shown
	}
	return View{State: Offline}
}

// --- computing and sending ---

func (p *Presence) compute(u *pUser) View {
	if u.bridged != nil {
		return bridgedView(u)
	}
	st, _ := u.effStatus(p.now())
	live, dnd, active, desktop := 0, false, false, false
	for s := range u.sessions {
		if s.hidden {
			continue
		}
		live++
		dnd = dnd || s.dnd
		if s.active {
			active = true
			desktop = desktop || !s.mobile
		}
	}
	switch {
	case live == 0 || st == StatusInvisible:
		return View{State: Offline}
	case st == StatusDND || dnd:
		return View{State: DND}
	case st == StatusIdle || !active:
		return View{State: Idle}
	}
	return View{State: Online, Mobile: !desktop}
}

// schedule sends a change after the debounce, or after the linger when the
// person would go offline (a reconnect within it changes nothing).
func (p *Presence) schedule(u *pUser) {
	v := p.compute(u)
	if v == u.shown && !u.audDirty {
		return
	}
	now := p.now()
	d := p.debounce
	if v.State == Offline {
		if rest := p.linger - now.Sub(u.lastLeft); rest > d {
			d = rest
		}
	}
	if u.timer != nil {
		if !u.timerAt.After(now.Add(d)) {
			return // the pending one comes sooner and recomputes
		}
		u.timer.Stop()
	}
	id := u.ID
	u.timerAt = now.Add(d)
	u.timer = time.AfterFunc(d, func() { p.fire(id) })
}

func (p *Presence) fire(userID string) {
	p.mu.Lock()
	defer p.mu.Unlock()
	u := p.users[userID]
	if u == nil {
		return
	}
	u.timer = nil
	v := p.compute(u)
	if v.State == Offline && u.shown.State != Offline {
		if rest := p.linger - p.now().Sub(u.lastLeft); rest > 0 {
			u.timerAt = p.now().Add(rest)
			u.timer = time.AfterFunc(rest, func() { p.fire(userID) })
			return
		}
	}
	if u.bridged != nil {
		// A bridged person, or one on another server: a change goes to the
		// audience, the current state to whoever joined it, and offline to
		// whoever is no longer in it.
		aud, lost, joined := u.audienceOf(), map[string]bool{}, map[string]bool{}
		for a := range u.audience {
			if !aud[a] {
				lost[a] = true
			}
		}
		if v != u.shown {
			joined = aud
		} else {
			for a := range aud {
				if !u.audience[a] {
					joined[a] = true
				}
			}
		}
		if len(joined) > 0 {
			p.h.presenceAudience(joined, eventFrame("presence", Person{Addr: u.Addr, View: v}))
		}
		if len(lost) > 0 && u.shown.State != Offline {
			p.h.presenceAudience(lost, eventFrame("presence", Person{Addr: u.Addr, View: View{State: Offline}}))
		}
		u.shown, u.audience, u.audDirty = v, aud, false
		if len(u.bridged) == 0 {
			u.bridged = nil
		}
		p.gc(u)
		return
	}
	if v != u.shown {
		u.shown = v
		others := eventFrame("presence", Person{Addr: u.Addr, View: v})
		p.h.presenceFanout(u.ID, u.Owner, others, eventFrame("presence", p.selfLocked(u)))
		if u.Owner == "" && p.onShown != nil {
			p.onShown(u.PresenceIdent)
		}
		if u.Owner != "" && v.State == Offline {
			p.bridgeOffline(u.ID) // a bridge stopped: its reports end (presence_bridged.go)
		}
	}
	p.gc(u)
}

// gc forgets a user with nothing left to remember.
func (p *Presence) gc(u *pUser) {
	if len(u.sessions) == 0 && u.timer == nil && u.status == StatusAuto && u.shown.State == Offline && u.bridged == nil {
		delete(p.users, u.ID)
	}
}

func (p *Presence) selfLocked(u *pUser) Self {
	st, until := u.effStatus(p.now())
	self := Self{Addr: u.Addr, View: p.compute(u), Status: st}
	if !until.IsZero() {
		t := until.UTC()
		self.Until = &t
	}
	return self
}

// Snapshot is what viewer may see now: every person on the server who isn't
// offline, the viewer's own bridges' users, and the viewer themselves.
func (p *Presence) Snapshot(viewer PresenceIdent) Snapshot {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.snapshotLocked(viewer)
}

func (p *Presence) snapshotLocked(viewer PresenceIdent) Snapshot {
	snap := Snapshot{People: []Person{}}
	for _, u := range p.users {
		if u.ID == viewer.ID || u.shown.State == Offline || (u.Owner != "" && u.Owner != viewer.ID) || (u.bridged != nil && !u.mayView(viewer.ID)) {
			continue
		}
		snap.People = append(snap.People, Person{Addr: u.Addr, View: u.shown})
	}
	slices.SortFunc(snap.People, func(a, b Person) int {
		if a.Addr < b.Addr {
			return -1
		}
		if a.Addr > b.Addr {
			return 1
		}
		return 0
	})
	if u := p.users[viewer.ID]; u != nil {
		snap.Me = p.selfLocked(u)
	} else {
		snap.Me = Self{View: View{State: Offline}, Status: StatusAuto}
	}
	snap.Me.Addr = viewer.Addr
	return snap
}

// Watch makes a connection (a person's) receive presence events, starting
// with a presence.snapshot.
func (p *Presence) Watch(sub *Sub, viewer PresenceIdent) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.h.mu.Lock()
	if _, ok := p.h.subs[sub.User][sub]; ok && sub.Eph != nil {
		p.h.viewers[sub] = struct{}{}
		select {
		case sub.Eph <- eventFrame("presence.snapshot", p.snapshotLocked(viewer)):
		default:
		}
	}
	p.h.mu.Unlock()
}

// Unwatch stops presence events to a connection.
func (p *Presence) Unwatch(sub *Sub) {
	p.h.mu.Lock()
	delete(p.h.viewers, sub)
	p.h.mu.Unlock()
}

func eventFrame(typ string, data any) []byte {
	b, _ := json.Marshal(map[string]any{"op": "ephemeral", "event": map[string]any{
		"type": typ, "conv": nil, "at": time.Now().UTC(), "data": data}})
	return b
}

// presenceFanout sends a user's change to the connections that watch: all of
// them for a person, only the owner's for a bridge's own user. The user's
// own connections get self.
func (h *Hub) presenceFanout(userID, owner string, others, self []byte) {
	h.mu.Lock()
	defer h.mu.Unlock()
	for s := range h.viewers {
		f := others
		switch {
		case s.User == userID:
			f = self
		case owner != "" && s.User != owner:
			continue
		}
		select {
		case s.Eph <- f:
		default:
		}
	}
}

// presenceAudience sends a bridged person's change to the watching
// connections of the people allowed to see it.
func (h *Hub) presenceAudience(audience map[string]bool, frame []byte) {
	h.mu.Lock()
	defer h.mu.Unlock()
	for s := range h.viewers {
		if !audience[s.User] {
			continue
		}
		select {
		case s.Eph <- frame:
		default:
		}
	}
}

// presenceSelf sends a frame to the user's own watching connections.
func (h *Hub) presenceSelf(userID string, frame []byte) {
	h.mu.Lock()
	defer h.mu.Unlock()
	for s := range h.subs[userID] {
		if _, ok := h.viewers[s]; !ok {
			continue
		}
		select {
		case s.Eph <- frame:
		default:
		}
	}
}
