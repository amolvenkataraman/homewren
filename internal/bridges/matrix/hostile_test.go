// SPDX-License-Identifier: AGPL-3.0-or-later

package matrix

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"maunium.net/go/mautrix"
	"maunium.net/go/mautrix/event"
)

// badSyncs are /sync answers a broken or hostile homeserver may send.
var badSyncs = []string{
	`null`, `{}`,
	`{"next_batch":"1","rooms":{"invite":{"!x":null}}}`,
	`{"next_batch":"1","rooms":{"join":{"!x":null}}}`,
	`{"next_batch":"1","rooms":{"leave":{"!x":null}}}`,
	`{"next_batch":"1","rooms":{"knock":{"!x":null}}}`,
	`{"next_batch":"1","rooms":{"join":{"!x":{"timeline":{"limited":true,"events":[null]},"state":{"events":[null]},"state_after":{"events":[null]},"ephemeral":{"events":[null]},"account_data":{"events":[null]}}}}}`,
	`{"next_batch":"1","rooms":{"invite":{"!x":{"invite_state":{"events":[null,{},{"type":"m.room.member"},{"type":"m.room.member","state_key":"@alice:home.example","content":null}]}}}}}`,
	`{"next_batch":"1","rooms":{"leave":{"!x":{"timeline":{"events":[null,{}]},"state":{"events":[null]}}}}}`,
	`{"next_batch":"1","to_device":{"events":[null,{},{"type":"m.room.encrypted"},{"type":"m.room.encrypted","sender":"@x:y","content":{"algorithm":"m.olm.v1.curve25519-aes-sha2","sender_key":"","ciphertext":null}},{"type":"m.room_key","content":null},{"type":"m.room_key_request","content":{"action":"request"}},{"type":"m.forwarded_room_key","content":{}}]},"presence":{"events":[null,{},{"type":"m.presence"}]},"account_data":{"events":[null,{"type":"m.direct","content":[]}]}}`,
	`{"next_batch":"1","rooms":{"join":{"ROOM":{"timeline":{"events":[{"type":"m.room.message","event_id":"$a","sender":"@charlie:remote.example","content":{"msgtype":"m.image","file":{"url":"mxc://x/y"}}},{"type":"m.room.encrypted","event_id":"$b","sender":"@charlie:remote.example","content":{"algorithm":"m.megolm.v1.aes-sha2","ciphertext":"AA"}},{"type":"m.reaction","event_id":"$c","content":{"m.relates_to":null}},{"type":"m.room.redaction","event_id":"$d","content":null},{"type":"m.room.member","event_id":"$e","state_key":"nobody","content":{"membership":5}}]},"ephemeral":{"events":[{"type":"m.receipt","content":{"$x":null,"$y":{"m.read":null},"$z":{"m.read":{"@q:q":null}}}}]}}}}}`,
}

// A homeserver's malformed /sync answers never panic the bridge (review
// 2026-12-21, finding 1).
func TestMalformedSync(t *testing.T) {
	e := setup(t)
	charlie := e.hs.Client(t, charlieMX)
	room, _ := e.portal(charlie, "Room")
	for _, bad := range badSyncs {
		e.hs.Mangle = func(what, _ string, b []byte) []byte {
			if what == "sync" {
				return []byte(strings.ReplaceAll(bad, "ROOM", room.String()))
			}
			return b
		}
		_ = e.gw.SyncOnce(e.ctx, 0) // an error is fine, a panic isn't
	}
	e.hs.Mangle = func(what, _ string, b []byte) []byte {
		if what == "messages" {
			return []byte(`{"chunk":[null,{},null]}`)
		}
		if what == "sync" {
			return []byte(`{"next_batch":"1","rooms":{"join":{"` + room.String() + `":{"timeline":{"limited":true,"prev_batch":"5","events":[]}}}}}`)
		}
		return b
	}
	if err := e.gw.SyncOnce(e.ctx, 0); err != nil {
		t.Fatal(err)
	}
}

// Whatever does panic stays in its own bridge: its loop backs off, the
// owner is told, and it goes on once the cause is gone.
func TestPanicStaysInItsBridge(t *testing.T) {
	e := setup(t)
	charlie := e.hs.Client(t, charlieMX)
	room, conv := e.portal(charlie, "Room")
	var states []string
	ch := make(chan string, 100)
	e.gw.cfg.OnState = func(s, note string) { ch <- s + " " + note }
	boom := make(chan struct{})
	e.gw.cfg.testStep = func(loop string) {
		select {
		case <-boom:
		default:
			panic("hostile input in " + loop)
		}
	}
	ctx, cancel := context.WithCancel(e.ctx)
	done := make(chan struct{})
	go func() { defer close(done); _ = e.gw.Run(ctx) }()
	select {
	case s := <-ch:
		states = append(states, s)
	case <-time.After(10 * time.Second):
		t.Fatal("no state after a panic")
	}
	if !strings.HasPrefix(states[0], StateError) {
		t.Fatalf("states %q", states)
	}
	close(boom)
	text(charlie, e.ctx, t, room, "still here")
	wait(t, "the message after the panics", func() bool {
		got := texts(e.h.Messages(conv))
		return len(got) == 1 && got[0] == "still here"
	})
	wait(t, "running again", func() bool {
		select {
		case s := <-ch:
			return strings.HasPrefix(s, StateRunning)
		default:
			return false
		}
	})
	cancel()
	<-done
}

// FuzzSync feeds arbitrary JSON through everything /sync drives.
func FuzzSync(f *testing.F) {
	for _, s := range badSyncs {
		f.Add([]byte(s))
	}
	e := setup(f)
	charlie := e.hs.Client(f, charlieMX)
	room, _ := e.portal(charlie, "Room")
	f.Fuzz(func(t *testing.T, raw []byte) {
		raw = []byte(strings.ReplaceAll(string(raw), "ROOM", room.String()))
		var resp mautrix.RespSync
		if json.Unmarshal(raw, &resp) != nil {
			return
		}
		cleanSync(&resp)
		ctx, cancel := context.WithTimeout(e.ctx, 5*time.Second)
		defer cancel()
		a := e.gw.account()
		ctx = context.WithValue(ctx, runKey{}, &syncRun{})
		_ = e.gw.fillGaps(ctx, a, &resp)
		_ = e.gw.process(ctx, a, &resp, "1")
		_ = e.gw.onInvites(ctx, a, &resp)
		_, _ = inviteOf(a, []*event.Event{})
	})
}
