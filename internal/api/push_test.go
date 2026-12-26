// SPDX-License-Identifier: AGPL-3.0-or-later

package api_test

import (
	"context"
	"crypto/ecdh"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"strings"
	"sync"
	"testing"
	"time"

	"homewren/internal/push"
)

type pushCall struct {
	endpoint, topic, urgency string
	ttl                      int
	payload                  map[string]any
}

// fakePusher stands in for push services: it records each wake-up, and says
// endpoints containing "gone" no longer exist.
type fakePusher struct {
	mu    sync.Mutex
	calls []pushCall
}

func (f *fakePusher) Send(ctx context.Context, sub push.Subscription, payload []byte, opts push.Options) (bool, error) {
	var p map[string]any
	json.Unmarshal(payload, &p)
	f.mu.Lock()
	f.calls = append(f.calls, pushCall{sub.Endpoint, opts.Topic, opts.Urgency, opts.TTL, p})
	f.mu.Unlock()
	return strings.Contains(sub.Endpoint, "gone"), nil
}

// take waits until n calls arrived (or fails), then a moment for stragglers, and returns and clears them.
func (f *fakePusher) take(t *testing.T, n int) []pushCall {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for {
		f.mu.Lock()
		got := len(f.calls)
		f.mu.Unlock()
		if got >= n || time.Now().After(deadline) {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	time.Sleep(150 * time.Millisecond)
	f.mu.Lock()
	defer f.mu.Unlock()
	out := f.calls
	f.calls = nil
	if len(out) != n {
		t.Fatalf("want %d push calls, got %d: %+v", n, len(out), out)
	}
	return out
}

func subscription(t *testing.T, endpoint string) map[string]any {
	k, err := ecdh.P256().GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	auth := make([]byte, 16)
	rand.Read(auth)
	b := base64.RawURLEncoding.EncodeToString
	return map[string]any{"endpoint": endpoint, "keys": map[string]string{"p256dh": b(k.PublicKey().Bytes()), "auth": b(auth)}}
}

// 36. Push: subscriptions, content-free wake-ups to the other members'
// devices, gone subscriptions dropped, nothing for edits or ephemeral messages.
func TestA36Push(t *testing.T) {
	e := newEnv(t)
	fake := &fakePusher{}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	e.api.EnablePush(ctx, fake, "test-vapid-key", push.Hosts{"push.example": true})

	var disc struct {
		Profiles []string
		Push     struct {
			VapidKey string `json:"vapid_key"`
		}
	}
	e.call("GET", "/.well-known/hfcp", "", nil, &disc)
	if disc.Push.VapidKey != "test-vapid-key" || !strings.Contains(strings.Join(disc.Profiles, ","), "push") {
		t.Fatalf("discovery: %+v", disc)
	}

	alice, bob, carol := e.user("alice"), e.user("bob"), e.user("carol")
	bob2 := e.login("bob", "bob-phone")
	alice.must("PUT", "/v1/push/subscription", subscription(t, "https://push.example/alice"), nil)
	bob.must("PUT", "/v1/push/subscription", subscription(t, "https://push.example/bob-laptop"), nil)
	bob2.must("PUT", "/v1/push/subscription", subscription(t, "https://push.example/bob-phone-gone"), nil)
	carol.must("PUT", "/v1/push/subscription", subscription(t, "https://push.example/carol"), nil)

	bad := subscription(t, "http://push.example/x")
	if st, _ := bob.call("PUT", "/v1/push/subscription", bad, nil); st != 400 {
		t.Fatalf("http endpoint: %d", st)
	}
	// Secure channel, not a wiretap: never a vendor's push service, nor any
	// host the operator didn't list.
	for _, ep := range []string{"https://fcm.googleapis.com/fcm/send/x", "https://updates.push.services.mozilla.com/wpush/v2/x",
		"https://web.push.apple.com/x", "https://elsewhere.example/x"} {
		if st, _ := bob.call("PUT", "/v1/push/subscription", subscription(t, ep), nil); st != 400 {
			t.Fatalf("%s accepted: %d", ep, st)
		}
	}
	bad = subscription(t, "https://push.example/x")
	bad["keys"].(map[string]string)["p256dh"] = "AAAA"
	if st, _ := bob.call("PUT", "/v1/push/subscription", bad, nil); st != 400 {
		t.Fatalf("bad key: %d", st)
	}

	d := alice.direct(bob)
	m := alice.say(d.ID, "secret dinner plans")
	calls := fake.take(t, 2) // bob's two devices; not alice (sender), not carol (not a member)
	for _, c := range calls {
		if !strings.Contains(c.endpoint, "bob") {
			t.Fatalf("pushed to %s", c.endpoint)
		}
		if c.topic != push.Topic(d.ID) || c.payload["type"] != "msg" || c.payload["conv"] != d.ID || c.payload["id"] != m.ID ||
			c.payload["n"].(float64) != float64(m.N) || c.payload["v"].(float64) != 1 || len(c.payload) != 5 {
			t.Fatalf("payload: %+v topic %s", c.payload, c.topic)
		}
	}

	// The "gone" subscription was deleted; edits and ephemeral messages don't push.
	alice.must("PATCH", "/v1/messages/"+m.ID, map[string]any{"body": map[string]string{"text": "edited"}}, nil)
	alice.must("POST", "/v1/conversations/"+d.ID+"/messages", map[string]any{"txn": "eph", "type": "msg.text", "persist": false, "body": map[string]string{"text": "psst"}}, nil)
	bob.say(d.ID, "reply") // alice gets one
	if c := fake.take(t, 1); c[0].endpoint != "https://push.example/alice" {
		t.Fatalf("reply pushed to %s", c[0].endpoint)
	}
	alice.say(d.ID, "again")
	if c := fake.take(t, 1); c[0].endpoint != "https://push.example/bob-laptop" {
		t.Fatalf("gone subscription still used: %s", c[0].endpoint)
	}

	// Unsubscribing and logging out stop pushes.
	bob.must("DELETE", "/v1/push/subscription", nil, nil)
	alice.say(d.ID, "anyone?")
	fake.take(t, 0)
	bob.must("PUT", "/v1/push/subscription", subscription(t, "https://push.example/bob-laptop"), nil)
	bob.must("POST", "/v1/auth/logout", nil, nil)
	alice.say(d.ID, "hello?")
	fake.take(t, 0)

	// Disabled accounts get nothing.
	carolDirect := alice.direct(carol)
	alice.must("PATCH", "/v1/admin/users/carol", map[string]any{"disabled": true}, nil)
	alice.say(carolDirect.ID, "hi carol")
	fake.take(t, 0)
}
