// SPDX-License-Identifier: AGPL-3.0-or-later

package store

// Children's accounts (spec §6.13). A guardian decides who a child may talk
// to and when. The rule sits in the one place that every way in already
// passes: reach (§6.10). party() loads a child's policy, partyOf.judge
// applies it, and the checks and holds of reach.go do the rest, so HFCP,
// other servers, XMPP, bridges, bots and calls can't differ.

import (
	"context"
	"errors"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"homewren/internal/herr"
)

// Stages, from the closest to nearly an adult's account.
const (
	StageFamily    = "family"     // people on this server, and whom the guardians add
	StageApproved  = "approved"   // others may ask; the guardians decide
	StageGroups    = "groups"     // also people in groups the guardians approved
	StageNearAdult = "near_adult" // the child decides, in their own Requests
)

// What happens when someone new wants to talk to a child (new_people).
const (
	NewNobody    = "nobody"    // refused; the child and the household can still ask the guardians
	NewGuardians = "guardians" // held until a guardian decides
	NewChild     = "child"     // the child's own contact rules
)

// What the guardians said about a person (child_people.state) or group.
const (
	PersonAsked    = "asked"
	PersonApproved = "approved"
	PersonLater    = "later" // not now
	PersonBlocked  = "blocked"
)

// Holds that wait for the guardians (members.guarded).
const (
	guardedFirst  = "first"
	guardedPaused = "paused"
)

const (
	// CodeApproval: a child's guardians must say yes first; they were asked.
	CodeApproval = "approval.needed"
	// CodeQuiet: a child's quiet hours.
	CodeQuiet = "quiet.hours"
	// CodeCalls: the guardians don't allow the child this call.
	CodeCalls = "calls.not_allowed"
	// CodeFiles: nor this attachment.
	CodeFiles = "files.not_allowed"

	maxAsks     = 50             // open questions about one child
	maxTrusted  = 2              // trusted adults per child
	askAgain    = 24 * time.Hour // after "not now"
	maxGuardian = 6
)

// ChildRules are a child's settings, beside quiet hours.
type ChildRules struct {
	NewPeople   string `json:"new_people"`
	GroupPeople bool   `json:"group_people"`
	Paired      bool   `json:"paired"`
	Links       bool   `json:"links"`
	Calls       string `json:"calls"` // everyone | close | off
	Files       string `json:"files"` // the same, for attachments both ways
}

// Who a child may have calls with, and exchange attachments with
// (ChildRules.Calls, Files). Guardians and the
// trusted adult always.
const (
	CallsEveryone = "everyone" // whoever they may write to
	CallsClose    = "close"    // people at home, and those marked "always"
	CallsOff      = "off"
)

// Quiet are quiet hours: "HH:MM" in the household's time zone.
type Quiet struct {
	From    string   `json:"from"`
	To      string   `json:"to"`
	Weekend *QuietAt `json:"weekend,omitempty"` // Friday and Saturday nights
}

// QuietAt is one night's quiet hours.
type QuietAt struct {
	From string `json:"from"`
	To   string `json:"to"`
}

// stageDefaults is what each stage starts with. A guardian can change any of it.
func stageDefaults(stage string) (ChildRules, *Quiet, bool) {
	switch stage {
	case StageFamily:
		return ChildRules{NewPeople: NewNobody, Calls: CallsClose, Files: CallsClose}, &Quiet{From: "20:00", To: "07:00"}, true
	case StageApproved:
		return ChildRules{NewPeople: NewGuardians, Calls: CallsEveryone, Files: CallsEveryone}, &Quiet{From: "21:00", To: "07:00"}, true
	case StageGroups:
		return ChildRules{NewPeople: NewGuardians, GroupPeople: true, Calls: CallsEveryone, Files: CallsEveryone}, &Quiet{From: "22:00", To: "07:00"}, true
	case StageNearAdult:
		return ChildRules{NewPeople: NewChild, GroupPeople: true, Paired: true, Links: true, Calls: CallsEveryone, Files: CallsEveryone}, nil, true
	}
	return ChildRules{}, nil, false
}

// --- the policy ---

type childPerson struct {
	state           string
	always, trusted bool
}

// childPolicy is everything the checks need to know about one child.
type childPolicy struct {
	ChildRules
	stage     string
	quiet     quietHours
	guardians map[string]string // active guardians: id -> name
	people    map[string]childPerson
	groups    map[string]string // conversation id -> what the guardians said
	inGroups  map[string]bool   // current members of approved groups
}

// childKey is how a person is written in child_people: their address
// without its scheme. The same address on HFCP and XMPP is one entry: a
// child can't tell which one answers, and neither can their guardians.
func childKey(localpart string) string { return StripScheme(localpart) }

// kidSet is the ids of the children's accounts, so nobody else's messages
// cost a query.
type kidSet map[string]bool

func (s *Store) loadKids(ctx context.Context, q querier) error {
	rows, err := q.Query(ctx, `SELECT user_id FROM children`)
	if err != nil {
		return err
	}
	list, err := pgx.CollectRows(rows, pgx.RowTo[string])
	if err != nil {
		return err
	}
	k := kidSet{}
	for _, id := range list {
		k[id] = true
	}
	s.kids.Store(&k)
	return nil
}

func (s *Store) isChild(userID string) bool {
	k := s.kids.Load()
	return k != nil && (*k)[userID]
}

// HasChildren reports whether any account here is a child's.
func (s *Store) HasChildren() bool {
	k := s.kids.Load()
	return k != nil && len(*k) > 0
}

// childPolicyOf loads a child's policy, nil for anyone else. In a
// transaction it holds the row (FOR SHARE), so a guardian's change and
// someone joining never overlap: the change waits, then settles what the
// other one did (settleChild).
func (s *Store) childPolicyOf(ctx context.Context, q querier, userID string) (*childPolicy, error) {
	if !s.isChild(userID) {
		return nil, nil
	}
	p := &childPolicy{guardians: map[string]string{}, people: map[string]childPerson{}, groups: map[string]string{}, inGroups: map[string]bool{}}
	lock := ""
	if _, ok := q.(pgx.Tx); ok {
		lock = " FOR SHARE"
	}
	err := q.QueryRow(ctx, `SELECT stage, new_people, group_people, paired, links, calls, files, quiet_from, quiet_to, weekend_from, weekend_to, quiet_off_until
		FROM children WHERE user_id=$1`+lock, userID).Scan(&p.stage, &p.NewPeople, &p.GroupPeople, &p.Paired, &p.Links, &p.Calls, &p.Files,
		&p.quiet.from, &p.quiet.to, &p.quiet.wfrom, &p.quiet.wto, &p.quiet.offUntil)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	rows, err := q.Query(ctx, `SELECT u.id, coalesce(nullif(u.display_name, ''), u.localpart) FROM guardians g JOIN users u ON u.id = g.guardian_id
		WHERE g.child_id=$1 AND u.disabled_at IS NULL`, userID)
	if err != nil {
		return nil, err
	}
	var id, name string
	if _, err = pgx.ForEachRow(rows, []any{&id, &name}, func() error { p.guardians[id] = name; return nil }); err != nil {
		return nil, err
	}
	if rows, err = q.Query(ctx, `SELECT addr, state, always, trusted FROM child_people WHERE child_id=$1`, userID); err != nil {
		return nil, err
	}
	var x childPerson
	if _, err = pgx.ForEachRow(rows, []any{&id, &x.state, &x.always, &x.trusted}, func() error { p.people[id] = x; return nil }); err != nil {
		return nil, err
	}
	if rows, err = q.Query(ctx, `SELECT conv_id, state FROM child_groups WHERE child_id=$1`, userID); err != nil {
		return nil, err
	}
	if _, err = pgx.ForEachRow(rows, []any{&id, &name}, func() error { p.groups[id] = name; return nil }); err != nil {
		return nil, err
	}
	if p.GroupPeople {
		if rows, err = q.Query(ctx, `SELECT DISTINCT m.user_id FROM child_groups g JOIN members m ON m.conv_id = g.conv_id AND m.left_seq IS NULL
			WHERE g.child_id=$1 AND g.state='approved'`, userID); err != nil {
			return nil, err
		}
		if _, err = pgx.ForEachRow(rows, []any{&id}, func() error { p.inGroups[id] = true; return nil }); err != nil {
			return nil, err
		}
	}
	return p, nil
}

// names is the guardians in a sentence: "Alice or Bob".
func (p *childPolicy) names() string {
	var l []string
	for _, n := range p.guardians {
		l = append(l, n)
	}
	sort.Strings(l)
	switch len(l) {
	case 0:
		return "An admin"
	case 1:
		return l[0]
	}
	return strings.Join(l[:len(l)-1], ", ") + " or " + l[len(l)-1]
}

// verdict is what the policy says about one party.
type verdict int

const (
	judgeOK     verdict = iota // approved, or household
	judgeSelf                  // for the child to decide
	judgeAsk                   // the guardians must say yes first
	judgeRefuse                // they said no, or not now
)

// judge says whether me may share conversation convID ("" none yet) with o.
// For anyone but a child it is their reach.
func (me partyOf) judge(o partyOf, convID string) verdict {
	c := me.child
	if c == nil {
		if covers(me.reach, o) {
			return judgeSelf
		}
		return judgeRefuse
	}
	if o.local() && o.kind == "person" {
		return judgeOK // the household
	}
	p := c.people[childKey(o.key)]
	switch {
	case p.trusted || p.state == PersonApproved:
		return judgeOK
	case p.state == PersonBlocked || p.state == PersonLater:
		return judgeRefuse
	case o.bridgeUser: // sits in its portals; the people in them are judged
		return judgeOK
	case o.kind == "bot":
		// A bot speaks for whoever runs it. One that talks to other hosts,
		// or that a child runs, is someone new.
		if o.botHousehold || c.guardians[o.botOwner] != "" {
			return judgeOK
		}
	case convID != "" && c.groups[convID] == PersonApproved && (c.GroupPeople || o.kind == "bridged"):
		return judgeOK // a room on another network is approved as a whole
	case c.GroupPeople && c.inGroups[o.id]:
		return judgeOK
	case c.Paired && o.network == NetworkHFCP && o.trust == TrustPaired && o.peerPaired:
		return judgeOK
	}
	if c.NewPeople == NewChild {
		return judgeSelf
	}
	return judgeAsk
}

// admits is judge as yes or no: they may be in a conversation together.
func (me partyOf) admits(o partyOf, convID string) bool { return me.judge(o, convID) <= judgeSelf }

// firstContact is what happens when someone the policy says v about starts
// a conversation with the child, or brings them into conversation convID.
func (c *childPolicy) firstContact(v verdict, convID string) Decision {
	switch v {
	case judgeOK:
		return Allow
	case judgeSelf:
		return Request
	case judgeAsk:
		if g := c.groups[convID]; c.NewPeople == NewNobody || g == PersonLater || g == PersonBlocked {
			return Refuse
		}
		return Request
	}
	return Refuse
}

// partyAgent fills in what judge needs to know about a bot.
func (s *Store) partyAgent(p *partyOf) {
	if p.kind != "bot" {
		return
	}
	if s.BridgeOfUser(p.id) != nil {
		p.bridgeUser = true
		return
	}
	if b := s.BotOf(p.id); b != nil {
		p.botOwner = b.OwnerID
		p.botHousehold = !s.isChild(b.OwnerID) && len(b.User.Bot.Reaches) == 0
	}
}

// --- asking the guardians ---

// ask is a question for a child's guardians about one person.
type ask struct {
	child, addr, name, network, by string
}

// askErr is the refusal of a change that needs a guardian's yes. inTx
// writes its questions after the transaction it ended has rolled back.
type askErr struct {
	err  *herr.Error
	asks []ask
}

func (e *askErr) Error() string { return e.err.Error() }
func (e *askErr) Unwrap() error { return e.err }

// answerAs keeps an error's questions but gives another answer: what an
// outsider may know.
func answerAs(err error, public *herr.Error) error {
	var a *askErr
	if errors.As(err, &a) {
		return &askErr{public, a.asks}
	}
	return public
}

// notAdmitted is the refusal for a party outside someone's reach or, for a
// child, not approved. actor is who tries (their id), outside whether they
// are on another server, which learns no names.
func (s *Store) notAdmitted(ctx context.Context, q querier, me, o partyOf, actor string, outside bool) error {
	if me.child == nil {
		return nil
	}
	asked := me.judge(o, "") == judgeAsk
	p := me.child.people[childKey(o.key)]
	who := displayOf(ctx, q, o.id)
	var e *herr.Error
	switch {
	case outside:
		e = ErrReach("someone can't be added to this conversation")
	case p.state == PersonBlocked && actor == me.id:
		e = ErrReach("Your guardians blocked " + who + ".")
	case p.state == PersonBlocked:
		e = ErrReach(displayOf(ctx, q, me.id) + "'s guardians blocked " + who + ".")
	case actor == me.id:
		e = me.child.needed(who)
	default:
		child := displayOf(ctx, q, me.id)
		e = &herr.Error{Code: CodeApproval, HTTP: 403, Message: child + "'s guardians have to approve " + who + " first (" + me.child.names() + "). They see it under Children."}
	}
	if !asked && p.state != PersonLater || outside && me.child.NewPeople == NewNobody {
		return e
	}
	return &askErr{e, []ask{{me.id, childKey(o.key), who, networkOr(o.net()), actor}}}
}

func networkOr(n string) string {
	if n == "" {
		return NetworkHFCP
	}
	return n
}

// needed is what a child reads when they ask for someone.
func (p *childPolicy) needed(who string) *herr.Error {
	return &herr.Error{Code: CodeApproval, HTTP: 403, Message: p.names() + " has to say yes to " + who + " first. They've been asked."}
}

// ChildMayContact is asked before this server contacts another one, or a
// bridge, for a person: for a child, only about people already approved.
// addr is an address as typed; it asks the guardians when it says no.
func (s *Store) ChildMayContact(ctx context.Context, userID, addr string) error {
	o, ok := s.partyAt(ctx, addr)
	if !ok || !s.isChild(userID) {
		return nil
	}
	me, err := s.party(ctx, s.Pool, userID)
	if err != nil || me.child == nil || me.admits(o, "") {
		return err
	}
	return s.askNow(ctx, s.notAdmitted(ctx, s.Pool, me, o, userID, false), o.key)
}

// ChildAdmits is ChildMayContact without asking anyone.
func (s *Store) ChildAdmits(ctx context.Context, userID, addr string) (ok bool, why string, err error) {
	if !s.isChild(userID) {
		return true, "", nil
	}
	o, isRemote := s.partyAt(ctx, addr)
	if !isRemote {
		return true, "", nil
	}
	me, err := s.party(ctx, s.Pool, userID)
	if err != nil || me.child == nil || me.admits(o, "") {
		return err == nil, "", err
	}
	switch me.child.people[childKey(o.key)].state {
	case PersonBlocked:
		return false, me.child.names() + " blocked this person.", nil
	case PersonAsked:
		return false, "Waiting for " + me.child.names() + " to say yes.", nil
	}
	return false, me.child.names() + " has to say yes first.", nil
}

// partyAt is the party an address names, whether or not it has a row here.
// ok is false for an address of this server.
func (s *Store) partyAt(ctx context.Context, addr string) (partyOf, bool) {
	addr = strings.ToLower(strings.TrimSpace(addr))
	if lp, ok := s.localpartOf(addr); ok && !strings.Contains(lp, "/") {
		return partyOf{}, false
	} else if ok {
		p := partyOf{key: lp, kind: "bridged", bridgeNet: NetOf(lp), exists: true}
		if id := s.userIDOf(ctx, lp); id != "" {
			p.id = id
		}
		return p, true
	}
	r, ok := s.ParseRemote(addr)
	if !ok {
		return partyOf{}, false
	}
	p := partyOf{key: r.Key, kind: "person", domain: r.Domain, network: r.Network, trust: TrustOpen, exists: true}
	if id, err := remoteID(ctx, s.Pool, r.Key); err == nil && id != "" {
		p.id = id
	}
	if peer, known, err := s.FedPeer(ctx, r.Domain); err == nil && known && r.Network == NetworkHFCP && peer.Trust == TrustPaired && peer.Status == "paired" {
		p.trust, p.peerPaired = TrustPaired, true
	}
	return p, true
}

// askNow writes an error's questions outside any transaction. name stands
// in for someone this server doesn't know yet.
func (s *Store) askNow(ctx context.Context, err error, name string) error {
	var a *askErr
	if errors.As(err, &a) && len(a.asks) > 0 {
		for i := range a.asks {
			if a.asks[i].name == "Someone" {
				a.asks[i].name = ""
				a.err.Message = strings.ReplaceAll(a.err.Message, "Someone", StripScheme(name))
			}
		}
		if e := s.recordAsks(context.WithoutCancel(ctx), a.asks); e != nil {
			return e
		}
	}
	return err
}

// recordAsks writes questions for the guardians and tells their devices.
// One already open stays as it is, and after "not now" the same question
// can come back a day later.
func (s *Store) recordAsks(ctx context.Context, asks []ask) error {
	return s.inTx(ctx, func(tx pgx.Tx) error {
		var asked []string
		for _, a := range asks {
			var by *string
			if a.by != "" {
				by = &a.by
			}
			tag, err := tx.Exec(ctx, `INSERT INTO child_people (child_id, addr, state, name, network, asked_by, asked_at)
				SELECT $1, $2, 'asked', $3, $4, $5, now() WHERE (SELECT count(*) FROM child_people WHERE child_id=$1 AND state='asked') < $6
				ON CONFLICT (child_id, addr) DO UPDATE SET state='asked', asked_by=EXCLUDED.asked_by, asked_at=now(), decided_by=NULL, decided_at=NULL
				WHERE child_people.state='later' AND child_people.decided_at < now() - $7::interval`,
				a.child, a.addr, a.name, a.network, by, maxAsks, askAgain)
			if err != nil {
				return err
			}
			if tag.RowsAffected() > 0 && !slices.Contains(asked, a.child) {
				asked = append(asked, a.child)
			}
		}
		for _, id := range asked { // last: event_seq is the last lock
			if err := s.approvalNew(ctx, tx, id); err != nil {
				return err
			}
		}
		return nil
	})
}

// approvalNew writes approval.new to the child's guardians, and
// child.updated to the child, whose page counts what is waiting. Their
// devices hear of it once the transaction commits (inTx).
func (s *Store) approvalNew(ctx context.Context, tx pgx.Tx, childID string) error {
	ids, addr, err := s.guardianIDs(ctx, tx, childID)
	if err != nil {
		return err
	}
	for _, id := range ids {
		if _, err := appendEvent(ctx, tx, nil, &id, "approval.new", map[string]string{"child": addr}); err != nil {
			return err
		}
	}
	old, _ := s.toTell.Load(tx)
	before, _ := old.([]string)
	s.toTell.Store(tx, append(slices.Clone(before), ids...))
	_, err = appendEvent(ctx, tx, nil, &childID, "child.updated", map[string]string{"child": addr})
	return err
}

// guardianIDs are the child's active guardians; with none left, the
// server's admins, so a question never goes to nobody.
func (s *Store) guardianIDs(ctx context.Context, q querier, childID string) ([]string, string, error) {
	var addr string
	if err := q.QueryRow(ctx, `SELECT localpart FROM users WHERE id=$1`, childID).Scan(&addr); err != nil {
		return nil, "", err
	}
	for _, sql := range []string{
		`SELECT g.guardian_id FROM guardians g JOIN users u ON u.id = g.guardian_id AND u.disabled_at IS NULL WHERE g.child_id=$1 ORDER BY 1`,
		`SELECT id FROM users WHERE admin AND disabled_at IS NULL AND domain IS NULL AND kind='person' AND id <> $1 ORDER BY 1`,
	} {
		rows, err := q.Query(ctx, sql, childID)
		if err != nil {
			return nil, "", err
		}
		ids, err := pgx.CollectRows(rows, pgx.RowTo[string])
		if err != nil || len(ids) > 0 {
			return ids, addr, err
		}
	}
	return nil, addr, nil
}

// SetApprovalAsked sets the function told whose devices should hear that a
// child's approval is waiting.
func (s *Store) SetApprovalAsked(fn func(guardians []string)) { s.approvalAsked.Store(&fn) }

// tellGuardians runs after a transaction: committed, or given up.
func (s *Store) tellGuardians(tx pgx.Tx, committed bool) {
	v, ok := s.toTell.LoadAndDelete(tx)
	if !ok || !committed {
		return
	}
	ids := v.([]string)
	slices.Sort(ids)
	if fn := s.approvalAsked.Load(); fn != nil {
		(*fn)(slices.Compact(ids))
	}
}

// guardedHold says whether a new hold of kind request on this member is for
// their guardians to answer.
func (s *Store) guardedHold(ctx context.Context, q querier, userID string) (bool, error) {
	c, err := s.childPolicyOf(ctx, q, userID)
	return c != nil && c.NewPeople != NewChild, err
}

// holdChildPortal holds a new portal of a child's bridge for the guardians
// when someone in it isn't approved. done: the child's policy decided, and
// their contact rules don't apply.
func (s *Store) holdChildPortal(ctx context.Context, tx pgx.Tx, convID, ownerID string, others []string) (done bool, err error) {
	me, err := s.party(ctx, tx, ownerID)
	if err != nil || me.child == nil || me.child.NewPeople == NewChild {
		return false, err
	}
	who := ""
	for _, id := range others {
		o, err := s.party(ctx, tx, id)
		if err != nil {
			return true, err
		}
		switch me.child.firstContact(me.judge(o, convID), convID) {
		case Refuse:
			return true, ErrReach(displayOf(ctx, tx, ownerID) + " doesn't accept new chats from this person")
		case Request:
			who = id
		}
	}
	if who == "" {
		return true, nil
	}
	return true, s.setHold(ctx, tx, convID, ownerID, HoldRequest, who)
}

// mayLink refuses a bot or a bridge to a child whose guardians haven't
// allowed them: both are ways to talk to people elsewhere.
func (s *Store) mayLink(ctx context.Context, userID string) error {
	if s.LimitsOf(userID).Links != "" {
		return errLimited("This account can't have bots or bridges.")
	}
	c, err := s.childPolicyOf(ctx, s.Pool, userID)
	if err != nil || c == nil || c.Links {
		return err
	}
	return herr.Forbiddenf("This is a child's account: a guardian has to allow bots and other networks first.")
}

// --- settling: conversations follow the policy ---

// settleChild brings a child's conversations in line with their policy
// after it, or anything it depends on, changed: conversations with someone
// not approved are hidden from the child until a guardian decides, and
// those that are all right again come back. It returns the conversations
// that changed.
func (s *Store) settleChild(ctx context.Context, childID string) ([]string, error) {
	var changed []string
	err := s.inTx(ctx, func(tx pgx.Tx) error {
		changed = nil
		type row struct {
			conv, typ, fed, hold, guarded string
			hosted                        bool
		}
		// Lock order: every conversation, then the policy, then event_seq.
		rows, err := tx.Query(ctx, `SELECT c.id, c.type, c.federation, coalesce(mb.hold, ''), coalesce(mb.guarded, ''), c.host IS NULL
			FROM members mb JOIN conversations c ON c.id = mb.conv_id WHERE mb.user_id=$1 AND mb.left_seq IS NULL
			ORDER BY c.id FOR NO KEY UPDATE OF c`, childID)
		if err != nil {
			return err
		}
		list, err := pgx.CollectRows(rows, func(r pgx.CollectableRow) (row, error) {
			var x row
			err := r.Scan(&x.conv, &x.typ, &x.fed, &x.hold, &x.guarded, &x.hosted)
			return x, err
		})
		if err != nil {
			return err
		}
		me, err := s.party(ctx, tx, childID)
		if err != nil {
			return err
		}
		for _, x := range list {
			if x.hold != "" && x.guarded == "" && x.hold != HoldRequest {
				continue // the person's own answer
			}
			rows, err := tx.Query(ctx, `SELECT o.user_id FROM members o JOIN users u ON u.id = o.user_id
				WHERE o.conv_id=$1 AND o.left_seq IS NULL AND o.user_id <> $2 AND (u.domain IS NOT NULL OR u.kind <> 'person') ORDER BY o.joined_seq DESC, o.user_id`, x.conv, childID)
			if err != nil {
				return err
			}
			others, err := pgx.CollectRows(rows, pgx.RowTo[string])
			if err != nil {
				return err
			}
			if len(others) == 0 && x.guarded == "" {
				continue
			}
			worst, who, bad := judgeOK, "", []partyOf{}
			for _, id := range others {
				o, err := s.party(ctx, tx, id)
				if err != nil {
					return err
				}
				v := me.judge(o, x.conv)
				if v == judgeRefuse {
					bad = append(bad, o)
				}
				if v > worst {
					worst, who = v, id
				}
			}
			if me.child != nil {
				if g := me.child.groups[x.conv]; worst > judgeOK && (g == PersonLater || g == PersonBlocked) {
					worst = judgeRefuse
				}
			}
			did, asked, err := s.settleOne(ctx, tx, me, x.conv, x.typ, x.fed, x.hold, x.guarded, x.hosted, worst, who, bad)
			if err != nil {
				return err
			}
			if did {
				changed = append(changed, x.conv)
			}
			if asked {
				if err := s.approvalNew(ctx, tx, childID); err != nil {
					return err
				}
			}
		}
		return nil
	})
	return changed, err
}

// settleOne is settleChild for one conversation. asked: a new question for
// the guardians.
func (s *Store) settleOne(ctx context.Context, tx pgx.Tx, me partyOf, conv, typ, fed, hold, guarded string, hosted bool, worst verdict, who string, bad []partyOf) (did, asked bool, err error) {
	set := func(h, g string) error {
		_, err := tx.Exec(ctx, `UPDATE members SET hold=nullif($3, ''), guarded=nullif($4, ''),
			held_at = CASE WHEN $3 = '' THEN NULL WHEN hold IS NULL THEN now() ELSE held_at END,
			held_by = CASE WHEN hold IS NULL AND $5 <> '' THEN $5 ELSE held_by END
			WHERE conv_id=$1 AND user_id=$2 AND left_seq IS NULL`, conv, me.id, h, g, who)
		return err
	}
	event := func(typ string, data any) error {
		_, err := appendEvent(ctx, tx, nil, &me.id, typ, data)
		return err
	}
	switch {
	case hold == "" && worst <= judgeSelf:
		return false, false, nil
	case hold == "":
		if worst == judgeRefuse && hosted && typ == "group" && len(bad) > 0 {
			// Their own group: whoever was blocked goes, not the child.
			var only bool
			if err := tx.QueryRow(ctx, `SELECT coalesce(bool_or(mb.role='owner' AND mb.user_id=$2), false) AND NOT coalesce(bool_or(mb.role='owner' AND mb.user_id<>$2
				AND u.domain IS NULL AND u.kind='person' AND mb.hold IS NULL), false)
				FROM members mb JOIN users u ON u.id = mb.user_id WHERE mb.conv_id=$1 AND mb.left_seq IS NULL`, conv, me.id).Scan(&only); err != nil {
				return false, false, err
			}
			if only {
				before, err := s.tierOf(ctx, tx, conv)
				if err != nil {
					return false, false, err
				}
				for _, o := range bad {
					seq, err := appendEvent(ctx, tx, &conv, nil, "member.removed", memberChange{Addr: s.addr(o.key, fed), By: s.addr(me.key, fed)})
					if err != nil {
						return false, false, err
					}
					if _, err := tx.Exec(ctx, `UPDATE members SET left_seq=$3 WHERE conv_id=$1 AND user_id=$2 AND left_seq IS NULL`, conv, o.id, seq); err != nil {
						return false, false, err
					}
				}
				return true, false, s.tierEvent(ctx, tx, conv, before)
			}
		}
		h := HoldRequest
		if worst == judgeRefuse {
			h = HoldRefused
		}
		if err := set(h, guardedPaused); err != nil {
			return false, false, err
		}
		addr := s.addr(me.key, fed)
		_, err := appendEvent(ctx, tx, &conv, &me.id, "member.removed", map[string]string{"addr": addr, "by": addr})
		return true, h == HoldRequest, err
	case guarded == "": // a request in the child's own list
		if worst <= judgeSelf {
			return false, false, nil
		}
		h := HoldRequest
		if worst == judgeRefuse {
			h = HoldRefused
		}
		if err := set(h, guardedFirst); err != nil {
			return false, false, err
		}
		return true, h == HoldRequest, event("request.removed", map[string]any{"conv": conv, "accepted": false})
	case worst == judgeOK || worst == judgeSelf && guarded == guardedPaused:
		if err := set("", ""); err != nil {
			return false, false, err
		}
		if err := s.revealHeld(ctx, tx, conv, me.id); err != nil {
			return false, false, err
		}
		snap, err := s.convSnapshot(ctx, tx, conv)
		if err != nil {
			return false, false, err
		}
		if _, err = appendEvent(ctx, tx, &conv, &me.id, "conv.created", snap); err != nil {
			return false, false, err
		}
		return true, false, s.portalAnswered(ctx, tx, conv, me.id, true)
	case worst == judgeSelf:
		if err := set(HoldRequest, ""); err != nil {
			return false, false, err
		}
		from, err := s.requestFrom(ctx, tx, who)
		if err != nil {
			return false, false, err
		}
		return true, false, event("request.new", map[string]any{"conv": conv, "from": from})
	case worst == judgeAsk && hold == HoldRefused:
		return true, true, set(HoldRequest, guarded)
	case worst == judgeRefuse && hold == HoldRequest:
		if me.child == nil { // no longer a child's account, and still out of its reach
			guarded = ""
		}
		if err := set(HoldRefused, guarded); err != nil {
			return false, false, err
		}
		return true, false, s.portalAnswered(ctx, tx, conv, me.id, false)
	}
	return false, false, nil
}

// SettleChildren settles every child's conversations: at start, and when a
// bot, a bridge or another server changed what they may do.
func (s *Store) SettleChildren(ctx context.Context) error {
	k := s.kids.Load()
	if k == nil {
		return nil
	}
	for id := range *k {
		if err := s.settleAndWake(ctx, id); err != nil {
			return err
		}
	}
	return nil
}

func (s *Store) settleAndWake(ctx context.Context, childID string) error {
	changed, err := s.settleChild(ctx, childID)
	s.shareChanged()
	if fn := s.convsUpdated.Load(); fn != nil && *fn != nil && len(changed) > 0 {
		(*fn)(changed)
	}
	if fn := s.childChanged.Load(); fn != nil {
		(*fn)([]string{childID})
	}
	return err
}

// SetChildChanged sets the function told whose devices to wake after a
// change to a child's account.
func (s *Store) SetChildChanged(fn func(userIDs []string)) { s.childChanged.Store(&fn) }

// unpause settles the children waiting in a conversation someone left: the
// person they waited for may be the one who went.
func (s *Store) unpause(ctx context.Context, convID string) {
	if !s.HasChildren() {
		return
	}
	rows, err := s.Pool.Query(ctx, `SELECT user_id FROM members WHERE conv_id=$1 AND left_seq IS NULL AND guarded='paused' AND hold='request'`, convID)
	if err != nil {
		return
	}
	ids, _ := pgx.CollectRows(rows, pgx.RowTo[string])
	for _, id := range ids {
		_ = s.settleAndWake(ctx, id)
	}
}

// pauseFor hides a conversation from a child because someone not approved
// joined it where this server doesn't decide who may (a group hosted
// elsewhere).
func (s *Store) pauseFor(ctx context.Context, tx pgx.Tx, me partyOf, convID, fed, newcomer string, held bool) error {
	if held {
		return nil // it waits already
	}
	if _, err := tx.Exec(ctx, `UPDATE members SET hold='request', guarded='paused', held_at=now(), held_by=$3
		WHERE conv_id=$1 AND user_id=$2 AND left_seq IS NULL`, convID, me.id, newcomer); err != nil {
		return err
	}
	addr := s.addr(me.key, fed)
	if _, err := appendEvent(ctx, tx, &convID, &me.id, "member.removed", map[string]string{"addr": addr, "by": addr}); err != nil {
		return err
	}
	return s.approvalNew(ctx, tx, me.id)
}

// approveGroupOf records that a guardian put a child in a group.
func (s *Store) approveGroupOf(ctx context.Context, tx pgx.Tx, convID, actor string, users []string) error {
	for _, u := range users {
		c, err := s.childPolicyOf(ctx, tx, u)
		if err != nil {
			return err
		}
		if c == nil || c.guardians[actor] == "" {
			continue
		}
		if _, err := tx.Exec(ctx, `INSERT INTO child_groups (child_id, conv_id, state, decided_by) VALUES ($1, $2, 'approved', $3)
			ON CONFLICT (child_id, conv_id) DO UPDATE SET state='approved', decided_by=$3, decided_at=now()`, u, convID, actor); err != nil {
			return err
		}
	}
	return nil
}
