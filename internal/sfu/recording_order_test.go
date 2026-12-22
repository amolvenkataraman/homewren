// SPDX-License-Identifier: AGPL-3.0-or-later

package sfu

import (
	"bytes"
	"sync"
	"testing"
	"time"
)

// sink keeps what a session was sent.
type sink struct {
	mu  sync.Mutex
	got [][]byte
}

func (s *sink) Send(b []byte) bool {
	s.mu.Lock()
	s.got = append(s.got, b)
	s.mu.Unlock()
	return true
}

func (s *sink) last() []byte {
	s.mu.Lock()
	defer s.mu.Unlock()
	if len(s.got) == 0 {
		return nil
	}
	return s.got[len(s.got)-1]
}

func gateOpen(r *room) bool {
	r.tap.mu.RLock()
	defer r.tap.mu.RUnlock()
	return r.tap.to != nil
}

func bareRoom(names ...string) (*room, []*participant) {
	r := &room{sfu: &SFU{}, id: "k_rec", people: map[string]*participant{}, stop: make(chan struct{})}
	var ps []*participant
	for _, n := range names {
		p := &participant{who: Who{Device: "d_" + n, User: "u_" + n, Addr: n, Notices: true}, sid: "sid-" + n, sig: &sink{}, room: r}
		r.people[p.who.Device] = p
		ps = append(ps, p)
	}
	return r, ps
}

// A notice that is sent again never arrives after "it's over": that device
// would show the mark until the call ends.
func TestRecordingOffIsLast(t *testing.T) {
	for range 300 {
		r, ps := bareRoom("alice", "bob")
		r.rec = &recording{Recording: Recording{ID: "r1", By: "alice"}, asking: true, ready: make(chan struct{}), ended: make(chan struct{})}
		stop, done := make(chan struct{}), make(chan struct{})
		go func() {
			defer close(done)
			for {
				select {
				case <-stop:
					return
				default:
					r.recordingTick(time.Now())
				}
			}
		}()
		time.Sleep(200 * time.Microsecond)
		r.stopRecording("r1", RecStopped, "bob")
		close(stop)
		<-done
		for _, p := range ps {
			if b := p.sig.(*sink).last(); !bytes.Contains(b, []byte(`"state":"off"`)) {
				t.Fatalf("%s was last told %s", p.who.Addr, b)
			}
		}
	}
}

// Someone who hasn't confirmed leaves: their tracks stop before the way to
// the recorder opens for the others.
func TestLeaverIsNotRecorded(t *testing.T) {
	r, ps := bareRoom("alice", "charlie")
	h := &heard{n: map[string]int{}}
	r.rec = &recording{Recording: Recording{ID: "r1"}, to: h, ready: make(chan struct{}), ended: make(chan struct{})}
	charlie := ps[1]
	u := &upTrack{owner: charlie}
	u.subs.Store(&[]*downTrack{})
	charlie.pub[0] = u
	ps[0].recOK = true
	charlie.mu.Lock() // holds remove up where it looks for charlie's tracks
	done := make(chan struct{})
	go func() { defer close(done); r.remove(charlie) }()
	time.Sleep(100 * time.Millisecond)
	if gateOpen(r) && !u.stopped.Load() {
		t.Error("the gate is open while charlie's track still runs")
	}
	charlie.mu.Unlock()
	<-done
	if !gateOpen(r) {
		t.Fatal("alice is alone and confirmed: she is recorded")
	}
	// Even a track that somehow lives on isn't: its owner didn't confirm.
	u.stopped.Store(false)
	r.record(u, 111, 1, 960, []byte{1}, time.Now())
	if h.of("d_charlie") != 0 {
		t.Fatal("charlie was recorded")
	}
}
