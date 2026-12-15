// SPDX-License-Identifier: AGPL-3.0-or-later

// Package fed is HCP server-to-server federation (spec §12): the server's
// federation identity, signed requests and responses, pairing invites and
// comparison codes, the peer client, and the loop that pulls each peer's
// event feed into local replicas.
//
// Authentication: every server has a long-term Ed25519 key. Requests and
// responses between servers carry an Ed25519 signature over the method, path,
// both domains, a timestamp and a hash of the body, made with that key, and
// always travel over TLS. Paired peers (closed tier) pin each other's key at
// pairing; open-tier peers publish theirs in discovery. Signatures rather than
// mutual TLS because the common deployment terminates TLS at a reverse proxy
// (Caddy), where a client certificate never reaches hcpd.
package fed

import (
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"time"
)

// Header names of signed server-to-server messages.
const (
	HdrFrom = "HCP-Fed-From" // the sender's domain
	HdrTo   = "HCP-Fed-To"   // the receiver's domain
	HdrTime = "HCP-Fed-Time" // Unix seconds
	HdrSig  = "HCP-Fed-Sig"  // base64url Ed25519 signature
	HdrAs   = "HCP-Fed-As"   // the sender's user a media upload is for
)

// MaxSkew is how far a request's timestamp may be from the receiver's clock.
const MaxSkew = 5 * time.Minute

// Identity is this server's federation key pair.
type Identity struct {
	Priv ed25519.PrivateKey
	Pub  ed25519.PublicKey
}

// IdentityFromSeed builds the key pair from its 32-byte seed.
func IdentityFromSeed(seed []byte) (*Identity, error) {
	if len(seed) != ed25519.SeedSize {
		return nil, errors.New("federation key: bad seed")
	}
	priv := ed25519.NewKeyFromSeed(seed)
	return &Identity{Priv: priv, Pub: priv.Public().(ed25519.PublicKey)}, nil
}

// NewSeed makes a fresh key seed.
func NewSeed() ([]byte, error) {
	b := make([]byte, ed25519.SeedSize)
	_, err := rand.Read(b)
	return b, err
}

var b64 = base64.RawURLEncoding

// KeyString renders a public key as "ed25519:<base64url>".
func KeyString(pub []byte) string { return "ed25519:" + b64.EncodeToString(pub) }

// ParseKey reads "ed25519:<base64url>".
func ParseKey(s string) (ed25519.PublicKey, error) {
	raw, ok := strings.CutPrefix(s, "ed25519:")
	if !ok {
		return nil, errors.New("federation key must start with ed25519:")
	}
	b, err := b64.DecodeString(raw)
	if err != nil || len(b) != ed25519.PublicKeySize {
		return nil, errors.New("bad federation key")
	}
	return ed25519.PublicKey(b), nil
}

// Fingerprint is a short, readable digest of a key: SHA-256, first 16 bytes,
// in groups of four hex digits.
func Fingerprint(pub []byte) string {
	h := sha256.Sum256(pub)
	x := hex.EncodeToString(h[:16])
	var parts []string
	for i := 0; i < len(x); i += 4 {
		parts = append(parts, x[i:i+4])
	}
	return strings.Join(parts, ":")
}

// SAS is the comparison code both admins see after pairing: six digits from
// a hash of both keys, the invite secret and a nonce. A server in the middle
// would have to present its own key to at least one side, which changes the
// code. The nonce is chosen by the inviting server only after it has received
// the joining server's key, and travels back in its signed response, so
// someone who intercepted the invite can't grind a key of their own to match
// six digits (about 2^20 tries) in advance.
func SAS(keyA, keyB, secret, nonce []byte) string {
	k1, k2 := keyA, keyB
	if string(k1) > string(k2) {
		k1, k2 = k2, k1
	}
	h := sha256.New()
	h.Write([]byte("hcp-fed-sas-v1"))
	h.Write(k1)
	h.Write(k2)
	h.Write(secret)
	h.Write(nonce)
	n := binary.BigEndian.Uint32(h.Sum(nil)[:4]) % 1000000
	return fmt.Sprintf("%03d %03d", n/1000, n%1000)
}

// Invite is a one-time pairing invite (spec §12.2).
type Invite struct {
	URL    string `json:"url"`    // the inviting server's API base, https://…/v1
	Domain string `json:"domain"` // its domain (identity)
	Key    string `json:"key"`    // its federation key, ed25519:…
	Secret string `json:"secret"` // base64url, 32 random bytes
}

const invitePrefix = "hcpfed1:"

// Encode renders the invite as one copyable string.
func (i Invite) Encode() string {
	b, _ := json.Marshal(i)
	return invitePrefix + b64.EncodeToString(b)
}

// DecodeInvite parses an invite string.
func DecodeInvite(s string) (Invite, error) {
	var i Invite
	raw, ok := strings.CutPrefix(strings.TrimSpace(s), invitePrefix)
	if !ok {
		return i, errors.New("not an HCP federation invite")
	}
	b, err := b64.DecodeString(raw)
	if err != nil {
		return i, errors.New("bad invite encoding")
	}
	if err := json.Unmarshal(b, &i); err != nil {
		return i, errors.New("bad invite")
	}
	if _, err := ParseKey(i.Key); err != nil {
		return i, err
	}
	if sec, err := b64.DecodeString(i.Secret); err != nil || len(sec) != 32 {
		return i, errors.New("bad invite secret")
	}
	if !strings.HasPrefix(i.URL, "https://") || i.Domain == "" {
		return i, errors.New("an invite names an https:// URL and a domain")
	}
	return i, nil
}

// SecretHash is what the inviting server stores.
func SecretHash(secret []byte) []byte {
	h := sha256.Sum256(append([]byte("hcp-fed-invite-v1"), secret...))
	return h[:]
}

func bodyHash(body []byte) string {
	h := sha256.Sum256(body)
	return hex.EncodeToString(h[:])
}

func requestString(method, uri, from, to string, ts int64, body []byte) []byte {
	return requestStringHash(method, uri, from, to, ts, bodyHash(body))
}

func requestStringHash(method, uri, from, to string, ts int64, sum string) []byte {
	return []byte("HCP-FED-v1 request\n" + method + "\n" + uri + "\n" + from + "\n" + to + "\n" +
		strconv.FormatInt(ts, 10) + "\n" + sum)
}

func responseString(reqSig string, status int, body []byte) []byte {
	return responseStringHash(reqSig, status, bodyHash(body))
}

func responseStringHash(reqSig string, status int, sum string) []byte {
	return []byte("HCP-FED-v1 response\n" + reqSig + "\n" + strconv.Itoa(status) + "\n" + sum)
}

// SignRequest adds the signature headers to an outgoing request.
func (id *Identity) SignRequest(r *http.Request, body []byte, from, to string) string {
	ts := time.Now().Unix()
	sig := b64.EncodeToString(ed25519.Sign(id.Priv, requestString(r.Method, r.URL.RequestURI(), from, to, ts, body)))
	r.Header.Set(HdrFrom, from)
	r.Header.Set(HdrTo, to)
	r.Header.Set(HdrTime, strconv.FormatInt(ts, 10))
	r.Header.Set(HdrSig, sig)
	return sig
}

// SignResponse signs a response to a request whose signature was reqSig.
func (id *Identity) SignResponse(reqSig string, status int, body []byte) string {
	return b64.EncodeToString(ed25519.Sign(id.Priv, responseString(reqSig, status, body)))
}

// SignResponseHash is SignResponse given the body's sha256 (hex), so a large
// body can be streamed after the header is sent.
func (id *Identity) SignResponseHash(reqSig string, status int, sum string) string {
	return b64.EncodeToString(ed25519.Sign(id.Priv, responseStringHash(reqSig, status, sum)))
}

// ErrBadSignature: a request or response isn't signed by the expected key.
var ErrBadSignature = errors.New("federation: bad or missing signature")

// VerifyRequest checks an incoming request's signature against key, and that
// it was addressed to us (to) recently.
func VerifyRequest(r *http.Request, body []byte, key ed25519.PublicKey, to string) error {
	return VerifyRequestHash(r, bodyHash(body), key, to)
}

// CheckEnvelope checks what can be checked before the body is read: the
// request is signed, recent and addressed to us (to).
func CheckEnvelope(r *http.Request, to string) error {
	ts, err := strconv.ParseInt(r.Header.Get(HdrTime), 10, 64)
	if err != nil || r.Header.Get(HdrSig) == "" {
		return ErrBadSignature
	}
	if d := time.Since(time.Unix(ts, 0)); d > MaxSkew || d < -MaxSkew {
		return errors.New("federation: request time is too far from ours (check the clocks)")
	}
	if !strings.EqualFold(r.Header.Get(HdrTo), to) {
		return errors.New("federation: request is addressed to another server")
	}
	return nil
}

// VerifyRequestHash is VerifyRequest given the body's sha256 (hex), so a
// large body can be streamed to disk and checked afterwards.
func VerifyRequestHash(r *http.Request, sum string, key ed25519.PublicKey, to string) error {
	if err := CheckEnvelope(r, to); err != nil {
		return err
	}
	ts, _ := strconv.ParseInt(r.Header.Get(HdrTime), 10, 64)
	sig, err := b64.DecodeString(r.Header.Get(HdrSig))
	if err != nil || len(key) != ed25519.PublicKeySize ||
		!ed25519.Verify(key, requestStringHash(r.Method, r.URL.RequestURI(), r.Header.Get(HdrFrom), to, ts, sum), sig) {
		return ErrBadSignature
	}
	return nil
}

// VerifyResponse checks a response's signature.
func VerifyResponse(key ed25519.PublicKey, reqSig string, status int, body []byte, sigHdr string) error {
	sig, err := b64.DecodeString(sigHdr)
	if err != nil || len(key) != ed25519.PublicKeySize || !ed25519.Verify(key, responseString(reqSig, status, body), sig) {
		return ErrBadSignature
	}
	return nil
}
