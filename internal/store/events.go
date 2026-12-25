// SPDX-License-Identifier: AGPL-3.0-or-later

package store

import (
	"context"
	"encoding/json"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
)

// appendEvent is the only way events are written. Call it as the last locking
// statement of a transaction: the UPDATE on event_seq holds a row lock until
// commit, so events commit in seq order and no client cursor can skip one.
func appendEvent(ctx context.Context, tx pgx.Tx, convID, userID *string, typ string, data any) (int64, error) {
	raw, err := json.Marshal(data)
	if err != nil {
		return 0, err
	}
	var seq int64
	if err := tx.QueryRow(ctx, `UPDATE event_seq SET v = v + 1 RETURNING v`).Scan(&seq); err != nil {
		return 0, err
	}
	_, err = tx.Exec(ctx, `INSERT INTO events (seq, conv_id, user_id, type, data) VALUES ($1, $2, $3, $4, $5)`,
		seq, convID, userID, typ, raw)
	return seq, err
}

// msgRef is the stored data of msg.* events: just the id.
type msgRef struct {
	ID string `json:"id"`
}

// visibleEvent: the viewer ($1) was a member when the event was written. A
// bridge's own user also sees its portals' events while its owner is in
// them (spec §10.2).
// An event with both a conversation and a user is private to that user
// (accepting a request, leaving a replica locally). Held members (spec
// §6.10) see nothing of the conversation.
const visibleEvent = `(e.user_id = $1 OR (e.user_id IS NULL AND EXISTS (SELECT 1 FROM members mb
	WHERE mb.conv_id = e.conv_id AND mb.user_id = $1 AND mb.hold IS NULL
	  AND e.seq >= mb.joined_seq AND (mb.left_seq IS NULL OR e.seq <= mb.left_seq)))
	OR (e.user_id IS NULL AND ` + bridgeSeesEvent + `))`

// visibleEventCarrier is visibleEvent for a bridge: of calls it sees only
// the ones it carries, wherever they are (spec §10.11).
const visibleEventCarrier = `((e.type NOT LIKE 'call.%' AND ` + visibleEvent + `)
	OR (e.type LIKE 'call.%' AND EXISTS (SELECT 1 FROM calls k JOIN bridges kb ON kb.id = k.bridge_id
		WHERE kb.user_id = $1 AND kb.deleted_at IS NULL AND k.id = e.data->>'id')))`

// readableMsg holds back an edit or deletion of a message the viewer can't
// read (spec §6.4): the event is filled in with the whole message, and it may
// be from before they joined.
const readableMsg = `(e.type NOT IN ('msg.edited', 'msg.deleted') OR EXISTS (SELECT 1 FROM messages m
	WHERE m.id = e.data->>'id' AND ` + visibleMsg + `))`

// EventsAfter returns up to limit events visible to the viewer with seq > after,
// with msg.* events filled in with each message's current state.
func (s *Store) EventsAfter(ctx context.Context, viewerID string, after int64, limit int) ([]Event, error) {
	vis, bot := visibleEvent, s.BotOf(viewerID) != nil
	if bot {
		vis = visibleEventBot // a bot reads only what concerns it (spec §11.2)
	}
	if s.BridgeOfUser(viewerID) != nil {
		vis = visibleEventCarrier
	}
	var evs []Event
	for {
		rows, err := s.Pool.Query(ctx, `SELECT e.seq, e.type, e.conv_id, e.created_at, e.data FROM events e
			WHERE e.seq > $2 AND `+vis+` AND `+readableMsg+` ORDER BY e.seq LIMIT $3`, viewerID, after, limit)
		if err != nil {
			return nil, err
		}
		batch, err := pgx.CollectRows(rows, func(r pgx.CollectableRow) (Event, error) {
			var e Event
			err := r.Scan(&e.Seq, &e.Type, &e.Conv, &e.At, &e.Data)
			e.At = e.At.UTC()
			return e, err
		})
		if err != nil {
			return nil, err
		}
		full := len(batch) == limit
		last := after
		if len(batch) > 0 {
			last = batch[len(batch)-1].Seq
		}
		if evs, err = s.relayFilter(ctx, viewerID, batch); err != nil {
			return nil, err
		}
		// A whole batch an external link may not see: look further, so its
		// cursor never sticks behind them.
		if len(evs) > 0 || !full {
			break
		}
		after = last
	}
	if bot {
		if err := s.hydrateInteractions(ctx, s.Pool, evs); err != nil {
			return nil, err
		}
	}
	if b := s.BridgeOfUser(viewerID); b != nil {
		if err := s.withoutNumbers(ctx, s.Pool, b, evs); err != nil {
			return nil, err
		}
	}
	return evs, s.hydrate(ctx, s.Pool, viewerID, evs)
}

// relayFilter keeps external links' feeds to what they may relay (spec
// §6.11): a bridge (or component) sees nothing of a conversation without a
// local owner or hosted elsewhere, and a bot that reaches other hosts only
// conversations hosted here that a local person owns.
func (s *Store) relayFilter(ctx context.Context, viewerID string, evs []Event) ([]Event, error) {
	bridge, bot := s.BridgeOfUser(viewerID), s.BotOf(viewerID)
	if bridge == nil && (bot == nil || bot.User.Bot == nil || len(bot.User.Bot.Reaches) == 0) {
		return evs, nil
	}
	ok := map[string]bool{}
	out := evs[:0]
	for _, e := range evs {
		if e.Conv != nil {
			v, seen := ok[*e.Conv]
			if !seen {
				var err error
				if bridge != nil {
					v, err = s.ExternalRelayAllowed(ctx, s.Pool, *e.Conv)
				} else {
					v, err = s.botMayAct(ctx, s.Pool, bot, *e.Conv)
				}
				if err != nil {
					return nil, err
				}
				ok[*e.Conv] = v
			}
			if !v {
				continue
			}
		}
		out = append(out, e)
	}
	return out, nil
}

// hydrate replaces {"id"} in msg.* events with the message's current state.
func (s *Store) hydrate(ctx context.Context, q querier, viewerID string, evs []Event) error {
	var want []string
	for _, e := range evs {
		if strings.HasPrefix(e.Type, "msg.") {
			var ref msgRef
			if json.Unmarshal(e.Data, &ref) == nil && ref.ID != "" {
				want = append(want, ref.ID)
			}
		}
	}
	if len(want) == 0 {
		return nil
	}
	msgs, err := s.loadMessages(ctx, q, viewerID, want)
	if err != nil {
		return err
	}
	for i, e := range evs {
		if !strings.HasPrefix(e.Type, "msg.") {
			continue
		}
		var ref msgRef
		if json.Unmarshal(e.Data, &ref) != nil {
			continue
		}
		if m, ok := msgs[ref.ID]; ok {
			if evs[i].Data, err = json.Marshal(m); err != nil {
				return err
			}
		}
	}
	return nil
}

// SyncResult is the body of GET /v1/sync.
type SyncResult struct {
	Seq           int64                 `json:"seq"`
	Now           time.Time             `json:"now"` // the server's clock, which the times in here are by
	Conversations []Conversation        `json:"conversations"`
	Messages      map[string][]*Message `json:"messages"`
	Calls         []*Call               `json:"calls"` // calls in progress (ringing or active), so a client loading mid-ring can ring
}

// Sync reads a consistent snapshot: the current seq, the viewer's conversations
// and the latest page of each. Because events commit in seq order, everything
// at or below seq is in the snapshot, and the client follows /v1/events from it.
func (s *Store) Sync(ctx context.Context, viewerID string, perConv int) (*SyncResult, error) {
	tx, err := s.Pool.BeginTx(ctx, pgx.TxOptions{IsoLevel: pgx.RepeatableRead, AccessMode: pgx.ReadOnly})
	if err != nil {
		return nil, err
	}
	defer tx.Rollback(ctx)
	res := &SyncResult{Now: time.Now().UTC(), Messages: map[string][]*Message{}}
	if err := tx.QueryRow(ctx, `SELECT v FROM event_seq`).Scan(&res.Seq); err != nil {
		return nil, err
	}
	if res.Conversations, err = s.listConversations(ctx, tx, viewerID); err != nil {
		return nil, err
	}
	for _, c := range res.Conversations {
		msgs, _, err := s.history(ctx, tx, viewerID, c.ID, 0, perConv)
		if err != nil {
			return nil, err
		}
		res.Messages[c.ID] = msgs
	}
	if res.Calls, err = s.liveCallsOf(ctx, tx, viewerID); err != nil {
		return nil, err
	}
	return res, tx.Commit(ctx)
}

// CurrentSeq returns the latest committed seq.
func (s *Store) CurrentSeq(ctx context.Context) (int64, error) {
	var v int64
	err := s.Pool.QueryRow(ctx, `SELECT v FROM event_seq`).Scan(&v)
	return v, err
}
