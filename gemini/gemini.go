// Package gemini is a Gemini-backed brain: the voice core, speaking to Gemini
// (Python's voqalize.sdk.gemini).
//
//	client, err := genai.NewClient(ctx, nil)
//	...
//	type Concierge struct {
//		*gemini.GeminiBrain
//	}
//
//	func newConcierge(ctx context.Context, id voqalize.Identity) (voqalize.Brain, error) {
//		b := &Concierge{}
//		b.GeminiBrain = gemini.New(client.Models, gemini.Options{
//			SystemInstruction: "You are …",
//			Tools:             b.tools,
//		})
//		return b, nil
//	}
//
//	func (b *Concierge) Greet(ctx context.Context, s *voqalize.Session) (string, error) {
//		return "Hi! What can I do for you?", nil
//	}
//
//	func (b *Concierge) tools() []voice.Tool {
//		return []voice.Tool{voice.NewTool("open_booking", "Put the booking form on screen.", b.openBooking)}
//	}
//
//	func (b *Concierge) openBooking(ctx context.Context, s *voqalize.Session, args OpenBooking) (string, error) {
//		return "ok", s.Dispatch(args)
//	}
//
// Host it the same way as any other brain: voqalize.RunSession or
// voqalize.Handler from your own server, or voqalize.Serve over the Cortex
// relay. Nothing in package voqalize imports this one, so only a program that
// imports it builds google.golang.org/genai.
//
// How a turn goes — the model speaks first, a tool's result waits for the
// next request unless the tool is voice.NeedsResultNow, the context records
// what was heard, and every turn reports what it cost — is the voice core's,
// and is the same on every model: package voqalize/voice. This package is
// only Gemini's half: the request, the stream, and the context in Gemini's
// own *genai.Content.
//
// # Go and Python
//
// Python's voqalize.sdk.gemini is the reference; the voice core's differences
// (package voqalize/voice) hold here too. Gemini's own, each read and kept:
//
//   - A call's arguments arrive decoded through genai's map[string]any, not
//     google-genai's dict: keys are sorted where Python keeps the model's
//     order (in the error text the model reads, too), 1.0 and 1 read the
//     same, and an integer beyond 2^53 comes back rounded.
//   - A tool called without its args argument answers "show() missing 1
//     required positional argument: 'args'"; Python's names the method,
//     "Concierge.show()".
//   - A usage count of zero reads as not reported: genai's Go types cannot
//     tell a 0 the API sent from one it left out. A zero prompt or output
//     count is left off the step; a zero cached or thinking count is a zero
//     once the prompt count was reported, an unknown before.
//   - A tool result that is a map reaches the model with its keys sorted.
//   - The slow-tool warning says GeminiBrain.<tool>, not your brain's type.
package gemini

import (
	"context"
	"fmt"
	"iter"
	"os"

	"google.golang.org/genai"

	"github.com/voqalize/voqalize-go"
	"github.com/voqalize/voqalize-go/internal/pyunicode"
	"github.com/voqalize/voqalize-go/voice"
)

// DefaultModel is the model a GeminiBrain names when its options leave Model
// "": $VOQAL_GEMINI_MODEL when set at start-up, else "gemini-3.5-flash".
//
// Overridable because free-tier Gemini quotas are per model: when one
// model's daily bucket is spent (an eval run, a long demo day), pointing the
// process at a sibling model is the difference between "it works" and "come
// back tomorrow".
var DefaultModel = envOr("VOQAL_GEMINI_MODEL", "gemini-3.5-flash")

func envOr(name, fallback string) string {
	if v, ok := os.LookupEnv(name); ok {
		return v
	}
	return fallback
}

// VoiceThinking is the least thinking this model allows, for lowest voice
// latency: on a voice turn a reasoning budget is spent in silence the user
// sits through, and the thought parts are never spoken, so the cost has no
// audible half at all.
//
// Both halves of this value are model-specific: measure, do not assume, when
// you change the model. thinking_budget=0 is what the 3.1 models took, and
// 3.5+ reject it with a bare 400 INVALID_ARGUMENT; MINIMAL works on
// gemini-3.5-flash, and gemini-3.7-flash refuses it (LOW is its floor); and a
// level a model accepts is not one it acts at (gemini-3.5-flash-lite takes
// MINIMAL, then calls its tools on only some identical turns). So when you
// move models: probe the knob, then re-run the tool-call check, then read the
// think= numbers on a real deployed call.
var VoiceThinking = genai.ThinkingConfig{ThinkingLevel: genai.ThinkingLevelMinimal}

// Models is the one call GeminiBrain makes to Gemini: client.Models
// (*genai.Models) satisfies it. A test or the parity bench passes a scripted
// one, as Python's tests stand in for client.aio.models; it runs no tools
// (automatic function calling is off: running them is the brain's job).
type Models interface {
	GenerateContentStream(ctx context.Context, model string, contents []*genai.Content, config *genai.GenerateContentConfig) iter.Seq2[*genai.GenerateContentResponse, error]
}

// Options are GeminiBrain's keyword arguments.
type Options struct {
	// SystemInstruction is the prompt every request carries.
	SystemInstruction string
	// Model is the model every request names; "" means DefaultModel.
	Model string
	// Thinking is the model's thinking setting; nil means VoiceThinking. It
	// is model-specific: a level one model accepts another refuses, and
	// every level above the floor is silence before the first word, so
	// measure it on a real call before raising it.
	Thinking *genai.ThinkingConfig
	// MaxToolHops is voice.Options.MaxToolHops: 0 means 6, a negative value
	// Python's 0.
	MaxToolHops int
	// NoReportSteps keeps each request's and each tool's step off the wire
	// (Python's report_steps=False); the counts stay in the "turn:" log line.
	NoReportSteps bool
	// Tools returns the tools the model may call, read once per turn (Python's
	// tools property); nil for none. GeminiBrain declares each as
	// google-genai declares a Python tool method: its arguments under one
	// parameter named "args" (the name every Voqalize example gives the
	// pydantic parameter), so the model's call carries {"args": {...}}.
	Tools func() []voice.Tool
}

// resolved returns the model and the thinking setting the options mean: ""
// is DefaultModel, nil a copy of VoiceThinking (Python's defaults, read
// when the brain is built).
func (o Options) resolved() (string, *genai.ThinkingConfig) {
	model := o.Model
	if model == "" {
		model = DefaultModel
	}
	thinking := o.Thinking
	if thinking == nil {
		t := VoiceThinking
		thinking = &t
	}
	return model, thinking
}

// GeminiBrain is a Gemini-backed brain (Python's GeminiBrain): the voice core
// ([voice.VoiceCore]) over Gemini's generateContent stream. Build one with
// [New] and embed it in your brain; override the hooks you change by defining
// them on your type (Greet, OnSessionStart, ...), calling the embedded
// GeminiBrain's where Python calls super(). The turn shape, the tool loop and
// the context come from the voice core.
type GeminiBrain struct {
	core *voice.VoiceCore[*genai.Content, *genai.GenerateContentConfig]
	// p is Gemini's half: the models client, the model, the base config.
	p *provider
}

// New returns a GeminiBrain that asks models (client.Models).
func New(models Models, opts Options) *GeminiBrain {
	model, thinking := opts.resolved()
	p := newProvider(models, model, opts.SystemInstruction, thinking)
	b := &GeminiBrain{p: p}
	b.core = voice.New[*genai.Content, *genai.GenerateContentConfig](p, voice.Options{
		Model:         model,
		ProviderName:  "google",
		MaxToolHops:   opts.MaxToolHops,
		NoReportSteps: opts.NoReportSteps,
		Tools:         opts.Tools,
	})
	p.core = b.core
	return b
}

// ─── Context ─────────────────────────────────────────────────────────────────

// AppendToContext adds content to the conversation the model sees, in
// Gemini's own type.
//
// For context the app knows and the conversation does not — typically what
// the person just did on screen, arriving at OnRTVI as a typed app event,
// which takes no floor and starts no turn. For a sentence, AppendNote is the
// same thing on every model; this one is for what only Gemini takes: a
// Content is whatever Gemini takes, so handing the model a screenshot or a
// PDF is this same call with a different part. The role must be "user" (the
// model's side of a conversation is written by the model): any other role is
// an error and nothing is appended (Python raises ValueError).
//
// Append the act, not the screen, and know that it appends immediately,
// once, where you call it — the rules are AppendNote's.
func (b *GeminiBrain) AppendToContext(content *genai.Content) error {
	if content == nil || content.Role != "user" {
		role := "None"
		if content != nil && content.Role != "" {
			role = pyunicode.Repr(content.Role)
		}
		return fmt.Errorf("append_to_context takes user content, got role=%s. "+
			"The model's side of a conversation is written by the model.", role)
	}
	b.core.AppendTurn(content)
	return nil
}

// AppendNote adds one sentence to the context, on the user's side, without
// starting a turn (see [voice.VoiceCore.AppendNote]).
func (b *GeminiBrain) AppendNote(text string) {
	b.core.AppendNote(text)
}

// SystemInstruction returns the prompt every request carries.
func (b *GeminiBrain) SystemInstruction() string {
	return *b.p.prompt.Load()
}

// SetSystemInstruction replaces the prompt for the rest of the session
// (Python's system_instruction setter); the tools and the model stay as
// built. Call it from OnSessionStart, where the facts that are true for this
// user and no other — who they are, what they are calling about, what your
// system already knows — are finally in hand.
func (b *GeminiBrain) SetSystemInstruction(text string) {
	b.p.setSystemInstruction(text, nil)
}

// Model returns the model every request names.
func (b *GeminiBrain) Model() string {
	return b.core.Model()
}

// ProviderName returns "google", the company whose meter a model step's
// counts ran on (Python's provider attribute).
func (b *GeminiBrain) ProviderName() string {
	return b.core.ProviderName()
}

// Tools returns the tools the model may call this turn (Options.Tools); see
// [voice.VoiceCore.Tools].
func (b *GeminiBrain) Tools() []voice.Tool {
	return b.core.Tools()
}

// ─── The turn (the voice core's) ─────────────────────────────────────────────

// SayLine speaks a line the brain wrote itself (see
// [voice.VoiceCore.SayLine]).
func (b *GeminiBrain) SayLine(out voqalize.Speaker, line string, opts voice.SayLineOptions) error {
	return b.core.SayLine(out, line, opts)
}

// OnUserMessage adds the user's words to the context and streams the reply
// (see [voice.VoiceCore.OnUserMessage]).
func (b *GeminiBrain) OnUserMessage(ctx context.Context, s *voqalize.Session, msg voqalize.UserMessage, out voqalize.Speaker) error {
	return b.core.OnUserMessage(ctx, s, msg, out)
}

// Respond streams one turn (see [voice.VoiceCore.Respond]).
func (b *GeminiBrain) Respond(ctx context.Context, s *voqalize.Session, out voqalize.Speaker) error {
	return b.core.Respond(ctx, s, out)
}

// RespondWith runs one more model loop with tools limited (see
// [voice.VoiceCore.RespondWith]).
func (b *GeminiBrain) RespondWith(ctx context.Context, s *voqalize.Session, out voqalize.Speaker, tools voice.ToolChoice) error {
	return b.core.RespondWith(ctx, s, out, tools)
}

// OnFinalize rewrites the unit just played to what the user heard (see
// [voice.VoiceCore.OnFinalize]).
func (b *GeminiBrain) OnFinalize(ctx context.Context, s *voqalize.Session, fin voqalize.Finalize) error {
	return b.core.OnFinalize(ctx, s, fin)
}

// ForgetUnfinalized is for a redial that goes on with this brain, over s: what
// the dropped socket spoke and never finalized stays in the context whole, and the
// new socket's finalizes start with its own units (see
// [voice.VoiceCore.ForgetUnfinalized]).
func (b *GeminiBrain) ForgetUnfinalized(s *voqalize.Session) {
	b.core.ForgetUnfinalized(s)
}

// Greet returns "": open silently (see [voice.VoiceCore.Greet]).
func (b *GeminiBrain) Greet(ctx context.Context, s *voqalize.Session) (string, error) {
	return b.core.Greet(ctx, s)
}

// OnUserIdle says nothing (see [voice.VoiceCore.OnUserIdle]).
func (b *GeminiBrain) OnUserIdle(ctx context.Context, s *voqalize.Session, idle voqalize.UserIdle, out voqalize.Speaker) error {
	return b.core.OnUserIdle(ctx, s, idle, out)
}

// OnRTVI ignores the message (see [voice.VoiceCore.OnRTVI]).
func (b *GeminiBrain) OnRTVI(ctx context.Context, s *voqalize.Session, msg voqalize.RTVIMessage) error {
	return b.core.OnRTVI(ctx, s, msg)
}

// OnError ignores the signal (see [voice.VoiceCore.OnError]).
func (b *GeminiBrain) OnError(ctx context.Context, s *voqalize.Session, e voqalize.Error) error {
	return b.core.OnError(ctx, s, e)
}

// OnSessionStart does nothing (see [voice.VoiceCore.OnSessionStart]).
func (b *GeminiBrain) OnSessionStart(ctx context.Context, s *voqalize.Session) error {
	return b.core.OnSessionStart(ctx, s)
}

// OnSessionEnd does nothing (see [voice.VoiceCore.OnSessionEnd]).
func (b *GeminiBrain) OnSessionEnd(ctx context.Context, s *voqalize.Session) error {
	return b.core.OnSessionEnd(ctx, s)
}
