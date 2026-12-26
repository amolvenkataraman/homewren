// SPDX-License-Identifier: AGPL-3.0-or-later

package sfu

import (
	"math/rand/v2"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/pion/interceptor"
	"github.com/pion/rtcp"
	"github.com/pion/rtp"
	"github.com/pion/sdp/v3"
	"github.com/pion/webrtc/v4"

	"homewren/internal/safe"
)

// downlink is the last step of everything one PeerConnection sends, closest
// to the wire. It numbers packets so the client can say when each arrived
// (estimate.go), lets sound go at once, and holds pictures back to what the
// link carries, so that a slow link delays the picture and never the sound.
//
// It works for clients that repair pictures on a stream of their own (RTX,
// as browsers do): a repair with a new number on the old stream would use
// an SRTP nonce twice. For others packets pass through untouched.
type downlink struct {
	interceptor.NoOp
	est *estimator

	mu      sync.Mutex
	seq     uint16
	streams map[uint32]*downStream
	repairs []held // resent pictures, before new ones
	queue   []held
	copies  []held  // of pictures just sent, on a link that loses many
	twice   bool    // make them
	tokens  float64 // bytes that may go now
	filled  time.Time
	running bool
	closed  bool
	pad     *downStream // an RTX stream to probe on
	audio   meter

	onLate   func() // pictures were dropped: they waited too long
	onReport func() // the client said what arrived
	rtt      atomic.Int64
}

type downStream struct {
	ext     uint8
	audio   bool
	rtx     uint32
	rtxPT   uint8
	rtxSeq  uint16
	out     interceptor.RTPWriter
	repeats int    // extra copies of each packet
	last    uint16 // the newest number given to a picture packet,
	cut     uint16 // and the last one that was dropped: no repairs up to here
	isCut   bool
}

type held struct {
	s  *downStream
	h  rtp.Header
	b  []byte
	at time.Time
}

const (
	paceTick  = 5 * time.Millisecond
	heldMax   = 1800 * time.Millisecond
	wireExtra = 28 + 16 + 8 // IP, UDP, SRTP tag, header extension
	lossyLink = 0.08        // from here pictures go twice, and their repairs
	copyAfter = 10 * time.Millisecond
	copyLate  = 150 * time.Millisecond
)

// Apart, so that one gap in the link doesn't take all copies.
var repeatAfter = []time.Duration{25 * time.Millisecond, 45 * time.Millisecond}

type downlinks struct{ made sync.Map } // by PeerConnection id, until taken

func (f *downlinks) NewInterceptor(id string) (interceptor.Interceptor, error) {
	d := &downlink{est: newEstimator(), streams: map[uint32]*downStream{}, seq: uint16(rand.Uint32())}
	f.made.Store(id, d)
	return d, nil
}

// engine makes PeerConnections and hands out their downlinks.
type engine struct {
	*webrtc.API
	down *downlinks
}

func (e *engine) connect() (*webrtc.PeerConnection, *downlink, error) {
	pc, err := e.NewPeerConnection(webrtc.Configuration{ // no ICE servers, ever (spec §6.9)
		BundlePolicy:  webrtc.BundlePolicyMaxBundle,
		RTCPMuxPolicy: webrtc.RTCPMuxPolicyRequire,
	})
	if err != nil {
		return nil, nil, err
	}
	d, _ := e.down.made.LoadAndDelete(pc.ID())
	return pc, d.(*downlink), nil
}

func (d *downlink) Close() error {
	d.mu.Lock()
	d.closed, d.queue, d.repairs, d.copies = true, nil, nil, nil
	d.mu.Unlock()
	return nil
}

func (d *downlink) BindRTCPReader(r interceptor.RTCPReader) interceptor.RTCPReader {
	return interceptor.RTCPReaderFunc(func(b []byte, a interceptor.Attributes) (int, interceptor.Attributes, error) {
		n, attr, err := r.Read(b, a)
		if err != nil {
			return n, attr, err
		}
		if attr == nil {
			attr = interceptor.Attributes{}
		}
		if pkts, err := attr.GetRTCPPackets(b[:n]); err == nil {
			now := time.Now()
			for _, p := range pkts {
				switch p := p.(type) {
				case *rtcp.TransportLayerCC:
					if d.est.feedback(p, now) && d.onReport != nil {
						d.onReport()
					}
				case *rtcp.ReceiverReport:
					d.trip(p.Reports, now)
				}
			}
		}
		return n, attr, nil
	})
}

// trip is the time to the client and back, from its reports (RFC 3550 §6.4.1).
func (d *downlink) trip(reports []rtcp.ReceptionReport, now time.Time) {
	for _, r := range reports {
		if r.LastSenderReport == 0 {
			continue
		}
		ntp := uint32((uint64(now.Unix())+2208988800)<<16 | uint64(now.Nanosecond())<<16/1e9)
		if t := ntp - r.LastSenderReport - r.Delay; t < 60<<16 {
			d.rtt.Store(int64(t) * int64(time.Second) >> 16)
		}
	}
}

func (d *downlink) BindLocalStream(info *interceptor.StreamInfo, w interceptor.RTPWriter) interceptor.RTPWriter {
	s := &downStream{out: w, audio: strings.HasPrefix(strings.ToLower(info.MimeType), "audio/"),
		rtx: info.SSRCRetransmission, rtxPT: info.PayloadTypeRetransmission, rtxSeq: uint16(rand.Uint32())}
	for _, e := range info.RTPHeaderExtensions {
		if e.URI == sdp.TransportCCURI {
			s.ext = uint8(e.ID)
		}
	}
	if s.rtxPT == 0 {
		s.rtx = 0
	}
	if !s.audio && s.rtx == 0 {
		s.ext = 0
	}
	d.mu.Lock()
	d.streams[info.SSRC] = s
	if !s.audio && s.ext != 0 && d.pad == nil {
		d.pad = s
	}
	d.mu.Unlock()
	return interceptor.RTPWriterFunc(func(h *rtp.Header, b []byte, _ interceptor.Attributes) (int, error) {
		return d.write(s, h, b)
	})
}

func (d *downlink) UnbindLocalStream(info *interceptor.StreamInfo) {
	d.mu.Lock()
	if d.pad == d.streams[info.SSRC] {
		d.pad = nil
	}
	delete(d.streams, info.SSRC)
	d.mu.Unlock()
}

// repeat sends every packet of an audio stream n more times.
func (d *downlink) repeat(ssrc uint32, n int) {
	d.mu.Lock()
	if s := d.streams[ssrc]; s != nil {
		s.repeats = min(n, len(repeatAfter))
	}
	d.mu.Unlock()
}

func (d *downlink) write(s *downStream, h *rtp.Header, b []byte) (int, error) {
	now := time.Now()
	d.mu.Lock()
	defer d.mu.Unlock()
	if s.audio {
		return d.sound(s, h, b, now)
	}
	if s.ext == 0 {
		return s.out.Write(h, b, nil)
	}
	if h.SSRC == s.rtx {
		if len(b) < 2 || s.isCut && int16(uint16(b[0])<<8|uint16(b[1])-s.cut) <= 0 {
			return len(b), nil
		}
		n := 1
		if d.est.state().loss > lossyLink {
			n = 2
		}
		for range n {
			d.repairs = append(d.repairs, held{s, h.Clone(), append([]byte(nil), b...), now}) // pion takes its buffer back
		}
	} else {
		s.last = h.SequenceNumber
		if s.isCut && s.last-s.cut > 1<<14 {
			s.isCut = false // long ago
		}
		d.queue = append(d.queue, held{s, h.Clone(), b, now}) // read into a buffer of its own; nobody changes it
	}
	d.drain(now)
	return len(b), nil
}

func (d *downlink) sound(s *downStream, h *rtp.Header, b []byte, now time.Time) (int, error) {
	n, err := d.send(s, h, b, now)
	d.audio.add(now, n*(1+s.repeats))
	if err != nil || s.repeats == 0 {
		return n, err
	}
	// The same packet to the bit, transport-wide number included: a client
	// that has it drops it (SRTP replay protection).
	h2, b2 := h.Clone(), append([]byte(nil), b...)
	for _, after := range repeatAfter[:s.repeats] {
		time.AfterFunc(after, func() {
			d.mu.Lock()
			defer d.mu.Unlock()
			if !d.closed {
				d.tokens -= float64(n)
				_, _ = s.out.Write(&h2, b2, nil)
			}
		})
	}
	return n, nil
}

// send numbers a packet and puts it on the wire; it returns its size there.
func (d *downlink) send(s *downStream, h *rtp.Header, b []byte, now time.Time) (int, error) {
	size := len(b) + 12 + wireExtra
	if s.ext != 0 {
		_ = h.SetExtension(s.ext, []byte{byte(d.seq >> 8), byte(d.seq)})
		d.est.sent(d.seq, size, s.repeats > 0, now)
		d.seq++
	}
	d.tokens -= float64(size)
	_, err := s.out.Write(h, b, nil)
	return size, err
}

// drain sends what may go now, and starts the pacer for the rest.
func (d *downlink) drain(now time.Time) {
	d.pump(now)
	if !d.running && d.backlog() {
		d.start()
	}
}

func (d *downlink) backlog() bool { return len(d.queue)+len(d.repairs)+len(d.copies) > 0 }

func (d *downlink) start() {
	d.running = true
	go func() {
		defer safe.Recover("call pacer")
		t := time.NewTicker(paceTick)
		defer t.Stop()
		for now := range t.C {
			d.mu.Lock()
			d.pump(now)
			if d.closed || !d.backlog() && d.est.probing(now) == 0 {
				d.running = false
				d.mu.Unlock()
				return
			}
			d.mu.Unlock()
		}
	}()
}

func (d *downlink) pump(now time.Time) {
	if d.closed {
		return
	}
	pace, known := d.est.pace(now)
	per := pace / 8 // bytes a second
	if d.filled.IsZero() {
		d.filled = now
	}
	if dt := now.Sub(d.filled).Seconds(); dt > 0 {
		d.tokens = min(d.tokens+per*dt, max(1500, per*0.01))
		d.tokens = max(d.tokens, -per*0.2)
		d.filled = now
	}
	for !known || d.tokens > 0 {
		var p held
		switch {
		case len(d.repairs) > 0:
			p = d.repairs[0]
			d.repairs[0] = held{}
			d.repairs = d.repairs[1:]
			p.h.SequenceNumber = p.s.rtxSeq
			p.s.rtxSeq++
		case len(d.queue) > 0:
			p = d.queue[0]
			d.queue[0] = held{}
			d.queue = d.queue[1:]
			if d.twice && known && len(p.b) > 0 {
				d.copies = append(d.copies, p.copied(now))
			}
		case len(d.copies) > 0:
			if now.Sub(d.copies[0].at) < copyAfter {
				return
			}
			p = d.copies[0]
			d.copies[0] = held{}
			d.copies = d.copies[1:]
			if now.Sub(p.at) > copyLate {
				continue
			}
			p.h.SequenceNumber = p.s.rtxSeq
			p.s.rtxSeq++
		default:
			if d.est.probing(now) == 0 || !d.padding(now) {
				return
			}
			continue
		}
		_, _ = d.send(p.s, &p.h, p.b, now)
	}
	if len(d.queue) > 0 && now.Sub(d.queue[0].at) > heldMax {
		for _, s := range d.streams {
			d.drop(s)
		}
		if d.onLate != nil {
			go d.onLate()
		}
	}
}

// drop throws away what waits of a stream, and won't repair it either.
func (d *downlink) drop(s *downStream) {
	if s.audio {
		return
	}
	of := func(p held) bool { return p.s == s }
	d.queue = slices.DeleteFunc(d.queue, of)
	d.repairs = slices.DeleteFunc(d.repairs, of)
	d.copies = slices.DeleteFunc(d.copies, of)
	s.cut, s.isCut = s.last, true
}

// paused drops what waits of a picture that is not sent any more.
func (d *downlink) paused(ssrc uint32) {
	d.mu.Lock()
	if s := d.streams[ssrc]; s != nil {
		d.drop(s)
	}
	d.mu.Unlock()
}

// copied is a picture packet as its repair (RFC 4588), sent before anyone
// asks: on a link that loses a tenth of them, asking takes too long.
func (p held) copied(now time.Time) held {
	h := rtp.Header{Version: 2, Marker: p.h.Marker, PayloadType: p.s.rtxPT, Timestamp: p.h.Timestamp, SSRC: p.s.rtx}
	b := make([]byte, 2, 2+len(p.b))
	b[0], b[1] = byte(p.h.SequenceNumber>>8), byte(p.h.SequenceNumber)
	return held{p.s, h, append(b, p.b...), now}
}

// double turns copies on or off.
func (d *downlink) double(on bool) {
	d.mu.Lock()
	d.twice = on
	d.mu.Unlock()
}

func (d *downlink) doubling() bool {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.twice
}

var paddingBytes = append(make([]byte, 254), 255) // the last byte counts them

// padding sends one packet of nothing, as browsers do, to see whether the
// link has room.
func (d *downlink) padding(now time.Time) bool {
	s := d.pad
	if s == nil {
		return false
	}
	h := rtp.Header{Version: 2, Padding: true, PayloadType: s.rtxPT, SequenceNumber: s.rtxSeq, SSRC: s.rtx}
	s.rtxSeq++
	_, err := d.send(s, &h, paddingBytes, now)
	return err == nil
}

// sees: everything it sends is numbered, so the estimate is of all of it.
func (d *downlink) sees() bool {
	d.mu.Lock()
	defer d.mu.Unlock()
	for _, s := range d.streams {
		if s.ext == 0 {
			return false
		}
	}
	return true
}

// probe starts one if the estimator wants it.
func (d *downlink) probe(want float64, now time.Time) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.pad == nil || d.closed {
		return
	}
	d.est.ask(want, now)
	if !d.running && d.est.probing(now) > 0 {
		d.start()
	}
}

// waiting is how long the oldest picture has been held back.
func (d *downlink) waiting(now time.Time) time.Duration {
	d.mu.Lock()
	defer d.mu.Unlock()
	if len(d.queue) == 0 {
		return 0
	}
	return now.Sub(d.queue[0].at)
}

// meter is a rate over the last second or so.
type meter struct {
	mu    sync.Mutex
	at    time.Time
	bytes float64
	bps   float64
}

const meterStep = 500 * time.Millisecond

func (m *meter) add(now time.Time, n int) {
	m.mu.Lock()
	m.roll(now)
	m.bytes += float64(n)
	m.mu.Unlock()
}

func (m *meter) roll(now time.Time) {
	if m.at.IsZero() {
		m.at = now
	}
	if dt := now.Sub(m.at); dt >= meterStep {
		r := m.bytes * 8 / dt.Seconds()
		if m.bps == 0 || dt > 3*meterStep {
			m.bps = r
		} else {
			m.bps += (r - m.bps) * 0.6
		}
		m.at, m.bytes = now, 0
	}
}

func (m *meter) rate(now time.Time) float64 {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.roll(now)
	return m.bps
}
