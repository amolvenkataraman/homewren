// SPDX-License-Identifier: AGPL-3.0-or-later

// Package mirror shows people's status outside this server (spec §6.12):
// to people on other HFCP servers, to XMPP contacts elsewhere, and to a
// person's own bridges. Where it may go is decided by store.StatusSharing,
// afresh before anything is sent: only connections whose lock is yellow or
// better, only people the person has an accepted chat with, only while the
// person's own switch is on.
//
// What goes out is one word: online, idle, dnd or offline. Invisible is
// offline here already (hub.Presence computes it), so nothing below can
// tell the two apart; neither can anyone outside. No times, no device.
//
// When a connection stops being allowed, whoever was told a status is told
// "offline" once, and nothing after that. Statuses are kept in memory only.
package mirror

import (
	"context"
	"sync"
	"time"

	"homewren/internal/hub"
	"homewren/internal/safe"
	"homewren/internal/store"
)

// Status is one person's state for someone on another server.
type Status struct {
	ID    string // the person's id here
	As    string // their username
	State string // online | idle | dnd | offline
	To    string // user@domain
}

// SendFunc delivers statuses to one server, all or nothing as far as the
// caller can tell: after an error everything is sent again later.
type SendFunc func(ctx context.Context, domain string, sts []Status) error

// Timings; tests shorten them.
type Timings struct {
	Settle  time.Duration // changes are gathered this long
	Recheck time.Duration // after a change of rules, look again (its transaction may not have committed)
	Sweep   time.Duration // everything is worked out afresh this often
	Refresh time.Duration // a state other HFCP servers hold is repeated this often (they drop it after 10 min)
	Retry   time.Duration // first wait after a failed send; doubles up to 5 min
	GiveUp  time.Duration // how long to keep trying to say "offline" where sharing ended
	Cleanup time.Duration // after a start, how long people get to come back before contacts are told they are offline
}

// DefaultTimings are the production timings.
var DefaultTimings = Timings{Settle: 150 * time.Millisecond, Recheck: 2 * time.Second, Sweep: time.Minute,
	Refresh: 4 * time.Minute, Retry: 5 * time.Second, GiveUp: time.Hour, Cleanup: 45 * time.Second}

const batchMax = 100

type targetKey struct{ person, to string }

type target struct {
	as     string
	want   string    // what they should be told
	sent   string    // what they were told: "" nothing, "?" a send failed, so perhaps something
	at     time.Time // when
	force  bool      // tell them even if nothing changed (they asked)
	ended  bool      // sharing ended: say offline once, then forget
	since  time.Time // when it ended
	inWork bool
}

// link is one server statuses go to.
type link struct {
	kind, domain string
	targets      map[targetKey]*target
	busy         bool
	fails        int
	retry        *time.Timer
}

// Mirror is the engine. The zero value is not usable; call New.
type Mirror struct {
	st  *store.Store
	h   *hub.Hub
	tim Timings

	mu       sync.Mutex
	running  bool
	stopped  bool
	senders  map[string]SendFunc
	onBridge func(bridgeID, state string)
	people   map[string]string // those who are, or recently were, something other than offline
	dirty    map[string]string // person id → username
	all      bool              // look at everyone tracked
	events   bool              // events committed: see whose conversations changed
	links    map[string]*link
	bridges  map[string]string // bridge id → the state it was last given
	changed  chan struct{}     // closed when a bridge's answer may have changed
	kick     chan struct{}
	seq      int64
	wg       sync.WaitGroup
}

// New makes the engine and hooks it to the hub and the store.
func New(st *store.Store, h *hub.Hub) *Mirror {
	m := &Mirror{st: st, h: h, tim: DefaultTimings, senders: map[string]SendFunc{}, people: map[string]string{},
		dirty: map[string]string{}, links: map[string]*link{}, bridges: map[string]string{},
		changed: make(chan struct{}), kick: make(chan struct{}, 1)}
	h.Presence.SetOnShown(func(id hub.PresenceIdent) {
		m.mu.Lock()
		m.people[id.ID] = id.Addr
		m.dirty[id.ID] = id.Addr
		m.mu.Unlock()
		m.poke()
	})
	h.SetOnWake(func() {
		m.mu.Lock()
		m.events = true
		m.mu.Unlock()
		m.poke()
	})
	st.SetShareChanged(m.rulesChanged)
	return m
}

// SetTimings changes the timings (before Run).
func (m *Mirror) SetTimings(t Timings) { m.tim = t }

// SetSender sets how statuses reach one kind of server (store.ShareHFCP or
// store.ShareXMPP). Without one, nothing goes there.
func (m *Mirror) SetSender(kind string, fn SendFunc) {
	m.mu.Lock()
	m.senders[kind] = fn
	m.all = true
	m.mu.Unlock()
	m.poke()
}

// SetBridgeHook sets a function told when what a bridge may know of its
// owner's status changed (gateways, which are told; bridges on the HTTP API ask).
func (m *Mirror) SetBridgeHook(fn func(bridgeID, state string)) {
	m.mu.Lock()
	m.onBridge = fn
	m.mu.Unlock()
}

func (m *Mirror) poke() {
	select {
	case m.kick <- struct{}{}:
	default:
	}
}

func (m *Mirror) rulesChanged() {
	m.mu.Lock()
	m.all = true
	m.mu.Unlock()
	m.poke()
}

// Run works until ctx ends.
func (m *Mirror) Run(ctx context.Context) {
	m.mu.Lock()
	m.running = true
	m.mu.Unlock()
	m.seq, _ = m.st.CurrentSeq(ctx) // only what happens from here on: everyone starts offline
	sweep := time.NewTicker(m.tim.Sweep)
	defer sweep.Stop()
	cleanup := time.NewTimer(m.tim.Cleanup)
	defer cleanup.Stop()
	recheck := time.NewTimer(time.Hour)
	recheck.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-sweep.C:
			m.mu.Lock()
			m.all = true
			m.mu.Unlock()
		case <-recheck.C:
			m.mu.Lock()
			m.all = true
			m.mu.Unlock()
			m.pass(ctx)
			continue
		case <-cleanup.C:
			m.cleanup(ctx)
			continue
		case <-m.kick:
			// Let a burst settle.
			select {
			case <-ctx.Done():
				return
			case <-time.After(m.tim.Settle):
			}
		}
		if m.pass(ctx) {
			recheck.Reset(m.tim.Recheck)
		}
	}
}

// pass works out everyone who may have changed; it reports whether the
// rules (not just someone's state) had.
func (m *Mirror) pass(ctx context.Context) (rules bool) {
	m.mu.Lock()
	events := m.events
	m.events = false
	m.mu.Unlock()
	var touched []store.User
	if events {
		next, us, err := m.st.ShareEvents(ctx, m.seq)
		if err != nil {
			m.mu.Lock()
			m.all = true // can't tell who: everyone
			m.mu.Unlock()
		} else {
			m.seq, touched = next, us
		}
	}
	m.mu.Lock()
	if m.stopped {
		m.mu.Unlock()
		return false
	}
	rules = m.all
	todo := m.dirty
	m.dirty = map[string]string{}
	if m.all {
		for id, addr := range m.people {
			todo[id] = addr
		}
		m.all = false
	}
	for _, u := range touched {
		todo[u.ID] = u.Addr
	}
	links := make([]*link, 0, len(m.links))
	m.mu.Unlock()
	for id, addr := range todo {
		if err := m.refresh(ctx, id, addr); err != nil && ctx.Err() == nil {
			m.mu.Lock()
			m.dirty[id] = addr // tried again at the next sweep or change
			m.mu.Unlock()
		}
	}
	m.mu.Lock()
	if len(todo) > 0 || rules {
		close(m.changed)
		m.changed = make(chan struct{})
	}
	for _, l := range m.links {
		links = append(links, l)
	}
	m.mu.Unlock()
	for _, l := range links {
		m.flush(l)
	}
	return rules
}

// Sharing is where a person's status may go now, given what this server runs.
func (m *Mirror) Sharing(ctx context.Context, personID string) (*store.Sharing, error) {
	sh, err := m.st.StatusSharing(ctx, personID)
	if err != nil {
		return nil, err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	for i := range sh.Connections {
		c := &sh.Connections[i]
		if c.Kind != store.ShareBridge && c.Shared && m.senders[c.Kind] == nil {
			c.Shared, c.To, c.Why = false, nil, "Federation is off on this server."
		}
	}
	return sh, nil
}

// refresh works out who may be told a person's state, and what.
func (m *Mirror) refresh(ctx context.Context, id, addr string) error {
	sh, err := m.Sharing(ctx, id)
	if err != nil {
		return err
	}
	state := m.h.Presence.Shown(id).State
	type hook struct{ id, state string }
	var hooks []hook
	m.mu.Lock()
	allowed := map[string]map[string]bool{} // link → who
	for _, c := range sh.Connections {
		if c.Kind == store.ShareBridge {
			s := hub.Offline
			if c.Shared {
				s = state
			}
			if was, ok := m.bridges[c.ID]; s != was && (ok || s != hub.Offline) {
				m.bridges[c.ID] = s
				hooks = append(hooks, hook{c.ID, s})
			}
			continue
		}
		if !c.Shared {
			continue
		}
		key := c.Kind + "|" + c.ID
		l := m.links[key]
		if l == nil {
			l = &link{kind: c.Kind, domain: c.ID, targets: map[targetKey]*target{}}
			m.links[key] = l
		}
		allowed[key] = map[string]bool{}
		for _, to := range c.To {
			allowed[key][to] = true
			k := targetKey{id, to}
			t := l.targets[k]
			if t == nil {
				t = &target{}
				l.targets[k] = t
			}
			t.as, t.want, t.ended = addr, state, false
		}
	}
	left := false
	for key, l := range m.links {
		for k, t := range l.targets {
			if k.person != id {
				continue
			}
			if !allowed[key][k.to] && !t.ended {
				t.want, t.force, t.ended, t.since = hub.Offline, false, true, time.Now()
			}
			if !t.inWork && !t.force && t.want == hub.Offline && (t.sent == "" || t.sent == hub.Offline) {
				delete(l.targets, k)
				continue
			}
			left = true
		}
	}
	if state != hub.Offline || left {
		m.people[id] = addr
	} else {
		delete(m.people, id)
	}
	fn := m.onBridge
	m.mu.Unlock()
	if fn != nil {
		for _, h := range hooks {
			fn(h.id, h.state)
		}
	}
	return nil
}

// flush starts sending what a server hasn't been told, unless that is
// already happening or waiting after a failure.
func (m *Mirror) flush(l *link) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if l.busy || l.retry != nil || m.stopped {
		return
	}
	l.busy = true
	m.wg.Add(1)
	go func() {
		defer m.wg.Done()
		if safe.Run("status mirror to "+l.domain, func() { m.work(l) }) {
			m.mu.Lock()
			l.busy = false
			m.mu.Unlock()
		}
	}()
}

// take picks what to send next. Callers hold m.mu.
func (m *Mirror) take(l *link) []Status {
	now := time.Now()
	var out []Status
	for k, t := range l.targets {
		quiet := t.want == hub.Offline && (t.sent == "" || t.sent == hub.Offline)
		if t.ended && (quiet || now.Sub(t.since) > m.tim.GiveUp) {
			delete(l.targets, k)
			continue
		}
		repeat := l.kind == store.ShareHFCP && t.want != hub.Offline && now.Sub(t.at) >= m.tim.Refresh
		if !t.force && !repeat && (t.want == t.sent || quiet) {
			continue
		}
		if len(out) < batchMax {
			t.inWork, t.force = true, false
			out = append(out, Status{ID: k.person, As: t.as, State: t.want, To: k.to})
		}
	}
	return out
}

func (m *Mirror) work(l *link) {
	for {
		m.mu.Lock()
		send := m.senders[l.kind]
		batch := m.take(l)
		if len(batch) == 0 || send == nil || m.stopped {
			for _, s := range batch {
				l.targets[targetKey{s.ID, s.To}].inWork = false
			}
			l.busy = false
			if len(l.targets) == 0 && l.retry == nil {
				delete(m.links, l.kind+"|"+l.domain)
			}
			m.mu.Unlock()
			return
		}
		m.mu.Unlock()
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		err := send(ctx, l.domain, batch)
		cancel()
		m.mu.Lock()
		for _, s := range batch {
			t := l.targets[targetKey{s.ID, s.To}]
			if t == nil {
				continue
			}
			t.inWork, t.at = false, time.Now()
			switch {
			case err == nil:
				t.sent = s.State
			case s.State != hub.Offline || t.sent != "":
				t.sent = "?"
			}
		}
		if err == nil {
			l.fails = 0
			m.mu.Unlock()
			continue
		}
		wait := min(m.tim.Retry<<min(l.fails, 10), 5*time.Minute)
		l.fails++
		l.busy = false
		l.retry = time.AfterFunc(wait, func() {
			m.mu.Lock()
			l.retry = nil
			m.mu.Unlock()
			m.flush(l)
		})
		m.mu.Unlock()
		return
	}
}

// Again tells one contact a person's state once more, whether or not it
// changed: their server asked (an XMPP probe or a new subscription).
// Nothing happens unless that contact may know.
func (m *Mirror) Again(ctx context.Context, kind, personID, addr, to string) {
	sh, err := m.Sharing(ctx, personID)
	if err != nil {
		return
	}
	for _, c := range sh.Connections {
		if c.Kind != kind || !c.Shared {
			continue
		}
		for _, a := range c.To {
			if a != to {
				continue
			}
			state := m.h.Presence.Shown(personID).State
			m.mu.Lock()
			key := kind + "|" + c.ID
			l := m.links[key]
			if l == nil {
				l = &link{kind: kind, domain: c.ID, targets: map[targetKey]*target{}}
				m.links[key] = l
			}
			k := targetKey{personID, to}
			t := l.targets[k]
			if t == nil {
				t = &target{}
				l.targets[k] = t
			}
			t.as, t.want, t.force, t.ended = addr, state, true, false
			m.people[personID] = addr
			m.mu.Unlock()
			m.flush(l)
			return
		}
	}
}

// Visible reports whether a contact elsewhere may know now that a person is
// here at all (they aren't offline or invisible, and it is shared).
func (m *Mirror) Visible(ctx context.Context, kind, personID, to string) bool {
	if m.h.Presence.Shown(personID).State == hub.Offline {
		return false
	}
	sh, err := m.Sharing(ctx, personID)
	if err != nil {
		return false
	}
	for _, c := range sh.Connections {
		if c.Kind == kind && c.Shared {
			for _, a := range c.To {
				if a == to {
					return true
				}
			}
		}
	}
	return false
}

// Owner is what a bridge may know of its owner's status: offline when they
// are, when they are invisible, and when the bridge's lock doesn't allow it.
func (m *Mirror) Owner(ctx context.Context, b *store.Bridge) (string, error) {
	if b == nil || b.OwnerID == "" {
		return hub.Offline, nil
	}
	sh, err := m.Sharing(ctx, b.OwnerID)
	if err != nil {
		return hub.Offline, err
	}
	for _, c := range sh.Connections {
		if c.Kind == store.ShareBridge && c.ID == b.ID && c.Shared {
			return m.h.Presence.Shown(b.OwnerID).State, nil
		}
	}
	return hub.Offline, nil
}

// Changed is closed when an answer from Owner may have changed.
func (m *Mirror) Changed() <-chan struct{} {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.changed
}

// cleanup, some time after a start: contacts on XMPP servers may still show
// what this server said before it stopped without saying goodbye (their
// servers keep it), so people who haven't come back are shown offline.
func (m *Mirror) cleanup(ctx context.Context) {
	m.mu.Lock()
	xmpp := m.senders[store.ShareXMPP] != nil
	m.mu.Unlock()
	if !xmpp {
		return
	}
	people, err := m.st.PeopleWithOutside(ctx)
	if err != nil {
		return
	}
	for _, u := range people {
		sh, err := m.Sharing(ctx, u.ID)
		if err != nil {
			continue
		}
		for _, c := range sh.Connections {
			if c.Kind != store.ShareXMPP || !c.Shared {
				continue
			}
			for _, to := range c.To {
				m.mu.Lock()
				l := m.links[c.Kind+"|"+c.ID]
				told := l != nil && l.targets[targetKey{u.ID, to}] != nil
				m.mu.Unlock()
				if !told {
					m.Again(ctx, c.Kind, u.ID, u.Addr, to)
				}
			}
		}
	}
}

// Stop says offline to everyone who was told otherwise (the server is
// stopping), waiting until ctx ends at most, and sends nothing after that.
func (m *Mirror) Stop(ctx context.Context) {
	m.mu.Lock()
	if m.stopped || !m.running {
		m.stopped = true
		m.mu.Unlock()
		return
	}
	m.stopped = true
	type job struct {
		l   *link
		sts []Status
	}
	var jobs []job
	for _, l := range m.links {
		if l.retry != nil {
			l.retry.Stop()
		}
		var sts []Status
		for k, t := range l.targets {
			if t.inWork || (t.sent != "" && t.sent != hub.Offline) {
				sts = append(sts, Status{ID: k.person, As: t.as, State: hub.Offline, To: k.to})
			}
		}
		if len(sts) > 0 {
			jobs = append(jobs, job{l, sts})
		}
	}
	senders := m.senders
	m.mu.Unlock()
	done := make(chan struct{})
	go func() {
		defer close(done)
		defer safe.Recover("status mirror stop")
		m.wg.Wait() // sends under way first, so offline comes last
		var wg sync.WaitGroup
		for _, j := range jobs {
			wg.Add(1)
			go func() {
				defer wg.Done()
				defer safe.Recover("status mirror stop")
				for sts := j.sts; len(sts) > 0; {
					n := min(len(sts), batchMax)
					if senders[j.l.kind](ctx, j.l.domain, sts[:n]) != nil {
						return
					}
					sts = sts[n:]
				}
			}()
		}
		wg.Wait()
	}()
	select {
	case <-done:
	case <-ctx.Done():
	}
}
