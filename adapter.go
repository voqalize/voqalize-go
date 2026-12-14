package voqalize

import (
	"context"
	"fmt"
	"log/slog"
	"runtime/debug"
	"sync"

	"github.com/voqalize/voqalize-go/internal/clock"
	"github.com/voqalize/voqalize-go/internal/runner"
	"github.com/voqalize/voqalize-go/wire"
)

// ─── The Speaker ──────────────────────────────────────────────────────────────

// turn is one speaking hook's run: the turn id it answers, and the context a
// barge-in (or teardown) cancels. mu makes the cut atomic against the
// Speaker: a frame of a turn is emitted under mu after checking ctx, and the
// cut cancels ctx under mu, so nothing of a cut turn reaches the wire after
// the frame that cut it was handled.
type turn struct {
	id     uint64
	ctx    context.Context
	cancel context.CancelFunc
	mu     sync.Mutex
}

// cut stops the turn: the watermark reached it, or the session ended.
func (t *turn) cut() {
	t.mu.Lock()
	t.cancel()
	t.mu.Unlock()
}

// speaker is the SDK's Speaker for one turn (Python's _drive over the
// generator a speaking callback returned).
type speaker struct {
	t        *turn
	c        *sessionCore
	speechID int64 // the open unit; 0 when none
	err      error // set once the turn broke the bracket rules, or ended
}

var _ Speaker = (*speaker)(nil)

func (sp *speaker) Start() (int64, error) {
	sp.t.mu.Lock()
	defer sp.t.mu.Unlock()
	if sp.err != nil {
		return 0, sp.err
	}
	if err := sp.t.ctx.Err(); err != nil {
		return 0, err
	}
	c := sp.c
	c.mu.Lock()
	defer c.mu.Unlock()
	if sp.speechID != 0 && !c.isClosedLocked(sp.speechID) {
		sp.failLocked(&WireError{msg: "SpeechStart inside an open speech unit"})
		return 0, sp.err
	}
	// The id is minted, never chosen, and this is the one place it is minted.
	id := c.nextSpeechIDLocked()
	sp.speechID = id
	c.emit(&wire.SpeechStartFrame{SpeechID: uint64(id), TurnID: sp.t.id})
	return id, nil
}

func (sp *speaker) Chunk(text string) error {
	sp.t.mu.Lock()
	defer sp.t.mu.Unlock()
	if sp.err != nil {
		return sp.err
	}
	if err := sp.t.ctx.Err(); err != nil {
		return err
	}
	c := sp.c
	c.mu.Lock()
	defer c.mu.Unlock()
	if sp.speechID == 0 {
		sp.failLocked(&WireError{msg: "SpeechChunk outside a speech unit"})
		return sp.err
	}
	// A unit this end cancelled, or Voqalize already finalized, is closed:
	// its later chunks are dropped, and are not Generated.
	if text != "" && !c.isClosedLocked(sp.speechID) {
		c.generated[sp.speechID] += text
		c.emit(&wire.SpeechChunkFrame{SpeechID: uint64(sp.speechID), Text: text})
	}
	return nil
}

func (sp *speaker) End() error {
	sp.t.mu.Lock()
	defer sp.t.mu.Unlock()
	if sp.err != nil {
		return sp.err
	}
	if err := sp.t.ctx.Err(); err != nil {
		return err
	}
	c := sp.c
	c.mu.Lock()
	defer c.mu.Unlock()
	if sp.speechID == 0 {
		sp.failLocked(&WireError{msg: "SpeechEnd with no open speech unit"})
		return sp.err
	}
	sp.closeUnitLocked()
	return nil
}

// closeUnitLocked closes the open unit on the wire, or, when it is closed
// already (cancelled, or finalized while open), holds its End back for an
// unanswered cancel. sp.t.mu and sp.c.mu are held.
func (sp *speaker) closeUnitLocked() {
	if sp.speechID == 0 {
		return
	}
	if sp.c.isClosedLocked(sp.speechID) {
		sp.c.withholdEndLocked(sp.speechID)
	} else {
		sp.c.emit(&wire.SpeechEndFrame{SpeechID: uint64(sp.speechID)})
	}
	sp.speechID = 0
}

// failLocked is Python's WireError raised out of the generator: the open unit
// is closed at once (the driver's finally), and the turn is over, so every
// later call returns err.
func (sp *speaker) failLocked(err error) {
	sp.closeUnitLocked()
	sp.err = err
	slog.ErrorContext(sp.t.ctx, "voqalize: turn broke the speech bracket rules",
		"session_id", sp.c.id, "turn_id", sp.t.id, "err", err)
}

// finish runs when the hook returned (or failed): a unit it left open is
// closed on the wire, unless the turn was cut, in which case Voqalize
// finalizes what it cut. The Speaker is dead afterwards.
func (sp *speaker) finish() {
	sp.t.mu.Lock()
	defer sp.t.mu.Unlock()
	if sp.t.ctx.Err() == nil && sp.err == nil {
		sp.c.mu.Lock()
		sp.closeUnitLocked()
		sp.c.mu.Unlock()
	}
	sp.speechID = 0
	if sp.err == nil {
		sp.err = &WireError{msg: "the Speaker was used after its hook returned"}
	}
}

// ─── The adapter: wire frames ↔ Brain hooks ───────────────────────────────────

// speakFunc is one speaking hook bound to its stimulus.
type speakFunc func(ctx context.Context, s *Session, out Speaker) error

// brainAdapter is one session's brain side (Python's _BrainAdapter): it
// translates inbound frames into Brain hooks and drives what the brain speaks
// back onto the wire. It implements runner.Adapter.
type brainAdapter struct {
	brain   Brain
	em      runner.Emitter
	clk     clock.Clock
	agentID string

	mu        sync.Mutex
	core      *sessionCore
	watermark uint64
	// Speech-capable work, which a barge-in cuts; floor-free work (OnRTVI),
	// cancelled only at teardown.
	turns map[*turn]struct{}
	// greeted is closed once the greeting's turn is over; every later turn
	// waits on it (see spawnTurn). nil when there is no greeting.
	greeted   chan struct{}
	ambient   map[uint64]context.CancelFunc
	ambientID uint64
	// App messages waiting for OnRTVI, in arrival order, and whether the
	// goroutine draining them is running (see queueRTVI).
	rtviQueue    []rtviCall
	rtviDraining bool
	closed       bool
	wg           sync.WaitGroup
}

var _ runner.Adapter = (*brainAdapter)(nil)

func newBrainAdapter(b Brain, em runner.Emitter, clk clock.Clock, agentID string) *brainAdapter {
	return &brainAdapter{
		brain:   b,
		em:      em,
		clk:     clk,
		agentID: agentID,
		turns:   map[*turn]struct{}{},
		ambient: map[uint64]context.CancelFunc{},
	}
}

func (a *brainAdapter) session() *sessionCore {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.core
}

// SettleResponse hands Voqalize's answer to whoever is blocked on it, straight
// off the reader. It never blocks.
func (a *brainAdapter) SettleResponse(f *wire.ResponseFrame) {
	if c := a.session(); c != nil {
		c.settleRequest(f)
	}
}

func (a *brainAdapter) HandleFrame(ctx context.Context, f wire.Frame) {
	if start, ok := f.(*wire.SessionStartFrame); ok {
		a.start(ctx, start)
		return
	}
	c := a.session()
	if c == nil {
		return
	}
	switch f := f.(type) {
	case *wire.UserMessageFrame:
		// Where the turn's steps are timed from: the stimulus arriving.
		c.beganTurn(f.TurnID)
	case *wire.UserIdleFrame:
		c.beganTurn(f.TurnID)
	}
	switch f := f.(type) {
	case *wire.UserMessageFrame:
		msg := UserMessage{Text: f.Text, Language: f.Language}
		a.spawnTurn(ctx, c, f.TurnID, func(ctx context.Context, s *Session, out Speaker) error {
			return a.brain.OnUserMessage(ctx, s, msg, out)
		}, false)
	case *wire.UserIdleFrame:
		h, ok := a.brain.(IdleHandler)
		if !ok {
			return // the default: say nothing and let the silence ride
		}
		idle := UserIdle{Level: int(f.Level), Idle: f.Idle}
		a.spawnTurn(ctx, c, f.TurnID, func(ctx context.Context, s *Session, out Speaker) error {
			return h.OnUserIdle(ctx, s, idle, out)
		}, false)
	case *wire.InterruptionFrame:
		a.raiseWatermark(f.ThroughTurn)
	case *wire.FinalizeFrame:
		// Settled before the hook runs, so a cancel of this very unit from
		// inside OnFinalize answers from memory instead of waiting on itself.
		fin := c.settleUnit(int64(f.SpeechID), f.HeardText)
		if h, ok := a.brain.(Finalizer); ok {
			if err := call(ctx, func() error { return h.OnFinalize(ctx, c.base, fin) }); err != nil {
				slog.ErrorContext(ctx, "voqalize: OnFinalize failed", "session_id", c.id, "speech_id", fin.SpeechID, "err", err)
			}
		}
	case *wire.RTVIFrame:
		if h, ok := a.brain.(RTVIHandler); ok {
			msg := RTVIMessage{Type: f.Type, Data: f.Data, ID: f.ID}
			a.queueRTVI(ctx, rtviCall{
				fn:    func(ctx context.Context) error { return h.OnRTVI(ctx, c.base, msg) },
				attrs: []any{"session_id", c.id, "type", string(f.Type)},
			})
		}
	case *wire.ErrorFrame:
		if h, ok := a.brain.(ErrorHandler); ok {
			e := Error{Code: f.Code, Message: f.Message, Fatal: f.Fatal}
			if err := call(ctx, func() error { return h.OnError(ctx, c.base, e) }); err != nil {
				slog.ErrorContext(ctx, "voqalize: OnError failed", "session_id", c.id, "err", err)
			}
		}
	}
	// Anything else (End, Cancel, ...) is a lifecycle frame the runner acts
	// on; the brain has no hook for it.
}

// Close runs teardown: cut every turn, cancel the floor-free work, wake every
// waiter, wait for the hooks to return, then OnSessionEnd.
func (a *brainAdapter) Close(ctx context.Context) {
	a.mu.Lock()
	a.closed = true
	turns := make([]*turn, 0, len(a.turns))
	for t := range a.turns {
		turns = append(turns, t)
	}
	ambient := make([]context.CancelFunc, 0, len(a.ambient))
	for _, cancel := range a.ambient {
		ambient = append(ambient, cancel)
	}
	c := a.core
	a.mu.Unlock()

	for _, t := range turns {
		t.cut()
	}
	for _, cancel := range ambient {
		cancel()
	}
	if c != nil {
		c.discardPending()
	}
	a.wg.Wait()
	if c == nil {
		return
	}
	if h, ok := a.brain.(SessionEnder); ok {
		if err := call(ctx, func() error { return h.OnSessionEnd(ctx, c.base) }); err != nil {
			slog.ErrorContext(ctx, "voqalize: OnSessionEnd failed", "session_id", c.id, "err", err)
		}
	}
}

// ─── Session start, then the opening line ─────────────────────────────────────

func (a *brainAdapter) start(ctx context.Context, f *wire.SessionStartFrame) {
	c := newSessionCore(ctx, a.em, a.clk, f, a.agentID)
	c.beganTurn(f.TurnID)
	a.mu.Lock()
	a.core = c
	a.mu.Unlock()
	if f.WireVersion != wire.WireVersion {
		a.refuseVersion(c, f.WireVersion)
		return
	}
	if h, ok := a.brain.(SessionStarter); ok {
		if err := call(ctx, func() error { return h.OnSessionStart(ctx, c.base) }); err != nil {
			a.abort(c, "on_session_start", err)
			return
		}
	}
	var opening string
	if h, ok := a.brain.(Greeter); ok {
		err := call(ctx, func() error {
			var err error
			opening, err = h.Greet(ctx, c.base)
			return err
		})
		if err != nil {
			a.abort(c, "greet", err)
			return
		}
	}
	if opening != "" {
		// A turn like any other: SessionStart is turn 1, and a user who
		// talks over the greeting interrupts it through that turn.
		a.spawnTurn(ctx, c, f.TurnID, oneUnit(opening), true)
	}
}

// refuseVersion refuses a session whose wire version is not this SDK's, in
// either direction: a fatal ErrorFrame, then End.
func (a *brainAdapter) refuseVersion(c *sessionCore, spoken uint32) {
	slog.ErrorContext(c.logCtx, "voqalize: refusing session: wire version mismatch",
		"session_id", c.id, "voqalize_wire", spoken, "sdk_wire", wire.WireVersion)
	c.emit(&wire.ErrorFrame{
		Code: wire.ErrorCodeWireVersion,
		Message: fmt.Sprintf("wire version mismatch: Voqalize speaks %d, this SDK speaks %d",
			spoken, wire.WireVersion),
		Fatal: true,
	})
	c.end("wire_version_mismatch")
}

// abort fails a session that could not be opened, rather than run it broken:
// a fatal ErrorFrame naming the hook, then End.
func (a *brainAdapter) abort(c *sessionCore, hook string, err error) {
	slog.ErrorContext(c.logCtx, "voqalize: hook failed; ending the session", "hook", hook, "session_id", c.id, "err", err)
	c.emit(&wire.ErrorFrame{Code: wire.ErrorCodeInternal, Message: hook + " failed: " + err.Error(), Fatal: true})
	c.end(hook + "_failed")
}

// oneUnit speaks the opening line as one speech unit.
func oneUnit(opening string) speakFunc {
	return func(_ context.Context, _ *Session, out Speaker) error {
		if _, err := out.Start(); err != nil {
			return err
		}
		if err := out.Chunk(opening); err != nil {
			return err
		}
		return out.End()
	}
}

// ─── Turns ────────────────────────────────────────────────────────────────────

// spawnTurn runs a speaking hook on a goroutine of its own, so HandleFrame
// returns promptly. A turn already under the watermark never starts.
//
// The greeting is over before any later turn begins. Python spawns every turn
// as an asyncio task (brain.py _spawn_turn), and the loop starts tasks first
// in, first out, each running until its first await. The greeting's task
// (_one_unit) never awaits, so it runs whole before the task of a message
// queued meanwhile even starts: _start spawns it, and only then does the
// feeder take the queued message. Goroutines promise no such order, so a
// later turn waits for the greeting's goroutine. The greeting is the SDK's
// own and never blocks, so the wait is short. (Brain hooks get no such
// order: Go cannot see where a hook's first await would be, so turns beside
// each other run beside each other.) A turn cut while it waited never calls
// its hook, as Python's cancelled, never-started task never runs the brain.
func (a *brainAdapter) spawnTurn(ctx context.Context, c *sessionCore, turnID uint64, hook speakFunc, greeting bool) {
	a.mu.Lock()
	if a.closed || turnID <= a.watermark {
		a.mu.Unlock()
		return
	}
	tctx, cancel := context.WithCancel(ctx)
	t := &turn{id: turnID, ctx: tctx, cancel: cancel}
	a.turns[t] = struct{}{}
	wait, done := a.greeted, (chan struct{})(nil)
	if greeting {
		wait, done = nil, make(chan struct{})
		a.greeted = done
	}
	a.wg.Add(1)
	a.mu.Unlock()

	go func() {
		defer a.wg.Done()
		if done != nil {
			// Deferred, so a greeting that failed or panicked still lets
			// the turns behind it go.
			defer close(done)
		}
		if wait != nil {
			<-wait
		}
		sp := &speaker{t: t, c: c}
		var err error
		if tctx.Err() == nil {
			err = call(tctx, func() error { return hook(tctx, c.view(turnID), sp) })
		}
		if err != nil && tctx.Err() == nil {
			// The session goes on; a unit left open is closed below.
			slog.ErrorContext(tctx, "voqalize: turn failed", "session_id", c.id, "turn_id", turnID, "err", err)
		}
		sp.finish()
		a.mu.Lock()
		delete(a.turns, t)
		a.mu.Unlock()
		cancel()
	}()
}

// raiseWatermark cuts every turn at or below throughTurn. Nothing goes back on
// the wire: Voqalize set the watermark, so it already knows. A turn opened
// above it keeps the floor.
func (a *brainAdapter) raiseWatermark(throughTurn uint64) {
	a.mu.Lock()
	a.watermark = max(a.watermark, throughTurn)
	var dead []*turn
	for t := range a.turns {
		if t.id <= a.watermark {
			dead = append(dead, t)
		}
	}
	a.mu.Unlock()
	for _, t := range dead {
		t.cut()
	}
}

// ─── App messages ─────────────────────────────────────────────────────────────

// rtviCall is one app message bound to OnRTVI, waiting its turn.
type rtviCall struct {
	ctx   context.Context
	fn    func(context.Context) error
	attrs []any // for the failure log
}

// queueRTVI hands an app message to OnRTVI off the consumer, in arrival order.
//
// Python starts one asyncio task per message (brain.py _deliver_rtvi →
// spawn), and the loop starts tasks first in, first out, so each on_rtvi
// begins, and does what it does before its first await, in the order the
// messages arrived. A goroutine per message promises no such thing: a
// state-dump request could overtake the tap before it. Go has no "first
// await" to hand off at, so the faithful equivalent is one call at a time,
// in order, on a goroutine of the session's own (started on demand, gone
// when the queue is empty): the consumer never waits on it, and turns run
// beside it. The difference from Python: an OnRTVI that blocks holds back
// the app messages behind it (Python's would interleave at its awaits).
func (a *brainAdapter) queueRTVI(ctx context.Context, rc rtviCall) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.closed {
		return
	}
	rc.ctx = ctx
	a.rtviQueue = append(a.rtviQueue, rc)
	if a.rtviDraining {
		return
	}
	a.rtviDraining = true
	a.wg.Add(1)
	go a.drainRTVI()
}

// drainRTVI calls OnRTVI for each queued message, one at a time, until the
// queue is empty or the session is going down. Teardown cancels the running
// call; the messages behind it never reach the brain, as Python's close
// cancels tasks that have not started.
func (a *brainAdapter) drainRTVI() {
	defer a.wg.Done()
	for {
		a.mu.Lock()
		// The session's context ends just before Close runs; either way the
		// session is going down and nothing queued starts.
		if a.closed || len(a.rtviQueue) == 0 || a.rtviQueue[0].ctx.Err() != nil {
			a.rtviQueue = nil
			a.rtviDraining = false
			a.mu.Unlock()
			return
		}
		rc := a.rtviQueue[0]
		a.rtviQueue[0] = rtviCall{}
		a.rtviQueue = a.rtviQueue[1:]
		actx, cancel := context.WithCancel(rc.ctx)
		a.ambientID++
		id := a.ambientID
		a.ambient[id] = cancel
		greeted := a.greeted
		a.mu.Unlock()

		// Like a turn, an app message waits for the greeting to be over:
		// Python's greeting runs whole before any task queued behind it.
		if greeted != nil {
			select {
			case <-greeted:
			case <-actx.Done():
			}
		}
		if actx.Err() != nil {
			a.mu.Lock()
			delete(a.ambient, id)
			a.mu.Unlock()
			cancel()
			continue
		}
		if err := call(actx, func() error { return rc.fn(actx) }); err != nil && actx.Err() == nil {
			slog.ErrorContext(actx, "voqalize: OnRTVI failed", append(rc.attrs, "err", err)...)
		}
		a.mu.Lock()
		delete(a.ambient, id)
		a.mu.Unlock()
		cancel()
	}
}

// call runs a brain hook, turning a panic into an error, as Python turns an
// exception in a callback into a logged failure rather than a dead process.
// The stack is logged here, where it is still the panic's; the error carries
// only the panic value's text. ctx is the hook's: the line carries the
// session's identity, as every line inside Python's session_context does.
func call(ctx context.Context, fn func() error) (err error) {
	defer func() {
		if p := recover(); p != nil {
			stack := debug.Stack()
			slog.ErrorContext(ctx, "voqalize: brain hook panicked", "panic", p, "stack", string(stack))
			err = &hookPanic{value: p, stack: stack}
		}
	}()
	return fn()
}

// hookPanic is a recovered panic from a brain hook. Its message is the panic
// value's text alone, as Python's str(exc) is the exception's message, so a
// panic("boom") in Greet puts "greet failed: boom" on the wire, as a Python
// raise RuntimeError("boom") does.
type hookPanic struct {
	value any
	stack []byte
}

func (p *hookPanic) Error() string { return fmt.Sprint(p.value) }
