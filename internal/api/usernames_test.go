// SPDX-License-Identifier: AGPL-3.0-or-later

package api_test

import "testing"

// A name of dots only means something else in a URL path (spec §3.1).
func TestNoDotOnlyUsernames(t *testing.T) {
	e := newEnv(t)
	root := e.user("root")
	for _, name := range []string{".", "..", "..."} {
		if _, err := e.call("POST", "/v1/auth/register", "", J{"username": name, "password": "password-1"}, nil); err == nil || err.Code != "bad_request" {
			t.Errorf("signing up as %q: %+v, want bad_request", name, err)
		}
		if _, err := root.call("POST", "/v1/admin/users", J{"username": name, "password": "password-1"}, nil); err == nil || err.Code != "bad_request" {
			t.Errorf("an admin making %q: %+v, want bad_request", name, err)
		}
		if _, err := root.call("POST", "/v1/bots", J{"username": name, "display_name": "B"}, nil); err == nil || err.Code != "bad_request" {
			t.Errorf("a bot named %q: %+v, want bad_request", name, err)
		}
	}
	e.user("a.b")
}
