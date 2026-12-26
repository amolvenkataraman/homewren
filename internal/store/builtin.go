// SPDX-License-Identifier: AGPL-3.0-or-later

package store

// Built-in bridges (spec §10.10). homewren runs some bridges itself, in a
// worker it starts from its own binary (internal/bridgehost). Each is still
// an ordinary §10 bridge with one owner; this file holds what is extra:
// the admin's per-network switch (off, on for everyone, on for chosen
// people) and each built-in bridge's account, with its secrets sealed by
// the bridges key file (never readable from the database alone).

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/json"
	"errors"

	"github.com/jackc/pgx/v5"

	"homewren/internal/herr"
)

// Built-in network modes.
const (
	BuiltinOff      = "off"
	BuiltinEveryone = "everyone"
	BuiltinChosen   = "chosen"
)

// BuiltinInfo is what a built-in bridge adds to the bridge object.
type BuiltinInfo struct {
	Module string `json:"module"`
	// Account is the person's account on the network (@alice:example.org);
	// once logged in, Server is its homeserver's client API and Device the
	// bridge's device there.
	Account *string `json:"account"`
	Server  *string `json:"server"`
	Device  *string `json:"device"`
	// State: off (the admin turned the network off for the owner),
	// logged_out, paused, starting, running, error. Filled in when served.
	State string  `json:"state"`
	Note  *string `json:"note,omitempty"`
	// Verified: the device was cross-signed with the account's recovery key.
	Verified bool `json:"verified"`
}

// BuiltinMode is one network's admin settings.
type BuiltinMode struct {
	Mode   string
	People []string // user ids, for chosen
	// Catch-up after an outage (spec §10.8): missed upstream messages no
	// older than CatchupMaxAge seconds, at most CatchupMaxEvents a room.
	CatchupMaxAge    int
	CatchupMaxEvents int
}

// Catch-up defaults: 72 hours, 1000 events a room.
const (
	DefaultCatchupMaxAge    = 72 * 3600
	DefaultCatchupMaxEvents = 1000
)

// BuiltinModeOf returns a network's settings, with defaults when unset.
func BuiltinModeOf(modes map[string]BuiltinMode, net string) BuiltinMode {
	m, ok := modes[net]
	if !ok {
		return BuiltinMode{Mode: BuiltinOff, CatchupMaxAge: DefaultCatchupMaxAge, CatchupMaxEvents: DefaultCatchupMaxEvents}
	}
	return m
}

// SetBuiltinState sets the function that says what the bridge worker
// reports about a built-in bridge (state, note), for serving.
func (s *Store) SetBuiltinState(fn func(b *Bridge) (string, string)) { s.builtinState.Store(&fn) }

// liveBuiltin fills in a built-in bridge's state on a served copy.
func (s *Store) liveBuiltin(c *Bridge) {
	if c.Builtin == nil {
		return
	}
	bi := *c.Builtin
	c.Builtin = &bi
	switch {
	case c.builtinOff:
		bi.State = "off"
	case c.Disabled:
		bi.State = "paused"
	case c.NeedsApproval:
		bi.State = "pending"
	case bi.Device == nil:
		bi.State = "logged_out"
	default:
		bi.State = "starting"
		if bi.Note != nil { // what stopped it, until it runs again
			bi.State = "error"
		}
		if fn := s.builtinState.Load(); fn != nil {
			if st, note := (*fn)(c); st != "" {
				bi.State = st
				if note != "" {
					bi.Note = &note
				}
			}
		}
	}
}

// BuiltinModes returns every network's switch (missing ones are off).
func (s *Store) BuiltinModes(ctx context.Context) (map[string]BuiltinMode, error) {
	return builtinModes(ctx, s.Pool)
}

func builtinModes(ctx context.Context, q querier) (map[string]BuiltinMode, error) {
	out := map[string]BuiltinMode{}
	rows, err := q.Query(ctx, `SELECT n.net, n.mode, n.catchup_max_age, n.catchup_max_events,
		coalesce(array_agg(p.user_id ORDER BY p.user_id) FILTER (WHERE p.user_id IS NOT NULL), '{}')
		FROM builtin_networks n LEFT JOIN builtin_network_people p ON p.net = n.net GROUP BY n.net`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var net string
		var m BuiltinMode
		if err := rows.Scan(&net, &m.Mode, &m.CatchupMaxAge, &m.CatchupMaxEvents, &m.People); err != nil {
			return nil, err
		}
		out[net] = m
	}
	return out, rows.Err()
}

// BuiltinAllowed reports whether a network is on for a person.
func (m BuiltinMode) Allowed(userID string) bool {
	switch m.Mode {
	case BuiltinEveryone:
		return true
	case BuiltinChosen:
		for _, p := range m.People {
			if p == userID {
				return true
			}
		}
	}
	return false
}

// BuiltinUpdate changes a network's settings; nil fields stay.
type BuiltinUpdate struct {
	Mode             *string
	People           []string // user ids; nil keeps the list
	CatchupMaxAge    *int
	CatchupMaxEvents *int
}

// SetBuiltinMode changes a network's settings. Bridges whose owner loses
// the network stop (their token gets bridge.offline); their accounts are
// kept.
func (s *Store) SetBuiltinMode(ctx context.Context, net string, up BuiltinUpdate) error {
	if up.Mode != nil {
		switch *up.Mode {
		case BuiltinOff, BuiltinEveryone, BuiltinChosen:
		default:
			return herr.BadRequestf("mode is off, everyone or chosen")
		}
	}
	if up.CatchupMaxAge != nil && (*up.CatchupMaxAge < 0 || *up.CatchupMaxAge > 30*24*3600) {
		return herr.BadRequestf("catchup_max_age is 0 to 2592000 seconds (30 days)")
	}
	if up.CatchupMaxEvents != nil && (*up.CatchupMaxEvents < 0 || *up.CatchupMaxEvents > 10000) {
		return herr.BadRequestf("catchup_max_events is 0 to 10000")
	}
	err := s.inTx(ctx, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, `INSERT INTO builtin_networks (net) VALUES ($1) ON CONFLICT (net) DO NOTHING`, net); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `UPDATE builtin_networks SET mode=COALESCE($2, mode), catchup_max_age=COALESCE($3, catchup_max_age),
			catchup_max_events=COALESCE($4, catchup_max_events), updated_at=now() WHERE net=$1`,
			net, up.Mode, up.CatchupMaxAge, up.CatchupMaxEvents); err != nil {
			return err
		}
		if up.People == nil {
			return nil
		}
		if _, err := tx.Exec(ctx, `DELETE FROM builtin_network_people WHERE net=$1`, net); err != nil {
			return err
		}
		if len(up.People) > 0 {
			if _, err := tx.Exec(ctx, `INSERT INTO builtin_network_people (net, user_id) SELECT $1, unnest($2::text[]) ON CONFLICT DO NOTHING`, net, up.People); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		return err
	}
	return s.ReloadBridges(ctx)
}

// decorateBuiltin fills in built-in bridges' info and whether their network
// is off for their owner.
func (s *Store) decorateBuiltin(ctx context.Context, q querier, list []*Bridge) error {
	modes, err := builtinModes(ctx, q)
	if err != nil {
		return err
	}
	rows, err := q.Query(ctx, `SELECT bridge_id, module, account, server, device, note, verified FROM bridge_builtin`)
	if err != nil {
		return err
	}
	info := map[string]*BuiltinInfo{}
	for rows.Next() {
		var id string
		bi := &BuiltinInfo{}
		if err := rows.Scan(&id, &bi.Module, &bi.Account, &bi.Server, &bi.Device, &bi.Note, &bi.Verified); err != nil {
			rows.Close()
			return err
		}
		info[id] = bi
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return err
	}
	for _, b := range list {
		if bi, ok := info[b.ID]; ok {
			b.Builtin = bi
			b.builtinOff = !BuiltinModeOf(modes, bi.Module).Allowed(b.OwnerID)
		}
	}
	return nil
}

// BuiltinOff reports whether a built-in bridge's network is off for its
// owner.
func (b *Bridge) BuiltinOff() bool { return b.builtinOff }

// CreateBuiltinBridge sets up a person's built-in bridge (not yet logged
// in). Its device gets an unusable token until homewren mints one for the
// worker.
func (s *Store) CreateBuiltinBridge(ctx context.Context, owner User, in BridgeInput, module, account, server string, approve bool) (*Bridge, error) {
	in.afterInsert = func(ctx context.Context, tx pgx.Tx, id string) error {
		_, err := tx.Exec(ctx, `INSERT INTO bridge_builtin (bridge_id, module, account, server) VALUES ($1, $2, $3, NULLIF($4, ''))`, id, module, account, server)
		return err
	}
	return s.CreateBridge(ctx, owner, in, unusableTokenHash(), approve)
}

func unusableTokenHash() []byte {
	b := make([]byte, 32)
	_, _ = rand.Read(b)
	h := sha256.Sum256(b)
	return h[:]
}

// BuiltinSecrets returns a built-in bridge's sealed secrets.
func (s *Store) BuiltinSecrets(ctx context.Context, id string) (map[string]string, error) {
	var raw []byte
	err := s.Pool.QueryRow(ctx, `SELECT secrets FROM bridge_builtin WHERE bridge_id=$1`, id).Scan(&raw)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, herr.New(herr.BridgeNotFound, "no such built-in bridge")
	}
	if err != nil {
		return nil, err
	}
	out := map[string]string{}
	return out, json.Unmarshal(raw, &out)
}

// BuiltinAccount is a logged-in account to record.
type BuiltinAccount struct {
	Account, Server, Device string
	Secrets                 map[string]string // sealed
	Verified                bool
}

// SetBuiltinAccount records a login (or, with a nil account, a logout:
// the device and its secrets are forgotten; the account it was for stays).
func (s *Store) SetBuiltinAccount(ctx context.Context, id string, a *BuiltinAccount) error {
	var err error
	if a == nil {
		_, err = s.Pool.Exec(ctx, `UPDATE bridge_builtin SET device=NULL, secrets='{}', verified=false, note=NULL, updated_at=now() WHERE bridge_id=$1`, id)
	} else {
		sec, _ := json.Marshal(a.Secrets)
		_, err = s.Pool.Exec(ctx, `UPDATE bridge_builtin SET account=$2, server=$3, device=$4, secrets=$5, verified=$6, note=NULL, updated_at=now() WHERE bridge_id=$1`,
			id, a.Account, a.Server, a.Device, sec, a.Verified)
	}
	if err != nil {
		return err
	}
	return s.ReloadBridges(ctx)
}

// SetBuiltinNote records (or clears, with "") a note about a built-in
// bridge's account, such as "Matrix signed this device out".
func (s *Store) SetBuiltinNote(ctx context.Context, id, note string) error {
	_, err := s.Pool.Exec(ctx, `UPDATE bridge_builtin SET note=NULLIF($2, ''), updated_at=now() WHERE bridge_id=$1 AND note IS DISTINCT FROM NULLIF($2, '')`, id, note)
	if err != nil {
		return err
	}
	return s.ReloadBridges(ctx)
}

// ForgetBuiltin removes a deleted built-in bridge's account record.
func (s *Store) ForgetBuiltin(ctx context.Context, id string) error {
	_, err := s.Pool.Exec(ctx, `DELETE FROM bridge_builtin WHERE bridge_id=$1`, id)
	return err
}

// BuiltinBridges lists the built-in bridges of a module that aren't deleted.
func (s *Store) BuiltinBridges(module string) []*Bridge {
	var out []*Bridge
	for _, b := range s.ActiveBridges() {
		if b.Builtin != nil && b.Builtin.Module == module {
			out = append(out, b)
		}
	}
	return out
}

// SetBuiltinReaches replaces a built-in bridge's hosts (homewren computes them
// from the account; the owner can't edit them). approve keeps or sets the
// admin's approval of refused hosts.
func (s *Store) SetBuiltinReaches(ctx context.Context, id string, reaches []string, approve bool) (*Bridge, error) {
	b, err := s.liveBridge(id)
	if err != nil {
		return nil, err
	}
	clean, err := cleanReaches(reaches)
	if err != nil {
		return nil, err
	}
	err = s.retierBridge(ctx, b.ID, func(tx pgx.Tx) error {
		_, err := tx.Exec(ctx, `UPDATE bridges SET reaches=$2, allow_refused=$3 WHERE id=$1`, b.ID, clean, approve)
		return err
	})
	if err != nil {
		return nil, err
	}
	return s.BridgeByID(b.ID), nil
}

// UsersByID returns people's addresses and names, in id order.
func (s *Store) UsersByID(ctx context.Context, ids []string) ([]User, error) {
	rows, err := s.Pool.Query(ctx, `SELECT id, localpart, display_name FROM users WHERE id = ANY($1) ORDER BY localpart`, ids)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, func(r pgx.CollectableRow) (User, error) {
		var u User
		return u, r.Scan(&u.ID, &u.Addr, &u.DisplayName)
	})
}
