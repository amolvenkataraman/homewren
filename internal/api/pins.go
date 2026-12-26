// SPDX-License-Identifier: AGPL-3.0-or-later

package api

import (
	"net/http"

	"homewren/internal/herr"
)

// Pinned messages (spec §6.14).

func (s *Server) pin(on bool) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		convID, seq, err := s.st.Pin(r.Context(), principal(r).User, r.PathValue("id"), on)
		if err != nil {
			herr.Write(w, err)
			return
		}
		if seq > 0 {
			s.notify(r.Context(), convID)
		}
		w.WriteHeader(http.StatusNoContent)
	}
}

func (s *Server) pinned(w http.ResponseWriter, r *http.Request) {
	msgs, err := s.st.Pinned(r.Context(), principal(r).User.ID, r.PathValue("id"))
	if err != nil {
		herr.Write(w, err)
		return
	}
	writeJSON(w, 200, map[string]any{"messages": msgs})
}
