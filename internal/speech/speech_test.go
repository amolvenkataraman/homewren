// SPDX-License-Identifier: AGPL-3.0-or-later

package speech

import (
	"bytes"
	"encoding/base64"
	"encoding/binary"
	"fmt"
	"math"
	"math/rand/v2"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func TestMain(m *testing.M) {
	if len(os.Args) == 3 && os.Args[1] == "speech-worker" {
		if err := Work(os.Args[2], os.Stdin, os.Stdout); err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
		return
	}
	os.Exit(m.Run())
}

// An ONNX writer, enough for fakeModel.
func field(num int, b []byte) []byte {
	out := binary.AppendUvarint(nil, uint64(num<<3|2))
	return append(binary.AppendUvarint(out, uint64(len(b))), b...)
}
func number(num int, v int) []byte {
	return binary.AppendUvarint(binary.AppendUvarint(nil, uint64(num<<3)), uint64(v))
}

type fakeONNX struct {
	nodes, inits, meta []byte
	n                  int
	rnd                *rand.Rand
}

func (f *fakeONNX) add(dims ...int) {
	f.n++
	name, size := fmt.Sprintf("w%d", f.n), 1
	var t []byte
	for _, d := range dims {
		t = append(t, number(1, d)...)
		size *= d
	}
	raw := make([]byte, 0, 4*size)
	for range size {
		raw = binary.LittleEndian.AppendUint32(raw, math.Float32bits(f.rnd.Float32()/8-1./16))
	}
	t = slices.Concat(t, number(2, 1), field(8, []byte(name)), field(9, raw))
	f.inits = append(f.inits, field(5, t)...)
	f.nodes = append(f.nodes, field(1, slices.Concat(field(1, []byte("x")), field(1, []byte(name)), field(4, []byte("MatMul"))))...)
}

func (f *fakeONNX) file() []byte {
	return slices.Concat(field(7, slices.Concat(f.nodes, f.inits)), f.meta)
}

// fakeModel is a Whisper of the smallest size, which knows nothing.
func fakeModel(t testing.TB) string {
	dir := t.TempDir()
	const n, vocab = 64, 200
	e := &fakeONNX{rnd: rand.New(rand.NewPCG(1, 2))}
	for _, kv := range [][2]string{{"n_mels", "80"}, {"n_audio_state", "64"}, {"n_audio_ctx", "1500"}, {"n_text_ctx", "32"}, {"n_vocab", "200"}, {"n_audio_layer", "1"},
		{"n_text_layer", "1"}, {"n_text_state", "64"}, {"sot", "101"}, {"eot", "100"}, {"transcribe", "104"}, {"translate", "105"}, {"no_timestamps", "109"}, {"no_speech", "108"},
		{"sot_prev", "106"}, {"sot_lm", "107"}, {"non_speech_tokens", "1,2"}, {"is_multilingual", "1"}, {"all_language_tokens", "102,103"}, {"all_language_codes", "en,de"}} {
		e.meta = append(e.meta, field(14, slices.Concat(field(1, []byte(kv[0])), field(2, []byte(kv[1]))))...)
	}
	lin := func(f *fakeONNX, in, out int, bias bool) {
		if f.add(in, out); bias {
			f.add(out)
		}
	}
	block := func(f *fakeONNX, cross bool) {
		norm := func() { f.add(n); f.add(n) }
		norm()
		lin(f, n, n, true)
		lin(f, n, n, false)
		lin(f, n, n, true)
		lin(f, n, n, true)
		if cross {
			norm()
			lin(f, n, n, true)
			lin(f, n, n, true)
		}
		norm()
		lin(f, n, 4*n, true)
		lin(f, 4*n, n, true)
	}
	e.add(n, 80, 3)
	e.add(n)
	e.add(n, n, 3)
	e.add(n)
	e.add(1500, n)
	block(e, false)
	e.add(n)
	e.add(n)
	lin(e, n, n, false)
	lin(e, n, n, true)
	d := &fakeONNX{rnd: e.rnd}
	d.add(vocab, n)
	d.add(32, n)
	block(d, true)
	d.add(n)
	d.add(n)
	var tokens strings.Builder
	for i := range 100 {
		fmt.Fprintf(&tokens, "%s %d\n", base64.StdEncoding.EncodeToString(fmt.Appendf(nil, " w%d", i)), i)
	}
	for name, b := range map[string][]byte{"encoder.onnx": e.file(), "decoder.onnx": d.file(), "tokens.txt": []byte(tokens.String())} {
		if err := os.WriteFile(filepath.Join(dir, "x-"+name), b, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	return dir
}

// The worker process: ready, several jobs, and its end.
func TestWorker(t *testing.T) {
	dir := fakeModel(t)
	w, err := Start(t.Context(), os.Args[0], dir)
	if err != nil {
		t.Fatal(err)
	}
	tone := make([]float32, 2*Rate)
	for i := range tone {
		tone[i] = float32(math.Sin(float64(i) / 9))
	}
	var first Text
	for i := range 2 {
		got, err := w.Transcribe(tone)
		if err != nil {
			t.Fatal(err)
		}
		if i == 0 {
			first = got
		} else if got != first {
			t.Errorf("not the same twice: %+v %+v", first, got)
		}
	}
	if got, err := w.Transcribe(nil); err != nil || got.Text != "" {
		t.Errorf("nothing at all: %+v %v", got, err)
	}
	w.Stop()

	os.WriteFile(filepath.Join(dir, "x-decoder.onnx"), []byte("not a model"), 0o600)
	if _, err := Start(t.Context(), os.Args[0], dir); err == nil || !strings.Contains(err.Error(), "not a Whisper model") {
		t.Errorf("a bad model: %v", err)
	}
}

// A damaged model is refused, whatever is wrong with it.
func FuzzONNX(f *testing.F) {
	dir := fakeModel(f)
	enc, _ := os.ReadFile(filepath.Join(dir, "x-encoder.onnx"))
	f.Add(enc[:4000])
	f.Add(enc[len(enc)-3000:])
	f.Add([]byte{7<<3 | 2, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0x7f})
	f.Fuzz(func(t *testing.T, b []byte) {
		w, err := readONNX(bytes.NewReader(b), int64(len(b)))
		if err == nil {
			w.linear(8, 8, true)
			w.conv(2, 2)
		}
	})
}

func TestDot4(t *testing.T) {
	r := rand.New(rand.NewPCG(3, 4))
	for _, n := range []int{16, 64, 400} {
		a, b := make([]float32, n), make([]float32, 4*n)
		for i := range a {
			a[i] = r.Float32() - .5
		}
		for i := range b {
			b[i] = r.Float32() - .5
		}
		var x, y [4]float32
		dot4(a, b, n, &x)
		dot4Go(a, b, n, &y)
		for i := range x {
			if math.Abs(float64(x[i]-y[i])) > 1e-4 {
				t.Errorf("n=%d (assembly %v): %v and %v", n, fast, x, y)
			}
		}
	}
}

func TestExpAndGelu(t *testing.T) {
	for x := float32(0); x > -86; x -= 0.37 {
		if e := math.Exp(float64(x)); math.Abs(float64(exp(x))-e) > 1e-6*e {
			t.Errorf("exp(%v) = %v, not %v", x, exp(x), e)
		}
	}
	for x := -9.; x < 9; x += 0.123 {
		v := []float32{float32(x)}
		gelu(v)
		if want := x * (1 + math.Erf(x/math.Sqrt2)) / 2; math.Abs(float64(v[0])-want) > 1e-4 {
			t.Errorf("gelu(%v) = %v, not %v", x, v[0], want)
		}
	}
}

func TestSplitAndRepeats(t *testing.T) {
	pcm := make([]float32, 70*Rate)
	for i := range pcm {
		if i < 25*Rate || i > 26*Rate {
			pcm[i] = 0.5
		}
	}
	parts := split(pcm)
	n := 0
	for _, p := range parts {
		if len(p) > chunk {
			t.Errorf("a part of %d", len(p))
		}
		n += len(p)
	}
	if n != len(pcm) || len(parts) != 3 || len(parts[0]) < 25*Rate || len(parts[0]) > 26*Rate {
		t.Errorf("%d parts, %d samples, first %d", len(parts), n, len(parts[0]))
	}
	if k := repeats([]int{1, 2, 3, 2, 3, 2, 3, 2, 3}); k != 6 {
		t.Errorf("repeats: %d", k)
	}
	if k := repeats([]int{1, 2, 2, 2, 3}); k != 0 {
		t.Errorf("no repeats: %d", k)
	}
}

func wav(rate, channels int, size uint32, data []int16) []byte {
	b := []byte("RIFF\x00\x00\x00\x00WAVELIST\x03\x00\x00\x00abc\x00fmt \x10\x00\x00\x00\x01\x00")
	b = binary.LittleEndian.AppendUint16(b, uint16(channels))
	b = binary.LittleEndian.AppendUint32(b, uint32(rate))
	b = append(b, 0, 0, 0, 0, 0, 0, 16, 0)
	b = binary.LittleEndian.AppendUint32(append(b, "data"...), size)
	for _, v := range data {
		b = binary.LittleEndian.AppendUint16(b, uint16(v))
	}
	return b
}

func TestReadWAV(t *testing.T) {
	x := make([]int16, 48000)
	for i := range x {
		x[i] = 16384
	}
	for _, c := range []struct{ rate, channels, want int }{{16000, 1, 48000}, {48000, 1, 16000}, {48000, 2, 8000}, {8000, 1, 96000}} {
		for _, size := range []uint32{96000, 0, 0xffffffff} { // the last two: cut off while recording
			got, err := ReadWAV(bytes.NewReader(wav(c.rate, c.channels, size, x)), Longest)
			if err != nil || len(got) != c.want || got[0] != .5 || got[len(got)-1] != .5 {
				t.Errorf("%+v size %d: %d samples, %v", c, size, len(got), err)
			}
		}
	}
	if got, _ := ReadWAV(bytes.NewReader(wav(16000, 1, 96000, x)), 100); len(got) != 100 {
		t.Errorf("at most 100: %d", len(got))
	}
	for _, bad := range []string{"", "OggS", "RIFF\x00\x00\x00\x00WAVE", string(wav(0, 1, 9, nil)), string(wav(16000, 0, 9, nil))} {
		if _, err := ReadWAV(strings.NewReader(bad), 100); err == nil {
			t.Errorf("read %q", bad)
		}
	}
}

func FuzzReadWAV(f *testing.F) {
	f.Add(wav(16000, 1, 6, []int16{1, 2, 3}))
	f.Fuzz(func(t *testing.T, b []byte) {
		if x, err := ReadWAV(bytes.NewReader(b), 1000); err == nil && len(x) > 1000 {
			t.Fatal(len(x))
		}
	})
}

// With a real model and a recording of someone, for whoever has them:
// HOMEWREN_TEST_SPEECH_MODEL (a folder), HOMEWREN_TEST_SPEECH_WAV, HOMEWREN_TEST_SPEECH_SAYS
// (a word in it).
func TestRealModel(t *testing.T) {
	dir := os.Getenv("HOMEWREN_TEST_SPEECH_MODEL")
	if dir == "" {
		t.Skip("HOMEWREN_TEST_SPEECH_MODEL not set")
	}
	m, err := Load(dir)
	if err != nil {
		t.Fatal(err)
	}
	f, err := os.Open(os.Getenv("HOMEWREN_TEST_SPEECH_WAV"))
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	pcm, err := ReadWAV(f, Longest)
	if err != nil {
		t.Fatal(err)
	}
	if got := m.Transcribe(pcm); !strings.Contains(got.Text, os.Getenv("HOMEWREN_TEST_SPEECH_SAYS")) {
		t.Errorf("%+v", got)
	}
	if got := m.Transcribe(make([]float32, 3*Rate)); got.Text != "" {
		t.Errorf("in silence: %+v", got)
	}
}
