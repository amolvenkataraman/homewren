// SPDX-License-Identifier: AGPL-3.0-or-later

package matrix

// Encrypted events whose room key is late (review findings 2 and 3).
//
// mautrix's crypto helper decrypts m.room.encrypted events. When the room
// key hasn't arrived it waits for it in a goroutine (about 25 seconds, and
// it asks the sender's devices for the key) after the /sync batch is done,
// and finally gives up. Two things used to go wrong:
//
//   - giving up was silent: no DecryptErrorCallback was set, so the message
//     vanished. Now a placeholder takes its place (onDecryptError);
//   - the /sync position was saved before the wait ended, so a restart in
//     that window lost the message for good. Now the saved position stays
//     before the oldest event still waiting (keyWaits.safe), while syncing
//     goes on in memory (the keys arrive through later batches). A restart
//     replays from there: handled events are skipped, and the waiting one is
//     decrypted with the key that has arrived since. A placeholder keeps the
//     position held for Config.KeyWait too, so a restart in that time can
//     still turn it into the real message (sendIn edits it).

import (
	"context"
	"errors"
	"sync"
	"time"

	"maunium.net/go/mautrix"
	"maunium.net/go/mautrix/crypto/cryptohelper"
	"maunium.net/go/mautrix/event"
	"maunium.net/go/mautrix/id"

	"homewren/internal/bridges/hfcp"
)

type keyWait struct {
	since  string    // the /sync position that replays the event
	at     time.Time // when it started waiting
	failed bool      // relaying it failed: hold until a restart replays it
	gave   time.Time // when the helper gave up and a placeholder was posted
}

// keyWaits tracks one account's events waiting for room keys.
type keyWaits struct {
	mu   sync.Mutex
	wait map[id.EventID]*keyWait
}

func newKeyWaits() *keyWaits { return &keyWaits{wait: map[id.EventID]*keyWait{}} }

func (k *keyWaits) add(ev id.EventID, since string) {
	k.mu.Lock()
	defer k.mu.Unlock()
	if _, ok := k.wait[ev]; !ok {
		k.wait[ev] = &keyWait{since: since, at: time.Now()}
	}
}

func (k *keyWaits) done(ev id.EventID) {
	k.mu.Lock()
	defer k.mu.Unlock()
	delete(k.wait, ev)
}

func (k *keyWaits) fail(ev id.EventID) {
	k.mu.Lock()
	defer k.mu.Unlock()
	if w := k.wait[ev]; w != nil {
		w.failed = true
	}
}

func (k *keyWaits) gaveUp(ev id.EventID) {
	k.mu.Lock()
	defer k.mu.Unlock()
	if w := k.wait[ev]; w != nil {
		w.gave = time.Now()
	}
}

// pending is how many events are waiting (tests).
func (k *keyWaits) pending() int {
	k.mu.Lock()
	defer k.mu.Unlock()
	return len(k.wait)
}

// safe returns the /sync position that is safe to save: next, unless an
// event is still waiting, then the position of the oldest waiting one.
// Waits past keyWait (since the helper gave up) are released; a relay that
// failed is held until a restart.
func (k *keyWaits) safeWith(next string, hold time.Duration) string {
	k.mu.Lock()
	defer k.mu.Unlock()
	var oldest *keyWait
	for ev, w := range k.wait {
		if !w.failed && !w.gave.IsZero() && time.Since(w.gave) > hold {
			delete(k.wait, ev)
			continue
		}
		if !w.failed && w.gave.IsZero() && time.Since(w.at) > hold+time.Minute {
			delete(k.wait, ev) // the helper never answered: don't hold forever
			continue
		}
		if oldest == nil || w.at.Before(oldest.at) {
			oldest = w
		}
	}
	if oldest == nil {
		return next
	}
	return oldest.since
}

// trackEncrypted notes each new encrypted event in a portal before the
// crypto helper tries it.
func (g *Gateway) trackEncrypted(a *account) mautrix.EventHandler {
	return func(ctx context.Context, evt *event.Event) {
		if evt.Mautrix.EventSource&event.SourceTimeline == 0 || evt.ID == "" || g.st.Portal(evt.RoomID.String()) == nil {
			return
		}
		if seen, err := g.st.Seen(ctx, evt.ID.String()); err != nil || seen {
			return
		}
		since, _ := ctx.Value(mautrix.SyncTokenContextKey).(string)
		a.keys.add(evt.ID, since)
	}
}

// onDecrypted relays a decrypted event: at once (within its batch), or
// later once a late key arrived, retrying transient failures a few times.
func (g *Gateway) onDecrypted(a *account) func(ctx context.Context, evt *event.Event) {
	return func(ctx context.Context, evt *event.Event) {
		run, inBatch := ctx.Value(runKey{}).(*syncRun)
		if inBatch && !run.isDone() {
			if err := g.handleMatrix(ctx, a, evt); err != nil {
				if transient(err) {
					record(ctx, err)
					return
				}
				g.log.Warn("bridging a Matrix event failed", "event", evt.ID, "type", evt.Type.Type, "err", err)
			}
			a.keys.done(evt.ID)
			return
		}
		bg := context.WithoutCancel(ctx)
		for try := 0; ; try++ {
			err := g.handleMatrix(bg, a, evt)
			if err == nil || !transient(err) {
				if err != nil {
					g.log.Warn("bridging a late-decrypted Matrix event failed", "event", evt.ID, "err", err)
				}
				a.keys.done(evt.ID)
				return
			}
			if try == 4 {
				g.log.Warn("bridging a late-decrypted Matrix event keeps failing; it is replayed on restart", "event", evt.ID, "err", err)
				a.keys.fail(evt.ID)
				return
			}
			time.Sleep(time.Duration(1<<try) * time.Second)
		}
	}
}

// undecryptable is the placeholder for a message the bridge couldn't decrypt.
const undecryptable = "[An encrypted Matrix message that the bridge couldn't decrypt: the sender's app didn't share its key. Ask them to send it again.]"

// onDecryptError posts a placeholder for an event that couldn't be
// decrypted (finding 2). It is neither linked nor marked handled, so a
// replay after the key arrived turns it into the real message.
func (g *Gateway) onDecryptError(a *account) func(evt *event.Event, err error) {
	return func(evt *event.Event, derr error) {
		g.log.Info("a Matrix message couldn't be decrypted", "event", evt.ID, "room", evt.RoomID, "err", derr)
		p := g.st.Portal(evt.RoomID.String())
		if p == nil {
			a.keys.done(evt.ID)
			return
		}
		ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
		defer cancel()
		mu := g.roomLock(p.RoomID)
		for try := 0; ; try++ {
			err := func() error {
				mu.Lock()
				defer mu.Unlock()
				return g.postUndecryptable(ctx, a, p, evt)
			}()
			if err == nil || !transient(err) || try == 4 {
				if err != nil {
					g.log.Warn("posting the placeholder for an undecryptable Matrix message failed", "event", evt.ID, "err", err)
					a.keys.fail(evt.ID)
					return
				}
				if errors.Is(derr, cryptohelper.NoSessionFound) {
					a.keys.gaveUp(evt.ID) // the key may still come: hold the position a while
					go func() {
						_ = g.guard("a late room key", func() error { g.lateKey(a, evt); return nil })
					}()
				} else {
					a.keys.done(evt.ID) // it will never decrypt
				}
				return
			}
			time.Sleep(time.Duration(1<<try) * time.Second)
		}
	}
}

func (g *Gateway) postUndecryptable(ctx context.Context, a *account, p *Portal, evt *event.Event) error {
	if evt.Timestamp < p.Created {
		return nil
	}
	who, ok, err := g.actor(ctx, a, p, evt.Sender)
	if err != nil || !ok {
		return err
	}
	_, err = g.sendIn(ctx, p, who, hfcp.SendRequest{
		Txn:    "mx:" + evt.ID.String(),
		Type:   "msg.text",
		Body:   &hfcp.Body{Text: undecryptable},
		Sent:   hfcp.FormatTime(evt.Timestamp),
		Origin: &hfcp.Origin{Net: Net, RemoteID: evt.ID.String(), RemoteFrom: evt.Sender.String()},
	})
	return err
}

func (r *syncRun) isDone() bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.done
}

func (r *syncRun) finish() {
	r.mu.Lock()
	r.done = true
	r.mu.Unlock()
}

// lateKey keeps waiting (Config.KeyWait) for the room key of an event that
// got a placeholder; if it comes, the placeholder becomes the message.
func (g *Gateway) lateKey(a *account, evt *event.Event) {
	if a.helper == nil {
		return
	}
	content := evt.Content.AsEncrypted()
	ctx := context.Background()
	if !a.helper.Machine().WaitForSession(ctx, evt.RoomID, content.SenderKey, content.SessionID, g.cfg.KeyWait) {
		return
	}
	decrypted, err := a.helper.Decrypt(ctx, evt)
	if err != nil {
		g.log.Info("a late room key arrived but didn't decrypt the message", "event", evt.ID, "err", err)
		return
	}
	decrypted.Mautrix.EventSource |= event.SourceDecrypted
	a.keys.add(evt.ID, "") // keeps the position until it is relayed
	g.onDecrypted(a)(ctx, decrypted)
}
