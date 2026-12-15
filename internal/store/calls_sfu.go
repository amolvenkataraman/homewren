// SPDX-License-Identifier: AGPL-3.0-or-later

package store

import (
	"context"
	"errors"
	"time"

	"github.com/jackc/pgx/v5"

	"hcpd/internal/herr"
	"hcpd/internal/ids"
)

// The Calls profile v2 (spec §6.9): hcpd is the media server, so it checks
// itself who may have a media session in a call, and ends calls whose
// media died with a restart.

// CallMediaCheck says whether this device may have a media session in the
// call: the call hasn't ended, the user is a current, non-held member of
// its conversation (held members are never in calls, §6.10), the account
// isn't disabled, the device isn't revoked, and the account is a person:
// bots, bridges' own users and bridged people are never in calls (spec
// §6.9), whichever door the request came through. It returns the user's
// address in the conversation's form (§3.2). Anything else is not_found.
// personOnly limits users u to people: not a bot, not bridged, not a bridge's own user.
const personOnly = `u.kind = 'person' AND NOT EXISTS (SELECT 1 FROM bridges br WHERE br.user_id = u.id)`

func (s *Store) CallMediaCheck(ctx context.Context, me User, deviceID, callID string) (string, error) {
	if !ids.ValidCall(callID) {
		return "", herr.NotFoundf("no such call")
	}
	var fed string
	err := s.Pool.QueryRow(ctx, `SELECT c.federation FROM calls k
		JOIN conversations c ON c.id = k.conv_id
		JOIN members mb ON mb.conv_id = k.conv_id AND mb.user_id = $2 AND mb.left_seq IS NULL AND mb.hold IS NULL
		JOIN users u ON u.id = mb.user_id AND u.disabled_at IS NULL AND `+personOnly+`
		JOIN devices d ON d.id = $3 AND d.user_id = mb.user_id AND d.revoked_at IS NULL
		WHERE k.id = $1 AND k.state <> 'ended'`, callID, me.ID, deviceID).Scan(&fed)
	if errors.Is(err, pgx.ErrNoRows) {
		return "", herr.NotFoundf("no such call")
	}
	if err != nil {
		return "", err
	}
	return s.addr(me.Addr, fed), nil
}

// CallMediaAllowed returns which of these devices may still be in the
// call's media (same rules as CallMediaCheck). The media server drops the
// others: people who left, were removed or held, disabled accounts and
// revoked devices.
func (s *Store) CallMediaAllowed(ctx context.Context, callID string, devices []string) ([]string, error) {
	if len(devices) == 0 {
		return []string{}, nil
	}
	rows, err := s.Pool.Query(ctx, `SELECT d.id FROM devices d
		JOIN users u ON u.id = d.user_id AND u.disabled_at IS NULL AND `+personOnly+`
		JOIN members mb ON mb.user_id = d.user_id AND mb.left_seq IS NULL AND mb.hold IS NULL
		JOIN calls k ON k.conv_id = mb.conv_id
		WHERE k.id = $1 AND k.state <> 'ended' AND d.id = ANY($2) AND d.revoked_at IS NULL`, callID, devices)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, pgx.RowTo[string])
}

// EndStaleCalls ends the calls left in progress by a previous run: their
// media sessions died with the process. Answered calls end as failed,
// unanswered ones as missed.
func (s *Store) EndStaleCalls(ctx context.Context) ([]*CallResult, error) {
	live, err := s.LiveCalls(ctx)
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
