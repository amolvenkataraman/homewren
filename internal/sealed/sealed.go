// SPDX-License-Identifier: AGPL-3.0-or-later

// Package sealed is a PROTOTYPE of the sealed transport (spec appendix
// "Sealed transport", draft, not implemented): an app-to-own-server layer
// inside TLS, so that a proxy that terminates TLS (Cloudflare, ngrok HTTP)
// sees only ciphertext and metadata. Nothing in homewren uses it yet.
//
// It has three parts:
//
//   - Handshake and Channel: Noise_NK_25519_AESGCM_SHA256 (the Noise
//     Protocol Framework, revision 34). The app knows the server's static
//     X25519 sealing key in advance (from a certificate signed by the
//     server's pinned Ed25519 identity key); one round trip gives both sides
//     forward-secret keys, and only the holder of the sealing key can finish
//     it. Each WebSocket binary frame then carries one Noise transport
//     message. This is the shape Signal uses for contact discovery (Noise NK
//     over a WebSocket inside TLS that its front end terminates).
//   - Cert: the sealing key, signed by the identity key, with a validity
//     window, so the sealing key can rotate without re-pairing devices.
//   - Stream: files sealed in 64 KiB AES-256-GCM segments (the STREAM
//     construction, as in age), for uploads and downloads that don't fit a
//     Noise message (at most 65535 bytes).
//
// It uses only the standard library: crypto/ecdh, crypto/hkdf's HMAC
// construction as Noise defines it, and AES-GCM (what WebCrypto offers in
// every browser; ChaCha20-Poly1305 isn't there).
package sealed

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/ecdh"
	"crypto/ed25519"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/binary"
	"errors"
	"strconv"
	"strings"
	"time"
)

// Protocol is the Noise protocol name; its bytes start the handshake hash.
const Protocol = "Noise_NK_25519_AESGCM_SHA256"

// Prologue binds the handshake to this protocol and the server's name, so a
// handshake meant for one server can't be replayed to another.
func Prologue(host string) []byte { return []byte("HFCP-SEALED-v1\n" + strings.ToLower(host)) }

// MaxMessage is Noise's limit on one message, tag included.
const MaxMessage = 65535

const tagSize = 16

var (
	ErrDecrypt   = errors.New("sealed: message failed authentication")
	ErrTooLong   = errors.New("sealed: message longer than 65535 bytes")
	ErrHandshake = errors.New("sealed: bad handshake message")
	ErrNonce     = errors.New("sealed: nonce exhausted")
	ErrCert      = errors.New("sealed: sealing key certificate not valid")
)

// --- Noise symmetric state -------------------------------------------------

type cipherState struct {
	k    []byte // nil: no key yet
	n    uint64
	aead cipher.AEAD
}

func (c *cipherState) init(k []byte) {
	blk, _ := aes.NewCipher(k)
	c.aead, _ = cipher.NewGCM(blk)
	c.k, c.n = k, 0
}

// nonce is 32 bits of zeros and the 64-bit counter, big-endian (Noise AESGCM).
func (c *cipherState) nonce() []byte {
	var nb [12]byte
	binary.BigEndian.PutUint64(nb[4:], c.n)
	return nb[:]
}

func (c *cipherState) seal(ad, pt []byte) ([]byte, error) {
	if c.k == nil {
		return append([]byte(nil), pt...), nil
	}
	if c.n == ^uint64(0) {
		return nil, ErrNonce
	}
	out := c.aead.Seal(nil, c.nonce(), pt, ad)
	c.n++
	return out, nil
}

func (c *cipherState) open(ad, ct []byte) ([]byte, error) {
	if c.k == nil {
		return append([]byte(nil), ct...), nil
	}
	if c.n == ^uint64(0) {
		return nil, ErrNonce
	}
	pt, err := c.aead.Open(nil, c.nonce(), ct, ad)
	if err != nil {
		return nil, ErrDecrypt
	}
	c.n++
	return pt, nil
}

type symmetric struct {
	cs    cipherState
	ck, h []byte
}

func newSymmetric(prologue []byte) *symmetric {
	h := make([]byte, 32)
	if len(Protocol) <= 32 {
		copy(h, Protocol)
	} else {
		s := sha256.Sum256([]byte(Protocol))
		h = s[:]
	}
	s := &symmetric{ck: append([]byte(nil), h...), h: h}
	s.mixHash(prologue)
	return s
}

func (s *symmetric) mixHash(data []byte) {
	d := sha256.New()
	d.Write(s.h)
	d.Write(data)
	s.h = d.Sum(nil)
}

// hkdf is Noise's HKDF(chaining_key, input_key_material, 2).
func hkdf2(ck, ikm []byte) ([]byte, []byte) {
	m := hmac.New(sha256.New, ck)
	m.Write(ikm)
	tk := m.Sum(nil)
	m = hmac.New(sha256.New, tk)
	m.Write([]byte{1})
	o1 := m.Sum(nil)
	m = hmac.New(sha256.New, tk)
	m.Write(o1)
	m.Write([]byte{2})
	return o1, m.Sum(nil)
}

func (s *symmetric) mixKey(ikm []byte) {
	ck, k := hkdf2(s.ck, ikm)
	s.ck = ck
	s.cs.init(k)
}

func (s *symmetric) encryptAndHash(pt []byte) ([]byte, error) {
	ct, err := s.cs.seal(s.h, pt)
	if err != nil {
		return nil, err
	}
	s.mixHash(ct)
	return ct, nil
}

func (s *symmetric) decryptAndHash(ct []byte) ([]byte, error) {
	pt, err := s.cs.open(s.h, ct)
	if err != nil {
		return nil, err
	}
	s.mixHash(ct)
	return pt, nil
}

func (s *symmetric) split() (c1, c2 *cipherState) {
	k1, k2 := hkdf2(s.ck, nil)
	c1, c2 = &cipherState{}, &cipherState{}
	c1.init(k1)
	c2.init(k2)
	return c1, c2
}

// --- Handshake ---------------------------------------------------------------

// Client is the app's side of a handshake (the Noise initiator).
type Client struct {
	sym *symmetric
	e   *ecdh.PrivateKey
}

// Server is the server's side (the Noise responder).
type Server struct {
	sym *symmetric
	s   *ecdh.PrivateKey
}

// Channel is an established session: Seal for messages to the peer, Open for
// messages from it. Each direction has its own key and counter; messages
// must be opened in the order they were sealed (a WebSocket keeps order).
type Channel struct {
	send, recv *cipherState
	// Hash is the handshake hash: the same on both sides, unique to the
	// session (for channel binding, e.g. a fingerprint both sides can show).
	Hash []byte
}

// ClientHello starts a handshake with the server whose static sealing key
// is serverKey: Noise NK message 1, "-> e, es", carrying payload encrypted
// to the server's static key (no forward secrecy and replayable: keep it to
// what the server needs to route the session, or leave it empty).
func ClientHello(serverKey *ecdh.PublicKey, host string, payload []byte) (*Client, []byte, error) {
	sym := newSymmetric(Prologue(host))
	sym.mixHash(serverKey.Bytes()) // pre-message: <- s
	e, err := ecdh.X25519().GenerateKey(rand.Reader)
	if err != nil {
		return nil, nil, err
	}
	msg := append([]byte(nil), e.PublicKey().Bytes()...)
	sym.mixHash(e.PublicKey().Bytes())
	dh, err := e.ECDH(serverKey)
	if err != nil {
		return nil, nil, err
	}
	sym.mixKey(dh)
	ct, err := sym.encryptAndHash(payload)
	if err != nil {
		return nil, nil, err
	}
	msg = append(msg, ct...)
	if len(msg) > MaxMessage {
		return nil, nil, ErrTooLong
	}
	return &Client{sym: sym, e: e}, msg, nil
}

// Respond reads message 1 with the server's static key and answers with
// message 2, "<- e, ee", carrying payload (forward secret). It returns the
// client's message-1 payload and the established channel.
func Respond(static *ecdh.PrivateKey, host string, msg1, payload []byte) (clientPayload, msg2 []byte, ch *Channel, err error) {
	if len(msg1) < 32+tagSize || len(msg1) > MaxMessage {
		return nil, nil, nil, ErrHandshake
	}
	sym := newSymmetric(Prologue(host))
	sym.mixHash(static.PublicKey().Bytes())
	re, err := ecdh.X25519().NewPublicKey(msg1[:32])
	if err != nil {
		return nil, nil, nil, ErrHandshake
	}
	sym.mixHash(msg1[:32])
	dh, err := static.ECDH(re)
	if err != nil {
		return nil, nil, nil, ErrHandshake
	}
	sym.mixKey(dh)
	if clientPayload, err = sym.decryptAndHash(msg1[32:]); err != nil {
		return nil, nil, nil, err
	}
	e, err := ecdh.X25519().GenerateKey(rand.Reader)
	if err != nil {
		return nil, nil, nil, err
	}
	msg2 = append([]byte(nil), e.PublicKey().Bytes()...)
	sym.mixHash(e.PublicKey().Bytes())
	dh, err = e.ECDH(re)
	if err != nil {
		return nil, nil, nil, ErrHandshake
	}
	sym.mixKey(dh)
	ct, err := sym.encryptAndHash(payload)
	if err != nil {
		return nil, nil, nil, err
	}
	msg2 = append(msg2, ct...)
	if len(msg2) > MaxMessage {
		return nil, nil, nil, ErrTooLong
	}
	c1, c2 := sym.split()
	return clientPayload, msg2, &Channel{send: c2, recv: c1, Hash: sym.h}, nil
}

// Finish reads message 2 and returns the server's payload and the channel.
// Only the holder of the server's static key could have produced it.
func (c *Client) Finish(msg2 []byte) ([]byte, *Channel, error) {
	if len(msg2) < 32+tagSize || len(msg2) > MaxMessage {
		return nil, nil, ErrHandshake
	}
	re, err := ecdh.X25519().NewPublicKey(msg2[:32])
	if err != nil {
		return nil, nil, ErrHandshake
	}
	c.sym.mixHash(msg2[:32])
	dh, err := c.e.ECDH(re)
	if err != nil {
		return nil, nil, ErrHandshake
	}
	c.sym.mixKey(dh)
	p, err := c.sym.decryptAndHash(msg2[32:])
	if err != nil {
		return nil, nil, err
	}
	c1, c2 := c.sym.split()
	return p, &Channel{send: c1, recv: c2, Hash: c.sym.h}, nil
}

// Seal encrypts one message to the peer, padded to a size bucket so the
// proxy learns less from lengths (see Pad).
func (ch *Channel) Seal(pt []byte) ([]byte, error) {
	p := Pad(pt)
	if len(p)+tagSize > MaxMessage {
		return nil, ErrTooLong
	}
	return ch.send.seal(nil, p)
}

// Open decrypts the peer's next message and removes the padding.
func (ch *Channel) Open(ct []byte) ([]byte, error) {
	p, err := ch.recv.open(nil, ct)
	if err != nil {
		return nil, err
	}
	return Unpad(p)
}

// Pad prefixes the length (4 bytes) and pads with zeros to the next bucket:
// 256 bytes, then powers of two up to 32 KiB, then the largest message (64
// KiB less the tag). A typed message then shows as "small", not as its
// exact length, and a big one as "big".
func Pad(pt []byte) []byte {
	n := len(pt) + 4
	b := 256
	for b < n {
		b *= 2
	}
	if top := MaxMessage - tagSize; b > top {
		b = top
		if n > top {
			b = n // too big for any bucket; Seal refuses it
		}
	}
	out := make([]byte, b)
	binary.BigEndian.PutUint32(out, uint32(len(pt)))
	copy(out[4:], pt)
	return out
}

// Unpad reverses Pad.
func Unpad(p []byte) ([]byte, error) {
	if len(p) < 4 {
		return nil, ErrDecrypt
	}
	n := int(binary.BigEndian.Uint32(p))
	if n > len(p)-4 {
		return nil, ErrDecrypt
	}
	return p[4 : 4+n], nil
}

// --- The sealing key's certificate ------------------------------------------

// Cert is the server's current X25519 sealing key, signed by its long-term
// Ed25519 identity key (the key apps pin from the admin's QR code). Apps
// check it before a handshake, so the sealing key can rotate freely.
type Cert struct {
	Key       string `json:"key"`        // x25519:<base64url>
	NotBefore int64  `json:"not_before"` // Unix time
	NotAfter  int64  `json:"not_after"`
	Sig       string `json:"sig"` // Ed25519 by the identity key, base64url
}

var b64 = base64.RawURLEncoding

func (c Cert) text() []byte {
	return []byte(strings.Join([]string{"HFCP-SEAL-KEY-v1", c.Key, strconv.FormatInt(c.NotBefore, 10), strconv.FormatInt(c.NotAfter, 10)}, "\n"))
}

// NewCert signs key for the window [from, from+valid).
func NewCert(identity ed25519.PrivateKey, key *ecdh.PublicKey, from time.Time, valid time.Duration) Cert {
	c := Cert{Key: "x25519:" + b64.EncodeToString(key.Bytes()), NotBefore: from.Unix(), NotAfter: from.Add(valid).Unix()}
	c.Sig = b64.EncodeToString(ed25519.Sign(identity, c.text()))
	return c
}

// Verify checks the certificate against the pinned identity key at time
// now and returns the sealing key.
func (c Cert) Verify(identity ed25519.PublicKey, now time.Time) (*ecdh.PublicKey, error) {
	sig, err := b64.DecodeString(c.Sig)
	if err != nil || len(identity) != ed25519.PublicKeySize || !ed25519.Verify(identity, c.text(), sig) {
		return nil, ErrCert
	}
	if now.Unix() < c.NotBefore || now.Unix() >= c.NotAfter {
		return nil, ErrCert
	}
	raw, ok := strings.CutPrefix(c.Key, "x25519:")
	if !ok {
		return nil, ErrCert
	}
	kb, err := b64.DecodeString(raw)
	if err != nil {
		return nil, ErrCert
	}
	k, err := ecdh.X25519().NewPublicKey(kb)
	if err != nil {
		return nil, ErrCert
	}
	return k, nil
}

// --- Files: STREAM -----------------------------------------------------------

// Segment is the plaintext size of one sealed file segment.
const Segment = 64 * 1024

// SealFile seals a whole file under a one-time 32-byte key (sent inside the
// channel with the ticket that names the upload or download): AES-256-GCM per
// 64 KiB segment, nonce = 7 zero bytes, a 4-byte segment counter and a final
// flag. Reordering, truncation and splicing all fail to open.
func SealFile(key, data []byte) ([]byte, error) {
	aead, err := fileAEAD(key)
	if err != nil {
		return nil, err
	}
	var out []byte
	for i := uint32(0); ; i++ {
		end := min(len(data), Segment)
		last := end == len(data)
		out = aead.Seal(out, fileNonce(i, last), data[:end], nil)
		data = data[end:]
		if last {
			return out, nil
		}
		if i == ^uint32(0) {
			return nil, ErrTooLong
		}
	}
}

// OpenFile reverses SealFile.
func OpenFile(key, sealed []byte) ([]byte, error) {
	aead, err := fileAEAD(key)
	if err != nil {
		return nil, err
	}
	var out []byte
	for i := uint32(0); ; i++ {
		n := min(len(sealed), Segment+tagSize)
		last := n == len(sealed)
		pt, err := aead.Open(nil, fileNonce(i, last), sealed[:n], nil)
		if err != nil {
			return nil, ErrDecrypt
		}
		out = append(out, pt...)
		sealed = sealed[n:]
		if last {
			return out, nil
		}
	}
}

func fileAEAD(key []byte) (cipher.AEAD, error) {
	if len(key) != 32 {
		return nil, errors.New("sealed: file key must be 32 bytes")
	}
	blk, err := aes.NewCipher(key)
	if err != nil {
		return nil, err
	}
	return cipher.NewGCM(blk)
}

func fileNonce(i uint32, last bool) []byte {
	var nb [12]byte
	binary.BigEndian.PutUint32(nb[7:11], i)
	if last {
		nb[11] = 1
	}
	return nb[:]
}
