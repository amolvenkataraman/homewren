// SPDX-License-Identifier: AGPL-3.0-or-later

package sealed

import (
	"bytes"
	"crypto/ecdh"
	"crypto/ed25519"
	"crypto/rand"
	"errors"
	"testing"
	"time"
)

func handshake(t *testing.T, host string) (*Channel, *Channel) {
	t.Helper()
	static, _ := ecdh.X25519().GenerateKey(rand.Reader)
	c, m1, err := ClientHello(static.PublicKey(), host, []byte("hello"))
	if err != nil {
		t.Fatal(err)
	}
	if len(m1) != 32+5+16 {
		t.Fatalf("message 1: %d bytes", len(m1))
	}
	got, m2, srv, err := Respond(static, host, m1, []byte("welcome"))
	if err != nil || string(got) != "hello" {
		t.Fatalf("respond: %q %v", got, err)
	}
	p, cli, err := c.Finish(m2)
	if err != nil || string(p) != "welcome" {
		t.Fatalf("finish: %q %v", p, err)
	}
	if !bytes.Equal(cli.Hash, srv.Hash) {
		t.Fatal("handshake hashes differ")
	}
	return cli, srv
}

func TestRoundTrip(t *testing.T) {
	cli, srv := handshake(t, "chat.home.example")
	for i, msg := range []string{"", "hi", string(make([]byte, 5000)), "last"} {
		ct, err := cli.Seal([]byte(msg))
		if err != nil {
			t.Fatal(err)
		}
		if bytes.Contains(ct, []byte("last")) && msg == "last" {
			t.Fatal("plaintext visible")
		}
		pt, err := srv.Open(ct)
		if err != nil || string(pt) != msg {
			t.Fatalf("%d: %q %v", i, pt, err)
		}
		back, _ := srv.Seal([]byte("re: " + msg))
		if pt, err := cli.Open(back); err != nil || string(pt) != "re: "+msg {
			t.Fatalf("reply %d: %v", i, err)
		}
	}
}

// Sizes come in buckets: a proxy sees "small", not the exact length.
func TestPadding(t *testing.T) {
	cli, _ := handshake(t, "h")
	a, _ := cli.Seal([]byte("ok"))
	b, _ := cli.Seal([]byte("a longer message, still under the first bucket"))
	if len(a) != len(b) || len(a) != 256+16 {
		t.Fatalf("sizes %d %d", len(a), len(b))
	}
	c, _ := cli.Seal(make([]byte, 300))
	if len(c) != 512+16 {
		t.Fatalf("second bucket: %d", len(c))
	}
	if _, err := cli.Seal(make([]byte, MaxMessage)); !errors.Is(err, ErrTooLong) {
		t.Fatalf("too long: %v", err)
	}
}

// A proxy can't read, change, replay, reorder or redirect messages.
func TestTampering(t *testing.T) {
	cli, srv := handshake(t, "chat.home.example")
	m1, _ := cli.Seal([]byte("one"))
	m2, _ := cli.Seal([]byte("two"))
	bad := append([]byte(nil), m1...)
	bad[10] ^= 1
	if _, err := srv.Open(bad); !errors.Is(err, ErrDecrypt) {
		t.Fatalf("flipped bit: %v", err)
	}
	if _, err := srv.Open(m2); !errors.Is(err, ErrDecrypt) { // out of order
		t.Fatalf("reordered: %v", err)
	}

	// Message 1 for one server can't be answered by another, or for another name.
	static, _ := ecdh.X25519().GenerateKey(rand.Reader)
	other, _ := ecdh.X25519().GenerateKey(rand.Reader)
	_, h1, _ := ClientHello(static.PublicKey(), "chat.home.example", nil)
	if _, _, _, err := Respond(other, "chat.home.example", h1, nil); err == nil {
		t.Fatal("another server key opened message 1")
	}
	if _, _, _, err := Respond(static, "evil.example", h1, nil); err == nil {
		t.Fatal("another host name opened message 1")
	}

	// A proxy that answers with its own key (it doesn't have the server's) fails at Finish.
	c, h1, _ := ClientHello(static.PublicKey(), "chat.home.example", nil)
	_, m2fake, _, _ := Respond(other, "chat.home.example", mustFake(t, other.PublicKey()), nil)
	if _, _, err := c.Finish(m2fake); err == nil {
		t.Fatal("finished with a reply from the wrong key")
	}
	_ = h1
}

func mustFake(t *testing.T, k *ecdh.PublicKey) []byte {
	_, m, err := ClientHello(k, "chat.home.example", nil)
	if err != nil {
		t.Fatal(err)
	}
	return m
}

func TestCert(t *testing.T) {
	idPub, idPriv, _ := ed25519.GenerateKey(rand.Reader)
	seal, _ := ecdh.X25519().GenerateKey(rand.Reader)
	now := time.Unix(1_800_000_000, 0)
	c := NewCert(idPriv, seal.PublicKey(), now, 30*24*time.Hour)
	k, err := c.Verify(idPub, now.Add(time.Hour))
	if err != nil || !k.Equal(seal.PublicKey()) {
		t.Fatalf("verify: %v", err)
	}
	if _, err := c.Verify(idPub, now.Add(31*24*time.Hour)); err == nil {
		t.Fatal("expired certificate accepted")
	}
	otherPub, _, _ := ed25519.GenerateKey(rand.Reader)
	if _, err := c.Verify(otherPub, now); err == nil {
		t.Fatal("certificate from another identity accepted")
	}
	swapped, _ := ecdh.X25519().GenerateKey(rand.Reader)
	c2 := c
	c2.Key = NewCert(idPriv, swapped.PublicKey(), now, time.Hour).Key
	if _, err := c2.Verify(idPub, now); err == nil {
		t.Fatal("swapped key accepted")
	}
}

func TestFiles(t *testing.T) {
	key := make([]byte, 32)
	rand.Read(key)
	for _, n := range []int{0, 1, Segment - 1, Segment, Segment + 1, 3*Segment + 17} {
		data := make([]byte, n)
		rand.Read(data)
		s, err := SealFile(key, data)
		if err != nil {
			t.Fatal(err)
		}
		segs := n/Segment + 1
		if n > 0 && n%Segment == 0 {
			segs = n / Segment
		}
		if len(s) != n+segs*16 {
			t.Fatalf("%d bytes sealed to %d", n, len(s))
		}
		got, err := OpenFile(key, s)
		if err != nil || !bytes.Equal(got, data) {
			t.Fatalf("%d bytes: %v", n, err)
		}
		if n > Segment {
			if _, err := OpenFile(key, s[:Segment+16]); err == nil {
				t.Fatalf("%d: truncated file opened", n)
			}
		}
	}
	other := make([]byte, 32)
	s, _ := SealFile(key, []byte("photo"))
	if _, err := OpenFile(other, s); err == nil {
		t.Fatal("opened with another key")
	}
}

func BenchmarkHandshake(b *testing.B) {
	static, _ := ecdh.X25519().GenerateKey(rand.Reader)
	for b.Loop() {
		c, m1, _ := ClientHello(static.PublicKey(), "h", nil)
		_, m2, _, _ := Respond(static, "h", m1, nil)
		c.Finish(m2)
	}
}

func BenchmarkSeal1K(b *testing.B) {
	cli, srv := func() (*Channel, *Channel) {
		static, _ := ecdh.X25519().GenerateKey(rand.Reader)
		c, m1, _ := ClientHello(static.PublicKey(), "h", nil)
		_, m2, s, _ := Respond(static, "h", m1, nil)
		_, cl, _ := c.Finish(m2)
		return cl, s
	}()
	msg := make([]byte, 1000)
	b.SetBytes(1000)
	for b.Loop() {
		ct, _ := cli.Seal(msg)
		srv.Open(ct)
	}
}

// TestSEC2_PaddingTopBucket (LOW): between 32 KiB and the largest message
// there is still a bucket (the largest size), so a big message doesn't show
// its exact length.
func TestSEC2_PaddingTopBucket(t *testing.T) {
	top := MaxMessage - tagSize
	for _, n := range []int{32*1024 + 1, 40000, 50000, top - 4} {
		if p := Pad(make([]byte, n)); len(p) != top {
			t.Errorf("%d bytes padded to %d, want the top bucket %d", n, len(p), top)
		}
		if got, err := Unpad(Pad(make([]byte, n))); err != nil || len(got) != n {
			t.Errorf("%d bytes: unpad %d %v", n, len(got), err)
		}
	}
	if p := Pad(make([]byte, 20000)); len(p) != 32*1024 {
		t.Errorf("20000 bytes padded to %d", len(p))
	}
	cli, _ := handshake(t, "h")
	a, _ := cli.Seal(make([]byte, 40000))
	b, _ := cli.Seal(make([]byte, 60000))
	if len(a) != len(b) || len(a) != MaxMessage {
		t.Errorf("sealed sizes %d %d, want %d", len(a), len(b), MaxMessage)
	}
}
