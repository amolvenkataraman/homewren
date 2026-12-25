// SPDX-License-Identifier: AGPL-3.0-or-later

package textfold

import (
	_ "embed"
	"strings"
	"sync"
	"unicode"
)

// How each script is written in Latin letters, the way people type it in a
// chat (not a library standard). Key then removes what people disagree on.

var latin = map[rune]string{
	'ß': "ss", 'æ': "ae", 'œ': "oe", 'ø': "o", 'ð': "d", 'þ': "th", 'ł': "l", 'đ': "d", 'ı': "i", 'ħ': "h", 'ŋ': "n",
}

var cyrillic = map[rune]string{
	'а': "a", 'б': "b", 'в': "v", 'г': "g", 'д': "d", 'е': "e", 'ё': "yo", 'ж': "zh", 'з': "z", 'и': "i", 'й': "y",
	'к': "k", 'л': "l", 'м': "m", 'н': "n", 'о': "o", 'п': "p", 'р': "r", 'с': "s", 'т': "t", 'у': "u", 'ф': "f",
	'х': "kh", 'ц': "ts", 'ч': "ch", 'ш': "sh", 'щ': "sh", 'ъ': "", 'ы': "y", 'ь': "", 'э': "e", 'ю': "yu", 'я': "ya",
	'і': "i", 'ї': "yi", 'є': "ye", 'ґ': "g", 'ў': "u", 'ј': "y", 'љ': "ly", 'њ': "ny", 'ћ': "ch", 'ђ': "dj", 'џ': "dz",
}

var greek = map[rune]string{
	'α': "a", 'β': "v", 'γ': "g", 'δ': "d", 'ε': "e", 'ζ': "z", 'η': "i", 'θ': "th", 'ι': "i", 'κ': "k", 'λ': "l",
	'μ': "m", 'ν': "n", 'ξ': "ks", 'ο': "o", 'π': "p", 'ρ': "r", 'σ': "s", 'ς': "s", 'τ': "t", 'υ': "y", 'φ': "f",
	'χ': "ch", 'ψ': "ps", 'ω': "o",
}

// Arabic (with Urdu and Persian letters) and Hebrew leave most vowels out, so
// words in them are compared by their consonants (Skeleton).
var abjad = map[rune]string{
	'ا': "", 'أ': "", 'إ': "", 'آ': "", 'ٱ': "", 'ء': "", 'ؤ': "", 'ئ': "", 'ع': "", 'ى': "", 'ة': "",
	'ب': "b", 'پ': "p", 'ت': "t", 'ٹ': "t", 'ث': "s", 'ج': "j", 'چ': "ch", 'ح': "h", 'خ': "kh", 'د': "d", 'ڈ': "d",
	'ذ': "z", 'ر': "r", 'ڑ': "r", 'ز': "z", 'ژ': "zh", 'س': "s", 'ش': "sh", 'ص': "s", 'ض': "z", 'ط': "t", 'ظ': "z",
	'غ': "gh", 'ف': "f", 'ق': "k", 'ک': "k", 'ك': "k", 'گ': "g", 'ل': "l", 'م': "m", 'ن': "n", 'ں': "n",
	'و': "v", 'ہ': "h", 'ه': "h", 'ھ': "h", 'ۃ': "", 'ی': "y", 'ي': "y", 'ے': "", 'ۓ': "",
	'א': "", 'ב': "b", 'ג': "g", 'ד': "d", 'ה': "h", 'ו': "v", 'ז': "z", 'ח': "h", 'ט': "t", 'י': "y", 'כ': "k", 'ך': "k",
	'ל': "l", 'מ': "m", 'ם': "m", 'נ': "n", 'ן': "n", 'ס': "s", 'ע': "", 'פ': "p", 'ף': "f", 'צ': "ts", 'ץ': "ts",
	'ק': "k", 'ר': "r", 'ש': "sh", 'ת': "t",
}

// The scripts of India share one layout in Unicode, 0x80 apart: a letter is
// at the same offset in each. Offsets are written in Devanagari.
var indicConsonant = map[rune]string{
	'क': "k", 'ख': "kh", 'ग': "g", 'घ': "gh", 'ङ': "n", 'च': "ch", 'छ': "ch", 'ज': "j", 'झ': "jh", 'ञ': "n",
	'ट': "t", 'ठ': "th", 'ड': "d", 'ढ': "dh", 'ण': "n", 'त': "t", 'थ': "th", 'द': "d", 'ध': "dh", 'न': "n", 'ऩ': "n",
	'प': "p", 'फ': "ph", 'ब': "b", 'भ': "bh", 'म': "m", 'य': "y", 'र': "r", 'ऱ': "r", 'ल': "l", 'ळ': "l", 'ऴ': "zh",
	'व': "v", 'श': "sh", 'ष': "sh", 'स': "s", 'ह': "h",
}

var indicVowel = map[rune]string{
	'अ': "a", 'आ': "a", 'इ': "i", 'ई': "i", 'उ': "u", 'ऊ': "u", 'ऋ': "ri", 'ऍ': "e", 'ऎ': "e", 'ए': "e", 'ऐ': "ai",
	'ऑ': "o", 'ऒ': "o", 'ओ': "o", 'औ': "au",
	'ा': "a", 'ि': "i", 'ी': "i", 'ु': "u", 'ू': "u", 'ृ': "ri", 'ॅ': "e", 'ॆ': "e", 'े': "e", 'ै': "ai",
	'ॉ': "o", 'ॊ': "o", 'ो': "o", 'ौ': "au",
}

const (
	blockDeva = 0x0900
	blockBeng = 0x0980
	blockGuru = 0x0A00
	blockGujr = 0x0A80
	blockTaml = 0x0B80
	blockMlym = 0x0D00
	virama    = 0x4D
	nukta     = 0x3C
)

func isIndic(r rune) bool { return r >= blockDeva && r < 0x0D80 }

// An unwritten "a" (schwa) that later drops out where nobody says it.
const schwa = 'ə'

// indic writes a word in one of India's scripts in Latin letters.
func indic(w []rune) string {
	var out []rune
	add := func(s string) { out = append(out, []rune(s)...) }
	block := w[0] &^ 0x7f
	for i := 0; i < len(w); i++ {
		r := w[i]
		if !isIndic(r) {
			out = append(out, r)
			continue
		}
		block = r &^ 0x7f
		switch r { // letters outside the shared layout
		case 'ৎ', 'ൿ':
			add(map[rune]string{'ৎ': "t", 'ൿ': "k"}[r])
			continue
		case 'ൻ', 'ൺ':
			add("n")
			continue
		case 'ർ':
			add("r")
			continue
		case 'ൽ', 'ൾ':
			add("l")
			continue
		case 'ੱ', 'ः': // doubles the next letter; a breath
			continue
		}
		off := r & 0x7f
		d := blockDeva + off
		at := func(j int) rune {
			if j < 0 || j >= len(w) || w[j]&^0x7f != block {
				return -1
			}
			return w[j] & 0x7f
		}
		if off >= 0x01 && off <= 0x02 || r == 'ੰ' {
			add("n") // nasal
			continue
		}
		if v, ok := indicVowel[d]; ok {
			add(v)
			continue
		}
		c, ok := indicConsonant[d]
		if !ok {
			if unicode.IsDigit(r) {
				add(string('0' + off - 0x66))
			}
			continue
		}
		next := i + 1
		if at(next) == nukta { // a letter with a dot below
			switch d {
			case 'ड', 'ढ':
				c = "r"
				if block == blockGuru {
					c = "d"
				}
			case 'ज':
				c = "z"
			case 'फ':
				c = "f"
			}
			i++
			next++
		}
		switch block {
		case blockBeng:
			switch d {
			case 'व':
				c = "b"
			case 'य':
				if at(next-1) != nukta {
					c = "j"
				}
			}
		case blockTaml, blockMlym:
			doubled := at(next) == virama && at(next+1) == off || at(i-1) == virama && at(i-2) == off
			nasal := at(i-1) == virama && (at(i-2) == 'ङ'&0x7f || at(i-2) == 'ञ'&0x7f || at(i-2) == 'ण'&0x7f || at(i-2) == 'न'&0x7f || at(i-2) == 'म'&0x7f || at(i-2) == 'ऩ'&0x7f)
			middle := i > 0 && at(i-1) != virama
			if block == blockTaml && !doubled {
				switch d { // one letter for two sounds, told apart by where it stands
				case 'क':
					if nasal || middle {
						c = "g"
					}
				case 'च':
					c = "s"
					if nasal {
						c = "j"
					}
				case 'ट':
					if nasal || middle {
						c = "d"
					}
				case 'त':
					if nasal {
						c = "d"
					}
				case 'प':
					if nasal || middle {
						c = "b"
					}
				}
			}
			if d == 'ऱ' && doubled {
				c = "t"
			}
		}
		add(c)
		switch n := at(next); {
		case n == virama:
			i = next
		case n >= 0x3e && n <= 0x4c:
			// its vowel sign comes next
		case block == blockDeva || block == blockBeng || block == blockGujr || block == blockGuru:
			out = append(out, schwa)
		default: // the southern languages and Odia say every written "a"
			add("a")
		}
	}
	s := dropSchwas(out)
	if block == blockBeng {
		return strings.ReplaceAll(s, string(schwa), "o")
	}
	return strings.ReplaceAll(s, string(schwa), "a")
}

func isVowel(r rune) bool { return strings.ContainsRune("aeiouə", r) }

// dropSchwas removes the unwritten "a"s that aren't said: the last one of a
// longer word, and one between vowel-consonant and consonant-vowel (from the
// end): kamara → kamra.
func dropSchwas(w []rune) string {
	// Letters of one sound (kh, sh) count as one consonant.
	type unit struct {
		s string
		v bool
	}
	var u []unit
	for _, r := range w {
		if n := len(u); r == 'h' && n > 0 && !u[n-1].v && u[n-1].s != "h" {
			u[n-1].s += "h"
			continue
		}
		u = append(u, unit{string(r), isVowel(r)})
	}
	vowels := 0
	for _, x := range u {
		if x.v {
			vowels++
		}
	}
	if n := len(u); n > 0 && u[n-1].s == string(schwa) && vowels > 1 {
		u = u[:n-1]
	}
	for i := len(u) - 1; i >= 0; i-- {
		if u[i].s != string(schwa) {
			continue
		}
		if i >= 2 && !u[i-1].v && u[i-2].v && i+2 < len(u) && !u[i+1].v && u[i+2].v {
			u = append(u[:i], u[i+1:]...)
		}
	}
	var b strings.Builder
	for _, x := range u {
		b.WriteString(x.s)
	}
	return b.String()
}

var kana = map[rune]string{
	'あ': "a", 'い': "i", 'う': "u", 'え': "e", 'お': "o", 'か': "ka", 'き': "ki", 'く': "ku", 'け': "ke", 'こ': "ko",
	'が': "ga", 'ぎ': "gi", 'ぐ': "gu", 'げ': "ge", 'ご': "go", 'さ': "sa", 'し': "shi", 'す': "su", 'せ': "se", 'そ': "so",
	'ざ': "za", 'じ': "ji", 'ず': "zu", 'ぜ': "ze", 'ぞ': "zo", 'た': "ta", 'ち': "chi", 'つ': "tsu", 'て': "te", 'と': "to",
	'だ': "da", 'ぢ': "ji", 'づ': "zu", 'で': "de", 'ど': "do", 'な': "na", 'に': "ni", 'ぬ': "nu", 'ね': "ne", 'の': "no",
	'は': "ha", 'ひ': "hi", 'ふ': "fu", 'へ': "he", 'ほ': "ho", 'ば': "ba", 'び': "bi", 'ぶ': "bu", 'べ': "be", 'ぼ': "bo",
	'ぱ': "pa", 'ぴ': "pi", 'ぷ': "pu", 'ぺ': "pe", 'ぽ': "po", 'ま': "ma", 'み': "mi", 'む': "mu", 'め': "me", 'も': "mo",
	'や': "ya", 'ゆ': "yu", 'よ': "yo", 'ら': "ra", 'り': "ri", 'る': "ru", 'れ': "re", 'ろ': "ro", 'わ': "wa", 'を': "o", 'ん': "n",
	'ゔ': "vu", 'ぁ': "a", 'ぃ': "i", 'ぅ': "u", 'ぇ': "e", 'ぉ': "o", 'っ': "", 'ー': "",
}

func isKana(r rune) bool { return r >= 0x3041 && r <= 0x30ff }

// kanaLatin writes hiragana and katakana in Latin letters.
func kanaLatin(w []rune) string {
	out := ""
	for _, r := range w {
		if r >= 0x30a1 && r <= 0x30f6 {
			r -= 0x60 // katakana → hiragana
		}
		small := map[rune]string{'ゃ': "a", 'ゅ': "u", 'ょ': "o"}[r]
		if small != "" && strings.HasSuffix(out, "i") { // kya, sha
			out = strings.TrimSuffix(out, "i")
			if !strings.HasSuffix(out, "h") && !strings.HasSuffix(out, "j") {
				out += "y"
			}
			out += small
			continue
		}
		out += kana[r]
	}
	return out
}

func isHangul(r rune) bool { return r >= 0xac00 && r <= 0xd7a3 }

var (
	hangulL = strings.Split("g gg n d dd r m b bb s ss  j jj ch k t p h", " ")
	hangulV = strings.Split("a ae ya yae eo e yeo ye o wa wae oe yo u wo we wi yu eu ui i", " ")
	hangulT = strings.Split(" k k k n n n t l k m l l l p l m p p t t ng t t k t p t", " ")
)

func hangulLatin(w []rune) string {
	var b strings.Builder
	for _, r := range w {
		if !isHangul(r) {
			continue
		}
		n := int(r - 0xac00)
		b.WriteString(hangulL[n/588] + hangulV[n%588/28] + hangulT[n%28])
	}
	return b.String()
}

// pinyin.txt: the most common reading of some 9,000 characters (simplified
// and traditional), without tones, from Unihan by way of go-pinyin (MIT, pinyin.LICENSE).
//
//go:embed pinyin.txt
var pinyinText string

var pinyin = sync.OnceValue(func() map[rune]string {
	m := make(map[rune]string, 10000)
	for line := range strings.Lines(pinyinText) {
		s, chars, _ := strings.Cut(strings.TrimSpace(line), " ")
		for _, r := range chars {
			m[r] = s
		}
	}
	return m
})
