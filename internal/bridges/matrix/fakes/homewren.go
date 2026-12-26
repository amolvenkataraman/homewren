// SPDX-License-Identifier: AGPL-3.0-or-later

package fakes

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"homewren/internal/bridges/hfcp"
)

// Homewren is a fake homewren with the Bridges profile (spec §10): one bridge with
// one owner, its token, device and own user (*matrix/<owner>), household
// people, and the bridge's event feed. It enforces the rules a bridge most
// easily gets wrong: act-as limits (the owner and matrix/… users only, in
// the owner's portals), txn idempotency, remote_id uniqueness and the
// open-chat handshake (§10.5).
type Homewren struct {
	Server       *httptest.Server
	API          string
	Token        string
	BridgeDevice string
	Owner        string // the bridge's owner, such as "alice"
	User         string // the bridge's own user, *matrix/<owner>
	Net          string

	mu        sync.Mutex
	features  []string
	relays    bool              // relays_household, as the bridge declared it (§10.6)
	throttle  int               // answer this many requests with rate_limited
	strangers map[string]string // person → their rule for Matrix strangers: "allow" (default), "requests", "refuse"
	n         int
	seq       int64
	people    map[string]string     // household addr → display name
	ghosts    map[string]*hfcp.User // bridged users by address
	opens     map[string]*Open
	convs     map[string]*fconv
	msgs      map[string]*fmsg
	events    []fevt
	txns      map[string]string // device|txn → message ID
	media     map[string]mediaItem
	statuses  []Status
	presence  map[string]string // bridged addr → state, as the bridge reported it
	ownerPres string            // what the bridge may know of its owner (SetOwnerPresence)
	down      bool              // answer every request with 503 (SetDown)
}

type fconv struct {
	hfcp.Conversation
	remoteID string
	held     map[string]string // addr → hold ("request", "declined") of a member
	heldBy   map[string]string
	members  map[string]string // addr → role
	servers  []string
	enc      *bool            // the room's encryption, as the bridge reported it
	reads    map[string]int64 // addr → read_n
}

type fmsg struct {
	hfcp.Message
	hash      string // of the send request, to tell a retry from a reuse of txn
	remoteID  string // from a delivery status (§10.4)
	revisions int
	reactions map[string]map[string]bool // key → addr set
}

type fevt struct {
	seq  int64
	typ  string
	conv string
	msg  string // message events are filled with current state when served
	data any
}

// Open is one bridge.open request and the bridge's answer (§10.5).
type Open struct {
	ID, Target, Expires string
	Answered            bool
	Conv                string
	Code, Message       string
}

// Status is a delivery report the bridge made (§10.4).
type Status struct {
	Message, Status, Reason string
}

// NewHomewren starts a fake homewren with a Matrix bridge owned by owner, a
// household person.
func NewHomewren(t testing.TB, owner string) *Homewren {
	h := &Homewren{
		Token: "hfcp_bridge_test", BridgeDevice: "d_" + strings.Repeat("b", 32), Owner: owner, User: "*matrix/" + owner, Net: "matrix",
		people: map[string]string{owner: strings.ToUpper(owner[:1]) + owner[1:]}, ghosts: map[string]*hfcp.User{}, strangers: map[string]string{},
		opens:    map[string]*Open{},
		features: []string{"edit", "delete", "reactions", "replies", "read", "files"},
		convs:    map[string]*fconv{}, msgs: map[string]*fmsg{}, txns: map[string]string{}, media: map[string]mediaItem{},
	}
	mux := http.NewServeMux()
	v := "/v1"
	mux.HandleFunc("GET "+v+"/blocked-hosts", func(w http.ResponseWriter, r *http.Request) {
		// As homewren's list (2026-12-15.1): matrix.org with Signal (one
		// company, end-to-end encrypted), discord.com a platform that can
		// read its chats, and one admin entry whose category isn't described.
		writeJSON(w, 200, map[string]any{"version": "fake", "categories": map[string]hfcp.BlockedCategory{
			"platforms-e2ee": {Action: "refuse", Level: "middleman"},
			"platforms":      {Action: "refuse", Level: "compromised"},
			"bigtech":        {Action: "refuse", Level: "compromised"},
			"hosting":        {Action: "warn", Level: "compromised"},
		}, "hosts": []hfcp.BlockedHost{
			{Host: "matrix.org", Category: "platforms-e2ee", Action: "refuse", Level: "middleman"},
			{Host: "signal.org", Category: "platforms-e2ee", Action: "refuse", Level: "middleman"},
			{Host: "discord.com", Category: "platforms", Action: "refuse", Level: "compromised"},
			{Host: "google.com", Category: "bigtech", Action: "refuse", Level: "compromised"},
			{Host: "odd.example", Category: "no-such-category", Action: "refuse", Level: "compromised"},
			{Host: "workers.dev", Category: "hosting", Action: "warn", Level: "compromised"},
		}})
	})
	mux.HandleFunc("GET "+v+"/sync", h.auth(h.sync))
	mux.HandleFunc("GET "+v+"/events", h.auth(h.feed))
	mux.HandleFunc("GET "+v+"/bridge", h.auth(h.self))
	mux.HandleFunc("PATCH "+v+"/bridge", h.auth(h.declare))
	mux.HandleFunc("PUT "+v+"/bridge/users/{addr}", h.auth(h.putUser))
	mux.HandleFunc("PUT "+v+"/bridge/users/{addr}/presence", h.auth(func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			State string `json:"state"`
		}
		_ = json.NewDecoder(r.Body).Decode(&req)
		if h.presence == nil {
			h.presence = map[string]string{}
		}
		h.presence[r.PathValue("addr")] = req.State
		w.WriteHeader(204)
	}))
	mux.HandleFunc("GET "+v+"/bridge/owner/presence", h.auth(func(w http.ResponseWriter, r *http.Request) {
		known := r.URL.Query().Get("known")
		secs, _ := strconv.Atoi(r.URL.Query().Get("timeout"))
		// h.auth holds h.mu; it is let go while waiting, as in feed.
		for end := time.Now().Add(time.Duration(secs) * time.Second); ; {
			st := h.ownerPres
			if st == "" {
				st = "offline"
			}
			if st != known || time.Now().After(end) || r.Context().Err() != nil {
				writeJSON(w, 200, map[string]string{"state": st})
				return
			}
			h.mu.Unlock()
			time.Sleep(10 * time.Millisecond)
			h.mu.Lock()
		}
	}))
	mux.HandleFunc("GET "+v+"/bridge/users/{addr}", h.auth(h.getUser))
	mux.HandleFunc("GET "+v+"/bridge/users", h.auth(h.userByRemote))
	mux.HandleFunc("POST "+v+"/bridge/opens/{id}", h.auth(h.answerOpen))
	mux.HandleFunc("POST "+v+"/bridge/conversations", h.auth(h.createPortal))
	mux.HandleFunc("GET "+v+"/bridge/conversations", h.auth(h.portalByRemote))
	mux.HandleFunc("PUT "+v+"/bridge/conversations/{id}/servers", h.auth(h.putServers))
	mux.HandleFunc("GET "+v+"/bridge/messages", h.auth(h.msgByRemote))
	mux.HandleFunc("POST "+v+"/bridge/messages/{id}/status", h.auth(h.status))
	mux.HandleFunc("GET "+v+"/conversations/{id}", h.auth(h.getConv))
	mux.HandleFunc("PATCH "+v+"/conversations/{id}", h.auth(h.patchConv))
	mux.HandleFunc("POST "+v+"/conversations/{id}/members", h.auth(h.addMember))
	mux.HandleFunc("DELETE "+v+"/conversations/{id}/members/{addr}", h.auth(h.removeMember))
	mux.HandleFunc("POST "+v+"/conversations/{id}/messages", h.auth(h.send))
	mux.HandleFunc("POST "+v+"/conversations/{id}/read", h.auth(h.read))
	mux.HandleFunc("GET "+v+"/messages/{id}", h.auth(h.getMsg))
	mux.HandleFunc("PATCH "+v+"/messages/{id}", h.auth(h.edit))
	mux.HandleFunc("DELETE "+v+"/messages/{id}", h.auth(h.del))
	mux.HandleFunc("PUT "+v+"/messages/{id}/reactions/{key}", h.auth(h.react(true)))
	mux.HandleFunc("DELETE "+v+"/messages/{id}/reactions/{key}", h.auth(h.react(false)))
	mux.HandleFunc("POST "+v+"/media", h.auth(h.upload))
	mux.HandleFunc("GET "+v+"/media/{id}", h.auth(h.download))
	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		hfcpErr(w, 404, "not_found", "fake homewren: "+r.Method+" "+r.URL.Path)
	})
	h.Server = httptest.NewServer(mux)
	h.API = h.Server.URL + v
	t.Cleanup(h.Server.Close)
	return h
}

func hfcpErr(w http.ResponseWriter, status int, code, msg string) {
	writeJSON(w, status, map[string]any{"error": map[string]string{"code": code, "message": msg}})
}

func (h *Homewren) auth(fn func(http.ResponseWriter, *http.Request)) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer "+h.Token {
			hfcpErr(w, 401, "auth.required", "bad token")
			return
		}
		h.mu.Lock()
		defer h.mu.Unlock()
		if h.down {
			hfcpErr(w, 503, "unavailable", "homewren is down (test)")
			return
		}
		if h.throttle > 0 {
			h.throttle--
			w.Header().Set("Retry-After", "1")
			writeJSON(w, 429, map[string]any{"error": map[string]any{"code": "rate_limited", "message": "slow down", "retry_after": 1}})
			return
		}
		// Acting as its owner, a bridge may only send, edit, delete, react,
		// mark read and manage members, in its own portals (§10.2).
		if as := r.Header.Get("HFCP-Act-As"); as != "" && !strings.HasPrefix(as, h.Net+"/") && !strings.HasPrefix(r.URL.Path, "/v1/bridge") &&
			r.URL.Path != "/v1/events" && r.URL.Path != "/v1/sync" && !personActs[r.Pattern] {
			hfcpErr(w, 403, "bridge.act_as", "acting as its owner, a bridge can only send, edit, delete, react, mark read and manage members in its portals")
			return
		}
		fn(w, r)
	}
}

var personActs = map[string]bool{
	"POST /v1/conversations/{id}/messages":         true,
	"POST /v1/conversations/{id}/read":             true,
	"POST /v1/conversations/{id}/members":          true,
	"DELETE /v1/conversations/{id}/members/{addr}": true,
	"PATCH /v1/conversations/{id}":                 true,
	"PATCH /v1/messages/{id}":                      true,
	"DELETE /v1/messages/{id}":                     true,
	"PUT /v1/messages/{id}/reactions/{key}":        true,
	"DELETE /v1/messages/{id}/reactions/{key}":     true,
	"POST /v1/media":                               true,
}

func (h *Homewren) id(prefix string) string {
	h.n++
	return fmt.Sprintf("%s_%032x", prefix, h.n)
}

func (h *Homewren) emit(typ, conv, msg string, data any) {
	h.seq++
	h.events = append(h.events, fevt{seq: h.seq, typ: typ, conv: conv, msg: msg, data: data})
}

// actor resolves HFCP-Act-As under §10.2: the owner, or a bridged user of
// the bridge's net, only in the owner's portals. Callers hold h.mu.
func (h *Homewren) actor(w http.ResponseWriter, r *http.Request, conv *fconv) (string, bool) {
	as := r.Header.Get("HFCP-Act-As")
	if as == "" {
		return h.User, true
	}
	if conv != nil && conv.remoteID == "" {
		hfcpErr(w, 403, "bridge.act_as", "acting as someone works only in the bridge's portals")
		return "", false
	}
	switch {
	case strings.HasPrefix(as, h.Net+"/"):
		if h.ghosts[as] == nil {
			hfcpErr(w, 403, "bridge.act_as", "unknown bridged user "+as)
			return "", false
		}
	case as == h.Owner:
		if conv != nil && (conv.members[as] == "" || conv.held[as] != "") {
			hfcpErr(w, 403, "bridge.act_as", as+" isn't in this portal")
			return "", false
		}
	default:
		hfcpErr(w, 403, "bridge.act_as", "a bridge acts only as its owner and bridged users, not "+as)
		return "", false
	}
	return as, true
}

// --- test helpers: people using HFCP apps ---

// Throttle answers the next n requests with rate_limited and retry_after.
func (h *Homewren) Throttle(n int) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.throttle = n
}

// Features returns what the bridge declared it carries (§10.1).
func (h *Homewren) Features() []string {
	h.mu.Lock()
	defer h.mu.Unlock()
	return append([]string(nil), h.features...)
}

// SetStrangers sets a person's contact rule for Matrix strangers (§6.10):
// "allow", "requests" or "refuse".
func (h *Homewren) SetStrangers(addr, rule string) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.strangers[addr] = rule
}

// Answer accepts or declines a person's pending request for a portal
// (§6.10); the bridge receives bridge.request (§10.4).
func (h *Homewren) Answer(t testing.TB, conv, addr string, accept bool) {
	t.Helper()
	h.mu.Lock()
	defer h.mu.Unlock()
	c := h.convs[conv]
	if c == nil || c.held[addr] != "request" {
		t.Fatalf("fake homewren: %s has no request for %s", addr, conv)
	}
	if accept {
		delete(c.held, addr)
	} else {
		c.held[addr] = "declined"
	}
	h.seq++
	h.events = append(h.events, fevt{seq: h.seq, typ: "bridge.request", data: hfcp.RequestData{Conv: conv, Addr: addr, Accepted: accept}})
}

// Held returns a member's hold in a conversation ("" none).
func (h *Homewren) Held(conv, addr string) string {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.convs[conv].held[addr]
}

// AddPerson creates a household member.
func (h *Homewren) AddPerson(addr, name string) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.people[addr] = name
}

// RelaysHousehold reports whether the bridge declared relays_household.
func (h *Homewren) RelaysHousehold() bool {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.relays
}

// BotChat opens the owner's direct chat with the bridge's own user and
// returns it (§10.1).
func (h *Homewren) BotChat() string {
	h.mu.Lock()
	defer h.mu.Unlock()
	c := &fconv{Conversation: hfcp.Conversation{ID: h.id("c"), Type: "direct"},
		members: map[string]string{h.Owner: "member", h.User: "member"}, reads: map[string]int64{}, held: map[string]string{}, heldBy: map[string]string{}}
	h.convs[c.ID] = c
	h.emit("conv.created", c.ID, "", h.convView(c))
	return c.ID
}

// OpenChat is the owner typing "matrix/<target>" in New chat: homewren writes
// bridge.open to the bridge's feed (§10.5). expires is how long the request
// stays open (negative: it has already expired). It returns the request.
func (h *Homewren) OpenChat(target string, expires time.Duration) *Open {
	h.mu.Lock()
	defer h.mu.Unlock()
	o := &Open{ID: h.id("o"), Target: target, Expires: time.Now().Add(expires).UTC().Format(time.RFC3339)}
	h.opens[o.ID] = o
	h.emit("bridge.open", "", "", hfcp.OpenData{ID: o.ID, Target: target, Addr: h.Net + "/" + target, By: h.Owner, ExpiresAt: o.Expires})
	return o
}

// OpenAnswer returns the bridge's answer to an open request.
func (h *Homewren) OpenAnswer(id string) Open {
	h.mu.Lock()
	defer h.mu.Unlock()
	return *h.opens[id]
}

func (h *Homewren) personDevice(addr string) string {
	sum := sha256.Sum256([]byte(addr))
	return "d_" + hex.EncodeToString(sum[:16])
}

// Say sends a message as a household member from their own app.
func (h *Homewren) Say(t testing.TB, conv, addr, text string, spans ...hfcp.Span) *hfcp.Message {
	return h.SayFull(t, conv, addr, hfcp.SendRequest{Type: "msg.text", Body: &hfcp.Body{Text: text, Spans: spans}})
}

// SayFull sends any message as a household member.
func (h *Homewren) SayFull(t testing.TB, conv, addr string, req hfcp.SendRequest) *hfcp.Message {
	t.Helper()
	h.mu.Lock()
	defer h.mu.Unlock()
	c := h.convs[conv]
	if c == nil || c.members[addr] == "" {
		t.Fatalf("fake homewren: %s isn't in %s", addr, conv)
	}
	m := h.newMsg(c, addr, h.personDevice(addr), req)
	return &m.Message
}

// SayFile uploads a file and sends it as a household member.
func (h *Homewren) SayFile(t testing.TB, conv, addr string, data []byte, mime, name, caption string) *hfcp.Message {
	h.mu.Lock()
	fid := h.storeMedia(data, mime)
	h.mu.Unlock()
	req := hfcp.SendRequest{Type: "msg.file", Files: []hfcp.File{{ID: fid, Name: name}}}
	if caption != "" {
		req.Body = &hfcp.Body{Text: caption}
	}
	return h.SayFull(t, conv, addr, req)
}

// EditAs edits a message as its sender.
func (h *Homewren) EditAs(t testing.TB, msgID, addr, text string) {
	t.Helper()
	h.mu.Lock()
	defer h.mu.Unlock()
	m := h.msgs[msgID]
	if m == nil || m.From.Addr != addr {
		t.Fatalf("fake homewren: %s can't edit %s", addr, msgID)
	}
	m.Body = &hfcp.Body{Text: text}
	m.Edited = true
	m.revisions++
	h.emit("msg.edited", m.Conv, m.ID, nil)
}

// DeleteAs deletes a message as its sender or an owner.
func (h *Homewren) DeleteAs(t testing.TB, msgID, addr string) {
	t.Helper()
	h.mu.Lock()
	defer h.mu.Unlock()
	h.deleteLocked(msgID)
}

// ReactAs adds or removes a reaction as a household member.
func (h *Homewren) ReactAs(t testing.TB, msgID, addr, key string, on bool) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.reactLocked(h.msgs[msgID], addr, key, on)
}

// ReadAs moves a household member's read marker.
func (h *Homewren) ReadAs(conv, addr string, n int64) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.emit("read.updated", conv, "", hfcp.ReadData{Addr: addr, N: n})
}

// AddMemberAs adds someone to a conversation from an HFCP app. Another
// household member joins a portal only when the bridge relays them
// (relays_household, §10.6); it reports whether they were added.
func (h *Homewren) AddMemberAs(conv, by, addr string) bool {
	h.mu.Lock()
	defer h.mu.Unlock()
	c := h.convs[conv]
	if c.remoteID != "" && addr != h.Owner && h.people[addr] != "" && !h.relays {
		return false
	}
	c.members[addr] = "member"
	h.emit("member.added", conv, "", hfcp.MemberData{Addr: addr, By: by, DisplayName: h.people[addr]})
	return true
}

// RenameAs renames a conversation from an HFCP app.
func (h *Homewren) RenameAs(conv, by, title string) {
	h.mu.Lock()
	defer h.mu.Unlock()
	c := h.convs[conv]
	c.Title = title
	h.emit("conv.updated", conv, "", h.convView(c))
}

// Messages returns a conversation's messages in order (current state).
func (h *Homewren) Messages(conv string) []hfcp.Message {
	h.mu.Lock()
	defer h.mu.Unlock()
	var out []hfcp.Message
	for i := 1; i <= h.n; i++ {
		if m := h.msgs[fmt.Sprintf("m_%032x", i)]; m != nil && m.Conv == conv {
			out = append(out, h.view(m))
		}
	}
	return out
}

// Conversation returns a conversation with its members and servers.
func (h *Homewren) Conversation(conv string) (hfcp.Conversation, []string) {
	h.mu.Lock()
	defer h.mu.Unlock()
	c := h.convs[conv]
	return h.convView(c), append([]string(nil), c.servers...)
}

// ConvByRemote finds a portal by Matrix room ID.
func (h *Homewren) ConvByRemote(remote string) string {
	h.mu.Lock()
	defer h.mu.Unlock()
	for id, c := range h.convs {
		if c.remoteID == remote {
			return id
		}
	}
	return ""
}

// Ghost returns a bridged user by address.
func (h *Homewren) Ghost(addr string) *hfcp.User {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.ghosts[addr]
}

// PutGhost creates a bridged user directly, as another owner's bridge (or
// the move from the address-range model) would have.
func (h *Homewren) PutGhost(addr, remoteID, name string) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.ghosts[addr] = &hfcp.User{ID: h.id("u"), Addr: addr, Kind: "bridged", DisplayName: name, RemoteID: remoteID,
		Bridged: &hfcp.BridgedInfo{Net: h.Net, Remote: remoteID}}
}

// Statuses returns the delivery reports so far.
func (h *Homewren) Statuses() []Status {
	h.mu.Lock()
	defer h.mu.Unlock()
	return append([]Status(nil), h.statuses...)
}

// ReadMarker returns a member's read_n.
func (h *Homewren) ReadMarker(conv, addr string) int64 {
	h.mu.Lock()
	defer h.mu.Unlock()
	for _, m := range h.convView(h.convs[conv]).Members {
		if m.Addr == addr {
			return m.ReadN
		}
	}
	return 0
}

// MediaBytes returns an uploaded file.
func (h *Homewren) MediaBytes(id string) []byte {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.media[id].data
}

// --- internals ---

func (h *Homewren) convView(c *fconv) hfcp.Conversation {
	out := c.Conversation
	// A portal of a federated network: tier external, a yellow lock naming
	// the bridge and each remote server (§10.7).
	out.Tier, out.Features = "external", append([]string(nil), h.features...)
	out.Bridges = []hfcp.ConvBridge{{ID: "b_fake", Net: h.Net, Name: "Matrix", Federated: true, Servers: c.servers, Encrypted: c.enc}}
	out.Security = &hfcp.Security{Level: "platform", Parties: []hfcp.Party{{Kind: "bridge", Name: "Matrix", Level: "platform"}}}
	for _, srv := range c.servers {
		out.Security.Parties = append(out.Security.Parties, hfcp.Party{Kind: "network", Name: srv, Host: srv, Level: "platform"})
	}
	out.Members = nil
	for addr, role := range c.members {
		m := hfcp.Member{Addr: addr, Role: role, ReadN: c.readN(addr)}
		if g := h.ghosts[addr]; g != nil {
			m.DisplayName, m.Kind = g.DisplayName, "bridged"
		} else {
			m.DisplayName = h.people[addr]
		}
		out.Members = append(out.Members, m)
	}
	return out
}

func (c *fconv) readN(addr string) int64 { return c.reads[addr] }

func (h *Homewren) view(m *fmsg) hfcp.Message {
	out := m.Message
	out.Txn = "" // only the viewer's own messages carry txn; the bridge sees it on its own only
	if m.From.Device == h.BridgeDevice {
		out.Txn = m.Txn
	}
	if m.Deleted {
		return hfcp.Message{ID: m.ID, Conv: m.Conv, N: m.N, From: m.From, TS: m.TS, Type: m.Type, Deleted: true, Origin: m.Origin}
	}
	if len(m.reactions) > 0 {
		out.Reactions = map[string][]string{}
		for k, set := range m.reactions {
			for a := range set {
				out.Reactions[k] = append(out.Reactions[k], a)
			}
		}
	}
	return out
}

func (h *Homewren) newMsg(c *fconv, from, device string, req hfcp.SendRequest) *fmsg {
	c.LastN++
	m := &fmsg{Message: hfcp.Message{
		ID: h.id("m"), Conv: c.ID, N: c.LastN, From: hfcp.From{Addr: from, Device: device},
		TS: hfcp.TS{Sent: req.Sent, Recv: time.Now().UTC().Format(time.RFC3339Nano)}, Type: req.Type,
		Body: req.Body, Fallback: req.Fallback, ReplyTo: req.ReplyTo, Origin: req.Origin, Txn: req.Txn,
	}}
	for _, f := range req.Files {
		mi := h.media[f.ID]
		m.Files = append(m.Files, hfcp.File{ID: f.ID, Name: f.Name, Mime: mi.ctype, Size: int64(len(mi.data))})
	}
	m.hash = reqHash(req)
	h.msgs[m.ID] = m
	c.reads[from] = m.N
	h.emit("msg.new", c.ID, m.ID, nil)
	return m
}

func reqHash(req hfcp.SendRequest) string {
	b, _ := json.Marshal([]any{req.Type, req.Body, req.Fallback, req.ReplyTo, req.Files})
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:])
}

func (h *Homewren) deleteLocked(msgID string) {
	m := h.msgs[msgID]
	if m == nil || m.Deleted {
		return
	}
	m.Deleted, m.Body, m.Files, m.reactions = true, nil, nil, nil
	h.emit("msg.deleted", m.Conv, m.ID, nil)
}

func (h *Homewren) reactLocked(m *fmsg, addr, key string, on bool) {
	if m.reactions == nil {
		m.reactions = map[string]map[string]bool{}
	}
	if m.reactions[key] == nil {
		m.reactions[key] = map[string]bool{}
	}
	if m.reactions[key][addr] == on {
		return
	}
	if on {
		m.reactions[key][addr] = true
		h.emit("reaction.added", m.Conv, "", hfcp.ReactionData{Message: m.ID, Key: key, Addr: addr})
	} else {
		delete(m.reactions[key], addr)
		h.emit("reaction.removed", m.Conv, "", hfcp.ReactionData{Message: m.ID, Key: key, Addr: addr})
	}
}

// PutMedia stores a file, as an uploading person would, and returns its id.
func (h *Homewren) PutMedia(data []byte, mime string) string {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.storeMedia(data, mime)
}

func (h *Homewren) storeMedia(data []byte, mime string) string {
	sum := sha256.Sum256(data)
	id := "sha256:" + hex.EncodeToString(sum[:])
	if mime == "" {
		mime = http.DetectContentType(data)
	}
	h.media[id] = mediaItem{data, mime}
	return id
}

// inFeed reports whether the bridge sees a conversation (§10.2): its
// portals while the owner is a member (held as a request counts), and the
// conversations its own user is in.
func (h *Homewren) inFeed(conv string) bool {
	c := h.convs[conv]
	if c == nil {
		return false
	}
	if c.remoteID != "" {
		return c.members[h.Owner] != "" && c.held[h.Owner] != "declined"
	}
	return c.members[h.User] != ""
}

// --- endpoints ---

func (h *Homewren) bridgeView() hfcp.Bridge {
	return hfcp.Bridge{ID: "b_fake", Net: h.Net, Name: "Matrix", Owner: h.Owner, User: h.User, Federated: true,
		Reaches: []hfcp.Reach{{Host: "home.example"}}, Features: h.features, RelaysHousehold: h.relays, Device: h.BridgeDevice}
}

func (h *Homewren) self(w http.ResponseWriter, r *http.Request) { writeJSON(w, 200, h.bridgeView()) }

func (h *Homewren) declare(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Features        *[]string `json:"features"`
		RelaysHousehold *bool     `json:"relays_household"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		hfcpErr(w, 400, "bad_request", "bad body")
		return
	}
	if req.Features != nil {
		h.features = append([]string{}, *req.Features...)
	}
	if req.RelaysHousehold != nil {
		h.relays = *req.RelaysHousehold
	}
	writeJSON(w, 200, h.bridgeView())
}

func (h *Homewren) sync(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, 200, map[string]any{"seq": h.seq, "conversations": []any{}, "messages": map[string]any{}})
}

func (h *Homewren) feed(w http.ResponseWriter, r *http.Request) {
	after, _ := strconv.ParseInt(r.URL.Query().Get("after"), 10, 64)
	timeout, _ := strconv.Atoi(r.URL.Query().Get("timeout"))
	// Long-poll (spec §8), coarsely: wait while nothing is newer than after.
	for deadline := time.Now().Add(time.Duration(min(timeout, 2)) * time.Second); h.seq <= after && time.Now().Before(deadline); {
		h.mu.Unlock()
		select {
		case <-time.After(20 * time.Millisecond):
		case <-r.Context().Done():
		}
		h.mu.Lock()
	}
	var out []hfcp.Event
	next := after
	for _, e := range h.events {
		if e.seq <= after {
			continue
		}
		next = e.seq
		if e.conv != "" && !h.inFeed(e.conv) {
			continue
		}
		var data any = e.data
		if e.msg != "" {
			data = h.view(h.msgs[e.msg])
		}
		raw, _ := json.Marshal(data)
		out = append(out, hfcp.Event{Seq: e.seq, Type: e.typ, Conv: e.conv, Data: raw})
		if len(out) == 500 {
			break
		}
	}
	if out == nil {
		out = []hfcp.Event{}
	}
	writeJSON(w, 200, map[string]any{"next": next, "events": out})
}

// bridgedAddr checks and canonicalises a bridged address (§10.3):
// "<net>/<id>", lowercase, a Matrix ID without its leading "@". It returns
// the address and the id as sent.
func (h *Homewren) bridgedAddr(addr string) (string, string, bool) {
	net, id, ok := strings.Cut(addr, "/")
	if !ok || net != h.Net || id == "" || len(id) > 200 || strings.ContainsAny(id, " \t\r\n") {
		return "", "", false
	}
	sent := id
	return h.Net + "/" + strings.ToLower(strings.TrimPrefix(id, "@")), sent, true
}

func (h *Homewren) putUser(w http.ResponseWriter, r *http.Request) {
	addr, sent, ok := h.bridgedAddr(r.PathValue("addr"))
	if !ok {
		hfcpErr(w, 400, "bad_request", "not a "+h.Net+"/… address: "+r.PathValue("addr"))
		return
	}
	var req hfcp.BridgedUserRequest
	_ = json.NewDecoder(r.Body).Decode(&req)
	if req.RemoteID == "" {
		req.RemoteID = sent
	}
	for a, g := range h.ghosts {
		if g.RemoteID == req.RemoteID && a != addr {
			hfcpErr(w, 409, "conflict.username", "remote_id already used")
			return
		}
	}
	u := h.ghosts[addr]
	status := 200
	if u == nil {
		u = &hfcp.User{ID: h.id("u"), Addr: addr, Kind: "bridged"}
		h.ghosts[addr] = u
		status = 201
	}
	u.DisplayName, u.RemoteID = req.DisplayName, req.RemoteID
	u.Bridged = &hfcp.BridgedInfo{Net: h.Net, Remote: req.Remote}
	writeJSON(w, status, u)
}

func (h *Homewren) getUser(w http.ResponseWriter, r *http.Request) {
	addr, _, ok := h.bridgedAddr(r.PathValue("addr"))
	if u := h.ghosts[addr]; ok && u != nil {
		writeJSON(w, 200, u)
		return
	}
	hfcpErr(w, 404, "not_found", "no such bridged user")
}

func (h *Homewren) userByRemote(w http.ResponseWriter, r *http.Request) {
	rid := r.URL.Query().Get("remote_id")
	for _, u := range h.ghosts {
		if rid != "" && u.RemoteID == rid {
			writeJSON(w, 200, u)
			return
		}
	}
	hfcpErr(w, 404, "not_found", "no such bridged user")
}

func (h *Homewren) answerOpen(w http.ResponseWriter, r *http.Request) {
	o := h.opens[r.PathValue("id")]
	if o == nil || o.Answered {
		hfcpErr(w, 404, "not_found", "no such request")
		return
	}
	if exp, _ := time.Parse(time.RFC3339, o.Expires); time.Now().After(exp) {
		hfcpErr(w, 404, "not_found", "the request expired")
		return
	}
	var req struct {
		Conv  string `json:"conv"`
		Error *struct {
			Code    string `json:"code"`
			Message string `json:"message"`
		} `json:"error"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil || (req.Conv == "") == (req.Error == nil) {
		hfcpErr(w, 400, "bad_request", "conv or error")
		return
	}
	if req.Error != nil {
		switch req.Error.Code {
		case "bridge.not_found", "bridge.not_allowed", "bridge.unreachable", "reach.denied", "bad_request":
		default:
			hfcpErr(w, 400, "bad_request", "unknown code "+req.Error.Code)
			return
		}
		o.Code, o.Message = req.Error.Code, req.Error.Message
	} else {
		c := h.convs[req.Conv]
		if c == nil || c.remoteID == "" || c.members[h.Owner] == "" || c.held[h.Owner] != "" {
			hfcpErr(w, 400, "bad_request", "conv isn't one of the bridge's portals with the owner in it")
			return
		}
		o.Conv = req.Conv
	}
	o.Answered = true
	w.WriteHeader(204)
}

func (h *Homewren) createPortal(w http.ResponseWriter, r *http.Request) {
	var req hfcp.PortalRequest
	_ = json.NewDecoder(r.Body).Decode(&req)
	for _, c := range h.convs {
		if c.remoteID == req.RemoteID && req.RemoteID != "" {
			writeJSON(w, 200, h.convView(c))
			return
		}
	}
	if req.Owner != "" && req.Owner != h.Owner {
		hfcpErr(w, 403, "bridge.act_as", "a portal's owner is the bridge's owner")
		return
	}
	req.Owner = h.Owner
	// invited_by: the owner's contact rules for Matrix strangers decide
	// (§6.10, §10.4): a normal portal, a held request, or reach.denied.
	// open: the portal answers the owner's own bridge.open (§10.5), so
	// their rules for who may reach them don't apply.
	if req.Open != "" {
		o := h.opens[req.Open]
		if o == nil || o.Answered || req.InvitedBy != "" {
			hfcpErr(w, 400, "bad_request", "open must name a waiting bridge.open of this bridge, without invited_by")
			return
		}
	} else if req.InvitedBy == "" && h.strangers[req.Owner] != "" && h.strangers[req.Owner] != "allow" {
		for _, m := range req.Members {
			if h.ghosts[m] != nil {
				hfcpErr(w, 403, "reach.denied", req.Owner+"'s contact rules don't let strangers on matrix in.")
				return
			}
		}
	}
	hold := ""
	if req.InvitedBy != "" {
		if h.ghosts[req.InvitedBy] == nil {
			hfcpErr(w, 400, "bad_request", "invited_by is one of the bridge's users")
			return
		}
		switch h.strangers[req.Owner] {
		case "requests":
			hold = "request"
		case "refuse":
			hfcpErr(w, 403, "reach.denied", req.Owner+" doesn't accept new chats from people on matrix who aren't on their list")
			return
		}
	}
	c := &fconv{Conversation: hfcp.Conversation{ID: h.id("c"), Type: req.Type, Title: req.Title}, remoteID: req.RemoteID,
		members: map[string]string{}, reads: map[string]int64{}, held: map[string]string{}, heldBy: map[string]string{}}
	if hold != "" {
		c.held[req.Owner], c.heldBy[req.Owner] = hold, req.InvitedBy
	}
	for _, m := range req.Members {
		if m != h.Owner && h.ghosts[m] == nil {
			hfcpErr(w, 403, "bridge.act_as", "can't add "+m)
			return
		}
		c.members[m] = "member"
	}
	c.members[req.Owner] = "owner"
	if req.Type == "direct" && len(c.members) != 2 {
		hfcpErr(w, 400, "bad_request", "a direct portal has two members")
		return
	}
	h.convs[c.ID] = c
	h.emit("conv.created", c.ID, "", h.convView(c))
	out := h.convView(c)
	if hold != "" {
		out.Request = "pending"
	}
	writeJSON(w, 201, out)
}

func (h *Homewren) portalByRemote(w http.ResponseWriter, r *http.Request) {
	rid := r.URL.Query().Get("remote_id")
	for _, c := range h.convs {
		if c.remoteID == rid {
			writeJSON(w, 200, h.convView(c))
			return
		}
	}
	hfcpErr(w, 404, "not_found", "no portal")
}

func (h *Homewren) putServers(w http.ResponseWriter, r *http.Request) {
	c := h.convs[r.PathValue("id")]
	if c == nil {
		hfcpErr(w, 404, "not_found", "no conversation")
		return
	}
	// A bare list, or {servers, encrypted} (§10.4).
	var raw json.RawMessage
	_ = json.NewDecoder(r.Body).Decode(&raw)
	var req struct {
		Servers   []string `json:"servers"`
		Encrypted *bool    `json:"encrypted"`
	}
	if t := strings.TrimSpace(string(raw)); strings.HasPrefix(t, "[") {
		_ = json.Unmarshal(raw, &req.Servers)
	} else {
		_ = json.Unmarshal(raw, &req)
	}
	servers := req.Servers
	for _, srv := range servers {
		if srv == "" || strings.ContainsAny(srv, ":/ ") {
			hfcpErr(w, 400, "bad_request", "bad server "+srv)
			return
		}
	}
	same := (c.enc == nil) == (req.Encrypted == nil) && (c.enc == nil || *c.enc == *req.Encrypted)
	if strings.Join(servers, ",") != strings.Join(c.servers, ",") || !same {
		c.servers, c.enc = servers, req.Encrypted
		h.emit("conv.updated", c.ID, "", h.convView(c))
	}
	writeJSON(w, 200, h.convView(c))
}

func (h *Homewren) msgByRemote(w http.ResponseWriter, r *http.Request) {
	conv, rid := r.URL.Query().Get("conv"), r.URL.Query().Get("remote_id")
	for _, m := range h.msgs {
		if m.Conv == conv && (m.Origin != nil && m.Origin.RemoteID == rid || m.remoteID == rid) {
			writeJSON(w, 200, h.view(m))
			return
		}
	}
	hfcpErr(w, 404, "not_found", "no message")
}

func (h *Homewren) status(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Status   string `json:"status"`
		Reason   string `json:"reason"`
		RemoteID string `json:"remote_id"`
	}
	_ = json.NewDecoder(r.Body).Decode(&req)
	m := h.msgs[r.PathValue("id")]
	if m == nil {
		hfcpErr(w, 404, "not_found", "no message")
		return
	}
	if req.Status != "sent" && req.Status != "failed" {
		hfcpErr(w, 400, "bad_request", `status is "sent" or "failed"`)
		return
	}
	if req.RemoteID != "" {
		if req.Status != "sent" || m.Origin != nil || (m.remoteID != "" && m.remoteID != req.RemoteID) {
			hfcpErr(w, 409, "conflict.txn", "remote_id doesn't fit this message")
			return
		}
		for _, o := range h.msgs {
			if o != m && o.Conv == m.Conv && (o.remoteID == req.RemoteID || o.Origin != nil && o.Origin.RemoteID == req.RemoteID) {
				hfcpErr(w, 409, "conflict.txn", "remote_id already used")
				return
			}
		}
		m.remoteID = req.RemoteID
	}
	h.statuses = append(h.statuses, Status{m.ID, req.Status, req.Reason})
	h.emit("msg.status", m.Conv, "", map[string]string{"message": m.ID, "bridge": "b_fake", "status": req.Status, "reason": req.Reason})
	w.WriteHeader(204)
}

func (h *Homewren) conv(w http.ResponseWriter, id string) *fconv {
	c := h.convs[id]
	if c == nil || !h.inFeed(id) {
		hfcpErr(w, 404, "not_found", "no conversation")
		return nil
	}
	return c
}

func (h *Homewren) getConv(w http.ResponseWriter, r *http.Request) {
	if c := h.conv(w, r.PathValue("id")); c != nil {
		writeJSON(w, 200, h.convView(c))
	}
}

func (h *Homewren) patchConv(w http.ResponseWriter, r *http.Request) {
	c := h.conv(w, r.PathValue("id"))
	if c == nil {
		return
	}
	who, ok := h.actor(w, r, c)
	if !ok {
		return
	}
	if c.members[who] == "" {
		hfcpErr(w, 403, "forbidden", "not a member")
		return
	}
	var req struct {
		Title string `json:"title"`
	}
	_ = json.NewDecoder(r.Body).Decode(&req)
	c.Title = req.Title
	h.emit("conv.updated", c.ID, "", h.convView(c))
	writeJSON(w, 200, h.convView(c))
}

func (h *Homewren) addMember(w http.ResponseWriter, r *http.Request) {
	c := h.conv(w, r.PathValue("id"))
	if c == nil {
		return
	}
	who, ok := h.actor(w, r, c)
	if !ok {
		return
	}
	var req struct {
		Addr string `json:"addr"`
	}
	_ = json.NewDecoder(r.Body).Decode(&req)
	if c.members[who] == "" {
		hfcpErr(w, 403, "forbidden", who+" isn't a member")
		return
	}
	if req.Addr != h.Owner && req.Addr != h.User && h.ghosts[req.Addr] == nil {
		hfcpErr(w, 403, "bridge.act_as", "a bridge adds only its owner, its bridged users and its own user, not "+req.Addr)
		return
	}
	if c.members[req.Addr] == "" {
		c.members[req.Addr] = "member"
		h.emit("member.added", c.ID, "", hfcp.MemberData{Addr: req.Addr, By: who})
	}
	writeJSON(w, 200, h.convView(c))
}

func (h *Homewren) removeMember(w http.ResponseWriter, r *http.Request) {
	c := h.conv(w, r.PathValue("id"))
	if c == nil {
		return
	}
	who, ok := h.actor(w, r, c)
	if !ok {
		return
	}
	addr := r.PathValue("addr")
	if who != addr && c.members[who] != "owner" {
		hfcpErr(w, 403, "forbidden", "only owners remove others")
		return
	}
	if c.members[addr] == "" {
		hfcpErr(w, 404, "not_found", "not a member")
		return
	}
	delete(c.members, addr)
	h.emit("member.removed", c.ID, "", hfcp.MemberData{Addr: addr, By: who})
	writeJSON(w, 200, h.convView(c))
}

func (h *Homewren) send(w http.ResponseWriter, r *http.Request) {
	c := h.conv(w, r.PathValue("id"))
	if c == nil {
		return
	}
	who, ok := h.actor(w, r, c)
	if !ok {
		return
	}
	if c.members[who] == "" {
		hfcpErr(w, 403, "forbidden", who+" isn't a member")
		return
	}
	body, _ := io.ReadAll(r.Body)
	var req hfcp.SendRequest
	if err := json.Unmarshal(body, &req); err != nil || req.Txn == "" {
		hfcpErr(w, 400, "bad_request", "bad message")
		return
	}
	key := h.BridgeDevice + "|" + req.Txn
	if id, ok := h.txns[key]; ok {
		if h.msgs[id].hash != reqHash(req) {
			hfcpErr(w, 409, "conflict.txn", "txn was already used for a different message")
			return
		}
		writeJSON(w, 200, h.view(h.msgs[id]))
		return
	}
	if req.Origin != nil {
		if req.Origin.Net != h.Net {
			hfcpErr(w, 400, "bad_request", "origin.net isn't the bridge's network")
			return
		}
		for _, m := range h.msgs {
			if m.Conv == c.ID && m.Origin != nil && m.Origin.RemoteID == req.Origin.RemoteID {
				hfcpErr(w, 409, "conflict.txn", "remote_id already used")
				return
			}
		}
	}
	if req.Type == "msg.text" && (req.Body == nil || req.Body.Text == "") {
		hfcpErr(w, 400, "bad_request", "empty text")
		return
	}
	if req.ReplyTo != "" && (h.msgs[req.ReplyTo] == nil || h.msgs[req.ReplyTo].Conv != c.ID) {
		hfcpErr(w, 400, "bad_request", "bad reply_to")
		return
	}
	m := h.newMsg(c, who, h.BridgeDevice, req)
	h.txns[key] = m.ID
	writeJSON(w, 201, h.view(m))
}

func (h *Homewren) msg(w http.ResponseWriter, id string) *fmsg {
	m := h.msgs[id]
	if m == nil || !h.inFeed(m.Conv) {
		hfcpErr(w, 404, "not_found", "no message")
		return nil
	}
	return m
}

func (h *Homewren) getMsg(w http.ResponseWriter, r *http.Request) {
	if m := h.msg(w, r.PathValue("id")); m != nil {
		writeJSON(w, 200, h.view(m))
	}
}

func (h *Homewren) edit(w http.ResponseWriter, r *http.Request) {
	m := h.msg(w, r.PathValue("id"))
	if m == nil {
		return
	}
	who, ok := h.actor(w, r, h.convs[m.Conv])
	if !ok {
		return
	}
	if who != m.From.Addr {
		hfcpErr(w, 403, "forbidden", "not the sender")
		return
	}
	var req struct {
		Body hfcp.Body `json:"body"`
	}
	_ = json.NewDecoder(r.Body).Decode(&req)
	m.Body, m.Edited = &req.Body, true
	m.revisions++
	h.emit("msg.edited", m.Conv, m.ID, nil)
	writeJSON(w, 200, h.view(m))
}

func (h *Homewren) del(w http.ResponseWriter, r *http.Request) {
	m := h.msg(w, r.PathValue("id"))
	if m == nil {
		return
	}
	c := h.convs[m.Conv]
	if r.Header.Get("HFCP-Act-As") == "" {
		// The bridge itself may delete a bridged user's message in its
		// portal, when the remote network removed it (§10.4).
		if h.ghosts[m.From.Addr] == nil {
			hfcpErr(w, 403, "forbidden", "a bridge deletes as itself only its bridged users' messages")
			return
		}
		h.deleteLocked(m.ID)
		writeJSON(w, 200, h.view(m))
		return
	}
	who, ok := h.actor(w, r, c)
	if !ok {
		return
	}
	if who != m.From.Addr && c.members[who] != "owner" {
		hfcpErr(w, 403, "forbidden", "not the sender or an owner")
		return
	}
	h.deleteLocked(m.ID)
	writeJSON(w, 200, h.view(m))
}

func (h *Homewren) react(on bool) func(http.ResponseWriter, *http.Request) {
	return func(w http.ResponseWriter, r *http.Request) {
		m := h.msg(w, r.PathValue("id"))
		if m == nil {
			return
		}
		who, ok := h.actor(w, r, h.convs[m.Conv])
		if !ok {
			return
		}
		key := r.PathValue("key")
		if len(key) > 64 || strings.ContainsAny(key, " \t") || len([]rune(key)) > 8 {
			hfcpErr(w, 400, "bad_request", "a reaction is one grapheme")
			return
		}
		h.reactLocked(m, who, key, on)
		w.WriteHeader(204)
	}
}

func (h *Homewren) read(w http.ResponseWriter, r *http.Request) {
	c := h.conv(w, r.PathValue("id"))
	if c == nil {
		return
	}
	who, ok := h.actor(w, r, c)
	if !ok {
		return
	}
	var req struct {
		N int64 `json:"n"`
	}
	_ = json.NewDecoder(r.Body).Decode(&req)
	if req.N > c.reads[who] {
		c.reads[who] = req.N
		h.emit("read.updated", c.ID, "", hfcp.ReadData{Addr: who, N: req.N})
	}
	w.WriteHeader(204)
}

func (h *Homewren) upload(w http.ResponseWriter, r *http.Request) {
	data, _ := io.ReadAll(r.Body)
	id := h.storeMedia(data, r.Header.Get("Content-Type"))
	writeJSON(w, 201, hfcp.File{ID: id, Mime: h.media[id].ctype, Size: int64(len(data))})
}

func (h *Homewren) download(w http.ResponseWriter, r *http.Request) {
	mi, ok := h.media[r.PathValue("id")]
	if !ok {
		hfcpErr(w, 404, "not_found", "no file")
		return
	}
	w.Header().Set("Content-Type", mi.ctype)
	_, _ = w.Write(mi.data)
}

// SetOwnerPresence sets what the bridge may know of its owner's status.
func (h *Homewren) SetOwnerPresence(state string) {
	h.mu.Lock()
	h.ownerPres = state
	h.mu.Unlock()
}

// Presence returns a bridged person's state as the bridge reported it.
func (h *Homewren) Presence(addr string) string {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.presence[addr]
}

// SetDown makes homewren answer every request with 503, as during an outage.
func (h *Homewren) SetDown(down bool) {
	h.mu.Lock()
	h.down = down
	h.mu.Unlock()
}
