// SPDX-License-Identifier: AGPL-3.0-or-later

package media

import (
	"bytes"
	"encoding/binary"
	"image"
	"image/color"
	"image/jpeg"
	"testing"
)

// exifTIFF builds a TIFF block whose IFD0 holds an orientation tag.
func exifTIFF(bo binary.ByteOrder, orient uint16) []byte {
	var b bytes.Buffer
	if bo == binary.LittleEndian {
		b.WriteString("II")
	} else {
		b.WriteString("MM")
	}
	binary.Write(&b, bo, uint16(42))
	binary.Write(&b, bo, uint32(8)) // IFD0 offset
	binary.Write(&b, bo, uint16(2)) // two entries
	// An unrelated tag first (ImageDescription offset, ignored).
	binary.Write(&b, bo, []uint16{0x010E, 2})
	binary.Write(&b, bo, []uint32{1, 0})
	binary.Write(&b, bo, []uint16{0x0112, 3})
	binary.Write(&b, bo, uint32(1))
	binary.Write(&b, bo, []uint16{orient, 0})
	binary.Write(&b, bo, uint32(0)) // no next IFD
	return b.Bytes()
}

// withEXIF inserts an APP1 Exif segment (after a JFIF-like APP0) right after SOI.
func withEXIF(t testing.TB, jpg []byte, bo binary.ByteOrder, orient uint16) []byte {
	t.Helper()
	if len(jpg) < 2 || jpg[0] != 0xFF || jpg[1] != 0xD8 {
		t.Fatal("not a JPEG")
	}
	payload := append([]byte("Exif\x00\x00"), exifTIFF(bo, orient)...)
	app0 := []byte{0xFF, 0xE0, 0, 7, 'J', 'F', 'I', 'F', 0}
	app1 := []byte{0xFF, 0xE1, byte((len(payload) + 2) >> 8), byte(len(payload) + 2)}
	out := append([]byte{0xFF, 0xD8}, app0...)
	out = append(out, app1...)
	out = append(out, payload...)
	return append(out, jpg[2:]...)
}

func smallJPEG(t testing.TB) []byte {
	img := image.NewRGBA(image.Rect(0, 0, 8, 4))
	for i := range img.Pix {
		img.Pix[i] = 0xFF
	}
	img.Set(0, 0, color.RGBA{255, 0, 0, 255})
	var b bytes.Buffer
	if err := jpeg.Encode(&b, img, nil); err != nil {
		t.Fatal(err)
	}
	return b.Bytes()
}

func TestOrientation(t *testing.T) {
	plain := smallJPEG(t)
	if o := Orientation(bytes.NewReader(plain)); o != 1 {
		t.Fatalf("no EXIF: %d", o)
	}
	for _, bo := range []binary.ByteOrder{binary.LittleEndian, binary.BigEndian} {
		for o := uint16(1); o <= 8; o++ {
			got := Orientation(bytes.NewReader(withEXIF(t, plain, bo, o)))
			if got != int(o) {
				t.Fatalf("%v orientation %d: got %d", bo, o, got)
			}
		}
		if got := Orientation(bytes.NewReader(withEXIF(t, plain, bo, 9))); got != 1 {
			t.Fatalf("out of range: %d", got)
		}
	}
	full := withEXIF(t, plain, binary.BigEndian, 6)
	for n := 0; n < 60; n++ {
		if got := Orientation(bytes.NewReader(full[:n])); got != 1 && got != 6 {
			t.Fatalf("truncated at %d: %d", n, got)
		}
	}
	// Hostile offsets.
	bad := exifTIFF(binary.BigEndian, 6)
	binary.BigEndian.PutUint32(bad[4:8], 0xFFFFFFF0)
	if got := exifOrientation(bad); got != 1 {
		t.Fatalf("huge IFD offset: %d", got)
	}
	bad = exifTIFF(binary.LittleEndian, 6)
	binary.LittleEndian.PutUint16(bad[8:10], 0xFFFF)
	bad = bad[:30] // the count claims far more entries than exist
	if got := exifOrientation(bad); got != 1 {
		t.Fatalf("huge count: %d", got)
	}
	if got := Orientation(bytes.NewReader([]byte("not a jpeg"))); got != 1 {
		t.Fatalf("garbage: %d", got)
	}
}

func FuzzOrientation(f *testing.F) {
	plain := smallJPEG(f)
	f.Add(plain)
	f.Add(withEXIF(f, plain, binary.LittleEndian, 6))
	f.Add(withEXIF(f, plain, binary.BigEndian, 8)[:40])
	f.Add([]byte{0xFF, 0xD8, 0xFF, 0xE1, 0x00, 0x02})
	f.Fuzz(func(t *testing.T, b []byte) {
		if o := Orientation(bytes.NewReader(b)); o < 1 || o > 8 {
			t.Fatalf("orientation %d", o)
		}
		if len(b) > 6 {
			if o := exifOrientation(b[6:]); o < 1 || o > 8 {
				t.Fatalf("orientation %d", o)
			}
		}
	})
}
