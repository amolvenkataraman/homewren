// SPDX-License-Identifier: AGPL-3.0-or-later

package store

// Reach, contact rules and requests (spec §6.10), and network-qualified
// addresses (spec §3.2).
//
// Reach is set by an admin per account: how far its conversations may
// extend. Contact rules are set by each person per network: who outside the
// household may start a conversation with them. A stranger's first contact
// is held: the person's membership carries a hold (members.hold), which
// keeps every event, push, unread count and list entry from them until they
// accept it. Held members aren't members for any other purpose (memberRole).

import (
	"context"
	"errors"
	"sort"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"homewren/internal/herr"
	"homewren/internal/ids"
)

// Reach of an account (spec §6.10).
const (
	ReachLocal    = "local"    // people on this server
	ReachVerified = "verified" // also people on paired HFCP servers
	ReachServers  = "servers"  // also open-tier HFCP servers and XMPP
	ReachOpen     = "open"     // also bridged networks
)

// ValidReach reports whether r is a reach.
func ValidReach(r string) bool {
	return r == ReachLocal || r == ReachVerified || r == ReachServers || r == ReachOpen
}

const reachValues = "reach is local, verified, servers or open"

// ReachesXMPP reports whether a reach includes other servers outside the
// household's circle: open-tier HFCP servers and XMPP.
func ReachesXMPP(r string) bool { return r == ReachServers || r == ReachOpen }

// Holds on a local member (members.hold).
const (
	HoldRequest  = "request"  // a stranger's first contact, in Requests
	HoldDeclined = "declined" // declined: hidden for good
	HoldRefused  = "refused"  // out of reach or refused: as if not a member
)

// What happens to strangers (contact_rules.strangers).
const (
	StrangersRequests = "requests"
	StrangersRefuse   = "refuse"
	StrangersAllow    = "allow" // bridge networks only
)

// CodeReachDenied: an account would share a conversation with someone outside its reach.
const CodeReachDenied = "reach.denied"

// ErrReach is a reach.denied error.
func ErrReach(msg string) *herr.Error {
	return &herr.Error{Code: CodeReachDenied, HTTP: 403, Message: msg}
}

// Caps on held first contact (spec §6.10).
const (
	MaxHeldMessages   = 20 // messages stored per held request; later ones are dropped
	MaxPendingPerUser = 50 // pending requests per person; the oldest are declined
	MaxAllowEntries   = 500
)

// --- addresses ---

// RemoteRef is a parsed address of someone on another server or network.
type RemoteRef struct {
	Key      string // the users.localpart key and API addr: bob@example.com or xmpp:bob@example.com
	Addr     string // without the scheme: bob@example.com
	LP       string
	Domain   string
	Network  string // NetworkHFCP or NetworkXMPP
	Explicit bool   // the scheme was given (hfcp: or xmpp:): no fallback to another network
}

// ParseRemote parses an address qualified with another server's domain, with
// an optional network scheme: xmpp: names an XMPP contact, hfcp: (input only)
// someone on an HFCP server, with no fallback.
func (s *Store) ParseRemote(addr string) (RemoteRef, bool) {
	a := strings.ToLower(strings.TrimSpace(addr))
	r := RemoteRef{Network: NetworkHFCP}
	if rest, ok := strings.CutPrefix(a, "xmpp:"); ok {
		a, r.Network, r.Explicit = rest, NetworkXMPP, true
	} else if rest, ok := strings.CutPrefix(a, "hfcp:"); ok {
		a, r.Explicit = rest, true
	}
	lp, dom, qualified := strings.Cut(a, "@")
	if !qualified || dom == s.Domain || !ids.ValidLocalpart(lp) || !ValidDomain(dom) {
		return RemoteRef{}, false
	}
	r.Addr, r.LP, r.Domain = a, lp, dom
	r.Key = remoteKey(r.Network, a)
	return r, true
}

// remoteKey is the users.localpart of a remote person: their address, with
// the network's scheme for anything but HFCP.
func remoteKey(network, addr string) string {
	if network == NetworkHFCP {
		return addr
	}
	return network + ":" + addr
}

// StripScheme drops a network scheme from an address (xmpp:bob@x → bob@x).
func StripScheme(addr string) string {
	// A scheme is letters only: matrix/bob:matrix.org (a bridged address,
	// §3.2) has none.
	if i := strings.IndexByte(addr, ':'); i > 0 && strings.Trim(addr[:i], "abcdefghijklmnopqrstuvwxyz") == "" {
		return addr[i+1:]
	}
	return addr
}

// --- parties and reach ---

// partyOf is what reach and contact rules need to know about a user row.
type partyOf struct {
	id, key, kind      string
	domain, network    string // "" for this server's users
	trust              string
	remote             string // how a bridged network knows them
	bridgeNet          string // a bridged user's network
	reach              string
	peerPaired, exists bool
	child              *childPolicy // a child's account: who it may talk to (children.go)
	botOwner           string       // a bot's owner
	botHousehold       bool         // a grown-up's bot that talks to no other host
	bridgeUser         bool         // a bridge's own user
}

// local reports whether the party is one of this server's own people (or bots).
func (p partyOf) local() bool { return p.domain == "" && p.kind != "bridged" }

// net is the network the party is reached through ("" for local people).
func (p partyOf) net() string {
	if p.kind == "bridged" {
		return p.bridgeNet
	}
	return p.network
}

// addr is how contact rules match the party: their address without the
// scheme, or how a bridged network knows them.
func (p partyOf) addr() string {
	if p.kind == "bridged" {
		return strings.ToLower(p.remote)
	}
	return StripScheme(p.key)
}

func (s *Store) party(ctx context.Context, q querier, userID string) (partyOf, error) {
	p := partyOf{id: userID}
	var dom, network, trust, bridgeID, remote *string
	err := q.QueryRow(ctx, `SELECT u.localpart, u.kind, u.domain, u.network, u.trust, u.bridge_id, u.remote, u.reach,
		coalesce(p.trust = 'paired' AND p.status = 'paired', false)
		FROM users u LEFT JOIN fed_peers p ON p.domain = u.domain WHERE u.id=$1`, userID).
		Scan(&p.key, &p.kind, &dom, &network, &trust, &bridgeID, &remote, &p.reach, &p.peerPaired)
	if errors.Is(err, pgx.ErrNoRows) {
		return p, nil
	}
	if err != nil {
		return p, err
	}
	p.exists = true
	if dom != nil {
		p.domain = *dom
	}
	if network != nil {
		p.network = *network
	}
	if trust != nil {
		p.trust = *trust
	}
	if remote != nil {
		p.remote = *remote
	}
	if p.kind == "bridged" {
		p.bridgeNet = NetOf(p.key) // <net>/<id> (§10.3)
	}
	if p.domain == "" {
		s.partyAgent(&p)
		p.child, err = s.childPolicyOf(ctx, q, userID)
	}
	return p, err
}

// covers reports whether reach admits a party.
func covers(reach string, p partyOf) bool {
	if p.local() {
		return true
	}
	switch reach {
	case ReachOpen:
		return true
	case ReachServers:
		return p.kind != "bridged"
	case ReachVerified:
		return p.kind != "bridged" && p.network == NetworkHFCP && p.trust == TrustPaired && p.peerPaired
	}
	return false
}

// reachName is how a reach reads in messages.
func reachName(r string) string {
	switch r {
	case ReachLocal:
		return "people on this server"
	case ReachVerified:
		return "people on this server and on paired servers"
	case ReachServers:
		return "people on this server and on other servers, without bridges"
	}
	return "everyone"
}

// ReachName is how a reach reads in messages, for the API.
func ReachName(r string) string { return reachName(r) }

// partyName is how a party reads in messages: its server or network.
func partyName(p partyOf) string {
	switch {
	case p.kind == "bridged":
		return "people on " + p.bridgeNet
	case p.network == NetworkHFCP && p.trust == TrustPaired:
		return "people on " + p.domain
	case p.network == NetworkHFCP:
		return "people on " + p.domain + ", which isn't paired with this server"
	}
	return "people on " + strings.ToUpper(p.network) + " (" + p.domain + ")"
}

func displayOf(ctx context.Context, q querier, userID string) string {
	var name, lp string
	if q.QueryRow(ctx, `SELECT display_name, localpart FROM users WHERE id=$1`, userID).Scan(&name, &lp) != nil {
		return "Someone"
	}
	if name == "" {
		return lp
	}
	return name
}

// ReachAllows reports whether a local account may share a conversation with a party.
func (s *Store) ReachAllows(ctx context.Context, localID, otherID string) (bool, error) {
	me, err := s.party(ctx, s.Pool, localID)
	if err != nil {
		return false, err
	}
	other, err := s.party(ctx, s.Pool, otherID)
	if err != nil || !me.local() {
		return true, err
	}
	return me.admits(other, ""), nil
}

// UserReach returns a local account's reach.
func (s *Store) UserReach(ctx context.Context, userID string) (string, error) {
	var r string
	err := s.Pool.QueryRow(ctx, `SELECT reach FROM users WHERE id=$1`, userID).Scan(&r)
	return r, err
}

// checkReachJoin: userID may join convID only if every party there is inside
// every local member's reach once they are in. generic hides names (the
// caller is another server). actor is who brings them in.
func (s *Store) checkReachJoin(ctx context.Context, q querier, convID, userID string, generic bool, actor string) error {
	nu, err := s.party(ctx, q, userID)
	if err != nil {
		return err
	}
	rows, err := q.Query(ctx, `SELECT user_id FROM members WHERE conv_id=$1 AND left_seq IS NULL AND hold IS NULL AND user_id <> $2`, convID, userID)
	if err != nil {
		return err
	}
	others, err := pgx.CollectRows(rows, pgx.RowTo[string])
	if err != nil {
		return err
	}
	for _, id := range others {
		o, err := s.party(ctx, q, id)
		if err != nil {
			return err
		}
		for _, x := range [][2]partyOf{{nu, o}, {o, nu}} {
			if x[0].local() && x[0].child != nil && !x[0].admits(x[1], convID) {
				return s.notAdmitted(ctx, q, x[0], x[1], actor, generic)
			}
		}
		switch {
		case nu.local() && !o.local() && !nu.admits(o, convID):
			if generic {
				return ErrReach("someone can't be added to this conversation")
			}
			return ErrReach(displayOf(ctx, q, userID) + "'s account can only talk to " + reachName(nu.reach) + ", and " + partyName(o) + " are in this conversation")
		case !nu.local() && o.local() && !o.admits(nu, convID):
			if generic {
				return ErrReach("someone in this conversation can't talk to " + partyName(nu))
			}
			return ErrReach(displayOf(ctx, q, id) + "'s account can only talk to " + reachName(o.reach) +
				". Remove " + displayOf(ctx, q, id) + ", or ask an admin to change their reach.")
		}
	}
	return nil
}

// checkReachPair: a local creator may start a direct conversation with other.
func (s *Store) checkReachPair(ctx context.Context, q querier, localID, otherID string) error {
	me, err := s.party(ctx, q, localID)
	if err != nil {
		return err
	}
	o, err := s.party(ctx, q, otherID)
	if err != nil {
		return err
	}
	if me.local() && !me.admits(o, "") {
		if me.child != nil {
			return s.notAdmitted(ctx, q, me, o, me.id, false)
		}
		return ErrReach("your account can only talk to " + reachName(me.reach))
	}
	if o.local() && !me.local() && !o.admits(me, "") {
		return ErrReach("this person can't be reached")
	}
	return nil
}

// --- contact rules ---

// Decision is what Decide says about a remote party reaching a local person.
type Decision int

const (
	Allow   Decision = iota // deliver normally
	Request                 // hold as a request
	Refuse                  // as if the person didn't exist
)

// Rule is a person's rule for one network.
type Rule struct {
	Network   string `json:"network"`
	Label     string `json:"label"`
	Bridge    string `json:"bridge,omitempty"`
	Strangers string `json:"strangers"`
	Contacts  bool   `json:"contacts"`
	Paired    *bool  `json:"paired,omitempty"` // hfcp only
	Reachable bool   `json:"reachable"`        // inside the person's reach
}

// AllowEntry is one entry of a person's allowlist.
type AllowEntry struct {
	Network   string    `json:"network"`
	Match     string    `json:"match"`
	CreatedAt time.Time `json:"created_at"`
}

// ContactRules is GET /me/contact-rules.
type ContactRules struct {
	Reach    string       `json:"reach"`
	Networks []Rule       `json:"networks"`
	Allow    []AllowEntry `json:"allow"`
}

func defaultStrangers(network string) string {
	if network == NetworkHFCP || network == NetworkXMPP {
		return StrangersRequests
	}
	return StrangersAllow
}

func (s *Store) ruleOf(ctx context.Context, q querier, userID, network string) (Rule, error) {
	r := Rule{Network: network, Strangers: defaultStrangers(network), Contacts: true}
	paired := true
	err := q.QueryRow(ctx, `SELECT strangers, contacts, paired FROM contact_rules WHERE user_id=$1 AND network=$2`, userID, network).
		Scan(&r.Strangers, &r.Contacts, &paired)
	if err != nil && !errors.Is(err, pgx.ErrNoRows) {
		return r, err
	}
	if network == NetworkHFCP {
		r.Paired = &paired
	}
	return r, nil
}

// Decide says what happens when remote party remoteID reaches local person
// localID (starts a conversation with them, or adds them to one): reach,
// then blocks, the allowlist, contacts, paired servers, and the rule for
// strangers. Household members always reach each other.
func (s *Store) Decide(ctx context.Context, localID, remoteID string) (Decision, error) {
	return s.decide(ctx, s.Pool, localID, remoteID)
}

func (s *Store) decide(ctx context.Context, q querier, localID, remoteID string) (Decision, error) {
	return s.decideIn(ctx, q, localID, remoteID, "")
}

// decideIn is decide for someone bringing localID into conversation except:
// sharing that one conversation doesn't make them a contact.
func (s *Store) decideIn(ctx context.Context, q querier, localID, remoteID, except string) (Decision, error) {
	me, err := s.party(ctx, q, localID)
	if err != nil {
		return Refuse, err
	}
	o, err := s.party(ctx, q, remoteID)
	if err != nil {
		return Refuse, err
	}
	if !me.exists || !o.exists {
		return Refuse, nil
	}
	// Bridged people, bots and bridges' own users are reachable from no
	// other server or network (spec §6.11): as if they didn't exist.
	if me.domain == "" && me.kind != "person" && o.domain != "" {
		return Refuse, nil
	}
	if o.local() || !me.local() {
		return Allow, nil
	}
	v := me.judge(o, except)
	if v == judgeRefuse {
		return Refuse, nil
	}
	if o.network == NetworkXMPP {
		var blocked bool
		if err := q.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM xmpp_blocks WHERE user_id=$1 AND jid IN ($2, $3))`, localID, o.addr(), o.domain).Scan(&blocked); err != nil {
			return Refuse, err
		}
		if blocked {
			return Refuse, nil
		}
	}
	if me.child != nil && v != judgeSelf {
		return me.child.firstContact(v, except), nil
	}
	return s.decideRules(ctx, q, localID, o.net(), o.addr(), o.domain, o.trust == TrustPaired && o.peerPaired, remoteID, except)
}

// decideRules applies a person's rules for a network to someone at addr on
// domain (remoteID "" when no row exists yet).
func (s *Store) decideRules(ctx context.Context, q querier, localID, network, addr, domain string, paired bool, remoteID, except string) (Decision, error) {
	var listed bool
	if err := q.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM contact_allow WHERE user_id=$1 AND network=$2 AND match IN ($3, $4))`,
		localID, network, addr, domain).Scan(&listed); err != nil {
		return Refuse, err
	}
	if listed {
		return Allow, nil
	}
	r, err := s.ruleOf(ctx, q, localID, network)
	if err != nil {
		return Refuse, err
	}
	if r.Contacts && remoteID != "" {
		var contact bool
		if err := q.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM members a JOIN members b ON a.conv_id = b.conv_id
			WHERE a.user_id=$1 AND b.user_id=$2 AND a.hold IS NULL AND b.hold IS NULL AND a.left_seq IS NULL AND b.left_seq IS NULL
			AND a.conv_id <> $3)`, localID, remoteID, except).Scan(&contact); err != nil {
			return Refuse, err
		}
		if contact {
			return Allow, nil
		}
	}
	if network == NetworkHFCP && paired && r.Paired != nil && *r.Paired {
		return Allow, nil
	}
	switch r.Strangers {
	case StrangersAllow:
		return Allow, nil
	case StrangersRefuse:
		return Refuse, nil
	}
	return Request, nil
}

// DecideFor is GET /fed/users/{username}?as=: whether someone at addr on an
// HFCP server with the given trust may reach the local person. addr "" is an
// unnamed person on domain (only domain entries match).
func (s *Store) DecideFor(ctx context.Context, localID, addr, domain string, paired bool) (Decision, error) {
	me, err := s.party(ctx, s.Pool, localID)
	if err != nil || !me.exists || me.kind != "person" || me.domain != "" {
		return Refuse, err
	}
	o := partyOf{kind: "person", domain: domain, network: NetworkHFCP, exists: true}
	if paired {
		o.trust, o.peerPaired = TrustPaired, true
	} else {
		o.trust = TrustOpen
	}
	o.key = addr
	v := me.judge(o, "")
	if v == judgeRefuse {
		return Refuse, nil
	}
	if me.child != nil && v != judgeSelf {
		return me.child.firstContact(v, ""), nil
	}
	remoteID := ""
	if addr != "" {
		if u, ok, err := s.RemoteUser(ctx, addr); err != nil {
			return Refuse, err
		} else if ok {
			remoteID = u.ID
		}
	}
	return s.decideRules(ctx, s.Pool, localID, NetworkHFCP, addr, domain, paired, remoteID, "")
}

// networks this server can reach, for the rules screen.
func (s *Store) knownNetworks(userID string, fed, xmpp bool) []Rule {
	var out []Rule
	if fed {
		out = append(out, Rule{Network: NetworkHFCP, Label: "HFCP"})
	}
	if xmpp {
		out = append(out, Rule{Network: NetworkXMPP, Label: "XMPP"})
	}
	seen := map[string]bool{}
	for _, b := range s.BridgesOf(userID) { // the person's own bridges (§10.1)
		if seen[b.Net] || b.Net == NetworkHFCP || b.Net == NetworkXMPP {
			continue
		}
		seen[b.Net] = true
		out = append(out, Rule{Network: b.Net, Label: b.Name, Bridge: b.ID})
	}
	return out
}

// GetContactRules returns a person's reach, rules for each network this
// server reaches (fed: HFCP federation on; xmpp: XMPP server-to-server on),
// and their allowlist.
func (s *Store) GetContactRules(ctx context.Context, userID string, fed, xmpp bool) (*ContactRules, error) {
	out := &ContactRules{Networks: []Rule{}, Allow: []AllowEntry{}}
	if err := s.Pool.QueryRow(ctx, `SELECT reach FROM users WHERE id=$1`, userID).Scan(&out.Reach); err != nil {
		return nil, err
	}
	for _, k := range s.knownNetworks(userID, fed, xmpp) {
		r, err := s.ruleOf(ctx, s.Pool, userID, k.Network)
		if err != nil {
			return nil, err
		}
		r.Label, r.Bridge = k.Label, k.Bridge
		r.Reachable = out.Reach == ReachOpen || k.Network == NetworkHFCP && out.Reach != ReachLocal || k.Network == NetworkXMPP && ReachesXMPP(out.Reach)
		out.Networks = append(out.Networks, r)
	}
	rows, err := s.Pool.Query(ctx, `SELECT network, match, created_at FROM contact_allow WHERE user_id=$1 ORDER BY network, match`, userID)
	if err != nil {
		return nil, err
	}
	out.Allow, err = pgx.CollectRows(rows, func(r pgx.CollectableRow) (AllowEntry, error) {
		var e AllowEntry
		err := r.Scan(&e.Network, &e.Match, &e.CreatedAt)
		e.CreatedAt = e.CreatedAt.UTC()
		return e, err
	})
	if out.Allow == nil {
		out.Allow = []AllowEntry{}
	}
	return out, err
}

// RuleUpdate is one network's part of PATCH /me/contact-rules.
type RuleUpdate struct {
	Strangers *string `json:"strangers"`
	Contacts  *bool   `json:"contacts"`
	Paired    *bool   `json:"paired"`
}

func validNetwork(n string) bool { return netRE.MatchString(n) }

// SetContactRules changes a person's rules per network.
func (s *Store) SetContactRules(ctx context.Context, userID string, in map[string]RuleUpdate) error {
	defer s.shareChanged()
	return s.inTx(ctx, func(tx pgx.Tx) error {
		for network, u := range in {
			if !validNetwork(network) {
				return herr.BadRequestf("unknown network: " + network)
			}
			r, err := s.ruleOf(ctx, tx, userID, network)
			if err != nil {
				return err
			}
			if u.Strangers != nil {
				switch *u.Strangers {
				case StrangersRefuse:
				case StrangersRequests:
					// On a bridged network, a stranger's invitation becomes a
					// portal held as a request (invited_by, spec §10.4).
				case StrangersAllow:
					if network == NetworkHFCP || network == NetworkXMPP {
						return herr.BadRequestf("strangers on " + network + " are held or refused, never let straight in")
					}
				default:
					return herr.BadRequestf("strangers is requests, refuse or allow")
				}
				r.Strangers = *u.Strangers
			}
			if u.Contacts != nil {
				r.Contacts = *u.Contacts
			}
			paired := true
			if r.Paired != nil {
				paired = *r.Paired
			}
			if u.Paired != nil {
				if network != NetworkHFCP {
					return herr.BadRequestf("paired applies to hfcp only")
				}
				paired = *u.Paired
			}
			if _, err := tx.Exec(ctx, `INSERT INTO contact_rules (user_id, network, strangers, contacts, paired) VALUES ($1, $2, $3, $4, $5)
				ON CONFLICT (user_id, network) DO UPDATE SET strangers=EXCLUDED.strangers, contacts=EXCLUDED.contacts, paired=EXCLUDED.paired`,
				userID, network, r.Strangers, r.Contacts, paired); err != nil {
				return err
			}
		}
		return nil
	})
}

// cleanMatch validates an allowlist entry: an address or a domain on
// hfcp/xmpp, or how a bridged network knows someone.
func cleanMatch(network, match string) (string, error) {
	m := strings.ToLower(strings.TrimSpace(match))
	if !validNetwork(network) {
		return "", herr.BadRequestf("unknown network: " + network)
	}
	if network == NetworkHFCP || network == NetworkXMPP {
		m = strings.TrimPrefix(strings.TrimPrefix(m, network+":"), "@")
		if lp, dom, ok := strings.Cut(m, "@"); ok {
			if !ids.ValidLocalpart(lp) || !ValidDomain(dom) {
				return "", herr.BadRequestf("not an address: " + match)
			}
		} else if !ValidDomain(m) || !strings.Contains(m, ".") {
			return "", herr.BadRequestf("an entry is an address (name@example.com) or a domain (example.com)")
		}
		return m, nil
	}
	if m == "" || len(m) > 200 {
		return "", herr.BadRequestf("an entry is how that network knows someone")
	}
	return m, nil
}

// AllowContact adds an allowlist entry (idempotent).
func (s *Store) AllowContact(ctx context.Context, userID, network, match string) error {
	defer s.shareChanged()
	m, err := cleanMatch(network, match)
	if err != nil {
		return err
	}
	var n int
	if err := s.Pool.QueryRow(ctx, `SELECT count(*) FROM contact_allow WHERE user_id=$1`, userID).Scan(&n); err != nil {
		return err
	}
	if n >= MaxAllowEntries {
		return herr.BadRequestf("the list is full")
	}
	_, err = s.Pool.Exec(ctx, `INSERT INTO contact_allow (user_id, network, match) VALUES ($1, $2, $3) ON CONFLICT DO NOTHING`, userID, network, m)
	return err
}

// DisallowContact removes an allowlist entry.
func (s *Store) DisallowContact(ctx context.Context, userID, network, match string) error {
	defer s.shareChanged()
	m, err := cleanMatch(network, match)
	if err != nil {
		return err
	}
	_, err = s.Pool.Exec(ctx, `DELETE FROM contact_allow WHERE user_id=$1 AND network=$2 AND match=$3`, userID, network, m)
	return err
}

// --- holds and requests ---

// holdFor decides the hold of a local member brought into a conversation by
// someone (by: a user id, "" when unknown): none, request or refused.
func (s *Store) holdFor(ctx context.Context, q querier, convID, localID, by string) (string, error) {
	if by == "" {
		return HoldRefused, nil
	}
	d, err := s.decideIn(ctx, q, localID, by, convID)
	if err != nil {
		return "", err
	}
	switch d {
	case Allow:
		return "", nil
	case Request:
		return HoldRequest, nil
	}
	return HoldRefused, nil
}

// setHold records a hold on a member's current membership, and for a new
// request writes request.new to them and declines their oldest requests
// beyond the cap.
func (s *Store) setHold(ctx context.Context, tx pgx.Tx, convID, userID, hold, by string) error {
	if hold == "" {
		return nil
	}
	var byp *string
	if by != "" {
		byp = &by
	}
	if _, err := tx.Exec(ctx, `UPDATE members SET hold=$3, held_at=now(), held_by=$4 WHERE conv_id=$1 AND user_id=$2 AND left_seq IS NULL`,
		convID, userID, hold, byp); err != nil {
		return err
	}
	if hold != HoldRequest {
		return nil
	}
	if guarded, err := s.guardedHold(ctx, tx, userID); err != nil {
		return err
	} else if guarded { // a child's guardians answer it, and the child hears nothing of it
		if _, err := tx.Exec(ctx, `UPDATE members SET guarded='first' WHERE conv_id=$1 AND user_id=$2 AND left_seq IS NULL`, convID, userID); err != nil {
			return err
		}
		if err := capRequests(ctx, tx, userID); err != nil {
			return err
		}
		return s.approvalNew(ctx, tx, userID)
	}
	if err := capRequests(ctx, tx, userID); err != nil {
		return err
	}
	from, err := s.requestFrom(ctx, tx, by)
	if err != nil {
		return err
	}
	_, err = appendEvent(ctx, tx, nil, &userID, "request.new", map[string]any{"conv": convID, "from": from})
	return err
}

// addHeld adds a local person to a conversation hosted here as a request
// from someone on another server (by): the held membership joins at their
// request.new, and nobody else sees anything until they accept (revealHeld).
func (s *Store) addHeld(ctx context.Context, tx pgx.Tx, convID, userID, by string) error {
	from, err := s.requestFrom(ctx, tx, by)
	if err != nil {
		return err
	}
	guarded, err := s.guardedHold(ctx, tx, userID)
	if err != nil {
		return err
	}
	var seq int64
	var how *string
	if guarded { // for a child's guardians (children.go)
		first := guardedFirst
		how = &first
		if err := s.approvalNew(ctx, tx, userID); err != nil {
			return err
		}
		if err := tx.QueryRow(ctx, `SELECT v FROM event_seq`).Scan(&seq); err != nil { // ours: the row is locked
			return err
		}
	} else if seq, err = appendEvent(ctx, tx, nil, &userID, "request.new", map[string]any{"conv": convID, "from": from}); err != nil {
		return err
	}
	if _, err := tx.Exec(ctx, `INSERT INTO members (conv_id, user_id, role, joined_seq, read_n, hold, held_at, held_by, guarded)
		SELECT $1, $2, 'member', $3, last_n, 'request', now(), $4, $5 FROM conversations WHERE id=$1`, convID, userID, seq, by, how); err != nil {
		return err
	}
	return capRequests(ctx, tx, userID)
}

// revealHeld: a member of a conversation hosted here whose join nobody saw
// (addHeld) is now a member for everyone: member.added. The conversation row
// must be locked.
func (s *Store) revealHeld(ctx context.Context, tx pgx.Tx, convID, userID string) error {
	var host, by *string
	var fed, lp, name string
	var joined int64
	if err := tx.QueryRow(ctx, `SELECT c.host, c.federation, mb.joined_seq, mb.held_by, u.localpart, u.display_name
		FROM members mb JOIN conversations c ON c.id = mb.conv_id JOIN users u ON u.id = mb.user_id
		WHERE mb.conv_id=$1 AND mb.user_id=$2 AND mb.left_seq IS NULL`, convID, userID).Scan(&host, &fed, &joined, &by, &lp, &name); err != nil {
		return err
	}
	if host != nil {
		return nil
	}
	var seen bool
	if err := tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM events WHERE seq=$1 AND user_id IS NULL)`, joined).Scan(&seen); err != nil || seen {
		return err
	}
	added := memberAdded{Addr: s.addr(lp, fed), DisplayName: name, Role: "member"}
	if by != nil {
		var byLP string
		if err := tx.QueryRow(ctx, `SELECT localpart FROM users WHERE id=$1`, *by).Scan(&byLP); err != nil {
			return err
		}
		added.By = s.addr(byLP, fed)
	}
	_, err := appendEvent(ctx, tx, &convID, nil, "member.added", added)
	return err
}

// capRequests declines a person's oldest pending requests beyond the cap.
func capRequests(ctx context.Context, tx pgx.Tx, userID string) error {
	rows, err := tx.Query(ctx, `SELECT conv_id FROM members WHERE user_id=$1 AND hold='request' AND left_seq IS NULL
		ORDER BY held_at DESC OFFSET $2`, userID, MaxPendingPerUser)
	if err != nil {
		return err
	}
	old, err := pgx.CollectRows(rows, pgx.RowTo[string])
	if err != nil {
		return err
	}
	for _, c := range old {
		if _, err := tx.Exec(ctx, `UPDATE members SET hold='declined' WHERE conv_id=$1 AND user_id=$2 AND left_seq IS NULL`, c, userID); err != nil {
			return err
		}
	}
	return nil
}

// RequestFrom is who sent a request.
type RequestFrom struct {
	Addr        string `json:"addr"`
	DisplayName string `json:"display_name"`
	Network     string `json:"network,omitempty"`
	Trust       string `json:"trust,omitempty"`
}

func (s *Store) requestFrom(ctx context.Context, q querier, userID string) (RequestFrom, error) {
	var f RequestFrom
	if userID == "" {
		return f, nil
	}
	p, err := s.party(ctx, q, userID)
	if err != nil {
		return f, err
	}
	f.Addr, f.Network, f.Trust = p.key, p.net(), p.trust
	f.DisplayName = displayOf(ctx, q, userID)
	return f, nil
}

// HeldState returns a local member's hold in a conversation ("" none), and
// whether they have a current membership at all.
func (s *Store) HeldState(ctx context.Context, convID, userID string) (string, bool, error) {
	var hold *string
	err := s.Pool.QueryRow(ctx, `SELECT hold FROM members WHERE conv_id=$1 AND user_id=$2 AND left_seq IS NULL`, convID, userID).Scan(&hold)
	if errors.Is(err, pgx.ErrNoRows) {
		return "", false, nil
	}
	if err != nil || hold == nil {
		return "", err == nil, err
	}
	return *hold, true, nil
}

// HeldCount is the number of messages stored in a conversation since a
// member's hold began (to cap held first contact).
func (s *Store) HeldCount(ctx context.Context, convID, userID string) (int, error) {
	var n int
	err := s.Pool.QueryRow(ctx, `SELECT count(*) FROM messages m JOIN members mb ON mb.conv_id = m.conv_id
		WHERE m.conv_id=$1 AND mb.user_id=$2 AND mb.left_seq IS NULL AND m.seq >= mb.joined_seq`, convID, userID).Scan(&n)
	return n, err
}

// RequestFull reports whether a conversation hosted here stores messages
// only for held requests (none of this server's people is in it unheld,
// and nobody from elsewhere but the senders' side), each already holding
// MaxHeldMessages: a stranger can't fill the server through a request
// (spec §6.10).
func (s *Store) RequestFull(ctx context.Context, convID string) (bool, error) {
	var full bool
	err := s.Pool.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM members WHERE conv_id=$1 AND left_seq IS NULL AND hold = 'request')
		AND NOT EXISTS (SELECT 1 FROM members mb JOIN users u ON u.id = mb.user_id
			WHERE mb.conv_id=$1 AND mb.left_seq IS NULL AND u.domain IS NULL AND (mb.hold IS NULL OR (mb.hold = 'request'
			  AND (SELECT count(*) FROM messages m WHERE m.conv_id = mb.conv_id AND m.seq >= mb.joined_seq) < $2)))`,
		convID, MaxHeldMessages).Scan(&full)
	return full, err
}

// PreviewMessage is a line of a request's preview: text only.
type PreviewMessage struct {
	ID   string    `json:"id"`
	N    int64     `json:"n"`
	From string    `json:"from"`
	Text string    `json:"text"`
	At   time.Time `json:"at"`
}

// RequestInfo is one entry of GET /requests.
type RequestInfo struct {
	Conv    *Conversation    `json:"conv"`
	From    RequestFrom      `json:"from"`
	At      time.Time        `json:"at"`
	Count   int              `json:"count"`
	Preview []PreviewMessage `json:"preview"`
}

// Requests lists a person's pending requests, newest first.
func (s *Store) Requests(ctx context.Context, userID string) ([]RequestInfo, error) {
	rows, err := s.Pool.Query(ctx, `SELECT conv_id, held_at, coalesce(held_by, ''), joined_seq FROM members
		WHERE user_id=$1 AND hold='request' AND guarded IS NULL AND left_seq IS NULL ORDER BY held_at DESC`, userID)
	if err != nil {
		return nil, err
	}
	type row struct {
		conv, by string
		at       time.Time
		joined   int64
	}
	list, err := pgx.CollectRows(rows, func(r pgx.CollectableRow) (row, error) {
		var x row
		err := r.Scan(&x.conv, &x.at, &x.by, &x.joined)
		return x, err
	})
	if err != nil {
		return nil, err
	}
	out := []RequestInfo{}
	for _, x := range list {
		c, err := s.convSnapshotFor(ctx, s.Pool, x.conv, userID)
		if err != nil {
			return nil, err
		}
		c.Request = "pending"
		info := RequestInfo{Conv: c, At: x.at.UTC(), Preview: []PreviewMessage{}}
		if info.From, err = s.requestFrom(ctx, s.Pool, x.by); err != nil {
			return nil, err
		}
		if err := s.Pool.QueryRow(ctx, `SELECT count(*) FROM messages WHERE conv_id=$1 AND seq >= $2 AND NOT deleted`, x.conv, x.joined).Scan(&info.Count); err != nil {
			return nil, err
		}
		mrows, err := s.Pool.Query(ctx, `SELECT m.id, m.n, u.localpart, coalesce(m.body->>'text', m.fallback, ''), m.recv_at
			FROM messages m JOIN users u ON u.id = m.sender_id
			WHERE m.conv_id=$1 AND m.seq >= $2 AND NOT m.deleted ORDER BY m.n LIMIT 3`, x.conv, x.joined)
		if err != nil {
			return nil, err
		}
		prev, err := pgx.CollectRows(mrows, func(r pgx.CollectableRow) (PreviewMessage, error) {
			var p PreviewMessage
			err := r.Scan(&p.ID, &p.N, &p.From, &p.Text, &p.At)
			p.At = p.At.UTC()
			if p.Text == "" {
				p.Text = "(an attachment)"
			}
			return p, err
		})
		if err != nil {
			return nil, err
		}
		if prev != nil {
			info.Preview = prev
		}
		out = append(out, info)
	}
	return out, nil
}

// AcceptRequest clears a pending request's hold: the conversation becomes
// one of the person's own. allow ("addr" or "domain") also puts the sender
// on their list. It writes request.removed and a user-scoped conv.created.
func (s *Store) AcceptRequest(ctx context.Context, userID, convID, allow string) (*Conversation, error) {
	var from RequestFrom
	err := s.inTx(ctx, func(tx pgx.Tx) error {
		// Lock order: the conversation row first (revealHeld writes to it).
		if _, _, err := lockConv(ctx, tx, convID); err != nil {
			if e := herr.As(err); e != nil && e.Code == herr.NotFound {
				return herr.NotFoundf("no such request")
			}
			return err
		}
		var by *string
		err := tx.QueryRow(ctx, `SELECT held_by FROM members WHERE conv_id=$1 AND user_id=$2 AND hold='request' AND guarded IS NULL AND left_seq IS NULL FOR NO KEY UPDATE`,
			convID, userID).Scan(&by)
		if errors.Is(err, pgx.ErrNoRows) {
			return herr.NotFoundf("no such request")
		}
		if err != nil {
			return err
		}
		// Reach (spec §6.10): never into a conversation with someone outside it.
		if err := s.checkReachJoin(ctx, tx, convID, userID, false, userID); err != nil {
			return err
		}
		if by != nil {
			if from, err = s.requestFrom(ctx, tx, *by); err != nil {
				return err
			}
		}
		if allow != "" && from.Addr != "" {
			match := StripScheme(from.Addr)
			switch allow {
			case "addr":
			case "domain":
				_, dom, _ := strings.Cut(match, "@")
				match = dom
			default:
				return herr.BadRequestf(`allow is "addr" or "domain"`)
			}
			m, err := cleanMatch(from.Network, match)
			if err != nil {
				return err
			}
			if _, err := tx.Exec(ctx, `INSERT INTO contact_allow (user_id, network, match) VALUES ($1, $2, $3) ON CONFLICT DO NOTHING`, userID, from.Network, m); err != nil {
				return err
			}
		}
		if _, err := tx.Exec(ctx, `UPDATE members SET hold=NULL, held_at=NULL, guarded=NULL WHERE conv_id=$1 AND user_id=$2 AND left_seq IS NULL`, convID, userID); err != nil {
			return err
		}
		snap, err := s.convSnapshot(ctx, tx, convID)
		if err != nil {
			return err
		}
		if _, err := appendEvent(ctx, tx, nil, &userID, "request.removed", map[string]any{"conv": convID, "accepted": true}); err != nil {
			return err
		}
		if err := s.revealHeld(ctx, tx, convID, userID); err != nil {
			return err
		}
		if _, err = appendEvent(ctx, tx, &convID, &userID, "conv.created", snap); err != nil {
			return err
		}
		return s.portalAnswered(ctx, tx, convID, userID, true) // a bridge's portal: tell the bridge (§10.4)
	})
	if err != nil {
		return nil, err
	}
	return s.GetConversation(ctx, userID, convID)
}

// DeclineRequest hides a pending request for good. The sender learns nothing.
func (s *Store) DeclineRequest(ctx context.Context, userID, convID string) error {
	return s.inTx(ctx, func(tx pgx.Tx) error {
		tag, err := tx.Exec(ctx, `UPDATE members SET hold='declined' WHERE conv_id=$1 AND user_id=$2 AND hold='request' AND guarded IS NULL AND left_seq IS NULL`, convID, userID)
		if err != nil {
			return err
		}
		if tag.RowsAffected() == 0 {
			return herr.NotFoundf("no such request")
		}
		if _, err = appendEvent(ctx, tx, nil, &userID, "request.removed", map[string]any{"conv": convID, "accepted": false}); err != nil {
			return err
		}
		return s.portalAnswered(ctx, tx, convID, userID, false) // a bridge's portal: tell the bridge (§10.4)
	})
}

// unholdByHousehold: a household member added someone who is held in that
// conversation; their hold ends (the household is never a stranger). It
// reports whether there was a held membership.
func (s *Store) unholdByHousehold(ctx context.Context, tx pgx.Tx, convID, userID string) (bool, error) {
	var hold *string
	err := tx.QueryRow(ctx, `SELECT hold FROM members WHERE conv_id=$1 AND user_id=$2 AND left_seq IS NULL`, convID, userID).Scan(&hold)
	if errors.Is(err, pgx.ErrNoRows) || (err == nil && hold == nil) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	// Reach (spec §6.10): never into a conversation with someone outside it.
	if err := s.checkReachJoin(ctx, tx, convID, userID, false, userID); err != nil {
		return true, err
	}
	if _, err := tx.Exec(ctx, `UPDATE members SET hold=NULL, held_at=NULL, guarded=NULL WHERE conv_id=$1 AND user_id=$2 AND left_seq IS NULL`, convID, userID); err != nil {
		return true, err
	}
	snap, err := s.convSnapshot(ctx, tx, convID)
	if err != nil {
		return true, err
	}
	if *hold == HoldRequest {
		if _, err := appendEvent(ctx, tx, nil, &userID, "request.removed", map[string]any{"conv": convID, "accepted": true}); err != nil {
			return true, err
		}
	}
	if err := s.revealHeld(ctx, tx, convID, userID); err != nil {
		return true, err
	}
	_, err = appendEvent(ctx, tx, &convID, &userID, "conv.created", snap)
	return true, err
}

// --- lowering reach ---

// LeftConv is a conversation an account left when its reach was lowered.
type LeftConv struct {
	ID    string  `json:"id"`
	Title *string `json:"title"`
	Host  *string `json:"-"`
	Addr  string  `json:"-"` // the account's qualified address, for the host
}

// leaveOutOfReach makes an account leave every conversation with a party now
// outside its reach. Conversations hosted here get member.removed; in
// replicas the membership is set refused and the caller forwards the leave
// to the host.
func (s *Store) leaveOutOfReach(ctx context.Context, tx pgx.Tx, userID string) ([]LeftConv, []string, error) {
	me, err := s.party(ctx, tx, userID)
	if err != nil || !me.local() {
		return nil, nil, err
	}
	rows, err := tx.Query(ctx, `SELECT DISTINCT mb.conv_id, o.user_id FROM members mb
		JOIN members o ON o.conv_id = mb.conv_id AND o.left_seq IS NULL AND o.user_id <> mb.user_id
		JOIN users u ON u.id = o.user_id
		WHERE mb.user_id=$1 AND mb.left_seq IS NULL AND mb.hold IS NULL AND (u.domain IS NOT NULL OR u.kind = 'bridged')`, userID)
	if err != nil {
		return nil, nil, err
	}
	type pair struct{ conv, other string }
	pairs, err := pgx.CollectRows(rows, func(r pgx.CollectableRow) (pair, error) {
		var p pair
		err := r.Scan(&p.conv, &p.other)
		return p, err
	})
	if err != nil {
		return nil, nil, err
	}
	bad := map[string]bool{}
	for _, p := range pairs {
		o, err := s.party(ctx, tx, p.other)
		if err != nil {
			return nil, nil, err
		}
		if !me.admits(o, p.conv) {
			bad[p.conv] = true
		}
	}
	convs := make([]string, 0, len(bad))
	for c := range bad {
		convs = append(convs, c)
	}
	sort.Strings(convs)
	var left []LeftConv
	var wake []string
	for _, convID := range convs {
		var lc LeftConv
		var fed string
		if err := tx.QueryRow(ctx, `SELECT title, host, federation FROM conversations WHERE id=$1 FOR NO KEY UPDATE`, convID).Scan(&lc.Title, &lc.Host, &fed); err != nil {
			return nil, nil, err
		}
		lc.ID, lc.Addr = convID, s.addr(me.key, fed)
		if lc.Host != nil {
			if _, err := tx.Exec(ctx, `UPDATE members SET hold='refused', held_at=now() WHERE conv_id=$1 AND user_id=$2 AND left_seq IS NULL`, convID, userID); err != nil {
				return nil, nil, err
			}
			// Private to them: the host still lists them until the leave arrives.
			if _, err := appendEvent(ctx, tx, &convID, &userID, "member.removed", map[string]string{"addr": lc.Addr, "by": lc.Addr}); err != nil {
				return nil, nil, err
			}
		} else {
			before, err := s.tierOf(ctx, tx, convID)
			if err != nil {
				return nil, nil, err
			}
			seq, err := appendEvent(ctx, tx, &convID, nil, "member.removed", map[string]string{"addr": lc.Addr, "by": lc.Addr})
			if err != nil {
				return nil, nil, err
			}
			if _, err := tx.Exec(ctx, `UPDATE members SET left_seq=$3 WHERE conv_id=$1 AND user_id=$2 AND left_seq IS NULL`, convID, userID, seq); err != nil {
				return nil, nil, err
			}
			// The last owner from here gone, people from outside go too
			// (spec §6.11).
			if ok, err := s.ExternalRelayAllowed(ctx, tx, convID); err != nil {
				return nil, nil, err
			} else if !ok {
				if err := s.removeExternalMembers(ctx, tx, convID, lc.Addr); err != nil {
					return nil, nil, err
				}
			}
			if err := s.tierEvent(ctx, tx, convID, before); err != nil {
				return nil, nil, err
			}
			wake = append(wake, convID)
		}
		left = append(left, lc)
	}
	// Pending requests now out of reach are refused: they can't be accepted.
	// (Last: it writes events, and conversation rows are locked above.)
	if err := s.refuseHeldOutOfReach(ctx, tx, me); err != nil {
		return nil, nil, err
	}
	return left, wake, nil
}

// refuseHeldOutOfReach refuses a person's pending requests in conversations
// with someone now outside their reach, each with request.removed.
func (s *Store) refuseHeldOutOfReach(ctx context.Context, tx pgx.Tx, me partyOf) error {
	rows, err := tx.Query(ctx, `SELECT DISTINCT mb.conv_id, o.user_id FROM members mb
		JOIN members o ON o.conv_id = mb.conv_id AND o.left_seq IS NULL AND o.user_id <> mb.user_id
		JOIN users u ON u.id = o.user_id
		WHERE mb.user_id=$1 AND mb.left_seq IS NULL AND mb.hold = 'request' AND (u.domain IS NOT NULL OR u.kind = 'bridged')
		ORDER BY mb.conv_id`, me.id)
	if err != nil {
		return err
	}
	type pair struct{ conv, other string }
	pairs, err := pgx.CollectRows(rows, func(r pgx.CollectableRow) (pair, error) {
		var p pair
		err := r.Scan(&p.conv, &p.other)
		return p, err
	})
	if err != nil {
		return err
	}
	done := map[string]bool{}
	for _, p := range pairs {
		if done[p.conv] {
			continue
		}
		o, err := s.party(ctx, tx, p.other)
		if err != nil {
			return err
		}
		if me.admits(o, p.conv) {
			continue
		}
		done[p.conv] = true
		if _, err := tx.Exec(ctx, `UPDATE members SET hold='refused', held_at=now() WHERE conv_id=$1 AND user_id=$2 AND left_seq IS NULL`, p.conv, me.id); err != nil {
			return err
		}
		if _, err := appendEvent(ctx, tx, nil, &me.id, "request.removed", map[string]any{"conv": p.conv, "accepted": false}); err != nil {
			return err
		}
	}
	return nil
}

// removeExternalMembers removes everyone from other servers and networks
// (bridged people too) from a conversation hosted here, each with
// member.removed: it has no owner from this server left (spec §6.11). The
// conversation row must be locked.
func (s *Store) removeExternalMembers(ctx context.Context, tx pgx.Tx, convID, by string) error {
	var fed string
	if err := tx.QueryRow(ctx, `SELECT federation FROM conversations WHERE id=$1`, convID).Scan(&fed); err != nil {
		return err
	}
	rows, err := tx.Query(ctx, `SELECT mb.user_id, u.localpart FROM members mb JOIN users u ON u.id = mb.user_id
		WHERE mb.conv_id=$1 AND mb.left_seq IS NULL AND (u.domain IS NOT NULL OR u.kind = 'bridged') ORDER BY u.localpart`, convID)
	if err != nil {
		return err
	}
	type rm struct{ id, lp string }
	list, err := pgx.CollectRows(rows, func(r pgx.CollectableRow) (rm, error) {
		var x rm
		err := r.Scan(&x.id, &x.lp)
		return x, err
	})
	if err != nil {
		return err
	}
	for _, x := range list {
		seq, err := appendEvent(ctx, tx, &convID, nil, "member.removed", memberChange{Addr: s.addr(x.lp, fed), By: by})
		if err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `UPDATE members SET left_seq=$3 WHERE conv_id=$1 AND user_id=$2 AND left_seq IS NULL`, convID, x.id, seq); err != nil {
			return err
		}
	}
	return nil
}

// SetReach changes an account's reach (admins), leaving conversations now
// outside it. It returns those conversations, and the ones hosted here
// whose members should be woken.
func (s *Store) SetReach(ctx context.Context, tx pgx.Tx, userID, reach string) ([]LeftConv, []string, error) {
	if !ValidReach(reach) {
		return nil, nil, herr.BadRequestf(reachValues)
	}
	var kind string
	var dom *string
	if err := tx.QueryRow(ctx, `SELECT kind, domain FROM users WHERE id=$1`, userID).Scan(&kind, &dom); err != nil {
		return nil, nil, err
	}
	if kind != "person" || dom != nil {
		return nil, nil, herr.BadRequestf("only people on this server have a reach")
	}
	if c, err := s.childPolicyOf(ctx, tx, userID); err != nil {
		return nil, nil, err
	} else if c != nil {
		return nil, nil, herr.Forbiddenf("this is a child's account: who it can talk to is set under Children")
	}
	if _, err := tx.Exec(ctx, `UPDATE users SET reach=$2 WHERE id=$1`, userID, reach); err != nil {
		return nil, nil, err
	}
	if fn := s.reachChanged.Load(); fn != nil {
		(*fn)(userID, reach)
	}
	s.shareChanged()
	return s.leaveOutOfReach(ctx, tx, userID)
}

// checkReachSet: everyone in a new conversation is inside every local
// member's reach.
func (s *Store) checkReachSet(ctx context.Context, q querier, userIDs []string) error {
	ps := make([]partyOf, len(userIDs))
	for i, id := range userIDs {
		p, err := s.party(ctx, q, id)
		if err != nil {
			return err
		}
		ps[i] = p
	}
	for i, a := range ps {
		for j, b := range ps {
			if i != j && a.child != nil && !a.admits(b, "") {
				return s.notAdmitted(ctx, q, a, b, ps[0].id, false)
			}
			if a.local() && !b.local() && !a.admits(b, "") {
				if i == 0 {
					return ErrReach("your account can only talk to " + reachName(a.reach))
				}
				return ErrReach(displayOf(ctx, q, a.id) + "'s account can only talk to " + reachName(a.reach))
			}
		}
	}
	return nil
}

// isCurrent reports whether a user has a current membership, held or not.
func isCurrent(ctx context.Context, q querier, convID, userID string) (bool, error) {
	var ok bool
	err := q.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM members WHERE conv_id=$1 AND user_id=$2 AND left_seq IS NULL)`, convID, userID).Scan(&ok)
	return ok, err
}

// replicaReach applies reach and contact rules after the host of a replica
// added someone (by: the adder's qualified address). One of our people is
// held by their rules; a remote party outside a local member's reach makes
// that member leave: they are refused here at once, and res.Leave asks the
// caller to forward the leave to the host.
func (s *Store) replicaReach(ctx context.Context, tx pgx.Tx, convID, uid, by string, res *Applied) error {
	p, err := s.party(ctx, tx, uid)
	if err != nil {
		return err
	}
	if p.local() {
		byID, _, err := s.resolveFedUser(ctx, tx, "", by, "", false)
		if err != nil {
			byID = ""
		}
		// A by that names one of ours is only the host's word: it counts
		// when they are in the replica here, unheld.
		if byID != "" {
			if _, remote, err := isRemoteUser(ctx, tx, byID); err != nil {
				return err
			} else if !remote {
				if _, ok, err := memberRole(ctx, tx, convID, byID); err != nil {
					return err
				} else if !ok {
					byID = ""
				}
			}
		}
		hold, err := s.holdFor(ctx, tx, convID, uid, byID)
		if err != nil {
			return err
		}
		return s.setHold(ctx, tx, convID, uid, hold, byID)
	}
	// Held requests too: one can't be accepted into a conversation with
	// someone outside the person's reach.
	rows, err := tx.Query(ctx, `SELECT user_id, hold IS NOT NULL FROM members WHERE conv_id=$1 AND left_seq IS NULL AND (hold IS NULL OR hold = 'request')`, convID)
	if err != nil {
		return err
	}
	type loc struct {
		id   string
		held bool
	}
	locals, err := pgx.CollectRows(rows, func(r pgx.CollectableRow) (loc, error) {
		var l loc
		err := r.Scan(&l.id, &l.held)
		return l, err
	})
	if err != nil {
		return err
	}
	var fed string
	if err := tx.QueryRow(ctx, `SELECT federation FROM conversations WHERE id=$1`, convID).Scan(&fed); err != nil {
		return err
	}
	for _, l := range locals {
		id := l.id
		me, err := s.party(ctx, tx, id)
		if err != nil {
			return err
		}
		if !me.local() || me.admits(p, convID) {
			continue
		}
		if me.child != nil && me.judge(p, convID) == judgeAsk { // out of sight until a guardian answers
			if err := s.pauseFor(ctx, tx, me, convID, fed, uid, l.held); err != nil {
				return err
			}
			res.Extra = append(res.Extra, id)
			continue
		}
		if _, err := tx.Exec(ctx, `UPDATE members SET hold='refused', held_at=now() WHERE conv_id=$1 AND user_id=$2 AND left_seq IS NULL`, convID, id); err != nil {
			return err
		}
		if l.held { // a pending request just goes away
			if _, err := appendEvent(ctx, tx, nil, &id, "request.removed", map[string]any{"conv": convID, "accepted": false}); err != nil {
				return err
			}
			res.Extra = append(res.Extra, id)
			continue
		}
		addr := s.addr(me.key, fed)
		if _, err := appendEvent(ctx, tx, &convID, &id, "member.removed", map[string]string{"addr": addr, "by": addr}); err != nil {
			return err
		}
		res.Leave = append(res.Leave, me.key)
		res.Extra = append(res.Extra, id)
	}
	return nil
}

// PortalOrigin is why a bridge makes a portal (CheckPortalReach).
type PortalOrigin int

const (
	PortalByBridge PortalOrigin = iota // the bridge linked a remote chat itself
	PortalInvited                      // a remote invitation (invited_by)
	PortalAsked                        // the owner asked for it (bridge.open)
)

// CheckPortalReach: a bridge's portal (spec §10.4) reaches a bridged
// network, so its owner and the household members in it need open reach;
// and an owner whose rule for that network refuses strangers admits only
// bridged people they allow. Unknown addresses are left to the portal code.
// how says why the portal is made: PortalInvited answers a remote
// invitation (invited_by, §10.4), so a rule that holds strangers as
// requests admits it (the hold comes later); PortalAsked answers the
// owner's own request (bridge.open, §10.5, or the owner writing first from
// their own app), so their rules for who may reach them don't apply: only
// reach does.
func (s *Store) CheckPortalReach(ctx context.Context, owner string, members []string, how PortalOrigin) error {
	addrs := append([]string{owner}, members...)
	var ids []string
	for _, a := range addrs {
		lp, ok := s.localpartOf(a)
		if !ok {
			continue
		}
		var id string
		if err := s.Pool.QueryRow(ctx, `SELECT id FROM users WHERE localpart=$1`, lp).Scan(&id); err != nil {
			if errors.Is(err, pgx.ErrNoRows) {
				continue
			}
			return err
		}
		ids = append(ids, id)
	}
	var ownerP partyOf
	var bridged []partyOf
	for i, id := range ids {
		p, err := s.party(ctx, s.Pool, id)
		if err != nil {
			return err
		}
		if i == 0 && p.local() {
			ownerP = p
		}
		if p.local() && p.kind == "person" && p.reach != ReachOpen {
			return ErrReach(displayOf(ctx, s.Pool, id) + "'s account can only talk to " + reachName(p.reach) + ", so it can't be in a bridged chat")
		}
		if p.kind == "bridged" {
			bridged = append(bridged, p)
		}
	}
	if !ownerP.exists {
		return nil
	}
	for _, b := range bridged {
		d, err := s.decide(ctx, s.Pool, ownerP.id, b.id)
		if err != nil {
			return err
		}
		if ownerP.child != nil {
			// A child's bridge brings nobody the guardians haven't approved:
			// CreatePortal holds the chat for them.
			if ownerP.child.firstContact(ownerP.judge(b, ""), "") == Refuse {
				return s.askNow(ctx, s.notAdmitted(ctx, s.Pool, ownerP, b, ownerP.id, false), b.key)
			}
			if ownerP.judge(b, "") != judgeSelf {
				continue
			}
		}
		if d != Allow && !(how == PortalInvited && d == Request) && how != PortalAsked {
			return ErrReach(displayOf(ctx, s.Pool, ownerP.id) + " doesn't accept new chats from people on " + b.bridgeNet + " who aren't on their list")
		}
	}
	return nil
}

// DecideXMPP says what happens when someone on another XMPP server (bare JID
// addr) reaches local person localID: blocks, reach and contact rules.
func (s *Store) DecideXMPP(ctx context.Context, localID, addr, domain string) (Decision, error) {
	addr = strings.ToLower(addr)
	if id, err := remoteID(ctx, s.Pool, remoteKey(NetworkXMPP, addr)); err != nil {
		return Refuse, err
	} else if id != "" {
		return s.decide(ctx, s.Pool, localID, id)
	}
	me, err := s.party(ctx, s.Pool, localID)
	if err != nil || !me.exists || !me.local() || me.kind != "person" {
		return Refuse, err
	}
	v := me.judge(partyOf{key: remoteKey(NetworkXMPP, addr), kind: "person", domain: domain, network: NetworkXMPP, trust: TrustOpen, exists: true}, "")
	if v == judgeRefuse {
		return Refuse, nil
	}
	var blocked bool
	if err := s.Pool.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM xmpp_blocks WHERE user_id=$1 AND jid IN ($2, $3))`, localID, addr, domain).Scan(&blocked); err != nil || blocked {
		return Refuse, err
	}
	if me.child != nil && v != judgeSelf {
		return me.child.firstContact(v, ""), nil
	}
	return s.decideRules(ctx, s.Pool, localID, NetworkXMPP, addr, domain, false, "", "")
}

// --- external links serve the household (spec §6.11) ---

// ErrRelay is the error a household member gets for a change §6.11 forbids.
// External callers get the path's own missing-user or missing-room answer.
func ErrRelay(msg string) *herr.Error {
	return &herr.Error{Code: herr.Forbidden, HTTP: 403, Message: msg}
}

// ExternalRelayAllowed reports whether conversation convID, as it stands in
// q, obeys spec §6.11: external links (HFCP federation, XMPP server to
// server, bridges, components, gateways) serve only the household. Call it
// inside the transaction, after the change (a new conversation, a member
// added, an owner leaving), and refuse the change when it says false.
//
// External parties are people on other servers or networks (users.domain
// set) and bridged people (kind bridged). Allowed:
//   - a conversation with no external party;
//   - hosted here: a direct conversation of one local person (kind person)
//     with one external party, or a group whose current owners include a
//     local person, unheld or with a pending request (an invitation they
//     haven't answered; declined or refused doesn't count). That group may
//     hold several external parties;
//   - a replica (hosted elsewhere) whose members from this server are all
//     local people: never a bridged person, bot or bridge user of ours.
func (s *Store) ExternalRelayAllowed(ctx context.Context, q querier, convID string) (bool, error) {
	var typ string
	var host *string
	err := q.QueryRow(ctx, `SELECT type, host FROM conversations WHERE id=$1`, convID).Scan(&typ, &host)
	if errors.Is(err, pgx.ErrNoRows) {
		return true, nil
	}
	if err != nil {
		return false, err
	}
	rows, err := q.Query(ctx, `SELECT u.domain IS NOT NULL, u.kind, mb.role, mb.hold IS NULL OR mb.hold = 'request' FROM members mb JOIN users u ON u.id = mb.user_id
		WHERE mb.conv_id=$1 AND mb.left_seq IS NULL`, convID)
	if err != nil {
		return false, err
	}
	type mem struct {
		remote     bool
		kind, role string
		unheld     bool
	}
	ms, err := pgx.CollectRows(rows, func(r pgx.CollectableRow) (mem, error) {
		var m mem
		err := r.Scan(&m.remote, &m.kind, &m.role, &m.unheld)
		return m, err
	})
	if err != nil {
		return false, err
	}
	external, persons, localOwner := 0, 0, false
	for _, m := range ms {
		switch {
		case m.remote || m.kind == "bridged":
			external++
			if host != nil && !m.remote {
				return false, nil // our bridged people stay in conversations hosted here
			}
		case m.kind == "person":
			persons++
			if m.role == "owner" && m.unheld {
				localOwner = true
			}
		default: // a bot or a bridge's own user
			if host != nil {
				return false, nil
			}
		}
	}
	switch {
	case external == 0 || host != nil:
		return true, nil
	case typ == "direct":
		return external == 1 && persons == 1, nil
	}
	return localOwner, nil
}

// checkRelay is ExternalRelayAllowed as an error: generic (the caller is
// external) answers like a missing user, else ErrRelay names the rule.
func (s *Store) checkRelay(ctx context.Context, q querier, convID string, generic bool, what string) error {
	ok, err := s.ExternalRelayAllowed(ctx, q, convID)
	if err != nil || ok {
		return err
	}
	if generic {
		return herr.NotFoundf(what)
	}
	return ErrRelay("this server carries conversations with people on other servers and networks only for its own people: " +
		"a direct chat needs someone from this server, and a group with people from outside needs an owner from this server")
}

// plainOrXMPP is the row key a plain qualified address means: the HFCP
// person if there is one, else an XMPP contact of that address, else the
// plain key (unknown).
func plainOrXMPP(ctx context.Context, q querier, key string) (string, error) {
	var out string
	err := q.QueryRow(ctx, `SELECT localpart FROM users WHERE localpart = ANY($1)
		ORDER BY (localpart LIKE 'xmpp:%') LIMIT 1`, []string{key, remoteKey(NetworkXMPP, key)}).Scan(&out)
	if errors.Is(err, pgx.ErrNoRows) {
		return key, nil
	}
	return out, err
}
