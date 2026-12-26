// SPDX-License-Identifier: AGPL-3.0-or-later

package api_test

import (
	"context"
	"fmt"
	"net/url"
	"strings"
	"testing"
	"time"

	"homewren/internal/store"
	"homewren/internal/textfold"
)

// find is GET /search with other spellings, and its result as texts: a
// leading ~ marks a message written another way, [ ] what matched.
func (c *client) find(query string) (store.SearchResult, string) {
	c.e.t.Helper()
	var r store.SearchResult
	c.must("GET", "/v1/search?similar=true&"+query, nil, &r)
	if len(r.Matches) != len(r.Messages) {
		c.e.t.Fatalf("%d messages, %d matches", len(r.Messages), len(r.Matches))
	}
	var out []string
	for i, m := range r.Messages {
		text := []rune("(" + m.Type + ")")
		if m.Body != nil && m.Body.Text != "" {
			text = []rune(m.Body.Text)
		} else if m.Transcript != nil {
			text = []rune(m.Transcript.Text)
		} else if m.Fallback != nil {
			text = []rune(*m.Fallback)
		}
		s, at := "", 0
		if r.Matches[i].Similar {
			s = "~"
		}
		for _, k := range r.Matches[i].Marks {
			s += string(text[at:k[0]]) + "[" + string(text[k[0]:k[1]]) + "]"
			at = k[1]
		}
		out = append(out, s+string(text[at:]))
	}
	return r, strings.Join(out, " / ")
}

func (c *client) wantFind(query, want string) {
	c.e.t.Helper()
	if _, got := c.find(query); got != want {
		c.e.t.Errorf("%s searching %s:\n got %s\nwant %s", c.user.Addr, query, got, want)
	}
}

// indexed runs the index of spellings, as homewren does, and waits until the
// messages so far are in it.
func (e *env) indexed() {
	e.t.Helper()
	ctx, stop := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { e.st.RunSearchIndex(ctx); close(done) }()
	defer func() { stop(); <-done }()
	for range 400 {
		var v int
		var back *string
		if err := e.pool.QueryRow(ctx, `SELECT version, back FROM search_state`).Scan(&v, &back); err != nil {
			e.t.Fatal(err)
		}
		if v == textfold.Version && back == nil {
			return
		}
		time.Sleep(25 * time.Millisecond)
	}
	e.t.Fatal("the index was never finished")
}

func (e *env) count(sql string, args ...any) (n int) {
	e.t.Helper()
	if err := e.pool.QueryRow(context.Background(), sql, args...).Scan(&n); err != nil {
		e.t.Fatal(err)
	}
	return
}

// Other spellings, misspellings and scripts are found, after the exact ones.
func TestSearchOtherSpellings(t *testing.T) {
	e := newEnv(t)
	alice, bob := e.user("alice"), e.user("bob")
	c := alice.direct(bob)
	alice.say(c.ID, "Grandpa said the house in Mysore should never be sold")
	alice.say(c.ID, "दादाजी ने कहा घर मत बेचना")
	e.indexed() // these two were there before the index
	alice.say(c.ID, "Die Schlüssel liegen bei Müller")
	alice.say(c.ID, "明天我们去外婆家吃饭吧")
	alice.say(c.ID, "off to mysoer")
	alice.say(c.ID, "can we go")

	bob.wantFind("q=mysoer", "off to [mysoer] / ~Grandpa said the house in [Mysore] should never be sold")
	bob.wantFind("q=mysore", "Grandpa said the house in [Mysore] should never be sold / ~off to [mysoer]")
	bob.wantFind("q=dadaji", "~[दादाजी] ने कहा घर मत बेचना")
	bob.wantFind("q=schluessel", "~Die [Schlüssel] liegen bei Müller")
	bob.wantFind("q=waipo", "~明天我们去[外婆]家吃饭吧")
	bob.wantFind("q="+url.QueryEscape("外婆"), "明天我们去[外婆]家吃饭吧")
	bob.wantFind("q="+url.QueryEscape("what did grandpa say about the house"), "~[Grandpa] said the [house] in Mysore should never be sold")
	bob.wantFind("q=khan", "")
	bob.wantFind("q="+url.QueryEscape(`"mysoer"`), "off to [mysoer]")
	// Up to two letters: the beginning of a word.
	bob.wantFind("q=go", "can we [go]")
	bob.wantFind("q=of", "[of]f to mysoer")
	bob.wantFind("q=ff", "")
	// Without similar=true, as before.
	if r := bob.search("dadaji"); len(r) != 0 {
		t.Errorf("similar results nobody asked for: %+v", r)
	}
	// A new kind of index starts over by itself.
	if _, err := e.pool.Exec(context.Background(), `UPDATE search_state SET version = -1`); err != nil {
		t.Fatal(err)
	}
	bob.wantFind("q=dadaji", "")
	e.indexed()
	bob.wantFind("q=dadaji", "~[दादाजी] ने कहा घर मत बेचना")
}

// Who may see what is one rule for exact matches, other spellings, filters
// and pages (spec §6.4, §6.10, §11.2).
func TestSearchKeepsToWhatOneMaySee(t *testing.T) {
	e := newEnv(t)
	alice, bob, carol, dave, eve := e.user("alice"), e.user("bob"), e.user("carol"), e.user("dave"), e.user("eve")
	bot, _ := e.makeBot(alice, map[string]any{"username": "lists", "display_name": "Lists"})
	g := alice.group("Family", bob, carol)
	e.indexed()
	ctx := context.Background()

	secrets := func(when string) {
		alice.say(g.ID, "Mysore "+when+" https://example.org/x")
		alice.say(g.ID, "दादाजी "+when)
	}
	secrets("before")
	for _, addr := range []string{"dave", "lists"} {
		alice.must("POST", "/v1/conversations/"+g.ID+"/members", map[string]string{"addr": addr}, nil)
	}
	secrets("during")
	alice.sayBody(g.ID, mention("lists"), nil)
	alice.must("DELETE", "/v1/conversations/"+g.ID+"/members/carol", nil, nil)
	secrets("after")

	// Every way to ask, and which of the three times each person gets.
	ways := []string{"q=Mysore", "q=mysoer", "q=My", "q=dadaji", "q=" + url.QueryEscape("दादाजी"), "has=link", "from=alice", "from=alice&q=mysoer", "conv=" + g.ID + "&q=mysoer",
		"after=2020-01-01T00:00:00Z", "conv=" + g.ID, "conv=" + g.ID + "&from=alice"}
	check := func(who *client, want string) {
		t.Helper()
		for _, w := range ways {
			if strings.HasPrefix(w, "conv="+g.ID) && !strings.Contains(w, "from") && !strings.Contains(w, "q=") {
				continue // no search on its own
			}
			// In one page, and in pages of one.
			for _, limit := range []int{50, 1} {
				got, cur := map[string]bool{}, ""
				for range 60 {
					r, _ := who.find(w + fmt.Sprintf("&limit=%d&cursor=%s", limit, url.QueryEscape(cur)))
					for _, m := range r.Messages {
						if m.Body == nil {
							continue
						}
						for _, x := range []string{"before", "during", "after"} {
							if strings.Contains(m.Body.Text, x) {
								got[x] = true
							}
						}
					}
					if cur = r.Next; cur == "" {
						break
					}
				}
				out := ""
				for _, x := range []string{"before", "during", "after"} {
					if got[x] {
						out += x + " "
					}
				}
				if strings.TrimSpace(out) != want {
					t.Errorf("%s, %s, %d a page: sees %q, want %q", who.user.Addr, w, limit, out, want)
				}
			}
		}
	}
	check(alice, "before during after")
	check(bob, "before during after")
	check(carol, "before during") // left
	check(dave, "during after")   // joined later
	check(eve, "")                // was never in it
	check(bot, "")                // reads only mentions
	bot.wantFind("q=lists", "hey @[lists]")
	eve.wantFind("from=nobody", "")
	eve.wantFind("from=alice&conv=c_nothing", "")

	alice.must("PATCH", "/v1/conversations/"+g.ID, map[string]any{"history": "shared"}, nil)
	check(dave, "before during after")
	check(carol, "before during")
	check(bot, "") // shared history isn't for bots

	// A chat waiting for an answer (held) shows nothing.
	if _, err := e.pool.Exec(ctx, `UPDATE members SET hold='request' WHERE conv_id=$1 AND user_id=$2`, g.ID, dave.user.ID); err != nil {
		t.Fatal(err)
	}
	check(dave, "")
}

// Deleted and edited words are gone at once, from the index too.
func TestSearchForgets(t *testing.T) {
	e := newEnv(t)
	alice, bob := e.user("alice"), e.user("bob")
	c := alice.direct(bob)
	e.indexed()
	m, d := alice.say(c.ID, "the Mysore plan"), alice.say(c.ID, "the Hyderabad plan 外婆")
	bob.wantFind("q=mysoer", "~the [Mysore] plan")
	bob.wantFind("q=hyderabaad", "~the [Hyderabad] plan 外婆")
	words := func(id string) int { return e.count(`SELECT count(*) FROM message_words WHERE message_id=$1`, id) }
	if words(m.ID) != 1 || words(d.ID) != 1 {
		t.Fatal("not indexed")
	}
	alice.must("PATCH", "/v1/messages/"+m.ID, map[string]any{"body": map[string]any{"text": "the Chennai plan"}}, nil)
	alice.must("DELETE", "/v1/messages/"+d.ID, nil, nil)
	if n := words(m.ID) + words(d.ID); n != 0 {
		t.Errorf("%d entries of old words are left", n)
	}
	for _, q := range []string{"mysoer", "Mysore", "hyderabaad", "Hyderabad", "外婆"} {
		bob.wantFind("q="+url.QueryEscape(q), "")
	}
	bob.wantFind("q=chenai", "~the [Chennai] plan")
	if words(d.ID) != 0 {
		t.Error("the deleted message is in the index again")
	}
	// Never stored, never found.
	alice.must("POST", "/v1/conversations/"+c.ID+"/messages", map[string]any{"txn": "e", "type": "msg.text", "persist": false, "body": map[string]string{"text": "Bangalore"}}, nil)
	bob.wantFind("q=banglore", "")
	// A whole conversation removed takes its entries with it.
	if _, err := e.pool.Exec(context.Background(), `DELETE FROM events; DELETE FROM conversations`); err != nil {
		t.Fatal(err)
	}
	if n := e.count(`SELECT count(*) FROM message_words`); n != 0 {
		t.Errorf("%d entries without a message", n)
	}
}

func TestSearchFilters(t *testing.T) {
	e, _, _ := callEnv(t)
	alice, bob, carol := e.user("alice"), e.user("bob"), e.user("carol")
	d, g := alice.direct(bob), alice.group("Family", bob, carol)
	send := func(c *client, conv, name, text string, data []byte, mime string) store.Message {
		f := c.upload(data, mime)
		var m store.Message
		body := map[string]any{"txn": name, "type": "msg.file", "files": []map[string]string{{"id": f.ID, "name": name}}}
		if text != "" {
			body["body"] = map[string]string{"text": text}
		}
		c.must("POST", "/v1/conversations/"+conv+"/messages", body, &m)
		return m
	}
	alice.say(d.ID, "alice to bob")
	bob.say(d.ID, "bob to alice, see HTTPS://example.org")
	bob.say(g.ID, "bob to all")
	send(alice, g.ID, "lantern.png", "lantern", pngBytes(t, 8, 8), "image/png")
	send(bob, g.ID, "fees.pdf", "fees", []byte("%PDF-1.4 x"), "application/pdf")
	k := alice.startCall(d.ID, "audio").Call
	bob.must("POST", "/v1/calls/"+k.ID+"/decline", nil, nil)
	if _, err := alice.leaveVoicemail(d.ID, k.ID, "vm", alice.audioFile("x")); err != nil {
		t.Fatal(err)
	}
	alice.wantFind("from=bob", "fees / bob to all / bob to alice, see HTTPS://example.org")
	alice.wantFind("from=bob&conv="+d.ID, "bob to alice, see HTTPS://example.org")
	bob.wantFind("from=me&q=alice", "bob to [alice], see HTTPS://example.org")
	alice.wantFind("has=image", "lantern")
	alice.wantFind("has=file", "fees")
	alice.wantFind("has=link", "bob to alice, see HTTPS://example.org")
	alice.wantFind("has=voicemail", "(msg.file)")
	alice.wantFind("has=voicemail&from=bob", "")
	carol.wantFind("has=voicemail", "")
	alice.wantFind("has=audio", "")
	if _, err := e.pool.Exec(context.Background(), `UPDATE messages SET recv_at = '2024-03-05T12:00:00Z' WHERE body->>'text' = 'bob to all'`); err != nil {
		t.Fatal(err)
	}
	alice.wantFind("after=2024-03-05T00:00:00Z&before=2024-03-06T00:00:00Z", "bob to all")
	alice.wantFind("q=bob&before="+url.QueryEscape("2024-03-05T12:00:00Z"), "")
	alice.wantFind("q=bob&before="+url.QueryEscape("2024-03-05T13:00:01+01:00"), "[bob] to all")
	for _, bad := range []string{"", "conv=" + d.ID, "has=money", "after=yesterday", "q=x&cursor=zz", "q=x&cursor=e.1", "q=x&cursor=e.x.m_1", "q=" + strings.Repeat("x", 3000)} {
		if _, err := alice.call("GET", "/v1/search?"+bad, nil, nil); err == nil || err.Status != 400 {
			t.Errorf("%.40q: %+v, want 400", bad, err)
		}
	}
}

// Pages follow each other without gaps or repeats, exact ones first, also
// for messages of the same moment.
func TestSearchPages(t *testing.T) {
	e := newEnv(t)
	alice, bob := e.user("alice"), e.user("bob")
	c := alice.direct(bob)
	e.indexed()
	for i := range 12 {
		alice.say(c.ID, fmt.Sprintf("%s %02d", []string{"tomorrow", "tomorow", "today"}[i%3], i))
	}
	if _, err := e.pool.Exec(context.Background(), `UPDATE messages SET recv_at = date_trunc('day', recv_at)`); err != nil {
		t.Fatal(err)
	}
	for limit := 1; limit <= 9; limit++ {
		var got []string
		cur, pages := "", 0
		for {
			r, s := bob.find(fmt.Sprintf("q=tomorrow&limit=%d&cursor=%s", limit, url.QueryEscape(cur)))
			if s != "" {
				got = append(got, s)
			}
			if cur = r.Next; cur == "" {
				break
			}
			if pages++; pages > 20 {
				t.Fatal("pages never end")
			}
			if len(r.Messages) != limit {
				t.Errorf("a page of %d has %d", limit, len(r.Messages))
			}
		}
		want := "[tomorrow] 09 / [tomorrow] 06 / [tomorrow] 03 / [tomorrow] 00 / ~[tomorow] 10 / ~[tomorow] 07 / ~[tomorow] 04 / ~[tomorow] 01"
		if s := strings.Join(got, " / "); s != want {
			t.Errorf("pages of %d:\n got %s\nwant %s", limit, s, want)
		}
	}
}
