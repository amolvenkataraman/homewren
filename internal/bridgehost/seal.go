// SPDX-License-Identifier: AGPL-3.0-or-later

package bridgehost

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
)

// KeyFileName is the sealing key's file in homewren's data directory: 32 random
// bytes in hex, mode 0600, made on first use. It never enters the database,
// so a database dump alone opens no account (spec §10.10).
const KeyFileName = "bridges.key"

var keyMu sync.Mutex

// Sealer seals built-in bridges' secrets with the key file.
type Sealer struct{ aead cipher.AEAD }

// LoadSealer reads the key file at path, creating it on first use.
func LoadSealer(path string) (*Sealer, error) {
	k, err := loadKey(path)
	if err != nil {
		return nil, err
	}
	return NewSealer(k)
}

// NewSealer makes a Sealer from a 32-byte key.
func NewSealer(key []byte) (*Sealer, error) {
	if len(key) != 32 {
		return nil, errors.New("the bridges key must be 32 bytes")
	}
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, err
	}
	aead, err := cipher.NewGCM(block)
	if err != nil {
		return nil, err
	}
	return &Sealer{aead: aead}, nil
}

func loadKey(path string) ([]byte, error) {
	if path == "" {
		return nil, errors.New("no bridges key file configured")
	}
	keyMu.Lock()
	defer keyMu.Unlock()
	if b, err := os.ReadFile(path); err == nil {
		if fi, err := os.Stat(path); err == nil && fi.Mode().Perm()&0o077 != 0 {
			return nil, fmt.Errorf("the bridges key file %s is readable by others (mode %v): make it 0600", path, fi.Mode().Perm())
		}
		k, err := hex.DecodeString(strings.TrimSpace(string(b)))
		if err != nil || len(k) != 32 {
			return nil, fmt.Errorf("the bridges key file %s is damaged", path)
		}
		return k, nil
	} else if !errors.Is(err, os.ErrNotExist) {
		// Unreadable is an error, never "no key" (review finding 6).
		return nil, fmt.Errorf("reading the bridges key file: %w", err)
	}
	k := make([]byte, 32)
	if _, err := rand.Read(k); err != nil {
		return nil, err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return nil, err
	}
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return nil, err
	}
	if _, err := f.WriteString(hex.EncodeToString(k) + "\n"); err != nil {
		f.Close()
		return nil, err
	}
	return k, f.Close()
}

// aad binds a sealed value to its bridge and field: a value copied into
// another bridge's row, or into another field, doesn't open.
func aad(bridgeID, field string) []byte {
	return []byte("hcp-bridge-secret-v1\x00" + bridgeID + "\x00" + field)
}

// Seal encrypts a secret for one bridge's field.
func (s *Sealer) Seal(bridgeID, field string, plain []byte) string {
	nonce := make([]byte, s.aead.NonceSize())
	if _, err := rand.Read(nonce); err != nil {
		panic(err)
	}
	ct := s.aead.Seal(nonce, nonce, plain, aad(bridgeID, field))
	return "v1:" + base64.RawStdEncoding.EncodeToString(ct)
}

// Open decrypts what Seal made for the same bridge and field.
func (s *Sealer) Open(bridgeID, field, sealed string) ([]byte, error) {
	raw, ok := strings.CutPrefix(sealed, "v1:")
	if !ok {
		return nil, errors.New("unknown sealed format")
	}
	ct, err := base64.RawStdEncoding.DecodeString(raw)
	if err != nil || len(ct) < s.aead.NonceSize() {
		return nil, errors.New("damaged sealed value")
	}
	n := s.aead.NonceSize()
	plain, err := s.aead.Open(nil, ct[:n], ct[n:], aad(bridgeID, field))
	if err != nil {
		return nil, fmt.Errorf("the sealed %s doesn't open with this server's bridges key", field)
	}
	return plain, nil
}
