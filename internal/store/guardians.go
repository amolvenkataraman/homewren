// SPDX-License-Identifier: AGPL-3.0-or-later

package store

// What guardians do and see, and what a child sees of it (spec §6.13).
// Nothing here gives a guardian the text of a message: who a child may talk
// to is one thing, what is said is another.

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"homewren/internal/herr"
	"homewren/internal/ids"
)

// Person is someone in a child's settings.
type Person struct {
	Addr        string `json:"addr"`
	DisplayName string `json:"display_name"`
	Network     string `json:"network,omitempty"`
}

// ChildPerson is someone the guardians decided about.
type ChildPerson struct {
	Person
	State     string     `json:"state"`
	Always    bool       `json:"always,omitempty"`
	Trusted   bool       `json:"trusted,omitempty"`
	AskedBy   *Person    `json:"asked_by,omitempty"`
	DecidedBy *Person    `json:"decided_by,omitempty"`
	At        *time.Time `json:"at,omitempty"` // when a guardian decided
}

// ChildGroup is a group the guardians decided about.
type ChildGroup struct {
	Conv  string  `json:"conv"`
	Title *string `json:"title"`
	State string  `json:"state"`
}

// ChildLog is one change to a child's settings, as the child sees it too.
type ChildLog struct {
	At   time.Time       `json:"at"`
	By   *Person         `json:"by"`
	What string          `json:"what"`
	Data json.RawMessage `json:"data"`
}

// QuietState is quiet hours as they are now.
type QuietState struct {
	Hours    *Quiet     `json:"hours"`
	TimeZone string     `json:"time_zone"`
	Now      bool       `json:"now"`
	Until    *time.Time `json:"until,omitempty"`     // when they end, while now
	OffUntil *time.Time `json:"off_until,omitempty"` // lifted by a guardian until then
}

// Child is a child's account as its guardians and the child see it. Both
// read the same object, except that the child's leaves out strangers (only
// counted) and what the guardians noted about them.
type Child struct {
	Addr        string        `json:"addr"`
	DisplayName string        `json:"display_name"`
	AvatarURL   string        `json:"avatar_url,omitempty"`
	Stage       string        `json:"stage"`
	Rules       ChildRules    `json:"rules"`
	Quiet       QuietState    `json:"quiet"`
	Guardians   []Person      `json:"guardians"`
	Mine        bool          `json:"mine"` // the viewer is one of them
	People      []ChildPerson `json:"people"`
	Groups      []ChildGroup  `json:"groups"`
	Waiting     int           `json:"waiting"` // questions the guardians haven't answered
	TrustAsks   []TrustAsk    `json:"trust_asks,omitempty"`
	// The last trusted adult a guardian or admin removed, until there is a
	// new one: the child is always told who did it, and when.
	TrustRemoved *TrustRemoved `json:"trust_removed,omitempty"`
	Log          []ChildLog    `json:"log"`
}

// TrustAsk is someone the child asked for as their trusted adult.
type TrustAsk struct {
	Person
	Network string `json:"network"`
	State   string `json:"state"` // asked | later
}

// TrustRemoved says who took a trusted adult away, and when.
type TrustRemoved struct {
	Person
	By *Person   `json:"by"`
	At time.Time `json:"at"`
}

// Approval is one question for a child's guardians: who, never what was
// written, how much or when.
type Approval struct {
	Child   Person        `json:"child"`
	Kind    string        `json:"kind"` // person | group | paused | trusted
	Conv    string        `json:"conv,omitempty"`
	Title   *string       `json:"title,omitempty"`
	People  []RequestFrom `json:"people"`             // who has to be approved
	AskedBy *Person       `json:"asked_by,omitempty"` // someone here who asked; absent: they wrote themselves
	at      time.Time     // only to sort by
}

// maySee: a child's guardian, or an admin (who can read everything anyway).
func (s *Store) guardianFor(ctx context.Context, viewer User, childAddr string) (childID, addr string, mine bool, err error) {
	lp, _ := s.localpartOf(childAddr)
	var admin bool
	err = s.Pool.QueryRow(ctx, `SELECT c.user_id, u.localpart, EXISTS (SELECT 1 FROM guardians g WHERE g.child_id = c.user_id AND g.guardian_id = $2),
		(SELECT admin FROM users WHERE id=$2) FROM children c JOIN users u ON u.id = c.user_id WHERE u.localpart=$1`, lp, viewer.ID).
		Scan(&childID, &addr, &mine, &admin)
	if errors.Is(err, pgx.ErrNoRows) || err == nil && !mine && !admin {
		return "", "", false, herr.NotFoundf("no such child")
	}
	return childID, addr, mine, err
}

func personOf(ctx context.Context, q querier, id *string) *Person {
	if id == nil || *id == "" {
		return nil
	}
	var p Person
	if q.QueryRow(ctx, `SELECT localpart, coalesce(nullif(display_name, ''), localpart) FROM users WHERE id=$1`, *id).Scan(&p.Addr, &p.DisplayName) != nil {
		return nil
	}
	return &p
}

// writeLog adds to a child's log: what changed, for the child to read too.
func writeLog(ctx context.Context, tx pgx.Tx, childID, by, what string, data any) error {
	raw, err := json.Marshal(data)
	if err != nil {
		return err
	}
	if _, err := tx.Exec(ctx, `INSERT INTO child_log (child_id, by_user, what, data) VALUES ($1, $2, $3, $4)`, childID, by, what, raw); err != nil {
		return err
	}
	_, err = tx.Exec(ctx, `DELETE FROM child_log WHERE child_id=$1 AND what <> 'untrusted' AND id NOT IN (SELECT id FROM child_log WHERE child_id=$1 ORDER BY id DESC LIMIT 200)`, childID)
	return err
}

// policyTx changes a child's policy: fn runs with the policy's row locked,
// so nobody joins a conversation under the old one (childPolicyOf). Then
// the conversations follow (settleChild), and everyone's devices hear.
func (s *Store) policyTx(ctx context.Context, childID, addr string, fn func(tx pgx.Tx) error) error {
	err := s.inTx(ctx, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, `SELECT 1 FROM children WHERE user_id=$1 FOR UPDATE`, childID); err != nil {
			return err
		}
		if err := fn(tx); err != nil {
			return err
		}
		return s.loadKids(ctx, tx)
	})
	if rerr := s.loadKids(ctx, s.Pool); err == nil {
		err = rerr
	}
	if err != nil {
		return err
	}
	ctx = context.WithoutCancel(ctx)
	if err := s.settleAndWake(ctx, childID); err != nil {
		return err
	}
	return s.childUpdated(ctx, childID, addr)
}

// childUpdated tells the child's and the guardians' devices to read the
// settings again: child.updated.
func (s *Store) childUpdated(ctx context.Context, childID, addr string) error {
	var who []string
	err := s.inTx(ctx, func(tx pgx.Tx) error {
		ids, _, err := s.guardianIDs(ctx, tx, childID)
		if err != nil {
			return err
		}
		who = append(ids, childID)
		for _, id := range who {
			if _, err := appendEvent(ctx, tx, nil, &id, "child.updated", map[string]string{"child": addr}); err != nil {
				return err
			}
		}
		return nil
	})
	if fn := s.childChanged.Load(); err == nil && fn != nil {
		(*fn)(who)
	}
	return err
}

// ChildInput is PUT /children/{addr}: an admin marks an account as a
// child's, or changes who its guardians are.
type ChildInput struct {
	Stage     string   `json:"stage"`
	Guardians []string `json:"guardians"`
	TimeZone  string   `json:"time_zone"` // the guardian's device's; kept when the household has none yet
}

// MarkChild makes an account a child's, or changes its stage and guardians.
func (s *Store) MarkChild(ctx context.Context, admin User, childAddr string, in ChildInput) error {
	rules, quiet, ok := stageDefaults(in.Stage)
	if !ok {
		return herr.BadRequestf("stage is family, approved, groups or near_adult")
	}
	if len(in.Guardians) == 0 || len(in.Guardians) > maxGuardian {
		return herr.BadRequestf("a child's account has 1 to 6 guardians")
	}
	lp, _ := s.localpartOf(childAddr)
	child, err := s.LocalPerson(ctx, lp)
	if err != nil {
		return err
	}
	if ok, err := s.IsAdmin(ctx, child.ID); err != nil {
		return err
	} else if ok {
		return herr.BadRequestf("an admin's account can't be a child's")
	}
	gs := map[string]User{}
	for _, a := range in.Guardians {
		glp, _ := s.localpartOf(a)
		g, err := s.LocalPerson(ctx, glp)
		if err != nil {
			return herr.BadRequestf("a guardian is someone on this server: " + a)
		}
		if g.ID == child.ID || s.isChild(g.ID) {
			return herr.BadRequestf(a + " can't be a guardian")
		}
		gs[g.ID] = g
	}
	var guards bool
	if err := s.Pool.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM guardians WHERE guardian_id=$1)`, child.ID).Scan(&guards); err != nil {
		return err
	} else if guards {
		return herr.BadRequestf(child.DisplayName + " is a guardian")
	}
	if err := s.keepTimeZone(ctx, in.TimeZone); err != nil {
		return err
	}
	q, err := parseQuiet(quiet)
	if err != nil {
		return err
	}
	return s.policyTx(ctx, child.ID, child.Addr, func(tx pgx.Tx) error {
		tag, err := tx.Exec(ctx, `INSERT INTO children (user_id, stage, new_people, group_people, paired, links, calls, files, quiet_from, quiet_to, prior_reach)
			SELECT id, $2, $3, $4, $5, $6, $7, $8, $9, $10, reach FROM users WHERE id=$1 ON CONFLICT DO NOTHING`,
			child.ID, in.Stage, rules.NewPeople, rules.GroupPeople, rules.Paired, rules.Links, rules.Calls, rules.Files, q.from, q.to)
		if err != nil {
			return err
		}
		if tag.RowsAffected() > 0 {
			// From now on the policy is their reach.
			if _, err := tx.Exec(ctx, `UPDATE users SET reach='open' WHERE id=$1`, child.ID); err != nil {
				return err
			}
			if err := writeLog(ctx, tx, child.ID, admin.ID, "marked", map[string]any{"stage": in.Stage}); err != nil {
				return err
			}
		} else if err := s.setStage(ctx, tx, child.ID, admin.ID, in.Stage); err != nil {
			return err
		}
		rows, err := tx.Query(ctx, `DELETE FROM guardians WHERE child_id=$1 RETURNING guardian_id`, child.ID)
		if err != nil {
			return err
		}
		old, err := pgx.CollectRows(rows, pgx.RowTo[string])
		if err != nil {
			return err
		}
		names, same := []string{}, len(old) == len(gs)
		for id, g := range gs {
			if _, err := tx.Exec(ctx, `INSERT INTO guardians (child_id, guardian_id) VALUES ($1, $2)`, child.ID, id); err != nil {
				return err
			}
			same = same && slices.Contains(old, id)
			names = append(names, orName(g))
		}
		if same {
			return nil
		}
		slices.Sort(names)
		return writeLog(ctx, tx, child.ID, admin.ID, "guardians", map[string]any{"names": names})
	})
}

func orName(u User) string {
	if u.DisplayName != "" {
		return u.DisplayName
	}
	return u.Addr
}

// keepTimeZone sets the household's time zone when it has none yet.
func (s *Store) keepTimeZone(ctx context.Context, z string) error {
	if z == "" || s.Settings().TimeZone != "" {
		return nil
	}
	_, err := s.UpdateSettings(ctx, SettingsUpdate{TimeZone: &z})
	return err
}

// setStage applies a stage's defaults. Quiet hours change with it only
// while they are still the old stage's: a guardian's own stay.
func (s *Store) setStage(ctx context.Context, tx pgx.Tx, childID, by, stage string) error {
	var old string
	var q quietHours
	if err := tx.QueryRow(ctx, `SELECT stage, quiet_from, quiet_to, weekend_from, weekend_to FROM children WHERE user_id=$1`, childID).
		Scan(&old, &q.from, &q.to, &q.wfrom, &q.wto); err != nil || old == stage {
		return err
	}
	rules, quiet, ok := stageDefaults(stage)
	if !ok {
		return herr.BadRequestf("stage is family, approved, groups or near_adult")
	}
	if _, err := tx.Exec(ctx, `UPDATE children SET stage=$2, new_people=$3, group_people=$4, paired=$5, links=$6, calls=$7, files=$8 WHERE user_id=$1`,
		childID, stage, rules.NewPeople, rules.GroupPeople, rules.Paired, rules.Links, rules.Calls, rules.Files); err != nil {
		return err
	}
	if _, was, _ := stageDefaults(old); sameQuiet(was, q.show()) {
		if err := setQuiet(ctx, tx, childID, quiet); err != nil {
			return err
		}
	}
	return writeLog(ctx, tx, childID, by, "stage", map[string]any{"stage": stage})
}

func sameQuiet(a, b *Quiet) bool {
	if a == nil || b == nil {
		return a == b
	}
	if (a.Weekend == nil) != (b.Weekend == nil) || a.Weekend != nil && *a.Weekend != *b.Weekend {
		return false
	}
	return a.From == b.From && a.To == b.To
}

func setQuiet(ctx context.Context, tx pgx.Tx, childID string, in *Quiet) error {
	q, err := parseQuiet(in)
	if err != nil {
		return err
	}
	_, err = tx.Exec(ctx, `UPDATE children SET quiet_from=$2, quiet_to=$3, weekend_from=$4, weekend_to=$5, quiet_off_until=NULL WHERE user_id=$1`,
		childID, q.from, q.to, q.wfrom, q.wto)
	return err
}

// ChildUpdate is PATCH /children/{addr}: only what is given changes.
type ChildUpdate struct {
	Stage       *string         `json:"stage"`
	NewPeople   *string         `json:"new_people"`
	GroupPeople *bool           `json:"group_people"`
	Paired      *bool           `json:"paired"`
	Links       *bool           `json:"links"`
	Calls       *string         `json:"calls"`
	Files       *string         `json:"files"`
	Quiet       json.RawMessage `json:"quiet"`   // hours, or null for none
	StayUp      *bool           `json:"stay_up"` // lift quiet hours until tonight's end
	TimeZone    string          `json:"time_zone"`
}

// UpdateChild is a guardian (or an admin) changing a child's settings.
func (s *Store) UpdateChild(ctx context.Context, by User, childAddr string, u ChildUpdate) error {
	id, addr, _, err := s.guardianFor(ctx, by, childAddr)
	if err != nil {
		return err
	}
	if u.NewPeople != nil && !slices.Contains([]string{NewNobody, NewGuardians, NewChild}, *u.NewPeople) {
		return herr.BadRequestf("new_people is nobody, guardians or child")
	}
	if u.Calls != nil && !slices.Contains([]string{CallsEveryone, CallsClose, CallsOff}, *u.Calls) {
		return herr.BadRequestf("calls is everyone, close or off")
	}
	if u.Files != nil && !slices.Contains([]string{CallsEveryone, CallsClose, CallsOff}, *u.Files) {
		return herr.BadRequestf("files is everyone, close or off")
	}
	if err := s.keepTimeZone(ctx, u.TimeZone); err != nil {
		return err
	}
	return s.policyTx(ctx, id, addr, func(tx pgx.Tx) error {
		if u.Stage != nil {
			if err := s.setStage(ctx, tx, id, by.ID, *u.Stage); err != nil {
				return err
			}
		}
		if u.NewPeople != nil || u.GroupPeople != nil || u.Paired != nil || u.Links != nil || u.Calls != nil || u.Files != nil {
			tag, err := tx.Exec(ctx, `UPDATE children SET new_people=coalesce($2, new_people), group_people=coalesce($3, group_people),
				paired=coalesce($4, paired), links=coalesce($5, links), calls=coalesce($6, calls), files=coalesce($7, files)
				WHERE user_id=$1 AND (new_people, group_people, paired, links, calls, files) IS DISTINCT FROM
				(coalesce($2, new_people), coalesce($3, group_people), coalesce($4, paired), coalesce($5, links), coalesce($6, calls), coalesce($7, files))`,
				id, u.NewPeople, u.GroupPeople, u.Paired, u.Links, u.Calls, u.Files)
			if err != nil {
				return err
			}
			if tag.RowsAffected() > 0 {
				data := map[string]any{}
				for k, v := range map[string]*bool{"group_people": u.GroupPeople, "paired": u.Paired, "links": u.Links} {
					if v != nil {
						data[k] = *v
					}
				}
				if u.NewPeople != nil {
					data["new_people"] = *u.NewPeople
				}
				if u.Calls != nil {
					data["calls"] = *u.Calls
				}
				if u.Files != nil {
					data["files"] = *u.Files
				}
				if err := writeLog(ctx, tx, id, by.ID, "rules", data); err != nil {
					return err
				}
			}
		}
		if len(u.Quiet) > 0 {
			var q *Quiet
			if err := json.Unmarshal(u.Quiet, &q); err != nil {
				return herr.BadRequestf(`quiet is {"from": "21:00", "to": "07:00"} or null`)
			}
			if err := setQuiet(ctx, tx, id, q); err != nil {
				return err
			}
			if err := writeLog(ctx, tx, id, by.ID, "quiet", map[string]any{"quiet": q}); err != nil {
				return err
			}
		}
		if u.StayUp != nil {
			c, err := s.childPolicyOf(ctx, tx, id)
			if err != nil {
				return err
			}
			var until *time.Time
			if *u.StayUp {
				end, ok := c.quiet.coming(time.Now().In(s.Location()))
				if !ok {
					return herr.BadRequestf("there are no quiet hours to lift")
				}
				until = &end
			}
			if _, err := tx.Exec(ctx, `UPDATE children SET quiet_off_until=$2 WHERE user_id=$1`, id, until); err != nil {
				return err
			}
			return writeLog(ctx, tx, id, by.ID, "stay_up", map[string]any{"on": *u.StayUp})
		}
		return nil
	})
}

// UnmarkChild ends a child's account: from now on it is an ordinary one,
// with the reach it had before. What the guardians decided about people is
// forgotten, except the trusted adults.
func (s *Store) UnmarkChild(ctx context.Context, by User, childAddr string) error {
	id, addr, _, err := s.guardianFor(ctx, by, childAddr)
	if err != nil {
		return err
	}
	guards, _, err := s.guardianIDs(ctx, s.Pool, id)
	if err != nil {
		return err
	}
	var prior string
	err = s.policyTx(ctx, id, addr, func(tx pgx.Tx) error {
		if err := tx.QueryRow(ctx, `DELETE FROM children WHERE user_id=$1 RETURNING prior_reach`, id).Scan(&prior); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `DELETE FROM child_people WHERE child_id=$1 AND NOT trusted`, id); err != nil {
			return err
		}
		return writeLog(ctx, tx, id, by.ID, "unmarked", struct{}{})
	})
	if err != nil {
		return err
	}
	if prior != ReachOpen {
		var wake []string
		if err := s.inTx(ctx, func(tx pgx.Tx) error {
			_, wake, err = s.SetReach(ctx, tx, id, prior)
			return err
		}); err != nil {
			return err
		}
		if fn := s.convsUpdated.Load(); fn != nil && *fn != nil {
			(*fn)(wake)
		}
	}
	// The former guardians' pages lose it.
	err = s.inTx(ctx, func(tx pgx.Tx) error {
		for _, g := range guards {
			if _, err := appendEvent(ctx, tx, nil, &g, "child.updated", map[string]string{"child": addr}); err != nil {
				return err
			}
		}
		return nil
	})
	if fn := s.childChanged.Load(); fn != nil {
		(*fn)(guards)
	}
	return err
}

// cleanPerson turns a typed address into a child_people key.
func (s *Store) cleanPerson(ctx context.Context, childID, addr string) (key, name, network string, household bool, err error) {
	addr = strings.TrimSpace(addr)
	if ids.IsBridgedForm(addr) {
		addr = ids.CanonBridged(addr)
	}
	if o, ok := s.partyAt(ctx, addr); ok {
		key, network = childKey(o.key), networkOr(o.net())
		if o.id != "" {
			name = displayOf(ctx, s.Pool, o.id)
		}
		return key, name, network, false, nil
	}
	lp, ok := s.localpartOf(addr)
	if !ok {
		return "", "", "", false, herr.BadRequestf("not an address: " + addr)
	}
	u, err := s.UserByLocalpart(ctx, lp)
	if err != nil || u.ID == childID || s.BridgeOfUser(u.ID) != nil {
		return "", "", "", false, herr.NotFoundf("no such user: " + lp)
	}
	return u.Addr, u.DisplayName, NetworkHFCP, s.BotOf(u.ID) == nil, nil
}

// PersonInput is PUT /children/{addr}/people.
type PersonInput struct {
	Addr    string `json:"addr"`
	State   string `json:"state"`   // approved | later | blocked
	Always  *bool  `json:"always"`  // reachable in quiet hours too
	Trusted bool   `json:"trusted"` // a trusted adult: only RemoveTrusted, or the child, ends that
}

var errTrusted = herr.Forbiddenf("This is a trusted adult. Remove them as the trusted adult first: the child is told.")

// SetChildPerson is a guardian deciding about one person.
func (s *Store) SetChildPerson(ctx context.Context, by User, childAddr string, in PersonInput) error {
	id, addr, _, err := s.guardianFor(ctx, by, childAddr)
	if err != nil {
		return err
	}
	if !slices.Contains([]string{PersonApproved, PersonLater, PersonBlocked}, in.State) {
		return herr.BadRequestf("state is approved, later or blocked")
	}
	key, name, network, household, err := s.cleanPerson(ctx, id, in.Addr)
	if err != nil {
		return err
	}
	if household && in.State != PersonApproved {
		return herr.Forbiddenf("Everyone on this server is the household. An admin decides who has an account.")
	}
	return s.policyTx(ctx, id, addr, func(tx pgx.Tx) error {
		return s.setPerson(ctx, tx, id, by.ID, key, name, network, in)
	})
}

func (s *Store) setPerson(ctx context.Context, tx pgx.Tx, childID, by, key, name, network string, in PersonInput) error {
	var old childPerson
	err := tx.QueryRow(ctx, `SELECT state, always, trusted FROM child_people WHERE child_id=$1 AND addr=$2 FOR UPDATE`, childID, key).Scan(&old.state, &old.always, &old.trusted)
	if err != nil && !errors.Is(err, pgx.ErrNoRows) {
		return err
	}
	if old.trusted {
		if in.State != PersonApproved || in.Always != nil && !*in.Always {
			return errTrusted
		}
		return nil
	}
	always := old.always && in.State == PersonApproved
	if in.Always != nil {
		always = *in.Always && in.State == PersonApproved
	}
	trusted := in.Trusted && in.State == PersonApproved
	if trusted {
		always = true
		var n int
		if err := tx.QueryRow(ctx, `SELECT count(*) FROM child_people WHERE child_id=$1 AND trusted`, childID).Scan(&n); err != nil {
			return err
		}
		if n >= maxTrusted {
			return herr.BadRequestf("a child has at most two trusted adults")
		}
	}
	if old.state == in.State && old.always == always && !trusted {
		return nil
	}
	if _, err := tx.Exec(ctx, `INSERT INTO child_people (child_id, addr, state, name, network, always, trusted, decided_by, decided_at)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, now()) ON CONFLICT (child_id, addr) DO UPDATE SET state=$3,
		name = CASE WHEN $4 = '' THEN child_people.name ELSE $4 END, always=$6, trusted=$7, decided_by=$8, decided_at=now()`,
		childID, key, in.State, name, network, always, trusted, by); err != nil {
		return err
	}
	if trusted {
		if _, err := tx.Exec(ctx, `DELETE FROM child_trust_asks WHERE child_id=$1 AND addr=$2`, childID, key); err != nil {
			return err
		}
	}
	return writeLog(ctx, tx, childID, by, "person", map[string]any{"addr": key, "name": name, "state": in.State, "always": always, "trusted": trusted})
}

// ForgetChildPerson takes back what the guardians said about someone: they
// are new again.
func (s *Store) ForgetChildPerson(ctx context.Context, by User, childAddr, who string) error {
	id, addr, _, err := s.guardianFor(ctx, by, childAddr)
	if err != nil {
		return err
	}
	key := childKey(strings.ToLower(strings.TrimSpace(who)))
	return s.policyTx(ctx, id, addr, func(tx pgx.Tx) error {
		var trusted bool
		var name string
		err := tx.QueryRow(ctx, `DELETE FROM child_people WHERE child_id=$1 AND addr=$2 RETURNING trusted, name`, id, key).Scan(&trusted, &name)
		if errors.Is(err, pgx.ErrNoRows) {
			return nil
		}
		if err == nil && trusted {
			return errTrusted
		}
		if err != nil {
			return err
		}
		return writeLog(ctx, tx, id, by.ID, "person", map[string]any{"addr": key, "name": name, "state": "forgotten"})
	})
}

// DropTrusted is the child saying someone is no longer their trusted adult.
// They stay approved, and the guardians decide about them again.
func (s *Store) DropTrusted(ctx context.Context, child User, who string) error {
	if !s.isChild(child.ID) {
		return herr.NotFoundf("this isn't a child's account")
	}
	key := childKey(strings.ToLower(strings.TrimSpace(who)))
	return s.policyTx(ctx, child.ID, child.Addr, func(tx pgx.Tx) error {
		var name string
		err := tx.QueryRow(ctx, `UPDATE child_people SET trusted=false, always=false WHERE child_id=$1 AND addr=$2 AND trusted RETURNING name`, child.ID, key).Scan(&name)
		if errors.Is(err, pgx.ErrNoRows) {
			return nil
		}
		if err != nil {
			return err
		}
		return writeLog(ctx, tx, child.ID, child.ID, "untrusted", map[string]any{"addr": key, "name": name})
	})
}

// RemoveTrusted is a guardian or admin taking a trusted adult away. It is
// its own act, never a side effect of another setting, and works at once:
// someone from outside is blocked, someone of the household is an ordinary
// member of it again. The child is told who did it and when (TrustRemoved).
func (s *Store) RemoveTrusted(ctx context.Context, by User, childAddr, who string) error {
	id, addr, _, err := s.guardianFor(ctx, by, childAddr)
	if err != nil {
		return err
	}
	key, name, _, household, err := s.cleanPerson(ctx, id, who)
	if err != nil { // an account that is gone, say
		key, name, household = childKey(strings.ToLower(strings.TrimSpace(who))), "", false
	}
	return s.policyTx(ctx, id, addr, func(tx pgx.Tx) error {
		state := PersonBlocked
		if household {
			state = PersonApproved
		}
		var known string
		err := tx.QueryRow(ctx, `UPDATE child_people SET trusted=false, always=false, state=$3, decided_by=$4, decided_at=now()
			WHERE child_id=$1 AND addr=$2 AND trusted RETURNING name`, id, key, state, by.ID).Scan(&known)
		if errors.Is(err, pgx.ErrNoRows) {
			return nil // removed already
		}
		if err != nil {
			return err
		}
		if name == "" {
			name = known
		}
		return writeLog(ctx, tx, id, by.ID, "untrusted", map[string]any{"addr": key, "name": name, "state": state})
	})
}

// AskTrusted is the child asking their guardians for a trusted adult.
func (s *Store) AskTrusted(ctx context.Context, child User, who string) error {
	if !s.isChild(child.ID) {
		return herr.NotFoundf("this isn't a child's account")
	}
	key, name, network, _, err := s.cleanPerson(ctx, child.ID, who)
	if err != nil {
		return err
	}
	return s.inTx(ctx, func(tx pgx.Tx) error {
		c, err := s.childPolicyOf(ctx, tx, child.ID)
		if err != nil || c == nil {
			return err
		}
		switch p := c.people[key]; {
		case p.trusted:
			return nil
		case p.state == PersonBlocked:
			return ErrReach("Your guardians blocked this person.")
		}
		tag, err := tx.Exec(ctx, `INSERT INTO child_trust_asks (child_id, addr, name, network)
			SELECT $1, $2, $3, $4 WHERE (SELECT count(*) FROM child_trust_asks WHERE child_id=$1) < $5
			ON CONFLICT (child_id, addr) DO UPDATE SET asked_at=now(), refused_at=NULL WHERE child_trust_asks.refused_at < now() - $6::interval`,
			child.ID, key, name, network, maxAsks, askAgain)
		if err != nil || tag.RowsAffected() == 0 {
			return err // waiting, or answered today
		}
		return s.approvalNew(ctx, tx, child.ID)
	})
}

// decideTrusted answers AskTrusted.
func (s *Store) decideTrusted(ctx context.Context, by User, in DecisionInput) error {
	id, addr, _, err := s.guardianFor(ctx, by, in.Child)
	if err != nil {
		return err
	}
	key, name, network, _, err := s.cleanPerson(ctx, id, in.Addr)
	if err != nil {
		return err
	}
	if in.Decision == "block" {
		return herr.BadRequestf("answer approve or later")
	}
	return s.policyTx(ctx, id, addr, func(tx pgx.Tx) error {
		var open bool
		err := tx.QueryRow(ctx, `SELECT refused_at IS NULL FROM child_trust_asks WHERE child_id=$1 AND addr=$2 FOR UPDATE`, id, key).Scan(&open)
		if errors.Is(err, pgx.ErrNoRows) || err == nil && !open {
			return nil // answered already
		}
		if err != nil {
			return err
		}
		if in.Decision == "approve" {
			return s.setPerson(ctx, tx, id, by.ID, key, name, network, PersonInput{State: PersonApproved, Trusted: true})
		}
		if _, err := tx.Exec(ctx, `UPDATE child_trust_asks SET refused_at=now() WHERE child_id=$1 AND addr=$2`, id, key); err != nil {
			return err
		}
		return writeLog(ctx, tx, id, by.ID, "trust_later", map[string]any{"addr": key, "name": name})
	})
}

// DecisionInput is POST /approvals: a guardian's answer about a person
// (addr) or a conversation that waits (conv).
type DecisionInput struct {
	Child    string `json:"child"`
	Addr     string `json:"addr"`
	Conv     string `json:"conv"`
	Kind     string `json:"kind"`     // "trusted": the child asked for them as their trusted adult
	Decision string `json:"decision"` // approve | later | block
}

// Decide answers an approval. Answering again changes nothing.
func (s *Store) DecideApproval(ctx context.Context, by User, in DecisionInput) error {
	state := map[string]string{"approve": PersonApproved, "later": PersonLater, "block": PersonBlocked}[in.Decision]
	if state == "" {
		return herr.BadRequestf("decision is approve, later or block")
	}
	if in.Kind == "trusted" {
		return s.decideTrusted(ctx, by, in)
	}
	if in.Conv == "" {
		return s.SetChildPerson(ctx, by, in.Child, PersonInput{Addr: in.Addr, State: state})
	}
	id, addr, _, err := s.guardianFor(ctx, by, in.Child)
	if err != nil {
		return err
	}
	return s.policyTx(ctx, id, addr, func(tx pgx.Tx) error {
		var typ string
		var title, heldBy *string
		err := tx.QueryRow(ctx, `SELECT c.type, c.title, mb.held_by FROM members mb JOIN conversations c ON c.id = mb.conv_id
			WHERE mb.conv_id=$1 AND mb.user_id=$2 AND mb.left_seq IS NULL AND mb.guarded IS NOT NULL`, in.Conv, id).Scan(&typ, &title, &heldBy)
		if errors.Is(err, pgx.ErrNoRows) {
			return herr.NotFoundf("no such approval")
		}
		if err != nil {
			return err
		}
		me, err := s.party(ctx, tx, id)
		if err != nil {
			return err
		}
		waiting, err := s.waitingFor(ctx, tx, me, in.Conv)
		if err != nil {
			return err
		}
		if typ == "group" {
			if _, err := tx.Exec(ctx, `INSERT INTO child_groups (child_id, conv_id, state, decided_by) VALUES ($1, $2, $3, $4)
				ON CONFLICT (child_id, conv_id) DO UPDATE SET state=$3, decided_by=$4, decided_at=now()`, id, in.Conv, state, by.ID); err != nil {
				return err
			}
			if err := writeLog(ctx, tx, id, by.ID, "group", map[string]any{"conv": in.Conv, "title": title, "state": state}); err != nil {
				return err
			}
		}
		for _, o := range waiting {
			// Approving a group approves its people, or it couldn't open; a
			// room on another network is approved as a whole. "Not now" is
			// about the group; "block" is also about who brought it.
			if typ == "group" && (state == PersonLater || state == PersonBlocked && (heldBy == nil || *heldBy != o.id) || o.kind == "bridged" && state == PersonApproved) {
				continue
			}
			if err := s.setPerson(ctx, tx, id, by.ID, childKey(o.key), displayOf(ctx, tx, o.id), networkOr(o.net()), PersonInput{State: state}); err != nil {
				return err
			}
		}
		return nil
	})
}

// waitingFor lists who in a conversation still needs a guardian's yes.
func (s *Store) waitingFor(ctx context.Context, q querier, me partyOf, convID string) ([]partyOf, error) {
	rows, err := q.Query(ctx, `SELECT o.user_id FROM members o JOIN users u ON u.id = o.user_id
		WHERE o.conv_id=$1 AND o.left_seq IS NULL AND o.user_id <> $2 AND (u.domain IS NOT NULL OR u.kind <> 'person') ORDER BY u.localpart`, convID, me.id)
	if err != nil {
		return nil, err
	}
	list, err := pgx.CollectRows(rows, pgx.RowTo[string])
	if err != nil {
		return nil, err
	}
	var out []partyOf
	for _, id := range list {
		o, err := s.party(ctx, q, id)
		if err != nil {
			return nil, err
		}
		if me.judge(o, "") == judgeAsk {
			out = append(out, o)
		}
	}
	return out, nil
}

// --- reading ---

// Children lists the children the viewer is a guardian of; for an admin,
// every child on the server (mine says which are theirs).
func (s *Store) Children(ctx context.Context, viewer User) ([]*Child, error) {
	rows, err := s.Pool.Query(ctx, `SELECT c.user_id FROM children c JOIN users u ON u.id = c.user_id
		WHERE EXISTS (SELECT 1 FROM guardians g WHERE g.child_id = c.user_id AND g.guardian_id = $1) OR (SELECT admin FROM users WHERE id=$1)
		ORDER BY lower(coalesce(nullif(u.display_name, ''), u.localpart))`, viewer.ID)
	if err != nil {
		return nil, err
	}
	list, err := pgx.CollectRows(rows, pgx.RowTo[string])
	if err != nil {
		return nil, err
	}
	out := []*Child{}
	for _, id := range list {
		c, err := s.childView(ctx, id, viewer.ID)
		if err != nil {
			return nil, err
		}
		if c != nil {
			out = append(out, c)
		}
	}
	return out, nil
}

// MyChild is a child's own page: the same settings their guardians see. Of
// strangers it says only how many wait: a name is already a message.
func (s *Store) MyChild(ctx context.Context, me User) (*Child, error) {
	c, err := s.childView(ctx, me.ID, me.ID)
	if err != nil {
		return nil, err
	}
	if c == nil {
		return nil, herr.NotFoundf("this isn't a child's account")
	}
	mine := c.People[:0]
	known := map[string]bool{}
	for _, p := range c.People {
		if p.State == PersonApproved || p.AskedBy != nil && p.AskedBy.Addr == me.Addr {
			mine = append(mine, p)
			known[p.Addr] = true
		}
	}
	c.People = mine
	groups := c.Groups[:0]
	for _, g := range c.Groups {
		if g.State == PersonApproved {
			groups = append(groups, g)
		}
	}
	c.Groups = groups
	for i, l := range c.Log {
		var d map[string]any
		if (l.What != "person" && l.What != "group") || json.Unmarshal(l.Data, &d) != nil || d["state"] == PersonApproved {
			continue
		}
		if a, _ := d["addr"].(string); a != "" && known[a] {
			continue
		}
		c.Log[i].Data, _ = json.Marshal(map[string]any{"state": d["state"]}) // someone the child never saw
	}
	return c, nil
}

func (s *Store) childView(ctx context.Context, id, viewerID string) (*Child, error) {
	c := &Child{Guardians: []Person{}, People: []ChildPerson{}, Groups: []ChildGroup{}, Log: []ChildLog{}}
	me, err := s.party(ctx, s.Pool, id)
	if err != nil || me.child == nil {
		return nil, err
	}
	p := me.child
	var avatar *string
	if err := s.Pool.QueryRow(ctx, `SELECT localpart, coalesce(nullif(display_name, ''), localpart), avatar FROM users WHERE id=$1`, id).Scan(&c.Addr, &c.DisplayName, &avatar); err != nil {
		return nil, err
	}
	c.AvatarURL = s.AvatarURL(avatar, viewerID)
	c.Stage, c.Rules = p.stage, p.ChildRules
	now := time.Now().In(s.Location())
	c.Quiet = QuietState{Hours: p.quiet.show(), TimeZone: s.Location().String()}
	if until, quiet := p.quiet.now(now); quiet {
		u := until.UTC()
		c.Quiet.Now, c.Quiet.Until = true, &u
	}
	if o := p.quiet.offUntil; o != nil && o.After(now) {
		u := o.UTC()
		c.Quiet.OffUntil = &u
	}
	rows, err := s.Pool.Query(ctx, `SELECT u.id, u.localpart, coalesce(nullif(u.display_name, ''), u.localpart) FROM guardians g JOIN users u ON u.id = g.guardian_id
		WHERE g.child_id=$1 ORDER BY 3`, id)
	if err != nil {
		return nil, err
	}
	var gid string
	var g Person
	if _, err = pgx.ForEachRow(rows, []any{&gid, &g.Addr, &g.DisplayName}, func() error {
		c.Guardians = append(c.Guardians, g)
		c.Mine = c.Mine || gid == viewerID
		return nil
	}); err != nil {
		return nil, err
	}
	type prow struct {
		ChildPerson
		asked, decided *string
	}
	if rows, err = s.Pool.Query(ctx, `SELECT addr, name, network, state, always, trusted, asked_by, decided_by, decided_at FROM child_people
		WHERE child_id=$1 ORDER BY trusted DESC, lower(coalesce(nullif(name, ''), addr))`, id); err != nil {
		return nil, err
	}
	people, err := pgx.CollectRows(rows, func(r pgx.CollectableRow) (prow, error) {
		var x prow
		err := r.Scan(&x.Addr, &x.DisplayName, &x.Network, &x.State, &x.Always, &x.Trusted, &x.asked, &x.decided, &x.At)
		return x, err
	})
	if err != nil {
		return nil, err
	}
	names := map[string]string{}
	for _, x := range people {
		x.AskedBy, x.DecidedBy = personOf(ctx, s.Pool, x.asked), personOf(ctx, s.Pool, x.decided)
		if x.DisplayName == "" { // approved before this server knew them
			if o, ok := s.partyAt(ctx, x.Addr); ok && o.id != "" {
				x.DisplayName = displayOf(ctx, s.Pool, o.id)
			}
		}
		names[x.Addr] = x.DisplayName
		c.People = append(c.People, x.ChildPerson)
	}
	if rows, err = s.Pool.Query(ctx, `SELECT g.conv_id, c.title, g.state FROM child_groups g JOIN conversations c ON c.id = g.conv_id
		WHERE g.child_id=$1 AND c.type='group' ORDER BY lower(coalesce(c.title, ''))`, id); err != nil {
		return nil, err
	}
	if c.Groups, err = pgx.CollectRows(rows, func(r pgx.CollectableRow) (ChildGroup, error) {
		var x ChildGroup
		err := r.Scan(&x.Conv, &x.Title, &x.State)
		return x, err
	}); err != nil {
		return nil, err
	}
	if c.Groups == nil {
		c.Groups = []ChildGroup{}
	}
	type lrow struct {
		ChildLog
		by *string
	}
	if rows, err = s.Pool.Query(ctx, `SELECT at, by_user, what, data FROM child_log WHERE child_id=$1 ORDER BY id DESC LIMIT 50`, id); err != nil {
		return nil, err
	}
	log, err := pgx.CollectRows(rows, func(r pgx.CollectableRow) (lrow, error) {
		var x lrow
		err := r.Scan(&x.At, &x.by, &x.What, &x.Data)
		x.At = x.At.UTC()
		return x, err
	})
	if err != nil {
		return nil, err
	}
	for _, l := range log {
		l.By = personOf(ctx, s.Pool, l.by)
		var d map[string]any
		if l.What != "group" && json.Unmarshal(l.Data, &d) == nil && d["name"] == "" {
			if a, _ := d["addr"].(string); names[a] != "" {
				d["name"] = names[a]
				l.Data, _ = json.Marshal(d)
			}
		}
		c.Log = append(c.Log, l.ChildLog)
	}
	if err := s.trustView(ctx, id, c, names); err != nil {
		return nil, err
	}
	list, err := s.approvalsOf(ctx, id)
	c.Waiting = len(list)
	return c, err
}

// trustView fills in what the child asked for and what was taken away.
func (s *Store) trustView(ctx context.Context, id string, c *Child, names map[string]string) error {
	rows, err := s.Pool.Query(ctx, `SELECT addr, name, network, CASE WHEN refused_at IS NULL THEN 'asked' ELSE 'later' END FROM child_trust_asks WHERE child_id=$1 ORDER BY asked_at DESC`, id)
	if err != nil {
		return err
	}
	if c.TrustAsks, err = pgx.CollectRows(rows, func(r pgx.CollectableRow) (TrustAsk, error) {
		var x TrustAsk
		err := r.Scan(&x.Addr, &x.DisplayName, &x.Network, &x.State)
		return x, err
	}); err != nil {
		return err
	}
	var t TrustRemoved
	var by *string
	err = s.Pool.QueryRow(ctx, `SELECT coalesce(l.data->>'addr', ''), coalesce(l.data->>'name', ''), l.by_user, l.at FROM child_log l
		WHERE l.child_id=$1 AND l.what='untrusted' AND l.by_user IS DISTINCT FROM $1
		AND NOT EXISTS (SELECT 1 FROM child_log n WHERE n.child_id=$1 AND n.id > l.id AND n.what='person' AND n.data->>'trusted' = 'true')
		ORDER BY l.id DESC LIMIT 1`, id).Scan(&t.Addr, &t.DisplayName, &by, &t.At)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	if t.DisplayName == "" {
		t.DisplayName = names[t.Addr]
	}
	t.By, t.At = personOf(ctx, s.Pool, by), t.At.UTC()
	c.TrustRemoved = &t
	return nil
}

// Approvals lists what waits for the viewer: the open questions about
// their children, and for an admin about children with no guardian left.
func (s *Store) Approvals(ctx context.Context, viewer User) ([]Approval, error) {
	rows, err := s.Pool.Query(ctx, `SELECT user_id FROM children ORDER BY user_id`)
	if err != nil {
		return nil, err
	}
	kids, err := pgx.CollectRows(rows, pgx.RowTo[string])
	if err != nil {
		return nil, err
	}
	out := []Approval{}
	for _, id := range kids {
		ids, _, err := s.guardianIDs(ctx, s.Pool, id)
		if err != nil {
			return nil, err
		}
		if !slices.Contains(ids, viewer.ID) {
			continue
		}
		list, err := s.approvalsOf(ctx, id)
		if err != nil {
			return nil, err
		}
		out = append(out, list...)
	}
	slices.SortStableFunc(out, func(a, b Approval) int { return b.at.Compare(a.at) })
	return out, nil
}

func (s *Store) approvalsOf(ctx context.Context, childID string) ([]Approval, error) {
	me, err := s.party(ctx, s.Pool, childID)
	if err != nil || me.child == nil {
		return nil, err
	}
	child := *personOf(ctx, s.Pool, &childID)
	rows, err := s.Pool.Query(ctx, `SELECT c.id, c.type, c.title, mb.guarded, mb.held_at, coalesce(mb.held_by, '')
		FROM members mb JOIN conversations c ON c.id = mb.conv_id
		WHERE mb.user_id=$1 AND mb.left_seq IS NULL AND mb.hold='request' AND mb.guarded IS NOT NULL ORDER BY mb.held_at DESC`, childID)
	if err != nil {
		return nil, err
	}
	type row struct {
		Approval
		typ, guarded, by string
	}
	held, err := pgx.CollectRows(rows, func(r pgx.CollectableRow) (row, error) {
		var x row
		err := r.Scan(&x.Conv, &x.typ, &x.Title, &x.guarded, &x.at, &x.by)
		return x, err
	})
	if err != nil {
		return nil, err
	}
	out, listed := []Approval{}, map[string]bool{}
	for _, x := range held {
		a := x.Approval
		a.Child, a.People = child, []RequestFrom{}
		waiting, err := s.waitingFor(ctx, s.Pool, me, x.Conv)
		if err != nil {
			return nil, err
		}
		slices.SortStableFunc(waiting, func(p, q partyOf) int { // whoever brought it first
			switch {
			case p.id == x.by:
				return -1
			case q.id == x.by:
				return 1
			}
			return 0
		})
		for _, o := range waiting {
			f, err := s.requestFrom(ctx, s.Pool, o.id)
			if err != nil {
				return nil, err
			}
			if x.typ == "direct" {
				listed[childKey(o.key)] = true
			}
			a.People = append(a.People, f)
		}
		switch {
		case x.typ == "direct":
			a.Kind = "person"
		case x.guarded == guardedPaused:
			a.Kind = "paused"
		default:
			a.Kind = "group"
		}
		if p, ok := me.child.people[firstKey(waiting)]; ok && x.typ == "direct" && p.state == PersonAsked {
			var by *string
			_ = s.Pool.QueryRow(ctx, `SELECT asked_by FROM child_people WHERE child_id=$1 AND addr=$2`, childID, firstKey(waiting)).Scan(&by)
			a.AskedBy = localOnly(personOf(ctx, s.Pool, by))
		}
		out = append(out, a)
	}
	rows, err = s.Pool.Query(ctx, `SELECT addr, name, network, asked_by, asked_at FROM child_people WHERE child_id=$1 AND state='asked' ORDER BY asked_at DESC`, childID)
	if err != nil {
		return nil, err
	}
	type arow struct {
		f  RequestFrom
		by *string
		at time.Time
	}
	asks, err := pgx.CollectRows(rows, func(r pgx.CollectableRow) (arow, error) {
		var x arow
		err := r.Scan(&x.f.Addr, &x.f.DisplayName, &x.f.Network, &x.by, &x.at)
		return x, err
	})
	if err != nil {
		return nil, err
	}
	for _, x := range asks {
		if !listed[x.f.Addr] {
			out = append(out, Approval{Child: child, Kind: "person", People: []RequestFrom{x.f}, AskedBy: localOnly(personOf(ctx, s.Pool, x.by)), at: x.at})
		}
	}
	rows, err = s.Pool.Query(ctx, `SELECT addr, name, network, asked_at FROM child_trust_asks WHERE child_id=$1 AND refused_at IS NULL ORDER BY asked_at DESC`, childID)
	if err != nil {
		return nil, err
	}
	trust, err := pgx.CollectRows(rows, func(r pgx.CollectableRow) (arow, error) {
		var x arow
		err := r.Scan(&x.f.Addr, &x.f.DisplayName, &x.f.Network, &x.at)
		return x, err
	})
	if err != nil {
		return nil, err
	}
	for _, x := range trust {
		out = append(out, Approval{Child: child, Kind: "trusted", People: []RequestFrom{x.f}, AskedBy: &child, at: x.at})
	}
	return out, nil
}

func firstKey(l []partyOf) string {
	if len(l) == 0 {
		return ""
	}
	return childKey(l[0].key)
}

// localOnly keeps a person only if they are on this server.
func localOnly(p *Person) *Person {
	if p == nil || strings.ContainsAny(p.Addr, "@/") {
		return nil
	}
	return p
}

// Guarded reports whether a person's guardians decide about new people.
func (s *Store) Guarded(ctx context.Context, userID string) bool {
	c, err := s.childPolicyOf(ctx, s.Pool, userID)
	return err != nil || c != nil && c.NewPeople != NewChild
}
