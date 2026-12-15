// SPDX-License-Identifier: AGPL-3.0-or-later

// Package push sends Web Push wake-ups (spec §6.7): payloads encrypted for
// the device with RFC 8291 ("aes128gcm", RFC 8188), requests signed with the
// server's VAPID key (RFC 8292), and an HTTP client that refuses to reach
// non-https or private destinations unless the operator allows it.
package push

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/ecdh"
	"crypto/hkdf"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/binary"
	"errors"
	"fmt"
	"strings"
)

// Subscription is a device's Web Push subscription, as the browser's
// PushSubscription reports it.
type Subscription struct {
	Endpoint string
	P256dh   []byte // 65-byte uncompressed P-256 point
	Auth     []byte // 16 bytes
}

const (
	// MaxEncrypted is the largest body a push service must accept (RFC 8030 §7.2).
	MaxEncrypted = 4096
	// headerLen is the aes128gcm header: salt(16) || rs(4) || idlen(1) || keyid(65).
	headerLen = 16 + 4 + 1 + 65
	// MaxPayload is the largest plaintext that fits in MaxEncrypted as one
	// record: header, then plaintext, the 0x02 padding delimiter and the
	// 16-byte GCM tag.
	MaxPayload = MaxEncrypted - headerLen - 1 - 16
	// recordSize is the rs field. One record holds the whole message.
	recordSize = 4096
)

// ErrPayloadTooLarge is returned when the plaintext would make the encrypted
// body larger than MaxEncrypted.
var ErrPayloadTooLarge = errors.New("push: payload too large")

// Encrypt encrypts payload for sub as one RFC 8188 "aes128gcm" record with
// RFC 8291 keys, using a fresh ephemeral key and a fresh 16-byte salt.
func Encrypt(sub Subscription, payload []byte) ([]byte, error) {
	eph, err := ecdh.P256().GenerateKey(rand.Reader)
	if err != nil {
		return nil, err
	}
	salt := make([]byte, 16)
	if _, err := rand.Read(salt); err != nil {
		return nil, err
	}
	return encrypt(sub, payload, eph, salt)
}

// encrypt is Encrypt with the application server's ephemeral key and the
// salt supplied, so the RFC 8291 test vector can be reproduced.
func encrypt(sub Subscription, payload []byte, eph *ecdh.PrivateKey, salt []byte) ([]byte, error) {
	if len(payload) > MaxPayload {
		return nil, fmt.Errorf("%w: %d bytes, limit %d", ErrPayloadTooLarge, len(payload), MaxPayload)
	}
	if len(salt) != 16 {
		return nil, errors.New("push: salt must be 16 bytes")
	}
	if len(sub.Auth) != 16 {
		return nil, errors.New("push: auth secret must be 16 bytes")
	}
	uaPub, err := ecdh.P256().NewPublicKey(sub.P256dh)
	if err != nil {
		return nil, fmt.Errorf("push: bad p256dh key: %w", err)
	}
	secret, err := eph.ECDH(uaPub)
	if err != nil {
		return nil, fmt.Errorf("push: ecdh: %w", err)
	}
	asPub := eph.PublicKey().Bytes()

	// RFC 8291 §3.4: IKM = HKDF(auth_secret, ecdh_secret, key_info, 32).
	keyInfo := make([]byte, 0, 14+65+65)
	keyInfo = append(keyInfo, "WebPush: info\x00"...)
	keyInfo = append(keyInfo, uaPub.Bytes()...)
	keyInfo = append(keyInfo, asPub...)
	ikm, err := hkdf.Key(sha256.New, secret, sub.Auth, string(keyInfo), 32)
	if err != nil {
		return nil, err
	}

	// RFC 8188 §2.2, §2.3: content-encryption key and nonce from the salt.
	prk, err := hkdf.Extract(sha256.New, ikm, salt)
	if err != nil {
		return nil, err
	}
	cek, err := hkdf.Expand(sha256.New, prk, "Content-Encoding: aes128gcm\x00", 16)
	if err != nil {
		return nil, err
	}
	nonce, err := hkdf.Expand(sha256.New, prk, "Content-Encoding: nonce\x00", 12)
	if err != nil {
		return nil, err
	}
	block, err := aes.NewCipher(cek)
	if err != nil {
		return nil, err
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return nil, err
	}

	out := make([]byte, 0, headerLen+len(payload)+1+gcm.Overhead())
	out = append(out, salt...)
	out = binary.BigEndian.AppendUint32(out, recordSize)
	out = append(out, byte(len(asPub)))
	out = append(out, asPub...)

	// One record, so it is the last one: padding delimiter 0x02 and no padding.
	// The record's sequence number is 0, so the nonce is used unchanged.
	plain := make([]byte, 0, len(payload)+1)
	plain = append(plain, payload...)
	plain = append(plain, 0x02)
	return gcm.Seal(out, nonce, plain, nil), nil
}

// ParseSubscription builds a Subscription from the strings a browser's
// PushSubscription.toJSON() gives: the endpoint and the base64url p256dh and
// auth keys (padding optional). It checks the endpoint with ValidateEndpoint
// and the key lengths and curve point.
func ParseSubscription(endpoint, p256dh, auth string) (Subscription, error) {
	if err := ValidateEndpoint(endpoint); err != nil {
		return Subscription{}, err
	}
	pk, err := decodeB64URL(p256dh)
	if err != nil {
		return Subscription{}, fmt.Errorf("push: p256dh: %w", err)
	}
	if _, err := ecdh.P256().NewPublicKey(pk); err != nil {
		return Subscription{}, fmt.Errorf("push: p256dh is not an uncompressed P-256 point: %w", err)
	}
	as, err := decodeB64URL(auth)
	if err != nil {
		return Subscription{}, fmt.Errorf("push: auth: %w", err)
	}
	if len(as) != 16 {
		return Subscription{}, errors.New("push: auth secret must be 16 bytes")
	}
	return Subscription{Endpoint: endpoint, P256dh: pk, Auth: as}, nil
}

func decodeB64URL(s string) ([]byte, error) {
	return base64.RawURLEncoding.DecodeString(strings.TrimRight(s, "="))
}
