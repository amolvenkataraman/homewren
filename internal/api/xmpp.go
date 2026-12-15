// SPDX-License-Identifier: AGPL-3.0-or-later

package api

import (
	"net/http"
	"strconv"
	"strings"
)

// Hooks for the XMPP front door (internal/xmpp, spec §14), which can't be
// imported here: it runs beside the API and shares its store and hub.

// Mount adds a handler (such as XMPP HTTP upload) behind the API's TLS,
// third-party and CORS checks. Call before serving.
func (s *Server) Mount(pattern string, h http.Handler) { s.mux.Handle(pattern, h) }

// QueueMessagePush queues push wake-ups for a message stored by another
// front door, as a send through the API does.
func (s *Server) QueueMessagePush(convID, msgID, senderID string, n int64) {
	s.queueMsgPush(convID, msgID, senderID, n)
}

// xmppDiscovery is the discovery entry for the XMPP profile, or nil.
func (s *Server) xmppDiscovery() map[string]any {
	if !s.cfg.XMPP {
		return nil
	}
	ports := map[string]any{}
	for k, a := range map[string]string{"starttls": s.cfg.XMPPAddr, "direct_tls": s.cfg.XMPPTLSAddr,
		"server": s.cfg.XMPPS2SAddr, "server_direct_tls": s.cfg.XMPPS2STLSAddr} {
		if a == "" {
			continue
		}
		if i := strings.LastIndexByte(a, ':'); i >= 0 {
			a = a[i+1:]
		}
		if n, err := strconv.Atoi(a); err == nil {
			ports[k] = n
		}
	}
	return map[string]any{"domain": s.cfg.XMPPDomain, "groups": "groups." + s.cfg.XMPPDomain, "ports": ports,
		"federates": s.cfg.XMPPS2S}
}
