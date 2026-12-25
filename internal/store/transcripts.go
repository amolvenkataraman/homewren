// SPDX-License-Identifier: AGPL-3.0-or-later

package store

import (
	"context"
	"errors"

	"github.com/jackc/pgx/v5"
)

// Transcript is what was said in a voicemail, as this server wrote it down
// (spec §6.9). It is for people here: other servers are never sent it.
type Transcript struct {
	Text string `json:"text"`
	Lang string `json:"lang,omitempty"` // ISO 639-1, if known
}

// ToTranscribe is a voicemail nobody has written down yet.
type ToTranscribe struct{ Message, File string }

// VoicemailsToTranscribe lists the newest of them.
func (s *Store) VoicemailsToTranscribe(ctx context.Context, limit int) ([]ToTranscribe, error) {
	rows, err := s.Pool.Query(ctx, `SELECT m.id, coalesce((SELECT f.file_id FROM message_files f WHERE f.message_id = m.id LIMIT 1), '') FROM messages m
		WHERE m.voicemail IS NOT NULL AND m.transcript IS NULL AND NOT m.deleted ORDER BY m.id DESC LIMIT $1`, limit)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, pgx.RowToStructByPos[ToTranscribe])
}

// SetTranscript keeps what was said in a voicemail. Everyone who can see the
// message is told (msg.transcript, in the conversation returned), unless there
// is nothing to tell. A message deleted meanwhile stays as empty as it is.
func (s *Store) SetTranscript(ctx context.Context, msgID string, t Transcript) (told string, err error) {
	err = s.inTx(ctx, func(tx pgx.Tx) error {
		var conv string
		err := tx.QueryRow(ctx, `SELECT c.id FROM conversations c JOIN messages m ON m.conv_id = c.id WHERE m.id = $1 FOR NO KEY UPDATE OF c`, msgID).Scan(&conv)
		if errors.Is(err, pgx.ErrNoRows) {
			return nil
		} else if err != nil {
			return err
		}
		tag, err := tx.Exec(ctx, `UPDATE messages SET transcript = $2, transcript_lang = nullif($3, '') WHERE id = $1 AND NOT deleted`, msgID, t.Text, t.Lang)
		if err != nil || tag.RowsAffected() == 0 || t.Text == "" {
			return err
		}
		_, err = appendEvent(ctx, tx, &conv, nil, "msg.transcript", msgRef{ID: msgID})
		told = conv
		return err
	})
	return
}
