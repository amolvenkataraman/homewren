// SPDX-License-Identifier: AGPL-3.0-or-later

package api_test

// Bots profile (spec §11): acceptance tests BOT1…BOT9 (docs/02-PROTOTYPE-TODAY.md).
// A bot is just an HTTP client holding a bot token, as a real bot program is.

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"testing"
	"time"

	"homewren/internal/store"
)

// makeBot creates a bot owned by owner and returns a client holding its token.
func (e *env) makeBot(owner *client, body map[string]any) (*client, store.Bot) {
	e.t.Helper()
	var out struct {
		Bot   store.Bot `json:"bot"`
		Token string    `json:"token"`
	}
	if st := owner.must("POST", "/v1/bots", body, &out); st != 201 {
		e.t.Fatalf("make bot: %d", st)
	}
	if !strings.HasPrefix(out.Token, "hfcp_bot_") {
		e.t.Fatalf("bot token %q", out.Token)
	}
	c := &client{e: e, token: out.Token, user: out.Bot.User}
	return c, out.Bot
}

func mention(addr string) map[string]any {
	text := "hey @" + addr
	return map[string]any{"text": text, "spans": []map[string]any{{"t": "mention", "s": 4, "e": len([]rune(text)), "addr": addr}}}
}

func (c *client) sayBody(convID string, body map[string]any, extra map[string]any) store.Message {
	c.e.t.Helper()
	in := map[string]any{"txn": fmt.Sprintf("t%d", txnN.Add(1)), "type": "msg.text", "body": body}
	for k, v := range extra {
		in[k] = v
	}
	var m store.Message
	c.must("POST", "/v1/conversations/"+convID+"/messages", in, &m)
	return m
}

func hasMsg(ms []store.Message, id string) bool {
	for _, m := range ms {
		if m.ID == id {
			return true
		}
	}
	return false
}

func evOfType(evs []store.Event, typ string) []store.Event {
	var out []store.Event
	for _, e := range evs {
		if e.Type == typ {
			out = append(out, e)
		}
	}
	return out
}

func msgEventIDs(evs []store.Event) map[string]bool {
	out := map[string]bool{}
	for _, e := range evs {
		if strings.HasPrefix(e.Type, "msg.") && e.Type != "msg.status" {
			var m store.Message
			json.Unmarshal(e.Data, &m)
			out[m.ID] = true
		}
	}
	return out
}

// BOT1: making and managing bots, discovery and who may make them.
func TestBOT1Registration(t *testing.T) {
	e := newEnv(t)
	alice, bob, charlie := e.user("alice"), e.user("bob"), e.user("charlie")
	bot, info := e.makeBot(bob, map[string]any{"username": "Groceries", "display_name": "Groceries", "about": "The shopping list"})
	if info.Addr != "groceries" || info.Kind != "bot" || info.User.Bot == nil || info.User.Bot.Owner != "bob" || info.User.Bot.Reads != "mentions" ||
		info.User.Bot.Public || len(info.User.Bot.Reaches) != 0 || info.NeedsApproval || info.Disabled {
		t.Fatalf("bot: %+v %+v", info, info.User.Bot)
	}
	var me store.Me
	bot.must("GET", "/v1/me", nil, &me)
	if me.ID != info.ID {
		t.Fatalf("bot's /me: %+v", me)
	}
	// Bots can't sign in with a password, and their names are taken like anyone's.
	if _, err := e.call("POST", "/v1/auth/login", "", map[string]string{"username": "groceries", "password": "!bot"}, nil); err == nil || err.Code != "auth.invalid" {
		t.Fatalf("bot password login: %+v", err)
	}
	if _, err := bob.call("POST", "/v1/bots", map[string]any{"username": "alice", "display_name": "X"}, nil); err == nil || err.Code != "conflict.username" {
		t.Fatalf("taken username: %+v", err)
	}
	if _, err := bob.call("POST", "/v1/bots", map[string]any{"username": "bad name", "display_name": "X"}, nil); err == nil || err.Code != "bad_request" {
		t.Fatalf("bad username: %+v", err)
	}
	if _, err := bob.call("POST", "/v1/bots", map[string]any{"username": "x", "display_name": "X", "reads": "some"}, nil); err == nil || err.Code != "bad_request" {
		t.Fatalf("bad reads: %+v", err)
	}
	e.registerBridge(alice, map[string]any{"net": "discord", "name": "Discord", "federated": false})
	for _, name := range []string{"discord/helper", "*discord/alice"} {
		if _, err := bob.call("POST", "/v1/bots", map[string]any{"username": name, "display_name": "X"}, nil); err == nil || err.Code != "bad_request" {
			t.Fatalf("bot named like a bridged address: %+v", err)
		}
	}
	var mine []store.Bot
	bob.must("GET", "/v1/bots", nil, &mine)
	if len(mine) != 1 || mine[0].Addr != "groceries" {
		t.Fatalf("bob's bots: %+v", mine)
	}
	charlie.must("GET", "/v1/bots", nil, &mine)
	if len(mine) != 0 {
		t.Fatalf("charlie's bots: %+v", mine)
	}
	// Nobody else manages it.
	if _, err := charlie.call("PATCH", "/v1/bots/groceries", map[string]any{"public": true}, nil); err == nil || err.Code != "not_found" {
		t.Fatalf("someone else's bot: %+v", err)
	}
	// A new token replaces the old one at once.
	var rot struct {
		Token string `json:"token"`
	}
	bob.must("POST", "/v1/bots/groceries/token", nil, &rot)
	if _, err := bot.call("GET", "/v1/me", nil, nil); err == nil || err.Status != 401 {
		t.Fatalf("old token: %+v", err)
	}
	bot.token = rot.Token
	bot.must("GET", "/v1/me", nil, nil)
	// GET /users lists public bots and your own, not others' private ones.
	var us []store.User
	charlie.must("GET", "/v1/users?q=gro", nil, &us)
	if len(us) != 0 {
		t.Fatalf("private bot listed for charlie: %+v", us)
	}
	bob.must("GET", "/v1/users?q=gro", nil, &us)
	if len(us) != 1 || us[0].Kind != "bot" || us[0].Bot == nil || us[0].Bot.Owner != "bob" {
		t.Fatalf("own bot for bob: %+v", us)
	}
	bob.must("PATCH", "/v1/bots/groceries", map[string]any{"public": true}, nil)
	charlie.must("GET", "/v1/users?q=gro", nil, &us)
	if len(us) != 1 || !us[0].Bot.Public {
		t.Fatalf("public bot for charlie: %+v", us)
	}
	// Discovery: the profile, the feature and who may make bots.
	var d map[string]any
	e.call("GET", "/.well-known/hfcp", "", nil, &d)
	if !strings.Contains(fmt.Sprint(d["profiles"]), "bots") || !strings.Contains(fmt.Sprint(d["features"]), "bots") ||
		d["bots"].(map[string]any)["create"] != "everyone" {
		t.Fatalf("discovery: %v %v %v", d["profiles"], d["features"], d["bots"])
	}
	// Who may make bots.
	if _, err := bob.call("PATCH", "/v1/admin/settings", map[string]any{"bots": "admins"}, nil); err == nil || err.Code != "forbidden" {
		t.Fatalf("non-admin settings: %+v", err)
	}
	alice.must("PATCH", "/v1/admin/settings", map[string]any{"bots": "admins"}, nil)
	if _, err := bob.call("POST", "/v1/bots", map[string]any{"username": "weather", "display_name": "Weather"}, nil); err == nil || err.Code != "forbidden" {
		t.Fatalf("bots: admins: %+v", err)
	}
	e.makeBot(alice, map[string]any{"username": "weather", "display_name": "Weather"})
	alice.must("PATCH", "/v1/admin/settings", map[string]any{"bots": "off"}, nil)
	if _, err := alice.call("POST", "/v1/bots", map[string]any{"username": "news", "display_name": "News"}, nil); err == nil || err.Code != "forbidden" {
		t.Fatalf("bots: off: %+v", err)
	}
	if _, err := alice.call("PATCH", "/v1/admin/settings", map[string]any{"bots": "maybe"}, nil); err == nil || err.Code != "bad_request" {
		t.Fatalf("bad bots setting: %+v", err)
	}
	e.call("GET", "/.well-known/hfcp", "", nil, &d)
	if d["bots"].(map[string]any)["create"] != "off" {
		t.Fatalf("discovery bots: %v", d["bots"])
	}
	// What a bot's token may not do (spec §11.3).
	for _, ep := range []struct{ method, path string }{{"POST", "/v1/bots"}, {"GET", "/v1/bots"}, {"GET", "/v1/admin/users"},
		{"PUT", "/v1/push/subscription"}, {"PATCH", "/v1/me"}, {"GET", "/v1/me/devices"}, {"POST", "/v1/me/password"},
		{"GET", "/v1/users"}, {"GET", "/v1/requests"}, {"POST", "/v1/auth/logout"}} {
		if _, err := bot.call(ep.method, ep.path, map[string]any{}, nil); err == nil || err.Code != "forbidden" {
			t.Fatalf("bot %s %s: %+v", ep.method, ep.path, err)
		}
	}
}

// BOT2: who adds bots where, what a bot may do in conversations, and admin
// approval for bots that reach refused hosts.
func TestBOT2Joining(t *testing.T) {
	e := newEnv(t)
	alice, bob, charlie, dave := e.user("alice"), e.user("bob"), e.user("charlie"), e.user("dave")
	bot, _ := e.makeBot(bob, map[string]any{"username": "lists", "display_name": "Lists", "reaches": []string{"lists.home.arpa"}})
	g := alice.group("Family", bob, charlie)
	// Only an owner adds a bot, and a private bot only its owner.
	if _, err := bob.call("POST", "/v1/conversations/"+g.ID+"/members", map[string]any{"addr": "lists"}, nil); err == nil || err.Code != "bot.not_allowed" {
		t.Fatalf("member adding a bot: %+v", err)
	}
	if _, err := alice.call("POST", "/v1/conversations/"+g.ID+"/members", map[string]any{"addr": "lists"}, nil); err == nil || err.Code != "bot.not_allowed" {
		t.Fatalf("owner adding someone else's private bot: %+v", err)
	}
	if _, err := charlie.call("POST", "/v1/conversations", map[string]any{"type": "direct", "members": []string{"lists"}}, nil); err == nil || err.Code != "bot.not_allowed" {
		t.Fatalf("direct with someone else's private bot: %+v", err)
	}
	bob.must("PATCH", "/v1/bots/lists", map[string]any{"public": true}, nil)
	feed := alice.poll(0, 0)
	var c store.Conversation
	alice.must("POST", "/v1/conversations/"+g.ID+"/members", map[string]any{"addr": "lists"}, &c)
	var bots []string
	for _, b := range c.Bots {
		bots = append(bots, b.Addr+"/"+b.Owner+"/"+b.Reads)
	}
	if strings.Join(bots, ",") != "lists/bob/mentions" {
		t.Fatalf("conversation bots: %+v", c.Bots)
	}
	added := evOfType(alice.poll(feed.Next, 0).Events, "member.added")
	if len(added) != 1 {
		t.Fatalf("member.added: %+v", added)
	}
	var ma struct {
		Kind string         `json:"kind"`
		Bot  *store.BotInfo `json:"bot"`
	}
	json.Unmarshal(added[0].Data, &ma)
	if ma.Kind != "bot" || ma.Bot == nil || ma.Bot.Reads != "mentions" || len(ma.Bot.Reaches) != 1 || ma.Bot.Reaches[0].Host != "lists.home.arpa" {
		t.Fatalf("member.added for a bot: %s", added[0].Data)
	}
	// What a bot can't do in a conversation.
	if _, err := bot.call("POST", "/v1/conversations/"+g.ID+"/members", map[string]any{"addr": "dave"}, nil); err == nil || err.Code != "forbidden" {
		t.Fatalf("bot adding: %+v", err)
	}
	if _, err := bot.call("PATCH", "/v1/conversations/"+g.ID, map[string]any{"title": "Mine"}, nil); err == nil || err.Code != "forbidden" {
		t.Fatalf("bot renaming: %+v", err)
	}
	if _, err := bot.call("DELETE", "/v1/conversations/"+g.ID+"/members/charlie", nil, nil); err == nil || err.Code != "forbidden" {
		t.Fatalf("bot removing someone: %+v", err)
	}
	if _, err := bot.call("POST", "/v1/conversations", map[string]any{"type": "group", "members": []string{"charlie"}}, nil); err == nil || err.Code != "forbidden" {
		t.Fatalf("bot creating a group: %+v", err)
	}
	if _, err := bot.call("POST", "/v1/conversations/"+g.ID+"/call", map[string]any{"kind": "audio"}, nil); err == nil || err.Code != "forbidden" {
		t.Fatalf("bot calling: %+v", err)
	}
	// Direct conversations: with its owner, or someone it shares one with; not strangers.
	bot.must("POST", "/v1/conversations", map[string]any{"type": "direct", "members": []string{"charlie"}}, nil)
	bot.must("POST", "/v1/conversations", map[string]any{"type": "direct", "members": []string{"bob"}}, nil)
	if _, err := bot.call("POST", "/v1/conversations", map[string]any{"type": "direct", "members": []string{"dave"}}, nil); err == nil || err.Code != "bot.not_allowed" {
		t.Fatalf("bot opening a chat with a stranger: %+v", err)
	}
	// In its direct conversation the bot is an owner, but deletes only its own messages.
	d := dave.direct(&client{user: store.User{Addr: "lists"}})
	dm := dave.say(d.ID, "hello bot")
	if _, err := bot.call("DELETE", "/v1/messages/"+dm.ID, nil, nil); err == nil || err.Code != "forbidden" {
		t.Fatalf("bot deleting a person's message: %+v", err)
	}
	// It can leave.
	if st := bot.must("DELETE", "/v1/conversations/"+g.ID+"/members/lists", nil, nil); st != 204 {
		t.Fatalf("bot leaving: %d", st)
	}
	// A bot that reaches a refused host (hosted AI) waits for an admin.
	ai, _ := e.makeBot(dave, map[string]any{"username": "helper", "display_name": "Helper", "reaches": []string{"api.openai.com"}, "public": true})
	var dbots []store.Bot
	dave.must("GET", "/v1/bots", nil, &dbots)
	if len(dbots) != 1 || !dbots[0].NeedsApproval || dbots[0].AllowRefused {
		t.Fatalf("refused bot: %+v", dbots)
	}
	g2 := dave.group("Dave's", alice)
	if _, err := dave.call("POST", "/v1/conversations/"+g2.ID+"/members", map[string]any{"addr": "helper"}, nil); err == nil || err.Code != "bot.not_allowed" ||
		!strings.Contains(err.Msg, "admin") {
		t.Fatalf("unapproved refused bot: %+v", err)
	}
	if _, err := dave.call("PATCH", "/v1/admin/bots/helper", map[string]any{"allow_refused": true}, nil); err == nil || err.Code != "forbidden" {
		t.Fatalf("non-admin approving: %+v", err)
	}
	alice.must("PATCH", "/v1/admin/bots/helper", map[string]any{"allow_refused": true}, nil)
	dave.must("POST", "/v1/conversations/"+g2.ID+"/members", map[string]any{"addr": "helper"}, &c)
	if c.Security.Level != "compromised" {
		t.Fatalf("approved refused bot's conversation: %+v", c.Security)
	}
	ai.say(g2.ID, "hi")
	// Taking the approval back makes it leave.
	var after store.Bot
	alice.must("PATCH", "/v1/admin/bots/helper", map[string]any{"allow_refused": false}, &after)
	if len(after.Left) != 1 || after.Left[0].ID != g2.ID {
		t.Fatalf("revoked approval: %+v", after)
	}
	var c2 store.Conversation
	dave.must("GET", "/v1/conversations/"+g2.ID, nil, &c2)
	if len(c2.Bots) != 0 || c2.Security.Level != "local" {
		t.Fatalf("after the bot left: %+v", c2)
	}
	// An owner adding a refused host without approval also makes the bot leave.
	alice.must("POST", "/v1/conversations/"+g.ID+"/members", map[string]any{"addr": "lists"}, nil)
	var upd store.Bot
	bob.must("PATCH", "/v1/bots/lists", map[string]any{"reaches": []string{"api.anthropic.com"}}, &upd)
	if !upd.NeedsApproval || len(upd.Left) < 2 {
		t.Fatalf("bot now reaching a refused host: %+v", upd)
	}
}

// BOT3: a bot reads only what concerns it (spec §11.2).
func TestBOT3Reads(t *testing.T) {
	e := newEnv(t)
	alice, bob := e.user("alice"), e.user("bob")
	bot, _ := e.makeBot(alice, map[string]any{"username": "lists", "display_name": "Lists"})
	g := alice.group("Family", bob)
	before := bob.say(g.ID, "said before the bot joined")
	alice.must("PATCH", "/v1/conversations/"+g.ID, map[string]any{"history": "shared"}, nil)
	alice.must("POST", "/v1/conversations/"+g.ID+"/members", map[string]any{"addr": "lists"}, nil)
	ws := bot.ws(0)
	plain := bob.say(g.ID, "nothing for the bot")
	ment := bob.sayBody(g.ID, mention("lists"), nil)
	mine := bot.say(g.ID, "I am the bot")
	reply := bob.sayBody(g.ID, map[string]any{"text": "replying"}, map[string]any{"reply_to": mine.ID})
	other := bob.sayBody(g.ID, map[string]any{"text": "replying to bob"}, map[string]any{"reply_to": plain.ID})
	// Reactions: to its own messages yes, to others' no.
	bob.must("PUT", "/v1/messages/"+mine.ID+"/reactions/%F0%9F%91%8D", nil, nil)
	bob.must("PUT", "/v1/messages/"+plain.ID+"/reactions/%F0%9F%91%8D", nil, nil)
	// Edits and deletes of what it received reach it; of others, not.
	bob.must("PATCH", "/v1/messages/"+ment.ID, map[string]any{"body": map[string]any{"text": "edited, no mention"}}, nil)
	bob.must("PATCH", "/v1/messages/"+plain.ID, map[string]any{"body": mention("lists")}, nil) // an edit adding a mention doesn't send it
	bob.must("DELETE", "/v1/messages/"+reply.ID, nil, nil)
	bob.must("POST", "/v1/conversations/"+g.ID+"/read", map[string]any{"n": 99}, nil)
	feed := bot.poll(0, 0)
	ids := msgEventIDs(feed.Events)
	if !ids[ment.ID] || !ids[mine.ID] || !ids[reply.ID] || ids[plain.ID] || ids[other.ID] || ids[before.ID] {
		t.Fatalf("bot's message events: %v (ment %s mine %s reply %s plain %s other %s)", ids, ment.ID, mine.ID, reply.ID, plain.ID, other.ID)
	}
	reacts := evOfType(feed.Events, "reaction.added")
	if len(reacts) != 1 || !strings.Contains(string(reacts[0].Data), mine.ID) {
		t.Fatalf("bot's reactions: %+v", reacts)
	}
	if len(evOfType(feed.Events, "read.updated")) != 0 || len(evOfType(feed.Events, "member.added")) != 1 {
		t.Fatalf("bot's other events: %v", types(feed.Events))
	}
	// History, search and GET /messages apply the same filter; shared history stays hidden.
	h := bot.history(g.ID)
	if len(h) != 3 || !hasMsg(h, ment.ID) || !hasMsg(h, mine.ID) || !hasMsg(h, reply.ID) {
		t.Fatalf("bot's history: %+v", h)
	}
	if _, err := bot.call("GET", "/v1/messages/"+plain.ID, nil, nil); err == nil || err.Code != "not_found" {
		t.Fatalf("bot reading an unmentioned message: %+v", err)
	}
	if _, err := bot.call("GET", "/v1/messages/"+before.ID, nil, nil); err == nil || err.Code != "not_found" {
		t.Fatalf("bot reading shared history: %+v", err)
	}
	if got := bot.search("nothing"); len(got) != 0 {
		t.Fatalf("bot's search: %+v", got)
	}
	if _, err := bot.call("PUT", "/v1/messages/"+plain.ID+"/reactions/%F0%9F%91%8D", nil, nil); err == nil || err.Code != "not_found" {
		t.Fatalf("bot reacting to an unseen message: %+v", err)
	}
	var list []store.Conversation
	bot.must("GET", "/v1/conversations", nil, &list)
	if len(list) != 1 || list[0].LastMessage == nil || (list[0].LastMessage.ID != reply.ID && list[0].LastMessage.ID != mine.ID) {
		t.Fatalf("bot's last message: %+v", list)
	}
	// People see everything.
	if h := bob.history(g.ID); len(h) != 6 {
		t.Fatalf("bob's history: %d", len(h))
	}
	// Typing never reaches a bot, over the WebSocket.
	bws := bob.ws(feed.Next)
	bws.send(map[string]any{"op": "typing", "conv": g.ID, "on": true})
	deadline := time.Now().Add(700 * time.Millisecond)
	for time.Now().Before(deadline) {
		f, ok := ws.try(time.Until(deadline))
		if !ok {
			break
		}
		if f.Op == "ephemeral" && strings.Contains(string(f.Event), "typing") {
			t.Fatalf("bot got typing: %s", f.Event)
		}
	}
	// reads can't change while the bot is in a group...
	if _, err := alice.call("PATCH", "/v1/bots/lists", map[string]any{"reads": "all"}, nil); err == nil || err.Code != "forbidden" {
		t.Fatalf("reads change in a group: %+v", err)
	}
	// ...and in a direct conversation it reads everything.
	d := alice.direct(bot)
	dm := alice.say(d.ID, "just to the bot")
	if !hasMsg(bot.history(d.ID), dm.ID) {
		t.Fatal("bot's direct conversation")
	}
	// A bot that reads everything reads every message from when it joined.
	all, _ := e.makeBot(alice, map[string]any{"username": "archive", "display_name": "Archive", "reads": "all"})
	alice.must("POST", "/v1/conversations/"+g.ID+"/members", map[string]any{"addr": "archive"}, nil)
	x := bob.say(g.ID, "everything")
	ah := all.history(g.ID)
	if len(ah) != 1 || ah[0].ID != x.ID {
		t.Fatalf("reads all bot's history (joined only): %+v", ah)
	}
	// Once out of every group, reads may change.
	alice.must("DELETE", "/v1/conversations/"+g.ID+"/members/lists", nil, nil)
	alice.must("PATCH", "/v1/bots/lists", map[string]any{"reads": "all"}, nil)
}

// BOT4: commands, interactions and answers.
func TestBOT4Commands(t *testing.T) {
	e := newEnv(t)
	alice, bob, charlie := e.user("alice"), e.user("bob"), e.user("charlie")
	bot, _ := e.makeBot(alice, map[string]any{"username": "lists", "display_name": "Lists", "public": true})
	other, _ := e.makeBot(alice, map[string]any{"username": "other", "display_name": "Other"})
	g := alice.group("Family", bob, charlie)
	alice.must("POST", "/v1/conversations/"+g.ID+"/members", map[string]any{"addr": "lists"}, nil)
	alice.must("POST", "/v1/conversations/"+g.ID+"/members", map[string]any{"addr": "other"}, nil)
	start := bob.poll(0, 0).Next
	cmds := []map[string]any{
		{"name": "add", "description": "Add to the list", "options": []map[string]any{
			{"name": "item", "description": "What", "type": "text", "required": true},
			{"name": "qty", "description": "How many", "type": "integer"},
			{"name": "shop", "description": "Where", "type": "text", "choices": []map[string]any{{"label": "Market", "value": "market"}, {"label": "Bakery", "value": "bakery"}}},
			{"name": "for", "description": "For whom", "type": "user"}}},
		{"name": "list", "description": "Show the list"},
	}
	for _, bad := range []any{
		[]map[string]any{{"name": "Bad Name", "description": "x"}},
		[]map[string]any{{"name": "x", "description": ""}},
		[]map[string]any{{"name": "x", "description": "x", "options": []map[string]any{{"name": "o", "description": "o", "type": "date"}}}},
		[]map[string]any{{"name": "x", "description": "x", "options": []map[string]any{{"name": "o", "description": "o", "type": "integer", "choices": []map[string]any{{"label": "a", "value": "a"}}}}}},
		[]map[string]any{{"name": "x", "description": "x"}, {"name": "x", "description": "y"}},
	} {
		if _, err := bot.call("PUT", "/v1/bots/lists/commands", bad, nil); err == nil || err.Code != "bad_request" {
			t.Fatalf("bad commands %v: %+v", bad, err)
		}
	}
	bot.must("PUT", "/v1/bots/lists/commands", cmds, nil)
	// Only the bot itself or its owner sets them.
	if _, err := bob.call("PUT", "/v1/bots/lists/commands", cmds, nil); err == nil || err.Code != "not_found" {
		t.Fatalf("someone else setting commands: %+v", err)
	}
	if _, err := other.call("PUT", "/v1/bots/lists/commands", cmds, nil); err == nil || err.Code != "not_found" {
		t.Fatalf("another bot setting commands: %+v", err)
	}
	ev := evOfType(bob.poll(start, 0).Events, "commands.updated")
	if len(ev) != 1 || !strings.Contains(string(ev[0].Data), `"lists"`) {
		t.Fatalf("commands.updated: %+v", ev)
	}
	var list []map[string]any
	charlie.must("GET", "/v1/conversations/"+g.ID+"/commands", nil, &list)
	if len(list) != 2 || list[0]["bot"] != "lists" || list[0]["name"] != "add" {
		t.Fatalf("conversation commands: %+v", list)
	}
	botFeed := bot.poll(0, 0).Next
	invoke := func(c *client, txn string, opts map[string]any) (string, int, *apiErr) {
		var out struct {
			Interaction string `json:"interaction"`
		}
		st, err := c.call("POST", "/v1/conversations/"+g.ID+"/commands", map[string]any{"txn": txn, "bot": "lists", "name": "add", "options": opts}, &out)
		return out.Interaction, st, err
	}
	for _, bad := range []map[string]any{
		{}, {"item": 5}, {"item": "milk", "qty": 1.5}, {"item": "milk", "shop": "mall"}, {"item": "milk", "for": "dave"}, {"item": "milk", "colour": "red"},
	} {
		if _, _, err := invoke(bob, "bad", bad); err == nil || err.Code != "bad_request" {
			t.Fatalf("bad options %v: %+v", bad, err)
		}
	}
	id, st, err := invoke(bob, "i1", map[string]any{"item": "milk", "qty": 2, "shop": "market", "for": "charlie"})
	if err != nil || st != 201 || !strings.HasPrefix(id, "i_") {
		t.Fatalf("invoke: %d %+v %s", st, err, id)
	}
	if id2, st, _ := invoke(bob, "i1", map[string]any{"item": "milk", "qty": 2, "shop": "market", "for": "charlie"}); id2 != id || st != 200 {
		t.Fatalf("retried invoke: %s %d", id2, st)
	}
	if _, _, err := invoke(bob, "i1", map[string]any{"item": "bread"}); err == nil || err.Code != "conflict.txn" {
		t.Fatalf("reused txn: %+v", err)
	}
	if _, _, err := invoke(other, "i9", map[string]any{"item": "bread"}); err == nil || err.Code != "forbidden" {
		t.Fatalf("bot invoking: %+v", err)
	}
	// interaction.new reaches the bot alone, with the options.
	ints := evOfType(bot.poll(botFeed, 0).Events, "interaction.new")
	if len(ints) != 1 {
		t.Fatalf("bot's interactions: %+v", ints)
	}
	var in store.Interaction
	json.Unmarshal(ints[0].Data, &in)
	if in.ID != id || in.Kind != "command" || in.Conv != g.ID || in.By != "bob" || in.Bot != "lists" || in.Command != "add" ||
		!strings.Contains(string(in.Options), `"for":"charlie"`) || !strings.Contains(string(in.Options), `"qty":2`) {
		t.Fatalf("interaction: %s", ints[0].Data)
	}
	for _, c := range []*client{alice, bob, charlie, other} {
		if n := len(evOfType(c.poll(0, 0).Events, "interaction.new")); n != 0 {
			t.Fatalf("%s saw an interaction", c.user.Addr)
		}
	}
	// Only its bot answers.
	if _, err := other.call("POST", "/v1/interactions/"+id+"/respond", map[string]any{"type": "ack"}, nil); err == nil || err.Code != "not_found" {
		t.Fatalf("another bot answering: %+v", err)
	}
	if _, err := bob.call("POST", "/v1/interactions/"+id+"/respond", map[string]any{"type": "ack"}, nil); err == nil || err.Code != "forbidden" {
		t.Fatalf("a person answering: %+v", err)
	}
	// ack: the invoker's devices get interaction.updated; a private answer reaches only the invoker.
	bws, cws := bob.ws(0), charlie.ws(0)
	bot.must("POST", "/v1/interactions/"+id+"/respond", map[string]any{"type": "ack"}, nil)
	f := bws.next(3 * time.Second)
	if f.Op != "ephemeral" || !strings.Contains(string(f.Event), `"interaction.updated"`) || !strings.Contains(string(f.Event), `"working"`) {
		t.Fatalf("ack frame: %+v %s", f, f.Event)
	}
	var priv store.Message
	bot.must("POST", "/v1/interactions/"+id+"/respond", map[string]any{"type": "message", "private": true,
		"message": map[string]any{"type": "msg.text", "body": map[string]string{"text": "only you"}}}, &priv)
	if !priv.Private || priv.Persist || priv.N != 0 || priv.Interaction == nil || priv.Interaction.By != "bob" {
		t.Fatalf("private answer: %+v", priv)
	}
	f = bws.next(3 * time.Second)
	if !strings.Contains(string(f.Event), "only you") || !strings.Contains(string(f.Event), `"private":true`) {
		t.Fatalf("private frame: %s", f.Event)
	}
	if f, ok := cws.try(500 * time.Millisecond); ok && strings.Contains(string(f.Event), "only you") {
		t.Fatalf("charlie got the private answer: %s", f.Event)
	}
	// A public answer carries the interaction; a retry without txn returns it.
	var ans store.Message
	if st := bot.must("POST", "/v1/interactions/"+id+"/respond", map[string]any{"type": "message",
		"message": map[string]any{"type": "msg.text", "body": map[string]string{"text": "Added milk ×2"}}}, &ans); st != 201 {
		t.Fatalf("answer: %d", st)
	}
	if ans.Interaction == nil || ans.Interaction.ID != id || ans.Interaction.By != "bob" || ans.Interaction.Command != "add" || ans.From.Addr != "lists" {
		t.Fatalf("answer: %+v", ans)
	}
	var again store.Message
	if st := bot.must("POST", "/v1/interactions/"+id+"/respond", map[string]any{"type": "message",
		"message": map[string]any{"type": "msg.text", "body": map[string]string{"text": "Added milk ×2"}}}, &again); st != 200 || again.ID != ans.ID {
		t.Fatalf("retried answer: %d %s", st, again.ID)
	}
	bot.must("POST", "/v1/interactions/"+id+"/respond", map[string]any{"type": "message", "txn": "second",
		"message": map[string]any{"type": "msg.text", "body": map[string]string{"text": "And one more thing"}}}, nil)
	var seen store.Message
	charlie.must("GET", "/v1/messages/"+ans.ID, nil, &seen)
	if seen.Interaction == nil || seen.Interaction.Command != "add" {
		t.Fatalf("answer as charlie sees it: %+v", seen)
	}
	// update answers buttons only.
	if _, err := bot.call("POST", "/v1/interactions/"+id+"/respond", map[string]any{"type": "update", "message": map[string]any{"body": map[string]string{"text": "x"}}}, nil); err == nil || err.Code != "bad_request" {
		t.Fatalf("update of a command: %+v", err)
	}
	// After 15 minutes it can't be answered.
	if _, err := e.pool.Exec(context.Background(), `UPDATE interactions SET created_at = now() - interval '16 minutes' WHERE id=$1`, id); err != nil {
		t.Fatal(err)
	}
	if _, err := bot.call("POST", "/v1/interactions/"+id+"/respond", map[string]any{"type": "ack"}, nil); err == nil || err.Code != "not_found" {
		t.Fatalf("expired interaction: %+v", err)
	}
	// After a day it is purged, and the event keeps only its id.
	if _, err := e.pool.Exec(context.Background(), `UPDATE interactions SET created_at = now() - interval '2 days' WHERE id=$1`, id); err != nil {
		t.Fatal(err)
	}
	if err := e.st.PurgeInteractions(context.Background()); err != nil { // homewren runs it hourly
		t.Fatal(err)
	}
	invoke(bob, "i2", map[string]any{"item": "bread"})
	ints = evOfType(bot.poll(botFeed, 0).Events, "interaction.new")
	if len(ints) != 2 || !strings.Contains(string(ints[0].Data), `"expired":true`) || strings.Contains(string(ints[0].Data), "milk") {
		t.Fatalf("purged interaction: %s", ints[0].Data)
	}
}

// BOT5: buttons.
func TestBOT5Buttons(t *testing.T) {
	e := newEnv(t)
	alice, bob := e.user("alice"), e.user("bob")
	bot, _ := e.makeBot(alice, map[string]any{"username": "poll", "display_name": "Poll"})
	g := alice.group("Family", bob)
	alice.must("POST", "/v1/conversations/"+g.ID+"/members", map[string]any{"addr": "poll"}, nil)
	acts := []map[string]any{{"id": "yes", "label": "Yes", "style": "primary"}, {"id": "no", "label": "No", "style": "danger"}}
	if _, err := bob.call("POST", "/v1/conversations/"+g.ID+"/messages", map[string]any{"txn": "p", "type": "msg.text",
		"body": map[string]string{"text": "Pizza?"}, "actions": acts}, nil); err == nil || err.Code != "bad_request" {
		t.Fatalf("a person sending buttons: %+v", err)
	}
	d := alice.direct(bot) // its own send budget, apart from the group's
	for _, bad := range [][]map[string]any{{{"id": "a b", "label": "x"}}, {{"id": "a", "label": ""}}, {{"id": "a", "label": "x", "style": "loud"}}} {
		if _, err := bot.call("POST", "/v1/conversations/"+d.ID+"/messages", map[string]any{"txn": "bad", "type": "msg.text",
			"body": map[string]string{"text": "x"}, "actions": bad}, nil); err == nil || err.Code != "bad_request" {
			t.Fatalf("bad buttons %v: %+v", bad, err)
		}
	}
	q := bot.sayBody(g.ID, map[string]any{"text": "Pizza tonight? (answer yes or no)"}, map[string]any{"actions": acts})
	var seen store.Message
	bob.must("GET", "/v1/messages/"+q.ID, nil, &seen)
	if len(seen.Actions) != 2 || seen.Actions[0].ID != "yes" || seen.Actions[1].Style != "danger" {
		t.Fatalf("buttons as bob sees them: %+v", seen.Actions)
	}
	feed := bot.poll(0, 0).Next
	var pr struct {
		Interaction string `json:"interaction"`
	}
	if st := bob.must("POST", "/v1/messages/"+q.ID+"/actions/yes", nil, &pr); st != 201 {
		t.Fatalf("press: %d", st)
	}
	if _, err := bob.call("POST", "/v1/messages/"+q.ID+"/actions/maybe", nil, nil); err == nil || err.Code != "not_found" {
		t.Fatalf("unknown button: %+v", err)
	}
	if _, err := bot.call("POST", "/v1/messages/"+q.ID+"/actions/yes", nil, nil); err == nil || err.Code != "forbidden" {
		t.Fatalf("bot pressing: %+v", err)
	}
	ints := evOfType(bot.poll(feed, 0).Events, "interaction.new")
	var in store.Interaction
	if len(ints) != 1 || json.Unmarshal(ints[0].Data, &in) != nil || in.Kind != "action" || in.Message != q.ID || in.Action != "yes" || in.By != "bob" {
		t.Fatalf("button interaction: %+v", ints)
	}
	// update edits the message: new text, buttons removed.
	var up store.Message
	bot.must("POST", "/v1/interactions/"+pr.Interaction+"/respond", map[string]any{"type": "update",
		"message": map[string]any{"body": map[string]string{"text": "Pizza tonight: 1 yes"}, "actions": []any{}}}, &up)
	if up.ID != q.ID || !up.Edited || up.Body.Text != "Pizza tonight: 1 yes" || len(up.Actions) != 0 {
		t.Fatalf("updated: %+v", up)
	}
	if _, err := bob.call("POST", "/v1/messages/"+q.ID+"/actions/yes", nil, nil); err == nil || err.Code != "not_found" {
		t.Fatalf("pressing a removed button: %+v", err)
	}
	// Deleting purges buttons too.
	q2 := bot.sayBody(g.ID, map[string]any{"text": "Again?"}, map[string]any{"actions": acts})
	alice.must("DELETE", "/v1/messages/"+q2.ID, nil, nil)
	var gone store.Message
	bob.must("GET", "/v1/messages/"+q2.ID, nil, &gone)
	if !gone.Deleted || len(gone.Actions) != 0 || gone.Body != nil {
		t.Fatalf("deleted bot message: %+v", gone)
	}
	var n int
	e.pool.QueryRow(context.Background(), `SELECT count(*) FROM messages WHERE id=$1 AND actions IS NOT NULL`, q2.ID).Scan(&n)
	if n != 0 {
		t.Fatal("buttons kept after delete")
	}
}

// BOT6: the lock (spec §11.8).
func TestBOT6Lock(t *testing.T) {
	e := newEnv(t)
	alice, bob := e.user("alice"), e.user("bob")
	g := alice.group("Family", bob)
	add := func(name string, reaches []string) store.Conversation {
		t.Helper()
		e.makeBot(alice, map[string]any{"username": name, "display_name": strings.ToUpper(name[:1]) + name[1:], "reaches": reaches})
		var c store.Conversation
		alice.must("POST", "/v1/conversations/"+g.ID+"/members", map[string]any{"addr": name}, &c)
		alice.must("DELETE", "/v1/conversations/"+g.ID+"/members/"+name, nil, nil)
		return c
	}
	partyOf := func(c store.Conversation) store.Party {
		for _, p := range c.Security.Parties {
			if p.Kind == "bot" {
				return p
			}
		}
		t.Fatalf("no bot party: %+v", c.Security)
		return store.Party{}
	}
	home := add("home", nil)
	if home.Security.Level != "local" || partyOf(home).Level != "local" || home.Tier != "hfcp" || !strings.Contains(strings.Join(home.Features, ","), "bots") {
		t.Fatalf("bot that reaches nothing: %+v %v %s", home.Security, home.Features, home.Tier)
	}
	if c := add("weather", []string{"weather.example.org"}); c.Security.Level != "platform" || partyOf(c).Host != "weather.example.org" {
		t.Fatalf("bot reaching a host: %+v", c.Security)
	}
	if c := add("relay", []string{"bot.tail1234.ts.net"}); c.Security.Level != "middleman" {
		t.Fatalf("bot through a passthrough relay: %+v", c.Security)
	}
	if c := add("tunnel", []string{"x.ngrok-free.app"}); c.Security.Level != "compromised" {
		t.Fatalf("bot through a decrypting tunnel: %+v", c.Security)
	}
	// Changing reaches recomputes the lock, with conv.updated.
	alice.must("POST", "/v1/conversations/"+g.ID+"/members", map[string]any{"addr": "home"}, nil)
	feed := bob.poll(0, 0).Next
	alice.must("PATCH", "/v1/bots/home", map[string]any{"reaches": []string{"bot.tail1234.ts.net"}}, nil)
	upd := evOfType(bob.poll(feed, 0).Events, "conv.updated")
	if len(upd) != 1 {
		t.Fatalf("conv.updated after reaches changed: %d", len(upd))
	}
	var c store.Conversation
	json.Unmarshal(upd[0].Data, &c)
	if c.Security.Level != "middleman" || len(c.Bots) != 1 || c.Bots[0].Reaches[0].Host != "bot.tail1234.ts.net" {
		t.Fatalf("updated lock: %+v %+v", c.Security, c.Bots)
	}
}

// BOT7: rate limits per conversation.
func TestBOT7RateLimit(t *testing.T) {
	e := newEnv(t)
	alice := e.user("alice")
	bot, _ := e.makeBot(alice, map[string]any{"username": "chatty", "display_name": "Chatty"})
	g1, g2 := alice.group("One"), alice.group("Two")
	for _, g := range []store.Conversation{g1, g2} {
		alice.must("POST", "/v1/conversations/"+g.ID+"/members", map[string]any{"addr": "chatty"}, nil)
	}
	for i := 0; i < 5; i++ {
		bot.say(g1.ID, fmt.Sprintf("message %d", i))
	}
	st, hdr, err := e.callH("POST", "/v1/conversations/"+g1.ID+"/messages", bot.token, nil,
		map[string]any{"txn": "six", "type": "msg.text", "body": map[string]string{"text": "six"}}, nil)
	if err == nil || st != http.StatusTooManyRequests || err.Code != "rate_limited" || hdr.Get("Retry-After") == "" || !strings.Contains(err.Msg, "retry_after 1") {
		t.Fatalf("sixth message: %d %+v %v", st, err, hdr)
	}
	bot.say(g2.ID, "another conversation has its own budget")
	time.Sleep(1100 * time.Millisecond)
	bot.say(g1.ID, "after a second")
	// People aren't limited this way.
	for i := 0; i < 8; i++ {
		alice.say(g1.ID, "person")
	}
}

// BOT8: incoming webhooks.
func TestBOT8Webhooks(t *testing.T) {
	e := newEnv(t)
	alice, bob := e.user("alice"), e.user("bob")
	bot, _ := e.makeBot(alice, map[string]any{"username": "doorbell", "display_name": "Doorbell"})
	g := alice.group("House", bob)
	if _, err := alice.call("POST", "/v1/bots/doorbell/webhooks", map[string]any{"conv": g.ID}, nil); err == nil || err.Code != "bad_request" {
		t.Fatalf("webhook before joining: %+v", err)
	}
	alice.must("POST", "/v1/conversations/"+g.ID+"/members", map[string]any{"addr": "doorbell"}, nil)
	var hook store.Webhook
	if st := alice.must("POST", "/v1/bots/doorbell/webhooks", map[string]any{"conv": g.ID}, &hook); st != 201 || !strings.HasPrefix(hook.ID, "w_") ||
		!strings.HasPrefix(hook.URL, e.srv.URL+"/v1/hooks/"+hook.ID+"/") {
		t.Fatalf("webhook: %d %+v", st, hook)
	}
	if _, err := bob.call("POST", "/v1/bots/doorbell/webhooks", map[string]any{"conv": g.ID}, nil); err == nil || err.Code != "not_found" {
		t.Fatalf("someone else making a webhook: %+v", err)
	}
	path := strings.TrimPrefix(hook.URL, e.srv.URL)
	if st, err := e.call("POST", path, "", map[string]any{"text": "Someone is at the door"}, nil); err != nil || st != 204 {
		t.Fatalf("post JSON: %d %+v", st, err)
	}
	res, _ := e.raw("POST", path, "", strings.NewReader("Parcel delivered"), "text/plain; charset=utf-8")
	if res.StatusCode != 204 {
		t.Fatalf("post text: %d", res.StatusCode)
	}
	if _, err := e.call("POST", path+"x", "", map[string]any{"text": "forged"}, nil); err == nil || err.Code != "not_found" {
		t.Fatalf("wrong secret: %+v", err)
	}
	h := bob.history(g.ID)
	if len(h) != 2 || h[0].Body.Text != "Someone is at the door" || h[1].Body.Text != "Parcel delivered" || h[0].From.Addr != "doorbell" {
		t.Fatalf("webhook messages: %+v", h)
	}
	var hooks []store.Webhook
	bot.must("GET", "/v1/bots/doorbell/webhooks", nil, &hooks)
	if len(hooks) != 1 || hooks[0].URL != "" || hooks[0].Conv != g.ID {
		t.Fatalf("listed webhooks: %+v", hooks)
	}
	// Removing the bot from the conversation deletes its webhooks there.
	alice.must("DELETE", "/v1/conversations/"+g.ID+"/members/doorbell", nil, nil)
	if _, err := e.call("POST", path, "", map[string]any{"text": "after"}, nil); err == nil || err.Code != "not_found" {
		t.Fatalf("webhook after the bot left: %+v", err)
	}
	alice.must("GET", "/v1/bots/doorbell/webhooks", nil, &hooks)
	if len(hooks) != 0 {
		t.Fatalf("webhooks after leaving: %+v", hooks)
	}
	alice.must("POST", "/v1/conversations/"+g.ID+"/members", map[string]any{"addr": "doorbell"}, nil)
	alice.must("POST", "/v1/bots/doorbell/webhooks", map[string]any{"conv": g.ID}, &hook)
	if st := alice.must("DELETE", "/v1/bots/doorbell/webhooks/"+hook.ID, nil, nil); st != 204 {
		t.Fatalf("delete webhook: %d", st)
	}
}

// BOT9: admin oversight, disabling and deleting.
func TestBOT9AdminAndDelete(t *testing.T) {
	e := newEnv(t)
	alice, bob := e.user("alice"), e.user("bob")
	bot, _ := e.makeBot(bob, map[string]any{"username": "lists", "display_name": "Lists", "reaches": []string{"lists.example.org"}})
	g := bob.group("Family", alice)
	bob.must("POST", "/v1/conversations/"+g.ID+"/members", map[string]any{"addr": "lists"}, nil)
	sent := bot.say(g.ID, "I keep lists")
	var all []store.Bot
	if _, err := bob.call("GET", "/v1/admin/bots", nil, nil); err == nil || err.Code != "forbidden" {
		t.Fatalf("non-admin listing bots: %+v", err)
	}
	alice.must("GET", "/v1/admin/bots", nil, &all)
	if len(all) != 1 || all[0].Addr != "lists" || all[0].User.Bot.Owner != "bob" {
		t.Fatalf("admin bots: %+v", all)
	}
	// Disabled: its token stops working; it stays a member, silent.
	alice.must("PATCH", "/v1/admin/bots/lists", map[string]any{"disabled": true}, nil)
	if _, err := bot.call("GET", "/v1/me", nil, nil); err == nil || err.Status != 401 {
		t.Fatalf("disabled bot's token: %+v", err)
	}
	var c store.Conversation
	bob.must("GET", "/v1/conversations/"+g.ID, nil, &c)
	if len(c.Bots) != 1 {
		t.Fatalf("disabled bot left: %+v", c.Bots)
	}
	g2 := bob.group("Other")
	if _, err := bob.call("POST", "/v1/conversations/"+g2.ID+"/members", map[string]any{"addr": "lists"}, nil); err == nil || err.Code != "bot.not_allowed" {
		t.Fatalf("adding a disabled bot: %+v", err)
	}
	alice.must("PATCH", "/v1/admin/bots/lists", map[string]any{"disabled": false}, nil)
	bot.must("GET", "/v1/me", nil, nil)
	// Deleting: it leaves every conversation, the lock goes back, its token
	// stops, its messages stay and its username stays taken.
	feed := alice.poll(0, 0).Next
	if st := bob.must("DELETE", "/v1/bots/lists", nil, nil); st != 204 {
		t.Fatalf("delete: %d", st)
	}
	evs := alice.poll(feed, 0).Events
	if len(evOfType(evs, "member.removed")) != 1 || len(evOfType(evs, "conv.updated")) != 1 {
		t.Fatalf("events after delete: %v", types(evs))
	}
	var c2 store.Conversation
	bob.must("GET", "/v1/conversations/"+g.ID, nil, &c2)
	if len(c2.Bots) != 0 || c2.Security.Level != "local" {
		t.Fatalf("after delete: %+v", c2)
	}
	if _, err := bot.call("GET", "/v1/me", nil, nil); err == nil || err.Status != 401 {
		t.Fatalf("deleted bot's token: %+v", err)
	}
	if h := alice.history(g.ID); !hasMsg(h, sent.ID) {
		t.Fatal("bot's messages went with it")
	}
	if _, err := bob.call("POST", "/v1/bots", map[string]any{"username": "lists", "display_name": "Lists"}, nil); err == nil || err.Code != "conflict.username" {
		t.Fatalf("reusing a deleted bot's name: %+v", err)
	}
	if _, err := bob.call("POST", "/v1/conversations/"+g.ID+"/members", map[string]any{"addr": "lists"}, nil); err == nil || err.Code != "bot.not_allowed" {
		t.Fatalf("adding a deleted bot: %+v", err)
	}
	alice.must("GET", "/v1/admin/bots", nil, &all)
	if len(all) != 1 || !all[0].Deleted {
		t.Fatalf("admin list after delete: %+v", all)
	}
}
