// SPDX-License-Identifier: AGPL-3.0-or-later

package api

// Children's accounts (spec §6.13): guardians decide who a child may talk
// to and when it is quiet; the child reads the same rules. Everything is
// enforced in internal/store, so no client or network gets around it.

import (
	"context"
	"encoding/json"
	"net/http"

	"homewren/internal/herr"
	"homewren/internal/push"
	"homewren/internal/store"
)

func (s *Server) childRoutes(a func(http.HandlerFunc) http.HandlerFunc) {
	m := s.mux
	m.HandleFunc("GET /v1/children", a(s.children))
	m.HandleFunc("PUT /v1/children/{addr}", a(s.requireAdmin(s.markChild)))
	m.HandleFunc("PATCH /v1/children/{addr}", a(s.updateChild))
	m.HandleFunc("DELETE /v1/children/{addr}", a(s.unmarkChild))
	m.HandleFunc("PUT /v1/children/{addr}/people", a(s.childPerson))
	m.HandleFunc("DELETE /v1/children/{addr}/people", a(s.forgetChildPerson))
	m.HandleFunc("DELETE /v1/children/{addr}/trusted", a(s.removeTrusted))
	m.HandleFunc("GET /v1/approvals", a(s.approvals))
	m.HandleFunc("POST /v1/approvals", a(s.decideApproval))
	m.HandleFunc("GET /v1/me/child", a(s.myChild))
	m.HandleFunc("POST /v1/me/child/trusted", a(s.askTrusted))
	m.HandleFunc("DELETE /v1/me/child/trusted", a(s.dropTrusted))
	// A question for guardians, and a change of a child's settings, reach
	// their devices at once.
	s.st.SetApprovalAsked(func(guardians []string) {
		s.hub.Wake(guardians...)
		payload, _ := json.Marshal(map[string]any{"v": 1, "type": "approval"})
		s.queuePush(pushJob{users: guardians, payload: payload, opts: push.Options{Topic: push.Topic("approvals")}})
	})
	s.st.SetChildChanged(func(ids []string) {
		s.hub.Wake(ids...)
		s.st.LaterAgain(context.Background(), ids) // quiet hours may be over
		s.wakeLater()
	})
}

func childAPI(pattern string) bool {
	switch pattern {
	case "GET /v1/children", "PUT /v1/children/{addr}", "PATCH /v1/children/{addr}", "DELETE /v1/children/{addr}",
		"PUT /v1/children/{addr}/people", "DELETE /v1/children/{addr}/people", "DELETE /v1/children/{addr}/trusted", "GET /v1/approvals", "POST /v1/approvals",
		"GET /v1/me/child", "POST /v1/me/child/trusted", "DELETE /v1/me/child/trusted":
		return true
	}
	return false
}

func (s *Server) children(w http.ResponseWriter, r *http.Request) {
	list, err := s.st.Children(r.Context(), principal(r).User)
	if err != nil {
		herr.Write(w, err)
		return
	}
	writeJSON(w, 200, list)
}

// childResult answers a change with the child as it is now (404 for
// someone who just stopped being one).
func (s *Server) childResult(w http.ResponseWriter, r *http.Request, err error) {
	if err != nil {
		herr.Write(w, err)
		return
	}
	list, err := s.st.Children(r.Context(), principal(r).User)
	if err != nil {
		herr.Write(w, err)
		return
	}
	lp, _ := s.localpart(r.PathValue("addr"))
	for _, c := range list {
		if c.Addr == lp {
			writeJSON(w, 200, c)
			return
		}
	}
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) markChild(w http.ResponseWriter, r *http.Request) {
	var in store.ChildInput
	if err := readJSON(w, r, &in); err != nil {
		herr.Write(w, err)
		return
	}
	s.childResult(w, r, s.st.MarkChild(r.Context(), principal(r).User, r.PathValue("addr"), in))
}

func (s *Server) updateChild(w http.ResponseWriter, r *http.Request) {
	var in store.ChildUpdate
	if err := readJSON(w, r, &in); err != nil {
		herr.Write(w, err)
		return
	}
	s.childResult(w, r, s.st.UpdateChild(r.Context(), principal(r).User, r.PathValue("addr"), in))
}

func (s *Server) unmarkChild(w http.ResponseWriter, r *http.Request) {
	if err := s.st.UnmarkChild(r.Context(), principal(r).User, r.PathValue("addr")); err != nil {
		herr.Write(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) childPerson(w http.ResponseWriter, r *http.Request) {
	var in store.PersonInput
	if err := readJSON(w, r, &in); err != nil {
		herr.Write(w, err)
		return
	}
	s.childResult(w, r, s.st.SetChildPerson(r.Context(), principal(r).User, r.PathValue("addr"), in))
}

func (s *Server) forgetChildPerson(w http.ResponseWriter, r *http.Request) {
	var in addrReq
	if err := readJSON(w, r, &in); err != nil {
		herr.Write(w, err)
		return
	}
	s.childResult(w, r, s.st.ForgetChildPerson(r.Context(), principal(r).User, r.PathValue("addr"), in.Addr))
}

func (s *Server) removeTrusted(w http.ResponseWriter, r *http.Request) {
	var in addrReq
	if err := readJSON(w, r, &in); err != nil {
		herr.Write(w, err)
		return
	}
	s.childResult(w, r, s.st.RemoveTrusted(r.Context(), principal(r).User, r.PathValue("addr"), in.Addr))
}

func (s *Server) approvals(w http.ResponseWriter, r *http.Request) {
	list, err := s.st.Approvals(r.Context(), principal(r).User)
	if err != nil {
		herr.Write(w, err)
		return
	}
	writeJSON(w, 200, list)
}

func (s *Server) decideApproval(w http.ResponseWriter, r *http.Request) {
	var in store.DecisionInput
	if err := readJSON(w, r, &in); err != nil {
		herr.Write(w, err)
		return
	}
	if err := s.st.DecideApproval(r.Context(), principal(r).User, in); err != nil {
		herr.Write(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) myChild(w http.ResponseWriter, r *http.Request) {
	c, err := s.st.MyChild(r.Context(), principal(r).User)
	if err != nil {
		herr.Write(w, err)
		return
	}
	writeJSON(w, 200, c)
}

func (s *Server) askTrusted(w http.ResponseWriter, r *http.Request) {
	var in addrReq
	if err := readJSON(w, r, &in); err != nil {
		herr.Write(w, err)
		return
	}
	if err := s.st.AskTrusted(r.Context(), principal(r).User, in.Addr); err != nil {
		herr.Write(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) dropTrusted(w http.ResponseWriter, r *http.Request) {
	var in addrReq
	if err := readJSON(w, r, &in); err != nil {
		herr.Write(w, err)
		return
	}
	if err := s.st.DropTrusted(r.Context(), principal(r).User, in.Addr); err != nil {
		herr.Write(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// childLookup is the one option for an address a child's guardians haven't
// approved: nobody else's server is asked about it. Looking isn't asking:
// the guardians hear when the child starts the chat.
func (s *Server) childLookup(ctx context.Context, me store.User, network, addr string) (LookupResult, bool) {
	ok, why, err := s.st.ChildAdmits(ctx, me.ID, addr)
	if ok && err == nil {
		return LookupResult{}, false
	}
	return LookupResult{Addr: addr, Options: []LookupOption{{Network: network, Addr: addr, Trust: store.TrustOpen,
		Level: store.LevelPlatform, Why: why, Code: store.CodeApproval}}}, true
}
