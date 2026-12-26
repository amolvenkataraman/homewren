// SPDX-License-Identifier: AGPL-3.0-or-later

package store

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"unicode/utf8"

	"homewren/internal/herr"
)

// Polls (spec §6.5): a question with choices, a card (cards.go). Votes are
// open, like reactions: everyone sees who chose what.

const TypePoll = "msg.poll"

// FeatPolls is a conversation where everyone can vote (spec §2.1).
const FeatPolls = "polls"

const (
	maxQuestion    = 300 // code points
	maxChoice      = 100
	maxChoices     = 12
	maxPollVoters  = 1000 // per choice, from another server
	maxCardAddress = 320  // bytes
)

// Poll is a message's poll as served.
type Poll struct {
	Question string       `json:"question"`
	Options  []PollOption `json:"options"`
	Multiple bool         `json:"multiple"` // several choices each
	Closed   bool         `json:"closed"`
}

type PollOption struct {
	Text  string   `json:"text"`
	Votes []string `json:"votes"` // addresses, in the order they voted; stored bare (storedAddr)
}

// PollInput is a new poll.
type PollInput struct {
	Question string   `json:"question"`
	Options  []string `json:"options"`
	Multiple bool     `json:"multiple"`
}

func init() {
	addCard(TypePoll, FeatPolls, cardKind{start: startPoll, text: pollText, serve: servePoll, adopt: adoptPoll, keeps: samePoll})
}

// line is one line of text, trimmed, of at most max code points; ok is false
// when it is empty, too long or not one line.
func line(s string, max int) (string, bool) {
	s = strings.TrimSpace(s)
	return s, s != "" && utf8.ValidString(s) && utf8.RuneCountInString(s) <= max && !strings.ContainsAny(s, "\r\n\x00")
}

func startPoll(in *SendInput) (any, error) {
	if in.Poll == nil {
		return nil, herr.BadRequestf("a msg.poll needs poll")
	}
	p := &Poll{Multiple: in.Poll.Multiple}
	var ok bool
	if p.Question, ok = line(in.Poll.Question, maxQuestion); !ok {
		return nil, herr.BadRequestf("a poll needs a question of one line, at most 300 characters")
	}
	if n := len(in.Poll.Options); n < 2 || n > maxChoices {
		return nil, herr.BadRequestf("a poll has 2 to 12 options")
	}
	seen := map[string]bool{}
	for _, o := range in.Poll.Options {
		text, ok := line(o, maxChoice)
		if !ok || seen[strings.ToLower(text)] {
			return nil, herr.BadRequestf("a poll's options are different lines of 1 to 100 characters")
		}
		seen[strings.ToLower(text)] = true
		p.Options = append(p.Options, PollOption{Text: text, Votes: []string{}})
	}
	return p, nil
}

func pollText(state []byte) (string, error) {
	var p Poll
	if err := json.Unmarshal(state, &p); err != nil {
		return "", err
	}
	var b strings.Builder
	b.WriteString("Poll: " + p.Question)
	if p.Closed {
		b.WriteString(" (closed)")
	}
	for _, o := range p.Options {
		fmt.Fprintf(&b, "\n• %s", o.Text)
		if n := len(o.Votes); n > 0 {
			fmt.Fprintf(&b, " (%d)", n)
		}
	}
	return b.String(), nil
}

func servePoll(s *Store, m *Message, state []byte, fed string) error {
	m.Poll = &Poll{}
	if err := json.Unmarshal(state, m.Poll); err != nil {
		return err
	}
	for _, o := range m.Poll.Options {
		for i, v := range o.Votes {
			o.Votes[i] = s.addr(v, fed)
		}
	}
	return nil
}

func adoptPoll(s *Store, m *Message) (any, error) {
	if m.Poll == nil {
		return nil, nil
	}
	in := &PollInput{Question: m.Poll.Question, Multiple: m.Poll.Multiple}
	for _, o := range m.Poll.Options {
		in.Options = append(in.Options, o.Text)
	}
	st, err := startPoll(&SendInput{Poll: in})
	if err != nil {
		return nil, err
	}
	p := st.(*Poll)
	p.Closed = m.Poll.Closed
	for i, o := range m.Poll.Options {
		if len(o.Votes) > maxPollVoters {
			return nil, herr.BadRequestf("too many votes")
		}
		for _, v := range o.Votes {
			if len(v) <= maxCardAddress {
				p.Options[i].Votes = append(p.Options[i].Votes, s.storedAddr(v))
			}
		}
	}
	return p, nil
}

func samePoll(old, now []byte) bool {
	var a, b Poll
	if json.Unmarshal(old, &a) != nil || json.Unmarshal(now, &b) != nil {
		return false
	}
	return a.Question == b.Question && a.Multiple == b.Multiple &&
		slices.EqualFunc(a.Options, b.Options, func(x, y PollOption) bool { return x.Text == y.Text })
}

// Vote sets the options (by place, from 0) the member chooses in a poll; none
// takes their vote back. Sending the same again changes nothing.
func (s *Store) Vote(ctx context.Context, me User, msgID string, options []int) (*Message, int64, error) {
	return s.changeCard(ctx, me, msgID, TypePoll, func(state []byte, _, _ string) (any, error) {
		var p Poll
		if err := json.Unmarshal(state, &p); err != nil {
			return nil, err
		}
		if len(options) > 1 && !p.Multiple {
			return nil, herr.BadRequestf("this poll takes one choice")
		}
		for _, o := range options {
			if o < 0 || o >= len(p.Options) {
				return nil, herr.BadRequestf("no such option")
			}
		}
		changed := false
		for i := range p.Options {
			o := &p.Options[i]
			at, want := slices.Index(o.Votes, me.Addr), slices.Contains(options, i)
			switch {
			case want && at < 0:
				o.Votes = append(o.Votes, me.Addr)
				changed = true
			case !want && at >= 0:
				o.Votes = slices.Delete(o.Votes, at, at+1)
				changed = true
			}
		}
		if !changed {
			return nil, nil
		}
		if p.Closed {
			return nil, herr.Forbiddenf("this poll is closed")
		}
		return p, nil
	})
}

// ClosePoll ends a poll (its sender or an owner): the result stays.
func (s *Store) ClosePoll(ctx context.Context, me User, msgID string) (*Message, int64, error) {
	return s.changeCard(ctx, me, msgID, TypePoll, func(state []byte, sender, role string) (any, error) {
		if sender != me.ID && role != "owner" {
			return nil, herr.Forbiddenf("only who asked, or an owner, can close a poll")
		}
		var p Poll
		if err := json.Unmarshal(state, &p); err != nil || p.Closed {
			return nil, err
		}
		p.Closed = true
		return p, nil
	})
}
