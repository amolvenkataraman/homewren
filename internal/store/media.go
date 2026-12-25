// SPDX-License-Identifier: AGPL-3.0-or-later

package store

import (
	"context"
	"time"

	"github.com/jackc/pgx/v5"

	"hcpd/internal/media"
)

// RecordUpload stores file metadata and marks the user as an uploader. A
// repeat upload refreshes the uploader's timestamp, restarting the GC grace period.
func (s *Store) RecordUpload(ctx context.Context, userID string, f media.Info) error {
	return s.inTx(ctx, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, `INSERT INTO files (id, mime, size, width, height) VALUES ($1, $2, $3, $4, $5) ON CONFLICT DO NOTHING`,
			f.ID, f.Mime, f.Size, f.W, f.H); err != nil {
			return err
		}
		_, err := tx.Exec(ctx, `INSERT INTO uploads (file_id, user_id) VALUES ($1, $2)
			ON CONFLICT (file_id, user_id) DO UPDATE SET created_at = now()`, f.ID, userID)
		return err
	})
}

// UploadUsage is how many bytes of files the user has uploaded and still
// holds (each file counted once), and whether fileID is already one of them.
func (s *Store) UploadUsage(ctx context.Context, userID, fileID string) (int64, bool, error) {
	var used int64
	var have bool
	err := s.Pool.QueryRow(ctx, `SELECT COALESCE(sum(f.size), 0), COALESCE(bool_or(f.id = $2), false)
		FROM uploads u JOIN files f ON f.id = u.file_id WHERE u.user_id = $1`, userID, fileID).Scan(&used, &have)
	return used, have, err
}

// FileInfo returns stored metadata, or ok=false.
func (s *Store) FileInfo(ctx context.Context, id string) (media.Info, bool, error) {
	f := media.Info{ID: id}
	err := s.Pool.QueryRow(ctx, `SELECT mime, size, width, height FROM files WHERE id=$1`, id).Scan(&f.Mime, &f.Size, &f.W, &f.H)
	if err == pgx.ErrNoRows {
		return f, false, nil
	}
	return f, err == nil, err
}

// CanReadFile: the user uploaded it, can see a message that carries it, or it
// is someone's avatar (any user may see avatars).
func (s *Store) CanReadFile(ctx context.Context, userID, fileID string) (bool, error) {
	var ok bool
	err := s.Pool.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM uploads WHERE file_id=$2 AND user_id=$1)
		OR EXISTS (SELECT 1 FROM users WHERE avatar=$2)
		OR EXISTS (SELECT 1 FROM message_files mf JOIN messages m ON m.id = mf.message_id WHERE mf.file_id=$2 AND `+visibleMsg+` AND `+inRecordedCall+`)`,
		userID, fileID).Scan(&ok)
	return ok, err
}

// CollectGarbage deletes file rows no message references whose latest upload
// is older than grace, and returns their ids so the caller removes the bytes.
func (s *Store) CollectGarbage(ctx context.Context, grace time.Duration) ([]string, error) {
	rows, err := s.Pool.Query(ctx, `DELETE FROM files f
		WHERE NOT EXISTS (SELECT 1 FROM message_files mf WHERE mf.file_id = f.id)
		  AND NOT EXISTS (SELECT 1 FROM users WHERE avatar = f.id)
		  AND NOT EXISTS (SELECT 1 FROM uploads u WHERE u.file_id = f.id AND u.created_at > now() - make_interval(secs => $1))
		  AND f.created_at < now() - make_interval(secs => $1)
		  AND NOT EXISTS (SELECT 1 FROM later l WHERE f.id = ANY(l.files))
		RETURNING f.id`, grace.Seconds())
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, pgx.RowTo[string])
}
