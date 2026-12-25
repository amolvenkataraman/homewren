// SPDX-License-Identifier: AGPL-3.0-or-later

package sfu

import (
	"errors"
	"math/rand/v2"
	"net"
	"slices"
	"time"

	"github.com/pion/rtcp"
	"github.com/pion/rtp"
	"github.com/pion/webrtc/v4"
)

// repairer asks a sender again for pictures that got lost on the way here.
// Pion's own doesn't hear of packets that came back on a repair stream, and
// asks for them for as long as it remembers them.
type repairer struct {
	pc      *webrtc.PeerConnection
	remote  *webrtc.TrackRemote
	rtt     func() time.Duration
	ssrc    uint32 // ours, for the requests
	any     bool
	top     uint16
	missing map[uint16]*missingPacket
	loss    lossMeter
	quiet   time.Time
}

type missingPacket struct {
	since, asked time.Time
	n            int
}

const (
	repairPoll = 8 * time.Millisecond
	repairMost = 300
	repairAge  = 1200 * time.Millisecond
)

func newRepairer(pc *webrtc.PeerConnection, remote *webrtc.TrackRemote, down *downlink) *repairer {
	return &repairer{pc: pc, remote: remote, ssrc: rand.Uint32(), missing: map[uint16]*missingPacket{}, rtt: func() time.Duration {
		if t := time.Duration(down.rtt.Load()); t > 0 {
			return t
		}
		return 80 * time.Millisecond
	}}
}

// read returns the track's next packet. lost: something before it won't come
// any more, so the picture needs a keyframe.
func (r *repairer) read() (pkt *rtp.Packet, lost bool, err error) {
	if r.remote.Kind() != webrtc.RTPCodecTypeVideo {
		pkt, _, err = r.remote.ReadRTP()
		return pkt, false, err
	}
	for {
		// A repair comes on a stream of its own, which pion looks at only
		// between packets: while some are missing, don't wait long for one.
		if len(r.missing) > 0 {
			lost = r.ask(time.Now()) || lost
		}
		var until time.Time
		if len(r.missing) > 0 {
			until = time.Now().Add(repairPoll)
		}
		if !until.IsZero() || !r.quiet.IsZero() {
			_ = r.remote.SetReadDeadline(until)
			r.quiet = until
		}
		pkt, attr, err := r.remote.ReadRTP()
		var ne net.Error
		if errors.As(err, &ne) && ne.Timeout() {
			continue
		}
		if err != nil {
			return nil, lost, err
		}
		now := time.Now()
		again := attr.Get(webrtc.AttributeRtxSsrc) != nil
		if !again {
			r.loss.add(pkt.SequenceNumber)
		} else if !r.wants(pkt.SequenceNumber) {
			continue
		}
		lost = r.got(pkt.SequenceNumber, now) || lost
		return pkt, lost, nil
	}
}

// wants reports whether a packet that came on the repair stream is of use.
// Browsers also send what already arrived there again, to see what their link
// carries. Passed on, those are packets a listener's browser throws away and
// reports as lost.
func (r *repairer) wants(seq uint16) bool {
	return !r.any || r.missing[seq] != nil || int16(seq-r.top) > 0
}

func (r *repairer) got(seq uint16, now time.Time) (lost bool) {
	if !r.any {
		r.any, r.top = true, seq
		return false
	}
	d := int16(seq - r.top)
	if d <= 0 {
		delete(r.missing, seq)
		return false
	}
	if int(d)-1+len(r.missing) > repairMost {
		clear(r.missing)
		lost = true
	} else {
		for s := r.top + 1; s != seq; s++ {
			r.missing[s] = &missingPacket{since: now}
		}
	}
	r.top = seq
	return lost
}

// ask requests what is due: soon at first, then once the answer should have
// come. It gives up on what is too old to be of use.
func (r *repairer) ask(now time.Time) (lost bool) {
	var seqs []uint16
	again := r.rtt()*11/10 + 10*time.Millisecond
	for s, m := range r.missing {
		if now.Sub(m.since) > max(repairAge, 4*again) {
			delete(r.missing, s)
			lost = true
			continue
		}
		if m.n == 0 && now.Sub(m.since) < repairPoll/2 || m.n > 0 && now.Sub(m.asked) < again {
			continue
		}
		m.n, m.asked = m.n+1, now
		seqs = append(seqs, s)
	}
	if len(seqs) == 0 {
		return lost
	}
	slices.SortFunc(seqs, func(a, b uint16) int { return int(int16(a - b)) })
	nack := &rtcp.TransportLayerNack{SenderSSRC: r.ssrc, MediaSSRC: uint32(r.remote.SSRC()), Nacks: rtcp.NackPairsFromSequenceNumbers(seqs)}
	_ = r.pc.WriteRTCP([]rtcp.Packet{nack})
	if r.loss.tick() > lossyLink { // the request can get lost as well
		_ = r.pc.WriteRTCP([]rtcp.Packet{nack})
	}
	return lost
}
