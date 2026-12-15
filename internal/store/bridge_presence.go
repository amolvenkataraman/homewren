// SPDX-License-Identifier: AGPL-3.0-or-later

package store

import (
	"context"

	"github.com/jackc/pgx/v5"
)

// BridgedAudience is who may see a bridged person's presence (spec §6.12):
// the bridge's owner, and the people on this server who share a portal with
// them now. Never anyone elsewhere.
func (s *Store) BridgedAudience(ctx context.Context, b *Bridge, bridgedID string) ([]string, error) {
	rows, err := s.Pool.Query(ctx, `SELECT DISTINCT m2.user_id FROM members m1
		JOIN conversations c ON c.id = m1.conv_id AND c.bridge_id IS NOT NULL
		JOIN members m2 ON m2.conv_id = m1.conv_id AND m2.left_seq IS NULL
		JOIN users u ON u.id = m2.user_id AND u.kind = 'person' AND u.domain IS NULL AND u.disabled_at IS NULL
		WHERE m1.user_id = $1 AND m1.left_seq IS NULL`, bridgedID)
	if err != nil {
		return nil, err
	}
	out, err := pgx.CollectRows(rows, pgx.RowTo[string])
	if err != nil {
		return nil, err
	}
	if b.OwnerID != "" {
		out = append(out, b.OwnerID)
	}
	return out, nil
}
