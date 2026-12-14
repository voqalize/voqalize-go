package voqalize

import (
	"context"
	"time"

	"github.com/voqalize/voqalize-go/wire"
)

// RequestTimeout is how long a request to Voqalize waits for its answer:
// Session.Configure waits this long for its Response, and Session.CancelSpeech
// for its unit's Finalize. Python: REQUEST_TIMEOUT_S = 10.0.
const RequestTimeout = 10 * time.Second

// Session is the capability handle passed to every hook: it emits to the wire
// and owns the in-flight machinery whose lifetime is exactly the socket.
// Conversation history, model context and domain state have a different
// lifetime and belong to the brain.
//
// The SDK makes the Session; a brain never builds one. Its methods are safe
// for concurrent use, and the ones that send (SendRTVI, Dispatch, End) never
// block: called inside a turn, what they send reaches the wire in the order
// the turn runs, so it cannot jump ahead of speech already spoken.
//
// The turn tag (the turn id SendRTVI and Dispatch annotate their frame with,
// for traces) comes only from the Session handed to that turn's speaking hook
// (OnUserMessage, OnUserIdle): each turn gets its own. The Session other hooks
// get (OnSessionStart, Greet, OnRTVI, OnFinalize, OnError, OnSessionEnd) is
// the session's untagged one, and a Session stored from one of them, or from
// an earlier turn, keeps its own tag: calling it inside a later turn sends no
// turn id (or the earlier turn's). Use the Session the current hook was
// handed.
type Session struct {
	c *sessionCore
	// turn is the turn a speaking hook was handed this Session for (Python's
	// _current_turn context variable): what SendRTVI annotates its frame with.
	// Nil outside a turn.
	turn *uint64
}

// ID returns the session id Voqalize assigned.
func (s *Session) ID() string {
	return s.c.id
}

// AgentID returns the agent this session was signed for, from the
// connection's verified token (the same value the BrainFactory got in
// [Identity]). Empty when nothing verified one (AllowUnverified). Branch on it
// when one brain serves several agents; to refuse every other agent, set
// ExpectAgent.
func (s *Session) AgentID() string {
	return s.c.agentID
}

// Init returns the opaque init data Voqalize was handed at connect, as JSON
// text ({} when there was none). Read your own keys out of it with
// Init().Decode(&v); the SDK never interprets it.
func (s *Session) Init() wire.JSON {
	if s.c.init == nil {
		return wire.JSON("{}")
	}
	return append(wire.JSON(nil), s.c.init...)
}

// Capabilities returns what this Voqalize honours beyond the wire version's
// baseline, as it said when the session opened, sorted by value. Read the
// Can* methods rather than this set.
func (s *Session) Capabilities() []wire.Capability {
	return append([]wire.Capability(nil), s.c.caps...)
}

// CanCancelSpeech reports whether this Voqalize honours CancelSpeech. Fixed for
// the session's life.
func (s *Session) CanCancelSpeech() bool {
	return s.c.has(wire.CapabilitySpeechCancel)
}

// CanConfigureStrings reports whether this Voqalize reads a voice or language
// given as a string ("aurivox-1/ananya", "en-IN") in a configure request.
// Fixed for the session's life.
func (s *Session) CanConfigureStrings() bool {
	return s.c.has(wire.CapabilityStringConfig)
}

// CanLate reports whether this Voqalize honours wire.LateConfig. Fixed for the
// session's life.
func (s *Session) CanLate() bool {
	return s.c.has(wire.CapabilityLate)
}

// CanRedial reports whether this Voqalize honours wire.RedialConfig with
// Enabled: when the brain's socket drops without a hang-up, it dials the brain
// again for the same session. Fixed for the session's life.
func (s *Session) CanRedial() bool {
	return s.c.has(wire.CapabilityRedial)
}

// CanReportSteps reports whether this Voqalize records turn steps. Fixed for
// the session's life.
func (s *Session) CanReportSteps() bool {
	return s.c.has(wire.CapabilityTurnSteps)
}

// SendRTVI sends one RTVI message to the app. It never blocks.
//
// data is any value NewJSON accepts (a wire.JSON is sent as is); nil sends
// null. id is RTVI's correlation id: quote back the message you are answering
// (msg.ID), or pass nil. Only the five brain-to-app types
// (wire.RTVITypeServerMessage, ServerResponse, ErrorResponse, UICommand,
// UIJobGroup) may be sent; any other type is a *WireError, and data NewJSON
// cannot encode is its error. Nothing is sent when it returns an error.
//
// The frame carries the turn id of the turn whose speaking hook was handed
// this Session, and none from any other Session (see [Session]); a Session
// stored earlier, say from OnSessionStart, sends no turn id.
func (s *Session) SendRTVI(typ wire.RTVIType, data any, id *string) error {
	return s.sendRTVI(typ, data, id)
}

// Dispatch sends an action to the app. It never blocks, and nothing comes
// back. It is SendRTVI(wire.RTVITypeUICommand, {"command": <the action's wire
// name>, "payload": ActionPayload(a)}, nil): RTVI's own ui-command, which a
// pipecat client reads with useUICommandHandler. An answer is an ordinary
// client-message arriving at OnRTVI. It returns ActionPayload's error. Its
// frame is tagged with a turn as SendRTVI's is: only from the Session handed
// to that turn's speaking hook.
func (s *Session) Dispatch(a Action) error {
	return s.dispatch(a)
}

// End hangs up. Callable from anywhere; idempotent; never blocks.
//
// To say goodbye first, speak it and then call End: Speaker calls return only
// after the SDK consumed them, so that order is the order on the wire, and
// Voqalize ends on a control frame that lets what was already spoken play out.
// reason is logged locally ("agent_ended" when empty) and does not cross the
// wire.
func (s *Session) End(reason string) {
	s.c.end(reason)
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
//   - If the Finalize has not arrived within RequestTimeout it returns an
//     error wrapping context.DeadlineExceeded; the unit then counts as still
//     open, so close it with End as usual (an End the hook already made for
//     it is sent now).
//   - If ctx ends first (a barge-in cutting the turn, or the caller's own
//     deadline) it returns ctx's error and the cancel stays in force, as a
//     cancelled Python task leaves it; the unit's Finalize still reaches
//     OnFinalize. If the session ends first, it returns an error.
//
// Safe from a turn, from OnRTVI or a goroutine of your own; not from
// OnFinalize or OnError for a different unit (they run in line with incoming
// frames, so the Finalize this waits for would queue behind them).
func (s *Session) CancelSpeech(ctx context.Context, speechID int64) (Finalize, error) {
	return s.c.cancelSpeech(ctx, speechID)
}

// Configure overrides the session's configuration. Brain → Voqalize.
//
// The session opened on the configuration supplied to sessions.connect,
// resolved over Voqalize's defaults. The brain may change it from
// OnSessionStart or later: the user switched language, the line got noisy,
// this one needs longer to think. A request made in OnSessionStart reaches the
// wire before the first word of the greeting.
//
//	err := s.Configure(ctx, wire.Config{
//		STT: &wire.STTConfig{Languages: []string{"ta"}},
//		TTS: &wire.TTSConfig{Language: new("ta"), Voice: new("aurivox-1/meera")},
//	})
//
// Both language legs, always: cfg.Validate refuses one without the other,
// because half a language change is silent. They may differ.
//
// Where each change lands: tts at the next speech unit; stt languages and
// model once the open turn commits; stt patience at once, including the pause
// already running; idle immediately; redial immediately and for the rest of
// the call; late from the next turn.
//
// It returns nil when Voqalize took the change whole, which is not the same as
// it being audible yet. Otherwise, before anything is sent:
//
//   - cfg.Validate's *wire.ConfigError when the configuration is one the
//     runtime would refuse;
//   - an *UnsupportedError when it names a voice or a language and this
//     Voqalize does not read strings (CanConfigureStrings), turns redial on
//     without CanRedial, or sets Late at all without CanLate;
//
// and after sending:
//
//   - a *RequestRejected when Voqalize refused it: nothing in the request
//     applied, and the call is still wholly in the state it was in;
//   - an error wrapping context.DeadlineExceeded when no answer came within
//     RequestTimeout, so whether it applied is unknown;
//   - ctx's error when ctx ended first (a barge-in cutting the turn), or an
//     error when the session ended first.
//
// The answer bypasses the frame lanes, so Configure is safe from any hook,
// including a speaking hook fed by the socket the answer arrives on.
func (s *Session) Configure(ctx context.Context, cfg wire.Config) error {
	return s.c.configure(ctx, cfg)
}

// ReportStep tells Voqalize about one piece of work the brain did for a turn:
// a model request, a tool, a database query, an API or MCP call. It never
// blocks, and nothing comes back.
//
// Voqalize keeps it in the call record beside the turn, so where a slow or
// expensive turn spent its time and tokens can be read from the call without
// the brain's logs. Report it when the work ends:
//
//	started := time.Now()
//	rows, err := db.Query(ctx, q)
//	s.ReportStep(voqalize.TurnStep{
//		Kind: "database", Name: "orders",
//		Duration: time.Since(started),
//		Counts:   map[string]uint64{"rows": uint64(len(rows))},
//	}, nil)
//
// Facts about the work only: no prompt, no arguments, no result, no prices.
//
// turnID names the turn the step belongs to; nil means the turn whose speaking
// hook was handed this Session (see [Session]), which is right inside
// OnUserMessage or OnUserIdle, deferred calls included. A step whose Start is
// nil began Duration before now.
//
//   - Without CanReportSteps it returns an *UnsupportedError before sending
//     anything.
//   - It is an error to call it on a Session no turn was handed with a nil
//     turnID, and for a step with no Start on a turn this session no longer
//     remembers the start of (it remembers the newest 32).
func (s *Session) ReportStep(step TurnStep, turnID *uint64) error {
	return s.reportStep(step, turnID)
}
