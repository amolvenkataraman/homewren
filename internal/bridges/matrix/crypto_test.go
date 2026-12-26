// SPDX-License-Identifier: AGPL-3.0-or-later

package matrix

import (
	"context"
	"testing"

	"maunium.net/go/mautrix"
	"maunium.net/go/mautrix/crypto"
	"maunium.net/go/mautrix/crypto/cryptohelper"
	"maunium.net/go/mautrix/event"
	"maunium.net/go/mautrix/id"
)

// remoteCrypto turns a test client into an encrypting Matrix client and
// returns a function that runs one /sync for it, plus the cleartext bodies
// it has decrypted so far.
func remoteCrypto(t *testing.T, ctx context.Context, cli *mautrix.Client) (func(), *[]string) {
	t.Helper()
	cli.StateStore = mautrix.NewMemoryStateStore()
	syncer := cli.Syncer.(*mautrix.DefaultSyncer)
	syncer.OnEvent(cli.StateStoreSyncHandler)
	helper, err := cryptohelper.NewCryptoHelper(cli, []byte("remote pickle key"), crypto.NewMemoryStore(nil))
	if err != nil {
		t.Fatal(err)
	}
	if err := helper.Init(ctx); err != nil {
		t.Fatal(err)
	}
	cli.Crypto = helper
	var got []string
	syncer.OnEventType(event.EventMessage, func(ctx context.Context, evt *event.Event) {
		if evt.Mautrix.EventSource&event.SourceDecrypted != 0 && evt.Sender != cli.UserID {
			got = append(got, evt.Content.AsMessage().Body)
		}
	})
	since := ""
	return func() {
		t.Helper()
		resp, err := cli.SyncRequest(ctx, 0, since, "", false, "")
		if err != nil {
			t.Fatal(err)
		}
		if err := syncer.ProcessResponse(ctx, resp, since); err != nil {
			t.Fatal(err)
		}
		since = resp.NextBatch
	}, &got
}

// Charlie uses an ordinary encrypting Matrix client. Alice's device is the
// gateway (goolm). Only ciphertext reaches the homeserver; homewren gets and
// gives plaintext.
func TestEncryptedBothWays(t *testing.T) {
	e := setup(t)
	charlie := e.hs.Client(t, charlieMX)
	charlieSync, decrypted := remoteCrypto(t, e.ctx, charlie)

	resp, err := charlie.CreateRoom(e.ctx, &mautrix.ReqCreateRoom{Name: "Secret", Invite: []id.UserID{aliceMX}, InitialState: []*event.Event{{
		Type: event.StateEncryption, Content: event.Content{Parsed: &event.EncryptionEventContent{Algorithm: id.AlgorithmMegolmV1}},
	}}})
	if err != nil {
		t.Fatal(err)
	}
	room := resp.RoomID
	e.pump()
	conv := e.h.ConvByRemote(room.String())
	if conv == "" {
		t.Fatal("no portal")
	}
	charlieSync() // Charlie sees Alice join

	if _, err := charlie.SendText(e.ctx, room, "secret hello"); err != nil {
		t.Fatal(err)
	}
	e.pump()
	m := lastMsg(t, e.h.Messages(conv))
	if m.From.Addr != charlieG || m.Body == nil || m.Body.Text != "secret hello" {
		t.Fatalf("decrypted into HFCP: %+v", m)
	}

	e.h.Say(t, conv, "alice", "secret reply")
	e.pump()
	if n := len(matrixMsgs(e.hs, room, aliceMX)); n != 0 {
		t.Fatal("Alice's message reached the homeserver in plaintext")
	}
	if n := len(eventsOfType(e.hs, room, "m.room.encrypted", aliceMX)); n != 1 {
		t.Fatalf("%d encrypted events from Alice, want 1", n)
	}
	charlieSync()
	if len(*decrypted) != 1 || (*decrypted)[0] != "secret reply" {
		t.Fatalf("Charlie decrypted %v", *decrypted)
	}

	// Bob, labelled through Alice's account, encrypted too (§10.6).
	if !e.h.AddMemberAs(conv, "alice", "bob") {
		t.Fatal("Bob couldn't be added")
	}
	e.h.Say(t, conv, "bob", "secret from Bob")
	e.pump()
	charlieSync()
	if len(*decrypted) != 2 || (*decrypted)[1] != "Bob: secret from Bob" {
		t.Fatalf("Charlie decrypted %v", *decrypted)
	}
	for _, ev := range e.hs.Timeline(room.String()) {
		if ev.Type == "m.room.message" {
			t.Fatalf("plaintext on the homeserver: %+v", ev)
		}
	}
}
