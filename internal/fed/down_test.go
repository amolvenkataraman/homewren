// SPDX-License-Identifier: AGPL-3.0-or-later

package fed

import (
	"errors"
	"fmt"
	"net"
	"testing"
	"time"

	"homewren/internal/herr"
)

// With the internet down the first write to another server finds out, and
// the ones after it are answered at once instead of waiting again.
func TestDownPeersFailFast(t *testing.T) {
	var d downPeers
	d.note("b.example", fmt.Errorf("get: %w", &net.DNSError{Err: "no such host", Name: "b.example"}))
	d.note("c.example", errors.New("answered without a valid signature")) // it was reached
	d.note("d.example", &net.OpError{Op: "read", Err: errors.New("reset")})
	err := d.err("b.example")
	if e := herr.As(err); e == nil || e.HTTP != 503 {
		t.Fatalf("b.example: %v", err)
	}
	if d.err("c.example") != nil || d.err("d.example") != nil || d.err("e.example") != nil {
		t.Fatal("a server that was reached counts as down")
	}
	d.at["b.example"] = time.Now().Add(-downFor)
	if d.err("b.example") != nil {
		t.Fatal("never tried again")
	}
	d.note("b.example", &net.OpError{Op: "dial", Err: errors.New("network is unreachable")})
	d.note("b.example", nil)
	if d.err("b.example") != nil {
		t.Fatal("a success doesn't clear it")
	}
}
