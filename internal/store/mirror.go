// SPDX-License-Identifier: AGPL-3.0-or-later

package store

import (
	"context"
	"errors"
	"slices"
	"strings"

	"github.com/jackc/pgx/v5"
)

// Status sharing outside this server (spec §6.12): who may be told a
// person's status, decided here from the same conversations, contact rules
// and locks everything else uses. internal/mirror does the telling.
//
// The rule: a status leaves only over a connection whose lock is platform
// (yellow) or better, only to someone the person has an accepted
// conversation with, and only while the person's own switch is on.
// Whatever isn't known counts as not allowed.

// Kinds of connection a status can go over.
const (
	ShareHCP    = "hcp"    // people on another HCP server
	ShareXMPP   = "xmpp"   // contacts on another XMPP server
	ShareBridge = "bridge" // the person's own account behind a bridge
)

// ShareConn is one connection to the outside and whether a person's status
// may go over it.
type ShareConn struct {
	Kind   string   `json:"kind"`
	Name   string   `json:"name"`          // the server's domain, or the bridge's name
	Net    string   `json:"net,omitempty"` // a bridge's network
	Level  string   `json:"level"`         // the connection's lock
	Shared bool     `json:"shared"`
	Why    string   `json:"why,omitempty"` // why not, in a sentence
	ID     string   `json:"-"`             // the domain, or the bridge id
	To     []string `json:"-"`             // hcp, xmpp: who on that server may be told (user@domain)
}

// Sharing is GET /me/status-sharing.
type Sharing struct {
	Enabled     bool        `json:"enabled"`
	Connections []ShareConn `json:"connections"`
}

// shareable: yellow or better.
func shareable(level string) bool {
	r, ok := levelRank[level]
	return ok && r <= levelRank[LevelPlatform]
}

const (
	whyOff  = "You turned sharing off."
	whyLock = "Its lock is worse than yellow."
	whyChat = "A chat there has a lock worse than yellow, and this network shows your status to everyone you share a chat with."
)

// StatusSharing works out where a person's status may go now.
func (s *Store) StatusSharing(ctx context.Context, userID string) (*Sharing, error) {
	out := &Sharing{Connections: []ShareConn{}}
	var person bool
	err := s.Pool.QueryRow(ctx, `SELECT share_status, kind = 'person' AND domain IS NULL AND disabled_at IS NULL FROM users WHERE id=$1`, userID).
		Scan(&out.Enabled, &person)
	if errors.Is(err, pgx.ErrNoRows) || (err == nil && !person) {
		out.Enabled = false
		return out, nil
	}
	if err != nil {
		return nil, err
	}
	// The person's accepted conversations with anyone outside, and the
	// remote people in them who aren't held there either.
	rows, err := s.Pool.Query(ctx, `SELECT me.conv_id, coalesce(array_agg(u.id) FILTER (WHERE u.id IS NOT NULL), '{}'), coalesce(c.bridge_id, '')
		FROM members me JOIN conversations c ON c.id = me.conv_id
		LEFT JOIN members o ON o.conv_id = me.conv_id AND o.left_seq IS NULL AND o.hold IS NULL
		LEFT JOIN users u ON u.id = o.user_id AND u.domain IS NOT NULL
		WHERE me.user_id = $1 AND me.left_seq IS NULL AND me.hold IS NULL
		GROUP BY me.conv_id, c.bridge_id
		HAVING c.bridge_id IS NOT NULL OR count(u.id) > 0`, userID)
	if err != nil {
		return nil, err
	}
	type row struct {
		conv   string
		remote []string
		bridge string
	}
	convs, err := pgx.CollectRows(rows, func(r pgx.CollectableRow) (row, error) {
		var c row
		err := r.Scan(&c.conv, &c.remote, &c.bridge)
		return c, err
	})
	if err != nil {
		return nil, err
	}

	servers := map[string]*ShareConn{} // by kind|domain
	allowed := map[string]bool{}       // remote user id → their contact rules' answer
	portalBad := map[string]bool{}     // bridge id → a portal's lock (or what it reports) rules it out
	for _, r := range convs {
		c, err := s.convSnapshot(ctx, s.Pool, r.conv)
		if err != nil {
			return nil, err
		}
		ok := shareable(c.Security.Level)
		if b := s.BridgeByID(r.bridge); b != nil {
			// A federated network's portal that hasn't named its servers yet
			// could be with anyone.
			if !ok || (b.Federated && len(c.servers) == 0) {
				portalBad[r.bridge] = true
			}
		}
		if len(r.remote) == 0 {
			continue
		}
		urows, err := s.Pool.Query(ctx, `SELECT u.id, u.localpart, coalesce(p.status, ''), `+remoteCols+`
			FROM users u `+remoteJoin+` WHERE u.id = ANY($1) ORDER BY u.localpart`, r.remote)
		if err != nil {
			return nil, err
		}
		type person struct {
			id, addr, status string
			remote           *remoteOf
		}
		people, err := pgx.CollectRows(urows, func(r pgx.CollectableRow) (person, error) {
			var p person
			var rs remoteScan
			err := r.Scan(append([]any{&p.id, &p.addr, &p.status}, rs.dest()...)...)
			p.remote = rs.remote()
			return p, err
		})
		if err != nil {
			return nil, err
		}
		for _, p := range people {
			if p.remote == nil {
				continue
			}
			kind := ShareHCP
			if p.remote.network != NetworkHCP {
				// XMPP presence goes to contacts: people in a direct chat.
				if p.remote.network != NetworkXMPP || c.Type != "direct" {
					continue
				}
				kind = ShareXMPP
			}
			key := kind + "|" + p.remote.domain
			sc := servers[key]
			if sc == nil {
				sc = &ShareConn{Kind: kind, Name: p.remote.domain, ID: p.remote.domain, Level: party(p.remote).Level}
				servers[key] = sc
			}
			if !ok || !shareable(sc.Level) {
				continue // this chat never makes the status go anywhere
			}
			if kind == ShareHCP && (!p.remote.peer || p.status != "paired" || !slices.Contains(p.remote.features, FeatPresence)) {
				continue
			}
			yes, seen := allowed[p.id]
			if !seen {
				d, err := s.Decide(ctx, userID, p.id)
				if err != nil {
					return nil, err
				}
				yes = d == Allow
				allowed[p.id] = yes
			}
			if a := StripScheme(p.addr); yes && !slices.Contains(sc.To, a) {
				sc.To = append(sc.To, a)
			}
		}
	}
	for _, sc := range servers {
		sc.Shared = out.Enabled && len(sc.To) > 0
		switch {
		case !shareable(sc.Level):
			sc.Why = whyLock
		case !out.Enabled:
			sc.Why = whyOff
		case len(sc.To) == 0:
			sc.Why = "No one there can be told: the server doesn't take statuses, or your chats' locks or contact rules don't allow it."
		}
		if !sc.Shared {
			sc.To = nil
		}
		slices.Sort(sc.To)
		out.Connections = append(out.Connections, *sc)
	}
	reach, err := s.UserReach(ctx, userID)
	if err != nil {
		return nil, err
	}
	for _, b := range s.BridgesOf(userID) {
		sc := ShareConn{Kind: ShareBridge, Name: b.Name, Net: b.Net, ID: b.ID, Level: b.NewPortalLevel()}
		switch {
		case !shareable(sc.Level):
			sc.Why = whyLock
		case !b.Usable() || reach != ReachOpen:
			sc.Why = "The bridge isn't running."
		case portalBad[b.ID]:
			sc.Why = whyChat
		case !out.Enabled:
			sc.Why = whyOff
		default:
			sc.Shared = true
		}
		out.Connections = append(out.Connections, sc)
	}
	slices.SortFunc(out.Connections, func(a, b ShareConn) int {
		return strings.Compare(a.Kind+"|"+a.Name+"|"+a.ID, b.Kind+"|"+b.Name+"|"+b.ID)
	})
	return out, nil
}

// SetShareStatus is a person's switch.
func (s *Store) SetShareStatus(ctx context.Context, userID string, on bool) error {
	_, err := s.Pool.Exec(ctx, `UPDATE users SET share_status=$2 WHERE id=$1`, userID, on)
	s.shareChanged()
	return err
}

// PeopleWithOutside lists this server's people with an accepted direct chat
// with an XMPP contact elsewhere (told "offline" once after a restart).
func (s *Store) PeopleWithOutside(ctx context.Context) ([]User, error) {
	rows, err := s.Pool.Query(ctx, `SELECT DISTINCT u.id, u.localpart FROM users u
		JOIN members me ON me.user_id = u.id AND me.left_seq IS NULL AND me.hold IS NULL
		JOIN conversations c ON c.id = me.conv_id AND c.type = 'direct'
		JOIN members o ON o.conv_id = c.id AND o.left_seq IS NULL AND o.user_id <> u.id
		JOIN users ou ON ou.id = o.user_id AND ou.network = 'xmpp'
		WHERE u.kind = 'person' AND u.domain IS NULL AND u.disabled_at IS NULL AND u.share_status`)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, func(r pgx.CollectableRow) (User, error) {
		var u User
		err := r.Scan(&u.ID, &u.Addr)
		return u, err
	})
}

// ShareEvents says who conversation changes after seq may affect: this
// server's people now or once in a conversation that was created, updated,
// or gained or lost a member. next is the position to ask from next time.
func (s *Store) ShareEvents(ctx context.Context, after int64) (next int64, people []User, err error) {
	if next, err = s.CurrentSeq(ctx); err != nil || next <= after {
		return max(next, after), nil, err
	}
	rows, err := s.Pool.Query(ctx, `SELECT DISTINCT u.id, u.localpart FROM events e
		JOIN members m ON m.conv_id = e.conv_id JOIN users u ON u.id = m.user_id AND u.kind = 'person' AND u.domain IS NULL
		WHERE e.seq > $1 AND e.seq <= $2 AND e.type IN ('conv.created', 'conv.updated', 'member.added', 'member.removed')`, after, next)
	if err != nil {
		return after, nil, err
	}
	people, err = pgx.CollectRows(rows, func(r pgx.CollectableRow) (User, error) {
		var u User
		err := r.Scan(&u.ID, &u.Addr)
		return u, err
	})
	if err != nil {
		return after, nil, err
	}
	return next, people, nil
}

// SetShareChanged sets the function told that something other than a
// conversation event may have changed where statuses go: the switch,
// contact rules, blocks, reach, a bridge, a federated server or the
// third-party list. It must not block.
func (s *Store) SetShareChanged(fn func()) { s.shareHook.Store(&fn) }

func (s *Store) shareChanged() {
	if fn := s.shareHook.Load(); fn != nil {
		(*fn)()
	}
}

// RemoteAudience is which of this server's people may see the status of
// someone on another server who chose to show it to them (spec §12.10):
// those of to who share an accepted conversation with them. With offline,
// all of to: "offline" ends what they saw, whatever changed since.
func (s *Store) RemoteAudience(ctx context.Context, remoteID string, to []string, offline bool) ([]string, error) {
	if offline {
		rows, err := s.Pool.Query(ctx, `SELECT id FROM users WHERE kind = 'person' AND domain IS NULL AND localpart = ANY($1)`, to)
		if err != nil {
			return nil, err
		}
		return pgx.CollectRows(rows, pgx.RowTo[string])
	}
	rows, err := s.Pool.Query(ctx, `SELECT DISTINCT u.id FROM members a
		JOIN members b ON b.conv_id = a.conv_id AND b.left_seq IS NULL AND b.hold IS NULL
		JOIN users u ON u.id = b.user_id AND u.kind = 'person' AND u.domain IS NULL AND u.disabled_at IS NULL
		WHERE a.user_id = $1 AND a.left_seq IS NULL AND a.hold IS NULL AND u.localpart = ANY($2)`, remoteID, to)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, pgx.RowTo[string])
}
