// SPDX-License-Identifier: AGPL-3.0-or-later

package store

import (
	"encoding/json"
	"net/url"
	"regexp"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/rivo/uniseg"

	"homewren/internal/herr"
	"homewren/internal/ids"
)

// Wire objects (spec §6). Field names are the JSON names in the spec.

type User struct {
	ID          string  `json:"id"`
	Addr        string  `json:"addr"`
	DisplayName string  `json:"display_name"`
	Avatar      *string `json:"avatar"`
	AvatarURL   string  `json:"avatar_url,omitempty"` // signed thumbnail URL for the viewer
	// kind is bot or bridged; absent means a person (spec §6.1).
	Kind    string       `json:"kind,omitempty"`
	Bot     *BotInfo     `json:"bot,omitempty"`
	Bridged *BridgedInfo `json:"bridged,omitempty"`
}

// BotInfo is a bot's description (spec §6.1, §11.1): a bot's, or a
// bridge's own user's (§10.1).
type BotInfo struct {
	Owner   string  `json:"owner"`
	About   *string `json:"about"`
	Public  bool    `json:"public"`
	Reads   string  `json:"reads"`
	Reaches []Reach `json:"reaches"`
}

// BridgedInfo says which network a bridged person is on (spec §10.3).
type BridgedInfo struct {
	Net    string `json:"net"`
	Remote string `json:"remote"`
}

type Member struct {
	Addr        string       `json:"addr"`
	DisplayName string       `json:"display_name"`
	Role        string       `json:"role"`
	ReadN       int64        `json:"read_n"`
	Avatar      *string      `json:"avatar"`
	AvatarURL   string       `json:"avatar_url,omitempty"`
	Kind        string       `json:"kind,omitempty"` // bot | bridged; absent for people
	Bridged     *BridgedInfo `json:"bridged,omitempty"`
	// People on other servers (spec §6.2): the network that reaches them
	// (hfcp, xmpp) and their server's trust (paired, open).
	Network string `json:"network,omitempty"`
	Trust   string `json:"trust,omitempty"`

	remote   *remoteOf // nil for this server's users; see convTier (fed.go)
	bridgeID string    // the bridge this member belongs to (its own user or a bridged user); see convTier
}

type Conversation struct {
	ID         string  `json:"id"`
	Type       string  `json:"type"`
	Title      *string `json:"title"`
	Host       *string `json:"host"`       // null: hosted by this server
	Federation string  `json:"federation"` // off | on | locked
	History    string  `json:"history"`    // joined | shared
	// Federation profile (spec §6.2, §12): which servers may join, who takes
	// part, and what every party supports. Computed in convTier (fed.go).
	FederationPeers string    `json:"federation_peers"` // paired | any
	Tier            string    `json:"tier"`             // hfcp | external
	Features        []string  `json:"features"`
	Security        Security  `json:"security"` // the conversation's lock (spec §5.4)
	Members         []Member  `json:"members"`
	LastN           int64     `json:"last_n"`
	CreatedAt       time.Time `json:"created_at"`
	// Bridges profile (spec §10.7): the bridges with members here, or whose
	// portal this is. Computed in convTier.
	Bridges []ConvBridge `json:"bridges,omitempty"`
	// Bots profile (spec §11.8): the bots in it, with their owners, what
	// they read and what they reach. Computed in convTier (addBots).
	Bots        []ConvBot `json:"bots,omitempty"`
	LastMessage *Message  `json:"last_message,omitempty"`
	Unread      *int64    `json:"unread,omitempty"`
	// Request is "pending" when the viewer's membership is a held request (spec §6.10).
	Request string `json:"request,omitempty"`
	// CallsOnly: a chat of someone allowed on another person's line with a
	// bridged person: calls and their log, no messages (spec §10.11).
	CallsOnly bool `json:"calls_only,omitempty"`
	// Pins are the pinned messages, newest pin first (spec §6.14).
	Pins []string `json:"pins,omitempty"`

	portal    string   // the bridge whose portal this is (§10.4), or ""
	servers   []string // remote servers the portal's bridge reported
	sharedTo  string   // whose calls-only chat this is, or ""
	encrypted *bool    // whether the portal's remote chat is end-to-end encrypted, as its bridge reported (nil: not said)
}

type Span struct {
	T    string `json:"t"`
	S    int    `json:"s"`
	E    int    `json:"e"`
	Href string `json:"href,omitempty"`
	Addr string `json:"addr,omitempty"`
	Lang string `json:"lang,omitempty"`
}

type Body struct {
	Text  string `json:"text"`
	Spans []Span `json:"spans,omitempty"`
}

type FileRef struct {
	ID         string `json:"id"`
	Mime       string `json:"mime,omitempty"`
	Size       int64  `json:"size,omitempty"`
	Name       string `json:"name,omitempty"`
	W          *int   `json:"w,omitempty"`
	H          *int   `json:"h,omitempty"`
	DurationMS *int64 `json:"duration_ms,omitempty"`
	URL        string `json:"url,omitempty"`
	Thumb      string `json:"thumb,omitempty"`
	Blocked    bool   `json:"blocked,omitempty"` // the viewer's account may not open it (§6.15)
}

type From struct {
	Addr   string `json:"addr"`
	Device string `json:"device,omitempty"`
}

type TS struct {
	Sent *time.Time `json:"sent,omitempty"`
	Recv time.Time  `json:"recv"`
}

type Message struct {
	ID        string              `json:"id"`
	Conv      string              `json:"conv"`
	N         int64               `json:"n"`
	From      From                `json:"from"`
	TS        TS                  `json:"ts"`
	Type      string              `json:"type"`
	Body      *Body               `json:"body,omitempty"`
	Fallback  *string             `json:"fallback,omitempty"`
	ReplyTo   *string             `json:"reply_to"`
	Files     []FileRef           `json:"files,omitempty"`
	Persist   bool                `json:"persist"`
	Origin    json.RawMessage     `json:"origin"`
	Edited    bool                `json:"edited"`
	Deleted   bool                `json:"deleted"`
	Reactions map[string][]string `json:"reactions,omitempty"`
	Txn       string              `json:"txn,omitempty"`  // only on the viewer's own messages, to match pending sends
	Call      *Call               `json:"call,omitempty"` // hfcp.call log entries: the call as it ended
	// Bots profile (spec §11.6, §11.7): a bot message's buttons, the
	// interaction a bot's answer answers, and private (never stored) answers.
	Actions     []Action        `json:"actions,omitempty"`
	Interaction *InteractionRef `json:"interaction,omitempty"`
	Private     bool            `json:"private,omitempty"`
	Poll        *Poll           `json:"poll,omitempty"` // msg.poll (polls.go)
	Voicemail   *Voicemail      `json:"voicemail,omitempty"`
	// Transcript: what was said in it, once this server has written it down.
	Transcript *Transcript `json:"transcript,omitempty"`
	// Recording: what an hfcp.recording message is a recording of. Files is
	// empty for viewers who weren't in that call.
	Recording *RecordingRef `json:"recording,omitempty"`
	// List is a msg.list (lists.go).
	List *List `json:"list,omitempty"`
	// Undelivered: why a bridge couldn't deliver it; only for its sender.
	Undelivered *string `json:"undelivered,omitempty"`

	size int // about how many bytes it takes as JSON, for ending a page in time
}

// Call is a call in a conversation (spec §6.9).
type Call struct {
	ID           string     `json:"id"`
	Conv         string     `json:"conv"`
	Kind         string     `json:"kind"` // audio | video
	By           string     `json:"by"`
	State        string     `json:"state"` // ringing | active | ended
	StartedAt    time.Time  `json:"started_at"`
	AnsweredAt   *time.Time `json:"answered_at"`
	EndedAt      *time.Time `json:"ended_at"`
	Participants []string   `json:"participants"` // members connected now, by address, once each
	Declined     []string   `json:"declined"`     // members who declined, by address
	EndReason    *string    `json:"end_reason"`   // hangup | declined | missed | failed
	// TakesVoicemail: nobody answered (yet), and the person called lets the
	// caller leave a message (spec §6.9, "Voicemail").
	TakesVoicemail bool `json:"takes_voicemail,omitempty"`
	// Recording is the recording in progress; Recorded stays once there was
	// one (spec §6.9, "Recording").
	Recording *CallRecording `json:"recording,omitempty"`
	Recorded  bool           `json:"recorded,omitempty"`
	// A call through a bridge (spec §10.11, bridge_calls.go).
	Line     *CallLine     `json:"line,omitempty"`
	Remote   *CallRemote   `json:"remote,omitempty"`
	Transfer *CallTransfer `json:"transfer,omitempty"`
	From     *CallFrom     `json:"transferred_from,omitempty"`
	BridgeID string        `json:"-"` // the bridge that carries it: its feed wakes too
}

// Voicemail marks an audio message as left when a call went unanswered
// (spec §6.5).
type Voicemail struct {
	Call    string `json:"call"`
	Seconds int    `json:"seconds"`
}

type Event struct {
	Seq  int64           `json:"seq"`
	Type string          `json:"type"`
	Conv *string         `json:"conv"`
	At   time.Time       `json:"at"`
	Data json.RawMessage `json:"data"`
}

// SendInput is the body of POST /v1/conversations/{id}/messages.
type SendInput struct {
	Txn      string     `json:"txn"`
	Type     string     `json:"type"`
	Body     *Body      `json:"body"`
	Fallback *string    `json:"fallback"`
	ReplyTo  *string    `json:"reply_to"`
	Files    []FileRef  `json:"files"`
	Poll     *PollInput `json:"poll"` // msg.poll
	Persist  *bool      `json:"persist"`
	Sent     *time.Time `json:"sent"`
	// Origin is set by bridges only (spec §10.4); the API layer checks it.
	Origin *Origin `json:"origin"`
	// Later: written before, sent now by the server (spec §7.1), so it says
	// nothing about what its author has read. Not from JSON.
	Later bool `json:"-"`
	// BridgeUser is the bridge's own user when a bridge sends (§10.2): files
	// it uploaded count, and reply_to may be any message the bridge sees,
	// since the remote sender saw it relayed. Not from JSON.
	BridgeUser string `json:"-"`
	// Actions are buttons; only bots send them (spec §11.6), checked by the API.
	Actions []Action `json:"actions"`
	// List is a new msg.list.
	List *ListInput `json:"list"`
	// Voicemail: the unanswered call the message was left for. A bridge
	// sends it in its portals; a person for their own call (takesVoicemail).
	Voicemail *Voicemail `json:"voicemail"`
	// Interaction is set on a bot's answer (spec §11.7). Not from JSON.
	Interaction *InteractionRef `json:"-"`
	// XMPPID is the id attribute an XMPP client or gateway gave the
	// message, recorded in the same transaction so that no reader sees the
	// message before it. Not from JSON.
	XMPPID string `json:"-"`
}

// Origin is where a bridged message came from (spec §6.5, §10.4).
type Origin struct {
	Net        string `json:"net"`
	RemoteID   string `json:"remote_id,omitempty"`
	RemoteFrom string `json:"remote_from,omitempty"`
	Line       string `json:"line,omitempty"`
	Imported   bool   `json:"imported,omitempty"`
}

// Persistent reports whether the message is stored (persist defaults to true).
func (in *SendInput) Persistent() bool { return in.Persist == nil || *in.Persist }

const (
	maxText  = 16000 // code points: body.text and fallback
	maxRefs  = 65536 // bytes: all of a body's hrefs and addrs together
	maxSpans = 500
	maxFiles = 20
	maxTxn   = 128
)

var extType = regexp.MustCompile(`^[a-z0-9-]+(\.[a-z0-9-]+){2,}$`)

// Validate checks a send request against the spec, before any SQL.
func (in *SendInput) Validate() error {
	if in.Txn == "" || len(in.Txn) > maxTxn {
		return herr.BadRequestf("txn is required (1-128 bytes)")
	}
	switch {
	case strings.HasPrefix(in.Type, "hfcp."):
		return herr.BadRequestf("message types starting with hfcp. are written by the server")
	case in.Type == "msg.text":
		if in.Body == nil || strings.TrimSpace(in.Body.Text) == "" {
			return herr.BadRequestf("msg.text needs body.text")
		}
	case in.Type == "msg.file":
		if len(in.Files) == 0 {
			return herr.BadRequestf("msg.file needs at least one file")
		}
	case cardKinds[in.Type].start != nil:
		if in.Body != nil || len(in.Files) > 0 || !in.Persistent() {
			return herr.BadRequestf("a " + in.Type + " has no body or files, and is stored")
		}
		if _, err := cardKinds[in.Type].start(in); err != nil {
			return err
		}
	case extType.MatchString(in.Type):
		if in.Fallback == nil || strings.TrimSpace(*in.Fallback) == "" {
			return herr.BadRequestf("extension types need fallback text")
		}
	default:
		return herr.BadRequestf("unknown message type")
	}
	if in.Fallback != nil && utf8.RuneCountInString(*in.Fallback) > maxText {
		return herr.BadRequestf("fallback is too long")
	}
	if in.Body != nil {
		if err := in.Body.Validate(); err != nil {
			return err
		}
	}
	if v := in.Voicemail; v != nil && (in.Type != "msg.file" || len(in.Files) != 1 || !ids.ValidCall(v.Call) || v.Seconds < 0 || v.Seconds > 3600) {
		return herr.BadRequestf("a voicemail is a msg.file with one audio file, the call it was left for and its length in seconds")
	}
	if len(in.Files) > maxFiles {
		return herr.BadRequestf("at most 20 files")
	}
	for _, f := range in.Files {
		if !ids.ValidFile(f.ID) {
			return herr.BadRequestf("bad file id")
		}
		if utf8.RuneCountInString(f.Name) > 255 {
			return herr.BadRequestf("file name too long")
		}
	}
	if !in.Persistent() && len(in.Files) > 0 {
		return herr.BadRequestf("ephemeral messages can't carry files")
	}
	if in.Actions != nil {
		if err := validActions(in.Actions); err != nil {
			return err
		}
		if !in.Persistent() {
			return herr.BadRequestf("ephemeral messages can't carry buttons")
		}
	}
	if in.ReplyTo != nil && !ids.ValidMessage(*in.ReplyTo) {
		return herr.BadRequestf("bad reply_to")
	}
	if o := in.Origin; o != nil {
		if !netRE.MatchString(o.Net) || len(o.RemoteID) > 255 || len(o.RemoteFrom) > 255 || len(o.Line) > 64 ||
			!utf8.ValidString(o.RemoteID+o.RemoteFrom+o.Line) {
			return herr.BadRequestf("bad origin")
		}
		if !in.Persistent() {
			return herr.BadRequestf("bridged messages are stored")
		}
	}
	return nil
}

// netRE is a network name (spec §10.1): origin.net and a bridge's net.
var netRE = regexp.MustCompile(`^[a-z0-9-]{1,32}$`)

// Validate checks text length and span offsets (code points, e exclusive).
func (b *Body) Validate() error {
	if !utf8.ValidString(b.Text) {
		return herr.BadRequestf("body.text must be UTF-8")
	}
	n := utf8.RuneCountInString(b.Text)
	if n > maxText {
		return herr.BadRequestf("body.text is too long")
	}
	if len(b.Spans) > maxSpans {
		return herr.BadRequestf("too many spans")
	}
	refs := 0
	for _, sp := range b.Spans {
		if refs += len(sp.Href) + len(sp.Addr); refs > maxRefs {
			return herr.BadRequestf("the spans' links and addresses are too long")
		}
		if sp.S < 0 || sp.E < sp.S || sp.E > n {
			return herr.BadRequestf("span offsets out of range")
		}
		switch sp.T {
		case "bold", "italic", "underline", "strike", "spoiler", "code", "codeblock":
			if len(sp.Lang) > 32 {
				return herr.BadRequestf("span lang too long")
			}
		case "link":
			u, err := url.Parse(sp.Href)
			if err != nil || (u.Scheme != "https" && u.Scheme != "http" && u.Scheme != "mailto") {
				return herr.BadRequestf("link spans need an http, https or mailto href")
			}
		case "mention":
			if sp.Addr == "" {
				return herr.BadRequestf("mention spans need addr")
			}
		default:
			return herr.BadRequestf("unknown span type")
		}
	}
	b.Trim()
	return nil
}

// Trim removes leading and trailing whitespace from b.Text and shifts any
// formatting/mention span offsets to match the trimmed text.
func (b *Body) Trim() {
	if b == nil || b.Text == "" {
		return
	}
	trimmedLeft := strings.TrimLeftFunc(b.Text, unicode.IsSpace)
	leadRunes := utf8.RuneCountInString(b.Text) - utf8.RuneCountInString(trimmedLeft)
	trimmed := strings.TrimRightFunc(trimmedLeft, unicode.IsSpace)
	if trimmed == b.Text {
		return
	}
	b.Text = trimmed
	if len(b.Spans) == 0 {
		return
	}
	newLen := utf8.RuneCountInString(trimmed)
	kept := b.Spans[:0]
	for _, sp := range b.Spans {
		sp.S -= leadRunes
		sp.E -= leadRunes
		if sp.S < 0 {
			sp.S = 0
		}
		if sp.E > newLen {
			sp.E = newLen
		}
		if sp.S < sp.E {
			kept = append(kept, sp)
		}
	}
	if len(kept) == 0 {
		b.Spans = nil
	} else {
		b.Spans = kept
	}
}

// MaxReactions is how many different reactions one person puts on a message
// (spec §7): each is an event, and the message carries them all.
const MaxReactions = 20

// ValidReactionKey: one grapheme, 1-64 bytes, no whitespace or control characters.
func ValidReactionKey(k string) bool {
	if len(k) == 0 || len(k) > 64 || !utf8.ValidString(k) {
		return false
	}
	for _, r := range k {
		if r < 0x20 || r == 0x7f || r == ' ' {
			return false
		}
	}
	return uniseg.GraphemeClusterCount(k) == 1
}
