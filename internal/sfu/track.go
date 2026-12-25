// SPDX-License-Identifier: AGPL-3.0-or-later

package sfu

import (
	"errors"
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
	for {
		pkt, _, err := u.remote.ReadRTP()
		if err != nil {
			return
		}
		if u.stopped.Load() {
			return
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
	if n == 0 {
		// Padding only (bandwidth probing). Its bare header goes on: without
		// it subscribers would see a hole and ask for a packet we don't have.
		for _, d := range *u.subs.Load() {
			d.write(u, pkt)
		}
		return
	}
	u.last.Store(now.UnixNano())
	if u.levelExt != 0 {
		if b := pkt.GetExtension(u.levelExt); len(b) > 0 {
			u.level.add(now, b[0]&0x7f)
		}
	}
	if u.source == 0 && !u.owner.mutedAudio() {
		u.owner.room.record(u, pkt.PayloadType, pkt.SequenceNumber, pkt.Timestamp, pkt.Payload, now)
	}
	for _, d := range *u.subs.Load() {
		d.write(u, pkt)
	}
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

// downFactor is the worst subscriber's loss-based factor for this track (0.15–1).
func (u *upTrack) downFactor() float64 {
	f := 1.0
	for _, d := range *u.subs.Load() {
		f = min(f, d.factor())
	}
	return f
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

	mu         sync.Mutex
	src        *upTrack
	bound      bool
	ssrc       uint32
	pt         uint8
	ws         webrtc.TrackLocalWriter
	started    bool // something was sent: later sources continue its numbering
	rebase     bool
	needKey    bool
	lastSeq    uint16
	lastTS     uint32
	seqOff     uint16
	tsOff      uint32
	lossFactor float64
	farFactor  float64 // on a link: what the other server asks for, for its worst subscriber
	mark       uint16  // on a link: which track this is, in every packet (link.go)
	markExt    uint8
	levelExt   uint8

	packetsOut atomic.Uint64
	bytesOut   atomic.Uint64
}

func newDownTrack(p *participant, kind webrtc.RTPCodecType, n int) *downTrack {
	return &downTrack{p: p, kind: kind, id: "slot" + strconv.Itoa(n), lossFactor: 1, farFactor: 1}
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
	d.needKey = d.kind == webrtc.RTPCodecTypeVideo
	d.lossFactor, d.farFactor = 1, 1
	bound := d.bound
	d.mu.Unlock()
	if u != nil && bound { // unbound: Bind asks once the subscriber can receive
		u.keyframe()
	}
}

func (d *downTrack) factor() float64 {
	d.mu.Lock()
	defer d.mu.Unlock()
	return min(d.lossFactor, d.farFactor)
}

// write forwards one packet from u, if u is still this slot's source.
func (d *downTrack) write(u *upTrack, pkt *rtp.Packet) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.src != u || !d.bound {
		return
	}
	if d.needKey {
		if !vp8Keyframe(pkt.Payload) {
			return
		}
		d.needKey = false
	}
	if d.rebase {
		d.rebase = false
		if d.started {
			gap := uint32(960) // 20 ms of 48 kHz audio
			if d.kind == webrtc.RTPCodecTypeVideo {
				gap = 3000 // a frame at 30 fps
			} else if pkt.PayloadType != uint8(opusCodec.PayloadType) && d.p.who.Bridged {
				gap = 160 // 20 ms at 8 kHz
			}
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
	d.started = true
	pt := d.pt
	if d.p.who.Bridged && d.kind == webrtc.RTPCodecTypeAudio {
		pt = pkt.PayloadType // ours in every offer, so the same on both sides, whatever codec is in use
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
	if _, err := d.ws.WriteRTP(&h, pkt.Payload); err == nil {
		d.packetsOut.Add(1)
		d.bytesOut.Add(uint64(len(pkt.Payload) + 12))
	}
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
				if u := d.source(); u != nil {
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
func (d *downTrack) StreamID() string          { return "hcp" }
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
			d.needKey = d.kind == webrtc.RTPCodecTypeVideo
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
