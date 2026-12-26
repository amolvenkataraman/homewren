// SPDX-License-Identifier: AGPL-3.0-or-later

package store

import (
	"bytes"
	"encoding/json"
	"sync"
	"time"

	"homewren/internal/herr"
)

// Ephemeral sends are idempotent too (fix-soon: ephemeral dedupe). They're
// never stored, so the (device, txn) pair is remembered in memory for a
// short window: a retry after a lost answer gets the original message back
// instead of a second delivery to everyone.
const (
	ephTxnWindow = 2 * time.Minute
	ephTxnMax    = 20000    // pairs remembered at most (oldest go first)
	ephTxnBytes  = 16 << 20 // and this many bytes of messages
)

type ephTxn struct {
	m    *Message
	hash []byte
	at   time.Time
	size int
}

type ephTxns struct {
	mu    sync.Mutex
	seen  map[string]ephTxn
	order []string // keys, oldest first
	bytes int      // of the messages in seen
}

// recall returns the message sent earlier with this (device, txn), or a
// conflict.txn error when the same txn carried something else.
func (t *ephTxns) recall(deviceID, txn string, hash []byte, now time.Time) (*Message, error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	e, ok := t.seen[deviceID+"\x00"+txn]
	if !ok || now.Sub(e.at) > ephTxnWindow {
		return nil, nil
	}
	if !bytes.Equal(e.hash, hash) {
		return nil, herr.New(herr.ConflictTxn, "txn was already used for a different message")
	}
	return e.m, nil
}

func (t *ephTxns) remember(deviceID, txn string, hash []byte, m *Message, now time.Time) {
	size := 500
	if b, err := json.Marshal(m); err == nil {
		size += len(b)
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.seen == nil {
		t.seen = map[string]ephTxn{}
	}
	// Forget what's out of the window, and the oldest beyond the cap.
	drop := 0
	for drop < len(t.order) {
		k := t.order[drop]
		if e, ok := t.seen[k]; ok && now.Sub(e.at) <= ephTxnWindow && len(t.order)-drop < ephTxnMax && t.bytes+size <= ephTxnBytes {
			break
		}
		t.bytes -= t.seen[k].size
		delete(t.seen, k)
		drop++
	}
	t.order = t.order[drop:]
	k := deviceID + "\x00" + txn
	if _, ok := t.seen[k]; !ok {
		t.order = append(t.order, k)
	}
	t.bytes += size - t.seen[k].size
	t.seen[k] = ephTxn{m: m, hash: hash, at: now, size: size}
}
