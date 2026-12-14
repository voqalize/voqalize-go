package voqalize

// The harness the root package's tests drive a brain through: a fake Voqalize
// on the far end of an in-memory runner.FrameConn, served by the real runner
// and the real brain adapter (RunSession's own code path, with the token check
// and the codec swapped for fakes), timed by a fake clock. It plays Voqalize
// the way Python's conformance driver does: it records every brain → Voqalize
// frame, tracks units per turn, finalizes on demand, and honours a
// SpeechCancel by cutting (driver._cut).

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"runtime"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/voqalize/voqalize-go/internal/clock"
	"github.com/voqalize/voqalize-go/internal/runner"
	"github.com/voqalize/voqalize-go/wire"
)

// failsafe bounds every wait so a broken test fails instead of hanging. It is
// a deadline, never a sleep: each wait returns the moment its condition holds.
const failsafe = 5 * time.Second

func TestMain(m *testing.M) {
	if os.Getenv("VOQALIZE_TEST_LOG") == "" {
		slog.SetDefault(slog.New(slog.NewTextHandler(io.Discard, nil)))
	}
	os.Exit(m.Run())
}

// unit is one speech unit as Voqalize saw it (the driver's SpeechObs).
type unit struct {
	id        uint64
	turn      uint64
	texts     []string
	ended     bool
	cancelled bool
}

func (u *unit) text() string { return strings.Join(u.texts, "") }

// voq is the fake Voqalize: a runner.FrameConn whose far end is the test.
type voq struct {
	t      *testing.T
	clk    *clock.Fake
	in     chan wire.Frame // Voqalize → brain
	closed chan struct{}
	close1 sync.Once

	mu        sync.Mutex
	log       []wire.Frame // brain → Voqalize, in arrival order
	units     map[uint64]*unit
	turnUnits map[uint64][]uint64
	finalized map[uint64]bool
	caps      []wire.Capability // what it honours (SpeechCancel)
	// heardOnCancel is what a cut unit was heard as (driver.heard_on_cancel).
	heardOnCancel func(*unit) string
	changed       chan struct{}
	turnSeq       uint64
	// answer is how it answers a configure request: nil (the default) accepts
	// every one; an answer of nil withholds it (driver.withhold).
	answer func(*wire.ConfigureFrame) *wire.ResponseFrame
}

func newVoq(t *testing.T) *voq {
	return &voq{
		t:             t,
		clk:           clock.NewFake(time.Unix(0, 0)),
		in:            make(chan wire.Frame, 4096),
		closed:        make(chan struct{}),
		units:         map[uint64]*unit{},
		turnUnits:     map[uint64][]uint64{},
		finalized:     map[uint64]bool{},
		caps:          allCaps(),
		heardOnCancel: func(u *unit) string { return u.text() },
		changed:       make(chan struct{}),
		turnSeq:       1, // SessionStart is turn 1
	}
}

func allCaps() []wire.Capability {
	return []wire.Capability{
		wire.CapabilitySpeechCancel, wire.CapabilityStringConfig, wire.CapabilityTurnSteps,
		wire.CapabilityRedial, wire.CapabilityLate,
	}
}

// ─── runner.FrameConn ─────────────────────────────────────────────────────────

func (v *voq) Recv(ctx context.Context) (wire.Frame, error) {
	select {
	case f := <-v.in:
		return f, nil
	case <-v.closed:
		return nil, errors.New("socket closed")
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

func (v *voq) Send(_ context.Context, f wire.Frame) error {
	v.mu.Lock()
	defer v.mu.Unlock()
	v.log = append(v.log, f)
	v.route(f)
	close(v.changed)
	v.changed = make(chan struct{})
	return nil
}

func (v *voq) route(f wire.Frame) {
	switch f := f.(type) {
	case *wire.SpeechStartFrame:
		v.units[f.SpeechID] = &unit{id: f.SpeechID, turn: f.TurnID}
		v.turnUnits[f.TurnID] = append(v.turnUnits[f.TurnID], f.SpeechID)
	case *wire.SpeechChunkFrame:
		if u := v.units[f.SpeechID]; u != nil && !u.cancelled {
			u.texts = append(u.texts, f.Text)
		}
	case *wire.SpeechEndFrame:
		if u := v.units[f.SpeechID]; u != nil && !u.cancelled {
			u.ended = true
		}
	case *wire.SpeechCancelFrame:
		if slices.Contains(v.caps, wire.CapabilitySpeechCancel) {
			v.cut(f.SpeechID)
		}
	case *wire.ConfigureFrame:
		resp := &wire.ResponseFrame{RequestID: f.RequestID, Accepted: true}
		if v.answer != nil {
			resp = v.answer(f)
		}
		if resp != nil {
			v.in <- resp
		}
	}
}

// cut honours one SpeechCancel as Voqalize does (driver._cut): earlier ended
// units of the turn are finalized first through heardOnCancel, the cut unit
// through heardOnCancel, and every later unit of the turn finalized empty.
func (v *voq) cut(id uint64) {
	u := v.units[id]
	if u == nil {
		v.in <- &wire.ErrorFrame{Code: wire.ErrorCodeProtocol, Message: fmt.Sprintf(
			"SpeechCancel names speech %d, which this session never opened", id)}
		return
	}
	if u.cancelled || v.finalized[id] {
		return
	}
	u.cancelled, u.ended = true, true
	ids := v.turnUnits[u.turn]
	i := slices.Index(ids, id)
	for _, e := range ids[:i] {
		if eu := v.units[e]; eu.ended && !v.finalized[e] {
			v.in <- &wire.FinalizeFrame{SpeechID: e, HeardText: v.heardOnCancel(eu)}
			v.finalized[e] = true
		}
	}
	v.in <- &wire.FinalizeFrame{SpeechID: id, HeardText: v.heardOnCancel(u)}
	v.finalized[id] = true
	for _, l := range ids[i+1:] {
		if v.finalized[l] {
			continue
		}
		lu := v.units[l]
		lu.cancelled, lu.ended = true, true
		v.in <- &wire.FinalizeFrame{SpeechID: l, HeardText: ""}
		v.finalized[l] = true
	}
}

// ─── Driving ──────────────────────────────────────────────────────────────────

// channel is the Channel RunSession is handed; the test codec unwraps it.
type channel struct{ v *voq }

func (channel) Send(context.Context, []byte) error   { panic("unused: the test codec is frame-level") }
func (channel) Recv(context.Context) ([]byte, error) { panic("unused: the test codec is frame-level") }

// testHost is RunSession's code path with the token check and the codec
// swapped for fakes, on the voq's fake clock.
func (v *voq) host(verify func(token, sid string, keys []string) (map[string]any, error)) *host {
	if verify == nil {
		verify = func(string, string, []string) (map[string]any, error) {
			panic("verify called for an unverified session")
		}
	}
	return &host{
		verify:            verify,
		codec:             func(b runner.ByteConn) runner.FrameConn { return b.(channel).v },
		clock:             v.clk,
		warnNoExpectAgent: func() {},
	}
}

// serve runs brain for one session and returns RunSession's result channel.
func (v *voq) serve(brain Brain, opts RunOptions) <-chan error {
	return v.serveWith(v.host(nil), func(context.Context, Identity) (Brain, error) { return brain, nil }, opts)
}

func (v *voq) serveWith(h *host, newBrain BrainFactory, opts RunOptions) <-chan error {
	if opts.SessionID == "" {
		opts.SessionID = "s"
	}
	if opts.PublicKeys == nil && opts.Token == "" && !opts.AllowUnverified {
		opts.AllowUnverified = true
	}
	errc := make(chan error, 1)
	ended := make(chan struct{})
	go func() {
		errc <- h.run(context.Background(), channel{v}, newBrain, opts)
		close(ended)
	}()
	v.t.Cleanup(func() {
		v.close1.Do(func() { close(v.closed) })
		select {
		case <-ended:
		case <-time.After(failsafe):
			v.t.Error("the session did not end after the socket closed")
		}
	})
	return errc
}

// open serves brain and sends SessionStart (turn 1) with every capability.
func (v *voq) open(brain Brain) <-chan error {
	errc := v.serve(brain, RunOptions{})
	v.start()
	return errc
}

func (v *voq) start() {
	v.mu.Lock()
	caps := append([]wire.Capability(nil), v.caps...)
	v.mu.Unlock()
	v.send(&wire.SessionStartFrame{SessionID: "s", TurnID: 1, WireVersion: wire.WireVersion, Capabilities: caps})
}

func (v *voq) send(f wire.Frame) { v.in <- f }

// says sends a user message on the next turn and returns its turn id.
func (v *voq) says(text string) uint64 {
	v.mu.Lock()
	v.turnSeq++
	turn := v.turnSeq
	v.mu.Unlock()
	v.send(&wire.UserMessageFrame{TurnID: turn, Text: text})
	return turn
}

// until waits for pred over the voq's state (called with v.mu held).
func (v *voq) until(what string, pred func() bool) {
	v.t.Helper()
	deadline := time.NewTimer(failsafe)
	defer deadline.Stop()
	for {
		v.mu.Lock()
		ok := pred()
		changed := v.changed
		v.mu.Unlock()
		if ok {
			return
		}
		select {
		case <-changed:
		case <-deadline.C:
			v.t.Fatalf("timed out waiting for %s; log: %s", what, v.names())
		}
	}
}

// finalizeEnded finalizes every ended unit not finalized yet, heard in full
// (driver._finalize_completed).
func (v *voq) finalizeEnded() {
	v.mu.Lock()
	defer v.mu.Unlock()
	ids := make([]uint64, 0, len(v.units))
	for id := range v.units {
		ids = append(ids, id)
	}
	slices.Sort(ids)
	for _, id := range ids {
		if u := v.units[id]; u.ended && !v.finalized[id] {
			v.in <- &wire.FinalizeFrame{SpeechID: id, HeardText: u.text()}
			v.finalized[id] = true
		}
	}
}

// frames returns a copy of the log.
func (v *voq) frames() []wire.Frame {
	v.mu.Lock()
	defer v.mu.Unlock()
	return append([]wire.Frame(nil), v.log...)
}

func (v *voq) names() string {
	v.mu.Lock()
	defer v.mu.Unlock()
	return frameNames(v.log)
}

func frameNames(fs []wire.Frame) string {
	out := make([]string, len(fs))
	for i, f := range fs {
		out[i] = strings.TrimSuffix(strings.TrimPrefix(fmt.Sprintf("%T", f), "*wire."), "Frame")
	}
	return strings.Join(out, ",")
}

// spoken is every chunk's text, in order.
func (v *voq) spoken() string {
	var b strings.Builder
	for _, f := range v.frames() {
		if c, ok := f.(*wire.SpeechChunkFrame); ok {
			b.WriteString(c.Text)
		}
	}
	return b.String()
}

// turnUnitsOf returns copies of a turn's units.
func (v *voq) turnUnitsOf(turn uint64) []unit {
	v.mu.Lock()
	defer v.mu.Unlock()
	var out []unit
	for _, id := range v.turnUnits[turn] {
		u := *v.units[id]
		u.texts = append([]string(nil), u.texts...)
		out = append(out, u)
	}
	return out
}

// framesFor returns the frames of type T naming speechID.
func framesFor[T wire.Frame](v *voq, speechID uint64) []T {
	var out []T
	for _, f := range v.frames() {
		if x, ok := f.(T); ok && speechIDOf(f) == speechID {
			out = append(out, x)
		}
	}
	return out
}

func speechIDOf(f wire.Frame) uint64 {
	switch f := f.(type) {
	case *wire.SpeechStartFrame:
		return f.SpeechID
	case *wire.SpeechChunkFrame:
		return f.SpeechID
	case *wire.SpeechEndFrame:
		return f.SpeechID
	case *wire.SpeechCancelFrame:
		return f.SpeechID
	}
	return 0
}

func count[T wire.Frame](fs []wire.Frame) int {
	n := 0
	for _, f := range fs {
		if _, ok := f.(T); ok {
			n++
		}
	}
	return n
}

// has reports whether the log holds a frame of type T (v.mu held).
func has[T wire.Frame](log []wire.Frame) bool { return count[T](log) > 0 }

// awaitTimer waits until the fake clock has a timer pending (the code under
// test started its wait), without sleeping.
func (v *voq) awaitTimer() {
	v.t.Helper()
	deadline := time.Now().Add(failsafe)
	for v.clk.Pending() == 0 {
		if time.Now().After(deadline) {
			v.t.Fatal("no timer was started")
		}
		runtime.Gosched()
	}
}

// ─── Brains ───────────────────────────────────────────────────────────────────

// fnBrain implements every hook through optional function fields; a nil field
// behaves as the hook's Python default.
type fnBrain struct {
	onMessage  func(ctx context.Context, s *Session, msg UserMessage, out Speaker) error
	greet      func(ctx context.Context, s *Session) (string, error)
	onIdle     func(ctx context.Context, s *Session, idle UserIdle, out Speaker) error
	onRTVI     func(ctx context.Context, s *Session, msg RTVIMessage) error
	onFinalize func(ctx context.Context, s *Session, fin Finalize) error
	onError    func(ctx context.Context, s *Session, e Error) error
	onStart    func(ctx context.Context, s *Session) error
	onEnd      func(ctx context.Context, s *Session) error
}

func (b *fnBrain) OnUserMessage(ctx context.Context, s *Session, msg UserMessage, out Speaker) error {
	if b.onMessage == nil {
		return nil
	}
	return b.onMessage(ctx, s, msg, out)
}

func (b *fnBrain) Greet(ctx context.Context, s *Session) (string, error) {
	if b.greet == nil {
		return "", nil
	}
	return b.greet(ctx, s)
}

func (b *fnBrain) OnUserIdle(ctx context.Context, s *Session, idle UserIdle, out Speaker) error {
	if b.onIdle == nil {
		return nil
	}
	return b.onIdle(ctx, s, idle, out)
}

func (b *fnBrain) OnRTVI(ctx context.Context, s *Session, msg RTVIMessage) error {
	if b.onRTVI == nil {
		return nil
	}
	return b.onRTVI(ctx, s, msg)
}

func (b *fnBrain) OnFinalize(ctx context.Context, s *Session, fin Finalize) error {
	if b.onFinalize == nil {
		return nil
	}
	return b.onFinalize(ctx, s, fin)
}

func (b *fnBrain) OnError(ctx context.Context, s *Session, e Error) error {
	if b.onError == nil {
		return nil
	}
	return b.onError(ctx, s, e)
}

func (b *fnBrain) OnSessionStart(ctx context.Context, s *Session) error {
	if b.onStart == nil {
		return nil
	}
	return b.onStart(ctx, s)
}

func (b *fnBrain) OnSessionEnd(ctx context.Context, s *Session) error {
	if b.onEnd == nil {
		return nil
	}
	return b.onEnd(ctx, s)
}

// say speaks text as one unit.
func say(out Speaker, text string) error {
	if _, err := out.Start(); err != nil {
		return err
	}
	if err := out.Chunk(text); err != nil {
		return err
	}
	return out.End()
}

// echo is the brain that greets and echoes every message as one unit.
func echo(greeting string) *fnBrain {
	return &fnBrain{
		greet: func(context.Context, *Session) (string, error) { return greeting, nil },
		onMessage: func(_ context.Context, _ *Session, msg UserMessage, out Speaker) error {
			return say(out, "echo: "+msg.Text)
		},
	}
}

// plainBrain has only the required hook.
type plainBrain struct{}

func (plainBrain) OnUserMessage(_ context.Context, _ *Session, _ UserMessage, out Speaker) error {
	return say(out, "plain")
}

// jsonReady skips a test while wire.NewJSON / internal/pyjson are stubs.
func jsonReady(t *testing.T) {
	t.Helper()
	defer func() {
		if p := recover(); p != nil {
			t.Skipf("wire.NewJSON not implemented yet (%v); enabled after merge", p)
		}
	}()
	_, _ = wire.NewJSON(map[string]int{"a": 1})
}
