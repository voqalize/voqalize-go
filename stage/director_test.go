package stage

import (
	"context"
	"errors"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/voqalize/voqalize-go"
	"github.com/voqalize/voqalize-go/wire"
)

// Ports of Python's tests/unit/stage/test_director.py: cues out of a
// streaming turn, tool moves one at a time, and exactly one final result per
// call_ref.

// ─── tool moves ─────────────────────────────────────────────────────────────

func TestALookMoveIsSentAtOnceAndNeverBlocks(t *testing.T) {
	st, rec, _ := newStage(t, StageOptions{})
	if ref := mustSend(t, st, "core.show", args("target", "Rooms"), SendOptions{}); ref != "c1" {
		t.Fatalf("ref %q", ref)
	}
	if ref := mustSend(t, st, "core.show", args("target", "Rooms"), SendOptions{}); ref != "c2" {
		t.Fatalf("ref %q", ref)
	}
	if st.Busy() != "" {
		t.Fatalf("busy %q", st.Busy())
	}
	want := []voqalize.Action{
		StageMove{CallRef: "c1", Move: "core.show", Args: args("target", "Rooms"), When: "now"},
		StageMove{CallRef: "c2", Move: "core.show", Args: args("target", "Rooms"), When: "now"},
	}
	if got := rec.all(); !reflect.DeepEqual(got, want) {
		t.Fatalf("sent %#v", got)
	}
}

func TestSerialMovesGoOneAtATimeAndTheQueuedOneFollows(t *testing.T) {
	st, rec, _ := newStage(t, StageOptions{})
	if ref := mustSend(t, st, "core.page", args("path", "/rooms"), SendOptions{}); ref != "c1" {
		t.Fatal(ref)
	}
	if st.Busy() != "core.page" {
		t.Fatal(st.Busy())
	}
	if ref := mustSend(t, st, "cart.add", args("product", "p1"), SendOptions{When: "quiet"}); ref != "" {
		t.Fatal(ref)
	}
	if st.Queued() != "cart.add" || len(rec.all()) != 1 {
		t.Fatal(st.Queued(), len(rec.all()))
	}
	// A newer move replaces the queued one.
	if ref := mustSend(t, st, "shop.filter", args("facet", "size", "value", "L"), SendOptions{}); ref != "" {
		t.Fatal(ref)
	}
	if st.Queued() != "shop.filter" {
		t.Fatal(st.Queued())
	}
	r := result("c1", "core.page", OutcomeApplied)
	r.Detail = ptr("Rooms open")
	got := handled(t, st.Handle(r))
	if got.Detail == nil || *got.Detail != "Rooms open" {
		t.Fatalf("%#v", got)
	}
	sent := rec.all()
	want := StageMove{CallRef: "c2", Move: "shop.filter", Args: args("facet", "size", "value", "L"), When: "now"}
	if !reflect.DeepEqual(sent[len(sent)-1], want) {
		t.Fatalf("%#v", sent[len(sent)-1])
	}
	if st.Busy() != "shop.filter" || st.Queued() != "" {
		t.Fatal(st.Busy(), st.Queued())
	}
}

func TestAnIdenticalRepeatIsRefused(t *testing.T) {
	st, _, _ := newStage(t, StageOptions{})
	mustSend(t, st, "core.page", args("path", "/rooms"), SendOptions{})
	_, err := st.Send("core.page", args("path", "/rooms"), SendOptions{})
	var refused *Refused
	if !errors.As(err, &refused) || refused.Why != "running" || refused.CallRef != "c1" {
		t.Fatalf("%v", err)
	}
	if err.Error() != "core.page is already running (c1)" {
		t.Fatal(err.Error())
	}
	mustSend(t, st, "cart.add", args("product", "p1"), SendOptions{})
	_, err = st.Send("cart.add", args("product", "p1"), SendOptions{})
	if !errors.As(err, &refused) || refused.Why != "queued" || refused.CallRef != "" {
		t.Fatalf("%v", err)
	}
	if err.Error() != "cart.add is already queued" {
		t.Fatal(err.Error())
	}
	// Different arguments are a different move.
	if ref := mustSend(t, st, "core.page", args("path", "/spa"), SendOptions{}); ref != "" {
		t.Fatal(ref)
	}
}

func TestAnUnknownMoveRaises(t *testing.T) {
	st, _, _ := newStage(t, StageOptions{})
	_, err := st.Send("core.nope", ToolArgs{}, SendOptions{})
	if !errors.Is(err, ErrUnknownMove) {
		t.Fatal(err)
	}
}

func TestTheQueuedMoveIsDroppedWhenTheRunningOneDidNotLand(t *testing.T) {
	st, rec, _ := newStage(t, StageOptions{})
	mustSend(t, st, "core.page", args("path", "/rooms"), SendOptions{})
	mustSend(t, st, "cart.add", args("product", "p1"), SendOptions{})
	r := result("c1", "core.page", OutcomeFailed)
	r.Detail = ptr("no such page")
	got := handled(t, st.Handle(r))
	if got.Outcome != OutcomeFailed || *got.Detail != "no such page (so cart.add, asked for while it ran, was not sent)" {
		t.Fatalf("%#v %q", got, *got.Detail)
	}
	if len(rec.all()) != 1 || st.Busy() != "" || st.Queued() != "" {
		t.Fatal("queue not settled")
	}
}

func TestResultsAreDeduplicated(t *testing.T) {
	st, _, _ := newStage(t, StageOptions{})
	mustSend(t, st, "core.show", args("target", "Rooms"), SendOptions{})
	if st.Handle(result("c1", "core.show", OutcomeApplied)) == nil {
		t.Fatal("first result")
	}
	if st.Handle(result("c1", "core.show", OutcomeApplied)) != nil {
		t.Fatal("duplicate")
	}
	if st.Handle(result("c99", "core.show", OutcomeApplied)) != nil {
		t.Fatal("stranger")
	}
	if m, ok := st.MoveOf("c1"); !ok || !reflect.DeepEqual(m, testMoves(t)[0]) {
		t.Fatal(m)
	}
}

func TestAMovedResultIsInterim(t *testing.T) {
	st, _, clock := newStage(t, StageOptions{})
	mustSend(t, st, "core.page", args("path", "/rooms"), SendOptions{})
	clock.add(15)
	r := result("c1", "core.page", OutcomeApplied)
	r.Moved = true
	if interim := handled(t, st.Handle(r)); !interim.Moved {
		t.Fatal("not moved")
	}
	if st.Busy() != "core.page" {
		t.Fatal(st.Busy())
	}
	clock.add(15) // 30 s after sending, 15 after it moved: still in time.
	if len(st.Expire()) != 0 {
		t.Fatal("expired")
	}
	final := handled(t, st.Handle(result("c1", "core.page", OutcomeApplied)))
	if final.Moved || st.Busy() != "" {
		t.Fatal("final")
	}
}

func TestExpireReportsUnknownAndFreesTheQueue(t *testing.T) {
	st, rec, clock := newStage(t, StageOptions{ResultTimeout: secs(20)})
	mustSend(t, st, "core.page", args("path", "/rooms"), SendOptions{})
	mustSend(t, st, "cart.add", args("product", "p1"), SendOptions{})
	clock.add(19.9)
	if len(st.Expire()) != 0 {
		t.Fatal("early")
	}
	clock.add(0.2)
	if st.Busy() != "" {
		t.Fatal(st.Busy())
	}
	ex := st.Expire()
	if len(ex) != 1 {
		t.Fatal(ex)
	}
	late := ex[0]
	if late.CallRef != "c1" || late.Move != "core.page" || late.Outcome != OutcomeUnknown {
		t.Fatalf("%#v", late)
	}
	if late.Detail == nil || *late.Detail != "the page did not answer in time (so cart.add, asked for while it ran, was not sent)" {
		t.Fatal(*late.Detail)
	}
	if st.Queued() != "" || len(rec.all()) != 1 {
		t.Fatal("queue")
	}
	r := result("c1", "core.page", OutcomeApplied)
	r.Detail = ptr("Rooms open")
	corrected := handled(t, st.Handle(r))
	if !corrected.Late || corrected.Outcome != OutcomeApplied {
		t.Fatalf("%#v", corrected)
	}
	if len(rec.all()) != 1 {
		t.Fatal("sent")
	}
	if st.Handle(result("c1", "core.page", OutcomeApplied)) != nil {
		t.Fatal("duplicate")
	}
}

// ─── an app's own action runner: queue=False and abandon ─────────────────────

func TestUnqueuedMovesAreSentNowEvenBehindARunningSerialMove(t *testing.T) {
	st, rec, _ := newStage(t, StageOptions{})
	if ref := mustSend(t, st, "core.page", args("path", "/rooms"), SendOptions{}); ref != "c1" {
		t.Fatal(ref)
	}
	if ref := mustSend(t, st, "cart.add", args("product", "p1"), SendOptions{NoQueue: true}); ref != "c2" {
		t.Fatal(ref)
	}
	if ref := mustSend(t, st, "cart.add", args("product", "p1"), SendOptions{NoQueue: true}); ref != "c3" {
		t.Fatal(ref)
	}
	if st.Queued() != "" {
		t.Fatal(st.Queued())
	}
	var refs []string
	for _, a := range rec.all() {
		refs = append(refs, a.(StageMove).CallRef)
	}
	if !slices.Equal(refs, []string{"c1", "c2", "c3"}) {
		t.Fatal(refs)
	}
	var running []string
	for _, r := range st.Running() {
		running = append(running, r.CallRef)
	}
	if !slices.Equal(running, []string{"c1", "c2", "c3"}) {
		t.Fatal(running)
	}
}

func TestAnUnqueuedSerialMoveHoldsTheQueueLikeAnyRunningMove(t *testing.T) {
	st, rec, _ := newStage(t, StageOptions{})
	mustSend(t, st, "core.page", args("path", "/rooms"), SendOptions{})
	mustSend(t, st, "cart.add", args("product", "p1"), SendOptions{NoQueue: true})
	if st.Busy() != "cart.add" {
		t.Fatal(st.Busy())
	}
	var refused *Refused
	if _, err := st.Send("cart.add", args("product", "p1"), SendOptions{}); !errors.As(err, &refused) {
		t.Fatal(err)
	}
	if ref := mustSend(t, st, "shop.filter", args("facet", "size", "value", "L"), SendOptions{}); ref != "" {
		t.Fatal(ref)
	}
	if st.Queued() != "shop.filter" {
		t.Fatal(st.Queued())
	}
	got := handled(t, st.Handle(result("c1", "core.page", OutcomeApplied)))
	if got.Outcome != OutcomeApplied || len(rec.all()) != 2 {
		t.Fatal("overtaken")
	}
	if st.Queued() != "shop.filter" {
		t.Fatal(st.Queued())
	}
	if st.Handle(result("c2", "cart.add", OutcomeApplied)) == nil {
		t.Fatal("c2")
	}
	sent := rec.all()
	want := StageMove{CallRef: "c3", Move: "shop.filter", Args: args("facet", "size", "value", "L"), When: "now"}
	if !reflect.DeepEqual(sent[len(sent)-1], want) {
		t.Fatalf("%#v", sent[len(sent)-1])
	}
}

func TestAnUnqueuedMoveIsTimedAndAnsweredLikeAnyOther(t *testing.T) {
	st, _, clock := newStage(t, StageOptions{ResultTimeout: secs(20)})
	ref := mustSend(t, st, "shop.filter", args("facet", "size", "value", "L"), SendOptions{NoQueue: true})
	r := result(ref, "shop.filter", OutcomeApplied)
	r.Detail = ptr("8 products")
	got := handled(t, st.Handle(r))
	if *got.Detail != "8 products" || len(st.Running()) != 0 {
		t.Fatal(got)
	}
	ref = mustSend(t, st, "shop.filter", args("facet", "size", "value", "M"), SendOptions{NoQueue: true})
	clock.add(20.1)
	ex := st.Expire()
	if len(ex) != 1 || ex[0].CallRef != ref || ex[0].Outcome != OutcomeUnknown {
		t.Fatal(ex)
	}
}

func TestAnUnqueuedMoveKeepsTheTurnsPromise(t *testing.T) {
	needsCues(t)
	var told []string
	claimed := Move{ID: "cart.add", Class: MoveClassConfirmed, Args: []string{"product"}, Claims: []string{"adding it"}}
	st := NewStage(func(voqalize.Action) error { return nil }, moveSet(t, append(testMoves(t)[:3], claimed)...), StageOptions{
		OnUnkept: func(m Move, phrase, sentence string) { told = append(told, m.ID) },
	})
	said := "I'm adding it to your cart."
	turn(t, st, start(), chunk(said), end())
	ref := mustSend(t, st, "cart.add", args("product", "p1"), SendOptions{NoQueue: true})
	st.Handle(result(ref, "cart.add", OutcomeApplied))
	if u := st.EndTurn(); len(u) != 0 || len(told) != 0 {
		t.Fatal(u, told)
	}
	// The same words in a turn that sends nothing are a promise not kept.
	turn(t, st, start(), chunk(said), end())
	u := st.EndTurn()
	if len(u) != 1 || u[0].Move.ID != "cart.add" || !slices.Equal(told, []string{"cart.add"}) {
		t.Fatal(u, told)
	}
}

func TestAbandonReportsUnknownNowAndTheAnswerAfterComesBackLate(t *testing.T) {
	st, rec, _ := newStage(t, StageOptions{})
	ref := mustSend(t, st, "core.page", args("path", "/rooms"), SendOptions{NoQueue: true})
	mustSend(t, st, "cart.add", args("product", "p1"), SendOptions{})
	if st.Queued() != "cart.add" {
		t.Fatal(st.Queued())
	}
	got, ok := st.Abandon(ref, "the app's runner timed out")
	if !ok || got.CallRef != ref || got.Move != "core.page" || got.Outcome != OutcomeUnknown {
		t.Fatalf("%#v", got)
	}
	if *got.Detail != "the app's runner timed out (so cart.add, asked for while it ran, was not sent)" {
		t.Fatal(*got.Detail)
	}
	if st.Busy() != "" || st.Queued() != "" || len(rec.all()) != 1 {
		t.Fatal("settled")
	}
	r := result(ref, "core.page", OutcomeApplied)
	r.Detail = ptr("Rooms open")
	late := handled(t, st.Handle(r))
	if !late.Late || late.Outcome != OutcomeApplied {
		t.Fatal(late)
	}
	if st.Handle(result(ref, "core.page", OutcomeApplied)) != nil {
		t.Fatal("duplicate")
	}
}

func TestAbandonWithoutADetailSaysTheAppStoppedWaiting(t *testing.T) {
	st, _, _ := newStage(t, StageOptions{})
	ref := mustSend(t, st, "core.show", args("target", "Rooms"), SendOptions{})
	got, ok := st.Abandon(ref, "")
	if !ok || *got.Detail != "the app stopped waiting for it" {
		t.Fatal(got)
	}
}

func TestAbandonOfAMoveNotInFlightIsNone(t *testing.T) {
	st, _, clock := newStage(t, StageOptions{ResultTimeout: secs(20)})
	if _, ok := st.Abandon("c99", ""); ok {
		t.Fatal("c99")
	}
	answered := mustSend(t, st, "core.show", args("target", "Rooms"), SendOptions{NoQueue: true})
	st.Handle(result(answered, "core.show", OutcomeApplied))
	if _, ok := st.Abandon(answered, ""); ok {
		t.Fatal("answered")
	}
	expired := mustSend(t, st, "core.show", args("target", "Spa"), SendOptions{NoQueue: true})
	clock.add(20.1)
	if len(st.Expire()) != 1 {
		t.Fatal("expire")
	}
	if _, ok := st.Abandon(expired, ""); ok {
		t.Fatal("expired")
	}
	abandoned := mustSend(t, st, "core.show", args("target", "Bar"), SendOptions{NoQueue: true})
	if _, ok := st.Abandon(abandoned, ""); !ok {
		t.Fatal("first abandon")
	}
	if _, ok := st.Abandon(abandoned, ""); ok {
		t.Fatal("second abandon")
	}
}

func TestAbandonLeavesEveryOtherMoveInFlight(t *testing.T) {
	st, _, clock := newStage(t, StageOptions{ResultTimeout: secs(20)})
	a := mustSend(t, st, "core.show", args("target", "Rooms"), SendOptions{NoQueue: true})
	b := mustSend(t, st, "core.page", args("path", "/rooms"), SendOptions{NoQueue: true})
	clock.add(25)
	got, ok := st.Abandon(a, "")
	if !ok || got.CallRef != a {
		t.Fatal(got)
	}
	if r := st.Running(); len(r) != 1 || r[0].CallRef != b {
		t.Fatal(r)
	}
	if st.Busy() != "" {
		t.Fatal(st.Busy())
	}
	ex := st.Expire()
	if len(ex) != 1 || ex[0].CallRef != b || *ex[0].Detail != "the page did not answer in time" {
		t.Fatal(ex)
	}
}

func TestAHelloIsKeptAndNotAResult(t *testing.T) {
	st, _, _ := newStage(t, StageOptions{})
	hello := StageHello{Runtime: "test", Contract: StageContract, URL: "https://x.test/"}
	if st.Handle(hello) != nil {
		t.Fatal("hello returned")
	}
	if got, ok := st.Hello(); !ok || got != hello {
		t.Fatal(got)
	}
	// A pointer is read too.
	other := StageHello{Runtime: "other", Contract: 2}
	if st.Handle(&other) != nil {
		t.Fatal("hello returned")
	}
	if got, _ := st.Hello(); got != other {
		t.Fatal(got)
	}
}

func TestAHelloWithNoTitleAndNoQueryParsesAndIsKept(t *testing.T) {
	msg := voqalize.RTVIMessage{Type: wire.RTVITypeUIEvent, Data: wire.JSON(
		`{"event": "stage_hello", "payload": {"runtime": "@voqalize/stage", "contract": 1, "url": "https://x.test/orders"}}`)}
	got, ok := StagePageEvents.Parse(context.Background(), msg)
	hello, isHello := got.(StageHello)
	if !ok || !isHello || hello.Title != "" {
		t.Fatalf("%#v", got)
	}
	st, _, _ := newStage(t, StageOptions{})
	if st.Handle(got) != nil {
		t.Fatal("returned")
	}
	if kept, _ := st.Hello(); kept != hello {
		t.Fatal(kept)
	}
	bare, ok := StagePageEvents.Parse(context.Background(), voqalize.RTVIMessage{Type: wire.RTVITypeUIEvent,
		Data: wire.JSON(`{"event": "stage_hello", "payload": {"runtime": "x", "contract": 1}}`)})
	if b := bare.(StageHello); !ok || b.URL != "" || b.Title != "" {
		t.Fatal(bare)
	}
}

// ─── cues ───────────────────────────────────────────────────────────────────

func TestCuedStripsCuesAndDispatchesThemWithFreshCallRefs(t *testing.T) {
	needsCues(t)
	resolve := func(m Move, a []string) ([]string, bool) {
		if slices.Equal(a, []string{"Nowhere"}) {
			return nil, false
		}
		out := make([]string, len(a))
		for i, x := range a {
			out[i] = pyUpper(x)
		}
		return out, true
	}
	st, rec, _ := newStage(t, StageOptions{Resolve: resolve})
	out := turn(t, st,
		start(),
		chunk("{show: Rooms} Our rooms look "),
		chunk("out on the bay. {show: Nowhere} Truly. {filter: size|L}"),
		end(),
		start(),
		chunk("{page: /spa} The spa is next door."),
		end(),
	)
	if got := out.spoken(); got != " Our rooms look out on the bay. Truly.  The spa is next door." {
		t.Fatalf("%q", got)
	}
	var kinds []string
	for _, e := range out.events {
		if e.kind != "chunk" {
			kinds = append(kinds, e.kind)
		}
	}
	if !slices.Equal(kinds, []string{"start", "end", "start", "end"}) {
		t.Fatal(kinds)
	}
	want := []voqalize.Action{
		StageCue{CallRef: "c1", Move: "core.show", Verb: "show", Args: []string{"ROOMS"}, At: "Our rooms look", Before: 0},
		StageCue{CallRef: "c2", Move: "shop.filter", Verb: "filter", Args: []string{"SIZE", "L"}, At: "", Before: 39},
		StageCue{CallRef: "c3", Move: "core.page", Verb: "page", Args: []string{"/SPA"}, At: "The spa is next", Before: 0, Unit: 1},
	}
	if got := rec.all(); !reflect.DeepEqual(got, want) {
		t.Fatalf("%#v", got)
	}
	// Cues are in flight, and answered like any move, but never block a tool.
	if st.Busy() != "" {
		t.Fatal(st.Busy())
	}
	if st.Handle(result("c1", "core.show", OutcomeApplied)) == nil {
		t.Fatal("c1")
	}
}

func TestACueWithMoreArgsThanItsMoveIsDropped(t *testing.T) {
	needsCues(t)
	st, rec, _ := newStage(t, StageOptions{})
	out := turn(t, st, start(), chunk("{show: a|b} Hi."), end())
	if len(rec.all()) != 0 || out.spoken() != " Hi." {
		t.Fatal(rec.all(), out.spoken())
	}
}

func TestACueExpiresAfterThePageWaitAndTheTimeout(t *testing.T) {
	needsCues(t)
	st, _, clock := newStage(t, StageOptions{ResultTimeout: secs(20)})
	turn(t, st, start(), chunk("{show: Rooms} Hi."), end())
	clock.add(CueWait.Seconds() + 19)
	if len(st.Expire()) != 0 {
		t.Fatal("early")
	}
	clock.add(2)
	if ex := st.Expire(); len(ex) != 1 || ex[0].Outcome != OutcomeUnknown {
		t.Fatal(ex)
	}
}

func TestTheBackstopReachesTheParser(t *testing.T) {
	needsCues(t)
	backstop := func(sentence string, index int, placed []PlacedCue) []AutoCue {
		if len(placed) > 0 {
			return nil
		}
		return []AutoCue{{Verb: "show", Args: []string{"Spa"}}}
	}
	st, rec, _ := newStage(t, StageOptions{Backstop: backstop})
	turn(t, st, start(), chunk("The spa opens at nine."), end())
	cues := rec.cues()
	if len(cues) != 1 || !slices.Equal(cues[0].Args, []string{"Spa"}) || cues[0].At != "The spa opens at nine." {
		t.Fatalf("%#v", cues)
	}
}

// ─── timeouts by class, drops, carried moves ────────────────────────────────

func TestTheDefaultTimeoutsGoByClass(t *testing.T) {
	st, _, clock := newStage(t, StageOptions{})
	mustSend(t, st, "core.show", args("target", "Rooms"), SendOptions{})
	mustSend(t, st, "core.page", args("path", "/rooms"), SendOptions{})
	clock.add(ResultTimeouts[MoveClassLook].Seconds() + 0.1)
	if ex := st.Expire(); len(ex) != 1 || ex[0].Move != "core.show" {
		t.Fatal(ex)
	}
	clock.add((ResultTimeouts[MoveClassNavigate] - ResultTimeouts[MoveClassLook]).Seconds())
	if ex := st.Expire(); len(ex) != 1 || ex[0].Move != "core.page" {
		t.Fatal(ex)
	}
	if ResultTimeouts[MoveClassNavigate] <= ResultTimeouts[MoveClassLook] {
		t.Fatal("navigate is not slower")
	}
}

func TestATimeoutMappingOverridesSomeClassesAndKeepsTheRest(t *testing.T) {
	st := NewStage(nil, nil, StageOptions{ResultTimeouts: map[MoveClass]time.Duration{MoveClassConfirmed: secs(45)}})
	if st.Timeout(MoveClassConfirmed) != secs(45) || st.Timeout(MoveClassNavigate) != ResultTimeouts[MoveClassNavigate] {
		t.Fatal(st.Timeout(MoveClassConfirmed), st.Timeout(MoveClassNavigate))
	}
	flat := NewStage(nil, nil, StageOptions{ResultTimeout: secs(12)})
	for _, c := range []MoveClass{MoveClassLook, MoveClassNavigate, MoveClassReversible, MoveClassConfirmed} {
		if flat.Timeout(c) != secs(12) {
			t.Fatal(c, flat.Timeout(c))
		}
	}
}

func TestEveryDroppedCueIsToldWithWhy(t *testing.T) {
	needsCues(t)
	type drop struct {
		verb string
		args string
		why  Dropped
	}
	var drops []drop
	onDrop := func(raw RawCue, why Dropped) {
		drops = append(drops, drop{raw.Verb, strings.Join(raw.Args, "|"), why})
	}
	resolve := func(m Move, a []string) ([]string, bool) {
		return a, !slices.Equal(a, []string{"Nowhere"})
	}
	st, rec, _ := newStage(t, StageOptions{Resolve: resolve, OnDrop: onDrop})
	text := "{show: Nowhere} One. {dance: now} Two. {show: a|b} Three. {show: Rooms} Four."
	out := turn(t, st, start(), chunk(text), end())
	if strings.Contains(out.spoken(), "dance") {
		t.Fatal(out.spoken())
	}
	want := []drop{{"show", "Nowhere", DroppedUnresolved}, {"dance", "now", DroppedUnknownVerb}, {"show", "a|b", DroppedTooManyArgs}}
	key := func(d drop) string { return d.verb + "\x00" + d.args + "\x00" + string(d.why) }
	slices.SortFunc(drops, func(a, b drop) int { return strings.Compare(key(a), key(b)) })
	slices.SortFunc(want, func(a, b drop) int { return strings.Compare(key(a), key(b)) })
	if !slices.Equal(drops, want) {
		t.Fatal(drops)
	}
	cues := rec.cues()
	if len(cues) != 1 || !slices.Equal(cues[0].Args, []string{"Rooms"}) {
		t.Fatal(cues)
	}
}

func TestACarriedMoveIsAnsweredUnderItsOwnID(t *testing.T) {
	st, _, clock := newStage(t, StageOptions{})
	if ref := mustSend(t, st, "core.page", args("path", "/rooms"), SendOptions{}); ref != "c1" {
		t.Fatal(ref)
	}
	clock.add(20)
	r := result("c1", "core.page", OutcomeApplied)
	r.Moved = true
	if st.Handle(r) == nil {
		t.Fatal("interim")
	}
	clock.add(20)
	if len(st.Expire()) != 0 {
		t.Fatal("expired")
	}
	r = result("c1", "site.arrive", OutcomeApplied)
	r.Detail = ptr("opened /rooms")
	final := handled(t, st.Handle(r))
	if final.Move != "core.page" || st.Busy() != "" {
		t.Fatal(final)
	}
}
