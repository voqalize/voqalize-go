// Package openai is an OpenAI-backed brain: the voice core, speaking to
// OpenAI's Responses API (Python's voqalize.sdk.openai).
//
//	client := openaisdk.NewClient() // github.com/openai/openai-go/v4
//	type Concierge struct {
//		*openai.OpenAIBrain
//	}
//
//	func newConcierge(ctx context.Context, id voqalize.Identity) (voqalize.Brain, error) {
//		b := &Concierge{}
//		b.OpenAIBrain = openai.New(&client.Responses, openai.Options{
//			SystemInstruction: "You are …",
//			Model:             "gpt-6-sol",
//			Reasoning:         shared.ReasoningEffortLow,
//			Tools:             b.tools,
//		})
//		return b, nil
//	}
//
// Nothing in package voqalize imports this one, so only a program that
// imports it builds github.com/openai/openai-go.
//
// The turn — speech first, tools mid-sentence, results filed for the next
// request unless voice.NeedsResultNow, history cut to what was heard, a
// voqalize.TurnStep per request and per tool — is the voice core's (package
// voqalize/voice) and is the same on every model. This package is only
// OpenAI's half:
//
//   - The conversation stays in this process. Every request sends the whole
//     context with store=false and no previous_response_id: a conversation
//     kept on OpenAI's side cannot be told that the user heard only half of
//     the last sentence. Reasoning items come back encrypted and go back in
//     as they came, so a reasoning model keeps its thread across a tool call.
//   - Tools are declared flat: a voice.Tool's Parameters are the function's
//     parameters (strict: false), so the model fills the argument struct's
//     fields directly.
//   - Reasoning is Options.Reasoning ("none", "low", "medium", "high"), as
//     the model takes it. On a voice turn every reasoning token is silence
//     the user sits through, so start low and measure.
//
// # Go and Python
//
// Python's voqalize.sdk.openai is the reference; the voice core's differences
// (package voqalize/voice) hold here too: turns side by side order their
// frames differently run to run, a tool that ignores ctx outlives its
// barge-in, an integer argument beyond int64 is refused, a map result's keys
// reach the model sorted, and the slow-tool warning says OpenAIBrain.<tool>,
// not your brain's type.
package openai

import (
	"context"
	"slices"
	"strings"

	"github.com/openai/openai-go/v4/option"
	"github.com/openai/openai-go/v4/packages/ssestream"
	"github.com/openai/openai-go/v4/responses"
	"github.com/openai/openai-go/v4/shared"

	"github.com/voqalize/voqalize-go"
	"github.com/voqalize/voqalize-go/voice"
)

// Responses is the one call OpenAIBrain makes to OpenAI: &client.Responses
// (*responses.ResponseService) satisfies it. A test or the parity bench
// passes a scripted one, as Python's tests stand in for client.responses: a
// stream built with ssestream.NewStream over a decoder that yields the
// scripted events' JSON.
type Responses interface {
	NewStreaming(ctx context.Context, body responses.ResponseNewParams, opts ...option.RequestOption) *ssestream.Stream[responses.ResponseStreamEventUnion]
}

// Options are OpenAIBrain's keyword arguments.
type Options struct {
	// SystemInstruction is the prompt every request carries (instructions).
	SystemInstruction string
	// Model is the model every request names. Required.
	Model string
	// Reasoning is the model's reasoning effort; "" means the model's default
	// (Python's None: no reasoning parameter is sent). When set, the request
	// also includes reasoning.encrypted_content, so the reasoning can travel
	// with the context.
	Reasoning shared.ReasoningEffort
	// RequestOptions are passed to every NewStreaming call, last, for what
	// this type does not name (Python's options mapping, which goes into
	// every responses.create call): option.WithJSONSet("prompt_cache_key",
	// …), option.WithJSONSet("service_tier", …), a header.
	RequestOptions []option.RequestOption
	// MaxToolHops is voice.Options.MaxToolHops: 0 means 6, a negative value
	// Python's 0.
	MaxToolHops int
	// NoReportSteps keeps each request's and each tool's step off the wire
	// (Python's report_steps=False); the counts stay in the "turn:" log line.
	NoReportSteps bool
	// Tools returns the tools the model may call, read once per turn (Python's
	// tools property); nil for none.
	Tools func() []voice.Tool
}

// OpenAIBrain is an OpenAI-backed brain (Python's OpenAIBrain, with the
// private PortableBrain it extends folded in): the voice core
// ([voice.VoiceCore]) over the Responses API stream. Build one with [New] and
// embed it in your brain; override the hooks you change by defining them on
// your type, calling the embedded OpenAIBrain's where Python calls super().
type OpenAIBrain struct {
	core *voice.VoiceCore[*turn, *request]
	// p is OpenAI's half: the client, the prompt, the request settings.
	p *provider
}

// turn is one turn of the context, kept as plain parts (Python's
// _portable.Turn): role "user" (the user's words, and notes about them),
// "model" (what the model wrote) or "results" (function responses).
// Compared by identity, like every turn the voice core tracks.
type turn struct {
	role  string
	parts []*part
}

// text returns the turn's words, joined (Python's Turn.text).
func (t *turn) text() string {
	var b strings.Builder
	for _, p := range t.parts {
		if p.kind == kindText {
			b.WriteString(p.text)
		}
	}
	return b.String()
}

// request is one turn's request settings (Python's _portable.Request): the
// tools declared, and which of them the model may call.
type request struct {
	tools  []voice.Tool
	choice voice.ToolChoice
}

// New returns an OpenAIBrain that asks client (&client.Responses of an
// openai-go client).
func New(client Responses, opts Options) *OpenAIBrain {
	p := &provider{
		client:      client,
		model:       opts.Model,
		instruction: opts.SystemInstruction,
		reasoning:   opts.Reasoning,
		options:     slices.Clone(opts.RequestOptions),
	}
	b := &OpenAIBrain{p: p}
	b.core = voice.New[*turn, *request](p, voice.Options{
		Model:         opts.Model,
		ProviderName:  providerName,
		MaxToolHops:   opts.MaxToolHops,
		NoReportSteps: opts.NoReportSteps,
		Tools:         opts.Tools,
	})
	p.core = b.core
	return b
}

// ─── Context ─────────────────────────────────────────────────────────────────

// AppendNote adds one sentence to the context, on the user's side, without
// starting a turn (see [voice.VoiceCore.AppendNote]).
func (b *OpenAIBrain) AppendNote(text string) {
	b.core.AppendNote(text)
}

// SystemInstruction returns the prompt every request carries.
func (b *OpenAIBrain) SystemInstruction() string {
	return b.p.systemInstruction()
}

// SetSystemInstruction replaces the prompt for the rest of the session
// (Python's system_instruction setter). Call it from OnSessionStart, where
// the facts that are true for this user and no other are finally in hand.
func (b *OpenAIBrain) SetSystemInstruction(text string) {
	b.p.setSystemInstruction(text)
}

// Model returns the model every request names.
func (b *OpenAIBrain) Model() string {
	return b.core.Model()
}

// ProviderName returns "openai", the company whose meter a model step's
// counts ran on (Python's provider attribute).
func (b *OpenAIBrain) ProviderName() string {
	return b.core.ProviderName()
}

// Tools returns the tools the model may call this turn (Options.Tools); see
// [voice.VoiceCore.Tools].
func (b *OpenAIBrain) Tools() []voice.Tool {
	return b.core.Tools()
}

// ─── The turn (the voice core's) ─────────────────────────────────────────────

// SayLine speaks a line the brain wrote itself (see
// [voice.VoiceCore.SayLine]).
func (b *OpenAIBrain) SayLine(out voqalize.Speaker, line string, opts voice.SayLineOptions) error {
	return b.core.SayLine(out, line, opts)
}

// OnUserMessage adds the user's words to the context and streams the reply
// (see [voice.VoiceCore.OnUserMessage]).
func (b *OpenAIBrain) OnUserMessage(ctx context.Context, s *voqalize.Session, msg voqalize.UserMessage, out voqalize.Speaker) error {
	return b.core.OnUserMessage(ctx, s, msg, out)
}

// Respond streams one turn (see [voice.VoiceCore.Respond]).
func (b *OpenAIBrain) Respond(ctx context.Context, s *voqalize.Session, out voqalize.Speaker) error {
	return b.core.Respond(ctx, s, out)
}

// RespondWith runs one more model loop with tools limited (see
// [voice.VoiceCore.RespondWith]).
func (b *OpenAIBrain) RespondWith(ctx context.Context, s *voqalize.Session, out voqalize.Speaker, tools voice.ToolChoice) error {
	return b.core.RespondWith(ctx, s, out, tools)
}

// OnFinalize rewrites the unit just played to what the user heard (see
// [voice.VoiceCore.OnFinalize]).
func (b *OpenAIBrain) OnFinalize(ctx context.Context, s *voqalize.Session, fin voqalize.Finalize) error {
	return b.core.OnFinalize(ctx, s, fin)
}

// ForgetUnfinalized is for a redial that goes on with this brain, over s: what
// the dropped socket spoke and never finalized stays in the context whole, and the
// new socket's finalizes start with its own units (see
// [voice.VoiceCore.ForgetUnfinalized]).
func (b *OpenAIBrain) ForgetUnfinalized(s *voqalize.Session) {
	b.core.ForgetUnfinalized(s)
}

// Greet returns "": open silently (see [voice.VoiceCore.Greet]).
func (b *OpenAIBrain) Greet(ctx context.Context, s *voqalize.Session) (string, error) {
	return b.core.Greet(ctx, s)
}

// OnUserIdle says nothing (see [voice.VoiceCore.OnUserIdle]).
func (b *OpenAIBrain) OnUserIdle(ctx context.Context, s *voqalize.Session, idle voqalize.UserIdle, out voqalize.Speaker) error {
	return b.core.OnUserIdle(ctx, s, idle, out)
}

// OnRTVI ignores the message (see [voice.VoiceCore.OnRTVI]).
func (b *OpenAIBrain) OnRTVI(ctx context.Context, s *voqalize.Session, msg voqalize.RTVIMessage) error {
	return b.core.OnRTVI(ctx, s, msg)
}

// OnError ignores the signal (see [voice.VoiceCore.OnError]).
func (b *OpenAIBrain) OnError(ctx context.Context, s *voqalize.Session, e voqalize.Error) error {
	return b.core.OnError(ctx, s, e)
}

// OnSessionStart does nothing (see [voice.VoiceCore.OnSessionStart]).
func (b *OpenAIBrain) OnSessionStart(ctx context.Context, s *voqalize.Session) error {
	return b.core.OnSessionStart(ctx, s)
}

// OnSessionEnd does nothing (see [voice.VoiceCore.OnSessionEnd]).
func (b *OpenAIBrain) OnSessionEnd(ctx context.Context, s *voqalize.Session) error {
	return b.core.OnSessionEnd(ctx, s)
}
