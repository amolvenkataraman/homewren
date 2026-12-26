// SPDX-License-Identifier: AGPL-3.0-or-later

package sfu

import (
	"errors"
	"log"
	"sync"
	"sync/atomic"
	"time"

	"github.com/pion/sdp/v3"
	"github.com/pion/webrtc/v4"

	"homewren/internal/safe"
)

// Negotiation timing.
const (
	offerDebounce = 40 * time.Millisecond
	offerResend   = 5 * time.Second  // an unanswered offer is sent again (lost frame, reconnect)
	offerGiveUp   = 20 * time.Second // and the session closes when it stays unanswered
	detachGiveUp  = 20 * time.Second // a session whose socket is gone closes unless one re-attaches
	videoStale    = 3 * time.Second  // a camera or screen that sent nothing this long counts as off
	maxCandidates = 32
	maxSlots      = 96 // receive transceivers on one PeerConnection
)

// participant is one device's session in a call: one PeerConnection that
// publishes up to three tracks (mids 0, 1, 2: mic, camera, screen) and
// receives everyone else's in "slots".
type participant struct {
	room  *room
	who   Who
	sid   string
	pc    *webrtc.PeerConnection
	down  *downlink // what pc sends, and what it can carry; nil for people on other servers
	pubTx [3]*webrtc.RTPTransceiver
	link  *link // set: someone in the call on another server; they have no PeerConnection here

	mu         sync.Mutex
	sig        Signal
	detachedAt time.Time
	pub        [3]*upTrack
	publishing [3]bool // what the client says it sends (call.mute)
	stale      [3]bool // published, but nothing arrived for videoStale
	slots      []*downTrack
	codec      string // the audio codec offered, in a call through a bridge
	connected  bool
	closed     bool
	candidates int

	small             *upTrack // the small copy of the camera, for listeners on weak links (share.go)
	smallTx           *webrtc.RTPTransceiver
	smallOn           int // what it was asked to be, kbit/s; 0: not wanted
	smallLow          int // the least a listener had room for since smallSet
	smallAt, smallSet time.Time
	redIn             bool // asked to send sound with repeats
	redAt             time.Time

	toldQuality []byte

	shareMu  sync.Mutex
	sharedAt time.Time
	short    atomic.Bool // its link carries less than there is for it

	offering bool // an offer is waiting for its answer
	pending  bool // something changed meanwhile: offer again after the answer
	offerSDP string
	offerAt  time.Time
	timer    *time.Timer

	// Under room.mu: this session said its person knows about the room's
	// recording, and when it was asked (recording.go).
	app  *appLeg // an XMPP app (app.go)
	made time.Time

	recOK    bool
	recAsked time.Time
}

func newParticipant(s *SFU, who Who, sid string, sig Signal) (*participant, error) {
	pc, down, err := s.engine(who.Bridged).connect()
	if err != nil {
		return nil, err
	}
	p := &participant{who: who, sid: sid, pc: pc, down: down, sig: sig, publishing: [3]bool{true, false, false}}
	kinds := [3]webrtc.RTPCodecType{webrtc.RTPCodecTypeAudio, webrtc.RTPCodecTypeVideo, webrtc.RTPCodecTypeVideo}
	for i, k := range kinds {
		tx, err := pc.AddTransceiverFromKind(k, webrtc.RTPTransceiverInit{Direction: webrtc.RTPTransceiverDirectionRecvonly})
		if err != nil {
			pc.Close()
			return nil, err
		}
		p.pubTx[i] = tx
	}
	if who.Small && !who.Bridged {
		tx, err := pc.AddTransceiverFromKind(webrtc.RTPCodecTypeVideo, webrtc.RTPTransceiverInit{Direction: webrtc.RTPTransceiverDirectionRecvonly})
		if err != nil {
			pc.Close()
			return nil, err
		}
		p.smallTx = tx
	}
	down.onReport = func() { p.share(time.Now()) }
	down.onLate = p.latePictures
	pc.OnTrack(p.onTrack)
	pc.OnConnectionStateChange(p.onState)
	return p, nil
}

// preferCodec offers only this audio codec from now on (calls through a
// bridge). Packets are forwarded with the payload type they came with, so
// a change needs no new tracks.
func (p *participant) preferCodec(name string) {
	c := []webrtc.RTPCodecParameters{Codecs[name]}
	p.mu.Lock()
	p.codec = name
	txs := []*webrtc.RTPTransceiver{p.pubTx[0]}
	for _, d := range p.slots {
		if d.kind == webrtc.RTPCodecTypeAudio {
			txs = append(txs, d.tx)
		}
	}
	p.mu.Unlock()
	for _, tx := range txs {
		if err := tx.SetCodecPreferences(c); err != nil {
			log.Printf("sfu: codec %s for %s: %v", name, p.who.Device, err)
		}
	}
}

// start sends the first offer.
func (p *participant) start() { p.negotiate() }

func (p *participant) send(b []byte) {
	p.mu.Lock()
	sig := p.sig
	p.mu.Unlock()
	if sig != nil && b != nil {
		sig.Send(b)
	}
}

func (p *participant) attach(sig Signal) {
	p.mu.Lock()
	p.sig = sig
	p.detachedAt = time.Time{}
	offer := p.offerSDP
	p.mu.Unlock()
	if offer != "" {
		p.sendOffer(offer)
	}
	p.mu.Lock()
	if p.smallOn > 0 {
		p.tellSmall(p.smallOn, time.Now())
	}
	p.toldQuality = nil
	p.mu.Unlock()
	p.room.tellRecording(p)
	p.room.rosterChanged()
}

func (p *participant) detach(sig Signal) {
	p.mu.Lock()
	if p.sig == sig {
		p.sig = nil
		p.detachedAt = time.Now()
	}
	p.mu.Unlock()
}

func (p *participant) isConnected() bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.connected && !p.closed
}

func (p *participant) published() []*upTrack {
	p.mu.Lock()
	defer p.mu.Unlock()
	var out []*upTrack
	for _, u := range p.pub {
		if u != nil {
			out = append(out, u)
		}
	}
	return out
}

func (p *participant) audio() *upTrack {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.pub[0]
}

func (p *participant) mutedAudio() bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	return !p.publishing[0]
}

func (p *participant) slotList() []*downTrack {
	p.mu.Lock()
	defer p.mu.Unlock()
	return append([]*downTrack(nil), p.slots...)
}

func (p *participant) setMute(audio, video, screen bool) {
	p.mu.Lock()
	p.publishing = [3]bool{audio, video, screen}
	p.mu.Unlock()
	p.room.rosterChanged()
}

func (p *participant) rosterEntry() rosterEntry {
	p.mu.Lock()
	defer p.mu.Unlock()
	on := func(i int) bool { return p.publishing[i] && p.pub[i] != nil && !p.stale[i] }
	return rosterEntry{Device: p.who.Device, User: p.who.User, Addr: p.who.Addr,
		Audio: p.publishing[0], Video: on(1), Screen: on(2), Connected: p.connected}
}

// trackMap: which of this client's mids carry whose track now.
func (p *participant) trackMap() map[string]TrackInfo {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.trackMapLocked()
}

func (p *participant) trackMapLocked() map[string]TrackInfo {
	m := map[string]TrackInfo{}
	for _, d := range p.slots {
		mid := d.tx.Mid()
		if mid == "" {
			continue
		}
		if u := d.source(); u != nil {
			m[mid] = TrackInfo{Device: u.owner.who.Device, Addr: u.owner.who.Addr, Source: sourceNames[u.source]}
		}
	}
	return m
}

// ---- negotiation (the server always offers) ----

// negotiate schedules an offer: at once if none is outstanding (after a
// short debounce, so a burst of changes is one offer), else after the answer.
func (p *participant) negotiate() {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.closed || p.link != nil || p.app != nil {
		return
	}
	if p.offering {
		p.pending = true
		return
	}
	if p.timer == nil {
		p.timer = time.AfterFunc(offerDebounce, p.makeOffer)
	}
}

func (p *participant) makeOffer() {
	p.mu.Lock()
	p.timer = nil
	if p.closed || p.offering {
		p.mu.Unlock()
		return
	}
	p.offering, p.pending = true, false
	p.mu.Unlock()

	err := func() error {
		offer, err := p.pc.CreateOffer(nil)
		if err != nil {
			return err
		}
		gathered := webrtc.GatheringCompletePromise(p.pc)
		if err := p.pc.SetLocalDescription(offer); err != nil {
			return err
		}
		select {
		case <-gathered: // host candidates on the mux: immediate
		case <-time.After(5 * time.Second):
			return errors.New("gathering timed out")
		}
		return nil
	}()
	if err != nil {
		log.Printf("sfu: offer for %s in %s: %v", p.who.Device, p.room.id, err)
		p.close(ReasonFailed)
		return
	}
	sdpText := p.pc.LocalDescription().SDP
	p.mu.Lock()
	p.offerSDP, p.offerAt = sdpText, time.Now()
	p.mu.Unlock()
	p.sendOffer(sdpText)
}

func (p *participant) sendOffer(sdpText string) {
	p.room.rosterMu.Lock()
	defer p.room.rosterMu.Unlock()
	small := ""
	if p.smallTx != nil {
		small = p.smallTx.Mid()
	}
	p.send(frame(offerFrame{Op: "call.offer", Call: p.room.id, SID: p.sid, SDP: sdpText, Tracks: p.trackMap(), Small: small}))
}

// answer applies the client's answer to the outstanding offer.
func (p *participant) answer(sdpText string) error {
	if len(sdpText) > 64<<10 {
		return errors.New("sdp too large")
	}
	p.mu.Lock()
	if !p.offering || p.offerSDP == "" {
		p.mu.Unlock()
		return errors.New("no offer is waiting for an answer")
	}
	p.mu.Unlock()
	var parsed sdp.SessionDescription
	if err := parsed.UnmarshalString(sdpText); err != nil {
		return errors.New("malformed sdp")
	}
	if err := p.pc.SetRemoteDescription(webrtc.SessionDescription{Type: webrtc.SDPTypeAnswer, SDP: sdpText}); err != nil {
		p.close(ReasonFailed)
		return err
	}
	p.mu.Lock()
	p.offering, p.offerSDP = false, ""
	again := p.pending
	p.mu.Unlock()
	if again {
		p.negotiate()
	}
	return nil
}

func (p *participant) candidate(c webrtc.ICECandidateInit) error {
	p.mu.Lock()
	p.candidates++
	n := p.candidates
	p.mu.Unlock()
	if n > maxCandidates {
		return errors.New("too many candidates")
	}
	if len(c.Candidate) > 512 {
		return errors.New("candidate too long")
	}
	// Not needed (ICE-lite learns addresses from the client's checks); a
	// candidate before the answer or a malformed one is simply ignored.
	_ = p.pc.AddICECandidate(c)
	return nil
}

// ---- media ----

func (p *participant) onTrack(remote *webrtc.TrackRemote, recv *webrtc.RTPReceiver) {
	if p.smallTx != nil && p.smallTx.Receiver() == recv {
		u := newUpTrack(p, 1, remote, recv)
		u.small = true
		p.mu.Lock()
		p.small = u
		closed := p.closed
		p.mu.Unlock()
		if !closed {
			go func() {
				defer safe.Recover("call media reader")
				u.readLoop()
			}()
		}
		return
	}
	src := -1
	for i, tx := range p.pubTx {
		if tx.Receiver() == recv {
			src = i
		}
	}
	if src < 0 || remote.Kind() != p.pubTx[src].Kind() {
		return // only the three publish transceivers carry media in
	}
	p.takeTrack(src, newUpTrack(p, src, remote, recv))
}

// takeTrack publishes a track of p's in the room.
func (p *participant) takeTrack(src int, u *upTrack) {
	p.mu.Lock()
	if p.closed {
		p.mu.Unlock()
		return
	}
	old := p.pub[src]
	p.pub[src] = u
	p.stale[src] = false
	p.mu.Unlock()
	if old != nil {
		p.room.unpublish(old)
	}
	go func() {
		defer safe.Recover("call media reader")
		u.readLoop()
	}()
	p.room.publish(u)
	p.mu.Lock()
	closed := p.closed
	p.mu.Unlock()
	if closed { // while it was being published: close may have missed it
		p.room.unpublish(u)
	}
}

// subscribe gives this participant u: a free slot of its kind, or a new one
// (which needs a new offer).
func (p *participant) subscribe(u *upTrack) {
	if p.app != nil {
		p.fill()
		return
	}
	p.mu.Lock()
	if p.closed || p.link != nil { // their server gets it over the link
		p.mu.Unlock()
		return
	}
	var free *downTrack
	for _, d := range p.slots {
		s := d.source()
		if s == u {
			p.mu.Unlock()
			return
		}
		if s == nil && free == nil && d.kind == u.kind {
			free = d
		}
	}
	if free != nil {
		free.setSource(u) // while p.mu is held: two tracks at once mustn't take the same slot
		p.mu.Unlock()
		u.addSub(free)
		return
	}
	if len(p.slots) >= maxSlots {
		p.mu.Unlock()
		log.Printf("sfu: %s in %s has %d slots; not adding more", p.who.Device, p.room.id, maxSlots)
		return
	}
	d := newDownTrack(p, u.kind, len(p.slots))
	tx, err := p.pc.AddTransceiverFromTrack(d, webrtc.RTPTransceiverInit{Direction: webrtc.RTPTransceiverDirectionSendonly})
	if err != nil {
		p.mu.Unlock()
		log.Printf("sfu: add track for %s: %v", p.who.Device, err)
		return
	}
	d.tx = tx
	if p.codec != "" && d.kind == webrtc.RTPCodecTypeAudio {
		if err := tx.SetCodecPreferences([]webrtc.RTPCodecParameters{Codecs[p.codec]}); err != nil {
			log.Printf("sfu: codec %s for %s: %v", p.codec, p.who.Device, err)
		}
	}
	d.setSource(u) // before anyone else sees the slot: without a source it counts as free
	p.slots = append(p.slots, d)
	p.mu.Unlock()
	u.addSub(d)
	go func(s *webrtc.RTPSender) {
		defer safe.Recover("call RTCP reader")
		d.readRTCP(s)
	}(tx.Sender())
	p.negotiate()
}

func (p *participant) unsubscribe(u *upTrack) {
	for _, d := range p.slotList() {
		if d.source() == u {
			d.setSource(nil)
			u.removeSub(d)
		}
	}
	if p.app != nil {
		p.fill()
	}
}

// clearPub forgets a published track that ended.
func (p *participant) clearPub(u *upTrack) bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.small == u {
		p.small = nil
		return false
	}
	if p.pub[u.source] == u {
		p.pub[u.source] = nil
		return true
	}
	return false
}

func (p *participant) onState(st webrtc.PeerConnectionState) {
	switch st {
	case webrtc.PeerConnectionStateConnected:
		p.mu.Lock()
		was := p.connected
		p.connected = !p.closed
		p.mu.Unlock()
		if !was {
			p.room.presence()
			p.room.rosterChanged()
		}
	case webrtc.PeerConnectionStateFailed, webrtc.PeerConnectionStateClosed:
		p.close(ReasonFailed)
	}
}

// discard drops a session that never made it into a room.
func (p *participant) discard() {
	p.mu.Lock()
	p.closed = true
	p.mu.Unlock()
	go p.closePCs()
}

// close ends the session: tells the client (unless it asked), closes the
// PeerConnection, and takes its tracks out of the room.
func (p *participant) close(reason string) {
	p.mu.Lock()
	if p.closed || p.room == nil {
		p.mu.Unlock()
		return
	}
	p.closed = true
	was := p.connected
	p.connected = false
	if p.timer != nil {
		p.timer.Stop()
		p.timer = nil
	}
	sig := p.sig
	p.mu.Unlock()
	if sig != nil && reason != ReasonLeft {
		sig.Send(frame(closedFrame{Op: "call.closed", Call: p.room.id, SID: p.sid, Reason: reason}))
	}
	if p.pc != nil {
		go p.closePCs() // can take a moment (DTLS close_notify); nothing waits for it
	}
	p.room.remove(p)
	if was {
		p.room.presence()
	}
}

// secondTick: offers left unanswered, sockets gone, liveness, and the
// bitrate this publisher should aim for.
func (p *participant) secondTick(now time.Time) {
	p.mu.Lock()
	resend := p.offering && p.offerSDP != "" && now.Sub(p.offerAt) >= offerResend
	giveUp := p.offering && p.offerSDP != "" && now.Sub(p.offerAt) >= offerGiveUp
	gone := p.sig == nil && !p.detachedAt.IsZero() && now.Sub(p.detachedAt) >= detachGiveUp
	offer := p.offerSDP
	late := p.app != nil && !p.connected && now.Sub(p.made) >= appSetup
	p.mu.Unlock()
	switch {
	case giveUp || gone || late:
		p.close(ReasonFailed)
		return
	case resend:
		p.sendOffer(offer)
	}
	p.share(now)
	p.retarget(now, true)
	p.smallTick(now)
	p.askRepeats(now)
}

// refreshLive marks cameras and screens that stopped sending; true if that changed.
func (p *participant) refreshLive(now time.Time) bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	changed := false
	for i := 1; i < 3; i++ {
		stale := p.pub[i] != nil && now.Sub(p.pub[i].lastAt()) >= videoStale
		if stale != p.stale[i] {
			p.stale[i] = stale
			changed = true
		}
	}
	return changed
}

// latePictures: pictures waited so long for a slow link that they were
// dropped. What follows needs a keyframe.
func (p *participant) latePictures() {
	for _, d := range p.slotList() {
		if d.kind == webrtc.RTPCodecTypeVideo {
			d.refresh()
		}
	}
}

const (
	redInHold = 20 * time.Second
	redInGap  = 6 * time.Second
)

// askRepeats has the client send its sound with repeats (RED) while its link
// loses packets: the order of codecs in our offer decides what it sends.
func (p *participant) askRepeats(now time.Time) {
	u := p.audio()
	if u == nil || u.remote == nil || p.link != nil || p.app != nil || p.who.Bridged {
		return
	}
	loss := u.lossIn.tick()
	p.mu.Lock()
	on := p.redIn
	switch {
	case loss > redFrom && !on && now.Sub(p.redAt) > redInGap:
		on = true
	case loss > redFrom/2:
		if on {
			p.redAt = now
		}
	case on && now.Sub(p.redAt) > redInHold:
		on = false
	}
	if on == p.redIn {
		p.mu.Unlock()
		return
	}
	p.redIn, p.redAt = on, now
	tx := p.pubTx[0]
	p.mu.Unlock()
	opus, red := opusCodec, redCodec
	opus.RTCPFeedback = []webrtc.RTCPFeedback{{Type: webrtc.TypeRTCPFBTransportCC}} // what isn't named here is dropped
	red.RTCPFeedback = opus.RTCPFeedback
	order := []webrtc.RTPCodecParameters{opus, red}
	if on {
		order = []webrtc.RTPCodecParameters{red, opus}
	}
	if err := tx.SetCodecPreferences(order); err == nil {
		p.negotiate()
	}
}
