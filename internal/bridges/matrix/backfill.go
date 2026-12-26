// SPDX-License-Identifier: AGPL-3.0-or-later

package matrix

// Catching up after an outage (spec §10.8; review finding 1). While the
// worker or homewren is down, Matrix keeps the account's /sync position, so on
// return /sync brings everything since. After a long absence it returns a
// limited timeline per room (about ten events) with a prev_batch token, and
// the events before them would be lost. For each portal whose timeline came
// back limited, the bridge pages back through /messages from prev_batch to
// the last event it handled, but no further back than the admin's window
// (Config.CatchupMaxAge, default 72 hours) and no more than Config.Backfill
// events a room (default 1000). What it finds goes in front of the
// timeline, in order, through the same handlers as live events (encrypted
// ones through the same decryption, late keys included). If it stopped
// early, it says so once in the portal: "Some Matrix messages from … to …
// weren't brought over (catch-up limit)".

import (
	"context"
	"fmt"
	"time"

	"maunium.net/go/mautrix"
	"maunium.net/go/mautrix/event"
	"maunium.net/go/mautrix/id"

	"homewren/internal/bridges/hfcp"
)

const markNote = "note" // a catch-up notice posted (marks)

// gap is what a catch-up left out.
type gap struct {
	from int64 // Unix ms: when the bridge last synced (0: unknown)
	to   int64 // Unix ms: the newest event left out
}

// fillGaps fills limited timelines in resp from /messages.
func (g *Gateway) fillGaps(ctx context.Context, a *account, resp *mautrix.RespSync) error {
	if a.since == "" {
		return nil // a first sync: history before the bridge isn't copied (§10.6)
	}
	var since int64
	if sa := g.st.Account(); sa != nil {
		since = sa.SyncedAt
	}
	for roomID, rd := range resp.Rooms.Join {
		if !rd.Timeline.Limited {
			continue
		}
		p := g.st.Portal(roomID.String())
		if p == nil || p.Request != "" {
			continue
		}
		var older []*event.Event
		var missed *gap
		if g.cfg.NoCatchup || rd.Timeline.PrevBatch == "" {
			to := time.Now().UnixMilli()
			if len(rd.Timeline.Events) > 0 {
				to = rd.Timeline.Events[0].Timestamp
			}
			missed = &gap{from: since, to: to}
		} else {
			var err error
			older, missed, err = g.pageBack(ctx, a, p, roomID, rd.Timeline.PrevBatch)
			if err != nil {
				if transient(err) {
					return err
				}
				g.log.Warn("catching up a Matrix room failed", "room", roomID, "err", err)
				missed = &gap{from: since, to: time.Now().UnixMilli()}
			} else if missed != nil {
				missed.from = since
			}
		}
		if len(older) > 0 {
			rd.Timeline.Events = append(older, rd.Timeline.Events...)
		}
		rd.Timeline.Limited = false
		if missed != nil {
			if err := g.noteGap(ctx, p, *missed); err != nil {
				if transient(err) {
					return err
				}
				g.log.Warn("posting a catch-up notice failed", "room", roomID, "err", err)
			}
		}
	}
	return nil
}

// pageBack collects the events before from, newest page first, until one
// already handled (or older than the portal). It stops at the window or the
// cap and then reports what it left out.
func (g *Gateway) pageBack(ctx context.Context, a *account, p *Portal, room id.RoomID, from string) ([]*event.Event, *gap, error) {
	var pages [][]*event.Event
	total := 0
	oldest := time.Now().Add(-g.cfg.CatchupMaxAge).UnixMilli()
	for {
		limit := min(100, g.cfg.Backfill-total+1) // one more than the cap: to know if the cap cut anything
		resp, err := a.cli.Messages(ctx, room, from, "", mautrix.DirectionBackward, nil, limit)
		if err != nil {
			return nil, nil, err
		}
		var page []*event.Event
		more := len(resp.Chunk) > 0
		for _, evt := range cleanEvents(resp.Chunk) { // newest first
			if evt.Timestamp < p.Created {
				return flatten(append(pages, page)), nil, nil
			}
			seen, err := g.st.Seen(ctx, evt.ID.String())
			if err != nil {
				return nil, nil, err
			}
			if seen || (evt.Sender == a.cli.UserID && evt.Unsigned.TransactionID != "") {
				return flatten(append(pages, page)), nil, nil
			}
			if evt.Timestamp < oldest || total == g.cfg.Backfill {
				// The window or the cap: this event and older ones stay out.
				return flatten(append(pages, page)), &gap{to: evt.Timestamp}, nil
			}
			page = append(page, evt)
			total++
		}
		pages = append(pages, page)
		if resp.End == "" || resp.End == from || !more {
			return flatten(pages), nil, nil
		}
		from = resp.End
	}
}

// flatten turns newest-first pages into one oldest-first list.
func flatten(pages [][]*event.Event) []*event.Event {
	var out []*event.Event
	for i := len(pages) - 1; i >= 0; i-- {
		pg := pages[i]
		for j := len(pg) - 1; j >= 0; j-- {
			out = append(out, pg[j])
		}
	}
	return out
}

func fmtTime(ms int64) string {
	return time.UnixMilli(ms).UTC().Format("2 Jan 2006 15:04 UTC")
}

// noteGap posts the catch-up notice into the portal, once, as the bridge's
// own user (which joins the portal for it, §10.2). If that fails it goes
// to the owner's chat with the bridge.
func (g *Gateway) noteGap(ctx context.Context, p *Portal, gp gap) error {
	key := p.RoomID + "|" + fmt.Sprint(gp.from) + "|" + fmt.Sprint(gp.to)
	if done, err := g.st.Marked(ctx, markNote, key); err != nil || done {
		return err
	}
	text := "Some Matrix messages from before " + fmtTime(gp.to) + " weren't brought over (catch-up limit)."
	if gp.from > 0 && gp.from < gp.to {
		text = "Some Matrix messages from " + fmtTime(gp.from) + " to " + fmtTime(gp.to) + " weren't brought over (catch-up limit)."
	}
	mu := g.roomLock(p.RoomID)
	err := func() error {
		mu.Lock()
		defer mu.Unlock()
		return g.postNotice(ctx, p, text, key)
	}()
	if err != nil && !transient(err) {
		title := p.Title
		if title == "" {
			title = "a direct chat"
		}
		err = g.tellOwner(ctx, text+" (in "+quoteTitle(title)+")")
	}
	if err != nil {
		return err
	}
	return g.st.MarkNow(ctx, markNote, key)
}

func quoteTitle(t string) string { return "“" + t + "”" }

// postNotice posts text in a portal as the bridge's own user. Callers hold
// the portal's lock.
func (g *Gateway) postNotice(ctx context.Context, p *Portal, text, key string) error {
	bot := g.bot()
	if !p.Members[bot] {
		if err := g.hfcp.AddMember(ctx, p.ConvID, p.Owner, bot); err != nil {
			return err
		}
		p.Members[bot] = true
		if err := g.st.SavePortal(ctx, p); err != nil {
			return err
		}
	}
	_, err := g.hfcp.Send(ctx, p.ConvID, "", hfcp.SendRequest{Txn: "note." + shortHash(key), Type: "msg.text", Body: &hfcp.Body{Text: text}})
	return err
}
