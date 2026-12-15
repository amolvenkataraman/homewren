// SPDX-License-Identifier: AGPL-3.0-or-later

package push

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"strings"
	"sync"
	"time"
)

// VAPID is the server's application server key (RFC 8292), an ECDSA P-256
// private key.
type VAPID struct {
	key *ecdsa.PrivateKey
	pub string // base64url of the uncompressed public key
}

// NewVAPID generates a new VAPID key.
func NewVAPID() (*VAPID, error) {
	k, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		return nil, err
	}
	return newVAPID(k)
}

// LoadVAPID loads a key serialized by Bytes (PKCS#8 DER).
func LoadVAPID(b []byte) (*VAPID, error) {
	k, err := x509.ParsePKCS8PrivateKey(b)
	if err != nil {
		return nil, fmt.Errorf("push: vapid key: %w", err)
	}
	ek, ok := k.(*ecdsa.PrivateKey)
	if !ok || ek.Curve != elliptic.P256() {
		return nil, errors.New("push: vapid key is not an ECDSA P-256 key")
	}
	return newVAPID(ek)
}

func newVAPID(k *ecdsa.PrivateKey) (*VAPID, error) {
	pub, err := k.PublicKey.Bytes()
	if err != nil {
		return nil, err
	}
	return &VAPID{key: k, pub: base64.RawURLEncoding.EncodeToString(pub)}, nil
}

// Bytes serializes the private key (PKCS#8 DER) for storage. Keep it secret.
func (v *VAPID) Bytes() []byte {
	b, err := x509.MarshalPKCS8PrivateKey(v.key)
	if err != nil {
		// Cannot happen for a valid P-256 key.
		panic("push: marshal vapid key: " + err.Error())
	}
	return b
}

// PublicKey is the base64url (no padding) uncompressed public key: the
// browser's applicationServerKey and discovery's push.vapid_key.
func (v *VAPID) PublicKey() string { return v.pub }

const (
	jwtLifetime = 12 * time.Hour // RFC 8292 §2: at most 24 h
	jwtRenew    = time.Hour      // make a new token when less than this is left
)

// jwtCache holds one VAPID JWT per audience (push service origin).
type jwtCache struct {
	mu     sync.Mutex
	tokens map[string]cachedJWT
}

type cachedJWT struct {
	token string
	exp   time.Time
}

// token returns a JWT for aud, reusing a cached one until about an hour
// before it expires.
func (c *jwtCache) token(v *VAPID, aud, subject string, now time.Time) (string, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if t, ok := c.tokens[aud]; ok && now.Before(t.exp.Add(-jwtRenew)) {
		return t.token, nil
	}
	exp := now.Add(jwtLifetime).Truncate(time.Second)
	tok, err := v.signJWT(aud, subject, exp)
	if err != nil {
		return "", err
	}
	if c.tokens == nil {
		c.tokens = make(map[string]cachedJWT)
	}
	c.tokens[aud] = cachedJWT{token: tok, exp: exp}
	return tok, nil
}

// signJWT makes an ES256 JWT with the aud, exp and sub claims.
func (v *VAPID) signJWT(aud, subject string, exp time.Time) (string, error) {
	claims := struct {
		Aud string `json:"aud"`
		Exp int64  `json:"exp"`
		Sub string `json:"sub,omitempty"`
	}{aud, exp.Unix(), subject}
	cj, err := json.Marshal(claims)
	if err != nil {
		return "", err
	}
	enc := base64.RawURLEncoding
	signing := enc.EncodeToString([]byte(`{"typ":"JWT","alg":"ES256"}`)) + "." + enc.EncodeToString(cj)
	h := sha256.Sum256([]byte(signing))
	r, s, err := ecdsa.Sign(rand.Reader, v.key, h[:])
	if err != nil {
		return "", err
	}
	sig := make([]byte, 64) // JWS ES256: raw r || s, 32 bytes each
	r.FillBytes(sig[:32])
	s.FillBytes(sig[32:])
	return signing + "." + enc.EncodeToString(sig), nil
}

// audience is the origin of a push endpoint: scheme://host[:port], with the
// default port left out and the host in lower case.
func audience(u *url.URL) string {
	host := strings.ToLower(u.Hostname())
	if strings.Contains(host, ":") {
		host = "[" + host + "]"
	}
	if p := u.Port(); p != "" && !(u.Scheme == "https" && p == "443") {
		host += ":" + p
	}
	return u.Scheme + "://" + host
}
