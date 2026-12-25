// SPDX-License-Identifier: AGPL-3.0-or-later

package api

// Reach, contact rules, requests and choosing the protocol (spec §6.10).

import (
	"context"
	"encoding/json"
	"errors"
	"log"
	"net/http"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"hcpd/internal/fed"
	"hcpd/internal/herr"
	"hcpd/internal/ids"
	"hcpd/internal/safe"
	"hcpd/internal/store"
)

// XMPPProbe checks that an XMPP server answers for a domain (an
// established or new server-to-server connection).
type XMPPProbe func(ctx context.Context, domain string) error

// reachState is the Server's part for this file.
type reachState struct {
	xmpp   atomic.Pointer[XMPPProbe] // nil: no XMPP server-to-server
	once   sync.Once
	lookup *limiter // per account: lookups dial other servers
}

// SetXMPPProbe turns on the XMPP option of lookups (server-to-server XMPP).
func (s *Server) SetXMPPProbe(fn XMPPProbe) {
	if fn == nil {
		s.reach.xmpp.Store(nil)
		return
	}
	s.reach.xmpp.Store(&fn)
}

func (s *Server) lookupLimit() *limiter {
	s.reach.once.Do(func() { s.reach.lookup = newLimiter(20, 3*time.Second) })
	return s.reach.lookup
}

// --- lookup ---

// LookupOption is one way to reach an address.
type LookupOption struct {
	Network     string `json:"network"`
	Addr        string `json:"addr"`
	Trust       string `json:"trust"`
	Level       string `json:"level"`
	Available   bool   `json:"available"`
	Preferred   bool   `json:"preferred,omitempty"`
	DisplayName string `json:"display_name,omitempty"`
	Why         string `json:"why,omitempty"`
	Code        string `json:"code,omitempty"`
	// Bridge is the person's own bridge for a bridged address (§10.5).
	Bridge *LookupBridge `json:"bridge,omitempty"`
}

// LookupBridge names the bridge a net/… address goes through.
type LookupBridge struct {
	ID    string `json:"id"`
	Name  string `json:"name"`
	Net   string `json:"net"`
	User  string `json:"user"`
	Level string `json:"level"`
}

// LookupResult is GET /v1/lookup.
type LookupResult struct {
	Addr    string         `json:"addr"`
	Options []LookupOption `json:"options"`
}

func (s *Server) lookup(w http.ResponseWriter, r *http.Request) {
	p := principal(r)
	// The lookup is for the household's people: a bridge (itself or acting
	// for a bridged person) learns nothing of who lives here.
	if p.Bridge != nil || p.ActAs {
		herr.Write(w, herr.Forbiddenf("lookup is for people on this server"))
		return
	}
	me := p.User
	q := r.URL.Query().Get("addr")
	if q == "" {
		q = r.URL.Query().Get("q")
	}
	raw := strings.ToLower(strings.TrimSpace(q))
	if raw == "" {
		herr.Write(w, herr.BadRequestf("addr is required"))
		return
	}
	if !s.lookupLimit().Allow(me.ID) {
		herr.Write(w, &herr.Error{Code: herr.RateLimited, Message: "too many lookups, try again shortly", RetryAfter: 3})
		return
	}
	ctx := r.Context()
	// <net>/<who>: through the person's own bridge for that network (§10.5).
	if net, text, ok := splitTarget(q); ok && !strings.HasPrefix(raw, "xmpp:") && !strings.HasPrefix(raw, "hcp:") {
		if out, no := s.childLookup(ctx, me, net, ids.CanonBridged(net+"/"+text)); no {
			writeJSON(w, 200, out)
			return
		}
		writeJSON(w, 200, s.lookupBridged(ctx, me, net, text))
		return
	}
	// Someone on this server.
	plain := strings.TrimPrefix(raw, "hcp:")
	if lp, dom, ok := strings.Cut(plain, "@"); !ok || dom == s.cfg.Domain {
		if !ok {
			lp = plain
		}
		u, err := s.st.UserByLocalpart(ctx, lp)
		if b := s.st.BridgeOfUser(u.ID); err == nil && b != nil && b.OwnerID != me.ID {
			err = herr.NotFoundf("") // a bridge's own user exists only for its owner (§10.1)
		}
		if err != nil {
			herr.Write(w, herr.NotFoundf("no such user: "+lp))
			return
		}
		writeJSON(w, 200, LookupResult{Addr: lp, Options: []LookupOption{{Network: store.NetworkHCP, Addr: lp, Trust: "local",
			Level: store.LevelLocal, Available: true, Preferred: true, DisplayName: u.DisplayName, Why: "Someone on this server."}}})
		return
	}
	ref, ok := s.st.ParseRemote(raw)
	if !ok {
		herr.Write(w, herr.BadRequestf("not an address: "+raw))
		return
	}
	if out, no := s.childLookup(ctx, me, store.NetworkHCP, ref.Addr); no {
		writeJSON(w, 200, out)
		return
	}
	reach, err := s.st.UserReach(ctx, me.ID)
	if err != nil {
		herr.Write(w, err)
		return
	}
	peer, known, err := s.st.FedPeer(ctx, ref.Domain)
	if err != nil {
		herr.Write(w, err)
		return
	}
	paired := known && peer.Trust == store.TrustPaired && peer.Status == "paired"
	out := LookupResult{Addr: ref.Addr, Options: []LookupOption{}}
	var wg sync.WaitGroup
	var hcp, xmpp LookupOption
	wg.Add(2)
	go func() {
		defer wg.Done()
		defer safe.Recover("HCP lookup")
		hcp = s.lookupHCP(ctx, ref, me, reach, paired)
	}()
	go func() {
		defer wg.Done()
		defer safe.Recover("XMPP lookup")
		xmpp = s.lookupXMPP(ctx, ref, reach, paired)
	}()
	wg.Wait()
	out.Options = append(out.Options, hcp)
	if xmpp.Network != "" {
		out.Options = append(out.Options, xmpp)
	}
	for i := range out.Options {
		if out.Options[i].Available {
			out.Options[i].Preferred = true
			break
		}
	}
	writeJSON(w, 200, out)
}

// lookupBridged is the one option for a bridged address: the person's
// bridge for the network, its name and the lock level a new portal gets.
// The bridge isn't asked: whether the person exists there is learned
// when the chat opens.
func (s *Server) lookupBridged(ctx context.Context, me store.User, net, text string) LookupResult {
	addr := ids.CanonBridged(net + "/" + text)
	o := LookupOption{Network: net, Addr: addr, Trust: "bridge", Level: store.LevelCompromised}
	out := LookupResult{Addr: addr, Options: []LookupOption{}}
	b := s.st.BridgeOfOwner(me.ID, net)
	shared := false
	if b == nil {
		b = s.st.SharedBridge(me.ID, net)
		shared = b != nil
	}
	if b == nil {
		o.Code, o.Why = herr.BridgeNone, noBridgeText(net)
		out.Options = append(out.Options, o)
		return out
	}
	o.Level = b.NewPortalLevel()
	o.Bridge = &LookupBridge{ID: b.ID, Name: b.Name, Net: b.Net, User: b.User, Level: o.Level}
	reach, err := s.st.UserReach(ctx, me.ID)
	switch {
	case b.UseErr() != nil:
		e := b.UseErr()
		o.Code, o.Why = e.Code, e.Message
	case err != nil || reach != store.ReachOpen:
		o.Code, o.Why = store.CodeReachDenied, "Your account can only talk to "+reachText(reach)+", so it can't use bridges."
	default:
		o.Available, o.Preferred = true, true
		o.Why = "Through your " + b.Name + " bridge: messages leave HCP for " + store.NetLabel(net, b) + "."
		if shared {
			o.Why = "Calls only, from " + *b.Owner + "'s line."
		}
	}
	out.Options = append(out.Options, o)
	return out
}

func (s *Server) lookupHCP(ctx context.Context, ref store.RemoteRef, me store.User, reach string, paired bool) LookupOption {
	o := LookupOption{Network: store.NetworkHCP, Addr: ref.Addr, Trust: store.TrustOpen, Level: store.LevelPlatform}
	if paired {
		o.Trust, o.Level = store.TrustPaired, store.LevelSecure
	}
	switch {
	case s.fed == nil:
		o.Why, o.Code = "This server doesn't talk to other HCP servers.", "federation.off"
		return o
	case reach == store.ReachLocal, reach == store.ReachVerified && !paired:
		o.Why, o.Code = "Your account can only talk to "+reachText(reach)+".", store.CodeReachDenied
		return o
	}
	res, err := s.fed.Lookup(ctx, ref, s.qualify(me.Addr))
	if err != nil {
		e := herr.As(err)
		switch {
		case fed.IsNotHCP(err):
			o.Why, o.Code = ref.Domain+" doesn't run an HCP server.", "not_hcp"
		case e != nil && e.Code == herr.NotFound:
			o.Why, o.Code = "No one by that name on "+ref.Domain+".", herr.NotFound
		case e != nil && e.Code == store.CodeFedUnpaired:
			o.Why, o.Code = ref.Domain+" isn't paired with this server, and this server talks only to paired servers.", store.CodeFedUnpaired
		case e != nil && e.Code == herr.TransportThirdParty:
			o.Why, o.Code, o.Level = e.Message, herr.TransportThirdParty, store.LevelCompromised
		default:
			o.Why, o.Code = ref.Domain+" didn't answer. Try again later.", store.CodeFedUnavailable
		}
		return o
	}
	o.Available, o.DisplayName = true, res.DisplayName
	if res.Peer.Trust == store.TrustPaired {
		o.Trust, o.Level = store.TrustPaired, store.LevelSecure
		o.Why = "An HCP server paired with yours."
	} else {
		o.Why = "An HCP server that isn't paired with yours."
	}
	if res.Peer.Via != nil && *res.Peer.Via != "" {
		o.Level = store.LevelCompromised
		o.Why = ref.Domain + " sits behind " + *res.Peer.Via + ", which can read every message."
	}
	return o
}

func (s *Server) lookupXMPP(ctx context.Context, ref store.RemoteRef, reach string, paired bool) LookupOption {
	probe := s.reach.xmpp.Load()
	o := LookupOption{Network: store.NetworkXMPP, Addr: "xmpp:" + ref.Addr, Trust: store.TrustOpen, Level: store.LevelPlatform}
	switch {
	case probe == nil:
		o.Why, o.Code = "This server doesn't federate over XMPP.", "xmpp.off"
	case paired:
		o.Why, o.Code = ref.Domain+" is paired with this server: its people are reached over HCP only.", "paired"
	case reach != store.ReachOpen:
		o.Why, o.Code = "Your account can only talk to "+reachText(reach)+".", store.CodeReachDenied
	default:
		pctx, cancel := context.WithTimeout(ctx, 10*time.Second)
		err := (*probe)(pctx, ref.Domain)
		cancel()
		if err != nil {
			o.Why, o.Code = "No XMPP server answered for "+ref.Domain+".", "not_xmpp"
			return o
		}
		o.Available, o.Why = true, "Another network. XMPP servers don't confirm addresses, so check it with them."
	}
	return o
}

func reachText(r string) string {
	switch r {
	case store.ReachLocal:
		return "people on this server"
	case store.ReachVerified:
		return "people on this server and on paired servers"
	}
	return "everyone"
}

// --- contact rules ---

func (s *Server) contactRules(w http.ResponseWriter, r *http.Request) {
	rules, err := s.st.GetContactRules(r.Context(), principal(r).User.ID, s.fed != nil, s.reach.xmpp.Load() != nil)
	if err != nil {
		herr.Write(w, err)
		return
	}
	writeJSON(w, 200, rules)
}

func (s *Server) updateContactRules(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Networks map[string]store.RuleUpdate `json:"networks"`
		Reach    *string                     `json:"reach"`
	}
	if err := readJSON(w, r, &req); err != nil {
		herr.Write(w, err)
		return
	}
	if req.Reach != nil {
		herr.Write(w, herr.Forbiddenf("an admin sets your reach"))
		return
	}
	if err := s.st.SetContactRules(r.Context(), principal(r).User.ID, req.Networks); err != nil {
		herr.Write(w, err)
		return
	}
	s.contactRules(w, r)
}

type allowReq struct {
	Network string `json:"network"`
	Match   string `json:"match"`
}

func (s *Server) allowContact(on bool) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		var req allowReq
		if err := readJSON(w, r, &req); err != nil {
			herr.Write(w, err)
			return
		}
		var err error
		if on {
			err = s.st.AllowContact(r.Context(), principal(r).User.ID, req.Network, req.Match)
		} else {
			err = s.st.DisallowContact(r.Context(), principal(r).User.ID, req.Network, req.Match)
		}
		if err != nil {
			herr.Write(w, err)
			return
		}
		w.WriteHeader(http.StatusNoContent)
	}
}

// --- requests ---

func (s *Server) requests(w http.ResponseWriter, r *http.Request) {
	list, err := s.st.Requests(r.Context(), principal(r).User.ID)
	if err != nil {
		herr.Write(w, err)
		return
	}
	writeJSON(w, 200, list)
}

func (s *Server) acceptRequest(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Allow string `json:"allow"`
	}
	if r.ContentLength != 0 {
		if err := readJSON(w, r, &req); err != nil {
			herr.Write(w, err)
			return
		}
	}
	me := principal(r).User
	c, err := s.st.AcceptRequest(r.Context(), me.ID, r.PathValue("conv"), req.Allow)
	if err != nil {
		herr.Write(w, err)
		return
	}
	// Everyone in the conversation, its bridge or gateway included, hears the
	// new member (member.added), and the gateway joins the room now.
	s.notify(r.Context(), r.PathValue("conv"), me.ID)
	writeJSON(w, 200, c)
}

func (s *Server) declineRequest(w http.ResponseWriter, r *http.Request) {
	me := principal(r).User
	if err := s.st.DeclineRequest(r.Context(), me.ID, r.PathValue("conv")); err != nil {
		herr.Write(w, err)
		return
	}
	s.notify(r.Context(), r.PathValue("conv"), me.ID) // a gateway's held portal hears it's declined
	w.WriteHeader(http.StatusNoContent)
}

// --- leaving what is out of reach ---

// afterLeaving wakes everyone in conversations an account left because its
// reach was lowered, and tells the hosts of replicas it left.
func (s *Server) afterLeaving(ctx context.Context, userID string, left []store.LeftConv, wake []string) {
	for _, c := range wake {
		s.notify(ctx, c, userID)
	}
	if len(left) > 0 {
		s.hub.Wake(userID)
	}
	for _, c := range left {
		if c.Host != nil {
			s.forwardLeave(*c.Host, c.ID, c.Addr)
		}
	}
}

// forwardLeave tells a replica's host that one of our members leaves (their
// reach no longer covers someone there). It runs in the background: the
// member is already refused here, and the host's member.removed follows.
func (s *Server) forwardLeave(host, convID, addr string) {
	if s.fed == nil {
		return
	}
	lp, _, _ := strings.Cut(addr, "@")
	body, _ := json.Marshal(fedActionReq{ID: writeID(), As: lp, Op: "remove_member", Addr: s.qualify(addr)})
	go func() {
		defer safe.Recover("federated member removal")
		ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
		defer cancel()
		res, err := s.fed.Forward(ctx, host, "POST", "/fed/conversations/"+convID+"/actions", body, nil)
		if err == nil {
			err = res.Err()
		}
		if err != nil {
			log.Printf("reach: leaving %s on %s: %v", convID, host, err)
		}
	}()
}

// onLeave handles res.Leave from applying a peer's event.
func (s *Server) onLeave(res *store.Applied) {
	if res == nil || len(res.Leave) == 0 {
		return
	}
	host, ok, err := s.st.ConvHost(context.Background(), res.Conv)
	if err != nil || !ok || host == nil {
		if err != nil && !errors.Is(err, context.Canceled) {
			log.Printf("reach: %v", err)
		}
		return
	}
	for _, lp := range res.Leave {
		s.forwardLeave(*host, res.Conv, lp)
	}
}
