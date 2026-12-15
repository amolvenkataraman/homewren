// SPDX-License-Identifier: AGPL-3.0-or-later

// Package store holds all SQL. Every write that produces an event goes through
// appendEvent, which takes the global seq from the event_seq counter row so that
// events commit in seq order (see docs/03-ARCHITECTURE.md).
package store

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"io/fs"
	"sort"
	"strings"
	"sync"
	"sync/atomic"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"

	"hcpd/internal/ids"
	"hcpd/internal/media"
)

// Store wraps the connection pool and the server settings SQL needs.
type Store struct {
	Pool     *pgxpool.Pool
	Domain   string
	Defaults Settings      // from the environment; stored settings override them (see Init)
	Signer   *media.Signer // set after Init; signs file URLs in served messages
	settings atomic.Pointer[Settings]
	features atomic.Pointer[[]string] // what this server implements (fed.go: Features)
	// convsUpdated is told which conversations got conv.updated outside a
	// request (a peer's features or trust changed: fed.go retierDomain), so
	// clients can be woken. SetConvsUpdated.
	convsUpdated atomic.Pointer[func([]string)]
	bridges      atomic.Pointer[bridgeReg]                  // Bridges profile: every bridge, by id and by its own user (bridges.go)
	reachChanged atomic.Pointer[func(userID, reach string)] // SetReachChanged
	opens        opens                                      // Bridges profile: open-chat requests waiting for bridges (bridges_open.go)
	bots         atomic.Pointer[botReg]                     // Bots profile: every bot, by user id and username (bots.go)
	fedEchoes    sync.Map                                   // message ids our people sent to a host, expected back in its feed (fed.go)
	bridgeLive   atomic.Pointer[func(userID string) bool]   // SetBridgeLive

	// SetBuiltinState (builtin.go)
	builtinState atomic.Pointer[func(b *Bridge) (string, string)]
}

// SetBridgeLive sets the function that says whether a bridge's own user is
// present (its feed or connection is live, spec §6.12).
func (s *Store) SetBridgeLive(fn func(userID string) bool) { s.bridgeLive.Store(&fn) }

// Live returns a copy of a bridge with Connected filled in, for serving.
func (s *Store) Live(b *Bridge) *Bridge {
	if b == nil {
		return nil
	}
	c := *b
	if fn := s.bridgeLive.Load(); fn != nil {
		c.Connected = (*fn)(b.UserID)
	}
	if c.Component != nil && c.Component.Connected {
		c.Connected = true
	}
	s.liveBuiltin(&c) // built-in bridges' state (builtin.go)
	return &c
}

// LiveAll is Live for a list.
func (s *Store) LiveAll(bs []*Bridge) []*Bridge {
	out := make([]*Bridge, 0, len(bs))
	for _, b := range bs {
		out = append(out, s.Live(b))
	}
	return out
}

// SetReachChanged sets the function told when an admin changes an
// account's reach (the XMPP server stops a gateway for an owner below open).
func (s *Store) SetReachChanged(fn func(userID, reach string)) { s.reachChanged.Store(&fn) }

// SetConvsUpdated sets the function told about conversations updated in the
// background (to wake their members).
func (s *Store) SetConvsUpdated(fn func(convIDs []string)) {
	s.convsUpdated.Store(&fn)
}

// querier is satisfied by *pgxpool.Pool and pgx.Tx.
type querier interface {
	Exec(ctx context.Context, sql string, args ...any) (pgconn.CommandTag, error)
	Query(ctx context.Context, sql string, args ...any) (pgx.Rows, error)
	QueryRow(ctx context.Context, sql string, args ...any) pgx.Row
}

// New returns a store for an open pool.
// Set Defaults before Init to change the default settings.
func New(pool *pgxpool.Pool, domain string, groupLimit int) *Store {
	s := &Store{Pool: pool, Domain: domain, Defaults: Settings{Registration: "open", GroupLimit: groupLimit, Bots: "everyone"}}
	s.settings.Store(&s.Defaults)
	return s
}

// Migrate applies every *.sql file in fsys not yet recorded in schema_migrations,
// in name order, each in its own transaction, under an advisory lock.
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
	names, err := fs.Glob(fsys, "*.sql")
	if err != nil {
		return err
	}
	sort.Strings(names)
	for _, name := range names {
		var exists bool
		if err := conn.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM schema_migrations WHERE version=$1)`, name).Scan(&exists); err != nil {
			return err
		}
		if exists {
			continue
		}
		sql, err := fs.ReadFile(fsys, name)
		if err != nil {
			return err
		}
		tx, err := conn.Begin(ctx)
		if err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, string(sql)); err != nil {
			tx.Rollback(ctx)
			return fmt.Errorf("migration %s: %w", name, err)
		}
		if _, err := tx.Exec(ctx, `INSERT INTO schema_migrations (version) VALUES ($1)`, name); err != nil {
			tx.Rollback(ctx)
			return err
		}
		if err := tx.Commit(ctx); err != nil {
			return err
		}
	}
	return nil
}

// Init records the server domain and loads or creates the media signing key.
// The domain is optional. It may be added, changed or removed only while no
// conversation has ever had federation turned on: after that, paired servers
// know this server and its users by it, so the server refuses to start.
func (s *Store) Init(ctx context.Context, publicURL string) error {
	var stored string
	err := s.Pool.QueryRow(ctx, `SELECT value FROM server_meta WHERE key='domain'`).Scan(&stored)
	if err != nil && !errors.Is(err, pgx.ErrNoRows) {
		return err
	}
	if stored != s.Domain {
		var federated bool
		if err := s.Pool.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM conversations WHERE federation <> 'off')`).Scan(&federated); err != nil {
			return err
		}
		if federated {
			return fmt.Errorf("HCP_DOMAIN is %q but federated conversations use %q; the domain can't change once federation has been turned on", s.Domain, stored)
		}
		if s.Domain == "" {
			_, err = s.Pool.Exec(ctx, `DELETE FROM server_meta WHERE key='domain'`)
		} else {
			_, err = s.Pool.Exec(ctx, `INSERT INTO server_meta (key, value) VALUES ('domain', $1)
				ON CONFLICT (key) DO UPDATE SET value = EXCLUDED.value`, s.Domain)
		}
		if err != nil {
			return err
		}
	}
	b := make([]byte, 32)
	if _, err := rand.Read(b); err != nil {
		return err
	}
	if _, err := s.Pool.Exec(ctx, `INSERT INTO server_meta (key, value) VALUES ('media_key', $1) ON CONFLICT DO NOTHING`, hex.EncodeToString(b)); err != nil {
		return err
	}
	var key string
	if err := s.Pool.QueryRow(ctx, `SELECT value FROM server_meta WHERE key='media_key'`).Scan(&key); err != nil {
		return err
	}
	kb, err := hex.DecodeString(key)
	if err != nil {
		return fmt.Errorf("bad media_key in server_meta: %w", err)
	}
	s.Signer = media.NewSigner(kb, publicURL)
	if err := s.LoadBlockedHosts(ctx); err != nil {
		return err
	}
	if err := s.loadBridges(ctx, s.Pool); err != nil {
		return err
	}
	if err := s.loadBots(ctx, s.Pool); err != nil {
		return err
	}
	return s.loadSettings(ctx)
}

// Federation states of a conversation.
const (
	FedOff    = "off"
	FedOn     = "on"
	FedLocked = "locked"
)

// addr renders a local user's address in a conversation with the given
// federation state: bare in local-only (off) conversations and outside any
// conversation; qualified with the server domain once a conversation has been
// opened to federation (on or locked).
func (s *Store) addr(localpart, fed string) string {
	if strings.Contains(localpart, "@") { // a remote user: the row holds the qualified address
		return localpart
	}
	if fed == FedOff || fed == "" || s.Domain == "" {
		return localpart
	}
	return localpart + "@" + s.Domain
}

// localpartOf parses an address of one of this server's users: a bare
// username, or username@<this domain>. Remote addresses aren't supported yet.
//
// Bridged people (<net>/<id>) and bridges' own users (*<net>/<owner>) are
// users of this server too (spec §3.2): their local part has no "@", so a
// qualified one ends in "@" and this server's domain.
func (s *Store) localpartOf(addr string) (string, bool) {
	a := strings.ToLower(strings.TrimSpace(addr))
	if ids.IsBridgedForm(a) {
		if s.Domain != "" {
			a = strings.TrimSuffix(a, "@"+s.Domain)
		}
		a = ids.CanonBridged(a) // any other "@" makes it invalid
		return a, ids.ValidBridged(a) || ids.ValidBridgeUser(a)
	}
	lp, dom, qualified := strings.Cut(a, "@")
	if qualified && (s.Domain == "" || dom != s.Domain) {
		return "", false
	}
	return lp, ids.ValidLocalpart(lp)
}

func isUnique(err error, constraint string) bool {
	var pe *pgconn.PgError
	return errors.As(err, &pe) && pe.Code == "23505" && (constraint == "" || pe.ConstraintName == constraint)
}

// inTx runs fn in a transaction, committing if it returns nil.
func (s *Store) inTx(ctx context.Context, fn func(tx pgx.Tx) error) error {
	tx, err := s.Pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	if err := fn(tx); err != nil {
		return err
	}
	return tx.Commit(ctx)
}
