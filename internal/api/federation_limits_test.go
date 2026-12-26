// SPDX-License-Identifier: AGPL-3.0-or-later

package api_test

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"testing"
	"time"

	"homewren/internal/fed"
)

// fedPost sends a POST signed by id as from, with body read from r (the
// signature covers sigBody, which may differ from what is sent).
func fedPost(t *testing.T, to *fedServer, id *fed.Identity, from, path string, sigBody []byte, r io.Reader) (int, string) {
	t.Helper()
	req, _ := http.NewRequest("POST", to.tls.URL+"/v1"+path, r)
	req.Header.Set("Content-Type", "application/json")
	id.SignRequest(req, sigBody, from, to.domain)
	res, err := (&http.Client{Timeout: 10 * time.Second, Transport: &http.Transport{TLSClientConfig: tlsConfig(to.roots)}}).Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	var eb struct{ Error struct{ Code string } }
	b, _ := io.ReadAll(res.Body)
	json.Unmarshal(b, &eb)
	return res.StatusCode, eb.Error.Code
}

// Finding 4: HFCP-Fed-From is checked against known peers before the body is
// read, and non-media bodies are capped at 1 MiB.
func TestFedAuthBeforeBody(t *testing.T) {
	a, _, _, _ := fedPair(t)
	seed, _ := fed.NewSeed()
	stranger, _ := fed.IdentityFromSeed(seed)

	// An unknown server streams a body that never ends: the answer must
	// come without reading it.
	pr, pw := io.Pipe()
	defer pw.Close()
	go pw.Write(bytes.Repeat([]byte("x"), 4096))
	done := make(chan struct{})
	var st int
	var code string
	go func() {
		st, code = fedPost(t, a, stranger, "c.example", "/fed/conversations/c_x/messages", nil, pr)
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("homewren read the body of an unknown server before answering")
	}
	if st != 403 || code != "federation.unpaired" {
		t.Fatalf("unknown server: %d %s", st, code)
	}

	// A known peer's name (signature still unchecked) with a 2 MiB body: refused by size.
	big := bytes.Repeat([]byte("x"), 2<<20)
	if st, _ := fedPost(t, a, stranger, "b.example", "/fed/conversations/c_x/messages", big, bytes.NewReader(big)); st != http.StatusRequestEntityTooLarge {
		t.Fatalf("2 MiB federation body: %d", st)
	}
	// Under the cap with a forged signature: refused as before.
	small := []byte(`{}`)
	if st, code := fedPost(t, a, stranger, "b.example", "/fed/conversations/c_x/messages", small, bytes.NewReader(small)); st != 403 || code != "federation.unpaired" {
		t.Fatalf("forged small request: %d %s", st, code)
	}
	// Media uploads from a forged peer are refused before anything is stored.
	if st, code := fedPost(t, a, stranger, "c.example", "/fed/media", nil, bytes.NewReader(big)); st != 403 || code != "federation.unpaired" {
		t.Fatalf("unknown server's upload: %d %s", st, code)
	}
}
