// SPDX-License-Identifier: AGPL-3.0-or-later

package sfu

import (
	"context"
	"errors"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"
)

// heard counts the packets that reached the recorder, by device.
type heard struct {
	mu sync.Mutex
	n  map[string]int
}

func (h *heard) Packet(src any, _ uint8, _ uint16, _ uint32, _ []byte, _ time.Time) {
	h.mu.Lock()
	h.n[src.(*upTrack).owner.who.Device]++
	h.mu.Unlock()
}

func (h *heard) of(device string) int {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.n[device]
}

func (h *heard) all() int { return h.of("d_alice") + h.of("d_bob") + h.of("d_charlie") }

type recEnd struct{ id, reason, who string }

func recRig(t *testing.T, names ...string) (*SFU, *heard, chan recEnd, []*peer) {
	t.Helper()
	ask, join := recordAskWait, recordJoinWait
	recordAskWait, recordJoinWait = 1500*time.Millisecond, 2*time.Second
	t.Cleanup(func() { recordAskWait, recordJoinWait = ask, join }) // after the SFU closed
	s, _ := newTestSFU(t, Config{})
	ends := make(chan recEnd, 4)
	s.SetRecordingEnded(func(_, id, reason, who string) { ends <- recEnd{id, reason, who} })
	var ps []*peer
	for _, n := range names {
		ps = append(ps, recPeer(t, s, n))
	}
	waitFor(t, "everyone connected", 10*time.Second, func() bool { return len(s.Connected("k_rec")) == len(names) })
	return s, &heard{n: map[string]int{}}, ends, ps
}

func recPeer(t *testing.T, s *SFU, name string) *peer {
	t.Helper()
	p := newPeer(t, s, "k_rec", name)
	p.who.Notices = true
	p.notices = make(chan recordingFrame, 64)
	if err := p.join(); err != nil {
		t.Fatal(err)
	}
	p.send(30)
	t.Cleanup(p.stop)
	return p
}

// told waits for the notice (or its end) and confirms it if asked to.
func (p *peer) told(state string, confirm bool) recordingFrame {
	p.t.Helper()
	for {
		select {
		case f := <-p.notices:
			if f.State != state {
				continue
			}
			if confirm {
				if err := p.s.ConfirmRecording(p.call, p.who.Device, p.sid, f.ID); err != nil {
					p.t.Error(err)
				}
			}
			return f
		case <-time.After(5 * time.Second):
			p.t.Fatalf("%s: no call.recording %s", p.who.Addr, state)
		}
	}
}

func begin(t *testing.T, s *SFU, h *heard, ps ...*peer) {
	t.Helper()
	n := h.all() // from an earlier recording
	asked := make(chan error, 1)
	go func() {
		asked <- s.AskRecording(context.Background(), "k_rec", Recording{ID: "r1", By: "alice", Since: time.Now()})
	}()
	for _, p := range ps {
		if f := p.told("on", true); f.By != "alice" || f.ID != "r1" {
			t.Fatalf("notice: %+v", f)
		}
	}
	if err := <-asked; err != nil {
		t.Fatal(err)
	}
	if h.all() != n {
		t.Fatal("sound was recorded before the recording began")
	}
	if err := s.BeginRecording("k_rec", "r1", h); err != nil {
		t.Fatal(err)
	}
}

func refusedFor(t *testing.T, err error, reason, who string) {
	t.Helper()
	var r *RecordingRefused
	if !errors.As(err, &r) || r.Reason != reason || r.Who != who {
		t.Fatalf("got %v, want %s %s", err, reason, who)
	}
}

// still says nothing reaches the recorder for a while.
func (h *heard) still(t *testing.T, what string) {
	t.Helper()
	n := h.all()
	time.Sleep(400 * time.Millisecond)
	if got := h.all(); got > n+1 { // one packet may have been on its way
		t.Fatalf("%s: %d packets recorded", what, got-n)
	}
}

func TestRecordingNeedsEveryone(t *testing.T) {
	s, h, _, ps := recRig(t, "alice", "bob")
	alice, bob := ps[0], ps[1]
	ask := func() error {
		return s.AskRecording(context.Background(), "k_rec", Recording{ID: "r0", By: "alice"})
	}
	done := make(chan error, 1)
	go func() { done <- ask() }()
	alice.told("on", true)
	bob.told("on", false)
	refusedFor(t, <-done, RecUnconfirmed, "bob")
	if f := alice.told("off", false); f.Reason != RecUnconfirmed || f.Who != "bob" {
		t.Fatalf("%+v", f)
	}
	if err := s.BeginRecording("k_rec", "r0", h); err == nil {
		t.Fatal("a refused recording began")
	}

	// A device that doesn't know the notice: refused at once, nobody bothered.
	old := newPeer(t, s, "k_rec", "charlie")
	if err := old.join(); err != nil {
		t.Fatal(err)
	}
	refusedFor(t, ask(), RecUnsupported, "charlie")
	h.still(t, "refused")
}

func TestRecordingGate(t *testing.T) {
	s, h, ends, ps := recRig(t, "alice", "bob")
	var mu sync.Mutex
	var users []string
	s.SetRecordingHeard(func(_, id string, u []string) {
		mu.Lock()
		if len(u) > len(users) {
			users = slices.Sorted(slices.Values(u))
		}
		mu.Unlock()
	})
	isFor := func() string { mu.Lock(); defer mu.Unlock(); return strings.Join(users, " ") }
	alice, bob := ps[0], ps[1]
	begin(t, s, h, alice, bob)
	waitFor(t, "both recorded", 5*time.Second, func() bool { return h.of("d_alice") > 20 && h.of("d_bob") > 20 })
	if err := s.AskRecording(context.Background(), "k_rec", Recording{ID: "r2"}); !errors.Is(err, ErrRecording) {
		t.Fatalf("a second one: %v", err)
	}

	// Someone joins: nobody is recorded until they were told.
	charlie := recPeer(t, s, "charlie")
	charlie.told("on", false)
	waitFor(t, "charlie connected", 5*time.Second, func() bool { return len(s.Connected("k_rec")) == 3 })
	h.still(t, "before charlie knew")
	if h.of("d_charlie") != 0 {
		t.Fatal("charlie was recorded before being told")
	}
	if got := isFor(); got != alice.who.User+" "+bob.who.User {
		t.Fatalf("the recording is for %s before charlie confirmed", got)
	}
	_ = s.ConfirmRecording("k_rec", "d_charlie", charlie.sid, "another")
	h.still(t, "after confirming another recording")
	charlie.told("on", true) // sent again while unconfirmed
	waitFor(t, "charlie recorded", 5*time.Second, func() bool { return h.of("d_charlie") > 20 })

	waitFor(t, "charlie among those it is for", time.Second, func() bool { return strings.Contains(isFor(), charlie.who.User) })

	// Bob's socket drops: his media and his mark go on. When it is back,
	// he is told again, and counts again only once he confirms.
	s.Detach(bob.sig)
	n := h.of("d_bob")
	waitFor(t, "bob still recorded", 5*time.Second, func() bool { return h.of("d_bob") > n+10 })
	for len(bob.notices) > 0 {
		<-bob.notices
	}
	if err := bob.join(); err != nil {
		t.Fatal(err)
	}
	h.still(t, "bob back, not confirmed")
	bob.told("on", true)
	n = h.of("d_bob")
	waitFor(t, "bob recorded again", 5*time.Second, func() bool { return h.of("d_bob") > n+10 })

	// Muted people aren't recorded, whatever their app sends.
	_ = s.Mute("k_rec", "d_bob", bob.sid, false, false, false)
	time.Sleep(50 * time.Millisecond)
	n = h.of("d_bob")
	time.Sleep(300 * time.Millisecond)
	if h.of("d_bob") != n {
		t.Fatal("recorded while muted")
	}

	// A second device of alice's that never confirms ends it, for everyone.
	alice2 := newPeer(t, s, "k_rec", "alice")
	alice2.who.Device, alice2.who.Notices, alice2.notices = "d_alice2", true, make(chan recordingFrame, 64)
	if err := alice2.join(); err != nil {
		t.Fatal(err)
	}
	alice2.told("on", false)
	h.still(t, "alice's second device")
	for _, p := range []*peer{alice, bob, charlie, alice2} {
		if f := p.told("off", false); f.Reason != RecUnconfirmed || f.Who != "alice" {
			t.Fatalf("%+v", f)
		}
	}
	if e := <-ends; e != (recEnd{"r1", RecUnconfirmed, "alice"}) {
		t.Fatalf("%+v", e)
	}
	h.still(t, "after it ended")
}

func TestRecordingEnds(t *testing.T) {
	s, h, ends, ps := recRig(t, "alice", "bob")
	begin(t, s, h, ps...)
	old := newPeer(t, s, "k_rec", "charlie") // an old app joins
	if err := old.join(); err != nil {
		t.Fatal(err)
	}
	if e := <-ends; e != (recEnd{"r1", RecUnsupported, "charlie"}) {
		t.Fatalf("%+v", e)
	}
	h.still(t, "an old app is in the call")
	s.Leave("k_rec", "d_charlie", "", ReasonLeft)
	h.still(t, "ended is ended")

	for _, p := range ps {
		p.told("off", false)
	}
	// Bob is offline when the next one ends: he hears of it when he is back.
	begin(t, s, h, ps...)
	s.Detach(ps[1].sig)
	s.StopRecording("k_rec", "r1", RecStopped, "alice")
	<-ends
	ps[0].told("off", false)
	if len(ps[1].notices) != 0 {
		t.Fatal("bob was reached offline")
	}
	if err := ps[1].join(); err != nil {
		t.Fatal(err)
	}
	if f := ps[1].told("off", false); f.ID != "r1" || f.Who != "alice" {
		t.Fatalf("%+v", f)
	}
	begin(t, s, h, ps...)
	s.CloseCall("k_rec", ReasonEnded)
	if e := <-ends; e.reason != RecEnded {
		t.Fatalf("%+v", e)
	}
	if f := ps[1].told("off", false); f.Reason != RecEnded {
		t.Fatalf("%+v", f)
	}
}
