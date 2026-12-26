// SPDX-License-Identifier: AGPL-3.0-or-later

package api

import (
	"errors"
	"log"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"

	"homewren/internal/herr"
	"homewren/internal/thirdparty"
)

// checkThirdParty refuses a request from a web client served by a refused
// third party (it could change the code that reads messages). Proxy headers
// are noted only on authenticated requests (noteProxy).
func (s *Server) checkThirdParty(r *http.Request) *herr.Error {
	if o := r.Header.Get("Origin"); o != "" && o != "null" {
		var tp *thirdparty.Error
		if err := thirdparty.CheckURL(o, "accept requests from a web client served by"); errors.As(err, &tp) {
			return herr.New(herr.TransportThirdParty, tp.Error()+". Host the web client yourself")
		}
	}
	return nil
}

// noteProxy notes a third-party proxy or tunnel in front of the server,
// seen in an authenticated request's headers. It is allowed (the operator
// chose it), but it terminated TLS, so it can read every message: clients
// show it red (spec §5.4). Anyone can send such headers, so a sighting
// counts only from a signed-in device, and the warning needs two devices,
// or one device repeatedly, within the window. It only ever adds a warning.
func (s *Server) noteProxy(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if p := thirdparty.DetectProxy(r.Header); p.Name != "" {
			if pr := principal(r); pr != nil && pr.DeviceID != "" {
				s.proxies.saw(p, pr.DeviceID, time.Now(), func(c *proxySighting) {
					old := s.proxySeen.Load()
					if old == nil || old.provider != c.provider || time.Since(old.at) > proxyExpiry {
						log.Printf("third parties: requests arrive through %s (seen: %s), which terminates TLS and can read every message (shown red to clients, spec §5.4)",
							c.provider, strings.Join(c.headers, ", "))
					}
					s.proxySeen.Store(c)
				})
			}
		}
		next(w, r)
	}
}

// proxySighting is the last third-party proxy seen in front of the server.
// It is reported until proxyExpiry passes without another request through it,
// so a removed proxy (or one stray test request) stops warning people.
type proxySighting struct {
	provider string
	headers  []string // the request headers that showed it, e.g. Cf-Ray
	at       time.Time
}

const (
	proxyExpiry  = time.Hour
	proxyRefresh = time.Minute
	// proxyRepeat sightings from one device, at least proxySpan apart from
	// first to last, count like two devices: one person behind a real
	// proxy, using one device all day.
	proxyRepeat = 3
	proxySpan   = time.Minute
)

// proxyTracker counts authenticated sightings per provider and device.
type proxyTracker struct {
	mu   sync.Mutex
	seen map[string]map[string]*deviceSightings // provider -> device -> sightings
}

type deviceSightings struct {
	first, last time.Time
	n           int
}

// saw records one sighting, and calls confirm with the sighting to report
// once two devices, or one device repeatedly, saw the provider within the
// window (at most once a proxyRefresh).
func (t *proxyTracker) saw(p thirdparty.Proxy, device string, now time.Time, confirm func(*proxySighting)) {
	t.mu.Lock()
	if t.seen == nil {
		t.seen = map[string]map[string]*deviceSightings{}
	}
	devs := t.seen[p.Name]
	if devs == nil {
		devs = map[string]*deviceSightings{}
		t.seen[p.Name] = devs
	}
	for id, d := range devs {
		if now.Sub(d.last) > proxyExpiry {
			delete(devs, id)
		}
	}
	d := devs[device]
	if d == nil {
		if len(devs) >= 1000 {
			t.mu.Unlock()
			return
		}
		d = &deviceSightings{first: now}
		devs[device] = d
	}
	if now.Sub(d.last) < proxyRefresh/6 && d.n > 0 {
		// Many requests at once are one sighting.
		d.last = now
		t.mu.Unlock()
		return
	}
	d.n++
	d.last = now
	ok := len(devs) >= 2 || (d.n >= proxyRepeat && now.Sub(d.first) >= proxySpan)
	t.mu.Unlock()
	if ok {
		confirm(&proxySighting{provider: p.Name, headers: p.Headers, at: now})
	}
}

// ProxyCategory is the list category a detected proxy is reported under:
// whatever its provider, it terminated TLS.
const ProxyCategory = "cloud-decrypting"

// Warning is a third party the operator chose, shown to people (spec §5.4).
type Warning struct {
	About    string   `json:"about"`            // server, media, push, peer or proxy
	Host     string   `json:"host,omitempty"`   // the configured host, e.g. house.tail0c3a.ts.net
	Listed   string   `json:"listed,omitempty"` // the list entry it falls under, e.g. ts.net
	Provider string   `json:"provider,omitempty"`
	Category string   `json:"category"`
	Level    string   `json:"level"`              // middleman (sees metadata) or compromised (decrypts)
	Detected []string `json:"detected,omitempty"` // for a proxy: the request headers that showed it
	Why      string   `json:"why"`
}

// listWarning is the warning for a host on a warn-category list entry.
func listWarning(about, host string, e thirdparty.Entry) Warning {
	return Warning{About: about, Host: host, Listed: e.Host, Category: e.Category, Level: e.Level, Why: thirdparty.Categories()[e.Category].Why}
}

// proxyWhy says what a detected proxy means.
func proxyWhy(provider string, headers []string, what string) string {
	return what + " " + provider + ", which terminates TLS in front of it and can read every message (seen in the request headers " +
		strings.Join(headers, ", ") + "). The operator chose it; it is allowed, but it is not secure."
}

func (s *Server) thirdPartyWarnings() []Warning {
	ws := []Warning{}
	for _, u := range []struct{ about, url string }{{"server", s.cfg.PublicURL}} { // media goes through the server itself (§6.9)
		if u.url == "" {
			continue
		}
		if e, ok := thirdparty.WarningURL(u.url); ok {
			ws = append(ws, listWarning(u.about, hostOf(u.url), e))
		}
	}
	for h := range s.pushHosts {
		if e, ok := thirdparty.Warning(h); ok {
			ws = append(ws, listWarning("push", h, e))
		}
	}
	ws = append(ws, s.peerWarnings()...) // federation peers on warned hosts (federation.go)
	if p := s.proxySeen.Load(); p != nil && time.Since(p.at) < proxyExpiry {
		ws = append(ws, Warning{About: "proxy", Provider: p.provider, Category: ProxyCategory, Level: thirdparty.Compromised,
			Detected: p.headers, Why: proxyWhy(p.provider, p.headers, "Requests reach this server through")})
	}
	return ws
}

type blockedList struct {
	Version    string                         `json:"version"`
	Categories map[string]thirdparty.Category `json:"categories"`
	Hosts      []thirdparty.Entry             `json:"hosts"`
}

// blockedHosts is GET /v1/blocked-hosts: the built-in list and the
// operator's additions, for clients to enforce too. Public: clients check it
// before signing in.
func (s *Server) blockedHosts(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "max-age=300")
	writeJSON(w, 200, blockedList{Version: thirdparty.Version(), Categories: thirdparty.Categories(), Hosts: thirdparty.All()})
}

func (s *Server) addBlockedHost(w http.ResponseWriter, r *http.Request) {
	host := strings.ToLower(r.PathValue("host"))
	var req struct {
		Category string `json:"category"`
		Note     string `json:"note"`
	}
	if err := readJSON(w, r, &req); err != nil {
		herr.Write(w, err)
		return
	}
	// Never block this server's own addresses: that would cut everyone off.
	for _, own := range []string{s.cfg.PublicURL} {
		if own == "" {
			continue
		}
		if u, err := url.Parse(own); err == nil {
			if h := strings.ToLower(u.Hostname()); h == host || strings.HasSuffix(h, "."+host) {
				herr.Write(w, herr.BadRequestf(host+" covers this server's own address ("+h+")"))
				return
			}
		}
	}
	if err := s.st.AddBlockedHost(r.Context(), principal(r).User.ID, host, req.Category, strings.TrimSpace(req.Note)); err != nil {
		herr.Write(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) removeBlockedHost(w http.ResponseWriter, r *http.Request) {
	if err := s.st.RemoveBlockedHost(r.Context(), strings.ToLower(r.PathValue("host"))); err != nil {
		herr.Write(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func hostOf(raw string) string {
	u, err := url.Parse(raw)
	if err != nil {
		return ""
	}
	return strings.ToLower(u.Hostname())
}
