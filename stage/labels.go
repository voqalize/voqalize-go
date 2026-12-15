package stage

import (
	"strings"

	"github.com/voqalize/voqalize-go/internal/pyunicode"
)

// Matching the name a model wrote against the names a page offers (Python's
// stage.labels).
//
// The model writes "el chalten"; the page says "EL CHALTÉN". Both are folded
// the same way — NFKC, case folded, Latin accents removed for the comparison
// only — and compared as words. Marks that carry meaning in other scripts (a
// Devanagari vowel sign, a Japanese voicing mark) are kept: removing them
// changes the word.
//
// Python folds with its own Unicode tables (Unicode 15.0.0 in the CPython
// 3.12 the bench pins); Go's unicode package is newer (17.0.0 in Go 1.27).
// The SDK folds with tables generated from Python's unicodedata, so the two
// agree code point for code point (doc/phase3-seams.md).

// Overlap is the least word overlap (Dice coefficient) that names an option
// on its own.
const Overlap = 0.6

// Fold returns text as it is compared: NFKC, case folded (Python's
// str.casefold), U+2019 as an apostrophe, and the Latin combining accents
// (U+0300 to U+036F) removed, then NFC. The same fold the page runs on what
// it hears.
func Fold(text string) string {
	text = strings.ReplaceAll(pyunicode.CaseFold(pyunicode.NFKC(text)), "\u2019", "'")
	var b strings.Builder
	for _, r := range pyunicode.NFD(text) {
		if r < 0x300 || r > 0x36f {
			b.WriteRune(r)
		}
	}
	return pyunicode.NFC(b.String())
}

// Tokens returns the words of text, folded: runs of letters, marks, digits
// and '.
func Tokens(text string) []string {
	out := []string{}
	var word []rune
	for _, r := range Fold(text) {
		if r == '\'' || strings.ContainsRune("LMN", rune(pyunicode.Category(r)[0])) {
			word = append(word, r)
		} else if len(word) > 0 {
			out = append(out, string(word))
			word = word[:0]
		}
	}
	if len(word) > 0 {
		out = append(out, string(word))
	}
	return out
}

func dice(a, b map[string]bool) float64 {
	if len(a) == 0 || len(b) == 0 {
		return 0
	}
	n := 0
	for w := range a {
		if b[w] {
			n++
		}
	}
	return float64(2*n) / float64(len(a)+len(b))
}

func set(words []string) map[string]bool {
	m := make(map[string]bool, len(words))
	for _, w := range words {
		m[w] = true
	}
	return m
}

// one is Python's _one: the hit when exactly one distinct option was hit.
func one(hits []string) (string, bool) {
	hits = dedupe(hits)
	if len(hits) == 1 {
		return hits[0], true
	}
	return "", false
}

// dedupe is list(dict.fromkeys(xs)): first occurrences, in order.
func dedupe(xs []string) []string {
	seen := make(map[string]bool, len(xs))
	out := make([]string, 0, len(xs))
	for _, x := range xs {
		if !seen[x] {
			seen[x] = true
			out = append(out, x)
		}
	}
	return out
}

// MatchLabel returns the option want names, as the page offers it, and true;
// or false when it names none, or more than one equally well.
//
// Tried in order: the same words; the one option the words begin; the option
// sharing the most words, when the overlap is at least [Overlap] and no other
// option shares as many. Repeated options count once.
func MatchLabel(want string, options []string) (string, bool) {
	w := Tokens(want)
	if len(w) == 0 {
		return "", false
	}
	key := strings.Join(w, " ")
	type keyedOption struct{ key, option string }
	var keyed []keyedOption
	for _, o := range dedupe(options) {
		if k := strings.Join(Tokens(o), " "); k != "" {
			keyed = append(keyed, keyedOption{k, o})
		}
	}
	var exact, prefix []string
	for _, ko := range keyed {
		if ko.key == key {
			exact = append(exact, ko.option)
		}
		if strings.HasPrefix(ko.key, key) {
			prefix = append(prefix, ko.option)
		}
	}
	if len(exact) > 0 {
		return one(exact)
	}
	if len(prefix) == 1 {
		return prefix[0], true
	}
	wantSet := set(w)
	scores := make([]float64, len(keyed))
	best := 0.0
	for i, ko := range keyed {
		scores[i] = dice(wantSet, set(strings.Split(ko.key, " ")))
		best = max(best, scores[i])
	}
	if best < Overlap {
		return "", false
	}
	var hits []string
	for i, ko := range keyed {
		if scores[i] == best {
			hits = append(hits, ko.option)
		}
	}
	return one(hits)
}
