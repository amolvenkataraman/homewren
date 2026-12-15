// SPDX-License-Identifier: AGPL-3.0-or-later

// Package auth hashes passwords (argon2id), makes bearer tokens and resolves
// them to a principal for each request.
package auth

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"errors"
	"fmt"
	"net/http"
	"runtime/debug"
	"strings"
	"sync"
	"time"

	"golang.org/x/crypto/argon2"

	"hcpd/internal/herr"
	"hcpd/internal/store"
)

// argon2id parameters (RFC 9106 second recommended option, scaled for a home server).
const (
	argTime    = 3
	argMemory  = 64 * 1024
	argThreads = 2
	argKeyLen  = 32
)

// Each hash takes argMemory KiB (64 MiB), so concurrent logins could exhaust
// RAM: at most hashSlots hashes run at once; the rest wait. Each hash uses
// argThreads cores, so 2 slots keep 4 cores busy for about 128 MiB.
const hashSlots = 2

var slots = make(chan struct{}, hashSlots)

func idKey(pw, salt []byte, t, m uint32, p uint8, n uint32) []byte {
	slots <- struct{}{}
	defer func() {
		<-slots
		releaseSoon()
	}()
	return argon2.IDKey(pw, salt, t, m, p, n)
}

// The Go runtime keeps freed hash memory for reuse, so a burst of logins
// would leave hcpd hundreds of MB larger for good. Five seconds after the
// last hash, hand it back to the OS (one forced GC; cheap at that point).
var (
	releaseMu    sync.Mutex
	releaseTimer *time.Timer
)

func releaseSoon() {
	releaseMu.Lock()
	defer releaseMu.Unlock()
	if releaseTimer == nil {
		releaseTimer = time.AfterFunc(5*time.Second, func() {
			if len(slots) == 0 {
				debug.FreeOSMemory()
			}
		})
		return
	}
	releaseTimer.Reset(5 * time.Second)
}

// HashPassword returns an encoded argon2id hash.
func HashPassword(pw string) (string, error) {
	salt := make([]byte, 16)
	if _, err := rand.Read(salt); err != nil {
		return "", err
	}
	key := idKey([]byte(pw), salt, argTime, argMemory, argThreads, argKeyLen)
	b64 := base64.RawStdEncoding
	return fmt.Sprintf("$argon2id$v=%d$m=%d,t=%d,p=%d$%s$%s", argon2.Version, argMemory, argTime, argThreads,
		b64.EncodeToString(salt), b64.EncodeToString(key)), nil
}

// VerifyPassword checks pw against an encoded hash in constant time.
func VerifyPassword(pw, encoded string) bool {
	parts := strings.Split(encoded, "$")
	if len(parts) != 6 || parts[1] != "argon2id" {
		return false
	}
	var m, t uint32
	var p uint8
	if _, err := fmt.Sscanf(parts[3], "m=%d,t=%d,p=%d", &m, &t, &p); err != nil || m > 1<<20 || t > 16 || p == 0 {
		return false // malformed, or parameters that would cost unreasonable memory or time
	}
	b64 := base64.RawStdEncoding
	salt, err1 := b64.DecodeString(parts[4])
	want, err2 := b64.DecodeString(parts[5])
	if err1 != nil || err2 != nil {
		return false
	}
	got := idKey([]byte(pw), salt, t, m, p, uint32(len(want)))
	return subtle.ConstantTimeCompare(got, want) == 1
}

// dummyHash makes failed logins for unknown users cost the same as real ones.
var dummyHash, _ = HashPassword("not a real password")

// VerifyDummy burns the same time as a real verification.
func VerifyDummy(pw string) { VerifyPassword(pw, dummyHash) }

// NewToken returns a random bearer token and the hash to store.
func NewToken() (string, []byte, error) {
	b := make([]byte, 32)
	if _, err := rand.Read(b); err != nil {
		return "", nil, err
	}
	tok := base64.RawURLEncoding.EncodeToString(b)
	return tok, HashToken(tok), nil
}

// HashToken is how tokens are stored and looked up.
func HashToken(tok string) []byte {
	h := sha256.Sum256([]byte(tok))
	return h[:]
}

// Principal is the authenticated caller.
type Principal struct {
	User     store.User
	DeviceID string
	Token    string
	// Bridges profile (spec §10.2): set when the token is a bridge's. With
	// HCP-Act-As, User is the user acted as and ActAs is set; DeviceID stays
	// the bridge's device.
	Bridge *store.Bridge
	ActAs  bool
	// Bots profile (spec §11): set when the token is a bot's.
	Bot *store.Bot
}

type ctxKey struct{}

// From returns the request's principal (set by Middleware).
func From(ctx context.Context) *Principal {
	p, _ := ctx.Value(ctxKey{}).(*Principal)
	return p
}

// Resolve looks up a token.
func Resolve(ctx context.Context, st *store.Store, tok string) (*Principal, error) {
	if tok == "" {
		return nil, herr.New(herr.AuthRequired, "missing token")
	}
	dev, u, err := st.DeviceByToken(ctx, HashToken(tok))
	if err != nil {
		return nil, err
	}
	return &Principal{User: u, DeviceID: dev, Token: tok}, nil
}

// BearerToken reads "Authorization: Bearer <token>".
func BearerToken(r *http.Request) string {
	h := r.Header.Get("Authorization")
	if len(h) > 7 && strings.EqualFold(h[:7], "bearer ") {
		return strings.TrimSpace(h[7:])
	}
	return ""
}

// Middleware requires a valid bearer token.
func Middleware(st *store.Store, next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		p, err := Resolve(r.Context(), st, BearerToken(r))
		if err != nil {
			herr.Write(w, err)
			return
		}
		next(w, r.WithContext(context.WithValue(r.Context(), ctxKey{}, p)))
	}
}

// WithPrincipal attaches a principal to a context (for WebSocket auth).
func WithPrincipal(ctx context.Context, p *Principal) context.Context {
	return context.WithValue(ctx, ctxKey{}, p)
}

// ErrNoPrincipal is returned when a handler runs without auth.
var ErrNoPrincipal = errors.New("no principal")
