// SPDX-License-Identifier: AGPL-3.0-or-later

package api

import (
	"context"
	"encoding/json"
	"errors"
	"log"
	"slices"
	"sync"
	"time"

	"homewren/internal/auth"
	"homewren/internal/config"
	"homewren/internal/herr"
	"homewren/internal/safe"
	"homewren/internal/sfu"
	"homewren/internal/store"
)

// Calls profile v2 (spec §6.9): homewren is the media server. Media sessions
// are negotiated over the HFCP WebSocket (call.* ops); the in-process SFU
// (internal/sfu) says who is connected the moment it changes, so nothing
// is polled.

// Media is the in-process SFU as the API uses it (*sfu.SFU; tests use a fake).
type Media interface {
	Linker // calls between servers (fed_calls.go)
	SetPresence(fn func(callID string))
	Join(callID string, who sfu.Who, sid string, sig sfu.Signal) error
	Answer(callID, device, sid, sdp string) error
	Candidate(callID, device, sid string, c sfu.ICECandidate) error
	Mute(callID, device, sid string, audio, video, screen bool) error
	DTMF(callID, device, sid, digits string) error
	Leave(callID, device, sid, reason string)
	Detach(sig sfu.Signal)
	Connected(callID string) []string
	Sessions(callID string) []sfu.Who
	Calls() []string
	CloseCall(callID, reason string)
	AskRecording(ctx context.Context, callID string, r sfu.Recording) error
	BeginRecording(callID, id string, to sfu.Recorder) error
	ConfirmRecording(callID, device, sid, id string) error
	StopRecording(callID, id, reason, who string) bool
	SetRecordingEnded(fn func(callID, id, reason, who string))
	SetRecordingHeard(fn func(callID, id string, users []string))
	UDPPort() int
	TCPPort() int
}

// EnableCalls turns on the Calls profile with this media server.
func (s *Server) EnableCalls(m Media) {
	s.media = m
	s.callWake = make(chan struct{}, 1)
	m.SetPresence(s.callPresence)
	m.SetRecordingEnded(s.recordingEnded)
	m.SetRecordingHeard(s.recordingHeard)
	s.setFeatures() // spec §2.1: calls
}

// callsDiscovery is discovery's "calls" object: the profile version and
// the media ports (informational: the addresses come in the SDP).
func (s *Server) callsDiscovery() map[string]any {
	d := map[string]any{"v": 2, "udp": s.media.UDPPort(), "recording": s.st.Settings().CallRecording}
	if p := s.media.TCPPort(); p != 0 {
		d["tcp"] = p
	}
	return d
}

// callPresence: who is connected to a call changed. Apply it now.
func (s *Server) callPresence(callID string) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	s.observeCall(ctx, callID, s.callTiming())
}

func (s *Server) callTiming() store.CallTiming {
	return store.CallTiming{
		RingTimeout: durOr(s.cfg.CallRingTimeout, config.DefaultCallRingTimeout),
		EmptyGrace:  durOr(s.cfg.CallEmptyGrace, config.DefaultCallEmptyGrace),
	}
}

// observeCall drops media sessions that may no longer be in the call (left,
// removed, held, disabled, revoked), then records who is connected and
// applies the call's deadlines.
func (s *Server) observeCall(ctx context.Context, callID string, t store.CallTiming) {
	var away []sfu.Who // on other servers
	who := slices.DeleteFunc(s.media.Sessions(callID), func(w sfu.Who) bool {
		if w.Peer != "" {
			away = append(away, w)
		}
		return w.Peer != ""
	})
	if len(who) > 0 {
		devices := make([]string, len(who))
		for i, w := range who {
			devices[i] = w.Device
		}
		allowed, err := s.st.CallMediaAllowed(ctx, callID, devices)
		if err != nil {
			if ctx.Err() == nil {
				log.Printf("calls: members of %s: %v", callID, err)
			}
			return
		}
		for _, d := range devices {
			if !slices.Contains(allowed, d) {
				s.media.Leave(callID, d, "", sfu.ReasonRemoved)
			}
		}
	}
	conv, host, err := s.st.CallHost(ctx, callID)
	if err == nil && host == nil {
		err = s.checkLinks(ctx, callID, away)
	}
	if err != nil && herr.As(err) == nil {
		if ctx.Err() == nil {
			log.Printf("calls: %s: %v", callID, err)
		}
		return
	}
	if host != nil {
		s.checkReplica(ctx, callID, conv, *host)
		return // the host counts who is in it
	}
	res, err := s.st.ObserveCall(ctx, callID, s.media.Connected(callID), false, t)
	if err != nil {
		if e := herr.As(err); e != nil && e.Code == herr.NotFound {
			s.media.CloseCall(callID, sfu.ReasonEnded)
			return
		}
		if ctx.Err() == nil {
			log.Printf("calls: observe %s: %v", callID, err)
		}
		return
	}
	s.afterCall(ctx, res, nil)
}

// wakeCalls tells the sweep a call started.
func (s *Server) wakeCalls() {
	select {
	case s.callWake <- struct{}{}:
	default:
	}
}

// RunCalls first ends the calls a previous run left in progress (their
// media died with it), then sweeps the live calls every CallSweep for their
// deadlines (nobody answered, the room stayed empty) and for members who
// may no longer be in them, and closes media sessions of calls that ended.
// It sleeps while there are no calls. Start it once; it stops with ctx.
func (s *Server) RunCalls(ctx context.Context) {
	if s.media == nil {
		return
	}
	stale, err := s.st.EndStaleCalls(ctx)
	if err != nil && ctx.Err() == nil {
		log.Printf("calls: ending calls from before the restart: %v", err)
	}
	for _, res := range stale {
		s.afterCall(ctx, res, nil)
	}
	s.finishRecordings(ctx)
	safe.Loop(ctx, "calls sweep", s.sweepCalls) // a panic restarts the sweep, not the stale-call cleanup
}

// sweepCalls watches live calls for deadlines and members (RunCalls).
func (s *Server) sweepCalls(ctx context.Context) {
	interval := durOr(s.cfg.CallSweep, config.DefaultCallSweep)
	for {
		live, err := s.st.LiveCalls(ctx)
		if err != nil && ctx.Err() == nil {
			log.Printf("calls: %v", err)
		}
		t := s.callTiming()
		for _, id := range live {
			if ctx.Err() != nil {
				return
			}
			s.observeCall(ctx, id, t)
		}
		if err == nil {
			for _, id := range s.media.Calls() {
				if !slices.Contains(live, id) {
					s.media.CloseCall(id, sfu.ReasonEnded)
				}
			}
		}
		wait := interval
		if err == nil && len(live) == 0 && len(s.media.Calls()) == 0 {
			wait = time.Minute // nothing to watch: sleep until a call starts
		}
		tm := time.NewTimer(wait)
		select {
		case <-ctx.Done():
			tm.Stop()
			return
		case <-s.callWake:
			tm.Stop()
		case <-tm.C:
		}
	}
}

// ---- signalling on the WebSocket ----

// callSink is a WebSocket's outbox for media frames: the SFU never blocks
// on a slow socket (frames beyond the buffer are dropped; offers are re-sent).
type callSink struct {
	ch chan []byte

	mu     sync.Mutex
	tokens float64 // call ops the socket may still send (20 a second, burst 40)
	at     time.Time
}

func (k *callSink) Send(b []byte) bool {
	select {
	case k.ch <- b:
		return true
	default:
		return false
	}
}

func (k *callSink) allow(now time.Time) bool {
	k.mu.Lock()
	defer k.mu.Unlock()
	if k.at.IsZero() {
		k.tokens = 40
	} else {
		k.tokens = min(40, k.tokens+now.Sub(k.at).Seconds()*20)
	}
	k.at = now
	if k.tokens < 1 {
		return false
	}
	k.tokens--
	return true
}

// sinkFor returns this socket's sink, starting its writer on first use.
func (s *Server) sinkFor(ctx context.Context, wc *wsConn) *callSink {
	if v, ok := s.callSinks.Load(wc); ok {
		return v.(*callSink)
	}
	k := &callSink{ch: make(chan []byte, 256)}
	if v, loaded := s.callSinks.LoadOrStore(wc, k); loaded {
		return v.(*callSink)
	}
	go func() {
		defer safe.Recover("call signalling writer")
		for {
			select {
			case b := <-k.ch:
				if wc.raw(ctx, b) != nil {
					return
				}
			case <-ctx.Done():
				return
			}
		}
	}()
	return k
}

// callsClosed: the socket went away. Its media sessions keep going for a
// while, waiting for the device to re-attach (call.join with the same sid).
func (s *Server) callsClosed(wc *wsConn) {
	v, ok := s.callSinks.LoadAndDelete(wc)
	if ok && s.media != nil {
		s.media.Detach(v.(*callSink))
	}
}

// callOpReq is a call.* frame from a client.
type callOpReq struct {
	Op        string            `json:"op"`
	Call      string            `json:"call"`
	SID       string            `json:"sid"`
	SDP       string            `json:"sdp"`
	Candidate *sfu.ICECandidate `json:"candidate"`
	Codec     string            `json:"codec"`  // a bridge's call.join
	Digits    string            `json:"digits"` // call.dtmf
	Audio     bool              `json:"audio"`
	Video     bool              `json:"video"`
	Screen    bool              `json:"screen"`
	Notices   []string          `json:"notices"` // call.join: what this device tells its person about ("recording")
	Small     bool              `json:"small"`   // call.join: this app can send a small copy of its camera
	ID        string            `json:"id"`      // call.recording_ok: the recording
}

// callOp handles call.join, call.answer, call.candidate, call.mute,
// call.recording_ok, call.dtmf and call.leave. Failures answer an error frame naming the call and sid; the
// socket stays open.
func (s *Server) callOp(ctx context.Context, wc *wsConn, p *auth.Principal, raw []byte) error {
	var op callOpReq
	if err := json.Unmarshal(raw, &op); err != nil {
		return wc.send(ctx, wsError(herr.BadRequest, "malformed call op"))
	}
	fail := func(err error) error {
		code, msg := herr.Internal, "internal error"
		switch {
		case errors.Is(err, sfu.ErrLimit):
			code, msg = herr.RateLimited, "this call is full, or you are in too many calls"
		case errors.Is(err, sfu.ErrBadSID):
			code, msg = herr.BadRequest, err.Error()
		case errors.Is(err, sfu.ErrNoSession):
			code, msg = herr.NotFound, "no such media session (send call.join)"
		case herr.As(err) != nil:
			code, msg = herr.As(err).Code, herr.As(err).Message
		default:
			if err != nil {
				code, msg = herr.BadRequest, err.Error()
			}
		}
		f := wsError(code, msg)
		f["call"], f["sid"] = op.Call, op.SID
		return wc.send(ctx, f)
	}
	switch {
	case s.media == nil:
		return fail(herr.NotFoundf("calls are not enabled on this server"))
	case p.Bot != nil:
		return fail(herr.Forbiddenf("bots can't be in calls"))
	case p.Bridge != nil && (!s.st.BridgeByID(p.Bridge.ID).CallsOK() || op.Op == "call.dtmf"):
		return fail(herr.Forbiddenf("bridges can't be in calls unless an admin allowed it (spec §10.11)"))
	}
	sink := s.sinkFor(ctx, wc)
	if !sink.allow(time.Now()) {
		return fail(herr.New(herr.RateLimited, "too many call ops"))
	}
	var err error
	switch op.Op {
	case "call.join":
		if p.Bridge != nil {
			err = s.bridgeJoin(ctx, p, op, sink) // bridge_calls.go
			break
		}
		var addr string
		var bridged bool
		if bridged, err = s.st.CallIsBridged(ctx, op.Call); err != nil {
			break
		}
		if addr, err = s.st.CallMediaCheck(ctx, p.User, p.DeviceID, op.Call); err == nil {
			err = s.media.Join(op.Call, sfu.Who{Device: p.DeviceID, User: p.User.ID, Addr: addr, Bridged: bridged, Notices: slices.Contains(op.Notices, "recording"), Small: op.Small}, op.SID, sink)
			if err == nil {
				go s.keepLink(op.Call) // nothing to do for a call hosted here
			}
		}
	case "call.answer":
		err = s.media.Answer(op.Call, p.DeviceID, op.SID, op.SDP)
	case "call.candidate":
		if op.Candidate == nil {
			err = herr.BadRequestf("candidate is required")
		} else {
			err = s.media.Candidate(op.Call, p.DeviceID, op.SID, *op.Candidate)
		}
	case "call.mute":
		err = s.media.Mute(op.Call, p.DeviceID, op.SID, op.Audio, op.Video, op.Screen)
	case "call.dtmf":
		if !dtmfRE.MatchString(op.Digits) {
			err = herr.BadRequestf("digits are 1 to 32 of 0-9 * # A-D")
		} else {
			err = s.media.DTMF(op.Call, p.DeviceID, op.SID, op.Digits)
		}
	case "call.recording_ok":
		err = s.media.ConfirmRecording(op.Call, p.DeviceID, op.SID, op.ID)
	case "call.leave":
		s.media.Leave(op.Call, p.DeviceID, op.SID, sfu.ReasonLeft)
	default:
		err = herr.BadRequestf("unknown call op")
	}
	if err != nil {
		return fail(err)
	}
	return nil
}
