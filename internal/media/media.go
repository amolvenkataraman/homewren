// SPDX-License-Identifier: AGPL-3.0-or-later

// Package media stores uploaded files on disk by SHA-256, and signs download URLs.
package media

import (
	"bytes"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"image"
	_ "image/gif"
	_ "image/jpeg"
	_ "image/png"
	"io"
	"mime"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	_ "golang.org/x/image/webp"
)

// Info describes a stored file.
type Info struct {
	ID   string `json:"id"`
	Mime string `json:"mime"`
	Size int64  `json:"size"`
	W    *int   `json:"w,omitempty"`
	H    *int   `json:"h,omitempty"`
}

// Disk is content-addressed storage under dir/media/ab/cd/<sha256>, with
// thumbnails under dir/thumbs/ab/cd/<sha256>.jpg or .png.
type Disk struct {
	dir    string
	mu     sync.Mutex     // between an upload finding its file stored and removing it
	held   map[string]int // files saved whose callers haven't said Keep or Discard yet
	thumbs thumbState
}

func NewDisk(dataDir string) (*Disk, error) {
	d := &Disk{dir: dataDir, held: map[string]int{}}
	d.thumbs.inflight = map[string]*thumbCall{}
	d.thumbs.slots = make(chan struct{}, 2)
	for _, sub := range []string{"media", "thumbs", "tmp", "recordings"} {
		if err := os.MkdirAll(filepath.Join(dataDir, sub), 0o750); err != nil {
			return nil, err
		}
	}
	return d, nil
}

// Path returns where a file with this id lives. id must be validated first.
func (d *Disk) Path(id string) string {
	h := strings.TrimPrefix(id, "sha256:")
	return filepath.Join(d.dir, "media", h[0:2], h[2:4], h)
}

// RecordingPath is where a call recording grows until it is finished and
// saved like any file.
func (d *Disk) RecordingPath(id string) string {
	return filepath.Join(d.dir, "recordings", id+".ogg")
}

// ErrTooLarge is returned when the body exceeds the limit; ErrEmpty when there is no body.
var (
	ErrTooLarge = errors.New("file too large")
	ErrEmpty    = errors.New("empty upload")
)

// hold notes that a caller is saving these bytes, and marks them as just
// uploaded if they are stored already, so that RemoveOld leaves them.
func (d *Disk) hold(id string) bool {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.held[id]++
	path := d.Path(id)
	now := time.Now()
	return os.Chtimes(path, now, now) == nil
}

func (d *Disk) release(id string) (last bool) {
	if d.held[id]--; d.held[id] > 0 {
		return false
	}
	delete(d.held, id)
	return true
}

// Keep ends a Save whose file stays.
func (d *Disk) Keep(id string) {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.release(id)
}

// Discard ends a Save whose file was refused, and removes the file unless
// someone else is saving the same bytes right now (they decide then) or
// recorded says that someone already has them.
func (d *Disk) Discard(id string, recorded func() bool) error {
	d.mu.Lock()
	defer d.mu.Unlock()
	if !d.release(id) || recorded() {
		return nil
	}
	return d.Remove(id)
}

// RemoveOld removes a file that nothing refers to any more, unless the same
// bytes were uploaded again within age.
func (d *Disk) RemoveOld(id string, age time.Duration) error {
	d.mu.Lock()
	defer d.mu.Unlock()
	if st, err := os.Stat(d.Path(id)); err == nil && time.Since(st.ModTime()) < age {
		return nil
	}
	return d.Remove(id)
}

// IDOf is the id of these bytes.
func IDOf(b []byte) string {
	h := sha256.Sum256(b)
	return "sha256:" + hex.EncodeToString(h[:])
}

// Save streams r to a temp file while hashing, then renames it into place.
// The same bytes always give the same id. After a Save without an error the
// caller says what becomes of the file, once that is settled: Keep or Discard.
func (d *Disk) Save(r io.Reader, declared string, max int64) (saved Info, err error) {
	tmp, err := os.CreateTemp(filepath.Join(d.dir, "tmp"), "up-*")
	if err != nil {
		return Info{}, err
	}
	defer os.Remove(tmp.Name())
	defer tmp.Close()

	h := sha256.New()
	head := &capped{max: 512}
	n, err := io.Copy(io.MultiWriter(tmp, h, head), io.LimitReader(r, max+1))
	if err != nil {
		var mbe *http.MaxBytesError
		if errors.As(err, &mbe) {
			return Info{}, ErrTooLarge
		}
		return Info{}, err
	}
	if n > max {
		return Info{}, ErrTooLarge
	}
	if n == 0 {
		return Info{}, ErrEmpty
	}
	info := Info{ID: "sha256:" + hex.EncodeToString(h.Sum(nil)), Size: n, Mime: pickMime(head.Bytes(), declared)}
	if strings.HasPrefix(info.Mime, "image/") {
		if _, err := tmp.Seek(0, io.SeekStart); err == nil {
			if cfg, format, err := image.DecodeConfig(tmp); err == nil && cfg.Width > 0 && cfg.Height > 0 {
				w, h := cfg.Width, cfg.Height
				if format == "jpeg" {
					// Record the displayed size: orientations 5 to 8 swap the sides.
					if _, err := tmp.Seek(0, io.SeekStart); err == nil && Orientation(tmp) >= 5 {
						w, h = h, w
					}
				}
				info.W, info.H = &w, &h
			}
		}
	}
	if d.hold(info.ID) {
		return info, nil // already stored
	}
	defer func() {
		if err != nil {
			d.Keep(info.ID) // the caller gets no file to decide about
		}
	}()
	dst := d.Path(info.ID)
	if err := os.MkdirAll(filepath.Dir(dst), 0o750); err != nil {
		return Info{}, err
	}
	if err := tmp.Sync(); err != nil {
		return Info{}, err
	}
	if err := tmp.Close(); err != nil {
		return Info{}, err
	}
	return info, os.Rename(tmp.Name(), dst)
}

// Remove deletes a stored file and its thumbnail.
func (d *Disk) Remove(id string) error {
	terr := d.removeThumb(id)
	err := os.Remove(d.Path(id))
	if errors.Is(err, os.ErrNotExist) {
		err = nil
	}
	if err == nil {
		err = terr
	}
	return err
}

// pickMime sniffs the content and trusts the declared type only if the sniff
// is inconclusive and the declared type can't be rendered as active content.
func pickMime(head []byte, declared string) string {
	sniffed, _, _ := mime.ParseMediaType(http.DetectContentType(head))
	decl, _, _ := mime.ParseMediaType(declared)
	if decl == "" || decl == sniffed {
		return sniffed
	}
	if sniffed == "application/ogg" && (decl == "audio/ogg" || decl == "video/ogg") {
		return decl // the container alone doesn't say; sound is played by its type
	}
	if sniffed == "application/octet-stream" || sniffed == "text/plain" {
		if strings.Contains(decl, "html") || strings.Contains(decl, "xml") || strings.Contains(decl, "javascript") || strings.HasPrefix(decl, "image/") {
			return sniffed
		}
		return decl
	}
	return sniffed
}

type capped struct {
	buf bytes.Buffer
	max int
}

func (c *capped) Write(p []byte) (int, error) {
	if room := c.max - c.buf.Len(); room > 0 {
		if len(p) < room {
			room = len(p)
		}
		c.buf.Write(p[:room])
	}
	return len(p), nil
}
func (c *capped) Bytes() []byte { return c.buf.Bytes() }

// Signer makes and checks signed download URLs, so a browser <img> can load
// a file without a bearer token. Expiry is rounded to 6-hour windows so URLs
// stay stable (and cacheable) for a while.
type Signer struct {
	key  []byte
	base string
}

const window = 6 * time.Hour

func NewSigner(key []byte, publicURL string) *Signer {
	return &Signer{key: key, base: strings.TrimRight(publicURL, "/")}
}

// VariantThumb is the thumbnail variant of a file ("" is the original).
const VariantThumb = "thumb"

// mac covers the file id, the variant, the user and the expiry.
func (s *Signer) mac(id, variant, user string, exp int64) string {
	m := hmac.New(sha256.New, s.key)
	fmt.Fprintf(m, "%s|%s|%s|%d", id, variant, user, exp)
	return hex.EncodeToString(m.Sum(nil)[:16])
}

// URL returns an absolute signed URL for the original file, valid 6 to 12 hours from now.
func (s *Signer) URL(id, user string, now time.Time) string {
	return s.signed(id, "", user, now)
}

// ThumbURL returns an absolute signed URL for id's thumbnail (?variant=thumb).
func (s *Signer) ThumbURL(id, user string, now time.Time) string {
	return s.signed(id, VariantThumb, user, now)
}

func (s *Signer) signed(id, variant, user string, now time.Time) string {
	exp := (now.Unix()/int64(window.Seconds()) + 2) * int64(window.Seconds())
	v := url.Values{"u": {user}, "exp": {strconv.FormatInt(exp, 10)}, "sig": {s.mac(id, variant, user, exp)}}
	q := v.Encode()
	if variant != "" {
		q = "variant=" + url.QueryEscape(variant) + "&" + q
	}
	return s.base + "/v1/media/" + id + "?" + q
}

// Verify checks a signed request's query values. The variant comes from the
// query too, so a thumbnail signature doesn't open the original or the reverse.
func (s *Signer) Verify(id string, q url.Values, now time.Time) bool {
	exp, err := strconv.ParseInt(q.Get("exp"), 10, 64)
	if err != nil || now.Unix() > exp {
		return false
	}
	return hmac.Equal([]byte(q.Get("sig")), []byte(s.mac(id, q.Get("variant"), q.Get("u"), exp)))
}
