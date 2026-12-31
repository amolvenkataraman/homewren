// SPDX-License-Identifier: AGPL-3.0-or-later

package store

import "testing"

func TestBodyValidateTrimsWhitespaceAndShiftsSpans(t *testing.T) {
	b := &Body{
		Text: "  \n\t@alice hello world\n  ",
		Spans: []Span{
			{T: "mention", S: 4, E: 10, Addr: "alice@example.com"},
			{T: "bold", S: 11, E: 16},
			{T: "italic", S: 0, E: 2}, // entirely in trimmed leading whitespace
		},
	}
	if err := b.Validate(); err != nil {
		t.Fatalf("Validate: %v", err)
	}
	if b.Text != "@alice hello world" {
		t.Fatalf("Text = %q, want %q", b.Text, "@alice hello world")
	}
	if len(b.Spans) != 2 {
		t.Fatalf("len(Spans) = %d, want 2: %+v", len(b.Spans), b.Spans)
	}
	if b.Spans[0].S != 0 || b.Spans[0].E != 6 {
		t.Fatalf("Spans[0] = %+v, want [0,6)", b.Spans[0])
	}
	if b.Spans[1].S != 7 || b.Spans[1].E != 12 {
		t.Fatalf("Spans[1] = %+v, want [7,12)", b.Spans[1])
	}
}
