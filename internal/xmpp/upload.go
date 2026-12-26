// SPDX-License-Identifier: AGPL-3.0-or-later

package xmpp

import (
	"context"
	"errors"
	"mime"
	"net/http"
	"net/url"
	"os"
	"path"
	"strconv"
	"strings"
	"time"

	"homewren/internal/herr"
	"homewren/internal/media"
	"homewren/internal/store"
)

// HTTP upload (XEP-0363) over the HFCP HTTPS API: a slot is a random
// capability URL, /v1/xmpp-upload/{slot}/{name}. Its PUT stores an ordinary
// HFCP file (content-addressed, owned by the uploader), and a message whose
// body is that URL becomes an HFCP msg.file. Files sent from HFCP apps reach
// XMPP clients as links of the same kind, with an OOB element (XEP-0066).
// Like every XMPP server's, the GET link works without a token: anyone given
// the link can fetch the file, until it is garbage-collected.

const (
	uploadPath = "/v1/xmpp-upload/"
	slotTTL    = 10 * time.Minute
)

func (ss *session) uploadIQ(iq, q *Element) {
	s := ss.srv
	switch q.NS() + " " + q.Name() {
	case nsDiscoI + " query":
		ss.result(iq, features(E(nsDiscoI, "query").Add(identity("store", "file", "HTTP File Upload")), nsDiscoI, nsUpload).Add(
			E(nsData, "x", "type", "result").Add(
				E(nsData, "field", "var", "FORM_TYPE", "type", "hidden").Add(E(nsData, "value").T(nsUpload)),
				E(nsData, "field", "var", "max-file-size").Add(E(nsData, "value").T(itoa(s.cfg.UploadMax))))))
	case nsDiscoIt + " query":
		ss.result(iq, E(nsDiscoIt, "query"))
	case nsUpload + " request":
		if iq.Get("type") != "get" {
			ss.iqErr(iq, "modify", "bad-request", "")
			return
		}
		size, err := strconv.ParseInt(q.Get("size"), 10, 64)
		if err != nil || size <= 0 {
			ss.iqErr(iq, "modify", "bad-request", "size is required")
			return
		}
		if size > s.cfg.UploadMax {
			e := iqError(iq, "modify", "not-acceptable", "file too large")
			e.Set("to", ss.full)
			e.Child(nsClient, "error").Add(E(nsUpload, "file-too-large").Add(E(nsUpload, "max-file-size").T(itoa(s.cfg.UploadMax))))
			ss.send(e)
			return
		}
		name := cleanName(q.Get("filename"))
		ctype := q.Get("content-type")
		if ctype == "" {
			ctype = mime.TypeByExtension(path.Ext(name))
		}
		if ctype == "" {
			ctype = "application/octet-stream"
		}
		slot := randID(24)
		exp := time.Now().Add(slotTTL)
		uid := ss.user.ID
		if err := s.st.CreateXMPPSlot(ss.ctx, store.XMPPUpload{Slot: slot, UserID: &uid, Name: name, Size: size, Mime: ctype, Expires: &exp}); err != nil {
			ss.iqErr(iq, "wait", "internal-server-error", "")
			return
		}
		u := s.slotURL(slot, name)
		ss.result(iq, E(nsUpload, "slot").Add(E(nsUpload, "put", "url", u), E(nsUpload, "get", "url", u)))
	default:
		ss.iqErr(iq, "cancel", "service-unavailable", "")
	}
}

func cleanName(n string) string {
	n = path.Base(strings.ReplaceAll(n, "\\", "/"))
	n = strings.Map(func(r rune) rune {
		if r < 0x20 || r == 0x7f {
			return -1
		}
		return r
	}, n)
	if n == "" || n == "." || n == "/" {
		n = "file"
	}
	if r := []rune(n); len(r) > 200 {
		n = string(r[len(r)-200:])
	}
	return n
}

func (s *Server) slotURL(slot, name string) string {
	return strings.TrimRight(s.cfg.PublicURL, "/") + uploadPath + slot + "/" + url.PathEscape(name)
}

// fileLink returns a download link for an HFCP file, recording it once.
func (s *Server) fileLink(ctx context.Context, f store.FileRef) string {
	if f.Blocked { // not for this viewer (spec §6.15)
		return ""
	}
	name := f.Name
	if name == "" {
		name = "file"
		if exts, _ := mime.ExtensionsByType(f.Mime); len(exts) > 0 {
			name += exts[0]
		}
	}
	name = cleanName(name)
	slot := "f" + s.mac("file", f.ID, name)
	if _, ok := s.links.Load(slot); !ok {
		if err := s.st.XMPPLink(ctx, slot, f.ID, name, f.Mime, f.Size); err != nil {
			logf("file link: %v", err)
			return ""
		}
		s.links.Store(slot, true)
	}
	return s.slotURL(slot, name)
}

// uploadedFile recognises a message that is just one of our upload links
// (body and/or OOB URL), and returns it as an HFCP file.
func (ss *session) uploadedFile(el *Element, body string) *store.FileRef {
	u := strings.TrimSpace(body)
	if oob := el.Child(nsOOB, "x"); oob != nil && (u == "" || u == strings.TrimSpace(oob.ChildText(nsOOB, "url"))) {
		u = strings.TrimSpace(oob.ChildText(nsOOB, "url"))
	}
	prefix := strings.TrimRight(ss.srv.cfg.PublicURL, "/") + uploadPath
	if !strings.HasPrefix(u, prefix) || strings.ContainsAny(u, " \n") {
		return nil
	}
	slot, _, _ := strings.Cut(strings.TrimPrefix(u, prefix), "/")
	up, err := ss.srv.st.XMPPSlot(ss.ctx, slot)
	if err != nil || up.FileID == nil {
		return nil
	}
	return &store.FileRef{ID: *up.FileID, Name: up.Name}
}

// UploadHandler serves PUT and GET /v1/xmpp-upload/{slot}/{name}. Mount it
// on the API server, behind its TLS and third-party checks.
func (s *Server) UploadHandler() http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		slot := r.PathValue("slot")
		up, err := s.st.XMPPSlot(r.Context(), slot)
		if err != nil {
			herr.Write(w, herr.NotFoundf("no such file"))
			return
		}
		switch r.Method {
		case http.MethodPut:
			s.put(w, r, up)
		case http.MethodGet, http.MethodHead:
			s.get(w, r, up)
		default:
			herr.Write(w, herr.BadRequestf("method not allowed"))
		}
	})
}

func (s *Server) put(w http.ResponseWriter, r *http.Request, up *store.XMPPUpload) {
	if up.FileID != nil || up.UserID == nil {
		herr.Write(w, herr.Forbiddenf("this slot was already used"))
		return
	}
	if up.Expires != nil && time.Now().After(*up.Expires) {
		herr.Write(w, herr.Forbiddenf("this slot has expired"))
		return
	}
	if r.ContentLength != up.Size {
		herr.Write(w, herr.BadRequestf("Content-Length must match the requested size"))
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, up.Size)
	ctype := r.Header.Get("Content-Type")
	if ctype == "" {
		ctype = up.Mime
	}
	info, err := s.disk.Save(r.Body, ctype, up.Size)
	if errors.Is(err, media.ErrTooLarge) {
		herr.Write(w, herr.New(herr.UploadSize, "file too large"))
		return
	}
	if err != nil {
		herr.Write(w, herr.BadRequestf("upload failed"))
		return
	}
	defer s.disk.Keep(info.ID)
	if err := s.st.RecordUpload(r.Context(), *up.UserID, info); err != nil {
		herr.Write(w, err)
		return
	}
	if ok, err := s.st.FillXMPPSlot(r.Context(), up.Slot, info.ID); err != nil || !ok {
		herr.Write(w, herr.Forbiddenf("this slot was already used"))
		return
	}
	w.WriteHeader(http.StatusCreated)
}

func (s *Server) get(w http.ResponseWriter, r *http.Request, up *store.XMPPUpload) {
	if up.FileID == nil {
		herr.Write(w, herr.NotFoundf("no such file"))
		return
	}
	info, ok, err := s.st.FileInfo(r.Context(), *up.FileID)
	if err != nil || !ok {
		herr.Write(w, herr.NotFoundf("no such file"))
		return
	}
	f, err := os.Open(s.disk.Path(info.ID))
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
	if strings.HasPrefix(info.Mime, "image/") {
		h.Set("Content-Disposition", "inline")
	} else {
		h.Set("Content-Disposition", "attachment")
	}
	http.ServeContent(w, r, "", time.Time{}, f)
}
