// SPDX-License-Identifier: AGPL-3.0-or-later

package api_test

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/coder/websocket"

	"homewren/internal/store"
)

// wsCallJoin opens a WebSocket with token, sends call.join and returns the
// error code of the answer ("" if none came).
func wsCallJoin(t *testing.T, c *client, call string) string {
	t.Helper()
	w := c.ws(0)
	w.send(map[string]any{"op": "call.join", "call": call, "sid": "sid-guard-1"})
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		f, ok := w.try(time.Until(deadline))
		if !ok {
			break
		}
		if f.Op == "error" && f.Error != nil {
			return f.Error.Code
		}
	}
	return ""
}

// Finding 1: the WebSocket skipped the bridge and bot middleware, so a bot's
// or a bridge's token could get a media session. Both are refused, at the
// socket and again by the store's membership check.
func TestCallJoinRefusesBotsAndBridges(t *testing.T) {
	e, _ := mediaEnv(t)
	ctx := context.Background()
	alice, bob := e.user("alice"), e.user("bob")
	bot, _ := e.makeBot(bob, map[string]any{"username": "lists", "display_name": "Lists"})
	g := bob.group("Family", alice)
	bob.must("POST", "/v1/conversations/"+g.ID+"/members", map[string]any{"addr": "lists"}, nil)
	k := bob.startCall(g.ID, "audio").Call

	if code := wsCallJoin(t, bot, k.ID); code != "forbidden" {
		t.Fatalf("bot call.join: error %q, want forbidden", code)
	}
	// The store refuses it too, whatever door the request comes through.
	var botID, botDev string
	if err := e.pool.QueryRow(ctx, `SELECT u.id, d.id FROM users u JOIN devices d ON d.user_id = u.id AND d.revoked_at IS NULL
		WHERE u.localpart = 'lists'`).Scan(&botID, &botDev); err != nil {
		t.Fatal(err)
	}
	if _, err := e.st.CallMediaCheck(ctx, store.User{ID: botID, Addr: "lists"}, botDev, k.ID); err == nil {
		t.Fatal("CallMediaCheck let a bot into a call")
	}
	// A person still gets in.
	if _, err := e.st.CallMediaCheck(ctx, alice.user, alice.device, k.ID); err != nil {
		t.Fatalf("alice: %v", err)
	}

	br := discordBridge(e, alice)
	bc := &client{e: e, token: br.token, user: store.User{Addr: "bridge"}}
	if code := wsCallJoin(t, bc, k.ID); code != "forbidden" {
		t.Fatalf("bridge call.join: error %q, want forbidden", code)
	}
}

// rawWS opens a WebSocket and sends only the auth frame.
func rawWS(t *testing.T, e *env, token string) *wsClient {
	t.Helper()
	ctx, stop := context.WithCancel(context.Background())
	conn, _, err := websocket.Dial(ctx, "ws"+strings.TrimPrefix(e.srv.URL, "http")+"/v1/ws", nil)
	if err != nil {
		t.Fatal(err)
	}
	w := &wsClient{t: t, c: conn, ctx: ctx, stop: stop}
	t.Cleanup(w.close)
	w.send(map[string]any{"op": "auth", "token": token})
	return w
}

// A deleted bot's token, and a bridge that may not run, can't open a
// WebSocket, as over HTTP.
func TestWSRefusesDeletedBotAndUnapprovedBridge(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	alice := e.user("alice")
	bot, _ := e.makeBot(alice, map[string]any{"username": "news", "display_name": "News"})
	// The window where the bot is gone from the registry but its devices
	// are not yet revoked.
	if _, err := e.pool.Exec(ctx, `UPDATE bots SET deleted_at = now() WHERE user_id = (SELECT id FROM users WHERE localpart='news')`); err != nil {
		t.Fatal(err)
	}
	if err := e.st.ReloadBots(ctx); err != nil {
		t.Fatal(err)
	}
	f := rawWS(t, e, bot.token).next(5 * time.Second)
	if f.Op != "error" || f.Error == nil || f.Error.Code != "auth.required" {
		t.Fatalf("deleted bot's socket: %+v", f)
	}
	// Discord is refused: alice's own bridge waits for an admin's approval.
	br := e.myBridge(alice, map[string]any{"net": "discord", "name": "Discord", "federated": false, "reaches": []string{"discord.com"}})
	f = rawWS(t, e, br.token).next(5 * time.Second)
	if f.Op != "error" || f.Error == nil {
		t.Fatalf("unapproved bridge's socket: %+v", f)
	}
}
