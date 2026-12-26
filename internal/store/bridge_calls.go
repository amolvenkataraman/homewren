// SPDX-License-Identifier: AGPL-3.0-or-later

package store

// Calls through a bridge (spec §10.11): lines, the people allowed on them,
// their calls-only chats, and the far side of a call. Transfers are in
// bridge_transfer.go. Nothing here knows about phones.

import (
	"context"
	"encoding/json"
	"errors"
	"math"
	"regexp"
	"slices"
	"sort"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/jackc/pgx/v5"

	"homewren/internal/herr"
	"homewren/internal/ids"
)

// How the far side of a call is doing (Call.remote.state).
const (
	RemoteCalling   = "calling"   // it called; the person's devices ring
	RemoteVoicemail = "voicemail" // it called, and is leaving a message; the person may still answer
	RemoteDialing   = "dialing"   // the bridge hasn't reported yet
	RemoteRinging   = "ringing"
	RemoteAnswered  = "answered"
	RemoteBusy      = "busy"
	RemoteNoAnswer  = "no_answer"
	RemoteRefused   = "refused"
	RemoteFailed    = "failed"
)

// maxVoicemail bounds how long a call stays answerable while the far side
// leaves a message.
const maxVoicemail = 15 * time.Minute

// bridgeCall is what a call through a bridge has besides (zero for others).
type bridgeCall struct {
	Bridge, Line, Label, Person, Remote   string
	RemoteState, RemoteReason             string
	RemoteLeft, PersonSeen                bool
	XferTo, XferCall, XferMode, XferState string // handed to
	FromBy, FromCall, FromMode, FromState string // handed over by
	FromReturned                          bool
}

const bridgeCallCols = `coalesce(k.bridge_id,''), coalesce(k.line,''), coalesce(k.line_label,''), coalesce(k.person,''), coalesce(k.remote_user,''),
	coalesce(k.remote_state,''), coalesce(k.remote_reason,''), k.remote_left, k.person_seen,
	coalesce(k.xfer_to,''), coalesce(k.xfer_call,''), coalesce(k.xfer_mode,''), coalesce(k.xfer_state,''),
	coalesce(k.from_by,''), coalesce(k.from_call,''), coalesce(k.from_mode,''), coalesce(k.from_state,''), k.from_returned`

func (c *bridgeCall) dest() []any {
	return []any{&c.Bridge, &c.Line, &c.Label, &c.Person, &c.Remote, &c.RemoteState, &c.RemoteReason, &c.RemoteLeft, &c.PersonSeen,
		&c.XferTo, &c.XferCall, &c.XferMode, &c.XferState, &c.FromBy, &c.FromCall, &c.FromMode, &c.FromState, &c.FromReturned}
}

func saveBridgeCall(ctx context.Context, tx pgx.Tx, id string, c *bridgeCall) error {
	_, err := tx.Exec(ctx, `UPDATE calls SET bridge_id=NULLIF($2,''), line=NULLIF($3,''), line_label=NULLIF($4,''), person=NULLIF($5,''), remote_user=NULLIF($6,''),
		remote_state=NULLIF($7,''), remote_reason=NULLIF($8,''), remote_left=$9, person_seen=$10,
		xfer_to=NULLIF($11,''), xfer_call=NULLIF($12,''), xfer_mode=NULLIF($13,''), xfer_state=NULLIF($14,''),
		from_by=NULLIF($15,''), from_call=NULLIF($16,''), from_mode=NULLIF($17,''), from_state=NULLIF($18,''), from_returned=$19 WHERE id=$1`,
		id, c.Bridge, c.Line, c.Label, c.Person, c.Remote, c.RemoteState, c.RemoteReason, c.RemoteLeft, c.PersonSeen,
		c.XferTo, c.XferCall, c.XferMode, c.XferState, c.FromBy, c.FromCall, c.FromMode, c.FromState, c.FromReturned)
	return err
}

// shown is the part of it people see: a change to anything else writes no event.
func (c bridgeCall) shown() bridgeCall { c.PersonSeen, c.RemoteLeft = false, false; return c }

// CallLine, CallRemote, CallTransfer and CallFrom are the extra parts of a Call.
type CallLine struct {
	ID    string `json:"id"` // <bridge id>/<line id>
	Label string `json:"label"`
}

type CallRemote struct {
	Addr   string `json:"addr"`
	State  string `json:"state"`
	Reason string `json:"reason,omitempty"`
}

type CallTransfer struct {
	To    string `json:"to"`
	Call  string `json:"call"`
	Mode  string `json:"mode"`
	State string `json:"state"`
}

type CallFrom struct {
	By       string `json:"by"`
	Call     string `json:"call"`
	Mode     string `json:"mode"`
	State    string `json:"state"`
	Returned bool   `json:"returned"`
}

// fillBridgeCall puts the extra parts on a rendered call.
func fillBridgeCall(c *Call, b *bridgeCall, remoteLP, toLP, byLP string) {
	if b.Bridge == "" {
		return
	}
	c.BridgeID = b.Bridge
	c.Line = &CallLine{ID: b.Bridge + "/" + b.Line, Label: b.Label}
	c.Remote = &CallRemote{Addr: remoteLP, State: b.RemoteState, Reason: b.RemoteReason}
	if b.XferCall != "" {
		c.Transfer = &CallTransfer{To: toLP, Call: b.XferCall, Mode: b.XferMode, State: b.XferState}
	}
	if b.FromCall != "" {
		c.From = &CallFrom{By: byLP, Call: b.FromCall, Mode: b.FromMode, State: b.FromState, Returned: b.FromReturned}
	}
}

// --- lines ---

// BridgeLine is one line of a bridge and the people besides its owner who
// may call from it.
type BridgeLine struct {
	ID     string       `json:"id"`
	Label  string       `json:"label"`
	People []LinePerson `json:"people"`
}

type LinePerson struct {
	Addr          string    `json:"addr"`
	MinutesPerDay *int      `json:"minutes_per_day"`
	Since         time.Time `json:"since"`
	userID        string
}

// LineInput is a line as the bridge declares it (PATCH /bridge).
type LineInput struct {
	ID    string `json:"id"`
	Label string `json:"label"`
}

var lineRE = regexp.MustCompile(`^[a-z0-9+_-]{1,64}$`)

func cleanLines(in []LineInput) ([]byte, error) {
	if len(in) > 20 {
		return nil, herr.BadRequestf("at most 20 lines")
	}
	out := []LineInput{}
	seen := map[string]bool{}
	for _, l := range in {
		l.Label = strings.TrimSpace(l.Label)
		if !lineRE.MatchString(l.ID) || seen[l.ID] {
			return nil, herr.BadRequestf("a line's id is 1-64 of a-z 0-9 + _ -, each once")
		}
		if l.Label == "" || utf8.RuneCountInString(l.Label) > 100 {
			return nil, herr.BadRequestf("a line's label is 1-100 characters")
		}
		seen[l.ID] = true
		out = append(out, l)
	}
	return json.Marshal(out)
}

// decorateLines fills in the people allowed on each bridge's lines.
func (s *Store) decorateLines(ctx context.Context, q querier, list []*Bridge) error {
	rows, err := q.Query(ctx, `SELECT p.bridge_id, p.line, u.id, u.localpart, p.minutes_per_day, p.created_at
		FROM bridge_line_people p JOIN users u ON u.id = p.user_id AND u.disabled_at IS NULL ORDER BY u.localpart`)
	if err != nil {
		return err
	}
	defer rows.Close()
	people := map[string][]LinePerson{}
	for rows.Next() {
		var bid, line string
		var p LinePerson
		if err := rows.Scan(&bid, &line, &p.userID, &p.Addr, &p.MinutesPerDay, &p.Since); err != nil {
			return err
		}
		p.Since = p.Since.UTC()
		people[bid+"/"+line] = append(people[bid+"/"+line], p)
	}
	for _, b := range list {
		for i := range b.Lines {
			b.Lines[i].People = people[b.ID+"/"+b.Lines[i].ID]
			if b.Lines[i].People == nil {
				b.Lines[i].People = []LinePerson{}
			}
		}
	}
	return rows.Err()
}

// CallsOK: the bridge may carry calls at all.
func (b *Bridge) CallsOK() bool {
	return b.Usable() && !b.deleted && b.AllowCalls && slices.Contains(b.Features, FeatCalls)
}

func (b *Bridge) line(id string) *BridgeLine {
	for i := range b.Lines {
		if b.Lines[i].ID == id {
			return &b.Lines[i]
		}
	}
	return nil
}

func (l *BridgeLine) person(userID string) *LinePerson {
	for i := range l.People {
		if l.People[i].userID == userID {
			return &l.People[i]
		}
	}
	return nil
}

// mayCall: this person may be in calls on this line now: its owner, or
// someone an admin allowed on it.
func (b *Bridge) mayCall(userID, line string) bool {
	if b == nil || !b.CallsOK() {
		return false
	}
	l := b.line(line)
	return l != nil && (userID == b.OwnerID || l.person(userID) != nil)
}

// lineRef is one line someone may call from.
type lineRef struct {
	b *Bridge
	l *BridgeLine
}

func (r lineRef) id() string { return r.b.ID + "/" + r.l.ID }

// linesOf lists the lines a person may call from on a network ("" for
// all), their own first.
func (s *Store) linesOf(userID, net string) []lineRef {
	var own, others []lineRef
	if userID == "" {
		return nil
	}
	for _, b := range s.ActiveBridges() {
		if net != "" && b.Net != net {
			continue
		}
		for i := range b.Lines {
			l := &b.Lines[i]
			switch {
			case !b.mayCall(userID, l.ID):
			case b.OwnerID == userID:
				own = append(own, lineRef{b, l})
			default:
				others = append(others, lineRef{b, l})
			}
		}
	}
	return append(own, others...)
}

// SharedBridge is the bridge that opens calls-only chats for a person
// without a bridge of their own for net, or nil.
func (s *Store) SharedBridge(userID, net string) *Bridge {
	for _, r := range s.linesOf(userID, net) {
		if r.b.OwnerID != userID {
			return r.b
		}
	}
	return nil
}

// LineView is an entry of GET /me/lines.
type LineView struct {
	ID            string       `json:"id"`
	Net           string       `json:"net"`
	Label         string       `json:"label"`
	Owner         string       `json:"owner"`
	Own           bool         `json:"own"`
	Available     bool         `json:"available"`
	Why           string       `json:"why,omitempty"`
	MinutesPerDay *int         `json:"minutes_per_day,omitempty"`
	MinutesLeft   *int         `json:"minutes_left,omitempty"`
	People        []LinePerson `json:"people,omitempty"`
}

// Lines is GET /me/lines.
func (s *Store) Lines(ctx context.Context, me User) ([]LineView, error) {
	out := []LineView{}
	for _, r := range s.linesOf(me.ID, "") {
		v := LineView{ID: r.id(), Net: r.b.Net, Label: r.l.Label, Own: r.b.OwnerID == me.ID, Available: true}
		if r.b.Owner != nil {
			v.Owner = *r.b.Owner
		}
		if !s.Live(r.b).Connected {
			v.Available, v.Why = false, "The "+r.b.Name+" bridge isn't running."
		}
		if v.Own {
			v.People = r.l.People
		} else if p := r.l.person(me.ID); p.MinutesPerDay != nil {
			left, err := s.minutesLeft(ctx, s.Pool, r.b, r.l.ID, me.ID)
			if err != nil {
				return nil, err
			}
			v.MinutesPerDay, v.MinutesLeft = p.MinutesPerDay, &left
			if left == 0 && v.Available {
				v.Available, v.Why = false, "You've used your minutes on this line for now."
			}
		}
		out = append(out, v)
	}
	return out, nil
}

// minutesLeft is what someone allowed on a line may still talk in this 24
// hours: a very large number for its owner and people without a limit.
func (s *Store) minutesLeft(ctx context.Context, q querier, b *Bridge, line, userID string) (int, error) {
	l := b.line(line)
	if l == nil || userID == b.OwnerID {
		return math.MaxInt32, nil
	}
	p := l.person(userID)
	if p == nil {
		return 0, nil
	}
	if p.MinutesPerDay == nil {
		return math.MaxInt32, nil
	}
	var secs float64
	if err := q.QueryRow(ctx, `SELECT coalesce(sum(extract(epoch FROM coalesce(ended_at, now()) - greatest(answered_at, now() - interval '24 hours'))), 0)::float8
		FROM calls WHERE bridge_id=$1 AND line=$2 AND person=$3 AND answered_at IS NOT NULL
		AND started_at > now() - interval '48 hours' AND coalesce(ended_at, now()) > now() - interval '24 hours'`,
		b.ID, line, userID).Scan(&secs); err != nil {
		return 0, err
	}
	return max(0, int(math.Ceil(float64(*p.MinutesPerDay)-secs/60))), nil
}

// SetLinePerson lets someone call from a line (PUT), with an optional cap.
func (s *Store) SetLinePerson(ctx context.Context, b *Bridge, line, addr string, minutes *int, by User) (User, error) {
	if b.line(line) == nil {
		return User{}, herr.NotFoundf("no such line")
	}
	if minutes != nil && (*minutes < 1 || *minutes > 1440) {
		return User{}, herr.BadRequestf("minutes_per_day is 1 to 1440, or absent for no limit")
	}
	u, err := s.bridgeOwner(ctx, s.Pool, addr) // a person here with open reach
	if err != nil {
		return User{}, err
	}
	if u.ID == b.OwnerID {
		return User{}, herr.BadRequestf("this line is theirs already")
	}
	return u, s.retierLine(ctx, b, u.ID, func(tx pgx.Tx) error {
		_, err := tx.Exec(ctx, `INSERT INTO bridge_line_people (bridge_id, line, user_id, minutes_per_day, granted_by) VALUES ($1, $2, $3, $4, $5)
			ON CONFLICT (bridge_id, line, user_id) DO UPDATE SET minutes_per_day=$4`, b.ID, line, u.ID, minutes, by.ID)
		return err
	})
}

// RemoveLinePerson takes someone off a line and returns their user id and
// the calls they have on it, for the caller to end.
func (s *Store) RemoveLinePerson(ctx context.Context, b *Bridge, line, addr string) (string, []string, error) {
	lp, ok := s.localpartOf(addr)
	if !ok {
		return "", nil, herr.NotFoundf("no such person on this line")
	}
	uid := s.userIDOf(ctx, lp)
	err := s.retierLine(ctx, b, uid, func(tx pgx.Tx) error {
		t, err := tx.Exec(ctx, `DELETE FROM bridge_line_people WHERE bridge_id=$1 AND line=$2 AND user_id=$3`, b.ID, line, uid)
		if err == nil && t.RowsAffected() == 0 {
			return herr.NotFoundf("no such person on this line")
		}
		return err
	})
	if err != nil {
		return "", nil, err
	}
	rows, err := s.Pool.Query(ctx, `SELECT id FROM calls WHERE state <> 'ended' AND bridge_id=$1 AND line=$2 AND person=$3`, b.ID, line, uid)
	if err != nil {
		return "", nil, err
	}
	live, err := pgx.CollectRows(rows, pgx.RowTo[string])
	return uid, live, err
}

// retierLine changes who may use a bridge's lines, writes conv.updated in
// the person's bridged chats whose features changed, and tells them.
func (s *Store) retierLine(ctx context.Context, b *Bridge, userID string, change func(tx pgx.Tx) error) error {
	var updated []string
	err := s.inTx(ctx, func(tx pgx.Tx) error {
		updated = nil
		rows, err := tx.Query(ctx, `SELECT c.id FROM conversations c JOIN members mb ON mb.conv_id = c.id AND mb.user_id = $1 AND mb.left_seq IS NULL
			WHERE c.type = 'direct' AND c.bridge_id IS NOT NULL ORDER BY c.id`, userID)
		if err != nil {
			return err
		}
		convs, err := pgx.CollectRows(rows, pgx.RowTo[string])
		if err != nil {
			return err
		}
		before := make([]string, len(convs))
		for i, id := range convs {
			if _, _, err := lockConv(ctx, tx, id); err != nil {
				return err
			}
			if before[i], err = s.tierOf(ctx, tx, id); err != nil {
				return err
			}
		}
		if err := change(tx); err != nil {
			return err
		}
		if err := s.loadBridges(ctx, tx); err != nil {
			return err
		}
		for i, id := range convs {
			after, err := s.tierOf(ctx, tx, id)
			if err != nil {
				return err
			}
			if after != before[i] {
				if err := s.tierEvent(ctx, tx, id, before[i]); err != nil {
					return err
				}
				updated = append(updated, id)
			}
		}
		for _, u := range []string{userID, b.OwnerID} {
			if _, err := appendEvent(ctx, tx, nil, &u, "lines.updated", struct{}{}); err != nil {
				return err
			}
		}
		return nil
	})
	if rerr := s.ReloadBridges(ctx); err == nil {
		err = rerr
	}
	if err == nil && len(updated) > 0 {
		if fn := s.convsUpdated.Load(); fn != nil && *fn != nil {
			(*fn)(updated)
		}
	}
	return err
}

// --- calls-only chats ---

// SharedConv returns person's own chat with a bridged person, making a
// calls-only one when there is none. The bridge's owner isn't in it.
func (s *Store) SharedConv(ctx context.Context, b *Bridge, person User, remoteID string) (string, error) {
	pair := []string{person.ID, remoteID}
	sort.Strings(pair)
	key := pair[0] + "|" + pair[1]
	convID := ids.New(ids.Conversation)
	err := s.inTx(ctx, func(tx pgx.Tx) error {
		if s.isChild(person.ID) { // a child calls and is given calls only with people approved (spec §6.13)
			if err := s.checkReachPair(ctx, tx, person.ID, remoteID); err != nil {
				return err
			}
		}
		var existing, portal string
		err := tx.QueryRow(ctx, `SELECT id, coalesce(bridge_id, '') FROM conversations WHERE direct_key=$1 FOR NO KEY UPDATE`, key).Scan(&existing, &portal)
		if err == nil {
			convID = existing
			before, err := s.tierOf(ctx, tx, convID)
			if err != nil {
				return err
			}
			if pb := s.BridgeByID(portal); pb == nil || pb.deleted {
				if _, err := tx.Exec(ctx, `UPDATE conversations SET bridge_id=$2, remote_id=NULL, shared_to=$3 WHERE id=$1`, convID, b.ID, person.ID); err != nil {
					return err
				}
			}
			if err := s.rejoin(ctx, tx, convID, remoteID); err != nil {
				return err
			}
			return s.tierEvent(ctx, tx, convID, before)
		}
		if !errors.Is(err, pgx.ErrNoRows) {
			return err
		}
		if _, err := tx.Exec(ctx, `INSERT INTO conversations (id, type, direct_key, bridge_id, shared_to) VALUES ($1, 'direct', $2, $3, $4)`,
			convID, key, b.ID, person.ID); err != nil {
			return err
		}
		if _, _, err := lockConv(ctx, tx, convID); err != nil {
			return err
		}
		for _, id := range []string{person.ID, remoteID} {
			if _, err := tx.Exec(ctx, `INSERT INTO members (conv_id, user_id, role, joined_seq) VALUES ($1, $2, 'owner', 0)`, convID, id); err != nil {
				return err
			}
		}
		snap, err := s.convSnapshot(ctx, tx, convID)
		if err != nil {
			return err
		}
		seq, err := appendEvent(ctx, tx, &convID, nil, "conv.created", snap)
		if err != nil {
			return err
		}
		_, err = tx.Exec(ctx, `UPDATE members SET joined_seq=$2 WHERE conv_id=$1 AND joined_seq=0`, convID, seq)
		return err
	})
	if isUnique(err, "") { // made at the same moment by another request
		return s.SharedConv(ctx, b, person, remoteID)
	}
	return convID, err
}

// rejoin puts a bridged person back in a direct conversation they left when
// its bridge was deleted.
func (s *Store) rejoin(ctx context.Context, tx pgx.Tx, convID, userID string) error {
	if _, in, err := memberRole(ctx, tx, convID, userID); err != nil || in {
		return err
	}
	var lp string
	if err := tx.QueryRow(ctx, `SELECT localpart FROM users WHERE id=$1`, userID).Scan(&lp); err != nil {
		return err
	}
	fed, err := convFed(ctx, tx, convID)
	if err != nil {
		return err
	}
	a := s.addr(lp, fed)
	seq, err := appendEvent(ctx, tx, &convID, nil, "member.added", memberChange{Addr: a, By: a})
	if err != nil {
		return err
	}
	_, err = tx.Exec(ctx, `INSERT INTO members (conv_id, user_id, role, joined_seq) VALUES ($1, $2, 'owner', $3)`, convID, userID, seq)
	return err
}

// OpenedShared makes the chat a bridge's {addr} answer to a shared
// bridge.open names.
func (s *Store) OpenedShared(ctx context.Context, b *Bridge, person User, addr string) (string, error) {
	u, isOwner, err := s.ActAsTarget(ctx, b, addr)
	if err != nil || isOwner {
		return "", herr.BadRequestf("addr must be someone on this bridge's network (PUT /bridge/users first)")
	}
	return s.SharedConv(ctx, b, person, u.ID)
}

// --- starting calls ---

// bridgedDirect is the bridged person of a direct conversation, "" if none.
func bridgedDirect(ctx context.Context, q querier, convID string) (id, localpart string, err error) {
	err = q.QueryRow(ctx, `SELECT u.id, u.localpart FROM conversations c JOIN members mb ON mb.conv_id = c.id AND mb.left_seq IS NULL
		JOIN users u ON u.id = mb.user_id AND u.kind = 'bridged' WHERE c.id=$1 AND c.type = 'direct'`, convID).Scan(&id, &localpart)
	if errors.Is(err, pgx.ErrNoRows) {
		return "", "", nil
	}
	return id, localpart, err
}

// pickLine is the line a person's call uses: the one asked for, else the
// one last used in this conversation, else their own, else the first.
func (s *Store) pickLine(ctx context.Context, q querier, me User, convID, net, want string) (lineRef, error) {
	lines := s.linesOf(me.ID, net)
	if len(lines) == 0 {
		if b := s.BridgeOfOwner(me.ID, net); b != nil {
			if e := b.UseErr(); e != nil {
				return lineRef{}, e
			}
			if !b.AllowCalls && slices.Contains(b.Features, FeatCalls) {
				return lineRef{}, herr.Forbiddenf("An admin must allow calls on the " + b.Name + " bridge first (Settings › Bridges).")
			}
		}
		return lineRef{}, herr.Forbiddenf("You have no line to call from here.")
	}
	if want == "" {
		err := q.QueryRow(ctx, `SELECT bridge_id || '/' || line FROM calls WHERE conv_id=$1 AND caller_id=$2 AND bridge_id IS NOT NULL
			ORDER BY started_at DESC LIMIT 1`, convID, me.ID).Scan(&want)
		if err != nil && !errors.Is(err, pgx.ErrNoRows) {
			return lineRef{}, err
		}
		for _, r := range lines {
			if r.id() == want {
				return r, nil
			}
		}
		return lines[0], nil
	}
	for _, r := range lines {
		if r.id() == want {
			return r, nil
		}
	}
	return lineRef{}, herr.Forbiddenf("You can't call from that line.")
}

// bridgeCallFor checks a person's call to a bridged person and says who
// carries it.
func (s *Store) bridgeCallFor(ctx context.Context, q querier, me User, convID, kind, want, remoteID, remoteLP string) (*bridgeCall, error) {
	if kind != "audio" {
		return nil, herr.BadRequestf("Calls through a bridge are voice only.")
	}
	r, err := s.pickLine(ctx, q, me, convID, NetOf(remoteLP), want)
	if err != nil {
		return nil, err
	}
	if !s.Live(r.b).Connected {
		return nil, herr.New(herr.BridgeOffline, "The "+r.b.Name+" bridge isn't running, so calls can't go out right now.")
	}
	left, err := s.minutesLeft(ctx, q, r.b, r.l.ID, me.ID)
	if err != nil {
		return nil, err
	}
	if left <= 0 {
		return nil, herr.Forbiddenf("You've used your minutes on " + r.l.Label + " for now.")
	}
	return &bridgeCall{Bridge: r.b.ID, Line: r.l.ID, Label: r.l.Label, Person: me.ID, Remote: remoteID, RemoteState: RemoteDialing}, nil
}

// onACall: the person is connected to, or placing, some call.
func onACall(ctx context.Context, q querier, userID, except string) (bool, error) {
	var busy bool
	err := q.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM calls WHERE state <> 'ended' AND id <> $2
		AND ($1 = ANY(participants) OR (state = 'ringing' AND caller_id = $1)))`, userID, except).Scan(&busy)
	return busy, err
}

// insertCall writes a call the far side starts (an incoming or handed-over
// one) and its call.started.
func (s *Store) insertCall(ctx context.Context, tx pgx.Tx, convID, device string, br *bridgeCall) (*CallResult, error) {
	id := ids.New(ids.Call)
	if _, err := tx.Exec(ctx, `INSERT INTO calls (id, conv_id, kind, caller_id, caller_device) VALUES ($1, $2, 'audio', $3, $4)`,
		id, convID, br.Remote, device); err != nil {
		if isUnique(err, "calls_one_live") {
			return nil, herr.New(herr.ConflictCall, "there is already a call in this conversation")
		}
		return nil, err
	}
	if err := saveBridgeCall(ctx, tx, id, br); err != nil {
		return nil, err
	}
	c, err := s.loadCall(ctx, tx, id)
	if err != nil {
		return nil, err
	}
	return &CallResult{Call: c, CallerID: br.Remote, Started: true}, nil
}

// BridgeStartCall is an incoming call on one of the bridge's lines. When
// the owner is already on a call it is logged as missed, and returned ended.
//
// Nobody rings, and the call comes back already missed, when missed says
// that it can't be taken, or when the portal waits in the owner's requests
// (§6.10): the call and a voicemail are there for them to find.
// allow is asked, before anything is written, whether there may be another
// call that rings, or another that is only logged.
func (s *Store) BridgeStartCall(ctx context.Context, b *Bridge, convID, line string, missed bool, allow func(rings bool) error) (*CallResult, error) {
	if !b.CallsOK() {
		return nil, herr.Forbiddenf("an admin hasn't allowed this bridge to carry calls")
	}
	l := b.line(line)
	if l == nil {
		return nil, herr.BadRequestf("line is one of the lines this bridge declared")
	}
	var hold *string
	err := s.Pool.QueryRow(ctx, `SELECT om.hold FROM conversations c JOIN members om ON om.conv_id = c.id AND om.user_id = $3
		WHERE c.id = $1 AND c.bridge_id = $2 AND om.left_seq IS NULL`, convID, b.ID, b.OwnerID).Scan(&hold)
	switch {
	case errors.Is(err, pgx.ErrNoRows):
		return nil, herr.NotFoundf("no such portal")
	case err != nil:
		return nil, err
	case hold != nil && *hold == HoldRequest:
		missed = true
	case hold != nil: // declined: to the bridge it doesn't exist
		return nil, herr.NotFoundf("no such portal")
	}
	remote, _, err := bridgedDirect(ctx, s.Pool, convID)
	if err != nil {
		return nil, err
	}
	if remote == "" {
		return nil, herr.BadRequestf("a bridge carries calls only in its direct portals")
	}
	if x, err := s.callStopFor(ctx, s.Pool, b.OwnerID, convID, remote); err != nil {
		return nil, err
	} else if x.yes() {
		missed = true // a child's quiet hours or calls setting: voicemail takes it
	}
	var res *CallResult
	err = s.inConvTx(ctx, convID, "", func(tx pgx.Tx, _ string) error {
		var live bool
		if err := tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM calls WHERE conv_id=$1 AND state <> 'ended')`, convID).Scan(&live); err != nil {
			return err
		}
		if live {
			return herr.New(herr.ConflictCall, "there is already a call in this conversation")
		}
		busy, err := onACall(ctx, tx, b.OwnerID, "")
		if err != nil {
			return err
		}
		if err := allow(!busy && !missed); err != nil {
			return err
		}
		if res, err = s.insertCall(ctx, tx, convID, b.DeviceID, &bridgeCall{Bridge: b.ID, Line: l.ID, Label: l.Label,
			Person: b.OwnerID, Remote: remote, RemoteState: RemoteCalling}); err != nil {
			return err
		}
		if busy || missed {
			res.Started = false
			return s.updateCall(ctx, tx, res.Call.ID, res, func(k *callRow) error {
				if busy {
					k.br.RemoteState = RemoteBusy
				}
				k.end(EndMissed, time.Now())
				return nil
			})
		}
		_, err = appendEvent(ctx, tx, &convID, nil, "call.started", res.Call)
		return err
	})
	return res, err
}

// CallByID reads one call, with no access check: for the server itself.
func (s *Store) CallByID(ctx context.Context, id string) (*Call, error) {
	return s.loadCall(ctx, s.Pool, id)
}

// BridgeCall is a call in progress as its bridge's list has it: what is
// needed to end it, and not who is talking with whom.
type BridgeCall struct {
	ID        string    `json:"id"`
	State     string    `json:"state"`
	Line      string    `json:"line"`
	StartedAt time.Time `json:"started_at"`
}

// BridgeCalls lists the calls in progress a bridge carries.
func (s *Store) BridgeCalls(ctx context.Context, b *Bridge) ([]BridgeCall, error) {
	rows, err := s.Pool.Query(ctx, `SELECT id FROM calls WHERE bridge_id=$1 AND state <> 'ended' ORDER BY id`, b.ID)
	if err != nil {
		return nil, err
	}
	list, err := pgx.CollectRows(rows, pgx.RowTo[string])
	if err != nil {
		return nil, err
	}
	m, err := s.loadCalls(ctx, s.Pool, list)
	out := []BridgeCall{}
	for _, id := range list {
		if c := m[id]; c != nil && c.Line != nil {
			out = append(out, BridgeCall{c.ID, c.State, c.Line.ID, c.StartedAt})
		}
	}
	return out, err
}

// withoutNumbers takes the far side out of a bridge's events about calls
// that are over and weren't its owner's: it needed the number to dial, and
// its feed isn't a log of whom the others call.
func (s *Store) withoutNumbers(ctx context.Context, q querier, b *Bridge, evs []Event) error {
	calls := map[int]*Call{}
	var ids []string
	for i, e := range evs {
		var c Call
		if strings.HasPrefix(e.Type, "call.") && json.Unmarshal(e.Data, &c) == nil && c.Remote != nil {
			calls[i] = &c
			ids = append(ids, c.ID)
		}
	}
	if len(ids) == 0 {
		return nil
	}
	rows, err := q.Query(ctx, `SELECT id FROM calls WHERE id = ANY($1) AND state = 'ended' AND person IS DISTINCT FROM $2`, ids, b.OwnerID)
	if err != nil {
		return err
	}
	over, err := pgx.CollectRows(rows, pgx.RowTo[string])
	if err != nil {
		return err
	}
	for i, c := range calls {
		if !slices.Contains(over, c.ID) {
			continue
		}
		addr := c.Remote.Addr
		c.Remote.Addr = ""
		if c.By == addr {
			c.By = ""
		}
		c.Participants = slices.DeleteFunc(c.Participants, func(a string) bool { return a == addr })
		if evs[i].Data, err = json.Marshal(c); err != nil {
			return err
		}
	}
	return nil
}

func cleanReason(r string) string {
	r = strings.TrimSpace(strings.ToValidUTF8(r, ""))
	if utf8.RuneCountInString(r) > 200 {
		r = string([]rune(r)[:200])
	}
	return r
}

// withBridgeCall is withCall for the bridge that carries the call.
func (s *Store) withBridgeCall(ctx context.Context, b *Bridge, callID string, fn func(k *callRow, res *CallResult) error) (*CallResult, error) {
	return s.withCall(ctx, callID, "", func(_ pgx.Tx, k *callRow, _ string, res *CallResult) error {
		if k.br.Bridge != b.ID {
			return herr.NotFoundf("no such call")
		}
		return fn(k, res)
	})
}

// BridgeProgress records how the far side is doing.
func (s *Store) BridgeProgress(ctx context.Context, b *Bridge, callID, state, reason string) (*CallResult, error) {
	return s.withBridgeCall(ctx, b, callID, func(k *callRow, res *CallResult) error {
		if k.State == CallEnded {
			return nil
		}
		now := time.Now()
		if k.CallerID == k.br.Remote { // it called
			switch {
			case state != RemoteVoicemail:
				return herr.BadRequestf("an incoming call's only progress is voicemail")
			case k.State == CallRinging:
				k.br.RemoteState = state
			}
			return nil
		}
		if k.br.RemoteState == RemoteAnswered {
			return nil // late news
		}
		switch state {
		case RemoteRinging:
		case RemoteAnswered:
			if err := joinCall(k, k.br.Remote, res); err != nil {
				return err
			}
			res.Answered = false // nobody's devices to quiet
		case RemoteBusy, RemoteNoAnswer:
			k.end(EndMissed, now)
		case RemoteRefused:
			k.end(EndDeclined, now)
		case RemoteFailed:
			k.end(EndFailed, now)
		default:
			return herr.BadRequestf("state is ringing, answered, busy, no_answer, refused, failed or voicemail")
		}
		k.br.RemoteState, k.br.RemoteReason = state, cleanReason(reason)
		if k.State == CallEnded {
			k.br.RemoteLeft = true
		}
		return nil
	})
}

// BridgeEndCall: the far side hung up or gave up.
func (s *Store) BridgeEndCall(ctx context.Context, b *Bridge, callID, reason string) (*CallResult, error) {
	return s.withBridgeCall(ctx, b, callID, func(k *callRow, _ *CallResult) error {
		if k.State == CallEnded {
			return nil
		}
		k.br.RemoteLeft = true
		if r := cleanReason(reason); r != "" {
			k.br.RemoteReason = r
		}
		k.end(k.hangupReason(), time.Now())
		return nil
	})
}

var currencyRE = regexp.MustCompile(`^[A-Z]{3}$`)

// BridgeCallCost records what a call cost, as the bridge estimates it.
func (s *Store) BridgeCallCost(ctx context.Context, b *Bridge, callID string, amount float64, currency string) error {
	if !(amount >= 0 && amount < 1e6) || !currencyRE.MatchString(currency) {
		return herr.BadRequestf("amount is 0 or more, currency three capital letters")
	}
	t, err := s.Pool.Exec(ctx, `UPDATE calls SET cost=$3, currency=$4 WHERE id=$1 AND bridge_id=$2`, callID, b.ID, amount, currency)
	if err == nil && t.RowsAffected() == 0 {
		return herr.NotFoundf("no such call")
	}
	return err
}

// --- during the call ---

// EndForAccess ends a call whose person was taken off its line.
func (s *Store) EndForAccess(ctx context.Context, callID string) (*CallResult, error) {
	return s.withCall(ctx, callID, "", func(_ pgx.Tx, k *callRow, _ string, _ *CallResult) error {
		if k.State != CallEnded {
			k.br.RemoteReason = "Your access to this line was removed."
			k.end(k.hangupReason(), time.Now())
		}
		return nil
	})
}

// observeBridgeCall is ObserveCall for a call through a bridge: it ends
// when either side is gone, however the bridge or the person's app died.
func (s *Store) observeBridgeCall(ctx context.Context, tx pgx.Tx, k *callRow, observed []string, t CallTiming) error {
	now := time.Now()
	b := s.BridgeByID(k.br.Bridge)
	out := k.CallerID != k.br.Remote
	end := func(how, remote, why string) error {
		if remote != "" {
			k.br.RemoteState = remote
		}
		if why != "" {
			k.br.RemoteReason = why
		}
		k.end(how, now)
		return nil
	}
	if !b.mayCall(k.br.Person, k.br.Line) {
		return end(k.hangupReason(), "", "This line can't be used any more.")
	}
	if out && k.br.Person != b.OwnerID {
		if left, err := s.minutesLeft(ctx, tx, b, k.br.Line, k.br.Person); err != nil {
			return err
		} else if left <= 0 {
			return end(k.hangupReason(), "", "You've used your minutes on this line for now.")
		}
	}
	if observed != nil {
		users, err := s.callUsers(ctx, tx, k, observed)
		if err != nil {
			return err
		}
		k.observe(users)
		bridgeIn, personIn := slices.Contains(observed, b.DeviceID), slices.Contains(users, k.br.Person)
		seen := k.br.PersonSeen
		if personIn {
			k.br.PersonSeen = true
		}
		if k.State == CallRinging && len(k.Joined) >= 2 {
			k.State = CallActive
			if k.AnsweredAt == nil {
				k.AnsweredAt = &now
			}
		}
		broken := !personIn || !bridgeIn
		if k.AnsweredAt == nil {
			broken = out && seen && !personIn || !out && !bridgeIn
		}
		switch {
		case !broken:
			k.EmptySince = nil
		case k.EmptySince == nil:
			k.EmptySince = &now
		case now.Sub(*k.EmptySince) >= t.EmptyGrace:
			if k.AnsweredAt != nil && personIn {
				k.br.RemoteLeft = true
				return end(EndFailed, "", "The connection to the other side was lost.")
			}
			return end(k.hangupReason(), "", "")
		}
	}
	if k.State != CallRinging {
		return nil
	}
	age := now.Sub(k.StartedAt)
	switch {
	case out && k.br.RemoteState == RemoteDialing && age >= t.RingTimeout/3:
		k.br.RemoteLeft = true
		return end(EndFailed, RemoteFailed, "The "+b.Name+" bridge didn't place this call.")
	case out && age >= 2*t.RingTimeout:
		return end(EndMissed, RemoteNoAnswer, "")
	case !out && k.br.RemoteState == RemoteVoicemail && age >= maxVoicemail:
		return end(EndMissed, "", "")
	case !out && k.br.RemoteState != RemoteVoicemail && age >= t.RingTimeout:
		return end(EndMissed, "", "")
	}
	return nil
}

// callUsers maps connected devices to people. In a call through a bridge
// the bridge's device stands for the bridged person, once they answered.
func (s *Store) callUsers(ctx context.Context, q querier, k *callRow, devices []string) ([]string, error) {
	if k.br.Bridge == "" {
		return usersOfDevices(ctx, q, devices)
	}
	b := s.BridgeByID(k.br.Bridge)
	rest := make([]string, 0, len(devices))
	bridgeIn := false
	for _, d := range devices {
		if b != nil && d == b.DeviceID {
			bridgeIn = true
			continue
		}
		rest = append(rest, d)
	}
	users, err := usersOfDevices(ctx, q, rest)
	if bridgeIn && (k.CallerID == k.br.Remote || k.br.RemoteState == RemoteAnswered) {
		users = append(users, k.br.Remote)
	}
	return users, err
}

// callAccess is who may have media in a call through a bridge.
type callAccess struct{ bridge, line, person, remote, remoteLP, fed string }

func (s *Store) callAccess(ctx context.Context, callID string) (*callAccess, error) {
	if !ids.ValidCall(callID) {
		return nil, herr.NotFoundf("no such call")
	}
	a := &callAccess{}
	err := s.Pool.QueryRow(ctx, `SELECT coalesce(k.bridge_id,''), coalesce(k.line,''), coalesce(k.person,''), coalesce(k.remote_user,''), coalesce(u.localpart,''), c.federation
		FROM calls k JOIN conversations c ON c.id = k.conv_id LEFT JOIN users u ON u.id = k.remote_user WHERE k.id=$1 AND k.state <> 'ended'`, callID).
		Scan(&a.bridge, &a.line, &a.person, &a.remote, &a.remoteLP, &a.fed)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, herr.NotFoundf("no such call")
	}
	return a, err
}

// BridgeMediaCheck says whether a bridge may have media in a call: only one
// it carries, on a line that person may still use, as the bridged person.
func (s *Store) BridgeMediaCheck(ctx context.Context, b *Bridge, callID string) (userID, addr string, err error) {
	a, err := s.callAccess(ctx, callID)
	if err != nil {
		return "", "", err
	}
	if a.bridge == "" || a.bridge != b.ID || !b.mayCall(a.person, a.line) {
		return "", "", herr.Forbiddenf("a bridge can only be in the calls it carries")
	}
	return a.remote, s.addr(a.remoteLP, a.fed), nil
}

// CallIsBridged reports whether a call goes through a bridge.
func (s *Store) CallIsBridged(ctx context.Context, callID string) (bool, error) {
	a, err := s.callAccess(ctx, callID)
	if err != nil {
		return false, err
	}
	return a.bridge != "", nil
}

// --- usage ---

// LineUsage is a day's totals for one person on one line. It never says
// whom they called.
type LineUsage struct {
	Day      string   `json:"day"`
	Line     string   `json:"line"`
	Addr     string   `json:"addr"`
	Calls    int      `json:"calls"`
	Seconds  int      `json:"seconds"`
	Cost     *float64 `json:"cost,omitempty"`
	Currency *string  `json:"currency,omitempty"`
}

// Usage totals the calls of a bridge's lines (bridgeID), or one person's own
// on every line (userID). A child's are only for the child: guardians and
// admins learn nothing of what they do (spec §6.13).
func (s *Store) Usage(ctx context.Context, bridgeID, userID string, days int) ([]LineUsage, error) {
	rows, err := s.Pool.Query(ctx, `SELECT to_char(k.started_at AT TIME ZONE 'UTC', 'YYYY-MM-DD') AS day, k.bridge_id || '/' || k.line, u.localpart,
		count(*)::int, coalesce(sum(extract(epoch FROM coalesce(k.ended_at, now()) - k.answered_at)), 0)::int, sum(k.cost)::float8, max(k.currency)
		FROM calls k JOIN users u ON u.id = k.person
		WHERE k.bridge_id IS NOT NULL AND ($1 = '' OR k.bridge_id = $1) AND ($2 = '' OR k.person = $2) AND k.answered_at IS NOT NULL
		  AND ($2 <> '' OR NOT EXISTS (SELECT 1 FROM children WHERE user_id = k.person))
		  AND k.started_at > now() - make_interval(days => $3)
		GROUP BY 1, 2, 3 ORDER BY 1 DESC, 2, 3`, bridgeID, userID, days)
	if err != nil {
		return nil, err
	}
	out, err := pgx.CollectRows(rows, pgx.RowToStructByPos[LineUsage])
	if out == nil {
		out = []LineUsage{}
	}
	return out, err
}
