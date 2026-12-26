// SPDX-License-Identifier: AGPL-3.0-or-later

package auth

import (
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"homewren/internal/herr"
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

// A flood of logins waits a bounded time for a hash slot, then gets
// rate_limited instead of piling up for ever.
func TestHashSlotTimeout(t *testing.T) {
	h, err := HashPassword("correct horse")
	if err != nil {
		t.Fatal(err)
	}
	old := SlotWait
	SlotWait = 50 * time.Millisecond
	defer func() { SlotWait = old }()
	for i := 0; i < hashSlots; i++ {
		slots <- struct{}{}
	}
	start := time.Now()
	ok, err := CheckPassword("correct horse", h)
	if ok || err != ErrBusy {
		t.Fatalf("all slots taken: ok=%v err=%v, want ErrBusy", ok, err)
	}
	if e := herr.As(err); e == nil || e.Code != herr.RateLimited {
		t.Fatalf("ErrBusy must be rate_limited, got %v", err)
	}
	if d := time.Since(start); d > time.Second {
		t.Fatalf("waited %v", d)
	}
	if _, err := HashPassword("x"); err != ErrBusy {
		t.Fatalf("HashPassword: %v", err)
	}
	for i := 0; i < hashSlots; i++ {
		<-slots
	}
	if ok, err := CheckPassword("correct horse", h); !ok || err != nil {
		t.Fatalf("free slots: ok=%v err=%v", ok, err)
	}
}
