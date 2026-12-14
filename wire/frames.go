package wire

import "time"

// Frame is one wire frame: a pointer to one of the frame structs in this
// package (the Python SDK's Frame marker base). The set is closed: the
// unexported method keeps other packages from adding to it, so
// [WireSerializer] can encode every Frame there is. Dispatch on a Frame with a
// type switch over the pointer types.
type Frame interface {
	isFrame()
}

func (*SessionStartFrame) isFrame() {}
func (*UserMessageFrame) isFrame()  {}
func (*UserIdleFrame) isFrame()     {}
func (*InterruptionFrame) isFrame() {}
func (*FinalizeFrame) isFrame()     {}
func (*SpeechStartFrame) isFrame()  {}
func (*SpeechChunkFrame) isFrame()  {}
func (*SpeechEndFrame) isFrame()    {}
func (*SpeechCancelFrame) isFrame() {}
func (*TurnStepFrame) isFrame()     {}
func (*ConfigureFrame) isFrame()    {}
func (*ResponseFrame) isFrame()     {}
func (*RTVIFrame) isFrame()         {}
func (*EndFrame) isFrame()          {}
func (*CancelFrame) isFrame()       {}
func (*ErrorFrame) isFrame()        {}

// ─── Voqalize → Brain ────────────────────────────────────────────────────────

// SessionStartFrame is the first frame of a session, and the session's first
// turn. Init is opaque customer init data; Capabilities is what this Voqalize
// honours beyond the wire version's baseline. A capability this build does not
// know is dropped on decode rather than refused.
type SessionStartFrame struct {
	SessionID string
	TurnID    uint64
	// Init is the customer's init data as JSON text. Nil reads as {} (Python's
	// default), and an empty init on the wire decodes to {}.
	Init JSON
	// WireVersion is the wire version Voqalize speaks; Python defaults it to
	// [WireVersion], Go does not.
	WireVersion uint32
	// Capabilities is a set: order carries no meaning. Encoded sorted by wire
	// number; decoded in wire order with unknown ones dropped.
	Capabilities []Capability
}

// UserMessageFrame is a committed user stimulus, on a turn of its own.
// Text-only today.
type UserMessageFrame struct {
	TurnID uint64
	Text   string
	// Language is the BCP-47 tag the recognizer heard this utterance in; empty
	// when unknown.
	Language string
}

// UserIdleFrame says the user went silent past the idle timeout and the
// runtime handed the brain the floor to re-engage. Level counts consecutive
// escalations without intervening speech (1 = first nudge, Python's default);
// Idle is the silence elapsed when it fired (idle_ms on the wire).
type UserIdleFrame struct {
	TurnID uint64
	Level  uint32
	Idle   time.Duration
}

// InterruptionFrame is the barge-in watermark: everything through ThroughTurn
// is dead, so the brain stops generating for it. Monotone and
// unacknowledged: a brain that misses one is corrected by the next.
type InterruptionFrame struct {
	ThroughTurn uint64
}

// FinalizeFrame is what the user actually heard of one speech unit, never a
// cross-unit concatenation.
//
// HeardText is a verbatim prefix of the text this unit generated, which is why
// the frame carries nothing else: equal means it played out, shorter means it
// was cut off, and the brain is the end that holds the other half of the
// comparison. voqalize.Finalize makes it for you.
type FinalizeFrame struct {
	SpeechID  uint64
	HeardText string
}

// ─── Brain → Voqalize ────────────────────────────────────────────────────────

// SpeechStartFrame opens one speech unit and binds it to the turn it answers.
type SpeechStartFrame struct {
	SpeechID uint64
	TurnID   uint64
}

// SpeechChunkFrame is one chunk of text within a speech unit.
type SpeechChunkFrame struct {
	SpeechID uint64
	Text     string
}

// SpeechEndFrame closes one speech unit.
type SpeechEndFrame struct {
	SpeechID uint64
}

// SpeechCancelFrame stops one speech unit now and closes it in place of its
// [SpeechEndFrame]. Nothing is acknowledged: the unit's [FinalizeFrame] is the
// answer, carrying what the user heard before the cut. The turn stays open.
// Honoured only when the session advertised [CapabilitySpeechCancel].
type SpeechCancelFrame struct {
	SpeechID uint64
}

// TurnStepFrame is one piece of work the brain did for a turn (a model call, a
// tool, a query), sent when it ends and never acknowledged. A turn is every
// step that names it. Kind and the keys of Counts are open words, documented
// in the wire reference; a count that was not reported is absent, not zero.
// Facts about the work, never its content, and counts, never prices. Recorded
// only when the session advertised [CapabilityTurnSteps].
type TurnStepFrame struct {
	TurnID   uint64
	Kind     string
	Name     string
	Provider string
	// Start is when the step began, after the turn's stimulus (start_ms).
	Start time.Duration
	// Duration is how long it took (duration_ms).
	Duration time.Duration
	// FirstOutput is when its first output came, or nil when not reported
	// (first_output_ms).
	FirstOutput *time.Duration
	Counts      map[string]uint64
}

// ─── The control leg ─────────────────────────────────────────────────────────
//
// One request out, exactly one response back. RequestID names that pair and
// nothing else.

// ConfigureFrame overrides the session's configuration mid-call. Brain →
// Voqalize.
//
// The session already starts from the configuration supplied at connect,
// resolved over Voqalize's defaults. This request may change it at any time.
type ConfigureFrame struct {
	RequestID uint64
	Config    Config
}

// ConfigureRequest is every frame that carries a request. Each has a
// RequestID, and exactly one [ResponseFrame] names it back.
type ConfigureRequest = ConfigureFrame

// ResponseFrame is Voqalize's answer to one request. Detail is empty on
// acceptance.
//
// Code says why a request was rejected, by kind. It is nil on acceptance, and
// from a Voqalize that predates it. Python defaults Accepted to true; Go's
// zero value is false.
type ResponseFrame struct {
	RequestID uint64
	Accepted  bool
	Detail    string
	Code      *ErrorCode
}

// ─── The RTVI plane ──────────────────────────────────────────────────────────

// RTVIFrame is one RTVI message, tunnelled. Data is the RTVI payload and
// travels opaque; ID is RTVI's own correlation id, present on requests and the
// responses that name them.
//
// TurnID annotates traces only. The brain may set it on what it sends; the
// runtime never sets it inbound and never passes it on to the app.
type RTVIFrame struct {
	Type RTVIType
	// Data is the payload as JSON text; nil is Python's None (sent as null).
	Data   JSON
	ID     *string
	TurnID *uint64
}

// ─── Lifecycle ───────────────────────────────────────────────────────────────

// EndFrame is a graceful end-of-session. It rides the bulk lane, draining
// behind data.
type EndFrame struct{}

// CancelFrame is an abrupt session cancel.
type CancelFrame struct {
	// Reason is nil when none was given; an empty reason on the wire decodes
	// to nil.
	Reason *string
}

// ErrorFrame is a non-fatal or fatal error surfaced to the peer. The SDK emits
// one on bulk-lane overflow as a drop-newest congestion signal. Python
// defaults Code to [ErrorCodeInternal]; Go does not.
type ErrorFrame struct {
	Code    ErrorCode
	Message string
	Fatal   bool
}
