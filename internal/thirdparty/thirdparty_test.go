// SPDX-License-Identifier: AGPL-3.0-or-later

package thirdparty

import (
	"context"
	"errors"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
)

func TestMatch(t *testing.T) {
	for host, want := range map[string]string{
		"fcm.googleapis.com":                "push",
		"FCM.GoogleAPIs.com.":               "push",
		"fcm.googleapis.com:443":            "push",
		"stun.l.google.com":                 "bigtech",
		"stun.l.google.com:19302":           "bigtech",
		"eu.livekit.cloud":                  "rtc",
		"o123.ingest.sentry.io":             "telemetry",
		"api.openai.com":                    "ai",
		"me.github.io":                      "hosting",
		"x.ts.net":                          "relay",
		"web.whatsapp.com":                  "platforms",
		"cdn.jsdelivr.net":                  "cdn",
		"sns.us-east-1.amazonaws.com":       "cloud",
		"sites.google.com":                  "bigtech",
		"updates.push.services.mozilla.com": "push",
	} {
		e, ok := Match(host)
		if !ok || e.Category != want {
			t.Errorf("Match(%q) = %+v %v, want %s", host, e, ok, want)
		}
	}
	for _, host := range []string{"chat.home.example", "localhost", "127.0.0.1", "[::1]:8443", "notgoogle.com", "google.com.home.example", "github.iox"} {
		if e, ok := Match(host); ok {
			t.Errorf("Match(%q) = %+v, want no match", host, e)
		}
	}
}

func TestCustom(t *testing.T) {
	defer SetCustom(nil)
	SetCustom([]Entry{{Host: "Tracker.Example", Category: "telemetry"}})
	if e, ok := Match("a.tracker.example"); !ok || !e.Custom {
		t.Fatalf("custom: %+v %v", e, ok)
	}
	if IsBuiltin("tracker.example") || !IsBuiltin("fcm.googleapis.com") {
		t.Fatal("IsBuiltin")
	}
	n := len(All())
	SetCustom(nil)
	if len(All()) != n-1 {
		t.Fatal("All after clearing")
	}
}

func TestTransportRefuses(t *testing.T) {
	hit := false
	srv := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { hit = true }))
	defer srv.Close()
	c := &http.Client{Transport: Transport(nil)}
	if _, err := c.Get("https://fcm.googleapis.com/fcm/send/x"); !errors.Is(err, ErrThirdParty) {
		t.Fatalf("vendor: %v", err)
	}
	if _, err := c.Get(srv.URL); err != nil || !hit {
		t.Fatalf("local server: %v %v", err, hit)
	}
	// Redirects are new round trips, so they're checked too.
	redir := httptest.NewServer(http.RedirectHandler("https://api.openai.com/v1/x", http.StatusFound))
	defer redir.Close()
	if _, err := c.Get(redir.URL); !errors.Is(err, ErrThirdParty) {
		t.Fatalf("redirect to a third party: %v", err)
	}
	dial := DialContext(func(context.Context, string, string) (net.Conn, error) { return nil, errors.New("dialed") })
	if _, err := dial(context.Background(), "tcp", "stun.l.google.com:19302"); !errors.Is(err, ErrThirdParty) {
		t.Fatalf("dial: %v", err)
	}
	if err := Check("fcm.googleapis.com", "connect to"); err == nil || !strings.Contains(err.Error(), "vendor push service") {
		t.Fatalf("message: %v", err)
	}
}

func TestProxyIn(t *testing.T) {
	for h, want := range map[[2]string]string{
		{"Cf-Ray", "x"}:                   "cloudflare",
		{"Cdn-Loop", "cloudflare"}:        "cloudflare",
		{"Via", "1.1 abc.cloudfront.net"}: "cloudfront",
		{"Via", "1.1 google"}:             "google cloud",
		{"X-Vercel-Id", "x"}:              "vercel",
		{"Via", "1.1 Caddy"}:              "",
		{"Cdn-Loop", "my-own-cdn"}:        "",
	} {
		hd := http.Header{}
		hd.Set(h[0], h[1])
		if got := ProxyIn(hd); got != want {
			t.Errorf("%v: %q, want %q", h, got, want)
		}
	}
}

func TestActions(t *testing.T) {
	for host, want := range map[string]string{
		"fcm.googleapis.com": Refuse, "stun.l.google.com": Refuse, "x.livekit.cloud": Refuse, "api.openai.com": Refuse,
		"me.github.io": Warn, "x.ts.net": Warn, "abc.trycloudflare.com": Warn, "d1.cloudfront.net": Warn, "ec2-1-2-3-4.compute-1.amazonaws.com": Warn,
	} {
		e, ok := Match(host)
		if !ok || e.Action != want {
			t.Errorf("%s: %+v, want %s", host, e, want)
		}
		refused := Check(host, "connect to") != nil
		_, warned := Warning(host)
		if refused != (want == Refuse) || warned != (want == Warn) {
			t.Errorf("%s: refused %v warned %v, want %s", host, refused, warned, want)
		}
	}
	// Every category is refuse or warn; STUN/TURN, push and big tech are refuse.
	for _, c := range []string{"push", "rtc", "bigtech", "telemetry", "messaging", "platforms", "ai", "cdn"} {
		if Categories()[c].Action != Refuse {
			t.Errorf("%s must be refused", c)
		}
	}
}

// Spec §5.4: whatever decrypts is red (compromised); a managed tunnel that
// keeps TLS end to end is amber (middleman). Both stay allowed (warn).
func TestLevels(t *testing.T) {
	for host, want := range map[string][2]string{
		// TLS passes through: the provider sees who connects and when.
		"house.tail0c3a.ts.net":               {"relay", Middleman},
		"controlplane.tailscale.com":          {"relay", Middleman},
		"0.tcp.ngrok.io":                      {"relay", Middleman},
		"1.tcp.eu.ngrok.io":                   {"relay", Middleman},
		"my.zerotier.com":                     {"relay", Middleman},
		"ec2-1-2-3-4.compute-1.amazonaws.com": {"cloud", Middleman},
		// TLS terminates at the provider: it can read every message.
		"abc.trycloudflare.com":                {"relay-decrypting", Compromised},
		"uuid.cfargotunnel.com":                {"relay-decrypting", Compromised},
		"abcd-1-2.ngrok-free.app":              {"relay-decrypting", Compromised},
		"x.ngrok.io":                           {"relay-decrypting", Compromised},
		"x.loca.lt":                            {"relay-decrypting", Compromised},
		"chat.example.cdn.cloudflare.net":      {"cloud-decrypting", Compromised},
		"d111.cloudfront.net":                  {"cloud-decrypting", Compromised},
		"my-alb-1.us-east-1.elb.amazonaws.com": {"cloud-decrypting", Compromised},
		"me.github.io":                         {"hosting", Compromised},
		"hfcp.fly.dev":                         {"hosting", Compromised},
	} {
		e, ok := Match(host)
		if !ok || e.Category != want[0] || e.Level != want[1] || e.Action != Warn {
			t.Errorf("%s: %+v, want warn %s %s", host, e, want[0], want[1])
		}
		if e.Decrypts() != (want[1] == Compromised) {
			t.Errorf("%s: Decrypts %v", host, e.Decrypts())
		}
	}
	for name, c := range Categories() {
		// Refused is red, except services whose chats are end-to-end
		// encrypted: still never contacted, but a bridge to one is amber.
		if c.Action == Refuse && c.Level != Compromised && name != "platforms-e2ee" {
			t.Errorf("%s: refused but level %s", name, c.Level)
		}
		if c.Level != Middleman && c.Level != Compromised {
			t.Errorf("%s: level %q", name, c.Level)
		}
	}
	// End-to-end encrypted platforms are still refused, but amber.
	for host, want := range map[string]string{"signal.org": Middleman, "chat.signal.org": Middleman, "wire.com": Middleman, "threema.ch": Middleman, "telegram.org": Compromised, "bsky.chat": Compromised, "whatsapp.com": Compromised} {
		e, ok := Match(host)
		if !ok || e.Action != Refuse || e.Level != want {
			t.Errorf("%s: %+v, want refuse %s", host, e, want)
		}
		if err := Check(host, "test"); err == nil {
			t.Errorf("%s: not refused", host)
		}
	}
	// Custom entries take their category's level.
	defer SetCustom(nil)
	SetCustom([]Entry{{Host: "tunnel.example", Category: "relay-decrypting"}, {Host: "vpn.example", Category: "relay"}})
	if e, _ := Match("a.tunnel.example"); e.Level != Compromised || e.Action != Warn {
		t.Errorf("custom decrypting: %+v", e)
	}
	if e, _ := Match("vpn.example"); e.Level != Middleman {
		t.Errorf("custom relay: %+v", e)
	}
}

func TestDetectProxy(t *testing.T) {
	h := http.Header{}
	h.Set("Cf-Ray", "8a1b-YYZ")
	h.Set("Cf-Connecting-Ip", "203.0.113.9")
	h.Set("Cdn-Loop", "cloudflare; loops=1")
	p := DetectProxy(h)
	if p.Name != "cloudflare" || strings.Join(p.Headers, ",") != "Cf-Ray,Cf-Connecting-Ip,Cdn-Loop" {
		t.Fatalf("cloudflare: %+v", p)
	}
	h = http.Header{}
	h.Set("Via", "1.1 Caddy")
	if p := DetectProxy(h); p.Name != "" || p.Headers != nil {
		t.Fatalf("own proxy: %+v", p)
	}
}

// TestSEC2_CustomNeverSoftens (M9): an operator's entry can add, never
// soften. A custom warn entry under a refused built-in domain stays refused,
// a custom relay (amber) under a decrypting tunnel stays red, and an entry
// with a category the list doesn't know refuses (fail closed).
func TestSEC2_CustomNeverSoftens(t *testing.T) {
	defer SetCustom(nil)
	SetCustom([]Entry{
		{Host: "foo.googleapis.com", Category: "relay"},
		{Host: "mine.ngrok-free.app", Category: "relay"},
		{Host: "odd.example", Category: "no-such-category"},
		{Host: "tracker.example", Category: "telemetry"},
	})
	if err := Check("foo.googleapis.com", "connect to"); err == nil {
		t.Error("a custom relay entry softened googleapis.com's refusal")
	}
	if e, _ := Match("x.foo.googleapis.com"); e.Action != Refuse || e.Custom {
		t.Errorf("x.foo.googleapis.com: %+v", e)
	}
	if e, _ := Match("mine.ngrok-free.app"); e.Level != Compromised || e.Action != Warn {
		t.Errorf("a custom relay made a decrypting tunnel amber: %+v", e)
	}
	if err := Check("a.odd.example", "connect to"); err == nil {
		t.Error("an unknown custom category failed open")
	}
	if e, _ := Match("odd.example"); e.Action != Refuse || e.Level != Compromised {
		t.Errorf("unknown category: %+v", e)
	}
	if e, _ := Match("www.tracker.example"); !e.Custom || e.Action != Refuse {
		t.Errorf("an ordinary custom entry: %+v", e)
	}
	if !Softens("foo.googleapis.com", "relay") || !Softens("a.ngrok-free.app", "relay") || Softens("tracker.example", "telemetry") ||
		Softens("a.ngrok-free.app", "bigtech") {
		t.Error("Softens")
	}
}

// TestSEC2_HostNormalization (LOW): hosts written with Unicode dots,
// full-width letters, extra trailing dots or in IDNA form match the list.
func TestSEC2_HostNormalization(t *testing.T) {
	for _, h := range []string{
		"fcm.googleapis.com..",
		"fcm.googleapis.com...",
		"fcm。googleapis。com",
		"fcm．googleapis．com",
		"fcm｡googleapis｡com.",
		"ｆｃｍ.googleapis.com",
		" FCM.googleapis.com.:443",
	} {
		if err := Check(h, "connect to"); err == nil {
			t.Errorf("%q got past the list", h)
		}
	}
	defer SetCustom(nil)
	SetCustom([]Entry{{Host: "xn--bcher-kva.example", Category: "telemetry"}})
	if e, ok := Match("www.bücher.example"); !ok || e.Host != "xn--bcher-kva.example" {
		t.Errorf("IDNA: %+v %v", e, ok)
	}
	if !ValidHost("bücher.example") {
		t.Error("an IDN is a valid host")
	}
}

// TestSEC2_MatrixOrgLikeSignal (M1, owner 2026-12-15): matrix.org is
// refused (homewren never contacts it) at the same level as Signal: one
// organisation whose chats are end-to-end encrypted, so amber.
func TestSEC2_MatrixOrgLikeSignal(t *testing.T) {
	for _, h := range []string{"matrix.org", "matrix-client.matrix.org"} {
		e, ok := Match(h)
		s, _ := Match("signal.org")
		if !ok || e.Category != "platforms-e2ee" || e.Action != Refuse || e.Level != Middleman || e.Level != s.Level || e.Category != s.Category {
			t.Fatalf("%s: %+v %v", h, e, ok)
		}
	}
	if _, ok := Categories()["federated-hosted"]; ok {
		t.Fatal("federated-hosted is gone since list 2026-12-15.1")
	}
	if Check("matrix-client.matrix.org", "connect to") == nil {
		t.Fatal("matrix.org isn't refused")
	}
	if e, _ := Match("discord.com"); e.Level != Compromised {
		t.Fatalf("discord.com: %+v", e)
	}
}

// TestSEC2_CaddyStripsProxyHeaders (M8): the shipped Caddyfile removes every
// client-supplied proxy header on the list before a request reaches homewren,
// for every site it serves.
func TestSEC2_CaddyStripsProxyHeaders(t *testing.T) {
	raw, err := os.ReadFile("../../deploy/Caddyfile")
	if err != nil {
		t.Fatal(err)
	}
	cf := strings.ToLower(string(raw))
	for _, p := range proxies {
		if !strings.Contains(cf, "request_header -"+strings.ToLower(p.header)+"\n") {
			t.Errorf("the Caddyfile doesn't strip %s (%s)", p.header, p.name)
		}
	}
	sites := strings.Count(cf, "\n\treverse_proxy ")
	if n := strings.Count(cf, "import strip_proxy_headers"); n < sites {
		t.Errorf("%d sites, %d strip the proxy headers", sites, n)
	}
}
