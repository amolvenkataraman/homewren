// homewren patch (HOMEWREN-PATCHES.md 4). Not part of upstream mautrix-go.

package mautrix

import (
	"fmt"
	"os"
	"runtime/debug"
)

// OnPanic hears of a panic in one of the goroutines this library starts.
// One process runs many people's accounts, so one account's bad input must
// not end it.
var OnPanic = func(what string, v any, stack []byte) {
	fmt.Fprintf(os.Stderr, "panic in %s (contained): %v\n%s", what, v, stack)
}

// RecoverPanic reports a panic to OnPanic. Defer it at the top of a goroutine.
func RecoverPanic(what string) {
	if v := recover(); v != nil {
		OnPanic(what, v, debug.Stack())
	}
}
