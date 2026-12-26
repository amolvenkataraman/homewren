// SPDX-License-Identifier: AGPL-3.0-or-later

package api

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"strings"

	"homewren/internal/auth"
	"homewren/internal/herr"
	"homewren/internal/sfu"
	"homewren/internal/store"
)

// XMPPCalls is the Calls profile for XMPP apps (spec §14.14; it is
// xmpp.Calls). What they do goes through the handlers of §6.9, as the
// app's person and device: the same rules, pushes, and forwarding to the
// server that hosts the conversation.
type XMPPCalls struct {
	s *Server
	m AppMedia
}

// AppMedia is the media server's side of it (*sfu.SFU).
type AppMedia interface {
	JoinApp(callID string, who sfu.Who, sid string, sig sfu.Signal, m sfu.AppMedia) ([]string, error)
	AnswerApp(callID, device, sid string, answers []string) error
	CandidateApp(callID, device, sid string, n int, candidate string) error
	Candidates() []string
}

// XMPPCalls is nil while calls are off.
func (s *Server) XMPPCalls() *XMPPCalls {
	if m, ok := s.media.(AppMedia); ok {
		return &XMPPCalls{s, m}
	}
	return nil
}

// answer is a ResponseWriter that keeps what the handler said.
type answer struct {
	h    http.Header
	code int
	b    bytes.Buffer
}

func (a *answer) Header() http.Header         { return a.h }
func (a *answer) WriteHeader(c int)           { a.code = c }
func (a *answer) Write(b []byte) (int, error) { return a.b.Write(b) }

func (c *XMPPCalls) do(ctx context.Context, u store.User, device, pattern, id string, h http.HandlerFunc, in any) (*store.Call, error) {
	body, _ := json.Marshal(in)
	r, err := http.NewRequestWithContext(auth.WithPrincipal(ctx, &auth.Principal{User: u, DeviceID: device}), "POST",
		"/"+strings.TrimPrefix(pattern, "POST /"), bytes.NewReader(body))
	if err != nil {
		return nil, err
	}
	r.Header.Set("Content-Type", "application/json")
	r.Pattern = pattern
	r.SetPathValue("id", id)
	w := &answer{h: http.Header{}, code: http.StatusOK}
	c.s.fedRoute(h)(w, r)
	if w.code >= 400 {
		var e struct {
			Error struct{ Code, Message string } `json:"error"`
		}
		_ = json.Unmarshal(w.b.Bytes(), &e)
		return nil, &herr.Error{Code: e.Error.Code, HTTP: w.code, Message: e.Error.Message}
	}
	var out callResp
	if w.b.Len() > 0 {
		if err := json.Unmarshal(w.b.Bytes(), &out); err != nil {
			return nil, err
		}
	}
	return out.Call, nil
}

func (c *XMPPCalls) Start(ctx context.Context, u store.User, device, conv, kind string) (*store.Call, error) {
	return c.do(ctx, u, device, "POST /v1/conversations/{id}/call", conv, c.s.startCall, startCallReq{Kind: kind})
}

func (c *XMPPCalls) Join(ctx context.Context, u store.User, device, call string) error {
	_, err := c.do(ctx, u, device, "POST /v1/calls/{id}/join", call, c.s.joinCall, nil)
	return err
}

func (c *XMPPCalls) Decline(ctx context.Context, u store.User, device, call string) error {
	_, err := c.do(ctx, u, device, "POST /v1/calls/{id}/decline", call, c.s.callAction(c.s.declineCall), nil)
	return err
}

func (c *XMPPCalls) Leave(ctx context.Context, u store.User, device, call string) error {
	_, err := c.do(ctx, u, device, "POST /v1/calls/{id}/leave", call, c.s.callAction(c.s.leaveCall), nil)
	return err
}

func (c *XMPPCalls) End(ctx context.Context, u store.User, device, call string) error {
	_, err := c.do(ctx, u, device, "POST /v1/calls/{id}/end", call, c.s.callAction(c.s.endCall), nil)
	return err
}

// JoinMedia is call.join for an app that speaks Jingle.
func (c *XMPPCalls) JoinMedia(ctx context.Context, u store.User, device, call, sid string, sig sfu.Signal, m sfu.AppMedia) ([]string, error) {
	if bridged, err := c.s.st.CallIsBridged(ctx, call); err != nil {
		return nil, err
	} else if bridged {
		return nil, herr.Forbiddenf("phone calls need an HFCP app")
	}
	addr, err := c.s.st.CallMediaCheck(ctx, u, device, call)
	if err != nil {
		return nil, err
	}
	out, err := c.m.JoinApp(call, sfu.Who{Device: device, User: u.ID, Addr: addr}, sid, sig, m)
	if err == nil {
		go c.s.keepLink(call)
	}
	return out, err
}

func (c *XMPPCalls) Answer(call, device, sid string, answers []string) error {
	return c.m.AnswerApp(call, device, sid, answers)
}

func (c *XMPPCalls) Candidate(call, device, sid string, n int, candidate string) error {
	return c.m.CandidateApp(call, device, sid, n, candidate)
}

func (c *XMPPCalls) Mute(call, device, sid string, audio, video bool) error {
	return c.s.media.Mute(call, device, sid, audio, video, false)
}

// MediaAddrs are the media port's addresses, "udp 192.0.2.1:7882".
func (c *XMPPCalls) MediaAddrs() []string { return c.m.Candidates() }
