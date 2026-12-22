// SPDX-License-Identifier: AGPL-3.0-or-later

package api

import "context"

// FedPresenceProbe sends a peer a raw presence body.
func FedPresenceProbe(s *Server, domain, body string) error {
	return s.fed.SendPresence(context.Background(), domain, []byte(body))
}
