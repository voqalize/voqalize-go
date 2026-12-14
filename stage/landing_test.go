package stage

import (
	"math"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/voqalize/voqalize-go"
)

// Ports of Python's tests/unit/stage/test_landing.py: the moment the page
// shows what a move did, the brain gets one written line to say at once, and
// the move is no longer taken for a slow one.

var (
	landFilter = Move{ID: "shop.filter", Class: MoveClassReversible, Args: []string{"size"}}
	landCue    = Move{ID: "shop.cue", Verb: "filter", Class: MoveClassReversible, Args: []string{"facet", "value"}}
	landAdd    = Move{ID: "shop.add", Class: MoveClassConfirmed, Args: []string{"path"}}
)

func rawCue(verb string, a ...string) RawCue { return RawCue{Verb: verb, Args: a} }

// landingStage is Python's _stage(line): every OnLanded call kept, line
// returned.
func landingStage(t *testing.T, line string) (*Stage, *[]Landing, *fakeClock) {
	t.Helper()
	needsMoves(t)
	var asked []Landing
	clock := newClock(100)
	st := NewStage(func(voqalize.Action) error { return nil }, moveSet(t, landFilter, landCue, landAdd), StageOptions{
		OnLanded: func(l Landing) string { asked = append(asked, l); return line },
		Clock:    clock.now,
	})
	return st, &asked, clock
}

func cueRef(t *testing.T, st *Stage, raw RawCue) string {
	t.Helper()
	ref, err := st.Cue(raw)
	if err != nil || ref == "" {
		t.Fatal(ref, err)
	}
	return ref
}

type shownEvent struct{ n int }

func TestASiteEventForTheRunningMoveGivesItsLineOnce(t *testing.T) {
	st, asked, clock := landingStage(t, "Here are 16.")
	ref := mustSend(t, st, "shop.filter", args("size", "king"), SendOptions{})
	clock.add(4.3)
	shown := &shownEvent{}
	if line := st.Landed([]string{"shop.filter", "shop.cue"}, LandedOptions{Event: shown}); line != "Here are 16." {
		t.Fatal(line)
	}
	if len(*asked) != 1 {
		t.Fatal(*asked)
	}
	l := (*asked)[0]
	if !reflect.DeepEqual(l.Move, landFilter) || l.CallRef != ref || l.Event != shown || l.Result != nil ||
		math.Round(l.Elapsed.Seconds()*10)/10 != 4.3 {
		t.Fatalf("%#v", l)
	}
	// Once a move: the same event again says nothing more.
	if line := st.Landed([]string{"shop.filter"}, LandedOptions{Event: shown}); line != "" {
		t.Fatal(line)
	}
	if len(*asked) != 1 {
		t.Fatal("asked again")
	}
	if !st.LinesWaiting() {
		t.Fatal("no line waiting")
	}
	if lines := st.TakeLines(); !slices.Equal(lines, []string{"Here are 16."}) {
		t.Fatal(lines)
	}
	if lines := st.TakeLines(); len(lines) != 0 {
		t.Fatal(lines)
	}
}

func TestNoLineForAMoveNotRunning(t *testing.T) {
	st, asked, _ := landingStage(t, "Here are 16.")
	if line := st.Landed([]string{"shop.filter"}, LandedOptions{Event: &shownEvent{}}); line != "" || len(*asked) != 0 {
		t.Fatal(line, *asked)
	}
}

func TestAShownMoveGetsNoHoldingLineAndItsResultAddsNothing(t *testing.T) {
	st, asked, clock := landingStage(t, "Here are 16.")
	ref := mustSend(t, st, "shop.filter", args("size", "king"), SendOptions{})
	st.Landed([]string{"shop.filter"}, LandedOptions{Event: &shownEvent{}})
	clock.add(15)
	if h := st.Holding(secs(6)); len(h) != 0 {
		t.Fatal(h)
	}
	if r := st.Running(); len(r) != 1 || !r[0].Shown {
		t.Fatal(r)
	}
	if st.Handle(StageResult{CallRef: ref, Move: "shop.filter", Outcome: OutcomeApplied}) == nil {
		t.Fatal("result")
	}
	if !st.Shown(ref) || len(*asked) != 1 {
		t.Fatal(st.Shown(ref), *asked)
	}
}

func TestAnEventThatDoesNotFitTheMoveIsNotItsLanding(t *testing.T) {
	st, asked, _ := landingStage(t, "Here are 16.")
	ref := mustSend(t, st, "shop.filter", args("size", "king"), SendOptions{})
	// A load shows the listing unfiltered first: not the filter's effect.
	unfiltered := map[string]*string{"size": nil}
	filtered := map[string]*string{"size": ptr("King")}
	fits := func(shown map[string]*string) func(Landing) bool {
		return func(l Landing) bool {
			want, _ := l.Args.Get("size")
			return shown["size"] != nil && strings.ToLower(*shown["size"]) == want
		}
	}
	if line := st.Landed([]string{"shop.filter"}, LandedOptions{Event: unfiltered, Fits: fits(unfiltered)}); line != "" || len(*asked) != 0 {
		t.Fatal(line)
	}
	if st.Running()[0].Shown {
		t.Fatal("shown")
	}
	if line := st.Landed([]string{"shop.filter"}, LandedOptions{Event: filtered, Fits: fits(filtered)}); line != "Here are 16." {
		t.Fatal(line)
	}
	if (*asked)[0].CallRef != ref {
		t.Fatal((*asked)[0])
	}
	// A cue's landing carries its arguments as sent.
	cue := cueRef(t, st, rawCue("filter", "tamano", "King"))
	st.Landed([]string{"shop.cue"}, LandedOptions{Event: filtered, Fits: func(l Landing) bool {
		return slices.Equal(l.CueArgs, []string{"tamano", "King"})
	}})
	if (*asked)[len(*asked)-1].CallRef != cue {
		t.Fatal(*asked)
	}
}

func TestAResultWithNoLineFromTheBrainIsOnlyAnswered(t *testing.T) {
	st, asked, _ := landingStage(t, "")
	ref := mustSend(t, st, "shop.add", args("path", "/x.html"), SendOptions{})
	st.Handle(StageResult{CallRef: ref, Move: "shop.add", Outcome: OutcomeApplied})
	if len(*asked) != 1 || st.Shown(ref) {
		t.Fatal(*asked, st.Shown(ref))
	}
}

func TestAnAppliedResultIsALandingWhenNoEventCameFirst(t *testing.T) {
	st, asked, _ := landingStage(t, "Done.")
	ref := mustSend(t, st, "shop.add", args("path", "/x.html"), SendOptions{})
	st.Handle(StageResult{CallRef: ref, Move: "shop.add", Outcome: OutcomeApplied, Detail: ptr("added")})
	if len(*asked) != 1 || (*asked)[0].Result == nil || *(*asked)[0].Result.Detail != "added" {
		t.Fatal(*asked)
	}
	if lines := st.TakeLines(); !slices.Equal(lines, []string{"Done."}) {
		t.Fatal(lines)
	}
}

func TestAFailedOrPartialResultIsNoLanding(t *testing.T) {
	st, asked, _ := landingStage(t, "Here are 16.")
	ref := mustSend(t, st, "shop.filter", args("size", "king"), SendOptions{})
	st.Handle(StageResult{CallRef: ref, Move: "shop.filter", Outcome: OutcomeFailed})
	ref = mustSend(t, st, "shop.filter", args("size", "queen"), SendOptions{})
	st.Handle(StageResult{CallRef: ref, Move: "shop.filter", Outcome: OutcomePartial})
	if len(*asked) != 0 || st.Shown(ref) {
		t.Fatal(*asked)
	}
}

func TestACueLandsToo(t *testing.T) {
	st, asked, _ := landingStage(t, "Here are 16.")
	cueRef(t, st, rawCue("filter", "Tamaño", "King"))
	if line := st.Landed([]string{"shop.filter", "shop.cue"}, LandedOptions{Event: &shownEvent{}}); line != "Here are 16." {
		t.Fatal(line)
	}
	if !reflect.DeepEqual((*asked)[0].Move, landCue) {
		t.Fatal((*asked)[0].Move)
	}
}

func TestNoLineFromTheBrainKeepsNothing(t *testing.T) {
	st, asked, _ := landingStage(t, "")
	mustSend(t, st, "shop.filter", args("size", "king"), SendOptions{})
	if line := st.Landed([]string{"shop.filter"}, LandedOptions{Event: &shownEvent{}}); line != "" || len(*asked) != 1 {
		t.Fatal(line, *asked)
	}
	if len(st.TakeLines()) != 0 {
		t.Fatal("lines")
	}
	// Still shown: no holding line for it.
	if !st.Running()[0].Shown {
		t.Fatal("not shown")
	}
}

func TestAnOldLineIsLetGo(t *testing.T) {
	st, _, clock := landingStage(t, "Here are 16.")
	mustSend(t, st, "shop.filter", args("size", "king"), SendOptions{})
	st.Landed([]string{"shop.filter"}, LandedOptions{Event: &shownEvent{}})
	clock.add(LandingLineKeep.Seconds() + 1)
	if lines := st.TakeLines(); len(lines) != 0 {
		t.Fatal(lines)
	}
}

func TestTheNewestRunningMoveIsTheOneShown(t *testing.T) {
	st, asked, clock := landingStage(t, "Here are 16.")
	first := cueRef(t, st, rawCue("filter", "Tamaño", "King"))
	clock.add(1)
	second := cueRef(t, st, rawCue("filter", "Color", "Blanco"))
	st.Landed([]string{"shop.cue"}, LandedOptions{Event: &shownEvent{}})
	if (*asked)[0].CallRef != second {
		t.Fatal((*asked)[0].CallRef)
	}
	// By its call_ref, the other.
	st.Landed([]string{"shop.cue"}, LandedOptions{Event: &shownEvent{}, CallRef: first})
	if (*asked)[1].CallRef != first {
		t.Fatal((*asked)[1].CallRef)
	}
}

func TestTheAskAfterALandingLineNeverRepeatsIt(t *testing.T) {
	ask := LandedAsk("Here are 16.")
	if !strings.Contains(ask, `"Here are 16."`) || !strings.Contains(ask, "at most one short sentence") {
		t.Fatal(ask)
	}
	want := `You have just said: "Here are 16.". Never say that again. Add at most one short sentence about what is now on their screen, in the language you speak, or say nothing.`
	if ask != want {
		t.Fatal(ask)
	}
}

func TestAnEventJustBehindItsAppliedResultIsStillItsLanding(t *testing.T) {
	needsMoves(t)
	var asked []Landing
	clock := newClock(100)
	// The page answered a moment before the event that shows it.
	st := NewStage(func(voqalize.Action) error { return nil }, moveSet(t, landFilter, landCue, landAdd), StageOptions{
		OnLanded: func(l Landing) string {
			if l.Result != nil {
				return ""
			}
			asked = append(asked, l)
			return "Here are 16."
		},
		Clock: clock.now,
	})
	ref := mustSend(t, st, "shop.filter", args("size", "king"), SendOptions{})
	st.Handle(StageResult{CallRef: ref, Move: "shop.filter", Outcome: OutcomeApplied})
	if st.Shown(ref) {
		t.Fatal("shown by its result")
	}
	clock.add(1)
	if line := st.Landed([]string{"shop.filter"}, LandedOptions{Event: &shownEvent{}}); line != "Here are 16." {
		t.Fatal(line)
	}
	if !st.Shown(ref) {
		t.Fatal("not shown")
	}
	if line := st.Landed([]string{"shop.filter"}, LandedOptions{Event: &shownEvent{}}); line != "" {
		t.Fatal("twice")
	}
	// Long after its result, an event is the visitor's, not this move's.
	asked = nil
	ref = mustSend(t, st, "shop.filter", args("size", "queen"), SendOptions{})
	st.Handle(StageResult{CallRef: ref, Move: "shop.filter", Outcome: OutcomeApplied})
	clock.add(LandedAfterResult.Seconds() + 1)
	if line := st.Landed([]string{"shop.filter"}, LandedOptions{Event: &shownEvent{}}); line != "" || len(asked) != 0 {
		t.Fatal(line, asked)
	}
}
