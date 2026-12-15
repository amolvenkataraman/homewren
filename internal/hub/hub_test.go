// SPDX-License-Identifier: AGPL-3.0-or-later

package hub

import "testing"

func TestWakeAndEphemeral(t *testing.T) {
	h := New()
	a := h.Subscribe("u1", "d1", true)
	b := h.Subscribe("u1", "d2", false)
	c := h.Subscribe("u2", "d3", true)
	h.Wake("u1")
	h.Wake("u1") // coalesces
	for _, s := range []*Sub{a, b} {
		select {
		case <-s.Wake:
		default:
			t.Fatal("expected wake")
		}
	}
	select {
	case <-c.Wake:
		t.Fatal("u2 should not wake")
	default:
	}
	h.Ephemeral([]string{"u1", "u2"}, "d3", []byte("x"))
	if len(a.Eph) != 1 || len(c.Eph) != 0 {
		t.Fatalf("ephemeral fan-out wrong: a=%d c=%d", len(a.Eph), len(c.Eph))
	}
	h.KillDevice("u1", "d1")
	<-a.Kill
	h.Unsubscribe(a)
	h.Unsubscribe(b)
	h.Unsubscribe(c)
	if len(h.subs) != 0 {
		t.Fatal("subs should be empty")
	}
}
