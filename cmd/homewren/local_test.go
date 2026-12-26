// SPDX-License-Identifier: AGPL-3.0-or-later

package main

import (
	"bytes"
	"context"
	"crypto/tls"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"

	"homewren/internal/localaccess"
)

// syncBuf is a log several goroutines may touch.
type syncBuf struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (s *syncBuf) Write(p []byte) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.Write(p)
}
func (s *syncBuf) String() string { s.mu.Lock(); defer s.mu.Unlock(); return s.b.String() }

func freePort(t *testing.T) string {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	_, p, _ := net.SplitHostPort(ln.Addr().String())
	return p
}

// The whole server with the internet down: its public name and its peers'
// names resolve nowhere, as behind a router with no uplink. It starts,
// people sign in and chat at the local address, and nothing remote holds
// them up.
func TestRunsWithoutInternet(t *testing.T) {
	db := os.Getenv("DATABASE_URL")
	if db == "" {
		t.Skip("DATABASE_URL not set")
	}
	ctx := context.Background()
	admin, err := pgx.Connect(ctx, db)
	if err != nil {
		t.Fatal(err)
	}
	defer admin.Close(ctx)
	name := fmt.Sprintf("homewren_test_offline_%d", os.Getpid())
	if _, err := admin.Exec(ctx, "CREATE DATABASE "+name); err != nil {
		t.Fatal(err)
	}
	defer admin.Exec(ctx, "DROP DATABASE IF EXISTS "+name+" WITH (FORCE)")
	u, _ := url.Parse(db)
	u.Path = "/" + name

	bin := filepath.Join(t.TempDir(), "homewren")
	if out, err := exec.Command("go", "build", "-o", bin, ".").CombinedOutput(); err != nil {
		t.Fatalf("build: %v\n%s", err, out)
	}
	port, lport := freePort(t), freePort(t)
	env := append(os.Environ(), "DATABASE_URL="+u.String(), "HOMEWREN_DATA_DIR="+t.TempDir(), "HOMEWREN_LISTEN=127.0.0.1:"+port,
		"HOMEWREN_PUBLIC_URL=https://chat.invalid", "HOMEWREN_DOMAIN=home.invalid", "HOMEWREN_FEDERATION=open", "HOMEWREN_TRUSTED_PROXIES=127.0.0.1",
		"HOMEWREN_LOCAL_LISTEN=127.0.0.1:"+lport, "HOMEWREN_MEDIA_UDP=127.0.0.1:0", "HOMEWREN_MEDIA_TCP=off")
	for _, who := range []string{"alice", "bob"} {
		c := exec.Command(bin, "-create-admin", who)
		c.Env, c.Stdin = env, strings.NewReader("password-"+who+"\n")
		if out, err := c.CombinedOutput(); err != nil {
			t.Fatalf("create %s: %v\n%s", who, err, out)
		}
	}
	var logs syncBuf
	cmd := exec.Command(bin)
	cmd.Env, cmd.Stdout, cmd.Stderr = env, &logs, &logs
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	exited := make(chan error, 1)
	go func() { exited <- cmd.Wait() }()
	defer func() { cmd.Process.Kill() }()

	base := "https://127.0.0.1:" + lport
	hc := &http.Client{Timeout: 20 * time.Second, Transport: &http.Transport{TLSClientConfig: &tls.Config{InsecureSkipVerify: true}}} // the pin is tested in internal/api
	for i := 0; ; i++ {
		if res, err := hc.Get(base + "/healthz"); err == nil {
			res.Body.Close()
			break
		}
		if i > 100 {
			t.Fatalf("not up after 10 s:\n%s", logs.String())
		}
		time.Sleep(100 * time.Millisecond)
	}
	call := func(method, path, token string, in, out any) (int, time.Duration) {
		t.Helper()
		b, _ := json.Marshal(in)
		req, _ := http.NewRequest(method, base+"/v1"+path, bytes.NewReader(b))
		req.Header.Set("Authorization", "Bearer "+token)
		at := time.Now()
		res, err := hc.Do(req)
		if err != nil {
			t.Fatalf("%s %s: %v\n%s", method, path, err, logs.String())
		}
		defer res.Body.Close()
		if out != nil {
			json.NewDecoder(res.Body).Decode(out)
		}
		return res.StatusCode, time.Since(at)
	}
	var in struct{ Token string }
	if st, _ := call("POST", "/auth/login", "", map[string]string{"username": "alice", "password": "password-alice"}, &in); st != 200 {
		t.Fatalf("login: %d", st)
	}
	var conv struct{ ID string }
	if st, _ := call("POST", "/conversations", in.Token, map[string]any{"type": "direct", "members": []string{"bob"}}, &conv); st != 201 {
		t.Fatalf("conversation: %d", st)
	}
	// Someone keeps trying to reach another server meanwhile.
	stop, done := make(chan struct{}), make(chan struct{})
	go func() {
		defer close(done)
		for {
			select {
			case <-stop:
				return
			default:
				b := strings.NewReader(`{"type":"direct","members":["charlie@away.invalid"]}`)
				req, _ := http.NewRequest("POST", base+"/v1/conversations", b)
				req.Header.Set("Authorization", "Bearer "+in.Token)
				if res, err := hc.Do(req); err == nil {
					res.Body.Close()
				}
			}
		}
	}()
	var slowest time.Duration
	for i := range 30 {
		st, took := call("POST", "/conversations/"+conv.ID+"/messages", in.Token, map[string]any{"txn": fmt.Sprint("t", i), "type": "msg.text", "body": map[string]string{"text": "hi"}}, nil)
		if st != 201 {
			t.Fatalf("send: %d", st)
		}
		slowest = max(slowest, took)
	}
	close(stop)
	<-done
	if slowest > 2*time.Second {
		t.Errorf("a local send took %v", slowest)
	}
	var e struct {
		Error struct{ Code, Message string }
	}
	st, took := call("POST", "/conversations", in.Token, map[string]any{"type": "direct", "members": []string{"charlie@away.invalid"}}, &e)
	if st != 503 || e.Error.Code != "federation.unavailable" || took > 6*time.Second {
		t.Errorf("a remote chat: %d %+v after %v", st, e.Error, took)
	}
	t.Logf("slowest local send %v; remote: %q after %v", slowest, e.Error.Message, took)
	if !regexp.MustCompile(`the server's code is ([0-9a-f]{4}:){7}[0-9a-f]{4}`).MatchString(logs.String()) {
		t.Errorf("the log doesn't give the server's code:\n%s", logs.String())
	}
	cmd.Process.Signal(os.Interrupt)
	select {
	case err := <-exited:
		if err != nil {
			t.Errorf("stop: %v\n%s", err, logs.String())
		}
	case <-time.After(15 * time.Second):
		t.Error("didn't stop")
	}
}

func TestUnheardMedia(t *testing.T) {
	a, err := localaccess.New(localaccess.Config{PublicURL: "https://chat.home.example", Proxy: []string{"192.168.1.10", "10.8.0.1"}})
	if err != nil {
		t.Fatal(err)
	}
	all := []string{"udp 192.168.1.10:7882", "tcp 192.168.1.10:7881", "udp 10.8.0.1:7882"}
	if got := unheard(a, bound(":7882", all)); len(got) != 0 {
		t.Errorf("both answered: %v", got)
	}
	if got := unheard(a, all[:2]); len(got) != 1 || got[0] != "10.8.0.1" {
		t.Errorf("the VPN has no media address: %v", got)
	}
	if got := unheard(a, bound("192.168.1.10:7882", all)); len(got) != 1 || got[0] != "10.8.0.1" {
		t.Errorf("media bound to the LAN only: %v", got)
	}
}
