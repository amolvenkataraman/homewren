// SPDX-License-Identifier: AGPL-3.0-or-later

package api

// Calls through a bridge (spec §10.11): the bridge's call endpoints, lines
// and the people allowed on them, transfers and usage.

import (
	"context"
	"log"
	"net/http"
	"regexp"
	"slices"
	"time"

	"homewren/internal/auth"
	"homewren/internal/herr"
	"homewren/internal/sfu"
	"homewren/internal/store"
)

var dtmfRE = regexp.MustCompile(`^[0-9*#A-D]{1,32}$`)

func (s *Server) bridgeCallRoutes(a func(http.HandlerFunc) http.HandlerFunc) {
	m := s.mux
	m.HandleFunc("GET /v1/me/lines", a(s.myLines))
	m.HandleFunc("GET /v1/me/lines/usage", a(s.myUsage))
	m.HandleFunc("GET /v1/me/bridges/{id}/usage", a(s.bridgeUsage(false)))
	m.HandleFunc("GET /v1/admin/bridges/{id}/usage", a(s.requireAdmin(s.bridgeUsage(true))))
	m.HandleFunc("PUT /v1/admin/bridges/{id}/lines/{line}/people/{addr}", a(s.requireAdmin(s.linePersonPut)))
	m.HandleFunc("DELETE /v1/admin/bridges/{id}/lines/{line}/people/{addr}", a(s.requireAdmin(s.linePersonDelete(true))))
	m.HandleFunc("DELETE /v1/me/bridges/{id}/lines/{line}/people/{addr}", a(s.linePersonDelete(false)))
	m.HandleFunc("POST /v1/calls/{id}/transfer", a(s.transferCall))
	m.HandleFunc("POST /v1/calls/{id}/transfer/complete", a(s.finishTransfer(false)))
	m.HandleFunc("DELETE /v1/calls/{id}/transfer", a(s.finishTransfer(true)))
	m.HandleFunc("POST /v1/bridge/conversations/{id}/call", a(s.bridgeOnly(s.bridgeStartCall)))
	m.HandleFunc("GET /v1/bridge/calls", a(s.bridgeOnly(s.bridgeCalls)))
	m.HandleFunc("POST /v1/bridge/calls/{id}/progress", a(s.bridgeOnly(s.bridgeProgress)))
	m.HandleFunc("POST /v1/bridge/calls/{id}/end", a(s.bridgeOnly(s.bridgeEndCall)))
	m.HandleFunc("PUT /v1/bridge/calls/{id}/cost", a(s.bridgeOnly(s.bridgeCallCost)))
}

// --- lines ---

func (s *Server) myLines(w http.ResponseWriter, r *http.Request) {
	if !s.callsOn(w) {
		return
	}
	ls, err := s.st.Lines(r.Context(), principal(r).User)
	if err != nil {
		herr.Write(w, err)
		return
	}
	writeJSON(w, 200, ls)
}

func (s *Server) linePersonPut(w http.ResponseWriter, r *http.Request) {
	b, ok := s.bridgeTarget(w, r, true)
	if !ok {
		return
	}
	var req struct {
		MinutesPerDay *int `json:"minutes_per_day"`
	}
	if r.ContentLength != 0 {
		if err := readJSON(w, r, &req); err != nil {
			herr.Write(w, err)
			return
		}
	}
	u, err := s.st.SetLinePerson(r.Context(), b, r.PathValue("line"), r.PathValue("addr"), req.MinutesPerDay, principal(r).User)
	if err != nil {
		herr.Write(w, err)
		return
	}
	s.hub.Wake(u.ID, b.OwnerID)
	writeJSON(w, 200, s.st.Live(s.st.BridgeByID(b.ID)))
}

func (s *Server) linePersonDelete(admin bool) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		b, ok := s.bridgeTarget(w, r, admin)
		if !ok {
			return
		}
		ctx := r.Context()
		u, live, err := s.st.RemoveLinePerson(ctx, b, r.PathValue("line"), r.PathValue("addr"))
		if err != nil {
			herr.Write(w, err)
			return
		}
		s.hub.Wake(u, b.OwnerID)
		for _, id := range live { // at once: a call they have on it ends (§10.11)
			res, err := s.st.EndForAccess(ctx, id)
			if err != nil {
				log.Printf("calls: ending %s: %v", id, err)
				continue
			}
			s.afterCall(ctx, res, nil)
		}
		writeJSON(w, 200, s.st.Live(s.st.BridgeByID(b.ID)))
	}
}

func usageDays(r *http.Request) (int, error) {
	d, err := intParam(r, "days", 30, 1, 90)
	return int(d), err
}

func (s *Server) writeUsage(w http.ResponseWriter, r *http.Request, bridge, user string) {
	d, err := usageDays(r)
	if err != nil {
		herr.Write(w, err)
		return
	}
	u, err := s.st.Usage(r.Context(), bridge, user, d)
	if err != nil {
		herr.Write(w, err)
		return
	}
	writeJSON(w, 200, u)
}

func (s *Server) myUsage(w http.ResponseWriter, r *http.Request) {
	s.writeUsage(w, r, "", principal(r).User.ID)
}

func (s *Server) bridgeUsage(admin bool) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if b, ok := s.bridgeTarget(w, r, admin); ok {
			s.writeUsage(w, r, b.ID, "")
		}
	}
}

// --- transfers ---

func (s *Server) transferCall(w http.ResponseWriter, r *http.Request) {
	if !s.callsOn(w) {
		return
	}
	var req struct {
		To   string `json:"to"`
		Mode string `json:"mode"`
	}
	if err := readJSON(w, r, &req); err != nil {
		herr.Write(w, err)
		return
	}
	p := principal(r)
	first, second, err := s.st.TransferCall(r.Context(), p.User, r.PathValue("id"), req.To, req.Mode)
	if err != nil {
		herr.Write(w, err)
		return
	}
	// Who takes it over wasn't told of a recording, and is heard through this
	// call while the two talk.
	s.media.StopRecording(first.Call.ID, "", sfu.RecTransfer, "")
	s.afterCall(r.Context(), second, nil)
	s.afterCall(r.Context(), first, p)
	writeJSON(w, 200, first.Call)
}

func (s *Server) finishTransfer(takeBack bool) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if !s.callsOn(w) {
			return
		}
		rs, err := s.st.FinishTransfer(r.Context(), principal(r).User, r.PathValue("id"), takeBack)
		if err != nil {
			herr.Write(w, err)
			return
		}
		for _, res := range rs {
			s.afterCall(r.Context(), res, nil)
		}
		w.WriteHeader(http.StatusNoContent)
	}
}

// settleTransfer brings the other call of a transfer in step (§10.11).
func (s *Server) settleTransfer(ctx context.Context, c *store.Call) {
	if c.Transfer == nil && c.From == nil {
		return
	}
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Second)
	defer cancel()
	rs, err := s.st.SettleTransfer(ctx, c)
	if err != nil {
		log.Printf("calls: transfer of %s: %v", c.ID, err)
	}
	for _, res := range rs {
		s.afterCall(ctx, res, nil)
	}
}

// --- the bridge's side ---

// bridgeJoin is a bridge's call.join: only in a call it carries, as the
// bridged person.
func (s *Server) bridgeJoin(ctx context.Context, p *auth.Principal, op callOpReq, sink *callSink) error {
	if op.Codec != "" {
		if _, ok := sfu.Codecs[op.Codec]; !ok {
			return herr.BadRequestf("codec is opus, G722, PCMU or PCMA")
		}
	}
	user, addr, err := s.st.BridgeMediaCheck(ctx, s.st.BridgeByID(p.Bridge.ID), op.Call)
	if err != nil {
		return err
	}
	return s.media.Join(op.Call, sfu.Who{Device: p.DeviceID, User: user, Addr: addr, Bridged: true, Carrier: true, Codec: op.Codec,
		Notices: slices.Contains(op.Notices, "recording")}, op.SID, sink)
}

func (s *Server) bridgeStartCall(w http.ResponseWriter, r *http.Request, b *store.Bridge) {
	if !s.callsOn(w) {
		return
	}
	var req struct {
		Line   string `json:"line"`
		Missed bool   `json:"missed"`
	}
	if err := readJSON(w, r, &req); err != nil {
		herr.Write(w, err)
		return
	}
	if !b.CallsOK() {
		herr.Write(w, herr.Forbiddenf("an admin hasn't allowed this bridge to carry calls"))
		return
	}
	// A leaked token can't ring someone's phones without end, nor fill their
	// chats. Two limits: robocalls that are only logged must not keep the
	// next person from ringing.
	allow := func(rings bool) error {
		l := s.bridgeMissedLimit
		if rings {
			l = s.bridgeCallLimit
		}
		if !l.Allow(b.ID) {
			return &herr.Error{Code: herr.RateLimited, Message: "too many incoming calls", RetryAfter: int(bridgeCallRefill.Seconds())}
		}
		return nil
	}
	res, err := s.st.BridgeStartCall(r.Context(), b, r.PathValue("id"), req.Line, req.Missed, allow)
	if err != nil {
		herr.Write(w, err)
		return
	}
	s.afterCall(r.Context(), res, nil)
	s.writeCallMedia(w, res)
}

func (s *Server) bridgeCalls(w http.ResponseWriter, r *http.Request, b *store.Bridge) {
	cs, err := s.st.BridgeCalls(r.Context(), b)
	if err != nil {
		herr.Write(w, err)
		return
	}
	writeJSON(w, 200, cs)
}

func (s *Server) bridgeProgress(w http.ResponseWriter, r *http.Request, b *store.Bridge) {
	var req struct{ State, Reason string }
	if err := readJSON(w, r, &req); err != nil {
		herr.Write(w, err)
		return
	}
	if !slices.Contains([]string{store.RemoteRinging, store.RemoteAnswered, store.RemoteBusy, store.RemoteNoAnswer,
		store.RemoteRefused, store.RemoteFailed, store.RemoteVoicemail}, req.State) {
		herr.Write(w, herr.BadRequestf("state is ringing, answered, busy, no_answer, refused, failed or voicemail"))
		return
	}
	res, err := s.st.BridgeProgress(r.Context(), b, r.PathValue("id"), req.State, req.Reason)
	s.bridgeCallDone(w, r, res, err)
}

func (s *Server) bridgeEndCall(w http.ResponseWriter, r *http.Request, b *store.Bridge) {
	var req struct{ Reason string }
	if r.ContentLength != 0 {
		if err := readJSON(w, r, &req); err != nil {
			herr.Write(w, err)
			return
		}
	}
	res, err := s.st.BridgeEndCall(r.Context(), b, r.PathValue("id"), req.Reason)
	s.bridgeCallDone(w, r, res, err)
}

func (s *Server) bridgeCallDone(w http.ResponseWriter, r *http.Request, res *store.CallResult, err error) {
	if err != nil {
		herr.Write(w, err)
		return
	}
	if s.media != nil {
		s.afterCall(r.Context(), res, nil)
	}
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) bridgeCallCost(w http.ResponseWriter, r *http.Request, b *store.Bridge) {
	var req struct {
		Amount   float64 `json:"amount"`
		Currency string  `json:"currency"`
	}
	if err := readJSON(w, r, &req); err != nil {
		herr.Write(w, err)
		return
	}
	if err := s.st.BridgeCallCost(r.Context(), b, r.PathValue("id"), req.Amount, req.Currency); err != nil {
		herr.Write(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// Incoming calls a bridge may start: a burst of 10 that ring, and of 30 that
// are only logged, then one of each every 6 seconds.
const (
	bridgeCallBurst   = 10
	bridgeMissedBurst = 30
	bridgeCallRefill  = 6 * time.Second
)
