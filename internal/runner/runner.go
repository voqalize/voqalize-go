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
//   - End or Cancel, once handled, ends the session: the runner closes the
//     adapter and Run returns.
package runner

import (
	"context"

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
	// first, with every inbound frame except ResponseFrame, and with the
	// runner's own congestion ErrorFrames. It may Send synchronously and may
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
}

// Runner is one session's lanes and consumer (Python's SessionRunner). It
// implements Emitter for its adapter.
type Runner struct {
	_ struct{}
}

// New builds a runner and its adapter (via f, with the runner as Emitter).
// Nothing runs until Run.
func New(f Factory, opts Options) *Runner {
	panic("voqalize: not implemented")
}

// Enqueue hands the runner one inbound frame from the transport reader. A
// ResponseFrame goes straight to Adapter.SettleResponse; anything else is put
// on the inbound lanes (or shed, see the package doc). Never blocks.
func (r *Runner) Enqueue(f wire.Frame) {
	panic("voqalize: not implemented")
}

// Send implements Emitter: it queues f on the outbound lanes and signals
// Ready when they go from empty to non-empty.
func (r *Runner) Send(f wire.Frame) {
	panic("voqalize: not implemented")
}

// Ready returns a channel that receives a value (capacity 1, coalesced)
// whenever the outbound lanes go from empty to non-empty: the writer's cue to
// drain them with PopOut.
func (r *Runner) Ready() <-chan struct{} {
	panic("voqalize: not implemented")
}

// PopOut takes the next outbound frame, priority lane first; ok is false when
// both lanes are empty.
func (r *Runner) PopOut() (f wire.Frame, ok bool) {
	panic("voqalize: not implemented")
}

// Run runs the consumer (and the congestion-error pump) until the session
// ends: an End or Cancel frame has been handled, or ctx is cancelled. It then
// tears down (Adapter.Close) and returns. It returns nil when the session
// ended by End or Cancel, else ctx's error.
func (r *Runner) Run(ctx context.Context) error {
	panic("voqalize: not implemented")
}

// Done is closed once the session has ended and the adapter is closed.
func (r *Runner) Done() <-chan struct{} {
	panic("voqalize: not implemented")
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
