// SPDX-License-Identifier: AGPL-3.0-or-later

package hub

import (
	"testing"
	"time"
)

// A bridged person's reported state goes only to the audience, expires,
// and ends when the bridge stops.
func TestBridgedPresence(t *testing.T) {
	h := fastHub()
	p := h.Presence
	old := BridgedTTL
	BridgedTTL = 150 * time.Millisecond
	t.Cleanup(func() { BridgedTTL = old })

	bob := PresenceIdent{ID: "u_bob", Addr: "bob"}
	dave := PresenceIdent{ID: "u_dave", Addr: "dave"}
	charlie := PresenceIdent{ID: "u_charlie", Addr: "matrix/charlie:example.org"}
	bridge := PresenceIdent{ID: "u_bridge", Addr: "*matrix/alice", Owner: alice.ID}

	aSub := h.Subscribe(alice.ID, "d_a", true)
	bSub := h.Subscribe(bob.ID, "d_b", true)
	dSub := h.Subscribe(dave.ID, "d_d", true)
	p.Watch(aSub, alice)
	p.Watch(bSub, bob)
	p.Watch(dSub, dave)
	for _, s := range []*Sub{aSub, bSub, dSub} {
		frameOf(t, s) // snapshot
	}
	stop := p.Poll(bridge, "d_bridge")
	waitView(t, p, bridge.ID, View{State: Online})
	frameOf(t, aSub) // the bridge's own user, to its owner

	// Alice owns the bridge; Bob shares a portal; Dave doesn't.
	p.SetBridged(charlie, "b_1", bridge.ID, View{State: Online}, []string{alice.ID, bob.ID})
	waitView(t, p, charlie.ID, View{State: Online})
	for _, s := range []*Sub{aSub, bSub} {
		if ev := frameOf(t, s); ev.Data.Addr != charlie.Addr || ev.Data.State != Online {
			t.Fatalf("%s got %+v", s.User, ev)
		}
	}
	if snap := p.Snapshot(dave); len(snap.People) != 0 {
		t.Fatalf("dave sees %+v", snap.People)
	}
	if snap := p.Snapshot(bob); len(snap.People) != 1 || snap.People[0].Addr != charlie.Addr {
		t.Fatalf("bob sees %+v", snap.People)
	}

	// Idle, then no refresh: it lapses to offline (shown as nothing).
	p.SetBridged(charlie, "b_1", bridge.ID, View{State: Idle}, []string{alice.ID, bob.ID})
	waitView(t, p, charlie.ID, View{State: Idle})
	waitView(t, p, charlie.ID, View{State: Offline})

	// Online again; the bridge stops: it ends at once (after the linger).
	p.SetBridged(charlie, "b_1", bridge.ID, View{State: Online}, []string{alice.ID, bob.ID})
	waitView(t, p, charlie.ID, View{State: Online})
	stop()
	waitView(t, p, bridge.ID, View{State: Offline})
	waitView(t, p, charlie.ID, View{State: Offline})

	select {
	case f := <-dSub.Eph:
		t.Fatalf("dave got %s", f)
	default:
	}
}
