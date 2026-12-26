// SPDX-License-Identifier: AGPL-3.0-or-later

package api_test

import (
	"context"
	"crypto/md5"
	"fmt"
	"testing"

	"github.com/jackc/pgx/v5/pgxpool"

	"homewren/internal/store"
)

// Broad searches must not change how a rare word is looked up on the same
// connection. Postgres would plan a repeated statement once for every word,
// expect thousands of matches, and with a million messages spend most of a
// second compiling that plan for a word it finds in milliseconds.
func TestSearchForRareWordAfterBroadOnes(t *testing.T) {
	e := newEnv(t)
	alice, bob := e.user("alice"), e.user("bob")
	c := alice.direct(bob)
	first := alice.say(c.ID, "ok")
	ctx := context.Background()
	const rows, chats = 60000, 30
	var words []string // ordinary words, which many messages share
	for i := range 400 {
		words = append(words, fmt.Sprintf("%x", md5.Sum([]byte{byte(i), byte(i >> 8)}))[:3+i%6])
	}
	for _, q := range []struct {
		sql  string
		args []any
	}{
		{`INSERT INTO conversations (SELECT (jsonb_populate_record(c, jsonb_build_object('id', 'c_' || md5(i::text), 'kind', 'group', 'direct_key', NULL))).*
			FROM conversations c, generate_series(1, $2::int) i WHERE c.id=$1)`, []any{c.ID, chats}},
		{`INSERT INTO members (SELECT (jsonb_populate_record(m, jsonb_build_object('conv_id', 'c_' || md5(i::text)))).*
			FROM members m, generate_series(1, $2::int) i WHERE m.conv_id=$1)`, []any{c.ID, chats}},
		{`INSERT INTO messages (id, conv_id, n, seq, sender_id, device_id, txn, txn_hash, type, body, recv_at)
			SELECT 'm_' || md5(i::text), 'c_' || md5((1 + i % $4)::text), i, m.seq + i, m.sender_id, m.device_id, 'bulk' || i, m.txn_hash, m.type,
				jsonb_build_object('text', CASE WHEN i = 40000 THEN 'the mangoes are ripe' ELSE
					(SELECT string_agg(($3::text[])[1 + (hashint4(i * 31 + k) & 65535) % 400], ' ') FROM generate_series(1, 9) k) || CASE WHEN i % 3 = 0 THEN ' ok' ELSE '' END END),
				now() - make_interval(secs => i)
			FROM messages m, generate_series(2, $2::int) i WHERE m.id=$1`, []any{first.ID, rows, words, chats}},
		{`VACUUM ANALYZE messages`, nil},
		{`ANALYZE members`, nil},
		{`ANALYZE conversations`, nil},
	} {
		if _, err := e.pool.Exec(ctx, q.sql, q.args...); err != nil {
			t.Fatalf("%v: %s", err, q.sql)
		}
	}
	cfg, err := pgxpool.ParseConfig(e.cfg.DatabaseURL)
	if err != nil {
		t.Fatal(err)
	}
	cfg.MaxConns = 1
	pool, err := pgxpool.NewWithConfig(ctx, cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	st := store.New(pool, "", 50)
	if err := st.Init(ctx, e.cfg.PublicURL); err != nil {
		t.Fatal(err)
	}
	for range 10 {
		if ms, err := st.Search(ctx, alice.user.ID, "ok", "", 50); err != nil || len(ms) != 50 {
			t.Fatalf("a broad search: %d messages, %v", len(ms), err)
		}
	}
	if ms, err := st.Search(ctx, alice.user.ID, "mangoes", "", 50); err != nil || len(ms) != 1 {
		t.Fatalf("a rare word: %d messages, %v", len(ms), err)
	}
	var shared int64
	if err := pool.QueryRow(ctx, `SELECT coalesce(sum(generic_plans), 0) FROM pg_prepared_statements
		WHERE statement LIKE '%websearch_to_tsquery%' AND statement NOT LIKE '%pg_prepared_statements%'`).Scan(&shared); err != nil {
		t.Fatal(err)
	}
	if shared > 0 {
		t.Errorf("%d of 11 searches used one plan for every word", shared)
	}
}
