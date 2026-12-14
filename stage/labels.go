package stage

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
	panic("voqalize: not implemented")
}

// Tokens returns the words of text, folded: runs of letters, marks, digits
// and '.
func Tokens(text string) []string {
	panic("voqalize: not implemented")
}

// MatchLabel returns the option want names, as the page offers it, and true;
// or false when it names none, or more than one equally well.
//
// Tried in order: the same words; the one option the words begin; the option
// sharing the most words, when the overlap is at least [Overlap] and no other
// option shares as many. Repeated options count once.
func MatchLabel(want string, options []string) (string, bool) {
	panic("voqalize: not implemented")
}
