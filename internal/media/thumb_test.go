// SPDX-License-Identifier: AGPL-3.0-or-later

package media

import (
	"bytes"
	"encoding/base64"
	"encoding/binary"
	"errors"
	"hash/crc32"
	"image"
	"image/color"
	"image/gif"
	"image/jpeg"
	"image/png"
	"net/url"
	"os"
	"strings"
	"sync"
	"testing"
	"time"
)

func newTestDisk(t *testing.T) *Disk {
	t.Helper()
	d, err := NewDisk(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	return d
}

func save(t *testing.T, d *Disk, data []byte) Info {
	t.Helper()
	info, err := d.Save(bytes.NewReader(data), "", 1<<26)
	if err != nil {
		t.Fatal(err)
	}
	return info
}

func decodeFile(t *testing.T, path string) (image.Image, string) {
	t.Helper()
	f, err := os.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	img, format, err := image.Decode(f)
	if err != nil {
		t.Fatal(err)
	}
	return img, format
}

// halves is w×h, red on the left half and blue on the right.
func halves(w, h int) *image.RGBA {
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			c := color.RGBA{255, 0, 0, 255}
			if x >= w/2 {
				c = color.RGBA{0, 0, 255, 255}
			}
			img.SetRGBA(x, y, c)
		}
	}
	return img
}

func isRed(c color.Color) bool {
	r, g, b, _ := c.RGBA()
	return r > 0xC000 && g < 0x4000 && b < 0x4000
}

func isBlue(c color.Color) bool {
	r, g, b, _ := c.RGBA()
	return b > 0xC000 && r < 0x4000 && g < 0x4000
}

func TestThumbJPEGRotated(t *testing.T) {
	d := newTestDisk(t)
	var b bytes.Buffer
	if err := jpeg.Encode(&b, halves(1200, 800), &jpeg.Options{Quality: 90}); err != nil {
		t.Fatal(err)
	}
	info := save(t, d, withEXIF(t, b.Bytes(), binary.LittleEndian, 6))
	if info.Mime != "image/jpeg" || *info.W != 800 || *info.H != 1200 {
		t.Fatalf("info: %s %dx%d", info.Mime, *info.W, *info.H)
	}
	path, ct, err := d.Thumb(info.ID, info.Mime)
	if err != nil || ct != "image/jpeg" || !strings.HasSuffix(path, ".jpg") {
		t.Fatalf("thumb: %q %q %v", path, ct, err)
	}
	img, format := decodeFile(t, path)
	bb := img.Bounds()
	if format != "jpeg" || bb.Dx() != 427 || bb.Dy() != 640 {
		t.Fatalf("thumb %s %v", format, bb)
	}
	// Rotated 90° clockwise: the stored left (red) half is now on top.
	if !isRed(img.At(213, 100)) || !isBlue(img.At(213, 540)) {
		t.Fatalf("not rotated: top %v bottom %v", img.At(213, 100), img.At(213, 540))
	}
	// The original is untouched.
	orig, _ := os.ReadFile(d.Path(info.ID))
	if Orientation(bytes.NewReader(orig)) != 6 {
		t.Fatal("original changed")
	}
	// Removing the original removes the thumbnail.
	if err := d.Remove(info.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(path); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("thumb survived Remove: %v", err)
	}
}

func TestThumbPNGAlpha(t *testing.T) {
	d := newTestDisk(t)
	img := image.NewNRGBA(image.Rect(0, 0, 2000, 1000))
	for i := 0; i < len(img.Pix); i += 4 {
		img.Pix[i], img.Pix[i+3] = 200, 128
	}
	var b bytes.Buffer
	png.Encode(&b, img)
	info := save(t, d, b.Bytes())
	path, ct, err := d.Thumb(info.ID, info.Mime)
	if err != nil || ct != "image/png" || !strings.HasSuffix(path, ".png") {
		t.Fatalf("thumb: %q %q %v", path, ct, err)
	}
	th, _ := decodeFile(t, path)
	if bb := th.Bounds(); bb.Dx() != 640 || bb.Dy() != 320 {
		t.Fatalf("size %v", bb)
	}
	if _, _, _, a := th.At(10, 10).RGBA(); a == 0xFFFF {
		t.Fatal("alpha lost")
	}
}

func TestThumbSmallNotUpscaled(t *testing.T) {
	d := newTestDisk(t)
	var b bytes.Buffer
	pal := image.NewPaletted(image.Rect(0, 0, 30, 20), color.Palette{color.Black, color.White})
	gif.EncodeAll(&b, &gif.GIF{Image: []*image.Paletted{pal, pal}, Delay: []int{10, 10}})
	info := save(t, d, b.Bytes())
	path, ct, err := d.Thumb(info.ID, info.Mime)
	if err != nil || ct != "image/jpeg" {
		t.Fatalf("thumb: %q %v", ct, err)
	}
	th, _ := decodeFile(t, path)
	if bb := th.Bounds(); bb.Dx() != 30 || bb.Dy() != 20 {
		t.Fatalf("size %v", bb)
	}
}

func TestThumbWebP(t *testing.T) {
	d := newTestDisk(t)
	// A 1×1 lossless WebP.
	data, _ := base64.StdEncoding.DecodeString("UklGRhoAAABXRUJQVlA4TA0AAAAvAAAAEAcQERGIiP4HAA==")
	info := save(t, d, data)
	if info.Mime != "image/webp" {
		t.Fatalf("mime %q", info.Mime)
	}
	if _, _, err := d.Thumb(info.ID, info.Mime); err != nil {
		t.Fatal(err)
	}
}

// hugePNG is a PNG signature and an IHDR claiming w×h, with no image data.
func hugePNG(w, h uint32) []byte {
	var b bytes.Buffer
	b.WriteString("\x89PNG\r\n\x1a\n")
	ihdr := make([]byte, 13)
	binary.BigEndian.PutUint32(ihdr[0:], w)
	binary.BigEndian.PutUint32(ihdr[4:], h)
	ihdr[8], ihdr[9] = 8, 6 // 8-bit RGBA
	chunk := append([]byte("IHDR"), ihdr...)
	binary.Write(&b, binary.BigEndian, uint32(13))
	b.Write(chunk)
	binary.Write(&b, binary.BigEndian, crc32.ChecksumIEEE(chunk))
	binary.Write(&b, binary.BigEndian, uint32(0))
	b.WriteString("IEND")
	binary.Write(&b, binary.BigEndian, crc32.ChecksumIEEE([]byte("IEND")))
	return b.Bytes()
}

func TestThumbRefusals(t *testing.T) {
	d := newTestDisk(t)
	info := save(t, d, hugePNG(10000, 6000))
	if info.Mime != "image/png" || *info.W != 10000 || HasThumb(info.Mime, info.W, info.H) {
		t.Fatalf("huge: %+v", info)
	}
	if _, _, err := d.Thumb(info.ID, info.Mime); !errors.Is(err, errTooManyPixels) {
		t.Fatalf("huge: %v", err)
	}
	if _, _, err := d.Thumb(info.ID, info.Mime); !errors.Is(err, ErrNoThumb) {
		t.Fatalf("huge again: %v", err)
	}
	text := save(t, d, []byte("hello"))
	if _, _, err := d.Thumb(text.ID, text.Mime); !errors.Is(err, ErrNoThumb) {
		t.Fatalf("text: %v", err)
	}
	// Claims to be a JPEG but isn't one.
	if _, _, err := d.Thumb(text.ID, "image/jpeg"); !errors.Is(err, ErrNoThumb) {
		t.Fatalf("fake jpeg: %v", err)
	}
	if d.ThumbsMade() != 0 {
		t.Fatal("made a thumbnail")
	}
	if err := d.Remove(info.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(d.thumbBase(info.ID) + ".none"); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("refusal marker survived Remove")
	}
}

func TestThumbOnce(t *testing.T) {
	d := newTestDisk(t)
	var b bytes.Buffer
	png.Encode(&b, halves(1600, 1200))
	info := save(t, d, b.Bytes())
	var wg sync.WaitGroup
	paths := make([]string, 16)
	for i := range paths {
		wg.Add(1)
		go func() {
			defer wg.Done()
			p, _, err := d.Thumb(info.ID, info.Mime)
			if err != nil {
				t.Error(err)
			}
			paths[i] = p
		}()
	}
	wg.Wait()
	for _, p := range paths {
		if p != paths[0] {
			t.Fatalf("paths differ: %v", paths)
		}
	}
	if n := d.ThumbsMade(); n != 1 {
		t.Fatalf("made %d thumbnails", n)
	}
}

func TestOrientImage(t *testing.T) {
	// A 3×2 image with distinct corners: TL, TR, BL, BR.
	src := image.NewRGBA(image.Rect(0, 0, 3, 2))
	tl, tr, bl, br := color.RGBA{1, 0, 0, 255}, color.RGBA{2, 0, 0, 255}, color.RGBA{3, 0, 0, 255}, color.RGBA{4, 0, 0, 255}
	src.SetRGBA(0, 0, tl)
	src.SetRGBA(2, 0, tr)
	src.SetRGBA(0, 1, bl)
	src.SetRGBA(2, 1, br)
	// For each orientation: which stored corners end up at the displayed top-left and top-right.
	want := map[int][2]color.RGBA{1: {tl, tr}, 2: {tr, tl}, 3: {br, bl}, 4: {bl, br}, 5: {tl, bl}, 6: {bl, tl}, 7: {br, tr}, 8: {tr, br}}
	for o, w := range want {
		got := orientImage(src, o)
		dw, dh := got.Bounds().Dx(), got.Bounds().Dy()
		if (o >= 5) != (dw == 2 && dh == 3) {
			t.Fatalf("orientation %d: size %dx%d", o, dw, dh)
		}
		if got.RGBAAt(0, 0) != w[0] || got.RGBAAt(dw-1, 0) != w[1] {
			t.Fatalf("orientation %d: corners %v %v", o, got.RGBAAt(0, 0), got.RGBAAt(dw-1, 0))
		}
	}
}

func TestSignerVariants(t *testing.T) {
	s := NewSigner([]byte("k"), "https://h.example/")
	now := time.Now()
	id := "sha256:" + strings.Repeat("ab", 32)
	parse := func(raw string) url.Values {
		u, err := url.Parse(raw)
		if err != nil || u.Path != "/v1/media/"+id {
			t.Fatalf("url %q", raw)
		}
		return u.Query()
	}
	orig := parse(s.URL(id, "u_1", now))
	thumb := parse(s.ThumbURL(id, "u_1", now))
	if orig.Has("variant") || thumb.Get("variant") != "thumb" {
		t.Fatal("variant param")
	}
	if !strings.Contains(s.ThumbURL(id, "u_1", now), "?variant=thumb&") {
		t.Fatal("variant not first")
	}
	if !s.Verify(id, orig, now) || !s.Verify(id, thumb, now) {
		t.Fatal("valid URLs rejected")
	}
	swapped := url.Values{}
	for k, v := range thumb {
		swapped[k] = v
	}
	swapped.Del("variant")
	if s.Verify(id, swapped, now) {
		t.Fatal("thumb signature opened the original")
	}
	orig.Set("variant", "thumb")
	if s.Verify(id, orig, now) {
		t.Fatal("original signature opened the thumbnail")
	}
	thumb.Set("u", "u_2")
	if s.Verify(id, thumb, now) {
		t.Fatal("other user")
	}
	if s.Verify(id, parse(s.ThumbURL(id, "u_1", now)), now.Add(13*time.Hour)) {
		t.Fatal("expired")
	}
}
