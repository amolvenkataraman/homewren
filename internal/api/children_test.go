// SPDX-License-Identifier: AGPL-3.0-or-later

package api_test

// Children's accounts (spec §6.13): acceptance items KD* in
// docs/02-PROTOTYPE-TODAY.md. Every way someone can reach a child is
// tried here; XMPP's are in internal/xmpp/children_test.go.

import (
	"context"
	"slices"
	"strings"
	"testing"
	"time"

	"homewren/internal/store"
)

// kid marks an account as a child's.
// kidZone is where the tests' children live: somewhere it is day now, so that
// the quiet hours every child has at first (21:00 to 07:00) aren't on, at
// whatever hour the tests run.
var kidZone = func() *time.Location {
	if h := time.Now().UTC().Hour(); h >= 7 && h < 20 {
		return time.UTC
	}
	l, err := time.LoadLocation("Etc/GMT-12") // 12 hours ahead, by POSIX's sign
	if err != nil {
		panic(err)
	}
	return l
}()

func (admin *client) kid(child *client, stage string, guardians ...*client) store.Child {
	admin.e.t.Helper()
	var gs []string
	for _, g := range guardians {
		gs = append(gs, g.user.Addr)
	}
	var c store.Child
	admin.must("PUT", "/v1/children/"+child.user.Addr, map[string]any{"stage": stage, "guardians": gs, "time_zone": kidZone.String()}, &c)
	return c
}

func (g *client) patchKid(child *client, body map[string]any) store.Child {
	g.e.t.Helper()
	var c store.Child
	g.must("PATCH", "/v1/children/"+child.user.Addr, body, &c)
	return c
}

func (g *client) person(child *client, body map[string]any) *apiErr {
	g.e.t.Helper()
	_, err := g.call("PUT", "/v1/children/"+child.user.Addr+"/people", body, nil)
	return err
}

func (g *client) approvals() []store.Approval {
	g.e.t.Helper()
	var l []store.Approval
	g.must("GET", "/v1/approvals", nil, &l)
	return l
}

func (g *client) decide(body map[string]any) {
	g.e.t.Helper()
	g.must("POST", "/v1/approvals", body, nil)
}

// quietNow puts a child in quiet hours for the hours around now, or ends them.
func (g *client) quietNow(child *client, on bool) {
	g.e.t.Helper()
	if !on {
		g.patchKid(child, map[string]any{"quiet": nil})
		return
	}
	now := time.Now().In(kidZone)
	c := g.patchKid(child, map[string]any{"quiet": map[string]string{"from": now.Add(-2 * time.Hour).Format("15:04"), "to": now.Add(2 * time.Hour).Format("15:04")}})
	if !c.Quiet.Now {
		g.e.t.Fatalf("not quiet now: %+v", c.Quiet)
	}
}

// sound checks the rule everything rests on: a child whose guardians decide
// is in no open conversation with a person from elsewhere who isn't
// approved (nor in a group approved with everyone in it).
func (e *env) sound() {
	e.t.Helper()
	var n int
	err := e.pool.QueryRow(context.Background(), `SELECT count(*) FROM children k
		JOIN members m ON m.user_id = k.user_id AND m.left_seq IS NULL AND m.hold IS NULL
		JOIN members o ON o.conv_id = m.conv_id AND o.left_seq IS NULL
		JOIN users u ON u.id = o.user_id AND (u.domain IS NOT NULL OR u.kind = 'bridged')
		WHERE k.new_people <> 'child' AND NOT k.paired
		AND NOT EXISTS (SELECT 1 FROM child_people p WHERE p.child_id = k.user_id AND p.state='approved' AND p.addr = regexp_replace(u.localpart, '^xmpp:', ''))
		AND NOT EXISTS (SELECT 1 FROM child_groups g WHERE g.child_id = k.user_id AND g.conv_id = m.conv_id AND g.state='approved')`).Scan(&n)
	if err != nil {
		e.t.Fatal(err)
	}
	if n != 0 {
		e.t.Fatalf("a child shares %d open conversations with people nobody approved", n)
	}
}

// home is a.example with a household: root (admin), heidi (guardian),
// frank (not a guardian) and grace (the child).
type home struct {
	a, b, d                   *fedServer
	root, heidi, frank, grace *client
}

func newHome(t *testing.T, stage string) *home {
	t.Helper()
	h := &home{}
	h.a, h.b, h.d, h.root = reachTrio(t)
	h.heidi, h.frank, h.grace = h.a.user("heidi"), h.a.user("frank"), h.a.user("grace")
	h.root.kid(h.grace, stage, h.heidi)
	return h
}

// KD1: an admin marks a child's account; guardians run it; the child reads
// the same rules.
func TestKD1Marking(t *testing.T) {
	e := newEnv(t)
	root, heidi, frank, grace, ivan := e.user("root"), e.user("heidi"), e.user("frank"), e.user("grace"), e.user("ivan")
	if _, err := heidi.call("PUT", "/v1/children/grace", map[string]any{"stage": "family", "guardians": []string{"heidi"}}, nil); err == nil || err.Code != "forbidden" {
		t.Fatalf("someone who isn't an admin marked a child: %+v", err)
	}
	for _, bad := range []map[string]any{
		{"stage": "family", "guardians": []string{}},
		{"stage": "family", "guardians": []string{"grace"}},
		{"stage": "toddler", "guardians": []string{"heidi"}},
		{"stage": "family", "guardians": []string{"nobody"}},
	} {
		if _, err := root.call("PUT", "/v1/children/grace", bad, nil); err == nil {
			t.Fatalf("accepted %v", bad)
		}
	}
	if _, err := root.call("PUT", "/v1/children/root", map[string]any{"stage": "family", "guardians": []string{"heidi"}}, nil); err == nil {
		t.Fatal("an admin became a child")
	}
	mark := heidi.poll(0, 0).Next
	c := root.kid(grace, "approved", heidi)
	if c.Stage != "approved" || c.Rules.NewPeople != "guardians" || c.Rules.Links || c.Quiet.Hours == nil || c.Quiet.Hours.From != "21:00" || c.Quiet.TimeZone != kidZone.String() || c.Mine {
		t.Fatalf("defaults: %+v", c)
	}
	if !slices.Contains(eventTypes(heidi, mark), "child.updated") {
		t.Fatal("the guardian's devices didn't hear")
	}
	// A guardian isn't a child, and a child isn't an admin; neither has a reach to set.
	if _, err := root.call("PUT", "/v1/children/heidi", map[string]any{"stage": "family", "guardians": []string{"frank"}}, nil); err == nil {
		t.Fatal("a guardian became a child")
	}
	for _, body := range []map[string]any{{"admin": true}, {"reach": "open"}} {
		if _, err := root.call("PATCH", "/v1/admin/users/grace", body, nil); err == nil {
			t.Fatalf("a child's account took %v", body)
		}
	}
	// To anyone else there is no such child; the child changes nothing.
	for _, x := range []*client{frank, grace} {
		if _, err := x.call("PATCH", "/v1/children/grace", map[string]any{"stage": "near_adult"}, nil); err == nil || err.Status != 404 {
			t.Fatalf("%s changed the rules: %+v", x.user.Addr, err)
		}
		if err := x.person(grace, map[string]any{"addr": "dave@d.example", "state": "approved"}); err == nil {
			t.Fatalf("%s approved someone", x.user.Addr)
		}
	}
	// The guardian does. A guardian's own quiet hours outlive a new stage.
	c = heidi.patchKid(grace, map[string]any{"quiet": map[string]any{"from": "20:30", "to": "06:45", "weekend": map[string]string{"from": "22:00", "to": "08:00"}}})
	c = heidi.patchKid(grace, map[string]any{"stage": "groups"})
	if !c.Mine || !c.Rules.GroupPeople || c.Quiet.Hours.From != "20:30" || c.Quiet.Hours.Weekend == nil {
		t.Fatalf("after a new stage: %+v", c)
	}
	for _, bad := range []map[string]any{{"quiet": map[string]string{"from": "21:00", "to": "21:00"}}, {"quiet": map[string]string{"from": "25:00", "to": "07:00"}}, {"new_people": "everyone"}, {"stage": "x"}} {
		if _, err := heidi.call("PATCH", "/v1/children/grace", bad, nil); err == nil {
			t.Fatalf("accepted %v", bad)
		}
	}
	// The child reads the rules, who set them and when.
	var mine store.Child
	grace.must("GET", "/v1/me/child", nil, &mine)
	if mine.Stage != "groups" || len(mine.Guardians) != 1 || mine.Guardians[0].Addr != "heidi" || len(mine.Log) < 3 || mine.Log[0].What != "stage" || mine.Log[0].By.Addr != "heidi" {
		t.Fatalf("the child's page: %+v", mine)
	}
	var me store.Me
	grace.must("GET", "/v1/me", nil, &me)
	if !me.Child {
		t.Fatal("GET /me doesn't say it is a child's account")
	}
	if _, err := ivan.call("GET", "/v1/me/child", nil, nil); err == nil || err.Status != 404 {
		t.Fatalf("someone else has rules: %+v", err)
	}
	// While there is a child here, nobody signs themselves up.
	if _, err := e.call("POST", "/v1/auth/register", "", map[string]string{"username": "newbie", "password": "password-newbie"}, nil); err == nil {
		t.Fatal("someone made their own account next to a child's")
	}
	// Bots learn nothing of it.
	bot, _ := e.makeBot(heidi, map[string]any{"display_name": "Butler", "username": "butler"})
	for _, p := range []string{"/v1/children", "/v1/approvals", "/v1/me/child"} {
		if _, err := bot.call("GET", p, nil, nil); err == nil || err.Status != 403 {
			t.Fatalf("a bot read %s: %+v", p, err)
		}
	}
	// Ending it gives an ordinary account back.
	heidi.must("DELETE", "/v1/children/grace", nil, nil)
	if _, err := grace.call("GET", "/v1/me/child", nil, nil); err == nil {
		t.Fatal("still a child's account")
	}
	e.register("newbie")
}

// KD2: someone on another server writes to the child: the guardians are
// asked, the child hears nothing until they say yes.
func TestKD2StrangerIn(t *testing.T) {
	h := newHome(t, "approved")
	dave, erin, frank := h.d.user("dave"), h.d.user("erin"), h.d.user("frank")
	start, gstart := h.grace.poll(0, 0).Next, h.heidi.poll(0, 0).Next

	c, err := directTo(dave, "grace@a.example")
	if err != nil {
		t.Fatal(err)
	}
	dave.say(c.ID, "want some sweets?")
	eventually(t, "Heidi is asked", func() bool { l := h.heidi.approvals(); return len(l) == 1 })
	ap := h.heidi.approvals()[0]
	if ap.Kind != "person" || ap.Conv != c.ID || ap.Child.Addr != "grace" || len(ap.People) != 1 || ap.People[0].Addr != "dave@d.example" || ap.AskedBy != nil {
		t.Fatalf("approval: %+v", ap)
	}
	if raw := dump(ap); strings.Contains(raw, "sweets") {
		t.Fatalf("a guardian was shown the message: %s", raw)
	}
	if !slices.Contains(eventTypes(h.heidi, gstart), "approval.new") {
		t.Fatal("no approval.new")
	}
	if len(h.frank.approvals()) != 0 || len(h.grace.approvals()) != 0 {
		t.Fatal("someone else sees the approval")
	}
	// The child: no request, no conversation, no name; only that one waits.
	if len(requestsOf(h.grace)) != 0 || listed(h.grace, c.ID) {
		t.Fatal("the child sees the stranger")
	}
	for _, p := range []string{"/accept", "/decline"} {
		if _, err := h.grace.call("POST", "/v1/requests/"+c.ID+p, nil, nil); err == nil || err.Status != 404 {
			t.Fatalf("the child answered it: %+v", err)
		}
	}
	for _, e := range h.grace.poll(start, 0).Events {
		if e.Type != "child.updated" {
			t.Fatalf("the child's feed has %s", e.Type)
		}
	}
	var mine store.Child
	h.grace.must("GET", "/v1/me/child", nil, &mine)
	if mine.Waiting != 1 || strings.Contains(dump(mine), "dave") {
		t.Fatalf("the child's page: %s", dump(mine))
	}
	h.a.sound()

	h.heidi.decide(map[string]any{"child": "grace", "conv": c.ID, "decision": "approve"})
	if !listed(h.grace, c.ID) || len(historyTexts(h.grace, c.ID)) != 1 || len(h.heidi.approvals()) != 0 {
		t.Fatal("approved, but the chat isn't there")
	}
	h.grace.say(c.ID, "no thanks")
	eventually(t, "dave gets the answer", func() bool { return len(historyTexts(dave, c.ID)) == 2 })
	h.a.sound()

	// "Not now" and "block": gone, and trying again asks nobody.
	for name, x := range map[string]struct {
		who      *client
		decision string
	}{"later": {erin, "later"}, "block": {frank, "block"}} {
		c, err := directTo(x.who, "grace@a.example")
		if err != nil {
			t.Fatal(err)
		}
		x.who.say(c.ID, "hi")
		eventually(t, "an approval for "+name, func() bool { return len(h.heidi.approvals()) == 1 })
		h.heidi.decide(map[string]any{"child": "grace", "conv": c.ID, "decision": x.decision})
		x.who.say(c.ID, "hello?")
		time.Sleep(300 * time.Millisecond)
		if len(h.heidi.approvals()) != 0 || listed(h.grace, c.ID) {
			t.Fatalf("%s: still there", name)
		}
	}
	h.a.sound()

	// Family only: a stranger is turned away and nobody is bothered.
	h.heidi.patchKid(h.grace, map[string]any{"stage": "family"})
	g := h.d.user("gina")
	if c, err := directTo(g, "grace@a.example"); err == nil {
		g.say(c.ID, "hi")
	}
	time.Sleep(500 * time.Millisecond)
	if n := len(h.heidi.approvals()); n != 0 {
		t.Fatalf("%d approvals in family only", n)
	}
	h.a.sound()
}

// KD3: the child adds someone: the guardians are asked first, and until
// then no other server hears of it.
func TestKD3ChildReachesOut(t *testing.T) {
	h := newHome(t, "approved")
	h.d.user("dave")
	if o := lookup(h.grace, "dave@d.example"); len(o) != 1 || o[0].Available || o[0].Code != "approval.needed" || !strings.Contains(o[0].Why, "Heidi") {
		t.Fatalf("lookup: %+v", o)
	}
	if len(h.heidi.approvals()) != 0 {
		t.Fatal("looking someone up asked the guardians")
	}
	_, err := directTo(h.grace, "dave@d.example")
	errCode(t, err, "approval.needed")
	if !strings.Contains(err.Msg, "Heidi") {
		t.Fatalf("the child isn't told who decides: %q", err.Msg)
	}
	directTo(h.grace, "dave@d.example") // again: still one question
	l := h.heidi.approvals()
	if len(l) != 1 || l[0].People[0].Addr != "dave@d.example" || l[0].AskedBy == nil || l[0].AskedBy.Addr != "grace" {
		t.Fatalf("approvals: %+v", l)
	}
	var known int
	h.a.pool.QueryRow(context.Background(), `SELECT count(*) FROM fed_peers WHERE domain='d.example'`).Scan(&known)
	if known != 0 {
		t.Fatal("the other server was contacted before anyone approved")
	}
	var mine store.Child
	h.grace.must("GET", "/v1/me/child", nil, &mine)
	if len(mine.People) != 1 || mine.People[0].State != "asked" {
		t.Fatalf("the child doesn't see their own question: %+v", mine.People)
	}
	h.heidi.decide(map[string]any{"child": "grace", "addr": "dave@d.example", "decision": "approve"})
	c, err := directTo(h.grace, "dave@d.example")
	if err != nil {
		t.Fatal(err)
	}
	h.grace.say(c.ID, "hi dave")
	h.a.sound()

	// Blocking someone the child talks to ends the chat; the child is told why.
	if err := h.heidi.person(h.grace, map[string]any{"addr": "dave@d.example", "state": "blocked"}); err != nil {
		t.Fatal(err)
	}
	if listed(h.grace, c.ID) {
		t.Fatal("blocked, and the chat is still there")
	}
	h.a.sound()
	if _, err := directTo(h.grace, "dave@d.example"); err == nil || !strings.Contains(err.Msg, "blocked") {
		t.Fatalf("after a block: %+v", err)
	}
	// The household can't be blocked, and a bare name needs nobody's yes.
	if err := h.heidi.person(h.grace, map[string]any{"addr": "frank", "state": "blocked"}); err == nil {
		t.Fatal("blocked a household member")
	}
	h.grace.direct(h.frank)
}

// KD4: groups: here, on another server, and people who join later.
func TestKD4Groups(t *testing.T) {
	h := newHome(t, "approved")
	dave, erin := h.d.user("dave"), h.d.user("erin")

	// Here: nobody brings someone unapproved in beside the child, in either order.
	g := h.frank.group("Cricket", h.grace)
	h.frank.must("PATCH", "/v1/conversations/"+g.ID, map[string]any{"federation": "on", "federation_peers": "any"}, nil)
	_, err := h.frank.call("POST", "/v1/conversations/"+g.ID+"/members", map[string]any{"addr": "dave@d.example"}, nil)
	errCode(t, err, "approval.needed")
	g2 := h.frank.group("Chess")
	h.frank.must("PATCH", "/v1/conversations/"+g2.ID, map[string]any{"federation": "on", "federation_peers": "any"}, nil)
	h.frank.must("POST", "/v1/conversations/"+g2.ID+"/members", map[string]any{"addr": "erin@d.example"}, nil)
	_, err = h.frank.call("POST", "/v1/conversations/"+g2.ID+"/members", map[string]any{"addr": "grace"}, nil)
	errCode(t, err, "approval.needed")
	h.a.sound()
	l := h.heidi.approvals()
	if len(l) != 2 || l[0].AskedBy == nil || l[0].AskedBy.Addr != "frank" {
		t.Fatalf("approvals: %+v", l)
	}
	h.heidi.decide(map[string]any{"child": "grace", "addr": "dave@d.example", "decision": "approve"})
	h.frank.must("POST", "/v1/conversations/"+g.ID+"/members", map[string]any{"addr": "dave@d.example"}, nil)
	h.a.sound()

	// On another server: the whole group waits, everyone new in it named.
	far := dave.group("Minecraft")
	dave.must("PATCH", "/v1/conversations/"+far.ID, map[string]any{"federation": "on", "federation_peers": "any"}, nil)
	dave.must("POST", "/v1/conversations/"+far.ID+"/members", map[string]any{"addr": "erin"}, nil)
	dave.must("POST", "/v1/conversations/"+far.ID+"/members", map[string]any{"addr": "grace@a.example"}, nil)
	eventually(t, "the group waits", func() bool {
		return slices.ContainsFunc(h.heidi.approvals(), func(a store.Approval) bool { return a.Conv == far.ID })
	})
	for _, a := range h.heidi.approvals() {
		if a.Conv == far.ID && (a.Kind != "group" || len(a.People) != 1 || a.People[0].Addr != "erin@d.example" || *a.Title != "Minecraft") {
			t.Fatalf("group approval: %+v", a)
		}
	}
	if listed(h.grace, far.ID) {
		t.Fatal("the child is in the group already")
	}
	h.heidi.decide(map[string]any{"child": "grace", "conv": far.ID, "decision": "approve"})
	if !listed(h.grace, far.ID) {
		t.Fatal("approved, but the group isn't there")
	}
	h.a.sound()

	// Someone new joins there, where this server has no say: the group goes
	// out of the child's sight until the guardians answer.
	h.d.user("greg")
	dave.must("POST", "/v1/conversations/"+far.ID+"/members", map[string]any{"addr": "greg"}, nil)
	eventually(t, "the group is paused", func() bool { return !listed(h.grace, far.ID) })
	h.a.sound()
	dave.say(far.ID, "while paused")
	l = h.heidi.approvals()
	i := slices.IndexFunc(l, func(a store.Approval) bool { return a.Conv == far.ID })
	if i < 0 || l[i].Kind != "paused" || len(l[i].People) != 1 || l[i].People[0].Addr != "greg@d.example" {
		t.Fatalf("approvals: %+v", l)
	}
	if _, err := h.grace.call("POST", "/v1/conversations/"+far.ID+"/messages", map[string]any{"txn": "p1", "type": "msg.text", "body": map[string]string{"text": "x"}}, nil); err == nil {
		t.Fatal("the child wrote in a paused group")
	}
	// Greg leaves: nobody to ask about, so it comes back by itself.
	dave.must("DELETE", "/v1/conversations/"+far.ID+"/members/greg", nil, nil)
	eventually(t, "the group is back", func() bool { return listed(h.grace, far.ID) })
	// He comes back and is blocked: the child is out of it.
	dave.must("POST", "/v1/conversations/"+far.ID+"/members", map[string]any{"addr": "greg"}, nil)
	eventually(t, "paused again", func() bool { return !listed(h.grace, far.ID) })
	if err := h.heidi.person(h.grace, map[string]any{"addr": "greg@d.example", "state": "blocked"}); err != nil {
		t.Fatal(err)
	}
	if listed(h.grace, far.ID) || slices.ContainsFunc(h.heidi.approvals(), func(a store.Approval) bool { return a.Conv == far.ID }) {
		t.Fatal("still there after the block")
	}
	h.a.sound()
	_ = erin
}

// KD5: friends of approved groups may write by themselves; paired servers
// and near-adults follow the stage.
func TestKD5Stages(t *testing.T) {
	h := newHome(t, "groups")
	dave, erin := h.d.user("dave"), h.d.user("erin")
	far := dave.group("Orchestra")
	dave.must("PATCH", "/v1/conversations/"+far.ID, map[string]any{"federation": "on", "federation_peers": "any"}, nil)
	dave.must("POST", "/v1/conversations/"+far.ID+"/members", map[string]any{"addr": "grace@a.example"}, nil)
	eventually(t, "the group waits", func() bool { return len(h.heidi.approvals()) == 1 })
	h.heidi.decide(map[string]any{"child": "grace", "conv": far.ID, "decision": "approve"})
	dave.must("POST", "/v1/conversations/"+far.ID+"/members", map[string]any{"addr": "erin"}, nil)
	eventually(t, "erin joined", func() bool { c, ok := convOn(h.grace, far.ID); return ok && len(c.Members) == 3 })
	if !listed(h.grace, far.ID) || len(h.heidi.approvals()) != 0 {
		t.Fatal("someone joining an approved group needed another yes")
	}
	c, err := directTo(erin, "grace@a.example")
	if err != nil {
		t.Fatal(err)
	}
	erin.say(c.ID, "hi, from orchestra")
	eventually(t, "a friend from the group", func() bool { return listed(h.grace, c.ID) })

	// Stricter again: erin was never approved herself.
	h.heidi.patchKid(h.grace, map[string]any{"stage": "approved"})
	if listed(h.grace, c.ID) {
		t.Fatal("a stricter stage left the chat open")
	}
	// Near-adult: the child answers for themselves, and chats that waited are theirs.
	h.heidi.patchKid(h.grace, map[string]any{"stage": "near_adult"})
	if len(h.heidi.approvals()) != 0 {
		t.Fatalf("a near-adult's guardians are still asked: %+v", h.heidi.approvals())
	}
	f := h.d.user("fay")
	c, err = directTo(f, "grace@a.example")
	if err != nil {
		t.Fatal(err)
	}
	f.say(c.ID, "hi")
	eventually(t, "Grace's own request", func() bool {
		return slices.ContainsFunc(requestsOf(h.grace), func(r store.RequestInfo) bool { return r.Conv.ID == c.ID })
	})
	h.grace.must("POST", "/v1/requests/"+c.ID+"/accept", nil, nil)
	// Paired servers' people, when that is on, without asking.
	bob := h.b.user("bob")
	h.heidi.patchKid(h.grace, map[string]any{"stage": "approved"})
	h.heidi.patchKid(h.grace, map[string]any{"paired": true})
	c, err = directTo(bob, "grace@a.example")
	if err != nil {
		t.Fatal(err)
	}
	eventually(t, "a paired server's person", func() bool { return listed(h.grace, c.ID) })
	h.heidi.patchKid(h.grace, map[string]any{"paired": false})
	if listed(h.grace, c.ID) {
		t.Fatal("turning paired off left the chat open")
	}
	h.a.sound()
}

// KD6: bridges, both the child's own and what a bridge relays, and bots.
func TestKD6BridgesAndBots(t *testing.T) {
	e := newEnv(t)
	root, heidi, frank, grace := e.user("root"), e.user("heidi"), e.user("frank"), e.user("grace")
	root.kid(grace, "approved", heidi)
	if _, err := grace.call("POST", "/v1/me/bridges", map[string]any{"net": "matrix", "name": "Matrix", "federated": true, "reaches": []string{"home.example"}}, nil); err == nil || err.Code != "forbidden" {
		t.Fatalf("the child connected a network: %+v", err)
	}
	if _, err := grace.call("POST", "/v1/bots", map[string]any{"display_name": "B", "username": "b"}, nil); err == nil || err.Code != "forbidden" {
		t.Fatalf("the child made a bot: %+v", err)
	}
	heidi.patchKid(grace, map[string]any{"links": true})
	b := e.registerBridge(root, map[string]any{"owner": "grace", "net": "matrix", "name": "Matrix", "federated": true, "reaches": []string{"home.example"}})
	b.putUser("matrix/bob:home.example", "Bob", "@bob:home.example")
	b.putUser("matrix/eve:home.example", "Eve", "@eve:home.example")

	// Someone writes on the other network: held, whatever the bridge says it is.
	p := b.portal("direct", "", "grace", "!1:home.example", "matrix/bob:home.example")
	if listed(grace, p.ID) || len(requestsOf(grace)) != 0 {
		t.Fatal("a bridged stranger got through")
	}
	b.sendAs("matrix/bob:home.example", p.ID, "$1", "psst")
	l := heidi.approvals()
	if len(l) != 1 || l[0].People[0].Addr != "matrix/bob:home.example" {
		t.Fatalf("approvals: %+v", l)
	}
	e.sound()
	// The child opening a chat there is a question too, and the bridge hears nothing.
	_, err := grace.call("POST", "/v1/conversations", map[string]string{"target": "matrix/eve:home.example"}, nil)
	errCode(t, err, "approval.needed")
	if len(heidi.approvals()) != 2 {
		t.Fatalf("approvals: %+v", heidi.approvals())
	}
	heidi.decide(map[string]any{"child": "grace", "conv": p.ID, "decision": "approve"})
	if !listed(grace, p.ID) || len(grace.history(p.ID)) != 1 {
		t.Fatal("approved, but the portal isn't there")
	}
	// The bridge can't slip someone else into it.
	b.putUser("matrix/mallory:home.example", "Mallory", "@mallory:home.example")
	gp := b.portal("group", "Room", "grace", "!2:home.example", "matrix/bob:home.example")
	if !listed(grace, gp.ID) {
		t.Fatal("a room with only approved people waits")
	}
	if _, err := b.call("POST", "/v1/conversations/"+gp.ID+"/members", "matrix/bob:home.example", map[string]any{"addr": "matrix/mallory:home.example"}, nil); err == nil {
		t.Fatal("the bridge brought someone new in beside the child")
	}
	e.sound()

	// A grown-up's bot that stays home is fine; one that reaches out is someone new.
	home, _ := e.makeBot(frank, map[string]any{"display_name": "Shopping", "username": "shopping"})
	out, _ := e.makeBot(root, map[string]any{"display_name": "Cloudy", "username": "cloudy", "reaches": []string{"api.example.org"}})
	g := frank.group("Family", grace)
	frank.must("POST", "/v1/conversations/"+g.ID+"/members", map[string]any{"addr": home.user.Addr}, nil)
	rg := root.group("Homework", grace)
	_, err = root.call("POST", "/v1/conversations/"+rg.ID+"/members", map[string]any{"addr": out.user.Addr}, nil)
	errCode(t, err, "approval.needed")
	i := slices.IndexFunc(heidi.approvals(), func(a store.Approval) bool { return a.People[0].Addr == out.user.Addr })
	if i < 0 {
		t.Fatalf("no approval for the bot: %+v", heidi.approvals())
	}
	heidi.decide(map[string]any{"child": "grace", "addr": out.user.Addr, "decision": "approve"})
	root.must("POST", "/v1/conversations/"+rg.ID+"/members", map[string]any{"addr": out.user.Addr}, nil)
}

// KD7: in quiet hours the child sends nothing and nothing rings, except
// with guardians and people marked "always".
func TestKD7QuietHours(t *testing.T) {
	e, _, pushed := callEnv(t)
	root, heidi, frank, grace := e.user("root"), e.user("heidi"), e.user("frank"), e.user("grace")
	root.kid(grace, "approved", heidi)
	heidi.quietNow(grace, false)
	subscribe(t, grace, frank)
	withA, withM := grace.direct(frank), grace.direct(heidi)
	g := frank.group("Family", grace, heidi)
	early := grace.say(withA.ID, "before")
	call := func(c *client, conv string) (callResp, *apiErr) {
		var r callResp
		_, err := c.call("POST", "/v1/conversations/"+conv+"/call", map[string]string{"kind": "audio"}, &r)
		return r, err
	}
	refused := func(what string, err *apiErr) {
		t.Helper()
		if err == nil || err.Code != "quiet.hours" {
			t.Fatalf("%s in quiet hours: %+v", what, err)
		}
	}
	pushes := func() int {
		pushed.mu.Lock()
		defer pushed.mu.Unlock()
		return len(endpointsOf(pushed.calls, "msg")) + len(endpointsOf(pushed.calls, "call"))
	}

	heidi.quietNow(grace, true)
	msg := map[string]any{"txn": "q1", "type": "msg.text", "body": map[string]string{"text": "psst"}}
	_, err := grace.call("POST", "/v1/conversations/"+withA.ID+"/messages", msg, nil)
	refused("a message", err)
	_, err = grace.call("POST", "/v1/conversations/"+withA.ID+"/messages", map[string]any{"txn": "q2", "type": "msg.text", "persist": false, "body": map[string]string{"text": "psst"}}, nil)
	refused("an ephemeral message", err)
	_, err = grace.call("PATCH", "/v1/messages/"+early.ID, map[string]any{"body": map[string]string{"text": "edited"}}, nil)
	refused("an edit", err)
	_, err = grace.call("PUT", "/v1/messages/"+early.ID+"/reactions/%F0%9F%91%8D", nil, nil)
	refused("a reaction", err)
	_, err = grace.call("POST", "/v1/conversations/"+g.ID+"/messages", msg, nil)
	refused("a group message", err)
	_, err = call(grace, withA.ID)
	refused("a call", err)
	grace.must("DELETE", "/v1/messages/"+early.ID, nil, nil) // taking something back is always fine

	// Guardians, both ways.
	grace.say(withM.ID, "I can't sleep")
	k, err := call(heidi, withM.ID)
	if err != nil {
		t.Fatal(err)
	}
	grace.joinCall(k.Call.ID)
	heidi.must("POST", "/v1/calls/"+k.Call.ID+"/end", nil, nil)

	// Others: the caller is told, a message arrives without waking anyone.
	_, err = call(frank, withA.ID)
	refused("being called", err)
	if !strings.Contains(err.Msg, "Grace has quiet hours until") {
		t.Fatalf("the caller reads %q", err.Msg)
	}
	time.Sleep(200 * time.Millisecond)
	before := pushes()
	frank.say(withA.ID, "see you tomorrow")
	seq := grace.seq()
	k, err = call(frank, g.ID) // Heidi could take it
	if err != nil {
		t.Fatal(err)
	}
	time.Sleep(300 * time.Millisecond)
	if n := pushes(); n != before {
		t.Fatalf("%d pushes woke the child", n-before)
	}
	if ts := eventTypes(grace, seq); slices.Contains(ts, "call.started") {
		t.Fatalf("a call rang in quiet hours: %v", ts)
	}
	if !slices.Contains(historyTexts(grace, withA.ID), "2:see you tomorrow") {
		t.Fatalf("the message isn't there: %v", historyTexts(grace, withA.ID))
	}
	_, err = grace.call("POST", "/v1/calls/"+k.Call.ID+"/join", nil, nil)
	refused("joining a call", err)
	// Tonight they may stay up.
	c := heidi.patchKid(grace, map[string]any{"stay_up": true})
	if c.Quiet.Now || c.Quiet.OffUntil == nil {
		t.Fatalf("stay up: %+v", c.Quiet)
	}
	grace.joinCall(k.Call.ID)
	frank.must("POST", "/v1/calls/"+k.Call.ID+"/end", nil, nil)
	grace.say(withA.ID, "still up")
	heidi.patchKid(grace, map[string]any{"stay_up": false})
	_, err = grace.call("POST", "/v1/conversations/"+withA.ID+"/messages", msg, nil)
	refused("a message", err)
	// Someone marked "always".
	if err := heidi.person(grace, map[string]any{"addr": "frank", "state": "approved", "always": true}); err != nil {
		t.Fatal(err)
	}
	grace.say(withA.ID, "goodnight")
	if _, err := call(frank, withA.ID); err != nil {
		t.Fatalf("an always person couldn't call: %+v", err)
	}
}

// KD7 across servers: the child's own server keeps quiet hours in chats
// hosted elsewhere, and a caller there learns no house rules.
func TestKD7QuietAcrossServers(t *testing.T) {
	a, b, _, bob := callPair(t)
	root := a.login("root", "root-2")
	heidi, grace := a.user("heidi"), a.user("grace")
	root.kid(grace, "approved", heidi)
	if err := heidi.person(grace, map[string]any{"addr": "bob@b.example", "state": "approved"}); err != nil {
		t.Fatal(err)
	}
	heidi.quietNow(grace, false)
	hosted, err := directTo(grace, "bob@b.example") // hosted by A
	if err != nil {
		t.Fatal(err)
	}
	far := bob.group("Band")
	bob.must("PATCH", "/v1/conversations/"+far.ID, map[string]any{"federation": "on"}, nil)
	bob.must("POST", "/v1/conversations/"+far.ID+"/members", map[string]any{"addr": "grace@a.example"}, nil)
	eventually(t, "the band", func() bool { return listed(grace, far.ID) })
	eventually(t, "bob has the chat", func() bool { return listed(bob, hosted.ID) })
	grace.say(far.ID, "hello band")

	heidi.quietNow(grace, true)
	for _, conv := range []string{hosted.ID, far.ID} {
		_, err := grace.call("POST", "/v1/conversations/"+conv+"/messages", map[string]any{"txn": "z" + conv, "type": "msg.text", "body": map[string]string{"text": "x"}}, nil)
		errCode(t, err, "quiet.hours")
		_, err = grace.call("POST", "/v1/conversations/"+conv+"/call", map[string]string{"kind": "audio"}, nil)
		errCode(t, err, "quiet.hours")
	}
	_, e := bob.call("POST", "/v1/conversations/"+hosted.ID+"/call", map[string]string{"kind": "audio"}, nil)
	if e == nil || strings.Contains(e.Msg, "quiet") {
		t.Fatalf("bob calling: %+v", e)
	}
	seq := grace.seq()
	k := bob.startCall(far.ID, "audio").Call
	time.Sleep(1500 * time.Millisecond)
	if ts := eventTypes(grace, seq); slices.Contains(ts, "call.started") {
		t.Fatalf("a call from elsewhere rang: %v", ts)
	}
	if _, err := grace.call("POST", "/v1/calls/"+k.ID+"/join", nil, nil); err == nil || err.Code != "quiet.hours" {
		t.Fatalf("joined a call elsewhere: %+v", err)
	}
	_ = b
}

// KD8: a trusted adult: no ordinary setting blocks or silences them. A
// guardian or admin can remove them at once, and the child is told.
func TestKD8TrustedAdult(t *testing.T) {
	h := newHome(t, "approved")
	aunt := h.d.user("aunt")
	put := func(body map[string]any) *apiErr {
		body["addr"] = "aunt@d.example"
		return h.heidi.person(h.grace, body)
	}
	if err := put(map[string]any{"state": "approved", "trusted": true}); err != nil {
		t.Fatal(err)
	}
	h.heidi.quietNow(h.grace, true)
	c, err := directTo(aunt, "grace@a.example")
	if err != nil {
		t.Fatal(err)
	}
	aunt.say(c.ID, "you can always write to me")
	eventually(t, "the aunt's message", func() bool { return listed(h.grace, c.ID) && len(historyTexts(h.grace, c.ID)) == 1 })
	still := func(what string) {
		t.Helper()
		if !listed(h.grace, c.ID) {
			t.Fatalf("%s cut the trusted adult off", what)
		}
		h.grace.say(c.ID, "after: "+what)
	}
	still("quiet hours")
	for _, body := range []map[string]any{{"state": "blocked"}, {"state": "later"}, {"state": "approved", "always": false}} {
		if err := put(body); err == nil || err.Code != "forbidden" {
			t.Fatalf("a guardian did %v: %+v", body, err)
		}
	}
	if _, err := h.heidi.call("DELETE", "/v1/children/grace/people", map[string]any{"addr": "aunt@d.example"}, nil); err == nil {
		t.Fatal("a guardian removed the trusted adult")
	}
	if _, err := h.root.call("PUT", "/v1/children/grace/people", map[string]any{"addr": "xmpp:aunt@d.example", "state": "blocked"}, nil); err == nil {
		t.Fatal("an admin blocked the trusted adult by another scheme")
	}
	h.heidi.patchKid(h.grace, map[string]any{"stage": "family"})
	still("family only")
	h.heidi.decide(map[string]any{"child": "grace", "addr": "aunt@d.example", "decision": "approve"})
	if _, err := h.heidi.call("POST", "/v1/approvals", map[string]any{"child": "grace", "addr": "aunt@d.example", "decision": "block"}, nil); err == nil {
		t.Fatal("blocked through an approval")
	}
	// Not by starting over either.
	h.heidi.must("DELETE", "/v1/children/grace", nil, nil)
	h.root.kid(h.grace, "family", h.heidi)
	still("marking the account again")
	// At most two, and the child's page names them.
	h.heidi.person(h.grace, map[string]any{"addr": "uncle@d.example", "state": "approved", "trusted": true})
	if err := h.heidi.person(h.grace, map[string]any{"addr": "third@d.example", "state": "approved", "trusted": true}); err == nil {
		t.Fatal("a third trusted adult")
	}
	var mine store.Child
	h.grace.must("GET", "/v1/me/child", nil, &mine)
	if n := len(mine.People); n != 2 || !mine.People[0].Trusted {
		t.Fatalf("people: %+v", mine.People)
	}
	if mine.TrustRemoved != nil {
		t.Fatalf("told of a removal that wasn't: %+v", mine.TrustRemoved)
	}
	// The child can, and then the guardians decide again.
	h.grace.must("DELETE", "/v1/me/child/trusted", map[string]any{"addr": "aunt@d.example"}, nil)
	h.grace.must("GET", "/v1/me/child", nil, &mine)
	if mine.TrustRemoved != nil {
		t.Fatal("the child's own choice isn't news to them")
	}
	if err := put(map[string]any{"state": "blocked"}); err != nil {
		t.Fatal(err)
	}
	if listed(h.grace, c.ID) {
		t.Fatal("still there after a block")
	}
	h.a.sound()
}

func TestKD8RemovingATrustedAdult(t *testing.T) {
	h := newHome(t, "approved")
	aunt := h.d.user("aunt")
	aunts := map[string]any{"addr": "aunt@d.example"}
	h.heidi.person(h.grace, map[string]any{"addr": "aunt@d.example", "state": "approved", "trusted": true})
	c, err := directTo(aunt, "grace@a.example")
	if err != nil {
		t.Fatal(err)
	}
	eventually(t, "the chat", func() bool { return listed(h.grace, c.ID) })

	// Only a guardian or an admin.
	if _, err := h.frank.call("DELETE", "/v1/children/grace/trusted", aunts, nil); err == nil || err.Status != 404 {
		t.Fatalf("someone else removed them: %+v", err)
	}
	if _, err := h.grace.call("DELETE", "/v1/children/grace/trusted", aunts, nil); err == nil {
		t.Fatal("the child used the guardians' way")
	}
	from := h.grace.seq()
	h.heidi.must("DELETE", "/v1/children/grace/trusted", aunts, nil)
	if listed(h.grace, c.ID) {
		t.Fatal("not at once")
	}
	if !slices.Contains(eventTypes(h.grace, from), "child.updated") {
		t.Fatal("the child's devices weren't told")
	}
	if _, err := h.grace.call("POST", "/v1/conversations", map[string]any{"type": "direct", "members": []string{"aunt@d.example"}}, nil); err == nil {
		t.Fatal("still reachable")
	}

	// The child reads who, whom and when, whatever is changed afterwards.
	told := func(by, addr string) {
		t.Helper()
		var mine store.Child
		h.grace.must("GET", "/v1/me/child", nil, &mine)
		r := mine.TrustRemoved
		if r == nil || r.By == nil || r.By.Addr != by || r.Addr != addr || time.Since(r.At) > time.Minute {
			t.Fatalf("the child is told %+v", r)
		}
	}
	told("heidi", "aunt@d.example")
	h.heidi.must("DELETE", "/v1/children/grace/trusted", aunts, nil) // again: nothing new
	if _, err := h.a.st.Pool.Exec(context.Background(), `INSERT INTO child_log (child_id, by_user, what) SELECT $1, $2, 'stay_up' FROM generate_series(1, 300)`, h.grace.user.ID, h.heidi.user.ID); err != nil {
		t.Fatal(err)
	}
	h.heidi.patchKid(h.grace, map[string]any{"group_people": true})
	told("heidi", "aunt@d.example")
	ask := func(addr string) *apiErr {
		_, err := h.grace.call("POST", "/v1/me/child/trusted", map[string]any{"addr": addr}, nil)
		return err
	}
	if err := ask("aunt@d.example"); err == nil {
		t.Fatal("asked for someone blocked")
	}
	h.heidi.must("DELETE", "/v1/children/grace", nil, nil)
	h.root.kid(h.grace, "approved", h.heidi)
	told("heidi", "aunt@d.example")

	// They can ask for someone else: a question of its own, also about
	// someone at home, who stays reachable while it waits.
	if err := ask("frank"); err != nil {
		t.Fatal(err)
	}
	ask("frank")
	if err := ask("coach@d.example"); err != nil {
		t.Fatal(err)
	}
	open := func() (n int) { // besides the aunt, who is new again since the account was marked anew
		for _, a := range h.heidi.approvals() {
			if a.Kind == "trusted" {
				n++
			}
		}
		return n
	}
	if n := open(); n != 2 {
		t.Fatalf("%d asked for", n)
	}
	if _, err := h.grace.call("POST", "/v1/approvals", map[string]any{"child": "grace", "kind": "trusted", "addr": "frank", "decision": "approve"}, nil); err == nil {
		t.Fatal("the child answered")
	}
	h.heidi.decide(map[string]any{"child": "grace", "kind": "trusted", "addr": "coach@d.example", "decision": "later"})
	ask("coach@d.example") // not again today
	h.heidi.decide(map[string]any{"child": "grace", "kind": "trusted", "addr": "frank", "decision": "approve"})
	if n := open(); n != 0 {
		t.Fatalf("%d left", n)
	}
	h.heidi.decide(map[string]any{"child": "grace", "kind": "trusted", "addr": "coach@d.example", "decision": "approve"}) // too late
	var mine store.Child
	h.grace.must("GET", "/v1/me/child", nil, &mine)
	if mine.TrustRemoved != nil || len(mine.TrustAsks) != 1 || mine.TrustAsks[0].State != "later" {
		t.Fatalf("after the answers: %+v %+v", mine.TrustRemoved, mine.TrustAsks)
	}
	trusted := 0
	for _, p := range mine.People {
		if p.Trusted {
			trusted++
		}
	}
	if trusted != 1 {
		t.Fatalf("%d trusted adults", trusted)
	}
	// An admin can too, by any way of writing the address; someone at home
	// stays in the household.
	h.root.must("DELETE", "/v1/children/grace/trusted", map[string]any{"addr": "frank@a.example"}, nil)
	told("root", "frank")
	if _, err := directTo(h.grace, "frank"); err != nil {
		t.Fatalf("someone at home was cut off: %v", err)
	}
	h.a.sound()
}

// KD9: marking an account that already has chats: what isn't approved goes
// out of sight and is asked about; nothing is lost.
func TestKD9ExistingChats(t *testing.T) {
	a, _, d, root := reachTrio(t)
	heidi, grace, dave := a.user("heidi"), a.user("grace"), d.user("dave")
	c, err := directTo(grace, "dave@d.example")
	if err != nil {
		t.Fatal(err)
	}
	grace.say(c.ID, "an old friend")
	other := grace.group("Mine", heidi)
	grace.must("PATCH", "/v1/conversations/"+other.ID, map[string]any{"federation": "on", "federation_peers": "any"}, nil)
	grace.must("POST", "/v1/conversations/"+other.ID+"/members", map[string]any{"addr": "dave@d.example"}, nil)
	_ = dave
	root.kid(grace, "approved", heidi)
	a.sound()
	if listed(grace, c.ID) || len(heidi.approvals()) == 0 {
		t.Fatalf("listed %v, approvals %+v", listed(grace, c.ID), heidi.approvals())
	}
	heidi.decide(map[string]any{"child": "grace", "conv": c.ID, "decision": "approve"})
	if !listed(grace, c.ID) || len(historyTexts(grace, c.ID)) != 1 {
		t.Fatal("the old chat didn't come back whole")
	}
	grace.say(c.ID, "still here")
	if !listed(grace, other.ID) || len(heidi.approvals()) != 0 {
		t.Fatalf("the group: listed %v, approvals %+v", listed(grace, other.ID), heidi.approvals())
	}
	a.sound()
	// A restart changes nothing.
	if err := a.st.Init(context.Background(), a.cfg.PublicURL); err != nil {
		t.Fatal(err)
	}
	if !listed(grace, c.ID) {
		t.Fatal("a restart closed the chat")
	}
}

// KD10: a shared phone line: a child calls, and is given, only approved numbers.
func TestKD10PhoneLine(t *testing.T) {
	l := newLineEnv(t)
	l.alice.kid(l.bob, "approved", l.alice) // alice is the admin, the line's owner and the guardian
	l.alice.quietNow(l.bob, false)
	l.allow(l.bob, 0)
	_, err := l.bob.call("POST", "/v1/conversations", map[string]string{"target": friend}, nil)
	errCode(t, err, "approval.needed")
	// Nor can someone pass them a call with that number.
	k := l.answered()
	if _, err := l.alice.call("POST", "/v1/calls/"+k.ID+"/transfer", map[string]string{"to": "bob", "mode": "now"}, nil); err == nil {
		t.Fatal("a stranger's call was passed to the child")
	}
	l.sound()
	l.alice.decide(map[string]any{"child": "bob", "addr": friend, "decision": "approve"})
	l.open(l.bob)
	l.sound()
}

// call tries to start a call.
func (c *client) tryCall(conv string) (store.Call, *apiErr) {
	var r callResp
	_, err := c.call("POST", "/v1/conversations/"+conv+"/call", map[string]string{"kind": "audio"}, &r)
	return r.Call, err
}

func (c *client) hangUp(id string) {
	c.e.t.Helper()
	c.must("POST", "/v1/calls/"+id+"/end", nil, nil)
}

// KD11: who a child may have calls with: everyone, people at home and those
// marked "always", or nobody. Guardians and the trusted adult always.
func TestKD11Calls(t *testing.T) {
	e, _, pushed := callEnv(t)
	root, heidi, frank, grace, judy := e.user("root"), e.user("heidi"), e.user("frank"), e.user("grace"), e.user("judy")
	root.kid(grace, "approved", heidi)
	if c := heidi.patchKid(grace, map[string]any{"quiet": nil}); c.Rules.Calls != "everyone" {
		t.Fatalf("calls start as %q", c.Rules.Calls)
	}
	_, err := heidi.call("PATCH", "/v1/children/grace", map[string]any{"calls": "sometimes"}, nil)
	errCode(t, err, "bad_request")
	if err := heidi.person(grace, map[string]any{"addr": "judy", "state": "approved", "trusted": true}); err != nil {
		t.Fatal(err)
	}
	subscribe(t, grace, frank)
	withA, withM, withP := grace.direct(frank), grace.direct(heidi), grace.direct(judy)
	g := frank.group("Family", grace, heidi)
	rings := func() int {
		pushed.mu.Lock()
		defer pushed.mu.Unlock()
		return len(endpointsOf(pushed.calls, "call"))
	}

	for _, stage := range []string{"everyone", "close"} { // Frank lives here
		heidi.patchKid(grace, map[string]any{"calls": stage})
		for _, x := range []struct {
			by   *client
			conv string
		}{{grace, withA.ID}, {frank, withA.ID}, {grace, g.ID}, {frank, g.ID}} {
			k, err := x.by.tryCall(x.conv)
			if err != nil {
				t.Fatalf("%s, %s calling: %+v", stage, x.by.user.Addr, err)
			}
			x.by.hangUp(k.ID)
		}
	}

	c := heidi.patchKid(grace, map[string]any{"calls": "off"})
	if c.Rules.Calls != "off" || c.Log[0].What != "rules" || !strings.Contains(string(c.Log[0].Data), `"calls":"off"`) {
		t.Fatalf("rules %+v, log %s", c.Rules, c.Log[0].Data)
	}
	_, err = grace.tryCall(withA.ID)
	errCode(t, err, "calls.not_allowed")
	_, err = grace.tryCall(g.ID)
	errCode(t, err, "calls.not_allowed")
	_, err = frank.tryCall(withA.ID)
	errCode(t, err, "calls.not_allowed")
	if !strings.Contains(err.Msg, "Grace") && !strings.Contains(err.Msg, "grace") {
		t.Fatalf("someone at home reads %q", err.Msg)
	}
	grace.say(withA.ID, "I can still write") // messages are another matter
	frank.say(withA.ID, "so can I")

	// In a group the others ring.
	time.Sleep(200 * time.Millisecond)
	before, seq := rings(), grace.seq()
	k, err := frank.tryCall(g.ID)
	if err != nil {
		t.Fatal(err)
	}
	time.Sleep(300 * time.Millisecond)
	if n := rings(); n != before {
		t.Fatalf("%d pushes rang the child", n-before)
	}
	if ts := eventTypes(grace, seq); slices.Contains(ts, "call.started") {
		t.Fatalf("the call reached the child: %v", ts)
	}
	_, err = grace.call("POST", "/v1/calls/"+k.ID+"/join", nil, nil)
	errCode(t, err, "calls.not_allowed")
	_, err = grace.tryCall(g.ID) // starting is joining when there is one
	errCode(t, err, "calls.not_allowed")
	frank.hangUp(k.ID)

	// Guardians and the trusted adult, both ways, alone or in a group.
	for _, x := range []struct {
		by, to *client
		conv   string
	}{{heidi, grace, withM.ID}, {grace, heidi, withM.ID}, {judy, grace, withP.ID}, {grace, judy, withP.ID}, {heidi, grace, g.ID}} {
		seq := x.to.seq()
		k, err := x.by.tryCall(x.conv)
		if err != nil {
			t.Fatalf("%s calling %s: %+v", x.by.user.Addr, x.to.user.Addr, err)
		}
		if !slices.Contains(eventTypes(x.to, seq), "call.started") {
			t.Fatalf("%s calling %s: no ring", x.by.user.Addr, x.to.user.Addr)
		}
		x.to.joinCall(k.ID)
		x.by.hangUp(k.ID)
	}
	if got := root.kid(grace, "family", heidi); got.Rules.Calls != "close" {
		t.Fatalf("family only: calls %q", got.Rules.Calls)
	}
}

// KD11 across servers: a chat hosted here and one hosted there.
func TestKD11CallsAcrossServers(t *testing.T) {
	a, _, _, bob := callPair(t)
	root := a.login("root", "root-2")
	heidi, grace := a.user("heidi"), a.user("grace")
	root.kid(grace, "approved", heidi)
	person := func(always bool) {
		t.Helper()
		if err := heidi.person(grace, map[string]any{"addr": "bob@b.example", "state": "approved", "always": always}); err != nil {
			t.Fatal(err)
		}
	}
	person(false)
	heidi.quietNow(grace, false)
	hosted, err := directTo(grace, "bob@b.example")
	if err != nil {
		t.Fatal(err)
	}
	far := bob.group("Band")
	bob.must("PATCH", "/v1/conversations/"+far.ID, map[string]any{"federation": "on"}, nil)
	bob.must("POST", "/v1/conversations/"+far.ID+"/members", map[string]any{"addr": "grace@a.example"}, nil)
	eventually(t, "the band", func() bool { return listed(grace, far.ID) })
	callsOffered(t, hosted.ID, grace, bob)
	callsOffered(t, far.ID, grace, bob)

	for _, rule := range []string{"close", "off"} {
		heidi.patchKid(grace, map[string]any{"calls": rule})
		for _, conv := range []string{hosted.ID, far.ID} {
			_, err := grace.tryCall(conv)
			errCode(t, err, "calls.not_allowed")
			grace.say(conv, "writing is fine, "+rule)
		}
		_, e := bob.tryCall(hosted.ID)
		if e == nil || !strings.Contains(e.Msg, "They can't take calls right now") {
			t.Fatalf("bob calling: %+v", e)
		}
		seq := grace.seq()
		k := bob.startCall(far.ID, "audio").Call
		time.Sleep(time.Second)
		if ts := eventTypes(grace, seq); slices.Contains(ts, "call.started") {
			t.Fatalf("a call from elsewhere rang: %v", ts)
		}
		_, err := grace.call("POST", "/v1/calls/"+k.ID+"/join", nil, nil)
		errCode(t, err, "calls.not_allowed")
		bob.hangUp(k.ID)
	}

	// Someone the child can always reach.
	heidi.patchKid(grace, map[string]any{"calls": "close"})
	person(true)
	for _, conv := range []string{hosted.ID, far.ID} {
		for _, x := range [][2]*client{{grace, bob}, {bob, grace}} {
			seq := x[1].seq()
			var k store.Call
			eventually(t, "a call", func() bool { c, err := x[0].tryCall(conv); k = c; return err == nil }) // once the last one is over there too
			eventually(t, "a ring", func() bool { return slices.Contains(eventTypes(x[1], seq), "call.started") })
			x[1].joinCall(k.ID)
			x[0].hangUp(k.ID)
		}
	}
}

// KD11 on a phone line: calls out, passed on and coming in.
func TestKD11PhoneLine(t *testing.T) {
	l := newLineEnv(t)
	dan := l.user("dan")
	l.alice.kid(l.bob, "approved", l.charlie)
	l.charlie.quietNow(l.bob, false)
	l.allow(l.bob, 0)
	if err := l.charlie.person(l.bob, map[string]any{"addr": friend, "state": "approved"}); err != nil {
		t.Fatal(err)
	}
	conv := l.open(l.bob)
	l.charlie.patchKid(l.bob, map[string]any{"calls": "close"})
	_, err := l.bob.tryCall(conv.ID)
	errCode(t, err, "calls.not_allowed")
	k := l.answered()
	_, err = l.alice.call("POST", "/v1/calls/"+k.ID+"/transfer", map[string]string{"to": "bob", "mode": "now"}, nil)
	errCode(t, err, "calls.not_allowed")
	l.alice.hangUp(k.ID)
	if err := l.charlie.person(l.bob, map[string]any{"addr": friend, "state": "approved", "always": true}); err != nil {
		t.Fatal(err)
	}
	if k, err = l.bob.tryCall(conv.ID); err != nil {
		t.Fatalf("calling an always number: %+v", err)
	}
	l.bob.hangUp(k.ID)

	// A child's own line: nobody rings, and voicemail can take it.
	l.alice.must("PATCH", "/v1/admin/users/dan", map[string]any{"admin": true}, nil)
	dan.must("PATCH", "/v1/admin/users/alice", map[string]any{"admin": false}, nil)
	dan.kid(l.alice, "near_adult", l.charlie)
	if k := l.incoming(); k.State != "ringing" {
		t.Fatalf("before: %+v", k)
	} else {
		l.alice.must("POST", "/v1/calls/"+k.ID+"/decline", nil, nil)
	}
	l.charlie.patchKid(l.alice, map[string]any{"calls": "off"})
	if k := l.incoming(); k.State != "ended" || k.EndReason == nil || *k.EndReason != "missed" {
		t.Fatalf("with calls off: %+v", k)
	}
}
