// SPDX-License-Identifier: AGPL-3.0-or-later

package store

// Bridges profile (spec §10.5, §10.6): opening a bridged chat from HFCP
// (net/… in New chat), and who may put bridged people, bridges' own users
// and household members into conversations.

import (
	"context"
	"errors"
	"sync"
	"time"

	"github.com/jackc/pgx/v5"

	"homewren/internal/herr"
	"homewren/internal/ids"
)

// OpenRequest is the data of bridge.open (§10.5): the owner asks their
// bridge to open a chat with target, the text after "<net>/" as typed.
type OpenRequest struct {
	ID        string    `json:"id"`
	Target    string    `json:"target"`
	Addr      string    `json:"addr"`
	By        string    `json:"by"`
	ExpiresAt time.Time `json:"expires_at"`
	// Shared: for someone allowed on one of the bridge's lines, who gets a
	// calls-only chat (§10.11). The bridge answers with an address.
	Shared bool `json:"shared,omitempty"`
}

// OpenAnswer is a bridge's answer to bridge.open: the portal, or an error
// for the person.
type OpenAnswer struct {
	Conv string
	Addr string // instead of Conv, for a shared request
	Err  *herr.Error
}

type openWait struct {
	bridge string
	ch     chan OpenAnswer
}

// opens holds open-chat requests waiting for their bridges, in memory: a
// request lost to a restart is answered bridge.offline.
type opens struct {
	mu      sync.Mutex
	waiting map[string]*openWait
}

// WaitOpen registers request id for bridgeID and returns where its answer
// arrives. DoneOpen forgets it.
func (s *Store) WaitOpen(id, bridgeID string) <-chan OpenAnswer {
	s.opens.mu.Lock()
	defer s.opens.mu.Unlock()
	if s.opens.waiting == nil {
		s.opens.waiting = map[string]*openWait{}
	}
	w := &openWait{bridge: bridgeID, ch: make(chan OpenAnswer, 1)}
	s.opens.waiting[id] = w
	return w.ch
}

func (s *Store) DoneOpen(id string) {
	s.opens.mu.Lock()
	defer s.opens.mu.Unlock()
	delete(s.opens.waiting, id)
}

// OpenWaiting reports whether request id of bridgeID still waits.
func (s *Store) OpenWaiting(id, bridgeID string) bool {
	s.opens.mu.Lock()
	defer s.opens.mu.Unlock()
	w := s.opens.waiting[id]
	return w != nil && w.bridge == bridgeID
}

// AnswerOpen delivers a bridge's answer; false when nothing waits for it
// (unknown, expired, or another bridge's).
func (s *Store) AnswerOpen(id, bridgeID string, a OpenAnswer) bool {
	s.opens.mu.Lock()
	defer s.opens.mu.Unlock()
	w := s.opens.waiting[id]
	if w == nil || w.bridge != bridgeID {
		return false
	}
	delete(s.opens.waiting, id)
	w.ch <- a
	return true
}

// AskBridgeOpen writes bridge.open to the bridge's feed (user-scoped to its
// own user) and returns its seq.
func (s *Store) AskBridgeOpen(ctx context.Context, b *Bridge, req OpenRequest) (int64, error) {
	var seq int64
	err := s.inTx(ctx, func(tx pgx.Tx) error {
		uid := b.UserID
		var err error
		seq, err = appendEvent(ctx, tx, nil, &uid, "bridge.open", req)
		return err
	})
	return seq, err
}

// OpenedPortal checks a bridge's answer to bridge.open: conv must be one of
// its portals with its owner a current, unheld member.
func (s *Store) OpenedPortal(ctx context.Context, b *Bridge, convID string) error {
	if !ids.ValidConv(convID) {
		return herr.BadRequestf("conv is a conversation id")
	}
	ok, err := s.BridgeMayAct(ctx, b, convID, true)
	if err != nil {
		return err
	}
	if !ok {
		return herr.BadRequestf("conv must be one of this bridge's portals, with its owner in it")
	}
	return nil
}

// CheckPeopleInclude applies §10.5 and §10.6 to a person (not a bridge)
// creating a conversation (convID "") or adding to one:
//   - bridged people are put into conversations only by a bridge, in its
//     portals: forbidden;
//   - a bridge's own user exists only for its owner: not_found for anyone
//     else;
//   - in a portal, other household members are added only when the bridge
//     relays them (relays_household).
func (s *Store) CheckPeopleInclude(ctx context.Context, actor User, convID string, addrs []string) error {
	for _, a := range addrs {
		lp, ok := s.localpartOf(a)
		if !ok {
			continue // other servers and networks: the usual rules
		}
		if ids.ValidBridged(lp) { // before looking: whether someone here knows them is their business (§6.10)
			net := NetOf(lp)
			l := NetLabel(net, s.BridgeOfOwner(actor.ID, net))
			return herr.Forbiddenf("People on " + l + " join chats through your " + l + " bridge. Start the chat from New chat by typing " + lp + ".")
		}
		var kind string
		var bridgeID *string
		err := s.Pool.QueryRow(ctx, `SELECT kind, bridge_id FROM users WHERE localpart=$1 AND domain IS NULL`, lp).Scan(&kind, &bridgeID)
		if errors.Is(err, pgx.ErrNoRows) {
			continue
		}
		if err != nil {
			return err
		}
		if kind == "bot" && bridgeID != nil {
			if b := s.BridgeOfUser(s.userIDOf(ctx, lp)); b == nil || b.OwnerID != actor.ID {
				return herr.NotFoundf("no such user: " + lp)
			}
		}
	}
	if convID == "" {
		return nil
	}
	portal, err := s.PortalBridge(ctx, convID)
	if err != nil || portal == "" {
		return err
	}
	b := s.BridgeByID(portal)
	if b == nil || b.RelaysHousehold {
		return nil
	}
	for _, a := range addrs {
		lp, ok := s.localpartOf(a)
		if !ok || ids.IsBridgedForm(lp) {
			continue
		}
		var kind string
		var id string
		if err := s.Pool.QueryRow(ctx, `SELECT id, kind FROM users WHERE localpart=$1 AND domain IS NULL`, lp).Scan(&id, &kind); err != nil {
			continue
		}
		if kind == "person" && id != b.OwnerID {
			return herr.Forbiddenf("The " + b.Name + " bridge doesn't carry other people's messages, so only its owner can be in this chat.")
		}
	}
	return nil
}

// LocalBridged returns addr as a bridged address on this server
// (<net>/<id>, given bare or with this server's domain), or false.
func (s *Store) LocalBridged(addr string) (string, bool) {
	lp, ok := s.localpartOf(addr)
	return lp, ok && ids.ValidBridged(lp)
}

func (s *Store) userIDOf(ctx context.Context, lp string) string {
	var id string
	s.Pool.QueryRow(ctx, `SELECT id FROM users WHERE localpart=$1 AND domain IS NULL`, lp).Scan(&id)
	return id
}

// ExistingDirect returns the direct conversation between a person and a
// user, if there is one the person is a current member of ("" otherwise).
func (s *Store) ExistingDirect(ctx context.Context, me User, addr string) (string, error) {
	lp, ok := s.localpartOf(addr)
	if !ok {
		return "", nil
	}
	var id string
	err := s.Pool.QueryRow(ctx, `SELECT c.id FROM conversations c JOIN users u ON u.localpart=$2 AND u.domain IS NULL
		JOIN members mb ON mb.conv_id = c.id AND mb.user_id = $1 AND mb.left_seq IS NULL AND mb.hold IS NULL
		WHERE c.type='direct' AND c.direct_key = CASE WHEN $1 < u.id THEN $1 || '|' || u.id ELSE u.id || '|' || $1 END`, me.ID, lp).Scan(&id)
	if errors.Is(err, pgx.ErrNoRows) {
		return "", nil
	}
	return id, err
}
