// SPDX-License-Identifier: AGPL-3.0-or-later

package api

import (
	"context"
	"encoding/json"
	"log"
	"net/http"
	"slices"
	"strings"
	"sync"
	"time"

	"homewren/internal/herr"
	"homewren/internal/push"
	"homewren/internal/safe"
	"homewren/internal/store"
)

// Pusher delivers one Web Push message; *push.Sender is the real one.
type Pusher interface {
	Send(ctx context.Context, sub push.Subscription, payload []byte, opts push.Options) (gone bool, err error)
}

// pushJob is one wake-up for some devices of a conversation's members.
type pushJob struct {
	conv    string
	users   []string // instead of conv: these people (children.go)
	by      string   // who it is from: a child's quiet hours let some people through
	call    bool     // a call's, not a message's
	filter  store.PushFilter
	payload []byte
	opts    push.Options
}

// callRingTTL: a call's push is useless once it would have stopped ringing.
const callRingTTL = 45

// queueMsgPush announces a stored message to every member but the sender
// (and any users in skip, who have already seen it).
func (s *Server) queueMsgPush(conv, id, sender string, n int64, skip ...string) {
	payload, _ := json.Marshal(map[string]any{"v": 1, "type": "msg", "conv": conv, "id": id, "n": n})
	s.queuePush(pushJob{conv: conv, by: sender, filter: store.PushFilter{Skip: append([]string{sender}, skip...)},
		payload: payload, opts: push.Options{Topic: push.Topic(conv)}})
}

// queueCallPush sends a call's ring ("call") or stop-ringing ("call.ended")
// wake-up. Both share the call's topic, so a phone that was offline gets
// only the latest.
func (s *Server) queueCallPush(c *store.Call, typ, caller string, f store.PushFilter) {
	p := map[string]any{"v": 1, "type": typ, "conv": c.Conv, "call": c.ID}
	if typ == "call" {
		p["kind"] = c.Kind
	}
	payload, _ := json.Marshal(p)
	s.queuePush(pushJob{conv: c.Conv, by: caller, call: true, filter: f, payload: payload,
		opts: push.Options{Topic: push.Topic(c.ID), TTL: callRingTTL, Urgency: "high"}})
}

// EnablePush turns on the Push profile. vapidKey is the public key for discovery.
// Call before serving; it starts the workers, which stop with ctx.
func (s *Server) EnablePush(ctx context.Context, p Pusher, vapidKey string, hosts push.Hosts) {
	s.pusher, s.vapidKey, s.pushHosts = p, vapidKey, hosts
	s.pushQ = make(chan pushJob, 1024)
	for i := 0; i < 4; i++ {
		go s.pushWorker(ctx)
	}
}

// queuePush never blocks a request: when the queue is full the wake-up is
// dropped (the device still syncs when it next opens).
func (s *Server) queuePush(j pushJob) {
	if s.pushQ == nil {
		return
	}
	select {
	case s.pushQ <- j:
	default:
		log.Printf("push queue full; dropped a wake-up for %s", j.conv)
	}
}

func (s *Server) pushWorker(ctx context.Context) {
	for {
		select {
		case <-ctx.Done():
			return
		case j := <-s.pushQ:
			safe.Run("push delivery", func() { s.deliver(ctx, j) })
		}
	}
}

func (s *Server) deliver(ctx context.Context, j pushJob) {
	var ts []store.PushTarget
	var err error
	if j.users != nil {
		ts, err = s.st.PushTargetsOf(ctx, j.users)
	} else {
		ts, err = s.st.PushTargets(ctx, j.conv, j.filter)
	}
	if err != nil {
		log.Printf("push targets: %v", err)
		return
	}
	if j.conv != "" && s.st.HasChildren() {
		// A child's phone stays asleep in quiet hours, and for calls
		// that aren't for them (spec §6.13).
		var who []string
		for _, t := range ts {
			who = append(who, t.UserID)
		}
		hushed := s.st.Hushed(ctx, j.conv, j.by, j.call, who)
		ts = slices.DeleteFunc(ts, func(t store.PushTarget) bool { return slices.Contains(hushed, t.UserID) })
	}
	var wg sync.WaitGroup
	sem := make(chan struct{}, 8)
	var quiet []byte // the silent variant, for people in do not disturb (spec §6.12)
	for _, t := range ts {
		payload, opts := j.payload, j.opts
		if s.hub.Presence.Quiet(t.UserID) {
			if quiet == nil {
				quiet = quietPayload(j.payload)
			}
			payload, opts.Urgency = quiet, "normal"
		}
		wg.Add(1)
		sem <- struct{}{}
		go func() {
			defer wg.Done()
			defer func() { <-sem }()
			defer safe.Recover("push send")
			sctx, cancel := context.WithTimeout(ctx, 20*time.Second)
			defer cancel()
			gone, err := s.pusher.Send(sctx, push.Subscription{Endpoint: t.Endpoint, P256dh: t.P256dh, Auth: t.Auth}, payload, opts)
			if err != nil {
				log.Printf("push to device %s: %v", t.DeviceID, err)
			}
			if err := s.st.PushResult(ctx, t.DeviceID, t.Endpoint, err == nil && !gone, gone); err != nil {
				log.Printf("push result: %v", err)
			}
		}()
	}
	wg.Wait()
}

type pushSubReq struct {
	Endpoint string `json:"endpoint"`
	Keys     struct {
		P256dh string `json:"p256dh"`
		Auth   string `json:"auth"`
	} `json:"keys"`
}

func (s *Server) setPushSub(w http.ResponseWriter, r *http.Request) {
	if s.pusher == nil {
		herr.Write(w, herr.NotFoundf("push is not enabled on this server"))
		return
	}
	var req pushSubReq
	if err := readJSON(w, r, &req); err != nil {
		herr.Write(w, err)
		return
	}
	sub, err := push.ParseSubscription(req.Endpoint, req.Keys.P256dh, req.Keys.Auth)
	if err != nil {
		herr.Write(w, herr.BadRequestf("bad push subscription: "+err.Error()))
		return
	}
	if err := s.pushHosts.Check(sub.Endpoint); err != nil {
		herr.Write(w, herr.BadRequestf("this server only sends push to its own push service ("+strings.Join(s.pushHostList(), ", ")+"), never through a third party"))
		return
	}
	if err := s.st.SetPushSubscription(r.Context(), principal(r).DeviceID, sub.Endpoint, sub.P256dh, sub.Auth); err != nil {
		herr.Write(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) delPushSub(w http.ResponseWriter, r *http.Request) {
	if err := s.st.DeletePushSubscription(r.Context(), principal(r).DeviceID); err != nil {
		herr.Write(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) pushHostList() []string {
	hs := make([]string, 0, len(s.pushHosts))
	for h := range s.pushHosts {
		hs = append(hs, h)
	}
	slices.Sort(hs)
	return hs
}
