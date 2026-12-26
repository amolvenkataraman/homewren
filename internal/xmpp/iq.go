// SPDX-License-Identifier: AGPL-3.0-or-later

package xmpp

import (
	"strconv"
	"strings"

	"homewren/internal/store"
	"homewren/internal/thirdparty"
)

// handle dispatches one stanza from the client.
func (ss *session) handle(el *Element) {
	el.Set("from", ss.full) // the server stamps the sender (RFC 6120 §8.1.2.1)
	if ss.srv.componentRoute(ss, el) {
		return // to a gateway registered as a bridge (component.go)
	}
	switch el.Name() {
	case "iq":
		ss.handleIQ(el)
	case "message":
		ss.handleMessage(el)
	case "presence":
		ss.handlePresence(el)
	}
}

// replyTo is where answers to a stanza go: its sender.
func (ss *session) replyTo(el *Element) string {
	if f := el.Get("from"); f != "" {
		return f
	}
	return ss.full
}

func (ss *session) result(iq *Element, payload ...*Element) {
	to := iq.Get("to")
	r := E(nsClient, "iq", "type", "result", "id", iq.Get("id"), "to", ss.replyTo(iq))
	if to != "" {
		r.Set("from", to)
	}
	ss.send(r.Add(payload...))
}

func (ss *session) iqErr(iq *Element, typ, cond, text string) {
	e := iqError(iq, typ, cond, text)
	e.Set("to", ss.replyTo(iq))
	ss.send(e)
}

func (ss *session) handleIQ(iq *Element) {
	typ := iq.Get("type")
	if typ != "get" && typ != "set" {
		return // results and errors to us: nothing is waiting for them
	}
	if len(iq.Children) == 0 {
		ss.iqErr(iq, "modify", "bad-request", "")
		return
	}
	q := iq.Children[0]
	to := parseJID(iq.Get("to"))
	s := ss.srv
	switch {
	case to.domain == s.cfg.MUCDomain:
		ss.roomIQ(iq, q, to)
		return
	case to.domain == s.cfg.UploadDomain && to.local == "":
		ss.uploadIQ(iq, q)
		return
	case ss.local() && to.domain != s.cfg.Domain && ss.callIQ(iq, q, to):
		return
	case to.domain != "" && to.domain != s.cfg.Domain:
		if !s.cfg.S2S || ss.remote {
			ss.iqErr(iq, "cancel", "remote-server-not-found", "this server does not federate over XMPP")
			return
		}
		if err := s.checkPeer(to.domain); err != nil {
			ss.iqErr(iq, "cancel", "not-allowed", err.Error())
			return
		}
		if !s.farOK(ss.ctx, ss.user.ID, to) {
			ss.iqErr(iq, "cancel", "not-allowed", reachClosedText)
			return
		}
		if q.NS() == nsJingle && !s.st.CallsOpen(ss.ctx, ss.user.ID) { // app to app, past this server (spec §6.13)
			ss.iqErr(iq, "cancel", "not-allowed", callsClosedText)
			return
		}
		ss.noteRemote(to)
		s.sendRemote(iq)
		return
	case to.local != "" && q.NS() == nsJingle && q.Name() == "jingle" && typ == "set" && ss.callsOK():
		ss.jingleIQ(iq, q, to)
		return
	case to.local != "" && to.user() != ss.user.Addr:
		ss.contactIQ(iq, q, to)
		return
	}
	// To the server or to the account itself.
	account := to.local != ""
	if ss.remote { // another server's user asking ours: only public things
		switch q.NS() {
		case nsPing, nsDiscoI, nsDiscoIt, nsVersion:
		default:
			ss.iqErr(iq, "cancel", "service-unavailable", "")
			return
		}
	}
	switch q.NS() + " " + q.Name() {
	case nsSession + " session":
		ss.result(iq)
	case nsPing + " ping":
		ss.result(iq)
	case nsRoster + " query":
		ss.rosterIQ(iq, q)
	case nsDiscoI + " query":
		if q.Get("node") != "" {
			ss.iqErr(iq, "cancel", "item-not-found", "")
		} else if account {
			ss.result(iq, accountInfo(ss.srv.cfg.S2S && !ss.remote))
		} else {
			info := serverInfo(ss.srv.cfg.S2S)
			if ss.local() && ss.callsOK() {
				features(info, nsExtDisco)
			}
			ss.result(iq, info)
		}
	case nsDiscoIt + " query":
		if account {
			ss.result(iq, E(nsDiscoIt, "query"))
		} else {
			items := E(nsDiscoIt, "query").Add(
				E(nsDiscoIt, "item", "jid", s.cfg.MUCDomain, "name", "Groups"),
				E(nsDiscoIt, "item", "jid", s.cfg.UploadDomain, "name", "File upload"))
			if !ss.remote {
				for _, g := range s.st.ComponentDomains() { // gateways (§14.13)
					items.Add(E(nsDiscoIt, "item", "jid", g.Domain, "name", g.Name))
				}
			}
			ss.result(iq, items)
		}
	case nsCarbons + " enable", nsCarbons + " disable":
		if typ != "set" {
			ss.iqErr(iq, "modify", "bad-request", "")
			return
		}
		ss.mu.Lock()
		ss.carbons = q.Name() == "enable"
		ss.mu.Unlock()
		ss.result(iq)
	case nsMAM + " query":
		ss.mamIQ(iq, q, "")
	case nsMAM + " prefs":
		ss.result(iq, E(nsMAM, "prefs", "default", "always"))
	case nsPrivate + " query":
		ss.privateIQ(iq, q)
	case nsPush + " enable", nsPush + " disable":
		ss.pushIQ(iq, q)
	case nsExtDisco + " services":
		if account || !ss.callsOK() {
			ss.iqErr(iq, "cancel", "service-unavailable", "")
		} else {
			ss.result(iq, ss.srv.addressServices(q.Get("type")))
		}
	case nsVersion + " query":
		ss.result(iq, E(nsVersion, "query").Add(E(nsVersion, "name").T("homewren")))
	case nsBlocking + " blocklist", nsBlocking + " block", nsBlocking + " unblock":
		ss.blockingIQ(iq, q)
	case nsVCard + " vCard":
		if !account {
			ss.iqErr(iq, "cancel", "service-unavailable", "")
		} else if iq.Get("type") == "set" {
			ss.result(iq) // the name is set in HFCP apps; avatars aren't kept
		} else {
			ss.result(iq, vcard(ss.user))
		}
	default:
		ss.iqErr(iq, "cancel", "service-unavailable", "")
	}
}

// contactIQ answers iqs addressed to another user's JID on this server. With
// no XMPP presence-based forwarding of iqs, only disco and ping are answered.
func (ss *session) contactIQ(iq, q *Element, to jid) {
	u, err := ss.srv.st.VisibleUser(ss.ctx, ss.user.ID, to.user())
	if err != nil {
		ss.iqErr(iq, "cancel", "item-not-found", "")
		return
	}
	switch q.NS() + " " + q.Name() {
	case nsVCard + " vCard":
		if to.resource == "" && iq.Get("type") == "get" {
			ss.result(iq, vcard(u))
			return
		}
	case nsDiscoI + " query":
		if to.resource == "" {
			ss.result(iq, accountInfo(ss.srv.cfg.S2S && !ss.remote))
			return
		}
		if to.resource == presenceRes && ss.callsOK() && ss.srv.callable(to) {
			ss.callDisco(iq, q)
			return
		}
	case nsPing + " ping":
		if to.resource == "" {
			ss.result(iq)
			return
		}
	}
	ss.iqErr(iq, "cancel", "service-unavailable", "")
}

// vcard is vcard-temp (XEP-0054) for a user: the display name only.
func vcard(u store.User) *Element {
	return E(nsVCard, "vCard").Add(E(nsVCard, "FN").T(u.DisplayName), E(nsVCard, "NICKNAME").T(u.DisplayName))
}

func identity(category, typ, name string) *Element {
	return E(nsDiscoI, "identity", "category", category, "type", typ, "name", name)
}

func features(q *Element, vars ...string) *Element {
	for _, v := range vars {
		q.Add(E(nsDiscoI, "feature", "var", v))
	}
	return q
}

// serverInfo advertises exactly what is implemented (spec §14).
// With server-to-server XMPP it adds blocking (XEP-0191) and vCards.
func serverInfo(s2s bool) *Element {
	q := E(nsDiscoI, "query").Add(identity("server", "im", "homewren"))
	if s2s {
		return features(q, nsDiscoI, nsDiscoIt, nsPing, nsCarbons, nsPrivate, nsVersion, nsVCard, nsBlocking)
	}
	return features(q, nsDiscoI, nsDiscoIt, nsPing, nsCarbons, nsPrivate, nsVersion, nsVCard)
}

// accountInfo is disco#info on a user's bare JID: the user archive. No PEP,
// so clients publish no OMEMO device lists and fall back to plain messages.
// With server-to-server XMPP it also offers push (XEP-0357) to app servers
// that pass the third-party list.
func accountInfo(push bool) *Element {
	q := E(nsDiscoI, "query").Add(identity("account", "registered", ""))
	if push {
		return features(q, nsDiscoI, nsMAM, nsSID, nsPush)
	}
	return features(q, nsDiscoI, nsMAM, nsSID)
}

func (ss *session) rosterIQ(iq, q *Element) {
	if iq.Get("type") == "set" {
		// The roster is the household plus direct partners; it is derived, not
		// stored. Accept edits so clients stay happy, change nothing.
		ss.result(iq)
		return
	}
	users, err := ss.srv.st.XMPPRoster(ss.ctx, ss.user.ID)
	if err != nil {
		ss.iqErr(iq, "wait", "internal-server-error", "")
		return
	}
	r := E(nsRoster, "query")
	for _, u := range users {
		item := E(nsRoster, "item", "jid", ss.srv.userJID(u.Addr), "name", u.DisplayName, "subscription", u.Subscription)
		if u.Household {
			item.Add(E(nsRoster, "group").T("Household"))
		}
		r.Add(item)
	}
	ss.result(iq, r)
}

// privateIQ is private XML storage (XEP-0049), used only for bookmarks
// (XEP-0048): the user's HFCP groups, set to autojoin. Bookmarks are derived
// from membership, so stores are accepted and ignored.
func (ss *session) privateIQ(iq, q *Element) {
	if iq.Get("type") == "set" {
		ss.result(iq)
		return
	}
	if len(q.Children) == 0 {
		ss.iqErr(iq, "modify", "bad-request", "")
		return
	}
	want := q.Children[0]
	out := E(want.NS(), want.Name())
	if want.NS() == nsBookmark && want.Name() == "storage" {
		groups, err := ss.srv.st.XMPPGroups(ss.ctx, ss.user.ID)
		if err != nil {
			ss.iqErr(iq, "wait", "internal-server-error", "")
			return
		}
		for _, g := range groups {
			name := "Group"
			if g.Title != nil {
				name = *g.Title
			}
			out.Add(E(nsBookmark, "conference", "jid", ss.srv.roomJID(g.ID), "name", name, "autojoin", "true").Add(
				E(nsBookmark, "nick").T(ss.user.DisplayName)))
		}
	}
	ss.result(iq, E(nsPrivate, "query").Add(out))
}

// pushIQ handles XEP-0357 enable/disable. Push is not advertised: app servers
// such as p2.siacs.eu relay to Google or Apple, which principle 10 refuses
// (§5.4), and reaching any app server needs server-to-server XMPP.
func (ss *session) pushIQ(iq, q *Element) {
	s := ss.srv
	appServer := strings.ToLower(q.Get("jid"))
	if q.Name() == "disable" {
		if err := s.st.DisableXMPPPush(ss.ctx, ss.device, appServer, q.Get("node")); err != nil {
			ss.iqErr(iq, "wait", "internal-server-error", "")
			return
		}
		s.unwatchPush(ss.device, appServer, q.Get("node"))
		ss.result(iq)
		return
	}
	host := parseJID(appServer).domain
	if err := thirdparty.Check(host, "send push notifications through"); err != nil {
		ss.iqErr(iq, "cancel", "not-allowed", err.Error())
		return
	}
	if !s.cfg.S2S {
		ss.iqErr(iq, "cancel", "feature-not-implemented", "push to XMPP app servers needs server-to-server XMPP (HOMEWREN_FEDERATION open or both)")
		return
	}
	if host == "" || s.ours(host) || q.Get("node") == "" {
		ss.iqErr(iq, "modify", "bad-request", "enable needs an app server on another domain and a node")
		return
	}
	var opts string
	if x := q.Child(nsData, "x"); x != nil {
		opts = string(x.Bytes())
	}
	r := store.XMPPPush{DeviceID: ss.device, UserID: ss.user.ID, JID: appServer, Node: q.Get("node"), Options: opts}
	if err := s.st.EnableXMPPPush(ss.ctx, r); err != nil {
		ss.iqErr(iq, "wait", "internal-server-error", "")
		return
	}
	s.watchPush(r)
	ss.result(iq)
}

func itoa(n int64) string { return strconv.FormatInt(n, 10) }
