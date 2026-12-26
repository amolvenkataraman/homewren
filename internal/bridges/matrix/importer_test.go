// SPDX-License-Identifier: AGPL-3.0-or-later

package matrix

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/base64"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"

	"maunium.net/go/mautrix"
	"maunium.net/go/mautrix/id"

	"homewren/internal/bridgehost"
)

func (b *legacyBox) seal(label, plain string) string {
	n := make([]byte, b.aead.NonceSize())
	_, _ = rand.Read(n)
	return "v1:" + base64.RawURLEncoding.EncodeToString(b.aead.Seal(n, n, []byte(plain), []byte(label)))
}

type legacyEnv struct {
	*env
	charlie *mautrix.Client
	sync    func()
	read    *[]string
	room    id.RoomID
	conv    string
	src     ImportSource
	dst     *DB
}

// legacy makes an external gateway's data from a running bridge with an
// encrypted chat, stopped, and an empty homewren database to move it to.
func legacy(t *testing.T) *legacyEnv {
	t.Helper()
	e := setup(t)
	// The gateway's pickle key comes from its secret key: log in again with it.
	e.gw.Close()
	raw := make([]byte, 32)
	_, _ = rand.Read(raw)
	key := base64.StdEncoding.EncodeToString(raw)
	box, err := newLegacyBox(key)
	if err != nil {
		t.Fatal(err)
	}
	if err := e.db.ForgetBridge(e.ctx, bridgeID); err != nil {
		t.Fatal(err)
	}
	if err := e.db.CreateAccount(e.ctx, bridgeID); err != nil {
		t.Fatal(err)
	}
	e.hs.AddUser("@alice:home.example", "alice-matrix-pw")
	acct := e.hs.Client(t, aliceMX)
	e.newGateway()
	cr, err := e.db.SpareCrypto(e.ctx, bridgeID, "")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(cr.Close)
	e.cr, e.gw.cfg.Crypto = cr, cr
	if err := e.st.SaveAccount(e.ctx, &Account{UserID: aliceMX, DeviceID: acct.DeviceID.String(), Homeserver: e.hs.Server.URL}); err != nil {
		t.Fatal(err)
	}
	e.creds = Creds{AccessToken: acct.AccessToken, PickleKey: box.derive("crypto-pickle")}
	if err := e.gw.Start(e.ctx, e.creds); err != nil {
		t.Fatal(err)
	}
	l := &legacyEnv{env: e, charlie: e.hs.Client(t, charlieMX)}
	l.sync, l.read = remoteCrypto(t, e.ctx, l.charlie)
	l.room = e.encryptedRoom(l.charlie)
	l.sync()
	l.conv = e.h.ConvByRemote(l.room.String())
	e.h.Say(t, l.conv, "alice", "from the old gateway")
	e.pump()
	e.gw.Close()

	a := e.st.Account()
	cursor, _ := e.st.Cursor()
	ls := map[string]any{
		"started": true, "cursor": cursor, "bridge_device": e.st.BridgeDevice(),
		"accounts": map[string]any{"alice": map[string]any{"addr": "alice", "user_id": a.UserID, "device_id": a.DeviceID, "homeserver": a.Homeserver,
			"token": box.seal("token:alice", e.creds.AccessToken), "next_batch": a.NextBatch, "created": a.Created / 1000}},
		"portals": map[string]any{l.room.String(): e.st.Portal(l.room.String())},
	}
	b, _ := json.Marshal(ls)
	l.src = ImportSource{StateFile: filepath.Join(t.TempDir(), "hcp-matrix-state.json"), SecretKey: key, Scope: testScope, TestMode: true}
	if err := os.WriteFile(l.src.StateFile, b, 0o600); err != nil {
		t.Fatal(err)
	}
	sep := "?"
	dsn := os.Getenv("DATABASE_URL")
	if strings.Contains(dsn, "?") {
		sep = "&"
	}
	l.src.CryptoDB, err = sql.Open("pgx", dsn+sep+"search_path="+bridgehost.AccountSchemas(e.db.schema, bridgeID)[0])
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { l.src.CryptoDB.Close() })
	l.dst = testDB(t)
	return l
}

func (l *legacyEnv) imp(record func(context.Context, *sql.Tx, *Imported) error) (*Imported, error) {
	if record == nil {
		record = func(context.Context, *sql.Tx, *Imported) error { return nil }
	}
	return Import(l.ctx, l.src, l.dst, bridgeID, "alice", record)
}

// rows counts what the destination holds of the bridge.
func (l *legacyEnv) rows() int {
	l.t.Helper()
	n := 0
	for _, q := range []string{`SELECT count(*) FROM accounts`, `SELECT count(*) FROM portals`, `SELECT count(*) FROM bridges`} {
		var c int
		if err := l.dst.Main.QueryRowContext(l.ctx, q).Scan(&c); err != nil {
			l.t.Fatal(err)
		}
		n += c
	}
	for _, s := range bridgehost.AccountSchemas(l.dst.schema, bridgeID) {
		d, err := deviceIn(l.ctx, l.dst.Main, s, bridgeID)
		if err != nil {
			l.t.Fatal(err)
		}
		if d != "" {
			n++
		}
	}
	return n
}

func (l *legacyEnv) gatewayState() bool {
	raw, err := os.ReadFile(l.src.StateFile)
	return err == nil && json.Valid(raw)
}

func TestImport(t *testing.T) {
	l := legacy(t)
	im, err := l.imp(nil)
	if err != nil {
		t.Fatal(err)
	}
	if im.Account.DeviceID != l.st.Account().DeviceID || im.AccessToken != l.creds.AccessToken || im.Portals != 1 || im.CryptoRows["crypto_account"] != 1 || im.CryptoRows["crypto_olm_session"] == 0 {
		t.Fatalf("imported %+v", im)
	}
	// The old gateway can't start: it reads its state file as JSON.
	if l.gatewayState() {
		t.Fatal("the gateway could start again")
	}
	if _, err := l.imp(nil); err == nil || !strings.Contains(err.Error(), "moved already") {
		t.Fatalf("a second import: %v", err)
	}
	// The same device goes on in the new place, encrypted, no login.
	l.db = l.dst
	l.newGateway()
	if l.cr, err = l.dst.CryptoFor(l.ctx, bridgeID, im.Account.DeviceID); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(l.cr.Close)
	l.gw.cfg.Crypto = l.cr
	l.creds = Creds{AccessToken: im.AccessToken, PickleKey: im.PickleKey}
	if err := l.gw.Start(l.ctx, l.creds); err != nil {
		t.Fatal(err)
	}
	l.h.Say(t, l.conv, "alice", "from homewren")
	l.pump()
	l.sync()
	if got := strings.Join(*l.read, ","); got != "from the old gateway,from homewren" {
		t.Fatalf("Charlie read %q", got)
	}
	if _, err := l.charlie.SendText(l.ctx, l.room, "hello homewren"); err != nil {
		t.Fatal(err)
	}
	l.pump()
	if m := lastMsg(t, l.h.Messages(l.conv)); m.Body.Text != "hello homewren" {
		t.Fatalf("Alice read %q", m.Body.Text)
	}
}

// Finding 3: a gateway that runs holds its lock.
func TestImportRunningGateway(t *testing.T) {
	l := legacy(t)
	f, err := os.Create(l.src.StateFile + ".lock")
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	if err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		t.Fatal(err)
	}
	if _, err := l.imp(nil); !errors.Is(err, ErrGatewayRunning) {
		t.Fatalf("imported from a running gateway: %v", err)
	}
	if !l.gatewayState() || l.rows() != 0 {
		t.Fatal("something changed")
	}
	f.Close()
	// And the import holds it to the end.
	if _, err := l.imp(func(context.Context, *sql.Tx, *Imported) error {
		if _, err := lockGateway(l.src.StateFile); !errors.Is(err, ErrGatewayRunning) {
			t.Errorf("the gateway could start during the import: %v", err)
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
}

// Finding 4: a failed import leaves nothing, so a retry can't mix in old
// Olm state; an import onto any existing device is refused.
func TestImportFailsWhole(t *testing.T) {
	l := legacy(t)
	boom := errors.New("boom")
	if _, err := l.imp(func(context.Context, *sql.Tx, *Imported) error { return boom }); !errors.Is(err, boom) {
		t.Fatal(err)
	}
	if n := l.rows(); n != 0 || !l.gatewayState() {
		t.Fatalf("a failed import left %d rows; gateway state there: %v", n, l.gatewayState())
	}
	if _, err := l.imp(nil); err != nil {
		t.Fatalf("the retry: %v", err)
	}
	// Force the state file back: the crypto account alone must refuse it.
	if err := moveBack(l.src.StateFile); err != nil {
		t.Fatal(err)
	}
	if err := func() error { _, err := l.dst.Main.ExecContext(l.ctx, `DELETE FROM accounts`); return err }(); err != nil {
		t.Fatal(err)
	}
	_, err := l.imp(nil)
	if err == nil || !strings.Contains(err.Error(), "already has built-in state") || !strings.Contains(err.Error(), "Don't delete the bridge") {
		t.Fatalf("imported over an existing device: %v", err)
	}
	if !l.gatewayState() {
		t.Fatal("the refused import took the gateway's state away")
	}
}

func TestImportUndo(t *testing.T) {
	l := legacy(t)
	orig, _ := os.ReadFile(l.src.StateFile)
	none := func(context.Context, *sql.Tx) error { return nil }
	if err := Undo(l.ctx, l.src.StateFile, l.dst, bridgeID, none); err == nil {
		t.Fatal("undid nothing")
	}
	if _, err := l.imp(nil); err != nil {
		t.Fatal(err)
	}
	if err := Undo(l.ctx, l.src.StateFile, l.dst, bridgeID, none); err != nil {
		t.Fatal(err)
	}
	if back, _ := os.ReadFile(l.src.StateFile); string(back) != string(orig) || l.rows() != 0 {
		t.Fatal("not as before the import")
	}
	// Again, and this time it runs: no way back.
	if err := l.dst.CreateAccount(l.ctx, bridgeID); err != nil {
		t.Fatal(err)
	}
	if _, err := l.imp(nil); err != nil {
		t.Fatal(err)
	}
	st, err := OpenStore(l.ctx, l.dst.Main, bridgeID, "alice")
	if err != nil {
		t.Fatal(err)
	}
	if err := st.MarkNow(l.ctx, markRan, "DEV"); err != nil {
		t.Fatal(err)
	}
	if err := Undo(l.ctx, l.src.StateFile, l.dst, bridgeID, none); err == nil || !strings.Contains(err.Error(), "already run") {
		t.Fatalf("undone after it ran: %v", err)
	}
	if l.gatewayState() || l.rows() == 0 {
		t.Fatal("a refused undo changed something")
	}
}

// Finding 12: a homeserver the built-in bridge can't use is refused here.
func TestImportHomeserver(t *testing.T) {
	l := legacy(t)
	for _, c := range []struct {
		hs    string
		test  bool
		hosts []string
		want  string
	}{
		{"http://matrix.example", false, nil, "https"},
		{"https://127.0.0.1:8448", false, []string{"127.0.0.1"}, "-homeserver"},
		{"https://localhost:8448", false, []string{"localhost"}, "-homeserver"},
		{"https://matrix.example", false, []string{"other.example"}, "reaches"},
	} {
		src := l.src
		src.Homeserver, src.TestMode, src.Scope = c.hs, c.test, bridgehost.Scope{Hosts: c.hosts}
		_, err := Import(l.ctx, src, l.dst, bridgeID, "alice", func(context.Context, *sql.Tx, *Imported) error { return nil })
		if err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s: %v", c.hs, err)
		}
	}
	if !l.gatewayState() || l.rows() != 0 {
		t.Fatal("a refused import changed something")
	}
}

// The external gateway's state file decodes into the portals, links,
// reactions and bridged people it holds (its JSON names, snake_case).
func TestLegacyStateDecodes(t *testing.T) {
	const state = `{"cursor":199,"started":true,"bridge_device":"d_1",
	 "accounts":{"alice":{"addr":"alice","user_id":"@alice:home.example","device_id":"DEV","homeserver":"https://home.example","token":"x","next_batch":"s1","created":1}},
	 "portals":{"!r:home.example":{"room_id":"!r:home.example","conv_id":"c_1","owner":"alice","direct":true,"encrypted":true,"servers":["home.example"],"reported_encrypted":true,"members":{"alice":true,"matrix/charlie:home.example":true},"created":5}},
	 "links":{"$e":{"event_id":"$e","room_id":"!r:home.example","conv_id":"c_1","msg_id":"m_1","n":3,"sender":"@charlie:home.example","extra":["$f"],"from_hfcp":true}},
	 "reactions":{"$x":{"event_id":"$x","room_id":"!r:home.example","msg_id":"m_1","key":"👍","addr":"alice","sender":"@alice:home.example"}},
	 "ghosts":{"@charlie:home.example":{"user_id":"@charlie:home.example","username":"matrix/charlie:home.example","display_name":"Charlie"}},
	 "handled":{"$e":1,"cmd:$c":2},"echoes":{"k":1}}`
	var ls legacyState
	if err := json.Unmarshal([]byte(state), &ls); err != nil {
		t.Fatal(err)
	}
	p := ls.Portals["!r:home.example"]
	if p == nil || p.RoomID != "!r:home.example" || p.ConvID != "c_1" || p.Owner != "alice" || !p.Direct || !p.Encrypted ||
		p.ReportedEncrypted == nil || !*p.ReportedEncrypted || !p.Members["matrix/charlie:home.example"] || p.Created != 5 {
		t.Fatalf("portal %+v", p)
	}
	l := ls.Links["$e"]
	if l == nil || l.EventID != "$e" || l.RoomID != "!r:home.example" || l.MsgID != "m_1" || l.N != 3 || len(l.Extra) != 1 || !l.FromHFCP {
		t.Fatalf("link %+v", l)
	}
	r := ls.Reactions["$x"]
	if r == nil || r.EventID != "$x" || r.MsgID != "m_1" || r.Key != "👍" || r.Addr != "alice" {
		t.Fatalf("reaction %+v", r)
	}
	if g := ls.Ghosts["@charlie:home.example"]; g == nil || g.Addr != "matrix/charlie:home.example" {
		t.Fatalf("ghost %+v", g)
	}
	if a := ls.Accounts["alice"]; a == nil || a.DeviceID != "DEV" || a.NextBatch != "s1" {
		t.Fatalf("account %+v", a)
	}
}
