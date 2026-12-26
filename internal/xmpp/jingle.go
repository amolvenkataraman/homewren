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

	"homewren/internal/herr"
	"homewren/internal/ids"
	"homewren/internal/safe"
	"homewren/internal/sfu"
	"homewren/internal/store"
)

// Calls for XMPP apps (spec §14.14). An app only ever calls, or is called
// by, this server: the other person's end is <them>@<domain>/hfcp, and what
// happens there (which app they answer in, HFCP or XMPP, here or on another
// HFCP server) is the ordinary call of §6.9. Sound and picture go to the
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

	maxEarly = 32                  // candidates, and mutes, kept until the session is up
	capsNode = "urn:hfcp:homewren" // an identifier, not an address
	ringMax  = 60 * time.Second    // an event older than this no longer rings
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

// What an app says before its session is up is kept as understood, not as
// sent: a stanza can be large, and a contact elsewhere can send many.
type jcand struct{ content, line string }
type jmute struct {
	content string // "": all of them
	off     bool
}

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
	opened bool     // the app sent its session-initiate
	offer  *jMedia  // what was in it, nil if it was no use
	names  []string // contents, audio first
	split  bool
	early  []jcand // candidates that came before the session was up
	mutes  []jmute // and mutes
	mute   [2]bool
	alone  *time.Timer // ends the call if the other end isn't there by then
}

func (ss *session) callsOK() bool { return ss.srv.Calls != nil && (ss.local() || ss.remote) }

// callable: a person of this server's own, who a call can reach. Phones and
// people on other servers need an HFCP app.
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
		if to.resource != "" { // the app chose one of theirs, and expects its answers from there
			return to.bare() + "/" + to.resource
		}
		return to.bare() + "/" + presenceRes
	}
	return ss.srv.userJID(to.user()) + "/" + presenceRes
}

// forCalls: a message of XEP-0353 the server takes part in: all of them,
// but for those in rooms elsewhere. Passing one on would let the two apps
// call each other directly, unlogged, each telling the other where it is.
func (ss *session) forCalls(to jid) bool {
	if to.domain == ss.srv.cfg.Domain {
		return to.local != ""
	}
	return ss.local() && ss.srv.farContact(to) && !ss.inFarRoom(to)
}

func (ss *session) inFarRoom(to jid) bool {
	ss.mu.Lock()
	defer ss.mu.Unlock()
	return ss.farRooms[to.bare()]
}

// callIQ handles an app's request to a contact elsewhere when it is about a
// call that goes through this server; anything else is passed on.
func (ss *session) callIQ(iq, q *Element, to jid) bool {
	if !ss.callsOK() || !ss.srv.farContact(to) || ss.inFarRoom(to) {
		return false
	}
	switch {
	case q.NS() == nsJingle && q.Name() == "jingle" && iq.Get("type") == "set":
		ss.jingleIQ(iq, q, to)
	case q.NS() == nsDiscoI && iq.Get("type") == "get" && to.resource == presenceRes && ss.inCallWith(to):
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

// question is a disco#info request to a contact's app (unbundled).
type question struct {
	of  string
	ans chan *Element
}

// callFromRemote is a stanza about a call from a contact on another server
// whom lu's rules let in. gone answers as if there were nobody.
func (s *Server) callFromRemote(ctx context.Context, el, m *Element, lu store.User, from, to jid, gone func()) {
	typ := el.Get("type")
	r, err := s.known(ctx, from.bare())
	if el.Name() == "iq" && typ != "get" && typ != "set" { // an answer to a request of ours
		if err == nil {
			r.jmu.Lock()
			if q, ok := r.asked[el.Get("id")]; ok && el.Get("from") == q.of {
				q.ans <- el
				delete(r.asked, el.Get("id"))
			}
			r.jmu.Unlock()
		}
		return
	}
	if errors.Is(err, errStranger) && m != nil && m.Name() == "propose" {
		r, err = s.remote(ctx, from.bare())
	}
	if err != nil || from.resource == "" && typ != "error" {
		gone()
		return
	}
	if el.Name() == "message" && typ == "error" { // a <propose/> that reached nobody (its id is the call's)
		r.jmu.Lock()
		k := r.peerCall(el.Get("id"), to)
		if k != nil && !k.theirs && k.state == jRinging {
			delete(r.calls, k.id)
			r.inBackground("declining", func(ctx context.Context) error {
				return s.Calls.Decline(ctx, r.user, r.device, k.id)
			})
		}
		r.jmu.Unlock()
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
	return features(E(nsDiscoI, "query").Add(identity("client", "pc", "Homewren")), nsDiscoI, nsJingle, nsJMI, nsJICE, nsJRTP,
		"urn:xmpp:jingle:apps:rtp:audio", "urn:xmpp:jingle:apps:rtp:video", nsJDTLS, nsJExt, nsJFB, "urn:ietf:rfc:5888", "urn:ietf:rfc:5576")
}

// UseCalls lets XMPP apps make and take calls. Call it before serving.
func (s *Server) UseCalls(c Calls) {
	s.Calls = c
	s.st.SetXMPPCalls(s.cfg.S2S)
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
	ss.hadCalls.Store(true)
	if ss.remote && len(ss.told) < 1000 {
		if ss.told == nil {
			ss.told = map[string]bool{}
		}
		ss.told[k.id] = true
	}
}

func (ss *session) jmi(k *jcall, name string, children ...*Element) {
	id := randID(9)
	if name == "propose" {
		id = k.sid // so a bounce tells which call it was
	}
	ss.send(E(nsClient, "message", "type", "chat", "id", id, "from", k.peer, "to", k.app).Add(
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
	case k.joined || k.opened: // there is a Jingle session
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
				if ss.hadCalls.Load() {
					all = append(all, ss)
				}
			}
		}
	}
	s.mu.Unlock()
	s.s2sMu.Lock()
	for _, r := range s.remotes {
		if r.user.ID != user && r.hadCalls.Load() {
			all = append(all, r)
		}
	}
	s.s2sMu.Unlock()
	for _, ss := range all {
		go func() { // each its own: one whose connection is stuck holds up nobody else
			defer safe.Recover("xmpp call")
			ss.jmu.Lock()
			k := ss.calls[call]
			ss.jmu.Unlock()
			if k != nil {
				ss.checkAlone(k, false)
			}
		}()
	}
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
	from := ss.replyTo(el)
	rings := k != nil && !k.theirs && k.state == jRinging // in all of a contact's apps: any may answer
	switch {
	case k == nil:
		ss.jmu.Unlock()
		if m.Name() == "proceed" { // to a call that is over, or was before a restart
			ss.jmi(&jcall{sid: sid, peer: el.Get("to"), app: from}, "finish", reason("expired"))
		}
	case !rings && k.app != from:
		ss.jmu.Unlock()
	case m.Name() == "proceed" && rings:
		k.state, k.app = jAnswered, from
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
	case m.Name() == "reject" && rings && m.Child(nsJMI, "tie-break") == nil:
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
		return herr.Forbiddenf("calls to a phone or another HFCP server need an HFCP app")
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
	// They are calling each other: the lower id wins (XEP-0353 §4.1), and
	// both ends come to the same answer.
	var old *jcall
	for _, o := range ss.calls {
		if p := parseJID(o.peer); p.domain == to.domain && p.user() == to.user() {
			old = o
		}
	}
	tie := old != nil && !old.theirs && old.state == jRinging
	if tie && k.jmi && old.sid < k.sid {
		ss.jmi(k, "reject", reason("expired"), E(nsJMI, "tie-break"))
		return nil
	}
	c, err := ss.srv.Calls.Start(ss.ctx, ss.user, ss.device, conv, kind)
	if err != nil {
		return err
	}
	k.id = c.ID
	if tie {
		delete(ss.calls, old.id)
		ss.jmi(old, "retract", reason("expired"), E(nsJMI, "tie-break"))
	} else if old != nil { // the app lost a call and makes it again (§4.2)
		ss.finish(old, false, "expired")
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
	} else if n == store.NetworkHFCP {
		return "", herr.Forbiddenf("calls to someone on another HFCP server need an HFCP app")
	}
	if !s.reachOpen(ss.ctx, ss.user.ID) {
		return "", herr.Forbiddenf(reachClosedText)
	}
	if err := s.st.ChildMayContact(ss.ctx, ss.user.ID, "xmpp:"+to.bare()); err != nil {
		return "", err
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
	if k.opened {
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
		if ss.asked == nil {
			ss.asked = map[string]question{}
		}
		ss.asked[id] = question{app, ans}
		ss.jmu.Unlock()
		defer func() {
			ss.jmu.Lock()
			delete(ss.asked, id)
			ss.jmu.Unlock()
		}()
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
		k = &jcall{app: ss.replyTo(iq), sid: sid, media: "x" + randID(12), peer: ss.callPeer(to), theirs: true, opened: true}
		var err error
		if k.offer, err = parseJingle(j, true); err == nil {
			k.video = k.offer.video()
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
		if !k.theirs || k.opened {
			return
		}
		k.opened = true
		k.offer, _ = parseJingle(j, true)
		if k.state == jAnswered {
			ss.acceptInitiate(k)
		}
	case "session-accept":
		if !k.theirs && k.joined && k.state == jAnswered {
			ss.accepted(k, j)
		}
	case "transport-info":
		for _, c := range j.Children {
			t := c.Child(nsJICE, "transport")
			if c.Name() != "content" || t == nil || !jName.MatchString(c.Get("name")) {
				continue
			}
			for _, x := range t.Children {
				line, ok := candidateLine(x)
				if d := (jcand{c.Get("name"), line}); !ok {
					continue
				} else if k.state == jUp {
					ss.candidate(k, d)
				} else if len(k.early) < maxEarly {
					k.early = append(k.early, d)
				}
			}
		}
	case "session-info":
		for _, c := range j.Children {
			n := c.Get("name")
			if c.NS() != nsJInfo || c.Name() != "mute" && c.Name() != "unmute" || n != "" && !jName.MatchString(n) {
				continue
			}
			if len(k.mutes) < maxEarly {
				k.mutes = append(k.mutes, jmute{n, c.Name() == "mute"})
			}
		}
		if k.state == jUp {
			ss.muted(k)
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

// muted applies what the app said of its microphone and camera.
func (ss *session) muted(k *jcall) {
	changed := false
	for _, m := range k.mutes {
		for i := range k.names {
			if m.content == "" || m.content == k.names[i] {
				k.mute[i], changed = m.off, true
			}
		}
	}
	k.mutes = nil
	if changed {
		if err := ss.srv.Calls.Mute(k.id, ss.device, k.media, !k.mute[0], k.video && !k.mute[1]); err != nil {
			logf("mute for %s: %v", ss.full, err)
		}
	}
}

// acceptInitiate answers the app's session. ss.jmu is held.
func (ss *session) acceptInitiate(k *jcall) {
	m, err := k.offer, error(nil)
	k.offer = nil
	if m == nil || m.video() != k.video { // no use, or not what rang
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
		ss.candidate(k, c)
	}
	k.early = nil
	ss.muted(k)
}

func (ss *session) candidate(k *jcall, c jcand) {
	if n := slices.Index(k.names, c.content); n >= 0 {
		_ = ss.srv.Calls.Candidate(k.id, ss.device, k.media, n, c.line) // one that's no use is no matter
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

// offered reports, once, whether the contact's app knew of a call.
func (ss *session) offered(call string) bool {
	ss.jmu.Lock()
	defer ss.jmu.Unlock()
	known := ss.told[call]
	delete(ss.told, call)
	return known
}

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
		// Ringing at a contact's when this server stopped: their apps don't
		// lose a connection by that, so nothing else tells them.
		if sid := callSID(c.ID); ss.remote && sid != "" && c.State == store.CallEnded && c.StartedAt.Before(ss.born) && time.Since(c.StartedAt) < time.Hour && ss.srv.localpartOfAddr(c.By) != ss.user.Addr {
			if by := parseJID(ss.srv.userJID(ss.srv.localpartOfAddr(c.By))); ss.srv.callable(by) {
				gone, verb := &jcall{sid: sid, peer: ss.callPeer(by), app: ss.bare}, "retract"
				if c.AnsweredAt != nil {
					verb = "finish"
				}
				ss.jmi(gone, verb, reason("connectivity-error"))
			}
			return
		}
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

// callSID is the id a call has in the apps it rings: its own, as a UUID.
func callSID(id string) string {
	h := strings.TrimPrefix(id, "k_")
	if len(h) != 32 {
		return ""
	}
	return strings.Join([]string{h[:8], h[8:12], h[12:16], h[16:20], h[20:]}, "-")
}

// ring offers the app a call. Its id is the call's own, so all of the
// person's apps know it by the same one. ss.jmu is held.
func (ss *session) ring(c *store.Call) {
	s := ss.srv
	by := s.localpartOfAddr(c.By)
	from := parseJID(s.userJID(by))
	far := ss.local() && strings.HasPrefix(c.By, "xmpp:") && s.farContact(from)
	if ss.callsDone || callSID(c.ID) == "" || ids.IsBridgedForm(by) || !far && !s.callable(from) {
		return // a phone's call, or one from another HFCP server, needs an HFCP app
	}
	if ss.remote {
		if u, err := s.st.UserByLocalpart(ss.ctx, by); err != nil || s.blocked(ss.ctx, u.ID, parseJID(ss.bare)) {
			return
		}
	}
	k := &jcall{id: c.ID, app: ss.full, media: "x" + randID(12), peer: ss.callPeer(from), jmi: true, video: c.Kind == "video",
		sid: callSID(c.ID)}
	ss.keepCall(k)
	media := []*Element{E(nsJRTP, "description", "media", "audio")}
	if k.video {
		media = append(media, E(nsJRTP, "description", "media", "video"))
	}
	ss.jmi(k, "propose", media...)
}
