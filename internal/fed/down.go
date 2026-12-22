// SPDX-License-Identifier: AGPL-3.0-or-later

package fed

import (
	"errors"
	"net"
	"sync"
	"time"
)

// With the internet down every write to another server would otherwise wait
// out its timeouts, and the person with it. So a server that couldn't be
// reached at all is remembered for a moment, and writes to it fail at once;
// the pull loop keeps trying in the background, and its first success clears
// this. Local chats never come here.

const (
	dialTimeout = 5 * time.Second
	downFor     = 20 * time.Second
)

type downPeers struct {
	mu sync.Mutex
	at map[string]time.Time
}

// note records the outcome of a request to domain.
func (d *downPeers) note(domain string, err error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	switch {
	case err == nil:
		delete(d.at, domain)
	case neverConnected(err):
		if d.at == nil {
			d.at = map[string]time.Time{}
		}
		d.at[domain] = time.Now()
	}
}

// err is federation.unavailable while domain is known to be out of reach.
func (d *downPeers) err(domain string) error {
	d.mu.Lock()
	defer d.mu.Unlock()
	if t, ok := d.at[domain]; ok && time.Since(t) < downFor {
		return offline(domain)
	}
	return nil
}

func offline(domain string) error {
	return Unavailable(domain + " can't be reached right now. Chats on this server still work; try again when the connection is back.")
}

// neverConnected: the request failed before there was a connection (no
// name, no route, refused, or no answer), so the other server can't have
// seen it.
func neverConnected(err error) bool {
	var dns *net.DNSError
	var op *net.OpError
	return errors.As(err, &dns) || errors.As(err, &op) && op.Op == "dial"
}
