// SPDX-License-Identifier: AGPL-3.0-or-later

package bridgehost

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"net/url"
	"regexp"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

// DBAccess is how a worker reaches its schema.
type DBAccess struct {
	DSN        string // for the worker; never logged (it holds a password)
	Role       string // the role it connects as
	Restricted bool   // the role sees only the worker's schema
	Reason     string // why not, when not
}

var schemaRe = regexp.MustCompile(`^bridge_[a-z0-9_]{1,32}$`)

// PrepareDB gives a worker its database access. Where hcpd's database user
// may create roles, the worker gets its own role, which owns its schema and
// nothing else, with a fresh password each time hcpd starts it: a bug in
// the bridge's libraries can't read or change hcpd's tables. Otherwise it
// uses hcpd's own user with its schema first on the search path (and the
// reason is logged).
func PrepareDB(ctx context.Context, pool *pgxpool.Pool, dsn, schema string) (DBAccess, error) {
	if !schemaRe.MatchString(schema) {
		return DBAccess{}, fmt.Errorf("bad schema name %q", schema)
	}
	shared := func(reason string) (DBAccess, error) {
		d, err := withParams(dsn, "", "", schema)
		if err != nil {
			return DBAccess{}, err
		}
		return DBAccess{DSN: d, Reason: reason}, nil
	}
	var super, createRole bool
	var db string
	if err := pool.QueryRow(ctx, `SELECT rolsuper, rolcreaterole, current_database() FROM pg_roles WHERE rolname = current_user`).Scan(&super, &createRole, &db); err != nil {
		return DBAccess{}, err
	}
	if !super && !createRole {
		return shared("hcpd's database user can't create roles, so the worker uses it (with its own schema first on the search path)")
	}
	if _, err := url.Parse(dsn); err != nil || !strings.Contains(dsn, "://") {
		return shared("DATABASE_URL isn't a URL, so the worker uses hcpd's user")
	}
	role := roleName(db, schema)
	pw := make([]byte, 24)
	if _, err := rand.Read(pw); err != nil {
		return DBAccess{}, err
	}
	pass := hex.EncodeToString(pw)
	qrole := pgx.Identifier{role}.Sanitize()
	qschema := pgx.Identifier{schema}.Sanitize()
	err := func() error {
		tx, err := pool.Begin(ctx)
		if err != nil {
			return err
		}
		defer tx.Rollback(ctx)
		var exists bool
		if err := tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM pg_roles WHERE rolname=$1)`, role).Scan(&exists); err != nil {
			return err
		}
		if !exists {
			if _, err := tx.Exec(ctx, `CREATE ROLE `+qrole+` LOGIN NOSUPERUSER NOCREATEDB NOCREATEROLE NOINHERIT NOREPLICATION`); err != nil {
				return err
			}
		}
		stmts := []string{
			`ALTER ROLE ` + qrole + ` WITH LOGIN PASSWORD '` + pass + `'`, // hex: nothing to escape
			`ALTER ROLE ` + qrole + ` SET search_path = ` + qschema,
			`GRANT CONNECT ON DATABASE ` + pgx.Identifier{db}.Sanitize() + ` TO ` + qrole,
		}
		if !super {
			stmts = append(stmts, `GRANT `+qrole+` TO current_user`) // so hcpd keeps rights over the schema
		}
		stmts = append(stmts, `ALTER SCHEMA `+qschema+` OWNER TO `+qrole)
		for _, s := range stmts {
			if _, err := tx.Exec(ctx, s); err != nil {
				return err
			}
		}
		rows, err := tx.Query(ctx, `SELECT c.relname, c.relkind FROM pg_class c JOIN pg_namespace n ON n.oid = c.relnamespace
			WHERE n.nspname = $1 AND c.relkind IN ('r','S','v','p') AND pg_get_userbyid(c.relowner) <> $2`, schema, role)
		if err != nil {
			return err
		}
		type rel struct{ name, kind string }
		rels, err := pgx.CollectRows(rows, func(r pgx.CollectableRow) (rel, error) {
			var x rel
			return x, r.Scan(&x.name, &x.kind)
		})
		if err != nil {
			return err
		}
		for _, r := range rels {
			kw := "TABLE"
			switch r.kind {
			case "S":
				kw = "SEQUENCE"
			case "v":
				kw = "VIEW"
			}
			if _, err := tx.Exec(ctx, `ALTER `+kw+` `+qschema+`.`+pgx.Identifier{r.name}.Sanitize()+` OWNER TO `+qrole); err != nil {
				return err
			}
		}
		return tx.Commit(ctx)
	}()
	if err != nil {
		return shared("couldn't set up the worker's role (" + err.Error() + "), so it uses hcpd's user")
	}
	wdsn, err := withParams(dsn, role, pass, schema)
	if err != nil {
		return DBAccess{}, err
	}
	cctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	c, err := pgx.Connect(cctx, wdsn)
	if err != nil {
		return shared("the worker's role can't log in (" + strings.ReplaceAll(err.Error(), pass, "…") + "; check pg_hba.conf), so it uses hcpd's user")
	}
	c.Close(ctx)
	return DBAccess{DSN: wdsn, Role: role, Restricted: true}, nil
}

// DropRole removes a worker's role (tests).
func DropRole(ctx context.Context, pool *pgxpool.Pool, db, schema string) error {
	role := pgx.Identifier{roleName(db, schema)}.Sanitize()
	_, err := pool.Exec(ctx, `DO $$ BEGIN IF EXISTS (SELECT 1 FROM pg_roles WHERE rolname = '`+roleName(db, schema)+`') THEN
		EXECUTE 'REASSIGN OWNED BY `+strings.ReplaceAll(role, `'`, `''`)+` TO current_user';
		EXECUTE 'DROP OWNED BY `+strings.ReplaceAll(role, `'`, `''`)+`';
		EXECUTE 'DROP ROLE `+strings.ReplaceAll(role, `'`, `''`)+`'; END IF; END $$`)
	return err
}

var roleBad = regexp.MustCompile(`[^a-z0-9_]`)

func roleName(db, schema string) string {
	r := roleBad.ReplaceAllString(strings.ToLower(db), "_") + "_" + schema
	if len(r) > 63 {
		r = r[len(r)-63:]
	}
	return r
}

// withParams returns dsn with another user (if user != "") and the schema
// first on the search path.
func withParams(dsn, user, pass, schema string) (string, error) {
	if !strings.Contains(dsn, "://") {
		// key=value form
		out := dsn + " search_path=" + schema
		if user != "" {
			out += " user=" + user + " password=" + pass
		}
		return out, nil
	}
	u, err := url.Parse(dsn)
	if err != nil {
		return "", err
	}
	if user != "" {
		u.User = url.UserPassword(user, pass)
	}
	q := u.Query()
	q.Set("search_path", schema)
	u.RawQuery = q.Encode()
	return u.String(), nil
}
