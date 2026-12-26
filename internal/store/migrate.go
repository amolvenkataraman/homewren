// SPDX-License-Identifier: AGPL-3.0-or-later

package store

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io/fs"
	"log"
	"sort"
	"strings"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

// Migrate applies every *.sql file in fsys not yet recorded in
// schema_migrations, in name order, each in its own transaction, under an
// advisory lock, and logs each one it applies.
//
// It refuses to run on a database that has migrations fsys doesn't know:
// an older homewren on a schema a newer one upgraded (there are no down
// migrations; roll back by restoring the pre-upgrade dump). It records each
// file's sha256 and warns when an applied file has changed since.
func Migrate(ctx context.Context, pool *pgxpool.Pool, fsys fs.FS) error {
	conn, err := pool.Acquire(ctx)
	if err != nil {
		return err
	}
	defer conn.Release()
	if _, err := conn.Exec(ctx, `SELECT pg_advisory_lock(7262001)`); err != nil {
		return err
	}
	defer conn.Exec(context.Background(), `SELECT pg_advisory_unlock(7262001)`)
	if _, err := conn.Exec(ctx, `CREATE TABLE IF NOT EXISTS schema_migrations (
		version TEXT PRIMARY KEY, applied_at TIMESTAMPTZ NOT NULL DEFAULT now())`); err != nil {
		return err
	}
	// The runner's own bookkeeping, not a numbered migration: older databases get the column here.
	if _, err := conn.Exec(ctx, `ALTER TABLE schema_migrations ADD COLUMN IF NOT EXISTS sha256 TEXT`); err != nil {
		return err
	}
	names, err := fs.Glob(fsys, "*.sql")
	if err != nil {
		return err
	}
	sort.Strings(names)
	files := map[string]string{} // name → sha256
	for _, name := range names {
		b, err := fs.ReadFile(fsys, name)
		if err != nil {
			return err
		}
		sum := sha256.Sum256(b)
		files[name] = hex.EncodeToString(sum[:])
	}
	rows, err := conn.Query(ctx, `SELECT version, COALESCE(sha256, '') FROM schema_migrations`)
	if err != nil {
		return err
	}
	applied := map[string]string{}
	var row struct{ v, sum string }
	_, err = pgx.ForEachRow(rows, []any{&row.v, &row.sum}, func() error {
		applied[row.v] = row.sum
		return nil
	})
	if err != nil {
		return err
	}
	var unknown []string
	for v := range applied {
		if _, ok := files[v]; !ok {
			unknown = append(unknown, v)
		}
	}
	if len(unknown) > 0 {
		sort.Strings(unknown)
		return fmt.Errorf("the database has migrations this homewren doesn't know (%s): a newer homewren upgraded it. Run that release, or restore the dump taken before the upgrade", strings.Join(unknown, ", "))
	}
	for _, name := range names {
		sum, done := applied[name]
		switch {
		case done && sum == "":
			// Applied before checksums were kept: record the current file's.
			if _, err := conn.Exec(ctx, `UPDATE schema_migrations SET sha256=$2 WHERE version=$1`, name, files[name]); err != nil {
				return err
			}
			continue
		case done && sum != files[name]:
			log.Printf("WARNING: migration %s changed after it was applied (sha256 %s, now %s): the schema may differ from what this release expects", name, sum[:12], files[name][:12])
			continue
		case done:
			continue
		}
		sql, _ := fs.ReadFile(fsys, name)
		tx, err := conn.Begin(ctx)
		if err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, string(sql)); err != nil {
			tx.Rollback(ctx)
			return fmt.Errorf("migration %s: %w", name, err)
		}
		if _, err := tx.Exec(ctx, `INSERT INTO schema_migrations (version, sha256) VALUES ($1, $2)`, name, files[name]); err != nil {
			tx.Rollback(ctx)
			return err
		}
		if err := tx.Commit(ctx); err != nil {
			return err
		}
		log.Printf("migration %s applied (sha256 %s)", name, files[name][:12])
	}
	return nil
}
