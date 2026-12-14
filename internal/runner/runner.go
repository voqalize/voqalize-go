// Package runner is the per-session engine (the Python SDK's
// voqalize.sdk.engine): two lanes each way, one sequential consumer, and the
// transport loop that moves frames between a byte channel and the lanes. It
// knows frames and nothing about brains; the brain side is an Adapter, which
// package voqalize implements.
//
// Design, as in Python:
//   - Two lanes each way. Session control (SessionStart, Interruption,
//     Cancel; see IsPriority) rides a priority lane that bypasses queued
//     data. End is not priority: it rides the bulk lane, so a session tears
//     down only after its queued data drains.
//   - Backpressure sheds only the unbounded flows. The bulk lane is bounded,
//     and a full lane drops a newly arriving speech chunk or RTVI message
//     (see IsDroppable). Everything else queues however deep the backlog
//     runs. A drop delivers one non-fatal ErrorFrame (code overload) to the
//     adapter per congestion episode per direction; an episode ends when the
//     lane drains to half its bound. The runner never kills a session.
//   - One sequential consumer. Frames leave the inbound lanes one at a time,
//     priority first, into Adapter.HandleFrame, so the adapter sees them in
//     wire order. A slow callback delays the callbacks behind it and nothing
//     else.
//   - A Response bypasses the lanes: it goes straight from the reader to
//     Adapter.SettleResponse, because its one consumer may be the callback
//     the feeder is inside.
//   - Interruption is handled in the adapter, which holds the watermark; the
//     runner only guarantees it is dispatched ahead of queued data.
//   - The congestion ErrorFrame is delivered by a pump goroutine of its own,
//     not by the consumer, so it reaches an adapter whose consumer is parked
//     in a slow HandleFrame (Python's _error_pump task). It is the one call to
//     HandleFrame that may run concurrently with the consumer's.
//   - End or Cancel, once handled, ends the session: the runner closes the
//     adapter and Run returns.
package runner

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"runtime/debug"
	"sync"

	"github.com/voqalize/voqalize-go/wire"
)

// Lane bounds, as in Python.
const (
	DefaultBulkMax     = 256
	DefaultPriorityMax = 32 // a tripwire; never expected to fill
)

// Emitter is how an adapter sends frames toward the wire (Python's Emitter).
// Send never blocks: it puts the frame on the outbound lanes (or sheds it, if
// it is droppable and the bulk lane is full) and returns. Safe for concurrent
// use.
type Emitter interface {
	Send(f wire.Frame)
}

// Adapter is the brain side of one session (Python's SessionAdapter; package
// voqalize's unexported brain adapter implements it).
type Adapter interface {
	// HandleFrame is called by the one sequential consumer, priority lane
	// first, with every inbound frame except ResponseFrame, and (from the
	// congestion pump, possibly concurrently) with the runner's own congestion
	// ErrorFrames. A panic is recovered and logged. It may Send synchronously and may
	// start goroutines (turns); it should return promptly. ctx is cancelled
	// when the session is torn down.
	HandleFrame(ctx context.Context, f wire.Frame)

	// SettleResponse is called straight from the reader goroutine with each
	// ResponseFrame. It must not block.
	SettleResponse(f *wire.ResponseFrame)

	// Close runs session teardown (cancel turns, then OnSessionEnd), once,
	// after the consumer has stopped. Its ctx is not the session's (which is
	// already cancelled); it carries no deadline of its own.
	Close(ctx context.Context)
}

// Factory builds the adapter for one session, wired to the runner's Emitter.
// The session id arrives inside the SessionStart frame, so it is not a
// parameter.
type Factory func(e Emitter) Adapter

// Options bound the lanes; zero means the default.
type Options struct {
	BulkMax     int // DefaultBulkMax when 0
	PriorityMax int // DefaultPriorityMax when 0
	// LogContext is the context the runner's own lines are logged with
	// outside Run's ctx (a lane overflow): the session's, so they carry its
	// identity. context.Background when nil; Serve sets it to its ctx.
	LogContext context.Context
}

// lowWatermarkFrac is where a congestion episode ends: the lane has drained to
// this fraction of its bound (Python's _LOW_WATERMARK_FRAC).
const lowWatermarkFrac = 0.5

// The congestion messages, as Python words them.
const (
	inboundDropMessage  = "voqalize: inbound queue full; dropping data frames until consumer catches up"
	outboundDropMessage = "voqalize: outbound queue full; dropping data frames until wire catches up"
)

// lanes is a priority lane (bypasses queued data) plus a bounded bulk lane
// that sheds droppable frames (Python's _Lanes).
type lanes struct {
	priorityMax int
	bulkMax     int
	label       string
	priority    []wire.Frame
	bulk        []wire.Frame
}

// put queues f. queued is false when f was shed under backpressure; err is
// non-nil when the priority lane overflowed, which is a bug.
func (l *lanes) put(f wire.Frame) (queued bool, err error) {
	if IsPriority(f) {
		if len(l.priority) >= l.priorityMax {
			return false, fmt.Errorf("%s priority lane overflow at %d — bug", l.label, l.priorityMax)
		}
		l.priority = append(l.priority, f)
		return true, nil
	}
	if len(l.bulk) >= l.bulkMax && IsDroppable(f) {
		return false, nil
	}
	l.bulk = append(l.bulk, f)
	return true, nil
}

func (l *lanes) pop() (wire.Frame, bool) {
	if len(l.priority) > 0 {
		f := l.priority[0]
		l.priority[0] = nil
		l.priority = l.priority[1:]
		return f, true
	}
	if len(l.bulk) > 0 {
		f := l.bulk[0]
		l.bulk[0] = nil
		l.bulk = l.bulk[1:]
		return f, true
	}
	return nil, false
}

func (l *lanes) empty() bool { return len(l.priority) == 0 && len(l.bulk) == 0 }

func (l *lanes) depth() int { return len(l.priority) + len(l.bulk) }

// Runner is one session's lanes and consumer (Python's SessionRunner). It
// implements Emitter for its adapter.
type Runner struct {
	adapter Adapter
	logCtx  context.Context // Options.LogContext

	mu           sync.Mutex
	in           lanes
	out          lanes
	lowWatermark int
	// Edge-triggered congestion flags (one ErrorFrame per episode).
	inCongested  bool
	outCongested bool
	errMessages  []string
	failure      error // a lane overflowed (a bug): the session fails

	inReady  chan struct{} // cap 1: the inbound lanes got a frame
	outReady chan struct{} // cap 1: the outbound lanes went empty → non-empty
	errReady chan struct{} // cap 1: a congestion message is waiting
	failed   chan struct{} // closed on failure
	started  chan struct{} // closed once the consumer dispatched a frame, or ended
	done     chan struct{} // closed once torn down

	runOnce     sync.Once
	startedOnce sync.Once
}

// New builds a runner and its adapter (via f, with the runner as Emitter).
// Nothing runs until Run.
func New(f Factory, opts Options) *Runner {
	bulkMax := opts.BulkMax
	if bulkMax <= 0 {
		bulkMax = DefaultBulkMax
	}
	priorityMax := opts.PriorityMax
	if priorityMax <= 0 {
		priorityMax = DefaultPriorityMax
	}
	logCtx := opts.LogContext
	if logCtx == nil {
		logCtx = context.Background()
	}
	r := &Runner{
		logCtx:       logCtx,
		in:           lanes{priorityMax: priorityMax, bulkMax: bulkMax, label: "inbound"},
		out:          lanes{priorityMax: priorityMax, bulkMax: bulkMax, label: "outbound"},
		lowWatermark: max(1, int(float64(bulkMax)*lowWatermarkFrac)),
		inReady:      make(chan struct{}, 1),
		outReady:     make(chan struct{}, 1),
		errReady:     make(chan struct{}, 1),
		failed:       make(chan struct{}),
		started:      make(chan struct{}),
		done:         make(chan struct{}),
	}
	// Built last: it captures r as its Emitter.
	r.adapter = f(r)
	return r
}

func signal(c chan struct{}) {
	select {
	case c <- struct{}{}:
	default:
	}
}

// Enqueue hands the runner one inbound frame from the transport reader. A
// ResponseFrame goes straight to Adapter.SettleResponse; anything else is put
// on the inbound lanes (or shed, see the package doc). Never blocks.
func (r *Runner) Enqueue(f wire.Frame) {
	if resp, ok := f.(*wire.ResponseFrame); ok {
		r.adapter.SettleResponse(resp)
		return
	}
	if f == nil {
		return
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	queued, err := r.in.put(f)
	switch {
	case err != nil:
		r.failLocked(err)
	case !queued:
		r.notifyDropLocked(&r.inCongested, inboundDropMessage)
	default:
		signal(r.inReady)
	}
}

// Send implements Emitter: it queues f on the outbound lanes and signals
// Ready when they go from empty to non-empty.
func (r *Runner) Send(f wire.Frame) {
	if f == nil {
		return
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	wasEmpty := r.out.empty()
	queued, err := r.out.put(f)
	switch {
	case err != nil:
		r.failLocked(err)
	case !queued:
		r.notifyDropLocked(&r.outCongested, outboundDropMessage)
	case wasEmpty:
		signal(r.outReady)
	}
}

// failLocked ends the session on a lane overflow. Python raises here, which
// ends the session from the reader (inbound) or fails the brain's call
// (outbound); a Go runner cannot panic out of a goroutine it does not own, so
// it logs and ends the session.
func (r *Runner) failLocked(err error) {
	slog.ErrorContext(r.logCtx, "voqalize: session failed", "err", err)
	if r.failure == nil {
		r.failure = err
		close(r.failed)
	}
}

func (r *Runner) notifyDropLocked(congested *bool, message string) {
	if *congested {
		return
	}
	*congested = true
	r.errMessages = append(r.errMessages, message)
	signal(r.errReady)
}

// Ready returns a channel that receives a value (capacity 1, coalesced)
// whenever the outbound lanes go from empty to non-empty: the writer's cue to
// drain them with PopOut.
func (r *Runner) Ready() <-chan struct{} {
	return r.outReady
}

// PopOut takes the next outbound frame, priority lane first; ok is false when
// both lanes are empty.
func (r *Runner) PopOut() (f wire.Frame, ok bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	f, ok = r.out.pop()
	// Re-check the edge-triggered flag here, so an outbound-heavy session with
	// no inbound traffic can still clear.
	if r.outCongested && r.out.depth() <= r.lowWatermark {
		r.outCongested = false
	}
	return f, ok
}

func (r *Runner) popIn() (wire.Frame, bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.in.pop()
}

// Run runs the consumer (and the congestion-error pump) until the session
// ends: an End or Cancel frame has been handled, or ctx is cancelled. It then
// tears down (Adapter.Close) and returns. It returns nil when the session
// ended by End or Cancel, else ctx's error (or the error a lane overflow
// failed the session with). Run may be called once.
func (r *Runner) Run(ctx context.Context) error {
	err := errors.New("voqalize: runner.Run called twice")
	r.runOnce.Do(func() { err = r.run(ctx) })
	return err
}

func (r *Runner) run(ctx context.Context) error {
	sctx, cancel := context.WithCancel(ctx)
	defer cancel()

	pumpDone := make(chan struct{})
	go func() {
		defer close(pumpDone)
		r.pump(sctx)
	}()

	ended := false
	var failure error
consume:
	for {
		f, ok := r.popIn()
		if !ok {
			select {
			case <-r.inReady:
				continue
			case <-sctx.Done():
				break consume
			case <-r.failed:
				break consume
			}
		}
		// The session may have ended while f sat queued (the socket closed,
		// or ctx was cancelled): Python cancels its feeder there, so nothing
		// still queued reaches the adapter.
		if sctx.Err() != nil {
			break consume
		}
		r.markStarted()
		r.handle(sctx, f)
		r.mu.Lock()
		if r.inCongested && r.in.depth() <= r.lowWatermark {
			r.inCongested = false
		}
		failure = r.failure
		r.mu.Unlock()
		// Both are terminal. The difference is the lane they rode in on:
		// Cancel bypassed whatever was queued, End drained behind it.
		switch f.(type) {
		case *wire.EndFrame, *wire.CancelFrame:
			ended = true
			break consume
		}
		if failure != nil {
			break consume
		}
	}

	// Teardown: stop the pump, close the adapter, wait for the pump.
	r.markStarted()
	cancel()
	r.closeAdapter(context.WithoutCancel(ctx))
	<-pumpDone
	close(r.done)

	r.mu.Lock()
	failure = r.failure
	r.mu.Unlock()
	switch {
	case ended:
		return nil
	case failure != nil:
		return failure
	default:
		return ctx.Err()
	}
}

// pump delivers the congestion ErrorFrames (Python's _error_pump).
func (r *Runner) pump(ctx context.Context) {
	for {
		r.mu.Lock()
		msgs := r.errMessages
		r.errMessages = nil
		r.mu.Unlock()
		for _, m := range msgs {
			if ctx.Err() != nil {
				return
			}
			r.handle(ctx, &wire.ErrorFrame{Code: wire.ErrorCodeOverload, Message: m, Fatal: false})
		}
		select {
		case <-r.errReady:
		case <-ctx.Done():
			return
		}
	}
}

// handle calls Adapter.HandleFrame, logging (not propagating) a panic, as
// Python's feeder logs an exception and goes on.
func (r *Runner) handle(ctx context.Context, f wire.Frame) {
	defer func() {
		if p := recover(); p != nil {
			slog.ErrorContext(ctx, "voqalize: adapter.HandleFrame panicked",
				"frame", fmt.Sprintf("%T", f), "panic", p, "stack", string(debug.Stack()))
		}
	}()
	r.adapter.HandleFrame(ctx, f)
}

func (r *Runner) closeAdapter(ctx context.Context) {
	defer func() {
		if p := recover(); p != nil {
			slog.ErrorContext(ctx, "voqalize: adapter.Close panicked", "panic", p, "stack", string(debug.Stack()))
		}
	}()
	r.adapter.Close(ctx)
}

func (r *Runner) markStarted() { r.startedOnce.Do(func() { close(r.started) }) }

// Started is closed once the consumer has handed its first frame to
// Adapter.HandleFrame (before the call returns), or the runner ended without
// one. A caller that tears sessions down waits on it first, as Python's
// feeder task gets its first step before a reconnect's connect completes:
// a session opened on a connection then has the SessionStart it was opened
// with dispatched before the teardown cancels it, instead of being closed
// with that frame still queued.
func (r *Runner) Started() <-chan struct{} {
	return r.started
}

// Done is closed once the session has ended and the adapter is closed.
func (r *Runner) Done() <-chan struct{} {
	return r.done
}

// IsPriority reports whether f rides the priority lane, ahead of queued data:
// SessionStart, Interruption and Cancel.
func IsPriority(f wire.Frame) bool {
	switch f.(type) {
	case *wire.SessionStartFrame, *wire.InterruptionFrame, *wire.CancelFrame:
		return true
	}
	return false
}

// IsDroppable reports whether a full bulk lane may shed f: speech chunks and
// RTVI messages, the two unbounded flows.
func IsDroppable(f wire.Frame) bool {
	switch f.(type) {
	case *wire.SpeechChunkFrame, *wire.RTVIFrame:
		return true
	}
	return false
}
