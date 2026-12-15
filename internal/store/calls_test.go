// SPDX-License-Identifier: AGPL-3.0-or-later

package store

import (
	"testing"
	"time"
)

func TestCallFallback(t *testing.T) {
	at := time.Date(2026, 12, 14, 19, 0, 0, 0, time.UTC)
	call := func(kind, reason string, d time.Duration) *Call {
		end := at.Add(d)
		c := &Call{Kind: kind, EndReason: &reason, EndedAt: &end}
		if reason == EndHangup {
			c.AnsweredAt = &at
		}
		return c
	}
	for _, tc := range []struct {
		c    *Call
		want string
	}{
		{call("audio", EndHangup, 3*time.Minute+10*time.Second), "Voice call · 3 min"},
		{call("video", EndHangup, time.Hour+5*time.Minute), "Video call · 1 h 5 min"},
		{call("video", EndHangup, 2*time.Hour), "Video call · 2 h"},
		{call("audio", EndHangup, 42*time.Second), "Voice call · 42 s"},
		{call("audio", EndMissed, 0), "Missed voice call"},
		{call("video", EndMissed, 0), "Missed video call"},
		{call("video", EndDeclined, 0), "Declined video call"},
		{call("audio", EndDeclined, 0), "Declined voice call"},
		{call("video", EndFailed, time.Minute), "Call failed"},
	} {
		if got := CallFallback(tc.c); got != tc.want {
			t.Errorf("got %q, want %q", got, tc.want)
		}
	}
}
