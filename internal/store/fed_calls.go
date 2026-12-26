// SPDX-License-Identifier: AGPL-3.0-or-later

package store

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

// Calls between servers (spec §12.11). The conversation's host holds the
// call: it rings, counts who is in it and ends it. Every other server with
// members keeps a copy of the call, made from the host's feed, and never
// decides about it (except when the host is gone, EndReplicaCall).

// CallHost is the conversation a call belongs to and that conversation's
// host (nil: here).
func (s *Store) CallHost(ctx context.Context, callID string) (conv string, host *string, err error) {
	err = s.Pool.QueryRow(ctx, `SELECT k.conv_id, c.host FROM calls k JOIN conversations c ON c.id = k.conv_id WHERE k.id=$1`, callID).Scan(&conv, &host)
	if errors.Is(err, pgx.ErrNoRows) {
		err = herr.NotFoundf("no such call")
	}
	return conv, host, err
}

// FedCall is a call hosted here, for a server with a current member in its
// conversation; anything else is not_found.
func (s *Store) FedCall(ctx context.Context, peer, callID string) (*Call, error) {
	var ok bool
	if err := s.Pool.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM calls k JOIN conversations c ON c.id = k.conv_id
		JOIN members mb ON mb.conv_id = c.id AND mb.left_seq IS NULL AND mb.hold IS NULL
		JOIN users u ON u.id = mb.user_id
		WHERE k.id=$1 AND k.bridge_id IS NULL AND c.host IS NULL AND u.domain=$2 AND u.network='hfcp')`, callID, peer).Scan(&ok); err != nil {
		return nil, err
	}
	if !ok {
		return nil, herr.NotFoundf("no such call")
	}
	return s.loadCall(ctx, s.Pool, callID)
}

// FedCallPerson is who an address in a call's media link is: a current
// member on another server, on that very one when domain isn't "". device
// is their row's.
func (s *Store) FedCallPerson(ctx context.Context, callID, addr, domain string) (u User, device string, ok bool, err error) {
	err = s.Pool.QueryRow(ctx, `SELECT u.id, u.localpart FROM users u
		JOIN members mb ON mb.user_id = u.id AND mb.left_seq IS NULL AND mb.hold IS NULL
		JOIN calls k ON k.conv_id = mb.conv_id AND k.state <> 'ended'
		WHERE k.id=$1 AND u.localpart=$2 AND u.domain IS NOT NULL AND u.network='hfcp' AND ($3 = '' OR u.domain=$3)`,
		callID, strings.ToLower(addr), domain).Scan(&u.ID, &u.Addr)
	if errors.Is(err, pgx.ErrNoRows) {
		return u, "", false, nil
	}
	if err != nil {
		return u, "", false, err
	}
	device, err = s.FedDevice(ctx, u.ID)
	return u, device, err == nil, err
}

// FedCallAllowed returns which of these people on other servers may still be in the call.
func (s *Store) FedCallAllowed(ctx context.Context, callID string, users []string) ([]string, error) {
	rows, err := s.Pool.Query(ctx, `SELECT mb.user_id FROM members mb JOIN calls k ON k.conv_id = mb.conv_id AND k.state <> 'ended'
		WHERE k.id=$1 AND mb.user_id = ANY($2) AND mb.left_seq IS NULL AND mb.hold IS NULL`, callID, users)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, pgx.RowTo[string])
}

// FedTakesVoicemail notes that the person called, on another server, takes
// voicemail: only of a direct call hosted here to them, while nobody answered.
func (s *Store) FedTakesVoicemail(ctx context.Context, me User, callID string) (*CallResult, error) {
	return s.withCall(ctx, callID, me.ID, func(tx pgx.Tx, k *callRow, _ string, res *CallResult) error {
		if k.ConvType != "direct" || k.CallerID == me.ID || k.AnsweredAt != nil || k.State == CallEnded {
			return nil
		}
		tag, err := tx.Exec(ctx, `UPDATE calls SET fed_voicemail=true WHERE id=$1 AND NOT fed_voicemail`, k.ID)
		k.touched = tag.RowsAffected() > 0
		return err
	})
}

// hydrateCalls gives call events the call's state now, as message events
// get their message's: a server that was away learns what is true, not what
// was, and never rings for a call that is over.
func (s *Store) hydrateCalls(ctx context.Context, q querier, evs []Event) error {
	of := map[int]string{}
	var want []string
	for i, e := range evs {
		if !strings.HasPrefix(e.Type, "call.") {
			continue
		}
		var c struct{ ID string }
		if json.Unmarshal(e.Data, &c) == nil {
			of[i] = c.ID
			want = append(want, c.ID)
		}
	}
	if len(want) == 0 {
		return nil
	}
	calls, err := s.loadCalls(ctx, q, want)
	if err != nil {
		return err
	}
	for i, id := range of {
		if c := calls[id]; c != nil {
			if evs[i].Data, err = json.Marshal(c); err != nil {
				return err
			}
		}
	}
	return nil
}

func fedCallEcho(convID, userID string) string { return "call:" + convID + "|" + userID }

// ExpectFedCall notes that one of our people is starting a call in a
// conversation hosted elsewhere, so its host may say they did.
func (s *Store) ExpectFedCall(convID, userID string) {
	s.expectEcho(fedCallEcho(convID, userID), fedEcho{})
}

// ApplyFedCall brings the copy of a call up to what its host says.
func (s *Store) ApplyFedCall(ctx context.Context, peer, convID string, c *Call) (*Applied, error) {
	res := &Applied{Conv: convID}
	err := s.inTx(ctx, func(tx pgx.Tx) error {
		if _, err := lockReplica(ctx, tx, convID, peer); err != nil {
			return err
		}
		return s.applyFedCall(ctx, tx, convID, peer, c, res)
	})
	return res, err
}

func (s *Store) applyFedCall(ctx context.Context, tx pgx.Tx, convID, peer string, c *Call, res *Applied) error {
	if !ids.ValidCall(c.ID) || c.Conv != convID || (c.Kind != "audio" && c.Kind != "video") ||
		(c.State != CallRinging && c.State != CallActive && c.State != CallEnded) || len(c.Participants) > 256 || len(c.Declined) > 256 {
		return herr.BadRequestf("bad call")
	}
	if c.State == CallEnded && (c.EndReason == nil || !slices.Contains([]string{EndHangup, EndDeclined, EndMissed, EndFailed}, *c.EndReason)) {
		return herr.BadRequestf("bad call")
	}
	people := func(addrs []string) ([]string, error) {
		out := []string{}
		for _, a := range addrs {
			id, ok, err := s.resolveFedUser(ctx, tx, peer, a, "", false)
			if herr.As(err) != nil {
				continue
			}
			if err != nil {
				return nil, err
			}
			if ok {
				if ok, err = isCurrent(ctx, tx, convID, id); err != nil {
					return nil, err
				}
			}
			if ok {
				out = append(out, id)
			}
		}
		return cleanUsers(out), nil
	}
	parts, err := people(c.Participants)
	if err != nil {
		return err
	}
	declined, err := people(c.Declined)
	if err != nil {
		return err
	}
	// Times are by this server's clock: apps here count from them.
	now := time.Now()
	k, err := lockCall(ctx, tx, c.ID)
	if e := herr.As(err); e != nil && e.Code == herr.NotFound {
		caller, err := s.fedCaller(ctx, tx, convID, peer, c.By)
		if err != nil {
			return err
		}
		device, err := fedDevice(ctx, tx, caller)
		if err != nil {
			return err
		}
		started, ended := now, (*time.Time)(nil)
		if c.State == CallEnded {
			started, ended = c.StartedAt, c.EndedAt
			if ended == nil {
				ended = &now
			}
		} else if err := s.endOther(ctx, tx, convID, res); err != nil {
			return err
		}
		var answered *time.Time
		if c.AnsweredAt != nil {
			if answered = &now; c.State == CallEnded {
				answered = c.AnsweredAt
			}
		}
		if _, err := tx.Exec(ctx, `INSERT INTO calls (id, conv_id, kind, caller_id, caller_device, state, started_at, answered_at, ended_at, end_reason,
			participants, joined, declined, fed_voicemail, recorded) VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$11,$12,$13,$14)`,
			c.ID, convID, c.Kind, caller, device, c.State, started, answered, ended, c.EndReason, parts, declined, c.TakesVoicemail, c.Recorded); err != nil {
			return err
		}
		if c.State == CallEnded {
			return nil // it came and went while this server was away: its log message says so
		}
		if err := s.hushCall(ctx, tx, convID, c.ID, caller, false); err != nil {
			return err
		}
		r := &CallResult{CallerID: caller, Started: true}
		if r.Call, err = s.loadCall(ctx, tx, c.ID); err != nil {
			return err
		}
		res.Calls, res.Changed = append(res.Calls, r), true
		_, err = appendEvent(ctx, tx, &convID, nil, "call.started", r.Call)
		return err
	}
	if err != nil {
		return err
	}
	if k.Conv != convID {
		return herr.BadRequestf("a call of another conversation")
	}
	if k.State == CallEnded || (k.State == CallActive && c.State == CallRinging) {
		return nil // what we know is newer
	}
	before := k.clone()
	k.State, k.Participants, k.Declined = c.State, parts, declined
	for _, u := range parts {
		k.Joined = addUser(k.Joined, u)
	}
	if c.AnsweredAt != nil && k.AnsweredAt == nil {
		k.AnsweredAt = &now
	}
	if c.State == CallEnded {
		k.end(*c.EndReason, now)
	}
	return s.saveReplicaCall(ctx, tx, k, before, c, res)
}

// saveReplicaCall stores a copy's change and tells the people here. Unlike
// a call hosted here, its log message is the host's to write.
func (s *Store) saveReplicaCall(ctx context.Context, tx pgx.Tx, k *callRow, before callRow, c *Call, res *Applied) error {
	vm, recorded := false, false
	if c != nil {
		vm, recorded = c.TakesVoicemail, c.Recorded
	}
	tag, err := tx.Exec(ctx, `UPDATE calls SET state=$2, answered_at=$3, ended_at=$4, end_reason=$5, participants=$6, joined=$7, declined=$8,
		fed_voicemail = fed_voicemail OR $9, recorded = recorded OR $10 WHERE id=$1
		AND (state <> $2 OR answered_at IS DISTINCT FROM $3 OR participants <> $6 OR declined <> $8 OR (fed_voicemail, recorded) <> (fed_voicemail OR $9, recorded OR $10))`,
		k.ID, k.State, k.AnsweredAt, k.EndedAt, k.EndReason, k.Participants, k.Joined, k.Declined, vm, recorded)
	if err != nil || tag.RowsAffected() == 0 {
		return err
	}
	r := &CallResult{CallerID: k.CallerID, Changed: true}
	if r.Call, err = s.loadCall(ctx, tx, k.ID); err != nil {
		return err
	}
	typ := "call.updated"
	if k.State == CallEnded && before.State != CallEnded {
		typ, r.Changed, r.Ended = "call.ended", false, true
	}
	res.Calls, res.Changed = append(res.Calls, r), true
	_, err = appendEvent(ctx, tx, &k.Conv, nil, typ, r.Call)
	return err
}

// endOther ends the copy of an earlier call still going here: the host has
// moved on to another one.
func (s *Store) endOther(ctx context.Context, tx pgx.Tx, convID string, res *Applied) error {
	var id string
	err := tx.QueryRow(ctx, `SELECT id FROM calls WHERE conv_id=$1 AND state <> 'ended'`, convID).Scan(&id)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	k, err := lockCall(ctx, tx, id)
	if err != nil {
		return err
	}
	before := k.clone()
	k.end(EndFailed, time.Now())
	return s.saveReplicaCall(ctx, tx, k, before, nil, res)
}

// EndReplicaCall ends the copy of a call whose host can't be reached, or
// doesn't know it any more.
func (s *Store) EndReplicaCall(ctx context.Context, peer, convID, callID string) (*Applied, error) {
	res := &Applied{Conv: convID}
	err := s.inTx(ctx, func(tx pgx.Tx) error {
		if _, err := lockReplica(ctx, tx, convID, peer); err != nil {
			return err
		}
		k, err := lockCall(ctx, tx, callID)
		if err != nil || k.State == CallEnded {
			return err
		}
		before, reason := k.clone(), EndMissed
		if k.AnsweredAt != nil {
			reason = EndFailed
		}
		k.end(reason, time.Now())
		return s.saveReplicaCall(ctx, tx, k, before, nil, res)
	})
	return res, err
}

// fedCaller is who a host says started a call: someone on its server, a
// member on a third one in a group, or one of our people who just did
// (ExpectFedCall). The host can't make our people call anyone.
func (s *Store) fedCaller(ctx context.Context, tx pgx.Tx, convID, peer, addr string) (string, error) {
	forged := herr.Forbiddenf(peer + " can't say that " + addr + " called in " + convID)
	id, ok, err := s.resolveFedUser(ctx, tx, peer, addr, "", false)
	if err != nil {
		return "", err
	}
	if !ok {
		return "", forged
	}
	var dom *string
	var typ string
	if err := tx.QueryRow(ctx, `SELECT u.domain, c.type FROM users u, conversations c WHERE u.id=$1 AND c.id=$2`, id, convID).Scan(&dom, &typ); err != nil {
		return "", err
	}
	member, err := isCurrent(ctx, tx, convID, id)
	if err != nil {
		return "", err
	}
	switch {
	case dom == nil:
		if _, ok := s.fedEchoes.LoadAndDelete(fedCallEcho(convID, id)); !ok {
			return "", forged
		}
	case !member || (*dom != peer && typ != "group"):
		return "", forged
	}
	return id, nil
}

// ReplicaTakesVoicemail: a direct call hosted elsewhere is ringing one of
// our people, who takes voicemail.
func (s *Store) ReplicaTakesVoicemail(ctx context.Context, callID string) (u User, host string, ok bool, err error) {
	err = s.Pool.QueryRow(ctx, `SELECT u.id, u.localpart, c.host FROM calls k JOIN conversations c ON c.id = k.conv_id
		JOIN members mb ON mb.conv_id = c.id AND mb.left_seq IS NULL AND mb.hold IS NULL AND mb.user_id <> k.caller_id
		JOIN users u ON u.id = mb.user_id
		WHERE k.id=$1 AND k.answered_at IS NULL AND k.state <> 'ended' AND c.type='direct' AND c.host IS NOT NULL
		  AND u.domain IS NULL AND u.kind='person' AND u.disabled_at IS NULL AND u.voicemail`, callID).Scan(&u.ID, &u.Addr, &host)
	if errors.Is(err, pgx.ErrNoRows) {
		return u, "", false, nil
	}
	return u, host, err == nil, err
}

// PersonByID is one of this server's people.
func (s *Store) PersonByID(ctx context.Context, id string) (User, error) {
	var u User
	err := s.Pool.QueryRow(ctx, `SELECT id, localpart, display_name FROM users WHERE id=$1 AND domain IS NULL`, id).Scan(&u.ID, &u.Addr, &u.DisplayName)
	return u, err
}
