// SPDX-License-Identifier: AGPL-3.0-or-later

package store

// Bots profile (spec §11). A bot is a user (kind "bot") driven by a program
// through one device and an hfcp_bot_ token. People make bots, members add
// them to conversations, and the bot reads only what concerns it unless it
// declares more (reads: "all"). It talks through the ordinary client API,
// plus commands, buttons, answers to interactions and incoming webhooks.
// The server never connects to a bot (§5.4): bots connect in.
//
// Visibility lives in the shared predicates: visibleMsg and lockMessage add
// botReads, and EventsAfter uses visibleEventBot for a bot's feed. Bots see
// history as "joined" whatever the setting (§11.2).

import (
	"context"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"math"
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

// botReads narrows visibleMsg for a bot that reads only mentions ($1 the
// viewer, m the message): in a group it reads its own messages and those
// sent to it (a mention, or a reply to it, decided when sent: to_bots); in a
// direct conversation, everything. People and bridges aren't in bots, so
// for them this is true (an InitPlan evaluated once per query).
const botReads = `(NOT EXISTS (SELECT 1 FROM bots vbt WHERE vbt.user_id = $1 AND vbt.reads = 'mentions')
	OR m.sender_id = $1 OR $1 = ANY(m.to_bots)
	OR EXISTS (SELECT 1 FROM conversations vdc WHERE vdc.id = m.conv_id AND vdc.type = 'direct'))`

// visibleEventBot is visibleEvent for a bot's feed (spec §11.2): only while
// it is a member (bots are never a bridge's range or a portal's bridge);
// conversation, membership and command events; messages as botReads; and
// reactions only to its own messages, unless it reads everything or the
// conversation is a direct one with it. Interactions are user-scoped events
// to the bot (e.user_id).
const visibleEventBot = `(e.user_id = $1 OR (e.user_id IS NULL AND EXISTS (SELECT 1 FROM members mb
	WHERE mb.conv_id = e.conv_id AND mb.user_id = $1 AND mb.hold IS NULL
	  AND e.seq >= mb.joined_seq AND (mb.left_seq IS NULL OR e.seq <= mb.left_seq))
	AND (EXISTS (SELECT 1 FROM bots vbt WHERE vbt.user_id = $1 AND vbt.reads = 'all')
	  OR EXISTS (SELECT 1 FROM conversations vdc WHERE vdc.id = e.conv_id AND vdc.type = 'direct')
	  OR e.type IN ('conv.created', 'conv.updated', 'member.added', 'member.removed', 'commands.updated')
	  OR (e.type IN ('msg.new', 'msg.edited', 'msg.deleted') AND EXISTS (SELECT 1 FROM messages bm
	        WHERE bm.id = e.data->>'id' AND (bm.sender_id = $1 OR $1 = ANY(bm.to_bots))))
	  OR (e.type IN ('reaction.added', 'reaction.removed') AND EXISTS (SELECT 1 FROM messages bm
	        WHERE bm.id = e.data->>'message' AND bm.sender_id = $1)))))`

// Bot is a bot as its owner and admins see it (GET /bots, /admin/bots): its
// User (kind "bot", with bot {owner, about, public, reads, reaches}) plus
// its state.
type Bot struct {
	User
	Disabled     bool `json:"disabled"`
	AllowRefused bool `json:"allow_refused"`
	// NeedsApproval: it reaches a refused host and no admin has set
	// allow_refused, so it can't join conversations (spec §11.1).
	NeedsApproval bool      `json:"needs_approval"`
	Deleted       bool      `json:"deleted,omitempty"`
	Commands      []Command `json:"commands"`
	CreatedAt     time.Time `json:"created_at"`
	// Left lists the conversations a change made it leave.
	Left []LeftConv `json:"left,omitempty"`

	OwnerID  string `json:"-"`
	DeviceID string `json:"-"`
	ownerOff bool   // the owner's account is disabled, or may have none (limits.go)
}

// Info is the bot's description (spec §6.1).
func (b *Bot) Info() *BotInfo { return b.User.Bot }

func (b *Bot) refusedHost() *Reach {
	for i, r := range b.User.Bot.Reaches {
		if r.Action != nil && *r.Action == string(thirdparty.Refuse) {
			return &b.User.Bot.Reaches[i]
		}
	}
	return nil
}

// Blocked: it may not be in conversations (it reaches a refused host
// without an admin's approval).
func (b *Bot) Blocked() bool { return b.refusedHost() != nil && !b.AllowRefused }

// Command is one of a bot's commands (spec §11.5, schemas/bot-command.schema.json).
type Command struct {
	Name        string          `json:"name"`
	Description string          `json:"description"`
	Options     []CommandOption `json:"options"`
}

// CommandOption is one option of a command.
type CommandOption struct {
	Name        string   `json:"name"`
	Description string   `json:"description"`
	Type        string   `json:"type"` // text | integer | number | boolean | user
	Required    bool     `json:"required,omitempty"`
	Choices     []Choice `json:"choices,omitempty"`
}

// Choice limits an option to listed values.
type Choice struct {
	Label string `json:"label"`
	Value any    `json:"value"`
}

// Action is a button on a bot's message (spec §11.6).
type Action struct {
	ID    string `json:"id"`
	Label string `json:"label"`
	Style string `json:"style,omitempty"` // default | primary | danger
}

// InteractionRef is on a bot's answer: what it answers (spec §11.7).
type InteractionRef struct {
	ID      string `json:"id"`
	By      string `json:"by"`
	Command string `json:"command,omitempty"`
}

// ConvBot is a bot as a conversation lists it, for the lock sheet (§11.8).
type ConvBot struct {
	Addr    string  `json:"addr"`
	Name    string  `json:"name"`
	Owner   string  `json:"owner"`
	Reads   string  `json:"reads"`
	Reaches []Reach `json:"reaches"`
}

type botReg struct {
	byUser   map[string]*Bot // user id -> bot (deleted ones left out)
	byLP     map[string]*Bot
	mentions bool // some bot reads only mentions (so sends compute to_bots)
}

const botCols = `b.user_id, u.localpart, u.display_name, u.avatar, o.localpart, b.owner_id, b.device_id, b.about, b.public, b.reads,
	b.reaches, b.commands, b.allow_refused, b.created_at, b.disabled_at IS NOT NULL, b.deleted_at IS NOT NULL, o.disabled_at IS NOT NULL OR o.limits->>'links' IS NOT NULL`

const botFrom = `FROM bots b JOIN users u ON u.id = b.user_id JOIN users o ON o.id = b.owner_id`

func scanBot(r pgx.Row) (*Bot, error) {
	b := &Bot{}
	info := &BotInfo{}
	var reaches []string
	var cmds []byte
	if err := r.Scan(&b.ID, &b.Addr, &b.DisplayName, &b.Avatar, &info.Owner, &b.OwnerID, &b.DeviceID, &info.About, &info.Public, &info.Reads,
		&reaches, &cmds, &b.AllowRefused, &b.CreatedAt, &b.Disabled, &b.Deleted, &b.ownerOff); err != nil {
		return nil, err
	}
	b.CreatedAt = b.CreatedAt.UTC()
	info.Reaches = reachesOf(reaches)
	b.Kind, b.User.Bot = "bot", info
	if err := json.Unmarshal(cmds, &b.Commands); err != nil {
		return nil, err
	}
	if b.Commands == nil {
		b.Commands = []Command{}
	}
	b.NeedsApproval = b.Blocked()
	b.Disabled = b.Disabled || b.Deleted
	return b, nil
}

// loadBots reads every bot into the in-memory registry: bots are few, and
// conversations' locks and feeds consult it on every read.
func (s *Store) loadBots(ctx context.Context, q querier) error {
	rows, err := q.Query(ctx, `SELECT `+botCols+` `+botFrom+` WHERE b.deleted_at IS NULL`)
	if err != nil {
		return err
	}
	list, err := pgx.CollectRows(rows, func(r pgx.CollectableRow) (*Bot, error) { return scanBot(r) })
	if err != nil {
		return err
	}
	reg := &botReg{byUser: map[string]*Bot{}, byLP: map[string]*Bot{}}
	for _, b := range list {
		reg.byUser[b.ID] = b
		reg.byLP[b.Addr] = b
		if b.User.Bot.Reads == ReadsMentions {
			reg.mentions = true
		}
	}
	s.bots.Store(reg)
	return nil
}

// ReloadBots refreshes the registry from the database.
func (s *Store) ReloadBots(ctx context.Context) error { return s.loadBots(ctx, s.Pool) }

// BotOf returns the bot with this user id (not deleted), or nil.
func (s *Store) BotOf(userID string) *Bot {
	if r := s.bots.Load(); r != nil {
		return r.byUser[userID]
	}
	return nil
}

func (s *Store) botByLP(lp string) *Bot {
	if r := s.bots.Load(); r != nil {
		return r.byLP[lp]
	}
	return nil
}

// live: the bot can act and be used.
func (b *Bot) live() bool { return b != nil && !b.Disabled && !b.ownerOff && !b.Blocked() }

// botInfo is the description userKind adds to a bot's User.
func (s *Store) botInfo(userID string) *BotInfo {
	if b := s.BotOf(userID); b != nil {
		return b.User.Bot
	}
	return nil
}

// forViewer is a copy with the avatar signed for the viewer.
func (s *Store) botForViewer(b *Bot, viewerID string) *Bot {
	c := *b
	c.AvatarURL = s.AvatarURL(c.Avatar, viewerID)
	return &c
}

// What bots read (spec §11.2).
const (
	ReadsMentions = "mentions"
	ReadsAll      = "all"
)

// --- the lock (spec §11.8) ---

// botParty is a bot in a conversation's lock: local with no reaches (it
// runs at home and talks to nothing else), platform when it reaches any
// host, middleman through a warned host that only sees metadata, and
// compromised when a host is refused or decrypts (a warned host without a
// level fails closed), the same classification as a bridge's reaches.
func botParty(b *Bot) Party {
	info := b.User.Bot
	p := Party{Kind: "bot", Name: b.DisplayName, Level: LevelLocal,
		Why: b.DisplayName + " is a bot run by " + info.Owner + ". Its owner says it sends what it reads nowhere else."}
	if len(info.Reaches) == 0 {
		return p
	}
	p.Level, p.Host = LevelPlatform, info.Reaches[0].Host
	hosts := make([]string, len(info.Reaches))
	for i, r := range info.Reaches {
		hosts[i] = r.Host
	}
	p.Why = b.DisplayName + " is a bot run by " + info.Owner + ". Its owner says it sends what it reads to " + strings.Join(hosts, ", ") + "; the server can't check that."
	var refused, decrypting, warned *Reach
	for i, r := range info.Reaches {
		if r.Action == nil {
			continue
		}
		switch {
		case *r.Action == string(thirdparty.Refuse):
			if refused == nil {
				refused = &info.Reaches[i]
			}
		case r.Level == nil || *r.Level != thirdparty.Middleman:
			if decrypting == nil {
				decrypting = &info.Reaches[i]
			}
		default:
			if warned == nil {
				warned = &info.Reaches[i]
			}
		}
	}
	switch {
	case refused != nil:
		p.Level, p.Host = LevelCompromised, refused.Host
		p.Why = b.DisplayName + " sends what it reads to " + refused.Host + ", a refused third party (" + *refused.Category + "). An admin allowed it."
	case decrypting != nil:
		p.Level, p.Host = LevelCompromised, decrypting.Host
		p.Why = b.DisplayName + " sends what it reads to " + decrypting.Host + " (" + *decrypting.Category + "), which decrypts the traffic and can read it."
	case warned != nil:
		p.Level, p.Host = LevelMiddleman, warned.Host
		p.Why = b.DisplayName + " sends what it reads through " + warned.Host + " (" + *warned.Category + "), which sees who talks and when."
	}
	return p
}

// addBots puts the conversation's bots in its lock and its bots list
// (spec §11.8). Bots don't change the tier or narrow features: they are
// users of this server. Called from convTier after the other parties.
func (s *Store) addBots(c *Conversation) {
	c.Bots = nil
	for _, m := range c.Members {
		if m.Kind != "bot" || m.bridgeID != "" {
			continue
		}
		lp := m.Addr
		if s.Domain != "" {
			lp = strings.TrimSuffix(lp, "@"+s.Domain)
		}
		b := s.botByLP(lp)
		if b == nil {
			continue
		}
		info := b.User.Bot
		c.Bots = append(c.Bots, ConvBot{Addr: m.Addr, Name: b.DisplayName, Owner: s.addr(info.Owner, c.Federation), Reads: info.Reads, Reaches: info.Reaches})
		p := botParty(b)
		c.Security.Parties = append(c.Security.Parties, p)
		c.Security.Level = Worse(c.Security.Level, p.Level)
	}
}

// --- creating and managing (spec §11.1) ---

// BotInput is POST /bots.
type BotInput struct {
	Username    string   `json:"username"`
	DisplayName string   `json:"display_name"`
	About       *string  `json:"about"`
	Public      *bool    `json:"public"`
	Reads       *string  `json:"reads"`
	Reaches     []string `json:"reaches"`
}

// BotUpdate is PATCH /bots/{addr}. Nil fields are unchanged.
type BotUpdate struct {
	DisplayName *string   `json:"display_name"`
	Avatar      *string   `json:"avatar"` // a file id, or "" to remove (null in JSON is "unchanged")
	About       *string   `json:"about"`
	Public      *bool     `json:"public"`
	Reads       *string   `json:"reads"`
	Reaches     *[]string `json:"reaches"`
}

// AdminBotUpdate is PATCH /admin/bots/{addr}.
type AdminBotUpdate struct {
	Disabled     *bool `json:"disabled"`
	AllowRefused *bool `json:"allow_refused"`
}

// MaxBotsPerOwner bounds how many bots one person keeps.
const MaxBotsPerOwner = 25

func cleanReads(r *string) (string, error) {
	if r == nil {
		return ReadsMentions, nil
	}
	if *r != ReadsMentions && *r != ReadsAll {
		return "", herr.BadRequestf(`reads is "mentions" or "all"`)
	}
	return *r, nil
}

// CreateBot makes a bot owned by a person on this server: its user (kind
// bot, no password) and one device whose token hash is given. Who may make
// bots is the bots setting (everyone, admins, off).
func (s *Store) CreateBot(ctx context.Context, owner User, in BotInput, tokenHash []byte) (*Bot, error) {
	if err := s.mayLink(ctx, owner.ID); err != nil { // a child's account (spec §6.13)
		return nil, err
	}
	switch s.Settings().Bots {
	case "off":
		return nil, herr.Forbiddenf("this server doesn't allow new bots")
	case "admins":
		if ok, err := s.IsAdmin(ctx, owner.ID); err != nil {
			return nil, err
		} else if !ok {
			return nil, herr.Forbiddenf("only admins can make bots on this server")
		}
	}
	var kind string
	var dom *string
	if err := s.Pool.QueryRow(ctx, `SELECT kind, domain FROM users WHERE id=$1`, owner.ID).Scan(&kind, &dom); err != nil {
		return nil, err
	}
	if kind != "person" || dom != nil {
		return nil, herr.Forbiddenf("only people on this server can make bots")
	}
	lp := strings.ToLower(strings.TrimSpace(in.Username))
	if !ids.ValidUsername(lp) {
		return nil, herr.BadRequestf("usernames are 1-64 characters: a-z, 0-9, dot, underscore, hyphen, and not only dots")
	}
	name, err := cleanBridgeName(in.DisplayName)
	if err != nil {
		return nil, herr.BadRequestf("display_name is 1-100 characters")
	}
	about, err := cleanAbout(in.About)
	if err != nil {
		return nil, err
	}
	reads, err := cleanReads(in.Reads)
	if err != nil {
		return nil, err
	}
	reaches, err := cleanReaches(in.Reaches)
	if err != nil {
		return nil, err
	}
	public := in.Public != nil && *in.Public
	var id string
	err = s.inTx(ctx, func(tx pgx.Tx) error {
		// The account-creation lock: one bot count per owner at a time.
		if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock(7262002)`); err != nil {
			return err
		}
		var n int
		if err := tx.QueryRow(ctx, `SELECT count(*) FROM bots WHERE owner_id=$1 AND deleted_at IS NULL`, owner.ID).Scan(&n); err != nil {
			return err
		}
		if n >= MaxBotsPerOwner {
			return herr.Forbiddenf("one person can keep at most 25 bots")
		}
		id = ids.New(ids.User)
		_, err := tx.Exec(ctx, `INSERT INTO users (id, localpart, display_name, password_hash, kind) VALUES ($1, $2, $3, '!bot', 'bot')`, id, lp, name)
		if isUnique(err, "users_localpart_key") {
			return herr.New(herr.ConflictUsername, "that username is taken")
		}
		if err != nil {
			return err
		}
		dev := ids.New(ids.Device)
		if _, err := tx.Exec(ctx, `INSERT INTO devices (id, user_id, name, token_hash) VALUES ($1, $2, $3, $4)`, dev, id, "bot: "+name, tokenHash); err != nil {
			return err
		}
		_, err = tx.Exec(ctx, `INSERT INTO bots (user_id, owner_id, device_id, about, public, reads, reaches) VALUES ($1, $2, $3, $4, $5, $6, $7)`,
			id, owner.ID, dev, about, public, reads, reaches)
		return err
	})
	if err != nil {
		return nil, err
	}
	if err := s.ReloadBots(ctx); err != nil {
		return nil, err
	}
	return s.botForViewer(s.BotOf(id), owner.ID), nil
}

// MyBots lists a person's bots, oldest first.
func (s *Store) MyBots(ownerID string) []*Bot {
	out := []*Bot{}
	if r := s.bots.Load(); r != nil {
		for _, b := range r.byUser {
			if b.OwnerID == ownerID {
				out = append(out, s.botForViewer(b, ownerID))
			}
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ID < out[j].ID })
	return out
}

// AdminBots lists every bot, deleted ones included (their usernames stay taken).
func (s *Store) AdminBots(ctx context.Context, viewerID string) ([]*Bot, error) {
	rows, err := s.Pool.Query(ctx, `SELECT `+botCols+` `+botFrom+` ORDER BY b.created_at, b.user_id`)
	if err != nil {
		return nil, err
	}
	list, err := pgx.CollectRows(rows, func(r pgx.CollectableRow) (*Bot, error) { return scanBot(r) })
	for _, b := range list {
		b.AvatarURL = s.AvatarURL(b.Avatar, viewerID)
	}
	if list == nil {
		list = []*Bot{}
	}
	return list, err
}

// BotByAddr finds a live bot by address (bare, or qualified with this domain).
func (s *Store) BotByAddr(addr string) (*Bot, error) {
	lp, ok := s.localpartOf(addr)
	if !ok {
		return nil, herr.NotFoundf("no such bot")
	}
	b := s.botByLP(lp)
	if b == nil {
		return nil, herr.NotFoundf("no such bot")
	}
	return b, nil
}

// OwnedBot finds one of the owner's bots (not_found for anyone else's, so
// bots' existence isn't revealed beyond what GET /users shows).
func (s *Store) OwnedBot(ownerID, addr string) (*Bot, error) {
	b, err := s.BotByAddr(addr)
	if err != nil || b.OwnerID != ownerID {
		return nil, herr.NotFoundf("no such bot")
	}
	return b, nil
}

// BotChange is what changing a bot did: the bot as it is now and the
// conversations that got events (to wake), with the bot's own user.
type BotChange struct {
	Bot   *Bot
	Convs []string
	Kill  bool // its sessions must end (disabled, deleted or a new token)
}

// changeBot applies change to a bot and keeps its conversations right, in
// one transaction: conversation rows locked in id order, then the change,
// then events. When the bot may no longer be in conversations (deleted, or
// it reaches a refused host without approval) it leaves each of them with
// member.removed; otherwise conv.updated goes where the lock changed.
func (s *Store) changeBot(ctx context.Context, b *Bot, change func(tx pgx.Tx) error, deleting bool) (*BotChange, error) {
	res := &BotChange{}
	var left []LeftConv
	err := s.inTx(ctx, func(tx pgx.Tx) error {
		rows, err := tx.Query(ctx, `SELECT conv_id FROM members WHERE user_id=$1 AND left_seq IS NULL ORDER BY conv_id`, b.ID)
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
		if err := s.loadBots(ctx, tx); err != nil {
			return err
		}
		now := s.BotOf(b.ID)
		leave := deleting || now == nil || now.Blocked()
		res.Convs, left = nil, nil
		for i, cid := range convs {
			if leave {
				var fed string
				var title *string
				if err := tx.QueryRow(ctx, `SELECT federation, title FROM conversations WHERE id=$1`, cid).Scan(&fed, &title); err != nil {
					return err
				}
				a := s.addr(b.Addr, fed)
				seq, err := appendEvent(ctx, tx, &cid, nil, "member.removed", memberChange{Addr: a, By: a})
				if err != nil {
					return err
				}
				if _, err := tx.Exec(ctx, `UPDATE members SET left_seq=$3 WHERE conv_id=$1 AND user_id=$2 AND left_seq IS NULL`, cid, b.ID, seq); err != nil {
					return err
				}
				if _, err := tx.Exec(ctx, `DELETE FROM bot_webhooks WHERE conv_id=$1 AND bot_id=$2`, cid, b.ID); err != nil {
					return err
				}
				left = append(left, LeftConv{ID: cid, Title: title})
				res.Convs = append(res.Convs, cid)
				if err := s.tierEvent(ctx, tx, cid, before[i]); err != nil {
					return err
				}
				continue
			}
			after, err := s.tierOf(ctx, tx, cid)
			if err != nil {
				return err
			}
			if after != before[i] {
				if err := s.tierEvent(ctx, tx, cid, before[i]); err != nil {
					return err
				}
				res.Convs = append(res.Convs, cid)
			}
		}
		return nil
	})
	if rerr := s.ReloadBots(ctx); err == nil {
		err = rerr
	}
	if err != nil {
		return nil, err
	}
	if now := s.BotOf(b.ID); now != nil {
		res.Bot = now
	} else {
		cp := *b
		cp.Deleted, cp.Disabled = true, true
		res.Bot = &cp
	}
	res.Bot = s.botForViewer(res.Bot, "")
	res.Bot.Left = left
	return res, s.SettleChildren(ctx) // a bot that now reaches other hosts is someone new to a child
}

// UpdateBot changes one of the owner's bots. reads can change only while
// the bot is in no group, so nobody finds that a bot they added now reads
// more (§11.2). A change to its name or reaches recomputes its
// conversations' locks; reaching a refused host without an admin's
// approval makes it leave them.
func (s *Store) UpdateBot(ctx context.Context, owner User, addr string, up BotUpdate) (*BotChange, error) {
	b, err := s.OwnedBot(owner.ID, addr)
	if err != nil {
		return nil, err
	}
	var name, about, reads, avatar *string
	var reaches []string
	if up.DisplayName != nil {
		n, err := cleanBridgeName(*up.DisplayName)
		if err != nil {
			return nil, herr.BadRequestf("display_name is 1-100 characters")
		}
		name = &n
	}
	if up.About != nil {
		a, err := cleanAbout(up.About)
		if err != nil {
			return nil, err
		}
		empty := ""
		if a == nil {
			a = &empty
		}
		about = a
	}
	if up.Reads != nil {
		r, err := cleanReads(up.Reads)
		if err != nil {
			return nil, err
		}
		reads = &r
	}
	if up.Reaches != nil {
		if reaches, err = cleanReaches(*up.Reaches); err != nil {
			return nil, err
		}
	}
	if up.Avatar != nil && *up.Avatar != "" {
		var ok bool
		if err := s.Pool.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM uploads up JOIN files f ON f.id = up.file_id
			WHERE up.file_id=$1 AND up.user_id IN ($2, $3) AND f.mime IN ('image/jpeg','image/png','image/gif','image/webp'))`,
			*up.Avatar, owner.ID, b.ID).Scan(&ok); err != nil {
			return nil, err
		}
		if !ok {
			return nil, herr.BadRequestf("avatar must be an image you or the bot uploaded")
		}
	}
	avatar = up.Avatar
	return s.changeBot(ctx, b, func(tx pgx.Tx) error {
		// Lock the bot's row before reading its groups: AddMember locks it
		// too (checkBotJoin), so the two can't both go ahead.
		if err := lockBotRow(ctx, tx, b.ID); err != nil {
			return err
		}
		if reads != nil && *reads != b.User.Bot.Reads {
			var inGroup bool
			if err := tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM members mb JOIN conversations c ON c.id = mb.conv_id
				WHERE mb.user_id=$1 AND mb.left_seq IS NULL AND c.type = 'group')`, b.ID).Scan(&inGroup); err != nil {
				return err
			}
			if inGroup {
				return herr.Forbiddenf("a bot's reads can change only while it is in no group")
			}
		}
		if _, err := tx.Exec(ctx, `UPDATE bots SET about = CASE WHEN $2::text IS NULL THEN about WHEN $2 = '' THEN NULL ELSE $2 END,
			public = COALESCE($3, public), reads = COALESCE($4, reads), reaches = COALESCE($5, reaches) WHERE user_id=$1`,
			b.ID, about, up.Public, reads, reaches); err != nil {
			return err
		}
		_, err := tx.Exec(ctx, `UPDATE users SET display_name = COALESCE($2, display_name),
			avatar = CASE WHEN $3::text IS NULL THEN avatar ELSE NULLIF($3, '') END WHERE id=$1`, b.ID, name, avatar)
		return err
	}, false)
}

// SetBotToken gives a bot a new token (hash); the old one stops working. The
// device stays, so earlier messages keep their from.device.
func (s *Store) SetBotToken(ctx context.Context, owner User, addr string, tokenHash []byte) (*Bot, error) {
	b, err := s.OwnedBot(owner.ID, addr)
	if err != nil {
		return nil, err
	}
	_, err = s.Pool.Exec(ctx, `UPDATE devices SET token_hash=$2, revoked_at=NULL WHERE id=$1`, b.DeviceID, tokenHash)
	return s.botForViewer(b, owner.ID), err
}

// DeleteBot removes a bot for good: it leaves every conversation (its
// messages stay under its name), its token, commands and webhooks go, and
// its username stays taken.
func (s *Store) DeleteBot(ctx context.Context, owner User, addr string) (*BotChange, error) {
	b, err := s.OwnedBot(owner.ID, addr)
	if err != nil {
		return nil, err
	}
	res, err := s.changeBot(ctx, b, func(tx pgx.Tx) error {
		for _, q := range []string{
			`UPDATE bots SET deleted_at=now(), disabled_at=COALESCE(disabled_at, now()), commands='[]' WHERE user_id=$1`,
			`UPDATE users SET disabled_at=COALESCE(disabled_at, now()) WHERE id=$1`,
			`UPDATE devices SET revoked_at=now() WHERE user_id=$1 AND revoked_at IS NULL`,
			`DELETE FROM bot_webhooks WHERE bot_id=$1`,
		} {
			if _, err := tx.Exec(ctx, q, b.ID); err != nil {
				return err
			}
		}
		return nil
	}, true)
	if res != nil {
		res.Kill = true
	}
	return res, err
}

// AdminUpdateBot is an admin's control (spec §11.1): disabled stops its
// token (it stays in its conversations, silent); allow_refused lets a bot
// that reaches a refused host join conversations, and taking it back makes
// such a bot leave them.
func (s *Store) AdminUpdateBot(ctx context.Context, addr string, up AdminBotUpdate) (*BotChange, error) {
	b, err := s.BotByAddr(addr)
	if err != nil {
		return nil, err
	}
	res, err := s.changeBot(ctx, b, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, `UPDATE bots SET allow_refused = COALESCE($2, allow_refused),
			disabled_at = CASE WHEN $3::bool IS NULL THEN disabled_at WHEN $3 THEN COALESCE(disabled_at, now()) ELSE NULL END
			WHERE user_id=$1`, b.ID, up.AllowRefused, up.Disabled); err != nil {
			return err
		}
		if up.Disabled != nil {
			_, err := tx.Exec(ctx, `UPDATE users SET disabled_at = CASE WHEN $2 THEN COALESCE(disabled_at, now()) ELSE NULL END WHERE id=$1`, b.ID, *up.Disabled)
			return err
		}
		return nil
	}, false)
	if res != nil && up.Disabled != nil && *up.Disabled {
		res.Kill = true
	}
	return res, err
}

// --- joining (spec §11.3) ---

func errBot(msg string) *herr.Error { return herr.New(herr.BotNotAllowed, msg) }

// checkBotJoin: adder may put this user, if it is a bot, into a
// conversation. The bot must be enabled and, if it reaches a refused host,
// approved; private bots only by their owner; and into an existing group
// only by one of its owners (a bot can take what it reads elsewhere).
func (s *Store) checkBotJoin(ctx context.Context, q querier, convID, adderID, userID string) error {
	// The bot's row, after the conversation's and before event_seq (the
	// lock order): UpdateBot takes it too, so a change of reads and a join
	// never overlap (a bot reads:"all" in a group whose members saw
	// "mentions").
	if err := lockBotRow(ctx, q, userID); err != nil {
		return err
	}
	b := s.BotOf(userID)
	if b == nil {
		var gone bool // a deleted bot: its user stays, but it joins nothing
		if err := q.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM bots WHERE user_id=$1)`, userID).Scan(&gone); err != nil || !gone {
			return err
		}
		return errBot("that bot was deleted")
	}
	if s.BotOf(adderID) != nil {
		return errBot("bots can't add bots")
	}
	if !b.User.Bot.Public && b.OwnerID != adderID {
		return errBot("only its owner can add that bot") // no name: it is the owner's business
	}
	switch {
	case b.Disabled:
		return errBot(b.DisplayName + " is disabled by an admin")
	case b.ownerOff:
		return errBot(b.DisplayName + " is off: its owner's account is disabled or can't have bots")
	case b.Blocked():
		r := b.refusedHost()
		return errBot(b.DisplayName + " sends what it reads to " + r.Host + ", a refused third party; an admin must approve it before it can join conversations")
	}
	if convID != "" {
		role, ok, err := memberRole(ctx, q, convID, adderID)
		if err != nil {
			return err
		}
		if !ok || role != "owner" {
			return errBot("only a conversation's owners can add bots")
		}
		if ok, err := s.botMayAct(ctx, q, b, convID); err != nil {
			return err
		} else if !ok {
			return errBot(b.DisplayName + " sends what it reads to other hosts, so it joins only conversations hosted here and owned by someone on this server (spec §6.11)")
		}
	}
	return nil
}

// BotMayAct reports whether bot b may act in conversation convID (spec
// §6.11, §11): a bot that reaches no other host is a household agent; one
// that sends what it reads elsewhere is an external link, so only in
// conversations hosted here that a local person owns (unheld), and that
// obey the relay rule.
func (s *Store) BotMayAct(ctx context.Context, b *Bot, convID string) (bool, error) {
	return s.botMayAct(ctx, s.Pool, b, convID)
}

func (s *Store) botMayAct(ctx context.Context, q querier, b *Bot, convID string) (bool, error) {
	if b == nil || b.User.Bot == nil || len(b.User.Bot.Reaches) == 0 {
		return true, nil
	}
	var ok bool
	if err := q.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM conversations c JOIN members m ON m.conv_id = c.id JOIN users u ON u.id = m.user_id
		WHERE c.id=$1 AND c.host IS NULL AND m.role='owner' AND m.left_seq IS NULL AND m.hold IS NULL
		AND u.kind='person' AND u.domain IS NULL)`, convID).Scan(&ok); err != nil || !ok {
		return false, err
	}
	return s.ExternalRelayAllowed(ctx, q, convID)
}

// lockBotRow locks a bot's row (FOR NO KEY UPDATE, like conversation
// rows); a user that isn't a bot has none.
func lockBotRow(ctx context.Context, q querier, userID string) error {
	rows, err := q.Query(ctx, `SELECT 1 FROM bots WHERE user_id=$1 FOR NO KEY UPDATE`, userID)
	if err != nil {
		return err
	}
	rows.Close()
	return rows.Err()
}

// checkBotCreate applies the bot rules to a new conversation: bots in it
// as checkBotJoin; and a bot itself opens only direct conversations, with
// its owner or someone it already shares a conversation with.
func (s *Store) checkBotCreate(ctx context.Context, q querier, me User, typ string, others []string) error {
	if b := s.BotOf(me.ID); b != nil {
		if typ != "direct" || len(others) != 1 {
			return herr.Forbiddenf("bots can't create groups")
		}
		other := others[0]
		if s.BotOf(other) != nil {
			return errBot("bots don't open conversations with bots")
		}
		if other == b.OwnerID {
			return nil
		}
		var shared bool
		if err := q.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM members a JOIN members o ON o.conv_id = a.conv_id
			WHERE a.user_id=$1 AND o.user_id=$2 AND a.left_seq IS NULL AND o.left_seq IS NULL AND a.hold IS NULL AND o.hold IS NULL)`,
			me.ID, other).Scan(&shared); err != nil {
			return err
		}
		if !shared {
			return errBot("a bot opens a direct conversation only with its owner or someone it shares a conversation with")
		}
		return nil
	}
	for _, id := range others {
		if err := s.checkBotJoin(ctx, q, "", me.ID, id); err != nil {
			return err
		}
	}
	return nil
}

// --- what a bot reads (spec §11.2) ---

// mentionedBots lists the 'mentions' bots in a conversation a new message
// is sent to: it mentions them, or replies to one of their messages.
func (s *Store) mentionedBots(ctx context.Context, q querier, convID string, in *SendInput) ([]string, error) {
	out := []string{}
	if r := s.bots.Load(); r == nil || !r.mentions {
		return out, nil
	}
	rows, err := q.Query(ctx, `SELECT u.id, u.localpart FROM members mb JOIN users u ON u.id = mb.user_id JOIN bots b ON b.user_id = u.id
		WHERE mb.conv_id=$1 AND mb.left_seq IS NULL AND b.reads = 'mentions' AND b.deleted_at IS NULL`, convID)
	if err != nil {
		return nil, err
	}
	type bm struct{ id, lp string }
	list, err := pgx.CollectRows(rows, func(r pgx.CollectableRow) (bm, error) {
		var x bm
		return x, r.Scan(&x.id, &x.lp)
	})
	if err != nil || len(list) == 0 {
		return out, err
	}
	var replyTo string
	if in.ReplyTo != nil {
		if err := q.QueryRow(ctx, `SELECT sender_id FROM messages WHERE id=$1`, *in.ReplyTo).Scan(&replyTo); err != nil && !errors.Is(err, pgx.ErrNoRows) {
			return nil, err
		}
	}
	for _, x := range list {
		hit := x.id == replyTo
		if in.Body != nil && !hit {
			for _, sp := range in.Body.Spans {
				if sp.T != "mention" {
					continue
				}
				a := strings.ToLower(sp.Addr)
				if a == x.lp || (s.Domain != "" && a == x.lp+"@"+s.Domain) {
					hit = true
					break
				}
			}
		}
		if hit {
			out = append(out, x.id)
		}
	}
	return out, nil
}

// ephemeralAudience drops from a persist:false message's recipients the
// bots that wouldn't read it (§11.2): a 'mentions' bot in a group, unless
// mentioned.
func (s *Store) ephemeralAudience(ctx context.Context, convID string, members []string, in *SendInput) ([]string, error) {
	r := s.bots.Load()
	if r == nil || len(r.byUser) == 0 {
		return members, nil
	}
	var typ string
	if err := s.Pool.QueryRow(ctx, `SELECT type FROM conversations WHERE id=$1`, convID).Scan(&typ); err != nil {
		return nil, err
	}
	if typ == "direct" {
		return members, nil
	}
	mentioned := map[string]bool{}
	if in.Body != nil {
		for _, sp := range in.Body.Spans {
			if sp.T == "mention" {
				a := strings.ToLower(sp.Addr)
				if s.Domain != "" {
					a = strings.TrimSuffix(a, "@"+s.Domain)
				}
				mentioned[a] = true
			}
		}
	}
	out := members[:0:0]
	for _, id := range members {
		if b := r.byUser[id]; b != nil && b.User.Bot.Reads == ReadsMentions && !mentioned[b.Addr] {
			continue
		}
		out = append(out, id)
	}
	return out, nil
}

// --- commands (spec §11.5) ---

var cmdNameRE = regexp.MustCompile(`^[a-z0-9_-]{1,32}$`)

func cleanChoiceValue(typ string, v any) (any, bool) {
	switch typ {
	case "text":
		sv, ok := v.(string)
		return sv, ok && utf8.RuneCountInString(sv) <= 100
	case "integer":
		f, ok := v.(float64)
		return f, ok && f == math.Trunc(f) && math.Abs(f) <= 1<<53
	case "number":
		f, ok := v.(float64)
		return f, ok
	}
	return nil, false
}

// cleanCommands checks a bot's command list against the schema: at most 50
// commands, each with at most 10 options, unique names.
func cleanCommands(in []Command) ([]Command, error) {
	if len(in) > 50 {
		return nil, herr.BadRequestf("a bot has at most 50 commands")
	}
	seen := map[string]bool{}
	out := make([]Command, 0, len(in))
	for _, c := range in {
		if !cmdNameRE.MatchString(c.Name) {
			return nil, herr.BadRequestf("command names are 1-32 characters: a-z, 0-9, _ and -")
		}
		if seen[c.Name] {
			return nil, herr.BadRequestf("two commands are called " + c.Name)
		}
		seen[c.Name] = true
		c.Description = strings.TrimSpace(c.Description)
		if c.Description == "" || utf8.RuneCountInString(c.Description) > 100 {
			return nil, herr.BadRequestf("each command needs a description of at most 100 characters")
		}
		if len(c.Options) > 10 {
			return nil, herr.BadRequestf("a command has at most 10 options")
		}
		optSeen := map[string]bool{}
		opts := make([]CommandOption, 0, len(c.Options))
		for _, o := range c.Options {
			if !cmdNameRE.MatchString(o.Name) || optSeen[o.Name] {
				return nil, herr.BadRequestf("option names are unique, 1-32 characters: a-z, 0-9, _ and -")
			}
			optSeen[o.Name] = true
			o.Description = strings.TrimSpace(o.Description)
			if o.Description == "" || utf8.RuneCountInString(o.Description) > 100 {
				return nil, herr.BadRequestf("each option needs a description of at most 100 characters")
			}
			switch o.Type {
			case "text", "integer", "number":
			case "boolean", "user":
				if len(o.Choices) > 0 {
					return nil, herr.BadRequestf(o.Type + " options can't have choices")
				}
			default:
				return nil, herr.BadRequestf("option types are text, integer, number, boolean and user")
			}
			if len(o.Choices) > 25 {
				return nil, herr.BadRequestf("an option has at most 25 choices")
			}
			for i, ch := range o.Choices {
				ch.Label = strings.TrimSpace(ch.Label)
				v, ok := cleanChoiceValue(o.Type, ch.Value)
				if ch.Label == "" || utf8.RuneCountInString(ch.Label) > 100 || !ok {
					return nil, herr.BadRequestf("each choice needs a label and a value of the option's type")
				}
				ch.Value = v
				o.Choices[i] = ch
			}
			opts = append(opts, o)
		}
		c.Options = opts
		out = append(out, c)
	}
	return out, nil
}

// SetCommands declares a bot's commands; every conversation it is in gets
// commands.updated {bot}. It returns those conversations.
func (s *Store) SetCommands(ctx context.Context, b *Bot, in []Command) ([]Command, []string, error) {
	cmds, err := cleanCommands(in)
	if err != nil {
		return nil, nil, err
	}
	raw, _ := json.Marshal(cmds)
	var convs []string
	err = s.inTx(ctx, func(tx pgx.Tx) error {
		rows, err := tx.Query(ctx, `SELECT conv_id FROM members WHERE user_id=$1 AND left_seq IS NULL ORDER BY conv_id`, b.ID)
		if err != nil {
			return err
		}
		if convs, err = pgx.CollectRows(rows, pgx.RowTo[string]); err != nil {
			return err
		}
		feds := make([]string, len(convs))
		for i, cid := range convs {
			if _, feds[i], err = lockConv(ctx, tx, cid); err != nil {
				return err
			}
		}
		if _, err := tx.Exec(ctx, `UPDATE bots SET commands=$2 WHERE user_id=$1`, b.ID, raw); err != nil {
			return err
		}
		for i, cid := range convs {
			if _, err := appendEvent(ctx, tx, &cid, nil, "commands.updated", struct {
				Bot string `json:"bot"`
			}{s.addr(b.Addr, feds[i])}); err != nil {
				return err
			}
		}
		return nil
	})
	if rerr := s.ReloadBots(ctx); err == nil {
		err = rerr
	}
	return cmds, convs, err
}

// ConvCommand is one entry of GET /conversations/{id}/commands.
type ConvCommand struct {
	Bot string `json:"bot"`
	Command
}

// ConvCommands lists the commands of every bot in a conversation the
// viewer is a member of (disabled bots offer none).
func (s *Store) ConvCommands(ctx context.Context, viewerID, convID string) ([]ConvCommand, error) {
	if _, ok, err := memberRole(ctx, s.Pool, convID, viewerID); err != nil {
		return nil, err
	} else if !ok {
		return nil, herr.NotFoundf("no such conversation")
	}
	rows, err := s.Pool.Query(ctx, `SELECT mb.user_id, c.federation FROM members mb JOIN conversations c ON c.id = mb.conv_id
		JOIN users u ON u.id = mb.user_id WHERE mb.conv_id=$1 AND mb.left_seq IS NULL AND u.kind = 'bot' ORDER BY mb.joined_seq`, convID)
	if err != nil {
		return nil, err
	}
	type row struct{ id, fed string }
	list, err := pgx.CollectRows(rows, func(r pgx.CollectableRow) (row, error) {
		var x row
		return x, r.Scan(&x.id, &x.fed)
	})
	if err != nil {
		return nil, err
	}
	out := []ConvCommand{}
	for _, x := range list {
		b := s.BotOf(x.id)
		if !b.live() {
			continue
		}
		for _, c := range b.Commands {
			out = append(out, ConvCommand{Bot: s.addr(b.Addr, x.fed), Command: c})
		}
	}
	return out, nil
}

// --- interactions (spec §11.5–11.7) ---

// InvokeInput is POST /conversations/{id}/commands.
type InvokeInput struct {
	Txn     string                     `json:"txn"`
	Bot     string                     `json:"bot"`
	Name    string                     `json:"name"`
	Options map[string]json.RawMessage `json:"options"`
}

// Interaction is the data of interaction.new as the bot receives it.
type Interaction struct {
	ID      string          `json:"id"`
	Kind    string          `json:"kind"` // command | action
	Conv    string          `json:"conv"`
	By      string          `json:"by"`
	Bot     string          `json:"bot"`
	Command string          `json:"command,omitempty"`
	Options json.RawMessage `json:"options,omitempty"`
	Message string          `json:"message,omitempty"`
	Action  string          `json:"action,omitempty"`
	// Expired: the interaction was purged (a day after it was made); only
	// its id is left.
	Expired bool `json:"expired,omitempty"`
}

// InteractionTTL is how long a bot has to answer (spec §11.7).
const InteractionTTL = 15 * time.Minute

// liveBotMember returns the bot if this user is a live bot that is a
// current member of the conversation.
func (s *Store) liveBotMember(ctx context.Context, q querier, convID, userID string) (*Bot, error) {
	b := s.BotOf(userID)
	if !b.live() {
		return nil, herr.NotFoundf("no such bot here")
	}
	if _, ok, err := memberRole(ctx, q, convID, userID); err != nil {
		return nil, err
	} else if !ok {
		return nil, herr.NotFoundf("no such bot here")
	}
	return b, nil
}

// checkOptions validates invoked options against the declaration and returns
// them normalized (user options as addresses in the conversation's form).
func (s *Store) checkOptions(ctx context.Context, q querier, convID, fed string, cmd Command, in map[string]json.RawMessage) (map[string]any, error) {
	out := map[string]any{}
	decl := map[string]CommandOption{}
	for _, o := range cmd.Options {
		decl[o.Name] = o
	}
	for k := range in {
		if _, ok := decl[k]; !ok {
			return nil, herr.BadRequestf("/" + cmd.Name + " has no option " + k)
		}
	}
	for _, o := range cmd.Options {
		raw, ok := in[o.Name]
		if !ok || string(raw) == "null" {
			if o.Required {
				return nil, herr.BadRequestf("/" + cmd.Name + " needs " + o.Name)
			}
			continue
		}
		var v any
		if err := json.Unmarshal(raw, &v); err != nil {
			return nil, herr.BadRequestf("bad value for " + o.Name)
		}
		bad := herr.BadRequestf(o.Name + " must be a " + o.Type)
		switch o.Type {
		case "text":
			sv, ok := v.(string)
			if !ok || utf8.RuneCountInString(sv) > 2000 || strings.TrimSpace(sv) == "" && o.Required {
				return nil, bad
			}
		case "integer":
			f, ok := v.(float64)
			if !ok || f != math.Trunc(f) || math.Abs(f) > 1<<53 {
				return nil, bad
			}
		case "number":
			if _, ok := v.(float64); !ok {
				return nil, bad
			}
		case "boolean":
			if _, ok := v.(bool); !ok {
				return nil, bad
			}
		case "user":
			sv, ok := v.(string)
			if !ok {
				return nil, bad
			}
			lp, local := s.localpartOf(sv)
			key := lp
			if !local {
				key = strings.ToLower(strings.TrimSpace(sv))
			}
			var member bool
			if err := q.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM members mb JOIN users u ON u.id = mb.user_id
				WHERE mb.conv_id=$1 AND u.localpart=$2 AND mb.left_seq IS NULL AND mb.hold IS NULL)`, convID, key).Scan(&member); err != nil {
				return nil, err
			}
			if !member {
				return nil, herr.BadRequestf(o.Name + " must be someone in this conversation")
			}
			v = s.addr(key, fed)
		}
		if len(o.Choices) > 0 {
			found := false
			for _, ch := range o.Choices {
				if ch.Value == v {
					found = true
					break
				}
			}
			if !found {
				return nil, herr.BadRequestf(o.Name + " must be one of its choices")
			}
		}
		out[o.Name] = v
	}
	return out, nil
}

// PurgeInteractions removes interactions a day old: their options can hold
// what people typed, and a bot answers within 15 minutes. Run hourly.
func (s *Store) PurgeInteractions(ctx context.Context) error {
	_, err := s.Pool.Exec(ctx, `DELETE FROM interactions WHERE created_at < now() - interval '1 day'`)
	return err
}

// Invoke records a command invocation for the bot (interaction.new, to it
// alone) and returns the interaction's id. A retry with the same (device,
// txn) returns the same id (created=false); reusing a txn is conflict.txn.
func (s *Store) Invoke(ctx context.Context, me User, deviceID, convID string, in InvokeInput) (string, bool, string, error) {
	if in.Txn == "" || len(in.Txn) > maxTxn {
		return "", false, "", herr.BadRequestf("txn is required (1-128 bytes)")
	}
	if s.BotOf(me.ID) != nil {
		return "", false, "", herr.Forbiddenf("bots can't invoke commands")
	}
	if _, ok, err := memberRole(ctx, s.Pool, convID, me.ID); err != nil {
		return "", false, "", err
	} else if !ok {
		return "", false, "", herr.NotFoundf("no such conversation")
	}
	blp, ok := s.localpartOf(in.Bot)
	if !ok || s.botByLP(blp) == nil {
		return "", false, "", herr.BadRequestf("no such bot in this conversation")
	}
	b, err := s.liveBotMember(ctx, s.Pool, convID, s.botByLP(blp).ID)
	if err != nil {
		return "", false, "", herr.BadRequestf("no such bot in this conversation")
	}
	var cmd *Command
	for i := range b.Commands {
		if b.Commands[i].Name == in.Name {
			cmd = &b.Commands[i]
		}
	}
	if cmd == nil {
		return "", false, "", herr.BadRequestf(b.DisplayName + " has no command /" + in.Name)
	}
	if err := s.checkQuiet(ctx, s.Pool, me.ID, convID); err != nil {
		return "", false, "", err
	}
	fed, err := convFed(ctx, s.Pool, convID)
	if err != nil {
		return "", false, "", err
	}
	opts, err := s.checkOptions(ctx, s.Pool, convID, fed, *cmd, in.Options)
	if err != nil {
		return "", false, "", err
	}
	optsJSON, _ := json.Marshal(opts)
	h := sha256.Sum256([]byte(convID + "\x00" + b.ID + "\x00" + in.Name + "\x00" + string(optsJSON)))
	replay := func() (string, bool, error) {
		var id string
		var old []byte
		err := s.Pool.QueryRow(ctx, `SELECT id, txn_hash FROM interactions WHERE device_id=$1 AND txn=$2`, deviceID, in.Txn).Scan(&id, &old)
		if errors.Is(err, pgx.ErrNoRows) {
			return "", false, nil
		}
		if err != nil {
			return "", false, err
		}
		if subtle.ConstantTimeCompare(old, h[:]) != 1 {
			return "", false, herr.New(herr.ConflictTxn, "txn was already used for a different request")
		}
		return id, true, nil
	}
	if id, ok, err := replay(); ok || err != nil {
		return id, false, b.ID, err
	}
	id := ids.New(ids.Interaction)
	err = s.inTx(ctx, func(tx pgx.Tx) error {
		if _, _, err := lockConv(ctx, tx, convID); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `INSERT INTO interactions (id, conv_id, bot_id, by_id, device_id, txn, txn_hash, kind, command, options)
			VALUES ($1, $2, $3, $4, $5, $6, $7, 'command', $8, $9)`, id, convID, b.ID, me.ID, deviceID, in.Txn, h[:], in.Name, optsJSON); err != nil {
			return err
		}
		bot := b.ID
		_, err := appendEvent(ctx, tx, &convID, &bot, "interaction.new", struct {
			ID string `json:"id"`
		}{id})
		return err
	})
	if isUnique(err, "interactions_device_id_txn_key") {
		id, _, err := replay()
		return id, false, b.ID, err
	}
	if err != nil {
		return "", false, "", err
	}
	return id, true, b.ID, nil
}

var actionIDRE = regexp.MustCompile(`^[A-Za-z0-9_-]{1,64}$`)

// Press records a button press on a bot's message: anyone who can see the
// message may press, except bots. It returns the interaction and the bot.
func (s *Store) Press(ctx context.Context, me User, deviceID, msgID, action string) (string, string, string, error) {
	if s.BotOf(me.ID) != nil {
		return "", "", "", herr.Forbiddenf("bots can't press buttons")
	}
	if !ids.ValidMessage(msgID) || !actionIDRE.MatchString(action) {
		return "", "", "", herr.NotFoundf("no such button")
	}
	var convID, sender string
	var deleted bool
	var actions []byte
	var visible bool
	err := s.Pool.QueryRow(ctx, `SELECT m.conv_id, m.sender_id, m.deleted, m.actions, `+visibleMsg+` FROM messages m WHERE m.id=$2`, me.ID, msgID).
		Scan(&convID, &sender, &deleted, &actions, &visible)
	if errors.Is(err, pgx.ErrNoRows) || (err == nil && (!visible || deleted)) {
		return "", "", "", herr.NotFoundf("no such message")
	}
	if err != nil {
		return "", "", "", err
	}
	if _, ok, err := memberRole(ctx, s.Pool, convID, me.ID); err != nil {
		return "", "", "", err
	} else if !ok {
		return "", "", "", herr.NotFoundf("no such message")
	}
	if err := s.checkQuiet(ctx, s.Pool, me.ID, convID); err != nil {
		return "", "", "", err
	}
	var list []Action
	json.Unmarshal(actions, &list)
	found := false
	for _, a := range list {
		if a.ID == action {
			found = true
		}
	}
	if !found {
		return "", "", "", herr.NotFoundf("no such button")
	}
	b, err := s.liveBotMember(ctx, s.Pool, convID, sender)
	if err != nil {
		return "", "", "", herr.BadRequestf("the bot that sent this is no longer here")
	}
	id := ids.New(ids.Interaction)
	err = s.inTx(ctx, func(tx pgx.Tx) error {
		if _, _, err := lockConv(ctx, tx, convID); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `INSERT INTO interactions (id, conv_id, bot_id, by_id, device_id, kind, message_id, action)
			VALUES ($1, $2, $3, $4, $5, 'action', $6, $7)`, id, convID, b.ID, me.ID, deviceID, msgID, action); err != nil {
			return err
		}
		bot := b.ID
		_, err := appendEvent(ctx, tx, &convID, &bot, "interaction.new", struct {
			ID string `json:"id"`
		}{id})
		return err
	})
	return id, convID, b.ID, err
}

type interactionRow struct {
	Interaction
	botID, byID, byLP string
	fed               string
	created           time.Time
}

func (s *Store) loadInteraction(ctx context.Context, q querier, id string) (*interactionRow, error) {
	r := &interactionRow{}
	var cmd, msg, action *string
	var opts []byte
	err := q.QueryRow(ctx, `SELECT i.id, i.kind, i.conv_id, i.bot_id, bu.localpart, i.by_id, u.localpart, c.federation, i.command, i.options,
		i.message_id, i.action, i.created_at FROM interactions i JOIN users u ON u.id = i.by_id JOIN users bu ON bu.id = i.bot_id
		JOIN conversations c ON c.id = i.conv_id WHERE i.id=$1`, id).
		Scan(&r.ID, &r.Kind, &r.Conv, &r.botID, &r.Bot, &r.byID, &r.byLP, &r.fed, &cmd, &opts, &msg, &action, &r.created)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, herr.NotFoundf("no such interaction")
	}
	if err != nil {
		return nil, err
	}
	r.By, r.Bot = s.addr(r.byLP, r.fed), s.addr(r.Bot, r.fed)
	if cmd != nil {
		r.Command = *cmd
		r.Options = opts
		if len(r.Options) == 0 {
			r.Options = json.RawMessage(`{}`)
		}
	}
	if msg != nil {
		r.Message = *msg
	}
	if action != nil {
		r.Action = *action
	}
	return r, nil
}

// hydrateInteractions fills interaction.new events ({"id"} when stored)
// with the interaction as it is now; a purged one keeps only its id.
func (s *Store) hydrateInteractions(ctx context.Context, q querier, evs []Event) error {
	for i, e := range evs {
		if e.Type != "interaction.new" {
			continue
		}
		var ref msgRef
		if json.Unmarshal(e.Data, &ref) != nil || ref.ID == "" {
			continue
		}
		r, err := s.loadInteraction(ctx, q, ref.ID)
		var out any
		switch {
		case err == nil:
			out = r.Interaction
		case herr.As(err) != nil:
			conv := ""
			if e.Conv != nil {
				conv = *e.Conv
			}
			out = Interaction{ID: ref.ID, Conv: conv, Expired: true}
		default:
			return err
		}
		if evs[i].Data, err = json.Marshal(out); err != nil {
			return err
		}
	}
	return nil
}

// RespondInput is POST /interactions/{id}/respond (spec §11.7).
type RespondInput struct {
	Type    string `json:"type"` // message | update | ack
	Private bool   `json:"private"`
	// Txn makes an answer idempotent; without one the server uses the
	// interaction id, so a retried answer returns the original and a second
	// answer needs its own txn.
	Txn     string `json:"txn"`
	Message *struct {
		Type     string    `json:"type"`
		Body     *Body     `json:"body"`
		Fallback *string   `json:"fallback"`
		Files    []FileRef `json:"files"`
		Actions  *[]Action `json:"actions"`
	} `json:"message"`
}

// Answering is what Respond found: the interaction, for the API layer.
type Answering struct {
	Conv     string
	ByUser   string // the invoker's user id
	ByActive bool   // the invoker is still in the conversation, unheld: private answers and acks reach them
	Kind     string
	MsgID    string // the message a button was on
	Ref      InteractionRef
	Bot      *Bot
	TxnOrDef string
}

// Answer checks that a bot may answer an interaction now: it is the
// interaction's bot, still in the conversation, within 15 minutes.
func (s *Store) Answer(ctx context.Context, bot *Bot, id string, txn string) (*Answering, error) {
	if !ids.ValidInteraction(id) {
		return nil, herr.NotFoundf("no such interaction")
	}
	r, err := s.loadInteraction(ctx, s.Pool, id)
	if err != nil {
		return nil, err
	}
	if r.botID != bot.ID {
		return nil, herr.NotFoundf("no such interaction")
	}
	if time.Since(r.created) > InteractionTTL {
		return nil, herr.NotFoundf("the interaction expired: a bot answers within 15 minutes")
	}
	if _, err := s.liveBotMember(ctx, s.Pool, r.Conv, bot.ID); err != nil {
		return nil, herr.NotFoundf("no such interaction")
	}
	// The person who asked: only while still in the conversation, unheld.
	var byActive bool
	if err := s.Pool.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM members WHERE conv_id=$1 AND user_id=$2 AND left_seq IS NULL AND hold IS NULL)`,
		r.Conv, r.byID).Scan(&byActive); err != nil {
		return nil, err
	}
	s.Pool.Exec(ctx, `UPDATE interactions SET answered=true WHERE id=$1 AND NOT answered`, id)
	if txn == "" {
		txn = "interaction:" + id
	}
	return &Answering{Conv: r.Conv, ByUser: r.byID, ByActive: byActive, Kind: r.Kind, MsgID: r.Message, Bot: bot, TxnOrDef: txn,
		Ref: InteractionRef{ID: id, By: r.byLP, Command: r.Command}}, nil
}

// interactionJSON is how a message's interaction is stored: by as a localpart.
func interactionJSON(r *InteractionRef) any {
	if r == nil {
		return nil
	}
	b, _ := json.Marshal(r)
	return b
}

// RenderInteraction is a stored interaction ref with by in the
// conversation's address form (for private answers, which aren't stored).
func (s *Store) RenderInteraction(ctx context.Context, convID string, r InteractionRef) (InteractionRef, error) {
	fed, err := convFed(ctx, s.Pool, convID)
	r.By = s.addr(r.By, fed)
	return r, err
}

// validActions checks a bot message's buttons (spec §11.6).
func validActions(as []Action) error {
	if len(as) > 10 {
		return herr.BadRequestf("at most 10 buttons")
	}
	seen := map[string]bool{}
	for _, a := range as {
		if !actionIDRE.MatchString(a.ID) || seen[a.ID] {
			return herr.BadRequestf("button ids are unique, 1-64 characters: A-Z, a-z, 0-9, _ and -")
		}
		seen[a.ID] = true
		if strings.TrimSpace(a.Label) == "" || utf8.RuneCountInString(a.Label) > 80 {
			return herr.BadRequestf("button labels are 1-80 characters")
		}
		switch a.Style {
		case "", "default", "primary", "danger":
		default:
			return herr.BadRequestf("button styles are default, primary and danger")
		}
	}
	return nil
}

func actionsJSON(as []Action) any {
	if as == nil {
		return nil
	}
	b, _ := json.Marshal(as)
	return b
}

// UpdateBotMessage answers a button by editing the message it was on (spec
// §11.7 "update"): the body and buttons the bot gives replace the old ones
// (actions [] removes them). msg.edited follows; the old body is a revision.
func (s *Store) UpdateBotMessage(ctx context.Context, bot *Bot, msgID string, body *Body, actions *[]Action) (*Message, error) {
	if body == nil && actions == nil {
		return nil, herr.BadRequestf("update needs body or actions")
	}
	if body != nil {
		if err := body.Validate(); err != nil {
			return nil, err
		}
	}
	if actions != nil {
		if err := validActions(*actions); err != nil {
			return nil, err
		}
	}
	err := s.inTx(ctx, func(tx pgx.Tx) error {
		conv, sender, typ, deleted, _, err := lockMessage(ctx, tx, bot.ID, msgID)
		if err != nil {
			return err
		}
		if sender != bot.ID {
			return herr.Forbiddenf("a bot updates only its own messages")
		}
		if deleted {
			return herr.BadRequestf("message is deleted")
		}
		if body != nil {
			if typ == "msg.text" && strings.TrimSpace(body.Text) == "" {
				return herr.BadRequestf("msg.text needs body.text")
			}
			if _, err := tx.Exec(ctx, `INSERT INTO revisions (message_id, rev, body)
				SELECT id, (SELECT coalesce(max(rev), 0) + 1 FROM revisions WHERE message_id=$1), coalesce(body, '{"text":""}')
				FROM messages WHERE id=$1`, msgID); err != nil {
				return err
			}
		}
		var acts any
		if actions != nil {
			acts = actionsJSON(*actions)
			if len(*actions) == 0 {
				acts = nil
			}
		}
		if _, err := tx.Exec(ctx, `UPDATE messages SET body = CASE WHEN $2 THEN $3 ELSE body END,
			actions = CASE WHEN $4 THEN $5::jsonb ELSE actions END, edited = edited OR $2 WHERE id=$1`,
			msgID, body != nil, body, actions != nil, acts); err != nil {
			return err
		}
		_, err = appendEvent(ctx, tx, &conv, nil, "msg.edited", msgRef{ID: msgID})
		return err
	})
	if err != nil {
		return nil, err
	}
	return s.Message(ctx, bot.ID, msgID)
}

// --- webhooks (spec §11.9) ---

// Webhook is one of a bot's incoming webhooks; url is shown once.
type Webhook struct {
	ID        string    `json:"id"`
	Conv      string    `json:"conv"`
	URL       string    `json:"url,omitempty"`
	CreatedAt time.Time `json:"created_at"`
}

// CreateWebhook makes a webhook for a bot in a conversation it is in.
func (s *Store) CreateWebhook(ctx context.Context, by string, b *Bot, convID string, secretHash []byte) (Webhook, error) {
	if !ids.ValidConv(convID) {
		return Webhook{}, herr.BadRequestf("conv is a conversation id")
	}
	if _, err := s.liveBotMember(ctx, s.Pool, convID, b.ID); err != nil {
		return Webhook{}, herr.BadRequestf("the bot must already be in the conversation")
	}
	w := Webhook{ID: ids.New(ids.Webhook), Conv: convID}
	var n int
	if err := s.Pool.QueryRow(ctx, `SELECT count(*) FROM bot_webhooks WHERE bot_id=$1`, b.ID).Scan(&n); err != nil {
		return w, err
	}
	if n >= 100 {
		return w, herr.Forbiddenf("a bot has at most 100 webhooks")
	}
	err := s.Pool.QueryRow(ctx, `INSERT INTO bot_webhooks (id, bot_id, conv_id, secret_hash, created_by) VALUES ($1, $2, $3, $4, $5) RETURNING created_at`,
		w.ID, b.ID, convID, secretHash, by).Scan(&w.CreatedAt)
	w.CreatedAt = w.CreatedAt.UTC()
	return w, err
}

// Webhooks lists a bot's webhooks (without their URLs).
func (s *Store) Webhooks(ctx context.Context, b *Bot) ([]Webhook, error) {
	rows, err := s.Pool.Query(ctx, `SELECT id, conv_id, created_at FROM bot_webhooks WHERE bot_id=$1 ORDER BY created_at, id`, b.ID)
	if err != nil {
		return nil, err
	}
	out, err := pgx.CollectRows(rows, func(r pgx.CollectableRow) (Webhook, error) {
		var w Webhook
		err := r.Scan(&w.ID, &w.Conv, &w.CreatedAt)
		w.CreatedAt = w.CreatedAt.UTC()
		return w, err
	})
	if out == nil {
		out = []Webhook{}
	}
	return out, err
}

// DeleteWebhook removes one of a bot's webhooks.
func (s *Store) DeleteWebhook(ctx context.Context, b *Bot, id string) error {
	tag, err := s.Pool.Exec(ctx, `DELETE FROM bot_webhooks WHERE id=$1 AND bot_id=$2`, id, b.ID)
	if err == nil && tag.RowsAffected() == 0 {
		return herr.NotFoundf("no such webhook")
	}
	return err
}

// WebhookTarget resolves a webhook URL's id and secret to the bot and the
// conversation it posts in. Every failure is the same not_found.
func (s *Store) WebhookTarget(ctx context.Context, id string, secretHash []byte) (*Bot, string, error) {
	nf := herr.NotFoundf("no such webhook")
	if !ids.ValidWebhook(id) {
		return nil, "", nf
	}
	var botID, convID string
	var want []byte
	err := s.Pool.QueryRow(ctx, `SELECT bot_id, conv_id, secret_hash FROM bot_webhooks WHERE id=$1`, id).Scan(&botID, &convID, &want)
	if errors.Is(err, pgx.ErrNoRows) || (err == nil && subtle.ConstantTimeCompare(want, secretHash) != 1) {
		return nil, "", nf
	}
	if err != nil {
		return nil, "", err
	}
	b, err := s.liveBotMember(ctx, s.Pool, convID, botID)
	if err != nil {
		return nil, "", nf
	}
	return b, convID, nil
}
