package voqalize

// Ports of the Python SDK's tests/unit/test_brain.py (the Brain surface driven
// through its adapter), tests/direct/test_session_end.py,
// tests/direct/test_direct_end_to_end.py (interruption cases) and
// tests/wire/test_rtvi_tunnel.py (the app → brain leg), plus the Go Speaker's
// bracket rules and error isolation, which Python enforces on the generator.

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/voqalize/voqalize-go/wire"
)

// ─── A failed OnSessionStart or Greet fails the call ─────────────────────────

func brokenSetup() *fnBrain {
	return &fnBrain{
		onStart: func(context.Context, *Session) error { return errors.New("the CRM was down") },
		greet:   func(context.Context, *Session) (string, error) { return "Hi! How can I help?", nil },
		onMessage: func(_ context.Context, _ *Session, _ UserMessage, out Speaker) error {
			return say(out, "still here")
		},
	}
}

func TestAFailedOnSessionStartNeverGreetsAndFailsTheCall(t *testing.T) {
	v := newVoq(t)
	v.open(brokenSetup())
	v.until("End", func() bool { return has[*wire.EndFrame](v.log) })
	if v.spoken() != "" {
		t.Fatalf("greeted over a failed setup: %q", v.spoken())
	}
	fs := v.frames()
	if got := frameNames(fs); got != "Error,End" {
		t.Fatalf("frames = %s, want Error,End", got)
	}
	e := fs[0].(*wire.ErrorFrame)
	if !e.Fatal || e.Code != wire.ErrorCodeInternal || e.Message != "on_session_start failed: the CRM was down" {
		t.Fatalf("ErrorFrame = %+v", e)
	}
}

func TestAFailedGreetFailsTheCall(t *testing.T) {
	v := newVoq(t)
	v.open(&fnBrain{greet: func(context.Context, *Session) (string, error) {
		return "", errors.New("the model timed out")
	}})
	v.until("End", func() bool { return has[*wire.EndFrame](v.log) })
	fs := v.frames()
	if got := frameNames(fs); got != "Error,End" {
		t.Fatalf("frames = %s", got)
	}
	e := fs[0].(*wire.ErrorFrame)
	if !e.Fatal || e.Code != wire.ErrorCodeInternal || e.Message != "greet failed: the model timed out" {
		t.Fatalf("ErrorFrame = %+v", e)
	}
}

// A panic's message is its value's text, as Python's is str(exc): a Python
// raise RuntimeError("boom") in greet sends "greet failed: boom". The stack
// goes to the log, not the wire.
func TestAPanickingGreetFailsTheCallToo(t *testing.T) {
	logs := captureLogs(t)
	v := newVoq(t)
	v.open(&fnBrain{greet: func(context.Context, *Session) (string, error) { panic("boom") }})
	v.until("End", func() bool { return has[*wire.EndFrame](v.log) })
	e := v.frames()[0].(*wire.ErrorFrame)
	if e.Message != "greet failed: boom" || !e.Fatal {
		t.Fatalf("ErrorFrame = %+v", e)
	}
	if got := logs.String(); !strings.Contains(got, "brain hook panicked") || !strings.Contains(got, "goroutine") {
		t.Fatalf("the panic's stack was not logged:\n%s", got)
	}
}

func TestAPanickingSessionStartSendsThePanicsText(t *testing.T) {
	v := newVoq(t)
	v.open(&fnBrain{onStart: func(context.Context, *Session) error { panic(errors.New("the CRM was down")) }})
	v.until("End", func() bool { return has[*wire.EndFrame](v.log) })
	e := v.frames()[0].(*wire.ErrorFrame)
	if e.Message != "on_session_start failed: the CRM was down" || !e.Fatal {
		t.Fatalf("ErrorFrame = %+v", e)
	}
}

// captureLogs sends the default logger to a buffer for the rest of the test.
func captureLogs(t *testing.T) *syncBuffer {
	t.Helper()
	buf := &syncBuffer{}
	prev := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(buf, nil)))
	t.Cleanup(func() { slog.SetDefault(prev) })
	return buf
}

type syncBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (b *syncBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.Write(p)
}

func (b *syncBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.String()
}

// ─── Hook order and the greeting ──────────────────────────────────────────────

func TestHookOrderSessionStartThenGreetThenTurns(t *testing.T) {
	var mu sync.Mutex
	var order []string
	note := func(s string) { mu.Lock(); order = append(order, s); mu.Unlock() }
	v := newVoq(t)
	errc := v.open(&fnBrain{
		onStart: func(context.Context, *Session) error { note("start"); return nil },
		greet:   func(context.Context, *Session) (string, error) { note("greet"); return "hello", nil },
		onMessage: func(_ context.Context, _ *Session, m UserMessage, out Speaker) error {
			note("message:" + m.Text)
			return say(out, "hi")
		},
		onEnd: func(context.Context, *Session) error { note("end"); return nil },
	})
	v.says("one")
	v.until("both units", func() bool { return count[*wire.SpeechEndFrame](v.log) == 2 })
	v.send(&wire.EndFrame{})
	if err := <-errc; err != nil {
		t.Fatal(err)
	}
	mu.Lock()
	defer mu.Unlock()
	if strings.Join(order, ",") != "start,greet,message:one,end" {
		t.Fatalf("hook order = %v", order)
	}
}

func TestTheGreetingIsBoundToTheSessionStartTurn(t *testing.T) {
	v := newVoq(t)
	v.open(echo("hello"))
	v.until("the greeting", func() bool { return has[*wire.SpeechEndFrame](v.log) })
	fs := v.frames()
	if got := frameNames(fs); got != "SpeechStart,SpeechChunk,SpeechEnd" {
		t.Fatalf("frames = %s", got)
	}
	if st := fs[0].(*wire.SpeechStartFrame); st.TurnID != 1 || st.SpeechID != 1 {
		t.Fatalf("greeting unit = %+v, want speech 1 on turn 1", st)
	}
	if v.spoken() != "hello" {
		t.Fatalf("spoken %q", v.spoken())
	}
}

func TestASilentGreetingOpensNoUnit(t *testing.T) {
	v := newVoq(t)
	v.open(echo(""))
	v.says("ping")
	v.until("the echo", func() bool { return has[*wire.SpeechEndFrame](v.log) })
	if st := v.frames()[0].(*wire.SpeechStartFrame); st.TurnID != 2 {
		t.Fatalf("first unit on turn %d, want 2", st.TurnID)
	}
}

func TestABrainWithOnlyTheRequiredHookRuns(t *testing.T) {
	v := newVoq(t)
	v.open(plainBrain{})
	v.send(&wire.UserIdleFrame{TurnID: 2, Level: 1})
	v.send(&wire.RTVIFrame{Type: wire.RTVITypeClientMessage})
	v.send(&wire.FinalizeFrame{SpeechID: 9})
	v.send(&wire.ErrorFrame{Code: wire.ErrorCodeOverload})
	v.says("x")
	v.until("the reply", func() bool { return has[*wire.SpeechEndFrame](v.log) })
	if got := v.names(); got != "SpeechStart,SpeechChunk,SpeechEnd" {
		t.Fatalf("frames = %s", got)
	}
}

func TestFramesBeforeSessionStartAreIgnored(t *testing.T) {
	// Driven through the adapter directly (Python's _adapter_for), since the
	// runner's priority lane would put a queued SessionStart first.
	rec := &recEmitter{}
	a := newBrainAdapter(echo("hello"), rec, nil, "")
	ctx := context.Background()
	a.HandleFrame(ctx, &wire.UserMessageFrame{TurnID: 5, Text: "early"})
	a.HandleFrame(ctx, &wire.FinalizeFrame{SpeechID: 1})
	a.SettleResponse(&wire.ResponseFrame{RequestID: 1})
	a.Close(ctx)
	if len(rec.frames) != 0 {
		t.Fatalf("frames before SessionStart produced %s", frameNames(rec.frames))
	}
}

// recEmitter is a runner.Emitter that keeps what it was sent.
type recEmitter struct {
	mu     sync.Mutex
	frames []wire.Frame
}

func (r *recEmitter) Send(f wire.Frame) {
	r.mu.Lock()
	r.frames = append(r.frames, f)
	r.mu.Unlock()
}

// ─── The interruption watermark ───────────────────────────────────────────────

// chatty speaks one word per step, so a test controls where a barge-in lands.
type chatty struct {
	fnBrain
	step   chan struct{}
	result chan error
}

func newChatty() *chatty {
	c := &chatty{step: make(chan struct{}), result: make(chan error, 8)}
	c.onMessage = func(ctx context.Context, _ *Session, msg UserMessage, out Speaker) (err error) {
		defer func() { c.result <- err }()
		if _, err := out.Start(); err != nil {
			return err
		}
		for _, w := range strings.Fields(msg.Text) {
			select {
			case <-c.step:
			case <-ctx.Done():
			}
			if err := out.Chunk(w); err != nil {
				return err
			}
		}
		return out.End()
	}
	return c
}

func TestTheWatermarkKillsTheTurnItNames(t *testing.T) {
	b := newChatty()
	v := newVoq(t)
	v.open(b)
	turn := v.says("one two three four five")
	b.step <- struct{}{}
	v.until("the first word", func() bool { return count[*wire.SpeechChunkFrame](v.log) == 1 })
	v.send(&wire.InterruptionFrame{ThroughTurn: turn})
	err := <-b.result
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("the cut turn's Speaker returned %v, want the turn context's error", err)
	}
	if v.spoken() != "one" {
		t.Fatalf("spoken %q after the cut", v.spoken())
	}
	// Voqalize finalizes the unit it cut: the SDK sends no End for it, and
	// never echoes the watermark.
	if got := v.names(); got != "SpeechStart,SpeechChunk" {
		t.Fatalf("frames = %s", got)
	}
}

func TestATurnAboveTheWatermarkKeepsTheFloor(t *testing.T) {
	b := newChatty()
	v := newVoq(t)
	v.open(b)
	v.send(&wire.InterruptionFrame{ThroughTurn: 4})
	v.send(&wire.UserMessageFrame{TurnID: 5, Text: "still mine"})
	b.step <- struct{}{}
	b.step <- struct{}{}
	if err := <-b.result; err != nil {
		t.Fatal(err)
	}
	v.until("the end", func() bool { return has[*wire.SpeechEndFrame](v.log) })
	if v.spoken() != "stillmine" {
		t.Fatalf("spoken %q", v.spoken())
	}
}

func TestATurnAlreadyUnderTheWatermarkNeverStarts(t *testing.T) {
	started := make(chan struct{}, 1)
	v := newVoq(t)
	v.open(&fnBrain{onMessage: func(_ context.Context, _ *Session, m UserMessage, out Speaker) error {
		started <- struct{}{}
		return say(out, m.Text)
	}})
	v.send(&wire.InterruptionFrame{ThroughTurn: 7})
	v.send(&wire.UserMessageFrame{TurnID: 6, Text: "too late"})
	v.send(&wire.UserMessageFrame{TurnID: 8, Text: "fresh"})
	v.until("the fresh turn", func() bool { return has[*wire.SpeechEndFrame](v.log) })
	if len(started) != 1 || v.spoken() != "fresh" {
		t.Fatalf("stale turn ran: spoken %q", v.spoken())
	}
}

func TestAnIdleInterruptionLeavesTheSessionLive(t *testing.T) {
	v := newVoq(t)
	v.open(echo("hi there"))
	v.until("the greeting", func() bool { return has[*wire.SpeechEndFrame](v.log) })
	v.send(&wire.InterruptionFrame{ThroughTurn: 1})
	v.says("ping")
	v.until("the echo", func() bool { return count[*wire.SpeechEndFrame](v.log) == 2 })
	if !strings.Contains(v.spoken(), "echo: ping") {
		t.Fatalf("spoken %q", v.spoken())
	}
	if has[*wire.InterruptionFrame](v.frames()) {
		t.Fatal("the watermark was echoed")
	}
}

// ─── OnRTVI acts, but never speaks ────────────────────────────────────────────

func TestAnAppMessageMayEndTheSession(t *testing.T) {
	v := newVoq(t)
	v.open(&fnBrain{onRTVI: func(_ context.Context, s *Session, msg RTVIMessage) error {
		if string(msg.Data) == `{"t": "hang_up", "d": {}}` {
			s.End("user tapped hang up")
		}
		return nil
	}})
	v.send(&wire.RTVIFrame{Type: wire.RTVITypeClientMessage, Data: wire.JSON(`{"t": "hang_up", "d": {}}`)})
	v.until("End", func() bool { return has[*wire.EndFrame](v.log) })
	if got := v.names(); got != "End" {
		t.Fatalf("frames = %s", got)
	}
}

type refresh struct{}

func TestAnAppMessageMayRender(t *testing.T) {
	jsonReady(t)
	v := newVoq(t)
	v.open(&fnBrain{onRTVI: func(_ context.Context, s *Session, _ RTVIMessage) error {
		return s.Dispatch(refresh{})
	}})
	v.send(&wire.RTVIFrame{Type: wire.RTVITypeClientMessage, Data: wire.JSON(`{"t": "refresh"}`)})
	v.until("the ui-command", func() bool { return has[*wire.RTVIFrame](v.log) })
	sent := v.frames()[0].(*wire.RTVIFrame)
	if sent.Type != wire.RTVITypeUICommand || string(sent.Data) != `{"command": "refresh", "payload": {}}` {
		t.Fatalf("sent %s %s", sent.Type, sent.Data)
	}
	if sent.TurnID != nil || sent.ID != nil {
		t.Fatalf("an app message's answer belongs to no turn: %+v", sent)
	}
}

func TestAnAppMessageReachesTheHookVerbatimAndTheSessionStaysSilent(t *testing.T) {
	got := make(chan RTVIMessage, 1)
	v := newVoq(t)
	errc := v.open(&fnBrain{onRTVI: func(_ context.Context, _ *Session, msg RTVIMessage) error {
		got <- msg
		return nil
	}})
	id := "req-1"
	data := wire.JSON(`{"t": "cart_opened", "d": {"screen": "cart", "items": [1, 2, 3]}}`)
	v.send(&wire.RTVIFrame{Type: wire.RTVITypeClientMessage, Data: data, ID: &id})
	msg := <-got
	if msg.Type != wire.RTVITypeClientMessage || string(msg.Data) != string(data) || msg.ID == nil || *msg.ID != id {
		t.Fatalf("OnRTVI got %+v", msg)
	}
	v.send(&wire.EndFrame{})
	if err := <-errc; err != nil {
		t.Fatal(err)
	}
	if n := count[*wire.SpeechStartFrame](v.frames()); n != 0 {
		t.Fatal("an app message made the brain speak")
	}
}

func TestOnRTVIRunsOffTheConsumer(t *testing.T) {
	// A slow OnRTVI does not hold up the frames behind it.
	release := make(chan struct{})
	v := newVoq(t)
	v.open(&fnBrain{
		onRTVI: func(ctx context.Context, _ *Session, _ RTVIMessage) error {
			select {
			case <-release:
			case <-ctx.Done():
			}
			return nil
		},
		onMessage: func(_ context.Context, _ *Session, _ UserMessage, out Speaker) error { return say(out, "ok") },
	})
	v.send(&wire.RTVIFrame{Type: wire.RTVITypeUIEvent})
	v.says("x")
	v.until("the reply", func() bool { return has[*wire.SpeechEndFrame](v.log) })
	close(release)
}

func TestOnRTVIRunsInArrivalOrder(t *testing.T) {
	// Python starts one task per app message, first in, first out, so each
	// on_rtvi begins in arrival order. A hook that fails or panics does not
	// break the order of the ones behind it.
	const n = 100
	var (
		mu  sync.Mutex
		got []string
	)
	done := make(chan struct{})
	v := newVoq(t)
	errc := v.open(&fnBrain{onRTVI: func(_ context.Context, _ *Session, msg RTVIMessage) error {
		mu.Lock()
		got = append(got, string(msg.Data))
		k := len(got)
		mu.Unlock()
		if k == n {
			close(done)
		}
		switch k % 7 {
		case 3:
			return errors.New("rtvi")
		case 5:
			panic("rtvi")
		}
		return nil
	}})
	for i := range n {
		v.send(&wire.RTVIFrame{Type: wire.RTVITypeClientMessage, Data: wire.JSON(strconv.Itoa(i))})
	}
	select {
	case <-done:
	case <-time.After(failsafe):
		t.Fatal("timed out waiting for the app messages")
	}
	v.send(&wire.EndFrame{})
	if err := <-errc; err != nil {
		t.Fatal(err)
	}
	for i, d := range got {
		if d != strconv.Itoa(i) {
			t.Fatalf("OnRTVI call %d got message %s; order: %v", i, d, got)
		}
	}
}

func TestABlockedOnRTVIHoldsBackOnlyTheAppMessagesBehindIt(t *testing.T) {
	release := make(chan struct{})
	entered := make(chan string, 2)
	v := newVoq(t)
	v.open(&fnBrain{
		onRTVI: func(ctx context.Context, _ *Session, msg RTVIMessage) error {
			entered <- string(msg.Data)
			if string(msg.Data) == `"slow"` {
				select {
				case <-release:
				case <-ctx.Done():
				}
			}
			return nil
		},
		onMessage: func(_ context.Context, _ *Session, _ UserMessage, out Speaker) error { return say(out, "ok") },
	})
	v.send(&wire.RTVIFrame{Type: wire.RTVITypeClientMessage, Data: wire.JSON(`"slow"`)})
	v.send(&wire.RTVIFrame{Type: wire.RTVITypeClientMessage, Data: wire.JSON(`"next"`)})
	if first := <-entered; first != `"slow"` {
		t.Fatalf("first OnRTVI got %s", first)
	}
	// Turns go on while the hook is blocked...
	v.says("x")
	v.until("the reply", func() bool { return has[*wire.SpeechEndFrame](v.log) })
	v.says("y")
	v.until("the second reply", func() bool { return count[*wire.SpeechEndFrame](v.log) == 2 })
	// ...and the message behind it waits its turn.
	select {
	case d := <-entered:
		t.Fatalf("OnRTVI for %s began before the one ahead of it returned", d)
	default:
	}
	close(release)
	if second := <-entered; second != `"next"` {
		t.Fatalf("second OnRTVI got %s", second)
	}
}

func TestTeardownCancelsTheRunningOnRTVIAndDropsTheQueue(t *testing.T) {
	// Python's close cancels every ambient task: the running one at its
	// await, the ones not started before they begin. OnSessionEnd comes after
	// the running hook returned.
	var (
		mu    sync.Mutex
		order []string
	)
	note := func(s string) {
		mu.Lock()
		order = append(order, s)
		mu.Unlock()
	}
	entered := make(chan struct{})
	v := newVoq(t)
	errc := v.open(&fnBrain{
		onRTVI: func(ctx context.Context, _ *Session, msg RTVIMessage) error {
			note("rtvi " + string(msg.Data))
			if string(msg.Data) == `"slow"` {
				close(entered)
				<-ctx.Done()
				note("rtvi cancelled")
			}
			return nil
		},
		onEnd: func(context.Context, *Session) error { note("end"); return nil },
	})
	v.send(&wire.RTVIFrame{Type: wire.RTVITypeClientMessage, Data: wire.JSON(`"slow"`)})
	v.send(&wire.RTVIFrame{Type: wire.RTVITypeClientMessage, Data: wire.JSON(`"queued"`)})
	<-entered
	v.send(&wire.EndFrame{})
	if err := <-errc; err != nil {
		t.Fatal(err)
	}
	mu.Lock()
	defer mu.Unlock()
	if got := strings.Join(order, ","); got != `rtvi "slow",rtvi cancelled,end` {
		t.Fatalf("order = %s", got)
	}
}

// ─── A speaking hook that never speaks ───────────────────────────────────────

func TestASpeakingHookThatNeverSpeaksStillRuns(t *testing.T) {
	v := newVoq(t)
	v.open(&fnBrain{onIdle: func(_ context.Context, s *Session, idle UserIdle, _ Speaker) error {
		if idle.Level >= 3 {
			s.End("idle")
		}
		return nil
	}})
	v.send(&wire.UserIdleFrame{TurnID: 2, Level: 1, Idle: 5000})
	v.send(&wire.UserIdleFrame{TurnID: 3, Level: 3, Idle: 15000})
	v.until("End", func() bool { return has[*wire.EndFrame](v.log) })
	if got := v.names(); got != "End" {
		t.Fatalf("frames = %s", got)
	}
}

func TestUserIdleCarriesLevelAndDuration(t *testing.T) {
	got := make(chan UserIdle, 1)
	v := newVoq(t)
	v.open(&fnBrain{onIdle: func(_ context.Context, _ *Session, idle UserIdle, _ Speaker) error {
		got <- idle
		return nil
	}})
	v.send(&wire.UserIdleFrame{TurnID: 2, Level: 2, Idle: 7500 * 1e6})
	if idle := <-got; idle.Level != 2 || idle.Idle.Milliseconds() != 7500 {
		t.Fatalf("idle = %+v", idle)
	}
}

// ─── The wire version gate ────────────────────────────────────────────────────

func TestTheWireVersionGate(t *testing.T) {
	for _, c := range []struct {
		name    string
		version uint32
		frames  string
	}{
		{"ours starts", wire.WireVersion, "SpeechStart,SpeechChunk,SpeechEnd"},
		{"newer is refused", wire.WireVersion + 1, "Error,End"},
		{"older is refused too", wire.WireVersion - 1, "Error,End"},
	} {
		t.Run(c.name, func(t *testing.T) {
			v := newVoq(t)
			v.serve(echo("hello"), RunOptions{})
			v.send(&wire.SessionStartFrame{SessionID: "s", TurnID: 1, WireVersion: c.version})
			v.until("the outcome", func() bool {
				return has[*wire.EndFrame](v.log) || has[*wire.SpeechEndFrame](v.log)
			})
			fs := v.frames()
			if got := frameNames(fs); got != c.frames {
				t.Fatalf("frames = %s, want %s", got, c.frames)
			}
			if e, ok := fs[0].(*wire.ErrorFrame); ok {
				if !e.Fatal || e.Code != wire.ErrorCodeWireVersion || !strings.HasPrefix(e.Message, "wire version mismatch: Voqalize speaks ") {
					t.Fatalf("ErrorFrame = %+v", e)
				}
			}
		})
	}
}

// ─── Ending the call ──────────────────────────────────────────────────────────

func goodbye(double bool) *fnBrain {
	return &fnBrain{
		greet: func(context.Context, *Session) (string, error) { return "Hello!", nil },
		onMessage: func(_ context.Context, s *Session, _ UserMessage, out Speaker) error {
			if err := say(out, "Goodbye!"); err != nil {
				return err
			}
			s.End("user_said_bye")
			if double {
				s.End("user_said_bye")
			}
			return nil
		},
	}
}

func TestEndEmitsEndAfterTheSpeech(t *testing.T) {
	v := newVoq(t)
	v.open(goodbye(false))
	v.until("the greeting", func() bool { return has[*wire.SpeechEndFrame](v.log) })
	v.says("bye")
	v.until("End", func() bool { return has[*wire.EndFrame](v.log) })
	got := v.names()
	if got != "SpeechStart,SpeechChunk,SpeechEnd,SpeechStart,SpeechChunk,SpeechEnd,End" {
		t.Fatalf("frames = %s; End must drain after the goodbye", got)
	}
}

func TestEndIsIdempotent(t *testing.T) {
	v := newVoq(t)
	errc := v.open(goodbye(true))
	v.until("the greeting", func() bool { return has[*wire.SpeechEndFrame](v.log) })
	v.says("bye")
	v.until("End", func() bool { return has[*wire.EndFrame](v.log) })
	v.send(&wire.EndFrame{}) // Voqalize answers; RunSession flushes before it returns
	if err := <-errc; err != nil {
		t.Fatal(err)
	}
	if n := count[*wire.EndFrame](v.frames()); n != 1 {
		t.Fatalf("%d End frames; a second End() must be a no-op", n)
	}
}

func TestVoqalizeEndRunsOnSessionEndOnceAndCutsTurns(t *testing.T) {
	ended := make(chan *Session, 2)
	turnDone := make(chan error, 1)
	v := newVoq(t)
	errc := v.open(&fnBrain{
		onMessage: func(ctx context.Context, _ *Session, _ UserMessage, out Speaker) error {
			if _, err := out.Start(); err != nil {
				return err
			}
			<-ctx.Done()
			err := out.Chunk("too late")
			turnDone <- err
			return err
		},
		onEnd: func(_ context.Context, s *Session) error {
			ended <- s
			return errors.New("swallowed")
		},
	})
	v.says("hold")
	v.until("the unit", func() bool { return has[*wire.SpeechStartFrame](v.log) })
	v.send(&wire.CancelFrame{})
	if err := <-errc; err != nil {
		t.Fatalf("RunSession after Cancel = %v", err)
	}
	if err := <-turnDone; !errors.Is(err, context.Canceled) {
		t.Fatalf("the turn's Speaker after teardown returned %v", err)
	}
	if s := <-ended; s.ID() != "s" {
		t.Fatalf("OnSessionEnd got session %q", s.ID())
	}
	if len(ended) != 0 {
		t.Fatal("OnSessionEnd ran twice")
	}
	if got := v.names(); got != "SpeechStart" {
		t.Fatalf("frames = %s; a cut turn sends nothing more", got)
	}
}

func TestASocketThatClosesEndsTheSessionWithoutError(t *testing.T) {
	ended := make(chan struct{})
	started := make(chan struct{})
	v := newVoq(t)
	errc := v.open(&fnBrain{
		onStart: func(context.Context, *Session) error { close(started); return nil },
		onEnd:   func(context.Context, *Session) error { close(ended); return nil },
	})
	<-started
	v.close1.Do(func() { close(v.closed) })
	if err := <-errc; err != nil {
		t.Fatalf("RunSession = %v", err)
	}
	<-ended
}

// ─── The Speaker's bracket rules ──────────────────────────────────────────────

func TestSpeakerBracketRules(t *testing.T) {
	cases := []struct {
		name   string
		speak  func(out Speaker) []error
		frames string
		errs   []string // per call: "" nil, "wire: <msg>" a *WireError
	}{
		{
			name: "start inside an open unit closes it and poisons the turn",
			speak: func(out Speaker) []error {
				_, e1 := out.Start()
				e2 := out.Chunk("a")
				_, e3 := out.Start()
				e4 := out.Chunk("b")
				e5 := out.End()
				return []error{e1, e2, e3, e4, e5}
			},
			frames: "SpeechStart,SpeechChunk,SpeechEnd",
			errs: []string{"", "", "wire: SpeechStart inside an open speech unit",
				"wire: SpeechStart inside an open speech unit", "wire: SpeechStart inside an open speech unit"},
		},
		{
			name: "a chunk outside a unit",
			speak: func(out Speaker) []error {
				e1 := out.Chunk("a")
				_, e2 := out.Start()
				return []error{e1, e2}
			},
			frames: "",
			errs:   []string{"wire: SpeechChunk outside a speech unit", "wire: SpeechChunk outside a speech unit"},
		},
		{
			name:   "an end with no open unit",
			speak:  func(out Speaker) []error { return []error{out.End()} },
			frames: "",
			errs:   []string{"wire: SpeechEnd with no open speech unit"},
		},
		{
			name: "an empty chunk sends nothing",
			speak: func(out Speaker) []error {
				_, e1 := out.Start()
				return []error{e1, out.Chunk(""), out.Chunk("x"), out.End()}
			},
			frames: "SpeechStart,SpeechChunk,SpeechEnd",
			errs:   []string{"", "", "", ""},
		},
		{
			name: "two units in one turn",
			speak: func(out Speaker) []error {
				return []error{say(out, "a"), say(out, "b")}
			},
			frames: "SpeechStart,SpeechChunk,SpeechEnd,SpeechStart,SpeechChunk,SpeechEnd",
			errs:   []string{"", ""},
		},
		{
			name: "a unit left open is closed when the hook returns",
			speak: func(out Speaker) []error {
				_, e1 := out.Start()
				return []error{e1, out.Chunk("a")}
			},
			frames: "SpeechStart,SpeechChunk,SpeechEnd",
			errs:   []string{"", ""},
		},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			got := make(chan []error, 1)
			v := newVoq(t)
			errc := v.open(&fnBrain{onMessage: func(_ context.Context, _ *Session, _ UserMessage, out Speaker) error {
				got <- c.speak(out)
				return nil
			}})
			v.says("go")
			errs := <-got
			v.send(&wire.EndFrame{})
			if err := <-errc; err != nil {
				t.Fatal(err)
			}
			for i, want := range c.errs {
				var we *WireError
				switch {
				case want == "" && errs[i] != nil:
					t.Errorf("call %d: %v, want nil", i, errs[i])
				case want != "" && (!errors.As(errs[i], &we) || "wire: "+we.Error() != want):
					t.Errorf("call %d: %v, want %s", i, errs[i], want)
				}
			}
			if got := v.names(); got != c.frames {
				t.Fatalf("frames = %s, want %s", got, c.frames)
			}
		})
	}
}

func TestSpeechIDsArePositiveAndIncreaseThroughTheSession(t *testing.T) {
	ids := make(chan int64, 4)
	v := newVoq(t)
	v.open(&fnBrain{
		greet: func(context.Context, *Session) (string, error) { return "hi", nil },
		onMessage: func(_ context.Context, _ *Session, _ UserMessage, out Speaker) error {
			for range 2 {
				id, err := out.Start()
				if err != nil {
					return err
				}
				ids <- id
				if err := out.End(); err != nil {
					return err
				}
			}
			return nil
		},
	})
	v.until("the greeting", func() bool { return has[*wire.SpeechEndFrame](v.log) })
	v.says("a")
	if a, b := <-ids, <-ids; a != 2 || b != 3 {
		t.Fatalf("ids %d, %d; want 2, 3 after the greeting's 1", a, b)
	}
}

func TestTheSpeakerIsDeadAfterItsHookReturns(t *testing.T) {
	leaked := make(chan Speaker, 1)
	v := newVoq(t)
	errc := v.open(&fnBrain{onMessage: func(_ context.Context, _ *Session, _ UserMessage, out Speaker) error {
		leaked <- out
		return nil
	}})
	v.says("x")
	out := <-leaked
	v.send(&wire.EndFrame{}) // teardown waits for every hook to return
	if err := <-errc; err != nil {
		t.Fatal(err)
	}
	var we *WireError
	if _, err := out.Start(); !errors.As(err, &we) {
		t.Fatalf("Start after the hook returned = %v, want a *WireError", err)
	}
	if n := count[*wire.SpeechStartFrame](v.frames()); n != 0 {
		t.Fatal("a Speaker used after its hook returned spoke")
	}
}

// ─── Error isolation ──────────────────────────────────────────────────────────

func TestABrainErrorMidTurnClosesTheUnitAndTheSessionGoesOn(t *testing.T) {
	for _, mode := range []string{"error", "panic"} {
		t.Run(mode, func(t *testing.T) {
			v := newVoq(t)
			v.open(&fnBrain{onMessage: func(_ context.Context, _ *Session, msg UserMessage, out Speaker) error {
				if msg.Text != "speak then raise" {
					return say(out, "fine")
				}
				if _, err := out.Start(); err != nil {
					return err
				}
				if err := out.Chunk("partial"); err != nil {
					return err
				}
				if mode == "panic" {
					panic("boom")
				}
				return errors.New("boom")
			}})
			v.says("speak then raise")
			v.until("the closed unit", func() bool { return has[*wire.SpeechEndFrame](v.log) })
			v.finalizeEnded()
			v.says("next")
			v.until("the next turn", func() bool { return count[*wire.SpeechEndFrame](v.log) == 2 })
			if got := v.names(); got != "SpeechStart,SpeechChunk,SpeechEnd,SpeechStart,SpeechChunk,SpeechEnd" {
				t.Fatalf("frames = %s", got)
			}
			if v.spoken() != "partialfine" {
				t.Fatalf("spoken %q", v.spoken())
			}
			if n := count[*wire.ErrorFrame](v.frames()); n != 0 {
				t.Fatal("a turn error must not reach the wire")
			}
		})
	}
}

func TestHookErrorsOutsideTurnsAreLoggedNotFatal(t *testing.T) {
	v := newVoq(t)
	v.open(&fnBrain{
		onRTVI:     func(context.Context, *Session, RTVIMessage) error { panic("rtvi") },
		onFinalize: func(context.Context, *Session, Finalize) error { return errors.New("finalize") },
		onError:    func(context.Context, *Session, Error) error { panic("error") },
		onMessage:  func(_ context.Context, _ *Session, _ UserMessage, out Speaker) error { return say(out, "alive") },
	})
	v.send(&wire.RTVIFrame{Type: wire.RTVITypeClientMessage})
	v.send(&wire.FinalizeFrame{SpeechID: 1})
	v.send(&wire.ErrorFrame{Code: wire.ErrorCodeOverload, Message: "x"})
	v.says("still")
	v.until("the reply", func() bool { return has[*wire.SpeechEndFrame](v.log) })
}

func TestOnErrorGetsVoqalizesSignal(t *testing.T) {
	got := make(chan Error, 1)
	v := newVoq(t)
	v.open(&fnBrain{onError: func(_ context.Context, _ *Session, e Error) error { got <- e; return nil }})
	v.send(&wire.ErrorFrame{Code: wire.ErrorCodeOverload, Message: "dropped", Fatal: false})
	if e := <-got; e.Code != wire.ErrorCodeOverload || e.Message != "dropped" || e.Fatal {
		t.Fatalf("OnError got %+v", e)
	}
}

// ─── Session: identity, init, capabilities, RTVI ──────────────────────────────

func TestSessionAccessors(t *testing.T) {
	got := make(chan *Session, 1)
	v := newVoq(t)
	v.serve(&fnBrain{onStart: func(_ context.Context, s *Session) error { got <- s; return nil }}, RunOptions{})
	v.send(&wire.SessionStartFrame{
		SessionID: "sess-9", TurnID: 1, WireVersion: wire.WireVersion,
		Init: wire.JSON(`{"user": "u1"}`),
		Capabilities: []wire.Capability{
			wire.CapabilityTurnSteps, wire.CapabilitySpeechCancel, wire.CapabilityTurnSteps,
		},
	})
	s := <-got
	if s.ID() != "sess-9" || s.AgentID() != "" || string(s.Init()) != `{"user": "u1"}` {
		t.Fatalf("id=%q agent=%q init=%s", s.ID(), s.AgentID(), s.Init())
	}
	if caps := s.Capabilities(); len(caps) != 2 || caps[0] != wire.CapabilitySpeechCancel || caps[1] != wire.CapabilityTurnSteps {
		t.Fatalf("capabilities = %v, want sorted and deduplicated", caps)
	}
	if !s.CanCancelSpeech() || !s.CanReportSteps() || s.CanConfigureStrings() || s.CanLate() || s.CanRedial() {
		t.Fatal("Can* do not match the advertised capabilities")
	}
	s.Capabilities()[0] = "mutated"
	if s.Capabilities()[0] != wire.CapabilitySpeechCancel {
		t.Fatal("Capabilities must return a copy")
	}
}

func TestInitDefaultsToAnEmptyObject(t *testing.T) {
	got := make(chan *Session, 1)
	v := newVoq(t)
	v.serve(&fnBrain{onStart: func(_ context.Context, s *Session) error { got <- s; return nil }}, RunOptions{})
	v.send(&wire.SessionStartFrame{SessionID: "s", TurnID: 1, WireVersion: wire.WireVersion})
	if s := <-got; string(s.Init()) != "{}" || len(s.Capabilities()) != 0 || s.CanCancelSpeech() {
		t.Fatalf("init=%s caps=%v", s.Init(), s.Capabilities())
	}
}

func TestSendRTVIIsAnnotatedWithTheTurnItIsCalledFrom(t *testing.T) {
	v := newVoq(t)
	v.open(&fnBrain{
		onStart: func(_ context.Context, s *Session) error {
			return s.SendRTVI(wire.RTVITypeServerMessage, wire.JSON(`"from start"`), nil)
		},
		onMessage: func(_ context.Context, s *Session, _ UserMessage, _ Speaker) error {
			id := "q1"
			return s.SendRTVI(wire.RTVITypeServerResponse, wire.JSON(`{"ok": true}`), &id)
		},
	})
	turn := v.says("x")
	v.until("two RTVI", func() bool { return count[*wire.RTVIFrame](v.log) == 2 })
	fs := v.frames()
	start, inTurn := fs[0].(*wire.RTVIFrame), fs[1].(*wire.RTVIFrame)
	if start.TurnID != nil || start.Type != wire.RTVITypeServerMessage || string(start.Data) != `"from start"` {
		t.Fatalf("outside a turn: %+v", start)
	}
	if inTurn.TurnID == nil || *inTurn.TurnID != turn || inTurn.ID == nil || *inTurn.ID != "q1" {
		t.Fatalf("inside turn %d: %+v", turn, inTurn)
	}
}

func TestSendRTVIRefusesWhatTheAppOriginates(t *testing.T) {
	got := make(chan error, 2)
	v := newVoq(t)
	v.open(&fnBrain{onStart: func(_ context.Context, s *Session) error {
		got <- s.SendRTVI(wire.RTVITypeClientMessage, nil, nil)
		got <- s.SendRTVI(wire.RTVITypeUIJobGroup, nil, nil)
		return nil
	}})
	var we *WireError
	if err := <-got; !errors.As(err, &we) || err.Error() != "a brain may not send RTVI 'client-message': the app originates it. "+
		"Sendable types are ['error-response', 'server-message', 'server-response', 'ui-command', 'ui-job-group']." {
		t.Fatalf("SendRTVI(client-message) = %v", err)
	}
	if err := <-got; err != nil {
		t.Fatal(err)
	}
	v.until("the one allowed message", func() bool { return count[*wire.RTVIFrame](v.log) == 1 })
	if f := v.frames()[0].(*wire.RTVIFrame); f.Data != nil {
		t.Fatalf("nil data must go as None, got %s", f.Data)
	}
}

// captureIdentityLogs sends the default logger, through NewLogHandler's JSON
// lines, to a buffer for the rest of the test: what a brain that installs
// the handler sees, session_id and agent_id included.
func captureIdentityLogs(t *testing.T) *syncBuffer {
	t.Helper()
	buf := &syncBuffer{}
	prev := slog.Default()
	slog.SetDefault(slog.New(NewLogHandler(buf, LogOptions{JSON: true, Level: slog.LevelDebug})))
	t.Cleanup(func() { slog.SetDefault(prev) })
	return buf
}

// logLine returns the JSON line whose message starts with prefix, decoded.
func logLine(t *testing.T, logs *syncBuffer, prefix string) map[string]any {
	t.Helper()
	for _, line := range strings.Split(strings.TrimSpace(logs.String()), "\n") {
		var m map[string]any
		if err := json.Unmarshal([]byte(line), &m); err != nil {
			continue
		}
		if msg, _ := m["message"].(string); strings.HasPrefix(msg, prefix) {
			return m
		}
	}
	t.Fatalf("no line %q in\n%s", prefix, logs)
	return nil
}
