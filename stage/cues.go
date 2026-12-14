package stage

import "log/slog"

// Cues in a reply: the page moves when the voice says the sentence (Python's
// stage.cues).
//
// A tool call moves the page once, when the model has finished writing — and
// a model writes a whole reply in about a second, which the voice then takes
// fifteen to say. A reply that walks through three steps would have the page
// at the first and the voice at the third. So the model writes its moves
// into the reply, right before the first word of the sentence they belong
// to:
//
//	It's an oasis in the desert. {show: Included with Your Stay} Everything
//	is included. {show: Explorations} There are nearly fifty to choose from.
//
// [CueParser] takes one unit of speech as it streams, chunk by chunk, and
// hands back the text with the cues taken out — the voice never reads one —
// and each cue as a [RawCue], with the spoken text that follows it (At) and
// how many characters were said before it (Before). The page segments At
// into words the same way it segments what it hears, so the brain never
// splits words itself and anchors work in any script.
//
// The grammar:
//
//	cue  := "{" verb [ ":" arg ( "|" arg ){0,3} ] "}"
//	verb := [a-z]{2,12}      one of the brain's registered verbs
//	arg  := at most 80 characters, no braces or newline; trimmed
//
// Anything else in braces is not spoken either, and a cue whose verb is not
// registered is dropped. A brace the model opens and never closes is given
// up once it runs past [MaxCue], and what followed it is spoken.
//
// The model does not always write cues. Each sentence, once complete, is
// handed to an optional Auto backstop with the cues the model placed in it
// that will actually be sent — a Check (the director's resolver) runs on
// them first, so a cue it drops leaves the sentence to the backstop rather
// than silencing it. Whatever cues the backstop returns are anchored to the
// sentence's start like the model's own, or, with an offset, to the word at
// that offset: a sentence naming four places can ring four times.
//
// Every count here is in Unicode code points, as Python's len counts.

// MaxCue is the longest a cue may run, braces included, before it is given
// up as text.
const MaxCue = 220

// MaxArg is the longest one argument may be.
const MaxArg = 80

// AtChars is how much of the following spoken text a cue carries as At.
const AtChars = 48

// ReleaseTokens is how many whitespace-separated tokens must follow a cue
// before it is released...
const ReleaseTokens = 3

// ReleaseChars is ...or how many characters, in a script written without
// spaces (Thai, Lao, Myanmar, Khmer, kana, CJK ideographs, half-width
// katakana).
const ReleaseChars = 12

// Sentences returns text cut into its sentences, by the same ends a cue's
// sentence has, and at every line break; each one stripped, empty ones left
// out. A sentence ends at a full stop, question or exclamation mark, ellipsis
// or danda with whitespace after it — so "$39.99" and a stop still at the end
// of a chunk do not end one — or at a full-width stop, which never needs a
// space.
func Sentences(text string) []string {
	panic("voqalize: not implemented")
}

// AutoCue is one cue a backstop adds: Verb and Args, anchored at the word at
// code point Offset of the sentence it was handed. Offset 0 anchors it at
// the sentence's start (Python's two-element tuple); an offset inside a word
// moves back to that word's start, and one outside the sentence is clamped
// to it.
type AutoCue struct {
	Verb   string
	Args   []string
	Offset int
}

// PlacedCue is one of the model's own cues in a sentence handed to a
// backstop, as it will be sent: its verb and its arguments, resolved.
type PlacedCue struct {
	Verb string
	Args []string
}

// AutoCues is a backstop: given a finished sentence (stripped), its index in
// the unit, and the model's own cues in it that will be sent, in order, it
// returns the cues to add, in order.
type AutoCues func(sentence string, index int, placed []PlacedCue) []AutoCue

// CheckCue is the director's say on one of the model's cues, once its
// sentence is done: the cue to send (its arguments resolved into Resolved),
// and true; or false when it will be dropped (and the director has said
// why).
type CheckCue func(raw RawCue) (RawCue, bool)

// RawCue is a cue taken out of the speech, not yet resolved against the page.
type RawCue struct {
	// Verb is the verb as the model wrote it, lowercased.
	Verb string
	// Args are the arguments as the model wrote them, whitespace collapsed.
	Args []string
	// At is the spoken text that follows the cue, whitespace collapsed, up to
	// AtChars code points cut on a space where one falls; "" when nothing
	// was said after it.
	At string
	// Before is how many code points of the unit's spoken text come before
	// it: the page's clock when it hears no spoken text to follow.
	Before int
	// Unit is which unit of speech of the turn it belongs to.
	Unit int
	// Auto is whether the backstop added it, rather than the model.
	Auto bool
	// Resolved is the arguments Check already resolved them to, sent as they
	// are and not resolved again; nil before that (Python's None). A non-nil
	// empty slice is a cue resolved to no arguments: keep it non-nil. Args
	// stays as the model wrote it, so what the brain shows the model of its
	// own cue is its own grammar.
	Resolved []string
	// Sentence is the sentence it belongs to, as far as it was said (at most
	// 160 code points, whitespace collapsed): for the logs.
	Sentence string
}

// CueParserOptions are a CueParser's optional parts (Python's keyword
// arguments). The zero value has none.
type CueParserOptions struct {
	// Auto is the backstop; nil for none. With one, a cue also waits for its
	// sentence to finish, so that a cue the backstop adds at that sentence's
	// start is sent before it.
	Auto AutoCues
	// Unit is the unit of speech of the turn this parser reads (RawCue.Unit).
	Unit int
	// OnUnknown is told of every well-formed cue whose verb is not one of
	// the parser's verbs, with At "" and Before where it stood.
	OnUnknown func(RawCue)
	// Check settles each of the model's cues once its sentence is done, when
	// there is a backstop; nil for none.
	Check CheckCue
	// Logger receives the parser's log lines (Python's loguru lines, same
	// text and levels); nil is slog.Default().
	Logger *slog.Logger
}

// CueParser is one unit of speech: feed it chunks, get spoken text and cues
// back.
//
// A cue comes back once ReleaseTokens whitespace-separated tokens (or
// ReleaseChars code points of a script written without spaces) have followed
// it, or at Flush, in the order of where it sits in the speech. With a
// backstop, a cue also waits for its sentence to finish.
//
// A CueParser is used from one goroutine; it is not safe for concurrent use.
type CueParser struct {
	verbs map[string]bool
	opts  CueParserOptions
	// The rest of the parser's state is CU's (doc/phase3-seams.md).
}

// NewCueParser returns a parser for one unit of speech that knows these
// verbs.
func NewCueParser(verbs []string, opts CueParserOptions) *CueParser {
	panic("voqalize: not implemented")
}

// Feed reads one chunk and returns its speakable part and the cues now
// anchored. A cue still open at the chunk's end waits for the next chunk.
func (p *CueParser) Feed(chunk string) (string, []RawCue) {
	panic("voqalize: not implemented")
}

// Flush ends the unit: an unclosed brace is text, and every cue still
// waiting comes back with what followed it.
func (p *CueParser) Flush() (string, []RawCue) {
	panic("voqalize: not implemented")
}
