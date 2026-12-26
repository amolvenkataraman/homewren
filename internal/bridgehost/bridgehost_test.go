// SPDX-License-Identifier: AGPL-3.0-or-later

package bridgehost

import (
	"context"
	"errors"
	"go/ast"
	"go/parser"
	"go/token"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestSealer(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "bridges.key")
	s, err := LoadSealer(path)
	if err != nil {
		t.Fatal(err)
	}
	if fi, err := os.Stat(path); err != nil || fi.Mode().Perm() != 0o600 {
		t.Fatalf("key file mode %v, %v", fi.Mode(), err)
	}
	sealed := s.Seal("b_1", "token", []byte("syt_secret"))
	if strings.Contains(sealed, "syt_secret") || !strings.HasPrefix(sealed, "v1:") {
		t.Fatalf("sealed %q", sealed)
	}
	if got, err := s.Open("b_1", "token", sealed); err != nil || string(got) != "syt_secret" {
		t.Fatalf("open %q %v", got, err)
	}
	// Bound to the bridge and the field.
	if _, err := s.Open("b_2", "token", sealed); err == nil {
		t.Fatal("opened under another bridge id")
	}
	if _, err := s.Open("b_1", "pickle", sealed); err == nil {
		t.Fatal("opened as another field")
	}
	// The same key after a restart.
	s2, err := LoadSealer(path)
	if err != nil {
		t.Fatal(err)
	}
	if got, err := s2.Open("b_1", "token", sealed); err != nil || string(got) != "syt_secret" {
		t.Fatalf("reopen %q %v", got, err)
	}
	// A key file others can read is refused.
	if err := os.Chmod(path, 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := LoadSealer(path); err == nil {
		t.Fatal("a world-readable key file was accepted")
	}
	// An unreadable or broken one is an error, never a new key.
	if err := os.WriteFile(path, []byte("nonsense"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(path, 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := LoadSealer(path); err == nil {
		t.Fatal("a broken key file was accepted")
	}
}

func TestScopeHosts(t *testing.T) {
	sc := Scope{Hosts: []string{"home.example", "*.matrix.example"}}
	for host, want := range map[string]bool{
		"home.example": true, "HOME.example.": true, "a.matrix.example": true, "matrix.example": true,
		"evil.example": false, "home.example.evil": false, "xmatrix.example": false,
	} {
		if got := sc.InScope(host); got != want {
			t.Errorf("InScope(%q) = %v", host, got)
		}
	}
}

// A scoped client reaches its hosts and nothing else, redirects included.
func TestScopedClient(t *testing.T) {
	var hits int
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits++
		if r.URL.Path == "/away" {
			http.Redirect(w, r, "http://elsewhere.example/x", http.StatusFound)
			return
		}
		_, _ = io.WriteString(w, "ok")
	}))
	defer srv.Close()
	_, port, _ := net.SplitHostPort(srv.Listener.Addr().String())
	tr := NewTransport(&Dialer{AllowLoopback: true})
	cli := ScopedClient(tr, Scope{Hosts: []string{"127.0.0.1"}}, 5*time.Second)
	resp, err := cli.Get("http://127.0.0.1:" + port + "/")
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if _, err := cli.Get("http://localhost:" + port + "/"); !errors.Is(err, ErrOutOfScope) {
		t.Fatalf("out of scope: %v", err)
	}
	if _, err := cli.Get("http://127.0.0.1:" + port + "/away"); !errors.Is(err, ErrOutOfScope) {
		t.Fatalf("redirect out of scope: %v", err)
	}
	if hits != 2 {
		t.Fatalf("%d requests reached the server", hits)
	}
	// Without test mode, loopback is never dialled even when in scope.
	strict := ScopedClient(NewTransport(&Dialer{}), Scope{Hosts: []string{"127.0.0.1", "localhost"}}, 5*time.Second)
	if _, err := strict.Get("http://127.0.0.1:" + port + "/"); err == nil {
		t.Fatal("dialled loopback outside test mode")
	}
}

// Refused hosts: a middleman host (matrix.org) only with approval; a
// compromised one never. The dialer resolves names itself, so a refused
// name can't hide behind an address.
// A redirect can't take a request, with the account's token, off https
// (review 2026-12-21, finding 15).
func TestNoRedirectToHTTP(t *testing.T) {
	srv := httptest.NewServer(http.RedirectHandler("http://home.example/x", http.StatusFound))
	defer srv.Close()
	cli := ScopedClient(NewTransport(&Dialer{AllowLoopback: true}), Scope{Hosts: []string{"127.0.0.1", "home.example"}}, 5*time.Second)
	if _, err := cli.Get(srv.URL); !errors.Is(err, ErrNotHTTPS) {
		t.Fatalf("followed a redirect to http://: %v", err)
	}
}

func TestScopeRefused(t *testing.T) {
	never := &net.Resolver{PreferGo: true, Dial: func(ctx context.Context, network, address string) (net.Conn, error) {
		return nil, errors.New("no DNS in tests")
	}}
	tr := NewTransport(&Dialer{Resolver: never})
	call := func(sc Scope, url string) error {
		_, err := ScopedClient(tr, sc, 2*time.Second).Get(url)
		return err
	}
	// matrix.org without approval: refused before any lookup.
	err := call(Scope{Hosts: []string{"matrix.org"}}, "https://matrix.org/")
	if err == nil || errors.Is(err, ErrOutOfScope) || strings.Contains(err.Error(), "no DNS") {
		t.Fatalf("matrix.org unapproved: %v", err)
	}
	// Approved: it gets as far as resolving (which the test stops).
	err = call(Scope{Hosts: []string{"matrix.org"}, AllowRefused: true}, "https://matrix.org/")
	if err == nil || !strings.Contains(err.Error(), "no DNS") {
		t.Fatalf("matrix.org approved: %v", err)
	}
	// A compromised host is refused even approved and in scope.
	err = call(Scope{Hosts: []string{"discord.com"}, AllowRefused: true}, "https://discord.com/")
	if err == nil || strings.Contains(err.Error(), "no DNS") {
		t.Fatalf("discord.com: %v", err)
	}
	// Link-local (cloud metadata) and unspecified addresses are never dialled.
	for _, ip := range []string{"169.254.169.254", "0.0.0.0", "[fe80::1]"} {
		host := strings.Trim(ip, "[]")
		if err := call(Scope{Hosts: []string{host}}, "https://"+ip+"/"); err == nil || !strings.Contains(err.Error(), "may not reach") {
			t.Fatalf("%s: %v", ip, err)
		}
	}
}

// The bridge packages never use the default HTTP client or dial directly:
// every connection goes through the scoped dialer.
func TestNoUnscopedNetwork(t *testing.T) {
	banned := map[string]bool{
		"http.DefaultClient": true, "http.DefaultTransport": true, "http.Get": true, "http.Post": true,
		"http.Head": true, "http.PostForm": true, "net.Dial": true, "net.DialTimeout": true, "tls.Dial": true,
	}
	for _, dir := range []string{".", "../bridges/matrix", "../bridges/matrix/format", "../bridges/matrix/mxid", "../bridges/hfcp"} {
		files, _ := filepath.Glob(filepath.Join(dir, "*.go"))
		for _, f := range files {
			if strings.HasSuffix(f, "_test.go") {
				continue
			}
			fs := token.NewFileSet()
			af, err := parser.ParseFile(fs, f, nil, 0)
			if err != nil {
				t.Fatal(err)
			}
			ast.Inspect(af, func(n ast.Node) bool {
				if se, ok := n.(*ast.SelectorExpr); ok {
					if id, ok := se.X.(*ast.Ident); ok && banned[id.Name+"."+se.Sel.Name] {
						t.Errorf("%s: %s.%s", fs.Position(se.Pos()), id.Name, se.Sel.Name)
					}
				}
				return true
			})
		}
	}
}
