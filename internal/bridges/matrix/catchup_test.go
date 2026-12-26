// SPDX-License-Identifier: AGPL-3.0-or-later

package matrix

import (
	"context"
	"strings"
	"testing"
	"time"

	"maunium.net/go/mautrix"
	"maunium.net/go/mautrix/crypto/cryptohelper"
	"maunium.net/go/mautrix/event"
	"maunium.net/go/mautrix/id"

	"homewren/internal/bridges/hfcp"
)

func texts(msgs []hfcp.Message) []string {
	var out []string
	for _, m := range msgs {
		if m.Body != nil {
			out = append(out, m.Body.Text)
		}
	}
	return out
}

func notices(msgs []hfcp.Message) []string {
	var out []string
	for _, m := range msgs {
		if m.From.Addr == "*matrix/alice" && m.Body != nil {
			out = append(out, m.Body.Text)
		}
	}
	return out
}

// stage runs an outage: the portal exists from start, then Charlie sends
// each batch of messages at its offset while the bridge doesn't sync; the
// homeserver answers the bridge's return with a limited timeline.
func stageOutage(t *testing.T, e *env, start time.Duration, batches map[time.Duration][]string, order []time.Duration) (id.RoomID, string) {
	t.Helper()
	charlie := e.hs.Client(t, charlieMX)
	e.hs.SetClock(start)
	room, conv := e.portal(charlie, "Outage")
	for _, at := range order {
		e.hs.SetClock(at)
		for _, body := range batches[at] {
			text(charlie, e.ctx, t, room, body)
		}
	}
	e.hs.SetClock(0)
	e.hs.TimelineLimit = 3
	return room, conv
}

// An outage shorter than the window: everything missed is brought over,
// in order, though /sync came back limited.
func TestCatchUpWithinWindow(t *testing.T) {
	e := setup(t)
	_, conv := stageOutage(t, e, -10*time.Hour, map[time.Duration][]string{
		-5 * time.Hour: {"a1", "a2", "a3", "a4"},
		-time.Hour:     {"b1", "b2", "b3"},
	}, []time.Duration{-5 * time.Hour, -time.Hour})
	e.pump()
	got := strings.Join(texts(e.h.Messages(conv)), ",")
	if got != "a1,a2,a3,a4,b1,b2,b3" {
		t.Fatalf("caught up %q", got)
	}
	if n := notices(e.h.Messages(conv)); len(n) != 0 {
		t.Fatalf("unexpected notice %q", n)
	}
}

// An outage longer than the window: only what is inside it comes over, and
// the portal says once what didn't.
func TestCatchUpBeyondWindow(t *testing.T) {
	e := setup(t)
	_, conv := stageOutage(t, e, -100*time.Hour, map[time.Duration][]string{
		-99 * time.Hour: {"old1", "old2"},
		-2 * time.Hour:  {"new1", "new2", "new3", "new4"},
	}, []time.Duration{-99 * time.Hour, -2 * time.Hour})
	e.pump()
	msgs := e.h.Messages(conv)
	var bridged []string
	for _, m := range msgs {
		if m.From.Addr == charlieG {
			bridged = append(bridged, m.Body.Text)
		}
	}
	if strings.Join(bridged, ",") != "new1,new2,new3,new4" {
		t.Fatalf("brought over %q", bridged)
	}
	n := notices(msgs)
	if len(n) != 1 || !strings.Contains(n[0], "weren't brought over (catch-up limit)") {
		t.Fatalf("notices %q", n)
	}
	e.pump()
	e.restart()
	e.pump()
	if n := notices(e.h.Messages(conv)); len(n) != 1 {
		t.Fatalf("the notice was posted again: %q", n)
	}
}

// The per-room cap stops a catch-up too, and says so.
func TestCatchUpCap(t *testing.T) {
	e := setup(t)
	e.gw.cfg.Backfill = 2
	_, conv := stageOutage(t, e, -10*time.Hour, map[time.Duration][]string{
		-time.Hour: {"m1", "m2", "m3", "m4", "m5", "m6"},
	}, []time.Duration{-time.Hour})
	e.pump()
	var bridged []string
	for _, m := range e.h.Messages(conv) {
		if m.From.Addr == charlieG {
			bridged = append(bridged, m.Body.Text)
		}
	}
	// The limited timeline's 3, plus 2 fetched.
	if strings.Join(bridged, ",") != "m2,m3,m4,m5,m6" {
		t.Fatalf("brought over %q", bridged)
	}
	if n := notices(e.h.Messages(conv)); len(n) != 1 || !strings.Contains(n[0], "catch-up limit") {
		t.Fatalf("notices %q", n)
	}
}

// While homewren is down and the bridge keeps running, Matrix events are held:
// the sync position doesn't move past them, however long it lasts, and they
// arrive in order when homewren is back.
func TestHomewrenOutageHoldsEvents(t *testing.T) {
	e := setup(t)
	charlie := e.hs.Client(t, charlieMX)
	room, conv := e.portal(charlie, "Held")
	before := e.st.Account().NextBatch
	e.h.SetDown(true)
	for _, b := range []string{"one", "two", "three"} {
		text(charlie, e.ctx, t, room, b)
	}
	for i := 0; i < 5; i++ { // longer than any retry: each round fails
		if err := e.gw.SyncOnce(e.ctx, 0); err == nil {
			t.Fatal("a sync succeeded while homewren was down")
		}
	}
	var saved string
	if err := e.db.Main.QueryRowContext(e.ctx, `SELECT next_batch FROM accounts`).Scan(&saved); err != nil {
		t.Fatal(err)
	}
	if saved != before || e.gw.account().since != before {
		t.Fatalf("the sync position moved during the outage: %q → %q", before, saved)
	}
	e.h.SetDown(false)
	e.pump()
	if got := strings.Join(texts(e.h.Messages(conv)), ","); got != "one,two,three" {
		t.Fatalf("after the outage %q", got)
	}
}

// A message whose room key arrives late gets a placeholder at once, the
// sync position stays before it (review finding 3), and the placeholder
// becomes the message when the key comes.
func TestLateRoomKey(t *testing.T) {
	i, x := cryptohelper.InitialSessionWaitTimeout, cryptohelper.ExtendedSessionWaitTimeout
	cryptohelper.InitialSessionWaitTimeout, cryptohelper.ExtendedSessionWaitTimeout = 100*time.Millisecond, 200*time.Millisecond
	t.Cleanup(func() { cryptohelper.InitialSessionWaitTimeout, cryptohelper.ExtendedSessionWaitTimeout = i, x })
	e := setup(t)
	e.gw.cfg.KeyWait = 10 * time.Second
	charlie := e.hs.Client(t, charlieMX)
	charlieSync, _ := remoteCrypto(t, e.ctx, charlie)
	resp, err := charlie.CreateRoom(e.ctx, &mautrix.ReqCreateRoom{Name: "Late", Invite: []id.UserID{aliceMX}, InitialState: []*event.Event{{
		Type: event.StateEncryption, Content: event.Content{Parsed: &event.EncryptionEventContent{Algorithm: id.AlgorithmMegolmV1}},
	}}})
	if err != nil {
		t.Fatal(err)
	}
	e.pump()
	charlieSync()
	conv := e.h.ConvByRemote(resp.RoomID.String())
	e.hs.HoldToDevice = true
	if _, err := charlie.SendText(e.ctx, resp.RoomID, "the late one"); err != nil {
		t.Fatal(err)
	}
	e.pump()
	wait(t, "the placeholder", func() bool {
		ms := e.h.Messages(conv)
		return len(ms) > 0 && strings.Contains(lastMsg(t, ms).Body.Text, "couldn't decrypt")
	})
	e.pump()
	var saved string
	if err := e.db.Main.QueryRowContext(e.ctx, `SELECT next_batch FROM accounts`).Scan(&saved); err != nil {
		t.Fatal(err)
	}
	if saved == e.gw.account().since {
		t.Fatal("the sync position moved past an event waiting for its key")
	}
	e.hs.ReleaseToDevice()
	e.pump()
	wait(t, "the real message", func() bool {
		ms := e.h.Messages(conv)
		return len(ms) > 0 && lastMsg(t, ms).Body.Text == "the late one" && lastMsg(t, ms).Edited
	})
	if n := len(e.h.Messages(conv)); n != 1 {
		t.Fatalf("%d messages: the placeholder should have become the message", n)
	}
}

func wait(t *testing.T, what string, ok func() bool) {
	t.Helper()
	for deadline := time.Now().Add(15 * time.Second); time.Now().Before(deadline); time.Sleep(50 * time.Millisecond) {
		if ok() {
			return
		}
	}
	t.Fatalf("timed out waiting for %s", what)
}

// Presence comes in for the people in the owner's portals; a homeserver
// with presence off sends nothing, and nothing is reported.
func TestPresenceIn(t *testing.T) {
	e := setup(t)
	charlie := e.hs.Client(t, charlieMX)
	e.portal(charlie, "Presence")
	e.pump()
	if got := e.h.Presence(charlieG); got != "" {
		t.Fatalf("presence %q before any arrived (presence off shows nothing)", got)
	}
	for _, c := range []struct{ mx, hfcp string }{{"online", "online"}, {"unavailable", "idle"}, {"offline", "offline"}} {
		e.hs.SetPresence(charlieMX, c.mx)
		e.pump()
		if got := e.h.Presence(charlieG); got != c.hfcp {
			t.Fatalf("Matrix %s: HFCP %q, want %q", c.mx, got, c.hfcp)
		}
	}
	// Someone in no portal of hers is never reported.
	e.hs.SetPresence(daveMX, "online")
	e.pump()
	if got := e.h.Presence(daveG); got != "" {
		t.Fatalf("Dave's presence reported: %q", got)
	}
	_ = context.Background
}
