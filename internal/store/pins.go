// SPDX-License-Identifier: AGPL-3.0-or-later

package store

import (
	"context"
	"slices"

	"github.com/jackc/pgx/v5"

	"homewren/internal/herr"
)

// Pinned messages (spec §6.14). A conversation lists the ids, newest pin
// first; what a pinned message says is only ever read from the message.

// FeatPins is a conversation where messages can be pinned (spec §2.1).
const FeatPins = "pins"

const maxPins = 20

// pinsOf lists the pinned messages of conversations. Deleting a message
// unpins it (purgeMessage).
func pinsOf(ctx context.Context, q querier, convIDs []string) (map[string][]string, error) {
	rows, err := q.Query(ctx, `SELECT conv_id, message_id FROM pins WHERE conv_id = ANY($1) ORDER BY pinned_at DESC, message_id DESC`, convIDs)
	if err != nil {
		return nil, err
	}
	out := map[string][]string{}
	var conv, id string
	_, err = pgx.ForEachRow(rows, []any{&conv, &id}, func() error {
		out[conv] = append(out[conv], id)
		return nil
	})
	return out, err
}

// Pin pins or unpins a message as a current member. seq is 0 when nothing changed.
func (s *Store) Pin(ctx context.Context, me User, msgID string, pin bool) (string, int64, error) {
	var seq int64
	var convID string
	err := s.inTx(ctx, func(tx pgx.Tx) error {
		if err := tx.QueryRow(ctx, `SELECT conv_id FROM messages WHERE id=$1`, msgID).Scan(&convID); err != nil && err != pgx.ErrNoRows {
			return err
		} else if err != nil {
			return herr.NotFoundf("no such message")
		}
		// Lock order: conversation, message (so it isn't deleted meanwhile), event_seq.
		if _, _, err := lockConv(ctx, tx, convID); err != nil {
			return err
		}
		_, _, _, deleted, _, err := lockMessage(ctx, tx, me.ID, msgID)
		if err != nil {
			return err
		}
		var n int64
		if pin {
			if deleted {
				return herr.BadRequestf("message is deleted")
			}
			if err := s.checkQuiet(ctx, tx, me.ID, convID); err != nil { // spec §6.13
				return err
			}
			var had int
			if err := tx.QueryRow(ctx, `SELECT count(*) FROM pins WHERE conv_id=$1 AND message_id<>$2`, convID, msgID).Scan(&had); err != nil {
				return err
			}
			if had >= maxPins {
				return herr.BadRequestf("20 messages are pinned here already; unpin one first")
			}
			tag, err := tx.Exec(ctx, `INSERT INTO pins (message_id, conv_id) VALUES ($1, $2) ON CONFLICT DO NOTHING`, msgID, convID)
			if err != nil {
				return err
			}
			n = tag.RowsAffected()
		} else {
			tag, err := tx.Exec(ctx, `DELETE FROM pins WHERE message_id=$1`, msgID)
			if err != nil {
				return err
			}
			n = tag.RowsAffected()
		}
		if n == 0 {
			return nil
		}
		seq, err = s.convUpdated(ctx, tx, convID)
		return err
	})
	return convID, seq, err
}

func (s *Store) convUpdated(ctx context.Context, tx pgx.Tx, convID string) (int64, error) {
	c, err := s.convSnapshot(ctx, tx, convID)
	if err != nil {
		return 0, err
	}
	return appendEvent(ctx, tx, &convID, nil, "conv.updated", c)
}

// Pinned returns the pinned messages the viewer can read, newest pin first.
func (s *Store) Pinned(ctx context.Context, viewerID, convID string) ([]*Message, error) {
	if ok, err := s.canView(ctx, s.Pool, viewerID, convID); err != nil {
		return nil, err
	} else if !ok {
		return nil, herr.NotFoundf("no such conversation")
	}
	rows, err := s.Pool.Query(ctx, `SELECT m.id FROM pins p JOIN messages m ON m.id = p.message_id
		WHERE p.conv_id=$2 AND NOT m.deleted AND `+visibleMsg+` ORDER BY p.pinned_at DESC, m.id DESC`, viewerID, convID)
	if err != nil {
		return nil, err
	}
	list, err := pgx.CollectRows(rows, pgx.RowTo[string])
	if err != nil {
		return nil, err
	}
	byID, err := s.loadMessages(ctx, s.Pool, viewerID, list)
	if err != nil {
		return nil, err
	}
	out := []*Message{}
	for _, id := range list {
		if m := byID[id]; m != nil {
			out = append(out, m)
		}
	}
	return out, nil
}

// applyFedPins makes a replica's pins the host's: the ones it has messages
// for (it has none from before its people joined).
func applyFedPins(ctx context.Context, tx pgx.Tx, convID string, pins []string) (changed bool, err error) {
	if len(pins) > maxPins {
		pins = pins[:maxPins]
	}
	had, err := pinsOf(ctx, tx, []string{convID})
	if err != nil {
		return false, err
	}
	rows, err := tx.Query(ctx, `SELECT id FROM messages WHERE conv_id=$1 AND id = ANY($2) AND NOT deleted`, convID, pins)
	if err != nil {
		return false, err
	}
	here, err := pgx.CollectRows(rows, pgx.RowTo[string])
	if err != nil {
		return false, err
	}
	want := slices.DeleteFunc(slices.Clone(pins), func(id string) bool { return !slices.Contains(here, id) })
	if slices.Equal(want, had[convID]) {
		return false, nil
	}
	if _, err := tx.Exec(ctx, `DELETE FROM pins WHERE conv_id=$1`, convID); err != nil {
		return false, err
	}
	// Oldest first, so that they come out in the host's order.
	for i := len(want) - 1; i >= 0; i-- {
		if _, err := tx.Exec(ctx, `INSERT INTO pins (message_id, conv_id) VALUES ($1, $2) ON CONFLICT DO NOTHING`, want[i], convID); err != nil {
			return false, err
		}
	}
	return true, nil
}
