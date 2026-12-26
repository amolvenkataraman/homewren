// SPDX-License-Identifier: AGPL-3.0-or-later

// Package speech turns speech into text on this computer, with a Whisper
// model the operator puts there (docs/03, HOMEWREN_SPEECH_MODEL). It is plain Go:
// no cgo, no other program, nothing leaves the server.
package speech

import (
	"bufio"
	"bytes"
	"encoding/base64"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"unicode/utf8"
)

const headDim = 64 // of every Whisper model

type encBlock struct {
	attnLn, mlpLn          norm
	q, k, v, out, up, down linear
}

type decBlock struct {
	attnLn, crossLn, mlpLn norm
	q, k, v, out           linear
	cq, cout               linear
	up, down               linear
}

// Model is a loaded model. It is not for use by several goroutines at once.
type Model struct {
	Threads int

	mels, state, audioCtx, textCtx, vocab int

	bank         mat
	conv1, conv2 linear // over 3 frames at once
	audioPos     mat
	enc          []encBlock
	audioLn      norm
	crossK       []linear // per decoder block, of what was heard
	crossV       []linear

	embed   mat
	textPos mat
	dec     []decBlock
	textLn  norm

	tokens     [][]byte
	langs      map[int]string
	suppressed map[int]bool

	start, eot, transcribe, noTime, noSpeech int
}

func (w *weights) num(key string) int {
	n, err := strconv.Atoi(w.meta[key])
	if err != nil && w.err == nil {
		w.err = errModel
	}
	return n
}

func (w *weights) nums(key string) (out []int) {
	for s := range strings.SplitSeq(w.meta[key], ",") {
		n, err := strconv.Atoi(s)
		if err != nil {
			w.err = errModel
			return nil
		}
		out = append(out, n)
	}
	return
}

// conv is a convolution over 3 frames, as a matrix over those frames' values.
func (w *weights) conv(in, out int) linear {
	raw := w.next(out, in, 3)
	m := newMat(out, 3*in)
	for o := range out {
		for i := range in {
			for t := range 3 {
				if raw != nil {
					m.row(o)[t*in+i] = at(raw, (o*in+i)*3+t)
				}
			}
		}
	}
	return linear{m, w.vec(out)}
}

// Load reads a model: a folder with <name>-encoder.onnx, <name>-decoder.onnx
// and <name>-tokens.txt.
func Load(dir string) (*Model, error) {
	find := func(end string) (*os.File, int64, error) {
		files, _ := filepath.Glob(filepath.Join(dir, "*"+end))
		if len(files) != 1 {
			return nil, 0, fmt.Errorf("%s: %d files called …%s, there must be one", dir, len(files), end)
		}
		f, err := os.Open(files[0])
		if err != nil {
			return nil, 0, err
		}
		st, err := f.Stat()
		if err != nil {
			f.Close()
			return nil, 0, err
		}
		return f, st.Size(), nil
	}
	m := &Model{Threads: 1, langs: map[int]string{}, suppressed: map[int]bool{}}

	enc, size, err := find("-encoder.onnx")
	if err != nil {
		return nil, err
	}
	defer enc.Close()
	w, err := readONNX(enc, size)
	if err != nil {
		return nil, err
	}
	m.mels, m.state, m.audioCtx, m.textCtx, m.vocab = w.num("n_mels"), w.num("n_audio_state"), w.num("n_audio_ctx"), w.num("n_text_ctx"), w.num("n_vocab")
	layers, textLayers := w.num("n_audio_layer"), w.num("n_text_layer")
	m.start, m.eot, m.transcribe, m.noTime, m.noSpeech = w.num("sot"), w.num("eot"), w.num("transcribe"), w.num("no_timestamps"), w.num("no_speech")
	for _, t := range append(w.nums("non_speech_tokens"), w.num("translate"), m.transcribe, m.start, w.num("sot_prev"), w.num("sot_lm"), m.noSpeech, m.noTime) {
		m.suppressed[t] = true
	}
	if w.num("is_multilingual") == 1 {
		names := strings.Split(w.meta["all_language_codes"], ",")
		for i, t := range w.nums("all_language_tokens") {
			if i < len(names) {
				m.langs[t] = names[i]
			}
		}
	}
	if w.err != nil {
		return nil, w.err
	}
	n := m.state
	if n%headDim != 0 || n < headDim || n > 2048 || layers < 1 || layers > 64 || textLayers < 1 || textLayers > 64 || m.audioCtx != nFrames/2 || m.vocab > 1<<20 || w.num("n_text_state") != n {
		return nil, errModel
	}
	m.bank = melBank(m.mels)
	m.conv1, m.conv2 = w.conv(m.mels, n), w.conv(n, n)
	m.audioPos = w.rows(m.audioCtx, n)
	for range layers {
		var b encBlock
		b.attnLn = w.norm(n)
		b.q, b.k, b.v, b.out = w.linear(n, n, true), w.linear(n, n, false), w.linear(n, n, true), w.linear(n, n, true)
		b.mlpLn = w.norm(n)
		b.up, b.down = w.linear(n, 4*n, true), w.linear(4*n, n, true)
		m.enc = append(m.enc, b)
	}
	m.audioLn = w.norm(n)
	for range textLayers {
		m.crossK = append(m.crossK, w.linear(n, n, false))
		m.crossV = append(m.crossV, w.linear(n, n, true))
	}
	if w.err != nil {
		return nil, w.err
	}

	dec, size, err := find("-decoder.onnx")
	if err != nil {
		return nil, err
	}
	defer dec.Close()
	if w, err = readONNX(dec, size); err != nil {
		return nil, err
	}
	m.embed, m.textPos = w.rows(m.vocab, n), w.rows(m.textCtx, n)
	for range textLayers {
		var b decBlock
		b.attnLn = w.norm(n)
		b.q, b.k, b.v, b.out = w.linear(n, n, true), w.linear(n, n, false), w.linear(n, n, true), w.linear(n, n, true)
		b.crossLn = w.norm(n)
		b.cq, b.cout = w.linear(n, n, true), w.linear(n, n, true)
		b.mlpLn = w.norm(n)
		b.up, b.down = w.linear(n, 4*n, true), w.linear(4*n, n, true)
		m.dec = append(m.dec, b)
	}
	m.textLn = w.norm(n)
	if w.err != nil {
		return nil, w.err
	}

	names, _, err := find("-tokens.txt")
	if err != nil {
		return nil, err
	}
	defer names.Close()
	m.tokens = make([][]byte, m.vocab)
	for sc := bufio.NewScanner(names); sc.Scan(); {
		a, b, _ := strings.Cut(sc.Text(), " ")
		i, err := strconv.Atoi(b)
		t, err2 := base64.StdEncoding.DecodeString(a)
		if err != nil || err2 != nil && a != "=" || i < 0 || i >= m.vocab {
			return nil, errModel
		}
		m.tokens[i] = t
	}
	return m, nil
}

// heads splits rows of x among the attention heads: head h of row t.
func heads(x mat) []mat {
	out := make([]mat, x.n/headDim)
	for h := range out {
		out[h] = newMat(x.rows, headDim)
		for t := range x.rows {
			copy(out[h].row(t), x.row(t)[h*headDim:])
		}
	}
	return out
}

func add(x, y mat) {
	for i := range x.d {
		x.d[i] += y.d[i]
	}
}

// scaleSoftmax turns scores into weights.
func scaleSoftmax(row []float32) {
	for i := range row {
		row[i] *= 1. / 8 // √headDim
	}
	softmax(row)
}

// convolve applies c around every step-th frame.
func (m *Model) convolve(c linear, x mat, step int) mat {
	in := newMat(x.rows/step, 3*x.n)
	for i := range in.rows {
		for t := range 3 {
			if j := i*step + t - 1; j >= 0 && j < x.rows {
				copy(in.row(i)[t*x.n:], x.row(j))
			}
		}
	}
	out := c.apply(m.Threads, in)
	gelu(out.d)
	return out
}

func mlp(threads int, ln norm, up, down linear, x mat) {
	y := up.apply(threads, ln.apply(x))
	each(threads, y.rows, func(from, to int) { gelu(y.d[from*y.str : to*y.str]) })
	add(x, down.apply(threads, y))
}

// heard is what the encoder made of a chunk, for each decoder block and head.
type heard struct{ k, v [][]mat }

func (m *Model) encode(mel mat) heard {
	x := m.convolve(m.conv2, m.convolve(m.conv1, mel, 1), 2)
	add(x, m.audioPos)
	for _, b := range m.enc {
		y := b.attnLn.apply(x)
		q, k, v := heads(b.q.apply(m.Threads, y)), heads(b.k.apply(m.Threads, y)), heads(b.v.apply(m.Threads, y))
		all := newMat(x.rows, x.n)
		each(m.Threads, len(q), func(from, to int) {
			s, o := newMat(x.rows, x.rows), newMat(x.rows, headDim)
			for h := from; h < to; h++ {
				mulT(1, s, q[h], k[h])
				for t := range s.rows {
					scaleSoftmax(s.row(t))
				}
				mulT(1, o, s, v[h].t())
				for t := range o.rows {
					copy(all.row(t)[h*headDim:], o.row(t))
				}
			}
		})
		add(x, b.out.apply(m.Threads, all))
		mlp(m.Threads, b.mlpLn, b.up, b.down, x)
	}
	x = m.audioLn.apply(x)
	var a heard
	for i := range m.crossK {
		a.k = append(a.k, heads(m.crossK[i].apply(m.Threads, x)))
		v := heads(m.crossV[i].apply(m.Threads, x))
		for h := range v {
			v[h] = v[h].t()
		}
		a.v = append(a.v, v)
	}
	return a
}

// past is what the decoder keeps of the tokens so far.
type past struct {
	n    int
	k, v []mat // per block; head h of token t is row h*textCtx+t
}

func (m *Model) newPast() *past {
	p := &past{}
	for range m.dec {
		p.k = append(p.k, newMat(m.state/headDim*m.textCtx, headDim))
		p.v = append(p.v, newMat(m.state/headDim*m.textCtx, headDim))
	}
	return p
}

// step gives the decoder one more token, and returns how likely each is next.
func (m *Model) step(a heard, p *past, token int) []float32 {
	x := newMat(1, m.state)
	copy(x.d, m.embed.row(token))
	for i, v := range m.textPos.row(p.n) {
		x.d[i] += v
	}
	nh := m.state / headDim
	for l, b := range m.dec {
		y := b.attnLn.apply(x)
		q, k, v := b.q.apply(m.Threads, y), b.k.apply(m.Threads, y), b.v.apply(m.Threads, y)
		all := newMat(1, m.state)
		w := newMat(1, p.n+1)
		for h := range nh {
			at := h * m.textCtx
			copy(p.k[l].row(at+p.n), k.d[h*headDim:])
			copy(p.v[l].row(at+p.n), v.d[h*headDim:])
			mulT(1, w, mat{q.d[h*headDim : (h+1)*headDim], 1, headDim, headDim}, mat{p.k[l].d[at*headDim:], p.n + 1, headDim, headDim})
			scaleSoftmax(w.row(0))
			o := all.d[h*headDim : (h+1)*headDim]
			for t, f := range w.row(0) {
				for i, v := range p.v[l].row(at + t) {
					o[i] += f * v
				}
			}
		}
		add(x, b.out.apply(m.Threads, all))

		q = b.cq.apply(m.Threads, b.crossLn.apply(x))
		all = newMat(1, m.state)
		each(m.Threads, nh, func(from, to int) {
			w, o := newMat(1, m.audioCtx), newMat(1, headDim)
			for h := from; h < to; h++ {
				mulT(1, w, mat{q.d[h*headDim : (h+1)*headDim], 1, headDim, headDim}, a.k[l][h])
				scaleSoftmax(w.row(0))
				mulT(1, o, w, a.v[l][h])
				copy(all.d[h*headDim:], o.d)
			}
		})
		add(x, b.cout.apply(m.Threads, all))
		mlp(m.Threads, b.mlpLn, b.up, b.down, x)
	}
	p.n++
	out := newMat(1, m.vocab)
	x = m.textLn.apply(x)
	each(m.Threads, m.vocab/4, func(from, to int) { // one row, many words: divide the words
		to *= 4
		if to+4 > m.vocab {
			to = m.vocab
		}
		o := mat{out.d[from*4 : to], 1, to - from*4, to - from*4}
		mulT(1, o, x, mat{m.embed.d[from*4*m.embed.str : to*m.embed.str], to - from*4, m.embed.n, m.embed.str})
	})
	return out.row(0)
}

// Text is what was said in some speech.
type Text struct {
	Lang string // "en"; "" if the model knows only English
	Text string
	// Sure is how likely the model finds its own words, on average (0 to 1).
	Sure float64
}

// Transcribe writes down speech: samples at Rate, from -1 to 1. An empty text
// means nobody was heard speaking.
func (m *Model) Transcribe(pcm []float32) Text {
	var out Text
	var words []string
	var sum float64
	var count int
	for _, part := range split(pcm) {
		text, lang, logp, n := m.part(part, out.Lang)
		if text == "" {
			continue
		}
		out.Lang = lang // the first language spoken stays
		words = append(words, text)
		sum += logp
		count += n
	}
	out.Text = strings.Join(words, " ")
	if count > 0 {
		out.Sure = math.Exp(sum / float64(count))
	}
	return out
}

// split cuts speech into parts of at most 30 seconds, at the quietest moment
// of each part's last 8.
func split(pcm []float32) (parts [][]float32) {
	for len(pcm) > chunk {
		best, at := math.Inf(1), chunk
		for i := chunk - 8*Rate; i+Rate/5 <= chunk; i += Rate / 20 {
			var e float64
			for _, v := range pcm[i : i+Rate/5] {
				e += float64(v * v)
			}
			if e < best {
				best, at = e, i+Rate/10
			}
		}
		parts, pcm = append(parts, pcm[:at]), pcm[at:]
	}
	if len(pcm) >= Rate/4 {
		parts = append(parts, pcm)
	}
	return
}

func (m *Model) part(pcm []float32, lang string) (text, language string, logp float64, n int) {
	a := m.encode(logMel(m.Threads, pcm, m.bank))
	p := m.newPast()
	logits := m.step(a, p, m.start)
	probs := slices.Clone(logits)
	softmax(probs)
	silent := float64(probs[m.noSpeech])
	if len(m.langs) > 0 {
		best := -1
		for t, name := range m.langs {
			if name == lang || lang == "" && (best < 0 || logits[t] > logits[best]) {
				best = t
			}
		}
		lang = m.langs[best]
		m.step(a, p, best)
		m.step(a, p, m.transcribe)
	}
	logits = m.step(a, p, m.noTime)
	var got []int
	for {
		best := -1
		for t := range m.noTime { // times are above it
			if m.suppressed[t] || t == m.eot && len(got) == 0 || len(got) == 0 && string(m.tokens[t]) == " " {
				continue
			}
			if best < 0 || logits[t] > logits[best] {
				best = t
			}
		}
		softmax(logits)
		logp += math.Log(math.Max(float64(logits[best]), 1e-10))
		n++
		if best == m.eot || p.n >= m.textCtx/2 {
			break
		}
		got = append(got, best)
		if k := repeats(got); k > 0 { // it does that when it hears nothing it knows
			got = got[:len(got)-k]
			break
		}
		logits = m.step(a, p, best)
	}
	// Nobody spoke: it says so, or makes up a word, often "you", half sure.
	if sure := logp / float64(n); silent > 0.6 && sure < -1 || len(got) <= 3 && sure < -0.5 {
		return "", "", 0, 0
	}
	var b []byte
	for _, t := range got {
		b = append(b, m.tokens[t]...)
	}
	if !utf8.Valid(b) {
		b = bytes.ToValidUTF8(b, nil)
	}
	return strings.TrimSpace(string(b)), lang, logp, n
}

// repeats says how many tokens at the end only say the same again: a phrase
// four times in a row. All but one of them are to go.
func repeats(t []int) int {
	for size := 1; size <= 16 && size*4 <= len(t); size++ {
		end := t[len(t)-size:]
		same := true
		for i := 2; i <= 4 && same; i++ {
			same = slices.Equal(end, t[len(t)-i*size:len(t)-(i-1)*size])
		}
		if same {
			return 3 * size
		}
	}
	return 0
}
