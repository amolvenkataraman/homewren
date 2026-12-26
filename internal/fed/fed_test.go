// SPDX-License-Identifier: AGPL-3.0-or-later

package fed

import (
	"context"
	"net"
	"net/http"
	"net/netip"
	"strings"
	"testing"
	"time"
)

func ident(t *testing.T) *Identity {
	t.Helper()
	s, err := NewSeed()
	if err != nil {
		t.Fatal(err)
	}
	id, err := IdentityFromSeed(s)
	if err != nil {
		t.Fatal(err)
	}
	return id
}

func TestSASSymmetric(t *testing.T) {
	a, b := ident(t), ident(t)
	secret := []byte(strings.Repeat("s", 32))
	nonce := []byte("0123456789abcdef")
	x, y := SAS(a.Pub, b.Pub, secret, nonce), SAS(b.Pub, a.Pub, secret, nonce)
	if x != y || len(x) != 7 || x[3] != ' ' {
		t.Fatalf("SAS %q vs %q", x, y)
	}
	if SAS(a.Pub, ident(t).Pub, secret, nonce) == x {
		t.Fatal("a different key gave the same code (1 in 10^6: rerun)")
	}
	if SAS(a.Pub, b.Pub, secret, []byte("fedcba9876543210")) == x {
		t.Fatal("a different nonce gave the same code (1 in 10^6: rerun)")
	}
}

func TestInviteRoundTrip(t *testing.T) {
	id := ident(t)
	in := Invite{URL: "https://a.example/v1", Domain: "a.example", Key: KeyString(id.Pub), Secret: b64.EncodeToString(make([]byte, 32))}
	out, err := DecodeInvite(in.Encode())
	if err != nil || out != in {
		t.Fatalf("%+v %v", out, err)
	}
	in.URL = "http://a.example/v1"
	if _, err := DecodeInvite(in.Encode()); err == nil {
		t.Fatal("plain http invite accepted")
	}
	if _, err := DecodeInvite("hfcpfed1:!!"); err == nil {
		t.Fatal("garbage accepted")
	}
}

func TestSignatures(t *testing.T) {
	a, other := ident(t), ident(t)
	body := []byte(`{"x":1}`)
	req, _ := http.NewRequest("POST", "https://b.example/v1/fed/conversations/c_1/actions?x=1", nil)
	sig := a.SignRequest(req, body, "a.example", "b.example")
	if err := VerifyRequest(req, body, a.Pub, "b.example"); err != nil {
		t.Fatal(err)
	}
	if VerifyRequest(req, []byte(`{"x":2}`), a.Pub, "b.example") == nil {
		t.Fatal("tampered body accepted")
	}
	if VerifyRequest(req, body, other.Pub, "b.example") == nil {
		t.Fatal("wrong key accepted")
	}
	if VerifyRequest(req, body, a.Pub, "c.example") == nil {
		t.Fatal("request for another server accepted")
	}
	rs := a.SignResponse(sig, 200, []byte("ok"))
	if VerifyResponse(a.Pub, sig, 200, []byte("ok"), rs) != nil || VerifyResponse(a.Pub, sig, 201, []byte("ok"), rs) == nil {
		t.Fatal("response signature")
	}
	if !strings.HasPrefix(Fingerprint(a.Pub), "") || len(Fingerprint(a.Pub)) != 39 {
		t.Fatalf("fingerprint %q", Fingerprint(a.Pub))
	}
}

func TestOpenPeersStayOffPrivateAddresses(t *testing.T) {
	for _, a := range []string{"127.0.0.1", "10.1.2.3", "192.168.1.10", "100.100.1.1", "169.254.1.1", "::1", "fd00::1", "::ffff:192.168.0.1", "64:ff9b::a00:1"} {
		if !nonPublic(netip.MustParseAddr(a)) {
			t.Errorf("%s should count as non-public", a)
		}
	}
	for _, a := range []string{"93.184.216.34", "2606:4700::1111"} {
		if nonPublic(netip.MustParseAddr(a)) {
			t.Errorf("%s should count as public", a)
		}
	}
	// An open-tier dial to a loopback listener is refused; once the host is a
	// paired peer's, it goes through.
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			c.Close()
		}
	}()
	f := &Service{private: map[string]string{}, http: http.DefaultClient}
	dial := f.guardedDial(&net.Dialer{Timeout: time.Second})
	if c, err := dial(context.Background(), "tcp", ln.Addr().String()); err == nil {
		c.Close()
		t.Fatal("an open-tier dial reached a loopback address")
	}
	f.allowPrivate("b.example", "https://"+ln.Addr().String()+"/v1")
	c, err := dial(context.Background(), "tcp", ln.Addr().String())
	if err != nil {
		t.Fatalf("a paired peer's private address was refused: %v", err)
	}
	c.Close()
	// Only that address, and only while it is paired.
	other, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer other.Close()
	if c, err := dial(context.Background(), "tcp", other.Addr().String()); err == nil {
		c.Close()
		t.Error("another port of the paired peer's host was reached")
	}
	undo := f.allowPrivate("b.example", "https://nas.lan/v1") // pairing again fails
	undo()
	if c, err := dial(context.Background(), "tcp", ln.Addr().String()); err != nil {
		t.Errorf("a failed pairing took the peer's address away: %v", err)
	} else {
		c.Close()
	}
	f.Forget("b.example")
	if c, err := dial(context.Background(), "tcp", ln.Addr().String()); err == nil {
		c.Close()
		t.Error("a removed peer's private address was still reached")
	}
}

// The newer comparison code depends on both keys and on a nonce from each
// side, and the commit on the nonce it stands for (spec §12.2).
func TestSAS2AndCommit(t *testing.T) {
	a, b := ident(t), ident(t)
	secret := []byte(strings.Repeat("s", 32))
	na, nb := a.pairNonce(secret, b.Pub), []byte("fedcba9876543210")
	if len(na) != nonceSize || string(na) != string(a.pairNonce(secret, b.Pub)) || string(na) == string(b.pairNonce(secret, b.Pub)) {
		t.Fatal("the inviter's nonce isn't its own and the same in both requests")
	}
	x := SAS2(a.Pub, b.Pub, secret, na, nb)
	if len(x) != 7 || x[3] != ' ' {
		t.Fatalf("code %q", x)
	}
	for _, y := range []string{SAS2(ident(t).Pub, b.Pub, secret, na, nb), SAS2(a.Pub, ident(t).Pub, secret, na, nb), SAS2(a.Pub, b.Pub, secret, na, na), SAS2(a.Pub, b.Pub, secret, nb, nb)} {
		if x == y {
			t.Fatal("a different key or nonce gave the same code (1 in 10^6: rerun)")
		}
	}
	c := Commit(a.Pub, b.Pub, na)
	if c != Commit(a.Pub, b.Pub, na) || c == Commit(a.Pub, b.Pub, nb) || c == Commit(a.Pub, a.Pub, na) {
		t.Fatal("the commit doesn't stand for its nonce and keys")
	}
}
