// SPDX-License-Identifier: AGPL-3.0-or-later

package matrix

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/hex"
	"os"
	"strings"
	"testing"

	_ "github.com/jackc/pgx/v5/stdlib"

	"homewren/migrations"
)

// testDB gives a test its own schema with the bridge's tables (migration
// 0018, renamed) and account schemas for bridgeID, dropped afterwards. It
// needs DATABASE_URL.
func testDB(t testing.TB) *DB {
	t.Helper()
	dsn := os.Getenv("DATABASE_URL")
	if dsn == "" {
		t.Skip("DATABASE_URL not set")
	}
	b := make([]byte, 6)
	_, _ = rand.Read(b)
	schema := "bmt_" + hex.EncodeToString(b)
	raw, err := migrations.FS.ReadFile("0018_bridge_matrix.sql")
	if err != nil {
		t.Fatal(err)
	}
	ddl := strings.ReplaceAll(string(raw), "bridge_matrix", schema)
	admin, err := sql.Open("pgx", dsn)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := admin.Exec(ddl); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		defer admin.Close()
		var drops []string
		rows, err := admin.Query(`SELECT nspname FROM pg_namespace WHERE starts_with(nspname, $1)`, schema)
		if err != nil {
			return
		}
		for rows.Next() {
			var s string
			if rows.Scan(&s) == nil {
				drops = append(drops, s)
			}
		}
		rows.Close()
		for _, s := range drops {
			_, _ = admin.Exec(`DROP SCHEMA ` + s + ` CASCADE`)
		}
	})
	sep := "?"
	if strings.Contains(dsn, "?") {
		sep = "&"
	}
	db, err := OpenDB(dsn + sep + "search_path=" + schema)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	if err := db.CreateAccount(context.Background(), bridgeID); err != nil {
		t.Fatal(err)
	}
	return db
}
