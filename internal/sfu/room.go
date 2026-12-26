// SPDX-License-Identifier: AGPL-3.0-or-later

package sfu

import (
	"slices"
	"sort"
	"sync"
	"time"

	"homewren/internal/safe"
)

// room is one call's sessions and what they publish.
type room struct {
	sfu *SFU
	id  string

	mu       sync.Mutex
	people   map[string]*participant // by device id
	links    map[string]*link        // to the other servers in the call, by domain (link.go)
	speakers []string                // devices speaking, loudest first (last sent)
	stop     chan struct{}
	stopped  bool
	codec    string // the one audio codec of a call through a bridge
	rec      *recording
	lastRec  *recording // the one that ended last: told to who was away then
	ticks    int

	presMu           sync.Mutex // one presence callback at a time (presence)
	presOn, presMore bool

	rosterMu  sync.Mutex // one round of rosters (and of an offer's tracks) at a time
	qualityMu sync.Mutex // one round of tellQuality at a time

	tap tap // the way to the recorder (recording.go); changed under mu
}

func newRoom(s *SFU, id string) *room {
	r := &room{sfu: s, id: id, people: map[string]*participant{}, links: map[string]*link{}, stop: make(chan struct{})}
	go func() {
		for safe.Run("call room "+id, r.tick) { // a panic restarts the tick
			time.Sleep(time.Second)
		}
	}()
	return r
}

// useCodec sets the codec of a bridge's call if want names one, and
// returns the one to use. Everyone already here gets a new offer when it
// changes.
func (r *room) useCodec(want string) string {
	r.mu.Lock()
	if _, ok := Codecs[want]; !ok {
		want = r.codec
	}
	if want == "" {
		want = defaultCodec
	}
	changed := r.codec != "" && r.codec != want
	r.codec = want
	r.mu.Unlock()
	if want == "G722" {
		r.stopRecording("", RecCodec, "")
	}
	if changed {
		for _, p := range r.list() {
			p.preferCodec(want)
			p.negotiate()
		}
	}
	return want
}

func (r *room) get(device string) *participant {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.people[device]
}

// list is the room's sessions, in device order.
func (r *room) list() []*participant {
	r.mu.Lock()
	defer r.mu.Unlock()
	out := make([]*participant, 0, len(r.people))
	for _, p := range r.people {
		out = append(out, p)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].who.Device < out[j].who.Device })
	return out
}

// added: p was put in the room (under the SFU's lock).
func (r *room) added(p *participant) {
	// Everyone already publishing is offered to the newcomer in its first offer.
	for _, o := range r.list() {
		if o == p {
			continue
		}
		for _, u := range o.published() {
			p.subscribe(u)
		}
	}
	r.tellRecording(p)
	r.rosterChanged()
}

// remove drops a closed participant and its tracks.
func (r *room) remove(p *participant) {
	r.mu.Lock()
	if r.people[p.who.Device] != p {
		r.mu.Unlock()
		return
	}
	r.mu.Unlock()
	for _, u := range p.published() {
		u.stop() // before the way to the recorder opens for the others
	}
	r.mu.Lock()
	if r.people[p.who.Device] != p { // removed twice at once
		r.mu.Unlock()
		return
	}
	delete(r.people, p.who.Device)
	r.gateLocked() // they may be the one everyone waited for
	r.mu.Unlock()
	for _, u := range p.published() {
		r.unpublish(u)
	}
	r.rosterChanged()
	r.dropIfEmpty()
}

func (r *room) dropIfEmpty() {
	r.mu.Lock()
	empty := true
	for _, p := range r.people {
		empty = empty && p.link != nil
	}
	var links []*link
	for _, l := range r.links {
		if l.host { // people elsewhere may be in a call hosted here with nobody here
			empty = false
		}
		links = append(links, l)
	}
	if empty && !r.stopped {
		r.stopped = true
		close(r.stop)
	}
	r.mu.Unlock()
	if empty {
		for _, l := range links {
			l.close(ReasonLeft)
		}
		r.stopRecording("", RecEnded, "")
		r.sfu.removeRoom(r)
	}
}

func (r *room) closeAll(reason string) {
	r.stopRecording("", RecEnded, "")
	for _, l := range r.linkList() {
		l.close(reason)
	}
	for _, p := range r.list() {
		p.close(reason)
	}
	r.dropIfEmpty()
}

// publish offers a newly arrived track to everyone else.
func (r *room) publish(u *upTrack) {
	for _, p := range r.list() {
		if p != u.owner {
			p.subscribe(u)
		}
	}
	for _, l := range r.linkList() {
		l.sync()
	}
	r.rosterChanged()
}

// unpublish frees every slot that carried u.
func (r *room) unpublish(u *upTrack) {
	u.stop()
	for _, p := range r.list() {
		p.unsubscribe(u)
	}
	for _, l := range r.linkList() {
		l.sync()
	}
}

// rosterChanged sends everyone the roster (who's here, what they publish,
// and which of their own mids carries whom).
func (r *room) rosterChanged() {
	r.rosterMu.Lock() // one at a time: an older list must not arrive last
	defer r.rosterMu.Unlock()
	ps := r.list()
	people := make([]rosterEntry, 0, len(ps))
	for _, p := range ps {
		people = append(people, p.rosterEntry())
	}
	for _, p := range ps {
		if p.app != nil {
			p.fill() // the camera or the screen, whichever is on
			continue
		}
		p.send(frame(rosterFrame{Op: "call.roster", Call: r.id, SID: p.sid, People: people, Tracks: p.trackMap()}))
	}
	for _, l := range r.linkList() {
		l.tell()
	}
}

// presence tells homewren who's connected (from the participant's goroutine).
func (r *room) presence() {
	r.presMu.Lock()
	defer r.presMu.Unlock()
	if r.presOn {
		r.presMore = true
		return
	}
	r.presOn = true
	go func() {
		for {
			safe.Run("call presence", func() { r.sfu.presence(r.id) })
			r.presMu.Lock()
			if !r.presMore {
				r.presOn = false
				r.presMu.Unlock()
				return
			}
			r.presMore = false
			r.presMu.Unlock()
		}
	}()
}

// tick runs the room's periodic work: active speakers (4×/s), and once a
// second the bitrate targets sent to publishers, video liveness in the
// roster, and re-sending unanswered offers.
func (r *room) tick() {
	t := time.NewTicker(250 * time.Millisecond)
	defer t.Stop()
	n := 0
	for {
		select {
		case <-r.stop:
			return
		case now := <-t.C:
			n++
			r.speakersTick(now)
			if n%4 == 0 {
				r.recordingTick(now)
				for _, l := range r.linkList() {
					l.secondTick(now)
				}
				changed := false
				for _, p := range r.list() {
					p.secondTick(now)
					if p.refreshLive(now) {
						changed = true
					}
				}
				if changed {
					r.rosterChanged()
				}
				if n%8 == 0 {
					r.tellQuality()
				}
			}
		}
	}
}

// Speaking: louder than about -50 dBov in at least a third of the audio
// packets of the last 300 ms, held for a second after it stops.
const (
	speakLevel   = 50
	speakWindow  = 300 * time.Millisecond
	speakHold    = time.Second
	speakMinFrac = 0.3
)

func (r *room) speakersTick(now time.Time) {
	type cand struct {
		device string
		loud   float64
	}
	var cs []cand
	for _, p := range r.list() {
		u := p.audio()
		if u == nil || p.mutedAudio() {
			continue
		}
		if loud, ok := u.level.speaking(now); ok {
			cs = append(cs, cand{p.who.Device, loud})
		}
	}
	sort.SliceStable(cs, func(i, j int) bool { return cs[i].loud > cs[j].loud })
	list := make([]string, len(cs))
	for i, c := range cs {
		list[i] = c.device
	}
	r.mu.Lock()
	same := slices.Equal(list, r.speakers)
	r.speakers = list
	r.mu.Unlock()
	if same {
		return
	}
	for _, p := range r.list() {
		if p.app != nil {
			continue
		}
		p.send(frame(speakersFrame{Op: "call.speakers", Call: r.id, SID: p.sid, Speakers: list}))
	}
}

// levels keeps recent audio levels of one track (RFC 6464: 0 is loudest,
// 127 silence).
type levels struct {
	mu        sync.Mutex
	samples   []levelSample
	lastSpeak time.Time
	lastLoud  float64
}

type levelSample struct {
	at    time.Time
	level uint8
}

func (l *levels) add(at time.Time, level uint8) {
	l.mu.Lock()
	l.samples = append(l.samples, levelSample{at, level})
	if len(l.samples) > 64 {
		l.samples = slices.Delete(l.samples, 0, len(l.samples)-64)
	}
	l.mu.Unlock()
}

// speaking reports whether the track is speaking now, and how loud (higher is louder).
func (l *levels) speaking(now time.Time) (float64, bool) {
	l.mu.Lock()
	defer l.mu.Unlock()
	from := now.Add(-speakWindow)
	i := 0
	for i < len(l.samples) && l.samples[i].at.Before(from) {
		i++
	}
	l.samples = l.samples[i:]
	loudN, sum := 0, 0.0
	for _, s := range l.samples {
		if s.level <= speakLevel {
			loudN++
		}
		sum += float64(127 - int(s.level))
	}
	if len(l.samples) > 0 && float64(loudN)/float64(len(l.samples)) >= speakMinFrac {
		l.lastSpeak = now
		l.lastLoud = sum / float64(len(l.samples))
		return l.lastLoud, true
	}
	if !l.lastSpeak.IsZero() && now.Sub(l.lastSpeak) < speakHold {
		return l.lastLoud, true
	}
	return 0, false
}
