// SPDX-License-Identifier: AGPL-3.0-or-later

package safe

import (
	"context"
	"sync/atomic"
	"testing"
	"time"
)

func TestRecoverKeepsRunning(t *testing.T) {
	done := make(chan struct{})
	go func() {
		defer close(done)
		defer Recover("test goroutine")
		panic("boom")
	}()
	<-done // the process is still alive
	if !Run("x", func() { panic(1) }) || Run("y", func() {}) {
		t.Fatal("Run reports panics")
	}
}

func TestLoopRestartsAfterPanic(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	var n atomic.Int32
	Loop(ctx, "flaky", func(context.Context) {
		if n.Add(1) == 1 {
			panic("first run")
		}
	})
	if n.Load() != 2 {
		t.Fatalf("ran %d times, want 2 (restart after the panic, then a normal return)", n.Load())
	}
}
