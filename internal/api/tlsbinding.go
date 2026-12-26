// SPDX-License-Identifier: AGPL-3.0-or-later

package api

import (
	"context"
	"log"
	"net/http"
	"strings"
	"sync"
	"time"

	"homewren/internal/fed"
	"homewren/internal/herr"
	"homewren/internal/tlsbind"
)

// tlsBinder holds what GET /tls-binding needs: the server's long-term key
// (the federation key, made on first use whether or not federation is on)
// and the operator's proxy certificates' pins.
type tlsBinder struct {
	mu   sync.Mutex
	id   *fed.Identity // nil until first used
	pins tlsbind.Pins
	warn sync.Once
}

// tlsIdentity loads the key once. The caller hanging up doesn't stop that,
// and a failure isn't kept: the next caller tries again.
func (s *Server) tlsIdentity(ctx context.Context) (*fed.Identity, error) {
	if s.fed != nil {
		return s.fed.Identity(), nil
	}
	b := &s.tlsBind
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.id != nil {
		return b.id, nil
	}
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Second)
	defer cancel()
	seed, err := s.st.Secret(ctx, "fed_key", fed.NewSeed)
	if err != nil {
		return nil, err
	}
	b.id, err = fed.IdentityFromSeed(seed)
	return b.id, err
}

// tlsBinding is GET /v1/tls-binding (spec §5.4): a statement, signed with the
// server's key, of where this connection's TLS ended. Apps compare it with
// what they see to tell whether a third party decrypted the traffic.
func (s *Server) tlsBinding(w http.ResponseWriter, r *http.Request) {
	id, err := s.tlsIdentity(r.Context())
	if err != nil {
		herr.Write(w, err)
		return
	}
	pub := id.Pub
	st := tlsbind.Statement{V: 1, Key: fed.KeyString(pub), Fingerprint: fed.Fingerprint(pub), Host: strings.ToLower(r.Host), Time: time.Now().Unix(), SPKI: []string{}}
	if n := r.URL.Query().Get("nonce"); n != "" {
		if !tlsbind.ValidNonce(n) {
			herr.Write(w, herr.BadRequestf("nonce must be 16 to 64 base64url characters"))
			return
		}
		st.Nonce = n
	}
	switch {
	case r.TLS != nil:
		st.TLS, st.Binding = tlsbind.AtServer, tlsbind.Binding(r.TLS)
		if onLocal(r) {
			st.SPKI, _ = s.local.Pins()
		} else if s.cfg.TLSCert != "" {
			st.SPKI, _ = s.tlsBind.pins.Of([]string{s.cfg.TLSCert})
		}
	case s.cfg.Insecure && !s.secure(r):
		st.TLS = tlsbind.None
	default:
		st.TLS = tlsbind.AtProxy
		pins, errs := s.tlsBind.pins.Of(s.cfg.TLSProxyCerts)
		switch {
		case len(errs) > 0:
			s.tlsBind.warn.Do(func() {
				log.Printf("HOMEWREN_TLS_PROXY_CERT: %v (apps can't compare the proxy's key, and show TLS as ending before the server: red)", errs[0])
			})
		case len(pins) == 0:
			s.tlsBind.warn.Do(func() {
				log.Printf("HOMEWREN_TLS_PROXY_CERT isn't set: apps can't compare the proxy's key, and show TLS as ending before the server (red). Set it to the proxy's certificate files (spec §5.4)")
			})
		}
		if pins != nil {
			st.SPKI = pins
		}
	}
	st.Sign(id.Priv)
	// Per connection: never cached (a cached copy carries another session's binding).
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, 200, st)
}

// Proxy pin states for discovery's tls.proxy_pins (spec §5.4).
const (
	ProxyPinsOK         = "ok"
	ProxyPinsMissing    = "missing"    // HOMEWREN_TLS_PROXY_CERT isn't set
	ProxyPinsUnreadable = "unreadable" // set, but a file can't be read or parsed
)

// ProxyPinState says whether GET /tls-binding can pin the proxy's key: ""
// when homewren terminates TLS itself or runs in test mode, otherwise ok,
// missing or unreadable (with the error). Without pins every app's lock is
// red, so homewren checks this at startup and discovery reports it, letting the
// apps say why.
func (s *Server) ProxyPinState() (string, error) {
	if s.cfg.TLSCert != "" || len(s.cfg.TrustedProxies) == 0 {
		return "", nil
	}
	if s.cfg.Insecure && len(s.cfg.TLSProxyCerts) == 0 {
		return "", nil
	}
	pins, errs := s.tlsBind.pins.Of(s.cfg.TLSProxyCerts)
	switch {
	case len(errs) > 0:
		return ProxyPinsUnreadable, errs[0]
	case len(pins) == 0:
		return ProxyPinsMissing, nil
	}
	return ProxyPinsOK, nil
}
