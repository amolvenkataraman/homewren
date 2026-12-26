// SPDX-License-Identifier: AGPL-3.0-or-later

package matrix

// Database access: isolation between accounts (review 2026-12-21, finding
// 2). Everybody's Matrix account runs in one worker, each against a
// homeserver of its own choosing, so nothing one homeserver says may reach
// another account's encryption. mautrix-go keeps who is in a room, whose
// devices exist and which are trusted, which Olm messages were seen, in
// tables that aren't keyed by account. So its tables don't go into
// bridge_matrix (which holds the bridge's own state, every row keyed by the
// bridge id) but into schemas of the one account:
//
//	bridge_matrix                 bridges, accounts, portals, links, …
//	bridge_matrix_<hash>_a, _b    one account's crypto_* and mx_* tables
//
// Two schemas per bridge, so a new login builds its device's keys in the
// one the current device doesn't use, and a failed login changes nothing.
// homewren creates them (bridgehost.PrepareAccount): the worker's role may not
// create schemas, only use its own. The device whose keys a schema holds is
// in its crypto_account table. Deleting an account's encryption drops it all.
//
// Each account has a small pool of its own, whose connections see its
// schema only; the pools share a limit, so that many accounts can't use up
// the database's connections. Idle connections close after a few seconds.

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"errors"
	"fmt"
	"sync"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/stdlib"

	"homewren/internal/bridgehost"
)

const (
	accountConns = 32               // connections all accounts' pools share
	connWait     = 30 * time.Second // how long one waits for its turn
)

// DB is the worker's database access.
type DB struct {
	Main   *sql.DB // the bridge's own tables (schema bridge_matrix)
	schema string
	cfg    *pgx.ConnConfig
	slots  chan struct{}
}

// OpenDB opens the worker's database. dsn's search_path names the bridge's
// schema (bridge_matrix).
func OpenDB(dsn string) (*DB, error) {
	cfg, err := pgx.ParseConfig(dsn)
	if err != nil {
		return nil, errors.New("the worker's database address can't be read") // never quote it: it holds a password
	}
	schema := cfg.RuntimeParams["search_path"]
	if schema == "" {
		return nil, errors.New("the worker's database address names no schema (search_path)")
	}
	main := stdlib.OpenDB(*cfg)
	main.SetMaxOpenConns(8)
	main.SetMaxIdleConns(4)
	main.SetConnMaxIdleTime(5 * time.Minute)
	return &DB{Main: main, schema: schema, cfg: cfg, slots: make(chan struct{}, accountConns)}, nil
}

// Close closes the pool of the bridge's own tables.
func (d *DB) Close() error { return d.Main.Close() }

// limited makes connections for one account's schema within the shared limit.
type limited struct {
	driver.Connector
	slots chan struct{}
}

type limitedConn struct {
	*stdlib.Conn
	once    sync.Once
	release func()
}

func (c *limitedConn) Close() error {
	defer c.once.Do(c.release)
	return c.Conn.Close()
}

func (l limited) Connect(ctx context.Context) (driver.Conn, error) {
	t := time.NewTimer(connWait)
	defer t.Stop()
	select {
	case l.slots <- struct{}{}:
	case <-ctx.Done():
		return nil, ctx.Err()
	case <-t.C:
		return nil, fmt.Errorf("no free database connection for a Matrix account: %w", context.DeadlineExceeded)
	}
	release := func() { <-l.slots }
	c, err := l.Connector.Connect(ctx)
	if err != nil {
		release()
		return nil, err
	}
	pc, ok := c.(*stdlib.Conn)
	if !ok {
		c.Close()
		release()
		return nil, errors.New("unexpected database driver")
	}
	return &limitedConn{Conn: pc, release: release}, nil
}

// CreateAccount creates a bridge's account schemas where homewren doesn't do it
// for a role of less (bridgehost.PrepareAccount): external mode, tests.
func (d *DB) CreateAccount(ctx context.Context, bridge string) error {
	for _, s := range bridgehost.AccountSchemas(d.schema, bridge) {
		if _, err := d.Main.ExecContext(ctx, `CREATE SCHEMA IF NOT EXISTS `+quote(s)); err != nil {
			return err
		}
	}
	return nil
}

// open gives one account schema its pool and its mautrix tables.
func (d *DB) open(ctx context.Context, schema string) (*Crypto, error) {
	cfg := d.cfg.Copy()
	cfg.RuntimeParams["search_path"] = schema
	db := sql.OpenDB(limited{stdlib.GetConnector(*cfg), d.slots})
	db.SetMaxOpenConns(3)
	db.SetMaxIdleConns(1)
	db.SetConnMaxIdleTime(3 * time.Second)
	cr, err := NewCrypto(ctx, db)
	if err != nil {
		db.Close()
		return nil, err
	}
	cr.close = db.Close
	return cr, nil
}

// errNoKeys: the account's device isn't in the database, so it can't be
// run: a new Olm account under the old device's name would break its chats.
var errNoKeys = errors.New("this server no longer has this Matrix device's encryption keys; log in again in Settings › Bridges")

// CryptoFor opens the encryption state of a bridge's device.
func (d *DB) CryptoFor(ctx context.Context, bridge, device string) (*Crypto, error) {
	for _, s := range bridgehost.AccountSchemas(d.schema, bridge) {
		dev, err := deviceIn(ctx, d.Main, s, bridge)
		if err != nil {
			return nil, err
		}
		if dev != "" && dev == device {
			return d.open(ctx, s)
		}
	}
	return nil, errNoKeys
}

// SpareCrypto opens empty encryption state for a bridge's new device,
// beside that of the device keep ("" for none), which stays untouched.
func (d *DB) SpareCrypto(ctx context.Context, bridge, keep string) (*Crypto, error) {
	for _, s := range bridgehost.AccountSchemas(d.schema, bridge) {
		dev, err := deviceIn(ctx, d.Main, s, bridge)
		if err != nil {
			return nil, err
		}
		if dev != "" && dev == keep {
			continue
		}
		if err := wipeSchema(ctx, d.Main, s); err != nil {
			return nil, err
		}
		return d.open(ctx, s)
	}
	return nil, errors.New("no free place for a new device's keys")
}

// ForgetDevice deletes the encryption state of one device of a bridge, or
// with device "" of all of them.
func (d *DB) ForgetDevice(ctx context.Context, bridge, device string) error {
	for _, s := range bridgehost.AccountSchemas(d.schema, bridge) {
		if device != "" {
			if dev, err := deviceIn(ctx, d.Main, s, bridge); err != nil {
				return err
			} else if dev != device {
				continue
			}
		}
		if err := wipeSchema(ctx, d.Main, s); err != nil {
			return err
		}
	}
	return nil
}

// ForgetBridge removes everything a bridge stored: its rows in the bridge's
// tables and its account schemas.
func (d *DB) ForgetBridge(ctx context.Context, bridge string) error {
	tx, err := d.Main.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err := forgetRows(ctx, tx, bridge); err != nil {
		return err
	}
	for _, s := range bridgehost.AccountSchemas(d.schema, bridge) {
		if _, err := tx.ExecContext(ctx, `DROP SCHEMA IF EXISTS `+quote(s)+` CASCADE`); err != nil {
			return err
		}
	}
	return tx.Commit()
}

func forgetRows(ctx context.Context, tx *sql.Tx, bridge string) error {
	for _, t := range []string{"marks", "reactions", "link_events", "links", "ghosts", "portals", "accounts", "bridges"} {
		if _, err := tx.ExecContext(ctx, `DELETE FROM `+t+` WHERE bridge_id=$1`, bridge); err != nil {
			return err
		}
	}
	return nil
}

func quote(name string) string { return pgx.Identifier{name}.Sanitize() }

// querier is what *sql.DB and *sql.Tx share.
type querier interface {
	ExecContext(ctx context.Context, q string, args ...any) (sql.Result, error)
	QueryContext(ctx context.Context, q string, args ...any) (*sql.Rows, error)
	QueryRowContext(ctx context.Context, q string, args ...any) *sql.Row
}

// deviceIn returns the device whose keys an account schema holds, or "".
func deviceIn(ctx context.Context, q querier, schema, bridge string) (string, error) {
	var has bool
	if err := q.QueryRowContext(ctx, `SELECT to_regclass($1) IS NOT NULL`, quote(schema)+".crypto_account").Scan(&has); err != nil || !has {
		return "", err
	}
	var dev string
	err := q.QueryRowContext(ctx, `SELECT device_id FROM `+quote(schema)+`.crypto_account WHERE account_id=$1`, bridge).Scan(&dev)
	if errors.Is(err, sql.ErrNoRows) {
		return "", nil
	}
	return dev, err
}

// wipeSchema drops everything in a schema but the schema itself, which the
// worker's role couldn't create again.
func wipeSchema(ctx context.Context, db *sql.DB, schema string) error {
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	rows, err := tx.QueryContext(ctx, `SELECT 'TABLE', c.relname FROM pg_class c JOIN pg_namespace n ON n.oid=c.relnamespace
			WHERE n.nspname=$1 AND c.relkind IN ('r','p')
		UNION ALL SELECT 'TYPE', t.typname FROM pg_type t JOIN pg_namespace n ON n.oid=t.typnamespace WHERE n.nspname=$1 AND t.typtype='e'`, schema)
	if err != nil {
		return err
	}
	var drops []string
	for rows.Next() {
		var kind, name string
		if err := rows.Scan(&kind, &name); err != nil {
			rows.Close()
			return err
		}
		drops = append(drops, `DROP `+kind+` IF EXISTS `+quote(schema)+`.`+quote(name)+` CASCADE`)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return err
	}
	for _, q := range drops {
		if _, err := tx.ExecContext(ctx, q); err != nil {
			return err
		}
	}
	return tx.Commit()
}
