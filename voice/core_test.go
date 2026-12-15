package voice

import (
	"bytes"
	"context"
	"io"
	"iter"
	"log/slog"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/voqalize/voqalize-go"
	"github.com/voqalize/voqalize-go/internal/clock"
	"github.com/voqalize/voqalize-go/internal/voicehook"
)

// Ports of the Python SDK's tests/unit/test_voice_core.py (the voice core's
// public hooks: AppendNote, SayLine, RespondWith), driven on the in-package
// provider whose parts mirror Gemini's (fake_test.go), plus the loop's own
// rules (tests/unit/test_gemini_turn.py's core half, which GM ports on the
// real GeminiBrain) checked on the core directly.

func TestMain(m *testing.M) {
	slog.SetDefault(slog.New(slog.NewTextHandler(io.Discard, nil)))
	os.Exit(m.Run())
}

// captureLogs collects every log line's message at level and above while
// the test runs.
func captureLogs(t *testing.T, level slog.Level) func() []string {
	t.Helper()
	var mu sync.Mutex
	var buf bytes.Buffer
	old := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&lockedWriter{mu: &mu, w: &buf}, &slog.HandlerOptions{
		Level: level,
		ReplaceAttr: func(groups []string, a slog.Attr) slog.Attr {
			if a.Key == slog.TimeKey || a.Key == slog.LevelKey {
				return slog.Attr{}
			}
			return a
		},
	})))
	t.Cleanup(func() { slog.SetDefault(old) })
	return func() []string {
		mu.Lock()
		defer mu.Unlock()
		return strings.Split(strings.TrimSpace(buf.String()), "\n")
	}
}

type lockedWriter struct {
	mu *sync.Mutex
	w  io.Writer
}

func (l *lockedWriter) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.w.Write(p)
}

func anyContains(lines []string, s string) bool {
	for _, l := range lines {
		if strings.Contains(l, s) {
			return true
		}
	}
	return false
}

// ─── test_voice_core.py ──────────────────────────────────────────────────────

func TestANoteIsAUserTurnAndStartsNothing(t *testing.T) {
	r := newRig(nil)
	r.core.AppendNote("(They opened pricing.)")
	equal(t, "history", r.history(), []string{"user: (They opened pricing.)"})
	if len(r.model.requests) != 0 {
		t.Fatal("a note asked the model")
	}
}

// The model's next unit must get the next finalize. A line the brain spoke
// itself is a unit too, and without its own place in the queue it would take
// the model's.
func TestAnOwnLineTakesItsOwnFinalizeAndStaysOutOfTheContext(t *testing.T) {
	r := newRig(text("From the model."))
	sp := &recSpeaker{ctx: context.Background()}
	if err := r.core.SayLine(sp, "One moment.", SayLineOptions{}); err != nil {
		t.Fatal(err)
	}
	equal(t, "said", sp.shape, []string{"[", "One moment.", "]"})
	r.turn(t)
	r.finalize(t, 1, "One moment.", "One moment.")
	r.finalize(t, 2, "From the", "From the model.")
	equal(t, "history", r.history(), []string{"user: hello", "model: From the"})
}

func TestARememberedLineIsCutToWhatWasHeard(t *testing.T) {
	r := newRig(nil)
	sp := &recSpeaker{ctx: context.Background()}
	if err := r.core.SayLine(sp, "Which city are you in?", SayLineOptions{Remember: true}); err != nil {
		t.Fatal(err)
	}
	r.finalize(t, 1, "Which city", "Which city are you in?")
	equal(t, "history", r.history(), []string{"model: Which city"})
}

// A barge-in on the line's Start leaves nothing awaiting a finalize that will
// never come.
func TestALineWhoseStartFailedAwaitsNoFinalize(t *testing.T) {
	r := newRig(text("From the model."))
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if err := r.core.SayLine(&recSpeaker{ctx: ctx}, "One moment.", SayLineOptions{Remember: true}); err == nil {
		t.Fatal("SayLine on a cut turn returned nil")
	}
	r.turn(t)
	r.finalize(t, 2, "From the", "From the model.")
	equal(t, "history", r.history(), []string{"user: hello", "model: From the"})
}

func TestRespondWithNoneTakesTheToolsAway(t *testing.T) {
	r := newRig(text("Here it is."))
	r.core.AppendNote("hello")
	sp := &recSpeaker{ctx: context.Background()}
	if err := r.core.RespondWith(context.Background(), nil, sp, ToolChoiceNone); err != nil {
		t.Fatal(err)
	}
	equal(t, "said", sp.shape, []string{"[", "Here it is.", "]"})
	equal(t, "may call", r.model.mayCall, []bool{false})
}

func TestRespondWithOnlyForcesThatTool(t *testing.T) {
	r := newRig(calls("ping"))
	r.core.AppendNote("hello")
	if err := r.core.RespondWith(context.Background(), nil, &recSpeaker{ctx: context.Background()}, ToolChoiceOnly("ping")); err != nil {
		t.Fatal(err)
	}
	equal(t, "choices", r.model.choices, []ToolChoice{{Mode: ChoiceOnly, Name: "ping"}})
	equal(t, "ran", r.coach.Ran(), []string{"ping"})
}

// ─── The loop (the core half of test_gemini_turn.py) ─────────────────────────

// Thought parts carry text that is reasoning, not speech. They belong in the
// context and never on the wire.
func TestAThoughtIsNotSpoken(t *testing.T) {
	r := newRig([]fChunk{
		{parts: []*fPart{{text: "weighing it up", thought: true}}},
		{parts: []*fPart{{text: "Good evening."}}},
		{finish: "STOP"},
	})
	equal(t, "said", r.turn(t), []string{"[", "Good evening.", "]"})
	if h := r.history(); !strings.Contains(h[1], "weighing it up") {
		t.Fatalf("history %q", h)
	}
}

func TestAStreamThatEndsWithoutAFinishReasonStillClosesTheUnit(t *testing.T) {
	r := newRig(textOpen("Cut short"))
	equal(t, "said", r.turn(t), []string{"[", "Cut short", "]"})
}

// The model calls a tool whose result it does not need to speak, the tool
// runs, and the turn ends with the stream.
func TestATurnThatOnlyAcksEndsAfterOneRequest(t *testing.T) {
	r := newRig(join(calls("ping"), text("never asked for")))
	r.turn(t)
	equal(t, "ran", r.coach.Ran(), []string{"ping"})
	equal(t, "requests", len(r.model.requests), 1)
	equal(t, "history", r.history(), []string{"user: hello", "model: call:ping", "user: resp:ping"})
}

func TestAResultThatWaitedReachesTheModelWithTheNextMessage(t *testing.T) {
	r := newRig(join(calls("ping"), text("It was pong.")))
	r.turn(t)
	r.turn(t)
	equal(t, "second request", r.model.requests[1],
		[]string{"user: hello", "model: call:ping", "user: resp:ping", "user: hello"})
}

func TestACallThatNeedsItsResultNowAsksAgainWithEveryResult(t *testing.T) {
	r := newRig(join(calls("ping", "lookup"), text("It is 42.")))
	equal(t, "said", r.turn(t), []string{"[", "It is 42.", "]"})
	equal(t, "requests", len(r.model.requests), 2)
	equal(t, "second request", r.model.requests[1],
		[]string{"user: hello", "model: call:ping|call:lookup", "user: resp:ping|resp:lookup"})
}

func TestMaxToolHopsStopsAChainOfMarkedCalls(t *testing.T) {
	r := newRig(join(calls("lookup"), calls("lookup"),
		[]fChunk{{parts: []*fPart{callPart("lookup")}}}, text("It's 42.")),
		func(o *Options) { o.MaxToolHops = 2 })
	logs := captureLogs(t, slog.LevelWarn)
	equal(t, "said", r.turn(t), []string{"[", "It's 42.", "]"})
	equal(t, "may call", r.model.mayCall, []bool{true, true, false})
	equal(t, "ran", r.coach.Ran(), []string{"lookup", "lookup"})
	if !anyContains(logs(), "reached max_tool_hops=2") {
		t.Fatalf("no warning: %q", logs())
	}
}

// No option set: six follow-ups, so eight marked calls in a row make seven
// requests, the last of which may not call.
func TestMaxToolHopsDefaultsToSix(t *testing.T) {
	var s []fChunk
	for range 8 {
		s = join(s, calls("lookup"))
	}
	r := newRig(join(s, text("Done.")))
	r.turn(t)
	equal(t, "may call", r.model.mayCall, []bool{true, true, true, true, true, true, false})
}

func TestMaxToolHopsNegativeIsZero(t *testing.T) {
	r := newRig(join(calls("lookup"), text("Done.")), func(o *Options) { o.MaxToolHops = -1 })
	r.turn(t)
	equal(t, "may call", r.model.mayCall, []bool{false})
}

// "Opening it now." goes out, then the screen opens.
func TestSpeechBeforeACallIsHeardBeforeTheToolRuns(t *testing.T) {
	r := newRig(sayAndCall("Opening it now.", "ping"))
	var order []string
	r.coach.during = func() { order = append(order, "tool") }
	sp := &recSpeaker{ctx: context.Background(), on: func(e string) { order = append(order, e) }}
	if err := r.core.OnUserMessage(context.Background(), nil, voqalize.UserMessage{Text: "hello"}, sp); err != nil {
		t.Fatal(err)
	}
	equal(t, "order", order, []string{"[", "Opening it now.", "tool", "]"})
	equal(t, "history", r.history(), []string{"user: hello", "model: Opening it now.|call:ping", "user: resp:ping"})
}

func TestAResponseCarriesTheIDOfTheCallItAnswers(t *testing.T) {
	r := newRig(calls("ping"))
	r.turn(t)
	resp := r.core.history[2].parts[0].(*fPart).resp
	if resp.id != "id-ping" {
		t.Fatalf("response id %q", resp.id)
	}
}

func TestAToolThatRaisesAnswersWithTheError(t *testing.T) {
	r := newRig(calls("boom"))
	logs := captureLogs(t, slog.LevelWarn)
	r.turn(t)
	lines, _ := voicehook.Context(r.core)
	equal(t, "context", lines, []string{"user: hello", "call: boom{}", "result: boom -> kaboom"})
	if !anyContains(logs(), "tool boom failed: kaboom") {
		t.Fatalf("logs %q", logs())
	}
}

func TestACallToAToolNotDeclaredAnswersWithAnError(t *testing.T) {
	r := newRig(calls("nope"))
	r.turn(t)
	lines, _ := voicehook.Context(r.core)
	equal(t, "context", lines, []string{"user: hello", "call: nope{}", "result: nope -> there is no tool named 'nope'"})
}

func TestAToolThatPanicsAnswersWithThePanic(t *testing.T) {
	r := newRig(nil)
	got := r.core.InvokeTool(context.Background(), &Tool{Name: "x"}, "x", func() (any, error) { panic("oh no") })
	equal(t, "response", got, map[string]any{"error": "oh no"})
}

func TestASlowToolIsLoggedAndStillCounts(t *testing.T) {
	r := newRig(calls("slow"))
	logs := captureLogs(t, slog.LevelWarn)
	r.turn(t)
	equal(t, "ran", r.coach.Ran(), []string{"slow"})
	if !anyContains(logs(), "tool GeminiBrain.slow took 40ms, over the 20ms budget; the user waited for it") {
		t.Fatalf("logs %q", logs())
	}
}

func TestAFastToolIsNotLogged(t *testing.T) {
	r := newRig(calls("ping"))
	logs := captureLogs(t, slog.LevelWarn)
	r.turn(t)
	if anyContains(logs(), "budget") {
		t.Fatalf("logs %q", logs())
	}
}

// A barge-in cancels the tool: its call leaves the context, the calls that
// ran stay.
func TestABargeInDuringAToolDropsThatCallAndKeepsTheOnesThatRan(t *testing.T) {
	r := newRig(calls("lookup", "ping"))
	ctx, cancel := context.WithCancel(context.Background())
	r.coach.during = cancel
	err := r.core.OnUserMessage(ctx, nil, voqalize.UserMessage{Text: "hello"}, &recSpeaker{ctx: ctx})
	if err != context.Canceled {
		t.Fatalf("err %v", err)
	}
	equal(t, "history", r.history(), []string{"user: hello", "model: call:lookup", "user: resp:lookup"})
}

// Cut on the speech before a call: the call never made it into the context.
func TestABargeInOnTheSpeechBeforeACallLeavesNoCallBehind(t *testing.T) {
	r := newRig(sayAndCall("Opening it.", "ping"))
	ctx, cancel := context.WithCancel(context.Background())
	sp := &recSpeaker{ctx: ctx, on: func(e string) {
		if e == "Opening it." {
			cancel()
		}
	}}
	if err := r.core.OnUserMessage(ctx, nil, voqalize.UserMessage{Text: "hello"}, sp); err != context.Canceled {
		t.Fatalf("err %v", err)
	}
	equal(t, "ran", r.coach.Ran(), []string(nil))
	equal(t, "history", r.history(), []string{"user: hello", "model: Opening it."})
}

// A note made while the tool runs lands after the call's result, never
// between them.
func TestAppendingMidTurnLandsAfterTheResults(t *testing.T) {
	r := newRig(calls("ping"))
	r.coach.during = func() { r.core.AppendNote("(They scrolled.)") }
	r.turn(t)
	equal(t, "history", r.history(), []string{"user: hello", "model: call:ping", "user: resp:ping", "user: (They scrolled.)"})
}

// A unit never opened is the greeting: its heard truth goes in as the model's.
func TestAFinalizeWithNothingAwaitingIsTheGreeting(t *testing.T) {
	r := newRig(nil)
	r.finalize(t, 1, "Hi, I am Ada.", "Hi, I am Ada. How can I help?")
	r.finalize(t, 2, "", "Hello?")
	equal(t, "history", r.history(), []string{"model: Hi, I am Ada."})
}

// Heard truth keeps calls, cuts the text, and a unit heard as
// nothing with nothing else in it leaves.
func TestHeardTruthCutsTextAndKeepsTheRest(t *testing.T) {
	r := newRig(join(
		[]fChunk{
			{parts: []*fPart{{text: "One. "}}},
			{parts: []*fPart{{text: "Two."}}},
			{parts: []*fPart{callPart("ping")}},
			{finish: "STOP"},
		},
	))
	r.turn(t)
	r.finalize(t, 1, "One", "One. Two.")
	equal(t, "history", r.history(), []string{"user: hello", "model: One|call:ping", "user: resp:ping"})

	r2 := newRig(text("Gone."))
	r2.turn(t)
	r2.finalize(t, 1, "", "Gone.")
	equal(t, "history", r2.history(), []string{"user: hello"})
}

func TestTheDefaultHooksDoNothing(t *testing.T) {
	r := newRig(nil)
	ctx := context.Background()
	if g, err := r.core.Greet(ctx, nil); g != "" || err != nil {
		t.Fatal("Greet")
	}
	sp := &recSpeaker{ctx: ctx}
	for _, err := range []error{
		r.core.OnUserIdle(ctx, nil, voqalize.UserIdle{}, sp),
		r.core.OnRTVI(ctx, nil, voqalize.RTVIMessage{}),
		r.core.OnError(ctx, nil, voqalize.Error{}),
		r.core.OnSessionStart(ctx, nil),
		r.core.OnSessionEnd(ctx, nil),
	} {
		if err != nil {
			t.Fatal(err)
		}
	}
	if len(sp.shape) != 0 || len(r.history()) != 0 {
		t.Fatal("a default hook did something")
	}
	if r.core.Model() != "gemini-test" || r.core.ProviderName() != "google" || len(r.core.Tools()) != 5 {
		t.Fatal("accessors")
	}
}

// Tools is read once per turn, however many requests the turn makes.
func TestToolsIsReadOncePerTurn(t *testing.T) {
	r := newRig(join(calls("lookup"), text("It is 42.")))
	reads := 0
	inner := r.core.opts.Tools
	r.core.opts.Tools = func() []Tool { reads++; return inner() }
	r.turn(t)
	equal(t, "reads", reads, 1)
}

// A model stream error ends the turn, after the clean-up, and is returned.
func TestAStreamErrorIsReturnedAfterTheCleanUp(t *testing.T) {
	r := newRig(nil)
	p := &errProvider{fakeProvider: r.core.provider.(*fakeProvider)}
	r.core.provider = p
	logs := captureLogs(t, slog.LevelInfo)
	err := r.core.OnUserMessage(context.Background(), nil, voqalize.UserMessage{Text: "hello"}, &recSpeaker{ctx: context.Background()})
	if err == nil || err.Error() != "boom" {
		t.Fatalf("err %v", err)
	}
	// The held opening "{" was stripped: none of it was heard.
	equal(t, "history", r.history(), []string{"user: hello"})
	if !anyContains(logs(), "turn: model=gemini-test hops=1 calls=0 awaited=0 speechless=yes") {
		t.Fatalf("logs %q", logs())
	}
}

type errProvider struct{ *fakeProvider }

func (p *errProvider) ModelStream(ctx context.Context, contents []*fTurn, r *fRequest) iter.Seq2[ModelChunk, error] {
	return func(yield func(ModelChunk, error) bool) {
		if !yield(ModelChunk{Parts: []ModelPart{{Kind: KindText, Raw: &fPart{text: "{"}, Text: "{"}}}, nil) {
			return
		}
		yield(ModelChunk{}, errBoom)
	}
}

var errBoom = &stringError{"boom"}

type stringError struct{ s string }

func (e *stringError) Error() string { return e.s }

func TestUsageAddAndCounts(t *testing.T) {
	n := func(v int64) *int64 { return &v }
	u := ModelUsage{Input: n(10), Reasoning: n(2)}.Add(ModelUsage{Input: n(5), Output: n(3)})
	equal(t, "counts", u.Counts(), map[string]int64{"input_tokens": 15, "output_tokens": 3, "reasoning_tokens": 2})
	if u.CachedInput != nil || u.CacheWrite != nil {
		t.Fatal("nil + nil is not nil")
	}
	equal(t, "empty", ModelUsage{}.Counts(), map[string]int64{})
}

// internal/voicehook reaches a core of any instantiation: its context lines
// through the provider's TurnRenderer, its turns, and its clock.
func TestVoiceHook(t *testing.T) {
	r := newRig(calls("show"))
	r.turn(t)
	lines, ok := voicehook.Context(r.core)
	if !ok {
		t.Fatal("no renderer for *VoiceCore")
	}
	equal(t, "context", lines, []string{"user: hello", `call: show{"name":"glucose"}`, "result: show -> shown"})
	turns, ok := voicehook.History(r.core)
	if !ok || len(turns) != 3 || turns[0].(*fTurn).role != "user" {
		t.Fatalf("history %v %v", turns, ok)
	}
	fake := clock.NewFake(time.Unix(0, 0))
	if !voicehook.SetClock(r.core, fake) || r.core.clock != fake {
		t.Fatal("SetClock")
	}
	if _, ok := voicehook.Context(42); ok {
		t.Fatal("rendered an int")
	}
	if voicehook.SetClock(42, fake) {
		t.Fatal("set an int's clock")
	}
	equal(t, "ran", r.coach.Ran(), []string{"show:glucose"})
}

// ModelStream is called with the core's lock held, so the copy a provider
// takes of the contents is ordered before any in-place edit a finalize
// makes; its stream is read after the lock is released (a tool may call
// back into the core, a finalize may land).
func TestModelStreamIsCalledUnderTheLock(t *testing.T) {
	r := newRig(text("Hello."))
	p := &lockProbe{fakeProvider: r.core.provider.(*fakeProvider), core: r.core}
	r.core.provider = p
	r.turn(t)
	equal(t, "held at the call", p.heldAtCall, []bool{true})
	equal(t, "held while read", p.heldWhileRead, []bool{false})
}

type lockProbe struct {
	*fakeProvider
	core                      *VoiceCore[*fTurn, *fRequest]
	heldAtCall, heldWhileRead []bool
}

func (p *lockProbe) held() bool {
	if p.core.mu.TryLock() {
		p.core.mu.Unlock()
		return false
	}
	return true
}

func (p *lockProbe) ModelStream(ctx context.Context, contents []*fTurn, r *fRequest) iter.Seq2[ModelChunk, error] {
	p.heldAtCall = append(p.heldAtCall, p.held())
	inner := p.fakeProvider.ModelStream(ctx, contents, r)
	return func(yield func(ModelChunk, error) bool) {
		p.heldWhileRead = append(p.heldWhileRead, p.held())
		for c, err := range inner {
			if !yield(c, err) {
				return
			}
		}
	}
}
