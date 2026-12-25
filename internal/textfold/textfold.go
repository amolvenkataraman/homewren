// SPDX-License-Identifier: AGPL-3.0-or-later

// Package textfold lets search find a word written another way: misspelled
// ("mysoer" for Mysore), with or without accents ("schluessel" for
// Schlüssel), or in another script ("dadaji" for दादाजी).
//
// Every word gets a key: its sound in Latin letters, without what people
// disagree on when they type (long vowels, doubled letters, kh or k). A
// message is indexed by hashes of its words' keys, of each key with one
// letter left out (two keys that share one of those are a typing mistake
// apart), and, for words in other scripts, of the keys' beginnings. Nothing
// readable is stored. A hash match is only a candidate: Match looks at the
// words themselves.
package textfold

import (
	"hash/fnv"
	"slices"
	"strings"
	"unicode"

	"golang.org/x/text/unicode/norm"
)

// Version changes whenever Index would give other hashes: messages are then
// indexed again.
const Version = 1

const (
	maxWords = 4000 // indexed per message
	maxKey   = 24   // longer words (links, codes) only match whole
	maxStart = 8    // longest indexed beginning
	minTypo  = 5    // shorter keys have too many neighbours to allow mistakes
)

type kind uint8

const (
	word   kind = iota // letters and digits
	gram               // one character of a script without spaces, or an emoji
	abjad_             // a word in Arabic or Hebrew letters
)

type token struct {
	s, e int // rune offsets
	kind kind
	text []rune // lower case, without apostrophes and joiners
}

func isGram(r rune) bool {
	return unicode.Is(unicode.Han, r) || isKana(r) || isHangul(r) || unicode.In(r, unicode.Thai, unicode.Lao, unicode.Khmer, unicode.Myanmar) ||
		unicode.In(r, unicode.So, unicode.Sm, unicode.Sc)
}

func isWordRune(r rune) bool { return unicode.IsLetter(r) || unicode.IsMark(r) || unicode.IsDigit(r) }

// tokens cuts text into words and single characters.
func tokens(text []rune) []token {
	var out []token
	for i := 0; i < len(text); {
		r := text[i]
		if isGram(r) {
			out = append(out, token{i, i + 1, gram, []rune{r}})
			i++
			continue
		}
		if !isWordRune(r) || unicode.Is(unicode.Variation_Selector, r) {
			i++
			continue
		}
		t := token{s: i}
		for ; i < len(text) && !isGram(text[i]); i++ {
			r := text[i]
			if r == 0x200c || r == 0x200d { // joiners inside a word
				continue
			}
			if (r == '\'' || r == '’') && i+1 < len(text) && unicode.IsLetter(text[i+1]) {
				continue // don't → dont
			}
			if !isWordRune(r) {
				break
			}
			t.text = append(t.text, unicode.ToLower(r))
		}
		t.e = i
		if _, ok := abjad[t.text[0]]; ok || unicode.In(t.text[0], unicode.Arabic, unicode.Hebrew) {
			t.kind = abjad_
		}
		out = append(out, t)
	}
	return out
}

func ascii(w []rune) bool {
	return !slices.ContainsFunc(w, func(r rune) bool { return r >= 0x80 })
}

// plain writes a lower-case word in Latin letters, without accents.
func plain(w []rune) string {
	if ascii(w) {
		return string(w)
	}
	if len(w) > 64 { // no word is this long
		w = w[:64]
	}
	w = []rune(norm.NFC.String(string(w)))
	switch {
	case string(w) == "माँ":
		return "maa"
	case isIndic(w[0]):
		return indic(w)
	case isKana(w[0]):
		return kanaLatin(w)
	case isHangul(w[0]):
		return hangulLatin(w)
	}
	var b strings.Builder
	for _, r := range w {
		if s, ok := cyrillic[r]; ok {
			b.WriteString(s)
			continue
		}
		if s, ok := latin[r]; ok {
			b.WriteString(s)
			continue
		}
		for _, d := range norm.NFKD.String(string(r)) {
			if s, ok := greek[d]; ok {
				b.WriteString(s)
			} else if s, ok := latin[d]; ok {
				b.WriteString(s)
			} else if s, ok := cyrillic[d]; ok {
				b.WriteString(s)
			} else if s, ok := abjad[d]; ok {
				b.WriteString(s)
			} else if !unicode.IsMark(d) {
				b.WriteRune(d)
			}
		}
	}
	return b.String()
}

// One sound, several spellings. S is sh, C is ch.
var sounds = strings.NewReplacer(
	"tsch", "C", "sch", "S", "sh", "S", "chh", "C", "tch", "C", "ch", "C", "ck", "k", "ph", "f", "qu", "kv",
	"kh", "k", "gh", "g", "th", "t", "dh", "d", "bh", "b", "jh", "j", "rh", "r", "zh", "z", "wh", "v",
	"ce", "se", "ci", "si", "cy", "si", "c", "k", "q", "k", "w", "v", "x", "ks",
	"aa", "a", "ee", "i", "ii", "i", "oo", "u", "uu", "u", "ou", "u", "ae", "a", "oe", "o", "ue", "u",
	"ie", "i", "ei", "e", "ey", "e", "ay", "ai",
	"nb", "mb", "np", "mp",
)

// key is what stays of a plain word when its spelling doesn't matter.
func key(p string) string {
	k := []byte(sounds.Replace(p))
	out := k[:0]
	for i, c := range k {
		if c == 'y' && (i+1 == len(k) || !strings.ContainsRune("aeiou", rune(k[i+1]))) {
			c = 'i'
		}
		if n := len(out); n > 0 && out[n-1] == c && (c < '0' || c > '9') {
			continue
		}
		out = append(out, c)
	}
	if n := len(out); n > 2 && out[n-1] == 'h' {
		out = out[:n-1]
	}
	return strings.ReplaceAll(string(out), "kS", "ks")
}

// consonants is a key without its vowels, for scripts that don't write them.
func consonants(k string) string {
	return strings.Map(func(r rune) rune {
		if strings.ContainsRune("aeiouyv", r) {
			return -1
		}
		return r
	}, k)
}

// Salts keep the kinds of entry apart.
const (
	saltKey   = '='
	saltStart = '^'
	saltGram  = 'g'
	saltPin   = 'p'
	saltCons  = 'c'
)

func hash(salt byte, s string) int32 {
	h := fnv.New32a()
	h.Write([]byte{salt})
	h.Write([]byte(s))
	return int32(h.Sum32())
}

func hasDigit(s string) bool { return strings.ContainsAny(s, "0123456789") }

// letters reports whether a key is Latin letters only, which may be misspelled.
func letters(k string) bool {
	for i := range len(k) {
		if c := k[i] | 0x20; c < 'a' || c > 'z' {
			return false
		}
	}
	return true
}

// variants adds the key and the key with each letter but the first left out.
func variants(out []int32, k string) []int32 {
	out = append(out, hash(saltKey, k))
	if len(k) < minTypo || len(k) > maxKey || !letters(k) {
		return out
	}
	for i := 1; i < len(k); i++ {
		out = append(out, hash(saltKey, k[:i]+k[i+1:]))
	}
	return out
}

func syllables(r []rune) string {
	s := ""
	for _, c := range r {
		p, ok := pinyin()[c]
		if !ok {
			return ""
		}
		s += p
	}
	return s
}

// Index gives a text's entries for the search index, sorted, each once.
func Index(text string) []int32 {
	rs := []rune(text)
	ts := tokens(rs)
	if len(ts) > maxWords {
		ts = ts[:maxWords]
	}
	var out []int32
	for i, t := range ts {
		if t.kind == gram {
			out = append(out, hash(saltGram, string(t.text)))
			pair := t.text
			if i+1 < len(ts) && ts[i+1].kind == gram && ts[i+1].s == t.e {
				pair = []rune{t.text[0], ts[i+1].text[0]}
				out = append(out, hash(saltGram, string(pair)))
			}
			if s := syllables(t.text); s != "" {
				out = append(out, hash(saltPin, s))
			}
			if s := syllables(pair); s != "" && len(pair) == 2 {
				out = append(out, hash(saltPin, s))
			}
			continue
		}
		k := key(plain(t.text))
		if k == "" {
			continue
		}
		out = variants(out, k)
		if t.kind == abjad_ {
			if c := consonants(k); len(c) >= 2 {
				out = append(out, hash(saltCons, c))
			}
		}
		if letters(k) && !ascii(t.text) { // in Latin letters the substring index does this
			for n := 3; n <= maxStart && n < len(k); n++ {
				out = append(out, hash(saltStart, k[:n]))
			}
		}
	}
	for _, s := range scriptRuns(ts) {
		if k := key(plain(s.text)); k != "" {
			out = variants(out, k)
		}
	}
	slices.Sort(out)
	return slices.Compact(out)
}

// scriptRuns gives the runs of kana and of hangul as whole words, which they
// are when read aloud.
func scriptRuns(ts []token) []token {
	var out []token
	for i := 0; i < len(ts); {
		same := func(r rune) bool { return false }
		if ts[i].kind == gram && isKana(ts[i].text[0]) {
			same = isKana
		} else if ts[i].kind == gram && isHangul(ts[i].text[0]) {
			same = isHangul
		} else {
			i++
			continue
		}
		run := token{s: ts[i].s}
		for ; i < len(ts) && ts[i].kind == gram && same(ts[i].text[0]) && (run.text == nil || ts[i].s == run.e); i++ {
			run.text = append(run.text, ts[i].text...)
			run.e = ts[i].e
		}
		out = append(out, run)
	}
	return out
}

// Span is a piece of a text, in code points; the end is exclusive.
type Span [2]int

type term struct {
	token
	raw, key string
}

// Query is what somebody typed.
type Query struct{ terms []term }

// Words people put in a question that say nothing about what they look for.
var little = map[string]bool{}

func init() {
	for w := range strings.FieldsSeq(`a an the of to in on at is are was were be do does did has have had and or for from with about
		what when where who which how why whom that this it he she they we you i me my your his her our their say says said tell told
		der die das ein eine und ist war was wann wo wer wie von zu im am hat über
		le la les un une des et est de du que qui quand où dans sur
		kya kab kahan kaun ne ka ki ke ko se hai tha thi mein par`) {
		little[w] = true
	}
}

// ParseQuery reads a search. ok is false when it asks for exact words
// (quotes, or a word left out with a minus), or has no word that could be
// written another way.
func ParseQuery(q string) (Query, bool) {
	if strings.ContainsAny(q, `"“”„«»`) || strings.HasPrefix(q, "-") || strings.Contains(q, " -") {
		return Query{}, false
	}
	var all, kept []term
	for _, t := range tokens([]rune(q)) {
		x := term{token: t}
		if t.kind != gram {
			x.raw = plain(t.text)
			x.key = key(x.raw)
			if x.key == "" {
				continue
			}
		}
		all = append(all, x)
		if !little[string(t.text)] {
			kept = append(kept, x)
		}
	}
	if len(kept) == 0 {
		kept = all
	}
	if len(kept) > 12 {
		kept = kept[:12]
	}
	return Query{kept}, slices.ContainsFunc(kept, func(t term) bool { return t.kind != gram })
}

// Entries gives, for each word of the query, the index entries of which a
// matching message has at least one.
func (q Query) Entries() [][]int32 {
	out := make([][]int32, len(q.terms))
	for i, t := range q.terms {
		if t.kind == gram {
			out[i] = []int32{hash(saltGram, string(t.text))}
			continue
		}
		e := variants(nil, t.key)
		if letters(t.key) {
			if len(t.key) >= 3 {
				e = append(e, hash(saltStart, t.key[:min(len(t.key), maxStart)]))
			}
			e = append(e, hash(saltPin, t.raw))
			if c := consonants(t.key); len(c) >= 2 {
				e = append(e, hash(saltCons, c))
			}
		}
		slices.Sort(e)
		out[i] = slices.Compact(e)
	}
	return out
}

// Match finds the words of text that match the query. ok is true when every
// word of the query has one.
func (q Query) Match(text string) (marks []Span, ok bool) {
	ts := tokens([]rune(text))
	type cand struct {
		token
		raw, key string
	}
	var cs []cand
	for _, t := range slices.Concat(ts, scriptRuns(ts)) {
		c := cand{token: t}
		if t.kind != gram {
			c.raw = plain(t.text)
			c.key = key(c.raw)
		}
		cs = append(cs, c)
	}
	for _, t := range q.terms {
		found := false
		for i, c := range cs {
			if t.kind == gram || c.kind == gram {
				if t.kind == gram && c.kind == gram && t.text[0] == c.text[0] {
					found, marks = true, append(marks, Span{c.s, c.e})
				} else if t.kind == word && c.kind == gram {
					if syllables(c.text) == t.raw {
						found, marks = true, append(marks, Span{c.s, c.e})
					} else if i+1 < len(ts) && cs[i+1].kind == gram && cs[i+1].s == c.e && syllables([]rune{c.text[0], cs[i+1].text[0]}) == t.raw {
						found, marks = true, append(marks, Span{c.s, cs[i+1].e})
					}
				}
				continue
			}
			if alike(t, c.text, c.raw, c.key, c.kind == abjad_) {
				found, marks = true, append(marks, Span{c.s, c.e})
			}
		}
		if !found {
			return nil, false
		}
	}
	return Merge(marks), true
}

// alike decides whether a word of a message is the word looked for, written
// another way.
func alike(q term, text []rune, raw, k string, noVowels bool) bool {
	if noVowels != (q.kind == abjad_) {
		a, b := consonants(q.key), consonants(k)
		return noVowels && len(a) >= 2 && a == b
	}
	if raw == q.raw {
		return true
	}
	if !letters(k) || !letters(q.key) || k == "" {
		return k == q.key
	}
	a, b := squeeze(q.raw), squeeze(raw)
	// A beginning: "dada" finds दादाजी.
	if len(q.raw) >= 4 && len(q.key) >= 3 && len(k) > len(q.key) && k[:len(q.key)] == q.key && !ascii(text) &&
		distance(a, b[:min(len(b), len(a))]) <= 1 {
		return true
	}
	if distance(a, b) > slack(max(len(a), len(b))) {
		return false
	}
	if k == q.key {
		return true
	}
	if max(len(k), len(q.key)) < minTypo || k[0] != q.key[0] {
		return false
	}
	if m := max(len(a), len(b)); distance(a, b) > slack(m)-1 { // another sound: then the letters must be close
		return false
	}
	d := distance(k, q.key)
	return d == 1 || d == 2 && min(len(k), len(q.key)) >= 8
}

// slack is how far apart the letters of two words that sound the same may be.
func slack(n int) int {
	switch {
	case n <= 3:
		return 0
	case n == 4:
		return 1
	case n <= 7:
		return 2
	}
	return 3
}

// squeeze writes doubled letters once, and x as it sounds.
func squeeze(s string) string {
	s = strings.ReplaceAll(s, "x", "ks")
	b := make([]byte, 0, len(s))
	for i := range len(s) {
		if n := len(b); n == 0 || b[n-1] != s[i] {
			b = append(b, s[i])
		}
	}
	return string(b)
}

// distance counts the letters to add, drop, change or swap with their
// neighbour to get from one word to the other.
func distance(a, b string) int {
	if a == b {
		return 0
	}
	if len(a) > 40 || len(b) > 40 {
		return 99
	}
	var prev2 []int
	prev := make([]int, len(b)+1)
	for j := range prev {
		prev[j] = j
	}
	for i := 1; i <= len(a); i++ {
		cur := make([]int, len(b)+1)
		cur[0] = i
		for j := 1; j <= len(b); j++ {
			c := 1
			if a[i-1] == b[j-1] {
				c = 0
			}
			cur[j] = min(prev[j]+1, cur[j-1]+1, prev[j-1]+c)
			if i > 1 && j > 1 && a[i-1] == b[j-2] && a[i-2] == b[j-1] {
				cur[j] = min(cur[j], prev2[j-2]+1)
			}
		}
		prev2, prev = prev, cur
	}
	return prev[len(b)]
}

// Merge sorts spans and joins those that touch.
func Merge(m []Span) []Span {
	slices.SortFunc(m, func(a, b Span) int { return a[0] - b[0] })
	var out []Span
	for _, s := range m {
		if n := len(out); n > 0 && s[0] <= out[n-1][1] {
			out[n-1][1] = max(out[n-1][1], s[1])
			continue
		}
		out = append(out, s)
	}
	return out
}

// Exact finds where a search's own words stand in a text, as typed: the whole
// phrase, else each word (whole words if there are any, else inside others).
func Exact(q, text string) []Span {
	low := func(s string) []rune {
		r := []rune(s)
		for i := range r {
			r[i] = unicode.ToLower(r[i])
		}
		return r
	}
	t := low(text)
	if m := all(t, low(strings.TrimSpace(q)), false); len(m) > 0 {
		words := all(t, low(strings.TrimSpace(q)), true)
		if len(words) > 0 {
			return Merge(words)
		}
		return Merge(m)
	}
	var out []Span
	for _, f := range strings.FieldsFunc(q, func(r rune) bool { return !isWordRune(r) && !isGram(r) }) {
		w := low(f)
		m := all(t, w, true)
		if len(m) == 0 {
			m = all(t, w, false)
		}
		out = append(out, m...)
	}
	return Merge(out)
}

func all(t, w []rune, whole bool) []Span {
	var out []Span
	for i := 0; len(w) > 0 && i+len(w) <= len(t); i++ {
		if !slices.Equal(t[i:i+len(w)], w) {
			continue
		}
		if whole && (i > 0 && isWordRune(t[i-1]) && isWordRune(w[0]) || i+len(w) < len(t) && isWordRune(t[i+len(w)]) && isWordRune(w[len(w)-1])) {
			continue
		}
		out = append(out, Span{i, i + len(w)})
	}
	return out
}

// Pieces tells how a search can be looked up as typed. trigrams: it has three
// letters in a row, so the substring index finds it. Otherwise grams are the
// index entries of its characters from scripts without spaces, and words its
// (short) words.
func Pieces(q string) (trigrams bool, grams []int32, words []string) {
	run := 0
	for _, r := range q {
		if isWordRune(r) {
			if run++; run >= 3 {
				trigrams = true
			}
		} else {
			run = 0
		}
	}
	ts := tokens([]rune(q))
	for i, t := range ts {
		if t.kind != gram {
			words = append(words, string(t.text))
			continue
		}
		if i+1 < len(ts) && ts[i+1].kind == gram && ts[i+1].s == t.e {
			grams = append(grams, hash(saltGram, string([]rune{t.text[0], ts[i+1].text[0]})))
		} else if i == 0 || ts[i-1].kind != gram || ts[i-1].e != t.s {
			grams = append(grams, hash(saltGram, string(t.text)))
		}
	}
	return
}
