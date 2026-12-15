// SPDX-License-Identifier: AGPL-3.0-or-later

package push

import (
	"bytes"
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/ecdh"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/hkdf"
	"crypto/rand"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"errors"
	"io"
	"math/big"
	"net"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"net/url"
	"strings"
	"sync"
	"testing"
	"time"
)

func b64(t *testing.T, s string) []byte {
	t.Helper()
	b, err := base64.RawURLEncoding.DecodeString(s)
	if err != nil {
		t.Fatalf("decode %q: %v", s, err)
	}
	return b
}

// RFC 8291 Appendix A.
func TestEncryptRFC8291Vector(t *testing.T) {
	plaintext := []byte("When I grow up, I want to be a watermelon")
	asPriv := b64(t, "yfWPiYE-n46HLnH0KqZOF1fJJU3MYrct3AELtAQ-oRw")
	asPub := b64(t, "BP4z9KsN6nGRTbVYI_c7VJSPQTBtkgcy27mlmlMoZIIgDll6e3vCYLocInmYWAmS6TlzAC8wEqKK6PBru3jl7A8")
	uaPub := b64(t, "BCVxsr7N_eNgVRqvHtD0zTZsEc6-VV-JvLexhqUzORcxaOzi6-AYWXvTBHm4bjyPjs7Vd8pZGH6SRpkNtoIAiw4")
	auth := b64(t, "BTBZMqHH6r4Tts7J_aSIgg")
	salt := b64(t, "DGv6ra1nlYgDCS1FRnbzlw")
	want := "DGv6ra1nlYgDCS1FRnbzlwAAEABBBP4z9KsN6nGRTbVYI_c7VJSPQTBtkgcy27mlmlMoZIIgDll6e3vCYLocInmYWAmS6TlzAC8wEqKK6PBru3jl7A_yl95bQpu6cVPTpK4Mqgkf1CXztLVBSt2Ks3oZwbuwXPXLWyouBWLVWGNWQexSgSxsj_Qulcy4a-fN"

	eph, err := ecdh.P256().NewPrivateKey(asPriv)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(eph.PublicKey().Bytes(), asPub) {
		t.Fatal("as_public does not match as_private")
	}
	sub := Subscription{Endpoint: "https://push.example.net/x", P256dh: uaPub, Auth: auth}
	got, err := encrypt(sub, plaintext, eph, salt)
	if err != nil {
		t.Fatal(err)
	}
	if g := base64.RawURLEncoding.EncodeToString(got); g != want {
		t.Fatalf("ciphertext mismatch\n got  %s\n want %s", g, want)
	}

	// And the user agent's side of the vector decrypts it.
	uaPriv, err := ecdh.P256().NewPrivateKey(b64(t, "q1dXpw3UpT5VOmu_cf_v6ih07Aems3njxI-JWgLcM94"))
	if err != nil {
		t.Fatal(err)
	}
	pt, err := decryptUA(uaPriv, auth, got)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(pt, plaintext) {
		t.Fatalf("decrypted %q", pt)
	}
}

// decryptUA decrypts a one-record aes128gcm message as the user agent.
func decryptUA(ua *ecdh.PrivateKey, auth, msg []byte) ([]byte, error) {
	if len(msg) < 21 {
		return nil, errors.New("short")
	}
	salt := msg[:16]
	rs := binary.BigEndian.Uint32(msg[16:20])
	idlen := int(msg[20])
	if len(msg) < 21+idlen {
		return nil, errors.New("short keyid")
	}
	asPubB := msg[21 : 21+idlen]
	rec := msg[21+idlen:]
	if uint32(len(rec)) > rs {
		return nil, errors.New("record longer than rs")
	}
	asPub, err := ecdh.P256().NewPublicKey(asPubB)
	if err != nil {
		return nil, err
	}
	secret, err := ua.ECDH(asPub)
	if err != nil {
		return nil, err
	}
	info := append([]byte("WebPush: info\x00"), ua.PublicKey().Bytes()...)
	info = append(info, asPubB...)
	ikm, err := hkdf.Key(sha256.New, secret, auth, string(info), 32)
	if err != nil {
		return nil, err
	}
	prk, _ := hkdf.Extract(sha256.New, ikm, salt)
	cek, _ := hkdf.Expand(sha256.New, prk, "Content-Encoding: aes128gcm\x00", 16)
	nonce, _ := hkdf.Expand(sha256.New, prk, "Content-Encoding: nonce\x00", 12)
	blk, _ := aes.NewCipher(cek)
	gcm, _ := cipher.NewGCM(blk)
	pt, err := gcm.Open(nil, nonce, rec, nil)
	if err != nil {
		return nil, err
	}
	// Strip padding: last non-zero byte must be 0x02 (last record).
	i := len(pt) - 1
	for i >= 0 && pt[i] == 0 {
		i--
	}
	if i < 0 || pt[i] != 0x02 {
		return nil, errors.New("bad padding delimiter")
	}
	return pt[:i], nil
}

type testUA struct {
	priv *ecdh.PrivateKey
	auth []byte
}

func newUA(t *testing.T, endpoint string) (testUA, Subscription) {
	t.Helper()
	priv, err := ecdh.P256().GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	auth := make([]byte, 16)
	rand.Read(auth)
	return testUA{priv, auth}, Subscription{Endpoint: endpoint, P256dh: priv.PublicKey().Bytes(), Auth: auth}
}

func TestEncryptRoundTrip(t *testing.T) {
	ua, sub := newUA(t, "https://push.example.net/sub")
	payload := []byte(`{"v":1,"type":"msg","conv":"c_1","id":"m_1","n":42}`)
	c1, err := Encrypt(sub, payload)
	if err != nil {
		t.Fatal(err)
	}
	c2, _ := Encrypt(sub, payload)
	if bytes.Equal(c1[:16], c2[:16]) || bytes.Equal(c1[21:86], c2[21:86]) {
		t.Fatal("salt or ephemeral key reused")
	}
	pt, err := decryptUA(ua.priv, ua.auth, c1)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(pt, payload) {
		t.Fatalf("got %q", pt)
	}

	// The largest allowed payload fits in 4096 bytes; one more is refused.
	big := bytes.Repeat([]byte("x"), MaxPayload)
	c, err := Encrypt(sub, big)
	if err != nil {
		t.Fatal(err)
	}
	if len(c) != MaxEncrypted {
		t.Fatalf("max payload encrypts to %d bytes", len(c))
	}
	if pt, err := decryptUA(ua.priv, ua.auth, c); err != nil || !bytes.Equal(pt, big) {
		t.Fatalf("max payload round trip: %v", err)
	}
	if _, err := Encrypt(sub, append(big, 'x')); !errors.Is(err, ErrPayloadTooLarge) {
		t.Fatalf("oversized payload: %v", err)
	}

	// Bad keys are refused.
	bad := sub
	bad.Auth = bad.Auth[:8]
	if _, err := Encrypt(bad, payload); err == nil {
		t.Fatal("short auth accepted")
	}
	bad = sub
	bad.P256dh = bytes.Repeat([]byte{4}, 65)
	if _, err := Encrypt(bad, payload); err == nil {
		t.Fatal("off-curve p256dh accepted")
	}
}

type jwtParts struct {
	Header map[string]any
	Claims struct {
		Aud string `json:"aud"`
		Exp int64  `json:"exp"`
		Sub string `json:"sub"`
	}
}

// verifyJWT checks an ES256 JWT against a base64url uncompressed public key.
func verifyJWT(t *testing.T, tok, pubKey string) jwtParts {
	t.Helper()
	parts := strings.Split(tok, ".")
	if len(parts) != 3 {
		t.Fatalf("jwt has %d parts", len(parts))
	}
	pub, err := ecdsa.ParseUncompressedPublicKey(elliptic.P256(), b64(t, pubKey))
	if err != nil {
		t.Fatal(err)
	}
	sig := b64(t, parts[2])
	if len(sig) != 64 {
		t.Fatalf("signature is %d bytes, want raw 64", len(sig))
	}
	h := sha256.Sum256([]byte(parts[0] + "." + parts[1]))
	if !ecdsa.Verify(pub, h[:], new(big.Int).SetBytes(sig[:32]), new(big.Int).SetBytes(sig[32:])) {
		t.Fatal("jwt signature does not verify")
	}
	var p jwtParts
	if err := json.Unmarshal(b64(t, parts[0]), &p.Header); err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(b64(t, parts[1]), &p.Claims); err != nil {
		t.Fatal(err)
	}
	if p.Header["alg"] != "ES256" || p.Header["typ"] != "JWT" {
		t.Fatalf("header %v", p.Header)
	}
	return p
}

func TestVAPIDJWT(t *testing.T) {
	v, err := NewVAPID()
	if err != nil {
		t.Fatal(err)
	}
	if k := b64(t, v.PublicKey()); len(k) != 65 || k[0] != 4 {
		t.Fatalf("public key is %d bytes", len(k))
	}
	now := time.Unix(1_800_000_000, 0)
	var c jwtCache

	for _, tc := range []struct{ endpoint, aud string }{
		{"https://fcm.googleapis.com/fcm/send/abc", "https://fcm.googleapis.com"},
		{"https://Updates.Push.Services.Mozilla.com:443/wpush/v2/x", "https://updates.push.services.mozilla.com"},
		{"https://push.home.example:8443/p/1?q=2", "https://push.home.example:8443"},
		{"https://[fd00::1]:8443/p", "https://[fd00::1]:8443"},
	} {
		u, _ := url.Parse(tc.endpoint)
		if got := audience(u); got != tc.aud {
			t.Errorf("audience(%s) = %s, want %s", tc.endpoint, got, tc.aud)
			continue
		}
		tok, err := c.token(v, audience(u), "mailto:admin@example.org", now)
		if err != nil {
			t.Fatal(err)
		}
		p := verifyJWT(t, tok, v.PublicKey())
		if p.Claims.Aud != tc.aud || p.Claims.Sub != "mailto:admin@example.org" {
			t.Errorf("claims %+v", p.Claims)
		}
		if exp := time.Unix(p.Claims.Exp, 0); exp.Sub(now) != 12*time.Hour {
			t.Errorf("exp is %v ahead", exp.Sub(now))
		}
	}

	// Caching: same token for the same audience until an hour before expiry.
	a1, _ := c.token(v, "https://fcm.googleapis.com", "mailto:admin@example.org", now)
	a2, _ := c.token(v, "https://fcm.googleapis.com", "mailto:admin@example.org", now.Add(10*time.Hour))
	if a1 != a2 {
		t.Error("token not reused within its lifetime")
	}
	b, _ := c.token(v, "https://updates.push.services.mozilla.com", "mailto:admin@example.org", now)
	if b == a1 {
		t.Error("token shared across audiences")
	}
	a3, _ := c.token(v, "https://fcm.googleapis.com", "mailto:admin@example.org", now.Add(11*time.Hour+time.Second))
	if a3 == a1 {
		t.Error("token not renewed in its last hour")
	}
	p := verifyJWT(t, a3, v.PublicKey())
	if got := time.Unix(p.Claims.Exp, 0).Sub(now); got != 23*time.Hour+time.Second {
		t.Errorf("renewed exp is %v after start", got)
	}

	// Concurrent use is safe (run with -race).
	var wg sync.WaitGroup
	for range 8 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if _, err := c.token(v, "https://a.example", "", now); err != nil {
				t.Error(err)
			}
		}()
	}
	wg.Wait()
}

func TestVAPIDLoadRoundTrip(t *testing.T) {
	v, err := NewVAPID()
	if err != nil {
		t.Fatal(err)
	}
	w, err := LoadVAPID(v.Bytes())
	if err != nil {
		t.Fatal(err)
	}
	if w.PublicKey() != v.PublicKey() {
		t.Fatal("public key changed after LoadVAPID(Bytes())")
	}
	// A token signed by the loaded key verifies with the original public key.
	tok, err := w.signJWT("https://a.example", "mailto:x@example.org", time.Now().Add(time.Hour))
	if err != nil {
		t.Fatal(err)
	}
	verifyJWT(t, tok, v.PublicKey())

	if _, err := LoadVAPID([]byte("junk")); err == nil {
		t.Fatal("junk accepted")
	}
	// A key on another curve is refused.
	k384, _ := ecdsa.GenerateKey(elliptic.P384(), rand.Reader)
	der, _ := x509.MarshalPKCS8PrivateKey(k384)
	if _, err := LoadVAPID(der); err == nil {
		t.Fatal("P-384 key accepted")
	}
}

type captured struct {
	header http.Header
	body   []byte
}

// pushServer is a TLS push service on loopback that answers with *status
// and hands each request to the test.
func pushServer(t *testing.T, status *int) (*httptest.Server, chan captured) {
	t.Helper()
	got := make(chan captured, 4)
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		got <- captured{r.Header.Clone(), b}
		w.WriteHeader(*status)
		io.WriteString(w, "service says hi")
	}))
	t.Cleanup(srv.Close)
	return srv, got
}

func testSender(t *testing.T, srv *httptest.Server, allowPrivate bool) *Sender {
	t.Helper()
	v, err := NewVAPID()
	if err != nil {
		t.Fatal(err)
	}
	roots := x509.NewCertPool()
	roots.AddCert(srv.Certificate())
	return newSender(v, "mailto:admin@example.org", allowPrivate, roots)
}

func TestSend(t *testing.T) {
	status := http.StatusCreated
	srv, got := pushServer(t, &status)
	s := testSender(t, srv, true)
	ua, sub := newUA(t, srv.URL+"/push/abc")
	payload := []byte(`{"v":1,"type":"msg","conv":"c_1","id":"m_1","n":42}`)
	ctx := context.Background()

	gone, err := s.Send(ctx, sub, payload, Options{Topic: "c_0192f0aa-conversation"})
	if err != nil || gone {
		t.Fatalf("201: gone=%v err=%v", gone, err)
	}
	req := <-got
	h := req.header
	for k, want := range map[string]string{
		"Content-Encoding": "aes128gcm",
		"Content-Type":     "application/octet-stream",
		"Ttl":              "86400",
		"Urgency":          "high",
		"Topic":            Topic("c_0192f0aa-conversation"),
	} {
		if g := h.Get(k); g != want {
			t.Errorf("%s = %q, want %q", k, g, want)
		}
	}
	topic := h.Get("Topic")
	if len(topic) > 32 || strings.Trim(topic, "ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz0123456789-_") != "" {
		t.Errorf("topic %q is not ≤32 base64url chars", topic)
	}
	if Topic("c_a") == Topic("c_b") {
		t.Error("topics collide")
	}
	auth := h.Get("Authorization")
	var tok, k string
	for _, part := range strings.Split(strings.TrimPrefix(auth, "vapid "), ", ") {
		switch {
		case strings.HasPrefix(part, "t="):
			tok = part[2:]
		case strings.HasPrefix(part, "k="):
			k = part[2:]
		}
	}
	if !strings.HasPrefix(auth, "vapid ") || k != s.vapid.PublicKey() || tok == "" {
		t.Fatalf("Authorization %q", auth)
	}
	p := verifyJWT(t, tok, k)
	if u, _ := url.Parse(srv.URL); p.Claims.Aud != "https://"+u.Host {
		t.Errorf("aud %q for %s", p.Claims.Aud, srv.URL)
	}
	pt, err := decryptUA(ua.priv, ua.auth, req.body)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(pt, payload) {
		t.Fatalf("decrypted %q", pt)
	}

	for _, code := range []int{http.StatusNotFound, http.StatusGone} {
		status = code
		gone, err := s.Send(ctx, sub, payload, Options{Topic: "t"})
		<-got
		if err != nil || !gone {
			t.Errorf("%d: gone=%v err=%v", code, gone, err)
		}
	}

	status = http.StatusInternalServerError
	gone, err = s.Send(ctx, sub, payload, Options{Topic: "t"})
	<-got
	var se *StatusError
	if gone || !errors.As(err, &se) || se.Code != 500 || se.Body != "service says hi" {
		t.Errorf("500: gone=%v err=%v", gone, err)
	}

	// A call's ring: short TTL, explicit urgency.
	status = http.StatusCreated
	if _, err := s.Send(ctx, sub, payload, Options{Topic: "k_1", TTL: 45, Urgency: "high"}); err != nil {
		t.Fatal(err)
	}
	if h := (<-got).header; h.Get("Ttl") != "45" || h.Get("Urgency") != "high" || h.Get("Topic") != Topic("k_1") {
		t.Errorf("call push headers: %v", h)
	}

	// A redirect is not followed and counts as an error.
	status = http.StatusFound
	if _, err := s.Send(ctx, sub, payload, Options{Topic: "t"}); err == nil {
		t.Error("302 treated as success")
	}
	<-got

	gone, err = s.Send(ctx, sub, bytes.Repeat([]byte("x"), MaxPayload+1), Options{Topic: "t"})
	if gone || !errors.Is(err, ErrPayloadTooLarge) {
		t.Errorf("large payload: gone=%v err=%v", gone, err)
	}
	select {
	case <-got:
		t.Error("oversized payload was sent")
	default:
	}
}

func TestSendRefusesNonHTTPS(t *testing.T) {
	status := http.StatusCreated
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		t.Error("plain http server was contacted")
		w.WriteHeader(status)
	}))
	defer srv.Close()
	v, _ := NewVAPID()
	s := NewSender(v, "mailto:a@example.org", true, Hosts{"127.0.0.1": true}) // even with private allowed
	_, sub := newUA(t, srv.URL+"/p")
	if _, err := s.Send(context.Background(), sub, []byte("x"), Options{Topic: "t"}); err == nil {
		t.Fatal("http:// endpoint accepted")
	}
	// The client refuses http too, apart from Send's own check.
	req, _ := http.NewRequest(http.MethodPost, srv.URL, nil)
	if resp, err := s.client.Do(req); err == nil {
		resp.Body.Close()
		t.Fatal("client sent a plain http request")
	}

	for _, e := range []string{"http://push.example/x", "ftp://push.example/x", "https:///x", "https://user:pw@push.example/x", "push.example/x", "https:opaque"} {
		if err := ValidateEndpoint(e); err == nil {
			t.Errorf("ValidateEndpoint(%q) accepted", e)
		}
	}
	if err := ValidateEndpoint("https://fcm.googleapis.com/fcm/send/abc"); err != nil {
		t.Error(err)
	}
}

func TestBlockedAddr(t *testing.T) {
	blocked := []string{
		"127.0.0.1", "127.8.9.10", "::1",
		"10.0.0.1", "172.16.5.4", "172.31.255.255", "192.168.1.10",
		"fc00::1", "fd12:3456::1",
		"169.254.169.254", "fe80::1", "fe80::1%eth0",
		"0.0.0.0", "::", "0.1.2.3",
		"224.0.0.1", "239.255.255.250", "ff02::1", "ff05::2",
		"100.64.0.1", "100.127.255.254",
		"255.255.255.255", "240.0.0.1",
		"::ffff:127.0.0.1", "::ffff:10.1.2.3", "::ffff:169.254.169.254",
		"64:ff9b::7f00:1", "64:ff9b::a00:1",
	}
	allowed := []string{
		"8.8.8.8", "142.250.74.10", "100.63.255.255", "100.128.0.0",
		"172.15.255.255", "172.32.0.0", "2001:4860:4860::8888",
		"::ffff:8.8.8.8", "64:ff9b::808:808",
	}
	for _, s := range blocked {
		if !blockedAddr(netip.MustParseAddr(s)) {
			t.Errorf("%s not blocked", s)
		}
	}
	for _, s := range allowed {
		if blockedAddr(netip.MustParseAddr(s)) {
			t.Errorf("%s blocked", s)
		}
	}
	if blockedAddr(netip.Addr{}) != true {
		t.Error("invalid address not blocked")
	}

	// checkDial: the dialer's hook.
	if err := checkDial("tcp4", "10.0.0.1:443", false); !errors.Is(err, ErrBlockedAddress) {
		t.Errorf("10.0.0.1: %v", err)
	}
	if err := checkDial("tcp6", "[fe80::1%eth0]:443", false); !errors.Is(err, ErrBlockedAddress) {
		t.Errorf("fe80::1: %v", err)
	}
	if err := checkDial("tcp4", "8.8.8.8:443", false); err != nil {
		t.Errorf("8.8.8.8: %v", err)
	}
	if err := checkDial("udp", "8.8.8.8:443", false); err == nil {
		t.Error("udp allowed")
	}
	if err := checkDial("tcp4", "10.0.0.1:443", true); err != nil {
		t.Errorf("allowPrivate: %v", err)
	}
}

// A real dial to the loopback TLS server is refused by the guard when
// allowPrivate is false, also when the endpoint names it by host name.
func TestSendGuardDial(t *testing.T) {
	status := http.StatusCreated
	srv, got := pushServer(t, &status)
	s := testSender(t, srv, false)
	u, _ := url.Parse(srv.URL)
	_, port, _ := net.SplitHostPort(u.Host)
	for _, ep := range []string{srv.URL + "/p", "https://localhost:" + port + "/p"} {
		_, sub := newUA(t, ep)
		gone, err := s.Send(context.Background(), sub, []byte("x"), Options{Topic: "t"})
		if gone || !errors.Is(err, ErrBlockedAddress) {
			t.Errorf("%s: gone=%v err=%v", ep, gone, err)
		}
	}
	select {
	case <-got:
		t.Fatal("blocked server was contacted")
	default:
	}

	// The same sender with allowPrivate reaches it.
	s2 := testSender(t, srv, true)
	_, sub := newUA(t, srv.URL+"/p")
	if gone, err := s2.Send(context.Background(), sub, []byte("x"), Options{Topic: "t"}); err != nil || gone {
		t.Fatalf("allowPrivate: gone=%v err=%v", gone, err)
	}
	<-got
}

func TestParseSubscription(t *testing.T) {
	_, sub := newUA(t, "https://push.example/x")
	enc := base64.RawURLEncoding
	got, err := ParseSubscription(sub.Endpoint, enc.EncodeToString(sub.P256dh), base64.URLEncoding.EncodeToString(sub.Auth))
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(got.P256dh, sub.P256dh) || !bytes.Equal(got.Auth, sub.Auth) {
		t.Fatal("keys changed")
	}
	if _, err := ParseSubscription("http://push.example/x", enc.EncodeToString(sub.P256dh), enc.EncodeToString(sub.Auth)); err == nil {
		t.Error("http endpoint accepted")
	}
	if _, err := ParseSubscription(sub.Endpoint, enc.EncodeToString(sub.P256dh[:33]), enc.EncodeToString(sub.Auth)); err == nil {
		t.Error("compressed/short key accepted")
	}
	if _, err := ParseSubscription(sub.Endpoint, enc.EncodeToString(sub.P256dh), enc.EncodeToString(sub.Auth[:12])); err == nil {
		t.Error("short auth accepted")
	}
}

func TestHosts(t *testing.T) {
	for _, bad := range []string{"fcm.googleapis.com", "updates.push.services.mozilla.com", "web.push.apple.com:443", "wns2-by3p.notify.windows.com", "https://ntfy.home.example"} {
		if _, err := ParseHosts("ntfy.home.example," + bad); err == nil {
			t.Errorf("ParseHosts accepted %q", bad)
		}
	}
	hs, err := ParseHosts(" ntfy.home.example , push.home.example:8443 ")
	if err != nil {
		t.Fatal(err)
	}
	for ep, want := range map[string]bool{
		"https://ntfy.home.example/up123":         true,
		"https://ntfy.home.example:8080/up123":    true,
		"https://push.home.example:8443/x":        true,
		"https://push.home.example/x":             false,
		"https://fcm.googleapis.com/fcm/send/abc": false,
		"https://evil.example/x":                  false,
	} {
		if got := hs.Check(ep) == nil; got != want {
			t.Errorf("Check(%s) = %v, want %v", ep, got, want)
		}
	}
	s := NewSender(nil, "mailto:a@b.example", false, hs)
	if _, err := s.Send(context.Background(), Subscription{Endpoint: "https://fcm.googleapis.com/fcm/send/abc"}, nil, Options{}); !errors.Is(err, ErrHostNotAllowed) {
		t.Fatalf("Send to a vendor: %v", err)
	}
}
