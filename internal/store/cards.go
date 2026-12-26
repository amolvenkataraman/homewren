// SPDX-License-Identifier: AGPL-3.0-or-later

package store

import (
	"context"
	"encoding/json"
	"reflect"
	"strings"

	"github.com/jackc/pgx/v5"

	"homewren/internal/herr"
)

// Cards (spec §6.5): messages with parts that people change together, each
// kind in a file of its own (cardKinds). What they hold is in messages.card,
// and the server writes the fallback again with every change, so apps and
// servers that don't know the kind show it as text that stays right.

// cardKind is one kind of card, by its message type.
type cardKind struct {
	// start checks what a sender gave and returns the card's first state.
	start func(in *SendInput) (any, error)
	// text is the fallback for a state.
	text func(state []byte) (string, error)
	// serve fills in the message's own field, with addresses as they are
	// shown in a conversation whose federation is fed.
	serve func(s *Store, m *Message, state []byte, fed string) error
	// adopt is the state a conversation's host describes in m; nil when it
	// describes none (an older server).
	adopt func(s *Store, m *Message) (any, error)
	// keeps: a new state still says what the sender asked. Only votes, ticks
	// and items are everyone's to change.
	keeps func(old, now []byte) bool
}

// cardKinds is filled in by each kind's file.
var cardKinds = map[string]cardKind{}

// CardFeatures are the features (spec §2.1) that cards add; each kind's file
// adds its own, here and to FedFeatures.
var CardFeatures []string

func addCard(typ, feature string, k cardKind) {
	cardKinds[typ] = k
	CardFeatures = append(CardFeatures, feature)
	FedFeatures = append(FedFeatures, feature)
}

// newCard is a new message's card and its fallback, or nil for messages that
// aren't cards. The input has been validated.
func newCard(in *SendInput) ([]byte, *string, error) {
	k, ok := cardKinds[in.Type]
	if !ok {
		return nil, in.Fallback, nil
	}
	state, err := k.start(in)
	if err != nil {
		return nil, nil, err
	}
	return k.marshal(state)
}

func (k cardKind) marshal(state any) ([]byte, *string, error) {
	raw, err := json.Marshal(state)
	if err != nil {
		return nil, nil, err
	}
	text, err := k.text(raw)
	return raw, &text, err
}

// adoptCard is the card a host's copy of a message carries, for a replica.
func (s *Store) adoptCard(m *Message) ([]byte, error) {
	k, ok := cardKinds[m.Type]
	if !ok || m.Deleted {
		return nil, nil
	}
	state, err := k.adopt(s, m)
	if err != nil || state == nil {
		return nil, nil // not one we can show: its fallback says what it is
	}
	return json.Marshal(state)
}

// ownCard is a card one of our people sent to a host, and its fallback: as
// they wrote it, with what others did with it at the host since.
func ownCard(in *SendInput, hosts []byte) ([]byte, *string, error) {
	raw, text, err := newCard(in)
	if err != nil || raw == nil || hosts == nil || !cardKinds[in.Type].keeps(raw, hosts) {
		return raw, text, err
	}
	t, err := cardKinds[in.Type].text(hosts)
	return hosts, &t, err
}

// storedAddr is an address in a host's card as cards keep it: bare for this
// server's people, qualified for others. serve turns it back with s.addr.
func (s *Store) storedAddr(addr string) string {
	a := strings.ToLower(strings.TrimSpace(addr))
	if lp, dom, ok := cutLast(a, "@"); ok && s.Domain != "" && dom == s.Domain {
		return lp
	}
	return a
}

// sameCard compares two states, whatever the order of their keys (Postgres
// keeps its own).
func sameCard(a, b []byte) bool {
	var x, y any
	json.Unmarshal(a, &x)
	json.Unmarshal(b, &y)
	return reflect.DeepEqual(x, y)
}

// changeCard changes a card as a current member of its conversation. change
// gets the state, the sender's user id and the member's role, and returns the
// new state, or nil to leave it as it is (seq is then 0: a retry, or nothing
// to do). The message's row lock is held throughout.
func (s *Store) changeCard(ctx context.Context, me User, msgID, typ string, change func(state []byte, sender, role string) (any, error)) (*Message, int64, error) {
	var seq int64
	err := s.inTx(ctx, func(tx pgx.Tx) error {
		conv, sender, is, deleted, role, err := lockMessage(ctx, tx, me.ID, msgID)
		if err != nil {
			return err
		}
		if deleted {
			return herr.BadRequestf("message is deleted")
		}
		var old []byte
		if err := tx.QueryRow(ctx, `SELECT card FROM messages WHERE id=$1`, msgID).Scan(&old); err != nil {
			return err
		}
		if is != typ || old == nil {
			return herr.BadRequestf("that message is not a " + typ)
		}
		if err := s.checkQuiet(ctx, tx, me.ID, conv); err != nil { // spec §6.13
			return err
		}
		state, err := change(old, sender, role)
		if err != nil || state == nil {
			return err
		}
		raw, text, err := cardKinds[typ].marshal(state)
		if err != nil || sameCard(raw, old) {
			return err
		}
		if _, err := tx.Exec(ctx, `UPDATE messages SET card=$2, fallback=$3 WHERE id=$1`, msgID, raw, text); err != nil {
			return err
		}
		seq, err = appendEvent(ctx, tx, &conv, nil, "msg.edited", msgRef{ID: msgID})
		return err
	})
	if err != nil {
		return nil, 0, err
	}
	m, err := s.Message(ctx, me.ID, msgID)
	return m, seq, err
}
