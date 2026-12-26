// SPDX-License-Identifier: AGPL-3.0-or-later

package api_test

import (
	"context"
	"fmt"
	"testing"
	"time"

	"homewren/internal/auth"
)

// A sign-in that is still checking the old password when the password changes
// or the account is disabled gets no session out of it (spec §5.3): checking
// takes a tenth of a second or more, and nothing would close it afterwards.
func TestLoginInFlight(t *testing.T) {
	e := newEnv(t)
	root, alice := e.user("root"), e.user("alice")
	type login struct {
		token string
		err   *apiErr
	}
	start := func(password string) chan login {
		out := make(chan login, 3)
		for range cap(out) {
			go func() {
				var r struct{ Token string }
				_, err := e.call("POST", "/v1/auth/login", "", J{"username": "alice", "password": password}, &r)
				out <- login{r.Token, err}
			}()
		}
		return out
	}
	works := func(tok string) bool {
		_, err := e.call("GET", "/v1/me", tok, nil, nil)
		return tok != "" && err == nil
	}
	password := "password-alice"
	refused := 0
	for i := range 6 {
		next := fmt.Sprintf("new-password-%d", i)
		hash, err := auth.HashPassword(next) // ready beforehand, so the change comes while they check the old one
		if err != nil {
			t.Fatal(err)
		}
		logins := start(password)
		time.Sleep(20 * time.Millisecond)
		if _, err := e.st.ChangePassword(context.Background(), alice.user.ID, hash, ""); err != nil {
			t.Fatal(err)
		}
		for range cap(logins) {
			l := <-logins
			if works(l.token) {
				t.Errorf("round %d: a sign-in with the old password works after the change", i)
			}
			if l.err != nil {
				refused++
				if l.err.Code != "auth.invalid" {
					t.Errorf("round %d: refused with %+v, want auth.invalid", i, l.err)
				}
			}
		}
		password = next
		e.api.LoginBackoff().Success("alice")
	}
	for i := range 4 {
		logins := start(password)
		time.Sleep(time.Duration(20+15*i) * time.Millisecond)
		root.must("PATCH", "/v1/admin/users/alice", J{"disabled": true}, nil)
		var toks []string
		for range cap(logins) {
			l := <-logins
			toks = append(toks, l.token)
			if l.err != nil && l.err.Code != "auth.disabled" {
				t.Errorf("round %d: refused with %+v, want auth.disabled", i, l.err)
			}
		}
		root.must("PATCH", "/v1/admin/users/alice", J{"disabled": false}, nil)
		for _, tok := range toks {
			if works(tok) {
				t.Errorf("round %d: a session made while the account was being disabled came back with it", i)
			}
		}
	}
	if refused == 0 {
		t.Error("no sign-in was in flight during a change: this test shows nothing")
	}
	if !works(e.loginWith("alice", password).token) {
		t.Error("an ordinary sign-in fails")
	}
}

// loginWith is login with another password than the test users' usual one.
func (e *env) loginWith(name, password string) *client {
	e.t.Helper()
	var out struct{ Token string }
	if _, err := e.call("POST", "/v1/auth/login", "", J{"username": name, "password": password}, &out); err != nil {
		e.t.Fatalf("login %s: %+v", name, err)
	}
	return &client{e: e, token: out.Token}
}
