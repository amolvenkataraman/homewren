// SPDX-License-Identifier: AGPL-3.0-or-later

package sfu

import (
	"sync"
	"testing"

	"github.com/pion/rtp"
	"github.com/pion/webrtc/v4"
)

// wire is the far end of a slot: it keeps what was sent to it.
type wire struct {
	mu   sync.Mutex
	pkts []rtp.Packet
}

func (w *wire) WriteRTP(h *rtp.Header, b []byte) (int, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.pkts = append(w.pkts, rtp.Packet{Header: h.Clone(), Payload: append([]byte(nil), b...)})
	return len(b), nil
}
func (w *wire) Write(b []byte) (int, error) { return len(b), nil }

func (w *wire) sent() []rtp.Packet {
	w.mu.Lock()
	defer w.mu.Unlock()
	return append([]rtp.Packet(nil), w.pkts...)
}

// slotOn is a track of someone's and one subscriber's slot carrying it.
func slotOn(source int) (*upTrack, *downTrack, *wire) {
	kind := webrtc.RTPCodecTypeVideo
	if source == 0 {
		kind = webrtc.RTPCodecTypeAudio
	}
	cfg := Config{}
	cfg.defaults()
	r := &room{sfu: &SFU{cfg: cfg}}
	u := bareUpTrack(&participant{room: r}, source, kind, nil)
	w := &wire{}
	d := newDownTrack(&participant{room: r}, kind, 0)
	d.bound, d.ws, d.ssrc, d.pt = true, w, 7, 111
	d.setSource(u)
	u.addSub(d)
	return u, d, w
}

var keyframeBytes, deltaBytes = []byte{0x10, 0x00, 1, 2}, []byte{0x10, 0x01, 1, 2}

// Browsers probe their link with packets of nothing but padding. The
// subscribers' sequence numbers must have no hole where one was: they would
// count it as lost and ask for it again and again.
func TestPaddingLeavesNoHole(t *testing.T) {
	u, _, w := slotOn(1)
	u.packet(&rtp.Packet{Header: rtp.Header{SequenceNumber: 9}}) // before the picture starts: nothing to pass on
	for i, b := range [][]byte{keyframeBytes, deltaBytes, nil, nil, deltaBytes, nil, deltaBytes} {
		u.packet(&rtp.Packet{Header: rtp.Header{SequenceNumber: uint16(10 + i), Timestamp: 3000, Padding: b == nil, PaddingSize: 200}, Payload: b})
	}
	got := w.sent()
	if len(got) == 0 || len(got[0].Payload) == 0 {
		t.Fatalf("starts with %+v, want the keyframe", got)
	}
	bytes := 0
	for i, p := range got {
		if want := got[0].SequenceNumber + uint16(i); p.SequenceNumber != want {
			t.Fatalf("packet %d has sequence number %d, want %d", i, p.SequenceNumber, want)
		}
		if len(p.Payload) == 0 {
			bytes += p.MarshalSize()
		}
	}
	if last := got[len(got)-1]; len(last.Payload) == 0 || len(got) != 7 {
		t.Fatalf("%d packets, the last %+v", len(got), last)
	}
	if bytes > 3*20 {
		t.Errorf("%d bytes of padding passed on; the header is enough", bytes)
	}
}
