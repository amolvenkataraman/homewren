// SPDX-License-Identifier: AGPL-3.0-or-later

package api

import (
	"context"
	"errors"
	"log"
	"net/http"
	"os"
	"strings"
	"time"

	"homewren/internal/auth"
	"homewren/internal/herr"
	"homewren/internal/ids"
	"homewren/internal/media"
)

// upload: POST /v1/media with the raw bytes (spec §6.6).
func (s *Server) upload(w http.ResponseWriter, r *http.Request) {
	if r.ContentLength > s.cfg.UploadMax {
		herr.Write(w, herr.New(herr.UploadSize, "file too large"))
		return
	}
	uid := principal(r).User.ID
	if err := s.checkQuota(r.Context(), uid, r.ContentLength); err != nil {
		herr.Write(w, err)
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, s.cfg.UploadMax)
	info, err := s.disk.Save(r.Body, r.Header.Get("Content-Type"), s.cfg.UploadMax)
	if errors.Is(err, media.ErrTooLarge) {
		herr.Write(w, herr.New(herr.UploadSize, "file too large"))
		return
	}
	if errors.Is(err, media.ErrEmpty) {
		herr.Write(w, herr.BadRequestf("empty upload"))
		return
	}
	if err != nil {
		herr.Write(w, err)
		return
	}
	if err := s.checkQuota(r.Context(), uid, info.Size, info.ID); err != nil {
		s.dropUnrecorded(r.Context(), info.ID)
		herr.Write(w, err)
		return
	}
	defer s.disk.Keep(info.ID)
	if err := s.st.RecordUpload(r.Context(), uid, info); err != nil {
		herr.Write(w, err)
		return
	}
	writeJSON(w, 200, info)
}

// dropUnrecorded ends the Save of a file that was refused, and removes it
// unless someone already holds the same content, or is uploading it now.
func (s *Server) dropUnrecorded(ctx context.Context, id string) {
	err := s.disk.Discard(id, func() bool {
		_, have, err := s.st.FileInfo(ctx, id)
		return have || err != nil // when in doubt it stays
	})
	if err != nil {
		log.Printf("media: removing %s: %v", id, err)
	}
}

// download: GET /v1/media/{id} with a bearer token or a signed URL;
// ?variant=thumb gives the thumbnail (spec §6.6).
func (s *Server) download(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	if !ids.ValidFile(id) {
		herr.Write(w, herr.NotFoundf("no such file"))
		return
	}
	q := r.URL.Query()
	variant := q.Get("variant")
	if variant != "" && variant != media.VariantThumb {
		herr.Write(w, herr.BadRequestf("unknown variant"))
		return
	}
	allowed := false
	if q.Get("sig") != "" {
		allowed = s.st.Signer.Verify(id, q, time.Now())
		if !allowed && auth.BearerToken(r) == "" {
			herr.Write(w, herr.Forbiddenf("bad or expired link"))
			return
		}
	}
	if !allowed {
		p, err := auth.Resolve(r.Context(), s.st, auth.BearerToken(r))
		if err != nil {
			herr.Write(w, err)
			return
		}
		if allowed, err = s.st.CanReadFile(r.Context(), p.User.ID, id); err != nil {
			herr.Write(w, err)
			return
		}
	}
	if !allowed {
		herr.Write(w, herr.NotFoundf("no such file"))
		return
	}
	info, ok, err := s.st.FileInfo(r.Context(), id)
	if err != nil {
		herr.Write(w, err)
		return
	}
	if !ok {
		herr.Write(w, herr.NotFoundf("no such file"))
		return
	}
	if variant == media.VariantThumb {
		s.serveThumb(w, r, id, info.Mime)
		return
	}
	f, err := os.Open(s.disk.Path(id))
	if err != nil {
		herr.Write(w, herr.NotFoundf("no such file"))
		return
	}
	defer f.Close()
	h := w.Header()
	h.Set("Content-Type", info.Mime)
	h.Set("Cache-Control", "private, max-age=31536000, immutable")
	h.Set("X-Content-Type-Options", "nosniff")
	h.Set("Content-Security-Policy", "sandbox; default-src 'none'")
	if strings.HasPrefix(info.Mime, "image/") || strings.HasPrefix(info.Mime, "video/") || strings.HasPrefix(info.Mime, "audio/") {
		h.Set("Content-Disposition", "inline")
	} else {
		h.Set("Content-Disposition", "attachment")
	}
	http.ServeContent(w, r, "", time.Time{}, f)
}

// serveThumb serves the thumbnail of an authorized file, making it on first request.
func (s *Server) serveThumb(w http.ResponseWriter, r *http.Request, id, mime string) {
	path, ctype, err := s.disk.Thumb(id, mime)
	if errors.Is(err, media.ErrNoThumb) || errors.Is(err, os.ErrNotExist) {
		herr.Write(w, herr.NotFoundf("no thumbnail"))
		return
	}
	if err != nil {
		herr.Write(w, err)
		return
	}
	f, err := os.Open(path)
	if err != nil {
		herr.Write(w, herr.NotFoundf("no thumbnail"))
		return
	}
	defer f.Close()
	h := w.Header()
	h.Set("Content-Type", ctype)
	h.Set("Cache-Control", "private, max-age=86400")
	h.Set("X-Content-Type-Options", "nosniff")
	h.Set("Content-Security-Policy", "sandbox; default-src 'none'")
	h.Set("Content-Disposition", "inline")
	http.ServeContent(w, r, "", time.Time{}, f)
}
