package stage

import "testing"

// Ported from Python's tests/unit/stage/test_promises.py. Python tests the
// promise guard through the Stage (send, end_turn, on_unkept); this file
// tests the part that is promises.go's, ClaimIn and PromiseIn, on the same
// sentences. The Stage's side of each test (a sent or running move keeps
// its claim, one report per turn, questions skipped, begin_turn) is DI's
// director, tested in director_test.go; Move's claim and object rules are
// Move.Validate's (moves_test.go).

var bookObjects = []string{
	"calendar", "availability", "dates", "days", "nights", "rooms", "rates", "prices",
	"calendario", "disponibilidad", "fechas", "noches", "habitaciones", "tarifas", "precios",
}

var roomObjects = []string{"room", "habitacion"}

// promise is the first sentence of said that promises one of objects, as
// the director reads a turn (questions are the director's to skip).
func promise(objects []string, said string) any {
	for _, s := range Sentences(said) {
		if got, ok := PromiseIn(objects, s); ok {
			return got
		}
	}
	return nil
}

func TestAClaimWithItsMoveSentIsKept(t *testing.T) {
	// The Stage part (the move sent after the words keeps the claim) is DI's.
	eq(t, ClaimIn("opening the * calendar", "I'm opening the calendar for you."), true)
}

func TestAClaimWithoutItsMoveIsReportedOnce(t *testing.T) {
	eq(t, ClaimIn("opening the * calendar", "I'm opening the Atacama calendar for three nights."), true)
	eq(t, ClaimIn("opening the * calendar", "I'm opening the calendar now."), true)
	// A * stands for up to ClaimGap words, no more.
	eq(t, ClaimIn("opening the * calendar", "opening the one two three calendar"), true)
	eq(t, ClaimIn("opening the * calendar", "opening the one two three four calendar"), false)
}

func TestASpanishClaimMatchesWithoutItsAccents(t *testing.T) {
	eq(t, ClaimIn("reviso la disponibilidad", "Ahora REVISO la disponibilidad para noviembre."), true)
	eq(t, ClaimIn("abro el calendario", "Ya. Ábro el calendario de Atacama."), true)
}

func TestAClaimInsideALongerWordIsNotOne(t *testing.T) {
	said := "We were rechecking availability last week, and reopening it later."
	eq(t, ClaimIn("checking availability", said), false)
	eq(t, ClaimIn("opening it", said), false)
}

// test_a_running_or_cued_move_keeps_its_claim: not ported here: which moves
// are running or cued is the director's (director_test.go).
// test_an_offer_is_not_a_claim: not ported here: the director skips a
// question before it asks ClaimIn (PromiseIn's doc says so).
// test_begin_turn_forgets_a_turn_cut_off: not ported here: the director's.
// test_a_claim_needs_words_on_both_sides_of_a_gap and
// test_an_object_needs_a_word: not ported here: Move.Validate's (SP,
// moves_test.go), which uses Tokens.

func TestTheLivePromisesAreHeard(t *testing.T) {
	for _, c := range [][2]string{
		{"I'll open the calendar. I'm checking Patagonia National Park for November.", "open the calendar"},
		{"I'm selecting three nights to see the rates.", "selecting three nights"},
		{"Happy to help. I'm opening the rooms and rates for your three nights.", "opening the rooms"},
	} {
		eq(t, promise(bookObjects, c[0]), c[1])
	}
	// A plural names its singular object; a plural object never hears one.
	eq(t, promise(roomObjects, "Happy to help. I'm opening the rooms and rates for your three nights."), "opening the rooms")
	eq(t, promise([]string{"rooms"}, "I'm reading you the room."), nil)
}

func TestOtherShapesAreHeard(t *testing.T) {
	for _, c := range [][2]string{
		{"Te abro el calendario de Atacama.", "abro el calendario"},
		{"Voy a revisar las fechas para noviembre.", "revisar las fechas"},
		{"Estoy buscando la disponibilidad de Atacama.", "buscando la disponibilidad"},
		{"Déjame mostrarte las tarifas.", "mostrarte las tarifas"},
		{"Sí, reviso las noches que pediste.", "reviso las noches"},
		{"Let me pull up the prices for you.", "pull up the prices"},
		{"I will check the Atacama availability now.", "check the atacama availability"},
		{"I’m just now opening the dates.", "opening the dates"},
	} {
		eq(t, promise(bookObjects, c[0]), c[1])
	}
}

func TestWhatIsNotAPromise(t *testing.T) {
	// The two questions of Python's list ("Shall I open the calendar?",
	// "¿Te abro el calendario?") are skipped by the director, not here.
	for _, said := range []string{
		"I opened the calendar.",
		"I've opened the calendar for you.",
		"The rooms start at nine hundred a night.",
		"Rooms and rates depend on the dates.",
		"I'm sorry, the rooms are full.",
		"I'm not opening the calendar yet.",
		"No voy a abrir el calendario todavía.",
		"If you like, I'll open the calendar.",
		"Si quieres, te abro el calendario.",
		"I'll tell you more about the lodge and its nights.",
		"I'm reading you the room.",
	} {
		if got := promise(bookObjects, said); got != nil {
			t.Errorf("%q: promise %q", said, got)
		}
	}
}

func TestASentenceThatNamesTwoMovesIsKeptByEither(t *testing.T) {
	// Which move keeps it is the director's; both objects are heard here.
	eq(t, promise(bookObjects, "I'm opening the rooms and rates for your three nights."), "opening the rooms")
	eq(t, promise(roomObjects, "I'm selecting the Suite room for you."), "selecting the suite room")
	eq(t, promise(bookObjects, "I'm selecting the Suite room for you."), nil)
}

func TestAnExactClaimStillCountsBesideTheShape(t *testing.T) {
	eq(t, ClaimIn("checking availability", "Checking availability for you."), true)
	for _, claim := range []string{"opening the * calendar", "checking availability", "abro el calendario", "reviso la disponibilidad"} {
		eq(t, ClaimIn(claim, "I'll open the calendar."), false)
	}
}

func TestAPromiseItsOwnCueMadeIsKept(t *testing.T) {
	// Kept or not is the director's; the promise itself is heard.
	eq(t, promise(bookObjects, "Here it is. I'll show you the rooms at the lodge."), "show you the rooms")
}

func TestPromiseInEdges(t *testing.T) {
	eq(t, promise(nil, "I'll open the calendar."), nil)
	eq(t, promise([]string{"…"}, "I'll open the calendar."), nil)
	eq(t, promise([]string{"party"}, "I'll book the parties."), "book the parties")
	eq(t, promise([]string{"party"}, "When ready I'll book the party."), nil)
	eq(t, ClaimIn("opening *", "opening"), true)
	eq(t, ClaimIn("x", ""), false)
}
