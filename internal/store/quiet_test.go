// SPDX-License-Identifier: AGPL-3.0-or-later

package store

import (
	"testing"
	"time"
)

// Quiet hours across midnight, weekends, a lifted evening and the nights
// the clocks change (spec §6.13).
func TestQuietTimes(t *testing.T) {
	paris, err := time.LoadLocation("Europe/Paris")
	if err != nil {
		t.Fatal(err)
	}
	at := func(s string) time.Time {
		x, err := time.ParseInLocation("2006-01-02 15:04", s, paris)
		if err != nil {
			t.Fatal(err)
		}
		return x
	}
	q, err := parseQuiet(&Quiet{From: "21:00", To: "07:00", Weekend: &QuietAt{"23:00", "09:00"}})
	if err != nil {
		t.Fatal(err)
	}
	// 2026-12-24 is a Thursday.
	for _, x := range []struct{ now, until string }{
		{"2026-12-24 20:59", ""},
		{"2026-12-24 21:00", "2026-12-25 07:00"},
		{"2026-12-25 06:59", "2026-12-25 07:00"}, // Friday morning: Thursday's night
		{"2026-12-25 07:00", ""},
		{"2026-12-25 22:00", ""}, // Friday evening: the weekend's hours
		{"2026-12-25 23:30", "2026-12-26 09:00"},
		{"2026-12-26 08:00", "2026-12-26 09:00"},
		{"2026-12-27 08:59", "2026-12-27 09:00"}, // Sunday morning: Saturday's night
		{"2026-12-27 21:30", "2026-12-28 07:00"}, // Sunday evening: a school night
		{"2026-03-28 23:30", "2026-03-29 09:00"}, // clocks go forward that night
		{"2026-10-24 23:30", "2026-10-25 09:00"}, // and back
	} {
		end, quiet := q.now(at(x.now))
		if quiet != (x.until != "") || quiet && !end.Equal(at(x.until)) {
			t.Errorf("%s: quiet %v until %v, want %q", x.now, quiet, end, x.until)
		}
	}
	// Let them stay up: until the end of this night, or of the next one.
	for now, want := range map[string]string{"2026-12-24 21:30": "2026-12-25 07:00", "2026-12-24 15:00": "2026-12-25 07:00"} {
		end, ok := q.coming(at(now))
		if !ok || !end.Equal(at(want)) {
			t.Errorf("staying up at %s: %v", now, end)
		}
		q.offUntil = &end
		if _, quiet := q.now(at("2026-12-24 23:00")); quiet {
			t.Error("quiet while lifted")
		}
		if _, quiet := q.now(at("2026-12-27 22:00")); !quiet {
			t.Error("lifted for longer than the night")
		}
		q.offUntil = nil
	}
	// Hours within one day, and none at all.
	day, _ := parseQuiet(&Quiet{From: "09:00", To: "15:00"})
	if _, quiet := day.now(at("2026-12-24 10:00")); !quiet {
		t.Error("school hours")
	}
	if _, quiet := (quietHours{}).now(at("2026-12-24 23:00")); quiet {
		t.Error("quiet without hours")
	}
	if _, ok := (quietHours{}).coming(at("2026-12-24 23:00")); ok {
		t.Error("no hours, and still something to lift")
	}
}
