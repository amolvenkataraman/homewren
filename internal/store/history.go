// SPDX-License-Identifier: AGPL-3.0-or-later

package store

import (
	"context"
	"encoding/json"
	"strings"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

// Restoring from a backup (spec §8). After a restore the event counter would
// hand out numbers a second time, for other events, and whoever was ahead of
// the backup (a phone, a paired server) would silently skip them. So the
// counter jumps past every number it can have given out, and the jump is
// remembered: a position inside it comes from the lost history.

// numberJump is how far message numbers jump in conversations with people on
// other HFCP servers: their replicas still hold the lost messages under the
// numbers that came next.
const numberJump = 1 << 20

// thisDatabase names the database event_history is in. It changes when the
// tables are made again from a dump, whatever tool did it.
const thisDatabase = `SELECT (SELECT system_identifier FROM pg_control_system())::text || '/' ||
	(SELECT oid FROM pg_database WHERE datname = current_database())::text || '/' || 'event_history'::regclass::oid::text`

// CheckRestored starts a new history if this database was restored from a
// dump since homewren last ran on it, and reports whether it did. Run it at
// start, after Migrate and before anything is served. A copied data folder
// or disk snapshot looks unchanged from inside: use NewHistory (homewren
// new-history) after one of those.
func CheckRestored(ctx context.Context, pool *pgxpool.Pool) (bool, error) {
	restored := false
	err := pgx.BeginFunc(ctx, pool, func(tx pgx.Tx) error {
		var was, is string
		if err := tx.QueryRow(ctx, `SELECT database FROM event_history FOR UPDATE`).Scan(&was); err != nil {
			return err
		}
		if err := tx.QueryRow(ctx, thisDatabase).Scan(&is); err != nil {
			return err
		}
		if was == is {
			return nil
		}
		if _, err := tx.Exec(ctx, `UPDATE event_history SET database=$1`, is); err != nil {
			return err
		}
		if was == "" {
			return nil // the first start with this table
		}
		restored = true
		return newHistory(ctx, tx)
	})
	return restored, err
}

// NewHistory starts a new history: call it once after restoring a backup.
// Calling it when nothing was restored is harmless.
func NewHistory(ctx context.Context, pool *pgxpool.Pool) error {
	return pgx.BeginFunc(ctx, pool, func(tx pgx.Tx) error {
		// CheckRestored needn't do it again at the next start.
		var is string
		if err := tx.QueryRow(ctx, thisDatabase).Scan(&is); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `UPDATE event_history SET database=$1`, is); err != nil {
			return err
		}
		return newHistory(ctx, tx)
	})
}

func newHistory(ctx context.Context, tx pgx.Tx) error {
	// Conversation rows before event_seq (lock order).
	if _, err := tx.Exec(ctx, `UPDATE conversations c SET last_n = last_n + $1 WHERE host IS NULL AND EXISTS (
		SELECT 1 FROM members mb JOIN users u ON u.id = mb.user_id WHERE mb.conv_id = c.id AND u.network = $2)`, numberJump, NetworkHFCP); err != nil {
		return err
	}
	// What was due since the backup may have been sent then: its author decides.
	if _, err := tx.Exec(ctx, `UPDATE later SET state='failed', error='The server was restored from a backup. This may have been sent before that.'
		WHERE state IN ('waiting', 'sending') AND next_try <= now()`); err != nil {
		return err
	}
	// The clock times 2^20: past anything an earlier history reached, even
	// when the same backup is restored twice, and still exact in JavaScript
	// (below 2^53). With a clock that is far off, at least 2^32 further.
	_, err := tx.Exec(ctx, `WITH was AS (SELECT v FROM event_seq FOR UPDATE),
		moved AS (UPDATE event_seq SET v = greatest(v + 4294967296, (extract(epoch FROM clock_timestamp()) * 1048576)::bigint) RETURNING v)
		INSERT INTO event_gaps (after_seq, upto_seq) SELECT was.v, moved.v FROM was, moved`)
	return err
}

// Where a position in the event feed is, seen from this server.
type Position int

const (
	PositionOK    Position = iota
	PositionLost           // from a history a restore replaced
	PositionAhead          // past the latest event: restored, but nobody told homewren
)

// PositionOf checks a client's or peer's position; cur is the latest seq.
func (s *Store) PositionOf(ctx context.Context, after int64) (p Position, cur int64, err error) {
	var lost bool
	err = s.Pool.QueryRow(ctx, `SELECT v, EXISTS (SELECT 1 FROM event_gaps WHERE $1 > after_seq AND $1 < upto_seq) FROM event_seq`, after).Scan(&cur, &lost)
	switch {
	case err != nil:
	case after > cur:
		p = PositionAhead
	case lost:
		p = PositionLost
	}
	return p, cur, err
}

// ReplicasOf lists the conversations hosted by peer that are replicated here.
func (s *Store) ReplicasOf(ctx context.Context, peer string) ([]string, error) {
	rows, err := s.Pool.Query(ctx, `SELECT id FROM conversations WHERE host=$1 ORDER BY id`, peer)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, pgx.RowTo[string])
}

// ReplicaChanges gives the events that bring a replica in line with its
// host's snapshot after the host was restored: its settings and members may
// have gone back. Seq 0: they don't move the feed's cursor.
func (s *Store) ReplicaChanges(ctx context.Context, host *Conversation) ([]Event, error) {
	have, err := s.convSnapshot(ctx, s.Pool, host.ID)
	if err != nil {
		return nil, err
	}
	out := []Event{}
	add := func(typ string, data any) error {
		b, err := json.Marshal(data)
		out = append(out, Event{Type: typ, Conv: &host.ID, Data: b})
		return err
	}
	if err := add("conv.updated", host); err != nil {
		return nil, err
	}
	there := map[string]bool{}
	for _, m := range host.Members {
		there[strings.ToLower(m.Addr)] = true
	}
	for _, m := range have.Members {
		if a := strings.ToLower(m.Addr); !there[a] {
			if err := add("member.removed", memberChange{Addr: a, By: a}); err != nil {
				return nil, err
			}
		}
		delete(there, strings.ToLower(m.Addr))
	}
	for _, m := range host.Members {
		if a := strings.ToLower(m.Addr); there[a] { // ApplyFedEvent ignores someone who is in it, held
			if err := add("member.added", fedMemberAdded{Addr: a, DisplayName: m.DisplayName, Role: m.Role}); err != nil {
				return nil, err
			}
		}
	}
	return out, nil
}

// OrphanReplica is for a replica its restored host no longer has. People
// here keep what they have of it, and a direct one no longer stands in the
// way of a new chat between the two.
func (s *Store) OrphanReplica(ctx context.Context, peer, convID string) error {
	_, err := s.Pool.Exec(ctx, `UPDATE conversations SET direct_key=NULL WHERE id=$1 AND host=$2`, convID, peer)
	return err
}
