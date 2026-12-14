package voqalize

// The agent leg across a reconnect, as Python orders it: the reader sees
// every message the dead connection delivered, then the drop, and only then
// reconnects and runs on_reconnect (wire/transport.py _raw_recv,
// outbound.py _on_reconnect). So a SessionStart the old connection carried
// opens before the teardown and is torn down with the rest, and a session
// the new connection starts is never torn down by it.

import (
	"context"
	"log/slog"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/coder/websocket"

	"github.com/voqalize/voqalize-go/internal/runner"
	"github.com/voqalize/voqalize-go/wire"
)

func startOf(id string) *wire.SessionStartFrame {
	return &wire.SessionStartFrame{TurnID: 1, SessionID: id, WireVersion: wire.WireVersion}
}

// gatedFactory blocks the first session's factory until gate closes,
// signalling entered when it starts waiting (a factory that loads config).
func gatedFactory(base func(context.Context) (runner.Factory, error), entered, gate chan struct{}) func(context.Context) (runner.Factory, error) {
	var once sync.Once
	return func(ctx context.Context) (runner.Factory, error) {
		first := false
		once.Do(func() { first = true })
		if first {
			close(entered)
			<-gate
		}
		return base(ctx)
	}
}

// Two SessionStarts queued on the connection when it drops, the reader busy
// in a slow factory for the first: both open, then the reconnect tears both
// down. (Go used to reconnect in the background, so the teardown ran first
// and both sessions outlived the connection they belonged to.)
func TestServeStartsQueuedOnDeadConnectionAreTornDown(t *testing.T) {
	b := newBoard(t)
	fc := newFakeCortex(t, b)
	entered, gate := make(chan struct{}), make(chan struct{})
	run := startAgent(t, fc, gatedFactory(recSessions(b, nil), entered, gate), 0)
	fc.leg(1)
	fc.send(sidOf("A"), startOf("A"))
	fc.send(sidOf("B"), startOf("B"))
	<-entered
	fc.kill(websocket.StatusGoingAway)
	// Give a reconnect the time to run ahead of the reader (it did, before
	// the fix); now none starts while the reader is in the factory.
	deadline := time.Now().Add(300 * time.Millisecond)
	for time.Now().Before(deadline) {
		b.mu.Lock()
		legs := len(fc.legs)
		b.mu.Unlock()
		if legs > 1 {
			t.Error("reconnected while the reader was still in a factory")
			break
		}
		time.Sleep(5 * time.Millisecond)
	}
	close(gate)
	fc.leg(2)
	b.until("both opened and torn down", func() bool {
		return countNotes(b, "#1:start:A") == 1 && countNotes(b, "#2:start:B") == 1 &&
			b.has("#1:closed") && b.has("#2:closed")
	})
	eventually(t, "no sessions", func() bool { return run.sessionCount() == 0 })
}

// The race behind the test above, forced: session B's runner goroutine is
// held back until B's ctx is cancelled (as when the scheduler runs the
// reconnect's dial and onReconnect before it). Python's feeder task always
// gets its first step before on_reconnect (the connect suspends first), so
// B's SessionStart reaches the adapter and B is then torn down. Go used to
// cancel B with its SessionStart still queued: B was closed, never opened.
//
// The hold is released by B's cancellation, which the reconnect delivers
// unconditionally when it does not wait for B's consumer, so that outcome
// does not depend on scheduling; when it does wait, nothing cancels B and the
// hold ends after a real-time bound instead, which only delays the (passing)
// outcome. The bound matters only to catch a regression: it must outlast a
// localhost reconnect.
func TestServeReconnectWaitsForQueuedStartToReachAdapter(t *testing.T) {
	b := newBoard(t)
	fc := newFakeCortex(t, b)
	held := make(chan struct{})
	run := startAgentWith(t, fc, recSessions(b, nil), 0, func(a *cortexAgent) {
		a.beforeRun = func(sid [16]byte, sctx context.Context) {
			if sid != sidOf("B") {
				return
			}
			close(held)
			select {
			case <-sctx.Done():
			case <-time.After(250 * time.Millisecond):
			}
		}
	})
	fc.leg(1)
	fc.send(sidOf("A"), startOf("A"))
	b.until("A started", func() bool { return countNotes(b, "#1:start:A") == 1 })
	fc.send(sidOf("B"), startOf("B"))
	<-held
	fc.kill(websocket.StatusGoingAway)
	fc.leg(2)
	b.until("A and B torn down", func() bool { return b.has("#1:closed") && b.has("#2:closed") })
	b.mu.Lock()
	notes := strings.Join(b.notes, " ")
	started := countNotes(b, "#2:start:B") == 1
	b.mu.Unlock()
	if !started {
		t.Fatalf("B was torn down before its SessionStart reached the adapter; notes: %s", notes)
	}
	if i, j := strings.Index(notes, "#2:start:B"), strings.Index(notes, "#2:closed"); i > j {
		t.Fatalf("B's SessionStart reached the adapter after its teardown; notes: %s", notes)
	}
	eventually(t, "no sessions", func() bool { return run.sessionCount() == 0 })
}

// As above with the writer hitting the drop while the reader is still in the
// slow factory: the writer waits (the agent's Conn is RecvDriven) instead of
// reconnecting and tearing down before the queued SessionStart opened.
func TestServeWriterDoesNotReconnectAheadOfReader(t *testing.T) {
	b := newBoard(t)
	fc := newFakeCortex(t, b)
	speak := make(chan *recAdapter, 1)
	onFrame := func(ctx context.Context, f wire.Frame, a *recAdapter) {
		if _, ok := f.(*wire.SessionStartFrame); ok && a.id == 1 {
			speak <- a
		}
	}
	entered, gate := make(chan struct{}), make(chan struct{})
	var once sync.Once
	base := recSessions(b, onFrame)
	ns := func(ctx context.Context) (runner.Factory, error) {
		f, err := base(ctx)
		// the second session's factory is the slow one
		b.mu.Lock()
		second := countNotes(b, "#1:start") == 1
		b.mu.Unlock()
		if second {
			once.Do(func() { close(entered); <-gate })
		}
		return f, err
	}
	run := startAgent(t, fc, ns, 0)
	fc.leg(1)
	fc.send(sidOf("X"), startOf("X"))
	x := <-speak
	b.until("X started", func() bool { return countNotes(b, "#1:start:X") == 1 })
	fc.send(sidOf("A"), startOf("A"))
	<-entered
	fc.kill(websocket.StatusGoingAway)
	x.em.Send(&wire.SpeechChunkFrame{SpeechID: 1, Text: "to a dead socket"})
	time.Sleep(100 * time.Millisecond) // the writer hits the drop
	b.mu.Lock()
	legs := len(fc.legs)
	b.mu.Unlock()
	if legs != 1 {
		t.Errorf("reconnected while the reader was still in a factory: %d connections", legs)
	}
	close(gate)
	fc.leg(2)
	b.until("X and A torn down", func() bool {
		return countNotes(b, "#2:start:A") == 1 && b.has("#1:closed") && b.has("#2:closed")
	})
	eventually(t, "no sessions", func() bool { return run.sessionCount() == 0 })
}

// gateLog holds the log record containing match until release closes: the
// "connected ... first=False" line comes after the new socket is up and
// before OnReconnect runs.
type gateLog struct {
	slog.Handler
	match   string
	release chan struct{}
}

func (h gateLog) Handle(ctx context.Context, r slog.Record) error {
	if strings.Contains(r.Message, h.match) {
		<-h.release
	}
	return h.Handler.Handle(ctx, r)
}

func (h gateLog) WithAttrs(as []slog.Attr) slog.Handler {
	return gateLog{h.Handler.WithAttrs(as), h.match, h.release}
}

func (h gateLog) WithGroup(n string) slog.Handler {
	return gateLog{h.Handler.WithGroup(n), h.match, h.release}
}

// A SessionStart on the new connection, arriving before onReconnect ran, is
// not torn down by it: the new socket reaches the reader only after the
// teardown. (Go used to hand it to the reader first.)
func TestServeSessionOnNewConnectionSurvivesReconnect(t *testing.T) {
	b := newBoard(t)
	fc := newFakeCortex(t, b)
	run := startAgent(t, fc, recSessions(b, nil), 0)
	fc.leg(1)
	fc.send(sidOf("old"), startOf("old"))
	b.until("old started", func() bool { return countNotes(b, "#1:start:old") == 1 })

	release := make(chan struct{})
	var releaseOnce sync.Once
	open := func() { releaseOnce.Do(func() { close(release) }) }
	prev := slog.Default()
	slog.SetDefault(slog.New(gateLog{prev.Handler(), "first=False", release}))
	t.Cleanup(func() { open(); slog.SetDefault(prev) })

	fc.kill(websocket.StatusGoingAway)
	fc.leg(2)
	fc.send(sidOf("new"), startOf("new"))
	// Before the fix the reader opened "new" here, ahead of the teardown.
	deadline := time.Now().Add(200 * time.Millisecond)
	for time.Now().Before(deadline) {
		b.mu.Lock()
		early := countNotes(b, "#2:start:new") == 1
		b.mu.Unlock()
		if early {
			break
		}
		time.Sleep(5 * time.Millisecond)
	}
	open()
	b.until("old torn down, new started", func() bool {
		return b.has("#1:closed") && countNotes(b, "#2:start:new") == 1
	})
	time.Sleep(20 * time.Millisecond)
	b.mu.Lock()
	closedNew := b.has("#2:closed")
	b.mu.Unlock()
	if closedNew || run.sessionCount() != 1 {
		t.Fatalf("the new connection's session was torn down by the reconnect (closed=%v, live=%d)", closedNew, run.sessionCount())
	}
}
