// SPDX-License-Identifier: AGPL-3.0-or-later

package xmpp

import (
	"context"
	"encoding/json"
	"strconv"
	"sync"
	"sync/atomic"
	"time"

	"homewren/internal/hub"
	"homewren/internal/store"
)

// session is a bound resource: one HFCP device. It outlives its connection
// while it waits to be resumed (XEP-0198).
type session struct {
	srv      *Server
	user     store.User // Addr is the localpart
	device   string
	resource string
	bare     string
	full     string
	sub      *hub.Sub
	cursor   int64 // events up to here are delivered
	ctx      context.Context
	cancel   context.CancelFunc

	mu        sync.Mutex
	conn      *xconn // nil while detached
	available bool   // sent initial presence
	presence  *Element
	carbons   bool
	inactive  bool   // CSI
	show      string // the latest available presence's <show>
	pres      *hub.PresenceSession
	farRooms  map[string]bool   // rooms on other servers this app joined (presence.go)
	rooms     map[string]string // joined groups: conversation id -> our nick
	ended     bool

	// Remote XMPP contacts (remote.go): stanzas go to their server.
	remote bool
	sink   func(*Element)
	roomTo map[string]string // conversation id -> the occupant's full JID

	// Components (component.go): set on sessions that apply a gateway's
	// stanzas as its users, so sends are the bridge's.
	comp *compCtx

	jmu       sync.Mutex
	calls     map[string]*jcall   // this app's calls, by call id (jingle.go)
	callsDone bool                // the app is gone
	asked     map[string]question // to a contact's apps, by iq id (unbundled)
	hadCalls  atomic.Bool         // ever
	told      map[string]bool     // a contact's: calls their app knew of, until logged (offered)
	born      time.Time           // a contact's: when this server began to follow them

	// Stream management.
	smOn      bool
	smID      string
	inH       uint32
	outH      uint32
	queue     []queued
	lastR     time.Time
	detachedT *time.Timer
}

type queued struct {
	h    uint32
	data []byte
}

const maxQueue = 5000 // unacknowledged stanzas before a detached session is dropped

func newSession(s *Server, u store.User, device, resource string) *session {
	bare := s.userJID(u.Addr)
	return &session{srv: s, user: u, device: device, resource: resource, bare: bare, full: bare + "/" + resource,
		rooms: map[string]string{}}
}

// start registers the session and begins delivering events from now on;
// older messages come from MAM.
func (ss *session) start(parent context.Context, c *xconn) {
	ss.ctx, ss.cancel = context.WithCancel(context.WithoutCancel(parent))
	ss.conn = c
	ss.sub = ss.srv.hub.Subscribe(ss.user.ID, ss.device, true)
	ss.cursor, _ = ss.srv.st.CurrentSeq(ss.ctx)
	ss.srv.register(ss)
	go ss.runSafe()
}

// runSafe is run in a goroutine: a panic ends the session (or, for a remote
// contact, stops following them until their next stanza) but not homewren.
func (ss *session) runSafe() {
	defer catch("session "+ss.full, func() {
		if ss.remote {
			ss.srv.dropRemote(ss)
		} else {
			ss.end("internal-server-error", "")
		}
	})
	ss.run()
}

// serve reads stanzas from c until it closes, then detaches or ends.
func (ss *session) serve(c *xconn) {
	defer catch("session "+ss.full, func() { ss.end("internal-server-error", "") })
	for {
		el, err := c.next()
		if err != nil {
			ss.detach(c)
			return
		}
		ss.mu.Lock()
		current := ss.conn == c
		ss.mu.Unlock()
		if !current {
			return
		}
		switch {
		case el.NS() == nsSM:
			ss.handleSM(el)
		case el.NS() == nsCSI:
			ss.mu.Lock()
			ss.inactive = el.Name() == "inactive"
			ss.mu.Unlock()
			ss.applyPresence() // inactive (in the background) is idle
		case el.Name() == "iq" || el.Name() == "message" || el.Name() == "presence":
			ss.mu.Lock()
			if ss.smOn {
				ss.inH++
			}
			ss.mu.Unlock()
			ss.handle(el)
		default:
			c.streamError("unsupported-stanza-type", "")
			ss.detach(c)
			return
		}
	}
}

// send delivers a stanza, keeping it for resending until acknowledged.
func (ss *session) send(el *Element) {
	if ss.sink != nil {
		ss.sink(el)
		return
	}
	data := el.Bytes()
	ss.mu.Lock()
	defer ss.mu.Unlock()
	if ss.ended {
		return
	}
	if ss.smOn {
		ss.outH++
		ss.queue = append(ss.queue, queued{ss.outH, data})
		if len(ss.queue) > maxQueue {
			go ss.end("resource-constraint", "too many unacknowledged stanzas")
			return
		}
	}
	if ss.conn != nil {
		if ss.conn.write(data) != nil {
			return
		}
		if ss.smOn && len(ss.queue)%10 == 0 && time.Since(ss.lastR) > time.Second {
			ss.lastR = time.Now()
			ss.conn.writeString(`<r xmlns="` + nsSM + `"/>`)
		}
	}
}

func parseH(s string) uint32 {
	n, _ := strconv.ParseUint(s, 10, 32)
	return uint32(n)
}

// ackLocked drops stanzas the client has acknowledged.
func (ss *session) ackLocked(h uint32) {
	i := 0
	for i < len(ss.queue) && int32(ss.queue[i].h-h) <= 0 {
		i++
	}
	ss.queue = append(ss.queue[:0:0], ss.queue[i:]...)
}

func (ss *session) handleSM(el *Element) {
	ss.mu.Lock()
	defer ss.mu.Unlock()
	c := ss.conn
	if c == nil {
		return
	}
	switch el.Name() {
	case "enable":
		if ss.smOn {
			c.writeString(`<failed xmlns="` + nsSM + `"><unexpected-request xmlns="` + nsStanzas + `"/></failed>`)
			return
		}
		ss.smOn = true
		x := E(nsSM, "enabled")
		if r := el.Get("resume"); r == "true" || r == "1" {
			ss.smID = randID(18)
			ss.srv.mu.Lock()
			ss.srv.smIDs[ss.smID] = ss
			ss.srv.mu.Unlock()
			x.Set("id", ss.smID).Set("resume", "true").Set("max", strconv.Itoa(int(ss.srv.cfg.ResumeFor.Seconds())))
		}
		c.write(x.Bytes())
	case "r":
		if ss.smOn {
			c.writeString(`<a xmlns="` + nsSM + `" h="` + strconv.FormatUint(uint64(ss.inH), 10) + `"/>`)
		}
	case "a":
		ss.ackLocked(parseH(el.Get("h")))
	}
}

// detach is called when connection c ends. A resumable session waits for a
// resume; any other ends.
func (ss *session) detach(c *xconn) {
	ss.mu.Lock()
	if ss.conn != c || ss.ended {
		ss.mu.Unlock()
		return
	}
	ss.conn = nil
	resumable := ss.smOn && ss.smID != ""
	if resumable {
		ss.detachedT = time.AfterFunc(ss.srv.cfg.ResumeFor, func() { ss.end("", "") })
	}
	ps := ss.pres
	ss.mu.Unlock()
	ps.SetHidden(true) // waiting to be resumed isn't being there (spec §6.12)
	c.close()
	if !resumable {
		ss.end("", "")
	}
}

// reattach moves a waiting (or still attached) session to a new connection
// and resends what the client hasn't acknowledged.
func (ss *session) reattach(c *xconn, h uint32) bool {
	ss.mu.Lock()
	if ss.ended || !ss.smOn {
		ss.mu.Unlock()
		return false
	}
	old := ss.conn
	if ss.detachedT != nil {
		ss.detachedT.Stop()
		ss.detachedT = nil
	}
	ss.ackLocked(h)
	ss.conn = c
	c.writeString(`<resumed xmlns="` + nsSM + `" previd="` + ss.smID + `" h="` + strconv.FormatUint(uint64(ss.inH), 10) + `"/>`)
	for _, q := range ss.queue {
		c.write(q.data)
	}
	ss.mu.Unlock()
	if old != nil {
		old.close()
	}
	ss.applyPresence() // present again
	return true
}

// end closes the session for good: presence goes unavailable and the device's
// event subscription stops. cond, if set, is sent as a stream error.
func (ss *session) end(cond, text string) {
	ss.mu.Lock()
	if ss.ended {
		ss.mu.Unlock()
		return
	}
	ss.ended = true
	c := ss.conn
	ss.conn = nil
	wasAvailable := ss.available
	ss.available = false
	if ss.detachedT != nil {
		ss.detachedT.Stop()
	}
	ps := ss.pres
	ss.pres = nil
	ss.mu.Unlock()
	ps.Close()
	if c != nil {
		if cond != "" {
			c.streamError(cond, text)
		} else {
			c.close()
		}
	}
	ss.srv.unregister(ss)
	ss.dropCalls()
	ss.srv.hub.Unsubscribe(ss.sub)
	ss.cancel()
	if wasAvailable {
		ss.broadcastPresence(E(nsClient, "presence", "type", "unavailable"))
	}
}

// run delivers committed events and ephemeral frames for the session's life.
func (ss *session) run() {
	ping := time.NewTicker(45 * time.Second)
	defer ping.Stop()
	if ss.remote {
		ss.pump() // catch up after a restart
	}
	for {
		select {
		case <-ss.ctx.Done():
			return
		case <-ss.sub.Kill:
			if ss.remote {
				ss.srv.dropRemote(ss)
				return
			}
			ss.end("not-authorized", "session revoked")
			return
		case <-ss.sub.Wake:
			t := time.NewTimer(10 * time.Millisecond)
			select {
			case <-t.C:
			case <-ss.ctx.Done():
				t.Stop()
				return
			}
			select {
			case <-ss.sub.Wake:
			default:
			}
			ss.pump()
		case f := <-ss.sub.Eph:
			ss.ephemeral(f)
		case <-ping.C:
			ss.mu.Lock()
			if ss.smOn && ss.conn != nil && len(ss.queue) > 0 {
				ss.conn.writeString(`<r xmlns="` + nsSM + `"/>`)
			}
			ss.mu.Unlock()
		}
	}
}

// pump delivers every event after the cursor.
func (ss *session) pump() {
	if ss.remote {
		// A remote contact: take events off the feed only once their server
		// can be reached; otherwise try again later.
		if err := ss.srv.ensurePeer(ss.ctx, parseJID(ss.bare).domain); err != nil {
			if ss.ctx.Err() == nil {
				time.AfterFunc(time.Minute, func() {
					select {
					case ss.sub.Wake <- struct{}{}:
					default:
					}
				})
			}
			return
		}
	}
	for {
		evs, more, err := ss.srv.st.EventsAfter(ss.ctx, ss.user.ID, ss.cursor, 500)
		if err != nil {
			if ss.ctx.Err() == nil {
				logf("events for %s: %v", ss.full, err)
			}
			return
		}
		ss.deliver(evs)
		if len(evs) > 0 {
			ss.cursor = evs[len(evs)-1].Seq
			if ss.remote {
				if err := ss.srv.st.SetXMPPRemoteCursor(ss.ctx, ss.user.ID, ss.cursor); err != nil {
					logf("cursor for %s: %v", ss.bare, err)
				}
			}
		}
		if !more {
			return
		}
	}
}

// ephemeralFrame mirrors the WebSocket's ephemeral frame (spec §8).
type ephemeralFrame struct {
	Op    string `json:"op"`
	Event struct {
		Type string          `json:"type"`
		Conv string          `json:"conv"`
		At   time.Time       `json:"at"`
		Data json.RawMessage `json:"data"`
	} `json:"event"`
}

func (ss *session) ephemeral(f []byte) {
	var fr ephemeralFrame
	if json.Unmarshal(f, &fr) != nil || fr.Op != "ephemeral" {
		return
	}
	switch fr.Event.Type {
	case "typing":
		var d struct {
			Addr string `json:"addr"`
			On   bool   `json:"on"`
		}
		if json.Unmarshal(fr.Event.Data, &d) != nil {
			return
		}
		ss.mu.Lock()
		inactive := ss.inactive
		ss.mu.Unlock()
		if inactive {
			return
		}
		ss.typingOut(fr.Event.Conv, ss.srv.localpartOfAddr(d.Addr), d.On)
	case "msg.new":
		var m store.Message
		if json.Unmarshal(fr.Event.Data, &m) != nil {
			return
		}
		ss.deliverMessage(&m, nil, false)
	case "presence", "presence.snapshot":
		ss.presenceEvent(fr.Event.Type, fr.Event.Data)
	}
}

// wake tells a conversation's members' connections to look for new events.
func (s *Server) wake(ctx context.Context, convID string) {
	users, err := s.st.MemberIDs(context.WithoutCancel(ctx), convID)
	if err != nil {
		logf("wake %s: %v", convID, err)
	}
	s.hub.Wake(users...)
}
