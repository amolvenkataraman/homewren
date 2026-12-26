// SPDX-License-Identifier: AGPL-3.0-or-later

package store

// A child's quiet hours (spec §6.13), by this server's clock and the
// household's time zone. They stop sending and ringing. Guardians, the
// trusted adult and people marked "always" are never stopped, either way.
// And the guardians' setting for calls, which is checked in the same places.

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"time"
	_ "time/tzdata" // zones work wherever the one binary runs

	"github.com/jackc/pgx/v5"

	"homewren/internal/herr"
)

// quietHours are quiet hours as stored: minutes after midnight, nil none.
type quietHours struct {
	from, to, wfrom, wto *int16
	offUntil             *time.Time
}

// Location is the household's time zone (settings), else the machine's.
func (s *Store) Location() *time.Location {
	if z := s.Settings().TimeZone; z != "" {
		if l, err := time.LoadLocation(z); err == nil {
			return l
		}
	}
	return time.Local
}

// night is the quiet period that starts on the day of t, if there is one.
func (q quietHours) night(t time.Time) (from, to time.Time, ok bool) {
	a, b := q.from, q.to
	if d := t.Weekday(); (d == time.Friday || d == time.Saturday) && q.wfrom != nil {
		a, b = q.wfrom, q.wto
	}
	if a == nil || b == nil {
		return from, to, false
	}
	at := func(day int, m int16) time.Time {
		return time.Date(t.Year(), t.Month(), t.Day()+day, int(m)/60, int(m)%60, 0, 0, t.Location())
	}
	from, to = at(0, *a), at(0, *b)
	if *b <= *a {
		to = at(1, *b)
	}
	return from, to, true
}

// now returns when the quiet hours in progress end, or false. An evening a
// guardian lifted isn't quiet.
func (q quietHours) now(t time.Time) (time.Time, bool) {
	if q.offUntil != nil && t.Before(*q.offUntil) {
		return time.Time{}, false
	}
	for _, day := range []int{-1, 0} {
		if from, to, ok := q.night(t.AddDate(0, 0, day)); ok && !t.Before(from) && t.Before(to) {
			return to, true
		}
	}
	return time.Time{}, false
}

// coming is the end of the quiet hours in progress or, outside them, of the
// next ones: until when "let them stay up" lasts.
func (q quietHours) coming(t time.Time) (time.Time, bool) {
	q.offUntil = nil
	if end, ok := q.now(t); ok {
		return end, true
	}
	for day := 0; day < 8; day++ {
		if from, to, ok := q.night(t.AddDate(0, 0, day)); ok && from.After(t) {
			return to, true
		}
	}
	return time.Time{}, false
}

func parseHM(v string) (*int16, error) {
	t, err := time.Parse("15:04", strings.TrimSpace(v))
	if err != nil {
		return nil, herr.BadRequestf("a time is HH:MM, such as 21:00")
	}
	m := int16(t.Hour()*60 + t.Minute())
	return &m, nil
}

func showHM(m int16) string {
	return time.Date(2000, 1, 1, int(m)/60, int(m)%60, 0, 0, time.UTC).Format("15:04")
}

func parseQuiet(in *Quiet) (q quietHours, err error) {
	if in == nil {
		return q, nil
	}
	pair := func(a, b string, x, y **int16) error {
		if *x, err = parseHM(a); err != nil {
			return err
		}
		if *y, err = parseHM(b); err != nil {
			return err
		}
		if **x == **y {
			return herr.BadRequestf("quiet hours can't start and end at the same time")
		}
		return nil
	}
	if err = pair(in.From, in.To, &q.from, &q.to); err == nil && in.Weekend != nil {
		err = pair(in.Weekend.From, in.Weekend.To, &q.wfrom, &q.wto)
	}
	return q, err
}

func (q quietHours) show() *Quiet {
	if q.from == nil || q.to == nil {
		return nil
	}
	out := &Quiet{From: showHM(*q.from), To: showHM(*q.to)}
	if q.wfrom != nil && q.wto != nil {
		out.Weekend = &QuietAt{showHM(*q.wfrom), showHM(*q.wto)}
	}
	return out
}

// always reports whether quiet hours never stop this person.
func (c *childPolicy) always(id, localpart string) bool {
	p := c.people[childKey(localpart)]
	return c.guardians[id] != "" || p.always || p.trusted
}

// quietFor says whether child is in quiet hours for conversation convID,
// and until when. by is who is writing or calling them, "" when the child
// is the one acting: then everyone else in it must be someone quiet hours
// never stop.
func (s *Store) quietFor(ctx context.Context, q querier, childID, convID, by string) (until time.Time, quiet bool, err error) {
	c, err := s.childPolicyOf(ctx, q, childID)
	if err != nil || c == nil {
		return until, false, err
	}
	if until, quiet = c.quiet.now(time.Now().In(s.Location())); !quiet || c.guardians[by] != "" {
		return until, false, nil
	}
	rows, err := q.Query(ctx, `SELECT u.id, u.localpart FROM members m JOIN users u ON u.id = m.user_id
		WHERE m.conv_id=$1 AND m.left_seq IS NULL AND m.hold IS NULL AND m.user_id <> $2`, convID, childID)
	if err != nil {
		return until, true, err
	}
	others, free := 0, 0
	var id, lp string
	_, err = pgx.ForEachRow(rows, []any{&id, &lp}, func() error {
		others++
		if c.always(id, lp) {
			free++
			if id == by {
				quiet = false
			}
		}
		return nil
	})
	if others > 0 && free == others {
		quiet = false
	}
	return until, quiet, err
}

func errQuiet(who string, until time.Time) *herr.Error {
	return &herr.Error{Code: CodeQuiet, HTTP: 403, Message: who + " quiet hours until " + until.Format("15:04") + "."}
}

// callStop is why a call isn't for a child: quiet hours, or the guardians'
// setting for calls. The zero value lets it through.
type callStop struct {
	quiet bool
	until time.Time
	calls string // CallsClose or CallsOff
	limit string // Limits.Calls: an admin's (limits.go)
}

func (x callStop) yes() bool { return x.quiet || x.calls != "" || x.limit != "" }

// own is what the child reads.
func (x callStop) own() error {
	switch {
	case x.limit == LimitOff:
		return errLimited("Calls are off for your account.")
	case x.limit != "":
		return errLimited("Your account can have calls only with people on this server.")
	case x.calls == CallsOff:
		return &herr.Error{Code: CodeCalls, HTTP: 403, Message: "Calls are off for your account. You can always call your guardians."}
	case x.calls != "":
		return &herr.Error{Code: CodeCalls, HTTP: 403, Message: "Your account can have calls with people at home and people you can always reach."}
	case x.quiet:
		return errOwnQuiet(x.until)
	}
	return nil
}

// told is what someone calling them reads. Someone elsewhere learns no
// house rules.
func (x callStop) told(name string, here bool) error {
	e := &herr.Error{Code: CodeCalls, HTTP: 403, Message: name + " can't take this call."}
	switch {
	case !here:
		e.Message = "They can't take calls right now."
	case x.quiet:
		e = errQuiet(name+" has", x.until)
	}
	e.Message += " You can send a message."
	return e
}

// callStopFor says what stops a call in conversation convID for someone: an
// admin's limit, or for a child what the guardians set. by is the caller, ""
// when they are.
func (s *Store) callStopFor(ctx context.Context, q querier, childID, convID, by string) (x callStop, err error) {
	if x.limit, err = s.limitedCall(ctx, q, childID, convID); err != nil || x.limit != "" {
		return x, err
	}
	c, err := s.childPolicyOf(ctx, q, childID)
	if err != nil || c == nil {
		return x, err
	}
	if x.calls, err = s.closeRule(ctx, q, c, c.Calls, childID, convID, by); err != nil || x.calls != "" {
		return x, err
	}
	x.until, x.quiet, err = s.quietFor(ctx, q, childID, convID, by)
	return x, err
}

// closeRule is the guardians' setting for calls (or attachments, checkFiles):
// "" when it allows one in this conversation. A guardian or trusted adult calling is always fine;
// otherwise everyone in it must be someone the child may have calls with,
// as anyone of them may join. Bots are never in calls (§6.9).
func (s *Store) closeRule(ctx context.Context, q querier, c *childPolicy, set, childID, convID, by string) (string, error) {
	if set == CallsEveryone || c.guardians[by] != "" {
		return "", nil
	}
	rows, err := q.Query(ctx, `SELECT u.id, u.localpart, u.kind = 'person' AND u.domain IS NULL FROM members m JOIN users u ON u.id = m.user_id
		WHERE m.conv_id=$1 AND m.left_seq IS NULL AND m.hold IS NULL AND m.user_id <> $2 AND u.kind <> 'bot'`, convID, childID)
	if err != nil {
		return set, err
	}
	rule := ""
	invited := false
	var id, lp string
	var home bool
	_, err = pgx.ForEachRow(rows, []any{&id, &lp, &home}, func() error {
		p := c.people[childKey(lp)]
		switch {
		case p.trusted:
			invited = invited || id == by
		case c.guardians[id] != "", set == CallsClose && (home || p.always):
		default:
			rule = set
		}
		return nil
	})
	if invited {
		rule = ""
	}
	return rule, err
}

// checkCall refuses a call that a child's rules or an admin's limit stop.
func (s *Store) checkCall(ctx context.Context, q querier, userID, convID string) error {
	if !s.callsBound(userID) {
		return nil
	}
	x, err := s.callStopFor(ctx, q, userID, convID, "")
	if err != nil {
		return err
	}
	return x.own()
}

// CheckCall is checkCall for a conversation hosted on another server,
// before that server is asked.
func (s *Store) CheckCall(ctx context.Context, userID, convID string) error {
	return s.checkCall(ctx, s.Pool, userID, convID)
}

// CallsOpen reports whether nothing the guardians or an admin set limits this
// person's calls and attachments. Apps on XMPP can also call each other in a room on another server,
// where this server isn't in the call and can't tell who is.
func (s *Store) CallsOpen(ctx context.Context, userID string) bool {
	c, err := s.childPolicyOf(ctx, s.Pool, userID)
	l := s.LimitsOf(userID)
	return err == nil && l.Calls == "" && l.Files == "" && (c == nil || c.Calls == CallsEveryone && c.Files == CallsEveryone)
}

func errOwnQuiet(until time.Time) error {
	e := errQuiet("You have", until)
	e.Message += " Your guardians can always be reached."
	return e
}

// checkQuiet refuses what a child sends in quiet hours.
func (s *Store) checkQuiet(ctx context.Context, q querier, userID, convID string) error {
	if b := s.BotOf(userID); b != nil { // a child's own bot is the child
		userID = b.OwnerID
	}
	if !s.isChild(userID) {
		return nil
	}
	until, quiet, err := s.quietFor(ctx, q, userID, convID, "")
	if err != nil || !quiet {
		return err
	}
	return errOwnQuiet(until)
}

// CheckQuiet is checkQuiet for a conversation hosted on another server,
// before the write goes there.
func (s *Store) CheckQuiet(ctx context.Context, userID, convID string) error {
	return s.checkQuiet(ctx, s.Pool, userID, convID)
}

// QuietNow reports whether a person is a child in quiet hours, whatever the
// conversation: their XMPP app sends nothing to rooms elsewhere then.
func (s *Store) QuietNow(ctx context.Context, userID string) bool {
	c, err := s.childPolicyOf(ctx, s.Pool, userID)
	if err != nil || c == nil {
		return err != nil
	}
	_, quiet := c.quiet.now(time.Now().In(s.Location()))
	return quiet
}

// Hushed is which of these people a message or call from by in convID must
// not wake: children in quiet hours, and those the call isn't for.
func (s *Store) Hushed(ctx context.Context, convID, by string, call bool, users []string) []string {
	var out []string
	for _, u := range users {
		if u == by || !s.isChild(u) && !(call && s.callsBound(u)) {
			continue
		}
		var x callStop
		var err error
		if call {
			x, err = s.callStopFor(ctx, s.Pool, u, convID, by)
		} else {
			_, x.quiet, err = s.quietFor(ctx, s.Pool, u, convID, by)
		}
		if x.yes() || err != nil {
			out = append(out, u)
		}
	}
	return out
}

// hushCall marks a call that is about to start: a child in quiet hours, or
// one the call isn't for, isn't rung. In a direct conversation hosted here there is nobody else to
// ring, so the caller is told at once.
func (s *Store) hushCall(ctx context.Context, tx pgx.Tx, convID, callID, caller string, direct bool) error {
	if !s.HasChildren() && !s.limitedCalls() {
		return nil
	}
	rows, err := tx.Query(ctx, `SELECT m.user_id FROM members m WHERE m.conv_id=$1 AND m.left_seq IS NULL AND m.hold IS NULL AND m.user_id <> $2`, convID, caller)
	if err != nil {
		return err
	}
	ids, err := pgx.CollectRows(rows, pgx.RowTo[string])
	if err != nil {
		return err
	}
	for _, id := range ids {
		x, err := s.callStopFor(ctx, tx, id, convID, caller)
		if err != nil {
			return err
		}
		if !x.yes() {
			continue
		}
		if direct {
			from, err := s.party(ctx, tx, caller)
			if err != nil {
				return err
			}
			return x.told(displayOf(ctx, tx, id), from.local())
		}
		if _, err := tx.Exec(ctx, `UPDATE calls SET hushed = array_append(hushed, $2) WHERE id=$1`, callID, id); err != nil {
			return err
		}
	}
	return nil
}

// childJoins lets someone into a call, unless a child's quiet hours, the
// guardians' setting for calls or an admin's limit stop it.
func (s *Store) childJoins(ctx context.Context, tx pgx.Tx, userID, convID, callID, caller string) error {
	if !s.callsBound(userID) {
		return nil
	}
	x, err := s.callStopFor(ctx, tx, userID, convID, caller)
	if err != nil {
		return err
	}
	if x.yes() {
		return x.own()
	}
	_, err = tx.Exec(ctx, `UPDATE calls SET hushed = array_remove(hushed, $2) WHERE id=$1`, callID, userID)
	return err
}

// ChildJoins is childJoins for a call hosted on another server, before it
// is asked.
func (s *Store) ChildJoins(ctx context.Context, userID, callID string) error {
	if !s.callsBound(userID) {
		return nil
	}
	return s.inTx(ctx, func(tx pgx.Tx) error {
		var conv, caller string
		err := tx.QueryRow(ctx, `SELECT conv_id, coalesce(caller_id, '') FROM calls WHERE id=$1`, callID).Scan(&conv, &caller)
		if errors.Is(err, pgx.ErrNoRows) {
			return herr.NotFoundf("no such call")
		}
		if err != nil {
			return err
		}
		return s.childJoins(ctx, tx, userID, conv, callID, caller)
	})
}

// withoutHushed drops the call events of calls that didn't ring the viewer.
func (s *Store) withoutHushed(ctx context.Context, viewerID string, evs []Event) ([]Event, error) {
	if !s.callsBound(viewerID) {
		return evs, nil
	}
	rows, err := s.Pool.Query(ctx, `SELECT id FROM calls WHERE $1 = ANY(hushed) AND id = ANY($2)`, viewerID, callIDsOf(evs))
	if err != nil {
		return nil, err
	}
	list, err := pgx.CollectRows(rows, pgx.RowTo[string])
	if err != nil || len(list) == 0 {
		return evs, err
	}
	out := evs[:0]
	for _, e := range evs {
		if id := callIDOf(e); id == "" || !slices.Contains(list, id) {
			out = append(out, e)
		}
	}
	return out, nil
}

func callIDOf(e Event) string {
	if !strings.HasPrefix(e.Type, "call.") {
		return ""
	}
	var d struct {
		ID string `json:"id"`
	}
	_ = json.Unmarshal(e.Data, &d)
	return d.ID
}

func callIDsOf(evs []Event) []string {
	out := []string{}
	for _, e := range evs {
		if id := callIDOf(e); id != "" {
			out = append(out, id)
		}
	}
	return out
}
