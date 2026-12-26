// SPDX-License-Identifier: AGPL-3.0-or-later

package api

import (
	"context"
	"encoding/json"
	"errors"
	"log"
	"net/http"
	"slices"
	"sync"
	"sync/atomic"
	"time"

	"homewren/internal/fed"
	"homewren/internal/herr"
	"homewren/internal/safe"
	"homewren/internal/sfu"
	"homewren/internal/store"
)

// Calls between servers (spec §12.11). Apps use only their own server, for
// signalling and media both. A call in a conversation hosted elsewhere is
// started, answered and ended by its host, asked as for any other write;
// what happens to it comes back in the host's feed. While someone here is
// in it, this server keeps one media link to the host (internal/sfu/link.go).

const (
	linkBurst  = 10 // links a server may ask for in one call
	linkRefill = 5 * time.Second
)

var ( // tests shorten them
	linkGiveUp      = newWait(30 * time.Second) // without a working link: the people here are told the call failed
	replicaAsk      = newWait(10 * time.Second) // how often to ask a host about a call nobody here is linked to
	replicaHostGone = newWait(90 * time.Second)
)

type wait struct{ atomic.Int64 }

func newWait(d time.Duration) *wait { w := &wait{}; w.Store(int64(d)); return w }
func (w *wait) get() time.Duration  { return time.Duration(w.Load()) }

// Linker is the media server's side of calls between servers (*sfu.SFU).
type Linker interface {
	OfferLink(callID string, opt sfu.LinkOptions) (string, error)
	LinkAnswer(callID, peer, answer string) error
	AcceptLink(callID string, opt sfu.LinkOptions, offer string) (string, error)
	LinkUp(callID, peer string) bool
	WaitLink(ctx context.Context, callID, peer string)
	CloseLink(callID, peer string)
	Links(callID string) []string
}

// fedCalls is what this process keeps about calls hosted elsewhere.
type fedCalls struct {
	mu    sync.Mutex
	links map[string]bool // calls whose link is being kept
	heard map[string]*hostHeard
}

type hostHeard struct{ asked, ok time.Time }

type linkBody struct {
	SDP string `json:"sdp"`
}

func (s *Server) linkOptions(peer store.FedPeer, callID, domain string) sfu.LinkOptions {
	return sfu.LinkOptions{Peer: peer.Domain, Public: peer.Trust != store.TrustPaired && !s.fed.PrivateOK(),
		Resolve: func(addr string) (sfu.Who, bool) {
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			u, dev, ok, err := s.st.FedCallPerson(ctx, callID, addr, domain)
			if err != nil {
				log.Printf("calls: %s in %s: %v", addr, callID, err)
			}
			return sfu.Who{Device: dev, User: u.ID, Addr: u.Addr}, ok
		}}
}

// ---- the host's side ----

// GET /fed/calls/{id}: a call hosted here, as it is now.
func (s *Server) fedCallState(w http.ResponseWriter, r *http.Request, peer store.FedPeer, _ []byte) {
	c, err := s.st.FedCall(r.Context(), peer.Domain, r.PathValue("id"))
	if err != nil {
		herr.Write(w, err)
		return
	}
	writeJSON(w, http.StatusOK, c)
}

// POST /fed/calls/{id}/link: a server with people in a call hosted here
// offers its media link, and gets this one's answer.
func (s *Server) fedLink(w http.ResponseWriter, r *http.Request, peer store.FedPeer, body []byte) {
	if !s.callsOn(w) {
		return
	}
	id := r.PathValue("id")
	c, err := s.st.FedCall(r.Context(), peer.Domain, id)
	if err == nil && c.State == store.CallEnded {
		err = herr.NotFoundf("the call has ended")
	}
	if err != nil {
		herr.Write(w, err)
		return
	}
	if !s.linkLimit.Allow(peer.Domain + "|" + id) {
		herr.Write(w, &herr.Error{Code: herr.RateLimited, Message: "too many media links", RetryAfter: int(linkRefill.Seconds())})
		return
	}
	var req linkBody
	if err := json.Unmarshal(body, &req); err != nil {
		herr.Write(w, herr.BadRequestf("malformed JSON"))
		return
	}
	ans, err := s.media.AcceptLink(id, s.linkOptions(peer, id, peer.Domain), req.SDP)
	if errors.Is(err, sfu.ErrLink) {
		err = herr.BadRequestf("not a usable media offer")
	}
	if err != nil {
		herr.Write(w, err)
		return
	}
	writeJSON(w, http.StatusOK, linkBody{SDP: ans})
}

// callsReach: everyone's server in this conversation can carry a call.
func (s *Server) callsReach(ctx context.Context, userID, convID string) error {
	c, err := s.st.GetConversation(ctx, userID, convID)
	if err != nil {
		return err
	}
	if (c.Tier == "hfcp" || len(c.Bridges) == 0) && !slices.Contains(c.Features, store.FeatCalls) {
		return herr.BadRequestf("someone in this conversation is on a server that can't take calls")
	}
	return nil
}

// fedCallAction is a call write by someone on the peer (fedAction).
func (s *Server) fedCallAction(ctx context.Context, me store.User, convID string, req *fedActionReq) (*store.Call, int64, error) {
	if s.media == nil {
		return nil, 0, herr.NotFoundf("calls are not enabled on this server")
	}
	dev, err := s.st.FedDevice(ctx, me.ID)
	if err != nil {
		return nil, 0, err
	}
	var res *store.CallResult
	if req.Op == "call_start" {
		if err := s.callsReach(ctx, me.ID, convID); err != nil {
			return nil, 0, err
		}
		res, err = s.st.StartCall(ctx, me, dev, convID, req.Kind, "")
	} else {
		var conv string
		if conv, _, err = s.st.CallHost(ctx, req.Call); err == nil && conv != convID {
			err = herr.NotFoundf("no such call")
		}
		if err != nil {
			return nil, 0, err
		}
		switch req.Op {
		case "call_join":
			res, err = s.st.JoinCall(ctx, me, req.Call)
		case "call_decline":
			res, err = s.st.DeclineCall(ctx, me, req.Call)
		case "call_leave":
			if res, err = s.st.LeaveCall(ctx, me, dev, req.Call, s.media.Connected(req.Call)); err == nil {
				s.callLeft(req.Call, me.ID)
			}
		case "call_end":
			res, err = s.st.EndCall(ctx, me, req.Call)
		case "call_voicemail":
			res, err = s.st.FedTakesVoicemail(ctx, me, req.Call)
		default:
			err = herr.BadRequestf("unknown op")
		}
	}
	if err != nil {
		return nil, 0, err
	}
	s.afterCall(ctx, res, nil)
	seq, err := s.st.CurrentSeq(ctx)
	return res.Call, seq, err
}

// checkLinks drops the links to servers that have nobody left in the
// conversation, and the people from other servers who may not be in the call.
func (s *Server) checkLinks(ctx context.Context, callID string, away []sfu.Who) error {
	if len(away) > 0 {
		users := make([]string, len(away))
		for i, w := range away {
			users[i] = w.User
		}
		allowed, err := s.st.FedCallAllowed(ctx, callID, users)
		if err != nil {
			return err
		}
		for _, w := range away {
			if !slices.Contains(allowed, w.User) {
				s.media.Leave(callID, w.Device, "", sfu.ReasonRemoved)
			}
		}
	}
	for _, peer := range s.media.Links(callID) {
		if _, err := s.st.FedCall(ctx, peer, callID); err != nil {
			if e := herr.As(err); e == nil || e.Code != herr.NotFound {
				return err
			}
			s.media.CloseLink(callID, peer)
		}
	}
	return nil
}

// ---- the other servers' side ----

// fedApplied tells apps here about what a host's feed changed.
func (s *Server) fedApplied(ctx context.Context, res *store.Applied) {
	s.notify(ctx, res.Conv, res.Extra...)
	s.onLeave(res)
	if res.NewMsg != nil {
		s.queueMsgPush(res.Conv, res.NewMsg.ID, res.NewMsg.Sender, res.NewMsg.N, res.NewMsg.NotFor...)
	}
	for _, r := range res.Calls {
		if s.media == nil {
			break
		}
		s.afterCall(ctx, r, nil)
		if r.Started {
			go s.offerVoicemail(r.Call.ID, r.Call.Conv)
		}
		if r.Ended {
			s.fedCalls.mu.Lock()
			delete(s.fedCalls.heard, r.Call.ID)
			s.fedCalls.mu.Unlock()
		}
	}
}

// offerVoicemail tells the host of a call that the person called here takes voicemail.
func (s *Server) offerVoicemail(callID, convID string) {
	defer safe.Recover("call voicemail")
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	u, host, ok, err := s.st.ReplicaTakesVoicemail(ctx, callID)
	if err == nil && ok {
		_, err = s.askHost(ctx, host, convID, fedActionReq{As: u.Addr, Op: "call_voicemail", Call: callID})
	}
	if err != nil {
		log.Printf("calls: voicemail for %s: %v", callID, err)
	}
}

// askHost sends a call write to a conversation's host and applies what the
// host says the call is now.
func (s *Server) askHost(ctx context.Context, host, convID string, req fedActionReq) (*store.Call, error) {
	if s.fed == nil {
		return nil, fed.Unavailable("this conversation is hosted on " + host + ", and federation is off on this server")
	}
	req.ID = writeID()
	body, _ := json.Marshal(req)
	res, err := s.fed.Forward(ctx, host, "POST", "/fed/conversations/"+convID+"/actions", body, nil)
	if err == nil {
		err = res.Err()
	}
	if err != nil {
		return nil, err
	}
	var out fedWriteResp
	if err := json.Unmarshal(res.Body, &out); err != nil || out.Call == nil {
		return nil, fed.Unavailable(host + " gave a bad answer")
	}
	caught := s.fed.CatchUp(ctx, host, out.Seq)
	if caught != nil {
		log.Printf("federation: catching up with %s: %v", host, caught)
	}
	if _, _, err := s.st.CallHost(ctx, out.Call.ID); err == nil && caught == nil {
		return out.Call, nil // the feed brought it, or something newer
	}
	if err := s.applyCall(ctx, host, convID, out.Call); err != nil {
		return nil, err
	}
	return out.Call, nil
}

func (s *Server) applyCall(ctx context.Context, host, convID string, c *store.Call) error {
	applied, err := s.st.ApplyFedCall(ctx, host, convID, c)
	if err == nil && applied.Changed {
		s.fedApplied(ctx, applied)
	}
	return err
}

// forwardCall is a client's call request in a conversation hosted elsewhere.
func (s *Server) forwardCall(w http.ResponseWriter, r *http.Request, host, convID string) {
	if !s.callsOn(w) {
		return
	}
	ctx, p := r.Context(), principal(r)
	fail := func(err error) { herr.Write(w, err) }
	if _, err := s.st.GetConversation(ctx, p.User.ID, convID); err != nil {
		if r.PathValue("id") != convID {
			err = herr.NotFoundf("no such call")
		}
		fail(err)
		return
	}
	if p.Bot != nil || p.Bridge != nil {
		fail(herr.Forbiddenf("only people can be in calls"))
		return
	}
	req := fedActionReq{As: p.User.Addr, Call: r.PathValue("id")}
	switch r.Pattern {
	case "POST /v1/conversations/{id}/call":
		var in startCallReq
		if err := readJSON(w, r, &in); err != nil {
			fail(err)
			return
		}
		if err := s.callsReach(ctx, p.User.ID, convID); err != nil {
			fail(err)
			return
		}
		if err := s.st.CheckCall(ctx, p.User.ID, convID); err != nil { // spec §6.13
			fail(err)
			return
		}
		s.st.ExpectFedCall(convID, p.User.ID)
		req.Op, req.Kind, req.Call = "call_start", in.Kind, ""
	case "POST /v1/calls/{id}/join":
		if err := s.st.ChildJoins(ctx, p.User.ID, req.Call); err != nil {
			fail(err)
			return
		}
		req.Op = "call_join"
	case "POST /v1/calls/{id}/decline":
		req.Op = "call_decline"
	case "POST /v1/calls/{id}/end":
		req.Op = "call_end"
	case "POST /v1/calls/{id}/leave":
		// This device is out now, whatever the host says. The host hears it
		// when it was the person's last.
		s.media.Leave(req.Call, p.DeviceID, "", sfu.ReasonLeft)
		w.WriteHeader(http.StatusNoContent)
		if !s.inCallHere(req.Call, p.User.ID) {
			go s.leftCall(host, convID, req.Call, p.User.Addr)
		}
		return
	default:
		fail(herr.BadRequestf("a call with people on another server can't be recorded yet"))
		return
	}
	c, err := s.askHost(ctx, host, convID, req)
	if err != nil {
		fail(err)
		return
	}
	if req.Op == "call_join" || req.Op == "call_decline" { // their other devices stop ringing
		s.queueCallPush(c, "call.ended", "", store.PushFilter{Only: []string{p.User.ID}, SkipDevice: p.DeviceID})
	}
	if req.Op != "call_start" && req.Op != "call_join" {
		w.WriteHeader(http.StatusNoContent)
		return
	}
	s.wakeCalls()
	mine, err := s.st.CallByID(ctx, c.ID)
	if err != nil {
		fail(err)
		return
	}
	s.writeCallMedia(w, &store.CallResult{Call: mine})
}

func (s *Server) leftCall(host, convID, callID, as string) {
	defer safe.Recover("call leave")
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	if _, err := s.askHost(ctx, host, convID, fedActionReq{As: as, Op: "call_leave", Call: callID}); err != nil {
		log.Printf("calls: telling %s that %s left %s: %v", host, as, callID, err)
	}
}

// inCallHere: this user (anyone here, when "") has a media session on this server.
func (s *Server) inCallHere(callID, userID string) bool {
	return slices.ContainsFunc(s.media.Sessions(callID), func(w sfu.Who) bool { return w.Peer == "" && (userID == "" || w.User == userID) })
}

// keepLink links this server to a call's host while someone here is in the
// call, again whenever the link breaks.
func (s *Server) keepLink(callID string) {
	defer safe.Recover("call link")
	conv, host, err := s.st.CallHost(context.Background(), callID)
	for i := 0; err != nil && herr.As(err) == nil && i < 20; i++ { // the database is away a moment
		time.Sleep(500 * time.Millisecond)
		conv, host, err = s.st.CallHost(context.Background(), callID)
	}
	if err != nil {
		log.Printf("calls: whose call %s is: %v", callID, err)
		s.media.CloseCall(callID, sfu.ReasonFailed)
		return
	}
	if host == nil || s.fed == nil {
		return
	}
	s.fedCalls.mu.Lock()
	if s.fedCalls.links == nil {
		s.fedCalls.links = map[string]bool{}
	}
	if s.fedCalls.links[callID] {
		s.fedCalls.mu.Unlock()
		return
	}
	s.fedCalls.links[callID] = true
	s.fedCalls.mu.Unlock()
	kept := true
	defer func() {
		if kept { // a panic: the next to join tries again
			s.fedCalls.mu.Lock()
			delete(s.fedCalls.links, callID)
			s.fedCalls.mu.Unlock()
		}
	}()
	good, wait := time.Now(), 250*time.Millisecond
	for {
		// Checked under the lock, so whoever joins next either is seen here
		// or starts another.
		s.fedCalls.mu.Lock()
		if !s.inCallHere(callID, "") {
			delete(s.fedCalls.links, callID)
			kept = false
			s.fedCalls.mu.Unlock()
			return
		}
		s.fedCalls.mu.Unlock()
		err := s.linkTo(*host, callID)
		if err == nil {
			s.media.WaitLink(context.Background(), callID, *host)
			good, wait = time.Now(), 250*time.Millisecond
			continue
		}
		e := herr.As(err)
		over := e != nil && (e.Code == herr.NotFound || e.Code == store.CodeFedUnpaired)
		if over || time.Since(good) > linkGiveUp.get() {
			log.Printf("calls: no media link to %s for %s: %v", *host, callID, err)
			left := map[string]bool{}
			for _, w := range s.media.Sessions(callID) {
				if w.Peer == "" && !left[w.User] {
					left[w.User] = true
					if u, err := s.st.PersonByID(context.Background(), w.User); err == nil && !over {
						go s.leftCall(*host, conv, callID, u.Addr)
					}
				}
			}
			s.media.CloseCall(callID, sfu.ReasonFailed)
			continue
		}
		time.Sleep(wait)
		wait = min(2*wait, 4*time.Second)
	}
}

// linkTo sets up one link and waits until it works.
func (s *Server) linkTo(host, callID string) error {
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	peer, err := s.fed.Peer(ctx, host)
	if err != nil {
		return err
	}
	offer, err := s.media.OfferLink(callID, s.linkOptions(peer, callID, ""))
	if err != nil {
		return err
	}
	body, _ := json.Marshal(linkBody{SDP: offer})
	res, err := s.fed.Forward(ctx, host, "POST", "/fed/calls/"+callID+"/link", body, nil)
	if err == nil {
		err = res.Err()
	}
	var ans linkBody
	if err == nil {
		err = json.Unmarshal(res.Body, &ans)
	}
	if err == nil {
		err = s.media.LinkAnswer(callID, host, ans.SDP)
	}
	if err != nil {
		s.media.CloseLink(callID, host)
		return err
	}
	gone := make(chan struct{})
	go func() { s.media.WaitLink(ctx, callID, host); close(gone) }()
	t := time.NewTicker(50 * time.Millisecond)
	defer t.Stop()
	for !s.media.LinkUp(callID, host) {
		select {
		case <-gone:
			return errors.New("the servers couldn't reach each other's media port")
		case <-t.C:
		}
	}
	return nil
}

// checkReplica looks after the copy of a call hosted elsewhere. Its host
// ends it, through the feed; but a host that is gone, or lost the call,
// must not leave it ringing here for ever.
func (s *Server) checkReplica(ctx context.Context, callID, convID, host string) {
	if c, err := s.st.CallByID(ctx, callID); err != nil || c.State == store.CallEnded {
		return
	}
	now := time.Now()
	s.fedCalls.mu.Lock()
	if s.fedCalls.heard == nil {
		s.fedCalls.heard = map[string]*hostHeard{}
	}
	h := s.fedCalls.heard[callID]
	if h == nil {
		h = &hostHeard{asked: now, ok: now}
		s.fedCalls.heard[callID] = h
	}
	if s.media.LinkUp(callID, host) {
		h.ok = now
	}
	ask := now.Sub(h.ok) >= replicaAsk.get() && now.Sub(h.asked) >= replicaAsk.get() || s.fed == nil
	if ask {
		h.asked = now
	}
	s.fedCalls.mu.Unlock()
	if !ask {
		return
	}
	go func() {
		defer safe.Recover("call copy")
		ctx, cancel := context.WithTimeout(context.Background(), 40*time.Second)
		defer cancel()
		var c store.Call
		err := error(herr.NotFoundf("federation is off"))
		if s.fed != nil {
			var res *fed.Resp
			if res, err = s.fed.Forward(ctx, host, "GET", "/fed/calls/"+callID, nil, nil); err == nil {
				err = res.Err()
			}
			if err == nil {
				err = json.Unmarshal(res.Body, &c)
			}
		}
		if err == nil {
			s.fedCalls.mu.Lock()
			h.ok = time.Now()
			s.fedCalls.mu.Unlock()
			if c.ID == callID {
				err = s.applyCall(ctx, host, convID, &c)
			}
			if err != nil {
				log.Printf("calls: %s as %s has it: %v", callID, host, err)
			}
			return
		}
		s.fedCalls.mu.Lock()
		quiet := time.Since(h.ok)
		s.fedCalls.mu.Unlock()
		if e := herr.As(err); quiet < replicaHostGone.get() && (e == nil || e.Code != herr.NotFound && e.Code != store.CodeFedUnpaired) {
			return
		}
		applied, err := s.st.EndReplicaCall(ctx, host, convID, callID)
		if err != nil {
			log.Printf("calls: ending %s: %v", callID, err)
		} else if applied.Changed {
			s.fedApplied(ctx, applied)
		}
	}()
}

func init() { sfu.PublicIP = fed.PublicAddr }
