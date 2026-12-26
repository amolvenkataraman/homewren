// SPDX-License-Identifier: AGPL-3.0-or-later

package matrix

import (
	"net/http"
	"strings"
	"testing"
	"time"

	"maunium.net/go/mautrix"
	"maunium.net/go/mautrix/crypto/attachment"
	"maunium.net/go/mautrix/crypto/cryptohelper"
	"maunium.net/go/mautrix/event"
	"maunium.net/go/mautrix/id"

	"homewren/internal/bridges/hfcp"
)

// A file whose room key arrives late: the placeholder can't become a file
// by an edit, so the file is posted as a new message and the placeholder
// says so (review 2026-12-21, finding 7).
func TestLateRoomKeyFile(t *testing.T) {
	i, x := cryptohelper.InitialSessionWaitTimeout, cryptohelper.ExtendedSessionWaitTimeout
	cryptohelper.InitialSessionWaitTimeout, cryptohelper.ExtendedSessionWaitTimeout = 100*time.Millisecond, 200*time.Millisecond
	t.Cleanup(func() { cryptohelper.InitialSessionWaitTimeout, cryptohelper.ExtendedSessionWaitTimeout = i, x })
	e := setup(t)
	charlie := e.hs.Client(t, charlieMX)
	charlieSync, _ := remoteCrypto(t, e.ctx, charlie)
	room := e.encryptedRoom(charlie)
	charlieSync()
	conv := e.h.ConvByRemote(room.String())
	plain := []byte("a small plan")
	ef := attachment.NewEncryptedFile()
	mxc := e.hs.UploadRaw(ef.Encrypt(plain), "application/octet-stream")
	e.hs.HoldToDevice = true
	if _, err := charlie.SendMessageEvent(e.ctx, room, event.EventMessage, &event.MessageEventContent{MsgType: event.MsgFile, Body: "plan.txt",
		Info: &event.FileInfo{MimeType: "text/plain"}, File: &event.EncryptedFileInfo{EncryptedFile: *ef, URL: id.ContentURIString(mxc)}}); err != nil {
		t.Fatal(err)
	}
	e.pump()
	wait(t, "the placeholder", func() bool {
		ms := e.h.Messages(conv)
		return len(ms) == 1 && ms[0].Body.Text == undecryptable
	})
	e.hs.ReleaseToDevice()
	e.pump()
	wait(t, "the file", func() bool {
		ms := e.h.Messages(conv)
		return len(ms) == 2 && len(ms[1].Files) == 1 && ms[0].Body.Text != undecryptable
	})
	ms := e.h.Messages(conv)
	if string(e.h.MediaBytes(ms[1].Files[0].ID)) != string(plain) || ms[1].Files[0].Name != "plan.txt" || ms[1].From.Addr != charlieG {
		t.Fatalf("the late file %+v", ms[1])
	}
	// A restart replays the event: nothing doubles.
	e.pump()
	e.restart()
	e.pump()
	if ms := e.h.Messages(conv); len(ms) != 2 {
		t.Fatalf("%d messages after a replay: %q", len(ms), texts(ms))
	}
}

func (e *env) say3Files(conv string) *hfcp.Message {
	var req hfcp.SendRequest
	req.Type = "msg.file"
	for _, n := range []string{"one", "two", "three"} {
		req.Files = append(req.Files, hfcp.File{ID: e.h.PutMedia([]byte(n), "text/plain"), Name: n + ".txt", Mime: "text/plain"})
	}
	return e.h.SayFull(e.t, conv, "alice", req)
}

// A further file that fails for now is sent later, once, and the message
// counts as sent only then (finding 8).
func TestFurtherFileRetried(t *testing.T) {
	e := setup(t)
	charlie := e.hs.Client(t, charlieMX)
	room, conv := e.portal(charlie, "Files")
	fails := 2
	e.hs.FailSend = func(_, _, txn string) int {
		if strings.HasSuffix(txn, ".f1") && fails > 0 {
			fails--
			return http.StatusServiceUnavailable
		}
		return 0
	}
	before := len(e.h.Statuses())
	m := e.say3Files(conv)
	if err := e.gw.PollHFCP(e.ctx, 0); err == nil {
		t.Fatal("a file that couldn't be sent for now was given up")
	}
	if n := len(e.h.Statuses()); n != before {
		t.Fatalf("status reported before all files went: %+v", e.h.Statuses()[before:])
	}
	// Even a homeserver that forgot the transaction gets no second copy.
	e.hs.ForgetTxns()
	e.restart()
	_ = e.gw.PollHFCP(e.ctx, 0)
	e.pump()
	var names []string
	for _, ev := range matrixMsgs(e.hs, room, aliceMX) {
		names = append(names, ev.Content["body"].(string))
	}
	if strings.Join(names, ",") != "one.txt,two.txt,three.txt" {
		t.Fatalf("files on Matrix %q", names)
	}
	st := e.h.Statuses()[before:]
	if len(st) != 1 || st[0].Status != "sent" || st[0].Message != m.ID {
		t.Fatalf("statuses %+v", st)
	}
}

// A further file Matrix refuses for good: the sender hears that not all of
// the message arrived.
func TestFurtherFileRefused(t *testing.T) {
	e := setup(t)
	charlie := e.hs.Client(t, charlieMX)
	room, conv := e.portal(charlie, "Files")
	e.hs.FailSend = func(_, _, txn string) int {
		if strings.HasSuffix(txn, ".f1") {
			return http.StatusForbidden
		}
		return 0
	}
	before := len(e.h.Statuses())
	e.say3Files(conv)
	e.pump()
	st := e.h.Statuses()[before:]
	if len(st) != 1 || st[0].Status != "failed" || !strings.Contains(st[0].Reason, "1 of 3") {
		t.Fatalf("statuses %+v", st)
	}
	if n := len(matrixMsgs(e.hs, room, aliceMX)); n != 1 {
		t.Fatalf("%d files on Matrix", n)
	}
}

// After an import the room's member list may be incomplete. The bridge
// fetches all of it before encrypting, so everyone in the room gets the
// key (finding 9); if it can't, it doesn't send.
func TestFullMembersBeforeEncrypting(t *testing.T) {
	e := setup(t)
	charlie, dave := e.hs.Client(t, charlieMX), e.hs.Client(t, daveMX)
	charlieSync, _ := remoteCrypto(t, e.ctx, charlie)
	daveSync, daveRead := remoteCrypto(t, e.ctx, dave)
	resp, err := charlie.CreateRoom(e.ctx, &mautrix.ReqCreateRoom{Name: "Three", Invite: []id.UserID{aliceMX, daveMX}, InitialState: []*event.Event{{
		Type: event.StateEncryption, Content: event.Content{Parsed: &event.EncryptionEventContent{Algorithm: id.AlgorithmMegolmV1}},
	}}})
	if err != nil {
		t.Fatal(err)
	}
	room := resp.RoomID
	if _, err := dave.JoinRoomByID(e.ctx, room); err != nil {
		t.Fatal(err)
	}
	e.pump()
	charlieSync()
	daveSync()
	conv := e.h.ConvByRemote(room.String())
	// What an old gateway's store may hold: Alice and Charlie, no Dave, and
	// a room key shared with just them.
	for _, q := range []string{`DELETE FROM mx_user_profile WHERE user_id='` + daveMX + `'`, `UPDATE mx_room_state SET members_fetched=false`} {
		if _, err := e.cr.DB.Exec(e.ctx, q); err != nil {
			t.Fatal(err)
		}
	}
	mach := e.gw.account().helper.Machine()
	if err := mach.ShareGroupSession(e.ctx, room, []id.UserID{aliceMX, charlieMX}); err != nil {
		t.Fatal(err)
	}
	// The member list can't be had: nothing goes out.
	bad := true
	e.hs.Mangle = func(what, _ string, b []byte) []byte {
		if what == "members" && bad {
			return []byte(`{"chunk":[null,{"type":"m.room.member"}]}`)
		}
		return b
	}
	e.h.Say(t, conv, "alice", "for all three")
	if err := e.gw.PollHFCP(e.ctx, 0); err == nil {
		t.Fatal("sent without knowing who is in the room")
	}
	if n := len(eventsOfType(e.hs, room, "m.room.encrypted", aliceMX)); n != 0 {
		t.Fatalf("%d events sent", n)
	}
	bad = false
	e.pump()
	daveSync()
	if len(*daveRead) != 1 || (*daveRead)[0] != "for all three" {
		t.Fatalf("Dave could read %q", *daveRead)
	}
}
