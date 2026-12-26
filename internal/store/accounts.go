// SPDX-License-Identifier: AGPL-3.0-or-later

package store

import (
	"context"
	"encoding/json"
	"errors"
	"time"

	"github.com/jackc/pgx/v5"

	"homewren/internal/herr"
	"homewren/internal/ids"
)

// Me is GET /me: the user plus what only they (and admins) see.
type Me struct {
	User
	Admin bool   `json:"admin"`
	Reach string `json:"reach"` // spec §6.10
	// Voicemail: people may leave a message when this person doesn't answer
	// a call (§6.9). Theirs to change with PATCH /me.
	Voicemail bool `json:"voicemail"`
	// Limits an admin set (§6.15); left out when there are none.
	Limits *Limits `json:"limits,omitempty"`
	Child  bool    `json:"child,omitempty"` // a child's account: see GET /me/child (§6.13)
}

// AdminUser is one row of GET /admin/users.
type AdminUser struct {
	User
	Admin     bool       `json:"admin"`
	Disabled  bool       `json:"disabled"`
	CreatedAt time.Time  `json:"created_at"`
	LastSeen  *time.Time `json:"last_seen"` // never a child's (spec §6.13)
	Devices   int        `json:"devices"`
	Reach     string     `json:"reach"`  // spec §6.10
	Limits    Limits     `json:"limits"` // spec §6.15
	// Conversations the account left because its reach was lowered.
	Left []LeftConv `json:"left,omitempty"`
	Wake []string   `json:"-"` // conversations hosted here whose members to wake
}

// Device is one of a user's logins.
type Device struct {
	ID        string     `json:"id"`
	Name      string     `json:"name"`
	CreatedAt time.Time  `json:"created_at"`
	LastSeen  *time.Time `json:"last_seen"`
	Current   bool       `json:"current"`
	Platform  *string    `json:"platform"` // mobile, desktop, web, or null (spec §6.12)
}

// newAccount inserts a user. With firstAdmin, the first account on a server
// is its admin (test setups on the loopback only, Store.FirstUserAdmin); the
// advisory lock makes "first" exact when two sign up at once.
func newAccount(ctx context.Context, tx pgx.Tx, lp, name string, hash *string, admin, firstAdmin bool) (User, error) {
	u := User{ID: ids.New(ids.User), Addr: lp, DisplayName: name}
	if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock(7262002)`); err != nil {
		return u, err
	}
	// Usernames never contain "/" or "*": those are bridged addresses (§3.1).
	if !ids.ValidUsername(lp) {
		return u, herr.BadRequestf("username must be 1-64 characters: a-z, 0-9, dot, underscore, hyphen, and not only dots")
	}
	_, err := tx.Exec(ctx, `INSERT INTO users (id, localpart, display_name, password_hash, admin)
		VALUES ($1, $2, $3, $4, $5 OR ($6 AND NOT EXISTS (SELECT 1 FROM users)))`, u.ID, lp, name, hash, admin, firstAdmin)
	if isUnique(err, "users_localpart_key") {
		return u, herr.New(herr.ConflictUsername, "that username is taken")
	}
	return u, err
}

// HasAdmin reports whether any enabled admin account exists.
func (s *Store) HasAdmin(ctx context.Context) (bool, error) {
	var ok bool
	err := s.Pool.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM users WHERE admin AND disabled_at IS NULL AND kind = 'person' AND domain IS NULL)`).Scan(&ok)
	return ok, err
}

// IsAdmin reports whether the user is an enabled admin.
func (s *Store) IsAdmin(ctx context.Context, userID string) (bool, error) {
	var ok bool
	err := s.Pool.QueryRow(ctx, `SELECT admin AND disabled_at IS NULL FROM users WHERE id=$1`, userID).Scan(&ok)
	if errors.Is(err, pgx.ErrNoRows) {
		return false, nil
	}
	return ok, err
}

// GetMe returns the viewer's own account.
func (s *Store) GetMe(ctx context.Context, userID string) (Me, error) {
	var m Me
	var kind string
	var bridgeID, remote *string
	err := s.Pool.QueryRow(ctx, `SELECT u.id, u.localpart, u.display_name, u.avatar, u.admin, u.kind, u.bridge_id, u.remote, u.reach, u.voicemail FROM users u WHERE u.id=$1`, userID).
		Scan(&m.ID, &m.Addr, &m.DisplayName, &m.Avatar, &m.Admin, &kind, &bridgeID, &remote, &m.Reach, &m.Voicemail)
	if errors.Is(err, pgx.ErrNoRows) {
		return m, herr.NotFoundf("no such user")
	}
	s.userKind(&m.User, kind, bridgeID, remote)
	m.AvatarURL = s.AvatarURL(m.Avatar, userID)
	m.Child = s.isChild(userID)
	if l := s.LimitsOf(userID); !l.none() {
		m.Limits = &l
	}
	return m, err
}

// ProfileUpdate is PATCH /me. Avatar: nil leaves it, a pointer to "" clears it.
type ProfileUpdate struct {
	DisplayName *string
	Avatar      *string
	Voicemail   *bool
}

// UpdateProfile changes the viewer's display name, avatar or voicemail switch. An avatar must be
// an image the viewer uploaded.
func (s *Store) UpdateProfile(ctx context.Context, userID string, u ProfileUpdate) (Me, error) {
	if u.DisplayName != nil {
		if _, err := s.Pool.Exec(ctx, `UPDATE users SET display_name=$2 WHERE id=$1`, userID, *u.DisplayName); err != nil {
			return Me{}, err
		}
	}
	if u.Avatar != nil {
		var av *string
		if *u.Avatar != "" {
			var ok bool
			if err := s.Pool.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM uploads up JOIN files f ON f.id = up.file_id
				WHERE up.user_id=$1 AND up.file_id=$2 AND f.mime IN ('image/jpeg','image/png','image/gif','image/webp'))`,
				userID, *u.Avatar).Scan(&ok); err != nil {
				return Me{}, err
			}
			if !ok {
				return Me{}, herr.BadRequestf("avatar must be an image you uploaded")
			}
			av = u.Avatar
		}
		if _, err := s.Pool.Exec(ctx, `UPDATE users SET avatar=$2 WHERE id=$1`, userID, av); err != nil {
			return Me{}, err
		}
	}
	if u.Voicemail != nil {
		if _, err := s.Pool.Exec(ctx, `UPDATE users SET voicemail=$2 WHERE id=$1`, userID, *u.Voicemail); err != nil {
			return Me{}, err
		}
	}
	return s.GetMe(ctx, userID)
}

// PasswordHash returns the user's password hash.
func (s *Store) PasswordHash(ctx context.Context, userID string) (string, error) {
	var h string
	err := s.Pool.QueryRow(ctx, `SELECT password_hash FROM users WHERE id=$1`, userID).Scan(&h)
	return h, err
}

// ChangePassword replaces the user's password hash and ends every other
// session of the account (HTTP devices, XMPP sessions, bots' and bridges'
// devices aside: those are other accounts), like an admin's reset. It
// returns the revoked devices, so the caller closes their connections.
func (s *Store) ChangePassword(ctx context.Context, userID, hash, keepDevice string) ([]string, error) {
	var revoked []string
	err := s.inTx(ctx, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, `UPDATE users SET password_hash=$2 WHERE id=$1`, userID, hash); err != nil {
			return err
		}
		rows, err := tx.Query(ctx, `UPDATE devices SET revoked_at=now() WHERE user_id=$1 AND revoked_at IS NULL AND id <> $2 RETURNING id`, userID, keepDevice)
		if err != nil {
			return err
		}
		if revoked, err = pgx.CollectRows(rows, pgx.RowTo[string]); err != nil {
			return err
		}
		_, err = tx.Exec(ctx, `DELETE FROM push_subscriptions p USING devices d WHERE d.id = p.device_id AND d.user_id=$1 AND d.id <> $2`, userID, keepDevice)
		return err
	})
	return revoked, err
}

// Devices lists the user's active logins.
func (s *Store) Devices(ctx context.Context, userID, currentDevice string) ([]Device, error) {
	rows, err := s.Pool.Query(ctx, `SELECT id, name, created_at, last_seen, platform FROM devices
		WHERE user_id=$1 AND revoked_at IS NULL ORDER BY last_seen DESC NULLS LAST, created_at DESC`, userID)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, func(r pgx.CollectableRow) (Device, error) {
		var d Device
		err := r.Scan(&d.ID, &d.Name, &d.CreatedAt, &d.LastSeen, &d.Platform)
		d.Current = d.ID == currentDevice
		return d, err
	})
}

// RevokeOwnDevice ends one of the user's own sessions.
func (s *Store) RevokeOwnDevice(ctx context.Context, userID, deviceID string) error {
	tag, err := s.Pool.Exec(ctx, `UPDATE devices SET revoked_at=now() WHERE id=$1 AND user_id=$2 AND revoked_at IS NULL`, deviceID, userID)
	if err != nil {
		return err
	}
	if tag.RowsAffected() == 0 {
		return herr.NotFoundf("no such device")
	}
	_, err = s.Pool.Exec(ctx, `DELETE FROM push_subscriptions WHERE device_id=$1`, deviceID)
	return err
}

// revokeAll ends every session of a user and returns the device ids.
func revokeAll(ctx context.Context, q querier, userID string) ([]string, error) {
	rows, err := q.Query(ctx, `UPDATE devices SET revoked_at=now() WHERE user_id=$1 AND revoked_at IS NULL RETURNING id`, userID)
	if err != nil {
		return nil, err
	}
	devs, err := pgx.CollectRows(rows, pgx.RowTo[string])
	if err != nil {
		return nil, err
	}
	_, err = q.Exec(ctx, `DELETE FROM push_subscriptions p USING devices d WHERE d.id = p.device_id AND d.user_id=$1`, userID)
	return devs, err
}

const adminUserCols = `u.id, u.localpart, u.display_name, u.avatar, u.admin, u.disabled_at IS NOT NULL, u.created_at,
	(SELECT max(last_seen) FROM devices WHERE user_id = u.id AND NOT EXISTS (SELECT 1 FROM children WHERE children.user_id = u.id)),
	(SELECT count(*) FROM devices WHERE user_id = u.id AND revoked_at IS NULL), u.reach, u.kind, u.limits`

func scanAdminUser(r pgx.Row) (AdminUser, error) {
	var a AdminUser
	var kind string
	var limits []byte
	err := r.Scan(&a.ID, &a.Addr, &a.DisplayName, &a.Avatar, &a.Admin, &a.Disabled, &a.CreatedAt, &a.LastSeen, &a.Devices, &a.Reach, &kind, &limits)
	if kind != "person" {
		a.Kind = kind
	}
	if err == nil {
		err = json.Unmarshal(limits, &a.Limits)
	}
	return a, err
}

// AdminUsers lists this server's accounts: people and bots. Bridged people
// and bridges' own users are left out: an admin manages those in Admin ›
// Bridges (spec §6.8, §10.1). People on other servers aren't accounts.
func (s *Store) AdminUsers(ctx context.Context) ([]AdminUser, error) {
	rows, err := s.Pool.Query(ctx, `SELECT `+adminUserCols+` FROM users u
		WHERE u.domain IS NULL AND u.kind <> 'bridged' AND NOT EXISTS (SELECT 1 FROM bridges br WHERE br.user_id = u.id)
		ORDER BY u.localpart`)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, func(r pgx.CollectableRow) (AdminUser, error) { return scanAdminUser(r) })
}

func (s *Store) adminUser(ctx context.Context, q querier, userID string) (AdminUser, error) {
	return scanAdminUser(q.QueryRow(ctx, `SELECT `+adminUserCols+` FROM users u WHERE u.id=$1`, userID))
}

// AdminUserUpdate is PATCH /admin/users/{addr}.
type AdminUserUpdate struct {
	DisplayName  *string
	Admin        *bool
	Disabled     *bool
	PasswordHash *string
	Reach        *string // spec §6.10
	Limits       *Limits // spec §6.15: replaces what was set
}

// AdminUpdateUser applies an admin's change and returns the account and any
// devices whose sessions ended (so the caller closes their connections).
// Disabling, or setting a new password, ends every session of the account.
func (s *Store) AdminUpdateUser(ctx context.Context, addr string, u AdminUserUpdate) (AdminUser, []string, error) {
	defer s.shareChanged()
	lp, ok := s.localpartOf(addr)
	if !ok {
		return AdminUser{}, nil, herr.NotFoundf("no such user")
	}
	var out AdminUser
	var revoked []string
	err := s.inTx(ctx, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock(7262002)`); err != nil {
			return err
		}
		var id, kind string
		if err := tx.QueryRow(ctx, `SELECT id, kind FROM users WHERE localpart=$1`, lp).Scan(&id, &kind); errors.Is(err, pgx.ErrNoRows) {
			return herr.NotFoundf("no such user")
		} else if err != nil {
			return err
		}
		if u.Admin != nil && *u.Admin && s.isChild(id) {
			return herr.BadRequestf("a child's account can't be an admin")
		}
		if kind != "person" && (u.Admin != nil || u.Disabled != nil || u.PasswordHash != nil || u.Limits != nil) {
			return herr.BadRequestf("that is for people's accounts: bots and bridges have their own pages under Admin")
		}
		if (u.Admin != nil && !*u.Admin) || (u.Disabled != nil && *u.Disabled) {
			var others bool
			if err := tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM users WHERE admin AND disabled_at IS NULL AND kind = 'person' AND domain IS NULL AND id <> $1)`, id).Scan(&others); err != nil {
				return err
			}
			if !others {
				return herr.Forbiddenf("the server needs at least one admin")
			}
		}
		if _, err := tx.Exec(ctx, `UPDATE users SET
			display_name = COALESCE($2, display_name),
			admin = COALESCE($3, admin),
			disabled_at = CASE WHEN $4::bool IS NULL THEN disabled_at WHEN $4 THEN COALESCE(disabled_at, now()) ELSE NULL END,
			password_hash = COALESCE($5, password_hash)
			WHERE id=$1`, id, u.DisplayName, u.Admin, u.Disabled, u.PasswordHash); err != nil {
			return err
		}
		if (u.Disabled != nil && *u.Disabled) || u.PasswordHash != nil {
			var err error
			if revoked, err = revokeAll(ctx, tx, id); err != nil {
				return err
			}
		}
		var left []LeftConv
		var wake []string
		if u.Reach != nil {
			var err error
			if left, wake, err = s.SetReach(ctx, tx, id, *u.Reach); err != nil {
				return err
			}
		}
		if u.Limits != nil {
			if err := setLimits(ctx, tx, id, *u.Limits); err != nil {
				return err
			}
		}
		var err error
		out, err = s.adminUser(ctx, tx, id)
		out.Left, out.Wake = left, wake
		return err
	})
	if err == nil && u.Limits != nil {
		err = s.loadLimits(ctx, s.Pool)
		if fn := s.reachChanged.Load(); err == nil && fn != nil && u.Limits.Links == LimitOff {
			(*fn)(out.ID, ReachLocal) // their gateways forget them
		}
	}
	if err == nil && (u.Disabled != nil || u.Limits != nil) { // their bots and bridges stop or start with them
		if err = s.ReloadBots(ctx); err == nil {
			err = s.ReloadBridges(ctx)
		}
	}
	return out, revoked, err
}

// AgentDevice is the session of a bot or bridge.
type AgentDevice struct{ UserID, DeviceID string }

// AgentsOf lists the sessions of the bots and bridges a person owns.
func (s *Store) AgentsOf(ownerID string) []AgentDevice {
	var out []AgentDevice
	if r := s.bots.Load(); r != nil {
		for _, b := range r.byUser {
			if b.OwnerID == ownerID {
				out = append(out, AgentDevice{b.ID, b.DeviceID})
			}
		}
	}
	if r := s.bridges.Load(); r != nil {
		for _, b := range r.byUser {
			if b.OwnerID == ownerID {
				out = append(out, AgentDevice{b.UserID, b.DeviceID})
			}
		}
	}
	return out
}

// AdminCreateUser makes an account, whatever the registration setting.
func (s *Store) AdminCreateUser(ctx context.Context, lp, name, hash string, admin bool, reach string, limits *Limits) (AdminUser, error) {
	var out AdminUser
	if reach != "" && !ValidReach(reach) {
		return out, herr.BadRequestf(reachValues)
	}
	if d := s.Settings().NewAccounts; d != nil && !admin { // what new accounts start with
		if reach == "" {
			reach = d.Reach
		}
		if limits == nil {
			limits = &d.Limits
		}
	}
	err := s.inTx(ctx, func(tx pgx.Tx) error {
		u, err := newAccount(ctx, tx, lp, name, &hash, admin, false)
		if err != nil {
			return err
		}
		if reach != "" {
			if _, err := tx.Exec(ctx, `UPDATE users SET reach=$2 WHERE id=$1`, u.ID, reach); err != nil {
				return err
			}
		}
		if limits != nil {
			if err := setLimits(ctx, tx, u.ID, *limits); err != nil {
				return err
			}
		}
		out, err = s.adminUser(ctx, tx, u.ID)
		return err
	})
	if err == nil {
		err = s.loadLimits(ctx, s.Pool)
	}
	return out, err
}

// MakeAdmin creates an admin account, or promotes and re-enables an existing
// one (with a new password if hash is set). For `homewren -create-admin`.
func (s *Store) MakeAdmin(ctx context.Context, lp, hash string) (created bool, err error) {
	err = s.inTx(ctx, func(tx pgx.Tx) error {
		tag, err := tx.Exec(ctx, `UPDATE users SET admin=true, disabled_at=NULL,
			password_hash = CASE WHEN $2 = '' THEN password_hash ELSE $2 END WHERE localpart=$1`, lp, hash)
		if err != nil || tag.RowsAffected() > 0 {
			return err
		}
		if hash == "" {
			return herr.BadRequestf("a new account needs a password")
		}
		created = true
		_, err = newAccount(ctx, tx, lp, lp, &hash, true, false)
		return err
	})
	return created, err
}
