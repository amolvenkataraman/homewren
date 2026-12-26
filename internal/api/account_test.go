// SPDX-License-Identifier: AGPL-3.0-or-later

package api_test

import (
	"strings"
	"testing"
	"time"
)

// 34. Your account: profile, avatar, password, devices.
func TestA34Account(t *testing.T) {
	e := newEnv(t)
	alice, bob := e.user("alice"), e.user("bob")

	var me struct {
		Addr        string  `json:"addr"`
		DisplayName string  `json:"display_name"`
		Admin       bool    `json:"admin"`
		Avatar      *string `json:"avatar"`
	}
	alice.must("GET", "/v1/me", nil, &me)
	if !me.Admin {
		t.Fatalf("first account should be an admin: %+v", me)
	}
	bob.must("GET", "/v1/me", nil, &me)
	if me.Admin {
		t.Fatal("second account is an admin")
	}

	// Profile.
	var m map[string]any
	bob.must("PATCH", "/v1/me", map[string]any{"display_name": "  Bobby  "}, &m)
	if m["display_name"] != "Bobby" {
		t.Fatalf("display name: %v", m["display_name"])
	}
	if st, err := bob.call("PATCH", "/v1/me", map[string]any{"display_name": ""}, nil); st != 400 {
		t.Fatalf("empty name: %d %+v", st, err)
	}
	f := bob.upload(pngBytes(t, 64, 64), "image/png")
	bob.must("PATCH", "/v1/me", map[string]any{"avatar": f.ID}, &m)
	if m["avatar"] != f.ID {
		t.Fatalf("avatar: %v", m["avatar"])
	}
	if u, _ := m["avatar_url"].(string); !strings.Contains(u, "variant=thumb") {
		t.Fatalf("avatar_url: %v", m["avatar_url"])
	}
	var conv struct {
		Members []struct {
			Addr      string `json:"addr"`
			AvatarURL string `json:"avatar_url"`
		} `json:"members"`
	}
	alice.must("GET", "/v1/conversations/"+alice.direct(bob).ID, nil, &conv)
	for _, mb := range conv.Members {
		if mb.Addr == "bob" {
			res, _ := e.raw("GET", strings.TrimPrefix(mb.AvatarURL, e.srv.URL), "", nil, "")
			if res.StatusCode != 200 || res.Header.Get("Content-Type") != "image/png" {
				t.Fatalf("member avatar_url %q: %d %s", mb.AvatarURL, res.StatusCode, res.Header.Get("Content-Type"))
			}
		}
	}
	if res, _ := e.raw("GET", "/v1/media/"+f.ID, alice.token, nil, ""); res.StatusCode != 200 {
		t.Fatalf("others can't read an avatar: %d", res.StatusCode)
	}
	af := alice.upload(pngBytes(t, 8, 9), "image/png")
	if st, _ := bob.call("PATCH", "/v1/me", map[string]any{"avatar": af.ID}, nil); st != 400 {
		t.Fatalf("someone else's upload as avatar: %d", st)
	}
	txt := bob.upload([]byte("hello"), "text/plain")
	if st, _ := bob.call("PATCH", "/v1/me", map[string]any{"avatar": txt.ID}, nil); st != 400 {
		t.Fatalf("non-image avatar: %d", st)
	}
	bob.must("PATCH", "/v1/me", map[string]any{"avatar": nil}, &m)
	if m["avatar"] != nil {
		t.Fatalf("avatar not cleared: %v", m["avatar"])
	}

	// Password.
	if st, err := bob.call("POST", "/v1/me/password", map[string]string{"old": "nope-nope", "new": "new-password-1"}, nil); st != 403 || err.Code != "auth.invalid" || err.Msg != "the current password is wrong" {
		t.Fatalf("wrong old password: %d %+v", st, err)
	}
	if st, _ := bob.call("POST", "/v1/me/password", map[string]string{"old": "password-bob", "new": "short"}, nil); st != 400 {
		t.Fatalf("short new password: %d", st)
	}
	// Changing the password ends every other session (open sockets too),
	// as an admin's reset does; the device that changed it stays signed in.
	phone := e.login("bob", "phone")
	phoneWS := phone.ws(0)
	bob.must("POST", "/v1/me/password", map[string]string{"old": "password-bob", "new": "new-password-1"}, nil)
	if st, _ := phone.call("GET", "/v1/me", nil, nil); st != 401 {
		t.Fatalf("another session survived a password change: %d", st)
	}
	if _, ok := phoneWS.try(3 * time.Second); ok {
		if _, ok := phoneWS.try(3 * time.Second); ok {
			t.Fatal("the other session's WebSocket stayed open")
		}
	}
	bob.must("GET", "/v1/me", nil, nil)
	if st, _ := e.call("POST", "/v1/auth/login", "", map[string]string{"username": "bob", "password": "password-bob"}, nil); st != 401 {
		t.Fatalf("old password still works: %d", st)
	}
	var lr struct{ Token string }
	e.call("POST", "/v1/auth/login", "", map[string]string{"username": "bob", "password": "new-password-1", "device_name": "laptop"}, &lr)
	if lr.Token == "" {
		t.Fatal("new password doesn't work")
	}
	bob2 := &client{e: e, token: lr.Token}

	// Devices.
	var devs []struct {
		ID, Name string
		Current  bool
	}
	bob.must("GET", "/v1/me/devices", nil, &devs)
	if len(devs) != 2 {
		t.Fatalf("devices: %+v", devs)
	}
	var other string
	for _, d := range devs {
		if d.Current != (d.ID == bob.device) {
			t.Fatalf("current flag wrong: %+v", devs)
		}
		if !d.Current {
			other = d.ID
		}
	}
	if st, _ := alice.call("DELETE", "/v1/me/devices/"+other, nil, nil); st != 404 {
		t.Fatalf("revoked someone else's device: %d", st)
	}
	if st := bob.must("DELETE", "/v1/me/devices/"+other, nil, nil); st != 204 {
		t.Fatalf("revoke: %d", st)
	}
	if st, _ := bob2.call("GET", "/v1/me", nil, nil); st != 401 {
		t.Fatalf("revoked token still works: %d", st)
	}
}

// 35. Administration: admin-only access, settings, accounts, disabling, last admin.
func TestA35Admin(t *testing.T) {
	e := newEnv(t)
	alice, bob, carol := e.user("alice"), e.user("bob"), e.user("carol")

	if st, err := bob.call("GET", "/v1/admin/users", nil, nil); st != 403 || err.Code != "forbidden" {
		t.Fatalf("non-admin: %d %+v", st, err)
	}
	var users []struct {
		Addr            string
		Admin, Disabled bool
		Devices         int
	}
	alice.must("GET", "/v1/admin/users", nil, &users)
	if len(users) != 3 || users[0].Addr != "alice" || !users[0].Admin || users[1].Devices != 1 {
		t.Fatalf("users: %+v", users)
	}

	// Settings.
	var set struct {
		Registration string
		GroupLimit   int `json:"group_limit"`
	}
	alice.must("PATCH", "/v1/admin/settings", map[string]any{"registration": "closed", "group_limit": 3}, &set)
	if set.Registration != "closed" || set.GroupLimit != 3 {
		t.Fatalf("settings: %+v", set)
	}
	if st, _ := alice.call("PATCH", "/v1/admin/settings", map[string]any{"group_limit": 1}, nil); st != 400 {
		t.Fatalf("group_limit 1: %d", st)
	}
	if st, _ := alice.call("PATCH", "/v1/admin/settings", map[string]any{"registration": "maybe"}, nil); st != 400 {
		t.Fatalf("bad registration: %d", st)
	}
	if st, _ := e.call("POST", "/v1/auth/register", "", map[string]string{"username": "eve", "password": "password-eve"}, nil); st != 403 {
		t.Fatalf("registration still open: %d", st)
	}
	var disc map[string]any
	e.call("GET", "/.well-known/hfcp", "", nil, &disc)
	if disc["registration"] != "closed" || disc["limits"].(map[string]any)["group_size"].(float64) != 3 {
		t.Fatalf("discovery: %v", disc)
	}
	alice.must("POST", "/v1/admin/users", map[string]any{"username": "Dave", "password": "password-dave", "display_name": "Dave D"}, nil)
	dave := e.login("dave", "dave-1")
	if st, err := alice.call("POST", "/v1/conversations", map[string]any{"type": "group", "members": []string{"bob", "carol", "dave"}}, nil); st != 422 && (err == nil || err.Code != "limit.group_size") {
		t.Fatalf("group limit: %d %+v", st, err)
	}
	if st, err := alice.call("POST", "/v1/admin/users", map[string]any{"username": "dave", "password": "password-dave"}, nil); err == nil || err.Code != "conflict.username" {
		t.Fatalf("duplicate: %d %+v", st, err)
	}
	alice.must("PATCH", "/v1/admin/settings", map[string]any{"group_limit": 50}, nil)

	// Disabling ends sessions and blocks login; the password check comes first.
	g := alice.group("Family", bob, carol)
	var out struct{ Disabled bool }
	alice.must("PATCH", "/v1/admin/users/bob", map[string]any{"disabled": true}, &out)
	if !out.Disabled {
		t.Fatal("not disabled")
	}
	if st, _ := bob.call("GET", "/v1/me", nil, nil); st != 401 {
		t.Fatalf("disabled user's token works: %d", st)
	}
	if st, err := e.call("POST", "/v1/auth/login", "", map[string]string{"username": "bob", "password": "password-bob"}, nil); st != 403 || err.Code != "auth.disabled" {
		t.Fatalf("disabled login: %d %+v", st, err)
	}
	if st, err := e.call("POST", "/v1/auth/login", "", map[string]string{"username": "bob", "password": "wrong-password"}, nil); st != 401 || err.Code != "auth.invalid" {
		t.Fatalf("disabled + wrong password should look like any wrong password: %d %+v", st, err)
	}
	var found []map[string]any
	carol.must("GET", "/v1/users?q=b", nil, &found)
	if len(found) != 0 {
		t.Fatalf("disabled user in directory: %v", found)
	}
	carol.say(g.ID, "still works") // conversations carry on
	alice.must("PATCH", "/v1/admin/users/bob", map[string]any{"disabled": false}, nil)
	bob = e.login("bob", "bob-2")

	// A new password from an admin ends sessions too.
	alice.must("PATCH", "/v1/admin/users/dave", map[string]any{"password": "reset-password-1", "display_name": "Dave"}, nil)
	if st, _ := dave.call("GET", "/v1/me", nil, nil); st != 401 {
		t.Fatalf("password reset kept the session: %d", st)
	}

	// The last admin stays.
	if st, _ := alice.call("PATCH", "/v1/admin/users/alice", map[string]any{"admin": false}, nil); st != 403 {
		t.Fatalf("demoted the last admin: %d", st)
	}
	if st, _ := alice.call("PATCH", "/v1/admin/users/alice", map[string]any{"disabled": true}, nil); st != 403 {
		t.Fatalf("disabled the last admin: %d", st)
	}
	alice.must("PATCH", "/v1/admin/users/carol", map[string]any{"admin": true}, nil)
	alice.must("PATCH", "/v1/admin/users/alice", map[string]any{"admin": false}, nil)
	if st, _ := alice.call("GET", "/v1/admin/users", nil, nil); st != 403 {
		t.Fatalf("demoted admin still has access: %d", st)
	}
	carol.must("GET", "/v1/admin/settings", nil, nil)
	if st, _ := carol.call("PATCH", "/v1/admin/users/nobody", map[string]any{"admin": true}, nil); st != 404 {
		t.Fatalf("unknown user: %d", st)
	}
}
