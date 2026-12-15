// SPDX-License-Identifier: AGPL-3.0-or-later

package media

import (
	"errors"
	"fmt"
	"image"
	"image/jpeg"
	"image/png"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"

	"golang.org/x/image/draw"
)

// Thumbnail limits (spec §6.6).
const (
	ThumbMax       = 640        // longest side, in pixels
	ThumbMaxPixels = 50_000_000 // larger images get no thumbnail
	thumbQuality   = 82
)

// ErrNoThumb means the file has no thumbnail: not a supported image, too
// large, or not decodable.
var ErrNoThumb = errors.New("no thumbnail")

var errTooManyPixels = fmt.Errorf("%w: over %d pixels", ErrNoThumb, ThumbMaxPixels)

// thumbMimes are the types the server can decode.
var thumbMimes = map[string]string{"image/jpeg": "jpeg", "image/png": "png", "image/gif": "gif", "image/webp": "webp"}

// HasThumb reports whether a file of this type and (displayed) size gets a
// thumbnail. w and h may be nil when unknown.
func HasThumb(mime string, w, h *int) bool {
	if _, ok := thumbMimes[mime]; !ok {
		return false
	}
	return w == nil || h == nil || int64(*w)*int64(*h) <= ThumbMaxPixels
}

// thumbState holds the per-id singleflight and a cap on concurrent decodes
// (a 50-megapixel decode takes about 200 MB).
type thumbState struct {
	mu       sync.Mutex
	inflight map[string]*thumbCall
	slots    chan struct{}
	made     int64 // thumbnails generated, for tests and logs
}

type thumbCall struct {
	done      chan struct{}
	path, typ string
	err       error
}

// thumbBase is the thumbnail path without its extension.
func (d *Disk) thumbBase(id string) string {
	h := strings.TrimPrefix(id, "sha256:")
	return filepath.Join(d.dir, "thumbs", h[0:2], h[2:4], h)
}

// ThumbsMade returns how many thumbnails this Disk has generated.
func (d *Disk) ThumbsMade() int64 {
	d.thumbs.mu.Lock()
	defer d.thumbs.mu.Unlock()
	return d.thumbs.made
}

// Thumb returns the thumbnail of file id (of type mime), making it on first
// request: at most ThumbMax on the longest side, EXIF orientation applied,
// JPEG if opaque and PNG otherwise. Concurrent calls for one id make it once.
// id must be validated first.
func (d *Disk) Thumb(id, mime string) (path, contentType string, err error) {
	if _, ok := thumbMimes[mime]; !ok {
		return "", "", ErrNoThumb
	}
	if p, t, ok := d.existingThumb(id); ok {
		return p, t, nil
	}
	d.thumbs.mu.Lock()
	if c, ok := d.thumbs.inflight[id]; ok {
		d.thumbs.mu.Unlock()
		<-c.done
		return c.path, c.typ, c.err
	}
	c := &thumbCall{done: make(chan struct{})}
	d.thumbs.inflight[id] = c
	d.thumbs.mu.Unlock()

	defer func() {
		d.thumbs.mu.Lock()
		delete(d.thumbs.inflight, id)
		d.thumbs.mu.Unlock()
		close(c.done)
	}()
	// Another call may have finished between the check above and taking the slot.
	if p, t, ok := d.existingThumb(id); ok {
		c.path, c.typ = p, t
		return p, t, nil
	}
	c.path, c.typ, c.err = d.makeThumb(id)
	if errors.Is(c.err, ErrNoThumb) {
		// Remember the refusal so a bad or huge image isn't decoded again.
		base := d.thumbBase(id)
		if os.MkdirAll(filepath.Dir(base), 0o750) == nil {
			if f, err := os.Create(base + ".none"); err == nil {
				f.Close()
			}
		}
	}
	return c.path, c.typ, c.err
}

// existingThumb finds a stored thumbnail. (A stored refusal is checked in makeThumb.)
func (d *Disk) existingThumb(id string) (string, string, bool) {
	base := d.thumbBase(id)
	for _, c := range [...]struct{ ext, typ string }{{".jpg", "image/jpeg"}, {".png", "image/png"}} {
		if _, err := os.Stat(base + c.ext); err == nil {
			return base + c.ext, c.typ, true
		}
	}
	return "", "", false
}

func (d *Disk) makeThumb(id string) (string, string, error) {
	base := d.thumbBase(id)
	if _, err := os.Stat(base + ".none"); err == nil {
		return "", "", ErrNoThumb
	}
	d.thumbs.slots <- struct{}{}
	defer func() { <-d.thumbs.slots }()

	f, err := os.Open(d.Path(id))
	if err != nil {
		return "", "", err
	}
	defer f.Close()
	cfg, format, err := image.DecodeConfig(f)
	if err != nil {
		return "", "", fmt.Errorf("%w: %v", ErrNoThumb, err)
	}
	switch format {
	case "jpeg", "png", "gif", "webp":
	default:
		return "", "", ErrNoThumb
	}
	if cfg.Width <= 0 || cfg.Height <= 0 || int64(cfg.Width)*int64(cfg.Height) > ThumbMaxPixels {
		return "", "", errTooManyPixels
	}
	orient := 1
	if format == "jpeg" {
		if _, err := f.Seek(0, io.SeekStart); err != nil {
			return "", "", err
		}
		orient = Orientation(f)
	}
	if _, err := f.Seek(0, io.SeekStart); err != nil {
		return "", "", err
	}
	src, _, err := image.Decode(f) // GIF: the first frame
	if err != nil {
		return "", "", fmt.Errorf("%w: %v", ErrNoThumb, err)
	}
	opaque := false
	if o, ok := src.(interface{ Opaque() bool }); ok {
		opaque = o.Opaque()
	}
	img := orientImage(scaleDown(src, ThumbMax), orient)

	ext, typ := ".png", "image/png"
	if opaque {
		ext, typ = ".jpg", "image/jpeg"
	}
	if err := os.MkdirAll(filepath.Dir(base), 0o750); err != nil {
		return "", "", err
	}
	tmp, err := os.CreateTemp(filepath.Join(d.dir, "tmp"), "thumb-*")
	if err != nil {
		return "", "", err
	}
	defer os.Remove(tmp.Name())
	if opaque {
		err = jpeg.Encode(tmp, img, &jpeg.Options{Quality: thumbQuality})
	} else {
		err = (&png.Encoder{CompressionLevel: png.BestSpeed}).Encode(tmp, img)
	}
	if err == nil {
		err = tmp.Close()
	} else {
		tmp.Close()
	}
	if err != nil {
		return "", "", err
	}
	if err := os.Rename(tmp.Name(), base+ext); err != nil {
		return "", "", err
	}
	d.thumbs.mu.Lock()
	d.thumbs.made++
	d.thumbs.mu.Unlock()
	return base + ext, typ, nil
}

// removeThumb deletes any thumbnail (or refusal marker) of id.
func (d *Disk) removeThumb(id string) error {
	base := d.thumbBase(id)
	var first error
	for _, ext := range []string{".jpg", ".png", ".none"} {
		if err := os.Remove(base + ext); err != nil && !errors.Is(err, os.ErrNotExist) && first == nil {
			first = err
		}
	}
	return first
}

// scaleDown returns src as RGBA with the longest side at most max; it never upscales.
func scaleDown(src image.Image, max int) *image.RGBA {
	b := src.Bounds()
	w, h := b.Dx(), b.Dy()
	tw, th := w, h
	if w > max || h > max {
		if w >= h {
			tw, th = max, int((int64(h)*int64(max)+int64(w)/2)/int64(w))
		} else {
			tw, th = int((int64(w)*int64(max)+int64(h)/2)/int64(h)), max
		}
		tw, th = maxInt(tw, 1), maxInt(th, 1)
	}
	dst := image.NewRGBA(image.Rect(0, 0, tw, th))
	if tw == w && th == h {
		draw.Draw(dst, dst.Bounds(), src, b.Min, draw.Src)
	} else {
		draw.CatmullRom.Scale(dst, dst.Bounds(), src, b, draw.Src, nil)
	}
	return dst
}

func maxInt(a, b int) int {
	if a > b {
		return a
	}
	return b
}

// orientImage applies an EXIF orientation (1 to 8), so the result displays upright.
func orientImage(src *image.RGBA, o int) *image.RGBA {
	if o < 2 || o > 8 {
		return src
	}
	w, h := src.Rect.Dx(), src.Rect.Dy()
	dw, dh := w, h
	if o >= 5 {
		dw, dh = h, w
	}
	dst := image.NewRGBA(image.Rect(0, 0, dw, dh))
	for y := 0; y < dh; y++ {
		for x := 0; x < dw; x++ {
			var sx, sy int
			switch o {
			case 2: // mirrored
				sx, sy = w-1-x, y
			case 3: // rotated 180
				sx, sy = w-1-x, h-1-y
			case 4: // flipped
				sx, sy = x, h-1-y
			case 5: // transposed
				sx, sy = y, x
			case 6: // needs 90 clockwise
				sx, sy = y, h-1-x
			case 7: // transversed
				sx, sy = w-1-y, h-1-x
			case 8: // needs 90 counter-clockwise
				sx, sy = w-1-y, x
			}
			si := sy*src.Stride + sx*4
			di := y*dst.Stride + x*4
			copy(dst.Pix[di:di+4], src.Pix[si:si+4])
		}
	}
	return dst
}
