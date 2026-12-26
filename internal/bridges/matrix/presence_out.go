// SPDX-License-Identifier: AGPL-3.0-or-later

package matrix

// The owner's own status on their Matrix account (spec §6.12): online →
// online, idle and do not disturb → unavailable, offline and invisible →
// offline, with no status message. homewren decides whether the bridge may know
// it at all (GET /bridge/owner/presence says offline when the lock doesn't
// allow it), and the bridge adds what only it can see: a homeserver shows a
// person's presence to everyone they share a room with, so one joined room
// with a server on the third-party list, portal or not, keeps it offline.
//
// "When was this person last active" is the homeserver's own addition
// (last_active_ago); Matrix has no way to say a status without it.

import (
	"context"
	"errors"
	"strings"
	"sync"
	"time"

	"maunium.net/go/mautrix"
	"maunium.net/go/mautrix/event"

	"homewren/internal/bridges/hfcp"
	"homewren/internal/bridges/matrix/mxid"
)

const (
	markPresence   = "presence" // a mark while the account may show something other than offline
	roomsRecheck   = 10 * time.Minute
	maxLooseRooms  = 200 // joined rooms that aren't portals the bridge looks into
	statePresOff   = "offline"
	statePresMaybe = "?" // a PUT failed: the homeserver may show anything
)

type ownerShow struct {
	put sync.Mutex // one PUT at a time

	mu      sync.Mutex
	started bool
	sent    string // what the homeserver was last told
	known   string // homewren's last answer
	hold    int    // joining rooms: offline until their servers are known
	roomsAt time.Time
	roomsOK bool
	cancel  context.CancelFunc // ends the current wait
}

func ownerPresence(state string) event.Presence {
	switch state {
	case "online":
		return event.PresenceOnline
	case "idle", "dnd":
		return event.PresenceUnavailable
	}
	return event.PresenceOffline
}

// syncPresence is what /sync says for the owner: their shown state keeps
// alive that way, and offline says nothing.
func (g *Gateway) syncPresence() event.Presence {
	g.show.mu.Lock()
	defer g.show.mu.Unlock()
	if g.show.sent == statePresMaybe {
		return event.PresenceOffline
	}
	return ownerPresence(g.show.sent)
}

// afterSync: a /sync that began while the owner was shown may have marked
// them present after they went offline; say it again.
func (g *Gateway) afterSync(ctx context.Context, a *account, said event.Presence) {
	if said != event.PresenceOffline && g.syncPresence() == event.PresenceOffline {
		_ = g.tell(ctx, a, statePresOff)
	}
}

// tell sets the account's presence. Before anything but offline it leaves a
// mark, so a bridge that died finds out on its next start.
func (g *Gateway) tell(ctx context.Context, a *account, state string) error {
	g.show.put.Lock()
	defer g.show.put.Unlock()
	g.show.mu.Lock()
	if g.show.hold > 0 {
		state = statePresOff
	}
	g.show.sent = statePresMaybe
	g.show.mu.Unlock()
	if state != statePresOff {
		if err := g.st.MarkNow(ctx, markPresence, ""); err != nil {
			return err
		}
	}
	err := a.cli.SetPresence(ctx, mautrix.ReqPresence{Presence: ownerPresence(state)})
	if err != nil && transient(err) {
		return err
	}
	if err != nil { // presence is off there, or not allowed
		g.log.Info("the homeserver didn't take the owner's presence", "err", err)
	}
	g.show.mu.Lock()
	g.show.sent = state
	g.show.mu.Unlock()
	if state == statePresOff && err == nil {
		_, err = g.st.Unmark(ctx, markPresence, "")
		return err
	}
	return nil
}

// ShowOwner asks homewren for the owner's status, waiting up to timeout seconds
// for a change, and shows it on Matrix if it may be shown.
func (g *Gateway) ShowOwner(ctx context.Context, timeout int) error {
	a := g.ownerAcct()
	if a == nil {
		return errNoAccount
	}
	g.show.mu.Lock()
	started, known := g.show.started, g.show.known
	if g.show.sent == statePresMaybe {
		known = "" // something is still to be said
	}
	g.show.mu.Unlock()
	if !started {
		left, err := g.st.Marked(ctx, markPresence, "")
		if err != nil {
			return err
		}
		g.show.mu.Lock()
		g.show.started, g.show.sent = true, statePresOff
		if left {
			g.show.sent = statePresMaybe
		}
		g.show.mu.Unlock()
	}
	wctx, cancel := context.WithCancel(ctx)
	g.show.mu.Lock()
	g.show.cancel = cancel
	g.show.mu.Unlock()
	want, err := g.hfcp.OwnerPresence(wctx, known, timeout)
	kicked := err != nil && wctx.Err() != nil && ctx.Err() == nil
	cancel()
	if kicked {
		g.show.mu.Lock()
		g.show.known = ""
		g.show.mu.Unlock()
		return nil
	}
	if err != nil {
		want = statePresOff // homewren doesn't say: nothing is shown
	}
	g.show.mu.Lock()
	g.show.known = want
	g.show.mu.Unlock()
	if want != statePresOff && !g.roomsClean(ctx, a) {
		want = statePresOff
	}
	g.show.mu.Lock()
	same := ownerPresence(want) == ownerPresence(g.show.sent) && g.show.sent != statePresMaybe
	g.show.mu.Unlock()
	if !same {
		if terr := g.tell(ctx, a, want); terr != nil {
			return terr
		}
	}
	return err
}

// kickShow makes ShowOwner look again now.
func (g *Gateway) kickShow() {
	g.show.mu.Lock()
	g.show.known, g.show.roomsAt = "", time.Time{}
	c := g.show.cancel
	g.show.mu.Unlock()
	if c != nil {
		c()
	}
}

// joining keeps the owner offline while a room is joined, until who is in
// it is known: a homeserver tells the room's servers their presence the
// moment they join. Call the function it returns when done.
func (g *Gateway) joining(ctx context.Context, a *account) (func(), error) {
	g.show.mu.Lock()
	g.show.hold++
	shown := g.show.started && g.show.sent != statePresOff
	g.show.mu.Unlock()
	done := func() {
		g.show.mu.Lock()
		g.show.hold--
		g.show.mu.Unlock()
		g.kickShow()
	}
	if shown {
		if err := g.tell(ctx, a, statePresOff); err != nil {
			done()
			return nil, err // not joined with a status showing; the caller retries
		}
	}
	return done, nil
}

// roomsChanged: someone joined or left a room that isn't a portal.
func (g *Gateway) roomsChanged() {
	g.show.mu.Lock()
	shown := g.show.sent != "" && g.show.sent != statePresOff
	g.show.roomsAt = time.Time{}
	g.show.mu.Unlock()
	if shown {
		g.kickShow()
	}
}

// roomsClean reports whether none of the account's rooms has a server on
// the third-party list. Anything it can't find out counts as a no.
func (g *Gateway) roomsClean(ctx context.Context, a *account) bool {
	g.show.mu.Lock()
	at, ok := g.show.roomsAt, g.show.roomsOK
	g.show.mu.Unlock()
	if !at.IsZero() && time.Since(at) < roomsRecheck {
		return ok
	}
	began := time.Now()
	ok, err := g.checkRooms(ctx, a)
	if err != nil {
		g.log.Info("can't tell who the owner shares Matrix rooms with; their status isn't shown there", "err", err)
		return false
	}
	g.show.mu.Lock()
	g.show.roomsAt, g.show.roomsOK = began, ok
	g.show.mu.Unlock()
	return ok
}

func (g *Gateway) checkRooms(ctx context.Context, a *account) (bool, error) {
	list, err := g.hfcp.BlockedHosts(ctx)
	if err != nil {
		return false, err
	}
	rooms, err := a.cli.JoinedRooms(ctx)
	if err != nil {
		return false, err
	}
	loose := 0
	for _, room := range rooms.JoinedRooms {
		if p := g.st.Portal(room.String()); p != nil && len(p.Servers) > 0 {
			for _, s := range p.Servers {
				if listed(list, s) {
					return false, nil
				}
			}
			continue
		}
		if loose++; loose > maxLooseRooms {
			return false, errors.New("too many rooms")
		}
		ms, err := a.cli.JoinedMembers(ctx, room)
		if err != nil {
			return false, err
		}
		for u := range ms.Joined {
			if listed(list, serverHost(mxid.Server(u.String()))) {
				return false, nil
			}
		}
	}
	return true, nil
}

// listed reports whether a host is under any entry of the list, refused or
// warned: each of them makes a lock amber or red.
func listed(l *hfcp.BlockedList, host string) bool {
	host = strings.ToLower(strings.TrimSuffix(host, "."))
	for _, e := range l.Hosts {
		h := strings.ToLower(e.Host)
		if host == h || strings.HasSuffix(host, "."+h) {
			return true
		}
	}
	return false
}

// ShowOffline ends what Matrix shows of the owner (the bridge is stopping).
func (g *Gateway) ShowOffline(ctx context.Context) {
	a := g.account()
	g.show.mu.Lock()
	shown := g.show.started && g.show.sent != statePresOff
	g.show.mu.Unlock()
	if a == nil || !shown {
		return
	}
	if err := g.tell(ctx, a, statePresOff); err != nil {
		g.log.Info("couldn't show the owner offline on Matrix; the next start will", "err", err)
	}
}
