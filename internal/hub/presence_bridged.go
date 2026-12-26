// SPDX-License-Identifier: AGPL-3.0-or-later

package hub

import (
	"maps"
	"strings"
	"time"
)

// Bridged people's presence (spec §6.12, §10.3). A bridge reports what its
// network says about the people it brings in (PUT /bridge/users/{addr}/
// presence); the state lives here only, per bridge, and goes only to the
// household members who share a portal with that person (the audience the
// API computes) and the bridge's owner. A report expires to offline after
// a TTL unless refreshed, and when the bridge's own feed goes offline,
// because networks miss "went offline" events. People on other HFCP servers
// (§12.10) work the same way, with their server as the reporter. What goes
// out is internal/mirror's business, not this file's.

// BridgedTTL is how long a bridged person's reported state lasts without a
// refresh.
var BridgedTTL = 10 * time.Minute

type bridgedReport struct {
	view       View
	audience   map[string]bool // user ids who may see it
	bridgeUser string          // the reporting bridge's own user id
	ttl        *time.Timer
}

// SetBridged records a bridge's report of a bridged person's state.
// audience is who may see it; bridgeUser is the bridge's own user (its
// presence going offline drops the report).
func (p *Presence) SetBridged(id PresenceIdent, bridgeID, bridgeUser string, v View, audience []string) {
	p.mu.Lock()
	defer p.mu.Unlock()
	u := p.user(id)
	if u.bridged == nil {
		u.bridged = map[string]*bridgedReport{}
	}
	r := u.bridged[bridgeID]
	if r == nil {
		r = &bridgedReport{}
		u.bridged[bridgeID] = r
	}
	if v.State != Online {
		v.Mobile = false
	}
	r.view, r.bridgeUser = v, bridgeUser
	was := r.audience
	r.audience = map[string]bool{}
	for _, a := range audience {
		r.audience[a] = true
	}
	u.audDirty = u.audDirty || !maps.Equal(was, r.audience)
	if r.ttl != nil {
		r.ttl.Stop()
	}
	uid := id.ID
	r.ttl = time.AfterFunc(BridgedTTL, func() { p.dropBridged(uid, bridgeID) })
	if v.State == Offline {
		r.ttl.Stop()
		delete(u.bridged, bridgeID)
	}
	p.schedule(u)
}

func (p *Presence) dropBridged(userID, bridgeID string) {
	p.mu.Lock()
	defer p.mu.Unlock()
	u := p.users[userID]
	if u == nil || u.bridged[bridgeID] == nil {
		return
	}
	delete(u.bridged, bridgeID)
	p.schedule(u)
}

// DropSource ends every report from a peer (source, and source|viewer): it
// was removed or paused.
func (p *Presence) DropSource(source string) {
	p.mu.Lock()
	defer p.mu.Unlock()
	for _, u := range p.users {
		for k, r := range u.bridged {
			if k != source && !strings.HasPrefix(k, source+"|") {
				continue
			}
			if r.ttl != nil {
				r.ttl.Stop()
			}
			delete(u.bridged, k)
			p.schedule(u)
		}
	}
}

// bridgeOffline drops every report from a bridge whose own user went
// offline. Callers hold p.mu.
func (p *Presence) bridgeOffline(bridgeUser string) {
	for _, u := range p.users {
		for id, r := range u.bridged {
			if r.bridgeUser == bridgeUser {
				if r.ttl != nil {
					r.ttl.Stop()
				}
				delete(u.bridged, id)
				p.schedule(u)
			}
		}
	}
}

// bridgedView combines the reports: the most present state any bridge
// reports.
func bridgedView(u *pUser) View {
	rank := map[string]int{Offline: 0, Idle: 1, DND: 2, Online: 3}
	best := View{State: Offline}
	for _, r := range u.bridged {
		if rank[r.view.State] > rank[best.State] || (r.view.State == best.State && best.Mobile && !r.view.Mobile) {
			best = r.view
		}
	}
	return best
}

// mayView reports whether viewer may see a bridged person.
func (u *pUser) mayView(viewer string) bool {
	for _, r := range u.bridged {
		if r.audience[viewer] {
			return true
		}
	}
	return false
}

// audienceOf is everyone who may see a bridged person now (nil: not a
// bridged person, so the usual rules).
func (u *pUser) audienceOf() map[string]bool {
	if u.bridged == nil {
		return nil
	}
	out := map[string]bool{}
	for _, r := range u.bridged {
		for a := range r.audience {
			out[a] = true
		}
	}
	return out
}
