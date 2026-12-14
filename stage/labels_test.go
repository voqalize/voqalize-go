package stage

import "testing"

// Ported from Python's tests/unit/stage/test_labels.py.

func TestFoldStripsLatinAccentsAndKeepsOtherMarks(t *testing.T) {
	eq(t, Fold("EL CHALTÉN"), "el chalten")
	eq(t, Fold("Ñuñoa’s"), "nunoa's")
	// A Devanagari vowel sign is part of the word, not an accent.
	eq(t, Fold("हिंदी"), "हिंदी")
	// NFKC: full-width Latin is Latin.
	eq(t, Fold("ＲＯＯＭＳ"), "rooms")
}

func TestTokensKeepCombiningMarksInsideWords(t *testing.T) {
	eq(t, Tokens("यह हमारा, कमरा।"), []string{"यह", "हमारा", "कमरा"})
	eq(t, Tokens("Está en la sección Música, ¿sí?"), []string{"esta", "en", "la", "seccion", "musica", "si"})
}

func match(want string, options ...string) any {
	if got, ok := MatchLabel(want, options); ok {
		return got
	}
	return nil
}

func TestExactIgnoresCaseAccentsAndPunctuation(t *testing.T) {
	eq(t, match("el chalten", "Rooms", "EL CHALTÉN"), "EL CHALTÉN")
	eq(t, match("Rooms!", "rooms", "Room service"), "rooms")
}

func TestAUniquePrefix(t *testing.T) {
	eq(t, match("Pricing", "Pricing plans", "FAQ"), "Pricing plans")
}

func TestAnAmbiguousPrefixIsNone(t *testing.T) {
	eq(t, match("Suite", "Suite Deluxe", "Suite Standard"), nil)
}

func TestBestTokenOverlap(t *testing.T) {
	options := []string{"Deluxe Room with View", "Garden Suite", "Family Room"}
	eq(t, match("the deluxe room view", options...), "Deluxe Room with View")
	eq(t, match("rooftop bar", options...), nil)
}

func TestTwoOptionsThatFoldAlikeAreAmbiguous(t *testing.T) {
	eq(t, match("rooms", "Rooms", "ROOMS"), nil)
	eq(t, match("rooms", "Rooms", "Rooms"), "Rooms")
}

func TestEmptyWantIsNone(t *testing.T) {
	eq(t, match("  ...", "Rooms"), nil)
}
