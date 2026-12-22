// SPDX-License-Identifier: AGPL-3.0-or-later

package xmpp

import (
	"context"
	"crypto/sha1"
	"encoding/base64"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"time"

	"hcpd/internal/herr"
	"hcpd/internal/ids"
	"hcpd/internal/safe"
	"hcpd/internal/sfu"
	"hcpd/internal/store"
)

// Calls for XMPP apps (spec §14.14). An app only ever calls, or is called
// by, this server: the other person's end is <them>@<domain>/hcp, and what
// happens there (which app they answer in, HCP or XMPP, here or on another
// HCP server) is the ordinary call of §6.9. Sound and picture go to the
// server's media port like everyone's.
//
// Ringing is Jingle Message Initiation (XEP-0353), the session itself Jingle
// (XEP-0166). Direct conversations only: these apps have no group calls
// that work with a server like this.

const (
	nsJMI      = "urn:xmpp:jingle-message:0"
	nsExtDisco = "urn:xmpp:extdisco:2"
	nsHints    = "urn:xmpp:hints"
	nsCaps     = "http://jabber.org/protocol/caps"

	maxEarly = 32               // contents with candidates kept until the session is up
	capsNode = "urn:hcp:hcpd"   // an identifier, not an address
	ringMax  = 60 * time.Second // an event older than this no longer rings
)

// Calls is the server's call system, for the person and device of an app
// (api.XMPPCalls). Its rules are those of the HTTP API.
type Calls interface {
	Start(ctx context.Context, u store.User, device, conv, kind string) (*store.Call, error)
	Join(ctx context.Context, u store.User, device, call string) error
	Decline(ctx context.Context, u store.User, device, call string) error
	Leave(ctx context.Context, u store.User, device, call string) error
	End(ctx context.Context, u store.User, device, call string) error
	JoinMedia(ctx context.Context, u store.User, device, call, sid string, sig sfu.Signal, m sfu.AppMedia) ([]string, error)
	Answer(call, device, sid string, answers []string) error
	Candidate(call, device, sid string, n int, candidate string) error
	Mute(call, device, sid string, audio, video bool) error
	MediaAddrs() []string
}

// Times a call may have only this person in it (tests shorten them).
var (
	connectWait = 40 * time.Second // from the answer until both are connected
	awayWait    = 6 * time.Second  // when the other drops off: they may be back
)

type jstate int

const (
	jRinging  jstate = iota // the other end rings (theirs), or the app does
	jAnswered               // answered; the Jingle session isn't up yet
	jUp                     // the session is accepted
)

// jcall is one call in one app. ss.jmu guards it.
type jcall struct {
	id     string // the call
	sid    string // the Jingle session, and the message initiation's id
	media  string // the media session
	peer   string // the other person's JID here, with the resource
	app    string // the app's own JID; a contact elsewhere's bare one until an app of theirs answers
	theirs bool   // the app called
	jmi    bool   // it began with a <propose/>
	video  bool
	state  jstate
	joined bool     // the media session exists
	met    bool     // both people were connected at once
	init   *Element // the app's session-initiate, kept while the other end rings
	names  []string // contents, audio first
	split  bool
	early  []*Element // transports that came before the session was up
	info   []*Element // session-infos that came before the session was up
	mute   [2]bool
	alone  *time.Timer // ends the call if the other end isn't there by then
}

func (ss *session) callsOK() bool { return ss.srv.Calls != nil && (ss.local() || ss.remote) }

// callable: a person of this server's own, who a call can reach. Phones and
// people on other servers need an HCP app.
func (s *Server) callable(to jid) bool {
	return to.domain == s.cfg.Domain && to.local != "" && !ids.IsBridgedForm(to.user()) && !strings.ContainsAny(to.user(), "@/:")
}

// callCaps is callInfo's verification string (XEP-0115 §5).
var callCaps = func() string {
	var id string
	var vars []string
	for _, c := range callInfo().Children {
		if c.Name() == "identity" {
			id = c.Get("category") + "/" + c.Get("type") + "//" + c.Get("name") + "<"
		} else {
			vars = append(vars, c.Get("var")+"<")
		}
	}
	slices.Sort(vars)
	sum := sha1.Sum([]byte(id + strings.Join(vars, "")))
	return base64.StdEncoding.EncodeToString(sum[:])
}()

// farContact: someone on another XMPP server, from an app here.
func (s *Server) farContact(to jid) bool {
	return s.cfg.S2S && to.local != "" && to.domain != "" && !s.ours(to.domain)
}

func (ss *session) callPeer(to jid) string {
	if to.domain != ss.srv.cfg.Domain {
		return to.bare() + "/" + presenceRes
	}
	return ss.srv.userJID(to.user()) + "/" + presenceRes
}

// forCalls: a message of XEP-0353 the server takes part in. With a contact
// elsewhere that is every call an app here starts (so it is logged, and HCP
// apps see it, like their messages), and what belongs to one.
func (ss *session) forCalls(m *Element, to jid) bool {
	if to.domain == ss.srv.cfg.Domain {
		return to.local != ""
	}
	if ss.remote || !ss.srv.farContact(to) {
		return false
	}
	ss.jmu.Lock()
	defer ss.jmu.Unlock()
	return m.Name() == "propose" && to.resource == "" || ss.peerCall(m.Get("id"), to) != nil
}

// callIQ handles an app's request to a contact elsewhere when it is about a
// call that goes through this server; anything else is passed on.
func (ss *session) callIQ(iq, q *Element, to jid) bool {
	if !ss.callsOK() || to.resource != presenceRes || !ss.srv.farContact(to) {
		return false
	}
	switch {
	case q.NS() == nsJingle && q.Name() == "jingle" && iq.Get("type") == "set":
		ss.jingleIQ(iq, q, to)
	case q.NS() == nsDiscoI && iq.Get("type") == "get" && ss.inCallWith(to):
		ss.callDisco(iq, q)
	default:
		return false
	}
	return true
}

func (ss *session) inCallWith(to jid) bool {
	ss.jmu.Lock()
	defer ss.jmu.Unlock()
	for _, k := range ss.calls {
		if parseJID(k.peer).bare() == to.bare() {
			return true
		}
	}
	return false
}

func (ss *session) callDisco(iq, q *Element) {
	info := callInfo()
	if n := q.Get("node"); n != "" {
		info.Set("node", n)
	}
	ss.result(iq, info)
}

// callFromRemote is a stanza about a call from a contact on another server
// whom lu's rules let in. gone answers as if there were nobody.
func (s *Server) callFromRemote(ctx context.Context, el, m *Element, lu store.User, from, to jid, gone func()) {
	typ := el.Get("type")
	r, err := s.known(ctx, from.bare())
	if el.Name() == "iq" && typ != "get" && typ != "set" { // an answer to a request of ours
		if err == nil {
			r.jmu.Lock()
			if r.asked != nil && el.Get("id") == r.askedID && el.Get("from") == r.askedOf {
				r.asked <- el
				r.asked = nil
			}
			r.jmu.Unlock()
		}
		return
	}
	if errors.Is(err, errStranger) && m != nil && m.Name() == "propose" {
		r, err = s.remote(ctx, from.bare())
	}
	if err != nil || from.resource == "" {
		gone()
		return
	}
	if m != nil {
		r.callMessage(el, m, to)
		return
	}
	if len(el.Children) == 0 {
		gone()
		return
	}
	switch q := el.Children[0]; {
	case q.NS() == nsJingle && q.Name() == "jingle" && typ == "set":
		r.jingleIQ(el, q, to)
	case q.NS() == nsDiscoI && q.Name() == "query" && typ == "get" && (r.inCallWith(to) || s.visible(ctx, lu.ID, from.bare())):
		r.callDisco(el, q)
	default:
		gone()
	}
}

// callInfo is disco#info of the resource calls come from and go to.
func callInfo() *Element {
	return features(E(nsDiscoI, "query").Add(identity("client", "pc", "HCP")), nsDiscoI, nsJingle, nsJMI, nsJICE, nsJRTP,
		"urn:xmpp:jingle:apps:rtp:audio", "urn:xmpp:jingle:apps:rtp:video", nsJDTLS, nsJExt, nsJFB, "urn:ietf:rfc:5888", "urn:ietf:rfc:5576")
}

// addressServices answers XEP-0215: this server's own media port says
// which address it sees an app at. Without an entry some apps ask their
// maker's server instead, and so tell it of every call.
func (s *Server) addressServices(typ string) *Element {
	out := E(nsExtDisco, "services", "type", typ)
	if typ != "" && typ != "stun" {
		return out
	}
	for _, a := range s.Calls.MediaAddrs() {
		at, ok := strings.CutPrefix(a, "udp ")
		if i := strings.LastIndexByte(at, ':'); ok && i > 0 && len(out.Children) < 4 {
			out.Add(E(nsExtDisco, "service", "type", "stun", "transport", "udp", "host", strings.Trim(at[:i], "[]"), "port", at[i+1:]))
		}
	}
	return out
}

// peerCall finds a call by the app's id for it. The other end must be who
// the app says it is.
func (ss *session) peerCall(sid string, to jid) *jcall {
	for _, k := range ss.calls {
		if p := parseJID(k.peer); k.sid == sid && p.domain == to.domain && p.user() == to.user() {
			return k
		}
	}
	return nil
}

func (ss *session) keepCall(k *jcall) {
	if ss.calls == nil { // the first (dropCalls sets callsDone)
		ss.calls = map[string]*jcall{}
	}
	ss.calls[k.id] = k
}

func (ss *session) jmi(k *jcall, name string, children ...*Element) {
	ss.send(E(nsClient, "message", "type", "chat", "id", randID(9), "from", k.peer, "to", k.app).Add(
		E(nsJMI, name, "id", k.sid).Add(children...), E(nsHints, "store")))
}

func (ss *session) jingleSet(k *jcall, action string, children ...*Element) {
	j := E(nsJingle, "jingle", "action", action, "sid", k.sid)
	if k.theirs {
		j.Set("initiator", k.app)
	} else {
		j.Set("initiator", k.peer)
	}
	ss.send(E(nsClient, "iq", "type", "set", "id", randID(9), "from", k.peer, "to", k.app).Add(j.Add(children...)))
}

func reason(cond string) *Element { return E(nsJingle, "reason").Add(E(nsJingle, cond)) }

// finish ends the call in the app, however far it had come. ss.jmu is held.
func (ss *session) finish(k *jcall, declined bool, cond string) {
	delete(ss.calls, k.id)
	k.together()
	switch {
	case k.joined || k.init != nil: // there is a Jingle session
		if declined {
			cond = "decline"
		}
		ss.jingleSet(k, "session-terminate", reason(cond))
		if k.jmi {
			ss.jmi(k, "finish", reason(cond))
		}
	case !k.theirs && k.state == jRinging:
		ss.jmi(k, "retract", reason("cancel"))
	case k.theirs && k.state == jRinging:
		ss.jmi(k, "reject", reason("busy"))
	default:
		ss.jmi(k, "finish", reason(cond))
	}
}

// inBackground runs a call operation the app needn't wait for.
func (ss *session) inBackground(what string, fn func(ctx context.Context) error) {
	go func() {
		defer safe.Recover("xmpp call")
		ctx, cancel := context.WithTimeout(context.WithoutCancel(ss.ctx), 40*time.Second)
		defer cancel()
		if err := fn(ctx); err != nil {
			logf("%s for %s: %v", what, ss.full, err)
		}
	}()
}

// hangUp takes the person's app out of the call. ss.jmu is held, or k is
// no longer among the calls.
func (ss *session) hangUp(k *jcall) {
	cancel := k.theirs && k.state == jRinging
	ss.inBackground("hanging up", func(ctx context.Context) error {
		if cancel {
			return ss.srv.Calls.End(ctx, ss.user, ss.device, k.id)
		}
		return ss.srv.Calls.Leave(ctx, ss.user, ss.device, k.id)
	})
}

// waitFor ends the call if the other person isn't connected within d. No
// event says that somebody never came. ss.jmu is held.
func (ss *session) waitFor(k *jcall, d time.Duration) {
	if k.alone != nil {
		return
	}
	var t *time.Timer
	t = time.AfterFunc(d, func() {
		defer safe.Recover("xmpp call")
		ss.jmu.Lock()
		mine := k.alone == t
		if mine {
			k.alone = nil
		}
		ss.jmu.Unlock()
		if mine {
			ss.checkAlone(k, true)
		}
	})
	k.alone = t
}

func (k *jcall) together() {
	if k.alone != nil {
		k.alone.Stop()
		k.alone = nil
	}
}

// checkAlone ends an answered call that the other person isn't in, or, when
// both should be connected by now, that this one isn't.
func (ss *session) checkAlone(k *jcall, both bool) {
	c, err := ss.srv.st.CallByID(ss.ctx, k.id)
	ss.jmu.Lock()
	defer ss.jmu.Unlock()
	if ss.calls[k.id] != k || k.state == jRinging {
		return
	}
	if err == nil && c != nil && c.State != store.CallEnded && ss.otherIn(c) && (!both || ss.meIn(c.Participants)) {
		k.met = k.met || both
		return
	}
	cond := "success"
	if !k.met && both {
		cond = "connectivity-error"
	}
	ss.finish(k, false, cond)
	ss.hangUp(k)
}

// CallLeft: this user hung up. The apps they were talking to needn't wait
// to see whether they come back.
func (s *Server) CallLeft(call, user string) {
	s.mu.Lock()
	var all []*session
	for id, m := range s.sessions {
		if id != user {
			for ss := range m {
				all = append(all, ss)
			}
		}
	}
	s.mu.Unlock()
	s.s2sMu.Lock()
	for _, r := range s.remotes {
		if r.user.ID != user {
			all = append(all, r)
		}
	}
	s.s2sMu.Unlock()
	go func() {
		defer safe.Recover("xmpp call")
		for _, ss := range all {
			ss.jmu.Lock()
			k := ss.calls[call]
			ss.jmu.Unlock()
			if k != nil {
				ss.checkAlone(k, false)
			}
		}
	}()
}

// dropCalls: the app is gone for good.
func (ss *session) dropCalls() {
	ss.jmu.Lock()
	defer ss.jmu.Unlock()
	ss.callsDone = true
	for _, k := range ss.calls {
		k.together()
		if k.theirs || k.state != jRinging {
			ss.hangUp(k)
		}
	}
	ss.calls = nil
}

// ---- from the app ----

// callMessage is a message of XEP-0353.
func (ss *session) callMessage(el, m *Element, to jid) {
	sid := m.Get("id")
	if !jName.MatchString(sid) {
		ss.msgErr(el, "modify", "bad-request", "")
		return
	}
	if ss.local() && to.user() == ss.user.Addr { // Dino and older apps tell their person's other apps themselves
		if m.Name() == "accept" || m.Name() == "reject" {
			ss.tellOwnApps(el)
		}
		return
	}
	if m.Name() == "propose" {
		ss.propose(el, m, to)
		return
	}
	ss.jmu.Lock()
	k := ss.peerCall(sid, to)
	if k != nil && k.state == jRinging && !k.theirs {
		k.app = ss.replyTo(el) // the one of a contact's apps that answers
	}
	switch {
	case k == nil || k.app != ss.replyTo(el):
		ss.jmu.Unlock()
	case m.Name() == "proceed" && !k.theirs && k.state == jRinging:
		k.state = jAnswered
		ss.jmu.Unlock()
		ss.tellOwnApps(el)
		if ss.remote { // it may ask their app something, whose answer comes on the stream we are reading
			go func() {
				defer safe.Recover("xmpp call")
				ss.answer(k)
			}()
		} else {
			ss.answer(k)
		}
	case m.Name() == "reject" && !k.theirs && k.state == jRinging:
		delete(ss.calls, k.id)
		ss.jmu.Unlock()
		ss.tellOwnApps(el)
		ss.inBackground("declining", func(ctx context.Context) error {
			return ss.srv.Calls.Decline(ctx, ss.user, ss.device, k.id)
		})
	case m.Name() == "retract" && k.theirs || m.Name() == "finish" && !k.joined && k.state != jRinging:
		delete(ss.calls, k.id)
		k.together()
		ss.hangUp(k)
		ss.jmu.Unlock()
	default: // ringing, or a finish beside a session-terminate
		ss.jmu.Unlock()
	}
}

// tellOwnApps passes what the app answered to the person's other XMPP
// apps, as a carbon (XEP-0280), so they stop ringing.
func (ss *session) tellOwnApps(el *Element) {
	s := ss.srv
	if ss.remote {
		return // their own server does that
	}
	s.mu.Lock()
	var others []*session
	for o := range s.sessions[ss.user.ID] {
		if o != ss && o.local() {
			others = append(others, o)
		}
	}
	s.mu.Unlock()
	for _, o := range others {
		o.mu.Lock()
		carbons := o.carbons
		o.mu.Unlock()
		if carbons {
			o.send(o.carbon(el))
		}
	}
}

func (ss *session) propose(el, m *Element, to jid) {
	k := &jcall{app: ss.replyTo(el), sid: m.Get("id"), media: "x" + randID(12), peer: ss.callPeer(to), theirs: true, jmi: true}
	audio := false
	for _, d := range m.Children {
		if d.NS() == nsJRTP && d.Name() == "description" {
			audio = audio || d.Get("media") == "audio"
			k.video = k.video || d.Get("media") == "video"
		}
	}
	if !audio {
		ss.jmi(k, "reject", reason("unsupported-applications"))
		return
	}
	if err := ss.begin(k, to); err != nil {
		logf("call from %s: %v", ss.full, err)
		ss.jmi(k, "reject", reason("busy"))
	}
}

// begin starts the call the app asks for, and says the other end rings.
func (ss *session) begin(k *jcall, to jid) error {
	var conv string
	var err error
	switch {
	case ss.srv.callable(to):
		if err = ss.mayWrite(to.user()); err == nil {
			conv, err = ss.directWith(to.user())
		}
	case ss.local() && ss.srv.farContact(to):
		conv, err = ss.directFar(to)
	default:
		return herr.Forbiddenf("calls to a phone or another HCP server need an HCP app")
	}
	if err != nil {
		return err
	}
	kind := "audio"
	if k.video {
		kind = "video"
	}
	// Held until the call is noted, so its events find it.
	ss.jmu.Lock()
	defer ss.jmu.Unlock()
	if ss.callsDone {
		return errJingle
	}
	if ss.peerCall(k.sid, to) != nil {
		return nil // sent again
	}
	c, err := ss.srv.Calls.Start(ss.ctx, ss.user, ss.device, conv, kind)
	if err != nil {
		return err
	}
	k.id = c.ID
	if old := ss.calls[k.id]; old != nil { // they were calling each other
		if old.state != jRinging {
			return errJingle // already in this call
		}
		ss.finish(old, false, "cancel")
	}
	ss.keepCall(k)
	if k.jmi {
		ss.jmi(k, "ringing")
	} else {
		ss.jingleSet(k, "session-info", E(nsJInfo, "ringing"))
	}
	if ss.otherIn(c) || ss.srv.localpartOfAddr(c.By) != ss.user.Addr {
		ss.goAhead(k)
	}
	return nil
}

// directFar is the direct conversation with a contact elsewhere, under the
// rules of a message to them (toRemoteMessage).
func (ss *session) directFar(to jid) (string, error) {
	s := ss.srv
	if err := s.checkPeer(to.domain); err != nil {
		return "", err
	}
	if s.blocked(ss.ctx, ss.user.ID, to) {
		return "", herr.Forbiddenf("you blocked " + to.bare())
	}
	if n, err := s.st.RemoteNetwork(ss.ctx, to.bare()); err != nil {
		return "", err
	} else if n == store.NetworkHCP {
		return "", herr.Forbiddenf("calls to someone on another HCP server need an HCP app")
	}
	if !s.reachOpen(ss.ctx, ss.user.ID) {
		return "", herr.Forbiddenf(reachClosedText)
	}
	ctx, cancel := context.WithTimeout(ss.ctx, 15*time.Second)
	defer cancel()
	if err := s.ensurePeer(ctx, to.domain); err != nil { // unreachable: say so now, not after a minute's ringing
		return "", err
	}
	ss.noteRemote(to)
	if _, err := s.remote(ss.ctx, to.bare()); err != nil {
		return "", err
	}
	return ss.directWith("xmpp:" + to.bare())
}

// goAhead: the other person answered. ss.jmu is held.
func (ss *session) goAhead(k *jcall) {
	k.state = jAnswered
	ss.waitFor(k, connectWait)
	if k.init != nil {
		ss.acceptInitiate(k)
		return
	}
	ss.jmi(k, "proceed")
}

// answer: the person answered in this app. The session is ours to start.
func (ss *session) answer(k *jcall) {
	err := ss.srv.Calls.Join(ss.ctx, ss.user, ss.device, k.id)
	split := k.video && ss.unbundled(k)
	ss.jmu.Lock()
	defer ss.jmu.Unlock()
	if ss.calls[k.id] != k {
		if err == nil { // the app went away meanwhile
			ss.hangUp(k)
		}
		return
	}
	ss.waitFor(k, connectWait)
	if err == nil {
		k.split = split
		k.names = []string{"0"}
		if k.video {
			k.names = []string{"0", "1"}
		}
		var out []string
		out, err = ss.srv.Calls.JoinMedia(ss.ctx, ss.user, ss.device, k.id, k.media, &jsignal{ss, k}, sfu.AppMedia{Video: k.video, Split: k.split, Public: ss.publicOnly()})
		if err == nil {
			j := E(nsJingle, "jingle")
			if err = toJingle(j, out, k.names, "initiator", !k.split); err == nil {
				k.joined = true
				ss.jingleSet(k, "session-initiate", j.Children...)
				return
			}
		}
	}
	logf("answering for %s: %v", ss.full, err)
	ss.finish(k, false, "failed-application")
	ss.hangUp(k)
}

// publicOnly: a contact elsewhere isn't on this network, so private
// addresses are neither told to their app nor taken from it.
func (ss *session) publicOnly() bool { return ss.remote && !ss.srv.cfg.S2SAllowPrivate }

// unbundled: the app is Dino, which wants a transport for each content. A
// caller shows it by what it sends; an app we call, by its caps. A contact's
// app elsewhere is asked who it is.
func (ss *session) unbundled(k *jcall) bool {
	if ss.remote {
		ans := make(chan *Element, 1)
		id := randID(9)
		ss.jmu.Lock()
		app := k.app
		ss.asked, ss.askedID, ss.askedOf = ans, id, app
		ss.jmu.Unlock()
		ss.send(E(nsClient, "iq", "type", "get", "id", id, "from", k.peer, "to", app).Add(E(nsDiscoI, "query")))
		select {
		case el := <-ans:
			if q := el.Child(nsDiscoI, "query"); q != nil {
				for _, c := range q.Children {
					if c.Name() == "identity" && strings.Contains(strings.ToLower(c.Get("name")), "dino") {
						return true
					}
				}
			}
		case <-time.After(5 * time.Second):
		case <-ss.ctx.Done():
		}
		return false
	}
	ss.mu.Lock()
	defer ss.mu.Unlock()
	if ss.presence == nil {
		return false
	}
	c := ss.presence.Child(nsCaps, "c")
	return c != nil && strings.Contains(strings.ToLower(c.Get("node")), "dino")
}

// jingleIQ is a Jingle request to someone here: always answered at once.
func (ss *session) jingleIQ(iq, j *Element, to jid) {
	sid, action := j.Get("sid"), j.Get("action")
	if ss.local() && to.domain == ss.srv.cfg.Domain && to.user() == ss.user.Addr || !jName.MatchString(sid) {
		ss.iqErr(iq, "cancel", "service-unavailable", "")
		return
	}
	ss.jmu.Lock()
	k := ss.peerCall(sid, to)
	if k != nil && k.app != ss.replyTo(iq) { // another of their apps
		k, action = nil, ""
	}
	if k == nil && action != "session-initiate" {
		ss.jmu.Unlock()
		e := iqError(iq, "cancel", "item-not-found", "")
		e.Set("to", ss.replyTo(iq))
		if x := e.Child(nsClient, "error"); x != nil {
			x.Add(E("urn:xmpp:jingle:errors:1", "unknown-session"))
		}
		ss.send(e)
		return
	}
	ss.result(iq)
	if k == nil { // a call without a <propose/>
		ss.jmu.Unlock()
		k = &jcall{app: ss.replyTo(iq), sid: sid, media: "x" + randID(12), peer: ss.callPeer(to), theirs: true, init: j}
		m, err := parseJingle(j, true)
		if err == nil {
			k.video = m.video()
			err = ss.begin(k, to)
		}
		if err != nil {
			logf("call from %s: %v", ss.full, err)
			ss.jingleSet(k, "session-terminate", reason("decline"))
		}
		return
	}
	defer ss.jmu.Unlock()
	switch action {
	case "session-initiate":
		if !k.theirs || k.init != nil {
			return
		}
		k.init = j
		if k.state == jAnswered {
			ss.acceptInitiate(k)
		}
	case "session-accept":
		if !k.theirs && k.joined && k.state == jAnswered {
			ss.accepted(k, j)
		}
	case "transport-info":
		for _, c := range j.Children {
			switch {
			case c.Name() != "content":
			case k.state == jUp:
				ss.candidates(k, c)
			case len(k.early) < maxEarly:
				k.early = append(k.early, c)
			}
		}
	case "session-info":
		if k.state == jUp {
			ss.muted(k, j)
		} else if len(k.info) < 8 {
			k.info = append(k.info, j)
		}
	case "content-add": // a picture added to a voice call: not here yet
		r := E(nsJingle, "jingle")
		for _, c := range j.Children {
			if c.Name() == "content" && jName.MatchString(c.Get("name")) && len(r.Children) < 4 {
				r.Add(E(nsJingle, "content", "creator", "initiator", "name", c.Get("name")))
				if c.Get("creator") == "responder" {
					r.Children[len(r.Children)-1].Set("creator", "responder")
				}
			}
		}
		ss.jingleSet(k, "content-reject", append(r.Children, reason("unsupported-applications"))...)
	case "session-terminate":
		delete(ss.calls, k.id)
		k.together()
		ss.hangUp(k)
	}
}

// muted: the app says its microphone or camera is off, or on again.
func (ss *session) muted(k *jcall, j *Element) {
	changed := false
	for _, c := range j.Children {
		if c.NS() != nsJInfo || c.Name() != "mute" && c.Name() != "unmute" {
			continue
		}
		for i := range k.names {
			if n := c.Get("name"); n == "" || n == k.names[i] {
				k.mute[i], changed = c.Name() == "mute", true
			}
		}
	}
	if changed && k.joined {
		if err := ss.srv.Calls.Mute(k.id, ss.device, k.media, !k.mute[0], k.video && !k.mute[1]); err != nil {
			logf("mute for %s: %v", ss.full, err)
		}
	}
}

// acceptInitiate answers the app's session. ss.jmu is held.
func (ss *session) acceptInitiate(k *jcall) {
	m, err := parseJingle(k.init, true)
	if err == nil && m.video() != k.video { // it isn't what rang
		err = errJingle
	}
	if err == nil {
		k.split, k.names = m.split(), nil
		for _, c := range m.contents {
			k.names = append(k.names, c.name)
		}
		var out []string
		out, err = ss.srv.Calls.JoinMedia(ss.ctx, ss.user, ss.device, k.id, k.media, &jsignal{ss, k},
			sfu.AppMedia{Video: k.video, Split: k.split, Offer: m.sdps(), Public: ss.publicOnly()})
		if err == nil {
			j := E(nsJingle, "jingle")
			if err = toJingle(j, out, k.names, "initiator", m.bundle); err == nil {
				k.joined = true
				ss.jingleSet(k, "session-accept", j.Children...)
				ss.up(k)
				return
			}
		}
	}
	logf("call from %s: %v", ss.full, err)
	ss.finish(k, false, "failed-application")
	ss.hangUp(k)
}

// accepted applies the app's session-accept. ss.jmu is held.
func (ss *session) accepted(k *jcall, j *Element) {
	m, err := parseJingle(j, false)
	if err == nil && (m.video() != k.video || k.video && m.bundle == k.split) {
		err = errJingle
	}
	if err == nil {
		for i := range m.contents {
			c := &m.contents[i]
			if c.name != k.names[i] {
				err = errJingle
			}
			if k.split { // each is the first of its own session at the media server
				c.sdp = strings.Replace(c.sdp, "a=mid:"+c.name+"\r\n", "a=mid:0\r\n", 1)
				c.name = "0"
			}
		}
	}
	if err == nil {
		err = ss.srv.Calls.Answer(k.id, ss.device, k.media, m.sdps())
	}
	if err != nil {
		logf("call answered by %s: %v", ss.full, err)
		ss.finish(k, false, "failed-application")
		ss.hangUp(k)
		return
	}
	ss.up(k)
}

func (ss *session) up(k *jcall) {
	k.state = jUp
	for _, c := range k.early {
		ss.candidates(k, c)
	}
	k.early = nil
	for _, j := range k.info {
		ss.muted(k, j)
	}
	k.info = nil
}

func (ss *session) candidates(k *jcall, content *Element) {
	t := content.Child(nsJICE, "transport")
	n := slices.Index(k.names, content.Get("name"))
	if t == nil || n < 0 {
		return
	}
	for _, c := range t.Children {
		if s, ok := candidateLine(c); ok {
			_ = ss.srv.Calls.Candidate(k.id, ss.device, k.media, n, s) // one that's no use is no matter
		}
	}
}

// jsignal hears from the media server about one session: only that it closed.
type jsignal struct {
	ss *session
	k  *jcall
}

func (g *jsignal) Send(b []byte) bool {
	var f struct{ Op, Reason string }
	if json.Unmarshal(b, &f) != nil || f.Op != "call.closed" {
		return true
	}
	go func() {
		defer safe.Recover("xmpp call")
		g.ss.jmu.Lock()
		defer g.ss.jmu.Unlock()
		if g.ss.calls[g.k.id] != g.k {
			return
		}
		cond := "success"
		if f.Reason == sfu.ReasonFailed {
			cond = "connectivity-error"
		}
		g.ss.finish(g.k, false, cond)
		if f.Reason != sfu.ReasonEnded {
			g.ss.hangUp(g.k)
		}
	}()
	return true
}

// ---- from the server ----

// otherIn: someone besides this person is in the call.
func (ss *session) otherIn(c *store.Call) bool {
	return slices.ContainsFunc(c.Participants, func(a string) bool { return ss.srv.localpartOfAddr(a) != ss.user.Addr })
}

func (ss *session) meIn(list []string) bool {
	return slices.ContainsFunc(list, func(a string) bool { return ss.srv.localpartOfAddr(a) == ss.user.Addr })
}

// callEvent applies a call's event (§6.9) to this app.
func (ss *session) callEvent(typ string, c *store.Call, conv *store.ConvBrief) {
	if !ss.callsOK() || conv.Type != "direct" {
		return
	}
	ss.jmu.Lock()
	defer ss.jmu.Unlock()
	k := ss.calls[c.ID]
	if k == nil {
		if typ == "call.started" && c.State == store.CallRinging && time.Since(c.StartedAt) < ringMax && ss.srv.localpartOfAddr(c.By) != ss.user.Addr {
			ss.ring(c)
		}
		return
	}
	other, me := ss.otherIn(c), ss.meIn(c.Participants)
	switch {
	case c.State == store.CallEnded:
		cond := "success"
		if c.EndReason != nil && *c.EndReason == store.EndFailed {
			cond = "connectivity-error"
		}
		ss.finish(k, c.EndReason != nil && *c.EndReason == store.EndDeclined, cond)
	case k.theirs && k.state == jRinging:
		if other {
			ss.goAhead(k)
		}
	case k.state == jRinging:
		// Answered or declined in another of the person's apps?
		if me {
			ss.elsewhere(k, "proceed")
		} else if ss.meIn(c.Declined) {
			ss.elsewhere(k, "reject")
		}
	case other && me:
		k.met = true
		k.together()
	case k.met: // two people's call is over when one is gone
		ss.waitFor(k, awayWait)
	}
}

// elsewhere stops the app ringing: with a carbon of what the person did in
// another app, or for an app without carbons, as if the caller gave up.
func (ss *session) elsewhere(k *jcall, did string) {
	delete(ss.calls, k.id)
	ss.mu.Lock()
	carbons := ss.carbons
	ss.mu.Unlock()
	if !carbons {
		ss.jmi(k, "retract", reason("success"))
		return
	}
	ss.send(ss.carbon(E(nsClient, "message", "type", "chat", "id", randID(9), "from", ss.bare+"/"+presenceRes, "to", k.peer).Add(
		E(nsJMI, did, "id", k.sid), E(nsHints, "store"))))
}

// ring offers the app a call. Its id is the call's own, so all of the
// person's apps know it by the same one. ss.jmu is held.
func (ss *session) ring(c *store.Call) {
	s := ss.srv
	by := s.localpartOfAddr(c.By)
	from := parseJID(s.userJID(by))
	hex := strings.TrimPrefix(c.ID, "k_")
	far := ss.local() && strings.HasPrefix(c.By, "xmpp:") && s.farContact(from)
	if ss.callsDone || len(hex) != 32 || ids.IsBridgedForm(by) || !far && !s.callable(from) {
		return // a phone's call, or one from another HCP server, needs an HCP app
	}
	if ss.remote {
		if u, err := s.st.UserByLocalpart(ss.ctx, by); err != nil || s.blocked(ss.ctx, u.ID, parseJID(ss.bare)) {
			return
		}
	}
	k := &jcall{id: c.ID, app: ss.full, media: "x" + randID(12), peer: ss.callPeer(from), jmi: true, video: c.Kind == "video",
		sid: strings.Join([]string{hex[:8], hex[8:12], hex[12:16], hex[16:20], hex[20:]}, "-")}
	ss.keepCall(k)
	media := []*Element{E(nsJRTP, "description", "media", "audio")}
	if k.video {
		media = append(media, E(nsJRTP, "description", "media", "video"))
	}
	ss.jmi(k, "propose", media...)
}
