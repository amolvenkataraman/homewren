// SPDX-License-Identifier: AGPL-3.0-or-later

package store

import (
	"context"
	"time"

	"github.com/jackc/pgx/v5"
)

// Presence (spec §6.12): only the status a person chose is stored. Who is
// connected, active or idle is never written anywhere.

// UserStatus is a stored status: idle, dnd or invisible, with an optional
// expiry. Automatic has no row.
type UserStatus struct {
	UserID string
	Status string
	Until  *time.Time
}

// SetUserStatus stores a person's status; "auto" removes it.
func (s *Store) SetUserStatus(ctx context.Context, userID, status string, until *time.Time) error {
	if status == "auto" {
		_, err := s.Pool.Exec(ctx, `DELETE FROM user_status WHERE user_id=$1`, userID)
		return err
	}
	_, err := s.Pool.Exec(ctx, `INSERT INTO user_status (user_id, status, until) VALUES ($1, $2, $3)
		ON CONFLICT (user_id) DO UPDATE SET status=EXCLUDED.status, until=EXCLUDED.until, updated_at=now()`, userID, status, until)
	return err
}

// UserStatuses drops expired statuses and lists the rest (at startup).
func (s *Store) UserStatuses(ctx context.Context) ([]UserStatus, error) {
	if _, err := s.Pool.Exec(ctx, `DELETE FROM user_status WHERE until <= now()`); err != nil {
		return nil, err
	}
	rows, err := s.Pool.Query(ctx, `SELECT user_id, status, until FROM user_status`)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, func(r pgx.CollectableRow) (UserStatus, error) {
		var u UserStatus
		err := r.Scan(&u.UserID, &u.Status, &u.Until)
		return u, err
	})
}

// DevicePlatform is what the device declared at login: mobile, desktop, web
// or "" (unknown).
func (s *Store) DevicePlatform(ctx context.Context, deviceID string) (string, error) {
	var p *string
	err := s.Pool.QueryRow(ctx, `SELECT platform FROM devices WHERE id=$1`, deviceID).Scan(&p)
	if err != nil || p == nil {
		return "", err
	}
	return *p, nil
}
