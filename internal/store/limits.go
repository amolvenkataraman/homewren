// SPDX-License-Identifier: AGPL-3.0-or-later

package store

// What an account may do (spec §6.15): limits an admin sets on anyone's
// account, next to its reach (§6.10). They are for people who aren't family:
// what a friend sends to other servers leaves from this one's address, and
// its name suffers for it. A child's rules (children.go) come on top.
//
// A bot's writes count as its owner's.

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"sync"
	"time"

	"github.com/jackc/pgx/v5"

	"homewren/internal/herr"
)

// CodeLimited: an admin limited the account, and this is outside it.
const CodeLimited = "account.limited"

// Limits.Calls, Files and Links.
const (
	LimitHome = "home" // only with people on this server
	LimitOff  = "off"
)

const maxLimit = 100000 // of new_per_day and per_hour

// Limits is what an admin took away from an account. The zero value takes
// nothing.
type Limits struct {
	Calls     string `json:"calls,omitempty"`       // home | off
	Files     string `json:"files,omitempty"`       // home | off: attachments, both ways
	Links     string `json:"links,omitempty"`       // off: no bots or bridges of their own
	NewPerDay *int   `json:"new_per_day,omitempty"` // people elsewhere they may write to first; 0 is none
	PerHour   *int   `json:"per_hour,omitempty"`    // messages to chats with someone elsewhere
}

func (l Limits) none() bool { return l == Limits{} }

// check validates l and drops what limits nothing.
func (l *Limits) check() error {
	for name, v := range map[string]*string{"calls": &l.Calls, "files": &l.Files, "links": &l.Links} {
		if *v == "everyone" || *v == "on" {
			*v = ""
		}
		if *v != "" && *v != LimitOff && (*v != LimitHome || name == "links") {
			if name == "links" {
				return herr.BadRequestf("limits.links is on or off")
			}
			return herr.BadRequestf("limits." + name + " is everyone, home or off")
		}
	}
	for name, n := range map[string]*int{"new_per_day": l.NewPerDay, "per_hour": l.PerHour} {
		if n != nil && (*n < 0 || *n > maxLimit) {
			return herr.BadRequestf(fmt.Sprintf("limits.%s is 0 to %d, or left out for no limit", name, maxLimit))
		}
	}
	return nil
}

// limitSet is every limited account, so nobody else's messages cost a query.
type limitSet map[string]Limits

func (s *Store) loadLimits(ctx context.Context, q querier) error {
	rows, err := q.Query(ctx, `SELECT id, limits FROM users WHERE limits <> '{}' AND domain IS NULL`)
	if err != nil {
		return err
	}
	set := limitSet{}
	var id string
	var raw []byte
	if _, err := pgx.ForEachRow(rows, []any{&id, &raw}, func() error {
		var l Limits
		if err := json.Unmarshal(raw, &l); err != nil {
			return err
		}
		set[id] = l
		return nil
	}); err != nil {
		return err
	}
	s.limits.Store(&set)
	return nil
}

// personOf is the person behind an account: a bot's owner, or themselves.
func (s *Store) personOf(userID string) string {
	if b := s.BotOf(userID); b != nil {
		return b.OwnerID
	}
	return userID
}

// LimitsOf returns what an admin took away from an account.
func (s *Store) LimitsOf(userID string) Limits {
	if set := s.limits.Load(); set != nil {
		return (*set)[userID]
	}
	return Limits{}
}

// limitedCalls reports whether any account has a limit on calls.
func (s *Store) limitedCalls() bool {
	if set := s.limits.Load(); set != nil {
		for _, l := range *set {
			if l.Calls != "" {
				return true
			}
		}
	}
	return false
}

// callsBound reports whether something may stop this person's calls.
func (s *Store) callsBound(userID string) bool {
	return s.isChild(userID) || s.LimitsOf(userID).Calls != ""
}

// setLimits stores an account's limits. The caller reloads (loadLimits)
// once the transaction is in.
func setLimits(ctx context.Context, tx pgx.Tx, userID string, l Limits) error {
	if err := l.check(); err != nil {
		return err
	}
	raw, err := json.Marshal(l)
	if err != nil {
		return err
	}
	_, err = tx.Exec(ctx, `UPDATE users SET limits=$2 WHERE id=$1`, userID, string(raw))
	return err
}

func errLimited(msg string) *herr.Error {
	return &herr.Error{Code: CodeLimited, HTTP: 403, Message: msg + " An admin of this server decides that."}
}

// outside reports whether what is written in a conversation leaves this
// server: someone elsewhere is in it, it lives elsewhere, or it is a bridge's.
func outside(ctx context.Context, q querier, convID string) (bool, error) {
	var out bool
	err := q.QueryRow(ctx, `SELECT c.host IS NOT NULL OR c.bridge_id IS NOT NULL OR EXISTS (SELECT 1 FROM members mb JOIN users u ON u.id = mb.user_id
		WHERE mb.conv_id = c.id AND mb.left_seq IS NULL AND (u.domain IS NOT NULL OR u.kind = 'bridged')) FROM conversations c WHERE c.id=$1`, convID).Scan(&out)
	if errors.Is(err, pgx.ErrNoRows) {
		return false, nil
	}
	return out, err
}

// --- sending ---

// checkSend refuses a message the sender's limits, or their guardians, don't
// allow in a conversation. It counts the message, so it comes last.
func (s *Store) checkSend(ctx context.Context, q querier, userID, convID string, in *SendInput) error {
	userID = s.personOf(userID)
	if len(in.Files) > 0 && in.Voicemail == nil { // a voicemail belongs to its call
		if err := s.checkFiles(ctx, q, userID, convID); err != nil {
			return err
		}
	}
	l := s.LimitsOf(userID)
	if l.PerHour == nil {
		return nil
	}
	if out, err := outside(ctx, q, convID); err != nil || !out {
		return err
	}
	if *l.PerHour == 0 {
		return errLimited("Your account can't write to people outside this server.")
	}
	if wait := s.sent.take(userID, *l.PerHour, time.Now()); wait > 0 {
		return &herr.Error{Code: herr.RateLimited, RetryAfter: int(wait/time.Second) + 1,
			Message: fmt.Sprintf("Your account can send %d messages an hour to people outside this server. Try again %s.", *l.PerHour, inWords(wait))}
	}
	return nil
}

// CheckSend is checkSend for a conversation hosted on another server, before
// the message goes there.
func (s *Store) CheckSend(ctx context.Context, userID, convID string, in *SendInput) error {
	return s.checkSend(ctx, s.Pool, userID, convID, in)
}

func inWords(d time.Duration) string {
	if m := int(d/time.Minute) + 1; m > 1 {
		return fmt.Sprintf("in %d minutes", m)
	}
	return "in a minute"
}

// sentLog counts the last hour's messages of people with a limit. It is in
// memory: a restart starts the hour again.
type sentLog struct {
	mu sync.Mutex
	at map[string][]time.Time
}

// take counts one more, or says how long until there is room.
func (g *sentLog) take(userID string, max int, now time.Time) time.Duration {
	g.mu.Lock()
	defer g.mu.Unlock()
	list := g.at[userID]
	old := 0
	for old < len(list) && now.Sub(list[old]) >= time.Hour {
		old++
	}
	list = list[old:]
	if len(list) >= max {
		g.at[userID] = list
		return time.Hour - now.Sub(list[len(list)-max])
	}
	if g.at == nil {
		g.at = map[string][]time.Time{}
	}
	g.at[userID] = append(slices.Clip(list), now)
	return 0
}

// --- new people elsewhere ---

// newLimited reports whether an account's first messages to people
// elsewhere are counted.
func (s *Store) newLimited(userID string) bool { return s.LimitsOf(userID).NewPerDay != nil }

// NewLimited is newLimited for the XMPP side, where a stanza can reach
// someone without a conversation here.
func (s *Store) NewLimited(userID string) bool { return s.newLimited(userID) }

// Knows reports whether someone elsewhere (by users.localpart) isn't new to
// a person: they have a direct chat, or it was counted.
func (s *Store) Knows(ctx context.Context, userID, key string) (bool, error) {
	return knows(ctx, s.Pool, userID, key)
}

func knows(ctx context.Context, q querier, userID, key string) (ok bool, err error) {
	err = q.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM outside_firsts WHERE user_id=$1 AND addr=$2)
		OR EXISTS (SELECT 1 FROM users u JOIN members b ON b.user_id = u.id JOIN conversations c ON c.id = b.conv_id AND c.type = 'direct'
			JOIN members a ON a.conv_id = c.id AND a.user_id = $1 AND a.hold IS NULL WHERE u.localpart = $2)`, userID, key).Scan(&ok)
	return ok, err
}

// checkNew counts the people elsewhere (by users.localpart) someone here is
// about to write to first, or bring into a group, and refuses more than
// their account allows in a day.
func (s *Store) checkNew(ctx context.Context, tx pgx.Tx, userID string, keys []string) error {
	userID = s.personOf(userID)
	max := s.LimitsOf(userID).NewPerDay
	if max == nil {
		return nil
	}
	if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock(7262003, hashtext($1))`, userID); err != nil {
		return err
	}
	for _, key := range keys {
		if ok, err := knows(ctx, tx, userID, key); err != nil {
			return err
		} else if ok {
			continue
		}
		if *max == 0 {
			return errLimited("Your account can answer people outside this server, but not write to them first.")
		}
		var n int
		if err := tx.QueryRow(ctx, `SELECT count(*) FROM outside_firsts WHERE user_id=$1 AND at > now() - interval '1 day'`, userID).Scan(&n); err != nil {
			return err
		}
		if n >= *max {
			return errLimited(fmt.Sprintf("Your account can write to %d new people outside this server in a day. Try again tomorrow.", *max))
		}
		if _, err := tx.Exec(ctx, `INSERT INTO outside_firsts (user_id, addr) VALUES ($1, $2)`, userID, key); err != nil {
			return err
		}
	}
	return nil
}

// checkNewIDs is checkNew for users with rows here; people on this server
// don't count.
func (s *Store) checkNewIDs(ctx context.Context, tx pgx.Tx, userID string, others []string) error {
	if !s.newLimited(s.personOf(userID)) {
		return nil
	}
	rows, err := tx.Query(ctx, `SELECT localpart FROM users WHERE id = ANY($1) AND (domain IS NOT NULL OR kind = 'bridged') ORDER BY localpart`, others)
	if err != nil {
		return err
	}
	keys, err := pgx.CollectRows(rows, pgx.RowTo[string])
	if err != nil {
		return err
	}
	return s.checkNew(ctx, tx, userID, keys)
}

// CheckNew is checkNew for an address as typed, before another server or a
// bridge is asked. Someone on this server never counts.
func (s *Store) CheckNew(ctx context.Context, userID, addr string) error {
	if !s.newLimited(s.personOf(userID)) {
		return nil
	}
	o, ok := s.partyAt(ctx, addr)
	if !ok {
		return nil
	}
	return s.inTx(ctx, func(tx pgx.Tx) error { return s.checkNew(ctx, tx, userID, []string{o.key}) })
}

// --- calls ---

// limitedCall is what an admin's limit says about a call in a conversation:
// "" when it allows it.
func (s *Store) limitedCall(ctx context.Context, q querier, userID, convID string) (string, error) {
	switch rule := s.LimitsOf(userID).Calls; rule {
	case LimitOff:
		return rule, nil
	case LimitHome:
		if out, err := outside(ctx, q, convID); err != nil || out {
			return rule, err
		}
	}
	return "", nil
}

// --- attachments ---

// checkFiles refuses an attachment to a conversation someone may not send
// one to.
func (s *Store) checkFiles(ctx context.Context, q querier, userID, convID string) error {
	switch s.LimitsOf(userID).Files {
	case LimitOff:
		return errLimited("Your account can't send attachments.")
	case LimitHome:
		if out, err := outside(ctx, q, convID); err != nil {
			return err
		} else if out {
			return errLimited("Your account can send attachments only to people on this server.")
		}
	}
	c, err := s.childPolicyOf(ctx, q, userID)
	if err != nil || c == nil {
		return err
	}
	rule, err := s.closeRule(ctx, q, c, c.Files, userID, convID, "")
	switch {
	case err != nil:
		return err
	case rule == CallsOff:
		return &herr.Error{Code: CodeFiles, HTTP: 403, Message: "Attachments are off for your account. You can always send them to your guardians."}
	case rule != "":
		return &herr.Error{Code: CodeFiles, HTTP: 403, Message: "Your account can send attachments to people at home and people you can always reach."}
	}
	return nil
}

// fileView decides whose attachments a person may open. nil: everyone's.
type fileView struct {
	me    string
	limit string // Limits.Files
	child *childPolicy
}

func (s *Store) fileViewOf(ctx context.Context, q querier, viewerID string) (*fileView, error) {
	me := s.personOf(viewerID)
	v := &fileView{me: me, limit: s.LimitsOf(me).Files}
	if s.isChild(me) {
		c, err := s.childPolicyOf(ctx, q, me)
		if err != nil {
			return nil, err
		}
		if c != nil && c.Files != CallsEveryone {
			v.child = c
		}
	}
	if v.limit == "" && v.child == nil {
		return nil, nil
	}
	return v, nil
}

// opens reports whether attachments from a sender (their id, localpart, and
// whether they are on this server) may be opened.
func (v *fileView) opens(id, localpart string, home bool) bool {
	if v == nil || id == v.me {
		return true
	}
	if v.limit == LimitOff || v.limit == LimitHome && !home {
		return false
	}
	c := v.child
	if c == nil {
		return true
	}
	p := c.people[childKey(localpart)]
	return c.guardians[id] != "" || p.trusted || c.Files == CallsClose && (home || p.always)
}

// canSeeFile reports whether a message the viewer can read carries a file
// they may open.
func (s *Store) canSeeFile(ctx context.Context, q querier, viewerID, fileID string) (bool, error) {
	v, err := s.fileViewOf(ctx, q, viewerID)
	if err != nil {
		return false, err
	}
	rows, err := q.Query(ctx, `SELECT DISTINCT u.id, u.localpart, u.domain IS NULL AND u.kind <> 'bridged', m.voicemail IS NOT NULL OR m.recording IS NOT NULL
		FROM message_files mf JOIN messages m ON m.id = mf.message_id JOIN users u ON u.id = m.sender_id
		WHERE mf.file_id=$2 AND `+visibleMsg+` AND `+inRecordedCall, viewerID, fileID)
	if err != nil {
		return false, err
	}
	ok := false
	var id, lp string
	var home, call bool
	_, err = pgx.ForEachRow(rows, []any{&id, &lp, &home, &call}, func() error {
		ok = ok || call || v.opens(id, lp, home)
		return nil
	})
	return ok, err
}

// sender is who sent a message with attachments, for withoutBlocked.
type sender struct {
	id, lp string
	home   bool
}

// withoutBlocked takes the links from attachments the viewer may not open:
// apps show that there is one, and that it is blocked.
func (s *Store) withoutBlocked(ctx context.Context, q querier, viewerID string, ms map[string]*Message, senders map[string]sender) error {
	if len(senders) == 0 {
		return nil
	}
	v, err := s.fileViewOf(ctx, q, viewerID)
	if err != nil || v == nil {
		return err
	}
	for id, from := range senders {
		if m := ms[id]; m != nil && !v.opens(from.id, from.lp, from.home) {
			for i := range m.Files {
				m.Files[i].URL, m.Files[i].Thumb, m.Files[i].Blocked = "", "", true
			}
		}
	}
	return nil
}
