package voqalize

import (
	"context"
	"time"

	"github.com/voqalize/voqalize-go/wire"
)

// RequestTimeout is how long a request to Voqalize waits for its answer:
// Session.CancelSpeech waits this long for its unit's Finalize (and, in phase
// 2, Session.Configure for its Response). Python: REQUEST_TIMEOUT_S = 10.0.
const RequestTimeout = 10 * time.Second

// Session is the capability handle passed to every hook: it emits to the wire
// and owns the in-flight machinery whose lifetime is exactly the socket.
// Conversation history, model context and domain state have a different
// lifetime and belong to the brain.
//
// The SDK makes the Session; a brain never builds one. Its methods are safe
// for concurrent use, and the ones that send (SendRTVI, Dispatch, End) never
// block: called inside a turn, what they send reaches the wire in the order
// the turn runs, so it cannot jump ahead of speech already spoken, and it is
// annotated with that turn for traces.
type Session struct {
	_ struct{}
}

// ID returns the session id Voqalize assigned.
func (s *Session) ID() string {
	panic("voqalize: not implemented")
}

// AgentID returns the agent this session was signed for, from the
// connection's verified token (the same value the BrainFactory got in
// [Identity]). Empty when nothing verified one (AllowUnverified). Branch on it
// when one brain serves several agents; to refuse every other agent, set
// ExpectAgent.
func (s *Session) AgentID() string {
	panic("voqalize: not implemented")
}

// Init returns the opaque init data Voqalize was handed at connect, as JSON
// text ({} when there was none). Read your own keys out of it with
// Init().Decode(&v); the SDK never interprets it.
func (s *Session) Init() wire.JSON {
	panic("voqalize: not implemented")
}

// Capabilities returns what this Voqalize honours beyond the wire version's
// baseline, as it said when the session opened, sorted by value. Read the
// Can* methods rather than this set.
func (s *Session) Capabilities() []wire.Capability {
	panic("voqalize: not implemented")
}

// CanCancelSpeech reports whether this Voqalize honours CancelSpeech. Fixed for
// the session's life.
func (s *Session) CanCancelSpeech() bool {
	panic("voqalize: not implemented")
}

// CanConfigureStrings reports whether this Voqalize reads a voice or language
// given as a string ("aurivox-1/ananya", "en-IN") in a configure request.
// Fixed for the session's life.
func (s *Session) CanConfigureStrings() bool {
	panic("voqalize: not implemented")
}

// CanLate reports whether this Voqalize honours wire.LateConfig. Fixed for the
// session's life.
func (s *Session) CanLate() bool {
	panic("voqalize: not implemented")
}

// CanRedial reports whether this Voqalize honours wire.RedialConfig with
// Enabled: when the brain's socket drops without a hang-up, it dials the brain
// again for the same session. Fixed for the session's life.
func (s *Session) CanRedial() bool {
	panic("voqalize: not implemented")
}

// CanReportSteps reports whether this Voqalize records turn steps. Fixed for
// the session's life.
func (s *Session) CanReportSteps() bool {
	panic("voqalize: not implemented")
}

// SendRTVI sends one RTVI message to the app. It never blocks.
//
// data is any value NewJSON accepts (a wire.JSON is sent as is); nil sends
// null. id is RTVI's correlation id: quote back the message you are answering
// (msg.ID), or pass nil. Only the five brain-to-app types
// (wire.RTVITypeServerMessage, ServerResponse, ErrorResponse, UICommand,
// UIJobGroup) may be sent; any other type is a *WireError, and data NewJSON
// cannot encode is its error. Nothing is sent when it returns an error.
func (s *Session) SendRTVI(typ wire.RTVIType, data any, id *string) error {
	panic("voqalize: not implemented")
}

// Dispatch sends an action to the app. It never blocks, and nothing comes
// back. It is SendRTVI(wire.RTVITypeUICommand, {"command": <the action's wire
// name>, "payload": ActionPayload(a)}, nil): RTVI's own ui-command, which a
// pipecat client reads with useUICommandHandler. An answer is an ordinary
// client-message arriving at OnRTVI. It returns ActionPayload's error.
func (s *Session) Dispatch(a Action) error {
	panic("voqalize: not implemented")
}

// End hangs up. Callable from anywhere; idempotent; never blocks.
//
// To say goodbye first, speak it and then call End: Speaker calls return only
// after the SDK consumed them, so that order is the order on the wire, and
// Voqalize ends on a control frame that lets what was already spoken play out.
// reason is logged locally ("agent_ended" when empty) and does not cross the
// wire.
func (s *Session) End(reason string) {
	panic("voqalize: not implemented")
}

// CancelSpeech stops one speech unit now, and returns what the user heard of
// it.
//
// Name the unit by the id Speaker.Start returned. Voqalize drops whatever of
// the unit has not played and answers with the unit's Finalize, which this
// returns; OnFinalize still fires for the unit. The turn stays open: this is
// not a barge-in, and the hook may go on to Start a new unit. A cancelled unit
// needs no End, and any Chunk or End for it afterwards is dropped. Today the
// cut stops every unit still playing or queued, each with its own Finalize.
//
//   - A unit that already finished returns its Finalize at once and sends
//     nothing; so does a second cancel of the same unit.
//   - Without CanCancelSpeech it returns an *UnsupportedError before sending
//     anything.
//   - An id this session never opened, or one finalized too long ago (more
//     than 64 units back), is an error.
//   - If the Finalize has not arrived within RequestTimeout (or ctx ends
//     first) it returns an error wrapping context.DeadlineExceeded (or ctx's
//     error); the unit then counts as still open, so close it with End as
//     usual.
//
// Safe from a turn, from OnRTVI or a goroutine of your own; not from
// OnFinalize or OnError for a different unit (they run in line with incoming
// frames, so the Finalize this waits for would queue behind them).
func (s *Session) CancelSpeech(ctx context.Context, speechID int64) (Finalize, error) {
	panic("voqalize: not implemented")
}
