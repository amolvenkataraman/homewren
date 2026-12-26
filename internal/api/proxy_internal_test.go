// SPDX-License-Identifier: AGPL-3.0-or-later

package api

import (
	"testing"
	"time"

	"homewren/internal/thirdparty"
)

// TestSEC2_ProxyRepeatedPattern (M8): one device counts only when it keeps
// coming through the proxy, over at least a minute; a burst is one sighting.
func TestSEC2_ProxyRepeatedPattern(t *testing.T) {
	var tr proxyTracker
	p := thirdparty.Proxy{Name: "cloudflare", Headers: []string{"Cf-Ray"}}
	now := time.Now()
	confirmed := 0
	ok := func(*proxySighting) { confirmed++ }
	for i := 0; i < 50; i++ {
		tr.saw(p, "d_alice", now.Add(time.Duration(i)*100*time.Millisecond), ok) // a burst
	}
	if confirmed != 0 {
		t.Fatal("a burst from one device confirmed a proxy")
	}
	tr.saw(p, "d_alice", now.Add(30*time.Second), ok)
	tr.saw(p, "d_alice", now.Add(50*time.Second), ok)
	if confirmed != 0 {
		t.Fatal("three sightings in under a minute confirmed a proxy")
	}
	tr.saw(p, "d_alice", now.Add(2*time.Minute), ok)
	if confirmed != 1 {
		t.Fatal("a device seen repeatedly over minutes didn't confirm the proxy")
	}
	// After the window, it starts over.
	var tr2 proxyTracker
	tr2.saw(p, "d_alice", now, ok)
	tr2.saw(p, "d_bob", now.Add(2*time.Hour), ok)
	if confirmed != 1 {
		t.Fatal("two devices hours apart confirmed a proxy")
	}
}
