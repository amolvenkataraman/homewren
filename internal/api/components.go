// SPDX-License-Identifier: AGPL-3.0-or-later

package api

// XMPP components are bridges (spec §10.1 transport, §14.13). Its owner
// (or an admin for them) creates one with POST /me/bridges (or
// /admin/bridges) and "transport": "xmpp-component" plus its domain; the
// answer carries the component's secret once (no token). A new token for
// it issues a new secret and drops the live connection. The XMPP server (internal/xmpp) runs the component port.

import (
	"net/http"
	"path/filepath"
	"strings"

	"homewren/internal/config"
	"homewren/internal/herr"
	"homewren/internal/store"
)

// ComponentKeyFile is where the key components' secrets derive from is
// kept: in the data directory, outside the database.
func ComponentKeyFile(cfg config.Config) string {
	return filepath.Join(cfg.DataDir, "component.key")
}

// bridgeCreateReq is POST /me/bridges and POST /admin/bridges: a bridge,
// and how it connects. Prefix is the old model's, refused.
type bridgeCreateReq struct {
	store.BridgeInput
	Transport string `json:"transport"`
	Domain    string `json:"domain"`
	Prefix    string `json:"prefix"`
	builtinCreateFields
}

// createComponentBridge registers a component bridge, or reports false
// for an ordinary (HTTP) bridge.
func (s *Server) createComponentBridge(w http.ResponseWriter, r *http.Request, owner store.User, req *bridgeCreateReq, approve bool) bool {
	switch req.Transport {
	case "", store.TransportHTTP:
		if req.Domain != "" {
			herr.Write(w, herr.BadRequestf(`domain is for "transport": "xmpp-component"`))
			return true
		}
		return false
	case store.TransportComponent:
	default:
		herr.Write(w, herr.BadRequestf(`transport is "http" (the default) or "xmpp-component"`))
		return true
	}
	if !s.cfg.XMPP {
		herr.Write(w, herr.BadRequestf("XMPP components need the XMPP profile (HOMEWREN_XMPP=on)"))
		return true
	}
	dom := strings.ToLower(strings.TrimSpace(req.Domain))
	x := s.cfg.XMPPDomain
	if !store.ValidComponentDomain(dom, x) || dom == "groups."+x || dom == "upload."+x {
		herr.Write(w, herr.BadRequestf("domain is the component's own subdomain of "+x+", such as telegram."+x))
		return true
	}
	b, secret, err := s.st.RegisterComponentBridge(r.Context(), owner, req.BridgeInput, dom, ComponentKeyFile(s.cfg), approve)
	if err != nil {
		herr.Write(w, err)
		return true
	}
	writeJSON(w, http.StatusCreated, map[string]any{"bridge": b, "secret": secret})
	return true
}

// rotateComponentSecret is POST /admin/bridges/{id}/token for a component.
func (s *Server) rotateComponentSecret(w http.ResponseWriter, r *http.Request, id string) {
	b, secret, err := s.st.RotateComponentSecret(r.Context(), id, ComponentKeyFile(s.cfg))
	if err != nil {
		herr.Write(w, err)
		return
	}
	s.hub.KillDevice(b.UserID, b.DeviceID) // the live connection ends
	writeJSON(w, http.StatusOK, map[string]any{"bridge": b, "secret": secret})
}
