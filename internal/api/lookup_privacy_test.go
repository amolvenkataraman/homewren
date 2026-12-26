// SPDX-License-Identifier: AGPL-3.0-or-later

package api_test

import (
	"net/url"
	"strings"
	"testing"
)

// What one member asks about an address says nothing about whom another
// member talks to (spec §6.10): someone only alice knows and nobody at all
// get the same answers.
func TestLookupSaysNothingAboutOthers(t *testing.T) {
	e := newEnv(t)
	alice, bob, carol := e.user("alice"), e.user("bob"), e.user("carol")
	br := discordBridge(e, alice)
	br.putUser("discord/1001", "Dr. Private Clinic", "1001")
	br.portal("direct", "", "", "dm-1", "discord/1001")
	e.makeBot(alice, map[string]any{"username": "secretbot", "display_name": "Diary"})
	e.makeBot(alice, map[string]any{"username": "openbot", "display_name": "Helper", "public": true})
	g := bob.group("Plans", carol)

	// Each pair is an address alice's contact has, and one nobody has.
	ask := func(c *client, method, path string, in any, addr string) string {
		_, err := c.call(method, path, in, nil)
		if err == nil {
			return "ok"
		}
		return strings.ReplaceAll(err.Code+" "+err.Msg, addr, "ADDR")
	}
	for _, p := range [][2]string{{"discord/1001", "discord/9999"}, {"*discord/alice", "*discord/zoe"}, {"secretbot", "nosuchbot"}} {
		var got [2][]string
		for i, a := range p {
			q := url.QueryEscape("hfcp:" + a)
			got[i] = append(got[i], ask(bob, "GET", "/v1/lookup?addr="+q, nil, a),
				ask(bob, "GET", "/v1/lookup?addr="+url.QueryEscape(a), nil, a),
				ask(bob, "DELETE", "/v1/conversations/"+g.ID+"/members/"+url.PathEscape(a), nil, a))
			if a != "secretbot" && a != "nosuchbot" { // names are one namespace: signing up tells which are taken
				got[i] = append(got[i], ask(bob, "POST", "/v1/conversations", map[string]any{"type": "group", "members": []string{a}}, a),
					ask(bob, "POST", "/v1/conversations/"+g.ID+"/members", map[string]any{"addr": a}, a))
			}
		}
		for i := range got[0] {
			if got[0][i] != got[1][i] {
				t.Errorf("%s: %q, %s: %q", p[0], got[0][i], p[1], got[1][i])
			}
		}
	}
	if _, err := bob.call("POST", "/v1/conversations/"+g.ID+"/members", map[string]any{"addr": "secretbot"}, nil); err == nil || strings.Contains(err.Msg, "Diary") {
		t.Errorf("adding a private bot: %+v", err)
	}

	// Everyone who may be found is found.
	for c, addrs := range map[*client][]string{bob: {"alice", "carol", "openbot"}, alice: {"discord/1001", "*discord/alice", "secretbot", "bob"}} {
		for _, a := range addrs {
			if st, err := c.call("GET", "/v1/lookup?addr="+url.QueryEscape("hfcp:"+a), nil, nil); st != 200 {
				t.Errorf("%s looks up %s: %d %+v", c.user.Addr, a, st, err)
			}
		}
	}
	// And members are still removed.
	if st, err := bob.call("DELETE", "/v1/conversations/"+g.ID+"/members/carol", nil, nil); st != 200 {
		t.Errorf("removing carol: %d %+v", st, err)
	}
}
