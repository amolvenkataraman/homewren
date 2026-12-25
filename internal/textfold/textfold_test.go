// SPDX-License-Identifier: AGPL-3.0-or-later

package textfold

import (
	"slices"
	"strings"
	"testing"
)

// found reports whether a search finds a text by both steps: a shared index
// entry for every word, then the words themselves.
func found(t *testing.T, q, text string) (string, bool) {
	t.Helper()
	p, ok := ParseQuery(q)
	if !ok {
		return "", false
	}
	idx := Index(text)
	indexed := true
	for _, any := range p.Entries() {
		indexed = indexed && slices.ContainsFunc(any, func(h int32) bool { _, ok := slices.BinarySearch(idx, h); return ok })
	}
	marks, ok := p.Match(text)
	if ok && !indexed {
		t.Errorf("%q matches %q, but the index doesn't find it", q, text)
	}
	var out []string
	for _, m := range marks {
		out = append(out, string([]rune(text)[m[0]:m[1]]))
	}
	return strings.Join(out, "|"), ok && indexed
}

func TestFinds(t *testing.T) {
	for _, c := range []struct{ q, text, marks string }{
		// Typing mistakes
		{"mysoer", "Grandpa said the house in Mysore should never be sold", "Mysore"},
		{"mysore", "off to mysoer tomorow", "mysoer"},
		{"tomorow", "see you tomorrow!", "tomorrow"},
		{"corriander", "Coriander, green chillies", "Coriander"},
		{"aniversary", "Mum and Dad anniversary", "anniversary"},
		{"recieve", "did you receive it", "receive"},
		{"dont", "I don’t know", "don’t"},
		{"arjn", "Arjun is late", "Arjun"},
		// Accents and umlauts
		{"schluessel", "Die Schlüssel für das Haus", "Schlüssel"},
		{"schlussel", "Die Schlüssel für das Haus", "Schlüssel"},
		{"Schlüssel", "wo sind die schluessel", "schluessel"},
		{"strasse", "in der Hauptstraße, Straße 5", "Straße"},
		{"jose", "José viene mañana", "José"},
		{"manana", "José viene mañana", "mañana"},
		// Indian scripts
		{"dadaji", "दादाजी ने कहा घर मत बेचना", "दादाजी"},
		{"dadajee", "दादाजी ने कहा घर मत बेचना", "दादाजी"},
		{"dada", "दादाजी ने कहा", "दादाजी"},
		{"दादाजी", "dadaji called", "dadaji"},
		{"ghar", "दादाजी ने कहा घर मत बेचना", "घर"},
		{"bechna", "घर मत बेचना", "बेचना"},
		{"khana", "खाना तैयार है", "खाना"},
		{"khaana", "khana ready hai", "khana"},
		{"kamra", "कमरा साफ करो", "कमरा"},
		{"samajhna", "समझना मुश्किल है", "समझना"},
		{"namaste", "नमस्ते", "नमस्ते"},
		{"lakshmi", "Laxmi aunty is here", "Laxmi"},
		{"maa", "माँ का फोन", "माँ"},
		{"paati", "பாட்டி எங்கே", "பாட்டி"},
		{"thambi", "தம்பி வா", "தம்பி"},
		{"vanakkam", "வணக்கம்", "வணக்கம்"},
		{"amma", "అమ్మ", "అమ్మ"},
		{"bhalo", "আমি ভালো আছি", "ভালো"},
		// Other scripts
		{"babushka", "Бабушка звонила", "Бабушка"},
		{"spasibo", "спасибо!", "спасибо"},
		{"salam", "سلام", "سلام"},
		{"shalom", "שלום לכולם", "שלום"},
		{"sushi", "すしを食べる", "すしを"},
		{"annyeong", "안녕", "안녕"},
		{"waipo", "明天我们去外婆家吃饭吧", "外婆"},
		{"外婆 mingtian", "明天我们去外婆家吃饭吧", "明天|外婆"},
		// Questions
		{"what did grandpa say about the house", "Grandpa said the house in Mysore should never be sold", "Grandpa|house"},
		{"house mysoer", "Grandpa said the house in Mysore should never be sold", "house|Mysore"},
	} {
		if m, ok := found(t, c.q, c.text); !ok || m != c.marks {
			t.Errorf("%q in %q: %v %q, want %q", c.q, c.text, ok, m, c.marks)
		}
	}
}

func TestDoesNotFind(t *testing.T) {
	for _, c := range [][2]string{
		{"khan", "yes we can"},
		{"car", "काम कर लो"},
		{"the", "de rien"},
		{"see", "she said so"},
		{"look", "cook the rice"},
		{"milk", "silk scarf, mint"},
		{"leo", "love you"},
		{"waipo", "a Sony Vaio"},
		{"khana", "in den Kanälen"},
		{"外婆", "婆家在外"},
		{"2024", "2023 was better"},
		{"house mysoer", "the house is cold"},
		{`"mysoer"`, "Mysore"},
		{"mysoer -house", "Mysore"},
		{"...", "..."},
		{"", "x"},
	} {
		if m, ok := found(t, c[0], c[1]); ok {
			t.Errorf("%q finds %q in %q", c[0], m, c[1])
		}
	}
}

func TestIndexOddText(t *testing.T) {
	for _, s := range []string{"", "\x00\xff", "्", "़़", "ー", "'", "a'", "\u200d", "❤️", "é", strings.Repeat("क", 5000), strings.Repeat("x", 9000), "ൿൻ", "ੱ"} {
		Index(s)
		if q, ok := ParseQuery(s); ok {
			q.Entries()
			q.Match(s)
		}
		Exact(s, s)
		Pieces(s)
	}
	if n := len(Index(strings.Repeat("some words here ", 3000))); n > 60 {
		t.Errorf("repeated words are indexed %d times", n)
	}
}

func FuzzIndex(f *testing.F) {
	f.Add("दादाजी schlüssel", "dadaji")
	f.Fuzz(func(t *testing.T, a, b string) {
		found(t, b, a)
		Exact(b, a)
		Pieces(b)
	})
}

func TestExact(t *testing.T) {
	for _, c := range []struct {
		q, text string
		want    []Span
	}{
		{"the", "there is the other", []Span{{9, 12}}},
		{"ther", "there is another", []Span{{0, 4}, {12, 16}}},
		{"house sold", "Sold the house", []Span{{0, 4}, {9, 14}}},
		{"外婆", "去外婆家", []Span{{1, 3}}},
	} {
		if got := Exact(c.q, c.text); !slices.Equal(got, c.want) {
			t.Errorf("%q in %q: %v, want %v", c.q, c.text, got, c.want)
		}
	}
}

func BenchmarkIndex(b *testing.B) {
	for b.Loop() {
		Index("Grandpa said the house in Mysore should never be sold, call me when you are home")
	}
}
