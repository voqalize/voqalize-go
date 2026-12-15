package stage

import (
	"fmt"
	"iter"
	"regexp"
	"slices"
	"sort"
	"strings"

	"github.com/voqalize/voqalize-go/internal/callguard"
	"github.com/voqalize/voqalize-go/internal/pystr"
	"github.com/voqalize/voqalize-go/internal/pyunicode"
)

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
	return m.validate(m.Verb != "")
}

// verbPattern is Python's _VERB, matched whole.
var verbPattern = regexp.MustCompile(`^[a-z]{2,12}$`)

// moveTokens is Tokens; the tests of this file stand in an ASCII splitter
// while Tokens is not built (doc/phase3-seams.md, section 1).
var moveTokens = Tokens

// repr is Python's repr of a str, for the messages Python formats with !r
// (Unicode 15.0.0's printable set, as the pinned Python).
func repr(s string) string { return pyunicode.Repr(s) }

// validate is Move.__post_init__. hasVerb is Python's verb is not None: a
// spec's "verb": "" is a verb (and refused), where Move's "" is None.
func (m Move) validate(hasVerb bool) error {
	if strings.TrimFunc(m.ID, pystr.IsSpace) == "" {
		return fmt.Errorf("a move needs an id")
	}
	for _, obj := range m.Objects {
		if len(moveTokens(obj)) == 0 {
			return fmt.Errorf("move %s: object %s needs a word", repr(m.ID), repr(obj))
		}
	}
	for _, claim := range m.Claims {
		for _, part := range strings.Split(claim, "*") {
			if len(moveTokens(part)) == 0 {
				return fmt.Errorf("move %s: claim %s needs words, with a '*' only between two of them", repr(m.ID), repr(claim))
			}
		}
	}
	most := MaxToolArgs
	if hasVerb {
		most = MaxArgs
	}
	if len(m.Args) > most {
		tail := ""
		if hasVerb {
			tail = ", since a cue carries them"
		}
		return fmt.Errorf("move %s takes %d arguments; at most %d%s", repr(m.ID), len(m.Args), most, tail)
	}
	if !hasVerb {
		return nil
	}
	if !verbPattern.MatchString(m.Verb) {
		return fmt.Errorf("move %s: verb %s must be one lowercase word of 2 to 12 letters, with no digit, underscore or dot", repr(m.ID), repr(m.Verb))
	}
	if callguard.CallKeys[m.Verb] {
		return fmt.Errorf("move %s: %s names a function call, and a reply that writes it is held back as one; choose another verb", repr(m.ID), repr(m.Verb))
	}
	if !Cueable(m.Class) {
		return fmt.Errorf("move %s is %s, which is only ever made by a tool; give it no verb", repr(m.ID), string(m.Class))
	}
	return nil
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
	s := &MoveSet{}
	for _, m := range moves {
		if err := s.Add(m); err != nil {
			return nil, err
		}
	}
	return s, nil
}

// Add registers one more move. It fails when the move breaks a rule
// ([Move.Validate]) or repeats an id or a verb, with Python's message ("two
// moves have the id 'x'", "moves 'a' and 'b' share the verb 'v'"), and then
// adds nothing.
func (s *MoveSet) Add(m Move) error {
	if err := m.Validate(); err != nil {
		return err
	}
	return s.add(m)
}

// add is Python's MoveSet.add: the id and verb checks, on a move already
// validated.
func (s *MoveSet) add(m Move) error {
	if _, ok := s.byID[m.ID]; ok {
		return fmt.Errorf("two moves have the id %s", repr(m.ID))
	}
	if m.Verb != "" {
		if other, ok := s.byVerb[m.Verb]; ok {
			return fmt.Errorf("moves %s and %s share the verb %s", repr(other.ID), repr(m.ID), repr(m.Verb))
		}
	}
	if s.byID == nil {
		s.byID = map[string]Move{}
		s.byVerb = map[string]Move{}
	}
	m.Args = slices.Clone(m.Args)
	m.Claims = slices.Clone(m.Claims)
	m.Objects = slices.Clone(m.Objects)
	s.byID[m.ID] = m
	if m.Verb != "" {
		s.byVerb[m.Verb] = m
	}
	s.order = append(s.order, m.ID)
	return nil
}

// Get returns the move with this id, if there is one.
func (s *MoveSet) Get(id string) (Move, bool) {
	m, ok := s.byID[id]
	return m, ok
}

// ByVerb returns the move a reply names with verb, if there is one.
func (s *MoveSet) ByVerb(verb string) (Move, bool) {
	m, ok := s.byVerb[verb]
	return m, ok
}

// Verbs returns every verb a reply may use, sorted (Python's frozenset has
// no order).
func (s *MoveSet) Verbs() []string {
	verbs := make([]string, 0, len(s.byVerb))
	for v := range s.byVerb {
		verbs = append(verbs, v)
	}
	sort.Strings(verbs)
	return verbs
}

// Has reports whether a move has this id (Python's move_id in moves).
func (s *MoveSet) Has(id string) bool {
	_, ok := s.byID[id]
	return ok
}

// All yields the moves in the order they were added (Python's iter(moves)).
func (s *MoveSet) All() iter.Seq[Move] {
	return func(yield func(Move) bool) {
		for _, id := range s.order {
			if !yield(s.byID[id]) {
				return
			}
		}
	}
}

// Len returns how many moves the set holds.
func (s *MoveSet) Len() int {
	return len(s.order)
}
