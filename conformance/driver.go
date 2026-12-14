package conformance

import (
	"context"
	"time"

	"github.com/voqalize/voqalize-go/wire"
)

// The conformance backchannel. The wire never carries the brain's committed
// conversation, so the driver reuses the RTVI tunnel: it sends a client-message
// named ConformanceDumpEvent, and a conformance-aware brain answers with a
// ui-command named ConformanceStateAction carrying its committed state.
const (
	ConformanceDumpEvent   = "__voqal.conformance.dump"
	ConformanceStateAction = "__voqal.conformance.state"
)

// VoqalizeDriver drives a brain over one direct session, standing in for
// Voqalize: it mints a turn id per stimulus, plays each speech unit out and
// finalizes it with heard-truth text, cuts a barge-in with the interruption
// watermark, honours SpeechCancel, answers every configure request, and
// records everything the brain sends.
//
//	d := NewVoqalizeDriver(conn, sid)
//	d.Open(ctx)
//	d.StartSession(ctx, StartOptions{})        // the brain greets
//	turn, _ := d.UserSays(ctx, "hi", TurnOptions{})
//	d.EndSession(ctx, 0)
//	d.Close()
//
// A turn is over when every speech unit it opened has closed and the brain has
// then been quiet for QuietFor: the wire has no "the brain is done" frame.
// Waits are soft, as in Python: a timeout returns what was observed so far,
// and only a failure to send (or ctx ending) is an error.
//
// The exported fields configure the driver. They may be changed between
// driver calls on the goroutine that drives the session (the reader goroutine
// reads them under the driver's lock), so a scenario can set HeardOnCancel
// after Connect. The methods returning recorded frames return copies.
type VoqalizeDriver struct {
	// DefaultTimeout bounds each wait that is given no timeout (5 s).
	DefaultTimeout time.Duration
	// QuietFor is how long the brain must stay quiet for a turn to count as
	// over (250 ms).
	QuietFor time.Duration
	// Reject lists ops to refuse, op name ("configure") → the reason
	// Voqalize gives.
	Reject map[string]string
	// RejectCodes is the kind each refusal names, op name → code. An op
	// refused without one plays a Voqalize that predates the code.
	RejectCodes map[string]wire.ErrorCode
	// Withhold lists ops to leave unanswered: a Voqalize that stopped
	// answering mid-call.
	Withhold map[string]bool
	// Capabilities is what SessionStart advertises: all five by default.
	// Change it before StartSession to play an older Voqalize; without
	// wire.CapabilitySpeechCancel a SpeechCancel is recorded and ignored.
	Capabilities []wire.Capability
	// HeardOnCancel is the heard text a cancelled unit is finalized with. The
	// default is everything that arrived before the cut (u.Text()).
	HeardOnCancel func(u SpeechObs) string
}

// NewVoqalizeDriver returns a driver for one session over conn, with the
// defaults above. Call Open to dial.
func NewVoqalizeDriver(conn *DirectConnection, sessionID string) *VoqalizeDriver {
	panic("voqalize: not implemented")
}

// SessionID returns the session id the driver plays.
func (d *VoqalizeDriver) SessionID() string {
	panic("voqalize: not implemented")
}

// Open dials the brain and starts the reader.
func (d *VoqalizeDriver) Open(ctx context.Context) error {
	panic("voqalize: not implemented")
}

// Close stops the reader and closes the socket.
func (d *VoqalizeDriver) Close() error {
	panic("voqalize: not implemented")
}

// StartOptions configures StartSession; zero values are the defaults.
type StartOptions struct {
	// Init is the session's init data; nil sends {}.
	Init wire.JSON
	// NoFinalize leaves the greeting unfinalized (Python finalize_greeting=False).
	NoFinalize bool
	// GreetingTimeout bounds the wait for the greeting (3 s).
	GreetingTimeout time.Duration
	// QuietFor overrides the driver's QuietFor for this turn.
	QuietFor time.Duration
}

// StartSession sends SessionStart (turn 1, advertising Capabilities) and, if
// the brain greets, plays out and finalizes that turn. It returns the greeting
// turn, or nil if the brain did not greet within the timeout.
func (d *VoqalizeDriver) StartSession(ctx context.Context, opts StartOptions) (*Turn, error) {
	panic("voqalize: not implemented")
}

// TurnOptions configures UserSays; zero values are the defaults.
type TurnOptions struct {
	// Timeout bounds the wait for the turn (DefaultTimeout).
	Timeout time.Duration
	// NoFinalize leaves the turn's units unfinalized (Python finalize=False).
	NoFinalize bool
	// QuietFor overrides the driver's QuietFor for this turn.
	QuietFor time.Duration
	// Language is the tag the recognizer says it heard the turn in.
	Language string
}

// UserSays drives one user turn: it sends UserMessage, plays out the brain's
// response and finalizes each spoken unit with heard-truth text (what the
// brain sent).
func (d *VoqalizeDriver) UserSays(ctx context.Context, text string, opts TurnOptions) (*Turn, error) {
	panic("voqalize: not implemented")
}

// IdleOptions configures UserIdle; zero values are the defaults.
type IdleOptions struct {
	// Level is the escalation level (1).
	Level uint32
	// Idle is the silence reported (30 s).
	Idle time.Duration
	// Timeout bounds the wait for the turn (DefaultTimeout).
	Timeout time.Duration
	// NoFinalize leaves the turn's units unfinalized.
	NoFinalize bool
	// QuietFor overrides the driver's QuietFor for this turn.
	QuietFor time.Duration
}

// UserIdle drives an idle trigger: Voqalize opens a fresh turn because the user
// went silent (UserIdle). It plays out the brain's response like a spoken
// turn, or observes an empty turn if the brain stays silent.
func (d *VoqalizeDriver) UserIdle(ctx context.Context, opts IdleOptions) (*Turn, error) {
	panic("voqalize: not implemented")
}

// BargeInOptions configures BargeIn; zero values are the defaults.
type BargeInOptions struct {
	// SpeakDelay is how long to let the brain speak (or, with NoWaitForSpeech,
	// to wait) before barging (150 ms).
	SpeakDelay time.Duration
	// NoWaitForSpeech barges after SpeakDelay whether or not the brain has
	// spoken: a barge before any audio played (Python wait_for_speech=False).
	NoWaitForSpeech bool
	// WaitForComplete waits until the cut unit's bracket has closed before
	// barging its playout.
	WaitForComplete bool
	// HeardPrefix, when set, is the heard text the cut unit is finalized
	// with; nil means what arrived before the cut.
	HeardPrefix *string
	// Interrupts is how many Interruption frames to send back-to-back (1).
	Interrupts int
	// Timeout bounds each wait (DefaultTimeout).
	Timeout time.Duration
}

// BargeIn drives a user barge-in: it starts a turn, lets the brain begin
// speaking, raises the interruption watermark through that turn, waits for the
// brain to go quiet, then finalizes the cut unit with a partial heard-truth,
// returned as Turn.Heard. Nothing comes back for the watermark: it is state,
// not an event.
func (d *VoqalizeDriver) BargeIn(ctx context.Context, text string, opts BargeInOptions) (*Turn, error) {
	panic("voqalize: not implemented")
}

// NextTurn mints the next turn id: Voqalize stamps every stimulus it commits.
func (d *VoqalizeDriver) NextTurn() uint64 {
	panic("voqalize: not implemented")
}

// SendRTVI sends one app→brain RTVI message. data is any value wire.NewJSON
// accepts (nil sends null); id is the RTVI correlation id, or nil. Nothing is
// waited for: an app message opens no turn.
func (d *VoqalizeDriver) SendRTVI(ctx context.Context, typ wire.RTVIType, data any, id *string) error {
	panic("voqalize: not implemented")
}

// SendUIEvent sends one app→brain ui-event, {"event": event, "payload":
// payload}: what client.sendUIEvent puts on the wire. A nil payload sends {}.
func (d *VoqalizeDriver) SendUIEvent(ctx context.Context, event string, payload any) error {
	panic("voqalize: not implemented")
}

// SendClientMessage sends an RTVI client-message in the {"t": t, "d": d} shape
// a stock pipecat client sends. A nil d sends {}.
func (d *VoqalizeDriver) SendClientMessage(ctx context.Context, t string, data any) error {
	panic("voqalize: not implemented")
}

// SendCancel sends Cancel with reason (nil for none).
func (d *VoqalizeDriver) SendCancel(ctx context.Context, reason *string) error {
	panic("voqalize: not implemented")
}

// EndSession sends End and waits (timeout, or DefaultTimeout when 0) for the
// brain to close the socket.
func (d *VoqalizeDriver) EndSession(ctx context.Context, timeout time.Duration) error {
	panic("voqalize: not implemented")
}

// WaitClosed waits (timeout, or DefaultTimeout when 0) for the brain to close
// the socket and returns the close code: 0 if it has not closed, or closed
// without one.
func (d *VoqalizeDriver) WaitClosed(ctx context.Context, timeout time.Duration) int {
	panic("voqalize: not implemented")
}

// CollectUICommands waits (timeout, or DefaultTimeout when 0) until at least
// minCount UI commands have arrived, and returns them all: each is a
// ui-command's data, {"command": ..., "payload": {...}}.
func (d *VoqalizeDriver) CollectUICommands(ctx context.Context, minCount int, timeout time.Duration) []wire.JSON {
	panic("voqalize: not implemented")
}

// DumpConversation asks a cooperating brain to echo its committed state over
// the backchannel (it sends the ConformanceDumpEvent client message) and
// returns the payload of the ConformanceStateAction ui-command it answers
// with. It is an error if none arrives within timeout (or DefaultTimeout when
// 0).
func (d *VoqalizeDriver) DumpConversation(ctx context.Context, timeout time.Duration) (wire.JSON, error) {
	panic("voqalize: not implemented")
}

// CloseCode returns the code the brain closed the socket with; 0 while it is
// open or when it closed without one.
func (d *VoqalizeDriver) CloseCode() int {
	panic("voqalize: not implemented")
}

// Log returns every frame the brain sent, in arrival order.
func (d *VoqalizeDriver) Log() []Recorded {
	panic("voqalize: not implemented")
}

// RTVI returns every RTVI frame the brain sent.
func (d *VoqalizeDriver) RTVI() []*wire.RTVIFrame {
	panic("voqalize: not implemented")
}

// UICommands returns the data of every ui-command the brain sent whose data is
// a JSON object.
func (d *VoqalizeDriver) UICommands() []wire.JSON {
	panic("voqalize: not implemented")
}

// Errors returns every Error frame the brain sent.
func (d *VoqalizeDriver) Errors() []*wire.ErrorFrame {
	panic("voqalize: not implemented")
}

// Requests returns every configure request the brain made, in wire order.
func (d *VoqalizeDriver) Requests() []*wire.ConfigureRequest {
	panic("voqalize: not implemented")
}

// Cancels returns every SpeechCancel the brain sent, honoured or not.
func (d *VoqalizeDriver) Cancels() []*wire.SpeechCancelFrame {
	panic("voqalize: not implemented")
}

// Steps returns every TurnStep the brain sent: recorded and never answered,
// as Voqalize does.
func (d *VoqalizeDriver) Steps() []*wire.TurnStepFrame {
	panic("voqalize: not implemented")
}

// Turns returns the driver's observation of every turn, by turn id.
func (d *VoqalizeDriver) Turns() map[uint64]TurnObs {
	panic("voqalize: not implemented")
}
