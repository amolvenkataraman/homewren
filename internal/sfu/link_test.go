// SPDX-License-Identifier: AGPL-3.0-or-later

package sfu

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"
)

// linkUp links server b to the call's host a, as the API does.
func linkUp(t *testing.T, call string, a, b *SFU, da, db string, deny ...string) {
	t.Helper()
	resolve := func(peer string) func(string) (Who, bool) {
		return func(addr string) (Who, bool) {
			for _, d := range deny {
				if d == addr {
					return Who{}, false
				}
			}
			return Who{Device: "d_fed_" + addr, User: "u_" + addr, Addr: addr}, true
		}
	}
	offer, err := b.OfferLink(call, LinkOptions{Peer: da, Resolve: resolve(da)})
	if err != nil {
		t.Fatal(err)
	}
	ans, err := a.AcceptLink(call, LinkOptions{Peer: db, Resolve: resolve(db)}, offer)
	if err != nil {
		t.Fatal(err)
	}
	if err := b.LinkAnswer(call, da, ans); err != nil {
		t.Fatal(err)
	}
	waitFor(t, "the link", 10*time.Second, func() bool { return a.LinkUp(call, db) && b.LinkUp(call, da) })
}

func hears(p *peer, who string, a, v int64) bool {
	g := p.received()
	return g[who+"/mic"] >= a && g[who+"/camera"] >= v
}

// Alice on the host, Bob and Charlie each on their own server: everyone
// hears and sees everyone, the host passing Bob's and Charlie's on.
func TestLinkedCall(t *testing.T) {
	const call = "k_link"
	a, _ := newTestSFU(t, Config{})
	b, _ := newTestSFU(t, Config{})
	c, _ := newTestSFU(t, Config{})
	alice, bob, charlie := newPeer(t, a, call, "alice"), newPeer(t, b, call, "bob"), newPeer(t, c, call, "charlie")
	all := []*peer{alice, bob, charlie}
	for i, p := range all {
		p.who.Addr += []string{"@a", "@b", "@c"}[i]
		if err := p.join(); err != nil {
			t.Fatal(err)
		}
		p.send(30)
	}
	linkUp(t, call, a, b, "a", "b")
	linkUp(t, call, a, c, "a", "c")
	for _, p := range all {
		for _, o := range all {
			if o != p {
				waitFor(t, p.who.Addr+" gets "+o.who.Addr, 10*time.Second, func() bool { return hears(p, o.who.Addr, 50, 90) })
			}
		}
	}
	for _, p := range all {
		if g := p.received(); g[p.who.Addr+"/mic"] != 0 {
			t.Errorf("%s got itself back: %v", p.who.Addr, g)
		}
		waitFor(t, p.who.Addr+" sees three speaking", 5*time.Second, func() bool {
			_, roster, sp, _ := p.state()
			return len(roster) == 3 && len(sp) == 3
		})
	}
	if got := connectedSet(a, call); len(got) != 3 || strings.Contains(strings.Join(got, ""), "#") {
		t.Errorf("connected at the host: %v", got)
	}

	// A recording can't ask apps on another server, so there is none.
	var no *RecordingRefused
	if err := a.AskRecording(context.Background(), call, Recording{ID: "r"}); !errors.As(err, &no) || no.Reason != RecServer {
		t.Errorf("recording: %v", err)
	}

	// Mute and leave show everywhere.
	if err := b.Mute(call, bob.who.Device, bob.sid, false, true, false); err != nil {
		t.Fatal(err)
	}
	waitFor(t, "charlie sees bob muted", 5*time.Second, func() bool {
		_, roster, _, _ := charlie.state()
		for _, e := range roster {
			if e.Addr == "bob@b" {
				return !e.Audio && e.Video
			}
		}
		return false
	})
	b.Leave(call, bob.who.Device, bob.sid, ReasonLeft)
	waitFor(t, "bob gone everywhere", 5*time.Second, func() bool {
		_, r1, _, _ := alice.state()
		_, r2, _, _ := charlie.state()
		return len(r1) == 2 && len(r2) == 2 && len(b.Calls()) == 0 && len(a.Links(call)) == 1
	})
	// The host's person goes; the call goes on for the others' servers.
	a.Leave(call, alice.who.Device, alice.sid, ReasonLeft)
	if len(a.Calls()) != 1 {
		t.Error("the host dropped a call someone elsewhere is in")
	}
	c.Leave(call, charlie.who.Device, charlie.sid, ReasonLeft)
	waitFor(t, "the call over", 5*time.Second, func() bool { return len(a.Calls()) == 0 && len(c.Calls()) == 0 })
	for _, p := range all {
		p.stop()
	}
}

// A server whose person isn't in the conversation gets nobody's sound, and
// nothing it sends is heard.
func TestLinkStranger(t *testing.T) {
	const call = "k_stranger"
	a, _ := newTestSFU(t, Config{})
	b, _ := newTestSFU(t, Config{})
	alice, bob := newPeer(t, a, call, "alice"), newPeer(t, b, call, "bob")
	for _, p := range []*peer{alice, bob} {
		if err := p.join(); err != nil {
			t.Fatal(err)
		}
		p.send(30)
	}
	linkUp(t, call, a, b, "a", "b", "bob")
	waitFor(t, "bob's server told who is there", 5*time.Second, func() bool { _, r, _, _ := bob.state(); return len(r) == 2 })
	time.Sleep(time.Second)
	if g := bob.received(); g["alice/mic"] != 0 {
		t.Errorf("bob hears %v", g)
	}
	if _, r, _, _ := alice.state(); len(r) != 1 || alice.received()["bob/mic"] != 0 {
		t.Errorf("alice sees %+v", r)
	}
	alice.stop()
	bob.stop()
	// The host taking the server out ends the link at both ends.
	a.CloseLink(call, "b")
	waitFor(t, "the link gone", 5*time.Second, func() bool { return !b.LinkUp(call, "a") && len(b.Links(call)) == 0 })
	if _, err := a.AcceptLink(call, LinkOptions{Peer: "b"}, "nonsense"); !errors.Is(err, ErrLink) {
		t.Errorf("nonsense offer: %v", err)
	}
}

func TestLinkCandidates(t *testing.T) {
	line := func(proto, ip string) string {
		return "a=candidate:1 1 " + proto + " 1 " + ip + " 7882 typ host\r\n"
	}
	in := "v=0\r\n" + line("udp", "192.168.1.5") + line("udp", "203.0.113.5") + line("udp", "home.example") + line("tcp", "203.0.113.5") + line("udp", "0.0.0.0") + "a=end\r\n"
	if got := linkCandidates(in, true); got != "v=0\r\n"+line("udp", "203.0.113.5")+"a=end\r\n" {
		t.Errorf("open: %q", got)
	}
	if got := linkCandidates(in, false); got != "v=0\r\n"+line("udp", "192.168.1.5")+line("udp", "203.0.113.5")+"a=end\r\n" {
		t.Errorf("paired: %q", got)
	}
	if got := linkCandidates(strings.Repeat(line("udp", "203.0.113.5"), 99), false); strings.Count(got, "candidate") != maxLinkCands {
		t.Errorf("%d candidates kept", strings.Count(got, "candidate"))
	}
}

// One reachable end is enough: the other's addresses may be useless.
func TestLinkOneEndReachable(t *testing.T) {
	strip := func(text string) string {
		var out strings.Builder
		for line := range strings.Lines(text) {
			if !strings.HasPrefix(line, "a=candidate:") {
				out.WriteString(line)
			}
		}
		return out.String()
	}
	for _, reachable := range []string{"host", "other"} {
		t.Run(reachable, func(t *testing.T) {
			const call = "k_nat"
			a, _ := newTestSFU(t, Config{})
			b, _ := newTestSFU(t, Config{})
			bob := newPeer(t, b, call, "bob")
			if err := bob.join(); err != nil {
				t.Fatal(err)
			}
			nobody := func(string) (Who, bool) { return Who{}, false }
			offer, err := b.OfferLink(call, LinkOptions{Peer: "a", Resolve: nobody})
			if err != nil {
				t.Fatal(err)
			}
			if reachable == "host" {
				offer = strip(offer)
			}
			ans, err := a.AcceptLink(call, LinkOptions{Peer: "b", Resolve: nobody}, offer)
			if err != nil {
				t.Fatal(err)
			}
			if reachable == "other" {
				ans = strip(ans)
			}
			if err := b.LinkAnswer(call, "a", ans); err != nil {
				t.Fatal(err)
			}
			waitFor(t, "the link", 10*time.Second, func() bool { return a.LinkUp(call, "b") && b.LinkUp(call, "a") })
		})
	}
}
