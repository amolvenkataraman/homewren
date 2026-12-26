// SPDX-License-Identifier: AGPL-3.0-or-later

package store

// XMPP components (XEP-0114) are bridges (spec §14.13). An admin registers a
// component like any bridge (POST /admin/bridges) with "transport":
// "xmpp-component" and a component domain; it then connects to the
// component port with the XEP-0114 handshake instead of using a bridge
// token. Its JIDs are the bridge's users, its chats are portals, and the
// usual consent, reach, lock and feature rules apply (internal/xmpp).
//
// The handshake proves the secret with SHA-1(stream id + secret), so the
// server must be able to reproduce the secret: a plain hash can't be
// checked. homewren therefore never stores the secret. It derives it from a key
// kept in a file on disk, outside the database (HOMEWREN_DATA_DIR), and a
// per-issue nonce; the database keeps the nonce and a SHA-256 of the
// secret. A database dump alone doesn't let anyone connect as a component.

import (
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha1"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/jackc/pgx/v5"

	"homewren/internal/herr"
	"homewren/internal/ids"
)

// Bridge transports (spec §10.1).
const (
	TransportHTTP      = "http"           // the bridge uses a token and the client API
	TransportComponent = "xmpp-component" // an XMPP component on the component port (§14.13)
)

// BridgeComponent describes a component bridge in its Bridge object.
type BridgeComponent struct {
	Domain    string `json:"domain"`
	Connected bool   `json:"connected"`
}

// liveComponents are the component bridges connected now (bridge id),
// maintained by the XMPP server.
var liveComponents sync.Map

// SetComponentConnected records whether a component is connected.
func SetComponentConnected(bridgeID string, on bool) {
	if on {
		liveComponents.Store(bridgeID, true)
	} else {
		liveComponents.Delete(bridgeID)
	}
}

// decorateBridges fills in each bridge's transport and component.
func (s *Store) decorateBridges(ctx context.Context, q querier, list []*Bridge) error {
	rows, err := q.Query(ctx, `SELECT bridge_id, domain FROM bridge_components`)
	if err != nil {
		return err
	}
	doms := map[string]string{}
	for rows.Next() {
		var id, d string
		if err := rows.Scan(&id, &d); err != nil {
			rows.Close()
			return err
		}
		doms[id] = d
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return err
	}
	for _, b := range list {
		b.Transport = TransportHTTP
		if d, ok := doms[b.ID]; ok {
			_, live := liveComponents.Load(b.ID)
			b.Transport = TransportComponent
			b.Component = &BridgeComponent{Domain: d, Connected: live}
		}
	}
	return nil
}

// --- the secret ---

var compKeyMu sync.Mutex

// componentKey reads the component key file, creating it (0600) on first use.
func componentKey(path string) ([]byte, error) {
	if path == "" {
		return nil, errors.New("no component key file configured")
	}
	compKeyMu.Lock()
	defer compKeyMu.Unlock()
	if b, err := os.ReadFile(path); err == nil {
		k, err := hex.DecodeString(strings.TrimSpace(string(b)))
		if err != nil || len(k) < 32 {
			return nil, fmt.Errorf("component key file %s is damaged", path)
		}
		return k, nil
	} else if !errors.Is(err, os.ErrNotExist) {
		return nil, err
	}
	k := make([]byte, 32)
	if _, err := rand.Read(k); err != nil {
		return nil, err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return nil, err
	}
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return nil, err
	}
	if _, err := f.WriteString(hex.EncodeToString(k) + "\n"); err != nil {
		f.Close()
		return nil, err
	}
	return k, f.Close()
}

// componentSecret derives a component's secret from the key and its nonce.
func componentSecret(key []byte, bridgeID string, nonce []byte) string {
	m := hmac.New(sha256.New, key)
	// The old spelling stays, here and in the prefix: gateways have this secret
	// in their own settings, and another label would derive another one.
	m.Write([]byte("hcp-component-v1\x00" + bridgeID + "\x00"))
	m.Write(nonce)
	return "hcp_component_" + base64.RawURLEncoding.EncodeToString(m.Sum(nil))
}

func secretHash(secret string) []byte {
	h := sha256.Sum256([]byte(secret))
	return h[:]
}

// newComponentSecret makes a nonce and the secret it gives.
func newComponentSecret(keyFile, bridgeID string) (nonce []byte, secret string, err error) {
	key, err := componentKey(keyFile)
	if err != nil {
		return nil, "", err
	}
	nonce = make([]byte, 16)
	if _, err := rand.Read(nonce); err != nil {
		return nil, "", err
	}
	return nonce, componentSecret(key, bridgeID, nonce), nil
}

// HandshakeDigest is what a component sends in <handshake/> (XEP-0114):
// lowercase hex SHA-1 of the stream id followed by the secret.
func HandshakeDigest(streamID, secret string) string {
	h := sha1.Sum([]byte(streamID + secret))
	return hex.EncodeToString(h[:])
}

// ValidComponentDomain: a component domain is a subdomain of the XMPP domain.
func ValidComponentDomain(domain, xmppDomain string) bool {
	return ValidDomain(domain) && xmppDomain != "" && strings.HasSuffix(domain, "."+xmppDomain) &&
		!strings.Contains(strings.TrimSuffix(domain, "."+xmppDomain), "*")
}

// RegisterComponentBridge registers a bridge that connects as an XMPP
// component on domain. It returns the secret, shown once. The bridge's
// device gets no token: a component never uses the HTTP API.
func (s *Store) RegisterComponentBridge(ctx context.Context, owner User, in BridgeInput, domain, keyFile string, approve bool) (*Bridge, string, error) {
	domain = strings.ToLower(strings.TrimSpace(domain))
	if !ValidDomain(domain) {
		return nil, "", herr.BadRequestf("domain is the component's domain, such as telegram.home.example")
	}
	var taken bool
	if err := s.Pool.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM bridge_components WHERE domain=$1)`, domain).Scan(&taken); err != nil {
		return nil, "", err
	}
	if taken {
		return nil, "", herr.New(herr.ConflictUsername, "another component has the domain "+domain)
	}
	// A token hash that no token has: the device exists (messages sent
	// through the component carry it in from.device) but can't sign in.
	unusable := make([]byte, 32)
	if _, err := rand.Read(unusable); err != nil {
		return nil, "", err
	}
	var secret string
	in.afterInsert = func(ctx context.Context, tx pgx.Tx, bridgeID string) error {
		nonce, sec, err := newComponentSecret(keyFile, bridgeID)
		if err != nil {
			return err
		}
		secret = sec
		_, err = tx.Exec(ctx, `INSERT INTO bridge_components (bridge_id, domain, nonce, secret_hash, cursor)
			VALUES ($1, $2, $3, $4, (SELECT v FROM event_seq))`, bridgeID, domain, nonce, secretHash(sec))
		return err
	}
	b, err := s.CreateBridge(ctx, owner, in, unusable, approve)
	if isUnique(err, "bridge_components_domain_key") {
		return nil, "", herr.New(herr.ConflictUsername, "another component has the domain "+domain)
	}
	if err != nil {
		return nil, "", err
	}
	return b, secret, nil
}

// RotateComponentSecret issues a new secret for a component bridge; the
// old one stops working at once (the caller drops the live connection).
func (s *Store) RotateComponentSecret(ctx context.Context, bridgeID, keyFile string) (*Bridge, string, error) {
	b, err := s.liveBridge(bridgeID)
	if err != nil {
		return nil, "", err
	}
	nonce, secret, err := newComponentSecret(keyFile, b.ID)
	if err != nil {
		return nil, "", err
	}
	tag, err := s.Pool.Exec(ctx, `UPDATE bridge_components SET nonce=$2, secret_hash=$3 WHERE bridge_id=$1`, b.ID, nonce, secretHash(secret))
	if err != nil {
		return nil, "", err
	}
	if tag.RowsAffected() == 0 {
		return nil, "", herr.BadRequestf("this bridge isn't an XMPP component")
	}
	return b, secret, nil
}

// IsComponent reports whether a bridge connects as an XMPP component.
func (s *Store) IsComponent(bridgeID string) bool {
	b := s.BridgeByID(bridgeID)
	return b != nil && b.Component != nil
}

// ComponentBridge returns the live (not deleted) bridge registered for a
// component domain, or nil.
func (s *Store) ComponentBridge(ctx context.Context, domain string) (*Bridge, error) {
	for _, b := range s.ActiveBridges() {
		if b.Component != nil && b.Component.Domain == domain {
			return b, nil
		}
	}
	// Registered by another process or just now: ask the database.
	var id string
	err := s.Pool.QueryRow(ctx, `SELECT c.bridge_id FROM bridge_components c JOIN bridges b ON b.id = c.bridge_id
		WHERE c.domain=$1 AND b.deleted_at IS NULL`, strings.ToLower(domain)).Scan(&id)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	if err := s.ReloadBridges(ctx); err != nil {
		return nil, err
	}
	if b := s.BridgeByID(id); b != nil && !b.Deleted {
		return b, nil
	}
	return nil, nil
}

// ComponentDomains lists the domains of the components that aren't deleted
// or paused (for service discovery).
func (s *Store) ComponentDomains() []ComponentRef {
	var out []ComponentRef
	for _, b := range s.ActiveBridges() {
		if b.Component != nil && !b.Disabled {
			out = append(out, ComponentRef{Domain: b.Component.Domain, Name: b.Name})
		}
	}
	return out
}

// ComponentRef names a component for service discovery.
type ComponentRef struct{ Domain, Name string }

// CheckComponentHandshake checks a component's handshake digest for the
// stream id it was given, in constant time. It returns the bridge.
func (s *Store) CheckComponentHandshake(ctx context.Context, domain, streamID, digest, keyFile string) (*Bridge, error) {
	b, err := s.ComponentBridge(ctx, domain)
	if err != nil || b == nil {
		return nil, err
	}
	var nonce, hash []byte
	if err := s.Pool.QueryRow(ctx, `SELECT nonce, secret_hash FROM bridge_components WHERE bridge_id=$1`, b.ID).Scan(&nonce, &hash); err != nil {
		return nil, err
	}
	key, err := componentKey(keyFile)
	if err != nil {
		return nil, err
	}
	secret := componentSecret(key, b.ID, nonce)
	if subtle.ConstantTimeCompare(secretHash(secret), hash) != 1 {
		return nil, errors.New("the component key file doesn't match this database: issue a new secret")
	}
	want := HandshakeDigest(streamID, secret)
	got := strings.ToLower(strings.TrimSpace(digest))
	if subtle.ConstantTimeCompare([]byte(want), []byte(got)) != 1 {
		return nil, nil
	}
	return b, nil
}

// ComponentCursor is the last event seq relayed to a component.
func (s *Store) ComponentCursor(ctx context.Context, bridgeID string) (int64, error) {
	var c int64
	err := s.Pool.QueryRow(ctx, `SELECT cursor FROM bridge_components WHERE bridge_id=$1`, bridgeID).Scan(&c)
	return c, err
}

// SetComponentCursor records the last event seq relayed to a component.
func (s *Store) SetComponentCursor(ctx context.Context, bridgeID string, seq int64) error {
	_, err := s.Pool.Exec(ctx, `UPDATE bridge_components SET cursor=$2 WHERE bridge_id=$1 AND cursor < $2`, bridgeID, seq)
	return err
}

// --- users and portals ---

// ComponentUsername maps a JID localpart on a component's domain to its
// bridged person's address, <net>/<localpart> ("+15550100" on a telegram
// gateway is telegram/+15550100), or, when the localpart doesn't fit an
// address (§10.3), a readable part and a hash. The exact localpart is the
// user's remote_id, so the mapping only needs to be unique, and alt asks
// for the hashed form.
func ComponentUsername(net, local string, alt bool) string {
	clean := ids.CanonBridged(net + "/" + local)
	if ids.ValidBridged(clean) && !alt {
		return clean
	}
	var b strings.Builder
	for _, r := range strings.ToLower(local) {
		if (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') || r == '.' || r == '-' || r == '_' || r == '+' {
			b.WriteRune(r)
		}
		if b.Len() >= 30 {
			break
		}
	}
	h := sha256.Sum256([]byte(local))
	return net + "/" + strings.Trim(b.String(), ".") + "-" + hex.EncodeToString(h[:5])
}

// IsOwner reports whether a person is a bridge's owner, the one person it
// works for (§10.1); it stands in for consent (§14.13).
func (s *Store) IsOwner(userID, bridgeID string) bool {
	b := s.BridgeByID(bridgeID)
	return b != nil && !b.deleted && b.OwnerID != "" && b.OwnerID == userID && !b.ownerOff
}

// Owners lists the people a bridge works for: its owner, when active.
func (s *Store) Owners(ctx context.Context, bridgeID string) ([]User, error) {
	b := s.BridgeByID(bridgeID)
	if b == nil || b.OwnerID == "" || b.ownerOff {
		return nil, nil
	}
	u, kind, err := s.LocalUserByID(ctx, b.OwnerID)
	if err != nil || kind != "person" {
		return nil, nil
	}
	return []User{u}, nil
}

// LocalUserByID returns an active user of this server by id, and its kind.
func (s *Store) LocalUserByID(ctx context.Context, id string) (User, string, error) {
	var u User
	var kind string
	err := s.Pool.QueryRow(ctx, `SELECT id, localpart, display_name, kind FROM users WHERE id=$1 AND disabled_at IS NULL AND domain IS NULL`, id).
		Scan(&u.ID, &u.Addr, &u.DisplayName, &kind)
	if errors.Is(err, pgx.ErrNoRows) {
		return u, "", herr.NotFoundf("no such user")
	}
	return u, kind, err
}

// PortalOf is what relaying a conversation's events needs: its bridge and
// remote_id ("" when it isn't a portal) and type.
func (s *Store) PortalOf(ctx context.Context, convID string) (bridgeID, remoteID, typ string, err error) {
	var b, r *string
	err = s.Pool.QueryRow(ctx, `SELECT bridge_id, remote_id, type FROM conversations WHERE id=$1`, convID).Scan(&b, &r, &typ)
	if errors.Is(err, pgx.ErrNoRows) {
		return "", "", "", nil
	}
	if b != nil {
		bridgeID = *b
	}
	if r != nil {
		remoteID = *r
	}
	return bridgeID, remoteID, typ, err
}

// ComponentPortal is a group portal of a component, to rejoin its room.
type ComponentPortal struct {
	Conv     string
	RemoteID string
	Last     *time.Time // the newest message's sent time
}

// ComponentGroupPortals lists a bridge's group portals.
func (s *Store) ComponentGroupPortals(ctx context.Context, b *Bridge) ([]ComponentPortal, error) {
	rows, err := s.Pool.Query(ctx, `SELECT c.id, c.remote_id, (SELECT max(m.sent_at) FROM messages m WHERE m.conv_id = c.id)
		FROM conversations c WHERE c.bridge_id=$1 AND c.type='group' ORDER BY c.id`, b.ID)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, func(r pgx.CollectableRow) (ComponentPortal, error) {
		var p ComponentPortal
		err := r.Scan(&p.Conv, &p.RemoteID, &p.Last)
		return p, err
	})
}

// MessageRemoteRef is how a bridge's network knows a message: its
// origin.remote_id, else the remote ID its delivery report gave, else the
// message id (which the bridge used when it relayed it).
func (s *Store) MessageRemoteRef(ctx context.Context, b *Bridge, msgID string) string {
	var ref *string
	err := s.Pool.QueryRow(ctx, `SELECT coalesce(m.origin->>'remote_id',
		(SELECT r.remote_id FROM message_remotes r WHERE r.message_id = m.id AND r.bridge_id = $2)) FROM messages m WHERE m.id=$1`,
		msgID, b.ID).Scan(&ref)
	if err != nil || ref == nil || *ref == "" {
		return msgID
	}
	return *ref
}

// LastBridgedMessage is the newest message at or before n in a
// conversation that one of the bridge's users sent (what a read marker
// up to n acknowledges on the bridge's network).
func (s *Store) LastBridgedMessage(ctx context.Context, b *Bridge, convID string, n int64) (string, error) {
	var id string
	err := s.Pool.QueryRow(ctx, `SELECT m.id FROM messages m JOIN users u ON u.id = m.sender_id
		WHERE m.conv_id=$1 AND m.n <= $2 AND NOT m.deleted AND split_part(u.localpart, '/', 1)=$3 AND u.kind='bridged' ORDER BY m.n DESC LIMIT 1`,
		convID, n, b.Net).Scan(&id)
	if errors.Is(err, pgx.ErrNoRows) {
		return "", nil
	}
	return id, err
}

// ComponentJID returns the JID a component's bridged user has on the
// component's domain: <remote_id>@<domain> ("", false for anyone else).
// A group participant without a JID of their own has a remote_id of the
// form room/nick and gets room@domain/nick.
func (s *Store) ComponentJID(ctx context.Context, localpart string) (string, bool) {
	var rid, dom string
	err := s.Pool.QueryRow(ctx, `SELECT p.remote_id, c.domain FROM users u JOIN bridge_people p ON p.user_id = u.id
		JOIN bridge_components c ON c.bridge_id = p.bridge_id
		WHERE u.localpart=$1 AND u.kind='bridged' AND p.remote_id IS NOT NULL
		ORDER BY p.bridge_id = u.bridge_id DESC, p.bridge_id LIMIT 1`, localpart).Scan(&rid, &dom)
	if err != nil {
		return "", false
	}
	if room, nick, ok := strings.Cut(rid, "/"); ok {
		return room + "@" + dom + "/" + nick, true
	}
	return rid + "@" + dom, true
}

// LocalPerson returns an active person (not a bot or bridged user) of this
// server by localpart.
func (s *Store) LocalPerson(ctx context.Context, lp string) (User, error) {
	var u User
	err := s.Pool.QueryRow(ctx, `SELECT id, localpart, display_name FROM users
		WHERE localpart=$1 AND domain IS NULL AND kind='person' AND disabled_at IS NULL`, lp).Scan(&u.ID, &u.Addr, &u.DisplayName)
	if errors.Is(err, pgx.ErrNoRows) {
		return u, herr.NotFoundf("no such person")
	}
	return u, err
}

// holdNetworkInvite applies the owner's rule for strangers on network to a
// portal a gateway invited them to without naming who (§14.13): allowed,
// an ordinary portal; requests, held in their Requests; refused, nothing is
// made (reach.denied).
func (s *Store) holdNetworkInvite(ctx context.Context, tx pgx.Tx, convID, ownerID, network string) error {
	if c, err := s.childPolicyOf(ctx, tx, ownerID); err != nil {
		return err
	} else if c != nil && c.NewPeople == NewGuardians { // the guardians answer it (children.go)
		return s.setHold(ctx, tx, convID, ownerID, HoldRequest, "")
	} else if c != nil && c.NewPeople == NewNobody {
		return ErrReach(displayOf(ctx, tx, ownerID) + " doesn't accept new chats")
	}
	d, err := s.decideRules(ctx, tx, ownerID, network, "", "", false, "", convID)
	if err != nil {
		return err
	}
	switch d {
	case Allow:
		return nil
	case Request:
		return s.setHold(ctx, tx, convID, ownerID, HoldRequest, "")
	}
	return ErrReach(displayOf(ctx, tx, ownerID) + " doesn't accept new chats from people on " + network + " who aren't on their list")
}
