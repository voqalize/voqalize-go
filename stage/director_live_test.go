package stage

import (
	"context"
	"errors"
	"math"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/voqalize/voqalize-go"
	"github.com/voqalize/voqalize-go/wire"
)

// Ports of Python's tests/unit/stage/test_director_live.py: what two live
// dev calls taught the director.

// ─── a result after unknown ────────────────────────────────────────────────

func TestAResultAfterUnknownComesBackLateOnce(t *testing.T) {
	st, _, clock := newStage(t, StageOptions{})
	if ref := mustSend(t, st, "shop.filter", args("facet", "brand", "value", "King"), SendOptions{}); ref != "c1" {
		t.Fatal(ref)
	}
	clock.add(21)
	ex := st.Expire()
	if len(ex) != 1 || ex[0].Outcome != OutcomeUnknown || ex[0].Late {
		t.Fatal(ex)
	}
	clock.add(5)
	r := result("c1", "shop.filter", OutcomeApplied)
	r.Detail = ptr("King applied; 8 products")
	late := handled(t, st.Handle(r))
	if !late.Late || late.Outcome != OutcomeApplied || *late.Detail != "King applied; 8 products" {
		t.Fatal(late)
	}
	if st.Handle(result("c1", "shop.filter", OutcomeApplied)) != nil {
		t.Fatal("twice")
	}
}

func TestAnInterimAfterUnknownDoesNotUseUpTheCorrection(t *testing.T) {
	st, _, clock := newStage(t, StageOptions{})
	mustSend(t, st, "core.page", args("path", "/rooms"), SendOptions{})
	clock.add(26)
	if len(st.Expire()) != 1 {
		t.Fatal("expire")
	}
	r := result("c1", "core.page", OutcomeApplied)
	r.Moved = true
	interim := handled(t, st.Handle(r))
	if !interim.Late || !interim.Moved {
		t.Fatal(interim)
	}
	r = result("c1", "site.arrive", OutcomeApplied)
	r.Detail = ptr("opened /rooms")
	final := handled(t, st.Handle(r))
	if !final.Late || final.Move != "core.page" {
		t.Fatal(final)
	}
}

func TestAResultForAMoveAlreadyAnsweredIsADuplicate(t *testing.T) {
	st, _, _ := newStage(t, StageOptions{})
	mustSend(t, st, "core.show", args("target", "Rooms"), SendOptions{})
	if st.Handle(result("c1", "core.show", OutcomeApplied)) == nil {
		t.Fatal("first")
	}
	if st.Handle(result("c1", "core.show", OutcomeApplied)) != nil {
		t.Fatal("second")
	}
}

func TestFinishedMovesAreForgottenAfterAMinute(t *testing.T) {
	st, _, clock := newStage(t, StageOptions{})
	mustSend(t, st, "core.show", args("target", "Rooms"), SendOptions{})
	clock.add(11)
	if len(st.Expire()) != 1 {
		t.Fatal("expire")
	}
	clock.add(FinishedKeep.Seconds() + 1)
	if st.Handle(result("c1", "core.show", OutcomeApplied)) != nil {
		t.Fatal("remembered")
	}
}

// ─── expiry on time ────────────────────────────────────────────────────────

func TestNextDeadlineIsTheEarliestInFlight(t *testing.T) {
	st, _, clock := newStage(t, StageOptions{})
	if _, ok := st.NextDeadline(); ok {
		t.Fatal("deadline with nothing in flight")
	}
	mustSend(t, st, "core.page", args("path", "/rooms"), SendOptions{})
	mustSend(t, st, "core.show", args("target", "Rooms"), SendOptions{})
	if d, _ := st.NextDeadline(); !d.Equal(clock.now().Add(10 * time.Second)) {
		t.Fatal(d)
	}
	st.Handle(result("c2", "core.show", OutcomeApplied))
	if d, _ := st.NextDeadline(); !d.Equal(clock.now().Add(25 * time.Second)) {
		t.Fatal(d)
	}
}

var errStop = errors.New("stop")

func TestWatchExpiresEachMoveAsItFallsDue(t *testing.T) {
	st, _, clock := newStage(t, StageOptions{})
	mustSend(t, st, "core.show", args("target", "Rooms"), SendOptions{})
	var waits []time.Duration
	var expired []StageResult
	sleep := func(ctx context.Context, d time.Duration) error {
		waits = append(waits, d)
		clock.add(d.Seconds())
		if len(expired) > 0 {
			return errStop
		}
		return nil
	}
	err := st.Watch(context.Background(), func(r StageResult) error {
		expired = append(expired, r)
		return nil
	}, WatchOptions{Poll: 250 * time.Millisecond, Sleep: sleep})
	if !errors.Is(err, errStop) {
		t.Fatal(err)
	}
	if len(expired) != 1 || expired[0].CallRef != "c1" {
		t.Fatal(expired)
	}
	// It looked every quarter second, never more than that late.
	if slices.Max(waits) > 250*time.Millisecond || len(waits) < 40 || len(waits) > 41 {
		t.Fatal(len(waits), slices.Max(waits))
	}
}

func TestWatchTakesAPlainCallbackToo(t *testing.T) {
	st, _, clock := newStage(t, StageOptions{})
	mustSend(t, st, "core.show", args("target", "Rooms"), SendOptions{})
	var expired []StageResult
	sleep := func(ctx context.Context, d time.Duration) error {
		clock.add(10)
		if len(expired) > 0 {
			return errStop
		}
		return nil
	}
	err := st.Watch(context.Background(), func(r StageResult) error { expired = append(expired, r); return nil }, WatchOptions{Sleep: sleep})
	if !errors.Is(err, errStop) || len(expired) != 1 {
		t.Fatal(err, expired)
	}
}

// Go-only: Watch returns ctx's error, and the first error onExpired returns.
func TestWatchEndsWithItsContextOrOnExpiredsError(t *testing.T) {
	st, _, clock := newStage(t, StageOptions{})
	ctx, cancel := context.WithCancel(context.Background())
	sleep := func(ctx context.Context, d time.Duration) error {
		clock.add(d.Seconds())
		cancel()
		return ctx.Err()
	}
	if err := st.Watch(ctx, func(StageResult) error { return nil }, WatchOptions{Sleep: sleep}); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	mustSend(t, st, "core.show", args("target", "Rooms"), SendOptions{})
	boom := errors.New("boom")
	sleep = func(ctx context.Context, d time.Duration) error { clock.add(d.Seconds()); return nil }
	if err := st.Watch(context.Background(), func(StageResult) error { return boom }, WatchOptions{Sleep: sleep}); !errors.Is(err, boom) {
		t.Fatal(err)
	}
	// The real sleep honours ctx.
	ctx, cancel = context.WithCancel(context.Background())
	cancel()
	if err := realSleep(ctx, time.Hour); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	if err := realSleep(context.Background(), 0); err != nil {
		t.Fatal(err)
	}
}

// ─── progress ──────────────────────────────────────────────────────────────

func TestProgressExtendsTheDeadlineAndComesBack(t *testing.T) {
	var told []StageProgress
	st, _, clock := newStage(t, StageOptions{OnProgress: func(p StageProgress) { told = append(told, p) }})
	mustSend(t, st, "shop.filter", args("facet", "brand", "value", "King"), SendOptions{})
	clock.add(15)
	got := st.Handle(StageProgress{CallRef: "c1", Move: "shop.filter", Phase: PhaseWaitingSite, Elapsed: 15 * time.Second})
	p, ok := got.(StageProgress)
	if !ok || p.Phase != PhaseWaitingSite || !reflect.DeepEqual(told, []StageProgress{p}) {
		t.Fatal(got, told)
	}
	clock.add(15)
	if len(st.Expire()) != 0 {
		t.Fatal("expired")
	}
	r := st.Running()
	if len(r) != 1 || r[0].CallRef != "c1" || r[0].Phase != PhaseWaitingSite || r[0].Elapsed != 30*time.Second {
		t.Fatal(r)
	}
	clock.add(6)
	if ex := st.Expire(); len(ex) != 1 || ex[0].Outcome != OutcomeUnknown {
		t.Fatal(ex)
	}
	// A progress for a move no longer running is nothing.
	if st.Handle(StageProgress{CallRef: "c1", Move: "shop.filter", Phase: PhaseActing}) != nil {
		t.Fatal("progress after")
	}
}

func TestProgressNeverShortensACueDeadline(t *testing.T) {
	st, _, clock := newStage(t, StageOptions{})
	if ref, err := st.Cue(RawCue{Verb: "show", Args: []string{"Rooms"}, At: "Our rooms"}); err != nil || ref != "c1" {
		t.Fatal(ref, err)
	}
	st.Handle(&StageProgress{CallRef: "c1", Move: "core.show", Phase: PhaseQueued})
	clock.add(CueWait.Seconds())
	if len(st.Expire()) != 0 {
		t.Fatal("expired")
	}
}

func TestHoldingHandsOutSlowReversibleAndConfirmedMovesOnce(t *testing.T) {
	st, _, clock := newStage(t, StageOptions{})
	mustSend(t, st, "core.show", args("target", "Rooms"), SendOptions{})
	mustSend(t, st, "cart.add", args("product", "p1"), SendOptions{})
	clock.add(HoldingLine.Seconds() - 1)
	if len(st.Holding(HoldingLine)) != 0 {
		t.Fatal("early")
	}
	clock.add(1.5)
	h := st.Holding(HoldingLine)
	if len(h) != 1 || h[0].Move.ID != "cart.add" || math.Abs(h[0].Elapsed.Seconds()-(HoldingLine.Seconds()+0.5)) > 1e-6 {
		t.Fatal(h)
	}
	if len(st.Holding(HoldingLine)) != 0 {
		t.Fatal("twice")
	}
}

func TestThePageEventsParseProgress(t *testing.T) {
	msg := voqalize.RTVIMessage{Type: wire.RTVITypeUIEvent, Data: wire.JSON(
		`{"event": "stage_progress", "payload": {"call_ref": "c1", "move": "core.page", "phase": "loading", "ms": 300}}`)}
	got, ok := StagePageEvents.Parse(context.Background(), msg)
	want := StageProgress{CallRef: "c1", Move: "core.page", Phase: PhaseLoading, Elapsed: 300 * time.Millisecond}
	if !ok || got != want {
		t.Fatalf("%#v", got)
	}
}

func TestAnOldPageResultWithoutTelemetryStillParses(t *testing.T) {
	msg := voqalize.RTVIMessage{Type: wire.RTVITypeUIEvent, Data: wire.JSON(
		`{"event": "stage_result", "payload": {"call_ref": "c1", "move": "m", "outcome": "applied", "refused": [], "moved": false}}`)}
	got, ok := StagePageEvents.Parse(context.Background(), msg)
	r, isResult := got.(StageResult)
	if !ok || !isResult || r.Fired != nil || r.Lag != nil || r.Late {
		t.Fatalf("%#v", got)
	}
}

// ─── a cue the resolver drops leaves the sentence to the backstop ──────────

func TestAnUnresolvedModelCueDoesNotSilenceTheBackstop(t *testing.T) {
	needsCues(t)
	var offered [][]PlacedCue
	backstop := func(sentence string, index int, placed []PlacedCue) []AutoCue {
		offered = append(offered, placed)
		if len(placed) > 0 {
			return nil
		}
		return []AutoCue{{Verb: "show", Args: []string{"Spa"}}}
	}
	var resolved [][]string
	resolve := func(m Move, a []string) ([]string, bool) {
		resolved = append(resolved, a)
		if slices.Equal(a, []string{"Nowhere"}) {
			return nil, false
		}
		out := make([]string, len(a))
		for i, x := range a {
			out[i] = strings.ToUpper(x)
		}
		return out, true
	}
	var drops []string
	onDrop := func(raw RawCue, why Dropped) { drops = append(drops, raw.Args[0]+" "+string(why)) }
	st, rec, _ := newStage(t, StageOptions{Backstop: backstop, Resolve: resolve, OnDrop: onDrop})
	text := "{show: Nowhere} The spa opens at nine. {show: Rooms} Rooms are upstairs."
	turn(t, st, start(), chunk(text), end())
	if len(offered) != 2 || len(offered[0]) != 0 || len(offered[1]) != 1 ||
		offered[1][0].Verb != "show" || !slices.Equal(offered[1][0].Args, []string{"ROOMS"}) {
		t.Fatalf("%#v", offered)
	}
	if !slices.Equal(drops, []string{"Nowhere unresolved"}) {
		t.Fatal(drops)
	}
	cues := rec.cues()
	if len(cues) != 2 || !slices.Equal(cues[0].Args, []string{"SPA"}) || cues[0].At != "The spa opens at nine. Rooms are" ||
		!slices.Equal(cues[1].Args, []string{"ROOMS"}) || cues[1].At != "Rooms are upstairs." {
		t.Fatalf("%#v", cues)
	}
	// Each of the model's cues was resolved once; the backstop's once, when sent.
	got := make([]string, len(resolved))
	for i, r := range resolved {
		got[i] = strings.Join(r, "|")
	}
	slices.Sort(got)
	if !slices.Equal(got, []string{"Nowhere", "Rooms", "Spa"}) {
		t.Fatal(got)
	}
}

func TestACueResolvedAtItsSentenceEndKeepsWhatTheModelWrote(t *testing.T) {
	needsCues(t)
	logs := captureLogs(t)
	resolve := func(m Move, a []string) ([]string, bool) {
		if slices.Equal(a, []string{"Tamaño", "king"}) {
			return []string{"tamano", "King", "/12-sabanas"}, true
		}
		return a, true
	}
	moves := append(testMoves(t)[:2], Move{ID: "shop.filter", Verb: "filter", Class: MoveClassReversible, Args: []string{"facet", "value", "path"}})
	rec := &recorder{}
	st := NewStage(rec.dispatch, moveSet(t, moves...), StageOptions{
		Resolve:  resolve,
		Backstop: func(string, int, []PlacedCue) []AutoCue { return nil },
	})
	// Python subclasses Stage to see what cue gets; Go reads the parser's
	// output through the check it calls, which is what Cue receives.
	text := "{filter: Tamaño | king} First, the king size ones. Then the rest."
	turn(t, st, start(), chunk(text), end())
	cues := rec.cues()
	if len(cues) != 1 || !slices.Equal(cues[0].Args, []string{"tamano", "King", "/12-sabanas"}) {
		t.Fatalf("%#v", cues)
	}
	if !strings.Contains(logs.joined(), "cue {filter: Tamaño | king} as shop.filter") {
		t.Fatal(logs.joined())
	}
	// What Cue is handed: the model's arguments, and the resolved ones apart.
	raw, ok := st.check(RawCue{Verb: "filter", Args: []string{"Tamaño", "king"}})
	if !ok || !slices.Equal(raw.Args, []string{"Tamaño", "king"}) || !slices.Equal(raw.Resolved, []string{"tamano", "King", "/12-sabanas"}) {
		t.Fatalf("%#v", raw)
	}
}

func TestABackstopRingsEachPlaceASentenceNamesInOrder(t *testing.T) {
	needsCues(t)
	backstop := func(sentence string, index int, placed []PlacedCue) []AutoCue {
		var out []AutoCue
		for _, n := range []string{"Janca", "Quechua", "Suni", "Puna"} {
			if i := strings.Index(sentence, n); i >= 0 {
				out = append(out, AutoCue{Verb: "show", Args: []string{n}, Offset: len([]rune(sentence[:i]))})
			}
		}
		return out
	}
	st, rec, _ := newStage(t, StageOptions{Backstop: backstop})
	text := "The zones are Janca, then Quechua and Suni, and last of all Puna up high."
	turn(t, st, start(), chunk(text), end())
	cues := rec.cues()
	var names, firsts []string
	var befores []int
	for _, c := range cues {
		names = append(names, c.Args[0])
		firsts = append(firsts, strings.Fields(c.At)[0])
		befores = append(befores, c.Before)
	}
	if !slices.Equal(names, []string{"Janca", "Quechua", "Suni", "Puna"}) ||
		!slices.Equal(firsts, []string{"Janca,", "Quechua", "Suni,", "Puna"}) || !slices.IsSorted(befores) {
		t.Fatal(names, firsts, befores)
	}
}

// ─── the log ───────────────────────────────────────────────────────────────

func TestEveryCueDropBackstopAndResultIsLogged(t *testing.T) {
	needsCues(t)
	logs := captureLogs(t)
	backstop := func(sentence string, index int, placed []PlacedCue) []AutoCue {
		if len(placed) > 0 || !strings.Contains(sentence, "spa") {
			return nil
		}
		return []AutoCue{{Verb: "show", Args: []string{"Spa"}}}
	}
	resolve := func(m Move, a []string) ([]string, bool) { return a, !slices.Equal(a, []string{"Nowhere"}) }
	st, _, _ := newStage(t, StageOptions{Backstop: backstop, Resolve: resolve})
	text := "{show: Rooms} Rooms are upstairs. {show: Nowhere} Hello there. The spa is open."
	turn(t, st, start(), chunk(text), end())
	r := result("c1", "core.show", OutcomeApplied)
	r.Fired = ptr(FiredAnchor)
	r.ResultAfter = ptr(900 * time.Millisecond)
	r.Lag = ptr(120 * time.Millisecond)
	st.Handle(r)
	joined := logs.joined()
	for _, want := range []string{
		"cue {show: Rooms} as core.show", "'Rooms are upstairs.'",
		"dropped {show: Nowhere} (unresolved)",
		"backstop sentence 0: none (the model placed show)",
		"backstop sentence 1: none (nothing fits)",
		"backstop sentence 2: added {show: Spa}",
		"c1 core.show -> applied", "anchor", "lag 120",
	} {
		if !strings.Contains(joined, want) {
			t.Errorf("no %q in\n%s", want, joined)
		}
	}
}
