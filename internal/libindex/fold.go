package libindex

import (
	"strings"
	"unicode"
)

// docVersion is the format of the folded text and derived keys in the index.
// Raise it when fold changes: the next rebuild then rewrites every row.
const docVersion = 2

// Limits on one query, so a pasted page of text stays cheap.
const (
	maxQueryRunes = 200
	maxQueryWords = 12
	maxTokenRunes = 40
)

// word is one whitespace-separated word of a text. "AC/DC" has the parts "ac"
// and "dc" and is also known by the joined form "acdc".
type word struct {
	parts  []string
	joined string // set when there is more than one part
}

// foldText breaks a text into folded words: lower case, without diacritics,
// split at punctuation. Apostrophes vanish ("don't" is "dont"), "&" reads as
// "and". Chinese and Japanese have no spaces, so each character is a part.
func foldText(s string) []word {
	var out []word
	for _, f := range strings.Fields(strings.ReplaceAll(s, "&", " and ")) {
		var w word
		var b strings.Builder
		ideographs := false
		flush := func() {
			if b.Len() > 0 {
				w.parts = append(w.parts, b.String())
				b.Reset()
			}
		}
		for _, r := range f {
			switch {
			case r >= 0x300 && r <= 0x36F, r == '\'', r == '’', r == '‘', r == '`', r == 'ʼ':
				continue
			case !unicode.IsLetter(r) && !unicode.IsNumber(r) && !unicode.IsMark(r):
				flush()
				continue
			case unicode.In(r, unicode.Han, unicode.Hiragana, unicode.Katakana):
				flush()
				w.parts = append(w.parts, string(r))
				ideographs = true
				continue
			}
			r = unicode.ToLower(r)
			switch r {
			case 'ß':
				b.WriteString("ss")
			case 'æ', 'ǽ':
				b.WriteString("ae")
			case 'œ':
				b.WriteString("oe")
			case 'þ':
				b.WriteString("th")
			default:
				if base, ok := foldRunes[r]; ok {
					r = base
				}
				b.WriteRune(r)
			}
		}
		flush()
		if len(w.parts) == 0 {
			continue
		}
		if len(w.parts) > 1 && !ideographs {
			w.joined = strings.Join(w.parts, "")
		}
		out = append(out, w)
	}
	return out
}

// tokens lists every form a document is found by.
func tokens(words []word) []string {
	out := make([]string, 0, len(words)+1)
	for _, w := range words {
		out = append(out, w.parts...)
	}
	for _, w := range words {
		if w.joined != "" {
			out = append(out, w.joined)
		}
	}
	return out
}

func docText(s string) string { return strings.Join(tokens(foldText(s)), " ") }

// searchKey is a name with everything but letters and digits removed, so
// "Jay-Z", "jay z" and "jayz" are the same name.
func searchKey(s string) string {
	var b strings.Builder
	for _, w := range foldText(s) {
		for _, p := range w.parts {
			b.WriteString(p)
		}
	}
	return b.String()
}

// SortKey is a name in the form lists are sorted by: folded words, without a
// leading article. A name of symbols only sorts as it is written.
func SortKey(s string) string {
	words := foldText(s)
	if len(words) > 1 && isArticle(words[0]) {
		words = words[1:]
	}
	var parts []string
	for _, w := range words {
		parts = append(parts, w.parts...)
	}
	if len(parts) == 0 {
		return strings.ToLower(strings.TrimSpace(s))
	}
	return strings.Join(parts, " ")
}
