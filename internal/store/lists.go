// SPDX-License-Identifier: AGPL-3.0-or-later

package store

import (
	"context"
	"encoding/json"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"homewren/internal/herr"
)

// Shared lists (spec §6.5): a card (cards.go) whose items everyone in the
// conversation adds, ticks off and clears. Every change names an item, never
// the whole list, so two people editing at once can't undo each other.

const TypeList = "msg.list"

// FeatLists is a conversation where everyone can change lists (spec §2.1).
const FeatLists = "lists"

const (
	maxListTitle = 100 // code points
	maxItem      = 200
	maxItems     = 200
	// maxGone is how many removed items' ids are remembered.
	maxGone = 500
)

var itemID = regexp.MustCompile(`^[A-Za-z0-9_-]{1,64}$`)

// List is a message's list as served.
type List struct {
	Title string     `json:"title"`
	Items []ListItem `json:"items"`
}

type ListItem struct {
	ID   string `json:"id"`
	Text string `json:"text"`
	Done bool   `json:"done"`
}

// listState is what is stored: the list, and the ids of removed items without
// their text, so an "add" that arrives late or twice doesn't bring one back.
type listState struct {
	List
	Gone []string `json:"gone,omitempty"`
}

// ListInput is a new list.
type ListInput struct {
	Title string   `json:"title"`
	Items []string `json:"items"`
}

func init() {
	addCard(TypeList, FeatLists, cardKind{start: startList, text: listText, serve: serveList, adopt: adoptList, keeps: sameList})
}

// listLine is a title or an item: one line of 1 to max code points.
func listLine(s string, max int) (string, error) {
	s = strings.TrimSpace(s)
	if n := len([]rune(s)); n == 0 || n > max || strings.ContainsAny(s, "\r\n\x00") {
		return "", herr.BadRequestf("a list's title and items are lines of 1 to " + strconv.Itoa(max) + " characters")
	}
	return s, nil
}

func startList(in *SendInput) (any, error) {
	if in.List == nil {
		return nil, herr.BadRequestf("a msg.list needs list")
	}
	l := &listState{List: List{Items: []ListItem{}}}
	var err error
	if l.Title, err = listLine(in.List.Title, maxListTitle); err != nil {
		return nil, err
	}
	if len(in.List.Items) > maxItems {
		return nil, herr.BadRequestf("a list has at most 200 items")
	}
	for i, t := range in.List.Items {
		if t, err = listLine(t, maxItem); err != nil {
			return nil, err
		}
		l.Items = append(l.Items, ListItem{ID: strconv.Itoa(i + 1), Text: t})
	}
	return l, nil
}

func listText(state []byte) (string, error) {
	var l listState
	if err := json.Unmarshal(state, &l); err != nil {
		return "", err
	}
	var b strings.Builder
	b.WriteString("List: " + l.Title)
	for _, done := range []bool{false, true} {
		for _, it := range l.Items {
			if it.Done == done {
				b.WriteString(map[bool]string{false: "\n☐ ", true: "\n☑ "}[done] + it.Text)
			}
		}
	}
	return b.String(), nil
}

func serveList(_ *Store, m *Message, state []byte, _ string) error {
	var l listState
	if err := json.Unmarshal(state, &l); err != nil {
		return err
	}
	m.List = &l.List
	return nil
}

func adoptList(_ *Store, m *Message) (any, error) {
	if m.List == nil {
		return nil, nil
	}
	in := &ListInput{Title: m.List.Title}
	seen := map[string]bool{}
	for _, it := range m.List.Items {
		if !itemID.MatchString(it.ID) || seen[it.ID] {
			return nil, herr.BadRequestf("bad item id")
		}
		seen[it.ID] = true
		in.Items = append(in.Items, it.Text)
	}
	st, err := startList(&SendInput{List: in})
	if err != nil {
		return nil, err
	}
	l := st.(*listState)
	for i, it := range m.List.Items {
		l.Items[i].ID, l.Items[i].Done = it.ID, it.Done
	}
	return l, nil
}

func sameList(old, now []byte) bool {
	var a, b listState
	return json.Unmarshal(old, &a) == nil && json.Unmarshal(now, &b) == nil && a.Title == b.Title
}

// changeList changes a list; change returns false to leave it as it is.
func (s *Store) changeList(ctx context.Context, me User, msgID string, change func(l *listState) (bool, error)) (*Message, int64, error) {
	return s.changeCard(ctx, me, msgID, TypeList, func(state []byte, _, _ string) (any, error) {
		var l listState
		if err := json.Unmarshal(state, &l); err != nil {
			return nil, err
		}
		if ok, err := change(&l); err != nil || !ok {
			return nil, err
		}
		return l, nil
	})
}

// PutItem changes an item's text or tick, or adds it when the id is new. An
// id that was removed stays removed.
func (s *Store) PutItem(ctx context.Context, me User, msgID, id string, text *string, done *bool) (*Message, int64, error) {
	if !itemID.MatchString(id) {
		return nil, 0, herr.BadRequestf("item is an id of 1 to 64 letters, digits, - and _")
	}
	if text != nil {
		t, err := listLine(*text, maxItem)
		if err != nil {
			return nil, 0, err
		}
		text = &t
	}
	return s.changeList(ctx, me, msgID, func(l *listState) (bool, error) {
		if slices.Contains(l.Gone, id) {
			return false, nil
		}
		at := slices.IndexFunc(l.Items, func(it ListItem) bool { return it.ID == id })
		if at < 0 {
			if text == nil {
				return false, herr.NotFoundf("no such item")
			}
			if len(l.Items) >= maxItems {
				return false, herr.BadRequestf("a list has at most 200 items")
			}
			l.Items = append(l.Items, ListItem{ID: id})
			at = len(l.Items) - 1
		}
		if text != nil {
			l.Items[at].Text = *text
		}
		if done != nil {
			l.Items[at].Done = *done
		}
		return true, nil // changeCard sees when nothing changed
	})
}

// RemoveItems removes items by id. With ticked, only those still ticked:
// "clear ticked" must not take one that someone just unticked.
func (s *Store) RemoveItems(ctx context.Context, me User, msgID string, ids []string, ticked bool) (*Message, int64, error) {
	return s.changeList(ctx, me, msgID, func(l *listState) (bool, error) {
		n := len(l.Items)
		l.Items = slices.DeleteFunc(l.Items, func(it ListItem) bool {
			if !slices.Contains(ids, it.ID) || (ticked && !it.Done) {
				return false
			}
			l.Gone = append(l.Gone, it.ID)
			return true
		})
		if over := len(l.Gone) - maxGone; over > 0 {
			l.Gone = l.Gone[over:]
		}
		return len(l.Items) != n, nil
	})
}
