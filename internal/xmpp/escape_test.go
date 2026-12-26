// SPDX-License-Identifier: AGPL-3.0-or-later

package xmpp_test

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/url"
	"strings"
	"testing"

	"homewren/internal/store"
	"homewren/internal/xmpp"
)

// bridgeCall is a bridge token's API call, acting as actAs when given.
func (e *env) bridgeCall(token, actAs, method, path string, in, out any) {
	e.t.Helper()
	b, _ := json.Marshal(in)
	req, _ := http.NewRequest(method, e.srv.URL+path, bytes.NewReader(b))
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Content-Type", "application/json")
	if actAs != "" {
		req.Header.Set("HFCP-Act-As", actAs)
	}
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		e.t.Fatal(err)
	}
	defer res.Body.Close()
	if res.StatusCode >= 400 {
		var buf bytes.Buffer
		buf.ReadFrom(res.Body)
		e.t.Fatalf("bridge %s %s: %d %s", method, path, res.StatusCode, buf.String())
	}
	if out != nil {
		json.NewDecoder(res.Body).Decode(out)
	}
}

// TestXEsc: bridged addresses are XEP-0106-escaped JIDs (spec §3.2,
// §14.3): messages, the roster and the answers all use
// matrix\2fbob\3aexample.org@<domain>; a bridged person without a portal
// can't be written to from an XMPP app.
func TestXEscBridgedJIDs(t *testing.T) {
	e := newEnv(t)
	alice := e.user("alice") // admin
	var br struct {
		Bridge store.Bridge
		Token  string
	}
	e.call("POST", "/v1/admin/bridges", alice.token, map[string]any{"owner": "alice", "net": "matrix", "name": "Matrix", "federated": true,
		"reaches": []string{"home.example"}}, &br)
	tok := br.Token
	e.bridgeCall(tok, "", "PUT", "/v1/bridge/users/"+url.PathEscape("matrix/bob:example.org"), map[string]any{"display_name": "Bob"}, nil)
	e.bridgeCall(tok, "", "PUT", "/v1/bridge/users/"+url.PathEscape("matrix/charlie:example.org"), map[string]any{"display_name": "Charlie"}, nil)
	var p store.Conversation
	e.bridgeCall(tok, "", "POST", "/v1/bridge/conversations", map[string]any{"type": "direct", "remote_id": "!dm:example.org",
		"members": []string{"matrix/bob:example.org"}}, &p)

	x := e.login("alice", "laptop")
	bobJID := `matrix\2fbob\3aexample.org@` + domain
	e.bridgeCall(tok, "matrix/bob:example.org", "POST", "/v1/conversations/"+p.ID+"/messages", map[string]any{"txn": "matrix:$1", "type": "msg.text",
		"body": map[string]string{"text": "hi from Matrix"}, "origin": map[string]string{"net": "matrix", "remote_id": "$1"}}, nil)
	m := x.expect("Bob's message", isMsg("hi from Matrix"))
	if !strings.HasPrefix(m.Get("from"), bobJID) {
		t.Fatalf("from %q, want %s: %s", m.Get("from"), bobJID, m)
	}
	// The roster names him by the escaped JID.
	q := x.iq("get", "", `<query xmlns='jabber:iq:roster'/>`).Child("jabber:iq:roster", "query")
	var found bool
	for _, it := range q.Children {
		found = found || it.Get("jid") == bobJID
	}
	if !found {
		t.Fatalf("roster %s", q)
	}
	// An answer to the escaped JID lands in the portal, as alice.
	x.sendf(`<message to='%s' type='chat' id='a1'><body>hello Bob</body></message>`, bobJID)
	waitFor(t, "the answer in the portal", func() bool {
		for _, hm := range alice.history(p.ID) {
			if hm.Body != nil && hm.Body.Text == "hello Bob" && hm.From.Addr == "alice" {
				return true
			}
		}
		return false
	})
	// Charlie has no portal with alice: refused, nothing created.
	x.sendf(`<message to='matrix\2fcharlie\3aexample.org@%s' type='chat' id='a2'><body>hello Charlie</body></message>`, domain)
	x.expect("not-allowed", func(el *xmpp.Element) bool {
		return el.Get("type") == "error" && el.Get("id") == "a2" && strings.Contains(el.String(), "not-allowed")
	})
	var list []store.Conversation
	alice.call("GET", "/v1/conversations", nil, &list)
	if len(list) != 1 {
		t.Fatalf("conversations %d", len(list))
	}
}
