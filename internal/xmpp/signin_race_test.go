// SPDX-License-Identifier: AGPL-3.0-or-later

package xmpp_test

import (
	"context"
	"testing"
	"time"

	"homewren/internal/xmpp"
)

// A connection that has given its password but not chosen a resource yet has
// no device to revoke. It must not get a session after the password changed
// or the account was disabled.
func TestUnboundConnectionEndsWithThePassword(t *testing.T) {
	e := newEnv(t)
	e.user("alice")
	root := e.user("root")
	if _, err := e.st.MakeAdmin(context.Background(), "root", ""); err != nil {
		t.Fatal(err)
	}
	for _, x := range []struct {
		what string
		body map[string]any
	}{
		{"a new password", map[string]any{"password": "password-alice"}}, // the same words, a new hash: whoever knew the old one may not
		{"disabling", map[string]any{"disabled": true}},
	} {
		c := e.dial(true)
		c.open()
		if r := c.auth("alice", "password-alice"); r.Name() != "success" {
			t.Fatalf("%s: sign-in: %s", x.what, r)
		}
		c.open()
		if code := root.call("PATCH", "/v1/admin/users/alice", x.body, nil); code != 200 {
			t.Fatalf("%s: %d", x.what, code)
		}
		c.send(`<iq type='set' id='b1'><bind xmlns='urn:ietf:params:xml:ns:xmpp-bind'><resource>late</resource></bind></iq>`)
		r := c.expect("an answer to bind", func(el *xmpp.Element) bool { return el.Name() == "iq" || el.Name() == "error" })
		if r.Name() != "error" || r.Child("", "not-authorized") == nil {
			t.Errorf("bind after %s: %s, want a not-authorized stream error", x.what, r)
		}
		var devices int
		if err := e.st.Pool.QueryRow(context.Background(), `SELECT count(*) FROM devices d JOIN users u ON u.id = d.user_id
			WHERE u.localpart='alice' AND d.name='XMPP: late' AND d.revoked_at IS NULL`).Scan(&devices); err != nil || devices != 0 {
			t.Errorf("after %s: %d devices (%v)", x.what, devices, err)
		}
	}
}

// Between the password and the resource there is a time limit too.
func TestUnboundConnectionTimesOut(t *testing.T) {
	e := newEnv(t, func(c *xmpp.Config) { c.PreAuthTime = time.Second })
	e.user("alice")
	c := e.dial(true)
	c.open()
	if r := c.auth("alice", "password-alice"); r.Name() != "success" {
		t.Fatalf("sign-in: %s", r)
	}
	c.open()
	c.expect("the stream's end", func(el *xmpp.Element) bool { return el.Name() == "error" && el.Child("", "connection-timeout") != nil })

	// Once bound it stays.
	ok := e.login("alice", "desk")
	time.Sleep(1500 * time.Millisecond)
	ok.iq("get", "", `<ping xmlns='urn:xmpp:ping'/>`)
}
