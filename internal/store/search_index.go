// SPDX-License-Identifier: AGPL-3.0-or-later

package store

// The index of spellings (message_words, spec §7): what internal/textfold
// makes of each message's text. It follows the event log, where every new,
// edited and deleted message is, so no code that writes messages has to know
// about it. Editing or deleting a message removes its entries in the same
// transaction (the trigger in migration 0073). Messages from before the
// index, or from an older textfold, are done newest first in the background.

import (
	"context"
	"errors"
	"log"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"homewren/internal/textfold"
)

const (
	wordsEvents = 1000 // events taken at once
	wordsOld    = 500  // older messages taken at once
	wordsAnyID  = "mz" // sorts after every message id, in any collation
)

// ConfigureSearchIndex turns full-text / trigram / spelling indexing on or off.
// When off (the server default), bulky GIN indexes and message_words rows are
// dropped so the database stays lean; recent-message ILIKE search still works.
func (s *Store) ConfigureSearchIndex(ctx context.Context, enabled bool) error {
	s.SearchIndexOff = !enabled
	if !enabled {
		stmts := []string{
			`DROP INDEX IF EXISTS messages_tsv`,
			`DROP INDEX IF EXISTS messages_trgm`,
			`DROP INDEX IF EXISTS messages_fallback_trgm`,
			`DROP INDEX IF EXISTS messages_transcript_tsv`,
			`DROP INDEX IF EXISTS messages_transcript_trgm`,
			`DROP INDEX IF EXISTS message_words_keys`,
			`TRUNCATE message_words`,
		}
		for _, q := range stmts {
			if _, err := s.Pool.Exec(ctx, q); err != nil {
				return err
			}
		}
		return nil
	}
	stmts := []string{
		`CREATE INDEX IF NOT EXISTS messages_tsv ON messages USING GIN (tsv)`,
		`CREATE INDEX IF NOT EXISTS messages_trgm ON messages USING GIN ((body->>'text') gin_trgm_ops)`,
		`CREATE INDEX IF NOT EXISTS messages_fallback_trgm ON messages USING GIN (fallback gin_trgm_ops)`,
		`CREATE INDEX IF NOT EXISTS messages_transcript_tsv ON messages USING GIN (to_tsvector('simple', transcript)) WHERE transcript IS NOT NULL`,
		`CREATE INDEX IF NOT EXISTS messages_transcript_trgm ON messages USING GIN (transcript gin_trgm_ops) WHERE transcript IS NOT NULL`,
		`CREATE INDEX IF NOT EXISTS message_words_keys ON message_words USING GIN (keys)`,
	}
	for _, q := range stmts {
		if _, err := s.Pool.Exec(ctx, q); err != nil {
			return err
		}
	}
	return nil
}

// RunSearchIndex keeps message_words complete until ctx is done. A search
// brings it up to date by itself (catchUpWords); this does what was there
// before, and keeps a search after a quiet week from having to catch up much.
func (s *Store) RunSearchIndex(ctx context.Context) {
	if s.SearchIndexOff {
		return
	}
	done := 0
	start := time.Now()
	for {
		began := time.Now()
		n, old, err := s.indexWords(ctx)
		if err != nil && ctx.Err() == nil {
			log.Printf("search index: %v", err)
		}
		pause := time.Minute
		switch {
		case err != nil:
		case old > 0:
			if done += old; done == old && old == wordsOld {
				log.Print("search index: going through the older messages for other spellings; search works meanwhile")
			}
			pause = time.Since(began) / 2 // leave room for everything else
		case n == wordsEvents:
			pause = 0
		case done > 0:
			if _, err := s.Pool.Exec(ctx, `ANALYZE message_words`); err != nil {
				log.Printf("search index: %v", err)
			}
			log.Printf("search index: %d older messages done in %s", done, time.Since(start).Round(time.Second))
			done = 0
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(pause):
		}
	}
}

// indexWords takes the next events, and some older messages.
func (s *Store) indexWords(ctx context.Context) (events, old int, err error) {
	err = s.inTx(ctx, func(tx pgx.Tx) error {
		var version int
		var upto int64
		var back *string
		if err := tx.QueryRow(ctx, `SELECT version, upto, back FROM search_state FOR UPDATE`).Scan(&version, &upto, &back); err != nil {
			return err
		}
		if version != textfold.Version {
			if _, err := tx.Exec(ctx, `TRUNCATE message_words`); err != nil {
				return err
			}
			if err := tx.QueryRow(ctx, `UPDATE search_state SET version=$1, upto=(SELECT v FROM event_seq), back=$2 RETURNING upto, back`,
				textfold.Version, wordsAnyID).Scan(&upto, &back); err != nil {
				return err
			}
		}
		if events, err = indexEvents(ctx, tx, upto); err != nil || back == nil {
			return err
		}
		rows, err := tx.Query(ctx, `SELECT id FROM messages WHERE id < $1 ORDER BY id DESC LIMIT $2`, *back, wordsOld)
		if err != nil {
			return err
		}
		idList, err := pgx.CollectRows(rows, pgx.RowTo[string])
		if err != nil {
			return err
		}
		if old = len(idList); old == 0 {
			_, err = tx.Exec(ctx, `UPDATE search_state SET back=NULL`)
			return err
		}
		if err := putWords(ctx, tx, idList); err != nil {
			return err
		}
		_, err = tx.Exec(ctx, `UPDATE search_state SET back=$1`, idList[old-1])
		return err
	})
	return
}

// catchUpWords brings the index up to the last event, so that a search finds
// what was just sent. ok is false while there is no index yet.
func (s *Store) catchUpWords(ctx context.Context) (ok bool, err error) {
	for range 5 {
		n := 0
		err = s.inTx(ctx, func(tx pgx.Tx) error {
			var version int
			var upto int64
			err := tx.QueryRow(ctx, `SELECT version, upto FROM search_state FOR UPDATE SKIP LOCKED`).Scan(&version, &upto)
			if errors.Is(err, pgx.ErrNoRows) { // it is being done right now
				ok = true
				return nil
			}
			if ok = err == nil && version == textfold.Version; !ok {
				return err
			}
			n, err = indexEvents(ctx, tx, upto)
			return err
		})
		if err != nil || n < wordsEvents {
			break
		}
	}
	return
}

// indexEvents does the messages of the events after upto. Events commit in
// seq order, so none can turn up behind it later.
func indexEvents(ctx context.Context, tx pgx.Tx, upto int64) (n int, err error) {
	rows, err := tx.Query(ctx, `SELECT seq, CASE WHEN type IN ('msg.new', 'msg.edited', 'msg.deleted', 'msg.transcript') THEN data->>'id' END
		FROM events WHERE seq > $1 ORDER BY seq LIMIT $2`, upto, wordsEvents)
	if err != nil {
		return 0, err
	}
	var idList []string
	var id *string
	if _, err := pgx.ForEachRow(rows, []any{&upto, &id}, func() error {
		n++
		if id != nil {
			idList = append(idList, *id)
		}
		return nil
	}); err != nil || n == 0 {
		return 0, err
	}
	if err := putWords(ctx, tx, idList); err != nil {
		return 0, err
	}
	_, err = tx.Exec(ctx, `UPDATE search_state SET upto=$1`, upto)
	return n, err
}

// putWords writes the entries of these messages as they are now. One edited
// or deleted meanwhile has an event of its own still to come, and a search
// checks what it finds against the message itself.
func putWords(ctx context.Context, tx pgx.Tx, idList []string) error {
	if len(idList) == 0 {
		return nil
	}
	if _, err := tx.Exec(ctx, `DELETE FROM message_words WHERE message_id = ANY($1)`, idList); err != nil {
		return err
	}
	rows, err := tx.Query(ctx, `SELECT id, concat_ws(E'\n', body->>'text', fallback, transcript) FROM messages WHERE id = ANY($1) AND NOT deleted`, idList)
	if err != nil {
		return err
	}
	var with, keys []string
	var id, text string
	if _, err := pgx.ForEachRow(rows, []any{&id, &text}, func() error {
		ks := textfold.Index(text)
		if len(ks) == 0 {
			return nil
		}
		var b strings.Builder
		for i, k := range ks {
			if i > 0 {
				b.WriteByte(',')
			}
			b.WriteString(strconv.Itoa(int(k)))
		}
		with, keys = append(with, id), append(keys, "{"+b.String()+"}")
		return nil
	}); err != nil || len(with) == 0 {
		return err
	}
	_, err = tx.Exec(ctx, `INSERT INTO message_words (message_id, recv_at, keys)
		SELECT m.id, m.recv_at, x.keys::int4[] FROM unnest($1::text[], $2::text[]) x (id, keys)
		JOIN messages m ON m.id = x.id AND NOT m.deleted ON CONFLICT (message_id) DO NOTHING`, with, keys)
	return err
}
