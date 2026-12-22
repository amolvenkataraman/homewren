// SPDX-License-Identifier: AGPL-3.0-or-later

package sfu

import (
	"context"
	"encoding/json"
	"errors"
	"log"
	"net"
	"net/netip"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/pion/ice/v4"
	"github.com/pion/rtcp"
	"github.com/pion/sdp/v3"
	"github.com/pion/webrtc/v4"

	"hcpd/internal/safe"
)

// Calls between servers (spec §12.11). Everyone in the call is connected to
// their own server, and each of those servers has one PeerConnection, a
// link, to the call's host. A link carries each person's tracks once,
// however many people hear them at the other end. The other server's people
// are participants of the room here without a PeerConnection of their own.
//
// Both ends run full ICE from the media port, so either one being reachable
// is enough, and there is still no STUN or TURN. The offer and answer cross
// in signed requests between the servers (internal/api/fed_calls.go), which
// binds the link's DTLS certificates to the servers' keys. Who is in the
// call crosses on the link's data channel.
//
// A link has a fixed set of slots, so it is negotiated once. Every packet
// says which track it belongs to (a header extension), and one of a track
// the other end hasn't announced is dropped: a slot that changes hands can
// never pass one person's sound off as another's.

const (
	markURI = "urn:hcp:params:rtp-hdrext:track"

	linkAudio     = 12 // slots each way
	linkVideo     = 16
	maxLinkPeople = 32
	maxLinkSDP    = 256 << 10
	maxLinkCands  = 16
	linkSetup     = 15 * time.Second // from the answer to connected
)

// ErrLink: what the other server sent can't be a link.
var ErrLink = errors.New("not a usable media link")

// LinkOptions describe the other end of a link.
type LinkOptions struct {
	Peer string // its domain
	// Public: neither end uses or tells addresses that aren't public. For
	// servers nobody paired, which could otherwise aim this one at its own LAN.
	Public bool
	// Resolve says who a person of the call at the other end is here; false
	// when they may not be in it. Who's Device is their row's.
	Resolve func(addr string) (Who, bool)
}

type link struct {
	room *room
	opt  LinkOptions
	host bool // the call is hosted here
	pc   *webrtc.PeerConnection
	self *participant // owns the slots; never in the room
	made time.Time

	// Only the worker (listen) uses these.
	last    []byte               // the latest frame, applied again while someone in it was unknown
	miss    bool                 // someone in it was
	unknown map[string]time.Time // addresses that weren't anyone, and when that was asked
	wake    chan struct{}
	inMu    sync.Mutex
	next    []byte // the newest frame not applied yet: older ones don't matter
	frames  int    // in the current window
	since   time.Time

	mu     sync.Mutex
	dc     *webrtc.DataChannel
	open   bool
	closed bool
	done   chan struct{}
	people map[int]*participant // the other end's, by the number it gave them
	tracks map[uint16]*upTrack  // theirs, by mark
	slots  []*downTrack
	marks  map[*upTrack]uint16 // ours
	mark   uint16
	nums   map[*participant]int // ours
	num    int
	told   string
}

type linkPerson struct {
	ID        int       `json:"id"`
	Addr      string    `json:"addr"`
	Connected bool      `json:"connected"`
	Audio     bool      `json:"audio"`
	Video     bool      `json:"video"`
	Screen    bool      `json:"screen"`
	Tracks    [3]uint16 `json:"tracks"` // marks of mic, camera and screen; 0: none
}

type linkFrame struct {
	Op     string       `json:"op"` // people | bye
	People []linkPerson `json:"people,omitempty"`
}

// linkAPI is the engine of links: full ICE, UDP only, on the shared port.
func (s *SFU) linkAPI(ips []net.IP, port int) (*webrtc.API, error) {
	return newAPI(s.fullICE(ips, port), false, markURI)
}

// fullICE: host candidates on the shared media port, and checks of our own.
func (s *SFU) fullICE(ips []net.IP, port int) webrtc.SettingEngine {
	se := webrtc.SettingEngine{}
	se.SetICEMulticastDNSMode(ice.MulticastDNSModeDisabled)
	se.SetICETimeouts(5*time.Second, 10*time.Second, 2*time.Second)
	se.SetIncludeLoopbackCandidate(true)
	se.DisableActiveTCP(true)
	se.SetSRTPProtectionProfiles(0x0007, 0x0001)
	se.SetICEUDPMux(&fixedMux{UDPMux: s.udpMux, addrs: udpAddrs(ips, port)})
	se.SetNetworkTypes([]webrtc.NetworkType{webrtc.NetworkTypeUDP4, webrtc.NetworkTypeUDP6})
	return se
}

func (s *SFU) newLink(opt LinkOptions, host bool) (*link, error) {
	s.engine(false) // the addresses this machine has now
	s.apiMu.Lock()
	api := s.linked
	s.apiMu.Unlock()
	pc, err := api.NewPeerConnection(webrtc.Configuration{ // no ICE servers, ever
		BundlePolicy: webrtc.BundlePolicyMaxBundle, RTCPMuxPolicy: webrtc.RTCPMuxPolicyRequire})
	if err != nil {
		return nil, err
	}
	l := &link{opt: opt, host: host, pc: pc, self: &participant{pc: pc}, done: make(chan struct{}), wake: make(chan struct{}, 1), unknown: map[string]time.Time{}, made: time.Now(),
		people: map[int]*participant{}, tracks: map[uint16]*upTrack{}, marks: map[*upTrack]uint16{}, nums: map[*participant]int{}}
	for i := range linkAudio + linkVideo {
		kind := webrtc.RTPCodecTypeAudio
		if i >= linkAudio {
			kind = webrtc.RTPCodecTypeVideo
		}
		d := newDownTrack(l.self, kind, i)
		if d.tx, err = pc.AddTransceiverFromTrack(d, webrtc.RTPTransceiverInit{Direction: webrtc.RTPTransceiverDirectionSendrecv}); err != nil {
			pc.Close()
			return nil, err
		}
		l.slots = append(l.slots, d)
		go func(s *webrtc.RTPSender) { // keyframe and bitrate requests, and what repairs loss
			defer safe.Recover("call link RTCP reader")
			d.readRTCP(s)
		}(d.tx.Sender())
	}
	pc.OnTrack(l.onTrack)
	pc.OnConnectionStateChange(func(st webrtc.PeerConnectionState) {
		defer safe.Recover("call link state")
		if st == webrtc.PeerConnectionStateFailed || st == webrtc.PeerConnectionStateClosed {
			l.close(ReasonFailed)
		}
	})
	return l, nil
}

// put places l in the call's room, replacing an older link to that server.
func (s *SFU) putLink(callID string, l *link) error {
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return ErrClosed
	}
	r := s.rooms[callID]
	if r != nil {
		r.mu.Lock()
		if r.stopped {
			r.mu.Unlock()
			r = nil
		}
	}
	if r == nil {
		if !l.host { // a link is there for the people here
			s.mu.Unlock()
			return ErrNoSession
		}
		r = newRoom(s, callID)
		s.rooms[callID] = r
		r.mu.Lock()
	}
	old := r.links[l.opt.Peer]
	r.links[l.opt.Peer] = l
	l.room, l.self.room = r, r
	r.mu.Unlock()
	s.mu.Unlock()
	if old != nil {
		old.close(ReasonReplaced)
	}
	return nil
}

func (l *link) local(d webrtc.SessionDescription) (string, error) {
	gathered := webrtc.GatheringCompletePromise(l.pc)
	if err := l.pc.SetLocalDescription(d); err != nil {
		return "", err
	}
	select {
	case <-gathered:
	case <-time.After(5 * time.Second):
		return "", errors.New("gathering timed out")
	}
	return linkCandidates(l.pc.LocalDescription().SDP, linkAddrs(l.opt.Public)), nil
}

// OfferLink starts a link from this server to the call's host, for the
// people here who are in the call. Give the host's answer to LinkAnswer.
func (s *SFU) OfferLink(callID string, opt LinkOptions) (string, error) {
	l, err := s.newLink(opt, false)
	if err != nil {
		return "", err
	}
	dc, err := l.pc.CreateDataChannel("hcp", nil)
	if err != nil {
		l.pc.Close()
		return "", err
	}
	if err := s.putLink(callID, l); err != nil {
		l.pc.Close()
		return "", err
	}
	l.useChannel(dc)
	offer, err := l.pc.CreateOffer(nil)
	if err == nil {
		offer.SDP, err = l.local(offer)
	}
	if err != nil {
		l.close(ReasonFailed)
		return "", err
	}
	return offer.SDP, nil
}

// LinkAnswer completes OfferLink with the host's answer.
func (s *SFU) LinkAnswer(callID, peer, answer string) error {
	l := s.link(callID, peer)
	if l == nil {
		return ErrNoSession
	}
	text, err := checkLinkSDP(answer, linkAddrs(l.opt.Public))
	if err == nil {
		err = l.pc.SetRemoteDescription(webrtc.SessionDescription{Type: webrtc.SDPTypeAnswer, SDP: text})
	}
	if err != nil {
		l.close(ReasonFailed)
	}
	return err
}

// AcceptLink answers another server's offer for a call hosted here. The
// caller has checked that the server has someone in the conversation.
func (s *SFU) AcceptLink(callID string, opt LinkOptions, offer string) (string, error) {
	text, err := checkLinkSDP(offer, linkAddrs(opt.Public))
	if err != nil {
		return "", err
	}
	l, err := s.newLink(opt, true)
	if err != nil {
		return "", err
	}
	l.pc.OnDataChannel(l.useChannel)
	if err := l.pc.SetRemoteDescription(webrtc.SessionDescription{Type: webrtc.SDPTypeOffer, SDP: text}); err != nil {
		l.pc.Close()
		return "", errors.Join(ErrLink, err)
	}
	if err := s.putLink(callID, l); err != nil {
		l.pc.Close()
		return "", err
	}
	ans, err := l.pc.CreateAnswer(nil)
	if err == nil {
		ans.SDP, err = l.local(ans)
	}
	if err != nil {
		l.close(ReasonFailed)
		return "", err
	}
	return ans.SDP, nil
}

func (s *SFU) link(callID, peer string) *link {
	r := s.room(callID)
	if r == nil {
		return nil
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.links[peer]
}

// LinkUp reports whether the call has a working link to that server.
func (s *SFU) LinkUp(callID, peer string) bool {
	l := s.link(callID, peer)
	if l == nil {
		return false
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.open && !l.closed
}

// WaitLink waits until the call's link to that server is gone, or ctx ends.
func (s *SFU) WaitLink(ctx context.Context, callID, peer string) {
	if l := s.link(callID, peer); l != nil {
		select {
		case <-l.done:
		case <-ctx.Done():
		}
	}
}

// CloseLink drops the call's link to a server, and its people.
func (s *SFU) CloseLink(callID, peer string) {
	if l := s.link(callID, peer); l != nil {
		l.close(ReasonRemoved)
	}
}

// Links lists the servers a call has links to.
func (s *SFU) Links(callID string) []string {
	r := s.room(callID)
	if r == nil {
		return nil
	}
	var out []string
	for _, l := range r.linkList() {
		out = append(out, l.opt.Peer)
	}
	return out
}

func (r *room) linkList() []*link {
	r.mu.Lock()
	defer r.mu.Unlock()
	if len(r.links) == 0 {
		return nil
	}
	out := make([]*link, 0, len(r.links))
	for _, l := range r.links {
		out = append(out, l)
	}
	return out
}

func (l *link) useChannel(dc *webrtc.DataChannel) {
	l.mu.Lock()
	if l.dc != nil || l.closed { // one per link
		l.mu.Unlock()
		return
	}
	l.dc = dc
	l.mu.Unlock()
	dc.OnMessage(func(m webrtc.DataChannelMessage) {
		l.got(m.Data)
	})
	go func() {
		defer l.close(ReasonFailed) // a link nobody listens to is no use
		defer safe.Recover("call link")
		l.listen()
	}()
	dc.OnOpen(func() {
		defer safe.Recover("call link")
		l.mu.Lock()
		l.open = true
		l.mu.Unlock()
		l.sync()
		l.tell()
	})
}

func (l *link) close(reason string) {
	l.mu.Lock()
	if l.closed {
		l.mu.Unlock()
		return
	}
	l.closed = true
	dc, open := l.dc, l.open
	close(l.done)
	people := l.people
	l.people, l.tracks = map[int]*participant{}, map[uint16]*upTrack{}
	l.mu.Unlock()
	for _, d := range l.slots {
		if u := d.source(); u != nil {
			d.setSource(nil)
			u.removeSub(d)
		}
	}
	go func() {
		if open { // so the other end needn't wait for a timeout
			_ = dc.SendText(`{"op":"bye"}`)
			time.Sleep(300 * time.Millisecond)
		}
		_ = l.pc.Close()
	}()
	r := l.room
	if r == nil {
		return
	}
	r.mu.Lock()
	if r.links[l.opt.Peer] == l {
		delete(r.links, l.opt.Peer)
	}
	r.mu.Unlock()
	for _, p := range people {
		p.close(reason)
	}
	r.dropIfEmpty()
}

func (l *link) secondTick(now time.Time) {
	l.mu.Lock()
	open := l.open
	l.mu.Unlock()
	if !open {
		if now.Sub(l.made) > linkSetup {
			l.close(ReasonFailed)
		}
	}
}

// ---- what goes out ----

// ours lists the room's people who aren't from this link.
func (l *link) ours() []*participant {
	return slices.DeleteFunc(l.room.list(), func(p *participant) bool { return p.link == l })
}

// sync puts our people's tracks in the slots. A call's host sends nothing
// until someone who may be in the call is connected to it at the other end,
// and so shown as in it here: a server can't listen unseen.
func (l *link) sync() {
	var want []*upTrack
	l.mu.Lock()
	if l.open && !l.closed && (!l.host || l.someoneThere()) {
		for _, p := range l.ours() {
			for _, u := range p.published() {
				if !u.stopped.Load() {
					want = append(want, u)
				}
			}
		}
	}
	type change struct {
		d        *downTrack
		old, new *upTrack
		mark     uint16
	}
	var changes []change
	have := map[*upTrack]bool{}
	var free []*downTrack
	for _, d := range l.slots {
		u := d.source()
		if u != nil && !slices.Contains(want, u) {
			changes = append(changes, change{d: d, old: u})
			delete(l.marks, u)
			d.setSource(nil)
			u = nil
		}
		if u == nil {
			free = append(free, d)
		} else {
			have[u] = true
		}
	}
	for _, u := range want {
		if have[u] {
			continue
		}
		i := slices.IndexFunc(free, func(d *downTrack) bool { return d.kind == u.kind })
		if i < 0 {
			log.Printf("sfu: the link to %s in %s is full", l.opt.Peer, l.room.id)
			continue
		}
		d := free[i]
		free = slices.Delete(free, i, i+1)
		for l.mark++; l.mark == 0 || l.markUsed(l.mark); l.mark++ {
		}
		l.marks[u] = l.mark
		d.setMarked(u, l.mark)
		changes = append(changes, change{d: d, new: u, mark: l.mark})
	}
	l.mu.Unlock()
	for _, c := range changes {
		if c.old != nil {
			c.old.removeSub(c.d)
		}
		if c.new != nil {
			c.new.addSub(c.d)
		}
	}
}

func (l *link) someoneThere() bool {
	for _, p := range l.people {
		if p.isConnected() {
			return true
		}
	}
	return false
}

func (l *link) markUsed(m uint16) bool {
	for _, x := range l.marks {
		if x == m {
			return true
		}
	}
	return false
}

// tell sends who is in the call here, if that changed.
func (l *link) tell() {
	l.mu.Lock() // before what it says is read, so an older state never follows a newer one
	defer l.mu.Unlock()
	if !l.open || l.closed {
		return
	}
	f := linkFrame{Op: "people", People: []linkPerson{}}
	nums := map[*participant]int{}
	for _, p := range l.ours() {
		if len(f.People) == maxLinkPeople {
			break
		}
		n := l.nums[p]
		if n == 0 {
			l.num++
			n = l.num
		}
		nums[p] = n
		e := p.rosterEntry()
		lp := linkPerson{ID: n, Addr: e.Addr, Connected: e.Connected, Audio: e.Audio, Video: e.Video, Screen: e.Screen}
		for _, u := range p.published() {
			lp.Tracks[u.source] = l.marks[u]
		}
		f.People = append(f.People, lp)
	}
	l.nums = nums
	b := string(frame(f))
	if b == l.told {
		return
	}
	if l.dc.BufferedAmount() > 1<<20 { // it isn't being read
		go l.close(ReasonFailed)
		return
	}
	if err := l.dc.SendText(b); err == nil {
		l.told = b
	}
}

// ---- what comes in ----

// Frames arrive as fast as the other end likes; they are applied one at a
// time, a few a second, and only the newest. Far more than any change of the
// call needs ends the link.
const (
	linkFrameGap    = 100 * time.Millisecond
	linkFrameWindow = 10 * time.Second
	linkFrameMax    = 1000
	linkAskAgain    = 2 * time.Second // about someone unknown
)

func (l *link) got(b []byte) {
	now := time.Now()
	l.inMu.Lock()
	if now.Sub(l.since) > linkFrameWindow {
		l.since, l.frames = now, 0
	}
	l.frames++
	flood := l.frames > linkFrameMax
	l.next = b
	l.inMu.Unlock()
	if flood {
		log.Printf("sfu: %s floods the link of %s", l.opt.Peer, l.room.id)
		l.close(ReasonFailed)
		return
	}
	select {
	case l.wake <- struct{}{}:
	default:
	}
}

func (l *link) listen() {
	again := time.NewTicker(linkAskAgain)
	defer again.Stop()
	for {
		select {
		case <-l.done:
			return
		case <-l.wake:
			l.inMu.Lock()
			b := l.next
			l.next = nil
			l.inMu.Unlock()
			if b != nil {
				l.heard(b)
				time.Sleep(linkFrameGap)
			}
		case <-again.C:
			if l.miss {
				l.heard(nil)
			}
		}
	}
}

// heard applies the other end's frame; nil applies the latest again.
func (l *link) heard(b []byte) {
	if b == nil {
		b = l.last
	}
	var f linkFrame
	if len(b) > 64<<10 || json.Unmarshal(b, &f) != nil {
		l.close(ReasonFailed)
		return
	}
	switch f.Op {
	case "bye":
		l.close(ReasonLeft)
		return
	case "people":
	default:
		return // a later version's
	}
	if len(f.People) > maxLinkPeople {
		f.People = f.People[:maxLinkPeople]
	}
	l.last, l.miss = b, false
	r := l.room
	seen := map[int]bool{}
	presence := false
	for _, e := range f.People {
		if seen[e.ID] {
			continue
		}
		seen[e.ID] = true
		l.mu.Lock()
		p, closed := l.people[e.ID], l.closed
		l.mu.Unlock()
		if closed {
			return
		}
		if p != nil && (p.gone() || p.who.Addr != e.Addr) { // taken out of the call here, or renumbered
			l.drop(e.ID, p, ReasonRemoved)
			p = nil
		}
		if p == nil {
			var who Who
			ok := false
			if asked := l.unknown[e.Addr]; time.Since(asked) >= linkAskAgain {
				who, ok = l.opt.Resolve(e.Addr)
				if len(l.unknown) > 4*maxLinkPeople {
					clear(l.unknown)
				}
				l.unknown[e.Addr] = time.Now()
			}
			if ok {
				delete(l.unknown, e.Addr)
			}
			if !ok {
				l.miss = true
				continue
			}
			if p = l.add(e, who); p == nil {
				l.miss = true
				continue
			}
		}
		var add, del []*upTrack
		l.mu.Lock() // l.mu before a participant's, always
		p.mu.Lock()
		if p.connected != e.Connected {
			p.connected, presence = e.Connected, true
		}
		p.publishing = [3]bool{e.Audio, e.Video, e.Screen}
		for i, mark := range e.Tracks {
			old := p.pub[i]
			if old != nil && l.tracks[mark] == old {
				continue
			}
			if old != nil {
				p.pub[i] = nil
				del = append(del, old)
				for m, u := range l.tracks {
					if u == old {
						delete(l.tracks, m)
					}
				}
			}
			if mark == 0 || l.tracks[mark] != nil || l.closed {
				continue
			}
			kind := webrtc.RTPCodecTypeVideo
			if i == 0 {
				kind = webrtc.RTPCodecTypeAudio
			}
			u := bareUpTrack(p, i, kind, l.pc)
			if i == 0 {
				u.levelExt = l.levelExt()
			}
			p.pub[i], p.stale[i], l.tracks[mark] = u, false, u
			add = append(add, u)
		}
		p.mu.Unlock()
		l.mu.Unlock()
		for _, u := range del {
			r.unpublish(u)
		}
		for _, u := range add {
			r.publish(u)
		}
	}
	l.mu.Lock()
	left := map[int]*participant{}
	for id, p := range l.people {
		if !seen[id] {
			left[id] = p
		}
	}
	l.mu.Unlock()
	for id, p := range left {
		l.drop(id, p, ReasonLeft)
	}
	l.sync()
	r.rosterChanged()
	if presence {
		r.presence()
	}
}

func (p *participant) gone() bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.closed
}

func (l *link) drop(id int, p *participant, reason string) {
	l.mu.Lock()
	delete(l.people, id)
	for m, u := range l.tracks {
		if u.owner == p {
			delete(l.tracks, m)
		}
	}
	l.mu.Unlock()
	p.close(reason)
	l.sync()
}

// add puts someone at the other end in the room, within the call's limits.
func (l *link) add(e linkPerson, who Who) *participant {
	r := l.room
	who.Peer, who.Notices = l.opt.Peer, false
	who.Device += "#" + strconv.Itoa(e.ID)
	p := &participant{room: r, who: who, sid: "link", link: l, publishing: [3]bool{e.Audio, e.Video, e.Screen}}
	s := r.sfu
	s.mu.Lock()
	total, theirs, from := 0, 0, 0
	for _, o := range s.rooms {
		for _, x := range o.list() {
			total++
			if x.who.User == who.User {
				theirs++
			}
			if x.who.Peer == who.Peer {
				from++
			}
		}
	}
	// One server's people never take all the room there is.
	full := total >= s.cfg.MaxSessions || theirs >= s.cfg.MaxPerUser || from >= max(1, s.cfg.MaxSessions/2)
	r.mu.Lock()
	if r.stopped || r.links[l.opt.Peer] != l || r.people[who.Device] != nil || len(r.people) >= s.cfg.MaxPerCall || full {
		r.mu.Unlock()
		s.mu.Unlock()
		return nil
	}
	r.people[who.Device] = p
	r.gateLocked()
	r.mu.Unlock()
	s.mu.Unlock()
	l.mu.Lock()
	closed := l.closed
	if !closed {
		l.people[e.ID] = p
	}
	l.mu.Unlock()
	if closed {
		p.close(ReasonFailed)
		return nil
	}
	r.added(p)
	return p
}

func (l *link) levelExt() uint8 {
	for _, d := range l.slots {
		for _, e := range d.tx.Receiver().GetParameters().HeaderExtensions {
			if e.URI == sdp.AudioLevelURI {
				return uint8(e.ID)
			}
		}
	}
	return 0
}

// onTrack reads one slot of the other end's, whatever it carries.
func (l *link) onTrack(remote *webrtc.TrackRemote, recv *webrtc.RTPReceiver) {
	defer safe.Recover("call link media")
	var ext uint8
	for _, e := range recv.GetParameters().HeaderExtensions {
		if e.URI == markURI {
			ext = uint8(e.ID)
		}
	}
	if ext == 0 {
		log.Printf("sfu: the link to %s doesn't mark its tracks", l.opt.Peer)
		l.close(ReasonFailed)
		return
	}
	for {
		pkt, _, err := remote.ReadRTP()
		if err != nil {
			return
		}
		b := pkt.GetExtension(ext)
		if len(b) != 2 {
			continue
		}
		l.mu.Lock()
		u := l.tracks[uint16(b[0])<<8|uint16(b[1])]
		l.mu.Unlock()
		if u == nil || u.kind != remote.Kind() || u.stopped.Load() {
			continue
		}
		u.ssrc.Store(uint32(remote.SSRC()))
		if u.wantKey.Swap(false) {
			u.keyframe()
		}
		u.packet(pkt)
	}
}

// onWanted: the other server asks for this much of a track, for its worst
// subscriber. It limits the publisher here as a subscriber's loss does.
func (d *downTrack) onWanted(r *rtcp.ReceiverEstimatedMaximumBitrate) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.src == nil || d.markExt == 0 || !slices.Contains(r.SSRCs, d.ssrc) {
		return
	}
	cfg := d.src.owner.room.sfu.cfg
	target := cfg.CameraTarget
	if d.src.source == 2 {
		target = cfg.ScreenTarget
	}
	d.farFactor = max(0.15, min(1, float64(r.Bitrate)/float64(target)))
}

// ---- descriptions ----

// checkLinkSDP checks and cleans what the other server sent.
func checkLinkSDP(text string, use func(netip.Addr) bool) (string, error) {
	var parsed sdp.SessionDescription
	if len(text) > maxLinkSDP || parsed.UnmarshalString(text) != nil || len(parsed.MediaDescriptions) > linkAudio+linkVideo+4 {
		return "", ErrLink
	}
	if strings.Contains(strings.ReplaceAll(text, "\r\n", ""), "\r") { // it ends a line for the parser, not for the filter
		return "", ErrLink
	}
	text = linkCandidates(text, use)
	// What counts is what the engine reads: nothing may be left that the
	// filter took for something else.
	parsed = sdp.SessionDescription{}
	if parsed.UnmarshalString(text) != nil {
		return "", ErrLink
	}
	all := slices.Clone(parsed.Attributes)
	for _, m := range parsed.MediaDescriptions {
		all = append(all, m.Attributes...)
	}
	n := 0
	for _, a := range all {
		if strings.EqualFold(strings.TrimSpace(a.Key), sdp.AttrKeyCandidate) {
			if n++; n > maxLinkCands || !linkCandidate(a.Value, use) {
				return "", ErrLink
			}
		}
	}
	return text, nil
}

func linkCandidate(c string, use func(netip.Addr) bool) bool {
	f := strings.Fields(c)
	if len(f) < 8 || !strings.EqualFold(f[2], "udp") {
		return false
	}
	ip, err := netip.ParseAddr(f[4])
	return err == nil && !ip.IsUnspecified() && !ip.IsMulticast() && use(ip)
}

// linkAddrs: which addresses a link may have, public ones only or any.
func linkAddrs(public bool) func(netip.Addr) bool {
	return func(ip netip.Addr) bool { return !public || PublicIP(ip) }
}

// linkCandidates keeps the candidates a link may use: UDP, to an IP
// address (never a name to look up), a public one when public, and not so
// many that this server could be made to knock all over the place.
func linkCandidates(text string, use func(netip.Addr) bool) string {
	var out strings.Builder
	n := 0
	for line := range strings.Lines(text) {
		if c, ok := strings.CutPrefix(strings.TrimSpace(line), "a=candidate:"); ok {
			if n >= maxLinkCands || !linkCandidate(c, use) {
				continue
			}
			n++
		}
		out.WriteString(line)
	}
	return out.String()
}
