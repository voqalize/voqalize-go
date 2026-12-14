package voqalize

// Ports of the Python SDK's tests/direct/test_cancel_speech.py over the
// in-memory harness, whose fake Voqalize honours a SpeechCancel the way the
// conformance driver does (driver._cut), plus the request/response plumbing
// (Session._request, which configure uses in phase 2), on a fake clock.

import (
	"context"
	"errors"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/voqalize/voqalize-go/internal/clock"
	"github.com/voqalize/voqalize-go/wire"
)

const (
	opening    = "Good question. "
	flagged    = "The answer is 42. "
	tail       = "NEVER_ON_THE_WIRE"
	correction = "Let's think about it differently."
)

// guardrail cancels what it said, by script; the verb is the user's message.
type guardrail struct {
	fnBrain
	clk        *clock.Fake
	cancelSent func()        // returns once Voqalize has seen a SpeechCancel
	ended      chan struct{} // closed after guard-unanswered's End

	mu        sync.Mutex
	starts    []int64
	results   []Finalize
	finalized []Finalize
	seen      chan struct{} // closed and replaced on each OnFinalize
}

func newGuardrail(clk *clock.Fake) *guardrail {
	g := &guardrail{clk: clk, seen: make(chan struct{}), ended: make(chan struct{}), cancelSent: func() {}}
	g.greet = func(context.Context, *Session) (string, error) { return "hello", nil }
	g.onFinalize = func(_ context.Context, _ *Session, fin Finalize) error {
		g.mu.Lock()
		g.finalized = append(g.finalized, fin)
		close(g.seen)
		g.seen = make(chan struct{})
		g.mu.Unlock()
		return nil
	}
	g.onMessage = g.speak
	return g
}

func (g *guardrail) start(out Speaker) (int64, error) {
	id, err := out.Start()
	if err == nil {
		g.mu.Lock()
		g.starts = append(g.starts, id)
		g.mu.Unlock()
	}
	return id, err
}

func (g *guardrail) result(fin Finalize) {
	g.mu.Lock()
	g.results = append(g.results, fin)
	g.mu.Unlock()
}

func (g *guardrail) speak(ctx context.Context, s *Session, msg UserMessage, out Speaker) error {
	verb, arg, _ := strings.Cut(msg.Text, " ")
	switch verb {
	case "flag", "flag-twice", "flag-unanswered":
		id, err := g.start(out)
		if err != nil {
			return err
		}
		_ = out.Chunk(opening)
		_ = out.Chunk(flagged)
		fin, err := s.CancelSpeech(ctx, id)
		if err == nil {
			g.result(fin)
			if verb == "flag-twice" {
				fin, err = s.CancelSpeech(ctx, id)
				g.result(fin)
			}
		}
		if err != nil {
			// Not closed by the cancel, so closed here, as any unit is.
			if e := out.End(); e != nil {
				return e
			}
			return say(out, "unanswered: "+err.Error())
		}
		// The model has not noticed yet: the SDK must drop all of this.
		if err := out.Chunk(tail); err != nil {
			return err
		}
		if err := out.End(); err != nil {
			return err
		}
		return say(out, correction)

	case "guard-unanswered":
		// The guardrail runs on a goroutine of its own and the model finishes
		// the unit while the cancel still waits for its answer.
		id, err := g.start(out)
		if err != nil {
			return err
		}
		_ = out.Chunk(flagged)
		guard := make(chan error, 1)
		go func() {
			_, err := s.CancelSpeech(ctx, id)
			guard <- err
		}()
		g.cancelSent() // the model finishes the unit after the SpeechCancel went out
		err = out.End()
		close(g.ended)
		if err != nil {
			return err
		}
		if err := <-guard; err != nil {
			return say(out, "unanswered: "+err.Error())
		}
		return nil

	case "lag":
		// The guardrail is a sentence behind: it flags the first unit while
		// the second is already streaming.
		first, _ := g.start(out)
		_ = out.Chunk(opening)
		_ = out.End()
		second, _ := g.start(out)
		_ = out.Chunk(flagged)
		fin, err := s.CancelSpeech(ctx, first)
		if err != nil {
			return err
		}
		g.result(fin)
		// Wait until the cut reached the second unit too.
		for {
			g.mu.Lock()
			done := false
			for _, f := range g.finalized {
				done = done || f.SpeechID == second
			}
			seen := g.seen
			g.mu.Unlock()
			if done {
				break
			}
			select {
			case <-seen:
			case <-ctx.Done():
				return ctx.Err()
			}
		}
		if err := out.Chunk(tail); err != nil {
			return err
		}
		if err := out.End(); err != nil {
			return err
		}
		return say(out, correction)

	case "say":
		if _, err := g.start(out); err != nil {
			return err
		}
		_ = out.Chunk(arg)
		return out.End()

	case "late":
		id, _ := strconv.ParseInt(arg, 10, 64)
		fin, err := s.CancelSpeech(ctx, id)
		if err != nil {
			return err
		}
		g.result(fin)
		return say(out, "late")
	}

	var outcome string
	var err error
	switch verb {
	case "unknown":
		_, err = s.CancelSpeech(ctx, 999)
	case "unminted":
		_, err = s.CancelSpeech(ctx, 0)
	}
	var unsup *UnsupportedError
	switch {
	case err == nil:
		outcome = "no error"
	case errors.As(err, &unsup):
		outcome = "unsupported " + string(unsup.Capability)
	default:
		outcome = "error: " + err.Error()
	}
	return say(out, outcome)
}

func (g *guardrail) snapshot() (starts []int64, results, finalized []Finalize) {
	g.mu.Lock()
	defer g.mu.Unlock()
	return append([]int64(nil), g.starts...), append([]Finalize(nil), g.results...),
		append([]Finalize(nil), g.finalized...)
}

// openGuardrail opens a session whose Voqalize cuts mid-playout: the user
// heard the first chunk of a cut unit and nothing after it.
func openGuardrail(t *testing.T) (*voq, *guardrail) {
	v := newVoq(t)
	v.heardOnCancel = func(u *unit) string {
		if len(u.texts) == 0 {
			return ""
		}
		return u.texts[0]
	}
	g := newGuardrail(v.clk)
	g.cancelSent = func() { v.until("the cancel", func() bool { return has[*wire.SpeechCancelFrame](v.log) }) }
	v.open(g)
	v.until("the greeting", func() bool { return has[*wire.SpeechEndFrame](v.log) })
	v.finalizeEnded()
	return v, g
}

// turnText is what a turn's units carried, unit by unit.
func turnText(v *voq, turn uint64) []string {
	var out []string
	for _, u := range v.turnUnitsOf(turn) {
		out = append(out, u.text())
	}
	return out
}

// untilSaid waits for a unit of turn whose text starts with prefix to end.
func untilSaid(v *voq, turn uint64, prefix string) {
	v.t.Helper()
	v.until("a unit saying "+prefix, func() bool {
		for _, id := range v.turnUnits[turn] {
			if u := v.units[id]; u.ended && !u.cancelled && strings.HasPrefix(u.text(), prefix) {
				return true
			}
		}
		return false
	})
}

func TestCancelReturnsTheUnitsFinalizeAndOnFinalizeStillFires(t *testing.T) {
	v, g := openGuardrail(t)
	turn := v.says("flag")
	untilSaid(v, turn, correction)
	starts, results, finalized := g.snapshot()
	id := starts[0]
	want := Finalize{SpeechID: id, Heard: opening, Generated: opening + flagged}
	if len(results) != 1 || results[0] != want || !want.Interrupted() {
		t.Fatalf("results = %+v, want [%+v]", results, want)
	}
	var mine []Finalize
	for _, f := range finalized {
		if f.SpeechID == id {
			mine = append(mine, f)
		}
	}
	if len(mine) != 1 || mine[0] != want {
		t.Fatalf("OnFinalize for the unit = %+v", mine)
	}
	// The turn stayed open: the correction went out on it.
	if got := turnText(v, turn); len(got) != 2 || got[0] != opening+flagged || got[1] != correction {
		t.Fatalf("units = %q", got)
	}
}

func TestNothingTheHookSpeaksAfterTheCancelReachesTheWire(t *testing.T) {
	v, g := openGuardrail(t)
	turn := v.says("flag")
	untilSaid(v, turn, correction)
	starts, _, _ := g.snapshot()
	id := uint64(starts[0])
	cancels := 0
	for _, f := range v.frames() {
		if c, ok := f.(*wire.SpeechCancelFrame); ok {
			cancels++
			if c.SpeechID != id {
				t.Fatalf("cancelled %d", c.SpeechID)
			}
		}
	}
	if cancels != 1 {
		t.Fatalf("%d SpeechCancel frames", cancels)
	}
	if n := len(framesFor[*wire.SpeechEndFrame](v, id)); n != 0 {
		t.Fatal("a cancelled unit's End went out")
	}
	for _, c := range framesFor[*wire.SpeechChunkFrame](v, id) {
		if c.Text == tail {
			t.Fatal("a chunk after the cancel went out")
		}
	}
}

func TestCancellingAnEarlierUnitAlsoClosesTheOneStillStreaming(t *testing.T) {
	v, g := openGuardrail(t)
	turn := v.says("lag")
	untilSaid(v, turn, correction)
	starts, results, finalized := g.snapshot()
	first, second := starts[0], starts[1]
	if len(results) != 1 || results[0] != (Finalize{SpeechID: first, Heard: opening, Generated: opening}) {
		t.Fatalf("results = %+v", results)
	}
	var fs []Finalize
	for _, f := range finalized {
		if f.SpeechID == second {
			fs = append(fs, f)
		}
	}
	if len(fs) != 1 || fs[0] != (Finalize{SpeechID: second, Heard: "", Generated: flagged}) {
		t.Fatalf("second unit's Finalize = %+v", fs)
	}
	if n := len(framesFor[*wire.SpeechEndFrame](v, uint64(second))); n != 0 {
		t.Fatal("the second unit's End went out after the cut")
	}
	for _, c := range framesFor[*wire.SpeechChunkFrame](v, uint64(second)) {
		if c.Text == tail {
			t.Fatal("a chunk after the cut went out")
		}
	}
	if got := strings.Join(turnText(v, turn), "|"); got != opening+"|"+flagged+"|"+correction {
		t.Fatalf("units = %q", got)
	}
}

func TestASecondCancelAnswersFromMemoryAndSendsNothing(t *testing.T) {
	v, g := openGuardrail(t)
	turn := v.says("flag-twice")
	untilSaid(v, turn, correction)
	_, results, _ := g.snapshot()
	if len(results) != 2 || results[0] != results[1] {
		t.Fatalf("results = %+v", results)
	}
	if n := count[*wire.SpeechCancelFrame](v.frames()); n != 1 {
		t.Fatalf("%d SpeechCancel frames", n)
	}
}

func TestACancelAfterPlayoutReturnsTheFinalizeAlreadySent(t *testing.T) {
	v, g := openGuardrail(t)
	turn := v.says("say all of it")
	untilSaid(v, turn, "all of it")
	v.finalizeEnded()
	starts, _, _ := g.snapshot()
	played := starts[0]
	// Wait for the Finalize to be settled before asking about it.
	for {
		_, _, fin := g.snapshot()
		if len(fin) == 2 {
			break
		}
		g.mu.Lock()
		seen := g.seen
		g.mu.Unlock()
		select {
		case <-seen:
		case <-time.After(failsafe):
			t.Fatal("no Finalize")
		}
	}
	late := v.says("late " + strconv.FormatInt(played, 10))
	untilSaid(v, late, "late")
	_, results, _ := g.snapshot()
	want := Finalize{SpeechID: played, Heard: "all of it", Generated: "all of it"}
	if len(results) != 1 || results[0] != want || want.Interrupted() {
		t.Fatalf("results = %+v", results)
	}
	if n := count[*wire.SpeechCancelFrame](v.frames()); n != 0 {
		t.Fatal("a cancel was spent on a finished unit")
	}
}

func TestCancelRefusalsHappenBeforeSending(t *testing.T) {
	for _, c := range []struct {
		verb, said string
		noCap      bool
	}{
		{"unknown", "error: cancel_speech: speech 999 was never opened by this session", false},
		{"unminted", "error: cancel_speech: speech 0 was never opened by this session", false},
		{"unknown", "unsupported speech_cancel", true},
	} {
		t.Run(c.said, func(t *testing.T) {
			v := newVoq(t)
			if c.noCap {
				v.caps = nil
			}
			v.open(newGuardrail(v.clk))
			turn := v.says(c.verb)
			untilSaid(v, turn, "")
			if got := strings.Join(turnText(v, turn), ""); got != c.said {
				t.Fatalf("said %q, want %q", got, c.said)
			}
			if n := count[*wire.SpeechCancelFrame](v.frames()); n != 0 {
				t.Fatal("a refused cancel was sent")
			}
		})
	}
}

func TestAnUnansweredCancelTimesOutAndTheTurnGoesOn(t *testing.T) {
	v, g := openGuardrail(t)
	// Advertised at SessionStart, then not honoured: no Finalize comes back.
	v.mu.Lock()
	v.caps = nil
	v.mu.Unlock()
	turn := v.says("flag-unanswered")
	v.until("the cancel", func() bool { return has[*wire.SpeechCancelFrame](v.log) })
	v.awaitTimer()
	v.clk.Advance(RequestTimeout)
	untilSaid(v, turn, "unanswered: ")
	starts, _, _ := g.snapshot()
	cut := v.turnUnitsOf(turn)[0]
	if !cut.ended || cut.cancelled || cut.id != uint64(starts[0]) {
		t.Fatalf("cut unit = %+v", cut)
	}
	if n := len(framesFor[*wire.SpeechEndFrame](v, cut.id)); n != 1 {
		t.Fatalf("%d Ends for the unanswered unit, want 1", n)
	}
	units := turnText(v, turn)
	want := "unanswered: cancel_speech: Voqalize did not finalize speech " + strconv.FormatInt(starts[0], 10) + " within 10s"
	if units[len(units)-1] != want {
		t.Fatalf("last unit %q, want %q", units[len(units)-1], want)
	}
}

func TestAnEndHeldBackForAnUnansweredCancelIsSentAfterAll(t *testing.T) {
	v, g := openGuardrail(t)
	v.mu.Lock()
	v.caps = nil
	v.mu.Unlock()
	turn := v.says("guard-unanswered")
	<-g.ended
	v.awaitTimer()
	starts, _, _ := g.snapshot()
	id := uint64(starts[0])
	if n := len(framesFor[*wire.SpeechEndFrame](v, id)); n != 0 {
		t.Fatal("the End went out while the cancel was pending")
	}
	v.clk.Advance(RequestTimeout)
	untilSaid(v, turn, "unanswered: ")
	cut := v.turnUnitsOf(turn)[0]
	if !cut.ended || cut.cancelled {
		t.Fatalf("cut unit = %+v", cut)
	}
	if n := len(framesFor[*wire.SpeechEndFrame](v, id)); n != 1 {
		t.Fatalf("%d Ends, want 1", n)
	}
}

// ─── The session core, directly ───────────────────────────────────────────────

// waitPending yields until clk has n timers pending (the code under test
// started its waits).
func waitPending(clk *clock.Fake, n int) {
	deadline := time.Now().Add(failsafe)
	for clk.Pending() < n && time.Now().Before(deadline) {
		runtime.Gosched()
	}
}

func newCore(caps ...wire.Capability) (*sessionCore, *recEmitter, *clock.Fake) {
	rec := &recEmitter{}
	clk := clock.NewFake(time.Unix(0, 0))
	return newSessionCore(context.Background(), rec, clk, &wire.SessionStartFrame{SessionID: "s", Capabilities: caps}, ""), rec, clk
}

func openUnit(c *sessionCore) int64 {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.nextSpeechIDLocked()
}

func TestAnIDFinalizedTooLongAgoIsAnError(t *testing.T) {
	c, _, _ := newCore(wire.CapabilitySpeechCancel)
	for range settledKept + 6 {
		c.settleUnit(openUnit(c), "x")
	}
	_, err := c.cancelSpeech(context.Background(), 1)
	if err == nil || err.Error() != "cancel_speech: speech 1 finalized more than 64 units ago, and its Finalize went to on_finalize" {
		t.Fatalf("err = %v", err)
	}
	if fin, err := c.cancelSpeech(context.Background(), 70); err != nil || fin.SpeechID != 70 || fin.Heard != "x" {
		t.Fatalf("recent unit: %+v, %v", fin, err)
	}
}

func TestCancelSpeechTimeoutWrapsDeadlineExceeded(t *testing.T) {
	c, rec, clk := newCore(wire.CapabilitySpeechCancel)
	id := openUnit(c)
	errc := make(chan error, 1)
	go func() { _, err := c.cancelSpeech(context.Background(), id); errc <- err }()
	waitPending(clk, 1)
	clk.Advance(RequestTimeout - time.Millisecond)
	select {
	case err := <-errc:
		t.Fatalf("returned early: %v", err)
	default:
	}
	clk.Advance(time.Millisecond)
	err := <-errc
	if !errors.Is(err, context.DeadlineExceeded) || !isTimeout(err) {
		t.Fatalf("err = %v", err)
	}
	if got := frameNames(rec.frames); got != "SpeechCancel" {
		t.Fatalf("frames = %s", got)
	}
}

func TestCancelSpeechHonoursItsContextAndTheSessionEnding(t *testing.T) {
	c, _, clk := newCore(wire.CapabilitySpeechCancel)
	id := openUnit(c)
	ctx, cancel := context.WithCancel(context.Background())
	errc := make(chan error, 2)
	go func() { _, err := c.cancelSpeech(ctx, id); errc <- err }()
	waitPending(clk, 1)
	cancel()
	if err := <-errc; !errors.Is(err, context.Canceled) {
		t.Fatalf("err = %v", err)
	}
	// The cancel stays in force (no second SpeechCancel), and a waiter is
	// woken by teardown.
	go func() { _, err := c.cancelSpeech(context.Background(), id); errc <- err }()
	waitPending(clk, 1)
	c.discardPending()
	if err := <-errc; !errors.Is(err, errSessionEnded) {
		t.Fatalf("err = %v", err)
	}
}

func TestTwoCallersShareOneFinalize(t *testing.T) {
	c, rec, clk := newCore(wire.CapabilitySpeechCancel)
	id := openUnit(c)
	got := make(chan Finalize, 2)
	for range 2 {
		go func() { fin, _ := c.cancelSpeech(context.Background(), id); got <- fin }()
	}
	waitPending(clk, 2)
	c.settleUnit(id, "he")
	a, b := <-got, <-got
	if a != b || a.Heard != "he" {
		t.Fatalf("%+v %+v", a, b)
	}
	if n := count[*wire.SpeechCancelFrame](rec.frames); n != 1 {
		t.Fatalf("%d SpeechCancel frames", n)
	}
}

func TestRequestsAreAnsweredByID(t *testing.T) {
	code := wire.ErrorCodeUnsupportedVoice
	for _, c := range []struct {
		name   string
		answer *wire.ResponseFrame // nil: never answered
		check  func(error) bool
	}{
		{"accepted", &wire.ResponseFrame{Accepted: true}, func(err error) bool { return err == nil }},
		{"rejected", &wire.ResponseFrame{Accepted: false, Detail: "no such voice", Code: &code}, func(err error) bool {
			var rr *RequestRejected
			return errors.As(err, &rr) && rr.Op == "configure" && *rr.Code == code &&
				err.Error() == "configure rejected: no such voice"
		}},
		{"unanswered", nil, func(err error) bool {
			return errors.Is(err, context.DeadlineExceeded) &&
				err.Error() == "configure: Voqalize did not answer within 10s, so whether it applied is unknown"
		}},
	} {
		t.Run(c.name, func(t *testing.T) {
			core, rec, clk := newCore()
			errc := make(chan error, 1)
			go func() { errc <- core.request(context.Background(), "configure", &wire.ConfigureFrame{}) }()
			waitPending(clk, 1)
			rec.mu.Lock()
			req := rec.frames[0].(*wire.ConfigureFrame)
			rec.mu.Unlock()
			if req.RequestID != 1 {
				t.Fatalf("request id %d", req.RequestID)
			}
			if c.answer != nil {
				core.settleRequest(&wire.ResponseFrame{RequestID: 99}) // nobody waiting: logged
				c.answer.RequestID = req.RequestID
				core.settleRequest(c.answer)
			} else {
				clk.Advance(RequestTimeout)
			}
			if err := <-errc; !c.check(err) {
				t.Fatalf("request = %v", err)
			}
		})
	}
}
