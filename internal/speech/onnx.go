// SPDX-License-Identifier: AGPL-3.0-or-later

package speech

import (
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"math"
)

// Whisper models are published as ONNX files. Only the numbers are read, in
// the order the graph uses them; the computing is in whisper.go. An ONNX file
// is a protocol buffer: ModelProto {graph = 7, metadata = 14}, GraphProto
// {node = 1, initializer = 5}, NodeProto {input = 1}, TensorProto {dims = 1,
// data_type = 2, name = 8, raw_data = 9}.

var errModel = errors.New("not a Whisper model as sherpa-onnx publishes them (use the files without int8 in their name)")

// span is a part of the file. The numbers are read when they are needed: the
// files are as large as the model is in memory.
type span struct {
	f      *buffered
	at, to int64
}

type tensor struct {
	dims []int
	raw  span
}

// buffered reads a file piece by piece.
type buffered struct {
	r   io.ReaderAt
	buf []byte
	at  int64
}

// some is up to 16 bytes at a place: a field's key and length.
func (b *buffered) some(at int64) []byte {
	if at < b.at || at+16 > b.at+int64(len(b.buf)) {
		b.buf, b.at = b.buf[:cap(b.buf)], at
		n, _ := b.r.ReadAt(b.buf, at) // what is missing is missed below
		b.buf = b.buf[:n]
	}
	off := int(at - b.at)
	return b.buf[off:min(off+16, len(b.buf))]
}

func (s span) bytes() ([]byte, error) {
	if s.f == nil { // a number, where bytes belong
		return nil, errModel
	}
	out := make([]byte, s.to-s.at)
	_, err := s.f.r.ReadAt(out, s.at)
	return out, err
}

func (s span) text() string {
	if s.to-s.at > 1<<20 {
		return ""
	}
	b, _ := s.bytes()
	return string(b)
}

// fields calls f for each field of a message: v for numbers, b for bytes.
func fields(s span, f func(num int, v uint64, b span) error) error {
	if s.f == nil {
		return errModel
	}
	number := func() (uint64, error) {
		v, n := binary.Uvarint(s.f.some(s.at))
		if n <= 0 || int64(n) > s.to-s.at {
			return 0, errModel
		}
		s.at += int64(n)
		return v, nil
	}
	for s.at < s.to {
		key, err := number()
		if err != nil {
			return err
		}
		var v uint64
		var b span
		var n uint64
		switch key & 7 {
		case 0:
			v, err = number()
		case 1:
			n = 8
		case 5:
			n = 4
		case 2:
			if n, err = number(); err == nil && n <= uint64(s.to-s.at) {
				b = span{s.f, s.at, s.at + int64(n)}
			}
		default:
			return errModel
		}
		if err != nil || n > uint64(s.to-s.at) {
			return errModel
		}
		s.at += int64(n)
		if err := f(int(key>>3), v, b); err != nil {
			return err
		}
	}
	return nil
}

// weights are a model's tensors in the order they are used.
type weights struct {
	list []tensor
	meta map[string]string
	err  error
}

func readONNX(file io.ReaderAt, size int64) (*weights, error) {
	w := &weights{meta: map[string]string{}}
	inits := map[string]tensor{}
	var used []string
	seen := map[string]bool{}
	err := fields(span{&buffered{r: file, buf: make([]byte, 0, 32<<10)}, 0, size}, func(num int, _ uint64, b span) error {
		switch num {
		case 14:
			var k, v string
			err := fields(b, func(num int, _ uint64, b span) error {
				if num == 1 {
					k = b.text()
				} else if num == 2 {
					v = b.text()
				}
				return nil
			})
			w.meta[k] = v
			return err
		case 7:
			return fields(b, func(num int, _ uint64, b span) error {
				switch num {
				case 1:
					return fields(b, func(num int, _ uint64, b span) error {
						if num == 1 {
							if name := b.text(); !seen[name] {
								seen[name] = true
								used = append(used, name)
							}
						}
						return nil
					})
				case 5:
					var t tensor
					var name string
					var kind uint64
					err := fields(b, func(num int, v uint64, b span) error {
						switch num {
						case 1:
							if b.f != nil || v > 1<<24 {
								return errModel
							}
							t.dims = append(t.dims, int(v))
						case 2:
							kind = v
						case 8:
							name = b.text()
						case 9:
							t.raw = b
						}
						return nil
					})
					if t.raw.to-t.raw.at > 64 { // the rest are constants, such as axes
						if kind != 1 { // float32
							return errModel
						}
						inits[name] = t
					}
					return err
				}
				return nil
			})
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	for _, name := range used {
		if t, ok := inits[name]; ok {
			w.list = append(w.list, t)
		}
	}
	return w, nil
}

func (w *weights) next(dims ...int) []byte {
	if w.err != nil {
		return nil
	}
	if len(w.list) == 0 {
		w.err = errModel
		return nil
	}
	t := w.list[0]
	w.list = w.list[1:]
	size := int64(4)
	for i, d := range dims {
		if i >= len(t.dims) || t.dims[i] != d {
			w.err = fmt.Errorf("%w: %v where %v belongs", errModel, t.dims, dims)
			return nil
		}
		size *= int64(d)
	}
	if len(t.dims) != len(dims) || t.raw.to-t.raw.at != size {
		w.err = errModel
		return nil
	}
	var raw []byte
	raw, w.err = t.raw.bytes()
	if w.err != nil {
		return nil
	}
	return raw
}

func at(raw []byte, i int) float32 {
	return math.Float32frombits(binary.LittleEndian.Uint32(raw[4*i:]))
}

func (w *weights) vec(n int) []float32 {
	out := make([]float32, n)
	if raw := w.next(n); raw != nil {
		for i := range out {
			out[i] = at(raw, i)
		}
	}
	return out
}

// rows reads a matrix as it is; cols turns it, so that mulT applies it to
// rows of x.
func (w *weights) rows(r, n int) mat {
	raw := w.next(r, n)
	if raw == nil {
		return mat{}
	}
	m := newMat(r, n)
	for i := range r {
		for j := range n {
			m.d[i*m.str+j] = at(raw, i*n+j)
		}
	}
	return m
}

func (w *weights) cols(in, out int) mat {
	raw := w.next(in, out)
	if raw == nil {
		return mat{}
	}
	m := newMat(out, in)
	const block = 32 // turned in squares: jumping through all of it is slow
	for i0 := 0; i0 < in; i0 += block {
		for j0 := 0; j0 < out; j0 += block {
			for i := i0; i < min(i0+block, in); i++ {
				for j := j0; j < min(j0+block, out); j++ {
					m.d[j*m.str+i] = at(raw, i*out+j)
				}
			}
		}
	}
	return m
}

type linear struct {
	w mat
	b []float32
}

func (w *weights) linear(in, out int, bias bool) (l linear) {
	l.w = w.cols(in, out)
	if bias {
		l.b = w.vec(out)
	}
	return
}

func (l linear) apply(threads int, x mat) mat {
	out := newMat(x.rows, l.w.rows)
	mulT(threads, out, x, l.w)
	if l.b != nil {
		for i := range out.rows {
			for j, r := 0, out.row(i); j < len(r); j++ {
				r[j] += l.b[j]
			}
		}
	}
	return out
}

type norm struct{ w, b []float32 }

func (w *weights) norm(n int) norm { return norm{w.vec(n), w.vec(n)} }

func (l norm) apply(x mat) mat {
	out := newMat(x.rows, x.n)
	for i := range x.rows {
		layerNorm(out.row(i), x.row(i), l.w, l.b)
	}
	return out
}
