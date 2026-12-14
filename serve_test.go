package voqalize

// Ports of the Python SDK's tests/cortex/ (CortexAgent over the multiplexed
// wire) and the agent-side tests of tests/e2e_cortex/ and
// tests/wire/test_wire_auth_rejected.py (test_agent_run_surfaces_the_rejection).
//
// Python's FakeCortex relays between a pygato leg (one Wire per session) and
// the agent leg. Here the fake Cortex is the agent leg's far end only: the
// test speaks [16-byte session id][Envelope] to the agent directly, which is
// everything the relay does to the agent leg. Waits run on a fake clock and
// on change notifications, never sleeps.

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"runtime"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/coder/websocket"

	"github.com/voqalize/voqalize-go/internal/clock"
	"github.com/voqalize/voqalize-go/internal/runner"
	"github.com/voqalize/voqalize-go/wire"
)

// ─── Observation ──────────────────────────────────────────────────────────────

// board is what a test observes, shared by the fake Cortex and the
// adapters: every change wakes the waiters.
type board struct {
	t       *testing.T
	mu      sync.Mutex
	changed chan struct{}
	notes   []string
}

func newBoard(t *testing.T) *board { return &board{t: t, changed: make(chan struct{})} }

// bump records a change (b.mu held).
func (b *board) bumpLocked() {
	close(b.changed)
	b.changed = make(chan struct{})
}

func (b *board) note(s string) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.notes = append(b.notes, s)
	b.bumpLocked()
}

func (b *board) has(s string) bool { return slices.Contains(b.notes, s) }

// until waits for pred (called with b.mu held).
func (b *board) until(what string, pred func() bool) {
	b.t.Helper()
	deadline := time.NewTimer(failsafe)
	defer deadline.Stop()
	for {
		b.mu.Lock()
		ok, ch := pred(), b.changed
		notes := strings.Join(b.notes, " ")
		b.mu.Unlock()
		if ok {
			return
		}
		select {
		case <-ch:
		case <-deadline.C:
			b.t.Fatalf("timed out waiting for %s; notes: %s", what, notes)
		}
	}
}

// eventually waits for cond, which no notification covers (the agent's
// session map), yielding between checks; never a sleep.
func eventually(t *testing.T, what string, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(failsafe)
	for !cond() {
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for %s", what)
		}
		runtime.Gosched()
	}
}

// ─── The fake Cortex (agent leg) ──────────────────────────────────────────────

type fakeCortex struct {
	b      *board
	srv    *httptest.Server
	url    string
	reject int // when non-zero, refuse every upgrade with this status

	// guarded by b.mu
	legs    []*agentLeg
	headers []http.Header
	frames  map[[16]byte][]wire.Frame // agent → Cortex, per session, every leg
}

type agentLeg struct {
	ws   *websocket.Conn
	done chan struct{} // the leg's socket ended
}

func newFakeCortex(t *testing.T, b *board) *fakeCortex {
	fc := &fakeCortex{b: b, frames: map[[16]byte][]wire.Frame{}}
	fc.srv = httptest.NewServer(http.HandlerFunc(fc.serve))
	t.Cleanup(fc.srv.Close)
	fc.url = "ws" + strings.TrimPrefix(fc.srv.URL, "http") + "/agent"
	return fc
}

func (fc *fakeCortex) serve(w http.ResponseWriter, r *http.Request) {
	fc.b.mu.Lock()
	fc.headers = append(fc.headers, r.Header.Clone())
	reject := fc.reject
	fc.b.bumpLocked()
	fc.b.mu.Unlock()
	if reject != 0 {
		http.Error(w, "no", reject)
		return
	}
	ws, err := websocket.Accept(w, r, nil)
	if err != nil {
		return
	}
	leg := &agentLeg{ws: ws, done: make(chan struct{})}
	fc.b.mu.Lock()
	fc.legs = append(fc.legs, leg)
	fc.b.bumpLocked()
	fc.b.mu.Unlock()
	defer close(leg.done)
	var ser wire.WireSerializer
	for {
		_, msg, err := ws.Read(context.Background())
		if err != nil {
			return
		}
		if len(msg) < 16 {
			fc.b.t.Errorf("short message from the agent: %q", msg)
			continue
		}
		f, err := ser.Deserialize(msg[16:])
		if err != nil {
			fc.b.t.Errorf("agent sent undecodable payload: %v", err)
			continue
		}
		var sid [16]byte
		copy(sid[:], msg[:16])
		fc.b.mu.Lock()
		fc.frames[sid] = append(fc.frames[sid], f)
		fc.b.bumpLocked()
		fc.b.mu.Unlock()
	}
}

// leg waits for the n-th agent connection (from 1).
func (fc *fakeCortex) leg(n int) *agentLeg {
	fc.b.t.Helper()
	var leg *agentLeg
	fc.b.until(fmt.Sprintf("agent connection #%d", n), func() bool {
		if len(fc.legs) >= n {
			leg = fc.legs[n-1]
			return true
		}
		return false
	})
	return leg
}

// send writes f for session sid on the current (last) agent leg.
func (fc *fakeCortex) send(sid [16]byte, f wire.Frame) {
	fc.b.t.Helper()
	fc.b.mu.Lock()
	leg := fc.legs[len(fc.legs)-1]
	fc.b.mu.Unlock()
	var ser wire.WireSerializer
	payload, err := ser.Serialize(f)
	if err != nil {
		fc.b.t.Fatal(err)
	}
	if err := leg.ws.Write(context.Background(), websocket.MessageBinary, append(sid[:], payload...)); err != nil {
		fc.b.t.Fatalf("send to agent: %v", err)
	}
}

// sent returns what the agent sent for sid so far (b.mu held).
func (fc *fakeCortex) sentLocked(sid [16]byte) []wire.Frame { return fc.frames[sid] }

// kill closes the agent's current leg with code.
func (fc *fakeCortex) kill(code websocket.StatusCode) {
	fc.b.mu.Lock()
	leg := fc.legs[len(fc.legs)-1]
	fc.b.mu.Unlock()
	_ = leg.ws.Close(code, "")
	<-leg.done
}

// sidOf is a test session id's 16 bytes.
func sidOf(name string) [16]byte {
	var b [16]byte
	copy(b[:], "sid:"+name)
	return b
}

// ─── The agent under test ─────────────────────────────────────────────────────

type agentRun struct {
	a      *cortexAgent
	cancel context.CancelFunc
	done   chan error
}

// startAgent runs a cortexAgent against fc with newSession, on a fake clock.
func startAgent(t *testing.T, fc *fakeCortex, newSession func(context.Context) (runner.Factory, error), bulkMax int) *agentRun {
	t.Helper()
	return startAgentWith(t, fc, newSession, bulkMax, nil)
}

// startAgentWith is startAgent with setup applied to the agent before it runs.
func startAgentWith(t *testing.T, fc *fakeCortex, newSession func(context.Context) (runner.Factory, error), bulkMax int, setup func(*cortexAgent)) *agentRun {
	t.Helper()
	a := &cortexAgent{
		opts:       ServeOptions{APIKey: "sk_test", Version: "1.0.0", CortexURL: fc.url},
		clock:      clock.NewFake(time.Unix(0, 0)),
		rand:       func() float64 { return 0.5 },
		bulkMax:    bulkMax,
		newSession: newSession,
	}
	if setup != nil {
		setup(a)
	}
	ctx, cancel := context.WithCancel(context.Background())
	run := &agentRun{a: a, cancel: cancel, done: make(chan error, 1)}
	go func() { run.done <- a.run(ctx) }()
	t.Cleanup(func() {
		cancel()
		select {
		case <-run.done:
		case <-time.After(failsafe):
			t.Error("the agent did not stop")
		}
	})
	return run
}

// result waits for run to return.
func (r *agentRun) result(t *testing.T) error {
	t.Helper()
	select {
	case err := <-r.done:
		r.done <- err // keep it for Cleanup
		return err
	case <-time.After(failsafe):
		t.Fatal("the agent did not return")
		return nil
	}
}

func (r *agentRun) sessionCount() int {
	r.a.mu.Lock()
	defer r.a.mu.Unlock()
	return len(r.a.sessions)
}

// recAdapter is a runner.Adapter that notes what it saw on the board
// (Python's RecordingAdapter); onFrame runs after the note.
type recAdapter struct {
	b       *board
	id      int
	em      runner.Emitter
	onFrame func(ctx context.Context, f wire.Frame, a *recAdapter)
	onClose func(a *recAdapter)
}

func (a *recAdapter) HandleFrame(ctx context.Context, f wire.Frame) {
	switch f := f.(type) {
	case *wire.SessionStartFrame:
		a.b.note(fmt.Sprintf("#%d:start:%s:%s", a.id, f.SessionID, f.Init))
	case *wire.UserMessageFrame:
		a.b.note(fmt.Sprintf("#%d:msg:%s", a.id, f.Text))
	case *wire.ErrorFrame:
		a.b.note(fmt.Sprintf("#%d:error:fatal=%v:%s", a.id, f.Fatal, f.Message))
	default:
		a.b.note(fmt.Sprintf("#%d:%s", a.id, frameName(f)))
	}
	if a.onFrame != nil {
		a.onFrame(ctx, f, a)
	}
}

func (a *recAdapter) SettleResponse(f *wire.ResponseFrame) {
	a.b.note(fmt.Sprintf("#%d:response", a.id))
}

func (a *recAdapter) Close(context.Context) {
	if a.onClose != nil {
		a.onClose(a)
	}
	a.b.note(fmt.Sprintf("#%d:closed", a.id))
}

// recSessions builds a recAdapter per session, numbered from 1.
func recSessions(b *board, onFrame func(ctx context.Context, f wire.Frame, a *recAdapter)) func(context.Context) (runner.Factory, error) {
	var mu sync.Mutex
	n := 0
	return func(context.Context) (runner.Factory, error) {
		mu.Lock()
		n++
		id := n
		mu.Unlock()
		return func(em runner.Emitter) runner.Adapter {
			return &recAdapter{b: b, id: id, em: em, onFrame: onFrame}
		}, nil
	}
}

func countNotes(b *board, prefix string) int {
	n := 0
	for _, s := range b.notes {
		if strings.HasPrefix(s, prefix) {
			n++
		}
	}
	return n
}

// ─── Tests ────────────────────────────────────────────────────────────────────

// test_agent_endframe_teardown: End reaches the adapter, the session is
// torn down and leaves the map, and a new SessionStart for the same id gets a
// fresh adapter.
func TestServeEndFrameTearsDownSessionCleanly(t *testing.T) {
	b := newBoard(t)
	fc := newFakeCortex(t, b)
	run := startAgent(t, fc, recSessions(b, nil), 0)
	fc.leg(1)
	s1 := sidOf("s1")
	fc.send(s1, &wire.SessionStartFrame{TurnID: 1, SessionID: "s1", WireVersion: wire.WireVersion})
	fc.send(s1, &wire.UserMessageFrame{TurnID: 2, Text: "hi"})
	b.until("the message", func() bool { return b.has("#1:msg:hi") })
	fc.send(s1, &wire.EndFrame{})
	b.until("End, then close", func() bool { return b.has("#1:EndFrame") && b.has("#1:closed") })
	eventually(t, "the session map empties", func() bool { return run.sessionCount() == 0 })

	fc.send(s1, &wire.SessionStartFrame{TurnID: 1, SessionID: "s1", WireVersion: wire.WireVersion})
	b.until("a fresh adapter", func() bool { return countNotes(b, "#2:start:s1") == 1 })
}

// test_agent_factory_crash_surfaces: a factory error ends Serve with it.
func TestServeFactoryCrashRaisesOutOfRun(t *testing.T) {
	b := newBoard(t)
	fc := newFakeCortex(t, b)
	boom := errors.New("factory blew up")
	run := startAgent(t, fc, func(context.Context) (runner.Factory, error) { return nil, boom }, 0)
	fc.leg(1)
	fc.send(sidOf("s1"), &wire.SessionStartFrame{SessionID: "s1", WireVersion: wire.WireVersion})
	if err := run.result(t); !errors.Is(err, boom) {
		t.Fatalf("run = %v, want the factory's error", err)
	}
}

// And through Serve: a BrainFactory error, or a nil Brain.
func TestServeBrainFactoryError(t *testing.T) {
	boom := errors.New("no brain")
	for name, newBrain := range map[string]BrainFactory{
		"error": func(context.Context, Identity) (Brain, error) { return nil, boom },
		"nil":   func(context.Context, Identity) (Brain, error) { return nil, nil },
	} {
		t.Run(name, func(t *testing.T) {
			b := newBoard(t)
			fc := newFakeCortex(t, b)
			run := startAgent(t, fc, brainSessions(newBrain, clock.NewFake(time.Unix(0, 0))), 0)
			fc.leg(1)
			fc.send(sidOf("s1"), &wire.SessionStartFrame{SessionID: "s1", WireVersion: wire.WireVersion})
			err := run.result(t)
			if name == "error" && !errors.Is(err, boom) || name == "nil" && (err == nil || !strings.Contains(err.Error(), "nil Brain")) {
				t.Fatalf("run = %v", err)
			}
		})
	}
}

// test_agent_interruption_preempts_worker: an Interruption over the turn
// cancels the brain's in-flight turn.
func TestServeInterruptionCancelsInFlightTurn(t *testing.T) {
	b := newBoard(t)
	fc := newFakeCortex(t, b)
	blocking := func(context.Context, Identity) (Brain, error) {
		return &fnBrain{onMessage: func(ctx context.Context, _ *Session, msg UserMessage, _ Speaker) error {
			b.note("start:" + msg.Text)
			<-ctx.Done()
			b.note("cancelled:" + msg.Text)
			return ctx.Err()
		}}, nil
	}
	startAgent(t, fc, brainSessions(blocking, clock.NewFake(time.Unix(0, 0))), 0)
	fc.leg(1)
	s1 := sidOf("s1")
	fc.send(s1, &wire.SessionStartFrame{TurnID: 1, SessionID: "s1", WireVersion: wire.WireVersion})
	fc.send(s1, &wire.UserMessageFrame{TurnID: 2, Text: "hi"})
	b.until("the turn", func() bool { return b.has("start:hi") })
	fc.send(s1, &wire.InterruptionFrame{ThroughTurn: 2})
	b.until("the turn cancelled", func() bool { return b.has("cancelled:hi") })
}

// test_agent_priority_lane: under a backlog of slow turns, one Interruption
// cancels the in-flight turn before any finishes.
func TestServeInterruptionPreemptsBacklog(t *testing.T) {
	b := newBoard(t)
	fc := newFakeCortex(t, b)
	release := make(chan struct{})
	defer close(release)
	slow := func(context.Context, Identity) (Brain, error) {
		return &fnBrain{onMessage: func(ctx context.Context, _ *Session, msg UserMessage, _ Speaker) error {
			b.note("start:" + msg.Text)
			select {
			case <-release:
				b.note("done:" + msg.Text)
				return nil
			case <-ctx.Done():
				b.note("cancelled:" + msg.Text)
				return ctx.Err()
			}
		}}, nil
	}
	startAgent(t, fc, brainSessions(slow, clock.NewFake(time.Unix(0, 0))), 0)
	fc.leg(1)
	s1 := sidOf("s1")
	fc.send(s1, &wire.SessionStartFrame{TurnID: 1, SessionID: "s1", WireVersion: wire.WireVersion})
	for i := range 16 {
		fc.send(s1, &wire.UserMessageFrame{TurnID: uint64(2 + i), Text: fmt.Sprintf("hi-%d", i)})
	}
	b.until("the first turn", func() bool { return b.has("start:hi-0") })
	fc.send(s1, &wire.InterruptionFrame{ThroughTurn: 17})
	b.until("the first turn cancelled", func() bool { return b.has("cancelled:hi-0") })
	b.mu.Lock()
	defer b.mu.Unlock()
	if n := countNotes(b, "done:"); n != 0 {
		t.Fatalf("%d turns finished before the interruption: %v", n, b.notes)
	}
}

// test_agent_outbound_drop: an adapter that floods the outbound lane gets
// one (at most two) non-fatal overload ErrorFrames; the session lives.
func TestServeOutboundOverflowDeliversErrorFrame(t *testing.T) {
	b := newBoard(t)
	fc := newFakeCortex(t, b)
	flood := func(_ context.Context, f wire.Frame, a *recAdapter) {
		if _, ok := f.(*wire.UserMessageFrame); ok {
			for i := range 64 {
				a.em.Send(&wire.SpeechChunkFrame{SpeechID: 1, Text: fmt.Sprintf("chunk-%d", i)})
			}
		}
	}
	startAgent(t, fc, recSessions(b, flood), 4)
	fc.leg(1)
	s1 := sidOf("s1")
	fc.send(s1, &wire.SessionStartFrame{TurnID: 1, SessionID: "s1", WireVersion: wire.WireVersion})
	fc.send(s1, &wire.UserMessageFrame{TurnID: 2, Text: "go"})
	b.until("an overload error", func() bool { return countNotes(b, "#1:error:") >= 1 })
	b.mu.Lock()
	defer b.mu.Unlock()
	errs := 0
	for _, n := range b.notes {
		if strings.HasPrefix(n, "#1:error:") {
			errs++
			if !strings.HasPrefix(n, "#1:error:fatal=false:voqalize: outbound queue full") {
				t.Errorf("unexpected error note %q", n)
			}
		}
	}
	if errs > 2 {
		t.Fatalf("%d overload errors, want an edge-triggered one (≤2)", errs)
	}
}

// test_agent_permanent_close_raises: a 4000 close on the agent leg ends Serve
// with *wire.PermanentClose.
func TestServeClose4000RaisesPermanent(t *testing.T) {
	b := newBoard(t)
	fc := newFakeCortex(t, b)
	run := startAgent(t, fc, recSessions(b, nil), 0)
	fc.leg(1)
	fc.kill(4000)
	err := run.result(t)
	var pc *wire.PermanentClose
	if !errors.As(err, &pc) || pc.Code != 4000 {
		t.Fatalf("run = %v, want *wire.PermanentClose 4000", err)
	}
}

// test_agent_reconnect_clears_queue (+ e2e agent_leg_reconnect): a transient
// close reconnects without ending Serve, tears down the sessions the old
// connection carried (an in-flight handler is cancelled), and a new
// SessionStart for the same id gets a fresh adapter.
func TestServeReconnectDropsSessionsAndFreshAdapter(t *testing.T) {
	b := newBoard(t)
	fc := newFakeCortex(t, b)
	block := func(ctx context.Context, f wire.Frame, a *recAdapter) {
		if m, ok := f.(*wire.UserMessageFrame); ok {
			<-ctx.Done()
			b.note(fmt.Sprintf("#%d:cancelled:%d", a.id, m.TurnID))
		}
	}
	run := startAgent(t, fc, recSessions(b, block), 0)
	fc.leg(1)
	s1 := sidOf("s1")
	fc.send(s1, &wire.SessionStartFrame{TurnID: 1, SessionID: "s1", Init: wire.JSON(`{"which": "first"}`), WireVersion: wire.WireVersion})
	fc.send(s1, &wire.UserMessageFrame{TurnID: 2, Text: "hi"})
	b.until("the message", func() bool { return b.has("#1:msg:hi") })

	fc.kill(4001)
	fc.leg(2)
	b.until("the old session torn down", func() bool { return b.has("#1:cancelled:2") && b.has("#1:closed") })
	eventually(t, "no sessions after the reconnect", func() bool { return run.sessionCount() == 0 })
	select {
	case err := <-run.done:
		t.Fatalf("Serve returned %v on a transient close", err)
	default:
	}

	fc.send(s1, &wire.SessionStartFrame{TurnID: 1, SessionID: "s1", Init: wire.JSON(`{"which": "second"}`), WireVersion: wire.WireVersion})
	b.until("a fresh adapter", func() bool { return b.has(`#2:start:s1:{"which": "second"}`) })
}

// test_agent_serial_dispatch: two messages reach the adapter in order, the
// second only after the first's HandleFrame returned.
func TestServeSerialDispatch(t *testing.T) {
	b := newBoard(t)
	fc := newFakeCortex(t, b)
	canFinish := make(chan struct{})
	slow := func(_ context.Context, f wire.Frame, a *recAdapter) {
		if m, ok := f.(*wire.UserMessageFrame); ok {
			if m.Text == "first" {
				<-canFinish
			}
			b.note("end:" + m.Text)
		}
	}
	startAgent(t, fc, recSessions(b, slow), 0)
	fc.leg(1)
	s1 := sidOf("s1")
	fc.send(s1, &wire.SessionStartFrame{TurnID: 1, SessionID: "s1", WireVersion: wire.WireVersion})
	fc.send(s1, &wire.UserMessageFrame{TurnID: 2, Text: "first"})
	fc.send(s1, &wire.UserMessageFrame{TurnID: 3, Text: "second"})
	// A ping on another session proves both messages were read off the
	// wire while the first handler is parked.
	s2 := sidOf("s2")
	fc.send(s2, &wire.SessionStartFrame{TurnID: 1, SessionID: "s2", WireVersion: wire.WireVersion})
	b.until("the first handler, and the ping", func() bool { return b.has("#1:msg:first") && countNotes(b, "#2:start:s2") == 1 })
	b.mu.Lock()
	if b.has("#1:msg:second") {
		b.mu.Unlock()
		t.Fatal("the second message was dispatched before the first returned")
	}
	b.mu.Unlock()
	close(canFinish)
	b.until("both, in order", func() bool {
		var got []string
		for _, n := range b.notes {
			if n == "#1:msg:first" || n == "end:first" || n == "#1:msg:second" || n == "end:second" {
				got = append(got, n)
			}
		}
		return strings.Join(got, " ") == "#1:msg:first end:first #1:msg:second end:second"
	})
}

// test_agent_session_isolation: two sessions get two brains, each sees only
// its own messages, and each answer goes to its own session id.
func TestServeSessionsAreIsolated(t *testing.T) {
	b := newBoard(t)
	fc := newFakeCortex(t, b)
	var mu sync.Mutex
	seen := map[*fnBrain][]string{}
	echoBrain := func(context.Context, Identity) (Brain, error) {
		br := &fnBrain{}
		br.onMessage = func(_ context.Context, _ *Session, msg UserMessage, out Speaker) error {
			mu.Lock()
			seen[br] = append(seen[br], msg.Text)
			mu.Unlock()
			return say(out, "echo:"+msg.Text)
		}
		mu.Lock()
		seen[br] = nil
		mu.Unlock()
		return br, nil
	}
	startAgent(t, fc, brainSessions(echoBrain, clock.NewFake(time.Unix(0, 0))), 0)
	fc.leg(1)
	sA, sB := sidOf("sA"), sidOf("sB")
	fc.send(sA, &wire.SessionStartFrame{TurnID: 1, SessionID: "sA", WireVersion: wire.WireVersion})
	fc.send(sB, &wire.SessionStartFrame{TurnID: 1, SessionID: "sB", WireVersion: wire.WireVersion})
	fc.send(sA, &wire.UserMessageFrame{TurnID: 2, Text: "hello-A"})
	fc.send(sB, &wire.UserMessageFrame{TurnID: 2, Text: "hello-B"})
	chunks := func(sid [16]byte) []string {
		var out []string
		for _, f := range fc.sentLocked(sid) {
			if c, ok := f.(*wire.SpeechChunkFrame); ok {
				out = append(out, c.Text)
			}
		}
		return out
	}
	b.until("both answers", func() bool { return len(chunks(sA)) == 1 && len(chunks(sB)) == 1 })
	b.mu.Lock()
	a, bb := chunks(sA), chunks(sB)
	b.mu.Unlock()
	if a[0] != "echo:hello-A" || bb[0] != "echo:hello-B" {
		t.Fatalf("A got %q, B got %q", a, bb)
	}
	mu.Lock()
	defer mu.Unlock()
	if len(seen) != 2 {
		t.Fatalf("%d brains, want 2", len(seen))
	}
	var all []string
	for _, texts := range seen {
		if len(texts) != 1 {
			t.Fatalf("a brain saw %q", texts)
		}
		all = append(all, texts...)
	}
	slices.Sort(all)
	if strings.Join(all, ",") != "hello-A,hello-B" {
		t.Fatalf("brains saw %q", all)
	}
}

// test_agent_slow_handler_isolation: a wedged session that overflows its
// inbound lane gets one non-fatal overload error and keeps its turns, while
// another session keeps flowing.
func TestServeSlowHandlerDoesNotBlockOtherSessions(t *testing.T) {
	b := newBoard(t)
	fc := newFakeCortex(t, b)
	gate := make(chan struct{})
	wedge := func(_ context.Context, f wire.Frame, a *recAdapter) {
		if m, ok := f.(*wire.UserMessageFrame); ok {
			if strings.HasPrefix(m.Text, "A:") {
				<-gate
			}
			b.note(fmt.Sprintf("#%d:processed:%s", a.id, m.Text))
		}
	}
	startAgent(t, fc, recSessions(b, wedge), 4)
	fc.leg(1)
	sA, sB := sidOf("sA"), sidOf("sB")
	fc.send(sA, &wire.SessionStartFrame{TurnID: 1, SessionID: "sA", WireVersion: wire.WireVersion})
	b.until("A's adapter", func() bool { return countNotes(b, "#1:start:sA") == 1 })
	fc.send(sB, &wire.SessionStartFrame{TurnID: 1, SessionID: "sB", WireVersion: wire.WireVersion})
	b.until("B's adapter", func() bool { return countNotes(b, "#2:start:sB") == 1 })

	fc.send(sA, &wire.UserMessageFrame{TurnID: 2, Text: "A:t0"})
	b.until("A wedged", func() bool { return b.has("#1:msg:A:t0") })
	fc.send(sA, &wire.UserMessageFrame{TurnID: 3, Text: "A:t1"})
	const flood = 4 + 8
	for i := range flood {
		data := wire.JSON(fmt.Sprintf(`{"t": "scroll", "d": {"i": %d}}`, i))
		fc.send(sA, &wire.RTVIFrame{Type: wire.RTVITypeUIEvent, Data: data})
	}
	fc.send(sB, &wire.UserMessageFrame{TurnID: 2, Text: "B:t0"})
	b.until("B's turn, while A is wedged", func() bool { return b.has("#2:processed:B:t0") })
	b.until("A's overload error", func() bool { return countNotes(b, "#1:error:") >= 1 })
	b.mu.Lock()
	for _, n := range b.notes {
		if strings.HasPrefix(n, "#1:error:") && !strings.HasPrefix(n, "#1:error:fatal=false:voqalize: inbound queue full") {
			t.Errorf("unexpected error note %q", n)
		}
	}
	b.mu.Unlock()

	close(gate)
	b.until("A's turns, both", func() bool { return b.has("#1:processed:A:t0") && b.has("#1:processed:A:t1") })
	b.mu.Lock()
	defer b.mu.Unlock()
	if n := countNotes(b, "#1:RTVIFrame"); n >= flood {
		t.Fatalf("A got all %d RTVI messages; the full lane should have shed some", n)
	}
}

// test_agent_run_surfaces_the_rejection: through the public Serve, a 401
// ends it at once with *wire.AuthRejected (a *wire.PermanentClose too).
func TestServeSurfacesAuthRejection(t *testing.T) {
	b := newBoard(t)
	fc := newFakeCortex(t, b)
	fc.reject = 401
	ctx, cancel := context.WithTimeout(context.Background(), failsafe)
	defer cancel()
	err := Serve(ctx, func(context.Context, Identity) (Brain, error) { return plainBrain{}, nil },
		ServeOptions{APIKey: "sk_revoked", Version: "1.0.0", CortexURL: fc.url})
	var ar *wire.AuthRejected
	var pc *wire.PermanentClose
	if !errors.As(err, &ar) || ar.Status != 401 || !errors.As(err, &pc) {
		t.Fatalf("Serve = %v, want *wire.AuthRejected 401", err)
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	if len(fc.headers) != 1 {
		t.Fatalf("%d attempts, want 1", len(fc.headers))
	}
}

// The agent leg carries the API key and version (or a fresh Authorization
// per connect from the provider).
func TestServeHeaders(t *testing.T) {
	b := newBoard(t)
	fc := newFakeCortex(t, b)
	run := startAgent(t, fc, recSessions(b, nil), 0)
	fc.leg(1)
	b.mu.Lock()
	h := fc.headers[0]
	b.mu.Unlock()
	if h.Get("Authorization") != "Bearer sk_test" || h.Get("X-Agent-Version") != "1.0.0" {
		t.Fatalf("headers %v", h)
	}
	run.cancel()
	run.result(t)

	b2 := newBoard(t)
	fc2 := newFakeCortex(t, b2)
	n := 0
	a := &cortexAgent{
		opts: ServeOptions{AuthorizationProvider: func() string { n++; return fmt.Sprintf("Bearer jwt%d", n) },
			Version: "2.0.0", CortexURL: fc2.url},
		clock:      clock.NewFake(time.Unix(0, 0)),
		newSession: recSessions(b2, nil),
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- a.run(ctx) }()
	fc2.leg(1)
	fc2.kill(4001)
	fc2.leg(2)
	cancel()
	<-done
	b2.mu.Lock()
	defer b2.mu.Unlock()
	for i, h := range fc2.headers {
		if h.Get("Authorization") != fmt.Sprintf("Bearer jwt%d", i+1) || h.Get("X-Agent-Version") != "2.0.0" {
			t.Errorf("connect %d headers %v", i+1, h)
		}
	}
}

func TestServeOptionsValidation(t *testing.T) {
	nb := func(context.Context, Identity) (Brain, error) { return plainBrain{}, nil }
	for name, opts := range map[string]ServeOptions{
		"no auth":   {Version: "1", CortexURL: "ws://x"},
		"both auth": {APIKey: "sk", AuthorizationProvider: func() string { return "" }, Version: "1", CortexURL: "ws://x"},
		"version":   {APIKey: "sk", CortexURL: "ws://x"},
		"url":       {APIKey: "sk", Version: "1"},
	} {
		if err := Serve(context.Background(), nb, opts); err == nil || !strings.HasPrefix(err.Error(), "voqalize.Serve: ") {
			t.Errorf("%s: Serve = %v", name, err)
		}
	}
}

// e2e test_start_frame_carries_session_id_and_init; and a frame for a session
// that never started is dropped, not a new session.
func TestServeStartFrameAndUnknownSession(t *testing.T) {
	b := newBoard(t)
	fc := newFakeCortex(t, b)
	run := startAgent(t, fc, recSessions(b, nil), 0)
	fc.leg(1)
	fc.send(sidOf("ghost"), &wire.UserMessageFrame{TurnID: 2, Text: "boo"})
	fc.send(sidOf("s1"), &wire.SessionStartFrame{TurnID: 1, SessionID: "s1", Init: wire.JSON(`{"greeting": "hi"}`), WireVersion: wire.WireVersion})
	b.until("the start", func() bool { return b.has(`#1:start:s1:{"greeting": "hi"}`) })
	if run.sessionCount() != 1 {
		t.Fatalf("%d sessions, want 1", run.sessionCount())
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.has("#1:msg:boo") {
		t.Fatal("a frame for an unknown session reached an adapter")
	}
}

// A session that ends by itself still has what its teardown sent written
// (Python's writer races close_session; Go drains first).
func TestServeEndedSessionWritesTeardownFrames(t *testing.T) {
	b := newBoard(t)
	fc := newFakeCortex(t, b)
	factory := func(context.Context) (runner.Factory, error) {
		return func(em runner.Emitter) runner.Adapter {
			return &recAdapter{b: b, id: 1, em: em, onClose: func(a *recAdapter) {
				a.em.Send(&wire.RTVIFrame{Type: wire.RTVITypeServerMessage, Data: wire.JSON(`{"bye": true}`)})
			}}
		}, nil
	}
	startAgent(t, fc, factory, 0)
	fc.leg(1)
	s1 := sidOf("s1")
	fc.send(s1, &wire.SessionStartFrame{TurnID: 1, SessionID: "s1", WireVersion: wire.WireVersion})
	fc.send(s1, &wire.EndFrame{})
	b.until("the goodbye", func() bool {
		for _, f := range fc.sentLocked(s1) {
			if r, ok := f.(*wire.RTVIFrame); ok && string(r.Data) == `{"bye": true}` {
				return true
			}
		}
		return false
	})
}

// Cancelling ctx stops Serve with ctx's error after every session's adapter
// was closed.
func TestServeStopsOnCancel(t *testing.T) {
	b := newBoard(t)
	fc := newFakeCortex(t, b)
	run := startAgent(t, fc, recSessions(b, nil), 0)
	fc.leg(1)
	fc.send(sidOf("s1"), &wire.SessionStartFrame{TurnID: 1, SessionID: "s1", WireVersion: wire.WireVersion})
	b.until("the start", func() bool { return countNotes(b, "#1:start:") == 1 })
	run.cancel()
	if err := run.result(t); !errors.Is(err, context.Canceled) {
		t.Fatalf("run = %v, want context.Canceled", err)
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	if !b.has("#1:closed") {
		t.Fatal("the session was not torn down")
	}
}

// End to end through the public Serve and a real brain: the greeting and an
// echo come back on the session's id.
func TestServeRunsABrain(t *testing.T) {
	b := newBoard(t)
	fc := newFakeCortex(t, b)
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() {
		done <- Serve(ctx, func(context.Context, Identity) (Brain, error) { return echo("hello"), nil },
			ServeOptions{APIKey: "sk_x", Version: "1.0.0", CortexURL: fc.url})
	}()
	defer func() {
		cancel()
		if err := <-done; !errors.Is(err, context.Canceled) {
			t.Errorf("Serve = %v", err)
		}
	}()
	fc.leg(1)
	s1 := sidOf("s1")
	fc.send(s1, &wire.SessionStartFrame{TurnID: 1, SessionID: "s1", WireVersion: wire.WireVersion,
		Capabilities: allCaps()})
	spoken := func() string {
		var got []string
		for _, f := range fc.sentLocked(s1) {
			if c, ok := f.(*wire.SpeechChunkFrame); ok {
				got = append(got, c.Text)
			}
		}
		return strings.Join(got, "|")
	}
	b.until("the greeting", func() bool { return spoken() == "hello" })
	fc.send(s1, &wire.UserMessageFrame{TurnID: 2, Text: "ping"})
	b.until("the echo", func() bool { return spoken() == "hello|echo: ping" })
}

// Every hook's ctx carries the session (Python's session_context(<sid>)
// around the runner): the mux id as a UUID, no agent id.
func TestServeHookContextCarriesSession(t *testing.T) {
	b := newBoard(t)
	fc := newFakeCortex(t, b)
	brain := func(ctx context.Context, _ Identity) (Brain, error) {
		f, _ := sessionOf(ctx)
		b.note(fmt.Sprintf("factory:%s:%s", f.sessionID, f.agentID))
		return &fnBrain{onMessage: func(ctx context.Context, _ *Session, _ UserMessage, _ Speaker) error {
			f, ok := sessionOf(ctx)
			b.note(fmt.Sprintf("hook:%v:%s:%s", ok, f.sessionID, f.agentID))
			return nil
		}}, nil
	}
	startAgent(t, fc, brainSessions(brain, clock.NewFake(time.Unix(0, 0))), 0)
	fc.leg(1)
	s1 := sidOf("s1")
	fc.send(s1, &wire.SessionStartFrame{TurnID: 1, SessionID: "s1", WireVersion: wire.WireVersion})
	fc.send(s1, &wire.UserMessageFrame{TurnID: 2, Text: "hi"})
	want := sidString(s1)
	if want != "7369643a-7331-0000-0000-000000000000" {
		t.Fatalf("sidString = %s", want)
	}
	b.until("the hook", func() bool { return b.has("factory:"+want+":") && b.has("hook:true:"+want+":") })
}

// The lines the agent logs about a session outside its runner (closed,
// serialize or send failed) carry the session's id from its context, as
// the runner's own lines do, not only in the message text.
func TestServeSessionLinesCarryTheSession(t *testing.T) {
	logs := captureIdentityLogs(t)
	b := newBoard(t)
	fc := newFakeCortex(t, b)
	run := startAgent(t, fc, recSessions(b, func(_ context.Context, f wire.Frame, a *recAdapter) {
		if _, ok := f.(*wire.UserMessageFrame); ok {
			a.em.Send(&wire.RTVIFrame{Type: wire.RTVITypeServerMessage, Data: wire.JSON("{")}) // no JSON: cannot be serialized
		}
	}), 0)
	fc.leg(1)
	s1 := sidOf("s1")
	fc.send(s1, &wire.SessionStartFrame{TurnID: 1, SessionID: "s1", WireVersion: wire.WireVersion})
	fc.send(s1, &wire.UserMessageFrame{TurnID: 2, Text: "hi"})
	eventually(t, "the serialize failure", func() bool { return strings.Contains(logs.String(), "cortex: serialize failed") })
	fc.send(s1, &wire.EndFrame{})
	eventually(t, "the session map empties", func() bool { return run.sessionCount() == 0 })
	eventually(t, "the closed line", func() bool { return strings.Contains(logs.String(), "cortex: closed session") })
	want := sidString(s1)
	for _, prefix := range []string{"cortex: opened session", "cortex: serialize failed for session", "cortex: closed session"} {
		if line := logLine(t, logs, prefix); line["session_id"] != want {
			t.Errorf("%q: session_id %v, want %s", prefix, line["session_id"], want)
		}
	}
}
