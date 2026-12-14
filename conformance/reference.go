package conformance

import (
	"context"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/voqalize/voqalize-go"
	"github.com/voqalize/voqalize-go/internal/clock"
	"github.com/voqalize/voqalize-go/internal/pyjson"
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

	mu          sync.Mutex
	messages    []any // {"role", "content"} objects
	appMessages []any // {"name", "data"} objects
	cancelled   []any // {"speech_id", "heard", "generated"} objects

	clk clock.Clock // the pauses of the grammar; nil is clock.Real
}

// The pauses the grammar's slow replies take, as in Python.
const (
	countPause = 50 * time.Millisecond
	longPause  = 500 * time.Millisecond
)

// refSession is what the reference brain uses of a *voqalize.Session.
type refSession interface {
	Dispatch(a voqalize.Action) error
	CancelSpeech(ctx context.Context, speechID int64) (voqalize.Finalize, error)
}

// NewConformanceBrain is a voqalize.BrainFactory for the reference brain: a
// fresh ConformanceBrain per session.
func NewConformanceBrain(ctx context.Context, id voqalize.Identity) (voqalize.Brain, error) {
	return &ConformanceBrain{}, nil
}

func dumpAll(items []any) []wire.JSON {
	out := make([]wire.JSON, len(items))
	for i, v := range items {
		out[i] = dumpValue(v)
	}
	return out
}

// Messages returns the committed conversation: {"role": "user", "content":
// ...} per user turn, {"role": "assistant", "content": <heard>} per finalized
// unit that delivered anything.
func (b *ConformanceBrain) Messages() []wire.JSON {
	b.mu.Lock()
	defer b.mu.Unlock()
	return dumpAll(b.messages)
}

// AppMessages returns the app messages received: {"name": t, "data": d} per
// client-message other than the dump request.
func (b *ConformanceBrain) AppMessages() []wire.JSON {
	b.mu.Lock()
	defer b.mu.Unlock()
	return dumpAll(b.appMessages)
}

// Cancelled returns what each CancelSpeech returned: {"speech_id", "heard",
// "generated"}.
func (b *ConformanceBrain) Cancelled() []wire.JSON {
	b.mu.Lock()
	defer b.mu.Unlock()
	return dumpAll(b.cancelled)
}

// State returns the backchannel payload: the committed conversation, the app
// messages and the cancels (Python's conformance_state(brain)).
func (b *ConformanceBrain) State() ConformanceState {
	b.mu.Lock()
	defer b.mu.Unlock()
	return ConformanceState{
		Messages:    dumpAll(b.messages),
		AppMessages: dumpAll(b.appMessages),
		Cancelled:   dumpAll(b.cancelled),
	}
}

func (b *ConformanceBrain) record(list *[]any, v any) {
	b.mu.Lock()
	defer b.mu.Unlock()
	*list = append(*list, v)
}

// pause waits d on the brain's clock; a cut turn (ctx ended) ends it early
// with ctx's error, as asyncio cancels Python's sleep.
func (b *ConformanceBrain) pause(ctx context.Context, d time.Duration) error {
	clk := b.clk
	if clk == nil {
		clk = clock.Real
	}
	t := clk.NewTimer(d)
	select {
	case <-t.C():
		return nil
	case <-ctx.Done():
		t.Stop()
		return ctx.Err()
	}
}

// Greet says GrammarGreetingText.
func (b *ConformanceBrain) Greet(ctx context.Context, s *voqalize.Session) (string, error) {
	return GrammarGreetingText, nil
}

// OnSessionStart does nothing.
func (b *ConformanceBrain) OnSessionStart(ctx context.Context, s *voqalize.Session) error {
	return nil
}

// OnSessionEnd does nothing.
func (b *ConformanceBrain) OnSessionEnd(ctx context.Context, s *voqalize.Session) error {
	return nil
}

// OnError does nothing.
func (b *ConformanceBrain) OnError(ctx context.Context, s *voqalize.Session, e voqalize.Error) error {
	return nil
}

// OnUserMessage records the user turn and answers by the grammar; anything
// else is answered "you said <text>".
func (b *ConformanceBrain) OnUserMessage(ctx context.Context, s *voqalize.Session, msg voqalize.UserMessage, out voqalize.Speaker) error {
	return b.onUserMessage(ctx, s, msg, out)
}

// say speaks one unit per text, in order.
func say(out voqalize.Speaker, texts ...string) error {
	if _, err := out.Start(); err != nil {
		return err
	}
	for _, t := range texts {
		if err := out.Chunk(t); err != nil {
			return err
		}
	}
	return out.End()
}

func (b *ConformanceBrain) onUserMessage(ctx context.Context, s refSession, msg voqalize.UserMessage, out voqalize.Speaker) error {
	text := msg.Text
	b.record(&b.messages, obj("role", "user", "content", text))

	switch {
	case strings.HasPrefix(text, GrammarSayPrefix):
		return say(out, text[len(GrammarSayPrefix):])

	case text == GrammarTwo:
		if err := say(out, GrammarTwoFirst); err != nil {
			return err
		}
		return say(out, GrammarTwoSecond)

	case text == GrammarCountSlowly:
		if _, err := out.Start(); err != nil {
			return err
		}
		if err := out.Chunk("one. "); err != nil {
			return err
		}
		if err := b.pause(ctx, countPause); err != nil {
			return err
		}
		if err := out.Chunk("two. "); err != nil {
			return err
		}
		if err := b.pause(ctx, countPause); err != nil {
			return err
		}
		if err := out.Chunk("three. "); err != nil {
			return err
		}
		// A long pause, then a tail: a barge-in during the pause must cut
		// this off, so GrammarBargeSentinel must never reach heard text.
		if err := b.pause(ctx, longPause); err != nil {
			return err
		}
		if err := out.Chunk(GrammarBargeSentinel); err != nil {
			return err
		}
		return out.End()

	case strings.HasPrefix(text, GrammarStoryPrefix):
		// One heard chunk, a long pause (a barge-in lands here), then the
		// un-heard tail. Uninterrupted, the whole story is heard.
		if _, err := out.Start(); err != nil {
			return err
		}
		if err := out.Chunk(StoryOpening(text[len(GrammarStoryPrefix):])); err != nil {
			return err
		}
		if err := b.pause(ctx, longPause); err != nil {
			return err
		}
		if err := out.Chunk(GrammarStoryTail + GrammarBargeSentinel); err != nil {
			return err
		}
		return out.End()

	case strings.HasPrefix(text, GrammarCancelPrefix):
		id, err := out.Start()
		if err != nil {
			return err
		}
		if err := out.Chunk(GrammarCancelOpening); err != nil {
			return err
		}
		if err := out.Chunk(text[len(GrammarCancelPrefix):] + ". "); err != nil {
			return err
		}
		fin, err := s.CancelSpeech(ctx, id)
		if err != nil {
			return err
		}
		b.record(&b.cancelled, obj(
			"speech_id", pyjson.Number(strconv.FormatInt(fin.SpeechID, 10)),
			"heard", fin.Heard,
			"generated", fin.Generated,
		))
		// The model has not noticed yet. The unit is closed, so the SDK
		// drops both of these and GrammarBargeSentinel never reaches the wire.
		if err := out.Chunk(GrammarBargeSentinel); err != nil {
			return err
		}
		if err := out.End(); err != nil {
			return err
		}
		return say(out, GrammarCancelCorrection)

	case strings.HasPrefix(text, GrammarSilentPrefix):
		// Open the bracket, then stay silent long enough for a barge-in to
		// land before any audio: heard-truth is empty, nothing committed.
		if _, err := out.Start(); err != nil {
			return err
		}
		if err := b.pause(ctx, longPause); err != nil {
			return err
		}
		if err := out.Chunk("delayed " + text[len(GrammarSilentPrefix):]); err != nil {
			return err
		}
		return out.End()

	case text == GrammarRaise:
		// Fail before speaking: no bracket, no text; the session stays live.
		return &ReferenceBrainFault{msg: "deliberate fault before any speech"}

	case strings.HasPrefix(text, GrammarSpeakRaisePrefix):
		// Speak (heard-truth must survive), then fail: the bracket closes and
		// the session stays live.
		if err := say(out, text[len(GrammarSpeakRaisePrefix):]); err != nil {
			return err
		}
		return &ReferenceBrainFault{msg: "deliberate fault after speaking"}

	case strings.HasPrefix(text, GrammarDoPrefix):
		if err := say(out, "on it"); err != nil {
			return err
		}
		return s.Dispatch(OpenPanel{Foo: "bar"})
	}

	return say(out, "you said "+text)
}

// OnUserIdle says "<GrammarIdleNudge> <level>" and records no user turn.
func (b *ConformanceBrain) OnUserIdle(ctx context.Context, s *voqalize.Session, idle voqalize.UserIdle, out voqalize.Speaker) error {
	// Voqalize handed over the floor because the user went quiet: re-engage
	// with a level-tagged nudge. Nothing was said, so no user turn is recorded.
	return say(out, GrammarIdleNudge+" "+strconv.Itoa(idle.Level))
}

// OnRTVI answers the dump request with State, dispatched as
// ConformanceState, and records every other client-message.
func (b *ConformanceBrain) OnRTVI(ctx context.Context, s *voqalize.Session, msg voqalize.RTVIMessage) error {
	return b.onRTVI(s, msg)
}

func (b *ConformanceBrain) onRTVI(s refSession, msg voqalize.RTVIMessage) error {
	// Voqalize forwards every whitelisted RTVI message here and interprets none
	// of it. The brain may render; it may not speak.
	if msg.Type != wire.RTVITypeClientMessage {
		return nil
	}
	data, err := parseValue(msg.Data)
	if err != nil {
		return nil
	}
	o, ok := data.(pyjson.Object)
	if !ok {
		return nil
	}
	name, _ := o.Get("t")
	payload, _ := o.Get("d")
	if !pyTruthy(payload) {
		payload = pyjson.Object{}
	}
	if pyEqual(name, ConformanceDumpEvent) {
		return s.Dispatch(b.State())
	}
	b.record(&b.appMessages, obj("name", name, "data", payload))
	return nil
}

// OnFinalize records the heard prefix as an assistant message, when the unit
// delivered anything.
func (b *ConformanceBrain) OnFinalize(ctx context.Context, s *voqalize.Session, fin voqalize.Finalize) error {
	// The heard prefix, not what was generated. An interrupted unit that
	// delivered nothing commits nothing.
	if fin.Heard != "" {
		b.record(&b.messages, obj("role", "assistant", "content", fin.Heard))
	}
	return nil
}
