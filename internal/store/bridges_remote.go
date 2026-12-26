// SPDX-License-Identifier: AGPL-3.0-or-later

package store

// Bridges profile (spec §10.4) additions: portals that answer a remote
// invitation (held as requests, §6.10), remote IDs of household messages,
// and deletes a remote network's moderator made.

import (
	"context"
	"errors"

	"github.com/jackc/pgx/v5"

	"homewren/internal/herr"
)

// portalInviter checks invited_by: a bridged user of this bridge among the
// portal's members. It returns their user id ("" when not given).
func (s *Store) portalInviter(ctx context.Context, b *Bridge, invitedBy string, members map[string]User) (string, error) {
	if invitedBy == "" {
		return "", nil
	}
	u, person, err := s.ActAsTarget(ctx, b, invitedBy)
	if err != nil || person || u.ID == b.UserID {
		return "", herr.BadRequestf("invited_by is one of the bridge's users")
	}
	if _, ok := members[u.ID]; !ok {
		return "", herr.BadRequestf("invited_by must be one of the portal's members")
	}
	return u.ID, nil
}

// holdInvitedOwner applies the owner's contact rules (§6.10) to a portal
// that answers a remote invitation: allowed, the portal is ordinary; a
// request, the owner's membership is held in their Requests until they
// accept (request.new); refused, nothing is created (reach.denied).
func (s *Store) holdInvitedOwner(ctx context.Context, tx pgx.Tx, convID, ownerID, inviterID string) error {
	if inviterID == "" {
		return nil
	}
	hold, err := s.holdFor(ctx, tx, convID, ownerID, inviterID)
	if err != nil {
		return err
	}
	switch hold {
	case "":
		return nil
	case HoldRequest:
		return s.setHold(ctx, tx, convID, ownerID, HoldRequest, inviterID)
	}
	return ErrReach(displayOf(ctx, tx, ownerID) + " doesn't accept new chats from this person")
}

// portalView is a portal as its bridge sees it, with request "pending" (or
// "declined") while the owner's membership is held (§10.4).
func (s *Store) portalView(ctx context.Context, b *Bridge, convID string) (*Conversation, error) {
	var hold *string
	err := s.Pool.QueryRow(ctx, `SELECT hold FROM members WHERE conv_id=$1 AND role='owner' AND left_seq IS NULL AND hold IN ('request','declined')
		ORDER BY joined_seq LIMIT 1`, convID).Scan(&hold)
	if err != nil && !errors.Is(err, pgx.ErrNoRows) {
		return nil, err
	}
	if hold != nil && *hold == HoldDeclined {
		// The owner declined it: the bridge sees nothing of it but that,
		// so it doesn't ask again (§10.4).
		var typ string
		if err := s.Pool.QueryRow(ctx, `SELECT type FROM conversations WHERE id=$1`, convID).Scan(&typ); err != nil {
			return nil, err
		}
		return &Conversation{ID: convID, Type: typ, Request: "declined"}, nil
	}
	c, err := s.GetConversation(ctx, b.UserID, convID)
	if err != nil {
		return nil, err
	}
	if hold != nil {
		c.Request = "pending"
		if *hold == HoldDeclined {
			c.Request = "declined"
		}
	}
	return c, nil
}

// portalAnswered tells a portal's bridge that a person accepted or declined
// the request it held for them: bridge.request {conv, addr, accepted},
// user-scoped to the bridge (§10.4). Other conversations: nothing.
func (s *Store) portalAnswered(ctx context.Context, tx pgx.Tx, convID, userID string, accepted bool) error {
	var bridgeID *string
	if err := tx.QueryRow(ctx, `SELECT bridge_id FROM conversations WHERE id=$1`, convID).Scan(&bridgeID); err != nil || bridgeID == nil {
		return err
	}
	b := s.BridgeByID(*bridgeID)
	if b == nil || b.Deleted {
		return nil
	}
	var addr string
	if err := tx.QueryRow(ctx, `SELECT localpart FROM users WHERE id=$1`, userID).Scan(&addr); err != nil {
		return err
	}
	bu := b.UserID
	_, err := appendEvent(ctx, tx, nil, &bu, "bridge.request", struct {
		Conv     string `json:"conv"`
		Addr     string `json:"addr"`
		Accepted bool   `json:"accepted"`
	}{convID, addr, accepted})
	return err
}

// setMessageRemote records the remote ID a household message got on the
// bridge's network. The same ID again is a no-op; another ID for the
// message, a bridged message (it has origin.remote_id), or an ID another
// message has is conflict.txn.
func (s *Store) setMessageRemote(ctx context.Context, tx pgx.Tx, b *Bridge, convID, msgID, remoteID string) error {
	if remoteID == "" {
		return nil
	}
	var taken bool
	if err := tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM messages WHERE id=$1 AND origin IS NOT NULL)
		OR EXISTS (SELECT 1 FROM messages WHERE conv_id=$2 AND origin->>'remote_id' = $3)
		OR EXISTS (SELECT 1 FROM message_remotes WHERE bridge_id=$4 AND conv_id=$2 AND remote_id=$3 AND message_id <> $1)
		OR EXISTS (SELECT 1 FROM message_remotes WHERE bridge_id=$4 AND message_id=$1 AND remote_id <> $3)`,
		msgID, convID, remoteID, b.ID).Scan(&taken); err != nil {
		return err
	}
	if taken {
		return herr.New(herr.ConflictTxn, "that remote_id doesn't fit this message: it has another, came from the remote network, or another message has it")
	}
	_, err := tx.Exec(ctx, `INSERT INTO message_remotes (message_id, bridge_id, conv_id, remote_id) VALUES ($1, $2, $3, $4) ON CONFLICT DO NOTHING`,
		msgID, b.ID, convID, remoteID)
	return err
}

// BridgeDelete is a bridge deleting, as itself, a message one of its
// bridged users sent in one of its portals: the remote network removed it,
// as when a Matrix moderator redacts someone's message (§10.4).
func (s *Store) BridgeDelete(ctx context.Context, b *Bridge, msgID string) (*Message, int64, error) {
	var seq int64
	err := s.inTx(ctx, func(tx pgx.Tx) error {
		var conv string
		var deleted, ok bool
		err := tx.QueryRow(ctx, `SELECT m.conv_id, m.deleted, coalesce(c.bridge_id = $2 AND u.kind = 'bridged', false)
			FROM messages m JOIN conversations c ON c.id = m.conv_id JOIN users u ON u.id = m.sender_id
			WHERE m.id = $1 FOR NO KEY UPDATE OF m`, msgID, b.ID).Scan(&conv, &deleted, &ok)
		if errors.Is(err, pgx.ErrNoRows) {
			return herr.NotFoundf("no such message")
		}
		if err != nil {
			return err
		}
		if !ok {
			return herr.Forbiddenf("a bridge deletes as itself only its bridged users' messages in its own portals")
		}
		if deleted {
			return nil
		}
		seq, err = purgeMessage(ctx, tx, conv, msgID)
		return err
	})
	if err != nil {
		return nil, 0, err
	}
	m, err := s.Message(ctx, b.UserID, msgID)
	return m, seq, err
}
