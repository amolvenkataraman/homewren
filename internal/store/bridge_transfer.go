// SPDX-License-Identifier: AGPL-3.0-or-later

package store

// Transferring a call through a bridge to someone allowed on its line (spec
// §10.11). A transfer is a second call, in the other person's own chat with
// the same bridged person; the bridge moves its audio from one to the
// other. The two calls name each other (xfer_call, from_call), and
// SettleTransfer brings them in step after either changes.

import (
	"context"
	"sort"
	"time"

	"github.com/jackc/pgx/v5"

	"hcpd/internal/herr"
)

const (
	ModeNow = "now"
	ModeAsk = "ask"

	xferRinging  = "ringing"
	xferTalking  = "talking"
	xferSent     = "sent"
	xferDone     = "done"
	xferBack     = "taken_back"
	xferReturned = "returned"

	fromAsking = "asking"
	fromDone   = "done"
)

func (c *bridgeCall) pending() bool { return c.XferState == xferRinging || c.XferState == xferTalking }

// handOver settles a pending transfer because its person is leaving the
// first call: the other person gets it.
func (c *bridgeCall) handOver() {
	switch c.XferState {
	case xferTalking:
		c.XferState = xferDone
	case xferRinging:
		c.XferState = xferSent
	}
}

// errNoTransfer: the call isn't being handed over (any more).
var errNoTransfer = herr.BadRequestf("This call isn't being handed over.")

// callConvs returns the conversations of calls, sorted, for locking.
func (s *Store) callConvs(ctx context.Context, callIDs ...string) ([]string, error) {
	rows, err := s.Pool.Query(ctx, `SELECT DISTINCT conv_id FROM calls WHERE id = ANY($1) ORDER BY conv_id`, callIDs)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, pgx.RowTo[string])
}

// inConvsTx is inConvTx for several conversations, locked in id order.
func (s *Store) inConvsTx(ctx context.Context, convs []string, fn func(tx pgx.Tx) error) error {
	sort.Strings(convs)
	return s.inTx(ctx, func(tx pgx.Tx) error {
		for _, c := range convs {
			if _, _, err := lockConv(ctx, tx, c); err != nil {
				return err
			}
		}
		return fn(tx)
	})
}

// TransferCall hands me's call to someone. It returns what happened to the
// first call and the new one.
func (s *Store) TransferCall(ctx context.Context, me User, callID, to, mode string) (first, second *CallResult, err error) {
	if mode != ModeNow && mode != ModeAsk {
		return nil, nil, herr.BadRequestf("mode is now or ask")
	}
	a, err := s.callAccess(ctx, callID)
	if err != nil {
		return nil, nil, err
	}
	if a.bridge == "" || a.person != me.ID {
		return nil, nil, herr.NotFoundf("no such call")
	}
	b := s.BridgeByID(a.bridge)
	lp, ok := s.localpartOf(to)
	if !ok {
		return nil, nil, herr.Forbiddenf("Only people in this household can be given a call.")
	}
	target := User{ID: s.userIDOf(ctx, lp), Addr: lp}
	var fromBy, fromConv string
	if err := s.Pool.QueryRow(ctx, `SELECT coalesce(k.from_by, ''), coalesce(f.conv_id, '') FROM calls k LEFT JOIN calls f ON f.id = k.from_call WHERE k.id=$1`,
		callID).Scan(&fromBy, &fromConv); err != nil {
		return nil, nil, err
	}
	allowed := target.ID != "" && target.ID != me.ID && b.mayCall(target.ID, a.line) &&
		(me.ID == b.OwnerID || target.ID == fromBy)
	if !allowed {
		if me.ID == b.OwnerID {
			return nil, nil, herr.Forbiddenf("Only people an admin allowed on this line can be given its calls.")
		}
		return nil, nil, herr.Forbiddenf("You can only hand this call back to whoever gave it to you.")
	}
	conv := fromConv
	if target.ID != fromBy {
		if conv, err = s.SharedConv(ctx, b, target, a.remote); err != nil {
			return nil, nil, err
		}
	}
	if until, quiet, err := s.quietFor(ctx, s.Pool, target.ID, conv, me.ID); err != nil {
		return nil, nil, err
	} else if quiet {
		return nil, nil, errQuiet(displayOf(ctx, s.Pool, target.ID)+" has", until)
	}
	convs, err := s.callConvs(ctx, callID)
	if err != nil {
		return nil, nil, err
	}
	first = &CallResult{}
	err = s.inConvsTx(ctx, append(convs, conv), func(tx pgx.Tx) error {
		return s.updateCall(ctx, tx, callID, first, func(k *callRow) error {
			if k.State != CallActive || k.br.pending() || k.br.FromState == fromAsking {
				return herr.BadRequestf("This call can't be handed over right now.")
			}
			if busy, err := onACall(ctx, tx, target.ID, callID); err != nil {
				return err
			} else if busy {
				return herr.New(herr.ConflictCall, lp+" is on another call.")
			}
			if second, err = s.handTo(ctx, tx, k, target.ID, conv, b.DeviceID, mode, false); err != nil {
				return err
			}
			k.br.XferState = xferRinging
			if mode == ModeNow {
				k.br.XferState = xferSent
				k.end(EndHangup, time.Now())
			}
			return nil
		})
	})
	if err != nil {
		return nil, nil, err
	}
	return first, second, nil
}

// handTo starts the call that carries k's far side to another person, and
// links the two. It writes call.started before k changes, so a bridge
// always knows where the far side goes next.
func (s *Store) handTo(ctx context.Context, tx pgx.Tx, k *callRow, person, conv, device, mode string, returned bool) (*CallResult, error) {
	state := fromAsking
	if mode == ModeNow {
		state = fromDone
	}
	res, err := s.insertCall(ctx, tx, conv, device, &bridgeCall{Bridge: k.br.Bridge, Line: k.br.Line, Label: k.br.Label, Person: person,
		Remote: k.br.Remote, RemoteState: RemoteCalling, FromBy: k.br.Person, FromCall: k.ID, FromMode: mode, FromState: state, FromReturned: returned})
	if err != nil {
		return nil, err
	}
	k.br.XferTo, k.br.XferCall, k.br.XferMode = person, res.Call.ID, mode
	_, err = appendEvent(ctx, tx, &conv, nil, "call.started", res.Call)
	return res, err
}

// FinishTransfer completes an ask-first transfer, or takes the call back.
func (s *Store) FinishTransfer(ctx context.Context, me User, callID string, takeBack bool) ([]*CallResult, error) {
	a, err := s.callAccess(ctx, callID)
	if err != nil {
		return nil, err
	}
	if a.bridge == "" || a.person != me.ID {
		return nil, herr.NotFoundf("no such call")
	}
	return s.withTransfer(ctx, callID, func(k1, k2 *callRow) error {
		if !k1.br.pending() || k1.State == CallEnded {
			return errNoTransfer
		}
		now := time.Now()
		if takeBack {
			k1.br.XferState = xferBack
			if k2.State != CallEnded {
				k2.end(k2.hangupReason(), now)
			}
			return nil
		}
		k1.br.handOver()
		k1.end(EndHangup, now)
		return nil
	})
}

// withTransfer runs fn on a call and the one it was handed to, in one
// transaction, and saves both.
func (s *Store) withTransfer(ctx context.Context, firstID string, fn func(k1, k2 *callRow) error) ([]*CallResult, error) {
	var secondID string
	if err := s.Pool.QueryRow(ctx, `SELECT coalesce(xfer_call, '') FROM calls WHERE id=$1`, firstID).Scan(&secondID); err != nil {
		return nil, err
	}
	if secondID == "" {
		return nil, errNoTransfer
	}
	convs, err := s.callConvs(ctx, firstID, secondID)
	if err != nil {
		return nil, err
	}
	r1, r2 := &CallResult{}, &CallResult{}
	err = s.inConvsTx(ctx, convs, func(tx pgx.Tx) error {
		return s.updateCall(ctx, tx, firstID, r1, func(k1 *callRow) error {
			return s.updateCall(ctx, tx, secondID, r2, func(k2 *callRow) error {
				if k1.br.XferCall != k2.ID {
					return errNoTransfer
				}
				if err := fn(k1, k2); err != nil {
					return err
				}
				// The first call gone means the second is its person's own.
				if k1.State == CallEnded && k2.State != CallEnded && !k1.br.RemoteLeft {
					k2.br.FromState = fromDone
					if k2.State == CallRinging {
						k2.br.FromMode = ModeNow
					}
				}
				return nil
			})
		})
	})
	if err != nil {
		return nil, err
	}
	var out []*CallResult
	for _, r := range []*CallResult{r2, r1} {
		if r.Changed || r.Ended {
			out = append(out, r)
		}
	}
	return out, nil
}

// SettleTransfer brings a transfer's two calls in step after one of them
// changed. Doing it again changes nothing.
func (s *Store) SettleTransfer(ctx context.Context, c *Call) ([]*CallResult, error) {
	var out []*CallResult
	if c.From != nil {
		rs, err := s.settle(ctx, c.From.Call)
		if err != nil {
			return out, err
		}
		out = append(out, rs...)
	}
	if c.Transfer != nil && c.Transfer.State != xferReturned {
		rs, err := s.settle(ctx, c.ID)
		if err != nil {
			return out, err
		}
		out = append(out, rs...)
	}
	return out, nil
}

func (s *Store) settle(ctx context.Context, firstID string) ([]*CallResult, error) {
	var back *callRow // the second call, nobody took it, and it goes back
	rs, err := s.withTransfer(ctx, firstID, func(k1, k2 *callRow) error {
		back = nil
		now := time.Now()
		switch {
		case k1.State == CallEnded && k1.br.RemoteLeft && k2.State != CallEnded && k2.br.FromState == fromAsking:
			k2.br.RemoteLeft = true // the far side hung up while the two talked
			k2.end(k2.hangupReason(), now)
		case k1.State != CallEnded && k1.br.pending() && k2.State == CallEnded:
			switch {
			case k2.EndReason != nil && *k2.EndReason == EndDeclined:
				k1.br.XferState = "declined"
			case k2.AnsweredAt == nil:
				k1.br.XferState = "no_answer"
			default:
				k1.br.XferState = "failed"
			}
		case k1.State != CallEnded && k1.br.XferState == xferRinging && k2.State == CallActive:
			k1.br.XferState = xferTalking
		case k1.State == CallEnded && k2.State == CallEnded && k2.br.FromState == fromDone && k2.br.FromMode == ModeNow &&
			!k2.br.PersonSeen && !k2.br.RemoteLeft && !k2.br.FromReturned && k2.br.XferCall == "":
			back = k2
		}
		return nil
	})
	if err == errNoTransfer { // a newer transfer took its place meanwhile
		return nil, nil
	}
	if err != nil || back == nil {
		return rs, err
	}
	b := s.BridgeByID(back.br.Bridge)
	if b == nil || !b.mayCall(back.br.FromBy, back.br.Line) {
		return rs, nil
	}
	convs, err := s.callConvs(ctx, firstID)
	if err != nil {
		return rs, err
	}
	var again *CallResult
	conv := convs[0]
	err = s.inConvsTx(ctx, append(convs, back.Conv), func(tx pgx.Tx) error {
		again = nil
		k, err := lockCall(ctx, tx, back.ID)
		if err != nil || k.br.XferCall != "" {
			return err // someone else returned it already
		}
		if again, err = s.handTo(ctx, tx, k, k.br.FromBy, conv, b.DeviceID, ModeNow, true); err != nil {
			return err
		}
		k.br.XferState = xferReturned
		return saveBridgeCall(ctx, tx, k.ID, &k.br)
	})
	if e := herr.As(err); e != nil && e.Code == herr.ConflictCall {
		return rs, nil // they already have a call with the same person: nothing more to ring
	}
	if err == nil && again != nil {
		rs = append(rs, again)
	}
	return rs, err
}
