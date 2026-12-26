// SPDX-License-Identifier: AGPL-3.0-or-later

package sfu

import (
	"errors"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/pion/rtcp"
	"github.com/pion/rtp"
	"github.com/pion/sdp/v3"
	"github.com/pion/webrtc/v4"
)

// upTrack is a track a participant publishes: read once, forwarded to
// every subscriber's slot.
type upTrack struct {
	owner    *participant
	source   int // 0 mic, 1 camera, 2 screen
	kind     webrtc.RTPCodecType
	remote   *webrtc.TrackRemote // nil: it comes over a link from another server (link.go)
	pc       *webrtc.PeerConnection
	ssrc     atomic.Uint32 // what the publisher's RTCP names; 0 until a link's first packet
	wantKey  atomic.Bool   // a keyframe is wanted once ssrc is known
	levelExt uint8         // RFC 6464 extension id, 0 if not negotiated

	subsMu sync.Mutex
	subs   atomic.Pointer[[]*downTrack]

	level      levels
	last       atomic.Int64 // unix nanoseconds of the last packet
	lastKey    atomic.Int64 // when we last asked for a keyframe
	keyPending atomic.Bool  // a keyframe request waits for the window to end
	packetsIn  atomic.Uint64
	bytesIn    atomic.Uint64
	dropped    atomic.Uint64
	bucket     bucket
	stopped    atomic.Bool
	small      bool  // the small copy of the owner's camera (share.go)
	in         meter // what arrives, as it is on the wire
	heard      seqWindow
	lossIn     lossMeter

	askMu sync.Mutex // the rate asked of the publisher last
	ask   float64
	askAt time.Time
}

// listeners are the slots the track may go to. The small copy of a camera
// goes to the camera's: each of them takes one of the two.
func (u *upTrack) listeners() []*downTrack {
	if u.small {
		u.owner.mu.Lock()
		main := u.owner.pub[1]
		u.owner.mu.Unlock()
		if main == nil {
			return nil
		}
		u = main
	}
	return *u.subs.Load()
}

func newUpTrack(p *participant, source int, remote *webrtc.TrackRemote, recv *webrtc.RTPReceiver) *upTrack {
	u := bareUpTrack(p, source, remote.Kind(), p.pc)
	u.remote = remote
	u.ssrc.Store(uint32(remote.SSRC()))
	for _, e := range recv.GetParameters().HeaderExtensions {
		if e.URI == sdp.AudioLevelURI {
			u.levelExt = uint8(e.ID)
		}
	}
	return u
}

func bareUpTrack(p *participant, source int, kind webrtc.RTPCodecType, pc *webrtc.PeerConnection) *upTrack {
	caps := [3]int{p.room.sfu.cfg.AudioCap, p.room.sfu.cfg.CameraCap, p.room.sfu.cfg.ScreenCap}
	u := &upTrack{owner: p, source: source, kind: kind, pc: pc}
	u.bucket.init(caps[source])
	u.subs.Store(&[]*downTrack{})
	u.last.Store(time.Now().UnixNano())
	return u
}

func (u *upTrack) lastAt() time.Time { return time.Unix(0, u.last.Load()) }

func (u *upTrack) addSub(d *downTrack) {
	u.subsMu.Lock()
	cur := *u.subs.Load()
	next := append(append(make([]*downTrack, 0, len(cur)+1), cur...), d)
	u.subs.Store(&next)
	u.subsMu.Unlock()
}

func (u *upTrack) removeSub(d *downTrack) {
	u.subsMu.Lock()
	cur := *u.subs.Load()
	next := make([]*downTrack, 0, len(cur))
	for _, x := range cur {
		if x != d {
			next = append(next, x)
		}
	}
	u.subs.Store(&next)
	u.subsMu.Unlock()
}

func (u *upTrack) stop() { u.stopped.Store(true) }

// readLoop forwards every packet until the publisher's PeerConnection goes.
func (u *upTrack) readLoop() {
	defer func() {
		u.stop()
		if u.owner.clearPub(u) {
			u.owner.room.unpublish(u)
			u.owner.room.rosterChanged()
		}
	}()
	r := newRepairer(u.pc, u.remote, u.owner.down)
	for {
		pkt, lost, err := r.read()
		if err != nil {
			return
		}
		if u.stopped.Load() {
			return
		}
		if lost {
			u.keyframe()
		}
		u.packet(pkt)
	}
}

// packet forwards one packet of the track.
func (u *upTrack) packet(pkt *rtp.Packet) {
	n := len(pkt.Payload)
	u.packetsIn.Add(1)
	u.bytesIn.Add(uint64(n + 12))
	now := time.Now()
	if !u.bucket.take(now, n+12) {
		u.dropped.Add(1)
		return // over the hard cap: never fanned out
	}
	u.in.add(now, n+12+wireExtra)
	if n == 0 {
		// Padding only (bandwidth probing). Its bare header goes on: without
		// it subscribers would see a hole and ask for a packet we don't have.
		u.fan(pkt)
		return
	}
	u.last.Store(now.UnixNano())
	if u.kind == webrtc.RTPCodecTypeVideo {
		u.fan(pkt)
		return
	}
	u.lossIn.add(pkt.SequenceNumber)
	if u.levelExt != 0 {
		if b := pkt.GetExtension(u.levelExt); len(b) > 0 {
			u.level.add(now, b[0]&0x7f)
		}
	}
	if pkt.PayloadType == uint8(redCodec.PayloadType) && !u.owner.who.Bridged {
		parts, ok := redSplit(pkt.Payload)
		if !ok {
			return
		}
		for i, p := range parts[:len(parts)-1] { // what was lost on the way here comes first
			back := len(parts) - 1 - i
			if len(p.b) == 0 || p.pt != uint8(opusCodec.PayloadType) || parts[len(parts)-1].pt != p.pt {
				continue
			}
			u.sound(&rtp.Packet{Header: rtp.Header{Version: 2, PayloadType: p.pt,
				SequenceNumber: pkt.SequenceNumber - uint16(back), Timestamp: pkt.Timestamp - p.back}, Payload: p.b}, now)
		}
		own := parts[len(parts)-1]
		if len(own.b) == 0 {
			return
		}
		pkt.PayloadType, pkt.Payload = own.pt, own.b
	}
	u.sound(pkt, now)
}

// sound passes on one packet of plain sound, once.
func (u *upTrack) sound(pkt *rtp.Packet, now time.Time) {
	if !u.heard.add(pkt.SequenceNumber) {
		return
	}
	if !u.owner.mutedAudio() {
		u.owner.room.record(u, pkt.PayloadType, pkt.SequenceNumber, pkt.Timestamp, pkt.Payload, now)
	}
	u.fan(pkt)
}

func (u *upTrack) fan(pkt *rtp.Packet) {
	for _, d := range u.listeners() {
		d.write(u, pkt)
	}
}

// lossMeter counts what's missing from a stream, before anything is repaired.
type lossMeter struct {
	mu   sync.Mutex
	top  uint16
	any  bool
	want int
	got  int
	loss float64
}

func (m *lossMeter) add(seq uint16) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.got++
	if !m.any {
		m.any, m.top, m.want = true, seq, m.want+1
	} else if d := int16(seq - m.top); d > 0 {
		m.top = seq
		m.want += int(d)
	}
}

// tick is the share lost lately; it changes once enough packets came.
func (m *lossMeter) tick() float64 {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.want >= 40 {
		m.loss += (max(0, 1-float64(m.got)/float64(m.want)) - m.loss) * 0.6
		m.want, m.got = 0, 0
	}
	return m.loss
}

// keyframe asks the publisher for a keyframe (PLI), at most twice a
// second; a request inside that window is sent when it ends.
func (u *upTrack) keyframe() {
	if u.kind != webrtc.RTPCodecTypeVideo || u.stopped.Load() {
		return
	}
	ssrc := u.ssrc.Load()
	if ssrc == 0 {
		u.wantKey.Store(true)
		return
	}
	now := time.Now().UnixNano()
	last := u.lastKey.Load()
	if wait := last + int64(keyframeGap) - now; wait > 0 {
		if u.keyPending.CompareAndSwap(false, true) {
			time.AfterFunc(time.Duration(wait), func() {
				u.keyPending.Store(false)
				u.keyframe()
			})
		}
		return
	}
	if !u.lastKey.CompareAndSwap(last, now) {
		return
	}
	_ = u.pc.WriteRTCP([]rtcp.Packet{&rtcp.PictureLossIndication{MediaSSRC: ssrc}})
}

const keyframeGap = 500 * time.Millisecond

func (m *lossMeter) rate() float64 {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.loss
}

// bucket is a token bucket over bytes: rate bits/s, one second of burst.
type bucket struct {
	mu     sync.Mutex
	rate   float64 // bytes per second
	tokens float64
	at     time.Time
}

func (b *bucket) init(bitsPerSec int) {
	b.rate = float64(bitsPerSec) / 8
	b.tokens = b.rate
}

func (b *bucket) take(now time.Time, n int) bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	if !b.at.IsZero() {
		b.tokens = min(b.rate, b.tokens+now.Sub(b.at).Seconds()*b.rate)
	}
	b.at = now
	if b.tokens < float64(n) {
		return false
	}
	b.tokens -= float64(n)
	return true
}

// downTrack is one receive slot on a subscriber's PeerConnection: a
// sendonly transceiver whose source can change (someone leaves, someone else
// publishes) without renegotiating. Sequence numbers and timestamps are
// rewritten so the subscriber sees one continuous stream, and video waits
// for a keyframe after every switch.
type downTrack struct {
	p    *participant
	kind webrtc.RTPCodecType
	id   string
	tx   *webrtc.RTPTransceiver

	n int // its place among the subscriber's slots

	mu       sync.Mutex
	src      *upTrack // whose track it is
	from     *upTrack // what it carries: src, the small copy, or nothing
	next     *upTrack // what it carries from its next keyframe on
	bound    bool
	ssrc     uint32
	pt       uint8
	ws       webrtc.TrackLocalWriter
	started  bool // something was sent: later sources continue its numbering
	rebase   bool
	lastSeq  uint16
	lastTS   uint32
	lastAt   time.Time
	seqOff   uint16
	tsOff    uint32
	mark     uint16 // on a link: which track this is, in every packet (link.go)
	markExt  uint8
	levelExt uint8

	// Weak connections (share.go).
	lossFactor float64 // for clients that report only their losses
	lost       float64
	far        float64 // on a link: what the other server asks for, for its best subscriber; 0: nothing
	allow      float64 // what the listener's link has for it; -1: not known yet
	feed       feed
	turn       feed
	turnAt     time.Time
	upAt       time.Time
	upHold     time.Duration
	redPT      uint8
	red        int // how many earlier packets each one carries, or how often it is repeated
	redAt      time.Time
	before     [2]sentSound // the newest first

	packetsOut atomic.Uint64
	bytesOut   atomic.Uint64
}

type sentSound struct {
	seq uint16
	ts  uint32
	b   []byte
}

func newDownTrack(p *participant, kind webrtc.RTPCodecType, n int) *downTrack {
	return &downTrack{p: p, kind: kind, n: n, id: "slot" + strconv.Itoa(n), lossFactor: 1, allow: -1}
}

func (d *downTrack) source() *upTrack {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.src
}

func (d *downTrack) setSource(u *upTrack) { d.setMarked(u, 0) }

func (d *downTrack) setMarked(u *upTrack, mark uint16) {
	d.mu.Lock()
	d.src, d.mark = u, mark
	d.rebase = true
	d.from, d.next = u, nil
	if d.kind == webrtc.RTPCodecTypeVideo {
		d.from, d.next = nil, u
	}
	d.lossFactor, d.far, d.allow = 1, 0, -1
	d.feed, d.turnAt, d.upAt, d.upHold = feedMain, time.Time{}, time.Time{}, 0
	bound := d.bound
	d.mu.Unlock()
	if u != nil && bound { // unbound: Bind asks once the subscriber can receive
		u.keyframe()
	}
}

// write forwards one packet from u, if u is what this slot carries.
func (d *downTrack) write(u *upTrack, pkt *rtp.Packet) {
	now := time.Now()
	d.mu.Lock()
	defer d.mu.Unlock()
	if !d.bound {
		return
	}
	if d.next == u && u != nil && vp8Keyframe(pkt.Payload) {
		d.from, d.next, d.rebase = u, nil, true
	}
	if d.from != u {
		return
	}
	if d.rebase {
		d.rebase = false
		if d.started {
			gap, clock := uint32(960), 48.0 // 20 ms of 48 kHz audio
			if d.kind == webrtc.RTPCodecTypeVideo {
				gap, clock = 3000, 90 // a frame at 30 fps
			} else if pkt.PayloadType != uint8(opusCodec.PayloadType) && d.p.who.Bridged {
				gap, clock = 160, 8 // 20 ms at 8 kHz
			}
			// After a pause, as much time as passed: a picture stamped just
			// after the last one would look seconds late.
			gap = max(gap, uint32(float64(now.Sub(d.lastAt).Milliseconds())*clock))
			d.seqOff = d.lastSeq + 1 - pkt.SequenceNumber
			d.tsOff = d.lastTS + gap - pkt.Timestamp
		} else {
			d.seqOff, d.tsOff = 0, 0
		}
	}
	seq := pkt.SequenceNumber + d.seqOff
	ts := pkt.Timestamp + d.tsOff
	if !d.started || int16(seq-d.lastSeq) > 0 {
		d.lastSeq, d.lastTS = seq, ts
	}
	d.started, d.lastAt = true, now
	pt, payload := d.pt, pkt.Payload
	if d.p.who.Bridged && d.kind == webrtc.RTPCodecTypeAudio {
		pt = pkt.PayloadType // ours in every offer, so the same on both sides, whatever codec is in use
	} else if d.kind == webrtc.RTPCodecTypeAudio && d.redPT != 0 {
		if d.red > 0 {
			if b := d.withEarlier(seq, ts, payload); b != nil {
				pt, payload = d.redPT, b
			}
		}
		d.before[1], d.before[0] = d.before[0], sentSound{seq, ts, pkt.Payload}
	}
	h := rtp.Header{Version: 2, Marker: pkt.Marker, PayloadType: pt, SequenceNumber: seq, Timestamp: ts, SSRC: d.ssrc}
	if d.markExt != 0 {
		_ = h.SetExtension(d.markExt, []byte{byte(d.mark >> 8), byte(d.mark)})
		if d.levelExt != 0 && u.levelExt != 0 {
			if b := pkt.GetExtension(u.levelExt); len(b) > 0 {
				_ = h.SetExtension(d.levelExt, b[:1])
			}
		}
	}
	if _, err := d.ws.WriteRTP(&h, payload); err == nil {
		d.packetsOut.Add(1)
		d.bytesOut.Add(uint64(len(payload) + 12))
	}
}

// withEarlier is a payload that carries the packets just before it too, nil
// when there are none that fit.
func (d *downTrack) withEarlier(seq uint16, ts uint32, b []byte) []byte {
	parts := make([]redPart, 0, 3)
	for i, e := range d.before[:min(d.red, len(d.before))] {
		back := ts - e.ts
		if e.b == nil || e.seq != seq-uint16(i+1) || back == 0 || back > redMaxBack || len(e.b) > redMaxLen {
			break
		}
		parts = append(parts, redPart{pt: d.pt, back: back, b: e.b})
	}
	if len(parts) == 0 {
		return nil
	}
	slices.Reverse(parts)
	return redJoin(append(parts, redPart{pt: d.pt, b: b}))
}

// refresh starts the slot's pictures again from a keyframe: some of those on
// the way were dropped.
func (d *downTrack) refresh() {
	d.mu.Lock()
	u := d.from
	if u != nil && d.next == nil {
		d.from, d.next = nil, u
	}
	d.mu.Unlock()
	if u != nil {
		u.keyframe()
	}
}

// carries is what the slot sends, or will from its next keyframe on.
func (d *downTrack) carries() *upTrack {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.next != nil {
		return d.next
	}
	return d.from
}

// readRTCP handles what a subscriber says about this slot: keyframe
// requests go to the publisher; receiver reports set the loss factor.
func (d *downTrack) readRTCP(s *webrtc.RTPSender) {
	for {
		pkts, _, err := s.ReadRTCP()
		if err != nil {
			return
		}
		for _, pkt := range pkts {
			switch r := pkt.(type) {
			case *rtcp.PictureLossIndication, *rtcp.FullIntraRequest:
				if u := d.carries(); u != nil {
					u.keyframe()
				}
			case *rtcp.ReceiverEstimatedMaximumBitrate:
				d.onWanted(r)
			case *rtcp.ReceiverReport:
				for _, rep := range r.Reports {
					d.onLoss(rep.SSRC, float64(rep.FractionLost)/256)
				}
			}
		}
	}
}

func (d *downTrack) onLoss(ssrc uint32, lost float64) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if ssrc != d.ssrc {
		return
	}
	d.lost += (lost - d.lost) * 0.5
	switch {
	case lost > 0.10:
		d.lossFactor = max(0.15, d.lossFactor*0.85)
	case lost < 0.02:
		d.lossFactor = min(1, d.lossFactor*1.08)
	}
}

// webrtc.TrackLocal

func (d *downTrack) ID() string                { return d.id }
func (d *downTrack) RID() string               { return "" }
func (d *downTrack) StreamID() string          { return "hfcp" }
func (d *downTrack) Kind() webrtc.RTPCodecType { return d.kind }

func (d *downTrack) Bind(ctx webrtc.TrackLocalContext) (webrtc.RTPCodecParameters, error) {
	want := webrtc.MimeTypeOpus
	if d.kind == webrtc.RTPCodecTypeVideo {
		want = webrtc.MimeTypeVP8
	}
	for _, c := range ctx.CodecParameters() {
		if strings.EqualFold(c.MimeType, want) || d.p.who.Bridged && d.kind == webrtc.RTPCodecTypeAudio {
			d.mu.Lock()
			d.bound, d.ssrc, d.pt, d.ws = true, uint32(ctx.SSRC()), uint8(c.PayloadType), ctx.WriteStream()
			if d.kind == webrtc.RTPCodecTypeVideo && d.from != nil {
				d.from, d.next = nil, d.from
			}
			for _, r := range ctx.CodecParameters() {
				if strings.EqualFold(r.MimeType, redCodec.MimeType) && !d.p.who.Bridged && strings.EqualFold(c.MimeType, webrtc.MimeTypeOpus) {
					d.redPT = uint8(r.PayloadType)
				}
			}
			for _, e := range ctx.HeaderExtensions() {
				switch e.URI {
				case markURI:
					d.markExt = uint8(e.ID)
				case sdp.AudioLevelURI:
					d.levelExt = uint8(e.ID)
				}
			}
			src := d.src
			d.mu.Unlock()
			if src != nil {
				src.keyframe()
			}
			return c, nil
		}
	}
	return webrtc.RTPCodecParameters{}, errors.New("sfu: the client accepted neither Opus nor VP8")
}

func (d *downTrack) Unbind(webrtc.TrackLocalContext) error {
	d.mu.Lock()
	d.bound = false
	d.mu.Unlock()
	return nil
}

// vp8Keyframe: the packet starts a VP8 keyframe (RFC 7741 §4.2, §4.3).
func vp8Keyframe(b []byte) bool {
	if len(b) < 1 {
		return false
	}
	if b[0]&0x10 == 0 || b[0]&0x07 != 0 { // S bit, partition 0
		return false
	}
	i := 1
	if b[0]&0x80 != 0 { // X
		if len(b) < 2 {
			return false
		}
		x := b[1]
		i = 2
		if x&0x80 != 0 { // I: picture id, 7 or 15 bits
			if len(b) <= i {
				return false
			}
			if b[i]&0x80 != 0 {
				i += 2
			} else {
				i++
			}
		}
		if x&0x40 != 0 { // L
			i++
		}
		if x&0x30 != 0 { // T or K
			i++
		}
	}
	return len(b) > i && b[i]&0x01 == 0
}
