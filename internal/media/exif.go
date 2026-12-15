// SPDX-License-Identifier: AGPL-3.0-or-later

package media

import (
	"bufio"
	"encoding/binary"
	"io"
)

// Orientation reads the EXIF orientation (1 to 8) of a JPEG stream. Anything
// missing, malformed or out of range gives 1 (as stored). It reads only the
// segments before the image data, at most 64 KiB of each.
func Orientation(r io.Reader) int {
	br := bufio.NewReader(r)
	var soi [2]byte
	if _, err := io.ReadFull(br, soi[:]); err != nil || soi[0] != 0xFF || soi[1] != 0xD8 {
		return 1
	}
	for seg := 0; seg < 64; seg++ {
		// A marker is 0xFF (possibly repeated as fill) then a code.
		b, err := br.ReadByte()
		if err != nil || b != 0xFF {
			return 1
		}
		code := byte(0xFF)
		for code == 0xFF {
			if code, err = br.ReadByte(); err != nil {
				return 1
			}
		}
		switch {
		case code == 0xD9 || code == 0xDA: // EOI, SOS: no EXIF before the image data
			return 1
		case code == 0x01 || (code >= 0xD0 && code <= 0xD7): // standalone markers
			continue
		}
		var lb [2]byte
		if _, err := io.ReadFull(br, lb[:]); err != nil {
			return 1
		}
		n := int(binary.BigEndian.Uint16(lb[:])) - 2
		if n < 0 {
			return 1
		}
		if code != 0xE1 {
			if _, err := br.Discard(n); err != nil {
				return 1
			}
			continue
		}
		payload := make([]byte, n)
		if _, err := io.ReadFull(br, payload); err != nil {
			return 1
		}
		if len(payload) >= 6 && string(payload[:6]) == "Exif\x00\x00" {
			return exifOrientation(payload[6:])
		}
		// Another APP1 (XMP, say): keep looking.
	}
	return 1
}

// exifOrientation parses a TIFF structure and returns IFD0's tag 0x0112.
func exifOrientation(t []byte) int {
	if len(t) < 8 {
		return 1
	}
	var bo binary.ByteOrder
	switch string(t[:2]) {
	case "II":
		bo = binary.LittleEndian
	case "MM":
		bo = binary.BigEndian
	default:
		return 1
	}
	if bo.Uint16(t[2:4]) != 42 {
		return 1
	}
	off := uint64(bo.Uint32(t[4:8]))
	if off+2 > uint64(len(t)) {
		return 1
	}
	count := uint64(bo.Uint16(t[off : off+2]))
	for i := uint64(0); i < count; i++ {
		e := off + 2 + 12*i
		if e+12 > uint64(len(t)) {
			return 1
		}
		entry := t[e : e+12]
		if bo.Uint16(entry[0:2]) != 0x0112 {
			continue
		}
		// Type SHORT (3), count 1: the value sits in the first two bytes of the value field.
		if bo.Uint16(entry[2:4]) != 3 || bo.Uint32(entry[4:8]) < 1 {
			return 1
		}
		if v := int(bo.Uint16(entry[8:10])); v >= 1 && v <= 8 {
			return v
		}
		return 1
	}
	return 1
}
