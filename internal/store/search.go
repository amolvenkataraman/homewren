// SPDX-License-Identifier: AGPL-3.0-or-later

package store

import (
	"context"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"
	"unicode"

	"github.com/jackc/pgx/v5"

	"homewren/internal/herr"
	"homewren/internal/textfold"
)

// SearchQuery is a search (spec §7, GET /search). At least one of Text and
// the filters is set.
type SearchQuery struct {
	Text    string
	Conv    string // only this conversation
	From    string // only from this address; "me" is the viewer
	Has     string // only with one of searchHas
	After   time.Time
	Before  time.Time
	Similar bool   // then other spellings too, after the exact matches
	Cursor  string // SearchResult.Next of the page before
	Limit   int
}

// SearchMatch says how the message at the same place was found.
type SearchMatch struct {
	// Similar: written another way than what was searched for.
	Similar bool `json:"similar,omitempty"`
	// Marks are the matching pieces of the message's text (body.text, or its
	// fallback if it has none), in code points, end exclusive.
	Marks []textfold.Span `json:"marks,omitempty"`
}

// SearchResult is a page of a search: exact matches newest first, then
// similar ones newest first.
type SearchResult struct {
	Messages []*Message    `json:"messages"`
	Matches  []SearchMatch `json:"matches"`
	Next     string        `json:"next,omitempty"`
}

const (
	// searchRecent: how many of the newest messages are looked through
	// before asking the word indexes. A common word fills a page from them.
	searchRecent = 4000
	// searchMarksOnly: how far back a search for nothing but punctuation
	// goes; no index has it.
	searchMarksOnly = 50000
	// Of the messages the index of spellings gives, how many are looked at
	// at once, and for one page.
	similarBatch, similarMost = 400, 2400

	hasText = `(m.body->>'text')`
	// Also the condition of an index (migration 0073).
	hasLink = hasText + ` ~* 'https?://'`
)

// searchHas are the kinds of message to ask for with has=. Files are those
// people send: a call's recording isn't one.
var searchHas = map[string]string{
	"image":     hasFile("image/"),
	"video":     hasFile("video/"),
	"audio":     hasFile("audio/") + ` AND m.voicemail IS NULL`,
	"file":      `m.files <> '[]' AND m.voicemail IS NULL AND m.recording IS NULL AND NOT ` + everyFile("image/"),
	"link":      hasLink,
	"voicemail": `m.voicemail IS NOT NULL`,
}

func hasFile(mime string) string {
	return `m.files <> '[]' AND m.recording IS NULL AND EXISTS (SELECT 1 FROM jsonb_array_elements(m.files) f WHERE f->>'mime' LIKE '` + mime + `%')`
}

func everyFile(mime string) string {
	return `NOT EXISTS (SELECT 1 FROM jsonb_array_elements(m.files) f WHERE f->>'mime' NOT LIKE '` + mime + `%')`
}

// args collects a query's parameters.
type args []any

func (a *args) add(v any) string {
	*a = append(*a, v)
	return "$" + strconv.Itoa(len(*a))
}

// searchPos is a place in the results: every result after it is older.
type searchPos struct {
	similar bool
	at      time.Time
	id      string
}

func (p searchPos) String() string {
	tier := "e"
	if p.similar {
		tier = "s"
	}
	if p.id == "" {
		return tier
	}
	return fmt.Sprintf("%s.%d.%s", tier, p.at.UnixMicro(), p.id)
}

func parseSearchPos(s string) (p searchPos, err error) {
	bad := herr.BadRequestf("bad cursor")
	if s == "" {
		return p, nil
	}
	tier, rest, more := strings.Cut(s, ".")
	if tier != "e" && tier != "s" {
		return p, bad
	}
	p.similar = tier == "s"
	if !more {
		return p, nil
	}
	us, id, ok := strings.Cut(rest, ".")
	n, err := strconv.ParseInt(us, 10, 64)
	if !ok || err != nil || id == "" || strings.ContainsRune(id, 0) {
		return p, bad
	}
	p.at, p.id = time.UnixMicro(n), id
	return p, nil
}

// hit is one found message before it is loaded.
type hit struct {
	id string
	at time.Time
	SearchMatch
}

// Search is Find for exact words only.
func (s *Store) Search(ctx context.Context, viewerID, q, convID string, limit int) ([]*Message, error) {
	r, err := s.Find(ctx, viewerID, SearchQuery{Text: q, Conv: convID, Limit: limit})
	if err != nil {
		return nil, err
	}
	return r.Messages, nil
}

// Find finds messages the viewer can see. Every message it returns passed
// visibleMsg, the rule history and files follow too; what comes before that
// in the queries only makes them fast.
func (s *Store) Find(ctx context.Context, viewerID string, q SearchQuery) (*SearchResult, error) {
	out := &SearchResult{Messages: []*Message{}, Matches: []SearchMatch{}}
	q.Text = strings.TrimSpace(q.Text)
	if q.Text == "" && q.From == "" && q.Has == "" && q.After.IsZero() && q.Before.IsZero() {
		return nil, herr.BadRequestf("q is required")
	}
	if len(q.Text) > 2000 {
		return nil, herr.BadRequestf("q is too long")
	}
	if _, ok := searchHas[q.Has]; q.Has != "" && !ok {
		return nil, herr.BadRequestf("has is one of image, video, audio, file, link, voicemail")
	}
	pos, err := parseSearchPos(q.Cursor)
	if err != nil {
		return nil, err
	}
	f := &finder{s: s, viewer: viewerID, q: q}
	if q.From == "me" {
		f.sender = viewerID
	} else if q.From != "" {
		// Someone unknown wrote nothing; whether they exist isn't said.
		m, _, err := s.userIDsByAddr(ctx, s.Pool, []string{q.From})
		var he *herr.Error
		if errors.As(err, &he) {
			return out, nil
		} else if err != nil {
			return nil, err
		}
		for _, id := range m {
			f.sender = id
		}
	}
	if f.convs, err = s.searchConvs(ctx, viewerID, q.Conv); err != nil || len(f.convs) == 0 {
		return out, err
	}

	var hits []hit
	if !pos.similar {
		if hits, err = f.exact(ctx, pos, q.Limit+1); err != nil {
			return nil, err
		}
		if len(hits) > q.Limit {
			hits = hits[:q.Limit]
			last := hits[q.Limit-1]
			out.Next = searchPos{at: last.at, id: last.id}.String()
		}
		pos = searchPos{similar: true}
	}
	if q.Similar && q.Text != "" && out.Next == "" && !s.SearchIndexOff {
		more, next, err := f.similar(ctx, pos, q.Limit-len(hits))
		if err != nil {
			return nil, err
		}
		hits, out.Next = append(hits, more...), next
	}

	idList := make([]string, len(hits))
	for i, h := range hits {
		idList[i] = h.id
	}
	ms, err := s.loadMessages(ctx, s.Pool, viewerID, idList)
	if err != nil {
		return nil, err
	}
	for _, h := range hits {
		m := ms[h.id]
		if m == nil || m.Deleted { // gone since
			continue
		}
		if !h.Similar && q.Text != "" {
			h.Marks = textfold.Exact(q.Text, m.text())
		}
		out.Messages = append(out.Messages, m)
		out.Matches = append(out.Matches, h.SearchMatch)
	}
	return out, nil
}

// text is what a message says: its body, or else what was said in it, or its
// fallback.
func (m *Message) text() string {
	if m.Body != nil && m.Body.Text != "" {
		return m.Body.Text
	}
	if m.Transcript != nil {
		return m.Transcript.Text
	}
	return deref(m.Fallback)
}

// searchConvs lists the conversations the viewer can see anything of (or the
// one asked for, if it is one of them).
func (s *Store) searchConvs(ctx context.Context, viewerID, only string) ([]string, error) {
	rows, err := s.Pool.Query(ctx, `SELECT c FROM (
		SELECT conv_id AS c FROM members WHERE user_id = $1 AND hold IS NULL
		UNION SELECT pc.id FROM bridges pb JOIN conversations pc ON pc.bridge_id = pb.id WHERE pb.user_id = $1) x
		WHERE $2 = '' OR c = $2`, viewerID, only)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, pgx.RowTo[string])
}

type finder struct {
	s      *Store
	viewer string
	sender string
	convs  []string
	q      SearchQuery
}

// where is the filters as SQL on messages m, for results after pos.
func (f *finder) where(a *args, pos searchPos) string {
	w := `NOT m.deleted AND m.conv_id = ANY(` + a.add(f.convs) + `)`
	if f.sender != "" {
		w += ` AND m.sender_id = ` + a.add(f.sender)
	}
	if f.q.Has != "" {
		w += ` AND ` + searchHas[f.q.Has]
	}
	if !f.q.After.IsZero() {
		w += ` AND m.recv_at >= ` + a.add(f.q.After)
	}
	if !f.q.Before.IsZero() {
		w += ` AND m.recv_at < ` + a.add(f.q.Before)
	}
	if pos.id != "" {
		w += ` AND (m.recv_at, m.id) < (` + a.add(pos.at) + `, ` + a.add(pos.id) + `)`
	}
	return w
}

func likeAny(s string) string {
	return "%" + strings.NewReplacer(`\`, `\\`, `%`, `\%`, `_`, `\_`).Replace(s) + "%"
}

// exactText is the text as typed, as SQL on messages m: whole words
// (full-text), or any substring. Up to two letters, which the substring index
// can't look up, are the beginning of a word instead; scripts written without
// spaces have their own index entries (grams).
func (f *finder) exactText(a *args) (cond string, grams []int32, indexed bool) {
	sub := func(s string) string {
		p := a.add(likeAny(s))
		return `(` + hasText + ` ILIKE ` + p + ` OR m.fallback ILIKE ` + p + ` OR m.transcript ILIKE ` + p + `)`
	}
	if f.s.SearchIndexOff {
		return sub(f.q.Text), nil, false
	}
	words := func(q string) string {
		return `(m.tsv @@ ` + q + ` OR to_tsvector('simple', m.transcript) @@ ` + q + `)`
	}
	trigrams, grams, _ := textfold.Pieces(f.q.Text)
	if trigrams {
		return `(` + words(`websearch_to_tsquery('simple', `+a.add(f.q.Text)+`)`) + ` OR ` + sub(f.q.Text) + `)`, nil, true
	}
	var and, starts []string
	for _, field := range strings.Fields(f.q.Text) {
		if _, g, w := textfold.Pieces(field); len(g) > 0 || len(w) == 0 {
			and = append(and, sub(field))
			continue
		}
		for _, w := range strings.FieldsFunc(field, func(r rune) bool { return !unicode.IsLetter(r) && !unicode.IsMark(r) && !unicode.IsDigit(r) }) {
			starts = append(starts, `'`+w+`':*`)
		}
	}
	if len(starts) > 0 {
		and = append(and, words(`to_tsquery('simple', `+a.add(strings.Join(starts, " & "))+`)`))
	}
	return `(` + strings.Join(and, ` AND `) + `)`, grams, len(starts)+len(grams) > 0
}

// Every query is planned for its own words (CacheDescribe): a prepared
// statement gets one plan for all words, a bad one for rare ones.
func (f *finder) hits(ctx context.Context, sql string, a args) ([]hit, error) {
	return collectHits(f.s.Pool.Query(ctx, sql, append([]any{pgx.QueryExecModeCacheDescribe}, a...)...))
}

func collectHits(rows pgx.Rows, err error) ([]hit, error) {
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, func(r pgx.CollectableRow) (h hit, err error) {
		err = r.Scan(&h.id, &h.at)
		return
	})
}

// What visibleMsg needs to know of a message.
const searchCols = `m.id, m.recv_at, m.conv_id, m.seq, m.sender_id, m.to_bots`

const newestFirst = ` ORDER BY m.recv_at DESC, m.id DESC`

func (f *finder) exact(ctx context.Context, pos searchPos, limit int) ([]hit, error) {
	a := args{f.viewer}
	w := f.where(&a, pos)
	end := visibleMsg + newestFirst + ` LIMIT ` + a.add(limit)
	if f.q.Text == "" {
		return f.hits(ctx, `SELECT m.id, m.recv_at FROM messages m WHERE `+w+` AND `+end, a)
	}
	text, grams, indexed := f.exactText(&a)
	// First the newest messages: a common word fills the page from them.
	recent := searchRecent
	if !indexed {
		recent = searchMarksOnly
	}
	hits, err := f.hits(ctx, `SELECT m.id, m.recv_at FROM (SELECT `+searchCols+` FROM (SELECT * FROM messages m WHERE `+w+newestFirst+
		` LIMIT `+strconv.Itoa(recent)+`) m WHERE `+text+newestFirst+`) m WHERE `+end, a)
	if err != nil || len(hits) == limit || !indexed {
		return hits, err
	}
	// Then everything, by the word indexes. MATERIALIZED: Postgres expects
	// common words and would again go through the messages by date.
	if len(grams) > 0 {
		text += ` AND m.id IN (SELECT message_id FROM message_words WHERE keys @> ` + a.add(grams) + `)`
	}
	old, err := f.hits(ctx, `WITH found AS MATERIALIZED (SELECT `+searchCols+` FROM messages m WHERE `+w+` AND `+text+`)
		SELECT m.id, m.recv_at FROM (SELECT * FROM found m`+newestFirst+`) m WHERE `+end, a)
	if err != nil || len(grams) == 0 {
		return old, err
	}
	// The characters' index may be a moment behind the newest messages.
	seen := map[string]bool{}
	for _, h := range hits {
		seen[h.id] = true
	}
	for _, h := range old {
		if !seen[h.id] && len(hits) < limit {
			hits = append(hits, h)
		}
	}
	return hits, nil
}

// similar finds messages with the words written another way that aren't exact
// matches. The index gives candidates; the words themselves decide.
func (f *finder) similar(ctx context.Context, pos searchPos, limit int) (out []hit, next string, err error) {
	q, ok := textfold.ParseQuery(f.q.Text)
	if !ok {
		return nil, "", nil
	}
	if ok, err := f.s.catchUpWords(ctx); err != nil || !ok {
		return nil, "", err
	}
	for looked := 0; ; {
		a := args{}
		sql := `SELECT message_id, recv_at FROM message_words WHERE true`
		for _, any := range q.Entries() {
			sql += ` AND keys && ` + a.add(any)
		}
		if !f.q.After.IsZero() {
			sql += ` AND recv_at >= ` + a.add(f.q.After)
		}
		if !f.q.Before.IsZero() {
			sql += ` AND recv_at < ` + a.add(f.q.Before)
		}
		if pos.id != "" {
			sql += ` AND (recv_at, message_id) < (` + a.add(pos.at) + `, ` + a.add(pos.id) + `)`
		}
		cands, err := f.candidates(ctx, sql+` ORDER BY recv_at DESC, message_id DESC LIMIT `+a.add(similarMost), a)
		if err != nil {
			return nil, "", err
		}
		for len(cands) > 0 {
			batch := cands[:min(similarBatch, len(cands))]
			cands = cands[len(batch):]
			ok, err := f.check(ctx, q, batch)
			if err != nil {
				return nil, "", err
			}
			for _, h := range ok {
				if len(out) == limit {
					return out, pos.String(), nil
				}
				out = append(out, h)
				pos = searchPos{similar: true, at: h.at, id: h.id}
			}
			if looked += len(batch); looked >= similarMost {
				last := batch[len(batch)-1]
				return out, searchPos{similar: true, at: last.at, id: last.id}.String(), nil
			}
		}
		return out, "", nil
	}
}

// candidates reads the index of spellings. Postgres adds up how common each
// entry of a word is, though they are mostly of the same messages, and would
// then read the whole table: a second instead of a tenth.
func (f *finder) candidates(ctx context.Context, sql string, a args) (out []hit, err error) {
	err = pgx.BeginTxFunc(ctx, f.s.Pool, pgx.TxOptions{AccessMode: pgx.ReadOnly}, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, `SET LOCAL enable_seqscan = off`); err != nil {
			return err
		}
		out, err = collectHits(tx.Query(ctx, sql, append([]any{pgx.QueryExecModeCacheDescribe}, a...)...))
		return err
	})
	return out, err
}

// check keeps, of some candidates, those the viewer may see, that the filters
// allow and that say the words another way.
func (f *finder) check(ctx context.Context, q textfold.Query, cands []hit) ([]hit, error) {
	idList := make([]string, len(cands))
	for i, h := range cands {
		idList[i] = h.id
	}
	a := args{f.viewer}
	w := f.where(&a, searchPos{})
	text, _, _ := f.exactText(&a)
	rows, err := f.s.Pool.Query(ctx, `SELECT m.id, m.recv_at, coalesce(m.body->>'text', ''), coalesce(m.transcript, ''), coalesce(m.fallback, '') FROM messages m
		WHERE m.id = ANY(`+a.add(idList)+`) AND `+w+` AND coalesce(NOT `+text+`, true) AND `+visibleMsg+newestFirst,
		append([]any{pgx.QueryExecModeCacheDescribe}, a...)...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []hit
	for rows.Next() {
		var h hit
		var texts [3]string // the first there is, is shown
		if err := rows.Scan(&h.id, &h.at, &texts[0], &texts[1], &texts[2]); err != nil {
			return nil, err
		}
		h.Similar = true
		shown := true
		for _, text := range texts {
			if text == "" {
				continue
			}
			if marks, ok := q.Match(text); ok {
				if shown { // marks are for the text shown
					h.Marks = marks
				}
				out = append(out, h)
				break
			}
			shown = false
		}
	}
	return out, rows.Err()
}
