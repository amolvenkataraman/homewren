// SPDX-License-Identifier: AGPL-3.0-or-later

package speech

import (
	"math"
	"sync"
)

const (
	// Rate of the samples Whisper takes, per second.
	Rate = 16000

	window  = 400          // samples of one spectrum
	hop     = 160          // and from one to the next: 100 a second
	chunk   = 30 * Rate    // what the model looks at at once
	nFrames = chunk / hop  // 3000
	nBins   = window/2 + 1 // of a spectrum
)

// dft has the cosines, then the sines, of every bin, times a Hann window.
var dft = sync.OnceValue(func() mat {
	m := newMat(2*nBins, window)
	for k := range nBins {
		for i := range window {
			w := 0.5 - 0.5*math.Cos(2*math.Pi*float64(i)/window)
			s, c := math.Sincos(2 * math.Pi * float64(k*i%window) / window)
			m.row(k)[i], m.row(nBins + k)[i] = float32(w*c), float32(w*s)
		}
	}
	return m
})

// melBank is the triangles over the bins, as librosa has them (Slaney's scale
// and areas), which Whisper was trained with.
func melBank(n int) mat {
	mel := func(hz float64) float64 {
		if hz < 1000 {
			return hz * 3 / 200
		}
		return 15 + math.Log(hz/1000)*27/math.Log(6.4)
	}
	hz := func(m float64) float64 {
		if m < 15 {
			return m * 200 / 3
		}
		return 1000 * math.Exp((m-15)*math.Log(6.4)/27)
	}
	top := mel(Rate / 2)
	m := newMat(n, nBins)
	for i := range n {
		lo, mid, hi := hz(top*float64(i)/float64(n+1)), hz(top*float64(i+1)/float64(n+1)), hz(top*float64(i+2)/float64(n+1))
		for k := range nBins {
			f := float64(k) * Rate / window
			m.row(i)[k] = float32(max(0, min((f-lo)/(mid-lo), (hi-f)/(hi-mid))) * 2 / (hi - lo))
		}
	}
	return m
}

// logMel is what the model hears of up to 30 seconds, one row per hundredth
// of a second, padded with silence.
func logMel(threads int, pcm []float32, bank mat) mat {
	x := make([]float32, window/2+chunk+window/2)
	copy(x[window/2:], pcm)
	for i := range window / 2 { // mirrored before the start
		x[window/2-1-i] = x[window/2+1+i]
	}
	frames := newMat(nFrames, window)
	for i := range nFrames {
		copy(frames.row(i), x[i*hop:])
	}
	spec := newMat(nFrames, 2*nBins)
	mulT(threads, spec, frames, dft())
	power := newMat(nFrames, nBins)
	for i := range nFrames {
		s, p := spec.row(i), power.row(i)
		for k := range p {
			p[k] = s[k]*s[k] + s[nBins+k]*s[nBins+k]
		}
	}
	out := newMat(nFrames, bank.rows)
	mulT(threads, out, power, bank)
	hi := float32(-10)
	for i := range nFrames {
		for k, v := range out.row(i) {
			v = float32(math.Log10(math.Max(float64(v), 1e-10)))
			out.row(i)[k] = v
			hi = max(hi, v)
		}
	}
	for i := range nFrames {
		for k, v := range out.row(i) {
			out.row(i)[k] = (max(v, hi-8) + 4) / 4
		}
	}
	return out
}
