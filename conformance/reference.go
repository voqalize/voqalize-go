package conformance

import (
	"context"

	"github.com/voqalize/voqalize-go"
	"github.com/voqalize/voqalize-go/wire"
)

// The command grammar the scenarios speak to the reference brain. A brain
// under test does not need it: the suite probes for it and skips the
// scenarios that need it.
const (
	// GrammarGreetingText is the reference brain's greeting.
	GrammarGreetingText = "hello"
	// GrammarSayPrefix: "say banana" → one unit of speech that says "banana".
	GrammarSayPrefix = "say "
	// GrammarTwo: two units, GrammarTwoFirst then GrammarTwoSecond.
	GrammarTwo       = "two"
	GrammarTwoFirst  = "first"
	GrammarTwoSecond = "second"
	// GrammarCountSlowly: a slow multi-chunk unit, cuttable by a barge-in.
	GrammarCountSlowly = "count slowly"
	// GrammarDoPrefix: "do open_panel" → speak, then dispatch one OpenPanel.
	GrammarDoPrefix = "do "
	// GrammarRaise: fail the turn before speaking a word.
	GrammarRaise = "raise"
	// GrammarSpeakRaisePrefix: "speak then raise ok" → say "ok", then fail.
	GrammarSpeakRaisePrefix = "speak then raise "
	// GrammarStoryPrefix: "tell me beanstalk" → a long story: one heard chunk
	// (StoryOpening), a pause a barge-in lands in, then GrammarStoryTail and
	// GrammarBargeSentinel.
	GrammarStoryPrefix  = "tell me "
	GrammarStoryOpening = "Once upon a time, the story of "
	GrammarStoryTail    = "unfolds to its conclusion. "
	// GrammarCancelPrefix: "cancel after secret" → speak GrammarCancelOpening
	// and "secret. ", cancel the unit, keep streaming a tail the SDK must drop,
	// then say GrammarCancelCorrection on the same turn.
	GrammarCancelPrefix     = "cancel after "
	GrammarCancelOpening    = "Here is a hint: "
	GrammarCancelCorrection = "Let me put that differently."
	// GrammarSilentPrefix: open a unit, stay silent long enough for a barge-in
	// to land before any audio, then speak.
	GrammarSilentPrefix = "wait then "
	// GrammarIdleNudge: the reply to an idle trigger is "still there <level>".
	GrammarIdleNudge = "still there"
	// GrammarBargeSentinel is the tail a barge-in must cut off; its presence in
	// heard text is a failure.
	GrammarBargeSentinel = "NEVER_HEARD_AFTER_BARGE_IN"
)

// StoryOpening returns the exact heard text a mid-story barge-in should leave
// committed for a "tell me <topic>" turn.
func StoryOpening(topic string) string {
	return GrammarStoryOpening + topic + ". "
}

// ReferenceBrainFault is the reference brain's deliberate fault (GrammarRaise,
// GrammarSpeakRaisePrefix).
type ReferenceBrainFault struct {
	msg string
}

func (e *ReferenceBrainFault) Error() string { return e.msg }

// OpenPanel is the one action the "do " grammar knows (wire name open_panel).
type OpenPanel struct {
	Foo string `json:"foo"`
}

// ConformanceState is the backchannel echo: the reference brain's committed
// state, sent as the ConformanceStateAction action. Each element is a JSON
// object: messages {"role", "content"}, app_messages {"name", "data"},
// cancelled {"speech_id", "heard", "generated"}.
type ConformanceState struct {
	Messages    []wire.JSON `json:"messages"`
	AppMessages []wire.JSON `json:"app_messages"`
	Cancelled   []wire.JSON `json:"cancelled"`
}

// ActionName pins the action's wire name to ConformanceStateAction.
func (ConformanceState) ActionName() string { return ConformanceStateAction }

// ConformanceBrain is the deterministic reference brain: it speaks the command
// grammar and echoes its committed state. History belongs to the brain, so what
// it records from OnFinalize (the delivered prefix, never the generated text)
// is the property the heard-truth scenarios test. The zero value is ready to
// use; it is safe for the concurrent hook calls a session makes.
type ConformanceBrain struct {
	_ struct{}
}

// NewConformanceBrain is a voqalize.BrainFactory for the reference brain: a
// fresh ConformanceBrain per session.
func NewConformanceBrain(ctx context.Context, id voqalize.Identity) (voqalize.Brain, error) {
	return &ConformanceBrain{}, nil
}

// Messages returns the committed conversation: {"role": "user", "content":
// ...} per user turn, {"role": "assistant", "content": <heard>} per finalized
// unit that delivered anything.
func (b *ConformanceBrain) Messages() []wire.JSON {
	panic("voqalize: not implemented")
}

// AppMessages returns the app messages received: {"name": t, "data": d} per
// client-message other than the dump request.
func (b *ConformanceBrain) AppMessages() []wire.JSON {
	panic("voqalize: not implemented")
}

// Cancelled returns what each CancelSpeech returned: {"speech_id", "heard",
// "generated"}.
func (b *ConformanceBrain) Cancelled() []wire.JSON {
	panic("voqalize: not implemented")
}

// State returns the backchannel payload: the committed conversation, the app
// messages and the cancels (Python's conformance_state(brain)).
func (b *ConformanceBrain) State() ConformanceState {
	panic("voqalize: not implemented")
}

// Greet says GrammarGreetingText.
func (b *ConformanceBrain) Greet(ctx context.Context, s *voqalize.Session) (string, error) {
	panic("voqalize: not implemented")
}

// OnSessionStart does nothing.
func (b *ConformanceBrain) OnSessionStart(ctx context.Context, s *voqalize.Session) error {
	panic("voqalize: not implemented")
}

// OnSessionEnd does nothing.
func (b *ConformanceBrain) OnSessionEnd(ctx context.Context, s *voqalize.Session) error {
	panic("voqalize: not implemented")
}

// OnError does nothing.
func (b *ConformanceBrain) OnError(ctx context.Context, s *voqalize.Session, e voqalize.Error) error {
	panic("voqalize: not implemented")
}

// OnUserMessage records the user turn and answers by the grammar; anything
// else is answered "you said <text>".
func (b *ConformanceBrain) OnUserMessage(ctx context.Context, s *voqalize.Session, msg voqalize.UserMessage, out voqalize.Speaker) error {
	panic("voqalize: not implemented")
}

// OnUserIdle says "<GrammarIdleNudge> <level>" and records no user turn.
func (b *ConformanceBrain) OnUserIdle(ctx context.Context, s *voqalize.Session, idle voqalize.UserIdle, out voqalize.Speaker) error {
	panic("voqalize: not implemented")
}

// OnRTVI answers the dump request with State, dispatched as
// ConformanceState, and records every other client-message.
func (b *ConformanceBrain) OnRTVI(ctx context.Context, s *voqalize.Session, msg voqalize.RTVIMessage) error {
	panic("voqalize: not implemented")
}

// OnFinalize records the heard prefix as an assistant message, when the unit
// delivered anything.
func (b *ConformanceBrain) OnFinalize(ctx context.Context, s *voqalize.Session, fin voqalize.Finalize) error {
	panic("voqalize: not implemented")
}
