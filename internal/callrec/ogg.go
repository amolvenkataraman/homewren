// SPDX-License-Identifier: AGPL-3.0-or-later

package callrec

import (
	"encoding/binary"
	"errors"
	"io"
	"os"
	"time"
)

// Ogg Opus (RFC 3533, RFC 7845), written one page at a time and never
// rewritten: whatever is on disk when the server dies still plays.

const (
	rate      = 48000
	frameLen  = 960 // samples in 20 ms
	preSkip   = 312 // samples a player drops at the start
	pageHead  = 27
	capture   = "OggS\x00"
	flagFirst = 2
	flagLast  = 4
)

var crcTable = func() (t [256]uint32) {
	for i := range t {
		c := uint32(i) << 24
		for range 8 {
			if c&(1<<31) != 0 {
				c = c<<1 ^ 0x04c11db7
			} else {
				c <<= 1
			}
		}
		t[i] = c
	}
	return
}()

func crc(b []byte) (c uint32) {
	for _, x := range b {
		c = c<<8 ^ crcTable[byte(c>>24)^x]
	}
	return
}

type oggWriter struct {
	w       io.Writer
	serial  uint32
	seq     uint32
	granule uint64
	lacing  []byte
	body    []byte
	written int64
}

func newOgg(w io.Writer, serial uint32) (*oggWriter, error) {
	o := &oggWriter{w: w, serial: serial}
	head := append([]byte("OpusHead\x01\x01"), 0, 0, 0, 0, 0, 0, 0, 0, 0)
	binary.LittleEndian.PutUint16(head[10:], preSkip)
	binary.LittleEndian.PutUint32(head[12:], rate)
	o.put(head)
	if err := o.flush(flagFirst); err != nil {
		return nil, err
	}
	o.put([]byte("OpusTags\x04\x00\x00\x00homewren\x00\x00\x00\x00"))
	return o, o.flush(0)
}

func (o *oggWriter) put(p []byte) {
	for range len(p) / 255 {
		o.lacing = append(o.lacing, 255)
	}
	o.lacing = append(o.lacing, byte(len(p)%255))
	o.body = append(o.body, p...)
}

// packet adds one 20 ms packet; a page goes out every second.
func (o *oggWriter) packet(p []byte) error {
	if len(o.lacing)+len(p)/255+1 > 255 {
		if err := o.flush(0); err != nil {
			return err
		}
	}
	o.put(p)
	if o.granule += frameLen; o.granule%rate == 0 {
		return o.flush(0)
	}
	return nil
}

func (o *oggWriter) flush(flag byte) error {
	b := make([]byte, 0, pageHead+len(o.lacing)+len(o.body))
	b = append(append(b, capture...), flag)
	b = binary.LittleEndian.AppendUint64(b, o.granule)
	b = binary.LittleEndian.AppendUint32(b, o.serial)
	b = binary.LittleEndian.AppendUint32(b, o.seq)
	b = append(b, 0, 0, 0, 0, byte(len(o.lacing)))
	b = append(append(b, o.lacing...), o.body...)
	binary.LittleEndian.PutUint32(b[22:], crc(b))
	o.seq++
	o.lacing, o.body = o.lacing[:0], o.body[:0]
	n, err := o.w.Write(b)
	o.written += int64(n)
	return err
}

// Recover makes a recording that was cut off playable: it keeps the whole
// pages at the start of the file and says how long they last.
func Recover(path string) (time.Duration, error) {
	f, err := os.OpenFile(path, os.O_RDWR, 0)
	if err != nil {
		return 0, err
	}
	defer f.Close()
	var good int64
	var granule uint64
	head := make([]byte, pageHead)
	for {
		if _, err := io.ReadFull(f, head); err != nil || string(head[:5]) != capture {
			break
		}
		lacing := make([]byte, head[26])
		if _, err := io.ReadFull(f, lacing); err != nil {
			break
		}
		n := 0
		for _, l := range lacing {
			n += int(l)
		}
		body := make([]byte, n)
		if _, err := io.ReadFull(f, body); err != nil {
			break
		}
		sum := binary.LittleEndian.Uint32(head[22:])
		clear(head[22:26])
		if crc(append(append(append([]byte{}, head...), lacing...), body...)) != sum {
			break
		}
		good += int64(pageHead + len(lacing) + n)
		granule = binary.LittleEndian.Uint64(head[6:])
	}
	if granule <= preSkip {
		return 0, ErrEmpty
	}
	return time.Duration(granule-preSkip) * time.Second / rate, f.Truncate(good)
}

// ErrEmpty: there is no sound in it.
var ErrEmpty = errors.New("the recording is empty")
