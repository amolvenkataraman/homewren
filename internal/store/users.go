// SPDX-License-Identifier: AGPL-3.0-or-later

package store

import (
	"context"
	"crypto/sha256"
	"errors"
	"log"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"homewren/internal/herr"
	"homewren/internal/ids"
)

// CreateUser registers a local account (the first one on a server is an admin).
func (s *Store) CreateUser(ctx context.Context, localpart, displayName, passwordHash string) (User, error) {
	var u User
	err := s.inTx(ctx, func(tx pgx.Tx) error {
		var err error
		if u, err = newAccount(ctx, tx, localpart, displayName, &passwordHash, false, s.FirstUserAdmin); err != nil {
			return err
		}
		d := s.Settings().NewAccounts // what new accounts start with, but not the server's first admin
		if d == nil {
			return nil
		}
		var admin bool
		if err := tx.QueryRow(ctx, `UPDATE users SET reach = CASE WHEN admin OR $2 = '' THEN reach ELSE $2 END WHERE id=$1 RETURNING admin`, u.ID, d.Reach).Scan(&admin); err != nil || admin {
			return err
		}
		return setLimits(ctx, tx, u.ID, d.Limits)
	})
	if err == nil {
		err = s.loadLimits(ctx, s.Pool)
	}
	return u, err
}

// Credentials returns a user, their password hash and whether the account is
// disabled, by localpart.
func (s *Store) Credentials(ctx context.Context, localpart string) (User, string, bool, error) {
	var u User
	var lp, kind string
	var hash *string
	var disabled bool
	err := s.Pool.QueryRow(ctx, `SELECT id, localpart, display_name, avatar, password_hash, disabled_at IS NOT NULL, kind FROM users
		WHERE localpart=$1 AND domain IS NULL`, localpart).
		Scan(&u.ID, &lp, &u.DisplayName, &u.Avatar, &hash, &disabled, &kind)
	if errors.Is(err, pgx.ErrNoRows) || (err == nil && (kind != "person" || hash == nil || *hash == "")) {
		// Missing, or an account nobody signs in to with a password (a
		// bot, a bridged user, a bridge): the same answer, and the caller
		// spends the same password check on it.
		return User{}, "", false, herr.New(herr.AuthInvalid, "wrong username or password")
	}
	u.Addr = lp
	if err != nil {
		return u, "", false, err
	}
	u.AvatarURL = s.AvatarURL(u.Avatar, u.ID)
	return u, *hash, disabled, nil
}

// stillValid locks an account against a password change or disabling while a
// session is made for it, and checks that neither happened since the password
// was checked against hash. Checking takes a tenth of a second or more, and a
// session made after the change would outlive it: nobody would revoke it.
func stillValid(ctx context.Context, tx pgx.Tx, userID, hash string) error {
	var same, disabled bool
	err := tx.QueryRow(ctx, `SELECT coalesce(password_hash = $2, false), disabled_at IS NOT NULL FROM users WHERE id=$1 FOR SHARE`, userID, hash).Scan(&same, &disabled)
	switch {
	case errors.Is(err, pgx.ErrNoRows) || (err == nil && !same):
		return herr.New(herr.AuthInvalid, "wrong username or password")
	case err != nil:
		return err
	case disabled:
		return herr.New(herr.AuthDisabled, "this account is disabled")
	}
	return nil
}

// CreateDevice records a login, if the password hash it was checked against
// is still the account's; the bearer token is stored only as its hash.
func (s *Store) CreateDevice(ctx context.Context, userID, hash, name string, tokenHash []byte, platform ...string) (string, error) {
	id := ids.New(ids.Device)
	var pf *string // what kind of device (spec §6.12): mobile, desktop or web
	if len(platform) > 0 && platform[0] != "" {
		pf = &platform[0]
	}
	err := s.inTx(ctx, func(tx pgx.Tx) error {
		if err := stillValid(ctx, tx, userID, hash); err != nil {
			return err
		}
		_, err := tx.Exec(ctx, `INSERT INTO devices (id, user_id, name, token_hash, last_seen, platform) VALUES ($1, $2, $3, $4, now(), $5)`,
			id, userID, name, tokenHash, pf)
		return err
	})
	return id, err
}

// --- where people sign in from ---

// Places kept per person: the newest ones used in the last 60 days.
const maxPlaces = 50

// placeHash is what is stored of an address. It is salted with the person's
// id so that nobody reads where people were by looking at the table; someone
// who tries out every IPv4 address still finds it.
func placeHash(userID, place string) []byte {
	h := sha256.Sum256([]byte("place\x00" + userID + "\x00" + place))
	return h[:]
}

// NotePlace writes down that a person is signed in at an address. A failure
// costs only that they are treated as a stranger there, so it is logged.
func (s *Store) NotePlace(ctx context.Context, userID, place string) {
	_, err := s.Pool.Exec(ctx, `INSERT INTO sign_in_places (user_id, place) VALUES ($1, $2)
		ON CONFLICT (user_id, place) DO UPDATE SET last_used = now()`, userID, placeHash(userID, place))
	if err == nil {
		_, err = s.Pool.Exec(ctx, `DELETE FROM sign_in_places WHERE user_id=$1 AND (last_used < now() - interval '60 days'
			OR place NOT IN (SELECT place FROM sign_in_places WHERE user_id=$1 ORDER BY last_used DESC LIMIT $2))`, userID, maxPlaces)
	}
	if err != nil {
		log.Printf("noting a sign-in place: %v", err)
	}
}

// KnownPlace reports whether a person was signed in at an address before.
func (s *Store) KnownPlace(ctx context.Context, lp, place string) (bool, error) {
	var uid string
	err := s.Pool.QueryRow(ctx, `SELECT id FROM users WHERE localpart=$1 AND kind='person' AND domain IS NULL`, lp).Scan(&uid)
	if err != nil && !errors.Is(err, pgx.ErrNoRows) {
		return false, err
	}
	var ok bool // asked for a missing account too: the same work
	err = s.Pool.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM sign_in_places WHERE user_id=$1 AND place=$2 AND last_used > now() - interval '60 days')`,
		uid, placeHash(uid, place)).Scan(&ok)
	return ok, err
}

// DeviceOnce finds the session of a person that a token's hash belongs to,
// ended or not ("" if none).
func (s *Store) DeviceOnce(ctx context.Context, lp string, tokenHash []byte) (string, error) {
	var dev string
	err := s.Pool.QueryRow(ctx, `SELECT d.id FROM devices d JOIN users u ON u.id = d.user_id
		WHERE d.token_hash=$1 AND u.localpart=$2 AND u.kind='person' AND u.domain IS NULL`, tokenHash, lp).Scan(&dev)
	if errors.Is(err, pgx.ErrNoRows) {
		return "", nil
	}
	return dev, err
}

// DeviceByToken resolves a bearer token hash to its device and user.
func (s *Store) DeviceByToken(ctx context.Context, tokenHash []byte) (string, User, error) {
	var dev, lp, kind string
	var u User
	var seen *time.Time
	err := s.Pool.QueryRow(ctx, `SELECT d.id, d.last_seen, u.id, u.localpart, u.display_name, u.avatar, u.kind
		FROM devices d JOIN users u ON u.id = d.user_id
		WHERE d.token_hash=$1 AND d.revoked_at IS NULL AND u.disabled_at IS NULL
		  AND NOT EXISTS (SELECT 1 FROM bots b JOIN users o ON o.id = b.owner_id WHERE b.user_id = u.id AND (o.disabled_at IS NOT NULL OR o.limits->>'links' IS NOT NULL))`, tokenHash).
		Scan(&dev, &seen, &u.ID, &lp, &u.DisplayName, &u.Avatar, &kind)
	if errors.Is(err, pgx.ErrNoRows) {
		return "", u, herr.New(herr.AuthRequired, "missing or bad token")
	}
	if err != nil {
		return "", u, err
	}
	u.Addr = lp
	if kind == "bot" {
		u.Kind = kind // a bot's token stays a bot's, even while the bot is being deleted
	}
	if seen == nil || time.Since(*seen) > time.Minute {
		s.Pool.Exec(ctx, `UPDATE devices SET last_seen=now() WHERE id=$1`, dev)
	}
	return dev, u, nil
}

// RevokeDevice ends a session.
func (s *Store) RevokeDevice(ctx context.Context, deviceID string) error {
	if _, err := s.Pool.Exec(ctx, `UPDATE devices SET revoked_at=now() WHERE id=$1 AND revoked_at IS NULL`, deviceID); err != nil {
		return err
	}
	_, err := s.Pool.Exec(ctx, `DELETE FROM push_subscriptions WHERE device_id=$1`, deviceID)
	return err
}

// SearchUsers lists local users whose username or display name starts with q.
func (s *Store) SearchUsers(ctx context.Context, viewerID, q string) ([]User, error) {
	q = strings.ToLower(strings.TrimSpace(q))
	q = strings.NewReplacer(`\`, `\\`, `%`, `\%`, `_`, `\_`).Replace(q)
	rows, err := s.Pool.Query(ctx, `SELECT id, localpart, display_name, avatar, kind, bridge_id FROM users
		WHERE disabled_at IS NULL AND kind <> 'bridged'
		  AND (kind <> 'bot' OR EXISTS (SELECT 1 FROM bots b WHERE b.user_id = users.id AND (b.public OR b.owner_id = $2)))
		  AND (localpart LIKE $1 || '%' OR lower(display_name) LIKE $1 || '%' OR lower(display_name) LIKE '% ' || $1 || '%')
		ORDER BY localpart LIMIT 50`, q, viewerID)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, func(r pgx.CollectableRow) (User, error) {
		var u User
		var lp, kind string
		var bridgeID *string
		err := r.Scan(&u.ID, &lp, &u.DisplayName, &u.Avatar, &kind, &bridgeID)
		u.Addr = lp
		s.userKind(&u, kind, bridgeID, nil)
		u.AvatarURL = s.AvatarURL(u.Avatar, viewerID)
		return u, err
	})
}

// userIDsByAddr resolves this server's users (bare or qualified addresses) to
// user IDs keyed by localpart, failing on any unknown or remote address.
func (s *Store) userIDsByAddr(ctx context.Context, q querier, addrs []string) (map[string]string, []string, error) {
	lps := make([]string, 0, len(addrs))
	for _, a := range addrs {
		lp, ok := s.localpartOf(a)
		if !ok {
			// A person on another server (Federation profile): their row
			// holds the qualified address (xmpp:… for XMPP contacts, spec
			// §3.2). The API layer creates it first.
			r, remote := s.ParseRemote(a)
			if !remote {
				if strings.Contains(a, "@") {
					// Nobody anywhere has this address (another server's
					// bridged people included, §6.11): it answers like a
					// missing person.
					return nil, nil, herr.NotFoundf("no such user: " + a)
				}
				return nil, nil, herr.BadRequestf("unknown or remote address: " + a)
			}
			lp = r.Key
			if r.Network == NetworkHFCP && !r.Explicit {
				// A plain address: HFCP first, else whom the XMPP fallback reached.
				if alt, err := plainOrXMPP(ctx, q, r.Key); err != nil {
					return nil, nil, err
				} else {
					lp = alt
				}
			}
		}
		lps = append(lps, lp)
	}
	rows, err := q.Query(ctx, `SELECT localpart, id FROM users WHERE localpart = ANY($1)`, lps)
	if err != nil {
		return nil, nil, err
	}
	out := map[string]string{}
	for rows.Next() {
		var lp, id string
		if err := rows.Scan(&lp, &id); err != nil {
			return nil, nil, err
		}
		out[lp] = id
	}
	if err := rows.Err(); err != nil {
		return nil, nil, err
	}
	for _, lp := range lps {
		if _, ok := out[lp]; !ok {
			if strings.Contains(lp, "@") {
				return nil, nil, herr.BadRequestf("unknown or remote address: " + lp)
			}
			return nil, nil, herr.NotFoundf("no such user: " + lp)
		}
	}
	return out, lps, nil
}

// AvatarURL signs a thumbnail URL of an avatar for the viewer ("" if none).
func (s *Store) AvatarURL(avatar *string, viewerID string) string {
	if avatar == nil || s.Signer == nil {
		return ""
	}
	return s.Signer.ThumbURL(*avatar, viewerID, time.Now())
}
