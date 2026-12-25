// SPDX-License-Identifier: AGPL-3.0-or-later

package api_test

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"

	"hcpd/internal/fed"
)

// oldServer is another HCP server that knows only the first form of pairing
// (one request, one nonce), and publishes the key pub in its discovery.
func oldServer(t *testing.T, domain string, id *fed.Identity, publish []byte) *httptest.Server {
	t.Helper()
	var srv *httptest.Server
	srv = httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/.well-known/hcp" {
			json.NewEncoder(w).Encode(map[string]any{"hcp": "0.1", "domain": domain, "api": srv.URL + "/v1",
				"federation": map[string]any{"key": fed.KeyString(publish), "url": srv.URL + "/v1"}})
			return
		}
		status, out := 404, []byte(`{"error":{"code":"not_found","message":"not here"}}`)
		if r.URL.Path == "/v1/fed/pair" {
			status = 200
			out, _ = json.Marshal(map[string]any{"nonce": base64.RawURLEncoding.EncodeToString([]byte("0123456789abcdef")),
				"domain": domain, "url": srv.URL + "/v1", "key": fed.KeyString(id.Pub)})
		}
		w.Header().Set(fed.HdrSig, id.SignResponse(r.Header.Get(fed.HdrSig), status, out))
		w.WriteHeader(status)
		w.Write(out)
	}))
	t.Cleanup(srv.Close)
	return srv
}

func newIdentity(t *testing.T) *fed.Identity {
	t.Helper()
	seed, err := fed.NewSeed()
	if err != nil {
		t.Fatal(err)
	}
	id, err := fed.IdentityFromSeed(seed)
	if err != nil {
		t.Fatal(err)
	}
	return id
}

// Joining an older server works when its domain publishes the key in the
// invite, and only then: its comparison code alone proves nothing (§12.2).
func TestPairJoinOlderServer(t *testing.T) {
	b := newFedServer(t, "b.example")
	boss := b.user("boss")
	for _, c := range []struct {
		name  string
		vouch bool
	}{{"domain names another key", false}, {"domain vouches", true}} {
		id := newIdentity(t)
		pub := id.Pub
		if !c.vouch {
			pub = newIdentity(t).Pub
		}
		old := oldServer(t, "old.example", id, pub)
		b.disc["old.example"] = old.URL + "/.well-known/hcp"
		inv := fed.Invite{URL: old.URL + "/v1", Domain: "old.example", Key: fed.KeyString(id.Pub),
			Secret: base64.RawURLEncoding.EncodeToString(bytes.Repeat([]byte{7}, 32))}
		var p struct{ SAS string }
		_, err := boss.call("POST", "/v1/admin/federation/peers", map[string]any{"invite": inv.Encode()}, &p)
		_, stored, _ := b.st.FedPeer(context.Background(), "old.example")
		switch {
		case !c.vouch && (err == nil || err.Code != "forbidden" || stored):
			t.Errorf("%s: %+v, stored %v", c.name, err, stored)
		case c.vouch && (err != nil || !stored || len(p.SAS) != 7):
			t.Errorf("%s: %+v, stored %v, code %q", c.name, err, stored, p.SAS)
		}
	}
}

// An older server that uses our invite is confirmed by its domain, and the
// invite stays good until something was paired with it.
func TestPairOlderServerJoins(t *testing.T) {
	a := newFedServer(t, "a.example")
	root := a.user("root")
	var inv struct{ Invite string }
	root.must("POST", "/v1/admin/federation/invites", map[string]any{}, &inv)
	in, err := fed.DecodeInvite(inv.Invite)
	if err != nil {
		t.Fatal(err)
	}
	id := newIdentity(t)
	join := func(extra map[string]any) (int, map[string]any) {
		m := map[string]any{"secret": in.Secret, "domain": "old.example", "url": "https://old.example/v1", "key": fed.KeyString(id.Pub)}
		for k, v := range extra {
			m[k] = v
		}
		body, _ := json.Marshal(m)
		req, _ := http.NewRequest("POST", a.tls.URL+"/v1/fed/pair", bytes.NewReader(body))
		id.SignRequest(req, body, "old.example", a.domain)
		res, err := (&http.Client{Transport: &http.Transport{TLSClientConfig: tlsConfig(a.roots)}}).Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer res.Body.Close()
		b, _ := io.ReadAll(res.Body)
		var out map[string]any
		json.Unmarshal(b, &out)
		return res.StatusCode, out
	}
	a.disc["old.example"] = oldServer(t, "old.example", id, newIdentity(t).Pub).URL + "/.well-known/hcp"
	if st, out := join(nil); st != 403 {
		t.Fatalf("a key its domain doesn't publish: %d %v", st, out)
	}
	// The newer form promises a nonce first and stores nothing yet.
	st, out := join(map[string]any{"v": 2})
	if st != 200 || out["commit"] == nil || out["nonce"] != nil {
		t.Fatalf("first request: %d %v", st, out)
	}
	if _, ok, _ := a.st.FedPeer(context.Background(), "old.example"); ok {
		t.Fatal("paired after the first request")
	}
	a.disc["old.example"] = oldServer(t, "old.example", id, id.Pub).URL + "/.well-known/hcp"
	if st, out := join(nil); st != 200 || out["nonce"] == nil {
		t.Fatalf("a key its domain publishes: %d %v", st, out)
	}
	if _, ok, _ := a.st.FedPeer(context.Background(), "old.example"); !ok {
		t.Fatal("not paired")
	}
}
