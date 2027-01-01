package openai

import (
	"context"
	"encoding/json"
	"fmt"
	"iter"
	"slices"
	"sync"

	"github.com/openai/openai-go/v4/option"
	"github.com/openai/openai-go/v4/shared"

	"github.com/voqalize/voqalize-go"
	"github.com/voqalize/voqalize-go/voice"
)

// providerName is the company whose meter a model step's counts ran on
// (Python's OpenAIBrain.provider).
const providerName = "openai"

// The kinds of a part (Python's part dicts' "type").
const (
	kindText       = "text"
	kindReasoning  = "reasoning"
	kindCall       = "function_call"
	kindCallOutput = "function_call_output"
)

// part is one part of a turn (Python's part dicts, _portable.Turn's
// docstring). It is always held by pointer: the voice core finds parts again
// by identity.
//
//   - kindText: text, and phase, what OpenAI calls the message it came in
//     ("" when it does not say).
//   - kindReasoning: raw, the provider's reasoning item as it came (Python's
//     item.model_dump(exclude_none=True, mode="json") without "status").
//   - kindCall: callID, name, arguments (the model's JSON text).
//   - kindCallOutput: callID, output (the response as JSON text), and name,
//     the call's (kept for rendering the context; never sent: Python's dict
//     has no name).
type part struct {
	kind      string
	text      string
	phase     string
	raw       json.RawMessage
	callID    string
	name      string
	arguments string
	output    string
}

// provider is OpenAI's half of the brain (Python's PortableBrain context and
// tool hooks plus OpenAIBrain's request and stream): the voice.Provider the
// core drives.
type provider struct {
	core      *voice.VoiceCore[*turn, *request]
	client    Responses
	model     string
	reasoning shared.ReasoningEffort
	options   []option.RequestOption

	mu          sync.Mutex
	instruction string

	// edits orders the context's in-place edits (SetTurnParts, SetPartText,
	// which the core makes under its own lock, as heard truth lands) against
	// ModelStream reading the context to build a request. The core already
	// calls ModelStream under its lock (voice.Provider); this layer lock is a
	// second guard, always taken inside the core's, so it cannot deadlock.
	edits sync.Mutex
}

var _ voice.Provider[*turn, *request] = (*provider)(nil)

func (p *provider) systemInstruction() string {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.instruction
}

func (p *provider) setSystemInstruction(text string) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.instruction = text
}

// ─── The context ─────────────────────────────────────────────────────────────

func (p *provider) NewUserTurn(text string) *turn {
	return &turn{role: "user", parts: []*part{{kind: kindText, text: text}}}
}

func (p *provider) NewModelTurn(parts []any) *turn {
	return &turn{role: "model", parts: partsOf(parts)}
}

func (p *provider) NewResultsTurn() *turn {
	return &turn{role: "results"}
}

func (p *provider) RetryNoteTurn() *turn {
	return p.NewUserTurn(voice.RetryText)
}

func (p *provider) TurnParts(t *turn) []any {
	out := make([]any, len(t.parts))
	for i, pt := range t.parts {
		out[i] = pt
	}
	return out
}

func (p *provider) SetTurnParts(t *turn, parts []any) {
	ps := partsOf(parts)
	p.edits.Lock()
	defer p.edits.Unlock()
	t.parts = ps
}

func (p *provider) NewTextPart(text string) any {
	return &part{kind: kindText, text: text}
}

func (p *provider) PartText(x any) string {
	if pt := x.(*part); pt.kind == kindText {
		return pt.text
	}
	return ""
}

func (p *provider) SetPartText(x any, text string) {
	pt := x.(*part)
	p.edits.Lock()
	defer p.edits.Unlock()
	pt.text = text
}

func (p *provider) PartIsThought(x any) bool {
	return x.(*part).kind == kindReasoning
}

func (p *provider) PartIsCall(x any) bool {
	return x.(*part).kind == kindCall
}

// partsOf converts the core's parts back to this layer's: every part the
// core holds is one this layer made.
func partsOf(parts []any) []*part {
	out := make([]*part, len(parts))
	for i, x := range parts {
		pt, ok := x.(*part)
		if !ok {
			panic(fmt.Sprintf("openai: a part of type %T is not one of this layer's", x))
		}
		out[i] = pt
	}
	return out
}

// ─── Tools ───────────────────────────────────────────────────────────────────

func (p *provider) TurnRequest(tools []voice.Tool, choice voice.ToolChoice) *request {
	if choice.Mode == "" {
		choice = voice.ToolChoiceAuto
	}
	return &request{tools: slices.Clone(tools), choice: choice}
}

func (p *provider) AnswerNowRequest(r *request) *request {
	return &request{tools: r.tools, choice: voice.ToolChoiceNone}
}

func (p *provider) RequestTools(r *request) map[string]voice.Tool {
	out := make(map[string]voice.Tool, len(r.tools))
	for _, t := range r.tools {
		out[t.Name] = t
	}
	return out
}

func (p *provider) CallName(call any) string {
	return call.(*part).name
}

// Run runs one call against the tool of that name the turn's request
// declared (Python's PortableBrain._run): the arguments parsed as a JSON
// object, validated and decoded by the tool, and the response filed as a
// function_call_output part carrying it as JSON text.
func (p *provider) Run(ctx context.Context, s *voqalize.Session, tool *voice.Tool, call any) any {
	c := call.(*part)
	run := func() (any, error) {
		args, err := arguments(c.arguments)
		if err != nil {
			return nil, err
		}
		return tool.Call(ctx, s, args)
	}
	response := p.core.InvokeTool(ctx, tool, c.name, run)
	return &part{kind: kindCallOutput, callID: c.callID, name: c.name, output: output(response)}
}

// ─── The model ───────────────────────────────────────────────────────────────

// ModelStream makes one Responses API request and reads its stream (Python's
// OpenAIBrain._model_stream). The whole request (input items, tool
// declarations, options) is built here, when ModelStream is called, as a
// copy of contents as they are now; the stream itself never reads the
// context, which the core goes on editing (heard truth) while it is read.
// Nothing is sent until the sequence is ranged over.
func (p *provider) ModelStream(ctx context.Context, contents []*turn, r *request) iter.Seq2[voice.ModelChunk, error] {
	p.edits.Lock()
	params := p.arguments(contents, r)
	p.edits.Unlock()
	opts := slices.Clone(p.options)
	return func(yield func(voice.ModelChunk, error) bool) {
		stream := p.client.NewStreaming(ctx, params, opts...)
		if stream == nil {
			yield(voice.ModelChunk{}, fmt.Errorf("openai: NewStreaming returned no stream"))
			return
		}
		defer stream.Close()
		answer := newResponse()
		pass := func(chunks []voice.ModelChunk) bool {
			for _, chunk := range chunks {
				if !yield(chunk, nil) {
					return false
				}
			}
			return true
		}
		for {
			if err := ctx.Err(); err != nil {
				yield(voice.ModelChunk{}, err)
				return
			}
			if !stream.Next() {
				break
			}
			chunks, err := answer.read(stream.Current())
			if err != nil {
				yield(voice.ModelChunk{}, err)
				return
			}
			if !pass(chunks) {
				return
			}
		}
		err := stream.Err()
		if err == nil {
			err = ctx.Err()
		}
		if err != nil {
			yield(voice.ModelChunk{}, err)
			return
		}
		// A server that ends its stream without a final event.
		pass(answer.ended())
	}
}
