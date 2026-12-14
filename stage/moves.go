package stage

import "iter"

// The moves a brain knows, checked once when they are declared (Python's
// stage.moves).
//
// A Move is something the agent can do on the page. One with a Verb may be
// written inside a reply as a cue — {show: Rooms} — and fires as the voice
// reaches its words; one without is made only when a tool sends it. Its
// class decides the rest.
//
// Everything a reply could get wrong about a verb is refused when the move is
// declared ([Move.Validate], [NewMoveSet]) rather than in the middle of a
// call: a verb is one short lowercase word, it is never a word that names a
// function call (a reply that opens {name: … is a call the model wrote out as
// text, not a move), and only a class that may be cued has one.

// MaxArgs is the most arguments a cue carries, and so a move with a verb
// takes.
const MaxArgs = 4

// MaxToolArgs is the most arguments a move only a tool makes takes.
const MaxToolArgs = 12

// Move is one move the brain knows.
//
// A Move literal is not checked: [Move.Validate], [NewMoveSet],
// [MoveSet.Add] and [LoadSpec] check it, so a bad move fails where it is
// declared (Python raises ValueError when the Move is built).
type Move struct {
	// ID names it on the wire (core.show).
	ID string
	// Verb is the word the model writes for it in a reply; "" for a move
	// only a tool makes (Python's None: an empty verb is never valid).
	Verb string
	// Class decides how it behaves.
	Class MoveClass
	// Args names its arguments, in the order a cue gives them (at most
	// MaxArgs for a cue, MaxToolArgs otherwise).
	Args []string
	// Say is the line the prompt teaches it with.
	Say string
	// Claims are the phrases that, said in a reply, assert this move is
	// happening, in any language: matched as whole words, case- and
	// Latin-accent-insensitive, with * standing for up to ClaimGap words
	// ("opening the * calendar" hears "opening the Atacama calendar"). Write
	// them as announcements ("opening", "abro"): a past tense is also true of
	// a move an earlier turn made.
	Claims []string
	// Objects are the nouns it acts on, in every language it speaks, in the
	// singular when the plural should count too ("room" hears "rooms";
	// "rooms" does not hear "room"): a sentence with a first-person lead, a
	// verb and then one of them ("I'm selecting three nights", "te abro el
	// calendario") claims it as well ([PromiseIn]).
	Objects []string
}

// Validate reports the first rule m breaks, with Python's ValueError message,
// or nil: an id, words in every object and claim (a * only between two of
// them), at most MaxArgs arguments for a cue and MaxToolArgs otherwise, and
// for a cue a verb of 2 to 12 lowercase letters that names no function call,
// on a class that may be cued.
func (m Move) Validate() error {
	panic("voqalize: not implemented")
}

// MoveSet is the brain's moves, by id and by verb. It refuses two moves with
// one id or one verb, since a reply's word must name exactly one move.
//
// The zero value is an empty set, ready to use. A MoveSet is not safe for
// concurrent mutation; a [Stage] only reads the set it is given.
type MoveSet struct {
	byID   map[string]Move
	byVerb map[string]Move
	order  []string
}

// NewMoveSet returns a set holding moves, in order (Python's MoveSet(moves)).
// It fails on the first move that breaks a rule ([Move.Validate]) or repeats
// an id or a verb.
func NewMoveSet(moves ...Move) (*MoveSet, error) {
	panic("voqalize: not implemented")
}

// Add registers one more move. It fails when the move breaks a rule
// ([Move.Validate]) or repeats an id or a verb, with Python's message ("two
// moves have the id 'x'", "moves 'a' and 'b' share the verb 'v'"), and then
// adds nothing.
func (s *MoveSet) Add(m Move) error {
	panic("voqalize: not implemented")
}

// Get returns the move with this id, if there is one.
func (s *MoveSet) Get(id string) (Move, bool) {
	panic("voqalize: not implemented")
}

// ByVerb returns the move a reply names with verb, if there is one.
func (s *MoveSet) ByVerb(verb string) (Move, bool) {
	panic("voqalize: not implemented")
}

// Verbs returns every verb a reply may use, sorted (Python's frozenset has
// no order).
func (s *MoveSet) Verbs() []string {
	panic("voqalize: not implemented")
}

// Has reports whether a move has this id (Python's move_id in moves).
func (s *MoveSet) Has(id string) bool {
	panic("voqalize: not implemented")
}

// All yields the moves in the order they were added (Python's iter(moves)).
func (s *MoveSet) All() iter.Seq[Move] {
	panic("voqalize: not implemented")
}

// Len returns how many moves the set holds.
func (s *MoveSet) Len() int {
	panic("voqalize: not implemented")
}
