// SPDX-License-Identifier: AGPL-3.0-or-later

package api

import (
	"context"
	"encoding/json"
	"net/http"
	"time"

	"homewren/internal/auth"
	"homewren/internal/herr"
	"homewren/internal/store"
)

// ephemeralFrame is a WebSocket frame for traffic that is never stored.
type ephemeralFrame struct {
	Op    string         `json:"op"`
	Event ephemeralEvent `json:"event"`
}

type ephemeralEvent struct {
	Type string    `json:"type"`
	Conv string    `json:"conv"`
	At   time.Time `json:"at"`
	Data any       `json:"data"`
}

// agentFields checks the parts of a message only bridges and bots may set:
// origin, the bridge's statement of where it came from (spec §10.4), and
// buttons (§11.6).
func agentFields(p *auth.Principal, in *store.SendInput) error {
	if in.Origin != nil {
		if p.Bridge == nil {
			return herr.BadRequestf("origin is set by bridges only")
		}
		if in.Origin.Net != p.Bridge.Net {
			return herr.BadRequestf("origin.net must be the bridge's network, " + p.Bridge.Net)
		}
		in.Origin.Imported = false // only backfill imports
	}
	if in.Actions != nil && p.Bot == nil {
		return herr.BadRequestf("only bots send buttons")
	}
	return nil
}

func (s *Server) send(w http.ResponseWriter, r *http.Request) {
	p := principal(r)
	convID := r.PathValue("id")
	var in store.SendInput
	if err := readJSON(w, r, &in); err != nil {
		herr.Write(w, err)
		return
	}
	if err := agentFields(p, &in); err != nil {
		herr.Write(w, err)
		return
	}
	if p.Bot != nil { // bots send at a bounded rate in each conversation (§11.4)
		if err := s.botSlow(p.Bot.ID, convID); err != nil {
			herr.Write(w, err)
			return
		}
	}
	if p.Bridge != nil {
		in.BridgeUser = p.Bridge.UserID // files the bridge uploaded, sent as one of its users
	}
	if !in.Persistent() {
		m, members, err := s.st.Ephemeral(r.Context(), p.User, p.DeviceID, convID, &in)
		if err != nil {
			herr.Write(w, err)
			return
		}
		if members == nil { // a retry (same device and txn): delivered already
			writeJSON(w, http.StatusOK, m)
			return
		}
		frame, _ := json.Marshal(ephemeralFrame{Op: "ephemeral", Event: ephemeralEvent{Type: "msg.new", Conv: convID, At: m.TS.Recv, Data: m}})
		s.hub.Ephemeral(members, p.DeviceID, frame)
		writeJSON(w, http.StatusCreated, m)
		return
	}
	m, created, _, err := s.st.Send(r.Context(), p.User, p.DeviceID, convID, &in)
	if err != nil {
		herr.Write(w, err)
		return
	}
	status := 200
	if created {
		status = http.StatusCreated
		s.notify(r.Context(), convID)
		s.queueMsgPush(convID, m.ID, p.User.ID, m.N)
	}
	writeJSON(w, status, m)
}

func (s *Server) history(w http.ResponseWriter, r *http.Request) {
	before, err := intParam(r, "before", 0, 0, 1<<62)
	if err != nil {
		herr.Write(w, err)
		return
	}
	limit, err := intParam(r, "limit", 50, 1, 200)
	if err != nil {
		herr.Write(w, err)
		return
	}
	msgs, more, err := s.st.History(r.Context(), principal(r).User.ID, r.PathValue("id"), before, int(limit))
	if err != nil {
		herr.Write(w, err)
		return
	}
	writeJSON(w, 200, map[string]any{"messages": msgs, "more": more})
}

type readReq struct {
	N *int64 `json:"n"`
}

func (s *Server) read(w http.ResponseWriter, r *http.Request) {
	var req readReq
	if err := readJSON(w, r, &req); err != nil {
		herr.Write(w, err)
		return
	}
	if req.N == nil {
		herr.Write(w, herr.BadRequestf("n is required"))
		return
	}
	convID := r.PathValue("id")
	seq, err := s.st.MarkRead(r.Context(), principal(r).User, convID, *req.N)
	if err != nil {
		herr.Write(w, err)
		return
	}
	if seq > 0 {
		s.notify(r.Context(), convID)
	}
	w.WriteHeader(http.StatusNoContent)
}

type editReq struct {
	Body *store.Body `json:"body"`
}

func (s *Server) getMessage(w http.ResponseWriter, r *http.Request) {
	m, err := s.st.VisibleMessage(r.Context(), principal(r).User.ID, r.PathValue("id"))
	if err != nil {
		herr.Write(w, err)
		return
	}
	writeJSON(w, 200, m)
}

func (s *Server) edit(w http.ResponseWriter, r *http.Request) {
	var req editReq
	if err := readJSON(w, r, &req); err != nil {
		herr.Write(w, err)
		return
	}
	m, _, err := s.st.Edit(r.Context(), principal(r).User, r.PathValue("id"), req.Body)
	if err != nil {
		herr.Write(w, err)
		return
	}
	s.notify(r.Context(), m.Conv)
	writeJSON(w, 200, m)
}

func (s *Server) del(w http.ResponseWriter, r *http.Request) {
	p := principal(r)
	del := s.st.Delete
	if p.Bridge != nil && !p.ActAs {
		// A bridge as itself deletes its bridged users' messages in its
		// portals, when the remote network removed them (spec §10.4).
		// Anything else follows the usual rules for its own user.
		b := p.Bridge
		del = func(ctx context.Context, me store.User, id string) (*store.Message, int64, error) {
			m, seq, err := s.st.BridgeDelete(ctx, b, id)
			if e := herr.As(err); e != nil && e.Code == herr.Forbidden {
				return s.st.Delete(ctx, me, id)
			}
			return m, seq, err
		}
	}
	m, seq, err := del(r.Context(), p.User, r.PathValue("id"))
	if err != nil {
		herr.Write(w, err)
		return
	}
	if seq > 0 {
		s.notify(r.Context(), m.Conv)
	}
	writeJSON(w, 200, m)
}

func (s *Server) react(add bool) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		convID, seq, err := s.st.React(r.Context(), principal(r).User, r.PathValue("id"), r.PathValue("key"), add)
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

func (s *Server) search(w http.ResponseWriter, r *http.Request) {
	limit, err := intParam(r, "limit", 20, 1, 50)
	if err != nil {
		herr.Write(w, err)
		return
	}
	v := r.URL.Query()
	q := store.SearchQuery{Text: v.Get("q"), Conv: v.Get("conv"), From: v.Get("from"), Has: v.Get("has"),
		Similar: v.Get("similar") == "true", Cursor: v.Get("cursor"), Limit: int(limit)}
	for name, t := range map[string]*time.Time{"after": &q.After, "before": &q.Before} {
		if x := v.Get(name); x != "" {
			if *t, err = time.Parse(time.RFC3339, x); err != nil {
				herr.Write(w, herr.BadRequestf(name+" is a time like 2026-12-24T00:00:00Z"))
				return
			}
		}
	}
	res, err := s.st.Find(r.Context(), principal(r).User.ID, q)
	if err != nil {
		herr.Write(w, err)
		return
	}
	writeJSON(w, 200, res)
}
