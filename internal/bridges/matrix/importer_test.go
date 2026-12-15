// SPDX-License-Identifier: AGPL-3.0-or-later

package matrix

import (
	"encoding/json"
	"testing"
)

// The external gateway's state file decodes into the portals, links,
// reactions and bridged people it holds (its JSON names, snake_case).
func TestLegacyStateDecodes(t *testing.T) {
	const state = `{"cursor":199,"started":true,"bridge_device":"d_1",
	 "accounts":{"alice":{"addr":"alice","user_id":"@alice:home.example","device_id":"DEV","homeserver":"https://home.example","token":"x","next_batch":"s1","created":1}},
	 "portals":{"!r:home.example":{"room_id":"!r:home.example","conv_id":"c_1","owner":"alice","direct":true,"encrypted":true,"servers":["home.example"],"reported_encrypted":true,"members":{"alice":true,"matrix/charlie:home.example":true},"created":5}},
	 "links":{"$e":{"event_id":"$e","room_id":"!r:home.example","conv_id":"c_1","msg_id":"m_1","n":3,"sender":"@charlie:home.example","extra":["$f"],"from_hcp":true}},
	 "reactions":{"$x":{"event_id":"$x","room_id":"!r:home.example","msg_id":"m_1","key":"👍","addr":"alice","sender":"@alice:home.example"}},
	 "ghosts":{"@charlie:home.example":{"user_id":"@charlie:home.example","username":"matrix/charlie:home.example","display_name":"Charlie"}},
	 "handled":{"$e":1,"cmd:$c":2},"echoes":{"k":1}}`
	var ls legacyState
	if err := json.Unmarshal([]byte(state), &ls); err != nil {
		t.Fatal(err)
	}
	p := ls.Portals["!r:home.example"]
	if p == nil || p.RoomID != "!r:home.example" || p.ConvID != "c_1" || p.Owner != "alice" || !p.Direct || !p.Encrypted ||
		p.ReportedEncrypted == nil || !*p.ReportedEncrypted || !p.Members["matrix/charlie:home.example"] || p.Created != 5 {
		t.Fatalf("portal %+v", p)
	}
	l := ls.Links["$e"]
	if l == nil || l.EventID != "$e" || l.RoomID != "!r:home.example" || l.MsgID != "m_1" || l.N != 3 || len(l.Extra) != 1 || !l.FromHCP {
		t.Fatalf("link %+v", l)
	}
	r := ls.Reactions["$x"]
	if r == nil || r.EventID != "$x" || r.MsgID != "m_1" || r.Key != "👍" || r.Addr != "alice" {
		t.Fatalf("reaction %+v", r)
	}
	if g := ls.Ghosts["@charlie:home.example"]; g == nil || g.Addr != "matrix/charlie:home.example" {
		t.Fatalf("ghost %+v", g)
	}
	if a := ls.Accounts["alice"]; a == nil || a.DeviceID != "DEV" || a.NextBatch != "s1" {
		t.Fatalf("account %+v", a)
	}
}
