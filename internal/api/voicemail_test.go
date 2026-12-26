// SPDX-License-Identifier: AGPL-3.0-or-later

package api_test

import (
	"encoding/json"
	"strings"
	"testing"

	"homewren/internal/store"
)

// Voicemail for calls inside the app (spec §6.9): an audio message the
// caller sends about a call nobody answered.

func (c *client) audioFile(data string) string {
	c.e.t.Helper()
	wav := "RIFF\x24\x00\x00\x00WAVEfmt \x10\x00\x00\x00\x01\x00\x01\x00\x80\x3e\x00\x00\x00\x7d\x00\x00\x02\x00\x10\x00data\x00\x00\x00\x00" + data
	res, body := c.e.raw("POST", "/v1/media", c.token, strings.NewReader(wav), "audio/wav")
	var f struct{ ID, Mime string }
	if err := json.Unmarshal(body, &f); err != nil || res.StatusCode > 201 || !strings.HasPrefix(f.Mime, "audio/") {
		c.e.t.Fatalf("upload: %d %s", res.StatusCode, body)
	}
	return f.ID
}

func (c *client) leaveVoicemail(conv, call, txn, file string) (store.Message, *apiErr) {
	var m store.Message
	_, err := c.call("POST", "/v1/conversations/"+conv+"/messages", map[string]any{"txn": txn, "type": "msg.file",
		"files": []map[string]string{{"id": file, "name": "Voicemail.wav"}}, "voicemail": map[string]any{"call": call, "seconds": 4}}, &m)
	return m, err
}

func TestVoicemailInApp(t *testing.T) {
	e, med, _ := callEnv(t)
	alice, bob, carol := e.user("alice"), e.user("bob"), e.user("carol")
	d := alice.direct(bob)
	file, bobs := alice.audioFile("alice"), bob.audioFile("bob")
	want := func(what string, err *apiErr, code string) {
		t.Helper()
		if (err == nil && code != "") || (err != nil && err.Code != code) {
			t.Fatalf("%s: got %+v, want %q", what, err, code)
		}
	}

	// Declined: offered in the call and in its log entry. Only the caller leaves one, and only once the call is over.
	k := alice.startCall(d.ID, "audio").Call
	if !k.TakesVoicemail {
		t.Fatalf("ringing: %+v", k)
	}
	_, err := alice.leaveVoicemail(d.ID, k.ID, "early", file)
	want("while it rings", err, "bad_request")
	bob.must("POST", "/v1/calls/"+k.ID+"/decline", nil, nil)
	if c := alice.lastCallMessage(d.ID).Call; !c.TakesVoicemail || *c.EndReason != "declined" {
		t.Fatalf("log: %+v", c)
	}
	_, err = bob.leaveVoicemail(d.ID, k.ID, "bob", bobs)
	want("by the one called", err, "bad_request")
	m, err := alice.leaveVoicemail(d.ID, k.ID, "vm1", file)
	want("voicemail", err, "")
	again, err := alice.leaveVoicemail(d.ID, k.ID, "vm1", file)
	want("retry", err, "")
	if m.Voicemail == nil || m.Voicemail.Call != k.ID || again.ID != m.ID {
		t.Fatalf("voicemail: %+v, retry %+v", m, again)
	}
	hs := bob.history(d.ID)
	if last := hs[len(hs)-1]; last.Voicemail == nil || last.Voicemail.Seconds != 4 || len(last.Files) != 1 {
		t.Fatalf("bob sees %+v", last)
	}

	// In someone else's chat, or a group: no.
	other := alice.direct(carol)
	_, err = alice.leaveVoicemail(other.ID, k.ID, "elsewhere", file)
	want("for a call elsewhere", err, "bad_request")
	g := alice.group("Family", bob, carol)
	gk := alice.startCall(g.ID, "audio").Call
	alice.must("POST", "/v1/calls/"+gk.ID+"/leave", nil, nil)
	if gk.TakesVoicemail {
		t.Fatal("a group call takes voicemail")
	}
	_, err = alice.leaveVoicemail(g.ID, gk.ID, "group", file)
	want("group", err, "forbidden")

	// Answered: nothing to leave.
	k = alice.startCall(d.ID, "audio").Call
	bob.joinCall(k.ID)
	med.set(k.ID, alice, bob)
	alice.must("POST", "/v1/calls/"+k.ID+"/end", nil, nil)
	if c := alice.lastCallMessage(d.ID).Call; c.TakesVoicemail {
		t.Fatalf("answered call: %+v", c)
	}
	_, err = alice.leaveVoicemail(d.ID, k.ID, "answered", file)
	want("answered", err, "forbidden")

	// Bob turns it off: not offered, and refused.
	var me struct{ Voicemail bool }
	bob.must("GET", "/v1/me", nil, &me)
	if !me.Voicemail {
		t.Fatal("voicemail is off by default")
	}
	_, err = bob.call("PATCH", "/v1/me", map[string]any{"voicemail": nil}, nil)
	want("null", err, "bad_request")
	bob.must("PATCH", "/v1/me", map[string]any{"voicemail": false}, &me)
	k = alice.startCall(d.ID, "audio").Call
	alice.must("POST", "/v1/calls/"+k.ID+"/leave", nil, nil)
	if me.Voicemail || k.TakesVoicemail || alice.lastCallMessage(d.ID).Call.TakesVoicemail {
		t.Fatalf("offered though bob turned it off: me %+v, call %+v", me, k)
	}
	_, err = alice.leaveVoicemail(d.ID, k.ID, "off", file)
	want("turned off", err, "forbidden")
}
