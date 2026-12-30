package gemini

// Gemini's half on its own: the Provider methods, the stream parsing, the
// request settings and the renderer, without the voice core.

import (
	"context"
	"errors"
	"iter"
	"strings"
	"testing"

	"google.golang.org/genai"

	"github.com/voqalize/voqalize-go/voice"
)

func i64(n int64) *int64 { return &n }

func TestStreamChunksAsTheCoreReadsThem(t *testing.T) {
	thought := &genai.Part{Text: "hmm", Thought: true, ThoughtSignature: []byte("s")}
	words := &genai.Part{Text: "Hello."}
	call := &genai.Part{FunctionCall: &genai.FunctionCall{Name: "ping"}, ThoughtSignature: []byte("t")}
	empty := &genai.Part{} // what genai makes of the empty text that often ends a stream
	resp := &genai.GenerateContentResponse{Candidates: []*genai.Candidate{
		{Content: &genai.Content{Parts: []*genai.Part{thought, words}}},
		{Content: &genai.Content{Parts: []*genai.Part{call, empty}}},
	}}
	got := modelChunk(resp)
	eq(t, "parts", got.Parts, []voice.ModelPart{
		{Kind: voice.KindThought, Raw: thought},
		{Kind: voice.KindText, Raw: words, Text: "Hello."},
		{Kind: voice.KindCall, Raw: call, Call: call.FunctionCall},
	})
	if got.Parts[0].Raw.(*genai.Part) != thought {
		t.Error("a part is not kept verbatim")
	}
	if got.Finished || got.Malformed || got.Usage != nil {
		t.Errorf("chunk %+v: not finished, no usage", got)
	}
}

// Gemini refuses a whole request over one part without data, and genai leaves an empty text
// out of it. So such a part is not kept; a signature alone is, and Gemini takes it.
func TestABlankPartIsNotKept(t *testing.T) {
	for name, tc := range map[string]struct {
		part *genai.Part
		kept bool
	}{
		"empty text":          {&genai.Part{}, false},
		"empty thought":       {&genai.Part{Thought: true}, false},
		"a signature alone":   {&genai.Part{ThoughtSignature: []byte("s")}, true},
		"a space":             {&genai.Part{Text: " "}, true},
		"an answer of a tool": {&genai.Part{FunctionResponse: &genai.FunctionResponse{Name: "ping"}}, true},
	} {
		got := modelChunk(&genai.GenerateContentResponse{Candidates: []*genai.Candidate{
			{Content: &genai.Content{Parts: []*genai.Part{tc.part}}},
		}})
		if kept := len(got.Parts) == 1; kept != tc.kept {
			t.Errorf("%s: kept %v, want %v", name, kept, tc.kept)
		}
	}
}

func TestFinishReasons(t *testing.T) {
	for _, tc := range []struct {
		reason              genai.FinishReason
		finished, malformed bool
	}{
		{"", false, false},
		{genai.FinishReasonStop, true, false},
		{genai.FinishReasonMaxTokens, true, false},
		{genai.FinishReasonMalformedFunctionCall, true, true},
		{genai.FinishReasonMalformedResponse, true, true},
	} {
		c := modelChunk(&genai.GenerateContentResponse{Candidates: []*genai.Candidate{
			{}, {FinishReason: tc.reason},
		}})
		if c.Finished != tc.finished || c.Malformed != tc.malformed {
			t.Errorf("%q: finished %v malformed %v, want %v %v", tc.reason, c.Finished, c.Malformed, tc.finished, tc.malformed)
		}
	}
}

func TestUsageIsPythons(t *testing.T) {
	eq(t, "none", usage(nil), (*voice.ModelUsage)(nil))
	eq(t, "all", usage(&genai.GenerateContentResponseUsageMetadata{
		PromptTokenCount: 1400, CachedContentTokenCount: 1024, CandidatesTokenCount: 17, ThoughtsTokenCount: 42,
	}), &voice.ModelUsage{Input: i64(1400), CachedInput: i64(1024), Output: i64(17), Reasoning: i64(42)})
	// Once the prompt is reported, a missing cached or thoughts count is 0.
	eq(t, "prompt only", usage(&genai.GenerateContentResponseUsageMetadata{PromptTokenCount: 9}),
		&voice.ModelUsage{Input: i64(9), CachedInput: i64(0), Reasoning: i64(0)})
	// Without it, nothing is made up.
	eq(t, "no prompt", usage(&genai.GenerateContentResponseUsageMetadata{CandidatesTokenCount: 3}),
		&voice.ModelUsage{Output: i64(3)})
	eq(t, "on a chunk", modelChunk(&genai.GenerateContentResponse{
		UsageMetadata: &genai.GenerateContentResponseUsageMetadata{PromptTokenCount: 1},
	}).Usage, &voice.ModelUsage{Input: i64(1), CachedInput: i64(0), Reasoning: i64(0)})
}

// streamModels yields fixed responses, then err; it records what it was sent.
type streamModels struct {
	resps []*genai.GenerateContentResponse
	err   error
	got   []*genai.Content
	model string
}

func (m *streamModels) GenerateContentStream(_ context.Context, model string, contents []*genai.Content, _ *genai.GenerateContentConfig) iter.Seq2[*genai.GenerateContentResponse, error] {
	m.got, m.model = contents, model
	return func(yield func(*genai.GenerateContentResponse, error) bool) {
		for _, r := range m.resps {
			if !yield(r, nil) {
				return
			}
		}
		if m.err != nil {
			yield(nil, m.err)
		}
	}
}

func TestModelStreamSendsACopy(t *testing.T) {
	m := &streamModels{resps: text(true, "a")}
	p := newProvider(m, "gemini-x", "x", &genai.ThinkingConfig{})
	history := []*genai.Content{userTurn("hello")}
	stream := p.ModelStream(context.Background(), history, p.TurnRequest(nil, voice.ToolChoice{}))
	// The core edits its context after asking: the request does not change.
	p.SetPartText(history[0].Parts[0], "edited")
	var n int
	for c, err := range stream {
		if err != nil {
			t.Fatal(err)
		}
		n += len(c.Parts)
	}
	eq(t, "parts", n, 1)
	eq(t, "model", m.model, "gemini-x")
	eq(t, "sent", m.got[0].Parts[0].Text, "hello")
	if m.got[0] == history[0] || m.got[0].Parts[0] == history[0].Parts[0] {
		t.Error("the context itself was sent")
	}
}

func TestModelStreamEndsOnAnError(t *testing.T) {
	boom := errors.New("503")
	p := newProvider(&streamModels{resps: text(false, "a"), err: boom}, "m", "x", &genai.ThinkingConfig{})
	var errs []error
	chunks := 0
	for c, err := range p.ModelStream(context.Background(), nil, p.TurnRequest(nil, voice.ToolChoice{})) {
		if err != nil {
			errs = append(errs, err)
			continue
		}
		_ = c
		chunks++
	}
	eq(t, "chunks", chunks, 1)
	eq(t, "errors", errs, []error{boom})
}

func TestModelStreamStopsWhenTheTurnIsCut(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	m := &streamModels{resps: text(true, "a", "b")}
	p := newProvider(m, "m", "x", &genai.ThinkingConfig{})
	var got []string
	for c, err := range p.ModelStream(ctx, nil, p.TurnRequest(nil, voice.ToolChoice{})) {
		if err != nil {
			got = append(got, "error")
			break
		}
		got = append(got, c.Parts[0].Text)
		cancel()
	}
	eq(t, "stream", got, []string{"a", "error"})
}

func TestAToolThatCannotBeDeclaredFailsTheRequest(t *testing.T) {
	type bad struct {
		C chan int `json:"c"`
	}
	m := &streamModels{}
	p := newProvider(m, "m", "x", &genai.ThinkingConfig{})
	request := p.TurnRequest([]voice.Tool{{Name: "bad", Args: bad{}, Result: ""}}, voice.ToolChoice{})
	var errs []error
	for _, err := range p.ModelStream(context.Background(), nil, request) {
		errs = append(errs, err)
	}
	if len(errs) != 1 || errs[0] == nil || !strings.Contains(errs[0].Error(), "tool bad") {
		t.Errorf("errors %v, want one naming the tool", errs)
	}
	if m.got != nil {
		t.Error("the request was sent")
	}
}

func TestToolChoices(t *testing.T) {
	p := newProvider(&streamModels{}, "m", "x", &genai.ThinkingConfig{})
	tools := []voice.Tool{{Name: "show", Args: Section{}, Result: ""}, {Name: "ping", Args: struct{}{}, Result: ""}}

	auto := p.TurnRequest(tools, voice.ToolChoice{})
	if auto.ToolConfig != nil || len(auto.Tools) != 1 || len(auto.Tools[0].FunctionDeclarations) != 2 {
		t.Errorf("auto: %+v", auto)
	}
	none := p.TurnRequest(tools, voice.ToolChoiceNone)
	eq(t, "none", none.ToolConfig, answerNow())
	only := p.TurnRequest(tools, voice.ToolChoiceOnly("show"))
	eq(t, "only", only.ToolConfig, &genai.ToolConfig{FunctionCallingConfig: &genai.FunctionCallingConfig{
		Mode: genai.FunctionCallingConfigModeAny, AllowedFunctionNames: []string{"show"},
	}})
	// Every request of a choice still declares every tool.
	eq(t, "only declares", len(p.RequestTools(only)), 2)

	now := p.AnswerNowRequest(only)
	eq(t, "answer now", now.ToolConfig, answerNow())
	eq(t, "answer now declares", len(p.RequestTools(now)), 2)
	if only.ToolConfig.FunctionCallingConfig.Mode != genai.FunctionCallingConfigModeAny {
		t.Error("AnswerNowRequest changed the request it was given")
	}

	// No tools: the base config, whatever the choice (Python's
	// "not config.tools").
	base := p.config.Load()
	for _, c := range []voice.ToolChoice{{}, voice.ToolChoiceNone, voice.ToolChoiceOnly("x")} {
		if got := p.TurnRequest(nil, c); got != base {
			t.Errorf("%v without tools: %+v, want the base config", c, got)
		}
	}
	eq(t, "no tools", p.RequestTools(base), map[string]voice.Tool{})
}

func TestSetSystemInstructionReplacesTheConfig(t *testing.T) {
	low := &genai.ThinkingConfig{ThinkingLevel: genai.ThinkingLevelLow}
	p := newProvider(&streamModels{}, "m", "be brief", low)
	before := p.TurnRequest(nil, voice.ToolChoice{})
	p.setSystemInstruction("be very brief", nil)
	after := p.TurnRequest(nil, voice.ToolChoice{})
	eq(t, "before", before.SystemInstruction.Parts[0].Text, "be brief")
	eq(t, "after", after.SystemInstruction.Parts[0].Text, "be very brief")
	eq(t, "role", after.SystemInstruction.Role, "user")
	if after.ThinkingConfig != low {
		t.Error("the thinking setting did not carry over")
	}
	eq(t, "prompt", *p.prompt.Load(), "be very brief")
}

func TestTheContextMethods(t *testing.T) {
	p := newProvider(&streamModels{}, "m", "x", &genai.ThinkingConfig{})
	u := p.NewUserTurn("hi")
	eq(t, "user", u, &genai.Content{Role: "user", Parts: []*genai.Part{{Text: "hi"}}})
	part := p.NewTextPart("a")
	call := &genai.Part{FunctionCall: &genai.FunctionCall{Name: "f"}}
	m := p.NewModelTurn([]any{part, call})
	eq(t, "model", m.Role, "model")
	eq(t, "parts", p.TurnParts(m), []any{part, call})
	if p.TurnParts(m)[0] != part {
		t.Error("a part lost its identity")
	}
	p.SetTurnParts(m, []any{call})
	eq(t, "set", m.Parts, []*genai.Part{call})
	eq(t, "results", p.NewResultsTurn(), &genai.Content{Role: "user", Parts: []*genai.Part{}})
	if p.RetryNoteTurn() != p.RetryNoteTurn() || p.RetryNoteTurn().Parts[0].Text != voice.RetryText {
		t.Error("the retry note is not one Content of RetryText")
	}
	p.SetPartText(part, "b")
	eq(t, "text", p.PartText(part), "b")
	eq(t, "call text", p.PartText(call), "")
	eq(t, "thought", p.PartIsThought(&genai.Part{Thought: true}), true)
	eq(t, "call", []bool{p.PartIsCall(call), p.PartIsCall(part)}, []bool{true, false})
	eq(t, "name", p.CallName(call.FunctionCall), "f")
}

func TestAppendToContextRefusesAnotherRole(t *testing.T) {
	b := &GeminiBrain{p: newProvider(&streamModels{}, "m", "x", &genai.ThinkingConfig{})}
	for _, tc := range []struct {
		c    *genai.Content
		role string
	}{
		{&genai.Content{Role: "model"}, "'model'"},
		{&genai.Content{}, "None"},
		{nil, "None"},
	} {
		err := b.AppendToContext(tc.c)
		want := "append_to_context takes user content, got role=" + tc.role +
			". The model's side of a conversation is written by the model."
		if err == nil || err.Error() != want {
			t.Errorf("AppendToContext(%+v) = %v, want %q", tc.c, err, want)
		}
	}
}

func TestTheContextRendersAsEnginesDoes(t *testing.T) {
	got := renderContext([]*genai.Content{
		userTurn("hello"),
		{Role: "model", Parts: []*genai.Part{
			{Text: "Sure."},
			{FunctionCall: &genai.FunctionCall{Name: "show", Args: map[string]any{"args": map[string]any{"z": 1, "a": "x"}}}},
			{FunctionCall: &genai.FunctionCall{Name: "ping"}},
		}},
		{Role: "user", Parts: []*genai.Part{
			{FunctionResponse: &genai.FunctionResponse{Name: "show", Response: map[string]any{"result": "shown"}}},
			{FunctionResponse: &genai.FunctionResponse{Name: "lookup", Response: map[string]any{"result": 42}}},
			{FunctionResponse: &genai.FunctionResponse{Name: "boom", Response: map[string]any{"error": "kaboom"}}},
			{FunctionResponse: &genai.FunctionResponse{Name: "rows", Response: map[string]any{"result": []any{map[string]any{"a": true}, nil}}}},
		}},
		{Role: "model"},
	})
	eq(t, "context", got, []string{
		"user: hello",
		"model: Sure.",
		`call: show{"args": {"a": "x", "z": 1}}`,
		"call: ping{}",
		"result: show -> shown",
		"result: lookup -> 42",
		"result: boom -> kaboom",
		"result: rows -> [{'a': True}, None]",
		"model: ",
	})
}
