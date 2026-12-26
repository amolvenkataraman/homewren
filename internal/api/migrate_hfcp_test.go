// SPDX-License-Identifier: AGPL-3.0-or-later

package api_test

import (
	"context"
	"io/fs"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/jackc/pgx/v5/pgxpool"

	"homewren/internal/store"
	"homewren/migrations"
)

// migratedTo makes a database with every migration before stop applied.
func migratedTo(t *testing.T, stop string) *pgxpool.Pool {
	t.Helper()
	pool := emptyDB(t)
	before := fstest.MapFS{}
	names, _ := fs.Glob(migrations.FS, "*.sql")
	for _, n := range names {
		if n < stop {
			b, _ := fs.ReadFile(migrations.FS, n)
			before[n] = &fstest.MapFile{Data: b}
		}
	}
	if err := store.Migrate(context.Background(), pool, before); err != nil {
		t.Fatal(err)
	}
	return pool
}

func execAll(t *testing.T, pool *pgxpool.Pool, qs ...string) {
	t.Helper()
	for _, q := range qs {
		if _, err := pool.Exec(context.Background(), q); err != nil {
			t.Fatalf("%s: %v", q, err)
		}
	}
}

// What a server stored while the protocol was called HCP reads as HFCP after
// 0140, and what people wrote stays as it was.
func TestMigrateHFCP(t *testing.T) {
	ctx := context.Background()
	pool := migratedTo(t, "0140")
	const conv, call = "c_00000000000000000000000000000001", "k_00000000000000000000000000000001"
	const party = `{"kind": "server", "name": "b.example", "level": "%s", "why": "%s"}`
	paired := strings.NewReplacer("%s", "secure").Replace(strings.Replace(party, `"why": "%s"`, `"why": "An HCP server paired with this one; the admins compared codes and its key is pinned."`, 1))
	open := strings.NewReplacer("%s", "platform").Replace(strings.Replace(party, `"why": "%s"`, `"why": "Unverified server: an HCP server that proved it holds b.example, but no admin paired it."`, 1))
	snap := `{"id": "` + conv + `", "tier": "hcp", "type": "direct", "title": "My \"tier\": \"hcp\" and \"why\": \"An HCP server\" notes",
		"members": [{"addr": "alice"}, {"addr": "bob@b.example", "network": "hcp", "display_name": "An HCP server"}],
		"security": {"level": "secure", "parties": [` + paired + `, ` + open + `]}}`
	execAll(t, pool,
		`INSERT INTO server_meta (key, value) VALUES ('domain', 'a.example')`,
		`INSERT INTO fed_peers (domain, url, key) VALUES ('b.example', 'https://b.example/v1', '\x00')`,
		`INSERT INTO users (id, localpart, display_name, password_hash) VALUES ('u_a', 'alice', 'Alice', ''), ('u_c', 'charlie', 'Charlie', '')`,
		`INSERT INTO users (id, localpart, display_name, password_hash, domain, network, trust, disabled_at)
			VALUES ('u_b', 'bob@b.example', 'Bob', '!remote', 'b.example', 'hcp', 'paired', now()), ('u_x', 'xmpp:dave@x.example', 'Dave', '!remote', 'x.example', 'xmpp', 'open', now())`,
		`INSERT INTO devices (id, user_id, name, token_hash) VALUES ('d_a', 'u_a', 'phone', '\x01'), ('d_b', 'u_b', 'federation', '\x02')`,
		`UPDATE event_seq SET v = 5`,
		`INSERT INTO conversations (id, type, federation, direct_key, last_n) VALUES ('`+conv+`', 'direct', 'on', 'u_a|u_b', 4)`,
		`INSERT INTO members (conv_id, user_id, role, joined_seq) VALUES ('`+conv+`', 'u_a', 'owner', 1), ('`+conv+`', 'u_b', 'owner', 1)`,
		`INSERT INTO calls (id, conv_id, kind, caller_id, caller_device, state, ended_at, end_reason) VALUES ('`+call+`', '`+conv+`', 'audio', 'u_a', 'd_a', 'ended', now(), 'missed')`,
		`INSERT INTO messages (id, conv_id, n, seq, sender_id, device_id, txn, txn_hash, type, body, fallback, call_id) VALUES
			('m_00000000000000000000000000000001', '`+conv+`', 1, 2, 'u_a', 'd_a', 'hcp.call:`+call+`', '\x01', 'hcp.call', NULL, 'Missed voice call', '`+call+`'),
			('m_00000000000000000000000000000002', '`+conv+`', 2, 3, 'u_a', 'd_a', 'hcp.recording:r_1', '\x02', 'hcp.recording', NULL, 'Recording', NULL),
			('m_00000000000000000000000000000003', '`+conv+`', 3, 4, 'u_b', 'd_b', 'm_00000000000000000000000000000003', '\x03', 'hcp.call', NULL, 'Missed voice call', NULL),
			('m_00000000000000000000000000000004', '`+conv+`', 4, 5, 'u_a', 'd_a', 'hcp.mine', '\x04', 'msg.text', '{"text": "hcp.call \"tier\": \"hcp\""}', NULL, NULL)`,
		`INSERT INTO events (seq, conv_id, type, data) VALUES (1, '`+conv+`', 'conv.created', '`+snap+`')`,
		`INSERT INTO events (seq, conv_id, type, data) SELECT seq, conv_id, 'msg.new', jsonb_build_object('id', id) FROM messages`,
		`INSERT INTO events (seq, user_id, type, data) VALUES (0, 'u_a', 'request.new', '{"conv": "`+conv+`", "from": {"addr": "bob@b.example", "network": "hcp", "trust": "paired"}}')`,
		`INSERT INTO contact_rules (user_id, network, strangers, contacts, paired) VALUES ('u_a', 'hcp', 'refuse', false, false), ('u_a', 'xmpp', 'refuse', true, true), ('u_a', 'hfcp', 'allow', true, true)`,
		`INSERT INTO contact_allow (user_id, network, match) VALUES ('u_a', 'hcp', 'bob@b.example'), ('u_a', 'hfcp', 'bob@b.example'), ('u_a', 'xmpp', 'x.example')`,
		`INSERT INTO children (user_id, stage, new_people, group_people, paired, links, prior_reach) VALUES ('u_c', 'approved', 'guardians', true, true, false, 'open')`,
		`INSERT INTO guardians (child_id, guardian_id) VALUES ('u_c', 'u_a')`,
		`INSERT INTO child_people (child_id, addr, state, name) VALUES ('u_c', 'bob@b.example', 'approved', 'Bob')`,
		`INSERT INTO child_people (child_id, addr, state, name, network, asked_at) VALUES ('u_c', 'dave@x.example', 'asked', 'Dave', 'xmpp', now())`,
		`INSERT INTO child_trust_asks (child_id, addr, name) VALUES ('u_c', 'bob@b.example', 'Bob')`,
	)
	if err := store.Migrate(ctx, pool, migrations.FS); err != nil {
		t.Fatal(err)
	}
	st := store.New(pool, "a.example", 50)
	if err := st.Init(ctx, "https://a.example"); err != nil {
		t.Fatal(err)
	}

	c, err := st.GetConversation(ctx, "u_a", conv)
	if err != nil {
		t.Fatal(err)
	}
	if c.Tier != "hfcp" || c.Security.Level != store.LevelSecure {
		t.Errorf("tier %q, lock %+v", c.Tier, c.Security)
	}
	for _, m := range c.Members {
		if m.Addr == "bob@b.example" && m.Network != store.NetworkHFCP {
			t.Errorf("bob: %+v", m)
		}
	}
	msgs, _, err := st.History(ctx, "u_a", conv, 0, 10)
	if err != nil || len(msgs) != 4 {
		t.Fatalf("history: %d messages, %v", len(msgs), err)
	}
	types := map[int64]string{}
	for _, m := range msgs {
		types[m.N] = m.Type
		if m.N == 1 && (m.Call == nil || m.Call.ID != call || m.Txn != "") {
			t.Errorf("call entry %+v", m)
		}
		if m.N == 4 && (m.Txn != "hcp.mine" || m.Body == nil || m.Body.Text != `hcp.call "tier": "hcp"`) {
			t.Errorf("what alice wrote changed: %+v", m)
		}
	}
	if types[1] != "hfcp.call" || types[2] != "hfcp.recording" || types[3] != "hfcp.call" || types[4] != "msg.text" {
		t.Errorf("types %v", types)
	}
	var txns string
	pool.QueryRow(ctx, `SELECT string_agg(txn, ' ' ORDER BY n) FROM messages`).Scan(&txns)
	if want := "hfcp.call:" + call + " hfcp.recording:r_1 m_00000000000000000000000000000003 hcp.mine"; txns != want {
		t.Errorf("txns %q, want %q", txns, want)
	}

	evs, _, err := st.EventsAfter(ctx, "u_a", -1, 50)
	if err != nil {
		t.Fatal(err)
	}
	seen := map[string]string{}
	for _, e := range evs {
		seen[e.Type] = string(e.Data)
	}
	for _, want := range []string{`"tier": "hfcp"`, `"network": "hfcp"`, `"why": "An HFCP server paired`, `"why": "Unverified server: an HFCP server that`,
		`My \"tier\": \"hcp\" and \"why\": \"An HCP server\" notes`, `"display_name": "An HCP server"`} {
		if !strings.Contains(seen["conv.created"], want) {
			t.Errorf("conv.created lacks %s: %s", want, seen["conv.created"])
		}
	}
	if !strings.Contains(seen["request.new"], `"network": "hfcp"`) {
		t.Errorf("request.new: %s", seen["request.new"])
	}

	rules, err := st.GetContactRules(ctx, "u_a", true, true)
	if err != nil {
		t.Fatal(err)
	}
	for _, r := range rules.Networks {
		if r.Network == store.NetworkHFCP && (r.Strangers != store.StrangersRefuse || r.Contacts || r.Paired == nil || *r.Paired) {
			t.Errorf("rule %+v", r)
		}
	}
	if len(rules.Allow) != 2 || rules.Allow[0].Network != store.NetworkHFCP || rules.Allow[1].Network != store.NetworkXMPP {
		t.Errorf("allowlist %+v", rules.Allow)
	}
	if d, err := st.DecideFor(ctx, "u_a", "bob@b.example", "b.example", true); err != nil || d != store.Allow {
		t.Errorf("bob, on the list: %v %v", d, err)
	}
	if d, err := st.DecideFor(ctx, "u_a", "eve@b.example", "b.example", true); err != nil || d != store.Refuse {
		t.Errorf("eve, refused by the rule: %v %v", d, err)
	}

	kids, err := st.Children(ctx, store.User{ID: "u_a"})
	if err != nil || len(kids) != 1 {
		t.Fatalf("children %v %v", kids, err)
	}
	for _, p := range kids[0].People {
		if want := map[string]string{"bob@b.example": "hfcp", "dave@x.example": "xmpp"}[p.Addr]; p.Network != want {
			t.Errorf("%s: network %q", p.Addr, p.Network)
		}
	}
	if len(kids[0].TrustAsks) != 1 || kids[0].TrustAsks[0].Network != "hfcp" {
		t.Errorf("asks %+v", kids[0].TrustAsks)
	}
	execAll(t, pool, `INSERT INTO child_people (child_id, addr, state) VALUES ('u_c', 'frank@b.example', 'approved')`,
		`INSERT INTO child_trust_asks (child_id, addr) VALUES ('u_c', 'frank@b.example')`)
	var old int
	if err := pool.QueryRow(ctx, `SELECT (SELECT count(*) FROM child_people WHERE network = 'hcp') + (SELECT count(*) FROM child_trust_asks WHERE network = 'hcp')`).Scan(&old); err != nil || old != 0 {
		t.Errorf("%d rows get the old default (%v)", old, err)
	}
}
