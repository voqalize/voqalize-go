package stage

import (
	"slices"
	"strings"
	"testing"
)

// Ports of Python's tests/unit/stage/test_moves.py: moves are checked where
// they are declared, not in the middle of a call.

func wantErr(t *testing.T, err error, match string) {
	t.Helper()
	if err == nil {
		t.Fatalf("no error; want one matching %q", match)
	}
	if !strings.Contains(err.Error(), match) {
		t.Fatalf("error %q does not hold %q", err.Error(), match)
	}
}

func TestACueableMoveWithAVerb(t *testing.T) {
	m := Move{ID: "core.show", Verb: "show", Class: MoveClassLook, Args: []string{"target"}}
	if err := m.Validate(); err != nil {
		t.Fatal(err)
	}
	if m.Verb != "show" || !slices.Equal(m.Args, []string{"target"}) || m.Say != "" {
		t.Fatalf("%+v", m)
	}
}

// test_a_verb_is_one_short_lowercase_word: its "" case is not ported for
// Move: Go's "" is Python's None (a move only a tool makes), so Move{Verb:
// ""} is valid. A spec's "verb": "" is still refused
// (TestAnEmptyVerbInASpecIsRefused).
func TestAVerbIsOneShortLowercaseWord(t *testing.T) {
	for _, verb := range []string{"Show", "s", "show_it", "show2", "core.show", "averyveryverylongverb"} {
		wantErr(t, Move{ID: "x", Verb: verb, Class: MoveClassLook}.Validate(), "lowercase word")
	}
}

func TestAnEmptyVerbInASpecIsRefused(t *testing.T) {
	_, err := LoadSpec([]byte(`{"stage":1,"id":"shop","moves":[{"id":"x","verb":"","class":"look"}]}`))
	wantErr(t, err, "move 'x': verb '' must be one lowercase word of 2 to 12 letters")
}

func TestAVerbThatNamesAFunctionCallIsRefused(t *testing.T) {
	for _, verb := range []string{"name", "function", "tool", "call", "args", "action"} {
		wantErr(t, Move{ID: "x", Verb: verb, Class: MoveClassLook}.Validate(), "function call")
	}
}

func TestAConfirmedMoveHasNoVerb(t *testing.T) {
	wantErr(t, Move{ID: "cart.add", Verb: "add", Class: MoveClassConfirmed}.Validate(), "only ever made by a tool")
	if err := (Move{ID: "cart.add", Class: MoveClassConfirmed}).Validate(); err != nil {
		t.Fatal(err)
	}
}

func TestACueTakesAtMostFourArgsAndAToolMoveTwelve(t *testing.T) {
	wantErr(t, Move{ID: "x", Verb: "show", Class: MoveClassLook, Args: strings.Split("abcde", "")}.Validate(),
		"at most 4, since a cue carries them")
	if err := (Move{ID: "x", Class: MoveClassLook, Args: strings.Split("abcde", "")}).Validate(); err != nil {
		t.Fatal(err)
	}
	wantErr(t, Move{ID: "x", Class: MoveClassLook, Args: strings.Split("abcdefghijklm", "")}.Validate(), "at most 12")
}

func TestAMoveSetRefusesDuplicates(t *testing.T) {
	show := Move{ID: "core.show", Verb: "show", Class: MoveClassLook}
	_, err := NewMoveSet(show, Move{ID: "core.show", Verb: "ring", Class: MoveClassLook})
	wantErr(t, err, "id")
	_, err = NewMoveSet(show, Move{ID: "core.other", Verb: "show", Class: MoveClassLook})
	wantErr(t, err, "share the verb")
	moves, err := NewMoveSet(show, Move{ID: "cart.add", Class: MoveClassConfirmed})
	if err != nil {
		t.Fatal(err)
	}
	if m, ok := moves.ByVerb("show"); !ok || m.ID != "core.show" {
		t.Fatal("by verb")
	}
	if m, ok := moves.Get("core.show"); !ok || m.Verb != "show" {
		t.Fatal("get")
	}
	if !slices.Equal(moves.Verbs(), []string{"show"}) || moves.Len() != 2 || !moves.Has("cart.add") {
		t.Fatalf("verbs %v len %d", moves.Verbs(), moves.Len())
	}
}

// The rest are Go's own: Python's messages word for word, and the MoveSet's
// zero value, order and refusal leaving it unchanged.

func TestMoveMessagesArePythons(t *testing.T) {
	cases := []struct {
		m    Move
		want string
	}{
		{Move{ID: " \x1c", Class: MoveClassLook}, "a move needs an id"},
		{Move{ID: "x", Class: MoveClassLook, Objects: []string{"..."}}, "move 'x': object '...' needs a word"},
		{Move{ID: "x", Class: MoveClassLook, Claims: []string{"opening *"}}, "move 'x': claim 'opening *' needs words, with a '*' only between two of them"},
		{Move{ID: "x", Class: MoveClassLook, Args: make([]string, 13)}, "move 'x' takes 13 arguments; at most 12"},
		{Move{ID: "x", Verb: "show", Class: MoveClassLook, Args: make([]string, 5)}, "move 'x' takes 5 arguments; at most 4, since a cue carries them"},
		{Move{ID: "x", Verb: "Show", Class: MoveClassLook}, "move 'x': verb 'Show' must be one lowercase word of 2 to 12 letters, with no digit, underscore or dot"},
		{Move{ID: "x", Verb: "tool", Class: MoveClassLook}, "move 'x': 'tool' names a function call, and a reply that writes it is held back as one; choose another verb"},
		{Move{ID: "x", Verb: "add", Class: MoveClassConfirmed}, "move 'x' is confirmed, which is only ever made by a tool; give it no verb"},
		{Move{ID: "it's", Verb: "add", Class: MoveClassConfirmed}, `move "it's" is confirmed`},
	}
	for _, c := range cases {
		err := c.m.Validate()
		if err == nil || !strings.HasPrefix(err.Error(), c.want) {
			t.Errorf("%+v: %v; want %q", c.m, err, c.want)
		}
	}
	if err := (Move{ID: "x", Class: MoveClassLook, Claims: []string{"opening the * calendar"}, Objects: []string{"room"}}).Validate(); err != nil {
		t.Fatal(err)
	}
}

func TestTheZeroMoveSetIsUsableAndKeepsOrder(t *testing.T) {
	var s MoveSet
	if s.Len() != 0 || s.Has("x") || len(s.Verbs()) != 0 {
		t.Fatal("not empty")
	}
	for _, m := range []Move{
		{ID: "b.ring", Verb: "ring", Class: MoveClassLook},
		{ID: "a.show", Verb: "show", Class: MoveClassLook},
		{ID: "c.add", Class: MoveClassConfirmed},
	} {
		if err := s.Add(m); err != nil {
			t.Fatal(err)
		}
	}
	var ids []string
	for m := range s.All() {
		ids = append(ids, m.ID)
	}
	if !slices.Equal(ids, []string{"b.ring", "a.show", "c.add"}) || !slices.Equal(s.Verbs(), []string{"ring", "show"}) {
		t.Fatalf("%v %v", ids, s.Verbs())
	}
	if err := s.Add(Move{ID: "d.x", Verb: "Bad", Class: MoveClassLook}); err == nil || s.Len() != 3 {
		t.Fatal("a refused move was added")
	}
	if err := s.Add(Move{ID: "b.ring", Class: MoveClassLook}); err == nil || s.Len() != 3 {
		t.Fatal("a repeated id was added")
	}
}

func TestCueable(t *testing.T) {
	for cls, want := range map[MoveClass]bool{
		MoveClassLook: true, MoveClassNavigate: true, MoveClassReversible: true,
		MoveClassConfirmed: false, "commit": false,
	} {
		if Cueable(cls) != want {
			t.Errorf("Cueable(%q) != %v", cls, want)
		}
	}
}
