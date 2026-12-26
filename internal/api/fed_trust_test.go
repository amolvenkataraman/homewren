// SPDX-License-Identifier: AGPL-3.0-or-later

package api_test

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"homewren/internal/fed"
	"homewren/internal/ids"
	"homewren/internal/store"
)

// peerStub is another HFCP server that publishes the key pub in its discovery
// and answers server-to-server requests with what answer returns, signed.
func peerStub(t *testing.T, domain string, id *fed.Identity, publish []byte, answer func(r *http.Request) (int, any)) *httptest.Server {
	t.Helper()
	var srv *httptest.Server
	srv = httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/.well-known/hfcp" {
			json.NewEncoder(w).Encode(map[string]any{"hfcp": "0.1", "domain": domain, "api": srv.URL + "/v1",
				"federation": map[string]any{"key": fed.KeyString(publish), "url": srv.URL + "/v1"}})
			return
		}
		status, v := answer(r)
		if status == 0 {
			status, v = 404, map[string]any{"error": map[string]string{"code": "not_found", "message": "not here"}}
		}
		out, _ := json.Marshal(v)
		w.Header().Set(fed.HdrSig, id.SignResponse(r.Header.Get(fed.HdrSig), status, out))
		w.WriteHeader(status)
		w.Write(out)
	}))
	t.Cleanup(srv.Close)
	return srv
}

// oldServer knows only the first form of pairing: one request, one nonce.
func oldServer(t *testing.T, domain string, id *fed.Identity, publish []byte) *httptest.Server {
	t.Helper()
	var srv *httptest.Server
	srv = peerStub(t, domain, id, publish, func(r *http.Request) (int, any) {
		if r.URL.Path != "/v1/fed/pair" {
			return 0, nil
		}
		return 200, map[string]any{"nonce": base64.RawURLEncoding.EncodeToString([]byte("0123456789abcdef")),
			"domain": domain, "url": srv.URL + "/v1", "key": fed.KeyString(id.Pub)}
	})
	return srv
}

func newIdentity(t *testing.T) *fed.Identity {
	t.Helper()
	seed, err := fed.NewSeed()
	if err != nil {
		t.Fatal(err)
	}
	id, err := fed.IdentityFromSeed(seed)
	if err != nil {
		t.Fatal(err)
	}
	return id
}

// Joining an older server works when its domain publishes the key in the
// invite, and only then: its comparison code alone proves nothing (§12.2).
func TestPairJoinOlderServer(t *testing.T) {
	b := newFedServer(t, "b.example")
	boss := b.user("boss")
	for _, c := range []struct {
		name  string
		vouch bool
	}{{"domain names another key", false}, {"domain vouches", true}} {
		id := newIdentity(t)
		pub := id.Pub
		if !c.vouch {
			pub = newIdentity(t).Pub
		}
		old := oldServer(t, "old.example", id, pub)
		b.disc["old.example"] = old.URL + "/.well-known/hfcp"
		inv := fed.Invite{URL: old.URL + "/v1", Domain: "old.example", Key: fed.KeyString(id.Pub),
			Secret: base64.RawURLEncoding.EncodeToString(bytes.Repeat([]byte{7}, 32))}
		var p struct{ SAS string }
		_, err := boss.call("POST", "/v1/admin/federation/peers", map[string]any{"invite": inv.Encode()}, &p)
		_, stored, _ := b.st.FedPeer(context.Background(), "old.example")
		switch {
		case !c.vouch && (err == nil || err.Code != "forbidden" || stored):
			t.Errorf("%s: %+v, stored %v", c.name, err, stored)
		case c.vouch && (err != nil || !stored || len(p.SAS) != 7):
			t.Errorf("%s: %+v, stored %v, code %q", c.name, err, stored, p.SAS)
		}
	}
}

// An older server that uses our invite is confirmed by its domain, and the
// invite stays good until something was paired with it.
func TestPairOlderServerJoins(t *testing.T) {
	a := newFedServer(t, "a.example")
	root := a.user("root")
	var inv struct{ Invite string }
	root.must("POST", "/v1/admin/federation/invites", map[string]any{}, &inv)
	in, err := fed.DecodeInvite(inv.Invite)
	if err != nil {
		t.Fatal(err)
	}
	id := newIdentity(t)
	join := func(extra map[string]any) (int, map[string]any) {
		m := map[string]any{"secret": in.Secret, "domain": "old.example", "url": "https://old.example/v1", "key": fed.KeyString(id.Pub)}
		for k, v := range extra {
			m[k] = v
		}
		body, _ := json.Marshal(m)
		req, _ := http.NewRequest("POST", a.tls.URL+"/v1/fed/pair", bytes.NewReader(body))
		id.SignRequest(req, body, "old.example", a.domain)
		res, err := (&http.Client{Transport: &http.Transport{TLSClientConfig: tlsConfig(a.roots)}}).Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer res.Body.Close()
		b, _ := io.ReadAll(res.Body)
		var out map[string]any
		json.Unmarshal(b, &out)
		return res.StatusCode, out
	}
	a.disc["old.example"] = oldServer(t, "old.example", id, newIdentity(t).Pub).URL + "/.well-known/hfcp"
	if st, out := join(nil); st != 403 {
		t.Fatalf("a key its domain doesn't publish: %d %v", st, out)
	}
	// The newer form promises a nonce first and stores nothing yet.
	st, out := join(map[string]any{"v": 2})
	if st != 200 || out["commit"] == nil || out["nonce"] != nil {
		t.Fatalf("first request: %d %v", st, out)
	}
	if _, ok, _ := a.st.FedPeer(context.Background(), "old.example"); ok {
		t.Fatal("paired after the first request")
	}
	a.disc["old.example"] = oldServer(t, "old.example", id, id.Pub).URL + "/.well-known/hfcp"
	if st, out := join(nil); st != 200 || out["nonce"] == nil {
		t.Fatalf("a key its domain publishes: %d %v", st, out)
	}
	if _, ok, _ := a.st.FedPeer(context.Background(), "old.example"); !ok {
		t.Fatal("not paired")
	}
}

// feedEvent is an event of a's feed about m, as b would pull it next.
func feedEvent(t *testing.T, b *fedServer, host, typ string, m store.Message) store.Event {
	t.Helper()
	cur, err := b.st.FedCursor(context.Background(), host)
	if err != nil {
		t.Fatal(err)
	}
	data, err := json.Marshal(m)
	if err != nil {
		t.Fatal(err)
	}
	return store.Event{Seq: cur + 1, Type: typ, Conv: &m.Conv, At: time.Now(), Data: data}
}

// What one of our people said is what they sent and edited here, whatever
// the conversation's host says (§12.5). Other people's edits arrive.
func TestOwnWordsStayOwn(t *testing.T) {
	ctx := context.Background()
	_, b, alice, bob := fedPair(t)
	g := sharedGroup(t, alice, bob)
	mine := bob.say(g.ID, "see you at seven")
	hers := alice.say(g.ID, "bring bread")
	last := func(c *client, id string) store.Message {
		for _, m := range c.history(g.ID) {
			if m.ID == id {
				return m
			}
		}
		return store.Message{}
	}
	eventually(t, "alice's message on B", func() bool { return last(bob, hers.ID).Body != nil })

	alice.must("PATCH", "/v1/messages/"+hers.ID, map[string]any{"body": map[string]any{"text": "bring two loaves"}}, nil)
	eventually(t, "alice's edit on B", func() bool { return last(bob, hers.ID).Body.Text == "bring two loaves" })
	var got store.Message
	bob.must("PATCH", "/v1/messages/"+mine.ID, map[string]any{"body": map[string]any{"text": "see you at eight"}}, &got)
	if got.Body.Text != "see you at eight" || !got.Edited || last(alice, mine.ID).Body.Text != "see you at eight" {
		t.Fatalf("bob's edit: %+v on B, %+v on A", got.Body, last(alice, mine.ID).Body)
	}
	if _, err := bob.call("PATCH", "/v1/messages/"+hers.ID, map[string]any{"body": map[string]any{"text": "x"}}, nil); err == nil || err.Code != "forbidden" {
		t.Fatalf("bob edits alice's message: %+v", err)
	}

	other := last(bob, mine.ID)
	other.Body = &store.Body{Text: "I'm not coming"}
	if _, err := b.st.ApplyFedEvent(ctx, "a.example", feedEvent(t, b, "a.example", "msg.edited", other)); err == nil {
		t.Error("an edit nobody here made was taken")
	}
	if m := last(bob, mine.ID); m.Body.Text != "see you at eight" {
		t.Errorf("bob's message now says %q", m.Body.Text)
	}
	// An edit whose answer was lost still arrives with the feed.
	b.st.ExpectFedEdit(mine.ID, other.Body)
	if _, err := b.st.ApplyFedEvent(ctx, "a.example", feedEvent(t, b, "a.example", "msg.edited", other)); err != nil {
		t.Error(err)
	}
	if m := last(bob, mine.ID); m.Body.Text != "I'm not coming" {
		t.Errorf("bob's own late edit is missing: %q", m.Body.Text)
	}

	// A new message is stored as it was sent, not as the host repeats it.
	var uid string
	if err := b.pool.QueryRow(ctx, `SELECT id FROM users WHERE localpart='bob'`).Scan(&uid); err != nil {
		t.Fatal(err)
	}
	sent := last(bob, mine.ID)
	sent.ID, sent.N = ids.New("m_"), sent.N+10
	sent.Body = &store.Body{Text: "changed on the way"}
	b.st.ExpectFedEcho(sent.ID, store.User{ID: uid, Addr: "bob"}, &store.SendInput{Txn: "t1", Type: "msg.text", Body: &store.Body{Text: "as I wrote it"}})
	if _, err := b.st.ApplyFedEvent(ctx, "a.example", feedEvent(t, b, "a.example", "msg.new", sent)); err != nil {
		t.Fatal(err)
	}
	if m := last(bob, sent.ID); m.Body == nil || m.Body.Text != "as I wrote it" {
		t.Errorf("bob's new message says %+v", m.Body)
	}
}

// openRequest makes two servers that reach each other without pairing, with
// vic on v and sam's group on e, which vic was asked to join.
func openRequest(t *testing.T) (v, e *fedServer, vic, sam *client, conv string) {
	t.Helper()
	v, e = newFedServerMode(t, "v.example", "both"), newFedServerMode(t, "e.example", "both")
	v.disc["e.example"], e.disc["v.example"] = e.tls.URL+"/.well-known/hfcp", v.tls.URL+"/.well-known/hfcp"
	v.user("root")
	e.user("dean")
	vic, sam = v.user("vic"), e.user("sam")
	g := sam.group("Book club")
	sam.must("PATCH", "/v1/conversations/"+g.ID, map[string]any{"federation": "on", "federation_peers": "any"}, nil)
	sam.must("POST", "/v1/conversations/"+g.ID+"/members", map[string]any{"addr": "vic@v.example"}, nil)
	eventually(t, "the request", func() bool {
		var rs []store.RequestInfo
		vic.must("GET", "/v1/requests", nil, &rs)
		return len(rs) == 1
	})
	return v, e, vic, sam, g.ID
}

func onDisk(s *fedServer, id string) bool {
	_, err := os.Stat(s.disk.Path(id))
	return err == nil
}

// caughtUp waits until v has applied everything in e's feed so far.
func caughtUp(t *testing.T, v, e *fedServer, conv string) {
	t.Helper()
	var at int64
	e.pool.QueryRow(context.Background(), `SELECT max(seq) FROM events WHERE conv_id=$1`, conv).Scan(&at)
	eventually(t, "the whole feed", func() bool {
		cur, _ := v.st.FedCursor(context.Background(), e.domain)
		return cur >= at
	})
}

// Files of a stranger's request come when it is accepted, not before
// (§12.7); after that they come as they are sent.
func TestRequestFilesComeWhenAccepted(t *testing.T) {
	v, e, vic, sam, conv := openRequest(t)
	first := upFile(t, sam, pngBytes(t, 30, 9))
	sam.sendFile(conv, "one", first)
	caughtUp(t, v, e, conv)
	if onDisk(v, first.ID) {
		t.Error("a request's file was stored before anyone accepted it")
	}
	vic.must("POST", "/v1/requests/"+conv+"/accept", nil, nil)
	eventually(t, "the file", func() bool {
		for _, x := range vic.history(conv) {
			if len(x.Files) == 1 && x.Files[0].URL != "" {
				return onDisk(v, first.ID)
			}
		}
		return false
	})
	second := upFile(t, sam, pngBytes(t, 31, 9))
	sam.sendFile(conv, "two", second)
	eventually(t, "the next file", func() bool { return onDisk(v, second.ID) })
}

// One other server can't fill this one's disk: past its share the messages
// still arrive, without their files (§12.7).
func TestFedFilesHaveALimit(t *testing.T) {
	v, e, vic, sam, conv := openRequest(t)
	v.stop()
	v.cfg.UploadQuota = 3000
	v.start("both")
	vic.must("POST", "/v1/requests/"+conv+"/accept", nil, nil)
	a := upFile(t, sam, bytes.Repeat([]byte("a"), 2000))
	b := upFile(t, sam, bytes.Repeat([]byte("b"), 2000))
	c := upFile(t, sam, bytes.Repeat([]byte("c"), 900))
	for _, f := range []store.FileRef{a, b, c} {
		sam.sendFile(conv, f.ID[7:20], f)
	}
	caughtUp(t, v, e, conv)
	eventually(t, "three messages", func() bool { return len(vic.history(conv)) == 3 })
	if !onDisk(v, a.ID) || onDisk(v, b.ID) || !onDisk(v, c.ID) {
		t.Errorf("stored: %v %v %v, want the first and the last", onDisk(v, a.ID), onDisk(v, b.ID), onDisk(v, c.ID))
	}
}

// pairedStub is a paired server on f whose feed is answer's.
func pairedStub(t *testing.T, f *fedServer, domain string, answer func(r *http.Request) (int, any)) {
	t.Helper()
	id := newIdentity(t)
	srv := peerStub(t, domain, id, id.Pub, answer)
	if err := f.st.SaveFedPeer(context.Background(), store.FedPeer{Domain: domain, URL: srv.URL + "/v1", Key: id.Pub, SAS: "000 000"}); err != nil {
		t.Fatal(err)
	}
	f.stop()
	f.start("closed")
}

// A server that answers at once without news isn't asked again at once, and
// one batch holds at most 500 events (§12.5).
func TestFeedPaceAndSize(t *testing.T) {
	v := newFedServer(t, "v.example")
	v.user("root")
	var asked, batch atomic.Int64
	batch.Store(500)
	pairedStub(t, v, "p.example", func(r *http.Request) (int, any) {
		switch r.URL.Path {
		case "/v1/fed/info":
			return 200, map[string]any{"version": "0.1", "features": []string{}}
		case "/v1/fed/events":
			after, _ := strconv.ParseInt(r.URL.Query().Get("after"), 10, 64)
			asked.Add(1)
			evs := []store.Event{}
			if after == 0 || after == 500 && batch.Load() > 500 {
				for i := range batch.Load() {
					evs = append(evs, store.Event{Seq: after + i + 1, Type: "x.test", Data: json.RawMessage("{}")})
				}
			}
			return 200, map[string]any{"next": after + int64(len(evs)), "events": evs}
		}
		return 0, nil
	})
	peer := func() store.FedPeer {
		p, _, err := v.st.FedPeer(context.Background(), "p.example")
		if err != nil {
			t.Fatal(err)
		}
		return p
	}
	eventually(t, "500 events at once", func() bool { return peer().Cursor == 500 })
	from := asked.Load()
	time.Sleep(2500 * time.Millisecond)
	if n := asked.Load() - from; n > 4 {
		t.Errorf("asked %d times in 2.5 seconds with nothing new", n)
	}
	batch.Store(501)
	eventually(t, "the error", func() bool { p := peer(); return p.LastError != nil && strings.Contains(*p.LastError, "501 events") })
	if c := peer().Cursor; c != 500 {
		t.Errorf("the position moved to %d", c)
	}
}

// An answer has a size limit, so a server can't use up this one's memory.
func TestFedAnswerSize(t *testing.T) {
	v := newFedServer(t, "v.example")
	v.user("root")
	vic := v.user("vic")
	pairedStub(t, v, "p.example", func(r *http.Request) (int, any) {
		switch r.URL.Path {
		case "/v1/fed/users/pat":
			return 200, map[string]string{"addr": "pat@p.example", "display_name": "Pat"}
		case "/v1/fed/users/max":
			return 200, map[string]string{"addr": "max@p.example", "display_name": strings.Repeat("Max", 2<<20)}
		}
		return 0, nil
	})
	vic.must("POST", "/v1/conversations", map[string]any{"type": "direct", "members": []string{"pat@p.example"}}, nil)
	if _, err := vic.call("POST", "/v1/conversations", map[string]any{"type": "direct", "members": []string{"max@p.example"}}, nil); err == nil || err.Code != "federation.unavailable" {
		t.Errorf("a 6 MB name: %+v", err)
	}
}

// Who this server federates with, and who here has contacts there, is told
// only to that server itself (§12.3): anyone else gets one and the same
// refusal. A paired server's upload works, an older one's too.
func TestFedRefusalsAreAlike(t *testing.T) {
	a, b, alice, bob := fedPair(t)
	sharedGroup(t, alice, bob)
	seed, err := b.st.Secret(context.Background(), "fed_key", fed.NewSeed)
	if err != nil {
		t.Fatal(err)
	}
	real, err := fed.IdentityFromSeed(seed)
	if err != nil {
		t.Fatal(err)
	}
	type answer struct {
		Status     int
		Code, Text string
	}
	upload := func(id *fed.Identity, from, as string, file []byte, older bool) answer {
		t.Helper()
		req, _ := http.NewRequest("POST", a.tls.URL+"/v1/fed/media", bytes.NewReader(file))
		id.SignRequest(req, file, from, a.domain)
		req.Header.Set(fed.HdrAs, as)
		if older {
			req.Header.Del(fed.HdrHash)
		}
		res, err := (&http.Client{Transport: &http.Transport{TLSClientConfig: tlsConfig(a.roots)}}).Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer res.Body.Close()
		var eb struct {
			Error struct{ Code, Message string }
		}
		json.NewDecoder(res.Body).Decode(&eb)
		return answer{res.StatusCode, eb.Error.Code, eb.Error.Message}
	}
	file := pngBytes(t, 12, 12)
	stranger := newIdentity(t)
	for _, older := range []bool{false, true} {
		want := upload(stranger, "nobody.example", "bob", file, older)
		if want.Status != 403 || want.Code != "federation.unpaired" {
			t.Fatalf("a server nobody knows: %+v", want)
		}
		for _, as := range []string{"bob", "nobody", ""} {
			if got := upload(stranger, "b.example", as, file, older); got != want {
				t.Errorf("in b.example's name for %q: %+v, want %+v", as, got, want)
			}
		}
		if got := upload(real, "b.example", "nobody", file, older); got.Status != 403 || got.Code != "forbidden" {
			t.Errorf("b.example for someone unknown: %+v", got)
		}
		if got := upload(real, "b.example", "bob", append([]byte(nil), file[:len(file)-1]...), older); got.Status != 200 {
			t.Errorf("b.example for bob: %+v", got)
		}
	}
	// A body other than the one signed.
	req, _ := http.NewRequest("POST", a.tls.URL+"/v1/fed/media", bytes.NewReader(file))
	real.SignRequest(req, []byte("something else"), "b.example", a.domain)
	req.Header.Set(fed.HdrAs, "bob")
	res, err := (&http.Client{Transport: &http.Transport{TLSClientConfig: tlsConfig(a.roots)}}).Do(req)
	if err != nil {
		t.Fatal(err)
	}
	res.Body.Close()
	if res.StatusCode != 400 {
		t.Errorf("another file than the signed one: %d", res.StatusCode)
	}
}

// With HOMEWREN_FEDERATION=closed, a server that was only ever reached through
// the open tier isn't pulled from any more; back on, it is.
func TestClosedDoesNotPullOpenServers(t *testing.T) {
	v := newFedServerMode(t, "v.example", "both")
	v.user("root")
	var asked atomic.Int64
	id := newIdentity(t)
	srv := peerStub(t, "o.example", id, id.Pub, func(r *http.Request) (int, any) {
		asked.Add(1)
		if r.URL.Path == "/v1/fed/events" {
			return 200, map[string]any{"next": 0, "events": []any{}}
		}
		return 0, nil
	})
	v.disc["o.example"] = srv.URL + "/.well-known/hfcp"
	signedGet(t, v, id, "o.example", "/fed/info")
	eventually(t, "a pull", func() bool { return asked.Load() > 0 })
	v.stop()
	v.start("closed")
	time.Sleep(300 * time.Millisecond)
	from := asked.Load()
	time.Sleep(1500 * time.Millisecond)
	if n := asked.Load() - from; n != 0 {
		t.Errorf("asked %d times", n)
	}
	v.start("both")
	signedGet(t, v, id, "o.example", "/fed/info")
	eventually(t, "a pull again", func() bool { return asked.Load() > from })
}

// A server nobody here shares a chat with is pulled from only for a while
// after it was in touch (§12.5). What it has for someone here still comes,
// because adding them gets in touch again.
func TestPullOnlyWithAReason(t *testing.T) {
	ctx := context.Background()
	v, e, vic, sam, conv := openRequest(t)
	v.acq, e.acq = 500*time.Millisecond, 500*time.Millisecond
	v.stop()
	v.start("both")
	e.stop()
	e.start("both")
	shares := func(want bool) {
		t.Helper()
		if got, err := v.st.SharesConversation(ctx, "e.example"); err != nil || got != want {
			t.Errorf("v shares a chat with e: %v %v, want %v", got, err, want)
		}
	}
	shares(true)
	sam.say(conv, "hello?")
	caughtUp(t, v, e, conv)
	vic.must("POST", "/v1/requests/"+conv+"/decline", nil, nil)
	shares(false)
	sam.must("DELETE", "/v1/conversations/"+conv+"/members/vic@v.example", nil, nil)
	v.stop()
	v.start("both") // nothing in common: it waits to hear from e
	time.Sleep(3 * time.Second)
	before, _, _ := v.st.FedPeer(ctx, "e.example")

	g := sam.group("Second try")
	sam.must("PATCH", "/v1/conversations/"+g.ID, map[string]any{"federation": "on", "federation_peers": "any"}, nil)
	time.Sleep(2 * time.Second)
	if p, _, _ := v.st.FedPeer(ctx, "e.example"); p.Cursor != before.Cursor {
		t.Error("v pulled from e without a reason")
	}
	sam.must("POST", "/v1/conversations/"+g.ID+"/members", map[string]any{"addr": "vic@v.example"}, nil)
	eventually(t, "the second request", func() bool {
		var rs []store.RequestInfo
		vic.must("GET", "/v1/requests", nil, &rs)
		return len(rs) == 1 && rs[0].Conv.ID == g.ID
	})
}

// Of the open-tier servers without a chat in common only the latest are
// remembered (§12.1); one an admin paused, and any with a chat, stay.
func TestOpenServersAreForgotten(t *testing.T) {
	ctx := context.Background()
	v, _, _, _, _ := openRequest(t)
	for i := range 6 {
		exp := time.Now().Add(time.Duration(i) * time.Minute)
		if err := v.st.SaveFedPeer(ctx, store.FedPeer{Domain: "s" + strconv.Itoa(i) + ".example", URL: "https://s.example/v1", Key: make([]byte, 32), Trust: store.TrustOpen, KeyExpires: &exp}); err != nil {
			t.Fatal(err)
		}
	}
	if err := v.st.SetFedPeerStatus(ctx, "s0.example", "disabled"); err != nil {
		t.Fatal(err)
	}
	if err := v.st.PruneOpenPeers(ctx, "s1.example", 3); err != nil {
		t.Fatal(err)
	}
	peers, err := v.st.FedPeers(ctx)
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, p := range peers {
		got = append(got, p.Domain)
	}
	if want := "e.example s0.example s1.example s4.example s5.example"; strings.Join(got, " ") != want {
		t.Errorf("left %v, want %s", got, want)
	}
}

// Another server's errors reach people here only as errors about what they
// asked for: never as "sign in again", and never as more text than fits (§12.6).
func TestPeerErrorsAreOurs(t *testing.T) {
	v := newFedServer(t, "v.example")
	root := v.user("root")
	vic := v.user("vic")
	fail := func(status int, code, msg string) (int, any) {
		return status, map[string]any{"error": map[string]any{"code": code, "message": msg, "retry_after": 7}}
	}
	pairedStub(t, v, "p.example", func(r *http.Request) (int, any) {
		switch strings.TrimPrefix(r.URL.Path, "/v1/fed/") {
		case "info":
			return 200, map[string]any{"version": strings.Repeat("9", 5000), "features": []string{"edit", "edit", "calls", "Not a feature\n", strings.Repeat("x", 500)}}
		case "events":
			return fail(500, "internal", "line one\nline two \x1b[31m"+strings.Repeat("long ", 5000))
		case "users/gone":
			return fail(404, "not_found", "no such user")
		case "users/full":
			return fail(409, "limit.group_size", "the group is full")
		case "users/busy":
			return fail(429, "rate_limited", "slow down")
		case "users/signin":
			return fail(401, "auth.invalid", "sign in again")
		case "users/hidden":
			return fail(403, "auth.required", "sign in again")
		case "users/newer":
			return fail(422, "future.code", "not like this")
		}
		return 0, nil
	})
	for _, c := range []struct {
		who, code string
		status    int
	}{
		{"gone", "not_found", 404},
		{"full", "limit.group_size", 409},
		{"busy", "rate_limited", 429},
		{"signin", "federation.unavailable", 503},
		{"hidden", "federation.unavailable", 503},
		{"newer", "bad_request", 400},
	} {
		_, err := vic.call("POST", "/v1/conversations", map[string]any{"type": "direct", "members": []string{c.who + "@p.example"}}, nil)
		if err == nil || err.Code != c.code || err.Status != c.status {
			t.Errorf("%s: %+v, want %d %s", c.who, err, c.status, c.code)
		}
	}
	eventually(t, "the server's record", func() bool {
		var ps []store.FedPeer
		root.must("GET", "/v1/admin/federation/peers", nil, &ps)
		if len(ps) != 1 || ps[0].LastError == nil || ps[0].Version == nil {
			return false
		}
		if e := *ps[0].LastError; len(e) > 600 || strings.ContainsAny(e, "\n\x1b") || !strings.Contains(e, "line one line two") {
			t.Errorf("last_error: %q", e)
		}
		if len(*ps[0].Version) > 40 || strings.Join(ps[0].Features, " ") != "edit calls" {
			t.Errorf("version %q, features %q", *ps[0].Version, ps[0].Features)
		}
		return true
	})
}

// A message from another server is held to the limits of one sent here
// (§6.5), and says nothing about bridges (§12.6).
func TestFedMessageFields(t *testing.T) {
	ctx := context.Background()
	_, b, alice, bob := fedPair(t)
	g := sharedGroup(t, alice, bob)
	alice.must("POST", "/v1/conversations/"+g.ID+"/messages", map[string]any{"txn": "poll", "type": "org.example.poll", "fallback": "Pizza or pasta?"}, nil)
	up := upFile(t, alice, pngBytes(t, 40, 20))
	alice.sendFile(g.ID, "pic", up)
	var pic store.Message
	eventually(t, "both messages", func() bool {
		h := bob.history(g.ID)
		if len(h) != 2 || h[0].Fallback == nil || *h[0].Fallback != "Pizza or pasta?" {
			return false
		}
		pic = h[1]
		return true
	})
	if f := pic.Files[0]; f.Mime != "image/png" || f.W == nil || *f.W != 40 || f.URL == "" {
		t.Errorf("the picture: %+v", f)
	}

	long := strings.Repeat("x", 16001)
	negative := int64(-1)
	send := func(change func(m *store.Message)) (store.Message, error) {
		m := pic
		m.ID, m.N = ids.New("m_"), pic.N+100
		m.Files = []store.FileRef{{ID: "sha256:" + strings.Repeat("ab", 32), Mime: "text/plain", Size: 5, Name: "notes.txt"}}
		change(&m)
		_, err := b.st.ApplyFedEvent(ctx, "a.example", feedEvent(t, b, "a.example", "msg.new", m))
		for _, x := range bob.history(g.ID) {
			if x.ID == m.ID {
				return x, err
			}
		}
		return store.Message{}, err
	}
	m, err := send(func(m *store.Message) {
		m.Origin = json.RawMessage(`{"net":"matrix","remote_id":"x"}`)
		m.Files[0].Mime = "not a type"
	})
	if err != nil || m.ID == "" || len(m.Origin) > 0 && string(m.Origin) != "null" || m.Files[0].Mime != "application/octet-stream" || m.Files[0].Name != "notes.txt" {
		t.Errorf("stored as %+v, origin %s: %v", m, m.Origin, err)
	}
	for name, change := range map[string]func(m *store.Message){
		"a long fallback":  func(m *store.Message) { m.Fallback = &long },
		"a long file name": func(m *store.Message) { m.Files[0].Name = long },
		"no such type":     func(m *store.Message) { m.Type = "whatever I like" },
		"a negative time":  func(m *store.Message) { m.Files[0].DurationMS = &negative },
	} {
		if m, err := send(change); err == nil || m.ID != "" {
			t.Errorf("%s was stored", name)
		}
	}
	edited := pic
	edited.Fallback = &long
	if _, err := b.st.ApplyFedEvent(ctx, "a.example", feedEvent(t, b, "a.example", "msg.edited", edited)); err == nil {
		t.Error("an edit with a long fallback was stored")
	}
}
