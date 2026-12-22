// SPDX-License-Identifier: AGPL-3.0-or-later

package bridgehost

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

// AccountSchemas names the two schemas that hold one bridge's library state
// (for Matrix, mautrix's crypto and room-state tables): schema is the
// network's (bridge_matrix). There are two so that a new login can prepare
// its keys beside the current device's. The bridge id is hashed: ids are
// case sensitive and may hold characters schema names shouldn't.
func AccountSchemas(schema, bridge string) [2]string {
	sum := sha256.Sum256([]byte(bridge))
	base := schema + "_" + hex.EncodeToString(sum[:10])
	return [2]string{base + "_a", base + "_b"}
}

// PrepareAccount creates a bridge's account schemas, owned by the role the
// worker connects as: the worker itself may not create schemas. It runs
// before every start and login, and also moves schemas made earlier under
// another role (an import, a changed DATABASE_URL) to the worker's.
func PrepareAccount(ctx context.Context, pool *pgxpool.Pool, acc DBAccess, schema, bridge string) error {
	tx, err := pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	for _, s := range AccountSchemas(schema, bridge) {
		if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtext($1))`, s); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `CREATE SCHEMA IF NOT EXISTS `+pgx.Identifier{s}.Sanitize()); err != nil {
			return fmt.Errorf("creating the account's schema: %w", err)
		}
		if acc.Restricted {
			if err := ownSchema(ctx, tx, s, acc.Role); err != nil {
				return fmt.Errorf("giving the worker the account's schema: %w", err)
			}
		}
	}
	return tx.Commit(ctx)
}

// ownSchema makes role the owner of a schema and of all in it.
func ownSchema(ctx context.Context, tx pgx.Tx, schema, role string) error {
	qrole, qschema := pgx.Identifier{role}.Sanitize(), pgx.Identifier{schema}.Sanitize()
	rows, err := tx.Query(ctx, `SELECT 'SCHEMA', '' FROM pg_namespace WHERE nspname = $1 AND pg_get_userbyid(nspowner) <> $2
		UNION ALL SELECT CASE c.relkind WHEN 'S' THEN 'SEQUENCE' WHEN 'v' THEN 'VIEW' ELSE 'TABLE' END, c.relname
			FROM pg_class c JOIN pg_namespace n ON n.oid = c.relnamespace
			WHERE n.nspname = $1 AND c.relkind IN ('r','S','v','p') AND pg_get_userbyid(c.relowner) <> $2
		UNION ALL SELECT 'TYPE', t.typname FROM pg_type t JOIN pg_namespace n ON n.oid = t.typnamespace
			WHERE n.nspname = $1 AND t.typtype = 'e' AND pg_get_userbyid(t.typowner) <> $2`, schema, role)
	if err != nil {
		return err
	}
	type obj struct{ kind, name string }
	objs, err := pgx.CollectRows(rows, func(r pgx.CollectableRow) (obj, error) {
		var x obj
		return x, r.Scan(&x.kind, &x.name)
	})
	if err != nil {
		return err
	}
	for _, o := range objs {
		name := qschema
		if o.kind != "SCHEMA" {
			name += "." + pgx.Identifier{o.name}.Sanitize()
		}
		if _, err := tx.Exec(ctx, `ALTER `+o.kind+` `+name+` OWNER TO `+qrole); err != nil {
			return err
		}
	}
	return nil
}
