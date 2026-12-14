package stage

// Hearing a promise in one sentence of a reply (Python's stage.promises).
//
// A sentence promises a move in one of two ways. It says one of the move's
// claims — a phrase written out for it, "opening the * calendar". Or it has
// the shape of a promise about one of the move's objects: a first person
// saying what it is about to do ("I'll", "I'm", "let me", "voy a", "te
// abro"), then a verb, then, a few words on, a thing the move acts on ("the
// calendar", "three nights", "las habitaciones").
//
// What is never a promise: a question (an offer); a sentence that only names
// the thing; a negation ("I'm not opening the calendar"); a condition ("If
// you like, I'll open the calendar"); and the past ("I opened the
// calendar"), which reports a move rather than promising one.
//
// Everything is compared folded ([Tokens]: NFKC, case folded, Latin accents
// off) and on whole words.

// ClaimGap is the most words a * in a claim stands for, and the most words
// between a promise's verb and its object (none is fine too).
const ClaimGap = 3

// VerbReach is the most words from a promise's lead to its verb ("I'll just
// quickly open"): the verb is one of the next this many words.
const VerbReach = 3

// ClaimIn reports whether sentence says claim, as whole folded words, each *
// in it standing for up to ClaimGap words.
func ClaimIn(claim, sentence string) bool {
	panic("voqalize: not implemented")
}

// PromiseIn returns the words of sentence that promise to act on one of
// objects, from the verb to the object ("opening the rooms", "open the
// calendar"), as folded words joined by spaces, and true; or false when it
// makes no such promise. A question is not checked here: the caller skips
// it, as it skips it for a claim.
func PromiseIn(objects []string, sentence string) (string, bool) {
	panic("voqalize: not implemented")
}
