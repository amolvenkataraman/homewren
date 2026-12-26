// SPDX-License-Identifier: AGPL-3.0-or-later

package store

// Bridges profile (spec §10). A bridge is a separate program set up for one
// owner, a person on this server. It acts as its owner and as its network's
// bridged people (<net>/<id>), and only in its owner's portals: the
// conversations that mirror the owner's chats on the other network. It uses
// the ordinary client API with its own user (*<net>/<owner>, kind bot) and
// one device; this file holds the registry, bridged users, portals,
// backfill and delivery status.
//
// Visibility (spec §10.2, §10.6) lives in the shared predicates: visibleMsg
// and visibleEvent let a bridge's own user see its portals while its owner
// is in them (bridgeSees), plus the conversations its own user is in.

import (
	"context"
	"encoding/json"
	"errors"
	"regexp"
	"sort"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/jackc/pgx/v5"

	"homewren/internal/herr"
	"homewren/internal/ids"
	"homewren/internal/thirdparty"
)

// bridgeSeesMsg and bridgeSeesEvent are the SQL condition that the viewer ($1) is a bridge's own
// user and conversation conv is one of its portals with its owner in it at
// seq: a current member, or one who left after seq, unheld or held only as
// a pending request (the bridge posts a stranger's messages into such a
// portal, §10.4). Nothing else of the household is the bridge's to see.
//
// bridgeSeesMsg is it for a message m, bridgeSeesEvent for an event e.
const (
	bridgeSeesMsg = `EXISTS (SELECT 1 FROM bridges pb JOIN conversations pc ON pc.bridge_id = pb.id
		JOIN members om ON om.conv_id = pc.id AND om.user_id = pb.owner_id
		WHERE pb.user_id = $1 AND pb.deleted_at IS NULL AND pc.id = m.conv_id
		AND (om.hold IS NULL OR om.hold = 'request') AND (om.left_seq IS NULL OR m.seq <= om.left_seq))`
	bridgeSeesEvent = `EXISTS (SELECT 1 FROM bridges pb JOIN conversations pc ON pc.bridge_id = pb.id
		JOIN members om ON om.conv_id = pc.id AND om.user_id = pb.owner_id
		WHERE pb.user_id = $1 AND pb.deleted_at IS NULL AND pc.id = e.conv_id
		AND (om.hold IS NULL OR om.hold = 'request') AND (om.left_seq IS NULL OR e.seq <= om.left_seq))`
)

// Bridge is a bridge (spec §10.1, schemas/bridge.schema.json).
type Bridge struct {
	ID        string   `json:"id"`
	Net       string   `json:"net"`
	Name      string   `json:"name"`
	About     *string  `json:"about"`
	Owner     *string  `json:"owner"` // the owner's address; nil only for one the migration left without
	User      string   `json:"user"`  // its own user's address, *<net>/<owner>
	Federated bool     `json:"federated"`
	Reaches   []Reach  `json:"reaches"`
	Features  []string `json:"features"`
	// Level is the lock (§5.4) a new portal on it starts with, before it
	// reports a chat's servers and encryption (NewPortalLevel).
	Level string `json:"level"`
	// RelaysHousehold: the bridge carries other household members' messages
	// in its portals, labelled with their names (§10.6).
	RelaysHousehold bool `json:"relays_household"`
	Disabled        bool `json:"disabled"`
	// AllowRefused: an admin approved the refused hosts it reaches (§10.1).
	AllowRefused bool `json:"allow_refused"`
	// NeedsApproval: it reaches a refused host and no admin approved it yet;
	// its token gets bridge.pending.
	NeedsApproval bool `json:"needs_approval"`
	// AllowCalls: an admin approved it for calls; Lines are what it calls
	// from, and who else may (§10.11, bridge_calls.go).
	AllowCalls bool         `json:"allow_calls"`
	Lines      []BridgeLine `json:"lines"`
	Note       *string      `json:"note,omitempty"`
	Deleted    bool         `json:"deleted,omitempty"`
	CreatedAt  time.Time    `json:"created_at"`
	// Transport is how the bridge connects: "http" (a bridge token) or
	// "xmpp-component" (XEP-0114, spec §14.13), with Component set.
	Transport string           `json:"transport"`
	Component *BridgeComponent `json:"component,omitempty"`
	// Builtin: homewren runs this bridge itself (spec §10.10, builtin.go).
	Builtin *BuiltinInfo `json:"builtin,omitempty"`
	// Connected: the bridge has a live feed or connection now (its own
	// user's presence, spec §6.12). Filled in when served (Store.Live).
	Connected bool `json:"connected"`

	UserID   string `json:"-"` // its own user
	DeviceID string `json:"-"` // the one device its token signs in as
	OwnerID  string `json:"-"` // "" without an owner
	ownerOff bool   // the owner's account is disabled, or may have none (limits.go)
	// builtinOff: a built-in bridge whose network the admin turned off
	// for its owner (builtin.go).
	builtinOff bool
	deleted    bool
}

// Usable reports whether the bridge may work now: it has an active owner,
// isn't paused or deleted, and needs no approval.
func (b *Bridge) Usable() bool {
	return b != nil && !b.Disabled && !b.NeedsApproval && b.OwnerID != "" && !b.ownerOff && !b.builtinOff
}

// UseErr is the error the bridge's token (or its owner opening a chat)
// gets while it can't work, nil when it can.
func (b *Bridge) UseErr() *herr.Error {
	switch {
	case b.Usable():
		return nil
	case b.NeedsApproval && !b.Disabled:
		return herr.New(herr.BridgePending, "The "+b.Name+" bridge reaches "+b.refusedHosts()+", so an admin must approve it first (Settings › Bridges).")
	case b.OwnerID == "":
		return herr.New(herr.BridgeOffline, "The "+b.Name+" bridge has no owner. An admin must name one (Settings › Bridges).")
	case b.builtinOff && !b.Disabled && !b.ownerOff:
		return herr.New(herr.BridgeOffline, "An admin turned the built-in "+b.Name+" bridge off for you (Settings › Bridges).")
	}
	return herr.New(herr.BridgeOffline, "The "+b.Name+" bridge is paused. Resume it in Settings › Bridges.")
}

func (b *Bridge) refusedHosts() string {
	var hs []string
	for _, r := range b.Reaches {
		if r.Action != nil && *r.Action == string(thirdparty.Refuse) {
			hs = append(hs, r.Host)
		}
	}
	return strings.Join(hs, ", ")
}

// Reach is one host a bridge or bot says it connects to, with what the
// third-party list (§5.4) says about it.
type Reach struct {
	Host     string  `json:"host"`
	Category *string `json:"category"`
	Action   *string `json:"action"`
	// Level is the lock a listed host sets (spec §5.4): compromised when it
	// is refused or decrypts the traffic, middleman when it only sees metadata.
	Level *string `json:"level"`
}

// ConvBridge is a bridge as a conversation lists it (spec §10.7).
type ConvBridge struct {
	ID        string   `json:"id"`
	Net       string   `json:"net"`
	Name      string   `json:"name"`
	Federated bool     `json:"federated"`
	Reaches   []Reach  `json:"reaches"`
	Servers   []string `json:"servers,omitempty"`
	// Encrypted is whether the portal's remote chat is end-to-end
	// encrypted, as the bridge reported it (§10.4); absent when it hasn't.
	Encrypted *bool `json:"encrypted,omitempty"`
	// RelaysHousehold: the bridge carries other household members'
	// messages, labelled, so they may join the portal (§10.6).
	RelaysHousehold bool `json:"relays_household"`
}

// NetTel is the phone network, always a red lock (§10.7).
const NetTel = "tel"

// DefaultBridgeFeatures is what a bridge carries unless it says otherwise:
// what most networks map (no ephemeral, shared history, calls or bots).
var DefaultBridgeFeatures = []string{FeatEdit, FeatDelete, FeatReactions, FeatReplies, FeatRead, FeatFiles}

// knownFeatures are the feature names a bridge may declare (spec §2.1).
var knownFeatures = map[string]bool{FeatEdit: true, FeatDelete: true, FeatReactions: true, FeatReplies: true, FeatRead: true,
	FeatFiles: true, FeatSharedHistory: true, FeatEphemeral: true, FeatSearch: true, FeatCalls: true, FeatBots: true}

type bridgeReg struct {
	byID       map[string]*Bridge
	byUser     map[string]*Bridge // own user id -> bridge (deleted bridges left out)
	byOwnerNet map[string]*Bridge // owner id|net -> bridge (deleted bridges left out)
}

// BridgeByID returns a bridge (deleted ones too), or nil.
func (s *Store) BridgeByID(id string) *Bridge {
	if r := s.bridges.Load(); r != nil {
		return r.byID[id]
	}
	return nil
}

// BridgeOfUser returns the bridge whose own user this is, or nil. Deleted
// bridges are left out (their user is disabled anyway).
func (s *Store) BridgeOfUser(userID string) *Bridge {
	if r := s.bridges.Load(); r != nil {
		return r.byUser[userID]
	}
	return nil
}

// BridgeOfOwner returns a person's bridge for a network, or nil (§10.5).
func (s *Store) BridgeOfOwner(ownerID, net string) *Bridge {
	if r := s.bridges.Load(); r != nil {
		return r.byOwnerNet[ownerID+"|"+net]
	}
	return nil
}

// BridgesOf lists a person's bridges (not deleted ones), oldest first.
func (s *Store) BridgesOf(ownerID string) []*Bridge {
	var out []*Bridge
	for _, b := range s.ActiveBridges() {
		if b.OwnerID == ownerID {
			out = append(out, b)
		}
	}
	return out
}

// ActiveBridges lists the bridges that aren't deleted, oldest first.
func (s *Store) ActiveBridges() []*Bridge {
	r := s.bridges.Load()
	if r == nil {
		return nil
	}
	var out []*Bridge
	for _, b := range r.byID {
		if !b.deleted {
			out = append(out, b)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ID < out[j].ID })
	return out
}

const bridgeCols = `b.id, b.net, b.name, b.about, u.localpart, b.federated, b.reaches, b.features,
	b.disabled_at IS NOT NULL, b.deleted_at IS NOT NULL, b.created_at, b.user_id, b.device_id,
	coalesce(b.owner_id, ''), o.localpart, coalesce(o.disabled_at IS NOT NULL OR o.limits->>'links' IS NOT NULL, false), b.allow_refused, b.relays_household, b.note, b.allow_calls, b.lines`

const bridgeFrom = `FROM bridges b JOIN users u ON u.id = b.user_id LEFT JOIN users o ON o.id = b.owner_id`

func scanBridge(r pgx.Row) (*Bridge, error) {
	b := &Bridge{}
	var reaches []string
	var feats []string
	var lines []LineInput
	if err := r.Scan(&b.ID, &b.Net, &b.Name, &b.About, &b.User, &b.Federated, &reaches, &feats,
		&b.Disabled, &b.deleted, &b.CreatedAt, &b.UserID, &b.DeviceID,
		&b.OwnerID, &b.Owner, &b.ownerOff, &b.AllowRefused, &b.RelaysHousehold, &b.Note, &b.AllowCalls, &lines); err != nil {
		return nil, err
	}
	b.Lines = make([]BridgeLine, len(lines))
	for i, l := range lines {
		b.Lines[i] = BridgeLine{ID: l.ID, Label: l.Label, People: []LinePerson{}}
	}
	b.CreatedAt = b.CreatedAt.UTC()
	b.Deleted = b.deleted
	b.Disabled = b.Disabled || b.deleted
	b.Reaches = reachesOf(reaches)
	b.NeedsApproval = !b.AllowRefused && b.refusedHosts() != ""
	if feats == nil {
		feats = DefaultBridgeFeatures
	}
	b.Features = append([]string{}, feats...)
	b.Level = b.NewPortalLevel()
	return b, nil
}

// reachesOf fills in what the third-party list says about each host.
// Wildcards such as *.whatsapp.net are checked as the domain they cover.
func reachesOf(hosts []string) []Reach {
	out := make([]Reach, 0, len(hosts))
	for _, h := range hosts {
		r := Reach{Host: h}
		if e, ok := thirdparty.Match(strings.TrimPrefix(h, "*.")); ok {
			cat, act, lvl := e.Category, string(e.Action), e.Level
			r.Category, r.Action, r.Level = &cat, &act, &lvl
		}
		out = append(out, r)
	}
	return out
}

// loadBridges reads every bridge into the in-memory registry (bridges are
// few, and conversations' locks are computed from it on every read).
func (s *Store) loadBridges(ctx context.Context, q querier) error {
	rows, err := q.Query(ctx, `SELECT `+bridgeCols+` `+bridgeFrom)
	if err != nil {
		return err
	}
	list, err := pgx.CollectRows(rows, func(r pgx.CollectableRow) (*Bridge, error) { return scanBridge(r) })
	if err != nil {
		return err
	}
	if err := s.decorateBridges(ctx, q, list); err != nil { // transport (components.go)
		return err
	}
	if err := s.decorateLines(ctx, q, list); err != nil { // people on its lines (bridge_calls.go)
		return err
	}
	if err := s.decorateBuiltin(ctx, q, list); err != nil { // built-in bridges (builtin.go)
		return err
	}
	reg := &bridgeReg{byID: map[string]*Bridge{}, byUser: map[string]*Bridge{}, byOwnerNet: map[string]*Bridge{}}
	for _, b := range list {
		reg.byID[b.ID] = b
		if !b.deleted {
			reg.byUser[b.UserID] = b
			if b.OwnerID != "" {
				reg.byOwnerNet[b.OwnerID+"|"+b.Net] = b
			}
		}
	}
	s.bridges.Store(reg)
	s.shareChanged()
	return nil
}

// ReloadBridges refreshes the registry from the database.
func (s *Store) ReloadBridges(ctx context.Context) error { return s.loadBridges(ctx, s.Pool) }

// carries is what the bridge carries: its declared features.
func (b *Bridge) carries() []string { return b.Features }

func (b *Bridge) convBridge(servers []string, encrypted *bool) ConvBridge {
	return ConvBridge{ID: b.ID, Net: b.Net, Name: b.Name, Federated: b.Federated, Reaches: b.Reaches, Servers: servers, Encrypted: encrypted,
		RelaysHousehold: b.RelaysHousehold}
}

// plainPortal reports whether one of the bridge's portals counts as not
// end-to-end encrypted (spec §10.7): the bridge said so, or the network is
// federated, where encryption is chosen per room, and the bridge hasn't said
// it is (fail closed). A centralised network's category vouches for itself
// (platforms-e2ee: Signal always encrypts) unless the bridge says otherwise.
func (b *Bridge) plainPortal(encrypted *bool) bool {
	if encrypted != nil {
		return !*encrypted
	}
	return b.Federated
}

// NewPortalLevel is the lock a new portal on the bridge starts with, before
// it reports the chat's servers and encryption (§10.5 lookup).
func (b *Bridge) NewPortalLevel() string {
	level := LevelSecure
	for _, p := range b.parties(nil, b.plainPortal(nil)) {
		level = Worse(level, p.Level)
	}
	return level
}

// parties are the bridge (and, for a federated network, the remote servers
// of a portal) in a conversation's lock (spec §10.7):
//   - at least platform: messages leave the household's server;
//   - a bridge that reaches a refused host takes its level: compromised,
//     or middleman for a one-company service whose chats are end-to-end
//     encrypted (platforms-e2ee: Signal, matrix.org);
//   - a federated network names its remote servers, each at the level of
//     the list entry it falls under: big tech and one-company platforms
//     that can read their chats red, end-to-end encrypted ones amber;
//   - plain (a portal whose chat isn't end-to-end encrypted, see
//     plainPortal) turns those amber one-company hosts red: the company
//     can then read every message (owner, 2026-12-15);
//   - a bridge reached through a warned host is middleman.
func (b *Bridge) parties(servers []string, plain bool) []Party {
	p := Party{Kind: "bridge", Name: b.Name, Level: LevelPlatform}
	if len(b.Reaches) > 0 {
		p.Host = b.Reaches[0].Host
	}
	if b.Net == NetTel { // whatever it says it reaches (§10.7)
		p.Level = LevelCompromised
		p.Why = "This is the ordinary phone network. The phone companies on both ends can listen to every call and read every text."
		if len(b.Reaches) > 0 {
			p.Why += " Calls and texts here go through " + b.Reaches[0].Host + "."
		}
		return []Party{p}
	}
	who := "a bridge its owner set up"
	if b.Owner != nil {
		who = *b.Owner + "'s bridge"
	}
	if b.Federated {
		p.Why = "Messages here also go to " + b.Name + " through " + who + ". It is a federated network: each person there chose their own server."
	} else {
		p.Why = "Messages here also go to " + b.Name + " through " + who + ". One operator carries everything on that network."
	}
	// Worst first: a refused host, then one that decrypts the traffic (a
	// warned host with no level fails closed to red), then one that only
	// sees metadata.
	var refused, decrypting, warned *Reach
	for i, r := range b.Reaches {
		if r.Action == nil {
			continue
		}
		switch {
		case *r.Action == string(thirdparty.Refuse):
			// A red refused host beats an end-to-end encrypted one (amber).
			if refused == nil || (isMiddleman(refused.Level) && !isMiddleman(r.Level)) {
				refused = &b.Reaches[i]
			}
		case r.Level == nil || *r.Level != thirdparty.Middleman:
			if decrypting == nil {
				decrypting = &b.Reaches[i]
			}
		default:
			if warned == nil {
				warned = &b.Reaches[i]
			}
		}
	}
	switch {
	case refused != nil && isMiddleman(refused.Level) && plain:
		// One company, and this chat isn't end-to-end encrypted: it can read every message (owner, 2026-12-15).
		p.Level, p.Host = LevelCompromised, refused.Host
		p.Why = "The " + b.Name + " bridge reaches " + refused.Host + " (" + *refused.Category + "), run by one company. " + plainWhy
	case refused != nil && isMiddleman(refused.Level) && decrypting == nil:
		// One company, but its chats are end-to-end encrypted: it sees who talks to whom, not what is said (owner, 2026-12-14).
		p.Level, p.Host = LevelMiddleman, refused.Host
		p.Why = b.Name + " is run by one company (" + refused.Host + ", " + *refused.Category + "). Its chats are end-to-end encrypted, so it sees who talks to whom and when, but not what is said." +
			" That encryption ends at this household's server, where the bridge decrypts and stores messages: encrypted to the home server, not end to end."
	case refused != nil:
		p.Level, p.Host = LevelCompromised, refused.Host
		p.Why = b.Name + " is run by a company on the refused list (" + refused.Host + ", " + *refused.Category + "). It sees all of this conversation's metadata: who talks, when and how often."
		if b.Federated {
			p.Why = "The " + b.Name + " bridge reaches " + refused.Host + ", a refused third party (" + *refused.Category + ")."
		}
	case decrypting != nil:
		p.Level, p.Host = LevelCompromised, decrypting.Host
		p.Why = "The " + b.Name + " bridge is reached through " + decrypting.Host + " (" + *decrypting.Category + "), which decrypts the traffic and can read every message."
	case warned != nil:
		p.Level, p.Host = LevelMiddleman, warned.Host
		p.Why = "The " + b.Name + " bridge is reached through " + warned.Host + " (" + *warned.Category + "), which can see the traffic."
	}
	out := []Party{p}
	for _, srv := range servers {
		sp := Party{Kind: "network", Name: srv, Host: srv, Level: LevelPlatform,
			Why: "A " + b.Name + " server taking part through the bridge, run by whoever runs " + srv + "."}
		if e, ok := thirdparty.Match(srv); ok && e.Category == "bigtech" {
			sp.Level, sp.Why = LevelCompromised, srv+" belongs to a big-tech company on the refused list; it sees this conversation's metadata."
		} else if ok && e.Action == thirdparty.Refuse && e.Level == thirdparty.Middleman && plain {
			// One company, and this chat isn't end-to-end encrypted (owner, 2026-12-15).
			sp.Level, sp.Why = LevelCompromised, srv+" is run by one company ("+e.Category+"). "+plainWhy
		} else if ok && e.Action == thirdparty.Refuse && e.Level == thirdparty.Middleman {
			// One company, but its chats are end-to-end encrypted (platforms-e2ee: signal.org, matrix.org).
			sp.Level, sp.Why = LevelMiddleman, srv+" is run by one company ("+e.Category+"). This chat is end-to-end encrypted, so it sees who talks to whom and when, but not what is said."
		} else if ok && e.Action == thirdparty.Refuse {
			// One company that can read its chats (platforms), or any other refused host.
			sp.Level, sp.Why = LevelCompromised, srv+" is run by a company on the refused list ("+e.Category+"). It sees this conversation's metadata, and can read what isn't end-to-end encrypted."
		} else if ok && e.Level != thirdparty.Middleman {
			sp.Level, sp.Why = LevelCompromised, srv+" is reached through "+e.Host+" ("+e.Category+"), which decrypts the traffic and can read every message."
		} else if ok {
			sp.Level, sp.Why = LevelMiddleman, srv+" is reached through "+e.Host+" ("+e.Category+"), which sees who talks and when, but not what is said."
		}
		out = append(out, sp)
	}
	return out
}

// plainWhy explains a one-company host in a chat that isn't end-to-end
// encrypted.
const plainWhy = "This chat isn't end-to-end encrypted (or the bridge hasn't said it is), so that company can read every message."

// NetOf is the network of a bridged person's address (<net>/<id>, bare or
// qualified), "" for anything else.
// netLabels name the networks people know, for messages.
var netLabels = map[string]string{NetTel: "Phone", "matrix": "Matrix", "discord": "Discord", "whatsapp": "WhatsApp", "signal": "Signal", "telegram": "Telegram",
	"slack": "Slack", "irc": "IRC", "xmpp": "XMPP", "sms": "SMS", "instagram": "Instagram", "messenger": "Messenger", "imessage": "iMessage",
	"zulip": "Zulip", "mastodon": "Mastodon", "teams": "Microsoft Teams", "googlechat": "Google Chat", "gchat": "Google Chat", "line": "LINE",
	"wechat": "WeChat", "bluesky": "Bluesky", "linkedin": "LinkedIn", "twitter": "X", "mattermost": "Mattermost", "rocketchat": "Rocket.Chat",
	"threema": "Threema", "viber": "Viber", "kakaotalk": "KakaoTalk", "email": "email"}

// NetLabel is how a message names a network: its known name, else the
// name of a bridge for it (b, may be nil), else the code.
func NetLabel(net string, b *Bridge) string {
	if l := netLabels[net]; l != "" {
		return l
	}
	if b != nil && b.Name != "" {
		return b.Name
	}
	return net
}

func NetOf(addr string) string {
	if strings.HasPrefix(addr, "*") {
		return ""
	}
	net, _, ok := strings.Cut(addr, "/")
	if !ok {
		return ""
	}
	return net
}

// setMemberKind fills in a member's kind and bridge from its user row.
func (s *Store) setMemberKind(m *Member, kind string, bridgeID, remote *string) {
	if kind != "person" && kind != "" {
		m.Kind = kind
	}
	if kind == "bridged" {
		info := &BridgedInfo{Net: NetOf(m.Addr)}
		if remote != nil {
			info.Remote = *remote
		}
		m.Bridged = info
	}
	if bridgeID != nil {
		m.bridgeID = *bridgeID
	}
}

// userKind fills in a user's kind, bot or bridged description.
func (s *Store) userKind(u *User, kind string, bridgeID, remote *string) {
	if kind == "person" || kind == "" {
		return
	}
	u.Kind = kind
	if kind == "bridged" {
		u.Bridged = &BridgedInfo{Net: NetOf(u.Addr)}
		if remote != nil {
			u.Bridged.Remote = *remote
		}
		return
	}
	if bridgeID == nil {
		if kind == "bot" {
			u.Bot = s.botInfo(u.ID) // a bot (spec §11.1)
		}
		return
	}
	if b := s.BridgeByID(*bridgeID); b != nil && kind == "bot" {
		owner := ""
		if b.Owner != nil {
			owner = *b.Owner
		}
		u.Bot = &BotInfo{Owner: owner, About: b.About, Public: false, Reads: "all", Reaches: b.Reaches}
	}
}

// --- creating and managing bridges (spec §10.1) ---

// reachRE is a host a bridge reaches: a name or address, or *. and a domain.
var reachRE = regexp.MustCompile(`^(\*\.)?[a-z0-9]([a-z0-9.-]*[a-z0-9])?$`)

// BridgeInput is POST /me/bridges and POST /admin/bridges.
type BridgeInput struct {
	Net          string   `json:"net"`
	Name         string   `json:"name"`
	Federated    *bool    `json:"federated"`
	Reaches      []string `json:"reaches"`
	About        *string  `json:"about"`
	Features     []string `json:"features"`
	AllowRefused bool     `json:"allow_refused"`
	AllowCalls   bool     `json:"allow_calls"` // admins only (§10.11), checked by the API
	// Owner (POST /admin/bridges): the person it is set up for.
	Owner string `json:"owner"`

	// afterInsert runs inside the creation's transaction once the bridge
	// row exists (a component's domain and secret, components.go).
	afterInsert func(ctx context.Context, tx pgx.Tx, bridgeID string) error
}

// BridgeUpdate is PATCH /me/bridges/{id}, PATCH /admin/bridges/{id} (and
// PATCH /bridge: features and relays_household only).
type BridgeUpdate struct {
	Name            *string   `json:"name"`
	Reaches         *[]string `json:"reaches"`
	About           *string   `json:"about"`
	Disabled        *bool     `json:"disabled"`
	Features        *[]string `json:"features"`
	AllowRefused    *bool     `json:"allow_refused"`    // admins only
	Owner           *string   `json:"owner"`            // admins only, for a bridge without one
	RelaysHousehold *bool     `json:"relays_household"` // the bridge itself (PATCH /bridge)
	AllowCalls      *bool     `json:"allow_calls"`      // admins only
	// Lines is what the bridge itself declares (PATCH /bridge).
	Lines *[]LineInput `json:"-"`
}

func cleanReaches(in []string) ([]string, error) {
	out := []string{}
	seen := map[string]bool{}
	for _, h := range in {
		h = strings.ToLower(strings.TrimSpace(h))
		if !reachRE.MatchString(h) || len(h) > 253 {
			return nil, herr.BadRequestf("reaches: bad host " + h)
		}
		if !seen[h] {
			seen[h] = true
			out = append(out, h)
		}
	}
	if len(out) > 50 {
		return nil, herr.BadRequestf("reaches: at most 50 hosts")
	}
	return out, nil
}

func cleanFeatures(in []string) ([]string, error) {
	out := []string{}
	seen := map[string]bool{}
	for _, f := range in {
		if !knownFeatures[f] {
			return nil, herr.BadRequestf("unknown feature " + f)
		}
		if !seen[f] {
			seen[f] = true
			out = append(out, f)
		}
	}
	return out, nil
}

func cleanBridgeName(n string) (string, error) {
	n = strings.TrimSpace(n)
	if n == "" || utf8.RuneCountInString(n) > 100 {
		return "", herr.BadRequestf("name is 1-100 characters")
	}
	return n, nil
}

func cleanAbout(a *string) (*string, error) {
	if a == nil {
		return nil, nil
	}
	t := strings.TrimSpace(*a)
	if utf8.RuneCountInString(t) > 500 {
		return nil, herr.BadRequestf("about is at most 500 characters")
	}
	if t == "" {
		return nil, nil
	}
	return &t, nil
}

// bridgeOwner checks that addr names a person on this server who may own
// a bridge (open reach, §6.10), and returns them.
func (s *Store) bridgeOwner(ctx context.Context, q querier, addr string) (User, error) {
	var u User
	lp, ok := s.localpartOf(addr)
	if !ok {
		return u, herr.BadRequestf("owner is a person on this server")
	}
	var kind, reach string
	var disabled bool
	err := q.QueryRow(ctx, `SELECT id, localpart, display_name, kind, reach, disabled_at IS NOT NULL FROM users WHERE localpart=$1 AND domain IS NULL`, lp).
		Scan(&u.ID, &u.Addr, &u.DisplayName, &kind, &reach, &disabled)
	if errors.Is(err, pgx.ErrNoRows) || (err == nil && (kind != "person" || disabled)) {
		return u, herr.BadRequestf("Only people on this server have bridges: " + lp + " isn't one.")
	}
	if err != nil {
		return u, err
	}
	if reach != ReachOpen {
		return u, ErrReach(u.DisplayName + "'s account can only talk to " + reachName(reach) + ", so it can't have bridges.")
	}
	return u, nil
}

// CreateBridge sets up a bridge for owner (spec §10.1): its own user
// (*<net>/<owner>, kind bot) and its one device, whose token hash is given.
// approve is whether an admin approves the refused hosts it reaches.
func (s *Store) CreateBridge(ctx context.Context, owner User, in BridgeInput, tokenHash []byte, approve bool) (*Bridge, error) {
	if err := s.mayLink(ctx, owner.ID); err != nil { // a child's account (spec §6.13)
		return nil, err
	}
	if !ids.ValidNet(in.Net) {
		return nil, herr.BadRequestf("net is 1-32 characters: a-z, 0-9, hyphen")
	}
	if in.Federated == nil {
		return nil, herr.BadRequestf("federated is required: true for a federated network (Matrix, XMPP), false for a centralised one")
	}
	name, err := cleanBridgeName(in.Name)
	if err != nil {
		return nil, err
	}
	about, err := cleanAbout(in.About)
	if err != nil {
		return nil, err
	}
	reaches, err := cleanReaches(in.Reaches)
	if err != nil {
		return nil, err
	}
	var feats []string
	if in.Features != nil {
		if feats, err = cleanFeatures(in.Features); err != nil {
			return nil, err
		}
	}
	id := ids.New(ids.Bridge)
	err = s.inTx(ctx, func(tx pgx.Tx) error {
		o, err := s.bridgeOwner(ctx, tx, owner.Addr)
		if err != nil {
			return err
		}
		uid := ids.New(ids.User)
		addr := ids.BridgeUser(in.Net, o.Addr)
		if _, err := tx.Exec(ctx, `INSERT INTO users (id, localpart, display_name, password_hash, kind) VALUES ($1, $2, $3, '!bridge', 'bot')`,
			uid, addr, name); err != nil {
			if isUnique(err, "") {
				return herr.New(herr.ConflictUsername, "There is already a "+NetLabel(in.Net, nil)+" bridge for "+o.Addr+".")
			}
			return err
		}
		dev := ids.New(ids.Device)
		if _, err := tx.Exec(ctx, `INSERT INTO devices (id, user_id, name, token_hash) VALUES ($1, $2, $3, $4)`, dev, uid, "bridge: "+name, tokenHash); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `INSERT INTO bridges (id, net, name, about, federated, reaches, features, user_id, device_id, created_by, owner_id, allow_refused, allow_calls)
			VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13)`,
			id, in.Net, name, about, *in.Federated, reaches, feats, uid, dev, owner.ID, o.ID, approve, in.AllowCalls); err != nil {
			if isUnique(err, "bridges_owner_net") {
				return herr.New(herr.ConflictUsername, "There is already a "+NetLabel(in.Net, nil)+" bridge for "+o.Addr+".")
			}
			return err
		}
		if _, err := tx.Exec(ctx, `UPDATE users SET bridge_id=$2 WHERE id=$1`, uid, id); err != nil {
			return err
		}
		// The people their earlier bridges for the network knew (§10.3).
		if _, err := tx.Exec(ctx, `INSERT INTO bridge_people (bridge_id, user_id, remote_id)
			SELECT $1, p.user_id, p.remote_id FROM bridge_people p JOIN bridges b ON b.id = p.bridge_id
			WHERE b.owner_id=$2 AND b.net=$3 AND b.id <> $1 ORDER BY b.created_at DESC ON CONFLICT DO NOTHING`, id, o.ID, in.Net); err != nil {
			return err
		}
		if in.afterInsert != nil {
			return in.afterInsert(ctx, tx, id)
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	if err := s.ReloadBridges(ctx); err != nil {
		return nil, err
	}
	return s.BridgeByID(id), nil
}

// OwnerFor resolves POST /admin/bridges' owner.
func (s *Store) OwnerFor(ctx context.Context, addr string) (User, error) {
	if strings.TrimSpace(addr) == "" {
		return User{}, herr.BadRequestf("owner is required: the person the bridge is for")
	}
	return s.bridgeOwner(ctx, s.Pool, addr)
}

// ListBridges lists every bridge, deleted ones included.
func (s *Store) ListBridges(ctx context.Context) ([]*Bridge, error) {
	rows, err := s.Pool.Query(ctx, `SELECT `+bridgeCols+` `+bridgeFrom+` ORDER BY b.created_at, b.id`)
	if err != nil {
		return nil, err
	}
	list, err := pgx.CollectRows(rows, func(r pgx.CollectableRow) (*Bridge, error) { return scanBridge(r) })
	if err != nil {
		return nil, err
	}
	if err := s.decorateBridges(ctx, s.Pool, list); err != nil { // transport (components.go)
		return nil, err
	}
	if err := s.decorateLines(ctx, s.Pool, list); err != nil {
		return nil, err
	}
	return list, s.decorateBuiltin(ctx, s.Pool, list) // built-in bridges (builtin.go)
}

func (s *Store) liveBridge(id string) (*Bridge, error) {
	b := s.BridgeByID(id)
	if b == nil || b.deleted {
		return nil, herr.NotFoundf("no such bridge")
	}
	return b, nil
}

// OwnBridge returns a person's own bridge by id (not_found for anyone
// else's, §10.1).
func (s *Store) OwnBridge(ownerID, id string) (*Bridge, error) {
	b, err := s.liveBridge(id)
	if err != nil || b.OwnerID != ownerID {
		return nil, herr.NotFoundf("no such bridge")
	}
	return b, nil
}

// UpdateBridge changes a bridge. admin says an admin asks (allow_refused,
// owner); otherwise a change to reaches clears the approval. A change to
// what it reaches or carries, its name or its approval recomputes its
// conversations (conv.updated where they change). Pausing stops its token;
// it returns the device to disconnect then.
func (s *Store) UpdateBridge(ctx context.Context, id string, up BridgeUpdate, admin bool) (*Bridge, string, error) {
	b, err := s.liveBridge(id)
	if err != nil {
		return nil, "", err
	}
	if !admin && (up.AllowRefused != nil || up.Owner != nil || up.AllowCalls != nil) {
		return nil, "", herr.Forbiddenf("Only an admin approves a bridge's refused hosts or calls, or names its owner.")
	}
	var name, about *string
	var reaches, feats []string
	if up.Name != nil {
		n, err := cleanBridgeName(*up.Name)
		if err != nil {
			return nil, "", err
		}
		name = &n
	}
	if up.About != nil {
		a, err := cleanAbout(up.About)
		if err != nil {
			return nil, "", err
		}
		empty := ""
		if a == nil {
			a = &empty
		}
		about = a
	}
	if up.Reaches != nil {
		if reaches, err = cleanReaches(*up.Reaches); err != nil {
			return nil, "", err
		}
	}
	if up.Features != nil {
		if feats, err = cleanFeatures(*up.Features); err != nil {
			return nil, "", err
		}
	}
	var lines []byte
	if up.Lines != nil {
		if lines, err = cleanLines(*up.Lines); err != nil {
			return nil, "", err
		}
	}
	allow, calls := up.AllowRefused, up.AllowCalls
	if !admin && up.Reaches != nil && b.AllowCalls {
		f := false
		calls = &f
	}
	if !admin && up.Reaches != nil && b.AllowRefused {
		f := false // a new list of hosts needs approval again (§10.1)
		allow = &f
	}
	var owner *User
	if up.Owner != nil {
		if b.OwnerID != "" {
			return nil, "", herr.BadRequestf("this bridge already has an owner")
		}
		o, err := s.bridgeOwner(ctx, s.Pool, *up.Owner)
		if err != nil {
			return nil, "", err
		}
		owner = &o
	}
	// The token stops while the bridge is paused or waits for approval.
	err = s.retierBridge(ctx, b.ID, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, `UPDATE bridges SET name = COALESCE($2, name),
			about = CASE WHEN $3::text IS NULL THEN about WHEN $3 = '' THEN NULL ELSE $3 END,
			reaches = COALESCE($4, reaches), features = CASE WHEN $6 THEN $5 ELSE features END,
			disabled_at = CASE WHEN $7::bool IS NULL THEN disabled_at WHEN $7 THEN COALESCE(disabled_at, now()) ELSE NULL END,
			allow_refused = COALESCE($8, allow_refused), relays_household = COALESCE($9, relays_household),
			allow_calls = COALESCE($10, allow_calls), lines = COALESCE($11::jsonb, lines)
			WHERE id=$1`, b.ID, name, about, reaches, feats, up.Features != nil, up.Disabled, allow, up.RelaysHousehold, calls, lines); err != nil {
			return err
		}
		if name != nil {
			if _, err := tx.Exec(ctx, `UPDATE users SET display_name=$2 WHERE id=$1`, b.UserID, *name); err != nil {
				return err
			}
		}
		if owner != nil {
			if _, err := tx.Exec(ctx, `UPDATE bridges SET owner_id=$2, note=NULL WHERE id=$1`, b.ID, owner.ID); err != nil {
				if isUnique(err, "bridges_owner_net") {
					return herr.New(herr.ConflictUsername, "There is already a "+NetLabel(b.Net, b)+" bridge for "+owner.Addr+".")
				}
				return err
			}
			if _, err := tx.Exec(ctx, `UPDATE users SET localpart=$2 WHERE id=$1`, b.UserID, ids.BridgeUser(b.Net, owner.Addr)); err != nil {
				if isUnique(err, "") {
					return herr.New(herr.ConflictUsername, "There is already a "+NetLabel(b.Net, b)+" bridge for "+owner.Addr+".")
				}
				return err
			}
		}
		if up.Disabled != nil {
			// A paused bridge's token stops working: its own user is disabled.
			if _, err := tx.Exec(ctx, `UPDATE users SET disabled_at = CASE WHEN $2 THEN COALESCE(disabled_at, now()) ELSE NULL END WHERE id=$1`,
				b.UserID, *up.Disabled); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		return nil, "", err
	}
	nb := s.BridgeByID(b.ID)
	kill := ""
	if !nb.Usable() && b.Usable() {
		kill = b.DeviceID
	}
	return nb, kill, nil
}

// SetBridgeToken gives a bridge a new token (hash); the old one stops
// working. The device stays the same, so earlier messages keep their
// from.device. It returns the bridge (to disconnect the old sessions).
func (s *Store) SetBridgeToken(ctx context.Context, id string, tokenHash []byte) (*Bridge, error) {
	b, err := s.liveBridge(id)
	if err != nil {
		return nil, err
	}
	_, err = s.Pool.Exec(ctx, `UPDATE devices SET token_hash=$2, revoked_at=NULL WHERE id=$1`, b.DeviceID, tokenHash)
	return b, err
}

// DeleteBridge removes a bridge for good (spec §10.1): its bridged people
// leave its portals and its own user leaves every conversation (each with
// member.removed and, where the lock changes, conv.updated); messages
// already sent stay. Its own user is disabled and renamed *<net>/!<id>, so
// its owner can set up a new one. Bridged people stay: other bridges may
// share them. It returns the affected conversations.
func (s *Store) DeleteBridge(ctx context.Context, id string) (*Bridge, []string, error) {
	b, err := s.liveBridge(id)
	if err != nil {
		return nil, nil, err
	}
	var convs []string
	err = s.inTx(ctx, func(tx pgx.Tx) error {
		rows, err := tx.Query(ctx, `SELECT DISTINCT c.id FROM conversations c
			WHERE c.bridge_id = $1 OR EXISTS (SELECT 1 FROM members mb WHERE mb.conv_id = c.id AND mb.left_seq IS NULL AND mb.user_id = $2) ORDER BY c.id`, b.ID, b.UserID)
		if err != nil {
			return err
		}
		if convs, err = pgx.CollectRows(rows, pgx.RowTo[string]); err != nil {
			return err
		}
		before := make([]string, len(convs))
		for i, cid := range convs {
			if _, _, err := lockConv(ctx, tx, cid); err != nil {
				return err
			}
			if before[i], err = s.tierOf(ctx, tx, cid); err != nil {
				return err
			}
		}
		if _, err := tx.Exec(ctx, `UPDATE bridges SET deleted_at=now(), disabled_at=COALESCE(disabled_at, now()) WHERE id=$1`, b.ID); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `UPDATE users SET disabled_at=COALESCE(disabled_at, now()), localpart=$2 WHERE id=$1`,
			b.UserID, ids.BridgeUser(b.Net, "!"+b.ID)); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `UPDATE devices SET revoked_at=now() WHERE id=$1 AND revoked_at IS NULL`, b.DeviceID); err != nil {
			return err
		}
		if err := s.loadBridges(ctx, tx); err != nil {
			return err
		}
		for i, cid := range convs {
			fed, err := convFed(ctx, tx, cid)
			if err != nil {
				return err
			}
			// Its own user everywhere; bridged people in its portals.
			mrows, err := tx.Query(ctx, `SELECT mb.user_id, u.localpart FROM members mb JOIN users u ON u.id = mb.user_id
				JOIN conversations c ON c.id = mb.conv_id
				WHERE mb.conv_id=$1 AND mb.left_seq IS NULL AND (u.id = $2 OR (u.kind = 'bridged' AND c.bridge_id = $3)) ORDER BY u.localpart`,
				cid, b.UserID, b.ID)
			if err != nil {
				return err
			}
			type rm struct{ id, lp string }
			list, err := pgx.CollectRows(mrows, func(r pgx.CollectableRow) (rm, error) {
				var x rm
				return x, r.Scan(&x.id, &x.lp)
			})
			if err != nil {
				return err
			}
			for _, x := range list {
				a := s.addr(x.lp, fed)
				seq, err := appendEvent(ctx, tx, &cid, nil, "member.removed", memberChange{Addr: a, By: a})
				if err != nil {
					return err
				}
				if _, err := tx.Exec(ctx, `UPDATE members SET left_seq=$3 WHERE conv_id=$1 AND user_id=$2 AND left_seq IS NULL`, cid, x.id, seq); err != nil {
					return err
				}
			}
			if err := s.tierEvent(ctx, tx, cid, before[i]); err != nil {
				return err
			}
		}
		return nil
	})
	if rerr := s.ReloadBridges(ctx); err == nil {
		err = rerr
	}
	return b, convs, err
}

// retierBridge applies change to a bridge and writes conv.updated in every
// conversation of the bridge (its portals, and those with its own user)
// whose tier, features or lock changed. Lock order as in retierDomain.
func (s *Store) retierBridge(ctx context.Context, bridgeID string, change func(tx pgx.Tx) error) error {
	var updated []string
	err := s.inTx(ctx, func(tx pgx.Tx) error {
		rows, err := tx.Query(ctx, `SELECT c.id FROM conversations c
			WHERE c.bridge_id = $1 OR EXISTS (SELECT 1 FROM members mb JOIN bridges b ON b.user_id = mb.user_id
				WHERE mb.conv_id = c.id AND mb.left_seq IS NULL AND b.id = $1) ORDER BY c.id`, bridgeID)
		if err != nil {
			return err
		}
		convs, err := pgx.CollectRows(rows, pgx.RowTo[string])
		if err != nil {
			return err
		}
		before := make([]string, len(convs))
		for i, id := range convs {
			if _, _, err := lockConv(ctx, tx, id); err != nil {
				return err
			}
			if before[i], err = s.tierOf(ctx, tx, id); err != nil {
				return err
			}
		}
		if err := change(tx); err != nil {
			return err
		}
		if err := s.loadBridges(ctx, tx); err != nil {
			return err
		}
		updated = updated[:0]
		for i, id := range convs {
			after, err := s.tierOf(ctx, tx, id)
			if err != nil {
				return err
			}
			if after == before[i] {
				continue
			}
			if err := s.tierEvent(ctx, tx, id, before[i]); err != nil {
				return err
			}
			updated = append(updated, id)
		}
		return nil
	})
	if rerr := s.ReloadBridges(ctx); err == nil {
		err = rerr
	}
	if err == nil && len(updated) > 0 {
		if fn := s.convsUpdated.Load(); fn != nil && *fn != nil {
			(*fn)(updated)
		}
	}
	return err
}

// --- acting as someone (spec §10.2) ---

func errActAs(msg string) *herr.Error { return herr.New(herr.BridgeActAs, msg) }

// ActAsTarget resolves the HFCP-Act-As address for a bridge: its owner
// (person=true) or a bridged user of its network (person=false). Anything
// else is bridge.act_as. Where it may act is BridgeMayAct's question.
func (s *Store) ActAsTarget(ctx context.Context, b *Bridge, addr string) (User, bool, error) {
	var u User
	lp, ok := s.localpartOf(addr)
	if !ok {
		return u, false, errActAs("a bridge can act only as its owner and its network's people")
	}
	var kind string
	var disabled bool
	var known bool
	err := s.Pool.QueryRow(ctx, `SELECT id, localpart, display_name, avatar, kind, disabled_at IS NOT NULL,
			EXISTS (SELECT 1 FROM bridge_people WHERE bridge_id=$2 AND user_id=users.id)
		FROM users WHERE localpart=$1 AND domain IS NULL`, lp, b.ID).
		Scan(&u.ID, &u.Addr, &u.DisplayName, &u.Avatar, &kind, &disabled, &known)
	if errors.Is(err, pgx.ErrNoRows) || err == nil && kind == "bridged" && NetOf(u.Addr) == b.Net && !known {
		// Someone only another owner's bridge knows is as good as missing (§10.3).
		return User{}, false, errActAs("no such user on the bridge's network: " + lp)
	}
	if err != nil {
		return u, false, err
	}
	switch {
	case disabled:
	case kind == "bridged" && NetOf(u.Addr) == b.Net:
		return u, false, nil
	case kind == "person" && u.ID == b.OwnerID:
		return u, true, nil
	}
	return u, false, errActAs(lp + " is neither the bridge's owner nor someone on " + b.Net)
}

// BridgeMayInclude: a bridge may put this user in a conversation (create,
// add, remove): its owner, a bridged user of its network, or its own user.
func (s *Store) BridgeMayInclude(ctx context.Context, b *Bridge, addr string) error {
	if lp, ok := s.localpartOf(addr); ok && lp == b.User {
		return nil
	}
	if _, _, err := s.ActAsTarget(ctx, b, addr); err != nil {
		if e := herr.As(err); e != nil && e.Code == herr.BridgeActAs {
			return errActAs("a bridge can add and remove only its owner and people on " + b.Net + ": " + addr)
		}
		return err
	}
	return nil
}

// BridgeMayAct reports whether a bridge may act, as its owner (asOwner) or
// as one of its bridged users, in a conversation: one of its portals where
// its owner is a current member, unheld (acting as a bridged user, also
// held as a pending request: the stranger's messages go there, §10.4).
func (s *Store) BridgeMayAct(ctx context.Context, b *Bridge, convID string, asOwner bool) (bool, error) {
	var ok bool
	err := s.Pool.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM conversations c JOIN members om ON om.conv_id = c.id AND om.user_id = $3
		WHERE c.id = $1 AND c.bridge_id = $2 AND om.left_seq IS NULL AND (om.hold IS NULL OR (NOT $4 AND om.hold = 'request')))`,
		convID, b.ID, b.OwnerID, asOwner).Scan(&ok)
	return ok, err
}

// PortalBridge returns the bridge whose portal a conversation is ("" for none).
func (s *Store) PortalBridge(ctx context.Context, convID string) (string, error) {
	var id *string
	err := s.Pool.QueryRow(ctx, `SELECT bridge_id FROM conversations WHERE id=$1`, convID).Scan(&id)
	if errors.Is(err, pgx.ErrNoRows) || id == nil {
		return "", nil
	}
	return *id, err
}

// canView: the viewer may read the conversation now. A bridge's own user
// may read its portals while its owner is a current member, and the
// conversations it is in (§10.2); anyone else must be a current member.
func (s *Store) canView(ctx context.Context, q querier, viewerID, convID string) (bool, error) {
	if b := s.BridgeOfUser(viewerID); b != nil {
		return s.BridgeMayView(ctx, q, b, convID)
	}
	_, ok, err := memberRole(ctx, q, convID, viewerID)
	return ok, err
}

// BridgeMayView reports whether a bridge (as itself) may see a
// conversation now: one of its portals with its owner a current member
// (held only as a pending request), or one its own user is in.
func (s *Store) BridgeMayView(ctx context.Context, q querier, b *Bridge, convID string) (bool, error) {
	var ok bool
	err := q.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM conversations c JOIN members om ON om.conv_id = c.id AND om.user_id = $3
			WHERE c.id = $1 AND c.bridge_id = $2 AND om.left_seq IS NULL AND (om.hold IS NULL OR om.hold = 'request'))
		OR EXISTS (SELECT 1 FROM members WHERE conv_id = $1 AND user_id = $4 AND left_seq IS NULL)`,
		convID, b.ID, b.OwnerID, b.UserID).Scan(&ok)
	return ok, err
}

// --- bridged users (spec §10.3) ---

// BridgedUserInput is PUT /bridge/users/{addr}.
type BridgedUserInput struct {
	DisplayName string  `json:"display_name"`
	Avatar      *string `json:"avatar"`
	RemoteID    string  `json:"remote_id"`
	Remote      string  `json:"remote"`
}

const bridgedUserCols = `id, localpart, display_name, avatar, kind, bridge_id, remote`

func (s *Store) scanBridgedUser(r pgx.Row, viewerID string) (User, error) {
	var u User
	var kind string
	var bridgeID, remote *string
	err := r.Scan(&u.ID, &u.Addr, &u.DisplayName, &u.Avatar, &kind, &bridgeID, &remote)
	s.userKind(&u, kind, bridgeID, remote)
	u.AvatarURL = s.AvatarURL(u.Avatar, viewerID)
	return u, err
}

// bridgedAddr checks that addr is a bridged person of the bridge's network
// and returns it canonical, with the id part as sent (the default remote_id).
func bridgedAddr(b *Bridge, addr string) (string, string, error) {
	raw := strings.TrimSpace(addr)
	canon := ids.CanonBridged(raw)
	net, _, ok := ids.SplitBridged(canon)
	if !ok || net != b.Net {
		return "", "", herr.BadRequestf("a bridged user's address is " + b.Net + "/<id>: 1-200 characters after the slash, no whitespace or @")
	}
	_, rawID, _ := strings.Cut(raw, "/")
	return canon, strings.TrimPrefix(rawID, "@"), nil
}

// PutBridgedUser creates or updates a bridged person of the bridge's
// network. The person and their profile are shared by every bridge for that
// network; which remote_id means them is each bridge's own (§10.3). created
// says whether they are new to this bridge, whoever else knows them.
func (s *Store) PutBridgedUser(ctx context.Context, b *Bridge, addr string, in BridgedUserInput) (User, bool, error) {
	lp, rawID, err := bridgedAddr(b, addr)
	if err != nil {
		return User{}, false, err
	}
	name, err := cleanBridgeName(in.DisplayName)
	if err != nil {
		return User{}, false, herr.BadRequestf("display_name is 1-100 characters")
	}
	if in.RemoteID == "" {
		in.RemoteID = rawID
	}
	if len(in.RemoteID) > 255 || !utf8.ValidString(in.RemoteID) {
		return User{}, false, herr.BadRequestf("remote_id is 1-255 bytes")
	}
	remote := strings.TrimSpace(in.Remote)
	if utf8.RuneCountInString(remote) > 255 {
		return User{}, false, herr.BadRequestf("remote is at most 255 characters")
	}
	if in.Avatar != nil && *in.Avatar != "" {
		var ok bool
		if err := s.Pool.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM uploads up JOIN files f ON f.id = up.file_id
			WHERE up.file_id=$2 AND up.user_id=$1 AND f.mime IN ('image/jpeg','image/png','image/gif','image/webp'))`, b.UserID, *in.Avatar).Scan(&ok); err != nil {
			return User{}, false, err
		}
		if !ok {
			return User{}, false, herr.BadRequestf("avatar must be an image the bridge uploaded")
		}
	}
	created := false
	var u User
	put := func(tx pgx.Tx) error {
		created = false
		var id, kind string
		err := tx.QueryRow(ctx, `SELECT id, kind FROM users WHERE localpart=$1 AND domain IS NULL`, lp).Scan(&id, &kind)
		switch {
		case errors.Is(err, pgx.ErrNoRows):
			id = ids.New(ids.User)
			_, err = tx.Exec(ctx, `INSERT INTO users (id, localpart, display_name, password_hash, kind, bridge_id, remote, avatar)
				VALUES ($1, $2, $3, '!bridged', 'bridged', $4, $5, NULLIF($6, ''))`, id, lp, name, b.ID, remote, in.Avatar)
		case err != nil:
			return err
		case kind != "bridged":
			return herr.New(herr.ConflictUsername, "that address isn't a bridged person")
		default:
			// Shared by every bridge for the network: the last one wins, and
			// no event is written, so other owners' conversations don't change.
			_, err = tx.Exec(ctx, `UPDATE users SET display_name=$2, remote=$3,
				avatar = CASE WHEN $4::text IS NULL THEN avatar ELSE NULLIF($4, '') END WHERE id=$1`, id, name, remote, in.Avatar)
		}
		if err != nil {
			return err
		}
		err = tx.QueryRow(ctx, `INSERT INTO bridge_people (bridge_id, user_id, remote_id) VALUES ($1, $2, $3)
			ON CONFLICT (bridge_id, user_id) DO UPDATE SET remote_id = EXCLUDED.remote_id RETURNING xmax = 0`, b.ID, id, in.RemoteID).Scan(&created)
		if isUnique(err, "bridge_people_remote") {
			return herr.New(herr.ConflictUsername, "another person of this bridge has that remote_id")
		}
		if err != nil {
			return err
		}
		u, err = s.scanBridgedUser(tx.QueryRow(ctx, `SELECT `+bridgedUserCols+` FROM users WHERE id=$1`, id), b.UserID)
		return err
	}
	err = s.inTx(ctx, put)
	if isUnique(err, "users_localpart_key") {
		// Another bridge for the network created the same person between our
		// SELECT and INSERT (two owners in one Discord server, say). The row
		// exists now, so a second try updates it.
		err = s.inTx(ctx, put)
	}
	return u, created, err
}

// BridgedUser finds a person the bridge wrote down by address. Those only
// another owner's bridge knows are not_found (§10.3).
func (s *Store) BridgedUser(ctx context.Context, b *Bridge, addr string) (User, error) {
	lp, _, err := bridgedAddr(b, addr)
	if err != nil {
		return User{}, herr.NotFoundf("no such user")
	}
	u, err := s.scanBridgedUser(s.Pool.QueryRow(ctx, `SELECT `+bridgedUserCols+` FROM users WHERE localpart=$1 AND domain IS NULL AND kind='bridged'
		AND EXISTS (SELECT 1 FROM bridge_people WHERE bridge_id=$2 AND user_id=users.id)`, lp, b.ID), b.UserID)
	if errors.Is(err, pgx.ErrNoRows) {
		return u, herr.NotFoundf("no such user")
	}
	return u, err
}

// BridgedUserByRemote finds a person the bridge wrote down by the remote ID
// it gave them.
func (s *Store) BridgedUserByRemote(ctx context.Context, b *Bridge, remoteID string) (User, error) {
	u, err := s.scanBridgedUser(s.Pool.QueryRow(ctx, `SELECT `+bridgedUserCols+` FROM users
		WHERE id = (SELECT user_id FROM bridge_people WHERE bridge_id=$1 AND remote_id=$2)`, b.ID, remoteID), b.UserID)
	if errors.Is(err, pgx.ErrNoRows) {
		return u, herr.NotFoundf("no such user")
	}
	return u, err
}

// --- portals (spec §10.4) ---

// PortalInput is POST /bridge/conversations.
type PortalInput struct {
	Type     string   `json:"type"`
	Title    *string  `json:"title"`
	Members  []string `json:"members"`
	RemoteID string   `json:"remote_id"`
	// Owner, if given, must be the bridge's owner (it is implicit).
	Owner string `json:"owner"`
	// InvitedBy is the bridged user whose invitation the portal answers.
	// The owner's contact rules (§6.10) then decide: an ordinary portal, a
	// request held in their Requests, or reach.denied (§10.4).
	InvitedBy string `json:"invited_by"`
	// InvitedByNetwork: a gateway's own invitation (spec §14.13), from
	// someone on its network it doesn't name. The owner's rule for
	// strangers on that network decides, as for invited_by.
	InvitedByNetwork bool `json:"-"`
	// Open names the owner's waiting bridge.open request this portal
	// answers (§10.5): the owner asked, so their rules for strangers don't
	// apply. Not with invited_by.
	Open string `json:"open"`
}

// CreatePortal makes a conversation mirroring one of the owner's remote
// chats, owned by the bridge's owner. Asking again with the same remote_id
// returns the existing one (created=false). A direct portal pairs the owner
// with one bridged user; an existing direct conversation between them that
// isn't a portal yet becomes this one.
func (s *Store) CreatePortal(ctx context.Context, b *Bridge, in PortalInput) (*Conversation, bool, error) {
	if in.RemoteID == "" || len(in.RemoteID) > 255 || !utf8.ValidString(in.RemoteID) {
		return nil, false, herr.BadRequestf("remote_id is 1-255 bytes")
	}
	if c, err := s.PortalByRemote(ctx, b, in.RemoteID); err == nil {
		return c, false, nil
	} else if e := herr.As(err); e == nil || e.Code != herr.NotFound {
		return nil, false, err
	}
	title, err := cleanTitle(in.Title)
	if err != nil {
		return nil, false, err
	}
	if in.Type != "direct" && in.Type != "group" {
		return nil, false, herr.BadRequestf("type must be direct or group")
	}
	if in.Type == "direct" && title != nil {
		return nil, false, herr.BadRequestf("direct conversations have no title")
	}
	if b.Owner == nil {
		return nil, false, errActAs("this bridge has no owner")
	}
	ownerAddr := *b.Owner
	if in.Owner != "" {
		if lp, ok := s.localpartOf(in.Owner); !ok || lp != ownerAddr {
			return nil, false, errActAs("a portal's owner is the bridge's owner, " + ownerAddr)
		}
	}
	owner, person, err := s.ActAsTarget(ctx, b, ownerAddr)
	if err != nil || !person {
		return nil, false, errActAs("the bridge's owner can't be found")
	}
	others := map[string]User{}
	for _, a := range in.Members {
		u, _, err := s.ActAsTarget(ctx, b, a)
		if err != nil {
			return nil, false, errActAs("portal members are its owner and people on " + b.Net + ": " + a)
		}
		if u.ID != owner.ID {
			others[u.ID] = u
		}
	}
	inviter, err := s.portalInviter(ctx, b, in.InvitedBy, others)
	if err != nil {
		return nil, false, err
	}
	if in.Type == "direct" && len(others) != 1 {
		return nil, false, herr.BadRequestf("a direct portal pairs its owner with one bridged user")
	}
	convID := ids.New(ids.Conversation)
	err = s.inTx(ctx, func(tx pgx.Tx) error {
		var directKey *string
		if in.Type == "direct" {
			var other string
			for id := range others {
				other = id
			}
			pair := []string{owner.ID, other}
			sort.Strings(pair)
			k := pair[0] + "|" + pair[1]
			directKey = &k
			var existing string
			var portal, sharedTo *string
			err := tx.QueryRow(ctx, `SELECT id, bridge_id, shared_to FROM conversations WHERE direct_key=$1 FOR NO KEY UPDATE`, k).Scan(&existing, &portal, &sharedTo)
			if err == nil {
				if pb := s.BridgeByID(deref(portal)); portal != nil && sharedTo == nil && pb != nil && !pb.deleted {
					return herr.New(herr.ConflictTxn, "these two already have a direct portal with another remote_id")
				}
				// Adopt the existing direct conversation as the portal.
				before, err := s.tierOf(ctx, tx, existing)
				if err != nil {
					return err
				}
				if _, err := tx.Exec(ctx, `UPDATE conversations SET bridge_id=$2, remote_id=$3, shared_to=NULL WHERE id=$1`, existing, b.ID, in.RemoteID); err != nil {
					return err
				}
				if err := s.rejoin(ctx, tx, existing, other); err != nil { // it left with a bridge that was deleted
					return err
				}
				convID = existing
				return s.tierEvent(ctx, tx, existing, before)
			} else if !errors.Is(err, pgx.ErrNoRows) {
				return err
			}
		}
		if _, err := tx.Exec(ctx, `INSERT INTO conversations (id, type, title, direct_key, bridge_id, remote_id) VALUES ($1, $2, $3, $4, $5, $6)`,
			convID, in.Type, title, directKey, b.ID, in.RemoteID); err != nil {
			return err
		}
		if _, _, err := lockConv(ctx, tx, convID); err != nil {
			return err
		}
		// Members join at conv.created's seq; insert them first (seq 0) so
		// the snapshot in the event lists them, then set the real seq.
		otherRole := "member"
		if in.Type == "direct" {
			otherRole = "owner"
		}
		if _, err := tx.Exec(ctx, `INSERT INTO members (conv_id, user_id, role, joined_seq) VALUES ($1, $2, 'owner', 0)`, convID, owner.ID); err != nil {
			return err
		}
		order := make([]string, 0, len(others))
		for id := range others {
			order = append(order, id)
		}
		sort.Strings(order)
		for _, id := range order {
			if _, err := tx.Exec(ctx, `INSERT INTO members (conv_id, user_id, role, joined_seq) VALUES ($1, $2, $3, 0)`, convID, id, otherRole); err != nil {
				return err
			}
		}
		snap, err := s.convSnapshot(ctx, tx, convID)
		if err != nil {
			return err
		}
		seq, err := appendEvent(ctx, tx, &convID, nil, "conv.created", snap)
		if err != nil {
			return err
		}
		if _, err = tx.Exec(ctx, `UPDATE members SET joined_seq=$2 WHERE conv_id=$1 AND joined_seq=0`, convID, seq); err != nil {
			return err
		}
		// External links serve the household (spec §6.11): a portal's owner
		// is a local person, and a bridge never links two outsiders. (Checked
		// before a request holds the owner: they own it, pending their answer.)
		if err := s.checkRelay(ctx, tx, convID, true, "no such portal"); err != nil {
			return err
		}
		if done, err := s.holdChildPortal(ctx, tx, convID, owner.ID, order); err != nil || done && len(order) > 0 {
			return err
		}
		if inviter == "" && in.InvitedByNetwork {
			return s.holdNetworkInvite(ctx, tx, convID, owner.ID, b.Net)
		}
		return s.holdInvitedOwner(ctx, tx, convID, owner.ID, inviter)
	})
	if isUnique(err, "conversations_portal") {
		c, err := s.PortalByRemote(ctx, b, in.RemoteID)
		return c, false, err
	}
	if err != nil {
		return nil, false, err
	}
	c, err := s.portalView(ctx, b, convID)
	return c, true, err
}

// PortalByRemote finds the bridge's portal for a remote chat.
func (s *Store) PortalByRemote(ctx context.Context, b *Bridge, remoteID string) (*Conversation, error) {
	var id string
	err := s.Pool.QueryRow(ctx, `SELECT id FROM conversations WHERE bridge_id=$1 AND remote_id=$2`, b.ID, remoteID).Scan(&id)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, herr.NotFoundf("no such portal")
	}
	if err != nil {
		return nil, err
	}
	return s.portalView(ctx, b, id)
}

// SetPortalServers records the remote servers taking part in a portal of a
// federated network, and whether its remote chat is end-to-end encrypted
// (nil: not said), §10.4; a change emits conv.updated.
func (s *Store) SetPortalServers(ctx context.Context, b *Bridge, convID string, servers []string, encrypted *bool) (*Conversation, int64, error) {
	clean := []string{}
	seen := map[string]bool{}
	for _, srv := range servers {
		srv = strings.ToLower(strings.TrimSpace(srv))
		if !ValidDomain(srv) && !thirdparty.ValidHost(srv) {
			return nil, 0, herr.BadRequestf("bad server " + srv)
		}
		if !seen[srv] {
			seen[srv] = true
			clean = append(clean, srv)
		}
	}
	if len(clean) > 200 {
		return nil, 0, herr.BadRequestf("at most 200 servers")
	}
	sort.Strings(clean)
	var seq int64
	err := s.inTx(ctx, func(tx pgx.Tx) error {
		if _, _, err := lockConv(ctx, tx, convID); err != nil {
			return err
		}
		var portal *string
		var wasEncrypted *bool
		if err := tx.QueryRow(ctx, `SELECT bridge_id, bridge_encrypted FROM conversations WHERE id=$1`, convID).Scan(&portal, &wasEncrypted); err != nil {
			return err
		}
		if portal == nil || *portal != b.ID {
			return herr.NotFoundf("no such portal")
		}
		before, err := s.tierOf(ctx, tx, convID)
		if err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `UPDATE conversations SET bridge_servers=$2, bridge_encrypted=$3 WHERE id=$1`, convID, clean, encrypted); err != nil {
			return err
		}
		after, err := s.tierOf(ctx, tx, convID)
		if err != nil || (after == before && sameBool(wasEncrypted, encrypted)) {
			return err
		}
		c, err := s.convSnapshot(ctx, tx, convID)
		if err != nil {
			return err
		}
		seq, err = appendEvent(ctx, tx, &convID, nil, "conv.updated", c)
		return err
	})
	if err != nil {
		return nil, 0, err
	}
	c, err := s.GetConversation(ctx, b.UserID, convID)
	return c, seq, err
}

// --- messages (spec §10.4) ---

// MessageByRemote finds the message a remote one became, in a conversation
// the bridge can read.
func (s *Store) MessageByRemote(ctx context.Context, b *Bridge, convID, remoteID string) (*Message, error) {
	var id string
	err := s.Pool.QueryRow(ctx, `SELECT m.id FROM messages m WHERE m.conv_id=$2
		AND (m.origin->>'remote_id' = $3 OR m.id = (SELECT message_id FROM message_remotes WHERE bridge_id=$4 AND conv_id=$2 AND remote_id=$3))
		AND `+visibleMsg+` LIMIT 1`,
		b.UserID, convID, remoteID, b.ID).Scan(&id)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, herr.NotFoundf("no such message")
	}
	if err != nil {
		return nil, err
	}
	return s.Message(ctx, b.UserID, id)
}

// MessageStatus records a bridge's delivery report: msg.status {message,
// bridge, status, reason?} to the conversation. A "sent" report may name
// the remote message's ID (remoteID != ""), kept for GET /bridge/messages.
func (s *Store) MessageStatus(ctx context.Context, b *Bridge, msgID, status string, reason *string, remoteID string) (string, int64, error) {
	if status != "sent" && status != "failed" {
		return "", 0, herr.BadRequestf(`status is "sent" or "failed"`)
	}
	if remoteID != "" && (status != "sent" || len(remoteID) > 255 || !utf8.ValidString(remoteID)) {
		return "", 0, herr.BadRequestf(`remote_id is 1-255 bytes, with status "sent"`)
	}
	if reason != nil && utf8.RuneCountInString(*reason) > 500 {
		return "", 0, herr.BadRequestf("reason is at most 500 characters")
	}
	var ok bool
	var convID string
	if err := s.Pool.QueryRow(ctx, `SELECT m.conv_id, `+visibleMsg+` FROM messages m WHERE m.id=$2`, b.UserID, msgID).Scan(&convID, &ok); err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return "", 0, herr.NotFoundf("no such message")
		}
		return "", 0, err
	}
	if !ok {
		return "", 0, herr.NotFoundf("no such message")
	}
	var seq int64
	err := s.inTx(ctx, func(tx pgx.Tx) error {
		if _, _, err := lockConv(ctx, tx, convID); err != nil {
			return err
		}
		if err := s.setMessageRemote(ctx, tx, b, convID, msgID, remoteID); err != nil {
			return err
		}
		var undelivered *string
		if status == "failed" {
			undelivered = new(string)
			if reason != nil {
				undelivered = reason
			}
		}
		if _, err := tx.Exec(ctx, `UPDATE messages SET undelivered=$2 WHERE id=$1 AND NOT deleted`, msgID, undelivered); err != nil {
			return err
		}
		var err error
		seq, err = appendEvent(ctx, tx, &convID, nil, "msg.status", struct {
			Message string  `json:"message"`
			Bridge  string  `json:"bridge"`
			Status  string  `json:"status"`
			Reason  *string `json:"reason,omitempty"`
		}{msgID, b.ID, status, reason})
		return err
	})
	return convID, seq, err
}

// ImportItem is one message of POST /bridge/conversations/{id}/import.
type ImportItem struct {
	As string `json:"as"`
	SendInput
}

// ImportMessages backfills a portal (spec §10.4): past messages appended in
// order, at most 100 per call, only while the portal holds nothing but
// imported messages (conflict.import after that). They are numbered like
// any others, carry origin.imported, and are read for every member (no
// unread, and the API sends no push). A txn already used returns the
// original, so a retried import is safe.
func (s *Store) ImportMessages(ctx context.Context, b *Bridge, convID string, items []ImportItem) ([]*Message, []int64, error) {
	if len(items) == 0 || len(items) > 100 {
		return nil, nil, herr.BadRequestf("import 1 to 100 messages at a time")
	}
	type prepared struct {
		user User
		hash []byte
		id   string
		old  bool
	}
	ps := make([]prepared, len(items))
	for i := range items {
		it := &items[i]
		if it.Origin == nil || it.Origin.Net != b.Net {
			return nil, nil, herr.BadRequestf("each imported message needs origin with net " + b.Net)
		}
		it.Origin.Imported = true
		it.Persist = nil
		it.BridgeUser = b.UserID
		if err := it.Validate(); err != nil {
			return nil, nil, err
		}
		u, _, err := s.ActAsTarget(ctx, b, it.As)
		if err != nil {
			return nil, nil, err
		}
		ps[i] = prepared{user: u, hash: txnHash(convID, &it.SendInput), id: ids.New(ids.Message)}
	}
	var seqs []int64
	err := s.inTx(ctx, func(tx pgx.Tx) error {
		if _, _, err := lockConv(ctx, tx, convID); err != nil {
			return err
		}
		var portal *string
		if err := tx.QueryRow(ctx, `SELECT bridge_id FROM conversations WHERE id=$1`, convID).Scan(&portal); err != nil {
			return err
		}
		if portal == nil || *portal != b.ID {
			return herr.NotFoundf("no such portal")
		}
		var live bool
		if err := tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM messages WHERE conv_id=$1
			AND NOT coalesce((origin->>'imported')::boolean, false))`, convID).Scan(&live); err != nil {
			return err
		}
		if live {
			return herr.New(herr.ConflictImport, "this portal already has live messages; backfill is only possible before the first one")
		}
		for i := range items {
			var oldID, oldConv string
			var oldHash []byte
			err := tx.QueryRow(ctx, `SELECT id, conv_id, txn_hash FROM messages WHERE device_id=$1 AND txn=$2`, b.DeviceID, items[i].Txn).Scan(&oldID, &oldConv, &oldHash)
			if err == nil {
				if oldConv != convID || string(oldHash) != string(ps[i].hash) {
					return herr.New(herr.ConflictTxn, "txn "+items[i].Txn+" was already used for a different message")
				}
				ps[i].id, ps[i].old = oldID, true
				continue
			} else if !errors.Is(err, pgx.ErrNoRows) {
				return err
			}
			seq, _, err := s.sendTx(ctx, tx, ps[i].user, b.DeviceID, convID, &items[i].SendInput, ps[i].hash, ps[i].id)
			if err != nil {
				return err
			}
			seqs = append(seqs, seq)
		}
		// Imported messages are history, not news: nobody has them unread.
		_, err := tx.Exec(ctx, `UPDATE members mb SET read_n = c.last_n FROM conversations c
			WHERE c.id = mb.conv_id AND mb.conv_id=$1 AND mb.left_seq IS NULL AND mb.read_n < c.last_n`, convID)
		return err
	})
	if isUnique(err, "messages_origin_remote") {
		return nil, nil, herr.New(herr.ConflictTxn, "origin.remote_id was already used for another message in this conversation")
	}
	if err != nil {
		return nil, nil, err
	}
	want := make([]string, len(ps))
	for i, p := range ps {
		want[i] = p.id
	}
	ms, err := s.loadMessages(ctx, s.Pool, b.UserID, want)
	if err != nil {
		return nil, nil, err
	}
	out := make([]*Message, 0, len(ps))
	for _, p := range ps {
		if m := ms[p.id]; m != nil {
			out = append(out, m)
		}
	}
	return out, seqs, nil
}

// OriginJSON is a helper for tests and the API: an origin as stored.
func OriginJSON(o *Origin) json.RawMessage {
	if o == nil {
		return nil
	}
	b, _ := json.Marshal(o)
	return b
}

func sameBool(a, b *bool) bool { return (a == nil) == (b == nil) && (a == nil || *a == *b) }

// isMiddleman reports whether a reach's level is amber: the company sees
// metadata but not messages.
func isMiddleman(l *string) bool { return l != nil && *l == thirdparty.Middleman }

func deref(p *string) string {
	if p == nil {
		return ""
	}
	return *p
}
