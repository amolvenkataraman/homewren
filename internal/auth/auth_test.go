// SPDX-License-Identifier: AGPL-3.0-or-later

package auth

import (
	"sync"
	"sync/atomic"
	"testing"
)

func TestPassword(t *testing.T) {
	h, err := HashPassword("correct horse")
	if err != nil {
		t.Fatal(err)
	}
	if !VerifyPassword("correct horse", h) {
		t.Fatal("right password rejected")
	}
	if VerifyPassword("wrong horse", h) {
		t.Fatal("wrong password accepted")
	}
	if VerifyPassword("x", "garbage") {
		t.Fatal("garbage hash accepted")
	}
}

func TestToken(t *testing.T) {
	a, ha, _ := NewToken()
	b, _, _ := NewToken()
	if a == b || len(a) < 40 {
		t.Fatal("tokens should be long and random")
	}
	if string(HashToken(a)) != string(ha) {
		t.Fatal("hash mismatch")
	}
}

// Concurrent hashes are capped, so a burst of logins can't exhaust memory.
func TestHashConcurrencyCap(t *testing.T) {
	var peak atomic.Int32
	done := make(chan struct{})
	go func() {
		for {
			select {
			case <-done:
				return
			default:
				if n := int32(len(slots)); n > peak.Load() {
					peak.Store(n)
				}
			}
		}
	}()
	var wg sync.WaitGroup
	for i := 0; i < 12; i++ {
		wg.Add(1)
		go func() { defer wg.Done(); HashPassword("password-123") }()
	}
	wg.Wait()
	close(done)
	if p := peak.Load(); p > hashSlots || p == 0 {
		t.Fatalf("peak concurrent hashes %d, cap %d", p, hashSlots)
	}
}
