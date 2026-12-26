// SPDX-License-Identifier: AGPL-3.0-or-later

package store

import (
	"context"

	"homewren/internal/herr"
	"homewren/internal/thirdparty"
)

// LoadBlockedHosts reads the operator's additions to the third-party list
// into the thirdparty package. Called at startup and after every change.
func (s *Store) LoadBlockedHosts(ctx context.Context) error {
	rows, err := s.Pool.Query(ctx, `SELECT host, category, note FROM blocked_hosts`)
	if err != nil {
		return err
	}
	defer rows.Close()
	var es []thirdparty.Entry
	for rows.Next() {
		var e thirdparty.Entry
		if err := rows.Scan(&e.Host, &e.Category, &e.Note); err != nil {
			return err
		}
		es = append(es, e)
	}
	if err := rows.Err(); err != nil {
		return err
	}
	thirdparty.SetCustom(es)
	s.shareChanged()
	return nil
}

// AddBlockedHost adds (or updates) an operator entry.
func (s *Store) AddBlockedHost(ctx context.Context, by, host, category, note string) error {
	if !thirdparty.ValidHost(host) {
		return herr.BadRequestf("give a domain name such as tracker.example, without a scheme, port or path")
	}
	host = thirdparty.Normalize(host)
	if _, ok := thirdparty.Categories()[category]; !ok {
		return herr.BadRequestf("unknown category " + category)
	}
	if thirdparty.Softens(host, category) {
		e, _ := thirdparty.Match(host)
		return herr.Forbiddenf("the built-in list already has " + e.Host + " (" + e.Category + "); an entry can only add, never soften it (spec §5.4)")
	}
	if len(note) > 500 {
		return herr.BadRequestf("note is too long")
	}
	if _, err := s.Pool.Exec(ctx, `
		INSERT INTO blocked_hosts (host, category, note, added_by) VALUES ($1, $2, $3, $4)
		ON CONFLICT (host) DO UPDATE SET category = $2, note = $3`, host, category, note, by); err != nil {
		return err
	}
	return s.LoadBlockedHosts(ctx)
}

// RemoveBlockedHost removes an operator entry. Built-in entries can't be removed.
func (s *Store) RemoveBlockedHost(ctx context.Context, host string) error {
	if thirdparty.IsBuiltin(host) {
		return herr.New(herr.Forbidden, "built-in entries can't be removed (spec §5.4)")
	}
	tag, err := s.Pool.Exec(ctx, `DELETE FROM blocked_hosts WHERE host = $1`, host)
	if err != nil {
		return err
	}
	if tag.RowsAffected() == 0 {
		return herr.NotFoundf("no such entry")
	}
	return s.LoadBlockedHosts(ctx)
}
