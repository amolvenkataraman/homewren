// SPDX-License-Identifier: AGPL-3.0-or-later

// Package callrectest reads recordings back in tests: a file being there
// says nothing about what is in it.
package callrectest

import (
	"math"
	"testing"

	"github.com/pion/opus"
)

const (
	Rate  = 48000
	frame = 960
)

// Decode reads an Ogg Opus file of 20 ms mono packets, as a player would.
func Decode(t testing.TB, b []byte) []int16 {
	t.Helper()
	d, err := opus.NewDecoderWithOutput(Rate, 1)
	if err != nil {
		t.Fatal(err)
	}
	var out []int16
	n := 0
	for len(b) > 0 {
		if len(b) < 27 || string(b[:5]) != "OggS\x00" {
			t.Fatalf("no page at the start of the rest (%d bytes)", len(b))
		}
		segs := int(b[26])
		lacing, body := b[27:27+segs], b[27+segs:]
		size, used := 0, 0
		for _, l := range lacing {
			size += int(l)
			if l == 255 {
				continue
			}
			if n++; n > 2 { // after the two header packets
				pcm := make([]int16, frame)
				if _, err := d.DecodeToInt16(body[used:used+size], pcm); err != nil {
					t.Fatal(err)
				}
				out = append(out, pcm...)
			}
			used, size = used+size, 0
		}
		b = body[used:]
	}
	return out
}

// Strength is how much of p is the tone f, 0 to 1 (Goertzel).
func Strength(p []int16, f float64) float64 {
	c := 2 * math.Cos(2*math.Pi*f/Rate)
	var a, b, total float64
	for _, s := range p {
		x := float64(s)
		a, b = x+c*a-b, a
		total += x * x
	}
	if total < float64(len(p))*50*50 { // silence
		return 0
	}
	return 2 * (a*a + b*b - c*a*b) / (total * float64(len(p)))
}
