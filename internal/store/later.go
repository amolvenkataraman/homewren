// SPDX-License-Identifier: AGPL-3.0-or-later

package store

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"time"

	"github.com/jackc/pgx/v5"

	"homewren/internal/herr"
	"homewren/internal/ids"
)

// Send later (spec §7.1): a message written now that the server sends at a
// chosen time. It becomes an ordinary message through the ordinary way in
// (Send, or the host's), with a txn made of its id, so however often sending
// is tried, there is one message.

// FeatLater is this server sending messages later (spec §2.1).
const FeatLater = "later"

func init() { serverScoped[FeatLater] = true } // it asks nothing of other servers

const (
	maxLater      = 100                  // waiting, per person
	maxLaterAhead = 366 * 24 * time.Hour // how far off
	// LaterStale is how late a message may still go by itself. After that
	// its author decides: "dinner is ready" shouldn't arrive days late.
	LaterStale = 24 * time.Hour
	laterKept  = 7 * 24 * time.Hour // sent and cancelled rows, for retries of their requests
	// LaterTxn starts the txn of a message sent this way.
	LaterTxn = "later:"
)

// Later is a waiting message as its author sees it.
type Later struct {
	ID        string    `json:"id"`
	Conv      string    `json:"conv"`
	At        time.Time `json:"at"`
	State     string    `json:"state"` // waiting | sending | failed; sent | cancelled only in answers to a retry
	Error     string    `json:"error,omitempty"`
	CreatedAt time.Time `json:"created_at"`
	laterContent
}

type laterContent struct {
	Type    string    `json:"type,omitempty"`
	Body    *Body     `json:"body,omitempty"`
	ReplyTo *string   `json:"reply_to,omitempty"`
	Files   []FileRef `json:"files,omitempty"`
}

func (c laterContent) input(txn string) *SendInput {
	return &SendInput{Txn: txn, Type: c.Type, Body: c.Body, ReplyTo: c.ReplyTo, Files: c.Files}
}

const laterCols = `id, conv_id, at, state, coalesce(error, ''), created_at, content`

func scanLater(r pgx.CollectableRow) (Later, error) {
	var l Later
	var content []byte
	if err := r.Scan(&l.ID, &l.Conv, &l.At, &l.State, &l.Error, &l.CreatedAt, &content); err != nil {
		return l, err
	}
	l.At, l.CreatedAt = l.At.UTC(), l.CreatedAt.UTC()
	if content == nil {
		return l, nil
	}
	return l, json.Unmarshal(content, &l.laterContent)
}

func laterRow(ctx context.Context, q querier, where string, args ...any) (*Later, error) {
	rows, err := q.Query(ctx, `SELECT `+laterCols+` FROM later WHERE `+where, args...)
	if err != nil {
		return nil, err
	}
	l, err := pgx.CollectExactlyOneRow(rows, scanLater)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, herr.NotFoundf("no such message waiting")
	}
	return &l, err
}

func checkLaterAt(at time.Time) error {
	if at.IsZero() {
		return herr.BadRequestf("at is required: when to send it (RFC 3339)")
	}
	if time.Until(at) > maxLaterAhead {
		return herr.BadRequestf("at is at most a year ahead")
	}
	return nil
}

// laterChanged tells the author's devices to fetch their list again.
func laterChanged(ctx context.Context, tx pgx.Tx, userID string) error {
	_, err := appendEvent(ctx, tx, nil, &userID, "later.updated", struct{}{})
	return err
}

// AddLater keeps a message to send at a time. A retry with the same (device,
// txn) returns the first with created=false, also once it was sent.
func (s *Store) AddLater(ctx context.Context, me User, deviceID, convID string, at time.Time, in *SendInput) (*Later, bool, error) {
	if err := in.Validate(); err != nil {
		return nil, false, err
	}
	if (in.Type != "msg.text" && in.Type != "msg.file") || !in.Persistent() || in.Voicemail != nil || in.Origin != nil || in.Actions != nil {
		return nil, false, herr.BadRequestf("only texts and files can be sent later")
	}
	if err := checkLaterAt(at); err != nil {
		return nil, false, err
	}
	hash := txnHash(convID, in)
	content, err := json.Marshal(laterContent{in.Type, in.Body, in.ReplyTo, in.Files})
	if err != nil {
		return nil, false, err
	}
	files := []string{}
	for _, f := range in.Files {
		files = append(files, f.ID)
	}
	id := ids.New(ids.Later)
	created := false
	var l *Later
	err = s.inTx(ctx, func(tx pgx.Tx) error {
		// One at a time per person: the limit, and a retry that races the first.
		if _, err := tx.Exec(ctx, `SELECT 1 FROM users WHERE id=$1 FOR NO KEY UPDATE`, me.ID); err != nil {
			return err
		}
		var old, conv string
		var oldHash []byte
		err := tx.QueryRow(ctx, `SELECT id, conv_id, txn_hash FROM later WHERE device_id=$1 AND txn=$2`, deviceID, in.Txn).Scan(&old, &conv, &oldHash)
		if err == nil {
			if conv != convID || (oldHash != nil && !bytes.Equal(oldHash, hash)) {
				return herr.New(herr.ConflictTxn, "txn was already used for a different message")
			}
			l, err = laterRow(ctx, tx, `id=$1`, old)
			return err
		} else if !errors.Is(err, pgx.ErrNoRows) {
			return err
		}
		if _, ok, err := memberRole(ctx, tx, convID, me.ID); err != nil {
			return err
		} else if !ok {
			return herr.NotFoundf("no such conversation")
		}
		// The same checks sending makes, now: a mistake shows while the author is there.
		if in.ReplyTo != nil {
			var ok bool
			if err := tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM messages m WHERE m.id=$2 AND m.conv_id=$3 AND `+visibleMsg+`)`, me.ID, *in.ReplyTo, convID).Scan(&ok); err != nil {
				return err
			} else if !ok {
				return herr.BadRequestf("reply_to is not a message in this conversation")
			}
		}
		if _, err := s.resolveFiles(ctx, tx, me.ID, "", in.Files); err != nil {
			return err
		}
		if len(in.Files) > 0 {
			if err := s.checkFiles(ctx, tx, s.personOf(me.ID), convID); err != nil { // spec §6.15
				return err
			}
		}
		var n int
		if err := tx.QueryRow(ctx, `SELECT count(*) FROM later WHERE user_id=$1 AND state IN ('waiting', 'sending', 'failed')`, me.ID).Scan(&n); err != nil {
			return err
		}
		if n >= maxLater {
			return herr.BadRequestf("100 messages are waiting to be sent already")
		}
		if _, err := tx.Exec(ctx, `INSERT INTO later (id, user_id, device_id, conv_id, txn, txn_hash, content, files, at, next_try) VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $9)`,
			id, me.ID, deviceID, convID, in.Txn, hash, content, files, at); err != nil {
			return err
		}
		created = true
		if l, err = laterRow(ctx, tx, `id=$1`, id); err != nil {
			return err
		}
		return laterChanged(ctx, tx, me.ID)
	})
	if err != nil {
		return nil, false, err
	}
	return l, created, nil
}

// LaterOf lists what the person has waiting, soonest first.
func (s *Store) LaterOf(ctx context.Context, userID string) ([]Later, error) {
	rows, err := s.Pool.Query(ctx, `SELECT `+laterCols+` FROM later WHERE user_id=$1 AND state IN ('waiting', 'sending', 'failed') ORDER BY at, id`, userID)
	if err != nil {
		return nil, err
	}
	out, err := pgx.CollectRows(rows, scanLater)
	if out == nil {
		out = []Later{}
	}
	return out, err
}

// changeLater runs change on a message that is still the author's to change:
// waiting or failed, not on its way.
func (s *Store) changeLater(ctx context.Context, me User, id string, change func(tx pgx.Tx, l *Later, tries int) error) error {
	return s.inTx(ctx, func(tx pgx.Tx) error {
		var tries int
		err := tx.QueryRow(ctx, `SELECT tries FROM later WHERE id=$1 AND user_id=$2 FOR NO KEY UPDATE`, id, me.ID).Scan(&tries)
		if errors.Is(err, pgx.ErrNoRows) {
			return herr.NotFoundf("no such message waiting")
		} else if err != nil {
			return err
		}
		l, err := laterRow(ctx, tx, `id=$1`, id)
		if err != nil {
			return err
		}
		switch l.State {
		case "sent":
			return herr.New(herr.ConflictLater, "it was sent already")
		case "cancelled":
			return herr.NotFoundf("no such message waiting")
		case "sending":
			return herr.New(herr.ConflictLater, "it is being sent right now")
		}
		if err := change(tx, l, tries); err != nil {
			return err
		}
		return laterChanged(ctx, tx, me.ID)
	})
}

// ChangeLater gives a waiting message another time, another text, or both. A
// time that has passed sends it now.
func (s *Store) ChangeLater(ctx context.Context, me User, id string, at *time.Time, body *Body) (*Later, error) {
	if at == nil && body == nil {
		return nil, herr.BadRequestf("at, body or both are required")
	}
	if at != nil {
		if err := checkLaterAt(*at); err != nil {
			return nil, err
		}
	}
	var out *Later
	err := s.changeLater(ctx, me, id, func(tx pgx.Tx, l *Later, tries int) error {
		if body != nil {
			// The chat's host may have the message, its answer lost: with
			// another text it would no longer be the same one.
			if tries > 0 {
				return herr.New(herr.ConflictLater, "sending it was tried already, so its text can't change; delete it and write another")
			}
			l.Body = body
			in := l.input("x")
			if err := in.Validate(); err != nil {
				return err
			}
			content, _ := json.Marshal(l.laterContent)
			if _, err := tx.Exec(ctx, `UPDATE later SET content=$2 WHERE id=$1`, id, content); err != nil {
				return err
			}
		}
		if at != nil {
			if _, err := tx.Exec(ctx, `UPDATE later SET at=$2, next_try=$2, state='waiting', error=NULL WHERE id=$1`, id, at); err != nil {
				return err
			}
		}
		var err error
		out, err = laterRow(ctx, tx, `id=$1`, id)
		return err
	})
	return out, err
}

// CancelLater drops a waiting message and what it said.
func (s *Store) CancelLater(ctx context.Context, me User, id string) error {
	return s.changeLater(ctx, me, id, func(tx pgx.Tx, _ *Later, _ int) error {
		return endLater(ctx, tx, id, "cancelled")
	})
}

func endLater(ctx context.Context, tx pgx.Tx, id, state string) error {
	_, err := tx.Exec(ctx, `UPDATE later SET state=$2, content=NULL, txn_hash=NULL, files='{}', error=NULL, done_at=now() WHERE id=$1`, id, state)
	return err
}

// LaterJob is a message to send now.
type LaterJob struct {
	ID, Conv, DeviceID string
	User               User
	At                 time.Time
	Tries              int // with this one
	Input              *SendInput
}

// laterReady: waiting, and its author's account works.
const laterReady = `l.state = 'waiting' AND EXISTS (SELECT 1 FROM users u WHERE u.id = l.user_id AND u.disabled_at IS NULL)`

// StartLater forgets sends a stop interrupted, so that they are tried again:
// the txn finds the message if it had been stored. Call it before the first
// DueLater of the process.
func (s *Store) StartLater(ctx context.Context) error {
	_, err := s.Pool.Exec(ctx, `UPDATE later SET state='waiting' WHERE state='sending'`)
	return err
}

// DueLater takes the messages whose time has come, in order, and marks them
// as being sent. LaterDone must follow for each.
func (s *Store) DueLater(ctx context.Context, limit int) ([]LaterJob, error) {
	rows, err := s.Pool.Query(ctx, `WITH due AS (
			SELECT l.id FROM later l WHERE `+laterReady+` AND l.next_try <= now() ORDER BY l.at, l.id LIMIT $1 FOR NO KEY UPDATE SKIP LOCKED
		), taken AS (
			UPDATE later SET state='sending', tries=tries+1 WHERE id IN (SELECT id FROM due) RETURNING *
		)
		SELECT t.id, t.conv_id, t.device_id, t.at, t.tries, t.content, u.id, u.localpart, u.display_name
		FROM taken t JOIN users u ON u.id = t.user_id ORDER BY t.at, t.id`, limit)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, func(r pgx.CollectableRow) (LaterJob, error) {
		var j LaterJob
		var content []byte
		if err := r.Scan(&j.ID, &j.Conv, &j.DeviceID, &j.At, &j.Tries, &content, &j.User.ID, &j.User.Addr, &j.User.DisplayName); err != nil {
			return j, err
		}
		var c laterContent
		err := json.Unmarshal(content, &c)
		j.Input = c.input(LaterTxn + j.ID)
		j.Input.Later = true
		return j, err
	})
}

// LaterDone records how sending went: sent (why is ""), failed for good, or,
// with again, to be tried at that time.
func (s *Store) LaterDone(ctx context.Context, j LaterJob, why string, again *time.Time) error {
	return s.inTx(ctx, func(tx pgx.Tx) error {
		var err error
		switch {
		case why == "":
			err = endLater(ctx, tx, j.ID, "sent")
		case again != nil:
			_, err = tx.Exec(ctx, `UPDATE later SET state='waiting', error=$2, next_try=$3 WHERE id=$1`, j.ID, why, again)
		default:
			_, err = tx.Exec(ctx, `UPDATE later SET state='failed', error=$2 WHERE id=$1`, j.ID, why)
		}
		if err != nil {
			return err
		}
		return laterChanged(ctx, tx, j.User.ID)
	})
}

// LaterQuiet puts off a child's message that came due in quiet hours: it
// goes when they end (spec §7.1). It wasn't tried, so its text can still
// change.
func (s *Store) LaterQuiet(ctx context.Context, j LaterJob) error {
	until, quiet, err := s.quietFor(ctx, s.Pool, j.User.ID, j.Conv, "")
	if err != nil {
		return err
	}
	why := "Quiet hours until " + until.Format("15:04") + "."
	if !quiet {
		until, why = time.Now(), "" // they ended this moment
	}
	return s.inTx(ctx, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, `UPDATE later SET state='waiting', error=nullif($2, ''), next_try=$3, tries=tries-1 WHERE id=$1`, j.ID, why, until); err != nil {
			return err
		}
		return laterChanged(ctx, tx, j.User.ID)
	})
}

// LaterAgain looks again now at what quiet hours put off for these people:
// a guardian changed them.
func (s *Store) LaterAgain(ctx context.Context, userIDs []string) {
	_, _ = s.Pool.Exec(ctx, `UPDATE later SET next_try=at WHERE user_id = ANY($1) AND state='waiting' AND tries=0 AND at <= now() AND next_try > now()`, userIDs)
}

// NextLater is when the next message is due; ok is false when none waits.
func (s *Store) NextLater(ctx context.Context) (at time.Time, ok bool, err error) {
	var t *time.Time
	err = s.Pool.QueryRow(ctx, `SELECT min(l.next_try) FROM later l WHERE `+laterReady).Scan(&t)
	if err != nil || t == nil {
		return time.Time{}, false, err
	}
	return *t, true, nil
}

// ForgetLater drops the rows of messages sent or cancelled a while ago.
func (s *Store) ForgetLater(ctx context.Context) error {
	_, err := s.Pool.Exec(ctx, `DELETE FROM later WHERE done_at < now() - make_interval(secs => $1)`, laterKept.Seconds())
	return err
}
