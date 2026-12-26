// SPDX-License-Identifier: AGPL-3.0-or-later

package matrix

import (
	"strings"
	"testing"

	"maunium.net/go/mautrix"
	"maunium.net/go/mautrix/id"
)

// showing runs a round of the owner-status loop and returns what the
// homeserver was told so far, as words.
func (e *env) showing(state string) string {
	e.t.Helper()
	e.h.SetOwnerPresence(state)
	if err := e.gw.ShowOwner(e.ctx, 0); err != nil {
		e.t.Fatal(err)
	}
	return e.shown()
}

func (e *env) shown() string {
	var out []string
	for _, b := range e.hs.Shown() {
		b = strings.TrimSuffix(strings.TrimPrefix(b, `{"presence":"`), `"}`) // anything more shows up here
		out = append(out, b)
	}
	return strings.Join(out, " ")
}

func (e *env) wantShown(what, got, want string) {
	e.t.Helper()
	if got != want {
		e.t.Fatalf("%s: the homeserver was told %q, want %q", what, got, want)
	}
}

// The owner's status goes to Matrix as homewren lets the bridge know it: each
// change once, dnd as unavailable, nothing at all while it's offline.
func TestOwnerPresenceOut(t *testing.T) {
	e := setup(t)
	charlie := e.hs.Client(t, charlieMX)
	e.portal(charlie, "Friends")
	e.wantShown("before anything", e.showing("offline"), "")
	e.wantShown("online", e.showing("online"), "online")
	e.wantShown("still online", e.showing("online"), "online")
	e.wantShown("idle", e.showing("idle"), "online unavailable")
	e.wantShown("dnd is unavailable too", e.showing("dnd"), "online unavailable")
	e.wantShown("offline", e.showing("offline"), "online unavailable offline")
	e.wantShown("still offline", e.showing("offline"), "online unavailable offline")
}

// One room with a listed server, portal or not, keeps the owner offline;
// joining a room never happens with a status showing.
func TestOwnerPresenceRooms(t *testing.T) {
	e := setup(t)
	charlie := e.hs.Client(t, charlieMX)
	e.portal(charlie, "Friends")
	e.wantShown("online", e.showing("online"), "online")

	// A second room: offline before the join, online after.
	e.portal(charlie, "More friends")
	e.wantShown("joining", e.shown(), "online offline")
	e.wantShown("joined", e.showing("online"), "online offline online")

	// Someone on matrix.org (amber) comes into a room.
	erin := e.hs.Client(t, "@erin:matrix.org")
	resp, err := erin.CreateRoom(e.ctx, &mautrix.ReqCreateRoom{Name: "Amber", Invite: []id.UserID{aliceMX}})
	if err != nil {
		t.Fatal(err)
	}
	e.pump()
	if e.h.ConvByRemote(resp.RoomID.String()) == "" {
		t.Fatal("no portal")
	}
	e.wantShown("a room with matrix.org", e.showing("online"), "online offline online offline")
	e.wantShown("whatever she does", e.showing("idle"), "online offline online offline")
}

// A bridge that stops says offline; one that died does so on its next start.
func TestOwnerPresenceStopAndCrash(t *testing.T) {
	e := setup(t)
	e.wantShown("online", e.showing("online"), "online")
	e.restart() // no goodbye: as after a crash
	e.wantShown("after a crash", e.showing("offline"), "online offline")
	e.wantShown("online again", e.showing("online"), "online offline online")
	e.gw.ShowOffline(e.ctx)
	e.wantShown("stopping", e.shown(), "online offline online offline")
	e.restart()
	e.wantShown("a clean restart", e.showing("offline"), "online offline online offline")
}
