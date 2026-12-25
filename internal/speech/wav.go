// SPDX-License-Identifier: AGPL-3.0-or-later

package speech

import (
	"encoding/binary"
	"errors"
	"io"
	"math"
)

// ErrSound: the file isn't sound this can read.
var ErrSound = errors.New("not a WAV file of 16-bit samples")

// ReadWAV reads a voicemail, which apps here record as WAV files of 16-bit
// samples (spec §6.9), as samples at Rate, at most most of them.
func ReadWAV(r io.Reader, most int) ([]float32, error) {
	var h [12]byte
	if _, err := io.ReadFull(r, h[:]); err != nil || string(h[:4]) != "RIFF" || string(h[8:]) != "WAVE" {
		return nil, ErrSound
	}
	var rate, channels int
	for {
		if _, err := io.ReadFull(r, h[:8]); err != nil {
			return nil, ErrSound
		}
		size := int64(binary.LittleEndian.Uint32(h[4:]))
		switch string(h[:4]) {
		case "fmt ":
			var f [16]byte
			if size < 16 || size > 1024 {
				return nil, ErrSound
			}
			if _, err := io.ReadFull(r, f[:]); err != nil {
				return nil, ErrSound
			}
			channels, rate = int(binary.LittleEndian.Uint16(f[2:])), int(binary.LittleEndian.Uint32(f[4:]))
			if kind := binary.LittleEndian.Uint16(f[:]); kind != 1 && kind != 0xfffe || binary.LittleEndian.Uint16(f[14:]) != 16 || channels < 1 || channels > 8 || rate < 4000 || rate > 192000 {
				return nil, ErrSound
			}
			size -= 16
		case "data":
			if rate == 0 {
				return nil, ErrSound
			}
			if size == 0 { // cut off before the recorder wrote it: all there is
				size = math.MaxInt64
			}
			b, err := io.ReadAll(io.LimitReader(r, min(size, int64(most)*int64(rate)/Rate*int64(2*channels))))
			if err != nil {
				return nil, err
			}
			mono := make([]float32, len(b)/(2*channels))
			for i := range mono {
				for c := range channels {
					mono[i] += float32(int16(binary.LittleEndian.Uint16(b[2*(i*channels+c):]))) / 32768 / float32(channels)
				}
			}
			return resample(mono, rate), nil
		}
		if _, err := io.CopyN(io.Discard, r, size+size&1); err != nil {
			return nil, ErrSound
		}
	}
}

// resample to Rate: by averages down, by lines between samples up. Speech
// recognition needs no better.
func resample(x []float32, rate int) []float32 {
	if rate == Rate || len(x) == 0 {
		return x
	}
	out := make([]float32, int(int64(len(x))*Rate/int64(rate)))
	step := float64(rate) / Rate
	for i := range out {
		at := float64(i) * step
		if step <= 1 {
			k := int(at)
			f := float32(at - float64(k))
			out[i] = x[k]
			if k+1 < len(x) {
				out[i] += (x[k+1] - x[k]) * f
			}
			continue
		}
		from, to := int(at), min(int(at+step)+1, len(x))
		for _, v := range x[from:to] {
			out[i] += v
		}
		out[i] /= float32(to - from)
	}
	return out
}
