// SPDX-License-Identifier: AGPL-3.0-or-later

package api

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net/http"
	"strings"
	"time"

	"github.com/coder/websocket"

	"homewren/internal/auth"
	"homewren/internal/herr"
	"homewren/internal/safe"
	"homewren/internal/store"
)

const eventBatch = 500

// events is the long-poll: GET /v1/events?after=N&timeout=0..60 (spec §8).
func (s *Server) events(w http.ResponseWriter, r *http.Request) {
	p := principal(r)
	after, err := intParam(r, "after", 0, 0, 1<<62)
	if err != nil {
		herr.Write(w, err)
		return
	}
	timeout, err := intParam(r, "timeout", 0, 0, 60)
	if err != nil {
		herr.Write(w, err)
		return
	}
	// Subscribe before reading, so a commit between the read and the wait still wakes us.
	sub := s.hub.Subscribe(p.User.ID, p.DeviceID, false)
	defer s.hub.Unsubscribe(sub)
	// A bridge's feed is its presence: running while it polls (spec §6.12).
	if p.Bridge != nil && timeout > 0 {
		if id, ok := s.presenceIdent(p); ok {
			defer s.hub.Presence.Poll(id, p.DeviceID)()
		}
	}
	deadline := time.NewTimer(time.Duration(timeout) * time.Second)
	defer deadline.Stop()
	for first := true; ; first = false {
		if first {
			if err := s.checkCursor(r.Context(), after); err != nil {
				herr.Write(w, err)
				return
			}
		}
		evs, _, err := s.st.EventsAfter(r.Context(), p.User.ID, after, eventBatch)
		if err != nil {
			herr.Write(w, err)
			return
		}
		if len(evs) > 0 || timeout == 0 {
			writeEvents(w, after, evs)
			return
		}
		select {
		case <-sub.Wake:
		case <-deadline.C:
			writeEvents(w, after, nil)
			return
		case <-sub.Kill:
			herr.Write(w, herr.New(herr.AuthRequired, "session revoked"))
			return
		case <-s.closing:
			writeEvents(w, after, nil) // the server is stopping: an empty answer, the client polls again
			return
		case <-r.Context().Done():
			return
		}
	}
}

// BeginShutdown ends long-polls (with an empty answer) and closes WebSockets
// (going away), so http.Server.Shutdown doesn't wait its whole deadline on
// them and clients reconnect to the next process at once.
func (s *Server) BeginShutdown() {
	s.closeOnce.Do(func() { close(s.closing) })
}

// checkCursor refuses a position from another history: the server was
// restored from a backup, and the position is from what happened after that
// backup. Following from there would silently skip events, so the client must
// start again from GET /sync (spec §8, events.resync).
func (s *Server) checkCursor(ctx context.Context, after int64) error {
	if after == 0 {
		return nil
	}
	p, cur, err := s.st.PositionOf(ctx, after)
	switch {
	case err != nil:
		return err
	case p == store.PositionAhead:
		return herr.New(herr.EventsResync, fmt.Sprintf("this server's events end at %d, before your position %d (restored from a backup?): call GET /sync and follow from its seq", cur, after))
	case p == store.PositionLost:
		return herr.New(herr.EventsResync, fmt.Sprintf("this server was restored from a backup made before your position %d: call GET /sync and follow from its seq", after))
	}
	return nil
}

func writeEvents(w http.ResponseWriter, after int64, evs []store.Event) {
	next := after
	if len(evs) > 0 {
		next = evs[len(evs)-1].Seq
	}
	if evs == nil {
		evs = []store.Event{}
	}
	writeJSON(w, 200, map[string]any{"next": next, "now": time.Now().UTC(), "events": evs})
}

// clientOp is a WebSocket frame from the client.
type clientOp struct {
	Op    string `json:"op"`
	Token string `json:"token"`
	After int64  `json:"after"`
	Conv  string `json:"conv"`
	On    bool   `json:"on"`
	raw   []byte // the frame, for ops with their own shape (call.*, calls_v2.go)
}

type wsConn struct {
	c *websocket.Conn
}

func (wc *wsConn) send(ctx context.Context, v any) error {
	b, err := json.Marshal(v)
	if err != nil {
		return err
	}
	return wc.raw(ctx, b)
}

func (wc *wsConn) raw(ctx context.Context, b []byte) error {
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	return wc.c.Write(ctx, websocket.MessageText, b)
}

func wsError(code, msg string) map[string]any {
	return map[string]any{"op": "error", "error": map[string]string{"code": code, "message": msg}}
}

// ws is the WebSocket: auth, then sync, then pushed events and ephemeral frames.
func (s *Server) ws(w http.ResponseWriter, r *http.Request) {
	// Web clients are hosted on other origins. Auth is a token sent in the
	// first frame (never a cookie), so cross-origin sockets carry no ambient
	// credentials; still, honour the configured origin list.
	opts := &websocket.AcceptOptions{}
	if s.allowedOrigin("*") == "*" {
		opts.InsecureSkipVerify = true
	} else {
		for _, o := range s.cfg.CORSOrigins {
			opts.OriginPatterns = append(opts.OriginPatterns, strings.TrimPrefix(strings.TrimPrefix(o, "https://"), "http://"))
		}
	}
	c, err := websocket.Accept(w, r, opts)
	if err != nil {
		return
	}
	defer c.CloseNow()
	c.SetReadLimit(64 << 10)
	ctx := r.Context()
	wc := &wsConn{c: c}
	defer s.callsClosed(wc) // media sessions this socket signalled wait to be re-attached

	// Authenticate: ?token= or a first {"op":"auth"} frame within 10 seconds.
	tok := r.URL.Query().Get("token")
	if tok == "" {
		actx, cancel := context.WithTimeout(ctx, 10*time.Second)
		_, b, err := c.Read(actx)
		cancel()
		var op clientOp
		if err != nil || json.Unmarshal(b, &op) != nil || op.Op != "auth" {
			wc.send(ctx, wsError(herr.AuthRequired, "send {\"op\":\"auth\",\"token\":…} first"))
			c.Close(websocket.StatusPolicyViolation, "auth required")
			return
		}
		tok = op.Token
	}
	p, err := auth.Resolve(ctx, s.st, tok)
	if err != nil {
		code := herr.Internal
		if e := herr.As(err); e != nil {
			code = e.Code
		}
		wc.send(ctx, wsError(code, "authentication failed"))
		c.Close(websocket.StatusPolicyViolation, "auth failed")
		return
	}
	// The socket skips the HTTP middleware, so mark bridges and bots here as
	// bridgeAct and botGate do: the call and presence guards depend on it.
	if e := s.wsKind(p); e != nil {
		wc.send(ctx, wsError(e.Code, e.Message))
		c.Close(websocket.StatusPolicyViolation, "auth failed")
		return
	}

	sub := s.hub.Subscribe(p.User.ID, p.DeviceID, true)
	defer s.hub.Unsubscribe(sub)
	// Signed out between the check above and now: nothing would close this
	// socket later.
	if _, err := auth.Resolve(ctx, s.st, tok); err != nil {
		c.Close(websocket.StatusPolicyViolation, "auth failed")
		return
	}

	// Presence (spec §6.12): a connected socket is a device. A person's
	// counts as active until it says otherwise; a bridge's makes it running.
	budget := newWSBudget() // wsrate.go
	wp := &wsPresence{}
	if id, ok := s.presenceIdent(p); ok {
		wp.ident, wp.person = id, id.Owner == ""
		wp.sess = s.hub.Presence.Connect(id, true)
		defer wp.sess.Close()
	}

	ops := make(chan clientOp)
	go func() {
		defer close(ops)
		defer safe.Recover("WebSocket reader")
		for {
			_, b, err := c.Read(ctx)
			if err != nil {
				return
			}
			var op clientOp
			if json.Unmarshal(b, &op) != nil {
				op.Op = "invalid"
			}
			op.raw = b
			select {
			case ops <- op:
			case <-ctx.Done():
				return
			}
		}
	}()

	cursor := int64(-1) // not syncing until the client sends {"op":"sync"}
	push := func(always bool) error {
		if cursor < 0 {
			return nil
		}
		for {
			evs, more, err := s.st.EventsAfter(ctx, p.User.ID, cursor, eventBatch)
			if err != nil {
				return err
			}
			if len(evs) == 0 && !always {
				return nil
			}
			next := cursor
			if len(evs) > 0 {
				next = evs[len(evs)-1].Seq
			}
			if evs == nil {
				evs = []store.Event{}
			}
			if err := wc.send(ctx, map[string]any{"op": "events", "next": next, "now": time.Now().UTC(), "events": evs}); err != nil {
				return err
			}
			cursor = next
			always = false
			if !more {
				return nil
			}
		}
	}

	ping := time.NewTicker(30 * time.Second)
	defer ping.Stop()
	heard := time.Now() // the client's last op: a talking client needs no ping (WSQuietPing)
	for {
		var err error
		select {
		case op, ok := <-ops:
			if !ok {
				return
			}
			heard = time.Now()
			if ok, warn, closeIt := budget.op(op.Op, time.Now()); !ok {
				if closeIt {
					c.Close(websocket.StatusPolicyViolation, "too many ops")
					return
				}
				if warn {
					err = wc.send(ctx, map[string]any{"op": "error", "error": map[string]any{
						"code": herr.RateLimited, "message": "too many WebSocket ops; slow down", "retry_after": 1}})
				}
				break
			}
			switch op.Op {
			case "sync":
				if op.After < 0 {
					err = wc.send(ctx, wsError(herr.BadRequest, "after must be >= 0"))
					break
				}
				if he := herr.As(s.checkCursor(ctx, op.After)); he != nil {
					cursor = -1 // nothing more until a sync from a good position
					err = wc.send(ctx, wsError(he.Code, he.Message))
					break
				}
				cursor = op.After
				err = push(true)
			case "typing":
				err = s.typing(ctx, wc, p, op)
			case "presence":
				err = s.presenceOp(ctx, wc, p, sub, wp, op.raw)
			case "ping":
				err = wc.send(ctx, map[string]string{"op": "pong"})
			case "auth":
			case "call.join", "call.answer", "call.candidate", "call.mute", "call.leave", "call.dtmf", "call.recording_ok":
				err = s.callOp(ctx, wc, p, op.raw)
			default:
				err = wc.send(ctx, wsError(herr.BadRequest, "unknown op"))
			}
		case <-sub.Wake:
			// Coalesce: a busy conversation wakes every socket for every
			// message; waiting a few ms lets one query fetch several events
			// (fewer database round trips under load, ~10 ms added latency).
			t := time.NewTimer(wakeCoalesce)
			select {
			case <-t.C:
			case <-ctx.Done():
				t.Stop()
				return
			}
			select { // drop a wake that arrived meanwhile: this push covers it
			case <-sub.Wake:
			default:
			}
			err = push(false)
		case f := <-sub.Eph:
			err = wc.raw(ctx, f)
		case <-sub.Kill:
			wc.send(ctx, map[string]any{"op": "events", "next": cursor, "events": []any{}})
			c.Close(websocket.StatusPolicyViolation, "session revoked")
			return
		case <-s.closing:
			c.Close(websocket.StatusGoingAway, "server restarting")
			return
		case <-ping.C:
			if time.Since(heard) < WSQuietPing {
				break // it's alive: don't wake a phone that pings on its own schedule
			}
			pctx, cancel := context.WithTimeout(ctx, 10*time.Second)
			err = c.Ping(pctx)
			cancel()
		case <-ctx.Done():
			return
		}
		if err != nil {
			if !errors.Is(err, context.Canceled) && websocket.CloseStatus(err) == -1 {
				log.Printf("ws %s: %v", p.DeviceID, err)
			}
			return
		}
	}
}

// wsKind sets p.Bridge or p.Bot for a bridge's or bot's token, like the
// bridgeAct and botGate middleware, and refuses a disabled bridge or a
// deleted bot.
func (s *Server) wsKind(p *auth.Principal) *herr.Error {
	if b := s.st.BridgeOfUser(p.User.ID); b != nil {
		if e := b.UseErr(); e != nil {
			return e
		}
		p.Bridge = b
		return nil
	}
	if b := s.st.BotOf(p.User.ID); b != nil {
		p.Bot = b
		return nil
	}
	if p.User.Kind == "bot" {
		return herr.New(herr.AuthRequired, "this bot was deleted")
	}
	return nil
}

// wakeCoalesce is how long a WebSocket waits after a wake before fetching events.
const wakeCoalesce = 10 * time.Millisecond

func (s *Server) typing(ctx context.Context, wc *wsConn, p *auth.Principal, op clientOp) error {
	addr, others, err := s.st.Typing(ctx, p.User, op.Conv)
	if err != nil {
		if e := herr.As(err); e != nil {
			return wc.send(ctx, wsError(e.Code, e.Message))
		}
		return err
	}
	people := others[:0:0] // typing never reaches bots (spec §11.2)
	for _, id := range others {
		if s.st.BotOf(id) == nil {
			people = append(people, id)
		}
	}
	others = people
	frame, _ := json.Marshal(ephemeralFrame{Op: "ephemeral", Event: ephemeralEvent{
		Type: "typing", Conv: op.Conv, At: time.Now().UTC(),
		Data: map[string]any{"addr": addr, "on": op.On}}})
	s.hub.Ephemeral(others, p.DeviceID, frame)
	return nil
}
