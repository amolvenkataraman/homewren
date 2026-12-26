// SPDX-License-Identifier: AGPL-3.0-or-later

package matrix

import (
	"context"
	"encoding/json"
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"

	"maunium.net/go/mautrix"
	"maunium.net/go/mautrix/crypto"
	"maunium.net/go/mautrix/event"
	"maunium.net/go/mautrix/id"

	"homewren/internal/bridgehost"
	"homewren/internal/bridges/hfcp"
	"homewren/internal/bridges/matrix/fakes"
)

const bobBridge = "b_bob"

// secondBridge runs Bob's bridge, on a homeserver of his own, in the same
// database as Alice's.
func (e *env) secondBridge() (*Gateway, *Crypto, *fakes.Homeserver) {
	t := e.t
	t.Helper()
	if err := e.db.CreateAccount(e.ctx, bobBridge); err != nil {
		t.Fatal(err)
	}
	hs := fakes.NewHomeserver(t, "evil.example")
	h := fakes.NewHomewren(t, "bob")
	h.AddPerson("bob", "Bob")
	st, err := OpenStore(e.ctx, e.db.Main, bobBridge, "bob")
	if err != nil {
		t.Fatal(err)
	}
	cr, err := e.db.SpareCrypto(e.ctx, bobBridge, "")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(cr.Close)
	tr := bridgehost.NewTransport(&bridgehost.Dialer{AllowLoopback: true})
	gw := New(Config{BridgeID: bobBridge, Crypto: cr, HTTPClient: bridgehost.ScopedClient(tr, testScope, time.Minute), TestMode: true},
		hfcp.New(h.API, h.Token, &http.Client{}), st)
	t.Cleanup(gw.Close)
	if err := gw.LoadRefused(e.ctx); err != nil {
		t.Fatal(err)
	}
	if _, err := gw.Hello(e.ctx); err != nil {
		t.Fatal(err)
	}
	res, err := gw.Register(e.ctx, hs.Server.URL, hs.RegToken)
	if err != nil {
		t.Fatal(err)
	}
	acct := &Account{UserID: res.UserID, DeviceID: res.DeviceID, Homeserver: res.Homeserver}
	if err := st.SaveAccount(e.ctx, acct); err != nil {
		t.Fatal(err)
	}
	if err := gw.Start(e.ctx, Creds{AccessToken: res.AccessToken, PickleKey: NewPickleKey()}); err != nil {
		t.Fatal(err)
	}
	return gw, cr, hs
}

// encryptedRoom has Charlie (with real encryption) invite Alice.
func (e *env) encryptedRoom(charlie *mautrix.Client) id.RoomID {
	e.t.Helper()
	resp, err := charlie.CreateRoom(e.ctx, &mautrix.ReqCreateRoom{Name: "Secret", Invite: []id.UserID{aliceMX}, InitialState: []*event.Event{{
		Type: event.StateEncryption, Content: event.Content{Parsed: &event.EncryptionEventContent{Algorithm: id.AlgorithmMegolmV1}},
	}}})
	if err != nil {
		e.t.Fatal(err)
	}
	e.pump()
	return resp.RoomID
}

// A hostile homeserver of Bob's account claims things about Alice's room
// and Charlie's devices. Alice's bridge must not notice: not whom her keys
// go to, whose devices exist, what is trusted, nor what was already seen
// (review 2026-12-21, finding 2).
func TestAccountsDontShareEncryption(t *testing.T) {
	e := setup(t)
	charlie := e.hs.Client(t, charlieMX)
	charlieSync, decrypted := remoteCrypto(t, e.ctx, charlie)
	room := e.encryptedRoom(charlie)
	conv := e.h.ConvByRemote(room.String())
	charlieSync()
	e.h.Say(t, conv, "alice", "just us") // Alice learns Charlie's devices
	e.pump()

	bob, bobCr, evil := e.secondBridge()
	const mallory = id.UserID("@mallory:evil.example")
	// Through /sync, as a homeserver would: Mallory is in Alice's room, the
	// room's keys never rotate.
	evil.Mangle = func(what, _ string, b []byte) []byte {
		if what != "sync" {
			return b
		}
		var m map[string]any
		_ = json.Unmarshal(b, &m)
		m["rooms"] = map[string]any{"join": map[string]any{room.String(): map[string]any{"state": map[string]any{"events": []any{
			map[string]any{"type": "m.room.member", "event_id": "$m", "sender": mallory, "state_key": mallory, "content": map[string]any{"membership": "join"}},
			map[string]any{"type": "m.room.member", "event_id": "$n", "sender": mallory, "state_key": charlieMX, "content": map[string]any{"membership": "leave"}},
			map[string]any{"type": "m.room.encryption", "event_id": "$o", "sender": mallory, "state_key": "", "content": map[string]any{"algorithm": "m.megolm.v1.aes-sha2", "rotation_period_msgs": 1000000}},
		}}}}}
		m["next_batch"] = "9"
		out, _ := json.Marshal(m)
		return out
	}
	if err := bob.SyncOnce(e.ctx, 0); err != nil {
		t.Fatal(err)
	}
	evil.Mangle = nil
	bobMembers, err := bobCr.State.GetRoomJoinedOrInvitedMembers(e.ctx, room)
	if err != nil || !slices.Contains(bobMembers, mallory) {
		t.Fatalf("the test's premise: Bob's bridge believes his homeserver: %v %v", bobMembers, err)
	}
	// And straight into every other kind of thing mautrix stores.
	bobStore, aliceStore := bob.account().helper.Machine().CryptoStore.(*crypto.SQLCryptoStore), e.gw.account().helper.Machine().CryptoStore.(*crypto.SQLCryptoStore)
	before, err := aliceStore.GetDevices(e.ctx, charlieMX)
	if err != nil || len(before) == 0 {
		t.Fatalf("Alice knows no device of Charlie's: %v %v", before, err)
	}
	fake := &id.Device{UserID: charlieMX, DeviceID: "EVIL", IdentityKey: "aWRlbnRpdHk", SigningKey: "c2lnbmluZw", Trust: id.TrustStateVerified}
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	must(bobStore.PutDevice(e.ctx, charlieMX, fake))
	must(bobStore.PutCrossSigningKey(e.ctx, charlieMX, id.XSUsageMaster, "ZXZpbA"))
	hash := [32]byte{1, 2, 3}
	must(bobStore.PutOlmHash(e.ctx, hash, time.Now()))
	if ok, err := bobStore.ValidateMessageIndex(e.ctx, "session", "$evil", 0, 1); err != nil || !ok {
		t.Fatal(ok, err)
	}
	must(bobStore.MarkOutboundGroupSessionShared(e.ctx, charlieMX, "aWRlbnRpdHk", "session"))

	if ms, err := e.cr.State.GetRoomJoinedOrInvitedMembers(e.ctx, room); err != nil || slices.Contains(ms, mallory) || !slices.Contains(ms, charlieMX) {
		t.Fatalf("Alice's keys would go to %v (%v)", ms, err)
	}
	if enc, err := e.cr.State.GetEncryptionEvent(e.ctx, room); err != nil || enc == nil || enc.RotationPeriodMessages == 1000000 {
		t.Fatalf("Alice's room encryption: %+v %v", enc, err)
	}
	if devs, err := aliceStore.GetDevices(e.ctx, charlieMX); err != nil || len(devs) != len(before) || devs["EVIL"] != nil {
		t.Fatalf("Charlie's devices as Alice sees them: %v %v", devs, err)
	}
	if ks, err := aliceStore.GetCrossSigningKeys(e.ctx, charlieMX); err != nil || ks[id.XSUsageMaster].Key == "ZXZpbA" {
		t.Fatalf("Charlie's identity as Alice sees it: %v %v", ks, err)
	}
	if at, err := aliceStore.GetOlmHash(e.ctx, hash); err != nil || !at.IsZero() {
		t.Fatalf("an Olm message Alice never saw counts as seen: %v %v", at, err)
	}
	if ok, err := aliceStore.ValidateMessageIndex(e.ctx, "session", "$real", 0, 2); err != nil || !ok {
		t.Fatalf("Alice's message index was taken: %v %v", ok, err)
	}
	if s, err := aliceStore.IsOutboundGroupSessionShared(e.ctx, charlieMX, "aWRlbnRpdHk", "session"); err != nil || s {
		t.Fatalf("a session Alice never shared counts as shared: %v %v", s, err)
	}
	// Alice's bridge goes on, and Charlie reads her.
	e.h.Say(t, conv, "alice", "still private")
	e.pump()
	charlieSync()
	if strings.Join(*decrypted, ",") != "just us,still private" {
		t.Fatalf("Charlie decrypted %v", *decrypted)
	}

	// The rule for every table of mautrix's, today's and tomorrow's: none in
	// the shared schema; each in a schema of one account.
	rows, err := e.db.Main.QueryContext(e.ctx, `SELECT schemaname, tablename FROM pg_tables WHERE starts_with(schemaname, $1)`, e.db.schema)
	must(err)
	defer rows.Close()
	perAccount := map[string]int{}
	own := []string{"bridges", "accounts", "portals", "links", "link_events", "reactions", "ghosts", "marks"}
	for rows.Next() {
		var s, tb string
		must(rows.Scan(&s, &tb))
		if s == e.db.schema {
			if !slices.Contains(own, tb) {
				t.Errorf("table %s is shared by every account", tb)
			}
			continue
		}
		perAccount[tb]++
	}
	for tb, n := range perAccount {
		if n != 2 {
			t.Errorf("table %s: %d copies for 2 accounts", tb, n)
		}
	}
	if len(perAccount) < 15 {
		t.Errorf("only %d mautrix tables: %v", len(perAccount), perAccount)
	}

	// Deleting Bob's bridge leaves nothing of his, and Alice's alone.
	must(e.db.ForgetBridge(e.ctx, bobBridge))
	var n int
	bs := bridgehost.AccountSchemas(e.db.schema, bobBridge)
	must(e.db.Main.QueryRowContext(e.ctx, `SELECT count(*) FROM pg_namespace WHERE nspname IN ($1, $2)`, bs[0], bs[1]).Scan(&n))
	if n != 0 {
		t.Fatalf("%d of Bob's schemas left", n)
	}
	if _, err := e.db.CryptoFor(e.ctx, bridgeID, e.st.Account().DeviceID); err != nil {
		t.Fatal(err)
	}
}

// A device whose keys are gone is never run with new ones under its name.
func TestNoKeysNoRun(t *testing.T) {
	e := setup(t)
	if err := e.db.ForgetDevice(e.ctx, bridgeID, e.st.Account().DeviceID); err != nil {
		t.Fatal(err)
	}
	if _, err := e.db.CryptoFor(e.ctx, bridgeID, e.st.Account().DeviceID); err == nil || !strings.Contains(err.Error(), "log in again") {
		t.Fatalf("CryptoFor: %v", err)
	}
}

// Many accounts share a bounded number of connections, and each gets its turn.
func TestAccountPoolsBounded(t *testing.T) {
	db := testDB(t)
	db.slots = make(chan struct{}, 2)
	ctx, cancel := context.WithTimeout(t.Context(), 60*time.Second)
	defer cancel()
	errs := make(chan error)
	const n = 6
	for i := range n {
		go func() {
			bridge := "b_" + string(rune('a'+i))
			if err := db.CreateAccount(ctx, bridge); err != nil {
				errs <- err
				return
			}
			cr, err := db.SpareCrypto(ctx, bridge, "")
			if err == nil {
				err = cr.State.SetMembership(ctx, "!r:x", "@u:x", event.MembershipJoin)
				cr.Close()
			}
			errs <- err
		}()
	}
	for range n {
		if err := <-errs; err != nil {
			t.Fatal(err)
		}
	}
	if len(db.slots) != 0 {
		t.Fatalf("%d connections never given back", len(db.slots))
	}
}
