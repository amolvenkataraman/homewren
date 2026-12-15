// SPDX-License-Identifier: AGPL-3.0-or-later

package hub

import (
	"encoding/json"
	"testing"
	"time"
)

func fastHub() *Hub {
	h := New()
	h.Presence.SetTimings(5*time.Millisecond, 60*time.Millisecond, 80*time.Millisecond)
	return h
}

// waitView waits until others see want for user.
func waitView(t *testing.T, p *Presence, user string, want View) {
	t.Helper()
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if p.Shown(user) == want {
			return
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatalf("%s: want %+v, have %+v", user, want, p.Shown(user))
}

var alice = PresenceIdent{ID: "u_alice", Addr: "alice"}

func TestPresenceRules(t *testing.T) {
	h := fastHub()
	p := h.Presence
	phone := p.Connect(alice, true)
	phone.SetMobile(true)
	waitView(t, p, alice.ID, View{State: Online, Mobile: true})
	laptop := p.Connect(alice, true)
	waitView(t, p, alice.ID, View{State: Online})
	laptop.SetActive(false)
	waitView(t, p, alice.ID, View{State: Online, Mobile: true})
	phone.SetActive(false)
	waitView(t, p, alice.ID, View{State: Idle}) // idle has no phone mark
	laptop.SetDND(true)                         // an XMPP session's show=dnd
	waitView(t, p, alice.ID, View{State: DND})
	if !p.Quiet(alice.ID) {
		t.Fatal("a dnd device isn't quiet")
	}
	laptop.SetDND(false)
	laptop.SetActive(true)
	p.SetStatus(alice, StatusIdle, time.Time{})
	waitView(t, p, alice.ID, View{State: Idle})
	p.SetStatus(alice, StatusDND, time.Time{})
	waitView(t, p, alice.ID, View{State: DND})
	if !p.Quiet(alice.ID) {
		t.Fatal("dnd isn't quiet")
	}
	p.SetStatus(alice, StatusInvisible, time.Time{})
	waitView(t, p, alice.ID, View{State: Offline})
	if p.Quiet(alice.ID) {
		t.Fatal("invisible is quiet")
	}
	// Expiry returns to automatic.
	p.SetStatus(alice, StatusDND, time.Now().Add(40*time.Millisecond))
	waitView(t, p, alice.ID, View{State: DND})
	waitView(t, p, alice.ID, View{State: Online})
	if st, until := p.Status(alice.ID); st != StatusAuto || !until.IsZero() {
		t.Fatalf("after expiry %s %v", st, until)
	}
	// Hidden sessions don't count; closing the last goes offline.
	laptop.SetHidden(true)
	waitView(t, p, alice.ID, View{State: Idle}) // the phone is idle
	phone.Close()
	laptop.Close()
	waitView(t, p, alice.ID, View{State: Offline})
	// Forgotten once there is nothing to remember.
	time.Sleep(20 * time.Millisecond)
	p.mu.Lock()
	n := len(p.users)
	p.mu.Unlock()
	if n != 0 {
		t.Fatalf("%d users kept", n)
	}
	// A stored status with no device is kept, and dnd stays quiet.
	p.LoadStatus(alice.ID, StatusDND, time.Time{})
	if !p.Quiet(alice.ID) || p.Shown(alice.ID).State != Offline {
		t.Fatal("stored dnd without devices")
	}
}

func TestPresenceLinger(t *testing.T) {
	h := fastHub()
	p := h.Presence
	s := p.Connect(alice, true)
	waitView(t, p, alice.ID, View{State: Online})
	// A reconnect within the linger is never seen as offline.
	s.Close()
	time.Sleep(20 * time.Millisecond)
	s = p.Connect(alice, true)
	time.Sleep(120 * time.Millisecond)
	if v := p.Shown(alice.ID); v.State != Online {
		t.Fatalf("reconnect seen: %+v", v)
	}
	s.Close()
	time.Sleep(30 * time.Millisecond)
	if p.Shown(alice.ID).State != Online {
		t.Fatal("offline before the linger")
	}
	waitView(t, p, alice.ID, View{State: Offline})
}

func TestPresencePollAndFanout(t *testing.T) {
	h := fastHub()
	p := h.Presence
	bridge := PresenceIdent{ID: "u_bridge", Addr: "*discord/alice", Owner: alice.ID}
	bob := PresenceIdent{ID: "u_bob", Addr: "bob"}

	aSub := h.Subscribe(alice.ID, "d_a", true)
	bSub := h.Subscribe(bob.ID, "d_b", true)
	quiet := h.Subscribe(bob.ID, "d_b2", true) // never watches
	p.Watch(aSub, alice)
	p.Watch(bSub, bob)
	for _, s := range []*Sub{aSub, bSub} {
		if ev := frameOf(t, s); ev.Type != "presence.snapshot" {
			t.Fatalf("first frame %+v", ev)
		}
	}

	done := p.Poll(bridge, "d_bridge")
	waitView(t, p, bridge.ID, View{State: Online, Mobile: false})
	if ev := frameOf(t, aSub); ev.Type != "presence" || ev.Data.Addr != bridge.Addr || ev.Data.State != Online {
		t.Fatalf("owner got %+v", ev)
	}
	done()
	time.Sleep(40 * time.Millisecond) // within the poll hold: still there
	done = p.Poll(bridge, "d_bridge")
	done()
	time.Sleep(40 * time.Millisecond)
	if p.Shown(bridge.ID).State != Online {
		t.Fatal("a bridge that polls again went offline")
	}
	waitView(t, p, bridge.ID, View{State: Offline})
	// Bob, who doesn't own the bridge, heard nothing of it; Alice's
	// snapshot has it while it runs and Bob's never does.
	select {
	case f := <-bSub.Eph:
		t.Fatalf("bob got %s", f)
	case f := <-quiet.Eph:
		t.Fatalf("a connection that doesn't watch got %s", f)
	default:
	}

	// A person: to everyone watching, with status only to themselves.
	s := p.Connect(alice, true)
	waitView(t, p, alice.ID, View{State: Online})
	for _, sub := range []*Sub{aSub, bSub} {
		ev := frameOf(t, sub)
		for ev.Data.Addr == bridge.Addr {
			ev = frameOf(t, sub)
		}
		if ev.Data.Addr != "alice" || ev.Data.State != Online {
			t.Fatalf("%s got %+v", sub.User, ev)
		}
		if (ev.Data.Status != "") != (sub == aSub) {
			t.Fatalf("status to %s: %+v", sub.User, ev)
		}
	}
	snap := p.Snapshot(bob)
	if len(snap.People) != 1 || snap.People[0].Addr != "alice" || snap.Me.Addr != "bob" || snap.Me.State != Offline {
		t.Fatalf("bob's snapshot %+v", snap)
	}
	s.Close()
}

type testEvent struct {
	Type string `json:"type"`
	Data struct {
		Addr   string `json:"addr"`
		State  string `json:"state"`
		Status string `json:"status"`
	} `json:"data"`
}

func frameOf(t *testing.T, s *Sub) testEvent {
	t.Helper()
	select {
	case f := <-s.Eph:
		var fr struct {
			Event testEvent `json:"event"`
		}
		json.Unmarshal(f, &fr)
		return fr.Event
	case <-time.After(2 * time.Second):
		t.Fatalf("no frame for %s", s.User)
	}
	return testEvent{}
}
