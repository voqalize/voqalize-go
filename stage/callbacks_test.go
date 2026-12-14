package stage

import (
	"slices"
	"sync"
	"testing"

	"github.com/voqalize/voqalize-go"
	"github.com/voqalize/voqalize-go/internal/pyjson"
)

// Override 2 (orchestrator, parity with Python): every callback runs with the
// Stage unlocked and may call it back, as Python's may; it sees the Stage as
// Python's would at that point.

func TestCallbacksMayCallTheStageBack(t *testing.T) {
	needsMoves(t)
	clock := newClock(100)
	var st *Stage
	var seen []string
	dispatch := func(a voqalize.Action) error {
		// The move is minted and in flight when it is dispatched.
		ref := ""
		switch a := a.(type) {
		case StageMove:
			ref = a.CallRef
		case StageCue:
			ref = a.CallRef
		}
		if _, ok := st.MoveOf(ref); !ok {
			t.Errorf("%s not minted at dispatch", ref)
		}
		seen = append(seen, "dispatch "+ref)
		return nil
	}
	st = NewStage(dispatch, moveSet(t, testMoves(t)...), StageOptions{
		Clock: clock.now,
		Resolve: func(m Move, a []string) ([]string, bool) {
			seen = append(seen, "resolve busy="+st.Busy())
			return a, a[0] != "Nowhere"
		},
		OnDrop: func(raw RawCue, why Dropped) {
			// A brain may send a tool move in its place.
			ref, err := st.Send("core.show", args("target", "fallback"), SendOptions{})
			seen = append(seen, "drop then sent "+ref)
			if err != nil {
				t.Error(err)
			}
		},
		OnProgress: func(p StageProgress) {
			r := st.Running()
			seen = append(seen, "progress, phase seen "+string(r[0].Phase))
		},
		OnLanded: func(l Landing) string {
			// The move is still running while its line is asked for (Python:
			// _show runs before _land).
			running := slices.ContainsFunc(st.Running(), func(r Running) bool { return r.CallRef == l.CallRef })
			seen = append(seen, "landed, running="+map[bool]string{true: "yes", false: "no"}[running])
			return "Here it is."
		},
	})
	ref := mustSend(t, st, "core.page", args("path", "/rooms"), SendOptions{})
	st.Handle(StageProgress{CallRef: ref, Move: "core.page", Phase: PhaseLoading})
	if _, err := st.Cue(RawCue{Verb: "show", Args: []string{"Nowhere"}}); err != nil {
		t.Fatal(err)
	}
	if line := st.Landed([]string{"core.page"}, LandedOptions{Fits: func(l Landing) bool {
		seen = append(seen, "fits shown="+map[bool]string{true: "yes", false: "no"}[st.Shown(l.CallRef)])
		return true
	}}); line != "Here it is." {
		t.Fatal(line)
	}
	st.Handle(result(ref, "core.page", OutcomeApplied))
	want := []string{
		"dispatch c1",
		"progress, phase seen loading",
		"resolve busy=core.page",
		"dispatch c2",
		"drop then sent c2",
		"fits shown=no",
		"landed, running=yes",
	}
	if !slices.Equal(seen, want) {
		t.Fatalf("%q", seen)
	}
}

func TestOnUnkeptMaySendTheMove(t *testing.T) {
	needsCues(t)
	claimed := Move{ID: "cart.add", Class: MoveClassConfirmed, Args: []string{"product"}, Claims: []string{"adding it"}}
	var st *Stage
	var sent []string
	st = NewStage(func(voqalize.Action) error { return nil }, moveSet(t, append(testMoves(t)[:3], claimed)...), StageOptions{
		OnUnkept: func(m Move, phrase, sentence string) {
			ref, err := st.Send(m.ID, args("product", "p1"), SendOptions{NoQueue: true})
			if err != nil {
				t.Error(err)
			}
			sent = append(sent, ref)
		},
	})
	turn(t, st, start(), chunk("I'm adding it to your cart."), end())
	if u := st.EndTurn(); len(u) != 1 || !slices.Equal(sent, []string{"c1"}) {
		t.Fatal(u, sent)
	}
	// The next turn began after the callback: what it sent is not this turn's.
	if u := st.EndTurn(); len(u) != 0 {
		t.Fatal(u)
	}
}

// A move another goroutine settles while OnLanded runs is not settled
// twice: its result comes back Late, as after Expire.
func TestAMoveExpiredWhileOnLandedRunsComesBackLate(t *testing.T) {
	needsMoves(t)
	clock := newClock(100)
	var st *Stage
	st = NewStage(func(voqalize.Action) error { return nil }, moveSet(t, testMoves(t)...), StageOptions{
		Clock: clock.now,
		OnLanded: func(l Landing) string {
			if l.Result != nil {
				// Another goroutine's Abandon runs while this one waits.
				var wg sync.WaitGroup
				wg.Add(1)
				go func() {
					defer wg.Done()
					if _, ok := st.Abandon(l.CallRef, ""); !ok {
						t.Error("not in flight")
					}
				}()
				wg.Wait()
			}
			return ""
		},
	})
	ref := mustSend(t, st, "core.page", args("path", "/rooms"), SendOptions{})
	got := handled(t, st.Handle(result(ref, "core.page", OutcomeApplied)))
	if !got.Late || got.Outcome != OutcomeApplied {
		t.Fatalf("%#v", got)
	}
	if st.Handle(result(ref, "core.page", OutcomeApplied)) != nil {
		t.Fatal("twice")
	}
}

// The Stage is safe for concurrent use: a turn, OnRTVI and Watch at once.
func TestTheStageIsSafeForConcurrentUse(t *testing.T) {
	st, _, clock := newStage(t, StageOptions{OnLanded: func(Landing) string { return "x" }})
	var wg sync.WaitGroup
	for g := range 4 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for i := range 50 {
				ref, _ := st.Send("core.show", args("target", g*100+i), SendOptions{})
				st.Handle(StageProgress{CallRef: ref, Move: "core.show", Phase: PhaseActing})
				st.Landed([]string{"core.show"}, LandedOptions{})
				st.Handle(result(ref, "core.show", OutcomeApplied))
				clock.add(0.01)
				st.Expire()
				st.Running()
				st.TakeLines()
			}
		}()
	}
	wg.Wait()
	if len(st.Running()) != 0 {
		t.Fatal(st.Running())
	}
}

// A site event's type is logged by Python's name for the value it stands
// for.
func TestTypeNameIsPythons(t *testing.T) {
	type siteEvent struct{}
	type label string
	for _, c := range []struct {
		v    any
		want string
	}{
		{nil, "NoneType"}, {map[string]any{}, "dict"}, {pyjson.Object{}, "dict"}, {[]any{}, "list"}, {[2]int{}, "list"},
		{"x", "str"}, {label("x"), "str"}, {1, "int"}, {uint8(1), "int"}, {1.5, "float"}, {true, "bool"},
		{pyjson.Number("2"), "int"}, {pyjson.Number("2.0"), "float"}, {siteEvent{}, "siteEvent"}, {&siteEvent{}, "siteEvent"},
		{ptr("x"), "str"},
	} {
		if got := typeName(c.v); got != c.want {
			t.Errorf("%#v: %s, want %s", c.v, got, c.want)
		}
	}
}
