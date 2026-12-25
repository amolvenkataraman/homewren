// SPDX-License-Identifier: AGPL-3.0-or-later

package store

import (
	"context"
	"encoding/hex"
	"errors"

	"github.com/jackc/pgx/v5"
)

// PushTarget is one device to wake.
type PushTarget struct {
	UserID   string // whose device: a person in do not disturb gets silent pushes (spec §6.12)
	DeviceID string
	Endpoint string
	P256dh   []byte
	Auth     []byte
}

// SetPushSubscription sets the device's subscription (one per device).
func (s *Store) SetPushSubscription(ctx context.Context, deviceID, endpoint string, p256dh, auth []byte) error {
	_, err := s.Pool.Exec(ctx, `INSERT INTO push_subscriptions (device_id, endpoint, p256dh, auth) VALUES ($1, $2, $3, $4)
		ON CONFLICT (device_id) DO UPDATE SET endpoint=EXCLUDED.endpoint, p256dh=EXCLUDED.p256dh, auth=EXCLUDED.auth,
		created_at=now(), failures=0`, deviceID, endpoint, p256dh, auth)
	return err
}

// DeletePushSubscription removes the device's subscription, if any.
func (s *Store) DeletePushSubscription(ctx context.Context, deviceID string) error {
	_, err := s.Pool.Exec(ctx, `DELETE FROM push_subscriptions WHERE device_id=$1`, deviceID)
	return err
}

// PushFilter narrows the devices PushTargets returns.
type PushFilter struct {
	Only       []string // if non-nil, only these users
	Skip       []string // never these users (the sender)
	SkipDevice string   // never this device
}

// PushTargets lists the subscribed, active devices of the conversation's
// current members, narrowed by f.
func (s *Store) PushTargets(ctx context.Context, convID string, f PushFilter) ([]PushTarget, error) {
	if f.Skip == nil {
		f.Skip = []string{}
	}
	rows, err := s.Pool.Query(ctx, `SELECT d.user_id, p.device_id, p.endpoint, p.p256dh, p.auth
		FROM members mb
		JOIN users u ON u.id = mb.user_id AND u.disabled_at IS NULL
		JOIN devices d ON d.user_id = mb.user_id AND d.revoked_at IS NULL
		JOIN push_subscriptions p ON p.device_id = d.id
		WHERE mb.conv_id=$1 AND mb.left_seq IS NULL AND mb.hold IS NULL AND NOT (mb.user_id = ANY($2))
		  AND ($3::text[] IS NULL OR mb.user_id = ANY($3)) AND d.id <> $4`, convID, f.Skip, f.Only, f.SkipDevice)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, func(r pgx.CollectableRow) (PushTarget, error) {
		var t PushTarget
		err := r.Scan(&t.UserID, &t.DeviceID, &t.Endpoint, &t.P256dh, &t.Auth)
		return t, err
	})
}

// PushTargetsOf lists the subscribed, active devices of these people.
func (s *Store) PushTargetsOf(ctx context.Context, users []string) ([]PushTarget, error) {
	rows, err := s.Pool.Query(ctx, `SELECT d.user_id, p.device_id, p.endpoint, p.p256dh, p.auth
		FROM users u JOIN devices d ON d.user_id = u.id AND d.revoked_at IS NULL JOIN push_subscriptions p ON p.device_id = d.id
		WHERE u.id = ANY($1) AND u.disabled_at IS NULL`, users)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, func(r pgx.CollectableRow) (PushTarget, error) {
		var t PushTarget
		err := r.Scan(&t.UserID, &t.DeviceID, &t.Endpoint, &t.P256dh, &t.Auth)
		return t, err
	})
}

// PushResult records a delivery: gone deletes the subscription, ok resets the
// failure count. After 50 failures in a row the subscription is dropped.
func (s *Store) PushResult(ctx context.Context, deviceID, endpoint string, ok, gone bool) error {
	var err error
	switch {
	case gone:
		_, err = s.Pool.Exec(ctx, `DELETE FROM push_subscriptions WHERE device_id=$1 AND endpoint=$2`, deviceID, endpoint)
	case ok:
		_, err = s.Pool.Exec(ctx, `UPDATE push_subscriptions SET last_ok=now(), failures=0 WHERE device_id=$1 AND endpoint=$2`, deviceID, endpoint)
	default:
		_, err = s.Pool.Exec(ctx, `WITH f AS (UPDATE push_subscriptions SET failures=failures+1 WHERE device_id=$1 AND endpoint=$2 RETURNING device_id, failures)
			DELETE FROM push_subscriptions p USING f WHERE p.device_id = f.device_id AND f.failures >= 50`, deviceID, endpoint)
	}
	return err
}

// Secret returns a server secret from server_meta, creating it with gen the
// first time. Concurrent starts agree on one value.
func (s *Store) Secret(ctx context.Context, key string, gen func() ([]byte, error)) ([]byte, error) {
	b, err := gen()
	if err != nil {
		return nil, err
	}
	if _, err := s.Pool.Exec(ctx, `INSERT INTO server_meta (key, value) VALUES ($1, $2) ON CONFLICT DO NOTHING`, key, hex.EncodeToString(b)); err != nil {
		return nil, err
	}
	var v string
	if err := s.Pool.QueryRow(ctx, `SELECT value FROM server_meta WHERE key=$1`, key).Scan(&v); err != nil {
		return nil, err
	}
	out, err := hex.DecodeString(v)
	if err != nil {
		return nil, errors.New("bad " + key + " in server_meta")
	}
	return out, nil
}
