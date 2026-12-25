// SPDX-License-Identifier: AGPL-3.0-or-later

package speech

import (
	"math"
	"sync"
)

// mat is rows of n floats, each row starting at a multiple of stride, which
// is n rounded up to 16 for dot4 (the rest of a row is zero).
type mat struct {
	d            []float32
	rows, n, str int
}

func newMat(rows, n int) mat {
	str := (n + 15) &^ 15
	return mat{make([]float32, rows*str), rows, n, str}
}

func (m mat) row(i int) []float32 { return m.d[i*m.str : i*m.str+m.n] }

func (m mat) t() mat {
	out := newMat(m.n, m.rows)
	for i := range m.rows {
		for j, x := range m.row(i) {
			out.d[j*out.str+i] = x
		}
	}
	return out
}

func dot4Go(a, b []float32, stride int, out *[4]float32) {
	n := len(a)
	b0, b1, b2, b3 := b[:n], b[stride:stride+n], b[2*stride:2*stride+n], b[3*stride:3*stride+n]
	var s0, s1, s2, s3 float32
	for k, x := range a {
		s0 += x * b0[k]
		s1 += x * b1[k]
		s2 += x * b2[k]
		s3 += x * b3[k]
	}
	*out = [4]float32{s0, s1, s2, s3}
}

// each runs f(from, to) over n things on at most threads goroutines.
func each(threads, n int, f func(from, to int)) {
	threads = max(1, min(threads, n))
	var wg sync.WaitGroup
	for t := 1; t < threads; t++ {
		wg.Go(func() { f(n*t/threads, n*(t+1)/threads) })
	}
	f(0, n/threads)
	wg.Wait()
}

// mulT sets out[i][j] = a[i] · b[j]: a times b transposed.
func mulT(threads int, out, a, b mat) {
	if a.str != b.str || out.rows != a.rows || out.n != b.rows {
		panic("speech: sizes")
	}
	each(threads, a.rows, func(from, to int) {
		// Blocks of both that stay in the processor's cache together.
		const ai, bj = 32, 48
		var r [4]float32
		for i0 := from; i0 < to; i0 += ai {
			for j0 := 0; j0 < b.rows; j0 += bj {
				for i := i0; i < min(i0+ai, to); i++ {
					row, o := a.d[i*a.str:(i+1)*a.str], out.row(i)
					j := j0
					for end := min(j0+bj, b.rows); j < end; j += 4 {
						if j+4 > b.rows {
							for ; j < b.rows; j++ {
								o[j] = dot(row, b.d[j*b.str:(j+1)*b.str])
							}
							break
						}
						dot4(row, b.d[j*b.str:(j+4)*b.str], b.str, &r)
						o[j], o[j+1], o[j+2], o[j+3] = r[0], r[1], r[2], r[3]
					}
				}
			}
		}
	})
}

func dot(a, b []float32) (s float32) {
	for i, x := range a {
		s += x * b[i]
	}
	return
}

// gelu by table: the exact one needs erf, which is slow.
var geluTable = sync.OnceValue(func() []float32 {
	t := make([]float32, 8*2*512+2)
	for i := range t {
		x := float64(i)/512 - 8
		t[i] = float32(x * (1 + math.Erf(x/math.Sqrt2)) / 2)
	}
	return t
})

func gelu(x []float32) {
	t := geluTable()
	for i, v := range x {
		switch {
		case v <= -8:
			x[i] = 0
		case v < 8:
			f := (v + 8) * 512
			k := int(f)
			x[i] = t[k] + (t[k+1]-t[k])*(f-float32(k))
		}
	}
}

// softmax of x, in place.
func softmax(x []float32) {
	hi := x[0]
	for _, v := range x {
		hi = max(hi, v)
	}
	var sum float32
	for i, v := range x {
		e := exp(v - hi)
		x[i] = e
		sum += e
	}
	sum = 1 / sum
	for i := range x {
		x[i] *= sum
	}
}

// exp for x <= 0, to about 1 part in 10 million.
func exp(x float32) float32 {
	if x < -87 {
		return 0
	}
	const ln2inv, hi, lo = 1.44269504088896341, 0.693359375, -2.12194440e-4
	n := float32(int32(x*ln2inv - 0.5)) // to the nearest: x isn't above 0
	x = x - n*hi - n*lo
	p := ((((1.9875691500e-4*x+1.3981999507e-3)*x+8.3334519073e-3)*x+4.1665795894e-2)*x+1.6666665459e-1)*x + 5.0000001201e-1
	return (p*x*x + x + 1) * math.Float32frombits(uint32(int32(n)+127)<<23)
}

func layerNorm(out, x, w, b []float32) {
	var mean, v float64
	for _, a := range x {
		mean += float64(a)
	}
	mean /= float64(len(x))
	for _, a := range x {
		d := float64(a) - mean
		v += d * d
	}
	s, m := float32(1/math.Sqrt(v/float64(len(x))+1e-5)), float32(mean)
	for i, a := range x {
		out[i] = (a-m)*s*w[i] + b[i]
	}
}
