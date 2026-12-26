// SPDX-License-Identifier: AGPL-3.0-or-later

package matrix

// A homeserver is somebody else's program (review 2026-12-21, finding 1).
// Every account shares the worker, so nothing one homeserver sends may stop
// another person's bridge:
//
//   - its answers are cleaned before anything reads them: null rooms, null
//     events and impossible IDs go (cleanSync, cleanEvents);
//   - an event whose handler still panics is logged and skipped, like any
//     event that can't be bridged (dispatch, relayHFCP);
//   - a panic anywhere else is an error of that bridge's own loop, which
//     backs off and tells the owner (guard, Gateway.Run), and mautrix's own
//     goroutines recover too (third_party/mautrix/HOMEWREN-PATCHES.md 4).

import (
	"fmt"
	"maps"
	"runtime/debug"
	"strings"

	"maunium.net/go/mautrix"
	"maunium.net/go/mautrix/event"
	"maunium.net/go/mautrix/id"
)

// maxAnswer bounds one answer of a homeserver in memory (mautrix's default
// is 512 MiB; the whole worker restarts at 1 GiB).
const maxAnswer = 128 << 20

// panicError is a panic caught in a bridge's own work.
type panicError struct {
	what string
	v    any
}

func (e *panicError) Error() string { return fmt.Sprintf("internal error in %s: %v", e.what, e.v) }

// guard runs fn and turns a panic into an error, logged with its stack.
func (g *Gateway) guard(what string, fn func() error) (err error) {
	defer func() {
		if v := recover(); v != nil {
			g.log.Error("panic in a Matrix bridge (contained)", "in", what, "panic", v, "stack", string(debug.Stack()))
			err = &panicError{what, v}
		}
	}()
	return fn()
}

// badID reports an identifier no homeserver may use: too long, or with a
// character the database can't store (which would block every later save).
func badID(s string) bool { return len(s) > 512 || strings.ContainsRune(s, 0) }

// cleanEvents drops null events and events with impossible identifiers.
func cleanEvents(evs []*event.Event) []*event.Event {
	out := evs[:0]
	for _, ev := range evs {
		if ev == nil || badID(ev.ID.String()) || badID(ev.Sender.String()) || badID(ev.Type.Type) || badID(ev.Redacts.String()) ||
			(ev.StateKey != nil && badID(*ev.StateKey)) {
			continue
		}
		out = append(out, ev)
	}
	return out
}

func cleanRooms[R any](rooms map[id.RoomID]*R, lists func(r *R) []*mautrix.SyncEventsList) {
	maps.DeleteFunc(rooms, func(room id.RoomID, r *R) bool { return r == nil || room == "" || badID(room.String()) })
	for _, r := range rooms {
		for _, l := range lists(r) {
			if l != nil {
				l.Events = cleanEvents(l.Events)
			}
		}
	}
}

// cleanSync removes what no homeserver should send from a /sync answer.
func cleanSync(resp *mautrix.RespSync) {
	for _, l := range []*mautrix.SyncEventsList{&resp.AccountData, &resp.Presence, &resp.ToDevice} {
		l.Events = cleanEvents(l.Events)
	}
	cleanRooms(resp.Rooms.Join, func(r *mautrix.SyncJoinedRoom) []*mautrix.SyncEventsList {
		r.Timeline.Events = cleanEvents(r.Timeline.Events)
		return []*mautrix.SyncEventsList{&r.State, r.StateAfter, &r.Ephemeral, &r.AccountData, &r.Sticky}
	})
	cleanRooms(resp.Rooms.Leave, func(r *mautrix.SyncLeftRoom) []*mautrix.SyncEventsList {
		r.Timeline.Events = cleanEvents(r.Timeline.Events)
		return []*mautrix.SyncEventsList{&r.State, r.StateAfter}
	})
	cleanRooms(resp.Rooms.Invite, func(r *mautrix.SyncInvitedRoom) []*mautrix.SyncEventsList {
		return []*mautrix.SyncEventsList{&r.State, &r.FullState}
	})
	cleanRooms(resp.Rooms.Knock, func(r *mautrix.SyncKnockedRoom) []*mautrix.SyncEventsList {
		return []*mautrix.SyncEventsList{&r.State, &r.FullState}
	})
}
