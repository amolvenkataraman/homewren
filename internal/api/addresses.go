// SPDX-License-Identifier: AGPL-3.0-or-later

package api

import (
	"context"
	"net/http"
	"net/url"
	"slices"
	"strings"

	"homewren/internal/config"
	"homewren/internal/fed"
	"homewren/internal/herr"
	"homewren/internal/localaccess"
)

// Local access (spec §4.1): the server at its LAN and VPN addresses, for
// when the internet is down.

type localListenerKey struct{}

// EnableLocal turns on local access.
func (s *Server) EnableLocal(a *localaccess.Access) { s.local = a }

// LocalHandler serves the API on homewren's own local TLS listener.
func (s *Server) LocalHandler() http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		s.ServeHTTP(w, r.WithContext(context.WithValue(r.Context(), localListenerKey{}, true)))
	})
}

// onLocal: the request came in on the local TLS listener.
func onLocal(r *http.Request) bool { return r.Context().Value(localListenerKey{}) != nil }

// Fingerprint is the server key's fingerprint, which people compare (§4.1).
func (s *Server) Fingerprint(ctx context.Context) (string, error) {
	id, err := s.tlsIdentity(ctx)
	if err != nil {
		return "", err
	}
	return fed.Fingerprint(id.Pub), nil
}

// publicOrigin is the address others reach the server at, "" when there is none.
func (s *Server) publicOrigin() string {
	if !strings.HasPrefix(s.cfg.PublicURL, "https://") || config.LoopbackURL(s.cfg.PublicURL) {
		return ""
	}
	return s.cfg.PublicURL
}

// addresses is GET /v1/addresses. It needs a person's token: the addresses
// describe the inside of someone's home (never in discovery).
func (s *Server) addresses(w http.ResponseWriter, r *http.Request) {
	id, err := s.tlsIdentity(r.Context())
	if err != nil {
		herr.Write(w, err)
		return
	}
	out := struct {
		Key         string                `json:"key"`
		Fingerprint string                `json:"fingerprint"`
		Public      *string               `json:"public"`
		API         string                `json:"api"` // what file URLs begin with, also without a public address
		Addresses   []localaccess.Address `json:"addresses"`
	}{Key: fed.KeyString(id.Pub), Fingerprint: fed.Fingerprint(id.Pub), API: s.cfg.PublicURL + "/v1", Addresses: s.local.Addresses()}
	if p := s.publicOrigin(); p != "" {
		out.Public = &p
	}
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, 200, out)
}

// apiFor is discovery's `api`: normally under the public URL, and on a local
// address one that works there (spec §4.1). It only ever repeats the address
// the client itself used.
func (s *Server) apiFor(r *http.Request) string {
	host := r.Host
	if u, err := url.Parse("https://" + host); err != nil || host == "" || u.Host != host || u.User != nil {
		return s.cfg.PublicURL + "/v1"
	}
	if onLocal(r) {
		return "https://" + strings.ToLower(host) + "/v1"
	}
	if s.local != nil {
		u, _ := url.Parse("https://" + host)
		p, err := url.Parse(s.cfg.PublicURL)
		if err == nil && u.Port() != p.Port() && strings.EqualFold(u.Hostname(), p.Hostname()) && slices.Contains(s.local.PublicPorts(), u.Port()) {
			return "https://" + strings.ToLower(host) + strings.TrimRight(p.Path, "/") + "/v1"
		}
	}
	return s.cfg.PublicURL + "/v1"
}
