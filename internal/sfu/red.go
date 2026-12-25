// SPDX-License-Identifier: AGPL-3.0-or-later

package sfu

// RED (RFC 2198): one packet of sound that also carries the packets before
// it, so that losing one or two costs nothing.

type redPart struct {
	pt   uint8
	back uint32 // how much older than the packet, in samples
	b    []byte
}

const (
	redMaxBack = 1<<14 - 1
	redMaxLen  = 1<<10 - 1
	redMost    = 4 // parts read from one packet
)

// redSplit takes a RED payload apart: the oldest first, the packet's own last.
func redSplit(b []byte) ([]redPart, bool) {
	var parts []redPart
	var lens []int
	for {
		if len(b) == 0 || len(parts) == redMost {
			return nil, false
		}
		if b[0]&0x80 == 0 {
			parts = append(parts, redPart{pt: b[0]})
			b = b[1:]
			break
		}
		if len(b) < 4 {
			return nil, false
		}
		parts = append(parts, redPart{pt: b[0] & 0x7f, back: uint32(b[1])<<6 | uint32(b[2])>>2})
		lens = append(lens, int(b[2]&3)<<8|int(b[3]))
		b = b[4:]
	}
	for i, n := range lens {
		if n > len(b) {
			return nil, false
		}
		parts[i].b, b = b[:n:n], b[n:]
	}
	parts[len(parts)-1].b = b
	return parts, true
}

// redJoin is the payload for parts, given as redSplit returns them.
func redJoin(parts []redPart) []byte {
	n := 1
	for _, p := range parts {
		n += 4 + len(p.b)
	}
	out := make([]byte, 0, n)
	last := len(parts) - 1
	for _, p := range parts[:last] {
		l := len(p.b)
		out = append(out, 0x80|p.pt, byte(p.back>>6), byte(p.back<<2)|byte(l>>8), byte(l))
	}
	out = append(out, parts[last].pt)
	for _, p := range parts {
		out = append(out, p.b...)
	}
	return out
}

// seqWindow remembers which of the last 64 packets were there.
type seqWindow struct {
	any  bool
	top  uint16
	bits uint64
	odd  uint16 // what would follow a packet far behind the others
}

// add reports whether seq is new. One older than the window isn't, but two in
// a row mean that the sender started its numbers again (RFC 3550 A.1).
func (w *seqWindow) add(seq uint16) bool {
	if !w.any {
		w.any, w.top, w.bits = true, seq, 1
		return true
	}
	if d := int16(seq - w.top); d > 0 {
		w.top = seq
		if d >= 64 {
			w.bits = 1
		} else {
			w.bits = w.bits<<d | 1
		}
		return true
	} else if d > -64 {
		bit := uint64(1) << -d
		fresh := w.bits&bit == 0
		w.bits |= bit
		return fresh
	}
	if seq == w.odd {
		w.top, w.bits = seq, 1
		return true
	}
	w.odd = seq + 1
	return false
}
