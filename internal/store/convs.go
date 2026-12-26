// SPDX-License-Identifier: AGPL-3.0-or-later

package store

import (
	"context"
	"errors"
	"sort"
	"strings"
	"unicode/utf8"

	"github.com/jackc/pgx/v5"

	"homewren/internal/herr"
	"homewren/internal/ids"
)

func cleanTitle(title *string) (*string, error) {
	if title == nil {
		return nil, nil
	}
	t := strings.TrimSpace(*title)
	if utf8.RuneCountInString(t) > 200 {
		return nil, herr.BadRequestf("title is too long")
	}
	if t == "" {
		return nil, nil
	}
	return &t, nil
}

// CreateConversation makes a direct or group conversation. New conversations
// are local only (federation off). A direct one is unique per pair: asking
// again returns the existing one with created=false. Founding members join at
// the conv.created event's seq.
func (s *Store) CreateConversation(ctx context.Context, me User, typ string, addrs []string, title *string) (*Conversation, bool, int64, error) {
	return s.createConversation(ctx, me, typ, addrs, title, "", "")
}

// CreateHeldDirect opens a direct conversation that a remote party (by)
// started with local person me, whose membership is held (spec §6.10):
// hold is HoldRequest for a stranger. An existing conversation is returned
// as it is.
func (s *Store) CreateHeldDirect(ctx context.Context, me User, addr, hold, by string) (*Conversation, bool, error) {
	c, created, _, err := s.createConversation(ctx, me, "direct", []string{addr}, nil, hold, by)
	return c, created, err
}

func (s *Store) createConversation(ctx context.Context, me User, typ string, addrs []string, title *string, hold, by string) (*Conversation, bool, int64, error) {
	title, err := cleanTitle(title)
	if err != nil {
		return nil, false, 0, err
	}
	switch typ {
	case "direct":
		if title != nil {
			return nil, false, 0, herr.BadRequestf("direct conversations have no title")
		}
	case "group":
	default:
		return nil, false, 0, herr.BadRequestf("type must be direct or group")
	}

	var convID string
	var seq int64
	created := false
	err = s.inTx(ctx, func(tx pgx.Tx) error {
		byLP, lps, err := s.userIDsByAddr(ctx, tx, addrs)
		if err != nil {
			return err
		}
		others := map[string]bool{}
		for _, lp := range lps {
			if byLP[lp] != me.ID {
				others[lp] = true
			}
		}
		list := make([]string, 0, len(others))
		for lp := range others {
			list = append(list, lp)
		}
		sort.Strings(list)
		if typ == "direct" && len(list) != 1 {
			return herr.BadRequestf("a direct conversation has exactly one other member")
		}
		// Bots (spec §11.3): who may add which bot, and what a bot may open.
		if err := s.checkBotCreate(ctx, tx, me, typ, idsOf(byLP, list)); err != nil {
			return err
		}
		// People on other servers (Federation profile, spec §12): a direct
		// conversation with one starts open to federation, hosted here; a
		// group is opened first and they are added afterwards.
		fed, peers, err := s.newConvFederation(ctx, tx, typ, byLP, list)
		if err != nil {
			return err
		}
		// Reach (spec §6.10): nobody shares it with a party outside their reach.
		if hold == "" {
			if err := s.checkReachSet(ctx, tx, append([]string{me.ID}, idsOf(byLP, list)...)); err != nil {
				return err
			}
		}
		if by == "" {
			if err := s.checkNewIDs(ctx, tx, me.ID, idsOf(byLP, list)); err != nil { // spec §6.15
				return err
			}
		}
		if len(list)+1 > s.Settings().GroupLimit {
			return herr.New(herr.GroupSize, "group would exceed the size limit")
		}
		convID = ids.New(ids.Conversation)
		var directKey *string
		if typ == "direct" {
			pair := []string{me.ID, byLP[list[0]]}
			sort.Strings(pair)
			k := pair[0] + "|" + pair[1]
			directKey = &k
		}
		tag, err := tx.Exec(ctx, `INSERT INTO conversations (id, type, title, direct_key, federation, federation_peers) VALUES ($1, $2, $3, $4, $5, $6)
			ON CONFLICT (direct_key) DO NOTHING`, convID, typ, title, directKey, fed, peers)
		if err != nil {
			return err
		}
		if tag.RowsAffected() == 0 { // the direct conversation already exists
			existing, ok, err := s.directOf(ctx, tx, *directKey, byLP[list[0]])
			if err != nil {
				return err
			}
			if !ok {
				// A replica whose host isn't the other person's server is not
				// their chat (spec §12.4): it gives up the key, and the chat
				// starts afresh here.
				if _, err := tx.Exec(ctx, `UPDATE conversations SET direct_key=NULL WHERE id=$1`, existing); err != nil {
					return err
				}
				if tag, err = tx.Exec(ctx, `INSERT INTO conversations (id, type, title, direct_key, federation, federation_peers) VALUES ($1, $2, $3, $4, $5, $6)
					ON CONFLICT (direct_key) DO NOTHING`, convID, typ, title, directKey, fed, peers); err != nil {
					return err
				}
				if tag.RowsAffected() == 0 {
					return herr.New(herr.ConflictTxn, "the conversation changed meanwhile; try again")
				}
			} else {
				convID = existing
				if hold != "" {
					return nil
				}
				// Starting a chat that is held as a request accepts it (spec §6.10).
				_, err := s.unholdByHousehold(ctx, tx, convID, me.ID)
				return err
			}
		}
		created = true
		snap := Conversation{ID: convID, Type: typ, Title: title, Federation: fed, History: HistoryJoined, FederationPeers: peers,
			Members: []Member{{Addr: s.addr(me.Addr, fed), DisplayName: me.DisplayName, Role: "owner"}}}
		for _, lp := range list {
			role := "member"
			if typ == "direct" {
				role = "owner"
			}
			m := Member{Addr: s.addr(lp, fed), Role: role}
			var kind string
			var bridgeID, remote *string
			if err := tx.QueryRow(ctx, `SELECT display_name, kind, bridge_id, remote FROM users WHERE id=$1`, byLP[lp]).Scan(&m.DisplayName, &kind, &bridgeID, &remote); err != nil {
				return err
			}
			s.setMemberKind(&m, kind, bridgeID, remote)
			snap.Members = append(snap.Members, m)
		}
		if err := s.convTierFromDB(ctx, tx, &snap, append([]string{me.ID}, idsOf(byLP, list)...)); err != nil {
			return err
		}
		if err := tx.QueryRow(ctx, `SELECT created_at FROM conversations WHERE id=$1`, convID).Scan(&snap.CreatedAt); err != nil {
			return err
		}
		snap.CreatedAt = snap.CreatedAt.UTC()
		// Lock order: conversation row (just inserted), then event_seq.
		if seq, err = appendEvent(ctx, tx, &convID, nil, "conv.created", snap); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `INSERT INTO members (conv_id, user_id, role, joined_seq) VALUES ($1, $2, 'owner', $3)`, convID, me.ID, seq); err != nil {
			return err
		}
		for i, m := range snap.Members[1:] {
			if _, err := tx.Exec(ctx, `INSERT INTO members (conv_id, user_id, role, joined_seq) VALUES ($1, $2, $3, $4)`,
				convID, byLP[list[i]], m.Role, seq); err != nil {
				return err
			}
		}
		// External links serve the household (spec §6.11).
		if err := s.checkRelay(ctx, tx, convID, false, ""); err != nil {
			return err
		}
		if typ == "group" { // a guardian put a child in it: approved (spec §6.13)
			if err := s.approveGroupOf(ctx, tx, convID, me.ID, idsOf(byLP, list)); err != nil {
				return err
			}
		}
		return s.setHold(ctx, tx, convID, me.ID, hold, by)
	})
	if err != nil {
		return nil, false, 0, err
	}
	if hold != "" {
		c, err := s.convSnapshot(ctx, s.Pool, convID)
		return c, created, seq, err
	}
	c, err := s.GetConversation(ctx, me.ID, convID)
	return c, created, seq, err
}

// directOf finds the conversation holding a direct key, locked. ok is false
// for a replica whose host isn't the server of other (the second person):
// someone else's claim on the pair, never their chat.
func (s *Store) directOf(ctx context.Context, tx pgx.Tx, key, other string) (string, bool, error) {
	var id string
	var host *string
	if err := tx.QueryRow(ctx, `SELECT id, host FROM conversations WHERE direct_key=$1 FOR NO KEY UPDATE`, key).Scan(&id, &host); err != nil {
		return "", false, err
	}
	if host == nil {
		return id, true, nil
	}
	var ok bool
	err := tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM users WHERE id=$1 AND domain=$2 AND network=$3)`, other, *host, NetworkHFCP).Scan(&ok)
	return id, ok, err
}

// memberRole returns the viewer's role if they are a current member.
func memberRole(ctx context.Context, q querier, convID, userID string) (string, bool, error) {
	var role string
	// A held member (spec §6.10) isn't a member for anything but their requests.
	err := q.QueryRow(ctx, `SELECT role FROM members WHERE conv_id=$1 AND user_id=$2 AND left_seq IS NULL AND hold IS NULL`, convID, userID).Scan(&role)
	if errors.Is(err, pgx.ErrNoRows) {
		return "", false, nil
	}
	return role, err == nil, err
}

// GetConversation returns a conversation the viewer currently belongs to.
func (s *Store) GetConversation(ctx context.Context, viewerID, convID string) (*Conversation, error) {
	return s.getConversation(ctx, s.Pool, viewerID, convID)
}

func (s *Store) getConversation(ctx context.Context, q querier, viewerID, convID string) (*Conversation, error) {
	if ok, err := s.canView(ctx, q, viewerID, convID); err != nil {
		return nil, err
	} else if !ok {
		return nil, herr.NotFoundf("no such conversation")
	}
	c := &Conversation{ID: convID}
	if err := q.QueryRow(ctx, `SELECT type, title, host, federation, history, last_n, created_at, federation_peers, coalesce(bridge_id, ''), bridge_servers, bridge_encrypted, coalesce(shared_to, '') FROM conversations WHERE id=$1`, convID).
		Scan(&c.Type, &c.Title, &c.Host, &c.Federation, &c.History, &c.LastN, &c.CreatedAt, &c.FederationPeers, &c.portal, &c.servers, &c.encrypted, &c.sharedTo); err != nil {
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
	s.convTier(c)
	return c, err
}

// membersOf lists current members. A held one (spec §6.10) is listed only
// to themselves: a request leaks nothing to anyone else.
func (s *Store) membersOf(ctx context.Context, q querier, viewerID string, convIDs []string) (map[string][]Member, error) {
	rows, err := q.Query(ctx, `SELECT mb.conv_id, c.federation, u.localpart, u.display_name, mb.role, mb.read_n, u.avatar, u.kind, u.bridge_id, u.remote, `+remoteCols+`
		FROM members mb JOIN users u ON u.id = mb.user_id JOIN conversations c ON c.id = mb.conv_id `+remoteJoin+`
		WHERE mb.conv_id = ANY($1) AND mb.left_seq IS NULL AND (mb.hold IS NULL OR mb.user_id = $2)
		ORDER BY mb.joined_seq, u.localpart`, convIDs, viewerID)
	if err != nil {
		return nil, err
	}
	out := map[string][]Member{}
	for rows.Next() {
		var cid, fed, lp, kind string
		var bridgeID, remote *string
		var m Member
		var r remoteScan
		if err := rows.Scan(append([]any{&cid, &fed, &lp, &m.DisplayName, &m.Role, &m.ReadN, &m.Avatar, &kind, &bridgeID, &remote}, r.dest()...)...); err != nil {
			return nil, err
		}
		m.remote = r.remote()
		if m.remote != nil {
			m.Network, m.Trust = m.remote.network, m.remote.trust
		}
		m.Addr = s.addr(lp, fed)
		s.setMemberKind(&m, kind, bridgeID, remote)
		m.AvatarURL = s.AvatarURL(m.Avatar, viewerID)
		out[cid] = append(out[cid], m)
	}
	return out, rows.Err()
}

// ListConversations returns the viewer's current conversations, most recent
// activity first, each with its last visible message and unread count.
func (s *Store) ListConversations(ctx context.Context, viewerID string) ([]Conversation, error) {
	return s.listConversations(ctx, s.Pool, viewerID)
}

func (s *Store) listConversations(ctx context.Context, q querier, viewerID string) ([]Conversation, error) {
	sql := `SELECT c.id, c.type, c.title, c.host, c.federation, c.history, c.last_n, c.created_at, c.federation_peers,
		coalesce(c.bridge_id, ''), c.bridge_servers, c.bridge_encrypted, coalesce(c.shared_to, ''),
		(SELECT count(*) FROM messages m WHERE m.conv_id = c.id AND m.n > mb.read_n AND m.sender_id <> $1
			AND NOT m.deleted AND m.seq >= mb.joined_seq) AS unread,
		(SELECT m.id FROM messages m WHERE m.conv_id = c.id AND ((c.history = 'shared' AND mu.bridge_id IS NULL AND mu.kind <> 'bot') OR m.seq >= mb.joined_seq)
			AND ` + botReads + ` ORDER BY m.n DESC LIMIT 1) AS last_id
		FROM members mb JOIN conversations c ON c.id = mb.conv_id JOIN users mu ON mu.id = mb.user_id
		WHERE mb.user_id = $1 AND mb.left_seq IS NULL AND mb.hold IS NULL`
	if s.BridgeOfUser(viewerID) != nil {
		// A bridge sees its portals while its owner is a current member,
		// and the conversations its own user is in (spec §10.2).
		sql = `SELECT c.id, c.type, c.title, c.host, c.federation, c.history, c.last_n, c.created_at, c.federation_peers,
		coalesce(c.bridge_id, ''), c.bridge_servers, c.bridge_encrypted, coalesce(c.shared_to, ''), 0::bigint AS unread,
		(SELECT m.id FROM messages m WHERE m.conv_id = c.id AND ` + visibleMsg + ` ORDER BY m.n DESC LIMIT 1) AS last_id
		FROM conversations c
		WHERE EXISTS (SELECT 1 FROM bridges pb JOIN members om ON om.conv_id = c.id AND om.user_id = pb.owner_id
				WHERE pb.user_id = $1 AND pb.deleted_at IS NULL AND c.bridge_id = pb.id AND om.left_seq IS NULL AND (om.hold IS NULL OR om.hold = 'request'))
			OR EXISTS (SELECT 1 FROM members mb WHERE mb.conv_id = c.id AND mb.user_id = $1 AND mb.left_seq IS NULL AND mb.hold IS NULL)`
	}
	rows, err := q.Query(ctx, sql, viewerID)
	if err != nil {
		return nil, err
	}
	var convs []Conversation
	var lastIDs []string
	for rows.Next() {
		var c Conversation
		var unread int64
		var last *string
		if err := rows.Scan(&c.ID, &c.Type, &c.Title, &c.Host, &c.Federation, &c.History, &c.LastN, &c.CreatedAt, &c.FederationPeers,
			&c.portal, &c.servers, &c.encrypted, &c.sharedTo, &unread, &last); err != nil {
			return nil, err
		}
		c.CreatedAt = c.CreatedAt.UTC()
		c.Unread = &unread
		if last != nil {
			lastIDs = append(lastIDs, *last)
			c.LastMessage = &Message{ID: *last} // filled below
		}
		convs = append(convs, c)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	cids := make([]string, len(convs))
	for i, c := range convs {
		cids[i] = c.ID
	}
	members, err := s.membersOf(ctx, q, viewerID, cids)
	if err != nil {
		return nil, err
	}
	pins, err := pinsOf(ctx, q, cids)
	if err != nil {
		return nil, err
	}
	msgs, err := s.loadMessages(ctx, q, viewerID, lastIDs)
	if err != nil {
		return nil, err
	}
	for i := range convs {
		convs[i].Members = members[convs[i].ID]
		convs[i].Pins = pins[convs[i].ID]
		s.convTier(&convs[i])
		if convs[i].LastMessage != nil {
			convs[i].LastMessage = msgs[convs[i].LastMessage.ID]
		}
	}
	sort.SliceStable(convs, func(i, j int) bool { return activity(convs[i]) > activity(convs[j]) })
	if convs == nil {
		convs = []Conversation{}
	}
	return convs, nil
}

func activity(c Conversation) int64 {
	if c.LastMessage != nil {
		return c.LastMessage.TS.Recv.UnixNano()
	}
	return c.CreatedAt.UnixNano()
}

// ConvUpdate is the body of PATCH /v1/conversations/{id}. Nil fields are unchanged.
type ConvUpdate struct {
	Title      *string `json:"title"`
	Federation *string `json:"federation"`
	History    *string `json:"history"`
	// FederationPeers: paired | any (Federation profile, spec §12.6).
	FederationPeers *string `json:"federation_peers"`
}

// History settings of a conversation.
const (
	HistoryJoined = "joined"
	HistoryShared = "shared"
)

// UpdateConversation renames a group (any member), or changes its federation
// state or history setting (owners only). Federation: off → on needs a server
// domain and can't be undone; on → locked makes it local only again; locked →
// on reopens it.
func (s *Store) UpdateConversation(ctx context.Context, me User, convID string, up ConvUpdate) (*Conversation, int64, error) {
	title, err := cleanTitle(up.Title)
	if err != nil {
		return nil, 0, err
	}
	var seq int64
	var c *Conversation
	err = s.inTx(ctx, func(tx pgx.Tx) error {
		typ, fed, err := lockConv(ctx, tx, convID)
		if err != nil {
			return err
		}
		role, ok, err := memberRole(ctx, tx, convID, me.ID)
		if err != nil {
			return err
		} else if !ok {
			return herr.NotFoundf("no such conversation")
		}
		changed := false
		if up.Title != nil {
			if typ != "group" {
				return herr.BadRequestf("only groups have titles")
			}
			if _, err := tx.Exec(ctx, `UPDATE conversations SET title=$2 WHERE id=$1`, convID, title); err != nil {
				return err
			}
			changed = true
		}
		if up.Federation != nil && *up.Federation != fed {
			to := *up.Federation
			switch {
			case role != "owner":
				return herr.Forbiddenf("only an owner can change federation")
			case typ != "group":
				return herr.BadRequestf("only groups can change federation")
			case to == FedOn && s.Domain == "":
				return herr.New(herr.FederationNoDomain, "this server has no domain yet; its administrator must set one before a conversation can be opened to federation")
			case to == FedOn:
			case to == FedLocked && fed == FedOn:
				// Locking removes every remote member (spec §6.3), below.
			case to == FedOff:
				return herr.BadRequestf("a conversation opened to federation can't go back to off; lock it instead")
			default:
				return herr.BadRequestf("federation must be on or locked")
			}
			if _, err := tx.Exec(ctx, `UPDATE conversations SET federation=$2 WHERE id=$1`, convID, to); err != nil {
				return err
			}
			if to == FedLocked {
				if err := s.removeRemoteMembers(ctx, tx, convID, s.addr(me.Addr, to)); err != nil {
					return err
				}
			}
			changed = true
		}
		if up.FederationPeers != nil {
			switch {
			case *up.FederationPeers != FedPeersPaired && *up.FederationPeers != FedPeersAny:
				return herr.BadRequestf(`federation_peers is "paired" or "any"`)
			case role != "owner":
				return herr.Forbiddenf("only an owner can change which servers may join")
			}
			tag, err := tx.Exec(ctx, `UPDATE conversations SET federation_peers=$2 WHERE id=$1 AND federation_peers <> $2`, convID, *up.FederationPeers)
			if err != nil {
				return err
			}
			changed = changed || tag.RowsAffected() > 0
		}
		if up.History != nil {
			switch {
			case *up.History != HistoryJoined && *up.History != HistoryShared:
				return herr.BadRequestf("history must be joined or shared")
			case role != "owner":
				return herr.Forbiddenf("only an owner can change history")
			case typ != "group":
				return herr.BadRequestf("only groups have a history setting")
			}
			tag, err := tx.Exec(ctx, `UPDATE conversations SET history=$2 WHERE id=$1 AND history <> $2`, convID, *up.History)
			if err != nil {
				return err
			}
			changed = changed || tag.RowsAffected() > 0
		}
		if c, err = s.getConversation(ctx, tx, me.ID, convID); err != nil {
			return err
		}
		if changed {
			seq, err = appendEvent(ctx, tx, &convID, nil, "conv.updated", c)
		}
		return err
	})
	return c, seq, err
}

// lockConv takes the conversation row lock (always before event_seq) and
// returns its type and federation state. FOR NO KEY UPDATE, not FOR UPDATE:
// every event insert takes a foreign-key KEY SHARE lock on the conversation
// row after taking event_seq, and FOR UPDATE would block it and deadlock.
func lockConv(ctx context.Context, tx pgx.Tx, convID string) (string, string, error) {
	var typ, fed string
	err := tx.QueryRow(ctx, `SELECT type, federation FROM conversations WHERE id=$1 FOR NO KEY UPDATE`, convID).Scan(&typ, &fed)
	if errors.Is(err, pgx.ErrNoRows) {
		return "", "", herr.NotFoundf("no such conversation")
	}
	return typ, fed, err
}

type memberChange struct {
	Addr string `json:"addr"`
	By   string `json:"by"`
}

// memberAdded carries the new member, so clients needn't refetch.
type memberAdded struct {
	Addr        string `json:"addr"`
	By          string `json:"by"`
	DisplayName string `json:"display_name"`
	Role        string `json:"role"`
	// A bot's kind, reads and reaches, so apps can say what it takes (spec §11.3).
	Kind string   `json:"kind,omitempty"`
	Bot  *BotInfo `json:"bot,omitempty"`
}

// AddMember adds someone to a group. Any member may add. The new member sees
// events (and history) from this point on.
func (s *Store) AddMember(ctx context.Context, me User, convID, addr string) (*Conversation, int64, error) {
	var seq int64
	err := s.inTx(ctx, func(tx pgx.Tx) error {
		typ, fed, err := lockConv(ctx, tx, convID)
		if err != nil {
			return err
		}
		if _, ok, err := memberRole(ctx, tx, convID, me.ID); err != nil {
			return err
		} else if !ok {
			return herr.NotFoundf("no such conversation")
		}
		if typ != "group" {
			return herr.BadRequestf("members can only be added to groups")
		}
		byLP, lps, err := s.userIDsByAddr(ctx, tx, []string{addr})
		if err != nil {
			return err
		}
		lp := lps[0]
		uid := byLP[lp]
		adder, err := s.party(ctx, tx, me.ID)
		if err != nil {
			return err
		}
		// Someone outside the household (spec §6.10, §6.11): an account they
		// can't reach answers exactly like one that doesn't exist, and
		// nothing is written. Bridged people, bots and disabled accounts
		// are no one to another server.
		outside := !adder.local()
		missing := herr.NotFoundf("no such user: " + lp)
		target, err := s.party(ctx, tx, uid)
		if err != nil {
			return err
		}
		if adder.domain != "" && target.domain == "" {
			var disabled bool
			if err := tx.QueryRow(ctx, `SELECT disabled_at IS NOT NULL FROM users WHERE id=$1`, uid).Scan(&disabled); err != nil {
				return err
			}
			if target.kind != "person" || disabled {
				return missing
			}
		}
		if err := s.checkBotJoin(ctx, tx, convID, me.ID, uid); err != nil { // spec §11.3
			return err
		}
		// Someone held here (spec §6.10): a household member adding them ends
		// the hold; anyone else changes nothing.
		var hold *string
		if err := tx.QueryRow(ctx, `SELECT hold FROM members WHERE conv_id=$1 AND user_id=$2 AND left_seq IS NULL AND hold IS NOT NULL`,
			convID, uid).Scan(&hold); err != nil && !errors.Is(err, pgx.ErrNoRows) {
			return err
		}
		if hold != nil {
			if outside {
				if *hold == HoldRefused {
					return missing
				}
				return nil // pending or declined: the same as a request
			}
			if err := s.checkReachJoin(ctx, tx, convID, uid, false, me.ID); err != nil {
				return err
			}
			_, err := s.unholdByHousehold(ctx, tx, convID, uid)
			return err
		}
		if _, ok, err := memberRole(ctx, tx, convID, uid); err != nil {
			return err
		} else if ok {
			return nil // already a member: idempotent
		}
		// The limit is for people: a room on another network has the members it has.
		var count int
		var bridged bool
		if err := tx.QueryRow(ctx, `SELECT count(*), (SELECT u.kind = 'bridged' FROM users u WHERE u.id = $2)
			FROM members mb JOIN users m ON m.id = mb.user_id AND m.kind <> 'bridged' WHERE mb.conv_id=$1 AND mb.left_seq IS NULL`, convID, uid).Scan(&count, &bridged); err != nil {
			return err
		}
		if count+1 > s.Settings().GroupLimit && !bridged {
			return herr.New(herr.GroupSize, "group would exceed the size limit")
		}
		if err := s.checkRemoteMember(ctx, tx, convID, uid, fed); err != nil {
			return err
		}
		if err := s.checkReachJoin(ctx, tx, convID, uid, outside, me.ID); err != nil {
			if outside {
				return answerAs(err, missing)
			}
			return err
		}
		if !outside {
			if err := s.checkNewIDs(ctx, tx, me.ID, []string{uid}); err != nil { // spec §6.15
				return err
			}
		}
		// Someone from another server adding one of ours: their contact
		// rules decide (spec §6.10), before anything is written. A request
		// is held without a trace anyone else can see.
		if outside && target.local() {
			h, err := s.holdFor(ctx, tx, convID, uid, me.ID)
			if err != nil {
				return err
			}
			switch h {
			case HoldRefused:
				return missing
			case HoldRequest:
				return s.addHeld(ctx, tx, convID, uid, me.ID)
			}
		}
		tierBefore, err := s.tierOf(ctx, tx, convID)
		if err != nil {
			return err
		}
		var name string
		if err := tx.QueryRow(ctx, `SELECT display_name FROM users WHERE id=$1`, uid).Scan(&name); err != nil {
			return err
		}
		added := memberAdded{Addr: s.addr(lp, fed), By: s.addr(me.Addr, fed), DisplayName: name, Role: "member"}
		if b := s.BotOf(uid); b != nil {
			added.Kind, added.Bot = "bot", b.Info()
		}
		if seq, err = appendEvent(ctx, tx, &convID, nil, "member.added", added); err != nil {
			return err
		}
		if _, err = tx.Exec(ctx, `INSERT INTO members (conv_id, user_id, role, joined_seq, read_n)
			SELECT $1, $2, 'member', $3, last_n FROM conversations WHERE id=$1`, convID, uid, seq); err != nil {
			return err
		}
		// External links serve the household (spec §6.11).
		if err := s.checkRelay(ctx, tx, convID, outside, missing.Message); err != nil {
			return err
		}
		if err := s.approveGroupOf(ctx, tx, convID, me.ID, []string{uid}); err != nil {
			return err
		}
		return s.tierEvent(ctx, tx, convID, tierBefore)
	})
	if err != nil {
		return nil, 0, err
	}
	c, err := s.GetConversation(ctx, me.ID, convID)
	return c, seq, err
}

// RemoveMember removes someone from a group: an owner may remove anyone, and
// anyone may remove themselves. member.removed is the last event they see.
// It returns the removed user's ID, and a nil conversation if they removed themselves.
func (s *Store) RemoveMember(ctx context.Context, me User, convID, addr string) (*Conversation, string, int64, error) {
	var seq int64
	var uid string
	err := s.inTx(ctx, func(tx pgx.Tx) error {
		typ, fed, err := lockConv(ctx, tx, convID)
		if err != nil {
			return err
		}
		role, ok, err := memberRole(ctx, tx, convID, me.ID)
		if err != nil {
			return err
		} else if !ok {
			return herr.NotFoundf("no such conversation")
		}
		if typ != "group" {
			return herr.BadRequestf("members can only be removed from groups")
		}
		// Looked for among the members only: the answer says nothing about
		// whom others here know (spec §6.10).
		lp, err := s.memberByAddr(ctx, tx, convID, addr, &uid)
		if err != nil {
			return err
		}
		if uid != me.ID && role != "owner" {
			return herr.Forbiddenf("only an owner can remove other members")
		}
		if uid == "" {
			return herr.NotFoundf("not a member")
		}
		tierBefore, err := s.tierOf(ctx, tx, convID)
		if err != nil {
			return err
		}
		if seq, err = appendEvent(ctx, tx, &convID, nil, "member.removed",
			memberChange{Addr: s.addr(lp, fed), By: s.addr(me.Addr, fed)}); err != nil {
			return err
		}
		if _, err = tx.Exec(ctx, `UPDATE members SET left_seq=$3 WHERE conv_id=$1 AND user_id=$2 AND left_seq IS NULL`, convID, uid, seq); err != nil {
			return err
		}
		// A bot leaving takes its webhooks there with it (spec §11.9).
		if _, err = tx.Exec(ctx, `DELETE FROM bot_webhooks WHERE conv_id=$1 AND bot_id=$2`, convID, uid); err != nil {
			return err
		}
		// The last owner from this server can't leave people from outside
		// on their own (spec §6.11).
		if ok, err := s.ExternalRelayAllowed(ctx, tx, convID); err != nil {
			return err
		} else if !ok {
			return ErrRelay("people from other servers or networks are in this group, and it needs an owner from this server: " +
				"lock the group or remove them first")
		}
		if promoted, err := s.keepOwner(ctx, tx, convID); err != nil {
			return err
		} else if promoted {
			c, err := s.convSnapshot(ctx, tx, convID)
			if err != nil {
				return err
			}
			_, err = appendEvent(ctx, tx, &convID, nil, "conv.updated", c)
			return err
		}
		return s.tierEvent(ctx, tx, convID, tierBefore)
	})
	if err != nil {
		return nil, "", 0, err
	}
	s.unpause(ctx, convID) // a child's guardians may have been waiting on them
	if uid == me.ID {
		return nil, uid, seq, nil
	}
	c, err := s.GetConversation(ctx, me.ID, convID)
	return c, uid, seq, err
}

// memberByAddr finds a current member by address: their row key, and their
// id in uid ("" when no member has that address).
func (s *Store) memberByAddr(ctx context.Context, q querier, convID, addr string, uid *string) (string, error) {
	*uid = ""
	keys := []string{}
	if lp, ok := s.localpartOf(addr); ok {
		keys = append(keys, lp)
	} else if r, ok := s.ParseRemote(addr); ok {
		keys = append(keys, r.Key)
		if r.Network == NetworkHFCP && !r.Explicit { // else whom the XMPP fallback reached, as when adding
			keys = append(keys, remoteKey(NetworkXMPP, r.Key))
		}
	}
	var lp string
	err := q.QueryRow(ctx, `SELECT u.localpart, u.id FROM members m JOIN users u ON u.id = m.user_id
		WHERE m.conv_id=$1 AND m.left_seq IS NULL AND m.hold IS NULL AND u.localpart = ANY($2) ORDER BY u.localpart LIKE 'xmpp:%' LIMIT 1`,
		convID, keys).Scan(&lp, uid)
	if errors.Is(err, pgx.ErrNoRows) {
		return "", nil
	}
	return lp, err
}

// keepOwner makes the person from this server who has been in a group the
// longest its owner when the last owner has left it (spec §6.4): otherwise
// nobody could ever remove someone or change it again. A bridge's portal
// is the bridge's to look after.
func (s *Store) keepOwner(ctx context.Context, tx pgx.Tx, convID string) (bool, error) {
	tag, err := tx.Exec(ctx, `UPDATE members SET role='owner' WHERE conv_id=$1 AND left_seq IS NULL AND user_id = (
			SELECT mb.user_id FROM members mb JOIN users u ON u.id = mb.user_id
			WHERE mb.conv_id=$1 AND mb.left_seq IS NULL AND mb.hold IS NULL AND u.kind = 'person' AND u.domain IS NULL AND u.disabled_at IS NULL
			ORDER BY mb.joined_seq, u.localpart LIMIT 1)
		AND NOT EXISTS (SELECT 1 FROM members WHERE conv_id=$1 AND left_seq IS NULL AND role='owner')
		AND EXISTS (SELECT 1 FROM conversations WHERE id=$1 AND bridge_id IS NULL AND host IS NULL)`, convID)
	return tag.RowsAffected() > 0, err
}

// MemberIDs returns the user IDs of a conversation's current members, plus
// the own user of its portal's bridge, so that feed wakes too (spec §10.2).
func (s *Store) MemberIDs(ctx context.Context, convID string) ([]string, error) {
	rows, err := s.Pool.Query(ctx, `SELECT user_id FROM members WHERE conv_id=$1 AND left_seq IS NULL
		UNION SELECT b.user_id FROM bridges b WHERE b.deleted_at IS NULL
			AND b.id = (SELECT bridge_id FROM conversations WHERE id=$1)`, convID)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, pgx.RowTo[string])
}

// convFed returns a conversation's federation state.
func convFed(ctx context.Context, q querier, convID string) (string, error) {
	var fed string
	err := q.QueryRow(ctx, `SELECT federation FROM conversations WHERE id=$1`, convID).Scan(&fed)
	return fed, err
}
