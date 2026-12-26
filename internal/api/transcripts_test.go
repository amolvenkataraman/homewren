// SPDX-License-Identifier: AGPL-3.0-or-later

package api_test

import (
	"context"
	"encoding/binary"
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"homewren/internal/store"
)

// fakeSpeech stands in for the worker with a model: it says what the file
// "said" in its folder says, and ends without an answer while there is none.
func fakeSpeech(dir string) {
	out := json.NewEncoder(os.Stdout)
	out.Encode(struct{}{})
	for {
		var n uint32
		if binary.Read(os.Stdin, binary.LittleEndian, &n) != nil {
			return
		}
		io.CopyN(io.Discard, os.Stdin, int64(2*n))
		said, err := os.ReadFile(filepath.Join(dir, "said"))
		if err != nil {
			os.Exit(1)
		}
		out.Encode(map[string]any{"Text": map[string]string{"Text": string(said), "Lang": "en"}})
	}
}

// Transcripts (spec §6.9): written down here, seen and found by who sees the
// message, gone with it, and nobody else's to write.
func TestTranscripts(t *testing.T) {
	e, _, _ := callEnv(t)
	alice, bob, eve := e.user("alice"), e.user("bob"), e.user("eve")
	d := alice.direct(bob)
	eve.direct(alice)
	leave := func(txn string) store.Message {
		k := alice.startCall(d.ID, "audio").Call
		bob.must("POST", "/v1/calls/"+k.ID+"/decline", nil, nil)
		m, err := alice.leaveVoicemail(d.ID, k.ID, txn, alice.audioFile(txn+strings.Repeat("\x00\x01", 500)))
		if err != nil {
			t.Fatal(err)
		}
		return m
	}
	m := leave("vm1")
	e.indexed()
	after := bob.poll(0, 0).Next

	dir := t.TempDir()
	os.WriteFile(filepath.Join(dir, "said"), []byte("Bob left his blue scarf behind the sofa"), 0o600)
	ctx, stop := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { e.api.RunTranscripts(ctx, os.Args[0], dir); close(done) }()
	// Told at once, as the message is now.
	r := bob.poll(after, 20)
	stop()
	<-done
	i := slices.IndexFunc(r.Events, func(e store.Event) bool { return e.Type == "msg.transcript" })
	if i < 0 {
		t.Fatalf("events: %+v", r.Events)
	}
	var got store.Message
	json.Unmarshal(r.Events[i].Data, &got)
	if got.ID != m.ID || got.Transcript == nil || got.Transcript.Text != "Bob left his blue scarf behind the sofa" || got.Transcript.Lang != "en" || got.Edited || got.Voicemail == nil {
		t.Fatalf("msg.transcript: %+v", got)
	}

	for _, c := range []*client{alice, bob} {
		c.wantFind("q=scarf", "Bob left his blue [scarf] behind the sofa")
		c.wantFind("q=lue+sc", "Bob left his b[lue sc]arf behind the sofa")
		c.wantFind("q=sofaa", "~Bob left his blue scarf behind the [sofa]")
		c.wantFind("q=le&has=voicemail", "Bob [le]ft his blue scarf behind the sofa")
	}
	for _, q := range []string{"scarf", "sofaa"} {
		eve.wantFind("q="+q, "")
	}

	// Deleted means gone, also when it is written down only then.
	todo := leave("vm2")
	for _, id := range []string{m.ID, todo.ID} {
		alice.must("DELETE", "/v1/messages/"+id, nil, nil)
	}
	if told, err := e.st.SetTranscript(t.Context(), todo.ID, store.Transcript{Text: "scarf again"}); err != nil || told != "" {
		t.Errorf("of a deleted message: %q %v", told, err)
	}
	if n := e.count(`SELECT count(*) FROM messages WHERE transcript IS NOT NULL OR transcript_lang IS NOT NULL`) + e.count(`SELECT count(*) FROM message_words WHERE message_id IN ($1, $2)`, m.ID, todo.ID); n != 0 {
		t.Errorf("%d transcripts or their words are left", n)
	}
	bob.wantFind("q=scarf", "")
	bob.wantFind("q=sofaa", "")

	// A client can't say what was said.
	var own store.Message
	alice.must("POST", "/v1/conversations/"+d.ID+"/messages", map[string]any{"txn": "own", "type": "msg.text", "body": map[string]string{"text": "hi"}, "transcript": map[string]string{"text": "scarf"}}, &own)
	if own.Transcript != nil {
		t.Errorf("a client's transcript: %+v", own.Transcript)
	}
}

// A message the worker can't do (it ended twice over it) is not tried for
// ever, and doesn't hold up the others.
func TestTranscriptsGiveUp(t *testing.T) {
	e, _, _ := callEnv(t)
	alice, bob := e.user("alice"), e.user("bob")
	d := alice.direct(bob)
	k := alice.startCall(d.ID, "audio").Call
	bob.must("POST", "/v1/calls/"+k.ID+"/decline", nil, nil)
	m, err := alice.leaveVoicemail(d.ID, k.ID, "vm", alice.audioFile("\x01\x02\x03\x04"))
	if err != nil {
		t.Fatal(err)
	}
	ctx, stop := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { e.api.RunTranscripts(ctx, os.Args[0], t.TempDir()); close(done) }()
	eventually(t, "it gives up", func() bool {
		return e.count(`SELECT count(*) FROM messages WHERE id=$1 AND transcript=''`, m.ID) == 1
	})
	stop()
	<-done
	if h := bob.history(d.ID); h[len(h)-1].Transcript != nil {
		t.Error("an empty transcript is shown")
	}
}

// Another server gets the voicemail, not what this one made of it.
func TestTranscriptStaysHere(t *testing.T) {
	a, b, alice, bob := callPair(t)
	conv := fedDirect(t, alice, bob)
	k := alice.startCall(conv, "audio").Call
	bob.waitCall(conv, func(c store.Call) bool { return c.ID == k.ID })
	alice.waitCall(conv, func(c store.Call) bool { return c.TakesVoicemail })
	bob.must("POST", "/v1/calls/"+k.ID+"/decline", nil, nil)
	eventually(t, "it ended", func() bool { return alice.noCall(conv) })
	m, err := alice.leaveVoicemail(conv, k.ID, "vm", alice.audioFile("hello"))
	if err != nil {
		t.Fatal(err)
	}
	if told, err := a.st.SetTranscript(t.Context(), m.ID, store.Transcript{Text: "the blue scarf"}); err != nil || told != conv {
		t.Fatal(told, err)
	}
	eventually(t, "the voicemail there", func() bool { return bob.newest(conv).Voicemail != nil })
	evs, _, err2 := a.st.FedEventsAfter(t.Context(), "b.example", 0, 1000)
	if err2 != nil || len(evs) == 0 {
		t.Fatal(evs, err2)
	}
	for _, ev := range evs {
		if strings.Contains(string(ev.Data), "scarf") || ev.Type == "msg.transcript" {
			t.Errorf("sent to the other server: %s %s", ev.Type, ev.Data)
		}
	}
	// That server writes down its own copy.
	if todo, err := b.st.VoicemailsToTranscribe(t.Context(), 10); err != nil || len(todo) != 1 || todo[0].File == "" {
		t.Errorf("to do there: %+v %v", todo, err)
	}
}
