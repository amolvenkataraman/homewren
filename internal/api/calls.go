// SPDX-License-Identifier: AGPL-3.0-or-later

package api

import (
	"context"
	"net/http"
	"time"

	"homewren/internal/auth"
	"homewren/internal/herr"
	"homewren/internal/sfu"
	"homewren/internal/store"
)

// Calls profile v2 (spec §6.9). homewren signals calls and is their media
// server too (internal/sfu; WebSocket signalling and presence in
// calls_v2.go), with clients' join and leave hints applied at once.

// callMedia tells a client how to set up media for one call: Calls profile
// v2, negotiated on its HFCP WebSocket, with no ICE servers at all.
type callMedia struct {
	V          int   `json:"v"`
	ICEServers []any `json:"ice_servers"`
}

type callResp struct {
	Call  *store.Call `json:"call"`
	Media callMedia   `json:"media"`
}

func (s *Server) callsOn(w http.ResponseWriter) bool {
	if s.media == nil {
		herr.Write(w, herr.NotFoundf("calls are not enabled on this server"))
		return false
	}
	return true
}

func durOr(d, def time.Duration) time.Duration {
	if d > 0 {
		return d
	}
	return def
}

// writeCallMedia answers start and join: the call, and how to set up its
// media (the client then sends call.join on its WebSocket; spec §6.9).
func (s *Server) writeCallMedia(w http.ResponseWriter, res *store.CallResult) {
	writeJSON(w, http.StatusOK, callResp{Call: res.Call, Media: callMedia{V: 2, ICEServers: []any{}}})
}

type startCallReq struct {
	Kind string `json:"kind"`
	Line string `json:"line"` // to a bridged person: which line to call from (§10.11)
}

// POST /v1/conversations/{id}/call: start a call, or join the one in progress.
func (s *Server) startCall(w http.ResponseWriter, r *http.Request) {
	if !s.callsOn(w) {
		return
	}
	var req startCallReq
	if err := readJSON(w, r, &req); err != nil {
		herr.Write(w, err)
		return
	}
	p := principal(r)
	if err := s.callsReach(r.Context(), p.User.ID, r.PathValue("id")); err != nil {
		herr.Write(w, err)
		return
	}
	res, err := s.st.StartCall(r.Context(), p.User, p.DeviceID, r.PathValue("id"), req.Kind, req.Line)
	if err != nil {
		herr.Write(w, err)
		return
	}
	s.afterCall(r.Context(), res, p)
	s.writeCallMedia(w, res)
}

// GET /v1/conversations/{id}/call: the call in progress, or null (404 for non-members).
func (s *Server) getCall(w http.ResponseWriter, r *http.Request) {
	if !s.callsOn(w) {
		return
	}
	c, err := s.st.CurrentCall(r.Context(), principal(r).User.ID, r.PathValue("id"))
	if err != nil {
		herr.Write(w, err)
		return
	}
	writeJSON(w, http.StatusOK, c)
}

// POST /v1/calls/{id}/join: answer or rejoin.
func (s *Server) joinCall(w http.ResponseWriter, r *http.Request) {
	if !s.callsOn(w) {
		return
	}
	p := principal(r)
	res, err := s.st.JoinCall(r.Context(), p.User, r.PathValue("id"))
	if err != nil {
		herr.Write(w, err)
		return
	}
	s.afterCall(r.Context(), res, p)
	s.writeCallMedia(w, res)
}

// POST /v1/calls/{id}/decline, /leave and /end answer 204.
func (s *Server) callAction(do func(ctx context.Context, p *auth.Principal, callID string) (*store.CallResult, error)) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if !s.callsOn(w) {
			return
		}
		p := principal(r)
		res, err := do(r.Context(), p, r.PathValue("id"))
		if err != nil {
			herr.Write(w, err)
			return
		}
		s.afterCall(r.Context(), res, p)
		w.WriteHeader(http.StatusNoContent)
	}
}

func (s *Server) declineCall(ctx context.Context, p *auth.Principal, id string) (*store.CallResult, error) {
	return s.st.DeclineCall(ctx, p.User, id)
}

func (s *Server) endCall(ctx context.Context, p *auth.Principal, id string) (*store.CallResult, error) {
	return s.st.EndCall(ctx, p.User, id)
}

// callLeft tells the XMPP side that someone here left a call.
func (s *Server) callLeft(call, user string) {
	if s.OnCallLeft != nil {
		s.OnCallLeft(call, user)
	}
}

// leaveCall applies the hint (this device left) together with who the
// media server has connected, so the call ends at once when the leaver was
// the last one in it, and closes this device's media session.
func (s *Server) leaveCall(ctx context.Context, p *auth.Principal, id string) (*store.CallResult, error) {
	res, err := s.st.LeaveCall(ctx, p.User, p.DeviceID, id, s.media.Connected(id))
	if err == nil {
		s.media.Leave(id, p.DeviceID, "", sfu.ReasonLeft)
		s.callLeft(id, p.User.ID)
	}
	return res, err
}

// afterCall wakes clients and sends pushes for what a call operation did.
// p is the acting user's device, or nil for the poller.
func (s *Server) afterCall(ctx context.Context, res *store.CallResult, p *auth.Principal) {
	if res == nil || res.Call == nil {
		return
	}
	c := res.Call
	if res.Started || res.Changed || res.Ended {
		var carrier []string
		if b := s.st.BridgeByID(c.BridgeID); b != nil {
			carrier = append(carrier, b.UserID)
		}
		s.notify(ctx, c.Conv, carrier...)
	}
	if res.Started {
		s.queueCallPush(c, "call", res.CallerID, store.PushFilter{Skip: []string{res.CallerID}})
		s.wakeCalls()
	}
	actingDevice := ""
	if p != nil {
		actingDevice = p.DeviceID
		if (res.Answered || res.Declined) && !res.Ended {
			// Answered or declined here: the user's other devices stop ringing.
			s.queueCallPush(c, "call.ended", res.CallerID, store.PushFilter{Only: []string{p.User.ID}, SkipDevice: p.DeviceID})
		}
	}
	if res.Ended {
		s.queueCallPush(c, "call.ended", res.CallerID, store.PushFilter{Skip: []string{res.CallerID}, SkipDevice: actingDevice})
		if res.MsgID != "" { // hosted here: the log message is the host's
			s.queueMsgPush(c.Conv, res.MsgID, res.CallerID, res.MsgN, res.SawIt...)
		}
		s.media.CloseCall(c.ID, sfu.ReasonEnded)
	}
	s.settleTransfer(ctx, c) // bridge_calls.go
}
