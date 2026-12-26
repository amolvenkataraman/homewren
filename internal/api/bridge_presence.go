// SPDX-License-Identifier: AGPL-3.0-or-later

package api

import (
	"net/http"

	"homewren/internal/herr"
	"homewren/internal/hub"
	"homewren/internal/store"
)

// bridgePresence is PUT /bridge/users/{addr}/presence {state, mobile?}: a
// bridge reports what its network says about one of its bridged people
// (spec §10.3, §6.12). It is kept in memory only, debounced like people's,
// expires after hub.BridgedTTL unless refreshed and when the bridge's feed
// stops, and goes only to the owner and the household members who share a
// portal with that person. The other way, a bridge may learn its owner's
// status only: bridgeOwnerPresence (mirror.go).
func (s *Server) bridgePresence(w http.ResponseWriter, r *http.Request, b *store.Bridge) {
	var req struct {
		State  string `json:"state"`
		Mobile bool   `json:"mobile"`
	}
	if err := readJSON(w, r, &req); err != nil {
		herr.Write(w, err)
		return
	}
	switch req.State {
	case hub.Online, hub.Idle, hub.DND, hub.Offline:
	default:
		herr.Write(w, herr.BadRequestf("state is online, idle, dnd or offline"))
		return
	}
	u, err := s.st.BridgedUser(r.Context(), b, r.PathValue("addr"))
	if err != nil {
		herr.Write(w, err)
		return
	}
	aud, err := s.st.BridgedAudience(r.Context(), b, u.ID)
	if err != nil {
		herr.Write(w, err)
		return
	}
	s.hub.Presence.SetBridged(hub.PresenceIdent{ID: u.ID, Addr: u.Addr}, b.ID, b.UserID,
		hub.View{State: req.State, Mobile: req.Mobile && req.State == hub.Online}, aud)
	w.WriteHeader(http.StatusNoContent)
}
