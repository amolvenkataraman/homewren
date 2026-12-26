// SPDX-License-Identifier: AGPL-3.0-or-later

package api_test

import (
	"bufio"
	"net"
	"net/http"
	"strings"
	"testing"
	"time"

	"homewren/internal/api"
)

// Fix-soon (timeouts): a request body that trickles in is cut off after the
// body deadline; the long-poll, which has no body, is not.
func TestBodyReadDeadline(t *testing.T) {
	old := api.BodyReadTimeout
	api.BodyReadTimeout = 300 * time.Millisecond
	defer func() { api.BodyReadTimeout = old }()
	e := newEnv(t)
	alice := e.user("alice")

	conn, err := net.Dial("tcp", strings.TrimPrefix(e.srv.URL, "http://"))
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	// Promise 100 bytes, send 10, then nothing.
	conn.Write([]byte("POST /v1/auth/login HTTP/1.1\r\nHost: x\r\nContent-Type: application/json\r\nContent-Length: 100\r\n\r\n{\"username\""))
	conn.SetReadDeadline(time.Now().Add(5 * time.Second))
	start := time.Now()
	res, err := http.ReadResponse(bufio.NewReader(conn), nil)
	if err != nil {
		t.Fatalf("no answer to a stalled body: %v", err)
	}
	res.Body.Close()
	if d := time.Since(start); d > 3*time.Second || res.StatusCode != 400 {
		t.Fatalf("stalled body: %d after %v", res.StatusCode, d)
	}

	// A long-poll longer than the body deadline still completes normally.
	head := alice.poll(0, 0).Next
	before := time.Now()
	alice.poll(head, 1)
	if time.Since(before) < 900*time.Millisecond {
		t.Fatal("long-poll returned early")
	}
}
