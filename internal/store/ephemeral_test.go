// SPDX-License-Identifier: AGPL-3.0-or-later

package store

import (
	"fmt"
	"strings"
	"testing"
	"time"
)

// What is remembered of disappearing messages, so that a retry isn't
// delivered twice, takes a bounded amount of memory however large they are.
func TestEphemeralMemoryIsBounded(t *testing.T) {
	var txns ephTxns
	now := time.Now()
	const n = 2000
	for i := range n {
		text := strings.Repeat("x", 100_000)
		txns.remember("d_1", fmt.Sprint(i), []byte{1}, &Message{Body: &Body{Text: text}}, now)
	}
	kept := 0
	for i := range n {
		if m, err := txns.recall("d_1", fmt.Sprint(i), []byte{1}, now); err != nil {
			t.Fatal(err)
		} else if m != nil {
			kept += len(m.Body.Text)
		}
	}
	if kept > 20<<20 {
		t.Errorf("%d MB of disappearing messages kept in memory", kept>>20)
	}
	if m, _ := txns.recall("d_1", fmt.Sprint(n-1), []byte{1}, now); m == nil {
		t.Error("the latest message isn't remembered: its retry would be delivered twice")
	}
	// Small ones: all of them, and the count adds up once they are forgotten.
	txns = ephTxns{}
	for i := range n {
		txns.remember("d_1", fmt.Sprint(i), []byte{1}, &Message{Body: &Body{Text: "hi"}}, now)
	}
	if len(txns.seen) != n {
		t.Errorf("%d of %d small messages remembered", len(txns.seen), n)
	}
	txns.remember("d_1", "later", []byte{1}, &Message{Body: &Body{Text: "hi"}}, now.Add(2*ephTxnWindow))
	if len(txns.seen) != 1 || len(txns.order) != 1 || txns.bytes != txns.seen["d_1\x00later"].size {
		t.Errorf("after they expired: %d remembered, %d bytes", len(txns.seen), txns.bytes)
	}
}
