// SPDX-License-Identifier: AGPL-3.0-or-later

package api_test

import (
	"encoding/json"
	"net/http"
	"testing"

	"homewren/internal/thirdparty"
)

// TestA39ThirdParties: spec §5.4. Third parties are refused like plaintext:
// requests through a third-party proxy, requests from web clients hosted by a
// third party; the list is public, admins can only add to it.
func TestA39ThirdParties(t *testing.T) {
	e := newEnv(t)
	admin := e.user("root") // the first account is the admin
	bob := e.user("bob")

	req := func(h map[string]string) (int, string) {
		r, _ := http.NewRequest("GET", e.srv.URL+"/v1/me", nil)
		r.Header.Set("Authorization", "Bearer "+bob.token)
		for k, v := range h {
			r.Header.Set(k, v)
		}
		res, err := http.DefaultClient.Do(r)
		if err != nil {
			t.Fatal(err)
		}
		defer res.Body.Close()
		var eb struct {
			Error struct{ Code string } `json:"error"`
		}
		json.NewDecoder(res.Body).Decode(&eb)
		return res.StatusCode, eb.Error.Code
	}

	if st, _ := req(nil); st != 200 {
		t.Fatalf("plain request: %d", st)
	}
	// Refused like plaintext: web clients served by big-tech services.
	for _, h := range []map[string]string{
		{"Origin": "https://sites.google.com"},
		{"Origin": "https://abc.googleusercontent.com"},
		{"Origin": "https://chat.example.livekit.cloud"},
	} {
		if st, code := req(h); st != 403 || code != "transport.third_party" {
			t.Errorf("%v: %d %s, want 403 transport.third_party", h, st, code)
		}
	}
	// Allowed (the operator's choice), shown as warnings: self-hosted, cloud
	// hosting and tunnels, and third-party proxies in front of the server.
	for _, h := range []map[string]string{
		{"Origin": "https://chat.home.example"},
		{"Origin": "https://someone.github.io"},
		{"Origin": "https://chat-client.vercel.app"},
		{"Via": "1.1 caddy"},
		{"Origin": "null"},
		{"Cdn-Loop": "cloudflare; loops=1"},
	} {
		if st, _ := req(h); st != 200 {
			t.Errorf("%v: %d, want 200", h, st)
		}
	}
	// A proxy header counts only from signed-in devices, and from two of
	// them (spec §5.4): Bob's phone confirms what his laptop saw.
	phone := e.login("bob", "bob-phone")
	pr, _ := http.NewRequest("GET", e.srv.URL+"/v1/me", nil)
	pr.Header.Set("Authorization", "Bearer "+phone.token)
	pr.Header.Set("Cdn-Loop", "cloudflare; loops=1")
	if res, err := http.DefaultClient.Do(pr); err != nil || res.StatusCode != 200 {
		t.Fatalf("second device: %v", err)
	}
	// Health checks stay exempt (a CDN's health probe shouldn't flap the service).
	if res, _ := e.raw("GET", "/healthz", "", nil, ""); res.StatusCode != 200 {
		t.Fatalf("healthz: %d", res.StatusCode)
	}

	// Discovery says so; the list is public.
	var d struct {
		ThirdParty struct {
			Refused     bool   `json:"refused"`
			ListVersion string `json:"list_version"`
			Warnings    []struct {
				About, Provider, Category, Level string
				Detected                         []string
			}
		} `json:"third_party"`
	}
	e.call("GET", "/.well-known/hfcp", "", nil, &d)
	if !d.ThirdParty.Refused || d.ThirdParty.ListVersion != thirdparty.Version() {
		t.Fatalf("discovery: %+v", d)
	}
	// The Cloudflare requests above are reported to clients.
	// It terminated TLS, so it is red (compromised), with what showed it.
	if w := d.ThirdParty.Warnings; len(w) != 1 || w[0].About != "proxy" || w[0].Provider != "cloudflare" ||
		w[0].Level != "compromised" || w[0].Category != "cloud-decrypting" || len(w[0].Detected) != 1 || w[0].Detected[0] != "Cdn-Loop" {
		t.Fatalf("warnings: %+v", w)
	}
	type list struct {
		Version    string                         `json:"version"`
		Categories map[string]thirdparty.Category `json:"categories"`
		Hosts      []thirdparty.Entry
	}
	var l list
	e.call("GET", "/v1/blocked-hosts", "", nil, &l)
	if len(l.Hosts) < 200 || l.Categories["push"].Action != "refuse" || l.Categories["relay"].Action != "warn" ||
		l.Categories["relay"].Level != "middleman" || l.Categories["relay-decrypting"].Level != "compromised" {
		t.Fatalf("list: %d hosts, categories %v", len(l.Hosts), l.Categories)
	}

	// Admins add hosts; members can't; built-in entries can't be removed.
	if st, _ := bob.call("PUT", "/v1/admin/blocked-hosts/tracker.example", map[string]string{"category": "telemetry"}, nil); st != 403 {
		t.Fatalf("member added a host: %d", st)
	}
	admin.must("PUT", "/v1/admin/blocked-hosts/tracker.example", map[string]string{"category": "telemetry", "note": "seen in an app"}, nil)
	if st, code := req(map[string]string{"Origin": "https://www.tracker.example"}); st != 403 || code != "transport.third_party" {
		t.Fatalf("custom host as origin: %d %s", st, code)
	}
	e.call("GET", "/v1/blocked-hosts", "", nil, &l)
	found := false
	for _, h := range l.Hosts {
		found = found || (h.Host == "tracker.example" && h.Custom && h.Category == "telemetry")
	}
	if !found {
		t.Fatal("custom host not listed")
	}
	for _, bad := range []struct {
		host, cat string
		code      int
	}{
		{"tracker.example", "nonsense", 400},
		{"not a host", "telemetry", 400},
		{"127.0.0.1", "telemetry", 400}, // the test server's own address
	} {
		if st, _ := admin.call("PUT", "/v1/admin/blocked-hosts/"+bad.host, map[string]string{"category": bad.cat}, nil); st != bad.code {
			t.Errorf("add %s/%s: %d, want %d", bad.host, bad.cat, st, bad.code)
		}
	}
	if st, _ := admin.call("DELETE", "/v1/admin/blocked-hosts/fcm.googleapis.com", nil, nil); st != 403 {
		t.Fatalf("removed a built-in entry: %d", st)
	}
	admin.must("DELETE", "/v1/admin/blocked-hosts/tracker.example", nil, nil)
	if st, _ := req(map[string]string{"Origin": "https://www.tracker.example"}); st != 200 {
		t.Fatalf("after removing the custom host: %d", st)
	}
	if st, _ := admin.call("DELETE", "/v1/admin/blocked-hosts/tracker.example", nil, nil); st != 404 {
		t.Fatalf("removing twice: %d", st)
	}
}
