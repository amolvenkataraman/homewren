// SPDX-License-Identifier: AGPL-3.0-or-later

package api_test

import (
	"bytes"
	"context"
	"fmt"
	"log"
	"os"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/jackc/pgx/v5/pgxpool"

	"homewren/internal/store"
)

func emptyDB(t *testing.T) *pgxpool.Pool {
	t.Helper()
	ctx := context.Background()
	name := fmt.Sprintf("homewren_test_mig_%d_%d", os.Getpid(), dbSeq.Add(1))
	admin, err := pgxpool.New(ctx, adminURL)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := admin.Exec(ctx, `CREATE DATABASE `+name); err != nil {
		t.Fatal(err)
	}
	pool, err := pgxpool.New(ctx, dbURL(name))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		pool.Close()
		admin.Exec(context.Background(), `DROP DATABASE IF EXISTS `+name+` WITH (FORCE)`)
		admin.Close()
	})
	return pool
}

// Fix-soon (migration guard): an older binary refuses a newer schema, each
// applied migration is logged with its sha256, and a changed file warns.
func TestMigrationGuard(t *testing.T) {
	ctx := context.Background()
	pool := emptyDB(t)
	v1 := fstest.MapFS{
		"0001_a.sql": {Data: []byte(`CREATE TABLE a (x int);`)},
		"0002_b.sql": {Data: []byte(`CREATE TABLE b (x int);`)},
	}
	var buf bytes.Buffer
	old := log.Writer()
	log.SetOutput(&buf)
	defer log.SetOutput(old)
	if err := store.Migrate(ctx, pool, v1); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(buf.String(), "migration 0001_a.sql applied (sha256 ") || !strings.Contains(buf.String(), "migration 0002_b.sql applied") {
		t.Fatalf("log: %q", buf.String())
	}
	var n int
	pool.QueryRow(ctx, `SELECT count(*) FROM schema_migrations WHERE length(sha256) = 64`).Scan(&n)
	if n != 2 {
		t.Fatalf("checksums recorded: %d", n)
	}
	// A newer binary adds 0003; the older one (v1) must refuse that schema.
	v2 := fstest.MapFS{"0003_c.sql": {Data: []byte(`CREATE TABLE c (x int);`)}}
	for k, f := range v1 {
		v2[k] = f
	}
	if err := store.Migrate(ctx, pool, v2); err != nil {
		t.Fatal(err)
	}
	err := store.Migrate(ctx, pool, v1)
	if err == nil || !strings.Contains(err.Error(), "0003_c.sql") {
		t.Fatalf("older binary on a newer schema: %v", err)
	}
	// A file that changed after it was applied: a warning, not a failure.
	buf.Reset()
	v2["0002_b.sql"] = &fstest.MapFile{Data: []byte(`CREATE TABLE b (x bigint);`)}
	if err := store.Migrate(ctx, pool, v2); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(buf.String(), "WARNING: migration 0002_b.sql changed") {
		t.Fatalf("no warning for a changed migration: %q", buf.String())
	}
	// Rows from before checksums were kept get theirs filled in, silently.
	pool.Exec(ctx, `UPDATE schema_migrations SET sha256 = NULL WHERE version = '0001_a.sql'`)
	buf.Reset()
	if err := store.Migrate(ctx, pool, v2); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(buf.String(), "0001_a.sql") {
		t.Fatalf("backfill logged: %q", buf.String())
	}
	pool.QueryRow(ctx, `SELECT count(*) FROM schema_migrations WHERE sha256 IS NULL`).Scan(&n)
	if n != 0 {
		t.Fatal("checksum not backfilled")
	}
}
