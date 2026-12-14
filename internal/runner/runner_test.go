package runner

// Ports of the Python SDK's tests/unit/test_engine.py (the SessionRunner lane
// semantics) and of the per-session halves of tests/cortex/test_agent_*.py
// (serial dispatch, slow-handler isolation, outbound drop, End teardown),
// driven through a recording Adapter and, for Serve, an in-memory FrameConn:
// no codec, no sockets, no sleeps.

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/voqalize/voqalize-go/wire"
)

// failsafe bounds every wait so a broken test fails instead of hanging. It is
// a deadline, not a sleep: every wait returns the moment its condition holds.
const failsafe = 5 * time.Second

// TestMain keeps the runner's error logs (expected in several tests) out of
// the output unless VOQALIZE_TEST_LOG is set.
func TestMain(m *testing.M) {
	if os.Getenv("VOQALIZE_TEST_LOG") == "" {
		slog.SetDefault(slog.New(slog.NewTextHandler(io.Discard, nil)))
	}
	os.Exit(m.Run())
}

// recorder is an Adapter that keeps what it was handed.
type recorder struct {
	em      Emitter
	onFrame func(f wire.Frame, r *recorder)
	onClose func()

	mu       sync.Mutex
	received []wire.Frame
	closed   bool
	changed  chan struct{}
}

func newRecorder(em Emitter, onFrame func(wire.Frame, *recorder)) *recorder {
	return &recorder{em: em, onFrame: onFrame, changed: make(chan struct{})}
}

func (r *recorder) note(fn func()) {
	r.mu.Lock()
	fn()
	close(r.changed)
	r.changed = make(chan struct{})
	r.mu.Unlock()
}

func (r *recorder) HandleFrame(_ context.Context, f wire.Frame) {
	r.note(func() { r.received = append(r.received, f) })
	if r.onFrame != nil {
		r.onFrame(f, r)
	}
}

func (r *recorder) SettleResponse(f *wire.ResponseFrame) {
	r.note(func() { r.received = append(r.received, f) })
}

func (r *recorder) Close(context.Context) {
	r.note(func() { r.closed = true })
	if r.onClose != nil {
		r.onClose()
	}
}

func (r *recorder) frames() []wire.Frame {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]wire.Frame(nil), r.received...)
}

// until waits for pred over the recorder's state.
func (r *recorder) until(t *testing.T, what string, pred func() bool) {
	t.Helper()
	deadline := time.NewTimer(failsafe)
	defer deadline.Stop()
	for {
		r.mu.Lock()
		ok := pred()
		changed := r.changed
		r.mu.Unlock()
		if ok {
			return
		}
		select {
		case <-changed:
		case <-deadline.C:
			t.Fatalf("timed out waiting for %s", what)
		}
	}
}

func build(opts Options, onFrame func(wire.Frame, *recorder)) (*Runner, *recorder) {
	var rec *recorder
	r := New(func(em Emitter) Adapter {
		rec = newRecorder(em, onFrame)
		return rec
	}, opts)
	return r, rec
}

// start runs r in the background; stop cancels it and waits.
func start(t *testing.T, r *Runner) (stop func() error) {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	errc := make(chan error, 1)
	go func() { errc <- r.Run(ctx) }()
	return func() error {
		cancel()
		select {
		case err := <-errc:
			return err
		case <-time.After(failsafe):
			t.Fatal("runner did not stop")
			return nil
		}
	}
}

func errorFrames(fs []wire.Frame) []*wire.ErrorFrame {
	var out []*wire.ErrorFrame
	for _, f := range fs {
		if e, ok := f.(*wire.ErrorFrame); ok {
			out = append(out, e)
		}
	}
	return out
}

func chunkTexts(fs []wire.Frame) []string {
	var out []string
	for _, f := range fs {
		if c, ok := f.(*wire.SpeechChunkFrame); ok {
			out = append(out, c.Text)
		}
	}
	return out
}

func typeNames(fs []wire.Frame) []string {
	out := make([]string, len(fs))
	for i, f := range fs {
		out[i] = strings.TrimPrefix(fmt.Sprintf("%T", f), "*wire.")
	}
	return out
}

// ─── Inbound: priority lane ordering ──────────────────────────────────────────

func TestPriorityLaneDispatchedBeforeBulk(t *testing.T) {
	r, rec := build(Options{BulkMax: 64}, nil)
	// Three bulk frames, then one priority frame, all before the consumer
	// starts, so its first pop must choose the priority lane.
	for _, text := range []string{"a", "b", "c"} {
		r.Enqueue(&wire.UserMessageFrame{Text: text})
	}
	r.Enqueue(&wire.InterruptionFrame{ThroughTurn: 3})
	stop := start(t, r)
	defer stop()
	rec.until(t, "four frames", func() bool { return len(rec.received) == 4 })
	got := rec.frames()
	if _, ok := got[0].(*wire.InterruptionFrame); !ok {
		t.Fatalf("priority lane must come first; got %T", got[0])
	}
	var texts []string
	for _, f := range got[1:] {
		texts = append(texts, f.(*wire.UserMessageFrame).Text)
	}
	if strings.Join(texts, "") != "abc" {
		t.Fatalf("bulk order = %v, want [a b c]", texts)
	}
}

func TestSessionStartAndCancelRideThePriorityLane(t *testing.T) {
	cases := []struct {
		f        wire.Frame
		priority bool
		drop     bool
	}{
		{&wire.SessionStartFrame{}, true, false},
		{&wire.InterruptionFrame{}, true, false},
		{&wire.CancelFrame{}, true, false},
		{&wire.EndFrame{}, false, false},
		{&wire.UserMessageFrame{}, false, false},
		{&wire.UserIdleFrame{}, false, false},
		{&wire.FinalizeFrame{}, false, false},
		{&wire.ErrorFrame{}, false, false},
		{&wire.SpeechStartFrame{}, false, false},
		{&wire.SpeechChunkFrame{}, false, true},
		{&wire.SpeechEndFrame{}, false, false},
		{&wire.SpeechCancelFrame{}, false, false},
		{&wire.TurnStepFrame{}, false, false},
		{&wire.ConfigureFrame{}, false, false},
		{&wire.ResponseFrame{}, false, false},
		{&wire.RTVIFrame{}, false, true},
	}
	for _, c := range cases {
		if IsPriority(c.f) != c.priority || IsDroppable(c.f) != c.drop {
			t.Errorf("%T: priority=%v droppable=%v, want %v %v",
				c.f, IsPriority(c.f), IsDroppable(c.f), c.priority, c.drop)
		}
	}
}

// ─── Inbound: drop-newest + congestion ErrorFrame ─────────────────────────────

func TestInboundBulkLaneDropsNewestAndSignalsError(t *testing.T) {
	r, rec := build(Options{BulkMax: 4}, nil)
	for i := range 8 {
		r.Enqueue(&wire.SpeechChunkFrame{SpeechID: 1, Text: fmt.Sprintf("f%d", i)})
	}
	// The first four kept, the other four dropped, before the consumer ran.
	if d := r.in.depth(); d != 4 {
		t.Fatalf("inbound depth = %d, want 4", d)
	}
	stop := start(t, r)
	defer stop()
	rec.until(t, "an ErrorFrame and the four survivors", func() bool {
		return len(errorFrames(rec.received)) == 1 && len(chunkTexts(rec.received)) == 4
	})
	got := rec.frames()
	if texts := chunkTexts(got); strings.Join(texts, ",") != "f0,f1,f2,f3" {
		t.Fatalf("survivors = %v, want the first four", texts)
	}
	errs := errorFrames(got)
	if len(errs) != 1 {
		t.Fatalf("got %d ErrorFrames, want exactly one per episode", len(errs))
	}
	e := errs[0]
	if e.Fatal || e.Code != wire.ErrorCodeOverload || e.Message != inboundDropMessage {
		t.Fatalf("congestion ErrorFrame = %+v", e)
	}
	if !strings.Contains(e.Message, "inbound queue full") {
		t.Fatalf("message %q", e.Message)
	}
}

func TestAFullBulkLaneStillQueuesWhatItCannotShed(t *testing.T) {
	// Droppability is a property of the flow, not of the queue: a user message
	// is bounded by turns taken, so it queues however deep the backlog runs.
	r, _ := build(Options{BulkMax: 2}, nil)
	for i := range 4 {
		r.Enqueue(&wire.SpeechChunkFrame{SpeechID: 1, Text: fmt.Sprintf("c%d", i)})
	}
	if d := r.in.depth(); d != 2 {
		t.Fatalf("depth = %d, want 2", d)
	}
	r.Enqueue(&wire.UserMessageFrame{TurnID: 9, Text: "say this anyway"})
	if d := r.in.depth(); d != 3 {
		t.Fatalf("depth = %d, want 3", d)
	}
	for _, f := range []wire.Frame{&wire.RTVIFrame{}} {
		r.Enqueue(f)
	}
	if d := r.in.depth(); d != 3 {
		t.Fatalf("an RTVI message on a full lane must be shed; depth = %d", d)
	}
}

func TestACongestionEpisodeEndsAtTheLowWatermark(t *testing.T) {
	gate := make(chan struct{})
	r, rec := build(Options{BulkMax: 4}, func(f wire.Frame, _ *recorder) {
		if m, ok := f.(*wire.UserMessageFrame); ok && m.Text == "park" {
			<-gate
		}
	})
	stop := start(t, r)
	defer stop()
	parked := 0
	park := func() {
		parked++
		r.Enqueue(&wire.UserMessageFrame{Text: "park"})
		rec.until(t, "the consumer to park", func() bool {
			n := 0
			for _, f := range rec.received {
				if _, ok := f.(*wire.UserMessageFrame); ok {
					n++
				}
			}
			return n == parked
		})
	}
	flood := func() {
		for i := range 8 {
			r.Enqueue(&wire.RTVIFrame{Type: wire.RTVITypeUIEvent, Data: wire.JSON(fmt.Sprint(i))})
		}
	}
	errs := func() int { return len(errorFrames(rec.received)) }

	park()
	flood()
	rec.until(t, "the first episode's error", func() bool { return errs() == 1 })
	flood() // the same episode: no second error
	gate <- struct{}{}
	rec.until(t, "the lane to drain and the episode to end", func() bool {
		r.mu.Lock()
		defer r.mu.Unlock()
		return r.in.empty() && !r.inCongested
	})
	if n := len(errorFrames(rec.frames())); n != 1 {
		t.Fatalf("one episode delivered %d errors", n)
	}
	// A new episode after the drain is reported again.
	park()
	flood()
	rec.until(t, "the second episode's error", func() bool { return errs() == 2 })
	close(gate)
}

// The congestion ErrorFrame is delivered by its own pump, so it reaches an
// adapter whose consumer is parked in a slow HandleFrame
// (tests/cortex/test_agent_slow_handler_isolation.py, per session).
func TestCongestionErrorReachesAStalledConsumer(t *testing.T) {
	gate := make(chan struct{})
	r, rec := build(Options{BulkMax: 4}, func(f wire.Frame, _ *recorder) {
		if m, ok := f.(*wire.UserMessageFrame); ok && m.Text == "A:t0" {
			<-gate
		}
	})
	stop := start(t, r)
	defer stop()
	r.Enqueue(&wire.UserMessageFrame{TurnID: 2, Text: "A:t0"})
	rec.until(t, "the slow handler to start", func() bool { return len(rec.received) == 1 })
	// A second turn queues behind the wedged one however deep the backlog.
	r.Enqueue(&wire.UserMessageFrame{TurnID: 3, Text: "A:t1"})
	const flood = 4 + 8
	for i := range flood {
		r.Enqueue(&wire.RTVIFrame{Type: wire.RTVITypeUIEvent, Data: wire.JSON(fmt.Sprint(i))})
	}
	rec.until(t, "the congestion error while the consumer is parked", func() bool {
		return len(errorFrames(rec.received)) >= 1
	})
	for _, e := range errorFrames(rec.frames()) {
		if e.Fatal || !strings.Contains(e.Message, "inbound queue full") {
			t.Fatalf("drop ErrorFrame %+v", e)
		}
	}
	close(gate)
	rec.until(t, "both turns", func() bool {
		var texts []string
		for _, f := range rec.received {
			if m, ok := f.(*wire.UserMessageFrame); ok {
				texts = append(texts, m.Text)
			}
		}
		return strings.Join(texts, ",") == "A:t0,A:t1"
	})
	rec.until(t, "the queued RTVI", func() bool { return depth(r, true) == 0 })
	var rtvi int
	for _, f := range rec.frames() {
		if _, ok := f.(*wire.RTVIFrame); ok {
			rtvi++
		}
	}
	if rtvi >= flood {
		t.Fatalf("the unbounded flow is what the full lane sheds; %d of %d delivered", rtvi, flood)
	}
}

// ─── Outbound ─────────────────────────────────────────────────────────────────

func TestOutboundOverflowDeliversErrorFrame(t *testing.T) {
	flooded := make(chan struct{})
	r, rec := build(Options{BulkMax: 4}, func(f wire.Frame, rec *recorder) {
		if _, ok := f.(*wire.UserMessageFrame); ok {
			// Nobody pops the outbound lane here, so it overflows.
			for i := range 64 {
				rec.em.Send(&wire.SpeechChunkFrame{SpeechID: 1, Text: fmt.Sprintf("c%d", i)})
			}
			close(flooded)
		}
	})
	r.Enqueue(&wire.UserMessageFrame{Text: "go"})
	stop := start(t, r)
	rec.until(t, "an ErrorFrame", func() bool { return len(errorFrames(rec.received)) > 0 })
	<-flooded
	errs := errorFrames(rec.frames())
	if len(errs) != 1 || errs[0].Fatal || errs[0].Message != outboundDropMessage {
		t.Fatalf("outbound congestion errors = %+v", errs)
	}
	if !strings.Contains(errs[0].Message, "outbound queue full") {
		t.Fatal(errs[0].Message)
	}
	// The runner never kills the session on a drop.
	select {
	case <-r.Done():
		t.Fatal("a drop ended the session")
	default:
	}
	if d := depth(r, false); d != 4 {
		t.Fatalf("outbound depth = %d, want the bound", d)
	}
	// Draining to the low watermark ends the episode.
	for range 2 {
		r.PopOut()
	}
	r.mu.Lock()
	congested := r.outCongested
	r.mu.Unlock()
	if congested {
		t.Fatal("outbound episode did not clear at the low watermark")
	}
	if err := stop(); !errors.Is(err, context.Canceled) {
		t.Fatalf("Run after cancel = %v", err)
	}
}

func TestOutboundPriorityFramePopsFirst(t *testing.T) {
	sent := make(chan struct{})
	r, _ := build(Options{BulkMax: 64}, func(f wire.Frame, rec *recorder) {
		if _, ok := f.(*wire.UserMessageFrame); ok {
			for i := range 3 {
				rec.em.Send(&wire.SpeechChunkFrame{SpeechID: 1, Text: fmt.Sprintf("n%d", i)})
			}
			rec.em.Send(&wire.CancelFrame{}) // priority lane
			close(sent)
		}
	})
	r.Enqueue(&wire.UserMessageFrame{TurnID: 2, Text: "go"})
	stop := start(t, r)
	defer stop()
	<-sent
	if d := depth(r, false); d != 4 {
		t.Fatalf("outbound depth = %d, want 4", d)
	}
	first, ok := r.PopOut()
	if _, isCancel := first.(*wire.CancelFrame); !ok || !isCancel {
		t.Fatalf("priority lane must pop first; got %T", first)
	}
	for i := range 3 {
		f, _ := r.PopOut()
		if c := f.(*wire.SpeechChunkFrame); c.Text != fmt.Sprintf("n%d", i) {
			t.Fatalf("bulk order broken at %d: %q", i, c.Text)
		}
	}
	if _, ok := r.PopOut(); ok {
		t.Fatal("lanes should be empty")
	}
}

func TestReadySignalsOnEmptyToNonEmpty(t *testing.T) {
	r, _ := build(Options{}, nil)
	select {
	case <-r.Ready():
		t.Fatal("ready before anything was sent")
	default:
	}
	r.Send(&wire.SpeechEndFrame{SpeechID: 1})
	r.Send(&wire.SpeechEndFrame{SpeechID: 2})
	select {
	case <-r.Ready():
	default:
		t.Fatal("no ready signal on empty → non-empty")
	}
	select {
	case <-r.Ready():
		t.Fatal("ready signalled twice for one transition")
	default:
	}
}

// ─── Teardown ─────────────────────────────────────────────────────────────────

func TestEndDrainsBehindQueuedData(t *testing.T) {
	r, rec := build(Options{BulkMax: 64}, nil)
	r.Enqueue(&wire.SpeechChunkFrame{SpeechID: 1, Text: "one"})
	r.Enqueue(&wire.SpeechChunkFrame{SpeechID: 1, Text: "two"})
	r.Enqueue(&wire.EndFrame{})
	if err := r.Run(context.Background()); err != nil {
		t.Fatalf("Run = %v, want nil after End", err)
	}
	if got := strings.Join(typeNames(rec.frames()), ","); got != "SpeechChunkFrame,SpeechChunkFrame,EndFrame" {
		t.Fatalf("dispatched %s", got)
	}
}

func TestEndFrameTearsDownAndClosesTheAdapter(t *testing.T) {
	r, rec := build(Options{}, nil)
	r.Enqueue(&wire.EndFrame{})
	if err := r.Run(context.Background()); err != nil {
		t.Fatal(err)
	}
	select {
	case <-r.Done():
	default:
		t.Fatal("Done not closed after Run returned")
	}
	if !rec.closed {
		t.Fatal("adapter not closed")
	}
	if _, ok := rec.received[len(rec.received)-1].(*wire.EndFrame); !ok {
		t.Fatal("End not dispatched to the adapter")
	}
}

func TestCancelBypassesQueuedDataAndEndsTheSession(t *testing.T) {
	r, rec := build(Options{}, nil)
	r.Enqueue(&wire.UserMessageFrame{Text: "never"})
	r.Enqueue(&wire.CancelFrame{})
	if err := r.Run(context.Background()); err != nil {
		t.Fatal(err)
	}
	if got := strings.Join(typeNames(rec.frames()), ","); got != "CancelFrame" {
		t.Fatalf("dispatched %s; Cancel is priority and terminal", got)
	}
}

func TestResponseBypassesTheLanes(t *testing.T) {
	gate := make(chan struct{})
	r, rec := build(Options{}, func(f wire.Frame, _ *recorder) {
		if _, ok := f.(*wire.UserMessageFrame); ok {
			<-gate // the consumer is inside a callback awaiting the answer
		}
	})
	stop := start(t, r)
	defer stop()
	r.Enqueue(&wire.UserMessageFrame{})
	rec.until(t, "the parked callback", func() bool { return len(rec.received) == 1 })
	r.Enqueue(&wire.ResponseFrame{RequestID: 7, Accepted: true})
	rec.until(t, "the response, while the consumer is parked", func() bool { return len(rec.received) == 2 })
	if resp, ok := rec.frames()[1].(*wire.ResponseFrame); !ok || resp.RequestID != 7 {
		t.Fatalf("got %T", rec.frames()[1])
	}
	close(gate)
}

func TestAPanickingHandleFrameIsLoggedAndTheSessionGoesOn(t *testing.T) {
	r, rec := build(Options{}, func(f wire.Frame, _ *recorder) {
		if m, ok := f.(*wire.UserMessageFrame); ok && m.Text == "boom" {
			panic("boom")
		}
	})
	r.Enqueue(&wire.UserMessageFrame{Text: "boom"})
	r.Enqueue(&wire.UserMessageFrame{Text: "after"})
	r.Enqueue(&wire.EndFrame{})
	if err := r.Run(context.Background()); err != nil {
		t.Fatal(err)
	}
	if n := len(rec.frames()); n != 3 {
		t.Fatalf("dispatched %d frames, want 3", n)
	}
}

func TestPriorityLaneOverflowFailsTheSession(t *testing.T) {
	r, rec := build(Options{PriorityMax: 2}, nil)
	for range 3 {
		r.Enqueue(&wire.InterruptionFrame{})
	}
	err := r.Run(context.Background())
	if err == nil || !strings.Contains(err.Error(), "inbound priority lane overflow at 2") {
		t.Fatalf("Run = %v", err)
	}
	if !rec.closed {
		t.Fatal("adapter not closed")
	}
}

func TestRunAfterContextCancelReturnsItsError(t *testing.T) {
	r, rec := build(Options{}, nil)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if err := r.Run(ctx); !errors.Is(err, context.Canceled) {
		t.Fatalf("Run = %v", err)
	}
	if !rec.closed {
		t.Fatal("adapter not closed")
	}
	if err := r.Run(context.Background()); err == nil {
		t.Fatal("a second Run must fail")
	}
}

// Started closes when the consumer hands its first frame to the adapter
// (while HandleFrame is still running), and stays open until then.
func TestStartedClosesWhenTheFirstFrameIsDispatched(t *testing.T) {
	entered, release := make(chan struct{}), make(chan struct{})
	r, _ := build(Options{}, func(wire.Frame, *recorder) {
		close(entered)
		<-release
	})
	select {
	case <-r.Started():
		t.Fatal("Started closed before Run")
	default:
	}
	r.Enqueue(&wire.SessionStartFrame{TurnID: 1, SessionID: "s"})
	stop := start(t, r)
	<-entered
	select {
	case <-r.Started():
	default:
		t.Fatal("Started still open while HandleFrame runs")
	}
	close(release)
	_ = stop()
}

// A runner that ends without dispatching a frame closes Started too, so a
// caller waiting on it is never stuck.
func TestStartedClosesWhenTheRunnerEndsWithoutAFrame(t *testing.T) {
	r, rec := build(Options{}, nil)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	r.Enqueue(&wire.SessionStartFrame{TurnID: 1, SessionID: "s"})
	_ = r.Run(ctx)
	<-r.Started()
	if len(rec.frames()) != 0 {
		t.Fatalf("a cancelled runner dispatched %v", typeNames(rec.frames()))
	}
}

func TestDefaultMaxsizesPositive(t *testing.T) {
	if DefaultBulkMax <= 0 || DefaultPriorityMax <= 0 {
		t.Fatal("defaults must be positive")
	}
	r, _ := build(Options{}, nil)
	if r.in.bulkMax != DefaultBulkMax || r.in.priorityMax != DefaultPriorityMax ||
		r.out.bulkMax != DefaultBulkMax || r.lowWatermark != DefaultBulkMax/2 {
		t.Fatalf("defaults not applied: %+v", r.in)
	}
	r1, _ := build(Options{BulkMax: 1}, nil)
	if r1.lowWatermark != 1 {
		t.Fatalf("low watermark floor = %d, want 1", r1.lowWatermark)
	}
}

// depth reads a lane depth under the runner's lock.
func depth(r *Runner, inbound bool) int {
	r.mu.Lock()
	defer r.mu.Unlock()
	if inbound {
		return r.in.depth()
	}
	return r.out.depth()
}

// Python cancels the feeder when the session ends: frames still queued then
// never reach the adapter, even when the consumer was parked in a slow
// HandleFrame while the session ended.
func TestQueuedFramesAreNotHandledAfterTheSessionEnds(t *testing.T) {
	gate := make(chan struct{})
	r, rec := build(Options{}, func(f wire.Frame, _ *recorder) {
		if m, ok := f.(*wire.UserMessageFrame); ok && m.Text == "slow" {
			<-gate
		}
	})
	ctx, cancel := context.WithCancel(context.Background())
	errc := make(chan error, 1)
	go func() { errc <- r.Run(ctx) }()
	r.Enqueue(&wire.UserMessageFrame{TurnID: 2, Text: "slow"})
	rec.until(t, "the slow handler to start", func() bool { return len(rec.received) == 1 })
	r.Enqueue(&wire.UserMessageFrame{TurnID: 3, Text: "queued"})
	r.Enqueue(&wire.InterruptionFrame{ThroughTurn: 3})
	r.Enqueue(&wire.EndFrame{})
	cancel()
	close(gate)
	select {
	case err := <-errc:
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("Run = %v", err)
		}
	case <-time.After(failsafe):
		t.Fatal("runner did not stop")
	}
	if got := typeNames(rec.frames()); len(got) != 1 {
		t.Fatalf("handled after the session ended: %v", got)
	}
	if !rec.closed {
		t.Fatal("adapter not closed")
	}
}

// ctxKey marks the session's ctx in TestLogLinesCarryTheSessionContext.
type ctxKey struct{}

// ctxRecorder is a slog.Handler keeping each record's message and the
// ctxKey value of the context it was logged with.
type ctxRecorder struct {
	mu   sync.Mutex
	seen map[string]any
}

func (h *ctxRecorder) Enabled(context.Context, slog.Level) bool { return true }
func (h *ctxRecorder) WithAttrs([]slog.Attr) slog.Handler       { return h }
func (h *ctxRecorder) WithGroup(string) slog.Handler            { return h }
func (h *ctxRecorder) Handle(ctx context.Context, r slog.Record) error {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.seen[r.Message] = ctx.Value(ctxKey{})
	return nil
}

// The lines the runner and the codec log about a session are logged with
// its ctx, which carries the session's identity (voqalize.WithSession), so
// NewLogHandler writes session_id and agent_id on them.
func TestLogLinesCarryTheSessionContext(t *testing.T) {
	h := &ctxRecorder{seen: map[string]any{}}
	prev := slog.Default()
	slog.SetDefault(slog.New(h))
	t.Cleanup(func() { slog.SetDefault(prev) })
	ctx := context.WithValue(context.Background(), ctxKey{}, "sess-1")

	r, rec := build(Options{}, func(f wire.Frame, _ *recorder) {
		if _, ok := f.(*wire.UserMessageFrame); ok {
			panic("boom")
		}
	})
	rec.onClose = func() { panic("close boom") }
	r.Enqueue(&wire.UserMessageFrame{Text: "boom"})
	r.Enqueue(&wire.EndFrame{})
	if err := r.Run(ctx); err != nil {
		t.Fatal(err)
	}

	codecReady(t)
	bc := &byteConn{in: make(chan []byte, 8), out: make(chan []byte, 8)}
	fc := Codec(bc)
	bc.in <- []byte{0xff, 0xff, 0xff}
	if _, err := fc.Recv(ctx); err != nil {
		t.Fatal(err)
	}
	if err := fc.Send(ctx, &wire.RTVIFrame{Type: wire.RTVITypeServerMessage, Data: wire.JSON("{")}); err != nil {
		t.Fatal(err)
	}

	h.mu.Lock()
	defer h.mu.Unlock()
	for _, msg := range []string{
		"voqalize: adapter.HandleFrame panicked", "voqalize: adapter.Close panicked",
		"voqalize: malformed payload; skipping", "voqalize: serialize failed; dropping frame",
	} {
		if v, ok := h.seen[msg]; !ok || v != "sess-1" {
			t.Errorf("%q: logged %v with ctx value %v", msg, ok, v)
		}
	}
}

// A lane overflow is logged with Options.LogContext (the session's), so the
// line carries the session's identity like every other line of the session.
func TestLaneOverflowIsLoggedWithTheSessionsContext(t *testing.T) {
	type key struct{}
	h := &ctxCapture{}
	prev := slog.Default()
	slog.SetDefault(slog.New(h))
	t.Cleanup(func() { slog.SetDefault(prev) })

	ctx := context.WithValue(context.Background(), key{}, "the session")
	r, _ := build(Options{PriorityMax: 2, LogContext: ctx}, nil)
	for range 3 {
		r.Enqueue(&wire.InterruptionFrame{})
	}
	_ = r.Run(context.Background())
	got := h.valuesOf("voqalize: session failed", key{})
	if len(got) != 1 || got[0] != "the session" {
		t.Fatalf("session failed lines logged with %v, want the session's context", got)
	}
}

// ctxCapture keeps each line's message and ctx.
type ctxCapture struct {
	mu    sync.Mutex
	msgs  []string
	ctxes []context.Context
}

func (h *ctxCapture) Enabled(context.Context, slog.Level) bool { return true }
func (h *ctxCapture) WithAttrs([]slog.Attr) slog.Handler       { return h }
func (h *ctxCapture) WithGroup(string) slog.Handler            { return h }
func (h *ctxCapture) Handle(ctx context.Context, r slog.Record) error {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.msgs = append(h.msgs, r.Message)
	h.ctxes = append(h.ctxes, ctx)
	return nil
}

func (h *ctxCapture) valuesOf(msg string, key any) []any {
	h.mu.Lock()
	defer h.mu.Unlock()
	var out []any
	for i, m := range h.msgs {
		if m == msg {
			out = append(out, h.ctxes[i].Value(key))
		}
	}
	return out
}
