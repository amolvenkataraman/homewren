// SPDX-License-Identifier: AGPL-3.0-or-later

package api_test

import (
	"context"
	"encoding/json"
	"slices"
	"testing"
	"time"

	"hcpd/internal/api"
	"hcpd/internal/push"
	"hcpd/internal/sfu"
	"hcpd/internal/store"
)

// Calls between two servers (spec §12.11): two whole hcpds with their own
// databases and media servers, and real media between Pion clients that each
// talk only to their own.

type callServer struct {
	*fedServer
	sfu  *sfu.SFU
	push *fakePusher
}

func newCallServer(t *testing.T, domain string) *callServer {
	t.Helper()
	c := &callServer{push: &fakePusher{}}
	c.fedServer = newFedServerMode(t, domain, "closed", func(e *env) {
		e.cfg.Calls, e.cfg.CallSweep, e.cfg.CallEmptyGrace = true, 50*time.Millisecond, 300*time.Millisecond
		m, err := sfu.New(sfu.Config{UDP: "127.0.0.1:0", IPs: []string{"127.0.0.1"}}, nil)
		if err != nil {
			t.Fatal(err)
		}
		c.sfu = m
		e.api = api.New(e.cfg, e.st, testHub(), e.disk)
		e.srv.Config.Handler = e.api
		ctx, cancel := context.WithCancel(context.Background())
		e.api.EnablePush(ctx, c.push, "test-vapid-key", push.Hosts{"push.example": true})
		e.api.EnableCalls(m)
		done := make(chan struct{})
		go func() { e.api.RunCalls(ctx); close(done) }()
		t.Cleanup(func() { cancel(); <-done; m.Close() })
	})
	return c
}

func callPair(t *testing.T) (a, b *callServer, alice, bob *client) {
	t.Helper()
	a, b = newCallServer(t, "a.example"), newCallServer(t, "b.example")
	pairServers(t, a.fedServer, b.fedServer, a.user("root"), b.user("boss"))
	alice, bob = a.user("alice"), b.user("bob")
	return
}

// fedDirect is alice's direct chat with bob@b.example, and both can call in it.
func fedDirect(t *testing.T, alice, bob *client) string {
	t.Helper()
	var d store.Conversation
	alice.must("POST", "/v1/conversations", map[string]any{"type": "direct", "members": []string{"bob@b.example"}}, &d)
	callsOffered(t, d.ID, alice, bob)
	return d.ID
}

// callsOffered waits until the servers know of each other that they take calls.
func callsOffered(t *testing.T, conv string, cs ...*client) {
	t.Helper()
	eventually(t, "both sides offer calls", func() bool {
		for _, c := range cs {
			if x, ok := convOn(c, conv); !ok || !slices.Contains(x.Features, "calls") {
				return false
			}
		}
		return true
	})
}

func TestFedCallMedia(t *testing.T) {
	a, b, alice, bob := callPair(t)
	bob2 := b.login("bob", "bob-phone")
	conv := fedDirect(t, alice, bob)
	subscribe(t, bob, bob2)

	// Whoever's server hosts the chat, either may call.
	for _, x := range []struct {
		name         string
		from, to     *client
		fromS, toS   *callServer
		fromAt, toAt string
	}{
		{"the host's person calls", alice, bob, a, b, "alice@a.example", "bob@b.example"},
		{"the other calls", bob, alice, b, a, "bob@b.example", "alice@a.example"},
	} {
		t.Run(x.name, func(t *testing.T) {
			before := x.to.seq()
			r := x.from.startCall(conv, "video")
			k := r.Call
			if k.State != "ringing" || k.By != x.fromAt || r.Media.V != 2 {
				t.Fatalf("started: %+v", r)
			}
			pf := newMediaPeer(t, x.from, k.ID)
			pf.join()
			got, _ := x.to.waitEvent(before, "call.started", k.ID)
			if got.State != "ringing" || got.By != x.fromAt || got.Kind != "video" {
				t.Fatalf("ringing at the other end: %+v", got)
			}
			if x.to == bob {
				eventually(t, "bob's phones rung", func() bool { return len(endpointsOf(b.push.seen(), "call")) >= 2 })
			}
			x.to.joinCall(k.ID)
			pt := newMediaPeer(t, x.to, k.ID)
			pt.join()
			pf.publish()
			pt.publish()
			mediaWait(t, "media both ways", 15*time.Second, func() bool {
				a1, v1 := pf.from(x.toAt)
				a2, v2 := pt.from(x.fromAt)
				return a1 > 50 && v1 > 90 && a2 > 50 && v2 > 90
			})
			for _, c := range []*client{x.from, x.to} {
				c.waitCall(conv, func(k store.Call) bool {
					return k.State == "active" && slices.Equal(k.Participants, []string{"alice@a.example", "bob@b.example"})
				})
			}
			// One hangs up; the other is told, and hanging up too ends the call at both ends.
			x.to.must("POST", "/v1/calls/"+k.ID+"/leave", nil, nil)
			x.from.waitCall(conv, func(k store.Call) bool { return slices.Equal(k.Participants, []string{x.fromAt}) })
			x.from.must("POST", "/v1/calls/"+k.ID+"/leave", nil, nil)
			for _, c := range []*client{alice, bob} {
				eventually(t, "the log entry", func() bool {
					m := c.newest(conv)
					return m.Type == "hcp.call" && m.Call != nil && m.Call.ID == k.ID && m.Call.State == "ended" && *m.Call.EndReason == "hangup" && m.From.Addr == x.fromAt
				})
				if !c.noCall(conv) || c.unread(conv) != 0 {
					t.Errorf("%s: still a call, or %d unread", c.device, c.unread(conv))
				}
			}
			eventually(t, "both media servers empty", func() bool { return len(a.sfu.Calls())+len(b.sfu.Calls()) == 0 })
			pf.close()
			pt.close()
		})
	}
}

func TestFedCallUnanswered(t *testing.T) {
	_, _, alice, bob := callPair(t)
	conv := fedDirect(t, alice, bob)
	for _, x := range []struct {
		from, to *client
		toAt     string
	}{{alice, bob, "bob@b.example"}, {bob, alice, "alice@a.example"}} {
		// Declined, and the caller leaves a voicemail.
		k := x.from.startCall(conv, "audio").Call
		x.from.waitCall(conv, func(c store.Call) bool { return c.TakesVoicemail })
		x.to.waitCall(conv, func(c store.Call) bool { return c.ID == k.ID })
		x.to.must("POST", "/v1/calls/"+k.ID+"/decline", nil, nil)
		eventually(t, "the caller told", func() bool {
			m := x.from.newest(conv)
			return m.Call != nil && m.Call.ID == k.ID && *m.Call.EndReason == "declined" && slices.Equal(m.Call.Declined, []string{x.toAt}) && m.Call.TakesVoicemail
		})
		m, err := x.from.leaveVoicemail(conv, k.ID, "vm"+k.ID, x.from.audioFile("hi "+k.ID))
		if err != nil || m.Voicemail == nil || m.Voicemail.Call != k.ID {
			t.Fatalf("voicemail: %+v %+v", m, err)
		}
		eventually(t, "the voicemail there", func() bool {
			v := x.to.newest(conv).Voicemail
			return v != nil && v.Call == k.ID && v.Seconds == 4
		})
		// Hung up before an answer: missed, and unread for the one called.
		x.to.must("POST", "/v1/conversations/"+conv+"/read", map[string]any{"n": m.N}, nil)
		k = x.from.startCall(conv, "audio").Call
		x.to.waitCall(conv, func(c store.Call) bool { return c.ID == k.ID })
		x.from.must("POST", "/v1/calls/"+k.ID+"/end", nil, nil)
		eventually(t, "a missed call", func() bool {
			l := x.to.newest(conv)
			return l.Call != nil && l.Call.ID == k.ID && *l.Call.EndReason == "missed" && x.to.unread(conv) == 1
		})
		x.to.must("POST", "/v1/conversations/"+conv+"/read", map[string]any{"n": x.to.lastCallMessage(conv).N}, nil)
	}
}

// Someone taken out of the group is out of the call, and their server gets
// none of it any more.
func TestFedCallRemoved(t *testing.T) {
	a, b, alice, bob := callPair(t)
	g := sharedGroup(t, alice, bob)
	callsOffered(t, g.ID, alice, bob)
	k := alice.startCall(g.ID, "audio").Call
	pa := newMediaPeer(t, alice, k.ID)
	pa.join()
	bob.waitCall(g.ID, func(c store.Call) bool { return c.ID == k.ID })
	bob.joinCall(k.ID)
	pb := newMediaPeer(t, bob, k.ID)
	pb.join()
	pa.publish()
	mediaWait(t, "bob hears alice", 15*time.Second, func() bool { n, _ := pb.from("alice@a.example"); return n > 20 })
	if _, err := bob.call("POST", "/v1/calls/"+k.ID+"/recording", nil, nil); err == nil {
		t.Error("bob recorded a call hosted elsewhere")
	}
	if _, err := alice.call("POST", "/v1/calls/"+k.ID+"/recording", nil, nil); err == nil || err.Code != "conflict.call" {
		t.Errorf("alice recorded a call with someone on another server: %+v", err)
	}
	alice.must("DELETE", "/v1/conversations/"+g.ID+"/members/bob@b.example", nil, nil)
	eventually(t, "the link gone and bob out", func() bool {
		return len(a.sfu.Links(k.ID)) == 0 && len(b.sfu.Calls()) == 0 && slices.Equal(a.sfu.Connected(k.ID), []string{alice.device})
	})
}

// The host goes away: the call doesn't ring or run for ever on the other server.
func TestFedCallHostGone(t *testing.T) {
	defer api.ShortFedCallWaits()()
	a, b, alice, bob := callPair(t)
	conv := fedDirect(t, alice, bob)
	k := alice.startCall(conv, "audio").Call
	bob.waitCall(conv, func(c store.Call) bool { return c.ID == k.ID })
	a.stop()
	a.tls.CloseClientConnections()
	a.tls.Close()
	eventually(t, "it stops ringing", func() bool { return bob.noCall(conv) })
	_ = b
}

// A host can't say that one of our people called, end another host's call,
// or be asked about a call by a server that isn't in it.
func TestFedCallForged(t *testing.T) {
	a, b, alice, bob := callPair(t)
	conv := fedDirect(t, alice, bob)
	ctx := context.Background()
	fake := &store.Call{ID: "k_0123456789abcdef0123456789abcdef", Conv: conv, Kind: "audio", By: "bob@b.example", State: "ringing", StartedAt: time.Now()}
	if _, err := b.st.ApplyFedCall(ctx, "a.example", conv, fake); err == nil {
		t.Error("the host made bob call")
	}
	fake.By = "eve@c.example"
	if _, err := b.st.ApplyFedCall(ctx, "a.example", conv, fake); err == nil {
		t.Error("the host made a stranger call")
	}
	fake.By = "alice@a.example"
	if _, err := b.st.ApplyFedCall(ctx, "c.example", conv, fake); err == nil {
		t.Error("a third server wrote about a call it doesn't host")
	}
	// One log entry per call, in this server's words: bob can't be made to say things.
	bk := bob.startCall(conv, "audio").Call
	bob.must("POST", "/v1/calls/"+bk.ID+"/end", nil, nil)
	eventually(t, "bob's call logged", func() bool { m := bob.newest(conv); return m.Call != nil && m.Call.ID == bk.ID })
	real := bob.newest(conv)
	words := "I owe Alice 500 dollars"
	for i, typ := range []string{"msg.new", "msg.edited"} {
		m := real
		if m.Body, m.Fallback = (&store.Body{Text: words}), &words; typ == "msg.new" {
			m.ID, m.N = "m_0123456789abcdef0123456789abcdef", real.N+1
		}
		data, _ := json.Marshal(m)
		_, _ = b.st.ApplyFedEvent(ctx, "a.example", store.Event{Seq: 1<<40 + int64(i), Type: typ, Conv: &conv, At: time.Now(), Data: data})
	}
	if m := bob.newest(conv); m.ID != real.ID || m.Body != nil || *m.Fallback == words {
		t.Errorf("the host put words in bob's mouth: %+v", m)
	}
	if _, err := b.st.Pool.Exec(ctx, `UPDATE fed_peers SET cursor=0`); err != nil { // the made-up events moved it
		t.Fatal(err)
	}
	k := alice.startCall(conv, "audio").Call
	if _, err := a.st.FedCall(ctx, "b.example", k.ID); err != nil {
		t.Error(err)
	}
	if _, err := a.st.FedCall(ctx, "c.example", k.ID); err == nil {
		t.Error("another server was told of the call")
	}
	if _, _, ok, _ := a.st.FedCallPerson(ctx, k.ID, "bob@b.example", "c.example"); ok {
		t.Error("another server spoke for bob")
	}
}

func (f *fakePusher) seen() []pushCall {
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.Clone(f.calls)
}

func (c *client) newest(convID string) store.Message {
	h := c.history(convID)
	if len(h) == 0 {
		return store.Message{}
	}
	return h[len(h)-1]
}
