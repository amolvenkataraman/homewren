// SPDX-License-Identifier: AGPL-3.0-or-later

package store

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"slices"
	"time"

	"github.com/jackc/pgx/v5"

	"homewren/internal/herr"
	"homewren/internal/ids"
	"homewren/internal/media"
)

// Recording a call (spec §6.9). internal/sfu makes sure everyone was told;
// here is who may start one, and where the file ends up.

// Who may record calls (Settings.CallRecording).
const (
	RecordOff     = "off"
	RecordStarter = "starter" // the person who started the call
	RecordAnyone  = "anyone"  // anyone in the call
)

// CallRecording is the recording in progress on a Call.
type CallRecording struct {
	By    string    `json:"by"`
	Since time.Time `json:"since"`
}

// RecordingRef is what an hfcp.recording message is a recording of.
type RecordingRef struct {
	Call    string `json:"call"`
	Seconds int    `json:"seconds"`
}

// inRecordedCall: message m isn't a recording, or the viewer ($1) had a
// confirmed session in the call while it was recorded. Everyone in the chat
// sees that there is one; its sound is for the people who were in it.
const inRecordedCall = `(m.recording IS NULL OR $1 = m.sender_id OR $1 = ANY(coalesce(m.recording_people, '{}')))`

// starter is who started the call. In a call from outside through a bridge
// that is the person here who answered: the caller can't record anything.
func (k *callRow) starter() string {
	if k.br.Bridge != "" {
		return k.br.Person
	}
	return k.CallerID
}

func (s *Store) mayRecord(k *callRow, me string) error {
	switch how := s.Settings().CallRecording; {
	case how == RecordOff:
		return herr.Forbiddenf("Recording calls is turned off on this server.")
	case how == RecordStarter && me != k.starter():
		return herr.Forbiddenf("Only the person who started the call can record it.")
	case k.State != CallActive:
		return herr.BadRequestf("a call is recorded once it was answered, until it ends")
	case k.RecID != "":
		return herr.New(herr.ConflictCall, "This call is already being recorded.")
	case k.br.pending() || k.br.FromState == fromAsking:
		return herr.New(herr.ConflictCall, "The call is being handed over. Record it after that.")
	}
	return nil
}

// MayRecordCall says whether me may start recording this call now.
func (s *Store) MayRecordCall(ctx context.Context, me User, callID string) error {
	_, err := s.withCall(ctx, callID, me.ID, func(_ pgx.Tx, k *callRow, _ string, _ *CallResult) error {
		return s.mayRecord(k, me.ID)
	})
	return err
}

// BeginRecording marks the call as being recorded (call.updated).
func (s *Store) BeginRecording(ctx context.Context, me User, deviceID, callID, recID string, since time.Time) (*CallResult, error) {
	return s.withCall(ctx, callID, me.ID, func(tx pgx.Tx, k *callRow, _ string, _ *CallResult) error {
		if err := s.mayRecord(k, me.ID); err != nil {
			return err
		}
		k.RecID, k.RecBy, k.RecSince, k.Recorded = recID, me.ID, &since, true
		_, err := tx.Exec(ctx, `INSERT INTO call_recordings (id, call_id, by_user, by_device, started_at) VALUES ($1, $2, $3, $4, $5)`,
			recID, callID, me.ID, deviceID, since)
		return err
	})
}

// RecordingHeard adds to the people a recording is for. It is written as they
// confirm, so that a crash doesn't lose it.
func (s *Store) RecordingHeard(ctx context.Context, recID string, users []string) error {
	_, err := s.Pool.Exec(ctx, `UPDATE call_recordings SET people = ARRAY(SELECT DISTINCT unnest(people || $2::text[])) WHERE id=$1`, recID, users)
	return err
}

// RecordingOver takes the mark off the call (call.updated), if it's still there.
func (s *Store) RecordingOver(ctx context.Context, callID, recID string) (*CallResult, error) {
	return s.withCall(ctx, callID, "", func(_ pgx.Tx, k *callRow, _ string, _ *CallResult) error {
		if k.RecID == recID {
			k.clearRecording()
		}
		return nil
	})
}

func (k *callRow) clearRecording() { k.RecID, k.RecBy, k.RecSince = "", "", nil }

// PostedRecording is the hfcp.recording message that was written.
type PostedRecording struct {
	Conv, MsgID, By string
	N               int64
	NotFor          []string // members it isn't for: nothing to notify them of
}

// PostRecording puts a finished recording in the call's chat, sent by the
// person who started it: the file counts as their upload.
func (s *Store) PostRecording(ctx context.Context, recID string, f media.Info, length time.Duration) (*PostedRecording, error) {
	var callID string
	p := &PostedRecording{MsgID: ids.New(ids.Message)}
	err := s.Pool.QueryRow(ctx, `SELECT r.call_id, k.conv_id FROM call_recordings r JOIN calls k ON k.id = r.call_id WHERE r.id=$1`, recID).Scan(&callID, &p.Conv)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, herr.NotFoundf("no such recording")
	}
	if err != nil {
		return nil, err
	}
	err = s.inConvTx(ctx, p.Conv, "", func(tx pgx.Tx, _ string) error {
		var device string
		var people []string
		if err := tx.QueryRow(ctx, `DELETE FROM call_recordings WHERE id=$1 RETURNING by_user, by_device, people`, recID).Scan(&p.By, &device, &people); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `INSERT INTO files (id, mime, size) VALUES ($1, $2, $3) ON CONFLICT DO NOTHING`, f.ID, f.Mime, f.Size); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `INSERT INTO uploads (file_id, user_id) VALUES ($1, $2)
			ON CONFLICT (file_id, user_id) DO UPDATE SET created_at = now()`, f.ID, p.By); err != nil {
			return err
		}
		rows, err := tx.Query(ctx, `SELECT user_id FROM members WHERE conv_id=$1 AND left_seq IS NULL AND user_id <> $2 AND NOT (user_id = ANY($3))`, p.Conv, p.By, people)
		if err != nil {
			return err
		}
		if p.NotFor, err = pgx.CollectRows(rows, pgx.RowTo[string]); err != nil {
			return err
		}
		if err := tx.QueryRow(ctx, `UPDATE conversations SET last_n = last_n + 1 WHERE id=$1 RETURNING last_n`, p.Conv).Scan(&p.N); err != nil {
			return err
		}
		// Read already for whoever can't play it, and for its sender.
		if _, err := tx.Exec(ctx, `UPDATE members SET read_n=$3 WHERE conv_id=$1 AND user_id = ANY($2) AND left_seq IS NULL AND read_n = $3 - 1`,
			p.Conv, append(slices.Clone(p.NotFor), p.By), p.N); err != nil {
			return err
		}
		ms := int64(length / time.Millisecond)
		files, _ := json.Marshal([]FileRef{{ID: f.ID, Mime: f.Mime, Size: f.Size, Name: "Call recording.ogg", DurationMS: &ms}})
		ref, _ := json.Marshal(RecordingRef{callID, int((length + time.Second/2) / time.Second)})
		seq, err := appendEvent(ctx, tx, &p.Conv, nil, "msg.new", msgRef{ID: p.MsgID})
		if err != nil {
			return err
		}
		txn := "hfcp.recording:" + recID
		hash := sha256.Sum256([]byte(txn))
		if _, err := tx.Exec(ctx, `INSERT INTO messages (id, conv_id, n, seq, sender_id, device_id, txn, txn_hash, type, body, fallback, files, recording, recording_people)
			VALUES ($1, $2, $3, $4, $5, $6, $7, $8, 'hfcp.recording', NULL, $9, $10, $11, $12)`,
			p.MsgID, p.Conv, p.N, seq, p.By, device, txn, hash[:], "Call recording · "+FormatCallDuration(length), files, ref, people); err != nil {
			return err
		}
		_, err = tx.Exec(ctx, `INSERT INTO message_files (message_id, file_id) VALUES ($1, $2)`, p.MsgID, f.ID)
		return err
	})
	if err != nil {
		return nil, err
	}
	return p, nil
}

// DropRecording forgets a recording with nothing in it.
func (s *Store) DropRecording(ctx context.Context, recID string) error {
	_, err := s.Pool.Exec(ctx, `DELETE FROM call_recordings WHERE id=$1`, recID)
	return err
}

// PendingRecordings lists the recordings not in their chat yet. At startup
// those are what a previous run left behind.
func (s *Store) PendingRecordings(ctx context.Context) ([]string, error) {
	rows, err := s.Pool.Query(ctx, `SELECT id FROM call_recordings ORDER BY id`)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, pgx.RowTo[string])
}
