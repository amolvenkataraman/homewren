// SPDX-License-Identifier: AGPL-3.0-or-later

package matrix

// The bridge's own state, in hcpd's Postgres, schema bridge_matrix (spec
// §10.10; migrations/0017_builtin_bridges.sql). Every row is keyed by the
// HCP bridge id, so each person's account, portals and message links are
// their own, and the worker reaches these tables only (never hcpd's).
//
// Small things (the account, portals, bridged users, the feed position) are
// kept in memory and written through, row by row. Large things (message
// links, reactions, handled events, expected echoes) stay in the database;
// marks and links noted while handling a batch wait in memory (and answer
// lookups) until the batch's position is saved with them in one
// transaction. A crash before that replays the batch, which is safe:
// every write is keyed by a Matrix event ID, an HCP message ID or a seq.
//
// Old links are pruned: a message older than linkKeep can no longer be
// usefully edited, replied to or reacted to from the other side, so its
// mapping goes (hcpd still finds a Matrix message by its remote_id).

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"sort"
	"sync"
	"time"
)

// linkKeep is how long message links, reactions and handled marks are
// kept; linkCap is the most links kept per bridge.
const (
	linkKeep = 90 * 24 * time.Hour
	linkCap  = 50000
	markKeep = 30 * 24 * time.Hour
)

// Account is the owner's Matrix account, run as an ordinary client device.
// The access token and pickle key are never stored here: hcpd keeps them
// sealed with bridges.key and hands them to the worker (spec §10.10).
type Account struct {
	UserID     string
	DeviceID   string
	Homeserver string // client API base URL
	NextBatch  string // the /sync position saved (see Gateway.SyncOnce)
	Problem    string // why it is paused, for example a revoked token
	Created    int64
	SyncedAt   int64 // Unix ms of the last /sync handled
}

// Portal is an HCP conversation that mirrors a Matrix room.
//
// The JSON names are the external gateway's state file's (importer.go).
type Portal struct {
	RoomID    string   `json:"room_id"`
	ConvID    string   `json:"conv_id"`
	Owner     string   `json:"owner"`
	Direct    bool     `json:"direct,omitempty"`
	Encrypted bool     `json:"encrypted,omitempty"`
	Title     string   `json:"title,omitempty"`
	Servers   []string `json:"servers,omitempty"`
	// ReportedEncrypted is the encryption last reported to hcpd with
	// Servers (nil: never reported).
	ReportedEncrypted *bool           `json:"reported_encrypted,omitempty"`
	Members           map[string]bool `json:"members,omitempty"` // HCP addresses
	Created           int64           `json:"created"`           // Unix ms; older Matrix messages aren't copied in
	// Request is "pending" while the owner hasn't accepted the invitation
	// in HCP (spec §10.4, invited_by) and "declined" once they refused it.
	Request string `json:"request,omitempty"`
}

// Link ties an HCP message to the Matrix event(s) that carry it.
type Link struct {
	EventID string   `json:"event_id"`
	RoomID  string   `json:"room_id"`
	ConvID  string   `json:"conv_id"`
	MsgID   string   `json:"msg_id"`
	N       int64    `json:"n,omitempty"`
	Sender  string   `json:"sender"`          // Matrix user ID
	Label   string   `json:"label,omitempty"` // the household member's name, for a message relayed labelled (§10.6)
	Extra   []string `json:"extra,omitempty"` // more events of the same message (further files)
	Edits   []string `json:"edits,omitempty"` // m.replace events
	FromHCP bool     `json:"from_hcp,omitempty"`
}

// Reaction ties an HCP reaction to its m.reaction event.
type Reaction struct {
	EventID string `json:"event_id"`
	RoomID  string `json:"room_id"`
	MsgID   string `json:"msg_id"`
	Key     string `json:"key"`
	Addr    string `json:"addr"`
	Sender  string `json:"sender"`
}

// Ghost is a remote Matrix user provisioned in HCP as a bridged user.
type Ghost struct {
	UserID      string
	Addr        string // matrix/<id> (§10.3)
	DisplayName string
}

// Mark kinds.
const (
	markEvent  = "event"  // a Matrix event handled
	markCmd    = "cmd"    // an owner's command answered
	markInvite = "invite" // an invitation the owner's rules refused (kept)
	markEcho   = "echo"   // a change made in hcpd, to skip when it comes back
)

// Store is one bridge's state.
type Store struct {
	db     *sql.DB
	bridge string

	mu       sync.Mutex
	acct     *Account
	cursor   int64
	started  bool
	device   string // the bridge's device on hcpd
	ownerDM  string // the bridge's direct conversation with its owner
	portals  map[string]*Portal
	convRoom map[string]string
	ghosts   map[string]*Ghost // by Matrix user ID
	ghostBy  map[string]string // address → Matrix user ID

	// noted in this batch, saved with its position
	pMarks map[string]bool  // kind|key
	pLinks map[string]*Link // by event ID
	pMsg   map[string]string
}

// OpenStore loads a bridge's state.
func OpenStore(ctx context.Context, db *sql.DB, bridgeID, owner string) (*Store, error) {
	s := &Store{db: db, bridge: bridgeID, portals: map[string]*Portal{}, convRoom: map[string]string{},
		ghosts: map[string]*Ghost{}, ghostBy: map[string]string{}}
	s.resetPending()
	err := db.QueryRowContext(ctx, `SELECT cursor, started, bridge_device, owner_dm FROM bridges WHERE bridge_id=$1`, bridgeID).
		Scan(&s.cursor, &s.started, &s.device, &s.ownerDM)
	if errors.Is(err, sql.ErrNoRows) {
		_, err = db.ExecContext(ctx, `INSERT INTO bridges (bridge_id) VALUES ($1) ON CONFLICT DO NOTHING`, bridgeID)
	}
	if err != nil {
		return nil, err
	}
	var a Account
	err = db.QueryRowContext(ctx, `SELECT user_id, device_id, homeserver, next_batch, coalesce(problem, ''), created, synced_at FROM accounts WHERE bridge_id=$1`, bridgeID).
		Scan(&a.UserID, &a.DeviceID, &a.Homeserver, &a.NextBatch, &a.Problem, &a.Created, &a.SyncedAt)
	switch {
	case err == nil:
		s.acct = &a
	case !errors.Is(err, sql.ErrNoRows):
		return nil, err
	}
	rows, err := db.QueryContext(ctx, `SELECT room_id, conv_id, direct, encrypted, title, servers, reported_encrypted, members, created, request
		FROM portals WHERE bridge_id=$1`, bridgeID)
	if err != nil {
		return nil, err
	}
	for rows.Next() {
		p := &Portal{}
		var servers, members []byte
		var rep sql.NullBool
		if err := rows.Scan(&p.RoomID, &p.ConvID, &p.Direct, &p.Encrypted, &p.Title, &servers, &rep, &members, &p.Created, &p.Request); err != nil {
			rows.Close()
			return nil, err
		}
		_ = json.Unmarshal(servers, &p.Servers)
		var ms []string
		_ = json.Unmarshal(members, &ms)
		p.Members = map[string]bool{}
		for _, m := range ms {
			p.Members[m] = true
		}
		if rep.Valid {
			b := rep.Bool
			p.ReportedEncrypted = &b
		}
		p.Owner = owner
		s.portals[p.RoomID] = p
		s.convRoom[p.ConvID] = p.RoomID
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, err
	}
	rows, err = db.QueryContext(ctx, `SELECT user_id, addr, display_name FROM ghosts WHERE bridge_id=$1`, bridgeID)
	if err != nil {
		return nil, err
	}
	for rows.Next() {
		g := &Ghost{}
		if err := rows.Scan(&g.UserID, &g.Addr, &g.DisplayName); err != nil {
			rows.Close()
			return nil, err
		}
		s.ghosts[g.UserID] = g
		s.ghostBy[g.Addr] = g.UserID
	}
	rows.Close()
	return s, rows.Err()
}

func (s *Store) resetPending() {
	s.pMarks, s.pLinks, s.pMsg = map[string]bool{}, map[string]*Link{}, map[string]string{}
}

// --- the account ---

// Account returns a copy of the stored account, or nil.
func (s *Store) Account() *Account {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.acct == nil {
		return nil
	}
	c := *s.acct
	return &c
}

// SaveAccount stores the account (replacing one stored before).
func (s *Store) SaveAccount(ctx context.Context, a *Account) error {
	if _, err := s.db.ExecContext(ctx, `INSERT INTO accounts (bridge_id, user_id, device_id, homeserver, next_batch, problem, created)
		VALUES ($1, $2, $3, $4, $5, NULLIF($6, ''), $7)
		ON CONFLICT (bridge_id) DO UPDATE SET user_id=$2, device_id=$3, homeserver=$4, next_batch=$5, problem=NULLIF($6, ''), created=$7`,
		s.bridge, a.UserID, a.DeviceID, a.Homeserver, a.NextBatch, a.Problem, a.Created); err != nil {
		return err
	}
	c := *a
	s.mu.Lock()
	s.acct = &c
	s.mu.Unlock()
	return nil
}

// DeleteAccount forgets the account (after logging out).
func (s *Store) DeleteAccount(ctx context.Context) error {
	if _, err := s.db.ExecContext(ctx, `DELETE FROM accounts WHERE bridge_id=$1`, s.bridge); err != nil {
		return err
	}
	s.mu.Lock()
	s.acct = nil
	s.mu.Unlock()
	return nil
}

// SetProblem notes why the account is paused, for the given device only.
func (s *Store) SetProblem(ctx context.Context, deviceID, problem string) error {
	s.mu.Lock()
	if s.acct == nil || s.acct.DeviceID != deviceID {
		s.mu.Unlock()
		return nil
	}
	s.acct.Problem = problem
	s.mu.Unlock()
	_, err := s.db.ExecContext(ctx, `UPDATE accounts SET problem=NULLIF($2, '') WHERE bridge_id=$1 AND device_id=$3`, s.bridge, problem, deviceID)
	return err
}

// --- positions ---

// Cursor is hcpd's feed position, and whether it was ever set.
func (s *Store) Cursor() (int64, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.cursor, s.started
}

// BridgeDevice is the bridge's own device on hcpd.
func (s *Store) BridgeDevice() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.device
}

// SetBridgeDevice stores the bridge's device.
func (s *Store) SetBridgeDevice(ctx context.Context, dev string) error {
	s.mu.Lock()
	same := s.device == dev
	s.device = dev
	s.mu.Unlock()
	if same {
		return nil
	}
	_, err := s.db.ExecContext(ctx, `UPDATE bridges SET bridge_device=$2 WHERE bridge_id=$1`, s.bridge, dev)
	return err
}

// OwnerDM is the bridge's direct conversation with its owner, if known.
func (s *Store) OwnerDM() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.ownerDM
}

// SetOwnerDM stores it.
func (s *Store) SetOwnerDM(ctx context.Context, conv string) error {
	s.mu.Lock()
	s.ownerDM = conv
	s.mu.Unlock()
	_, err := s.db.ExecContext(ctx, `UPDATE bridges SET owner_dm=$2 WHERE bridge_id=$1`, s.bridge, conv)
	return err
}

// SaveFeed saves hcpd's feed position, with everything noted so far.
func (s *Store) SaveFeed(ctx context.Context, cursor int64) error {
	return s.flush(ctx, func(tx *sql.Tx) error {
		_, err := tx.ExecContext(ctx, `UPDATE bridges SET cursor=$2, started=true WHERE bridge_id=$1`, s.bridge, cursor)
		if err == nil {
			s.mu.Lock()
			s.cursor, s.started = cursor, true
			s.mu.Unlock()
		}
		return err
	})
}

// SaveSync saves the account's /sync position, with everything noted so far.
func (s *Store) SaveSync(ctx context.Context, deviceID, next string) error {
	return s.flush(ctx, func(tx *sql.Tx) error {
		now := time.Now().UnixMilli()
		_, err := tx.ExecContext(ctx, `UPDATE accounts SET next_batch=$2, synced_at=$4 WHERE bridge_id=$1 AND device_id=$3`, s.bridge, next, deviceID, now)
		if err == nil {
			s.mu.Lock()
			if s.acct != nil && s.acct.DeviceID == deviceID {
				s.acct.NextBatch, s.acct.SyncedAt = next, now
			}
			s.mu.Unlock()
		}
		return err
	})
}

// flush writes the noted marks and links, and then position, in one transaction.
func (s *Store) flush(ctx context.Context, position func(tx *sql.Tx) error) error {
	s.mu.Lock()
	marks, links := s.pMarks, s.pLinks
	s.resetPending()
	s.mu.Unlock()
	restore := func() {
		s.mu.Lock()
		for k := range marks {
			s.pMarks[k] = true
		}
		for ev, l := range links {
			if _, ok := s.pLinks[ev]; !ok {
				s.pLinks[ev], s.pMsg[l.MsgID] = l, ev
			}
		}
		s.mu.Unlock()
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		restore()
		return err
	}
	err = func() error {
		keys := make([]string, 0, len(marks))
		for k := range marks {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		for _, k := range keys {
			kind, key := splitMark(k)
			if _, err := tx.ExecContext(ctx, `INSERT INTO marks (bridge_id, kind, key) VALUES ($1, $2, $3) ON CONFLICT DO NOTHING`, s.bridge, kind, key); err != nil {
				return err
			}
		}
		for _, l := range links {
			if err := putLink(ctx, tx, s.bridge, l); err != nil {
				return err
			}
		}
		return position(tx)
	}()
	if err == nil {
		err = tx.Commit()
	} else {
		tx.Rollback()
	}
	if err != nil {
		restore()
	}
	return err
}

func markKey(kind, key string) string { return kind + "|" + key }

func splitMark(k string) (string, string) {
	for i := 0; i < len(k); i++ {
		if k[i] == '|' {
			return k[:i], k[i+1:]
		}
	}
	return k, ""
}

// --- portals ---

// Portal finds a portal by Matrix room ID. The result is the store's own
// value: change it only through SavePortal (callers hold the gateway's lock).
func (s *Store) Portal(room string) *Portal {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.portals[room]
}

// PortalByConv finds the portal of a conversation.
func (s *Store) PortalByConv(conv string) *Portal {
	s.mu.Lock()
	defer s.mu.Unlock()
	if room, ok := s.convRoom[conv]; ok {
		return s.portals[room]
	}
	return nil
}

// Portals lists every portal.
func (s *Store) Portals() []*Portal {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]*Portal, 0, len(s.portals))
	for _, p := range s.portals {
		out = append(out, p)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].RoomID < out[j].RoomID })
	return out
}

// SavePortal stores a portal (new or changed).
func (s *Store) SavePortal(ctx context.Context, p *Portal) error {
	if p.Members == nil {
		p.Members = map[string]bool{}
	}
	members := make([]string, 0, len(p.Members))
	for m := range p.Members {
		members = append(members, m)
	}
	sort.Strings(members)
	mj, _ := json.Marshal(members)
	servers := p.Servers
	if servers == nil {
		servers = []string{}
	}
	sj, _ := json.Marshal(servers)
	var rep sql.NullBool
	if p.ReportedEncrypted != nil {
		rep = sql.NullBool{Bool: *p.ReportedEncrypted, Valid: true}
	}
	if _, err := s.db.ExecContext(ctx, `INSERT INTO portals (bridge_id, room_id, conv_id, direct, encrypted, title, servers, reported_encrypted, members, created, request)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11)
		ON CONFLICT (bridge_id, room_id) DO UPDATE SET conv_id=$3, direct=$4, encrypted=$5, title=$6, servers=$7,
			reported_encrypted=$8, members=$9, created=$10, request=$11`,
		s.bridge, p.RoomID, p.ConvID, p.Direct, p.Encrypted, p.Title, string(sj), rep, string(mj), p.Created, p.Request); err != nil {
		return err
	}
	s.mu.Lock()
	s.portals[p.RoomID] = p
	s.convRoom[p.ConvID] = p.RoomID
	s.mu.Unlock()
	return nil
}

// --- bridged users ---

// Ghost finds a bridged user by Matrix user ID.
func (s *Store) Ghost(userID string) *Ghost {
	s.mu.Lock()
	defer s.mu.Unlock()
	if g := s.ghosts[userID]; g != nil {
		c := *g
		return &c
	}
	return nil
}

// GhostByAddr finds a bridged user by HCP address.
func (s *Store) GhostByAddr(addr string) *Ghost {
	s.mu.Lock()
	defer s.mu.Unlock()
	if uid, ok := s.ghostBy[addr]; ok {
		c := *s.ghosts[uid]
		return &c
	}
	return nil
}

// SaveGhost stores a bridged user.
func (s *Store) SaveGhost(ctx context.Context, g *Ghost) error {
	if _, err := s.db.ExecContext(ctx, `INSERT INTO ghosts (bridge_id, user_id, addr, display_name) VALUES ($1, $2, $3, $4)
		ON CONFLICT (bridge_id, user_id) DO UPDATE SET addr=$3, display_name=$4`, s.bridge, g.UserID, g.Addr, g.DisplayName); err != nil {
		return err
	}
	c := *g
	s.mu.Lock()
	if old := s.ghosts[g.UserID]; old != nil {
		delete(s.ghostBy, old.Addr)
	}
	s.ghosts[g.UserID] = &c
	s.ghostBy[g.Addr] = g.UserID
	s.mu.Unlock()
	return nil
}

// --- marks ---

// Note marks key as done; it is saved with the batch's position.
func (s *Store) Note(kind, key string) {
	s.mu.Lock()
	s.pMarks[markKey(kind, key)] = true
	s.mu.Unlock()
}

// MarkNow marks key as done at once.
func (s *Store) MarkNow(ctx context.Context, kind, key string) error {
	_, err := s.db.ExecContext(ctx, `INSERT INTO marks (bridge_id, kind, key) VALUES ($1, $2, $3) ON CONFLICT (bridge_id, kind, key) DO UPDATE SET at=now()`,
		s.bridge, kind, key)
	return err
}

// Marked reports whether key was marked.
func (s *Store) Marked(ctx context.Context, kind, key string) (bool, error) {
	s.mu.Lock()
	p := s.pMarks[markKey(kind, key)]
	s.mu.Unlock()
	if p {
		return true, nil
	}
	var one int
	err := s.db.QueryRowContext(ctx, `SELECT 1 FROM marks WHERE bridge_id=$1 AND kind=$2 AND key=$3`, s.bridge, kind, key).Scan(&one)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	return err == nil, err
}

// Unmark forgets a mark; it reports whether there was one.
func (s *Store) Unmark(ctx context.Context, kind, key string) (bool, error) {
	s.mu.Lock()
	k := markKey(kind, key)
	p := s.pMarks[k]
	delete(s.pMarks, k)
	s.mu.Unlock()
	res, err := s.db.ExecContext(ctx, `DELETE FROM marks WHERE bridge_id=$1 AND kind=$2 AND key=$3`, s.bridge, kind, key)
	if err != nil {
		return p, err
	}
	n, _ := res.RowsAffected()
	return p || n > 0, nil
}

// Seen reports whether a Matrix event was handled already: marked, linked
// (as a message, an edit or an extra file event) or a known reaction.
func (s *Store) Seen(ctx context.Context, ev string) (bool, error) {
	s.mu.Lock()
	_, linked := s.pLinks[ev]
	marked := s.pMarks[markKey(markEvent, ev)]
	s.mu.Unlock()
	if linked || marked {
		return true, nil
	}
	var one int
	err := s.db.QueryRowContext(ctx, `SELECT 1 FROM marks WHERE bridge_id=$1 AND kind='event' AND key=$2
		UNION ALL SELECT 1 FROM links WHERE bridge_id=$1 AND event_id=$2
		UNION ALL SELECT 1 FROM link_events WHERE bridge_id=$1 AND event_id=$2
		UNION ALL SELECT 1 FROM reactions WHERE bridge_id=$1 AND event_id=$2 LIMIT 1`, s.bridge, ev).Scan(&one)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	return err == nil, err
}

// --- links ---

const linkCols = `event_id, room_id, conv_id, msg_id, n, sender, label, extra, edits, from_hcp`

func scanLink(row interface{ Scan(...any) error }) (*Link, error) {
	l := &Link{}
	var extra, edits []byte
	if err := row.Scan(&l.EventID, &l.RoomID, &l.ConvID, &l.MsgID, &l.N, &l.Sender, &l.Label, &extra, &edits, &l.FromHCP); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, nil
		}
		return nil, err
	}
	_ = json.Unmarshal(extra, &l.Extra)
	_ = json.Unmarshal(edits, &l.Edits)
	return l, nil
}

func putLink(ctx context.Context, tx *sql.Tx, bridge string, l *Link) error {
	extra, _ := json.Marshal(nonNilStrings(l.Extra))
	edits, _ := json.Marshal(nonNilStrings(l.Edits))
	if _, err := tx.ExecContext(ctx, `INSERT INTO links (bridge_id, `+linkCols+`) VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11)
		ON CONFLICT (bridge_id, event_id) DO UPDATE SET msg_id=$5, n=$6, extra=$9, edits=$10`,
		bridge, l.EventID, l.RoomID, l.ConvID, l.MsgID, l.N, l.Sender, l.Label, string(extra), string(edits), l.FromHCP); err != nil {
		return err
	}
	for _, e := range append(append([]string{}, l.Extra...), l.Edits...) {
		if _, err := tx.ExecContext(ctx, `INSERT INTO link_events (bridge_id, event_id, main_event_id) VALUES ($1, $2, $3) ON CONFLICT DO NOTHING`,
			bridge, e, l.EventID); err != nil {
			return err
		}
	}
	return nil
}

func nonNilStrings(s []string) []string {
	if s == nil {
		return []string{}
	}
	return s
}

// NoteLink records a message ↔ event link, saved with the batch's position.
func (s *Store) NoteLink(l *Link) {
	s.mu.Lock()
	s.pLinks[l.EventID] = l
	s.pMsg[l.MsgID] = l.EventID
	s.mu.Unlock()
}

// PutLink records a link at once.
func (s *Store) PutLink(ctx context.Context, l *Link) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	if err := putLink(ctx, tx, s.bridge, l); err != nil {
		tx.Rollback()
		return err
	}
	if err := tx.Commit(); err != nil {
		return err
	}
	s.mu.Lock()
	if _, ok := s.pLinks[l.EventID]; ok {
		s.pLinks[l.EventID] = l
	}
	s.mu.Unlock()
	return nil
}

// AddEdit records an m.replace event for a link.
func (s *Store) AddEdit(ctx context.Context, l *Link, eventID string) error {
	l.Edits = append(l.Edits, eventID)
	return s.PutLink(ctx, l)
}

// LinkByEvent finds a link by its main event ID only.
func (s *Store) LinkByEvent(ctx context.Context, ev string) (*Link, error) {
	s.mu.Lock()
	if l, ok := s.pLinks[ev]; ok {
		s.mu.Unlock()
		return l, nil
	}
	s.mu.Unlock()
	return scanLink(s.db.QueryRowContext(ctx, `SELECT `+linkCols+` FROM links WHERE bridge_id=$1 AND event_id=$2`, s.bridge, ev))
}

// LinkByMsg finds a link by HCP message ID.
func (s *Store) LinkByMsg(ctx context.Context, msg string) (*Link, error) {
	s.mu.Lock()
	if ev, ok := s.pMsg[msg]; ok {
		l := s.pLinks[ev]
		s.mu.Unlock()
		return l, nil
	}
	s.mu.Unlock()
	return scanLink(s.db.QueryRowContext(ctx, `SELECT `+linkCols+` FROM links WHERE bridge_id=$1 AND msg_id=$2 ORDER BY at LIMIT 1`, s.bridge, msg))
}

// LatestLinkUpTo returns the link in conv with the highest n ≤ n.
func (s *Store) LatestLinkUpTo(ctx context.Context, conv string, n int64) (*Link, error) {
	var best *Link
	s.mu.Lock()
	for _, l := range s.pLinks {
		if l.ConvID == conv && l.N > 0 && l.N <= n && (best == nil || l.N > best.N) {
			best = l
		}
	}
	s.mu.Unlock()
	l, err := scanLink(s.db.QueryRowContext(ctx, `SELECT `+linkCols+` FROM links WHERE bridge_id=$1 AND conv_id=$2 AND n > 0 AND n <= $3
		ORDER BY n DESC LIMIT 1`, s.bridge, conv, n))
	if err != nil {
		return nil, err
	}
	if l != nil && (best == nil || l.N > best.N) {
		best = l
	}
	return best, nil
}

// --- reactions ---

const reactCols = `event_id, room_id, msg_id, key, addr, sender`

func scanReaction(row *sql.Row) (*Reaction, error) {
	r := &Reaction{}
	if err := row.Scan(&r.EventID, &r.RoomID, &r.MsgID, &r.Key, &r.Addr, &r.Sender); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, nil
		}
		return nil, err
	}
	return r, nil
}

// Reaction finds a reaction by its event ID.
func (s *Store) Reaction(ctx context.Context, ev string) (*Reaction, error) {
	return scanReaction(s.db.QueryRowContext(ctx, `SELECT `+reactCols+` FROM reactions WHERE bridge_id=$1 AND event_id=$2`, s.bridge, ev))
}

// ReactionFor finds the reaction event of (message, key, addr).
func (s *Store) ReactionFor(ctx context.Context, msg, key, addr string) (*Reaction, error) {
	return scanReaction(s.db.QueryRowContext(ctx, `SELECT `+reactCols+` FROM reactions WHERE bridge_id=$1 AND msg_id=$2 AND key=$3 AND addr=$4`,
		s.bridge, msg, key, addr))
}

// PutReaction records a reaction.
func (s *Store) PutReaction(ctx context.Context, r *Reaction) error {
	_, err := s.db.ExecContext(ctx, `INSERT INTO reactions (bridge_id, `+reactCols+`) VALUES ($1, $2, $3, $4, $5, $6, $7)
		ON CONFLICT (bridge_id, event_id) DO NOTHING`, s.bridge, r.EventID, r.RoomID, r.MsgID, r.Key, r.Addr, r.Sender)
	return err
}

// DeleteReaction forgets a reaction.
func (s *Store) DeleteReaction(ctx context.Context, ev string) error {
	_, err := s.db.ExecContext(ctx, `DELETE FROM reactions WHERE bridge_id=$1 AND event_id=$2`, s.bridge, ev)
	return err
}

// --- housekeeping ---

// Prune drops old links, reactions and marks (refused invitations stay),
// and keeps at most linkCap links.
func (s *Store) Prune(ctx context.Context) error {
	q := []struct {
		sql  string
		args []any
	}{
		{`DELETE FROM marks WHERE bridge_id=$1 AND kind NOT IN ('invite', 'presence') AND at < now() - $2::interval`, []any{s.bridge, interval(markKeep)}},
		{`DELETE FROM marks WHERE bridge_id=$1 AND kind = 'echo' AND at < now() - interval '1 day'`, []any{s.bridge}},
		{`DELETE FROM links WHERE bridge_id=$1 AND at < now() - $2::interval`, []any{s.bridge, interval(linkKeep)}},
		{`DELETE FROM links WHERE bridge_id=$1 AND event_id IN (SELECT event_id FROM links WHERE bridge_id=$1 ORDER BY at DESC OFFSET $2)`, []any{s.bridge, linkCap}},
		{`DELETE FROM link_events le WHERE le.bridge_id=$1 AND NOT EXISTS (SELECT 1 FROM links l WHERE l.bridge_id=$1 AND l.event_id=le.main_event_id)`, []any{s.bridge}},
		{`DELETE FROM reactions WHERE bridge_id=$1 AND at < now() - $2::interval`, []any{s.bridge, interval(linkKeep)}},
	}
	for _, x := range q {
		if _, err := s.db.ExecContext(ctx, x.sql, x.args...); err != nil {
			return err
		}
	}
	return nil
}

func interval(d time.Duration) string { return d.String() }

// ForgetBridge removes everything a bridge stored: its rows here and its
// crypto store rows (account_id is the bridge id).
func ForgetBridge(ctx context.Context, db *sql.DB, bridgeID string) error {
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	for _, t := range []string{"marks", "reactions", "link_events", "links", "ghosts", "portals", "accounts", "bridges"} {
		if _, err := tx.ExecContext(ctx, `DELETE FROM `+t+` WHERE bridge_id=$1`, bridgeID); err != nil {
			return err
		}
	}
	if err := forgetCrypto(ctx, tx, bridgeID); err != nil {
		return err
	}
	return tx.Commit()
}

// ForgetCrypto deletes a bridge's Olm account and sessions (before a new
// device logs in: the store keeps one device per bridge).
func ForgetCrypto(ctx context.Context, db *sql.DB, bridgeID string) error {
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err := forgetCrypto(ctx, tx, bridgeID); err != nil {
		return err
	}
	return tx.Commit()
}

func forgetCrypto(ctx context.Context, tx *sql.Tx, bridgeID string) error {
	var tables []string
	rows, err := tx.QueryContext(ctx, `SELECT c.table_name FROM information_schema.columns c
		WHERE c.table_schema = current_schema() AND c.column_name = 'account_id' AND c.table_name LIKE 'crypto\_%' ORDER BY 1`)
	if err != nil {
		return err
	}
	for rows.Next() {
		var t string
		if err := rows.Scan(&t); err != nil {
			rows.Close()
			return err
		}
		tables = append(tables, t)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return err
	}
	// crypto_account last: other tables refer to it.
	sort.SliceStable(tables, func(i, j int) bool { return tables[j] == "crypto_account" && tables[i] != "crypto_account" })
	for _, t := range tables {
		if _, err := tx.ExecContext(ctx, `DELETE FROM `+t+` WHERE account_id=$1`, bridgeID); err != nil {
			return err
		}
	}
	return nil
}
