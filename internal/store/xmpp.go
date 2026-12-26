// SPDX-License-Identifier: AGPL-3.0-or-later

package store

import (
	"context"
	"errors"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/jackc/pgx/v5"

	"homewren/internal/herr"
	"homewren/internal/ids"
)

// XMPP front door (spec §14): SQL for internal/xmpp. XMPP only maps its
// identifiers onto HFCP objects; messages go through Send, Edit, Delete and
// React like any other client's.

// XMPPDevice returns the HFCP device of a user's XMPP resource, creating it on
// first use (or again after it was revoked). hash is the password hash the
// connection signed in against, as for CreateDevice. tokenHash is stored for
// the new device; XMPP sessions never use it, but devices need one.
func (s *Store) XMPPDevice(ctx context.Context, userID, hash, resource string, tokenHash []byte) (string, error) {
	var dev string
	err := s.inTx(ctx, func(tx pgx.Tx) error {
		if err := stillValid(ctx, tx, userID, hash); err != nil {
			return err
		}
		err := tx.QueryRow(ctx, `SELECT d.id FROM xmpp_resources x JOIN devices d ON d.id = x.device_id
			WHERE x.user_id=$1 AND x.resource=$2 AND d.revoked_at IS NULL`, userID, resource).Scan(&dev)
		if err == nil {
			_, err = tx.Exec(ctx, `UPDATE devices SET last_seen=now() WHERE id=$1`, dev)
			return err
		}
		if !errors.Is(err, pgx.ErrNoRows) {
			return err
		}
		name := "XMPP: " + resource
		if utf8.RuneCountInString(name) > 100 {
			name = string([]rune(name)[:100])
		}
		dev = ids.New(ids.Device)
		if _, err := tx.Exec(ctx, `INSERT INTO devices (id, user_id, name, token_hash, last_seen) VALUES ($1, $2, $3, $4, now())`,
			dev, userID, name, tokenHash); err != nil {
			return err
		}
		_, err = tx.Exec(ctx, `INSERT INTO xmpp_resources (user_id, resource, device_id) VALUES ($1, $2, $3)
			ON CONFLICT (user_id, resource) DO UPDATE SET device_id = EXCLUDED.device_id`, userID, resource, dev)
		return err
	})
	return dev, err
}

// SignInValid reports whether a password check against hash still stands.
func (s *Store) SignInValid(ctx context.Context, userID, hash string) (bool, error) {
	err := s.inTx(ctx, func(tx pgx.Tx) error { return stillValid(ctx, tx, userID, hash) })
	if herr.As(err) != nil {
		return false, nil
	}
	return err == nil, err
}

// DeviceActive reports whether a device exists and is not revoked.
func (s *Store) DeviceActive(ctx context.Context, deviceID string) (bool, error) {
	var ok bool
	err := s.Pool.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM devices d JOIN users u ON u.id = d.user_id
		WHERE d.id=$1 AND d.revoked_at IS NULL AND u.disabled_at IS NULL)`, deviceID).Scan(&ok)
	return ok, err
}

// RecordXMPPID remembers the id an XMPP client gave a message it sent.
func (s *Store) RecordXMPPID(ctx context.Context, msgID, convID, xmppID string) error {
	return recordXMPPID(ctx, s.Pool, msgID, convID, xmppID)
}

func recordXMPPID(ctx context.Context, q querier, msgID, convID, xmppID string) error {
	if xmppID == "" || len(xmppID) > 256 {
		return nil
	}
	_, err := q.Exec(ctx, `INSERT INTO xmpp_message_ids (message_id, conv_id, xmpp_id) VALUES ($1, $2, $3)
		ON CONFLICT DO NOTHING`, msgID, convID, xmppID)
	return err
}

// XMPPIDs returns the client-chosen XMPP ids of messages, where known.
func (s *Store) XMPPIDs(ctx context.Context, msgIDs []string) (map[string]string, error) {
	out := map[string]string{}
	if len(msgIDs) == 0 {
		return out, nil
	}
	rows, err := s.Pool.Query(ctx, `SELECT message_id, xmpp_id FROM xmpp_message_ids WHERE message_id = ANY($1)`, msgIDs)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var m, x string
		if err := rows.Scan(&m, &x); err != nil {
			return nil, err
		}
		out[m] = x
	}
	return out, rows.Err()
}

// ResolveXMPPRef turns an XMPP reference to a message in a conversation (our
// stanza-id, which is the message id, or the id its XMPP sender gave it) into
// a message the viewer can see.
func (s *Store) ResolveXMPPRef(ctx context.Context, viewerID, convID, ref string) (*Message, error) {
	id := ""
	if ids.ValidMessage(ref) {
		id = ref
	} else {
		err := s.Pool.QueryRow(ctx, `SELECT x.message_id FROM xmpp_message_ids x JOIN messages m ON m.id = x.message_id
			WHERE x.conv_id=$1 AND x.xmpp_id=$2 ORDER BY (m.sender_id = $3) DESC, m.seq DESC LIMIT 1`, convID, ref, viewerID).Scan(&id)
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, herr.NotFoundf("no such message")
		}
		if err != nil {
			return nil, err
		}
	}
	m, err := s.VisibleMessage(ctx, viewerID, id)
	if err != nil {
		return nil, err
	}
	if m.Conv != convID {
		return nil, herr.NotFoundf("no such message")
	}
	return m, nil
}

// BriefMember is a current member of a conversation, for XMPP routing.
type BriefMember struct {
	UserID      string
	Localpart   string
	DisplayName string
	Role        string
}

// ConvBrief is what XMPP needs to route a conversation's events.
type ConvBrief struct {
	ID      string
	Type    string // direct | group
	Title   *string
	Members []BriefMember // current members, by localpart
}

// Member returns the current member with this user id.
func (c *ConvBrief) Member(userID string) (BriefMember, bool) {
	for _, m := range c.Members {
		if m.UserID == userID {
			return m, true
		}
	}
	return BriefMember{}, false
}

// ConvBrief loads a conversation's type, title and current members.
func (s *Store) ConvBrief(ctx context.Context, convID string) (*ConvBrief, error) {
	c := &ConvBrief{ID: convID}
	err := s.Pool.QueryRow(ctx, `SELECT type, title FROM conversations WHERE id=$1`, convID).Scan(&c.Type, &c.Title)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, herr.NotFoundf("no such conversation")
	}
	if err != nil {
		return nil, err
	}
	// A held member of a group (spec §6.10) is no occupant: they can't join
	// the room, and nobody sees them in it. (A held direct conversation
	// keeps both sides, so the stranger's messages find the person.)
	rows, err := s.Pool.Query(ctx, `SELECT u.id, u.localpart, u.display_name, mb.role FROM members mb JOIN users u ON u.id = mb.user_id
		WHERE mb.conv_id=$1 AND mb.left_seq IS NULL AND (mb.hold IS NULL OR $2 = 'direct') ORDER BY u.localpart`, convID, c.Type)
	if err != nil {
		return nil, err
	}
	c.Members, err = pgx.CollectRows(rows, func(r pgx.CollectableRow) (BriefMember, error) {
		var m BriefMember
		err := r.Scan(&m.UserID, &m.Localpart, &m.DisplayName, &m.Role)
		return m, err
	})
	return c, err
}

// XMPPGroups lists the groups the viewer is a current member of.
func (s *Store) XMPPGroups(ctx context.Context, viewerID string) ([]ConvBrief, error) {
	rows, err := s.Pool.Query(ctx, `SELECT c.id, c.title FROM conversations c JOIN members mb ON mb.conv_id = c.id
		WHERE mb.user_id=$1 AND mb.left_seq IS NULL AND mb.hold IS NULL AND c.type='group' ORDER BY c.created_at`, viewerID)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, func(r pgx.CollectableRow) (ConvBrief, error) {
		c := ConvBrief{Type: "group"}
		err := r.Scan(&c.ID, &c.Title)
		return c, err
	})
}

// RosterItem is one entry of a derived XMPP roster.
type RosterItem struct {
	User
	Household    bool   // one of this server's people (group "Household")
	Subscription string // both (household; a contact whose presence flows) or none
}

// XMPPRoster lists the viewer's contacts: this server's people who aren't
// disabled (the household; never bots or bridged people), plus direct
// partners they really talk to: no held, declined or refused stranger
// (spec §6.10). Partners elsewhere are "both" when presence flows (an XMPP
// contact their rules let in), else "none".
func (s *Store) XMPPRoster(ctx context.Context, viewerID string) ([]RosterItem, error) {
	rows, err := s.Pool.Query(ctx, `SELECT u.id, u.localpart, u.display_name,
		(u.domain IS NULL AND u.kind = 'person' AND u.disabled_at IS NULL), coalesce(u.network, '')
		FROM users u
		WHERE u.id <> $1 AND u.kind <> 'bot' AND ((u.domain IS NULL AND u.kind = 'person' AND u.disabled_at IS NULL)
			OR EXISTS (SELECT 1 FROM members a JOIN members b ON a.conv_id = b.conv_id
			JOIN conversations c ON c.id = a.conv_id WHERE c.type='direct' AND a.user_id=$1 AND b.user_id=u.id
			AND a.hold IS NULL AND b.hold IS NULL))
		ORDER BY u.localpart`, viewerID)
	if err != nil {
		return nil, err
	}
	type row struct {
		it      RosterItem
		network string
	}
	list, err := pgx.CollectRows(rows, func(r pgx.CollectableRow) (row, error) {
		var x row
		err := r.Scan(&x.it.ID, &x.it.Addr, &x.it.DisplayName, &x.it.Household, &x.network)
		return x, err
	})
	if err != nil {
		return nil, err
	}
	out := make([]RosterItem, 0, len(list))
	for _, x := range list {
		x.it.Subscription = "none"
		if x.it.Household {
			x.it.Subscription = "both"
		} else if x.network == NetworkXMPP {
			if d, err := s.Decide(ctx, viewerID, x.it.ID); err != nil {
				return nil, err
			} else if d == Allow {
				x.it.Subscription = "both"
			}
		}
		out = append(out, x.it)
	}
	return out, nil
}

// UserByLocalpart returns an active local user.
func (s *Store) UserByLocalpart(ctx context.Context, lp string) (User, error) {
	var u User
	err := s.Pool.QueryRow(ctx, `SELECT id, localpart, display_name FROM users WHERE localpart=$1 AND disabled_at IS NULL`, lp).
		Scan(&u.ID, &u.Addr, &u.DisplayName)
	if errors.Is(err, pgx.ErrNoRows) {
		return u, herr.NotFoundf("no such user")
	}
	return u, err
}

// VisibleUser is UserByLocalpart for someone asking about an address: people
// here, public bots and their own, their own bridges, and whomever they are
// or were in a conversation with. Anyone else, such as a contact of someone
// else in the household, is not_found, like a missing one (spec §6.10).
func (s *Store) VisibleUser(ctx context.Context, viewerID, lp string) (User, error) {
	u, err := s.UserByLocalpart(ctx, lp)
	if err != nil {
		return u, err
	}
	var ok bool
	err = s.Pool.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM users WHERE id=$2 AND kind='person' AND domain IS NULL)
		OR EXISTS (SELECT 1 FROM bots WHERE user_id=$2 AND (public OR owner_id=$1))
		OR EXISTS (SELECT 1 FROM bridges WHERE user_id=$2 AND owner_id=$1)
		OR EXISTS (SELECT 1 FROM members a JOIN members b ON b.conv_id = a.conv_id WHERE a.user_id=$1 AND a.hold IS NULL AND b.user_id=$2 AND b.hold IS NULL
			AND NOT EXISTS (SELECT 1 FROM bridges WHERE user_id=$2))`, viewerID, u.ID).Scan(&ok)
	if err != nil {
		return User{}, err
	}
	if !ok {
		return User{}, herr.NotFoundf("no such user")
	}
	return u, nil
}

// ArchiveQuery is a MAM query (XEP-0313) mapped onto history paging.
type ArchiveQuery struct {
	Conv     string // a group's archive; empty: the viewer's direct conversations
	WithUser string // direct conversations with this user only
	Start    *time.Time
	End      *time.Time
	After    string // message id: only messages after it
	Before   string // message id: only messages before it
	LastPage bool   // page from the end (RSM <before/>)
	Max      int
}

// Archive pages messages the viewer can see (§6.4), oldest first, ordered by
// seq. Deleted messages are left out. complete is true when the page reaches
// the end of the results in its direction.
func (s *Store) Archive(ctx context.Context, viewerID string, q ArchiveQuery) ([]*Message, bool, error) {
	if q.Max <= 0 || q.Max > 100 {
		q.Max = 100
	}
	seqOf := func(id string) (int64, error) {
		if id == "" {
			return 0, nil
		}
		var seq int64
		err := s.Pool.QueryRow(ctx, `SELECT seq FROM messages WHERE id=$1`, id).Scan(&seq)
		if errors.Is(err, pgx.ErrNoRows) {
			return 0, herr.NotFoundf("no such message")
		}
		return seq, err
	}
	after, err := seqOf(q.After)
	if err != nil {
		return nil, false, err
	}
	before, err := seqOf(q.Before)
	if err != nil {
		return nil, false, err
	}
	desc := q.LastPage || q.Before != ""
	order := "ASC"
	if desc {
		order = "DESC"
	}
	where := []string{"NOT m.deleted", visibleMsg}
	args := []any{viewerID}
	arg := func(v any) string {
		args = append(args, v)
		return "$" + strconv.Itoa(len(args))
	}
	if q.Conv != "" {
		where = append(where, "m.conv_id = "+arg(q.Conv))
	} else {
		where = append(where, "c.type = 'direct'")
		if q.WithUser != "" {
			where = append(where, "EXISTS (SELECT 1 FROM members w WHERE w.conv_id = m.conv_id AND w.user_id = "+arg(q.WithUser)+")")
		}
	}
	if q.Start != nil {
		where = append(where, "m.recv_at >= "+arg(*q.Start))
	}
	if q.End != nil {
		where = append(where, "m.recv_at <= "+arg(*q.End))
	}
	if after > 0 {
		where = append(where, "m.seq > "+arg(after))
	}
	if before > 0 {
		where = append(where, "m.seq < "+arg(before))
	}
	sql := `SELECT m.id FROM messages m JOIN conversations c ON c.id = m.conv_id WHERE ` + strings.Join(where, " AND ") +
		` ORDER BY m.seq ` + order + ` LIMIT ` + arg(q.Max+1)
	rows, err := s.Pool.Query(ctx, sql, args...)
	if err != nil {
		return nil, false, err
	}
	idList, err := pgx.CollectRows(rows, pgx.RowTo[string])
	if err != nil {
		return nil, false, err
	}
	complete := len(idList) <= q.Max
	if !complete {
		idList = idList[:q.Max]
	}
	if desc {
		for i, j := 0, len(idList)-1; i < j; i, j = i+1, j-1 {
			idList[i], idList[j] = idList[j], idList[i]
		}
	}
	ms, err := s.loadMessages(ctx, s.Pool, viewerID, idList)
	if err != nil {
		return nil, false, err
	}
	out := make([]*Message, 0, len(idList))
	for _, id := range idList {
		if m := ms[id]; m != nil {
			out = append(out, m)
		}
	}
	return out, complete, nil
}

// XMPPUpload is an HTTP upload slot or download link.
type XMPPUpload struct {
	Slot    string
	UserID  *string
	Name    string
	Size    int64
	Mime    string
	FileID  *string
	Expires *time.Time
}

// CreateXMPPSlot records a new upload slot (and drops expired, unused ones).
func (s *Store) CreateXMPPSlot(ctx context.Context, u XMPPUpload) error {
	if _, err := s.Pool.Exec(ctx, `DELETE FROM xmpp_uploads WHERE file_id IS NULL AND expires_at < now()`); err != nil {
		return err
	}
	_, err := s.Pool.Exec(ctx, `INSERT INTO xmpp_uploads (slot, user_id, name, size, mime, expires_at) VALUES ($1, $2, $3, $4, $5, $6)`,
		u.Slot, u.UserID, u.Name, u.Size, u.Mime, u.Expires)
	return err
}

// XMPPLink records a download link for an existing file (idempotent).
func (s *Store) XMPPLink(ctx context.Context, slot, fileID, name, mime string, size int64) error {
	_, err := s.Pool.Exec(ctx, `INSERT INTO xmpp_uploads (slot, name, size, mime, file_id) VALUES ($1, $2, $3, $4, $5)
		ON CONFLICT (slot) DO NOTHING`, slot, name, size, mime, fileID)
	return err
}

// XMPPSlot loads a slot or link.
func (s *Store) XMPPSlot(ctx context.Context, slot string) (*XMPPUpload, error) {
	u := &XMPPUpload{Slot: slot}
	err := s.Pool.QueryRow(ctx, `SELECT user_id, name, size, mime, file_id, expires_at FROM xmpp_uploads WHERE slot=$1`, slot).
		Scan(&u.UserID, &u.Name, &u.Size, &u.Mime, &u.FileID, &u.Expires)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, herr.NotFoundf("no such file")
	}
	return u, err
}

// FillXMPPSlot attaches the uploaded file to a slot, once.
func (s *Store) FillXMPPSlot(ctx context.Context, slot, fileID string) (bool, error) {
	tag, err := s.Pool.Exec(ctx, `UPDATE xmpp_uploads SET file_id=$2 WHERE slot=$1 AND file_id IS NULL`, slot, fileID)
	return tag.RowsAffected() == 1, err
}

// XMPPRemoteCursor returns how far a remote XMPP contact's events were
// delivered, or ok=false if never.
func (s *Store) XMPPRemoteCursor(ctx context.Context, userID string) (int64, bool, error) {
	var seq int64
	err := s.Pool.QueryRow(ctx, `SELECT seq FROM xmpp_remote_cursors WHERE user_id=$1`, userID).Scan(&seq)
	if errors.Is(err, pgx.ErrNoRows) {
		return 0, false, nil
	}
	return seq, err == nil, err
}

// SetXMPPRemoteCursor records delivery progress for a remote XMPP contact.
func (s *Store) SetXMPPRemoteCursor(ctx context.Context, userID string, seq int64) error {
	_, err := s.Pool.Exec(ctx, `INSERT INTO xmpp_remote_cursors (user_id, seq) VALUES ($1, $2)
		ON CONFLICT (user_id) DO UPDATE SET seq = GREATEST(xmpp_remote_cursors.seq, EXCLUDED.seq)`, userID, seq)
	return err
}

// XMPPRemoteContacts lists remote XMPP users who are current members of a
// conversation hosted here, so their servers get the conversation's events.
// (In a replica the host delivers to them.) Addr is their key, xmpp:….
func (s *Store) XMPPRemoteContacts(ctx context.Context) ([]User, error) {
	rows, err := s.Pool.Query(ctx, `SELECT u.id, u.localpart, u.display_name FROM users u
		WHERE u.network = 'xmpp' AND EXISTS (SELECT 1 FROM members m JOIN conversations c ON c.id = m.conv_id AND c.host IS NULL
			WHERE m.user_id = u.id AND m.left_seq IS NULL)`)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, func(r pgx.CollectableRow) (User, error) {
		var u User
		err := r.Scan(&u.ID, &u.Addr, &u.DisplayName)
		return u, err
	})
}

// XMPPRemoteStart is where delivery to a new remote XMPP contact starts:
// just before they joined their earliest current conversation, so whatever
// happened since (an invitation, the first messages) reaches them.
func (s *Store) XMPPRemoteStart(ctx context.Context, userID string) (int64, error) {
	var seq *int64
	if err := s.Pool.QueryRow(ctx, `SELECT min(m.joined_seq) - 1 FROM members m JOIN conversations c ON c.id = m.conv_id AND c.host IS NULL
		WHERE m.user_id=$1 AND m.left_seq IS NULL`, userID).Scan(&seq); err != nil {
		return 0, err
	}
	if seq == nil {
		return s.CurrentSeq(ctx)
	}
	return *seq, nil
}

// RemoteNetwork returns the network of a remote user's row by its key
// (bob@example.com, xmpp:bob@example.com), or "" if there is none.
func (s *Store) RemoteNetwork(ctx context.Context, addr string) (string, error) {
	var n *string
	err := s.Pool.QueryRow(ctx, `SELECT network FROM users WHERE localpart=$1 AND domain IS NOT NULL`, strings.ToLower(addr)).Scan(&n)
	if errors.Is(err, pgx.ErrNoRows) || n == nil {
		return "", nil
	}
	return *n, err
}

// XMPPPush is an XEP-0357 push registration.
type XMPPPush struct {
	DeviceID, UserID, JID, Node, Options string
}

// EnableXMPPPush records a registration (replacing one with the same app server and node).
func (s *Store) EnableXMPPPush(ctx context.Context, p XMPPPush) error {
	_, err := s.Pool.Exec(ctx, `INSERT INTO xmpp_push (device_id, user_id, jid, node, options) VALUES ($1,$2,$3,$4,$5)
		ON CONFLICT (device_id, jid, node) DO UPDATE SET options=EXCLUDED.options`, p.DeviceID, p.UserID, p.JID, p.Node, p.Options)
	return err
}

// DisableXMPPPush removes a device's registrations with an app server (one node, or all with node "").
func (s *Store) DisableXMPPPush(ctx context.Context, deviceID, jid, node string) error {
	_, err := s.Pool.Exec(ctx, `DELETE FROM xmpp_push WHERE device_id=$1 AND jid=$2 AND ($3 = '' OR node=$3)`, deviceID, jid, node)
	return err
}

// XMPPPushes lists registrations: all of them (deviceID "") or one device's.
func (s *Store) XMPPPushes(ctx context.Context, deviceID string) ([]XMPPPush, error) {
	rows, err := s.Pool.Query(ctx, `SELECT p.device_id, p.user_id, p.jid, p.node, p.options FROM xmpp_push p
		JOIN devices d ON d.id = p.device_id WHERE d.revoked_at IS NULL AND ($1 = '' OR p.device_id=$1)`, deviceID)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, func(r pgx.CollectableRow) (XMPPPush, error) {
		var p XMPPPush
		err := r.Scan(&p.DeviceID, &p.UserID, &p.JID, &p.Node, &p.Options)
		return p, err
	})
}

// XMPPBlocks lists a user's blocked JIDs (bare JIDs and domains).
func (s *Store) XMPPBlocks(ctx context.Context, userID string) ([]string, error) {
	rows, err := s.Pool.Query(ctx, `SELECT jid FROM xmpp_blocks WHERE user_id=$1 ORDER BY jid`, userID)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, pgx.RowTo[string])
}

// XMPPBlock adds JIDs to a user's block list.
func (s *Store) XMPPBlock(ctx context.Context, userID string, jids []string) error {
	defer s.shareChanged()
	_, err := s.Pool.Exec(ctx, `INSERT INTO xmpp_blocks (user_id, jid) SELECT $1, unnest($2::text[]) ON CONFLICT DO NOTHING`, userID, jids)
	return err
}

// XMPPUnblock removes JIDs from a user's block list (all of them with none given).
func (s *Store) XMPPUnblock(ctx context.Context, userID string, jids []string) error {
	defer s.shareChanged()
	if jids == nil {
		jids = []string{}
	}
	_, err := s.Pool.Exec(ctx, `DELETE FROM xmpp_blocks WHERE user_id=$1 AND (cardinality($2::text[]) = 0 OR jid = ANY($2))`, userID, jids)
	return err
}

// XMPPBlocked reports whether a user blocked a bare JID or its domain.
func (s *Store) XMPPBlocked(ctx context.Context, userID, bare, domain string) (bool, error) {
	var b bool
	err := s.Pool.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM xmpp_blocks WHERE user_id=$1 AND jid IN ($2, $3))`, userID, bare, domain).Scan(&b)
	return b, err
}
