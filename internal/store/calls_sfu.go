// SPDX-License-Identifier: AGPL-3.0-or-later

package store

import (
	"context"
	"errors"
	"slices"
	"time"

	"github.com/jackc/pgx/v5"

	"homewren/internal/herr"
	"homewren/internal/ids"
)

// The Calls profile v2 (spec §6.9): homewren is the media server, so it checks
// itself who may have a media session in a call, and ends calls whose
// media died with a restart.

// personOnly limits users u to people: not a bot, not bridged, not a bridge's own user.
const personOnly = `u.kind = 'person' AND NOT EXISTS (SELECT 1 FROM bridges br WHERE br.user_id = u.id)`

// signedIn limits users u and their devices d to accounts that aren't
// disabled and devices still signed in. A contact on another XMPP server can
// never sign in, so their account and its one stand-in device are marked
// neither (FedDevice); this server's XMPP side is in the call for them
// (spec §14.14).
const signedIn = `((u.disabled_at IS NULL AND d.revoked_at IS NULL) OR (u.network = 'xmpp' AND u.domain IS NOT NULL AND d.name = 'federation'))`

// CallMediaCheck says whether this device may have a media session in the
// call: the call hasn't ended, the user is a current, non-held member of
// its conversation (held members are never in calls, §6.10), the account
// isn't disabled, the device isn't revoked, and the account is a person:
// bots, bridges' own users and bridged people are never in calls (spec
// §6.9), whichever door the request came through. It returns the user's
// address in the conversation's form (§3.2). Anything else is not_found.
func (s *Store) CallMediaCheck(ctx context.Context, me User, deviceID, callID string) (string, error) {
	if !ids.ValidCall(callID) {
		return "", herr.NotFoundf("no such call")
	}
	if a, err := s.callAccess(ctx, callID); err != nil {
		return "", err
	} else if a.bridge != "" && !(a.person == me.ID && s.BridgeByID(a.bridge).mayCall(me.ID, a.line)) {
		return "", herr.NotFoundf("no such call")
	}
	var fed, who string // not me.Addr: an XMPP contact's session has it without its scheme (§3.2)
	err := s.Pool.QueryRow(ctx, `SELECT c.federation, u.localpart FROM calls k
		JOIN conversations c ON c.id = k.conv_id
		JOIN members mb ON mb.conv_id = k.conv_id AND mb.user_id = $2 AND mb.left_seq IS NULL AND mb.hold IS NULL
		JOIN users u ON u.id = mb.user_id AND `+personOnly+`
		JOIN devices d ON d.id = $3 AND d.user_id = mb.user_id AND `+signedIn+`
		WHERE k.id = $1 AND k.state <> 'ended'`, callID, me.ID, deviceID).Scan(&fed, &who)
	if errors.Is(err, pgx.ErrNoRows) {
		return "", herr.NotFoundf("no such call")
	}
	if err != nil {
		return "", err
	}
	return s.addr(who, fed), nil
}

// CallMediaAllowed returns which of these devices may still be in the
// call's media (same rules as CallMediaCheck). The media server drops the
// others: people who left, were removed or held, disabled accounts and
// revoked devices.
func (s *Store) CallMediaAllowed(ctx context.Context, callID string, devices []string) ([]string, error) {
	if len(devices) == 0 {
		return []string{}, nil
	}
	carrier := ""
	if a, err := s.callAccess(ctx, callID); err != nil {
		if e := herr.As(err); e != nil && e.Code == herr.NotFound {
			return []string{}, nil
		}
		return nil, err
	} else if a.bridge != "" {
		// Through a bridge (§10.11): its one device, and that person's,
		// while they may use the line.
		b := s.BridgeByID(a.bridge)
		if !b.mayCall(a.person, a.line) {
			return []string{}, nil
		}
		carrier = b.DeviceID
	}
	rows, err := s.Pool.Query(ctx, `SELECT d.id FROM devices d
		JOIN users u ON u.id = d.user_id AND `+personOnly+`
		JOIN members mb ON mb.user_id = d.user_id AND mb.left_seq IS NULL AND mb.hold IS NULL
		JOIN calls k ON k.conv_id = mb.conv_id
		WHERE k.id = $1 AND k.state <> 'ended' AND d.id = ANY($2) AND `+signedIn, callID, devices)
	if err != nil {
		return nil, err
	}
	out, err := pgx.CollectRows(rows, pgx.RowTo[string])
	if carrier != "" && slices.Contains(devices, carrier) {
		out = append(out, carrier)
	}
	return out, err
}

// EndStaleCalls ends the calls left in progress by a previous run: their
// media sessions died with the process. Answered calls end as failed,
// unanswered ones as missed.
func (s *Store) EndStaleCalls(ctx context.Context) ([]*CallResult, error) {
	// Calls hosted elsewhere go on without this server; their hosts end them.
	rows, err := s.Pool.Query(ctx, `SELECT k.id FROM calls k JOIN conversations c ON c.id = k.conv_id WHERE k.state <> 'ended' AND c.host IS NULL ORDER BY k.id`)
	if err != nil {
		return nil, err
	}
	live, err := pgx.CollectRows(rows, pgx.RowTo[string])
	if err != nil {
		return nil, err
	}
	var out []*CallResult
	for _, id := range live {
		res, err := s.withCall(ctx, id, "", func(_ pgx.Tx, k *callRow, _ string, _ *CallResult) error {
			if k.State == CallEnded {
				return nil
			}
			reason := EndMissed
			if k.AnsweredAt != nil {
				reason = EndFailed
			}
			k.end(reason, time.Now())
			return nil
		})
		if err != nil {
			return out, err
		}
		out = append(out, res)
	}
	return out, nil
}
