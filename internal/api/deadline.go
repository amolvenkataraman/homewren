// SPDX-License-Identifier: AGPL-3.0-or-later

package api

import (
	"io"
	"net/http"
	"strings"
	"time"
)

// Body read deadlines (fix-soon: timeouts). hcpd has no server-wide
// ReadTimeout, because the WebSocket and the long-poll stay open for minutes.
// Instead each request that carries a body must deliver it in time: a slow
// sender can't hold a connection and a goroutine for ever. Once the body has
// been read the deadline is lifted, so a handler that then waits (open-chat
// for a bridge) isn't cut off.
var (
	BodyReadTimeout   = 30 * time.Second // JSON and other small bodies
	UploadReadTimeout = 10 * time.Minute // files: POST /media, /fed/media, XMPP uploads, imports
)

// bodyDeadline sets the read deadline for r's body, if it has one. GETs
// (the long-poll, downloads) and the WebSocket are exempt.
func bodyDeadline(w http.ResponseWriter, r *http.Request) {
	if r.Method == http.MethodGet || r.Method == http.MethodHead || r.Method == http.MethodOptions || r.Body == nil || r.Body == http.NoBody {
		return
	}
	d := BodyReadTimeout
	switch p := r.URL.Path; {
	case p == "/v1/media", p == "/v1/fed/media", strings.HasPrefix(p, "/v1/xmpp-upload/"), strings.HasSuffix(p, "/import"):
		d = UploadReadTimeout
	}
	rc := http.NewResponseController(w)
	if rc.SetReadDeadline(time.Now().Add(d)) != nil {
		return // not supported by this writer (tests' recorders)
	}
	r.Body = &deadlineBody{ReadCloser: r.Body, rc: rc}
}

// deadlineBody lifts the read deadline once the body has been read to the end.
type deadlineBody struct {
	io.ReadCloser
	rc   *http.ResponseController
	done bool
}

func (b *deadlineBody) Read(p []byte) (int, error) {
	n, err := b.ReadCloser.Read(p)
	if err == io.EOF && !b.done {
		// Complete: lift it. On any other error (the deadline itself) keep
		// it, so net/http's discard of the rest fails fast and the
		// connection closes.
		b.done = true
		b.rc.SetReadDeadline(time.Time{})
	}
	return n, err
}
