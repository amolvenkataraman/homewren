// SPDX-License-Identifier: AGPL-3.0-or-later

// Package callrec turns the sound of a call into one Ogg Opus file (spec
// §6.9, "Recording"): it decodes what each person sends, mixes them into
// one mono track and encodes that. It knows nothing about who may be
// recorded; internal/sfu hands it packets only while everyone was told.
package callrec

import (
	"encoding/binary"
	"io"
	"math"
	"math/rand/v2"
	"sort"
	"sync"
	"time"

	"github.com/pion/opus"

	"hcpd/internal/safe"
)

// Bitrate and complexity of the file: 32 kbit/s mono is about 14 MB an
// hour, and clear speech from several people (docs/09-DECISIONS.md).
const (
	Bitrate    = 32000
	complexity = 5
)

// Why a recording stops by itself.
const (
	LimitLength = "max_length"
	LimitQuota  = "quota"
	LimitDisk   = "disk"
	LimitFailed = "failed"
)

const (
	lag     = 240 * time.Millisecond // how far behind the call the mix runs, for late packets
	maxSkew = 200 * rate / 1000      // a stream further off than this is put back in time
	maxWait = 200                    // packets queued per person
	maxFill = 60 * rate / 1000       // longest loss that is concealed; longer ones are silence
)

// Payload types that can be recorded: Opus and the phone network's G.711.
const (
	ptPCMU = 0
	ptPCMA = 8
	ptOpus = 111
)

// Options bound a recording. OnLimit is called once, on its own goroutine,
// when it reached one of them; the recording has stopped growing by then.
type Options struct {
	MaxLength time.Duration
	MaxBytes  int64       // 0: no limit
	DiskOK    func() bool // asked every few seconds
	OnLimit   func(reason string)
}

// Recorder is one recording in progress.
type Recorder struct {
	opt   Options
	start time.Time
	enc   *opus.Encoder
	ogg   *oggWriter
	sync  func() error

	mu      sync.Mutex
	sources map[any]*source
	pos     int64 // samples mixed so far
	full    string

	quit, done chan struct{}
	once       sync.Once
	pcm        [frameLen * 2]byte
	pkt        [1500]byte
}

// New starts a recording into w, whose first page is written at once.
func New(w io.Writer, o Options) (*Recorder, error) {
	r, err := newRecorder(w, o, time.Now())
	if err != nil {
		return nil, err
	}
	go func() {
		defer close(r.done)
		if safe.Run("call recording", r.run) {
			r.limit(LimitFailed)
		}
	}()
	return r, nil
}

func newRecorder(w io.Writer, o Options, start time.Time) (*Recorder, error) {
	enc, err := opus.NewEncoder(opus.WithSampleRate(rate), opus.WithChannels(1), opus.WithBitrate(Bitrate),
		opus.WithComplexity(complexity), opus.WithApplication(opus.ApplicationVoIP), opus.WithVBR(true))
	if err != nil {
		return nil, err
	}
	ogg, err := newOgg(w, rand.Uint32())
	if err != nil {
		return nil, err
	}
	r := &Recorder{opt: o, start: start, enc: enc, ogg: ogg, sources: map[any]*source{}, quit: make(chan struct{}), done: make(chan struct{})}
	if s, ok := w.(interface{ Sync() error }); ok {
		r.sync = s.Sync
	}
	return r, nil
}

func samples(d time.Duration) int64 { return int64(d) * rate / int64(time.Second) }

// Packet is one RTP packet of a person's sound (src tells streams apart).
func (r *Recorder) Packet(src any, pt uint8, seq uint16, ts uint32, payload []byte, now time.Time) {
	if pt != ptOpus && pt != ptPCMU && pt != ptPCMA || len(payload) == 0 {
		return
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	s := r.sources[src]
	if s == nil {
		s = &source{}
		r.sources[src] = s
	}
	s.add(pt, seq, ts, payload, samples(now.Sub(r.start)))
}

func (r *Recorder) run() {
	t := time.NewTicker(40 * time.Millisecond)
	defer t.Stop()
	for {
		select {
		case <-r.quit:
			r.mixTo(time.Now())
			r.mu.Lock()
			defer r.mu.Unlock()
			if r.full != LimitFailed {
				_ = r.ogg.flush(flagLast)
			}
			return
		case now := <-t.C:
			r.mixTo(now.Add(-lag))
		}
	}
}

// mixTo writes the call up to a moment.
func (r *Recorder) mixTo(at time.Time) {
	for end := samples(at.Sub(r.start)); ; {
		r.mu.Lock()
		if r.full != "" || r.pos+frameLen > end {
			r.mu.Unlock()
			return
		}
		why := r.frame()
		r.mu.Unlock()
		if why != "" {
			r.limit(why)
		}
	}
}

// frame mixes, encodes and writes the next 20 ms.
func (r *Recorder) frame() (limit string) {
	var mix [frameLen]int32
	for k, s := range r.sources {
		if !s.mix(&mix, r.pos) {
			delete(r.sources, k) // silent for long: a new stream if it speaks again
		}
	}
	for i, v := range mix {
		binary.LittleEndian.PutUint16(r.pcm[2*i:], uint16(soft(v)))
	}
	n, err := r.enc.Encode(r.pcm[:], r.pkt[:])
	if err == nil {
		err = r.ogg.packet(r.pkt[:n])
	}
	if err != nil {
		return LimitFailed
	}
	r.pos += frameLen
	switch {
	case r.opt.MaxLength > 0 && r.pos >= samples(r.opt.MaxLength):
		return LimitLength
	case r.opt.MaxBytes > 0 && r.ogg.written >= r.opt.MaxBytes:
		return LimitQuota
	case r.pos%(10*rate) == 0:
		if r.sync != nil {
			go r.sync()
		}
		if r.opt.DiskOK != nil && !r.opt.DiskOK() {
			return LimitDisk
		}
	}
	return ""
}

func (r *Recorder) limit(why string) {
	r.mu.Lock()
	first := r.full == ""
	r.full = why
	r.mu.Unlock()
	if first && r.opt.OnLimit != nil {
		go r.opt.OnLimit(why)
	}
}

// Stop ends the recording and returns how much was recorded. The file is
// complete when it returns; closing it is the caller's.
func (r *Recorder) Stop() time.Duration {
	r.once.Do(func() { close(r.quit) })
	<-r.done
	r.mu.Lock()
	defer r.mu.Unlock()
	return time.Duration(r.pos) * time.Second / rate
}

// soft keeps a sum of voices in range without the crackle of clipping.
func soft(v int32) int16 {
	const knee = 24000.0
	x := math.Abs(float64(v))
	if x <= knee {
		return int16(v)
	}
	x = knee + (32767-knee)*math.Tanh((x-knee)/(32767-knee))
	return int16(math.Copysign(x, float64(v)))
}

// source is one person's stream, placed on the recording's clock by its own
// RTP timestamps, so jitter on the way here doesn't reach the file.
type source struct {
	started bool
	seq     uint16
	ts      uint32
	pos     int64 // where ts belongs
	next    int64 // where the newest packet ends
	queue   []packet

	dec     *opus.Decoder
	pcm     []int16 // decoded, from sample end-len(pcm)
	end     int64
	lastSeq uint16
	heard   int64
}

type packet struct {
	pt   uint8
	seq  uint16
	pos  int64
	data []byte
}

func abs(x int64) int64 { return max(x, -x) }

func (s *source) add(pt uint8, seq uint16, ts uint32, data []byte, now int64) {
	scale := int64(1)
	if pt != ptOpus {
		scale = rate / 8000
	}
	dur := int64(duration(pt, data))
	pos := now
	if s.started {
		pos = s.pos + int64(int32(ts-s.ts))*scale
		if int16(seq-s.seq) <= 0 { // late or sent again
			if len(s.queue) < maxWait {
				s.insert(packet{pt, seq, pos, append([]byte(nil), data...)})
			}
			return
		}
		// Clocks drift and streams restart: follow the arrival time when far
		// from it, or a little off after a pause, where nobody hears it move.
		if off := abs(pos - now); off > maxSkew || off > rate/20 && pos-s.next >= rate/10 {
			pos = now
		}
	}
	s.started, s.seq, s.ts, s.pos, s.next = true, seq, ts, pos, pos+dur
	if len(s.queue) < maxWait {
		s.insert(packet{pt, seq, pos, append([]byte(nil), data...)})
	}
}

func (s *source) insert(p packet) {
	i := sort.Search(len(s.queue), func(i int) bool { return s.queue[i].pos >= p.pos })
	if i < len(s.queue) && s.queue[i].pos == p.pos {
		return
	}
	s.queue = append(s.queue, packet{})
	copy(s.queue[i+1:], s.queue[i:])
	s.queue[i] = p
}

// mix adds this person's 20 ms at pos; false when there was nothing for long.
func (s *source) mix(out *[frameLen]int32, pos int64) bool {
	for len(s.queue) > 0 && s.queue[0].pos < pos+frameLen {
		p := s.queue[0]
		s.queue = s.queue[1:]
		s.decode(p, pos)
		s.heard = pos
	}
	first := s.end - int64(len(s.pcm))
	for i := range out {
		if at := pos + int64(i) - first; at >= 0 && at < int64(len(s.pcm)) {
			out[i] += int32(s.pcm[at])
		}
	}
	if drop := pos + frameLen - first; drop >= int64(len(s.pcm)) {
		s.pcm = s.pcm[:0]
	} else if drop > 0 {
		s.pcm = append(s.pcm[:0], s.pcm[drop:]...)
	}
	return len(s.queue) > 0 || pos-s.heard < 60*rate
}

// decode appends one packet at its place.
func (s *source) decode(p packet, mixed int64) {
	if s.end < mixed { // nothing pending: the stream continues from here
		s.pcm, s.end = s.pcm[:0], mixed
	}
	n := duration(p.pt, p.data)
	if p.pos+int64(n) <= s.end { // too late, or overlapping
		return
	}
	if gap := p.pos - s.end; gap > 0 {
		fill := make([]int16, gap)
		if lost := p.seq - s.lastSeq - 1; p.pt == ptOpus && s.dec != nil && lost > 0 && lost < 1000 && gap <= maxFill && gap%frameLen == 0 {
			for i := 0; i < len(fill); i += frameLen {
				if s.dec.DecodePLC(fill[i:i+frameLen]) != nil {
					clear(fill[i : i+frameLen])
				}
			}
		}
		s.pcm = append(s.pcm, fill...)
		s.end += gap
	}
	s.lastSeq = p.seq
	pcm := make([]int16, n)
	switch p.pt {
	case ptPCMU, ptPCMA:
		for i, b := range p.data {
			v := ulaw[b]
			if p.pt == ptPCMA {
				v = alaw[b]
			}
			for j := range 6 {
				pcm[6*i+j] = v
			}
		}
	default:
		if s.dec == nil {
			d, err := opus.NewDecoderWithOutput(rate, 1)
			if err != nil {
				return
			}
			s.dec = &d
		}
		if len(p.data) > 2 { // shorter ones are DTX: silence
			if _, err := s.dec.DecodeToInt16(p.data, pcm); err != nil {
				clear(pcm)
			}
		}
	}
	pcm = pcm[s.end-p.pos:]
	s.pcm = append(s.pcm, pcm...)
	s.end += int64(len(pcm))
}

// duration is a packet's length in samples at 48 kHz (RFC 6716 §3.1).
func duration(pt uint8, data []byte) int {
	if pt != ptOpus {
		return len(data) * rate / 8000
	}
	toc := data[0]
	var n int
	switch c := toc >> 3; {
	case c < 12:
		n = [4]int{480, 960, 1920, 2880}[c&3]
	case c < 16:
		n = [2]int{480, 960}[c&1]
	default:
		n = 120 << (c & 3)
	}
	switch toc & 3 {
	case 0:
	case 3:
		if len(data) > 1 {
			n *= int(data[1] & 63)
		}
	default:
		n *= 2
	}
	return min(n, 5760)
}

var ulaw, alaw = func() (u, a [256]int16) {
	for i := range 256 {
		b := ^byte(i)
		v := (int(b&15)<<3+132)<<(b>>4&7) - 132
		if b&128 != 0 {
			v = -v
		}
		u[i] = int16(v)
		b = byte(i) ^ 0x55
		v = int(b&15)<<4 + 8
		if e := b >> 4 & 7; e > 0 {
			v = (v + 256) << (e - 1)
		}
		if b&128 == 0 {
			v = -v
		}
		a[i] = int16(v)
	}
	return
}()
