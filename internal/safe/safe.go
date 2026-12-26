// SPDX-License-Identifier: AGPL-3.0-or-later

// Package safe keeps a panic in one background goroutine from taking all of
// homewren down: it logs the panic with its stack (the runbook's watch script
// alerts on "panic" in the journal) and lets the rest run on.
package safe

import (
	"context"
	"log"
	"runtime/debug"
	"time"
)

// Recover logs a panic, if any, and swallows it. Defer it directly at the
// top of a goroutine: defer safe.Recover("push send").
func Recover(what string) {
	if v := recover(); v != nil {
		log.Printf("panic in %s (recovered, homewren keeps running): %v\n%s", what, v, debug.Stack())
	}
}

// Run calls fn and reports whether it panicked (logged, as Recover).
func Run(what string, fn func()) (panicked bool) {
	defer func() {
		if v := recover(); v != nil {
			panicked = true
			log.Printf("panic in %s (recovered, homewren keeps running): %v\n%s", what, v, debug.Stack())
		}
	}()
	fn()
	return false
}

// Loop runs fn(ctx) and, if it panics, runs it again after a pause, until
// ctx is done. A normal return ends the loop.
func Loop(ctx context.Context, what string, fn func(context.Context)) {
	pause := time.Second
	for {
		if !Run(what, func() { fn(ctx) }) {
			return
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(pause):
		}
		if pause < time.Minute {
			pause *= 2
		}
	}
}
