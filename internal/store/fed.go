// SPDX-License-Identifier: AGPL-3.0-or-later

package store

// Federation profile (spec §12): paired servers, remote users, the
// server-to-server event feed of conversations hosted here, and replicas of
// conversations hosted elsewhere.
//
// Remote users are rows in users with domain set and their qualified address
// in the localpart column (see migrations/0006_federation.sql), so every query
// that renders u.localpart shows them qualified.

import (
	"bytes"
	"cmp"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"mime"
	"net/url"
	"regexp"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/jackc/pgx/v5"

	"homewren/internal/herr"
	"homewren/internal/ids"
	"homewren/internal/media"
	"homewren/internal/thirdparty"
)

// Federation error codes (spec §9).
const (
	CodeFedUnpaired    = "federation.unpaired"    // 403: not a paired server, a bad signature, or a member on an unpaired server
	CodeFedUnavailable = "federation.unavailable" // 503: the hosting server can't be reached right now; retry
)

// ErrUnpaired is a federation.unpaired error.
func ErrUnpaired(msg string) *herr.Error {
	return &herr.Error{Code: CodeFedUnpaired, Message: msg, HTTP: 403}
}

// Trust tiers of a federated server (spec §12.1).
const (
	TrustPaired = "paired" // closed tier: paired by the admins, key pinned, SAS compared
	TrustOpen   = "open"   // open tier: authenticated by its domain only
)

// FedPeer is a server this one federates with.
type FedPeer struct {
	Domain     string     `json:"domain"`
	URL        string     `json:"url"`
	Key        []byte     `json:"-"`
	SAS        string     `json:"sas"`
	Trust      string     `json:"trust"`  // paired | open
	Status     string     `json:"status"` // paired | disabled
	KeyExpires *time.Time `json:"key_expires,omitempty"`
	Version    *string    `json:"version"`
	Features   []string   `json:"features"`
	Via        *string    `json:"via"`
	Cursor     int64      `json:"cursor"`
	CreatedAt  time.Time  `json:"created_at"`
	LastOK     *time.Time `json:"last_ok"`
	LastError  *string    `json:"last_error"`
}

const peerCols = `domain, url, key, sas, trust, key_expires, version, features, via, status, cursor, created_at, last_ok, last_error`

func scanPeer(r pgx.Row) (FedPeer, error) {
	var p FedPeer
	err := r.Scan(&p.Domain, &p.URL, &p.Key, &p.SAS, &p.Trust, &p.KeyExpires, &p.Version, &p.Features, &p.Via, &p.Status, &p.Cursor, &p.CreatedAt, &p.LastOK, &p.LastError)
	p.CreatedAt = p.CreatedAt.UTC()
	return p, err
}

// FedPeers lists paired servers.
func (s *Store) FedPeers(ctx context.Context) ([]FedPeer, error) {
	rows, err := s.Pool.Query(ctx, `SELECT `+peerCols+` FROM fed_peers ORDER BY domain`)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, func(r pgx.CollectableRow) (FedPeer, error) { return scanPeer(r) })
}

// FedPeer returns one paired server.
func (s *Store) FedPeer(ctx context.Context, domain string) (FedPeer, bool, error) {
	p, err := scanPeer(s.Pool.QueryRow(ctx, `SELECT `+peerCols+` FROM fed_peers WHERE domain=$1`, domain))
	if errors.Is(err, pgx.ErrNoRows) {
		return p, false, nil
	}
	return p, err == nil, err
}

// FedPeerKeyOK refuses a pairing that would replace a paired server's key:
// whoever holds an invite could otherwise take over its conversations. An
// admin who knows the server really has a new key removes it first.
func (s *Store) FedPeerKeyOK(ctx context.Context, domain string, key []byte) error {
	p, ok, err := s.FedPeer(ctx, domain)
	if err != nil {
		return err
	}
	if ok && p.Trust == TrustPaired && !bytes.Equal(p.Key, key) {
		return errOtherKey(domain)
	}
	return nil
}

func errOtherKey(domain string) error {
	return herr.Forbiddenf(domain + " is already paired with another key. If that server was really set up anew, remove it from the paired servers first, then pair again")
}

// SaveFedPeer records a pairing (trust paired) or an open peer's key (trust
// open, cached until KeyExpires). The feed cursor is kept across key changes:
// it counts the peer's events, not its keys. Pairing upgrades an open peer and
// its users to paired; nothing replaces a paired one's key.
func (s *Store) SaveFedPeer(ctx context.Context, p FedPeer) error {
	if p.Trust == "" {
		p.Trust = TrustPaired
	}
	// Pairing an open peer turns its conversations from yellow to green.
	err := s.retierDomain(ctx, p.Domain, func(tx pgx.Tx) error {
		tag, err := tx.Exec(ctx, `INSERT INTO fed_peers (domain, url, key, sas, trust, key_expires) VALUES ($1, $2, $3, $4, $5, $6)
			ON CONFLICT (domain) DO UPDATE SET url=EXCLUDED.url, key=EXCLUDED.key, sas=EXCLUDED.sas, trust=EXCLUDED.trust,
				key_expires=EXCLUDED.key_expires, status = CASE WHEN EXCLUDED.trust = 'paired' THEN 'paired' ELSE fed_peers.status END
			WHERE fed_peers.trust = 'open' OR (EXCLUDED.trust = 'paired' AND EXCLUDED.key = fed_peers.key)`,
			p.Domain, p.URL, p.Key, p.SAS, p.Trust, p.KeyExpires)
		if err != nil {
			return err
		}
		if tag.RowsAffected() == 0 {
			if p.Trust == TrustPaired {
				return errOtherKey(p.Domain)
			}
			return nil
		}
		_, err = tx.Exec(ctx, `UPDATE users SET trust=$2 WHERE domain=$1 AND network='hfcp' AND trust <> $2`, p.Domain, p.Trust)
		return err
	})
	if err == nil && p.Trust == TrustPaired {
		err = s.SettleChildren(ctx) // a child may be allowed a paired server's people
	}
	return err
}

// SetFedPeerStatus pauses (disabled) or resumes (paired) a peer.
func (s *Store) SetFedPeerStatus(ctx context.Context, domain, status string) error {
	if status != "paired" && status != "disabled" {
		return herr.BadRequestf(`status is "paired" or "disabled"`)
	}
	tag, err := s.Pool.Exec(ctx, `UPDATE fed_peers SET status=$2 WHERE domain=$1`, domain, status)
	s.shareChanged()
	if err == nil && tag.RowsAffected() == 0 {
		return herr.NotFoundf("no such peer")
	}
	if err == nil {
		err = s.SettleChildren(ctx) // a child may have been allowed that server's people
	}
	return err
}

// DeleteFedPeer forgets a peer. Replicas of its conversations stay, frozen.
func (s *Store) DeleteFedPeer(ctx context.Context, domain string) error {
	tag, err := s.Pool.Exec(ctx, `DELETE FROM fed_peers WHERE domain=$1`, domain)
	s.shareChanged()
	if err == nil && tag.RowsAffected() == 0 {
		return herr.NotFoundf("no such peer")
	}
	if err == nil {
		err = s.SettleChildren(ctx) // a child may have been allowed that server's people
	}
	return err
}

// sharedWith: someone at domain d.domain is in a conversation with one of our
// people who is in it, or was asked to be: a request counts, a declined or
// refused one doesn't.
const sharedWith = `EXISTS (SELECT 1 FROM users u JOIN members mb ON mb.user_id = u.id AND mb.left_seq IS NULL
	JOIN members ours ON ours.conv_id = mb.conv_id AND ours.left_seq IS NULL AND (ours.hold IS NULL OR ours.hold = 'request')
	JOIN users ou ON ou.id = ours.user_id AND ou.domain IS NULL
	WHERE u.domain = d.domain AND u.network = 'hfcp')`

// SharesConversation reports whether someone here and someone at domain are
// in a conversation together.
func (s *Store) SharesConversation(ctx context.Context, domain string) (bool, error) {
	var ok bool
	err := s.Pool.QueryRow(ctx, `SELECT `+sharedWith+` FROM (SELECT $1::text AS domain) d`, domain).Scan(&ok)
	return ok, err
}

// PruneOpenPeers forgets the open-tier servers verified longest ago when more
// than keep of them share no conversation with us (and never copied one
// here, whose place in their feed is still needed). One an admin disabled
// stays.
func (s *Store) PruneOpenPeers(ctx context.Context, except string, keep int) error {
	var n int
	if err := s.Pool.QueryRow(ctx, `SELECT count(*) FROM fed_peers WHERE trust='open'`).Scan(&n); err != nil || n <= keep {
		return err
	}
	_, err := s.Pool.Exec(ctx, `DELETE FROM fed_peers WHERE domain IN (SELECT d.domain FROM fed_peers d
		WHERE d.trust='open' AND d.status='paired' AND d.domain <> $1 AND NOT `+sharedWith+`
			AND NOT EXISTS (SELECT 1 FROM conversations c WHERE c.host = d.domain)
		ORDER BY d.key_expires DESC NULLS LAST OFFSET $2)`, except, max(keep-1, 0))
	return err
}

// SetFedPeerInfo records a peer's protocol version and the features it
// carries across servers (GET /fed/info, refreshed while pulling).
// Conversations with its people whose features change get conv.updated.
func (s *Store) SetFedPeerInfo(ctx context.Context, domain, version string, features []string) error {
	var same bool
	err := s.Pool.QueryRow(ctx, `SELECT version IS NOT DISTINCT FROM $2 AND features IS NOT DISTINCT FROM $3 FROM fed_peers WHERE domain=$1`,
		domain, version, features).Scan(&same)
	if err != nil || same {
		if errors.Is(err, pgx.ErrNoRows) {
			err = nil
		}
		return err
	}
	return s.retierDomain(ctx, domain, func(tx pgx.Tx) error {
		_, err := tx.Exec(ctx, `UPDATE fed_peers SET version=$2, features=$3 WHERE domain=$1`, domain, version, features)
		return err
	})
}

// retierDomain applies change to a peer (its trust or features) and writes
// conv.updated in every current conversation with someone at that domain
// whose tier, features or security changed as a result. Conversation rows are
// locked in id order before the change, event_seq last (§8 lock order).
func (s *Store) retierDomain(ctx context.Context, domain string, change func(tx pgx.Tx) error) error {
	var updated []string
	err := s.inTx(ctx, func(tx pgx.Tx) error {
		rows, err := tx.Query(ctx, `SELECT DISTINCT mb.conv_id FROM members mb JOIN users u ON u.id = mb.user_id
			WHERE u.domain = $1 AND mb.left_seq IS NULL ORDER BY mb.conv_id`, domain)
		if err != nil {
			return err
		}
		ids, err := pgx.CollectRows(rows, pgx.RowTo[string])
		if err != nil {
			return err
		}
		before := make([]string, len(ids))
		for i, id := range ids {
			if _, _, err := lockConv(ctx, tx, id); err != nil {
				return err
			}
			if before[i], err = s.tierOf(ctx, tx, id); err != nil {
				return err
			}
		}
		if err := change(tx); err != nil {
			return err
		}
		updated = updated[:0]
		for i, id := range ids {
			after, err := s.tierOf(ctx, tx, id)
			if err != nil {
				return err
			}
			if after == before[i] {
				continue
			}
			if err := s.tierEvent(ctx, tx, id, before[i]); err != nil {
				return err
			}
			updated = append(updated, id)
		}
		return nil
	})
	s.shareChanged()
	if err == nil && len(updated) > 0 {
		if fn := s.convsUpdated.Load(); fn != nil && *fn != nil {
			(*fn)(updated)
		}
	}
	return err
}

// SetFedPeerVia records a third-party proxy seen in front of a peer ("" for
// none). It changes the lock, so conversations there get conv.updated.
func (s *Store) SetFedPeerVia(ctx context.Context, domain, via string) error {
	var v *string
	if via != "" {
		v = &via
	}
	var changed bool
	err := s.Pool.QueryRow(ctx, `SELECT via IS DISTINCT FROM $2 FROM fed_peers WHERE domain=$1`, domain, v).Scan(&changed)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil
	}
	if err != nil || !changed {
		return err
	}
	return s.retierDomain(ctx, domain, func(tx pgx.Tx) error {
		_, err := tx.Exec(ctx, `UPDATE fed_peers SET via=$2 WHERE domain=$1`, domain, v)
		return err
	})
}

// FedPeerResult records the outcome of a pull.
func (s *Store) FedPeerResult(ctx context.Context, domain string, perr error) {
	if perr == nil {
		s.Pool.Exec(ctx, `UPDATE fed_peers SET last_ok=now(), last_error=NULL WHERE domain=$1`, domain)
		return
	}
	s.Pool.Exec(ctx, `UPDATE fed_peers SET last_error=$2 WHERE domain=$1`, domain, perr.Error())
}

// FedCursor is the last seq of the peer's feed applied here.
func (s *Store) FedCursor(ctx context.Context, domain string) (int64, error) {
	var c int64
	err := s.Pool.QueryRow(ctx, `SELECT cursor FROM fed_peers WHERE domain=$1`, domain).Scan(&c)
	return c, err
}

// SetFedCursor moves the cursor forward (never back).
func (s *Store) SetFedCursor(ctx context.Context, domain string, seq int64) error {
	_, err := s.Pool.Exec(ctx, `UPDATE fed_peers SET cursor=$2 WHERE domain=$1 AND cursor < $2`, domain, seq)
	return err
}

// CreateFedInvite stores a one-time invite (only the secret's hash).
func (s *Store) CreateFedInvite(ctx context.Context, adminID string, secretHash []byte, expires time.Time) error {
	_, err := s.Pool.Exec(ctx, `INSERT INTO fed_invites (secret_hash, created_by, expires_at) VALUES ($1, $2, $3)`, secretHash, adminID, expires)
	return err
}

// FedInviteOpen reports whether an invite is unused and unexpired.
func (s *Store) FedInviteOpen(ctx context.Context, secretHash []byte) (bool, error) {
	var ok bool
	err := s.Pool.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM fed_invites WHERE secret_hash=$1 AND used_at IS NULL AND expires_at > now())`, secretHash).Scan(&ok)
	return ok, err
}

// UseFedInvite spends an unexpired, unused invite. ok is false otherwise.
func (s *Store) UseFedInvite(ctx context.Context, secretHash []byte, domain string) (bool, error) {
	tag, err := s.Pool.Exec(ctx, `UPDATE fed_invites SET used_at=now(), used_by=$2
		WHERE secret_hash=$1 AND used_at IS NULL AND expires_at > now()`, secretHash, domain)
	return err == nil && tag.RowsAffected() == 1, err
}

// FedWrite returns the stored answer to a peer's earlier write with this id.
func (s *Store) FedWrite(ctx context.Context, peer, id string) (int, []byte, bool, error) {
	var status int
	var res []byte
	err := s.Pool.QueryRow(ctx, `SELECT status, result FROM fed_writes WHERE peer=$1 AND id=$2`, peer, id).Scan(&status, &res)
	if errors.Is(err, pgx.ErrNoRows) {
		return 0, nil, false, nil
	}
	return status, res, err == nil, err
}

// SaveFedWrite remembers the answer to a peer's write, and forgets answers
// older than a week.
func (s *Store) SaveFedWrite(ctx context.Context, peer, id string, status int, res []byte) error {
	if _, err := s.Pool.Exec(ctx, `INSERT INTO fed_writes (peer, id, status, result) VALUES ($1, $2, $3, $4) ON CONFLICT DO NOTHING`,
		peer, id, status, res); err != nil {
		return err
	}
	_, err := s.Pool.Exec(ctx, `DELETE FROM fed_writes WHERE created_at < now() - interval '7 days'`)
	return err
}

// --- remote users ---

var domainRE = regexp.MustCompile(`^[a-z0-9]([a-z0-9-]*[a-z0-9])?(\.[a-z0-9]([a-z0-9-]*[a-z0-9])?)*$`)

// ValidDomain reports whether d looks like a server domain.
func ValidDomain(d string) bool { return len(d) <= 253 && domainRE.MatchString(d) }

// RemoteAddr parses an address qualified with another server's domain and
// returns its key (lowercase; xmpp:… for an XMPP contact, spec §3.2), with
// its localpart and domain.
func (s *Store) RemoteAddr(addr string) (full, lp, domain string, ok bool) {
	r, ok := s.ParseRemote(addr)
	if !ok {
		return "", "", "", false
	}
	return r.Key, r.LP, r.Domain, true
}

// IsRemote reports whether a user row is a remote user.
func isRemoteUser(ctx context.Context, q querier, userID string) (string, bool, error) {
	var d *string
	if err := q.QueryRow(ctx, `SELECT domain FROM users WHERE id=$1`, userID).Scan(&d); err != nil {
		return "", false, err
	}
	if d == nil {
		return "", false, nil
	}
	return *d, true, nil
}

// RemoteUser finds a remote user by qualified address.
func (s *Store) RemoteUser(ctx context.Context, addr string) (User, bool, error) {
	var u User
	err := s.Pool.QueryRow(ctx, `SELECT id, localpart, display_name FROM users WHERE localpart=$1 AND domain IS NOT NULL`, addr).
		Scan(&u.ID, &u.Addr, &u.DisplayName)
	if errors.Is(err, pgx.ErrNoRows) {
		return u, false, nil
	}
	return u, err == nil, err
}

// EnsureRemoteUser creates (or renames) the local row of a remote user.
func (s *Store) EnsureRemoteUser(ctx context.Context, addr, name string) (User, error) {
	var u User
	_, own, _ := cutLast(strings.ToLower(strings.TrimSpace(addr)), "@") // the name is that server's own answer
	err := s.inTx(ctx, func(tx pgx.Tx) error {
		id, _, err := s.resolveFedUser(ctx, tx, own, addr, name, true)
		if err != nil {
			return err
		}
		u.ID = id
		return tx.QueryRow(ctx, `SELECT localpart, display_name FROM users WHERE id=$1`, id).Scan(&u.Addr, &u.DisplayName)
	})
	return u, err
}

// resolveFedUser maps a qualified address from a peer to a user row: one of
// this server's users when the domain is ours, otherwise a remote user,
// created when create is set. ok is false for an unknown user. from is the
// server that says so: a known person's name changes only on their own
// server's word.
func (s *Store) resolveFedUser(ctx context.Context, q querier, from, addr, name string, create bool) (string, bool, error) {
	a := strings.ToLower(strings.TrimSpace(addr))
	if rest, ok := strings.CutPrefix(a, "xmpp:"); ok {
		// Someone the host reaches over XMPP (spec §3.2): an XMPP contact here too.
		r, ok := s.ParseRemote(a)
		if !ok {
			return "", false, herr.BadRequestf("federated addresses are qualified: " + addr)
		}
		if id, err := remoteID(ctx, q, r.Key); err != nil || id != "" || !create {
			return id, id != "", err
		}
		u, err := upsertRemoteUser(ctx, q, RemoteUser{Addr: rest, DisplayName: name, Network: NetworkXMPP, Trust: TrustOpen})
		return u.ID, err == nil, err
	}
	lp, dom, qualified := cutLast(a, "@")
	// Another server's bridged people have bridged addresses (§3.2).
	if !qualified || !ids.ValidUserLocal(lp) || !ValidDomain(dom) {
		return "", false, herr.BadRequestf("federated addresses are qualified: " + addr)
	}
	var id string
	if dom == s.Domain {
		// Only this server's people: a bridged person, bot or bridge user
		// never takes part in a conversation hosted elsewhere (spec §6.11).
		err := q.QueryRow(ctx, `SELECT id FROM users WHERE localpart=$1 AND domain IS NULL AND kind='person'`, lp).Scan(&id)
		if errors.Is(err, pgx.ErrNoRows) {
			return "", false, nil
		}
		return id, err == nil, err
	}
	err := q.QueryRow(ctx, `SELECT id FROM users WHERE localpart=$1 AND domain IS NOT NULL`, a).Scan(&id)
	if err == nil {
		if name = clipName(name); create && name != "" && from == dom {
			if _, err := q.Exec(ctx, `UPDATE users SET display_name=$2 WHERE id=$1 AND display_name <> $2`, id, name); err != nil {
				return "", false, err
			}
		}
		return id, true, nil
	}
	if !errors.Is(err, pgx.ErrNoRows) || !create {
		return "", false, err
	}
	var trust string
	if err := q.QueryRow(ctx, `SELECT COALESCE((SELECT trust FROM fed_peers WHERE domain=$1), 'open')`, dom).Scan(&trust); err != nil {
		return "", false, err
	}
	u, err := upsertRemoteUser(ctx, q, RemoteUser{Addr: a, DisplayName: name, Network: NetworkHFCP, Trust: trust})
	return u.ID, err == nil, err
}

// Networks a remote user can be reached through.
const (
	NetworkHFCP = "hfcp" // HFCP server-to-server federation (this file)
	NetworkXMPP = "xmpp" // XMPP server-to-server federation
)

// RemoteUser describes a person on another server, for UpsertRemoteUser.
type RemoteUser struct {
	Addr        string // qualified address, localpart@domain (domain is not this server's)
	DisplayName string // "" keeps the stored name (or uses the localpart for a new user)
	Network     string // NetworkHFCP, NetworkXMPP, …
	Trust       string // TrustPaired or TrustOpen
}

// UpsertRemoteUser creates or updates the local row of a person on another
// server, reached through Network with Trust. The row can be a conversation
// member, a message sender and a reactor like any user, renders as its
// qualified address everywhere, and can never sign in. It is the one
// representation of remote people: HFCP federation and XMPP server-to-server
// federation both use it.
func (s *Store) UpsertRemoteUser(ctx context.Context, r RemoteUser) (User, error) {
	var u User
	err := s.inTx(ctx, func(tx pgx.Tx) error {
		var err error
		u, err = upsertRemoteUser(ctx, tx, r)
		return err
	})
	return u, err
}

// remoteID finds a remote user's id by key ("" if none).
func remoteID(ctx context.Context, q querier, key string) (string, error) {
	var id string
	err := q.QueryRow(ctx, `SELECT id FROM users WHERE localpart=$1 AND domain IS NOT NULL`, key).Scan(&id)
	if errors.Is(err, pgx.ErrNoRows) {
		return "", nil
	}
	return id, err
}

func clipName(name string) string {
	name = strings.TrimSpace(name)
	if r := []rune(name); len(r) > 100 {
		name = string(r[:100])
	}
	return name
}

func upsertRemoteUser(ctx context.Context, q querier, r RemoteUser) (User, error) {
	a := StripScheme(strings.ToLower(strings.TrimSpace(r.Addr)))
	lp, dom, qualified := cutLast(a, "@")
	if !qualified || !ids.ValidUserLocal(lp) || !ValidDomain(dom) {
		return User{}, herr.BadRequestf("a remote address is username@domain: " + r.Addr)
	}
	if r.Network == "" || (r.Trust != TrustPaired && r.Trust != TrustOpen) {
		return User{}, herr.BadRequestf("a remote user needs a network and a trust")
	}
	name := clipName(r.DisplayName)
	newName := name
	if newName == "" {
		newName = lp
	}
	u := User{ID: ids.New(ids.User)}
	// The key is network-qualified for anything but HFCP (spec §3.2), so the
	// same address can be both an HFCP and an XMPP contact.
	a = remoteKey(r.Network, a)
	err := q.QueryRow(ctx, `INSERT INTO users (id, localpart, display_name, password_hash, domain, network, trust, disabled_at)
		VALUES ($1, $2, $3, '!remote', $4, $5, $6, now())
		ON CONFLICT (localpart) DO UPDATE SET network=EXCLUDED.network, trust=EXCLUDED.trust,
			display_name = CASE WHEN $7 = '' THEN users.display_name ELSE EXCLUDED.display_name END
		WHERE users.domain IS NOT NULL
		RETURNING id, localpart, display_name`, u.ID, a, newName, dom, r.Network, r.Trust, name).Scan(&u.ID, &u.Addr, &u.DisplayName)
	return u, err
}

// FedDevice returns the device that a remote user's messages are stored
// under here. It can never sign in (no token, revoked).
func (s *Store) FedDevice(ctx context.Context, userID string) (string, error) {
	return fedDevice(ctx, s.Pool, userID)
}

func fedDevice(ctx context.Context, q querier, userID string) (string, error) {
	var id string
	err := q.QueryRow(ctx, `SELECT id FROM devices WHERE user_id=$1 AND name='federation' ORDER BY created_at LIMIT 1`, userID).Scan(&id)
	if err == nil || !errors.Is(err, pgx.ErrNoRows) {
		return id, err
	}
	tok := make([]byte, 32)
	if _, err := rand.Read(tok); err != nil {
		return "", err
	}
	id = ids.New(ids.Device)
	_, err = q.Exec(ctx, `INSERT INTO devices (id, user_id, name, token_hash, revoked_at) VALUES ($1, $2, 'federation', $3, now())`, id, userID, tok)
	return id, err
}

// LocalFedUser is one of this server's people, for GET /fed/users/{username}.
// Bridged people, bots and bridges' own users are no one to other servers
// (spec §6.11).
func (s *Store) LocalFedUser(ctx context.Context, lp string) (User, bool, error) {
	var u User
	err := s.Pool.QueryRow(ctx, `SELECT id, localpart, display_name FROM users WHERE localpart=$1 AND domain IS NULL AND disabled_at IS NULL AND kind='person'`, lp).
		Scan(&u.ID, &u.Addr, &u.DisplayName)
	if errors.Is(err, pgx.ErrNoRows) {
		return u, false, nil
	}
	return u, err == nil, err
}

// Which servers a conversation accepts members from (federation_peers).
const (
	FedPeersPaired = "paired" // only paired (closed-tier) HFCP servers: the default
	FedPeersAny    = "any"    // also open-tier HFCP servers and XMPP contacts
)

// CodePeerNotAllowed: the conversation's federation_peers doesn't admit this server.
const CodePeerNotAllowed = "federation.peer_not_allowed"

// checkRemoteMember: a remote user may join only a conversation whose
// federation is on; with federation_peers "paired" only from a paired HFCP
// server, with "any" also from open-tier HFCP servers and other networks. An
// HFCP server must be one this server federates with and hasn't disabled.
func (s *Store) checkRemoteMember(ctx context.Context, q querier, convID, userID, fed string) error {
	var dom, network, trust *string
	if err := q.QueryRow(ctx, `SELECT domain, network, trust FROM users WHERE id=$1`, userID).Scan(&dom, &network, &trust); err != nil {
		return err
	}
	if dom == nil {
		return nil
	}
	if fed != FedOn {
		return herr.Forbiddenf("only conversations open to federation (on) accept people from other servers")
	}
	var peers string
	if err := q.QueryRow(ctx, `SELECT federation_peers FROM conversations WHERE id=$1`, convID).Scan(&peers); err != nil {
		return err
	}
	if *network == NetworkHFCP {
		var status *string
		err := q.QueryRow(ctx, `SELECT status FROM fed_peers WHERE domain=$1`, *dom).Scan(&status)
		if err != nil && !errors.Is(err, pgx.ErrNoRows) {
			return err
		}
		if status == nil || *status != "paired" {
			return ErrUnpaired(*dom + " is not a server this one federates with")
		}
	}
	if peers == FedPeersPaired && (*network != NetworkHFCP || *trust != TrustPaired) {
		return &herr.Error{Code: CodePeerNotAllowed, HTTP: 403,
			Message: "this conversation accepts only people on paired servers; an owner can allow any server (federation_peers: any)"}
	}
	return nil
}

// newConvFederation decides the federation state of a new conversation from
// its other members: off for local people only; on for a direct
// conversation with someone on another server (hosted here); refused for a
// group, which is opened first and gets remote members added afterwards.
func (s *Store) newConvFederation(ctx context.Context, q querier, typ string, byLP map[string]string, others []string) (string, string, error) {
	for _, lp := range others {
		var network, trust *string
		if err := q.QueryRow(ctx, `SELECT network, trust FROM users WHERE id=$1`, byLP[lp]).Scan(&network, &trust); err != nil {
			return "", "", err
		}
		if network == nil {
			continue
		}
		if typ != "direct" {
			return "", "", herr.BadRequestf("create the group, open it to federation, then add people from other servers")
		}
		if s.Domain == "" {
			return "", "", herr.New(herr.FederationNoDomain, "this server has no domain; it can't talk to other servers")
		}
		peers := FedPeersPaired
		if *network != NetworkHFCP || *trust != TrustPaired {
			peers = FedPeersAny
		}
		if err := s.checkRemoteMember(ctx, &fixedPeers{q, peers}, "", byLP[lp], FedOn); err != nil {
			return "", "", err
		}
		return FedOn, peers, nil
	}
	return FedOff, FedPeersPaired, nil
}

// fixedPeers answers checkRemoteMember's federation_peers lookup for a
// conversation that doesn't exist yet.
type fixedPeers struct {
	querier
	peers string
}

func (f *fixedPeers) QueryRow(ctx context.Context, sql string, args ...any) pgx.Row {
	if strings.HasPrefix(sql, "SELECT federation_peers FROM conversations") {
		return fixedRow(f.peers)
	}
	return f.querier.QueryRow(ctx, sql, args...)
}

type fixedRow string

func (r fixedRow) Scan(dest ...any) error {
	*(dest[0].(*string)) = string(r)
	return nil
}

func idsOf(byLP map[string]string, lps []string) []string {
	out := make([]string, len(lps))
	for i, lp := range lps {
		out[i] = byLP[lp]
	}
	return out
}

// --- conversation tier, features and security (spec §2.1, §5.4, §6.2) ---

// Feature names (spec §2.1). Stable: clients show a feature only when a
// conversation lists it, so a new feature is just a new name.
const (
	FeatEdit          = "edit"           // editing your own messages
	FeatDelete        = "delete"         // deleting, purged everywhere (deleted means gone)
	FeatReactions     = "reactions"      // emoji reactions
	FeatReplies       = "replies"        // reply_to quotes
	FeatRead          = "read"           // read markers and unread counts
	FeatFiles         = "files"          // attachments
	FeatSharedHistory = "shared_history" // history "shared": new members read earlier messages
	FeatEphemeral     = "ephemeral"      // persist:false messages
	FeatSearch        = "search"         // server-side search (optional; this server only)
	FeatCalls         = "calls"          // voice and video calls (optional, Calls profile)
	FeatBots          = "bots"           // bots (optional, Bots profile)
	FeatPresence      = "presence"       // between servers only (GET /fed/info): takes POST /fed/presence (§12.10)
)

// BaseFeatures every HFCP server implements (Core and Media).
var BaseFeatures = []string{FeatEdit, FeatDelete, FeatReactions, FeatReplies, FeatRead, FeatFiles, FeatSharedHistory, FeatEphemeral}

// FedFeatures is what this implementation carries across HFCP servers (v0.1):
// no ephemeral messages or shared-history backfill yet (spec §12.9).
var FedFeatures = []string{FeatEdit, FeatDelete, FeatReactions, FeatReplies, FeatRead, FeatFiles, FeatCalls, FeatPins}

// fedUnknown is what a server is taken to carry until it says.
var fedUnknown = []string{FeatEdit, FeatDelete, FeatReactions, FeatReplies, FeatRead, FeatFiles}

// serverScoped features need no cooperation from other servers: search
// runs on this server's copy, so peers don't narrow it.
var serverScoped = map[string]bool{FeatSearch: true}

// networkFeatures maps what people reached through another network can do.
// XMPP: corrections (XEP-0308), reactions (0444), replies (0461), markers
// (0333) and uploads (0363); a retraction there is only a request, so no
// guaranteed delete, and no ephemeral, shared history or bots. Direct
// conversations carry calls too (see narrow's caller).
var networkFeatures = map[string][]string{
	NetworkXMPP: {FeatEdit, FeatReactions, FeatReplies, FeatRead, FeatFiles},
}

// SetXMPPCalls says whether contacts on other XMPP servers can be called.
func (s *Store) SetXMPPCalls(on bool) { s.xmppCalls.Store(on) }

// SetFeatures sets what this server implements (discovery features).
func (s *Store) SetFeatures(f []string) { s.features.Store(&f) }

// Features is what this server implements: the base set unless SetFeatures said otherwise.
func (s *Store) Features() []string {
	if f := s.features.Load(); f != nil {
		return *f
	}
	return append(append([]string{}, BaseFeatures...), FeatSearch)
}

// Security levels of a conversation's lock (spec §5.4), best to worst.
const (
	LevelLocal       = "local"       // everyone on this server
	LevelSecure      = "secure"      // federated only with paired HFCP servers
	LevelPlatform    = "platform"    // another network, or an unverified (open-tier) HFCP server
	LevelMiddleman   = "middleman"   // a warned third party (tunnel, cloud, proxy) on the path
	LevelCompromised = "compromised" // a refused third party or plaintext
)

var levelRank = map[string]int{LevelLocal: 0, LevelSecure: 1, LevelPlatform: 2, LevelMiddleman: 3, LevelCompromised: 4}

// Worse returns the worse of two levels.
func Worse(a, b string) string {
	if levelRank[b] > levelRank[a] {
		return b
	}
	return a
}

// Security is a conversation's lock, computed by the server.
type Security struct {
	Level   string  `json:"level"`
	Parties []Party `json:"parties"`
}

// Party is someone in a conversation's path besides this server.
type Party struct {
	Kind  string `json:"kind"` // server | network | bridge | bot | proxy
	Name  string `json:"name"`
	Host  string `json:"host,omitempty"`
	Level string `json:"level"`
	Why   string `json:"why"`
}

// remoteOf is how a member from another server is reached, with what this
// server knows about that server.
type remoteOf struct {
	domain, network, trust string
	url, via               *string  // the peer's URL and any proxy seen in front of it
	features               []string // what the peer carries; nil = not known (assume v0.1)
	peer                   bool     // this server federates with it directly
	peerTrust              string
}

// remoteCols and remoteJoin read remoteOf with a member query (alias u).
const remoteCols = `u.domain, u.network, u.trust, p.url, p.via, p.features, p.domain IS NOT NULL, coalesce(p.trust, '')`
const remoteJoin = `LEFT JOIN fed_peers p ON p.domain = u.domain`

type remoteScan struct {
	dom, network, trust, url, via *string
	features                      []string
	peer                          bool
	peerTrust                     string
}

func (r *remoteScan) dest() []any {
	return []any{&r.dom, &r.network, &r.trust, &r.url, &r.via, &r.features, &r.peer, &r.peerTrust}
}

func (r *remoteScan) remote() *remoteOf {
	if r.dom == nil || r.network == nil || r.trust == nil {
		return nil
	}
	return &remoteOf{domain: *r.dom, network: *r.network, trust: *r.trust, url: r.url, via: r.via, features: r.features, peer: r.peer, peerTrust: r.peerTrust}
}

// party describes a remote server for the lock sheet.
func party(r *remoteOf) Party {
	if r.network != NetworkHFCP {
		p := Party{Kind: "network", Name: r.domain, Level: LevelPlatform,
			Why: "Reached through " + strings.ToUpper(r.network) + " federation: another network, run by whoever runs " + r.domain + "."}
		// A server on the third-party list is at that entry's level (§5.4).
		if e, ok := thirdparty.Match(r.domain); ok {
			p.Level, p.Host = Worse(p.Level, e.Level), e.Host
			p.Why = "Reached through " + strings.ToUpper(r.network) + " federation at " + e.Host + " (" + e.Category + "). " + thirdparty.Categories()[e.Category].Why
		}
		return p
	}
	p := Party{Kind: "server", Name: r.domain}
	if r.url != nil {
		p.Host = hostOfURL(*r.url)
	}
	switch {
	case r.peer && r.peerTrust == TrustPaired:
		p.Level, p.Why = LevelSecure, "An HFCP server paired with this one; the admins compared codes and its key is pinned."
	case r.peer:
		p.Level, p.Why = LevelPlatform, "Unverified server: an HFCP server that proved it holds "+r.domain+", but no admin paired it. It can technically be anyone who controls that domain."
	default:
		p.Level, p.Why = LevelPlatform, "An HFCP server this one doesn't federate with directly; its messages reach you through the conversation's host."
	}
	if r.url != nil {
		if e, ok := thirdparty.Match(hostOfURL(*r.url)); ok {
			if e.Action == thirdparty.Refuse {
				p.Level, p.Why = LevelCompromised, r.domain+" is reached through "+e.Host+", a refused third party."
			} else if e.Decrypts() {
				// Allowed, but it terminates TLS: it can read every message (spec §5.4).
				p.Level, p.Why = LevelCompromised, r.domain+" is reached through "+e.Host+" ("+e.Category+"), which decrypts the traffic. "+thirdparty.Categories()[e.Category].Why
			} else if levelRank[p.Level] < levelRank[LevelMiddleman] {
				p.Level, p.Why = LevelMiddleman, r.domain+" is reached through "+e.Host+" ("+e.Category+"), which can see who connects and when. "+thirdparty.Categories()[e.Category].Why
			}
		}
	}
	if r.via != nil && *r.via != "" && levelRank[p.Level] < levelRank[LevelCompromised] {
		p.Level, p.Why = LevelCompromised, r.domain+" sits behind "+*r.via+", which terminates TLS in front of it and can read every message."
	}
	return p
}

func hostOfURL(raw string) string {
	u, err := url.Parse(raw)
	if err != nil {
		return ""
	}
	return strings.ToLower(u.Hostname())
}

// convTier fills in tier, features and security from the members. tier is
// "hfcp" while everyone is local or on an HFCP server federating natively and
// "external" once anyone is reached through another network. features is
// what every party supports: this server's features, narrowed by each HFCP
// server's (an older one lacks newer features) and each network's mapping.
// security.level is the worst party's level, "local" with none.
func (s *Store) convTier(c *Conversation) {
	if c.FederationPeers == "" {
		c.FederationPeers = FedPeersPaired
	}
	c.Tier = "hfcp"
	have := map[string]bool{}
	for _, f := range s.Features() {
		have[f] = true
	}
	narrow := func(allowed []string) {
		ok := map[string]bool{}
		for _, f := range allowed {
			ok[f] = true
		}
		for f := range have {
			if !ok[f] && !serverScoped[f] {
				delete(have, f)
			}
		}
	}
	c.Security = Security{Level: LevelLocal, Parties: []Party{}}
	seen := map[string]bool{}
	for _, m := range c.Members {
		r := m.remote
		if r == nil || seen[r.network+"|"+r.domain] {
			continue
		}
		seen[r.network+"|"+r.domain] = true
		if r.network == NetworkHFCP {
			switch {
			case r.features != nil:
				narrow(FedFeatures)
				narrow(r.features)
			case c.Host != nil && !r.peer:
				narrow(FedFeatures) // a third server's: the host knows, and refuses what it can't do
			default:
				narrow(fedUnknown)
			}
		} else {
			c.Tier = "external"
			feats := networkFeatures[r.network]
			if r.network == NetworkXMPP && c.Type == "direct" && s.xmppCalls.Load() { // Jingle calls (spec §14.14) are between two people
				feats = append(slices.Clone(feats), FeatCalls)
			}
			narrow(feats)
		}
		p := party(r)
		c.Security.Parties = append(c.Security.Parties, p)
		c.Security.Level = Worse(c.Security.Level, p.Level)
	}
	// Bridges (spec §10.7): the portal's bridge and every bridge with a
	// member here make the conversation external, narrow its features to
	// what the bridge carries, and add the bridge to the lock.
	c.Bridges = nil
	seenBridge := map[string]bool{}
	addBridge := func(id string) {
		if id == "" || seenBridge[id] {
			return
		}
		seenBridge[id] = true
		b := s.BridgeByID(id)
		if b == nil || b.deleted {
			return
		}
		var servers []string
		var encrypted *bool
		plain := false
		if c.portal == id {
			servers, encrypted = c.servers, c.encrypted
			plain = b.plainPortal(encrypted)
		}
		c.Tier = "external"
		// Calls cross only in a direct chat whose person has a line to call
		// from (§10.11), and that is all a calls-only chat has.
		feats := slices.DeleteFunc(slices.Clone(b.carries()), func(f string) bool { return f == FeatCalls })
		if c.sharedTo != "" {
			c.CallsOnly = true
			feats = []string{FeatDelete, FeatRead}
		}
		if person := cmp.Or(c.sharedTo, b.OwnerID); c.portal == id && c.Type == "direct" && len(s.linesOf(person, b.Net)) > 0 {
			feats = append(feats, FeatCalls)
		}
		narrow(feats)
		c.Bridges = append(c.Bridges, b.convBridge(servers, encrypted))
		for _, p := range b.parties(servers, plain) {
			c.Security.Parties = append(c.Security.Parties, p)
			c.Security.Level = Worse(c.Security.Level, p.Level)
		}
	}
	addBridge(c.portal)
	for _, m := range c.Members {
		// A portal's bridged people are its bridge's: their record is
		// shared by every bridge for the network (§10.3).
		if c.portal != "" && m.Kind == "bridged" {
			continue
		}
		addBridge(m.bridgeID)
	}
	if len(c.Security.Parties) > 0 && c.Security.Level == LevelLocal {
		c.Security.Level = LevelSecure
	}
	// Bots (spec §11.8), after that: a bot that reaches nothing is listed
	// but leaves the lock as it was.
	s.addBots(c)
	c.Features = []string{}
	for _, f := range s.Features() {
		if have[f] {
			c.Features = append(c.Features, f)
		}
	}
}

// convTierFromDB computes tier, features and security for a conversation
// being built, from its members' user ids.
func (s *Store) convTierFromDB(ctx context.Context, q querier, c *Conversation, userIDs []string) error {
	rows, err := q.Query(ctx, `SELECT `+remoteCols+` FROM users u `+remoteJoin+` WHERE u.id = ANY($1) AND u.domain IS NOT NULL`, userIDs)
	if err != nil {
		return err
	}
	defer rows.Close()
	ms := append([]Member(nil), c.Members...)
	for rows.Next() {
		var r remoteScan
		if err := rows.Scan(r.dest()...); err != nil {
			return err
		}
		ms = append(ms, Member{remote: r.remote()})
	}
	if err := rows.Err(); err != nil {
		return err
	}
	brows, err := q.Query(ctx, `SELECT DISTINCT bridge_id, kind FROM users WHERE id = ANY($1) AND bridge_id IS NOT NULL`, userIDs)
	if err != nil {
		return err
	}
	bms, err := pgx.CollectRows(brows, func(r pgx.CollectableRow) (Member, error) {
		var m Member
		err := r.Scan(&m.bridgeID, &m.Kind)
		return m, err
	})
	if err != nil {
		return err
	}
	ms = append(ms, bms...)
	tmp := *c
	tmp.Members = ms
	s.convTier(&tmp)
	c.Tier, c.Features, c.Security, c.FederationPeers, c.Bridges = tmp.Tier, tmp.Features, tmp.Security, tmp.FederationPeers, tmp.Bridges
	return nil
}

// tierOf is a conversation's current tier and features, for tierEvent.
func (s *Store) tierOf(ctx context.Context, q querier, convID string) (string, error) {
	c, err := s.convSnapshot(ctx, q, convID)
	if err != nil {
		return "", err
	}
	b, _ := json.Marshal([]any{c.Tier, c.Features, c.Security})
	return string(b), nil
}

// tierEvent writes conv.updated when a membership change changed the
// conversation's tier, features or servers.
func (s *Store) tierEvent(ctx context.Context, tx pgx.Tx, convID, before string) error {
	after, err := s.tierOf(ctx, tx, convID)
	if err != nil || after == before {
		return err
	}
	c, err := s.convSnapshot(ctx, tx, convID)
	if err != nil {
		return err
	}
	_, err = appendEvent(ctx, tx, &convID, nil, "conv.updated", c)
	return err
}

// removeRemoteMembers takes every remote member out of a conversation that
// is being locked (spec §6.3), each with member.removed.
func (s *Store) removeRemoteMembers(ctx context.Context, tx pgx.Tx, convID, by string) error {
	rows, err := tx.Query(ctx, `SELECT mb.user_id, u.localpart FROM members mb JOIN users u ON u.id = mb.user_id
		WHERE mb.conv_id=$1 AND mb.left_seq IS NULL AND u.domain IS NOT NULL ORDER BY u.localpart`, convID)
	if err != nil {
		return err
	}
	type rm struct{ id, addr string }
	var list []rm
	for rows.Next() {
		var r rm
		if err := rows.Scan(&r.id, &r.addr); err != nil {
			rows.Close()
			return err
		}
		list = append(list, r)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return err
	}
	for _, r := range list {
		seq, err := appendEvent(ctx, tx, &convID, nil, "member.removed", memberChange{Addr: r.addr, By: by})
		if err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `UPDATE members SET left_seq=$3 WHERE conv_id=$1 AND user_id=$2 AND left_seq IS NULL`, convID, r.id, seq); err != nil {
			return err
		}
	}
	return nil
}

// --- the host side: what peers may read ---

// fedEventTypes are the events a host serves to peers. Bridges and bots
// don't cross servers in v0.1.
var fedEventTypes = []string{"conv.created", "conv.updated", "member.added", "member.removed",
	"msg.new", "msg.edited", "msg.deleted", "reaction.added", "reaction.removed", "read.updated",
	"call.started", "call.updated", "call.ended"}

// visibleToPeer: some user of the peer's domain ($1) was a member when the event was written.
const visibleToPeer = `EXISTS (SELECT 1 FROM members mb JOIN users u ON u.id = mb.user_id
	WHERE mb.conv_id = e.conv_id AND u.domain = $1
	  AND e.seq >= mb.joined_seq AND (mb.left_seq IS NULL OR e.seq <= mb.left_seq))`

// readableByPeer is readableMsg for a peer ($1), whose people read what was
// sent while one of them was a member, in a shared history too (§12.9).
const readableByPeer = `(e.type NOT IN ('msg.edited', 'msg.deleted') OR EXISTS (SELECT 1 FROM messages m
	JOIN members mm ON mm.conv_id = m.conv_id JOIN users mu ON mu.id = mm.user_id
	WHERE m.id = e.data->>'id' AND mu.domain = $1 AND m.seq >= mm.joined_seq AND (mm.left_seq IS NULL OR m.seq <= mm.left_seq)))`

// FedEventsAfter is the feed a peer pulls (GET /fed/events): events after
// `after` in conversations hosted here, visible to the peer's users (§6.4),
// with messages filled in with their current state. next is the cursor to
// use next time: past every event considered, visible or not.
func (s *Store) FedEventsAfter(ctx context.Context, peer string, after int64, limit int) ([]Event, int64, error) {
	tx, err := s.Pool.BeginTx(ctx, pgx.TxOptions{IsoLevel: pgx.RepeatableRead, AccessMode: pgx.ReadOnly})
	if err != nil {
		return nil, after, err
	}
	defer tx.Rollback(ctx)
	// Every event up to the committed counter value has committed (§8), so
	// scanning up to it and moving the cursor there skips nothing.
	var top int64
	if err := tx.QueryRow(ctx, `SELECT v FROM event_seq`).Scan(&top); err != nil {
		return nil, after, err
	}
	rows, err := tx.Query(ctx, `SELECT e.seq, e.type, e.conv_id, e.created_at, e.data FROM events e
		JOIN conversations c ON c.id = e.conv_id
		WHERE e.seq > $2 AND e.seq <= $5 AND c.host IS NULL AND e.user_id IS NULL AND e.type = ANY($4) AND `+visibleToPeer+` AND `+readableByPeer+`
		ORDER BY e.seq LIMIT $3`, peer, after, limit, fedEventTypes, top)
	if err != nil {
		return nil, after, err
	}
	evs, err := pgx.CollectRows(rows, func(r pgx.CollectableRow) (Event, error) {
		var e Event
		err := r.Scan(&e.Seq, &e.Type, &e.Conv, &e.At, &e.Data)
		e.At = e.At.UTC()
		return e, err
	})
	if err != nil {
		return nil, after, err
	}
	next := top
	if len(evs) == limit {
		next = evs[len(evs)-1].Seq
	}
	if next < after {
		next = after
	}
	n, err := s.hydrate(ctx, tx, "", evs)
	if err != nil {
		return nil, after, err
	}
	if n < len(evs) {
		evs = evs[:n]
		next = evs[n-1].Seq
	}
	if err := s.hydrateCalls(ctx, tx, evs); err != nil {
		return nil, after, err
	}
	for i, e := range evs { // file URLs are for clients; peers fetch over the federation channel
		if strings.HasPrefix(e.Type, "msg.") {
			var m Message
			if json.Unmarshal(e.Data, &m) == nil && len(m.Files) > 0 {
				m.Transcript = nil // it is this server's own, for people here
				for j := range m.Files {
					m.Files[j].URL, m.Files[j].Thumb = "", ""
				}
				evs[i].Data, _ = json.Marshal(m)
			}
		}
	}
	if evs == nil {
		evs = []Event{}
	}
	return evs, next, tx.Commit(ctx)
}

// convSnapshot is a conversation as anyone sees it (no membership check):
// held members aren't in it.
func (s *Store) convSnapshot(ctx context.Context, q querier, convID string) (*Conversation, error) {
	return s.convSnapshotFor(ctx, q, convID, "")
}

// convSnapshotFor is convSnapshot that also lists viewerID if they are held
// (their own request).
func (s *Store) convSnapshotFor(ctx context.Context, q querier, convID, viewerID string) (*Conversation, error) {
	c := &Conversation{ID: convID}
	err := q.QueryRow(ctx, `SELECT type, title, host, federation, history, last_n, created_at, federation_peers, coalesce(bridge_id, ''), bridge_servers, bridge_encrypted, coalesce(shared_to, '') FROM conversations WHERE id=$1`, convID).
		Scan(&c.Type, &c.Title, &c.Host, &c.Federation, &c.History, &c.LastN, &c.CreatedAt, &c.FederationPeers, &c.portal, &c.servers, &c.encrypted, &c.sharedTo)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, herr.NotFoundf("no such conversation")
	}
	if err != nil {
		return nil, err
	}
	c.CreatedAt = c.CreatedAt.UTC()
	pins, err := pinsOf(ctx, q, []string{convID})
	if err != nil {
		return nil, err
	}
	c.Pins = pins[convID]
	ms, err := s.membersOf(ctx, q, viewerID, []string{convID})
	c.Members = ms[convID]
	if c.Members == nil {
		c.Members = []Member{}
	}
	for i := range c.Members {
		c.Members[i].AvatarURL = ""
	}
	s.convTier(c)
	return c, err
}

// FedConversation is GET /fed/conversations/{id}: a conversation hosted here
// that has a current member on the peer's server.
func (s *Store) FedConversation(ctx context.Context, peer, convID string) (*Conversation, error) {
	var ok bool
	if err := s.Pool.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM members mb JOIN users u ON u.id = mb.user_id
		JOIN conversations c ON c.id = mb.conv_id
		WHERE mb.conv_id=$2 AND c.host IS NULL AND u.domain=$1 AND mb.left_seq IS NULL)`, peer, convID).Scan(&ok); err != nil {
		return nil, err
	}
	if !ok {
		return nil, herr.NotFoundf("no such conversation")
	}
	return s.convSnapshot(ctx, s.Pool, convID)
}

// FedActor returns the remote user a peer acts as (as@peer) in a
// conversation hosted here; they must be a current member.
func (s *Store) FedActor(ctx context.Context, peer, as, convID string) (User, error) {
	var u User
	if !ids.ValidLocalpart(as) {
		return u, herr.BadRequestf("bad as")
	}
	addr := as + "@" + peer
	err := s.Pool.QueryRow(ctx, `SELECT u.id, u.localpart, u.display_name FROM users u
		JOIN members mb ON mb.user_id = u.id AND mb.conv_id=$2 AND mb.left_seq IS NULL
		JOIN conversations c ON c.id = mb.conv_id AND c.host IS NULL
		WHERE u.localpart=$1 AND u.domain=$3`, addr, convID, peer).Scan(&u.ID, &u.Addr, &u.DisplayName)
	if errors.Is(err, pgx.ErrNoRows) {
		return u, herr.NotFoundf("no such conversation")
	}
	return u, err
}

// MessageConv returns a message's conversation and that conversation's host
// (nil when hosted here).
func (s *Store) MessageConv(ctx context.Context, msgID string) (string, *string, bool, error) {
	var conv string
	var host *string
	err := s.Pool.QueryRow(ctx, `SELECT m.conv_id, c.host FROM messages m JOIN conversations c ON c.id = m.conv_id WHERE m.id=$1`, msgID).Scan(&conv, &host)
	if errors.Is(err, pgx.ErrNoRows) {
		return "", nil, false, nil
	}
	return conv, host, err == nil, err
}

// ConvHost returns a conversation's host (nil when hosted here).
func (s *Store) ConvHost(ctx context.Context, convID string) (*string, bool, error) {
	var host *string
	err := s.Pool.QueryRow(ctx, `SELECT host FROM conversations WHERE id=$1`, convID).Scan(&host)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, false, nil
	}
	return host, err == nil, err
}

// FedCanReadFile: a user of the peer uploaded the file here, or it is on a
// message in a conversation hosted here that the peer's users can see.
func (s *Store) FedCanReadFile(ctx context.Context, peer, fileID string) (bool, error) {
	var ok bool
	err := s.Pool.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM uploads up JOIN users u ON u.id = up.user_id WHERE up.file_id=$2 AND u.domain=$1)
		OR EXISTS (SELECT 1 FROM message_files mf JOIN messages m ON m.id = mf.message_id
			JOIN conversations vc ON vc.id = m.conv_id AND vc.host IS NULL
			JOIN members mb ON mb.conv_id = m.conv_id JOIN users u ON u.id = mb.user_id AND u.domain = $1
			WHERE mf.file_id=$2 AND NOT m.deleted AND m.recording IS NULL AND (vc.history = 'shared' OR m.seq >= mb.joined_seq)
			  AND (mb.left_seq IS NULL OR m.seq <= mb.left_seq))`, peer, fileID).Scan(&ok)
	return ok, err
}

// RecordFedFile stores the metadata of a file a peer gave us.
func (s *Store) RecordFedFile(ctx context.Context, peer string, f media.Info) error {
	return s.inTx(ctx, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, `INSERT INTO files (id, mime, size, width, height) VALUES ($1, $2, $3, $4, $5) ON CONFLICT DO NOTHING`,
			f.ID, f.Mime, f.Size, f.W, f.H); err != nil {
			return err
		}
		_, err := tx.Exec(ctx, `INSERT INTO fed_files (peer, file_id) VALUES ($1, $2) ON CONFLICT DO NOTHING`, peer, f.ID)
		return err
	})
}

// HasFedFile: the peer gave us this file already.
func (s *Store) HasFedFile(ctx context.Context, peer, fileID string) (bool, error) {
	var ok bool
	err := s.Pool.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM fed_files WHERE peer=$1 AND file_id=$2)`, peer, fileID).Scan(&ok)
	return ok, err
}

// FedFilesUsed is how many bytes of files a peer gave us are kept here.
func (s *Store) FedFilesUsed(ctx context.Context, peer string) (int64, error) {
	var n int64
	err := s.Pool.QueryRow(ctx, `SELECT COALESCE(sum(f.size), 0) FROM fed_files ff JOIN files f ON f.id = ff.file_id WHERE ff.peer=$1`, peer).Scan(&n)
	return n, err
}

// FedWantsFiles: one of our people is in the replica for real, not only as a
// request, so the files of its messages are fetched (spec §12.7).
func (s *Store) FedWantsFiles(ctx context.Context, convID string) (bool, error) {
	var ok bool
	err := s.Pool.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM members mb JOIN users u ON u.id = mb.user_id
		WHERE mb.conv_id=$1 AND mb.left_seq IS NULL AND mb.hold IS NULL AND u.domain IS NULL)`, convID).Scan(&ok)
	return ok, err
}

// MissingFiles is a replica's message with files that aren't here.
type MissingFiles struct {
	Msg   string
	Files []string
}

// FedFilesMissing lists the messages of a replica whose files weren't
// fetched, oldest first: they came while it was only a request.
func (s *Store) FedFilesMissing(ctx context.Context, convID string) ([]MissingFiles, error) {
	rows, err := s.Pool.Query(ctx, `SELECT m.id, array_agg(DISTINCT f->>'id') FROM messages m
		JOIN conversations c ON c.id = m.conv_id AND c.host IS NOT NULL
		CROSS JOIN LATERAL jsonb_array_elements(m.files) f
		WHERE m.conv_id=$1 AND NOT m.deleted AND NOT EXISTS (SELECT 1 FROM message_files mf WHERE mf.message_id = m.id AND mf.file_id = f->>'id')
		GROUP BY m.id, m.n ORDER BY m.n`, convID)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, pgx.RowToStructByPos[MissingFiles])
}

// AttachFedFiles gives a replica's message the files that came later than it
// did, and tells apps (msg.edited, with the message's current state).
func (s *Store) AttachFedFiles(ctx context.Context, peer, convID, msgID string) (*Applied, error) {
	res := &Applied{Conv: convID}
	err := s.inTx(ctx, func(tx pgx.Tx) error {
		if _, err := lockReplica(ctx, tx, convID, peer); err != nil {
			return err
		}
		tag, err := tx.Exec(ctx, `INSERT INTO message_files (message_id, file_id)
			SELECT DISTINCT m.id, ff.file_id FROM messages m CROSS JOIN LATERAL jsonb_array_elements(m.files) f
			JOIN fed_files ff ON ff.file_id = f->>'id' AND ff.peer = $3
			WHERE m.id=$1 AND m.conv_id=$2 AND NOT m.deleted ON CONFLICT DO NOTHING`, msgID, convID, peer)
		if err != nil || tag.RowsAffected() == 0 {
			return err
		}
		_, err = appendEvent(ctx, tx, &convID, nil, "msg.edited", msgRef{ID: msgID})
		res.Changed = err == nil
		return err
	})
	return res, err
}

// ReplaySend returns the message already sent with (device, txn) in this
// conversation, or nil; conflict.txn if the txn was used for something else.
func (s *Store) ReplaySend(ctx context.Context, me User, deviceID, convID string, in *SendInput) (*Message, error) {
	return s.replay(ctx, me.ID, deviceID, convID, in.Txn, txnHash(convID, in))
}

// --- the replica side: applying a host's feed ---

// Applied says what applying a federation event changed here.
type Applied struct {
	Conv    string
	Changed bool          // a local event was written
	Extra   []string      // users to wake besides current members (a removed member)
	NewMsg  *NewMsg       // a new message from someone, for push
	Calls   []*CallResult // what changed about calls hosted there (fed_calls.go)
	Leave   []string      // our members (qualified) who must leave: someone outside their reach joined (spec §6.10)
}

// NewMsg identifies a newly stored message.
type NewMsg struct {
	ID, Sender string
	N          int64
	NotFor     []string // a call's log entry: who took part or declined
}

// lockReplica locks a replica's row and checks it is hosted by peer.
func lockReplica(ctx context.Context, tx pgx.Tx, convID, peer string) (string, error) {
	var host *string
	var fed string
	err := tx.QueryRow(ctx, `SELECT host, federation FROM conversations WHERE id=$1 FOR NO KEY UPDATE`, convID).Scan(&host, &fed)
	if errors.Is(err, pgx.ErrNoRows) {
		return "", herr.NotFoundf("no such conversation")
	}
	if err != nil {
		return "", err
	}
	if host == nil || *host != peer {
		return "", herr.Forbiddenf("conversation " + convID + " is not hosted by " + peer)
	}
	return fed, nil
}

// CreateReplica makes the local copy of a conversation hosted by peer from
// its snapshot, with a local conv.created for this server's members. It is a
// no-op when the replica exists.
func (s *Store) CreateReplica(ctx context.Context, peer string, c *Conversation, trigger string) (*Applied, error) {
	if !ids.ValidConv(c.ID) || (c.Type != "direct" && c.Type != "group") {
		return nil, herr.BadRequestf("bad conversation snapshot")
	}
	if c.Federation != FedOn && c.Federation != FedLocked {
		return nil, herr.BadRequestf("a federated conversation is on or locked")
	}
	if c.History != HistoryJoined && c.History != HistoryShared {
		c.History = HistoryJoined
	}
	if c.FederationPeers != FedPeersAny {
		c.FederationPeers = FedPeersPaired
	}
	title, err := cleanTitle(c.Title)
	if err != nil {
		return nil, err
	}
	res := &Applied{Conv: c.ID}
	err = s.inTx(ctx, func(tx pgx.Tx) error {
		var host *string
		err := tx.QueryRow(ctx, `SELECT host FROM conversations WHERE id=$1`, c.ID).Scan(&host)
		if err == nil {
			if host == nil || *host != peer {
				return herr.Forbiddenf("conversation " + c.ID + " is not hosted by " + peer)
			}
			return nil // already replicated
		}
		if !errors.Is(err, pgx.ErrNoRows) {
			return err
		}
		type mem struct {
			id     string
			m      Member
			remote bool
		}
		var mems []mem
		local, onPeer := 0, 0
		for _, m := range c.Members {
			id, ok, err := s.resolveFedUser(ctx, tx, peer, m.Addr, m.DisplayName, true)
			if err != nil {
				return err
			}
			if !ok {
				continue // claims to be one of ours but isn't (or is no person): skip
			}
			if m.Role != "owner" {
				m.Role = "member"
			}
			var dom, network *string
			if err := tx.QueryRow(ctx, `SELECT domain, network, display_name FROM users WHERE id=$1`, id).Scan(&dom, &network, &m.DisplayName); err != nil {
				return err
			}
			remote := dom != nil
			switch {
			case !remote:
				local++
			case *dom == peer && network != nil && *network == NetworkHFCP:
				onPeer++
			}
			mems = append(mems, mem{id: id, m: m, remote: remote})
		}
		if local == 0 {
			return herr.NotFoundf("no member of this server is in the conversation")
		}
		// A host's conversation has its own people in it, and a direct one is
		// exactly one of ours with one of the host's (spec §12.4): no server
		// makes a replica of a conversation between other people, so none can
		// take over a chat between our people or speak for a third server.
		if onPeer == 0 {
			return herr.Forbiddenf(peer + " has nobody in conversation " + c.ID)
		}
		if c.Type == "direct" && (len(mems) != 2 || local != 1 || onPeer != 1) {
			return herr.Forbiddenf("a direct conversation hosted by " + peer + " pairs one person here with one person there")
		}
		var directKey *string
		if c.Type == "direct" && len(mems) == 2 {
			pair := []string{mems[0].id, mems[1].id}
			if pair[0] > pair[1] {
				pair[0], pair[1] = pair[1], pair[0]
			}
			k := pair[0] + "|" + pair[1]
			var taken bool
			if err := tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM conversations WHERE direct_key=$1)`, k).Scan(&taken); err != nil {
				return err
			}
			if !taken {
				directKey = &k
			}
		}
		if _, err := tx.Exec(ctx, `INSERT INTO conversations (id, type, title, host, federation, history, direct_key, last_n, created_at, federation_peers)
			VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10)`, c.ID, c.Type, title, peer, c.Federation, c.History, directKey, c.LastN, c.CreatedAt, c.FederationPeers); err != nil {
			return err
		}
		snap := *c
		snap.Title, snap.Host = title, &peer
		snap.Pins = nil // none of its messages are here yet
		snap.Members = make([]Member, 0, len(mems))
		uids := make([]string, 0, len(mems))
		for _, m := range mems {
			snap.Members = append(snap.Members, Member{Addr: strings.ToLower(m.m.Addr), DisplayName: m.m.DisplayName, Role: m.m.Role, ReadN: m.m.ReadN})
			uids = append(uids, m.id)
		}
		if err := s.convTierFromDB(ctx, tx, &snap, uids); err != nil {
			return err
		}
		seq, err := appendEvent(ctx, tx, &c.ID, nil, "conv.created", snap)
		if err != nil {
			return err
		}
		for _, m := range mems {
			if _, err := tx.Exec(ctx, `INSERT INTO members (conv_id, user_id, role, joined_seq, read_n) VALUES ($1, $2, $3, $4, $5)`,
				c.ID, m.id, m.m.Role, seq, m.m.ReadN); err != nil {
				return err
			}
		}
		// Our people's reach and contact rules (spec §6.10): whoever brought
		// them in is the event's by when it names a member from another
		// server, else the other member of a direct conversation, else the
		// group's owner on the host. A by that names one of ours is the
		// host's word only, so it counts for nothing here.
		by := ""
		if trigger != "" {
			if id, ok, err := s.resolveFedUser(ctx, tx, peer, trigger, "", false); err == nil && ok {
				for _, m := range mems {
					if m.id == id && m.remote {
						by = id
					}
				}
			}
		}
		for _, owner := range []bool{true, false} {
			for _, m := range mems {
				if by == "" && m.remote && (!owner || m.m.Role == "owner") {
					by = m.id
				}
			}
		}
		for _, m := range mems {
			if m.remote {
				continue
			}
			hold, err := s.holdFor(ctx, tx, c.ID, m.id, by)
			if err != nil {
				return err
			}
			// Reach against everyone already in it, not only whoever added
			// them: someone outside it makes them leave (spec §6.10).
			me, err := s.party(ctx, tx, m.id)
			if err != nil {
				return err
			}
			out, wait := false, false
			for _, o := range mems {
				if !o.remote {
					continue
				}
				op, err := s.party(ctx, tx, o.id)
				if err != nil {
					return err
				}
				if me.child != nil {
					// A child's guardians decide about everyone in it (spec §6.13).
					switch me.child.firstContact(me.judge(op, c.ID), c.ID) {
					case Request:
						wait = wait || me.judge(op, c.ID) == judgeAsk
						continue
					case Allow:
						continue
					}
				}
				if !me.admits(op, c.ID) {
					out = true
				}
			}
			if wait && !out {
				hold = HoldRequest
			}
			if out {
				hold = HoldRefused
				res.Leave = append(res.Leave, me.key)
			}
			if err := s.setHold(ctx, tx, c.ID, m.id, hold, by); err != nil {
				return err
			}
		}
		res.Changed = true
		return nil
	})
	return res, err
}

// fedMemberAdded is the data of member.added.
type fedMemberAdded struct {
	Addr        string `json:"addr"`
	By          string `json:"by"`
	DisplayName string `json:"display_name"`
	Role        string `json:"role"`
}

// ApplyFedEvent applies one event from peer's feed to the local replica, in
// one transaction that also moves the peer's cursor to the event's seq, and
// writes the matching local event (with this server's seq) when something
// changed. The replica must exist (CreateReplica).
func (s *Store) ApplyFedEvent(ctx context.Context, peer string, e Event) (*Applied, error) {
	if e.Conv == nil {
		return &Applied{}, s.SetFedCursor(ctx, peer, e.Seq)
	}
	convID := *e.Conv
	res := &Applied{Conv: convID}
	err := s.inTx(ctx, func(tx pgx.Tx) error {
		// Lock order: conversation row, the peer's row (cursor), event_seq last.
		if _, err := lockReplica(ctx, tx, convID, peer); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `UPDATE fed_peers SET cursor=$2 WHERE domain=$1 AND cursor < $2`, peer, e.Seq); err != nil {
			return err
		}
		switch e.Type {
		case "conv.created":
			return nil
		case "conv.updated":
			var c Conversation
			if err := json.Unmarshal(e.Data, &c); err != nil {
				return err
			}
			title, err := cleanTitle(c.Title)
			if err != nil {
				return err
			}
			if c.Federation != FedOn && c.Federation != FedLocked {
				return herr.BadRequestf("bad federation state")
			}
			if c.History != HistoryJoined && c.History != HistoryShared {
				return herr.BadRequestf("bad history")
			}
			if c.FederationPeers != FedPeersAny {
				c.FederationPeers = FedPeersPaired
			}
			tag, err := tx.Exec(ctx, `UPDATE conversations SET title=$2, federation=$3, history=$4, federation_peers=$5 WHERE id=$1
				AND (title IS DISTINCT FROM $2 OR federation <> $3 OR history <> $4 OR federation_peers <> $5)`, convID, title, c.Federation, c.History, c.FederationPeers)
			if err != nil {
				return err
			}
			pinned, err := applyFedPins(ctx, tx, convID, c.Pins)
			if err != nil || (tag.RowsAffected() == 0 && !pinned) {
				return err
			}
			snap, err := s.convSnapshot(ctx, tx, convID)
			if err != nil {
				return err
			}
			_, err = appendEvent(ctx, tx, &convID, nil, "conv.updated", snap)
			res.Changed = err == nil
			return err
		case "member.added":
			var d fedMemberAdded
			if err := json.Unmarshal(e.Data, &d); err != nil {
				return err
			}
			uid, ok, err := s.resolveFedUser(ctx, tx, peer, d.Addr, d.DisplayName, true)
			if err != nil || !ok {
				return err
			}
			if member, err := isCurrent(ctx, tx, convID, uid); err != nil || member {
				return err
			}
			if d.Role != "owner" {
				d.Role = "member"
			}
			if err := tx.QueryRow(ctx, `SELECT display_name FROM users WHERE id=$1`, uid).Scan(&d.DisplayName); err != nil {
				return err
			}
			d.By = clipAddr(d.By)
			before, err := s.tierOf(ctx, tx, convID)
			if err != nil {
				return err
			}
			seq, err := appendEvent(ctx, tx, &convID, nil, "member.added", d)
			if err != nil {
				return err
			}
			if _, err := tx.Exec(ctx, `INSERT INTO members (conv_id, user_id, role, joined_seq, read_n)
				SELECT $1, $2, $3, $4, last_n FROM conversations WHERE id=$1`, convID, uid, d.Role, seq); err != nil {
				return err
			}
			res.Changed = true
			if err := s.tierEvent(ctx, tx, convID, before); err != nil {
				return err
			}
			return s.replicaReach(ctx, tx, convID, uid, d.By, res)
		case "member.removed":
			var d memberChange
			if err := json.Unmarshal(e.Data, &d); err != nil {
				return err
			}
			uid, ok, err := s.resolveFedUser(ctx, tx, peer, d.Addr, "", false)
			if err != nil || !ok {
				return err
			}
			if member, err := isCurrent(ctx, tx, convID, uid); err != nil || !member {
				return err
			}
			d.By = clipAddr(d.By)
			before, err := s.tierOf(ctx, tx, convID)
			if err != nil {
				return err
			}
			seq, err := appendEvent(ctx, tx, &convID, nil, "member.removed", d)
			if err != nil {
				return err
			}
			if _, err := tx.Exec(ctx, `UPDATE members SET left_seq=$3 WHERE conv_id=$1 AND user_id=$2 AND left_seq IS NULL`, convID, uid, seq); err != nil {
				return err
			}
			res.Changed, res.Extra = true, []string{uid}
			return s.tierEvent(ctx, tx, convID, before)
		case "msg.new", "msg.edited", "msg.deleted":
			var m Message
			if err := json.Unmarshal(e.Data, &m); err != nil {
				return err
			}
			if m.Conv != convID || !ids.ValidMessage(m.ID) {
				return herr.BadRequestf("bad message")
			}
			return s.applyFedMessage(ctx, tx, convID, peer, &m, res, "", nil)
		case "reaction.added", "reaction.removed":
			var d reactionChange
			if err := json.Unmarshal(e.Data, &d); err != nil {
				return err
			}
			if !ValidReactionKey(d.Key) {
				return nil
			}
			var deleted bool
			err := tx.QueryRow(ctx, `SELECT deleted FROM messages WHERE id=$1 AND conv_id=$2`, d.Message, convID).Scan(&deleted)
			if errors.Is(err, pgx.ErrNoRows) || (err == nil && deleted) {
				return nil
			}
			if err != nil {
				return err
			}
			add := e.Type == "reaction.added"
			uid, ok, err := s.resolveFedUser(ctx, tx, peer, d.Addr, "", add)
			if err != nil || !ok {
				return err
			}
			q := `DELETE FROM reactions WHERE message_id=$1 AND key=$2 AND user_id=$3`
			if add {
				q = `INSERT INTO reactions (message_id, key, user_id) VALUES ($1, $2, $3) ON CONFLICT DO NOTHING`
			}
			tag, err := tx.Exec(ctx, q, d.Message, d.Key, uid)
			if err != nil || tag.RowsAffected() == 0 {
				return err
			}
			_, err = appendEvent(ctx, tx, &convID, nil, e.Type, d)
			res.Changed = err == nil
			return err
		case "read.updated":
			var d struct {
				Addr string `json:"addr"`
				N    int64  `json:"n"`
			}
			if err := json.Unmarshal(e.Data, &d); err != nil {
				return err
			}
			uid, ok, err := s.resolveFedUser(ctx, tx, peer, d.Addr, "", false)
			if err != nil || !ok {
				return err
			}
			tag, err := tx.Exec(ctx, `UPDATE members SET read_n=$3 WHERE conv_id=$1 AND user_id=$2 AND left_seq IS NULL AND read_n < $3`, convID, uid, d.N)
			if err != nil || tag.RowsAffected() == 0 {
				return err
			}
			_, err = appendEvent(ctx, tx, &convID, nil, "read.updated", d)
			res.Changed = err == nil
			return err
		}
		if strings.HasPrefix(e.Type, "call.") {
			var c Call
			if err := json.Unmarshal(e.Data, &c); err != nil {
				return herr.BadRequestf("bad call")
			}
			return s.applyFedCall(ctx, tx, convID, peer, &c, res)
		}
		return nil // other types don't cross servers
	})
	if err == nil && e.Type == "member.removed" {
		s.unpause(ctx, convID) // whom a child's guardians were asked about may be gone
	}
	return res, err
}

// clipAddr drops an address longer than any can be.
func clipAddr(a string) string {
	if len(a) > 512 || !utf8.ValidString(a) {
		return ""
	}
	return a
}

// hfcpType is a message a server wrote (hfcp.call, hfcp.recording).
var hfcpType = regexp.MustCompile(`^hfcp(\.[a-z0-9_-]+)+$`)

// checkFedMessage holds a message from another server to the limits a send
// here has (SendInput.Validate, spec §6.5). Its host checked the same, so
// only a broken or hostile one fails. origin belongs to a server's own
// bridges and never crosses servers.
func checkFedMessage(m *Message) error {
	m.Origin = nil
	if len(m.Type) > 255 || m.Type != "msg.text" && m.Type != "msg.file" && cardKinds[m.Type].start == nil && !hfcpType.MatchString(m.Type) && !extType.MatchString(m.Type) {
		return herr.BadRequestf("bad message type")
	}
	if m.Body != nil {
		if err := m.Body.Validate(); err != nil {
			return err
		}
	}
	if m.Fallback != nil && utf8.RuneCountInString(*m.Fallback) > maxText {
		return herr.BadRequestf("fallback is too long")
	}
	if len(m.Files) > maxFiles {
		return herr.BadRequestf("too many files")
	}
	for i := range m.Files {
		f := &m.Files[i]
		if !ids.ValidFile(f.ID) {
			return herr.BadRequestf("bad file id")
		}
		if utf8.RuneCountInString(f.Name) > 255 {
			return herr.BadRequestf("file name too long")
		}
		if _, _, err := mime.ParseMediaType(f.Mime); err != nil || len(f.Mime) > 255 {
			f.Mime = "application/octet-stream"
		}
		if f.Size < 0 || f.DurationMS != nil && *f.DurationMS < 0 || f.W != nil && *f.W < 0 || f.H != nil && *f.H < 0 {
			return herr.BadRequestf("bad file size")
		}
	}
	return nil
}

func bodyJSON(b *Body) []byte {
	if b == nil {
		return []byte("null")
	}
	out, _ := json.Marshal(b)
	return out
}

// applyFedMessage upserts a message from its host's current state. A message
// seen for the first time is stored with the host's n (as a tombstone if it
// is already deleted); a known one is edited or purged if it changed.
// Deleted means gone on replicas too: body, files, reactions all go.
//
// What one of our own people said is never the host's to word: a message of
// theirs is stored as they sent it (own), and changes only by an edit this
// server forwarded for them (ExpectFedEdit, ClaimFedEdit).
func (s *Store) applyFedMessage(ctx context.Context, tx pgx.Tx, convID, peer string, m *Message, res *Applied, echo string, own *SendInput) error {
	card, err := s.adoptCard(m)
	if err != nil {
		return err
	}
	var oldBody, oldCard []byte
	var oldFallback *string
	var oldDeleted, isCall, ours bool
	var typ string
	err = tx.QueryRow(ctx, `SELECT m.type, m.body, m.fallback, m.deleted, m.call_id IS NOT NULL, m.card, u.domain IS NULL
		FROM messages m JOIN users u ON u.id = m.sender_id WHERE m.id=$1 AND m.conv_id=$2`, m.ID, convID).
		Scan(&typ, &oldBody, &oldFallback, &oldDeleted, &isCall, &oldCard, &ours)
	if err == nil {
		switch {
		case oldDeleted:
			return nil
		case m.Deleted:
			for _, q := range []string{
				`UPDATE messages SET body=NULL, fallback=NULL, files='[]', call_id=NULL, voicemail=NULL, transcript=NULL, transcript_lang=NULL, card=NULL, deleted=true WHERE id=$1`,
				`DELETE FROM revisions WHERE message_id=$1`,
				`DELETE FROM reactions WHERE message_id=$1`,
				`DELETE FROM message_files WHERE message_id=$1`,
				`DELETE FROM pins WHERE message_id=$1`,
			} {
				if _, err := tx.Exec(ctx, q, m.ID); err != nil {
					return err
				}
			}
			_, err = appendEvent(ctx, tx, &convID, nil, "msg.deleted", msgRef{ID: m.ID})
			res.Changed = err == nil
			return err
		case isCall:
			return nil // a call's log entry says what this server knows of the call
		}
		var ob *Body
		if len(oldBody) > 0 && string(oldBody) != "null" {
			ob = &Body{}
			if err := json.Unmarshal(oldBody, ob); err != nil {
				return err
			}
		}
		if k, ok := cardKinds[typ]; ours && ok {
			// Everyone changes what is on a card; what our person asked, and
			// the text that stands for it, isn't the host's to word.
			if own != nil || oldCard == nil || m.Type == typ && card == nil {
				return nil
			}
			if m.Type != typ || !k.keeps(oldCard, card) {
				return herr.Forbiddenf(peer + " can't change what one of our people said in " + m.ID)
			}
			text, err := k.text(card)
			if err != nil {
				return err
			}
			m.Body, m.Fallback = ob, &text
		} else if ours {
			if own != nil || bytes.Equal(bodyJSON(ob), bodyJSON(m.Body)) {
				return nil
			}
			if !s.fedEditExpected(m.ID, m.Body) {
				return herr.Forbiddenf(peer + " can't change what one of our people said in " + m.ID)
			}
			m.Fallback = oldFallback
		}
		sameFallback := (oldFallback == nil && m.Fallback == nil) || (oldFallback != nil && m.Fallback != nil && *oldFallback == *m.Fallback)
		if bytes.Equal(bodyJSON(ob), bodyJSON(m.Body)) && sameFallback && sameCard(oldCard, card) {
			return nil
		}
		if err := checkFedMessage(m); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `UPDATE messages SET body=$2, fallback=$3, edited=$4, card=$5 WHERE id=$1`, m.ID, m.Body, m.Fallback, m.Edited, card); err != nil {
			return err
		}
		_, err = appendEvent(ctx, tx, &convID, nil, "msg.edited", msgRef{ID: m.ID})
		res.Changed = err == nil
		return err
	}
	if !errors.Is(err, pgx.ErrNoRows) {
		return err
	}
	// First sight.
	var taken bool
	if err := tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM messages WHERE id=$1)`, m.ID).Scan(&taken); err != nil || taken {
		return err // an id in another conversation: ignore
	}
	if m.N < 1 {
		return herr.BadRequestf("bad n")
	}
	if e, ok := s.fedEchoes.Load(m.ID); ok && own == nil {
		if e := e.(fedEcho); e.own != nil && e.addr == strings.ToLower(strings.TrimSpace(m.From.Addr)) {
			own, echo = e.own, e.user
		}
	}
	if own != nil && !m.Deleted {
		if err := s.asSent(ctx, tx, m, echo, own); err != nil {
			return err
		}
		if card, m.Fallback, err = ownCard(own, card); err != nil {
			return err
		}
	}
	// A call's log entry: we know the call, so its caller may be one of ours.
	var callID *string
	var notFor []string
	if m.Type == "hfcp.call" && m.Call != nil {
		var caller string
		var in []string
		err := tx.QueryRow(ctx, `SELECT caller_id, joined || declined FROM calls WHERE id=$1 AND conv_id=$2 AND state='ended'`, m.Call.ID, convID).Scan(&caller, &in)
		if err != nil && !errors.Is(err, pgx.ErrNoRows) {
			return err
		}
		if err == nil {
			// One entry per call, in our words: it may be in the name of one
			// of our people, who can't be made to say anything else.
			tag, err := tx.Exec(ctx, `UPDATE calls SET fed_logged=true WHERE id=$1 AND NOT fed_logged`, m.Call.ID)
			if err != nil {
				return err
			}
			if tag.RowsAffected() == 0 {
				return herr.Forbiddenf(peer + " logged " + m.Call.ID + " twice")
			}
			ours, err := s.loadCall(ctx, tx, m.Call.ID)
			if err != nil {
				return err
			}
			text := CallFallback(ours)
			callID, echo, notFor = &ours.ID, caller, in
			m.Body, m.Fallback, m.Files, m.Reactions = nil, &text, nil, nil
		}
	}
	if err := checkFedMessage(m); err != nil {
		return err
	}
	sender, err := s.fedSender(ctx, tx, convID, peer, m, echo)
	if err != nil {
		return err
	}
	var voicemail []byte
	if v := m.Voicemail; v != nil && len(m.Files) == 1 && strings.HasPrefix(m.Files[0].Mime, "audio/") && v.Seconds >= 0 && v.Seconds <= 3600 {
		var ok bool
		if err := tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM calls WHERE id=$1 AND conv_id=$2)`, v.Call, convID).Scan(&ok); err != nil {
			return err
		}
		if ok {
			voicemail, _ = json.Marshal(Voicemail{Call: v.Call, Seconds: v.Seconds})
		}
	}
	// A request holds at most MaxHeldMessages (spec §6.10): with none of our
	// people in it unheld, later messages aren't stored here.
	if keep, err := s.replicaKeeps(ctx, tx, convID); err != nil || !keep {
		return err
	}
	device, err := fedDevice(ctx, tx, sender)
	if err != nil {
		return err
	}
	files, stored := []FileRef{}, []FileRef{}
	if !m.Deleted {
		for _, f := range m.Files {
			// From this host, or our own person's: that a file with this id is
			// here for other reasons gives nobody in this conversation a right to it.
			// What it is, is what this server found when it stored it.
			ref := FileRef{ID: f.ID, Mime: f.Mime, Size: f.Size, Name: f.Name, W: f.W, H: f.H, DurationMS: f.DurationMS}
			err := tx.QueryRow(ctx, `SELECT mime, size, width, height FROM files WHERE id=$1
				AND ($3 OR EXISTS (SELECT 1 FROM fed_files WHERE peer=$2 AND file_id=$1))`, f.ID, peer, own != nil).Scan(&ref.Mime, &ref.Size, &ref.W, &ref.H)
			have := err == nil
			if err != nil && !errors.Is(err, pgx.ErrNoRows) {
				return err
			}
			files = append(files, ref)
			if have { // otherwise its host couldn't give it (fed.fetchFile): downloading it is not_found
				stored = append(stored, ref)
			}
		}
	}
	filesJSON, _ := json.Marshal(files)
	var replyTo *string
	if m.ReplyTo != nil {
		var ok bool
		if err := tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM messages WHERE id=$1 AND conv_id=$2)`, *m.ReplyTo, convID).Scan(&ok); err != nil {
			return err
		}
		if ok {
			replyTo = m.ReplyTo
		}
	}
	body, fallback := m.Body, m.Fallback
	if m.Deleted {
		body, fallback, callID, voicemail = nil, nil, nil, nil
	}
	if _, err := tx.Exec(ctx, `UPDATE conversations SET last_n = GREATEST(last_n, $2) WHERE id=$1`, convID, m.N); err != nil {
		return err
	}
	// Our own people's markers move in ClaimFedSend, which knows how it was sent.
	if _, err := tx.Exec(ctx, `UPDATE members SET read_n=$3 WHERE conv_id=$1 AND user_id=$2 AND left_seq IS NULL AND read_n < $3
		AND ($4 OR NOT EXISTS (SELECT 1 FROM users WHERE id=$2 AND domain IS NULL))`, convID, sender, m.N, callID != nil); err != nil {
		return err
	}
	seq, err := appendEvent(ctx, tx, &convID, nil, "msg.new", msgRef{ID: m.ID})
	if err != nil {
		return err
	}
	h := sha256.Sum256([]byte(m.ID))
	recv := m.TS.Recv
	if recv.IsZero() {
		recv = time.Now()
	}
	if _, err := tx.Exec(ctx, `INSERT INTO messages (id, conv_id, n, seq, sender_id, device_id, txn, txn_hash, type, body, fallback, files,
		reply_to, edited, deleted, sent_at, recv_at, call_id, voicemail, card)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13, $14, $15, $16, $17, $18, $19, $20)`,
		m.ID, convID, m.N, seq, sender, device, m.ID, h[:], m.Type, body, fallback, filesJSON,
		replyTo, m.Edited, m.Deleted, m.TS.Sent, recv, callID, voicemail, card); err != nil {
		return err
	}
	for _, f := range stored {
		if _, err := tx.Exec(ctx, `INSERT INTO message_files (message_id, file_id) VALUES ($1, $2) ON CONFLICT DO NOTHING`, m.ID, f.ID); err != nil {
			return err
		}
	}
	if !m.Deleted {
		for key, addrs := range m.Reactions {
			if !ValidReactionKey(key) {
				continue
			}
			for _, a := range addrs {
				uid, ok, err := s.resolveFedUser(ctx, tx, peer, a, "", true)
				if err != nil || !ok {
					continue
				}
				if _, err := tx.Exec(ctx, `INSERT INTO reactions (message_id, key, user_id) VALUES ($1, $2, $3) ON CONFLICT DO NOTHING`, m.ID, key, uid); err != nil {
					return err
				}
			}
		}
	}
	res.Changed = true
	if !m.Deleted {
		res.NewMsg = &NewMsg{ID: m.ID, Sender: sender, N: m.N, NotFor: notFor}
	}
	return nil
}

// fedEcho is something one of our people did at the host of a replica, which
// its feed will bring back in their name.
type fedEcho struct {
	at         time.Time
	user, addr string     // a message: who sent it, and their qualified address
	own        *SendInput // and what they sent
}

func (s *Store) expectEcho(key string, e fedEcho) {
	e.at = time.Now()
	s.fedEchoes.Store(key, e)
	s.fedEchoes.Range(func(k, v any) bool { // forget stale ones
		if time.Since(v.(fedEcho).at) > 10*time.Minute {
			s.fedEchoes.Delete(k)
		}
		return true
	})
}

// ExpectFedEcho notes a message one of our people sent to the host of a
// replica (the id the host gave it), so the host's feed may bring it back
// with our person as its sender (fedSender), saying what they sent.
func (s *Store) ExpectFedEcho(msgID string, me User, in *SendInput) {
	s.expectEcho(msgID, fedEcho{user: me.ID, addr: me.Addr + "@" + s.Domain, own: in})
}

// asSent puts what our person sent in place of the host's version of it. The
// host decides the id, n, times and reactions; the words and files are theirs.
func (s *Store) asSent(ctx context.Context, tx pgx.Tx, m *Message, userID string, in *SendInput) error {
	files, err := s.resolveFiles(ctx, tx, userID, "", in.Files)
	if err != nil {
		return err
	}
	m.Type, m.Body, m.Fallback, m.ReplyTo, m.Voicemail, m.Files = in.Type, in.Body, in.Fallback, in.ReplyTo, in.Voicemail, files
	m.Call, m.Origin, m.Edited, m.TS.Sent = nil, nil, false, in.Sent
	return nil
}

// fedEdit is an edit forwarded to a host whose answer hasn't come, or was
// lost: if it did take it, its feed says so.
type fedEdit struct {
	at   time.Time
	body string
}

// ExpectFedEdit notes an edit before it is forwarded.
func (s *Store) ExpectFedEdit(msgID string, body *Body) {
	s.fedEdits.Store(msgID, fedEdit{at: time.Now(), body: string(bodyJSON(body))})
	s.fedEdits.Range(func(k, v any) bool {
		if time.Since(v.(fedEdit).at) > 24*time.Hour {
			s.fedEdits.Delete(k)
		}
		return true
	})
}

// DropFedEdit forgets an edit the host refused.
func (s *Store) DropFedEdit(msgID string) { s.fedEdits.Delete(msgID) }

func (s *Store) fedEditExpected(msgID string, body *Body) bool {
	e, ok := s.fedEdits.Load(msgID)
	return ok && e.(fedEdit).body == string(bodyJSON(body))
}

// CheckFedEdit is Edit's checks for a message in a replica, before the edit
// is forwarded: the host is asked only for edits this server will keep.
func (s *Store) CheckFedEdit(ctx context.Context, me User, msgID string, body *Body) error {
	if body == nil {
		return herr.BadRequestf("body is required")
	}
	if err := body.Validate(); err != nil {
		return err
	}
	return s.inTx(ctx, func(tx pgx.Tx) error {
		_, sender, typ, deleted, _, err := lockMessage(ctx, tx, me.ID, msgID)
		if err != nil {
			return err
		}
		return editable(sender == me.ID, typ, deleted, body)
	})
}

// ClaimFedEdit runs after the host accepted an edit one of our people made:
// the replica takes their words from here, not from the host.
func (s *Store) ClaimFedEdit(ctx context.Context, peer, convID string, me User, msgID string, body *Body) (*Applied, error) {
	res := &Applied{Conv: convID}
	err := s.inTx(ctx, func(tx pgx.Tx) error {
		if _, err := lockReplica(ctx, tx, convID, peer); err != nil {
			return err
		}
		tag, err := tx.Exec(ctx, `UPDATE messages SET body=$3, edited=true WHERE id=$1 AND sender_id=$2 AND conv_id=$4 AND NOT deleted
			AND (NOT edited OR body IS DISTINCT FROM $3)`, msgID, me.ID, body, convID)
		if err != nil || tag.RowsAffected() == 0 {
			return err
		}
		_, err = appendEvent(ctx, tx, &convID, nil, "msg.edited", msgRef{ID: msgID})
		res.Changed = err == nil
		return err
	})
	if err == nil {
		s.DropFedEdit(msgID)
	}
	return res, err
}

// fedSender is the sender of a message a host's feed brings: someone on the
// host's server; one of our people only when they sent that very message
// (echo); or, in a group, someone on a third
// server who is a member here. Anything else is forged.
func (s *Store) fedSender(ctx context.Context, tx pgx.Tx, convID, peer string, m *Message, echo string) (string, error) {
	addr := strings.ToLower(strings.TrimSpace(m.From.Addr))
	forged := herr.Forbiddenf(peer + " can't speak for " + addr + " in " + convID)
	id, ok, err := s.resolveFedUser(ctx, tx, peer, addr, "", false)
	if err != nil {
		return "", err
	}
	if !ok {
		// First seen: only someone on the host's own server.
		if _, dom, _ := strings.Cut(addr, "@"); dom != peer || strings.Contains(addr, ":") {
			return "", forged
		}
		if id, ok, err = s.resolveFedUser(ctx, tx, peer, addr, "", true); err != nil || !ok {
			return "", err
		}
		return id, nil
	}
	var dom, network *string
	if err := tx.QueryRow(ctx, `SELECT domain, network FROM users WHERE id=$1`, id).Scan(&dom, &network); err != nil {
		return "", err
	}
	switch {
	case dom == nil:
		s.fedEchoes.Delete(m.ID)
		if id == echo {
			return id, nil
		}
		return "", forged
	case *dom == peer && network != nil && *network == NetworkHFCP:
		return id, nil
	}
	var member bool
	if err := tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM members mb JOIN conversations c ON c.id = mb.conv_id
		WHERE mb.conv_id=$1 AND mb.user_id=$2 AND mb.left_seq IS NULL AND c.type='group')`, convID, id).Scan(&member); err != nil {
		return "", err
	}
	if !member {
		return "", forged
	}
	return id, nil
}

// replicaKeeps reports whether a replica stores a new message: yes while
// one of our people is in it unheld, or a request holds fewer than
// MaxHeldMessages (spec §6.10); declined and refused ones store nothing.
func (s *Store) replicaKeeps(ctx context.Context, tx pgx.Tx, convID string) (bool, error) {
	var keep bool
	err := tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM members mb JOIN users u ON u.id = mb.user_id
		WHERE mb.conv_id=$1 AND mb.left_seq IS NULL AND u.domain IS NULL AND (mb.hold IS NULL OR (mb.hold = 'request'
		  AND (SELECT count(*) FROM messages m WHERE m.conv_id = mb.conv_id AND m.seq >= mb.joined_seq) < $2)))`,
		convID, MaxHeldMessages).Scan(&keep)
	return keep, err
}

// ClaimFedSend runs after the host accepted a message one of this server's
// users sent to a conversation hosted elsewhere: it makes sure the replica
// holds it as they sent it (if the feed hasn't delivered it yet) and
// files it under the sender's device and txn, so their retries replay it and
// their apps see their txn.
func (s *Store) ClaimFedSend(ctx context.Context, peer string, m *Message, me User, deviceID string, in *SendInput) (*Applied, error) {
	res := &Applied{Conv: m.Conv}
	err := s.inTx(ctx, func(tx pgx.Tx) error {
		if _, err := lockReplica(ctx, tx, m.Conv, peer); err != nil {
			return err
		}
		if m.From.Addr != me.Addr+"@"+s.Domain {
			return herr.Forbiddenf(peer + " answered with someone else's message")
		}
		if err := s.applyFedMessage(ctx, tx, m.Conv, peer, m, res, me.ID, in); err != nil {
			return err
		}
		_, err := tx.Exec(ctx, `UPDATE messages SET device_id=$2, txn=$3, txn_hash=$4 WHERE id=$1 AND sender_id=$5`,
			m.ID, deviceID, in.Txn, txnHash(m.Conv, in), me.ID)
		if err == nil && !in.Later {
			_, err = tx.Exec(ctx, `UPDATE members SET read_n=$3 WHERE conv_id=$1 AND user_id=$2 AND left_seq IS NULL AND read_n < $3`, m.Conv, me.ID, m.N)
		}
		return err
	})
	return res, err
}

// cutLast cuts s around the last sep.
func cutLast(s, sep string) (before, after string, found bool) {
	if i := strings.LastIndex(s, sep); i >= 0 {
		return s[:i], s[i+len(sep):], true
	}
	return s, "", false
}
