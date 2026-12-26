// SPDX-License-Identifier: AGPL-3.0-or-later

package store

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"slices"
	"time"

	"github.com/jackc/pgx/v5"

	"homewren/internal/herr"
	"homewren/internal/ids"
)

// Call states and end reasons (spec §6.9).
const (
	CallRinging = "ringing"
	CallActive  = "active"
	CallEnded   = "ended"

	EndHangup   = "hangup"
	EndDeclined = "declined"
	EndMissed   = "missed"
	EndFailed   = "failed"
)

// CallResult says what a call operation did, so the API layer can wake
// clients and send pushes after the transaction commits.
type CallResult struct {
	Call     *Call
	CallerID string
	Started  bool     // call.started written: ring the other members
	Changed  bool     // call.updated written
	Ended    bool     // call.ended and the hfcp.call message written
	Answered bool     // the acting user joined for the first time: stop ringing on their other devices
	Declined bool     // the acting user declined: stop ringing on their other devices
	MsgID    string   // the hfcp.call message, when Ended
	MsgN     int64    //
	SawIt    []string // users besides the caller who took part or declined: the log message is already read for them
	Addr     string   // the acting user's address in this conversation (start and join: for the media token)
}

// CallTiming are the poller's limits (see config).
type CallTiming struct {
	RingTimeout time.Duration
	EmptyGrace  time.Duration
}

// callRow is a call as stored.
type callRow struct {
	ID, Conv, Kind, CallerID, CallerDevice, State string
	StartedAt                                     time.Time
	AnsweredAt, EndedAt, EmptySince               *time.Time
	EndReason                                     *string
	Participants, Joined, Declined                []string // user ids
	ConvType, Fed                                 string
	br                                            bridgeCall // a call through a bridge (bridge_calls.go)
	RecID, RecBy                                  string     // the recording in progress (recordings.go)
	RecSince                                      *time.Time
	Recorded                                      bool
	touched                                       bool // something else shown changed: call.updated
}

func (k *callRow) clone() callRow {
	c := *k
	c.Participants = slices.Clone(k.Participants)
	c.Joined = slices.Clone(k.Joined)
	c.Declined = slices.Clone(k.Declined)
	return c
}

// end finishes the call in memory; saveCall writes call.ended and the log message.
func (k *callRow) end(reason string, now time.Time) {
	k.State, k.EndedAt, k.EndReason = CallEnded, &now, &reason
	k.Participants, k.EmptySince = []string{}, nil
	k.clearRecording()
}

// hangupReason: an answered call was a call; an unanswered one was missed,
// whoever gave up first.
func (k *callRow) hangupReason() string {
	if k.AnsweredAt != nil {
		return EndHangup
	}
	return EndMissed
}

// observe records which users the media server says are connected (see usersOfDevices).
func (k *callRow) observe(users []string) {
	k.Participants = cleanUsers(users)
	for _, u := range k.Participants {
		k.Joined = addUser(k.Joined, u)
	}
}

func addUser(list []string, u string) []string {
	if slices.Contains(list, u) {
		return list
	}
	list = append(list, u)
	slices.Sort(list)
	return list
}

// cleanUsers keeps valid user ids, sorted and without duplicates.
func cleanUsers(in []string) []string {
	out := []string{}
	for _, u := range in {
		if ids.ValidUser(u) {
			out = append(out, u)
		}
	}
	slices.Sort(out)
	return slices.Compact(out)
}

// usersOfDevices maps media sessions (device ids) to their users,
// without duplicates: one user may be in a call from several devices.
// Unknown identities are dropped.
func usersOfDevices(ctx context.Context, q querier, devices []string) ([]string, error) {
	if len(devices) == 0 {
		return []string{}, nil
	}
	rows, err := q.Query(ctx, `SELECT DISTINCT user_id FROM devices WHERE id = ANY($1)`, devices)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, pgx.RowTo[string])
}

func timeEq(a, b *time.Time) bool {
	return (a == nil) == (b == nil) && (a == nil || a.Equal(*b))
}

// lockCall locks a call row; the caller has already locked its conversation.
func lockCall(ctx context.Context, tx pgx.Tx, callID string) (*callRow, error) {
	k := &callRow{}
	err := tx.QueryRow(ctx, `SELECT k.id, k.conv_id, k.kind, k.caller_id, k.caller_device, k.state, k.started_at,
		k.answered_at, k.ended_at, k.empty_since, k.end_reason, k.participants, k.joined, k.declined, c.type, c.federation,
		coalesce(k.rec_id, ''), coalesce(k.rec_by, ''), k.rec_since, k.recorded, `+bridgeCallCols+`
		FROM calls k JOIN conversations c ON c.id = k.conv_id WHERE k.id=$1 FOR NO KEY UPDATE OF k`, callID).
		Scan(append([]any{&k.ID, &k.Conv, &k.Kind, &k.CallerID, &k.CallerDevice, &k.State, &k.StartedAt,
			&k.AnsweredAt, &k.EndedAt, &k.EmptySince, &k.EndReason, &k.Participants, &k.Joined, &k.Declined, &k.ConvType, &k.Fed,
			&k.RecID, &k.RecBy, &k.RecSince, &k.Recorded}, k.br.dest()...)...)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, herr.NotFoundf("no such call")
	}
	return k, err
}

// takesVoicemail says of call k in conversation c: it is an ordinary direct
// call nobody answered, and the person called is someone here who lets
// people leave a message. For someone on another server, that server says so
// (fed_voicemail, spec §12.11).
const takesVoicemail = `(k.bridge_id IS NULL AND k.answered_at IS NULL AND c.type = 'direct' AND c.shared_to IS NULL AND (k.fed_voicemail OR c.host IS NULL AND EXISTS (
	SELECT 1 FROM members vm JOIN users vu ON vu.id = vm.user_id
	WHERE vm.conv_id = k.conv_id AND vm.user_id <> k.caller_id AND vm.left_seq IS NULL AND vm.hold IS NULL
	AND vu.kind = 'person' AND vu.domain IS NULL AND vu.disabled_at IS NULL AND vu.voicemail)))`

// loadCalls renders calls, with addresses in the form for each conversation.
func (s *Store) loadCalls(ctx context.Context, q querier, callIDs []string) (map[string]*Call, error) {
	rows, err := q.Query(ctx, `SELECT k.id, k.conv_id, k.kind, u.localpart, c.federation, k.state, k.started_at,
		k.answered_at, k.ended_at, k.end_reason,
		ARRAY(SELECT pu.localpart FROM unnest(k.participants) AS p(uid) JOIN users pu ON pu.id = p.uid ORDER BY pu.localpart),
		ARRAY(SELECT du.localpart FROM unnest(k.declined) AS d(uid) JOIN users du ON du.id = d.uid ORDER BY du.localpart),
		coalesce(ru.localpart, ''), coalesce(tu.localpart, ''), coalesce(fu.localpart, ''), `+takesVoicemail+`, coalesce(xu.localpart, ''), k.rec_since, k.recorded, `+bridgeCallCols+`
		FROM calls k JOIN users u ON u.id = k.caller_id JOIN conversations c ON c.id = k.conv_id
		LEFT JOIN users ru ON ru.id = k.remote_user LEFT JOIN users tu ON tu.id = k.xfer_to LEFT JOIN users fu ON fu.id = k.from_by LEFT JOIN users xu ON xu.id = k.rec_by
		WHERE k.id = ANY($1)`, callIDs)
	if err != nil {
		return nil, err
	}
	out := map[string]*Call{}
	for rows.Next() {
		c := &Call{}
		var by, fed, remote, to, fromBy, recBy string
		var recSince *time.Time
		var parts, declined []string
		var br bridgeCall
		if err := rows.Scan(append([]any{&c.ID, &c.Conv, &c.Kind, &by, &fed, &c.State, &c.StartedAt,
			&c.AnsweredAt, &c.EndedAt, &c.EndReason, &parts, &declined, &remote, &to, &fromBy, &c.TakesVoicemail, &recBy, &recSince, &c.Recorded}, br.dest()...)...); err != nil {
			return nil, err
		}
		fillBridgeCall(c, &br, remote, to, fromBy)
		c.By = s.addr(by, fed)
		if recSince != nil {
			c.Recording = &CallRecording{By: s.addr(recBy, fed), Since: recSince.UTC()}
		}
		c.Participants = make([]string, len(parts))
		for i, p := range parts {
			c.Participants[i] = s.addr(p, fed)
		}
		c.Declined = make([]string, len(declined))
		for i, d := range declined {
			c.Declined[i] = s.addr(d, fed)
		}
		c.StartedAt = c.StartedAt.UTC()
		for _, t := range []**time.Time{&c.AnsweredAt, &c.EndedAt} {
			if *t != nil {
				u := (*t).UTC()
				*t = &u
			}
		}
		out[c.ID] = c
	}
	return out, rows.Err()
}

func (s *Store) loadCall(ctx context.Context, q querier, callID string) (*Call, error) {
	cs, err := s.loadCalls(ctx, q, []string{callID})
	if err != nil {
		return nil, err
	}
	if c := cs[callID]; c != nil {
		return c, nil
	}
	return nil, herr.NotFoundf("no such call")
}

// inConvTx runs fn in a transaction holding the conversation row lock (lock
// order: conversation, call, event_seq). With userID set, the user must be a
// current member; fn gets their role.
func (s *Store) inConvTx(ctx context.Context, convID, userID string, fn func(tx pgx.Tx, role string) error) error {
	return s.inTx(ctx, func(tx pgx.Tx) error {
		if _, _, err := lockConv(ctx, tx, convID); err != nil {
			return err
		}
		role := ""
		if userID != "" {
			r, ok, err := memberRole(ctx, tx, convID, userID)
			if err != nil {
				return err
			}
			if !ok {
				return herr.NotFoundf("no such conversation")
			}
			role = r
		}
		return fn(tx, role)
	})
}

// withCall locks a call (after its conversation), lets fn change it, then
// saves it and writes the events. userID, if set, must be a current member
// of the call's conversation, else the call is not_found.
func (s *Store) withCall(ctx context.Context, callID, userID string, fn func(tx pgx.Tx, k *callRow, role string, res *CallResult) error) (*CallResult, error) {
	if !ids.ValidCall(callID) {
		return nil, herr.NotFoundf("no such call")
	}
	var convID string
	err := s.Pool.QueryRow(ctx, `SELECT conv_id FROM calls WHERE id=$1`, callID).Scan(&convID)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, herr.NotFoundf("no such call")
	}
	if err != nil {
		return nil, err
	}
	res := &CallResult{}
	err = s.inConvTx(ctx, convID, userID, func(tx pgx.Tx, role string) error {
		return s.updateCall(ctx, tx, callID, res, func(k *callRow) error { return fn(tx, k, role, res) })
	})
	if e := herr.As(err); e != nil && e.Code == herr.NotFound && e.Message == "no such conversation" {
		return nil, herr.NotFoundf("no such call") // not a member (any more)
	}
	if err != nil {
		return nil, err
	}
	return res, nil
}

// updateCall locks a call, applies fn and saves the result: call.updated
// when its state, answer time, participants or declines changed, or
// call.ended and the hfcp.call message when fn ended it.
func (s *Store) updateCall(ctx context.Context, tx pgx.Tx, callID string, res *CallResult, fn func(k *callRow) error) error {
	k, err := lockCall(ctx, tx, callID)
	if err != nil {
		return err
	}
	before := k.clone()
	if err := fn(k); err != nil {
		return err
	}
	res.CallerID = k.CallerID
	changed := k.State != before.State || !timeEq(k.AnsweredAt, before.AnsweredAt) ||
		!slices.Equal(k.Participants, before.Participants) || !slices.Equal(k.Declined, before.Declined) || k.br.shown() != before.br.shown() ||
		k.RecID != before.RecID || k.touched
	if k.br != before.br {
		if err := saveBridgeCall(ctx, tx, k.ID, &k.br); err != nil {
			return err
		}
	}
	dirty := changed || !slices.Equal(k.Joined, before.Joined) || !timeEq(k.EmptySince, before.EmptySince)
	if dirty {
		if _, err := tx.Exec(ctx, `UPDATE calls SET state=$2, answered_at=$3, ended_at=$4, end_reason=$5,
			participants=$6, joined=$7, declined=$8, empty_since=$9, rec_id=NULLIF($10,''), rec_by=NULLIF($11,''), rec_since=$12, recorded=$13 WHERE id=$1`,
			k.ID, k.State, k.AnsweredAt, k.EndedAt, k.EndReason, k.Participants, k.Joined, k.Declined, k.EmptySince,
			k.RecID, k.RecBy, k.RecSince, k.Recorded); err != nil {
			return err
		}
	}
	if res.Call, err = s.loadCall(ctx, tx, callID); err != nil {
		return err
	}
	switch {
	case k.State == CallEnded && before.State != CallEnded:
		res.Ended = true
		return s.endCallTx(ctx, tx, k, res)
	case changed:
		res.Changed = true
		_, err = appendEvent(ctx, tx, &k.Conv, nil, "call.updated", res.Call)
	}
	return err
}

// endCallTx writes call.ended and the hfcp.call log message, sent from the
// caller's device. The message counts as read for everyone who took part in
// the call or declined it, so only missed calls are unread (spec §6.9).
// The conversation and call rows are locked; event_seq comes last.
func (s *Store) endCallTx(ctx context.Context, tx pgx.Tx, k *callRow, res *CallResult) error {
	var n int64
	if err := tx.QueryRow(ctx, `UPDATE conversations SET last_n = last_n + 1 WHERE id=$1 RETURNING last_n`, k.Conv).Scan(&n); err != nil {
		return err
	}
	readers := []string{k.CallerID}
	for _, u := range append(slices.Clone(k.Joined), k.Declined...) {
		readers = addUser(readers, u)
	}
	rows, err := tx.Query(ctx, `UPDATE members mb SET read_n=$3 FROM users u
		WHERE u.id = mb.user_id AND mb.conv_id=$1 AND mb.user_id = ANY($2) AND mb.left_seq IS NULL AND mb.read_n < $3
		RETURNING mb.user_id, u.localpart`, k.Conv, readers, n)
	if err != nil {
		return err
	}
	type reader struct{ id, lp string }
	advanced, err := pgx.CollectRows(rows, func(r pgx.CollectableRow) (reader, error) {
		var x reader
		return x, r.Scan(&x.id, &x.lp)
	})
	if err != nil {
		return err
	}
	fed, err := convFed(ctx, tx, k.Conv)
	if err != nil {
		return err
	}
	for _, u := range readers {
		if u != k.CallerID {
			res.SawIt = append(res.SawIt, u)
		}
	}
	if _, err := appendEvent(ctx, tx, &k.Conv, nil, "call.ended", res.Call); err != nil {
		return err
	}
	msgID := ids.New(ids.Message)
	seq, err := appendEvent(ctx, tx, &k.Conv, nil, "msg.new", msgRef{ID: msgID})
	if err != nil {
		return err
	}
	txn := "hfcp.call:" + k.ID
	hash := sha256.Sum256([]byte(txn))
	if _, err := tx.Exec(ctx, `INSERT INTO messages (id, conv_id, n, seq, sender_id, device_id, txn, txn_hash, type, body, fallback, call_id)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, 'hfcp.call', NULL, $9, $10)`,
		msgID, k.Conv, n, seq, k.CallerID, k.CallerDevice, txn, hash[:], CallFallback(res.Call), k.ID); err != nil {
		return err
	}
	for _, r := range advanced {
		if r.id == k.CallerID {
			continue // as with any message, sending moves the sender's marker silently
		}
		if _, err := appendEvent(ctx, tx, &k.Conv, nil, "read.updated", struct {
			Addr string `json:"addr"`
			N    int64  `json:"n"`
		}{s.addr(r.lp, fed), n}); err != nil {
			return err
		}
	}
	res.MsgID, res.MsgN = msgID, n
	return nil
}

// CallFallback is the plain text of a call's log message.
func CallFallback(c *Call) string {
	kind := "voice"
	if c.Kind == "video" {
		kind = "video"
	}
	reason := ""
	if c.EndReason != nil {
		reason = *c.EndReason
	}
	if c.Remote != nil {
		switch c.Remote.State {
		case RemoteBusy:
			if c.By != c.Remote.Addr {
				return "Voice call · Busy"
			}
		case RemoteNoAnswer:
			return "Voice call · No answer"
		}
	}
	switch reason {
	case EndFailed:
		return "Call failed"
	case EndDeclined:
		return "Declined " + kind + " call"
	case EndMissed:
		return "Missed " + kind + " call"
	}
	if c.AnsweredAt == nil || c.EndedAt == nil {
		return "Missed " + kind + " call"
	}
	title := "Voice call"
	if kind == "video" {
		title = "Video call"
	}
	title += " · " + FormatCallDuration(c.EndedAt.Sub(*c.AnsweredAt))
	if c.Recorded {
		title += " · Recorded"
	}
	return title
}

// FormatCallDuration renders a call's length: "42 s", "3 min", "1 h 5 min".
func FormatCallDuration(d time.Duration) string {
	if d < time.Minute {
		return fmt.Sprintf("%d s", int(max(d, 0)/time.Second))
	}
	m := int((d + 30*time.Second) / time.Minute)
	switch {
	case m < 60:
		return fmt.Sprintf("%d min", m)
	case m%60 == 0:
		return fmt.Sprintf("%d h", m/60)
	}
	return fmt.Sprintf("%d h %d min", m/60, m%60)
}

// StartCall starts a call in a conversation, or joins the one in progress
// (whose kind wins). Concurrent starts serialize on the conversation row, so
// the second one joins the first one's call.
// line is the line to call from in a chat with a bridged person (§10.11).
func (s *Store) StartCall(ctx context.Context, me User, deviceID, convID, kind, line string) (*CallResult, error) {
	if kind != "audio" && kind != "video" {
		return nil, herr.BadRequestf("kind must be audio or video")
	}
	res := &CallResult{}
	err := s.inConvTx(ctx, convID, me.ID, func(tx pgx.Tx, _ string) error {
		var live string
		err := tx.QueryRow(ctx, `SELECT id FROM calls WHERE conv_id=$1 AND state <> 'ended'`, convID).Scan(&live)
		if err == nil {
			return s.updateCall(ctx, tx, live, res, func(k *callRow) error {
				res.Addr = s.addr(me.Addr, k.Fed)
				if err := s.childJoins(ctx, tx, me.ID, k.Conv, k.ID, k.CallerID); err != nil {
					return err
				}
				return joinCall(k, me.ID, res)
			})
		}
		if err := s.checkCall(ctx, tx, me.ID, convID); err != nil { // spec §6.13
			return err
		}
		var br *bridgeCall
		if remote, remoteLP, err := bridgedDirect(ctx, tx, convID); err != nil {
			return err
		} else if remote != "" {
			if br, err = s.bridgeCallFor(ctx, tx, me, convID, kind, line, remote, remoteLP); err != nil {
				return err
			}
		}
		if !errors.Is(err, pgx.ErrNoRows) {
			return err
		}
		var others int
		if err := tx.QueryRow(ctx, `SELECT count(*) FROM members WHERE conv_id=$1 AND left_seq IS NULL AND hold IS NULL AND user_id <> $2`,
			convID, me.ID).Scan(&others); err != nil {
			return err
		}
		if others == 0 {
			return herr.BadRequestf("nobody else is in this conversation to call")
		}
		callID := ids.New(ids.Call)
		if _, err := tx.Exec(ctx, `INSERT INTO calls (id, conv_id, kind, caller_id, caller_device) VALUES ($1, $2, $3, $4, $5)`,
			callID, convID, kind, me.ID, deviceID); err != nil {
			return err
		}
		if br != nil {
			if err := saveBridgeCall(ctx, tx, callID, br); err != nil {
				return err
			}
		}
		if br == nil {
			if err := s.hushCall(ctx, tx, convID, callID, me.ID, others == 1); err != nil {
				return err
			}
		}
		if res.Call, err = s.loadCall(ctx, tx, callID); err != nil {
			return err
		}
		res.Started, res.CallerID, res.Addr = true, me.ID, res.Call.By
		_, err = appendEvent(ctx, tx, &convID, nil, "call.started", res.Call)
		return err
	})
	if isUnique(err, "calls_one_live") { // can't happen under the conversation lock; join if it ever does
		return s.StartCall(ctx, me, deviceID, convID, kind, line)
	}
	if err != nil {
		return nil, err
	}
	return res, nil
}

// joinCall: answering (or rejoining). A join by someone other than the
// caller answers the call: it becomes active at once, with the joiner among
// the participants, so the joiner's other devices stop ringing.
func joinCall(k *callRow, userID string, res *CallResult) error {
	if k.State == CallEnded {
		return herr.NotFoundf("the call has ended")
	}
	k.EmptySince = nil
	if userID == k.CallerID {
		return nil
	}
	if !slices.Contains(k.Joined, userID) {
		k.Joined = addUser(k.Joined, userID)
		res.Answered = true
	}
	if k.AnsweredAt == nil {
		now := time.Now()
		k.AnsweredAt = &now
	}
	k.State = CallActive
	k.Participants = addUser(k.Participants, userID)
	return nil
}

// JoinCall answers or rejoins a call in progress.
func (s *Store) JoinCall(ctx context.Context, me User, callID string) (*CallResult, error) {
	return s.withCall(ctx, callID, me.ID, func(tx pgx.Tx, k *callRow, _ string, res *CallResult) error {
		res.Addr = s.addr(me.Addr, k.Fed)
		if err := s.childJoins(ctx, tx, me.ID, k.Conv, k.ID, k.CallerID); err != nil {
			return err
		}
		return joinCall(k, me.ID, res)
	})
}

// DeclineCall: the user won't answer. They join the call's declined list
// (call.updated), so their devices stop ringing; when every other member has
// declined an unanswered call (in a direct conversation, the one other
// member), the call ends as declined.
func (s *Store) DeclineCall(ctx context.Context, me User, callID string) (*CallResult, error) {
	return s.withCall(ctx, callID, me.ID, func(tx pgx.Tx, k *callRow, _ string, res *CallResult) error {
		if k.State == CallEnded {
			return nil
		}
		if me.ID == k.CallerID {
			return herr.BadRequestf("the caller ends a call rather than declining it")
		}
		k.Declined = addUser(k.Declined, me.ID)
		res.Declined = true
		if k.AnsweredAt != nil {
			return nil
		}
		var waiting bool
		if err := tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM members WHERE conv_id=$1 AND left_seq IS NULL AND hold IS NULL
			AND user_id <> $2 AND NOT (user_id = ANY($3)) AND NOT (user_id = ANY((SELECT hushed FROM calls WHERE id=$4)::text[])))`, k.Conv, k.CallerID, k.Declined, k.ID).Scan(&waiting); err != nil {
			return err
		}
		if !waiting {
			k.end(EndDeclined, time.Now())
		}
		return nil
	})
}

// LeaveCall is a client's hint that its device hung up. observed is the
// devices whose media is connected right now (internal/sfu), nil if unknown. The user stays a participant while another of their devices is
// connected. If nobody remains, the call ends at once rather than after the
// poller's grace.
func (s *Store) LeaveCall(ctx context.Context, me User, deviceID, callID string, observed []string) (*CallResult, error) {
	return s.withCall(ctx, callID, me.ID, func(tx pgx.Tx, k *callRow, _ string, _ *CallResult) error {
		if k.State == CallEnded {
			return nil
		}
		if observed == nil {
			k.Participants = slices.DeleteFunc(k.Participants, func(u string) bool { return u == me.ID })
		} else {
			all, err := s.callUsers(ctx, tx, k, observed)
			if err != nil {
				return err
			}
			k.observe(all) // record everyone seen, the leaver included
			rest, err := s.callUsers(ctx, tx, k, slices.DeleteFunc(slices.Clone(observed), func(d string) bool { return d == deviceID }))
			if err != nil {
				return err
			}
			k.Participants = cleanUsers(rest)
		}
		if k.br.Bridge != "" { // one person here: the call is over when they go (or handed over, §10.11)
			if !slices.Contains(k.Participants, me.ID) && (slices.Contains(k.Joined, me.ID) || me.ID == k.CallerID) {
				k.br.handOver()
				k.end(k.hangupReason(), time.Now())
			}
			return nil
		}
		gone := !slices.Contains(k.Participants, me.ID) && (slices.Contains(k.Joined, me.ID) || me.ID == k.CallerID)
		switch {
		case len(k.Participants) == 0 && (len(k.Joined) > 0 || me.ID == k.CallerID),
			// One of two hung up: nobody is left alone in a call, also when
			// the one who hung up was never connected.
			k.State == CallActive && k.ConvType == "direct" && gone:
			k.end(k.hangupReason(), time.Now())
		}
		return nil
	})
}

// EndCall ends a call for everyone: the caller may, and so may an owner of a group.
func (s *Store) EndCall(ctx context.Context, me User, callID string) (*CallResult, error) {
	return s.withCall(ctx, callID, me.ID, func(_ pgx.Tx, k *callRow, role string, _ *CallResult) error {
		if k.State == CallEnded {
			return nil
		}
		if k.br.Bridge != "" && me.ID == k.br.Person {
			k.br.handOver()
		} else if me.ID != k.CallerID && !(k.ConvType == "group" && role == "owner") {
			return herr.Forbiddenf("only the caller or an owner of the group can end the call")
		}
		k.end(k.hangupReason(), time.Now())
		return nil
	})
}

// ObserveCall applies what the media server (internal/sfu, in this process)
// reports. observed is the devices whose media is connected, nil when
// unknown; failed ends an active call as failed.
func (s *Store) ObserveCall(ctx context.Context, callID string, observed []string, failed bool, t CallTiming) (*CallResult, error) {
	return s.withCall(ctx, callID, "", func(tx pgx.Tx, k *callRow, _ string, _ *CallResult) error {
		if k.State == CallEnded {
			return nil
		}
		if k.br.Bridge != "" {
			return s.observeBridgeCall(ctx, tx, k, observed, t)
		}
		now := time.Now()
		if observed != nil {
			users, err := usersOfDevices(ctx, tx, observed)
			if err != nil {
				return err
			}
			k.observe(users)
			if k.State == CallRinging && len(k.Joined) >= 2 {
				k.State = CallActive
				if k.AnsweredAt == nil {
					k.AnsweredAt = &now
				}
			}
			switch {
			case len(k.Participants) > 0:
				k.EmptySince = nil
			case len(k.Joined) == 0:
			case k.EmptySince == nil:
				k.EmptySince = &now
			case now.Sub(*k.EmptySince) >= t.EmptyGrace:
				k.end(k.hangupReason(), now)
				return nil
			}
		}
		switch {
		case k.State == CallRinging && now.Sub(k.StartedAt) >= t.RingTimeout:
			k.end(EndMissed, now)
		case k.State == CallActive && failed:
			k.end(EndFailed, now)
		}
		return nil
	})
}

// LiveCalls lists the calls that haven't ended.
func (s *Store) LiveCalls(ctx context.Context) ([]string, error) {
	rows, err := s.Pool.Query(ctx, `SELECT id FROM calls WHERE state <> 'ended' ORDER BY id`)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, pgx.RowTo[string])
}

// CurrentCall returns the conversation's call in progress, for a current
// member, or nil when there is none.
func (s *Store) CurrentCall(ctx context.Context, viewerID, convID string) (*Call, error) {
	if _, ok, err := memberRole(ctx, s.Pool, convID, viewerID); err != nil {
		return nil, err
	} else if !ok {
		return nil, herr.NotFoundf("no such conversation")
	}
	var id string
	err := s.Pool.QueryRow(ctx, `SELECT id FROM calls WHERE conv_id=$1 AND state <> 'ended'`, convID).Scan(&id)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return s.loadCall(ctx, s.Pool, id)
}

// liveCallsOf returns the calls in progress in the viewer's current conversations.
func (s *Store) liveCallsOf(ctx context.Context, q querier, viewerID string) ([]*Call, error) {
	rows, err := q.Query(ctx, `SELECT k.id FROM calls k JOIN members mb ON mb.conv_id = k.conv_id
		WHERE mb.user_id=$1 AND mb.left_seq IS NULL AND mb.hold IS NULL AND k.state <> 'ended' AND NOT ($1 = ANY(k.hushed)) ORDER BY k.id`, viewerID)
	if err != nil {
		return nil, err
	}
	idList, err := pgx.CollectRows(rows, pgx.RowTo[string])
	if err != nil {
		return nil, err
	}
	calls, err := s.loadCalls(ctx, q, idList)
	if err != nil {
		return nil, err
	}
	out := make([]*Call, 0, len(idList))
	for _, id := range idList {
		out = append(out, calls[id])
	}
	return out, nil
}
