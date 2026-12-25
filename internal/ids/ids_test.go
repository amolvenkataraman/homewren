// SPDX-License-Identifier: AGPL-3.0-or-later

package ids

import "testing"

func TestNew(t *testing.T) {
	m := New(Message)
	if !ValidMessage(m) {
		t.Fatalf("bad message id %q", m)
	}
	c := New(Conversation)
	if !ValidConv(c) {
		t.Fatalf("bad conv id %q", c)
	}
	if k := New(Call); !ValidCall(k) || ValidCall(c) {
		t.Fatalf("bad call id %q", k)
	}
	a, b := New(User), New(User)
	if !ValidUser(a) {
		t.Fatalf("bad user id %q", a)
	}
	if a >= b {
		t.Fatalf("UUIDv7 ids should sort by creation: %s >= %s", a, b)
	}
}

func TestLocalpart(t *testing.T) {
	for _, ok := range []string{"alice", "a.b-c_d", "0"} {
		if !ValidLocalpart(ok) {
			t.Errorf("%q should be valid", ok)
		}
	}
	for _, bad := range []string{"", "Alice", "a@b", "a b", string(make([]byte, 65))} {
		if ValidLocalpart(bad) {
			t.Errorf("%q should be invalid", bad)
		}
	}
	for name, ok := range map[string]bool{".": false, "..": false, "...": false, ".a": true, "-": true} {
		if ValidUsername(name) != ok {
			t.Errorf("ValidUsername(%q) should be %v", name, ok)
		}
	}
}
