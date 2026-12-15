// SPDX-License-Identifier: AGPL-3.0-or-later

package matrix

// Presence comes in, never goes out (spec §6.12, §10.3). Matrix m.presence
// for the people in the owner's portals becomes their state in HCP:
// online → online, unavailable → idle, offline → offline (status_msg is
// ignored). The owner's own device syncs with set_presence=offline, so
// nothing about anyone in HCP reaches Matrix. Many homeservers have
// presence off: then nothing arrives, and HCP shows nothing for them.
//
// hcpd forgets a report after hub.BridgedTTL (10 minutes), so the bridge
// repeats recent states every few minutes; a state Matrix hasn't updated
// for an hour lapses (Matrix can miss "went offline").

import (
	"context"
	"sync"
	"time"

	"maunium.net/go/mautrix/event"
)

const (
	presenceRefresh = 4 * time.Minute
	presenceLapse   = time.Hour
)

type presenceEntry struct {
	state  string
	seen   time.Time // when Matrix last said it
	put    time.Time // when hcpd last heard it
	failed bool
}

type presenceCache struct {
	mu sync.Mutex
	m  map[string]*presenceEntry // ghost address → state
}

func matrixPresence(p event.Presence) string {
	switch p {
	case event.PresenceOnline:
		return "online"
	case event.PresenceUnavailable:
		return "idle"
	case event.PresenceOffline:
		return "offline"
	}
	return ""
}

// onPresence handles one m.presence event.
func (g *Gateway) onPresence(ctx context.Context, a *account, evt *event.Event) error {
	if evt.Sender == a.cli.UserID {
		return nil
	}
	gh := g.st.Ghost(evt.Sender.String())
	if gh == nil || !g.inPortal(gh.Addr) {
		return nil // not someone in the owner's portals
	}
	c, ok := evt.Content.Parsed.(*event.PresenceEventContent)
	if !ok {
		return nil
	}
	state := matrixPresence(c.Presence)
	if state == "" {
		return nil
	}
	g.pres.mu.Lock()
	if g.pres.m == nil {
		g.pres.m = map[string]*presenceEntry{}
	}
	e := g.pres.m[gh.Addr]
	now := time.Now()
	if e != nil && e.state == state && !e.failed && now.Sub(e.put) < presenceRefresh {
		e.seen = now
		g.pres.mu.Unlock()
		return nil
	}
	if e == nil {
		e = &presenceEntry{}
		g.pres.m[gh.Addr] = e
	}
	e.state, e.seen = state, now
	g.pres.mu.Unlock()
	_ = g.putPresence(ctx, gh.Addr, e) // a failure is retried by refreshPresence, never holds up /sync
	return nil
}

func (g *Gateway) putPresence(ctx context.Context, addr string, e *presenceEntry) error {
	g.pres.mu.Lock()
	state := e.state
	g.pres.mu.Unlock()
	err := g.hcp.PutPresence(ctx, addr, state, false)
	g.pres.mu.Lock()
	e.failed = err != nil
	if err == nil {
		e.put = time.Now()
	}
	if state == "offline" && err == nil {
		delete(g.pres.m, addr)
	}
	g.pres.mu.Unlock()
	if err != nil && !transient(err) {
		g.log.Info("reporting a Matrix person's presence failed", "addr", addr, "err", err)
		return nil
	}
	return err
}

// refreshPresence repeats recent states before hcpd forgets them, and lets
// old ones lapse.
func (g *Gateway) refreshPresence(ctx context.Context) {
	g.pres.mu.Lock()
	var due []string
	now := time.Now()
	for addr, e := range g.pres.m {
		switch {
		case now.Sub(e.seen) > presenceLapse:
			delete(g.pres.m, addr) // hcpd's TTL ends it: shown as unknown, not offline
		case now.Sub(e.put) >= presenceRefresh || e.failed:
			due = append(due, addr)
		}
	}
	g.pres.mu.Unlock()
	for _, addr := range due {
		g.pres.mu.Lock()
		e := g.pres.m[addr]
		g.pres.mu.Unlock()
		if e != nil {
			_ = g.putPresence(ctx, addr, e)
		}
	}
}

// inPortal reports whether a bridged person is in one of the owner's portals.
func (g *Gateway) inPortal(addr string) bool {
	for _, p := range g.st.Portals() {
		if p.Members[addr] {
			return true
		}
	}
	return false
}
