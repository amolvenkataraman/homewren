// SPDX-License-Identifier: AGPL-3.0-or-later

package sfu

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"slices"
	"sync"
	"time"

	"homewren/internal/safe"
)

// Recording a call (spec §6.9): nobody's sound reaches the recorder unless
// every session in the call has said, about this very recording, that its
// person was told: the app dinged and shows the mark, or the bridge played
// the tone. The room holds that gate, not the clients. Whoever joins closes
// it, and so does a session that comes back on a new socket; it opens again
// when they have confirmed too.

var ( // tests shorten them
	recordAskWait  = 5 * time.Second  // for everyone's confirmation before a recording starts
	recordJoinWait = 10 * time.Second // for a newcomer's, before the recording stops
)

// ToneEvery is how often a bridge repeats the tone to the person on the phone.
const ToneEvery = 15 * time.Second

const recordResend = 2 * time.Second // the notice is sent again while unconfirmed

// Why a recording ended or didn't start (call.recording's reason).
const (
	RecStopped     = "stopped"     // someone stopped it (who)
	RecEnded       = "ended"       // the call ended
	RecUnsupported = "unsupported" // a device that can't show the notice (who)
	RecUnconfirmed = "unconfirmed" // a device that didn't say it shows the notice (who)
	RecCodec       = "codec"       // the call uses sound that can't be recorded (G.722)
	RecServer      = "server"      // someone (who) is in the call on another server, whose apps this one can't ask
	RecTransfer    = "transfer"    // the call is being handed over
	RecFailed      = "failed"
)

// Recording is one recording of a call: who started it, by address.
type Recording struct {
	ID    string
	By    string
	Since time.Time
}

// Recorder takes the call's sound while everyone knows (*callrec.Recorder).
// Packet must not wait: the call does while it runs.
type Recorder interface {
	Packet(src any, payloadType uint8, seq uint16, ts uint32, payload []byte, now time.Time)
}

// RecordingRefused says why a recording can't start; Who is whose device it is.
type RecordingRefused struct{ Reason, Who string }

func (e *RecordingRefused) Error() string {
	return fmt.Sprintf("not recorded: %s %s", e.Reason, e.Who)
}

// ErrRecording: the call is being recorded already.
var ErrRecording = errors.New("the call is already being recorded")

type recording struct {
	Recording
	asking bool
	to     Recorder      // nil until everyone confirmed the first time
	ready  chan struct{} // closed when they did
	ended  chan struct{} // closed when it's over
	reason string
	who    string
	heard  map[string]bool // users with a confirmed session while it ran
}

// tap is the way to the recorder. It is open only while every session in the
// room has confirmed, and only for the tracks of those sessions. Changing it
// waits for the packets being handed over (never for the recorder, which
// only queues them), so what the recorder got is exactly what was sent while
// the gate was open.
type tap struct {
	mu   sync.RWMutex
	to   Recorder
	from map[*participant]bool
}

func (t *tap) set(to Recorder, from map[*participant]bool) {
	t.mu.Lock()
	t.to, t.from = to, from
	t.mu.Unlock()
}

// record hands a packet of u's sound to the recorder, if there is one now.
func (r *room) record(u *upTrack, pt uint8, seq uint16, ts uint32, payload []byte, now time.Time) {
	r.tap.mu.RLock()
	defer r.tap.mu.RUnlock()
	if r.tap.to != nil && r.tap.from[u.owner] && !u.stopped.Load() {
		r.tap.to.Packet(u, pt, seq, ts, payload, now)
	}
}

type recordingFrame struct {
	Op        string     `json:"op"` // call.recording
	Call      string     `json:"call"`
	SID       string     `json:"sid"`
	ID        string     `json:"id"`
	State     string     `json:"state"` // on | off
	By        string     `json:"by"`
	Since     *time.Time `json:"since,omitempty"`
	ToneEvery int        `json:"tone_every,omitempty"` // to a bridge, in seconds
	Reason    string     `json:"reason,omitempty"`
	Who       string     `json:"who,omitempty"`
}

func (r *room) overFrame(p *participant, rec *recording) []byte {
	return frame(recordingFrame{Op: "call.recording", Call: r.id, SID: p.sid, ID: rec.ID, State: "off", By: rec.By, Reason: rec.reason, Who: rec.who})
}

func (r *room) recordingFrame(p *participant, rec *recording) []byte {
	f := recordingFrame{Op: "call.recording", Call: r.id, SID: p.sid, ID: rec.ID, State: "on", By: rec.By, Since: &rec.Since}
	if p.who.Carrier {
		f.ToneEvery = int(ToneEvery / time.Second)
	}
	return frame(f)
}

func (s *SFU) room(callID string) *room {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.rooms[callID]
}

// AskRecording tells everyone in the call that it will be recorded and
// waits until every device confirmed it told its person. Nothing is
// recorded yet; BeginRecording starts that.
func (s *SFU) AskRecording(ctx context.Context, callID string, in Recording) error {
	r := s.room(callID)
	if r == nil {
		return ErrNoSession
	}
	rec := &recording{Recording: in, asking: true, ready: make(chan struct{}), ended: make(chan struct{})}
	now := time.Now()
	r.mu.Lock()
	if r.stopped {
		r.mu.Unlock()
		return ErrNoSession
	}
	if r.rec != nil {
		r.mu.Unlock()
		return ErrRecording
	}
	if r.codec == "G722" {
		r.mu.Unlock()
		return &RecordingRefused{Reason: RecCodec}
	}
	for _, p := range r.people {
		if p.link != nil {
			r.mu.Unlock()
			return &RecordingRefused{RecServer, p.who.Addr}
		}
	}
	for _, p := range r.people {
		if !p.who.Notices {
			r.mu.Unlock()
			return &RecordingRefused{RecUnsupported, p.who.Addr}
		}
	}
	r.rec = rec
	for _, p := range r.people {
		p.recOK, p.recAsked = false, now
		p.send(r.recordingFrame(p, rec)) // under r.mu, as all of them: never "on" after "off"
	}
	r.mu.Unlock()
	t := time.NewTimer(recordAskWait)
	defer t.Stop()
	select {
	case <-rec.ready:
		return nil
	case <-rec.ended:
		return &RecordingRefused{rec.reason, rec.who}
	case <-ctx.Done():
	case <-t.C:
	}
	who := ""
	r.mu.Lock()
	for _, p := range r.people {
		if !p.recOK {
			who = p.who.Addr
		}
	}
	r.mu.Unlock()
	r.stopRecording(in.ID, RecUnconfirmed, who)
	return &RecordingRefused{rec.reason, rec.who}
}

// BeginRecording lets the call's sound through to the recorder, now and
// whenever everyone in the call has confirmed.
func (s *SFU) BeginRecording(callID, id string, to Recorder) error {
	r := s.room(callID)
	if r == nil {
		return ErrNoSession
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.rec == nil || r.rec.ID != id {
		return ErrNoSession
	}
	r.rec.asking, r.rec.to = false, to
	r.gateLocked()
	return nil
}

// StopRecording ends a call's recording (any when id is "") and tells
// everyone why; false when there is none.
func (s *SFU) StopRecording(callID, id, reason, who string) bool {
	r := s.room(callID)
	return r != nil && r.stopRecording(id, reason, who)
}

// RecordingID is the recording in progress in a call, "" if none.
func (s *SFU) RecordingID(callID string) string {
	if r := s.room(callID); r != nil {
		r.mu.Lock()
		defer r.mu.Unlock()
		if r.rec != nil {
			return r.rec.ID
		}
	}
	return ""
}

// ConfirmRecording: this device told its person about the recording.
func (s *SFU) ConfirmRecording(callID, device, sid, id string) error {
	p, err := s.session(callID, device, sid)
	if err != nil {
		return err
	}
	r := p.room
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.rec == nil || r.rec.ID != id || r.people[device] != p {
		return nil // over meanwhile
	}
	p.recOK = true
	r.gateLocked()
	return nil
}

// SetRecordingHeard sets what is told who had a confirmed session during a
// recording: everyone so far, each time someone is added, and once more
// before the recording's end is told.
func (s *SFU) SetRecordingHeard(fn func(callID, id string, users []string)) {
	s.presenceMu.Lock()
	s.onRecHeard = fn
	s.presenceMu.Unlock()
}

// SetRecordingEnded sets what is told when a recording that had begun ends,
// however it ended. It is called on its own goroutine.
func (s *SFU) SetRecordingEnded(fn func(callID, id, reason, who string)) {
	s.presenceMu.Lock()
	s.onRecEnd = fn
	s.presenceMu.Unlock()
}

// gateLocked opens or closes the way to the recorder (r.mu held).
func (r *room) gateLocked() {
	open := r.rec != nil
	for _, p := range r.people {
		open = open && p.recOK
	}
	if open && r.rec.asking {
		select {
		case <-r.rec.ready:
		default:
			close(r.rec.ready)
		}
	}
	if r.rec != nil && r.rec.to != nil {
		r.heardLocked()
	}
	if !open || r.rec.to == nil {
		r.tap.set(nil, nil)
		return
	}
	from := make(map[*participant]bool, len(r.people))
	for _, p := range r.people {
		from[p] = true
	}
	r.tap.set(r.rec.to, from)
}

// heardLocked notes who has a confirmed session while the recording runs:
// the people it is for. A bridge's own session is nobody's.
func (r *room) heardLocked() {
	rec, n := r.rec, len(r.rec.heard)
	for _, p := range r.people {
		if p.recOK && !p.who.Carrier {
			if rec.heard == nil {
				rec.heard = map[string]bool{}
			}
			rec.heard[p.who.User] = true
		}
	}
	if len(rec.heard) == n {
		return
	}
	users := slices.Collect(maps.Keys(rec.heard))
	go func() {
		defer safe.Recover("call recording people")
		r.sfu.tellHeard(r.id, rec.ID, users)
	}()
}

func (s *SFU) tellHeard(callID, id string, users []string) {
	s.presenceMu.Lock()
	fn := s.onRecHeard
	s.presenceMu.Unlock()
	if fn != nil {
		fn(callID, id, users)
	}
}

// tellRecording gives a newcomer, or a session back on a new socket, the
// notice; the gate is closed until it confirms.
func (r *room) tellRecording(p *participant) {
	r.mu.Lock()
	rec := r.rec
	if rec == nil || r.people[p.who.Device] != p {
		if r.lastRec != nil && p.who.Notices {
			p.send(r.overFrame(p, r.lastRec)) // it may have ended while they were away
		}
		r.mu.Unlock()
		return
	}
	p.recOK, p.recAsked = false, time.Now()
	r.gateLocked()
	if p.who.Notices {
		p.send(r.recordingFrame(p, rec))
	}
	r.mu.Unlock()
	if !p.who.Notices {
		reason := RecUnsupported
		if p.link != nil {
			reason = RecServer
		}
		r.stopRecording(rec.ID, reason, p.who.Addr)
	}
}

// recordingTick repeats unconfirmed notices and gives up on a newcomer that
// never confirms.
func (r *room) recordingTick(now time.Time) {
	r.mu.Lock()
	rec, late := r.rec, ""
	gone := false
	if rec != nil && !rec.asking {
		for _, p := range r.people {
			if p.recOK {
				continue
			}
			if now.Sub(p.recAsked) >= recordJoinWait {
				gone, late = true, p.who.Addr
			}
		}
	}
	if rec != nil && !gone && r.ticks%int(recordResend/time.Second) == 0 {
		for _, p := range r.people {
			if !p.recOK {
				p.send(r.recordingFrame(p, rec))
			}
		}
	}
	r.ticks++
	r.mu.Unlock()
	if gone {
		r.stopRecording(rec.ID, RecUnconfirmed, late)
	}
}

func (r *room) stopRecording(id, reason, who string) bool {
	r.mu.Lock()
	rec := r.rec
	if rec == nil || id != "" && rec.ID != id {
		r.mu.Unlock()
		return false
	}
	r.rec, r.lastRec = nil, rec
	r.tap.set(nil, nil)
	rec.reason, rec.who = reason, who
	close(rec.ended)
	began := rec.to != nil
	users := slices.Collect(maps.Keys(rec.heard))
	for _, p := range r.people {
		if p.who.Notices {
			p.send(r.overFrame(p, rec))
		}
	}
	r.mu.Unlock()
	if began {
		go func() {
			defer safe.Recover("call recording end")
			r.sfu.tellHeard(r.id, rec.ID, users)
			r.sfu.presenceMu.Lock()
			fn := r.sfu.onRecEnd
			r.sfu.presenceMu.Unlock()
			if fn != nil {
				fn(r.id, rec.ID, reason, who)
			}
		}()
	}
	return true
}
