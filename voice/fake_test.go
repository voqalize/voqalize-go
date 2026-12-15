package voice

import (
	"context"
	"encoding/json"
	"fmt"
	"iter"
	"sort"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/voqalize/voqalize-go"
	"github.com/voqalize/voqalize-go/internal/clock"
)

// An in-package provider whose turns and parts mirror Gemini's
// (google-genai's Content and Part, as gemini.py builds them), and a model
// scripted as tests/unit/test_gemini_turn.py's _ScriptedModels: each request
// plays the next response of the script, up to and including its finish
// reason, and records the contents it was sent. It runs no tools: if a tool
// ran, the core ran it.

// fTurn is a Content: role "user" or "model", and parts.
type fTurn struct {
	role  string
	parts []any
}

// fPart is a Part: text (a thought when thought), a function call, or a
// function response.
type fPart struct {
	text    string
	thought bool
	call    *fCall
	resp    *fResp
}

type fCall struct {
	id   string
	name string
	args map[string]any
}

type fResp struct {
	id       string
	name     string
	response map[string]any
}

// fRequest is a turn's request settings: the tools declared and the choice.
type fRequest struct {
	tools  []Tool
	choice ToolChoice
}

// retryNote is the one shared note Content, as gemini.py's _RETRY_NOTE.
var retryNote = &fTurn{role: "user", parts: []any{&fPart{text: RetryText}}}

// fChunk is one scripted GenerateContentResponse: its parts, its finish
// reason ("" while the response goes on) and its usage.
type fChunk struct {
	parts  []*fPart
	finish string
	usage  *ModelUsage
}

// fakeModel stands in for client.models across requests.
type fakeModel struct {
	mu     sync.Mutex
	script []fChunk
	// requests are the contents of every request, rendered when it was made
	// (google-genai serialises them then: the core goes on writing).
	requests [][]string
	// lastIsNote says whether each request's last content was the retry note,
	// by identity.
	lastIsNote []bool
	// mayCall is whether each request allowed a function call.
	mayCall []bool
	// choices is each request's tool choice.
	choices []ToolChoice
	// pace is how long the model takes before each chunk (virtual time:
	// only inside a testing/synctest bubble).
	pace time.Duration
	// log gets "model:<text>" each time the model hands over a chunk, and
	// the speaker adds what it spoke, so a test can interleave the two.
	log *[]string
}

type fakeProvider struct {
	core  *VoiceCore[*fTurn, *fRequest]
	model *fakeModel
}

func (p *fakeProvider) NewUserTurn(text string) *fTurn {
	return &fTurn{role: "user", parts: []any{&fPart{text: text}}}
}
func (p *fakeProvider) NewModelTurn(parts []any) *fTurn {
	return &fTurn{role: "model", parts: append([]any(nil), parts...)}
}
func (p *fakeProvider) NewResultsTurn() *fTurn             { return &fTurn{role: "user"} }
func (p *fakeProvider) RetryNoteTurn() *fTurn              { return retryNote }
func (p *fakeProvider) TurnParts(t *fTurn) []any           { return append([]any(nil), t.parts...) }
func (p *fakeProvider) SetTurnParts(t *fTurn, parts []any) { t.parts = parts }
func (p *fakeProvider) NewTextPart(text string) any        { return &fPart{text: text} }
func (p *fakeProvider) PartText(part any) string           { return part.(*fPart).text }
func (p *fakeProvider) SetPartText(part any, text string)  { part.(*fPart).text = text }
func (p *fakeProvider) PartIsThought(part any) bool        { return part.(*fPart).thought }
func (p *fakeProvider) PartIsCall(part any) bool           { return part.(*fPart).call != nil }

func (p *fakeProvider) TurnRequest(tools []Tool, choice ToolChoice) *fRequest {
	return &fRequest{tools: tools, choice: choice}
}

func (p *fakeProvider) AnswerNowRequest(r *fRequest) *fRequest {
	return &fRequest{tools: r.tools, choice: ToolChoiceNone}
}

func (p *fakeProvider) RequestTools(r *fRequest) map[string]Tool {
	out := map[string]Tool{}
	for _, t := range r.tools {
		out[t.Name] = t
	}
	return out
}

func (p *fakeProvider) CallName(call any) string { return call.(*fCall).name }

func (p *fakeProvider) Run(ctx context.Context, s *voqalize.Session, tool *Tool, c any) any {
	fc := c.(*fCall)
	response := p.core.InvokeTool(ctx, tool, fc.name, func() (any, error) {
		args, err := json.Marshal(fc.args)
		if err != nil {
			return nil, err
		}
		return tool.Call(ctx, s, args)
	})
	return &fPart{resp: &fResp{id: fc.id, name: fc.name, response: response}}
}

func (p *fakeProvider) ModelStream(ctx context.Context, contents []*fTurn, r *fRequest) iter.Seq2[ModelChunk, error] {
	m := p.model
	m.mu.Lock()
	var rendered []string
	for _, t := range contents {
		rendered = append(rendered, shortTurn(t))
	}
	m.requests = append(m.requests, rendered)
	m.lastIsNote = append(m.lastIsNote, len(contents) > 0 && contents[len(contents)-1] == retryNote)
	mayCall := r.choice.Mode != ChoiceNone
	m.mayCall = append(m.mayCall, mayCall)
	m.choices = append(m.choices, r.choice)
	var response []fChunk
	for len(m.script) > 0 {
		ch := m.script[0]
		m.script = m.script[1:]
		if !mayCall {
			// What the model does when it may not call: it answers instead.
			var kept []*fPart
			for _, part := range ch.parts {
				if part.call == nil {
					kept = append(kept, part)
				}
			}
			ch.parts = kept
		}
		response = append(response, ch)
		if ch.finish != "" {
			break
		}
	}
	m.mu.Unlock()
	return func(yield func(ModelChunk, error) bool) {
		for _, ch := range response {
			if m.pace > 0 {
				time.Sleep(m.pace)
			}
			if err := ctx.Err(); err != nil {
				yield(ModelChunk{}, err)
				return
			}
			if m.log != nil {
				var text strings.Builder
				for _, part := range ch.parts {
					text.WriteString(part.text)
				}
				*m.log = append(*m.log, "model:"+text.String())
			}
			out := ModelChunk{
				Finished:  ch.finish != "",
				Malformed: ch.finish == "MALFORMED_FUNCTION_CALL" || ch.finish == "MALFORMED_RESPONSE",
				Usage:     ch.usage,
			}
			for _, part := range ch.parts {
				out.Parts = append(out.Parts, modelPart(part))
			}
			if !yield(out, nil) {
				return
			}
		}
	}
}

// modelPart is gemini.py's _model_part.
func modelPart(p *fPart) ModelPart {
	switch {
	case p.call != nil:
		return ModelPart{Kind: KindCall, Raw: p, Call: p.call}
	case p.thought:
		return ModelPart{Kind: KindThought, Raw: p}
	case p.text != "":
		return ModelPart{Kind: KindText, Raw: p, Text: p.text}
	}
	return ModelPart{Kind: KindOther, Raw: p}
}

// RenderTurn is engines.py's GeminiEngine.context for one Content.
func (p *fakeProvider) RenderTurn(turn any) []string {
	t := turn.(*fTurn)
	kind := "model"
	if t.role == "user" {
		kind = "user"
	}
	if len(t.parts) == 0 {
		return []string{kind + ": "}
	}
	var out []string
	for _, part := range t.parts {
		p := part.(*fPart)
		switch {
		case p.text != "":
			out = append(out, kind+": "+p.text)
		case p.call != nil:
			args, _ := json.Marshal(sortedArgs(p.call.args))
			out = append(out, "call: "+p.call.name+string(args))
		case p.resp != nil:
			got, ok := p.resp.response["error"]
			if !ok {
				got = p.resp.response["result"]
			}
			out = append(out, fmt.Sprintf("result: %s -> %v", p.resp.name, got))
		}
	}
	return out
}

func sortedArgs(m map[string]any) map[string]any {
	if m == nil {
		return map[string]any{}
	}
	return m // encoding/json sorts map keys
}

// shortTurn is test_gemini_turn.py's _history line for one Content.
func shortTurn(t *fTurn) string {
	var bits []string
	for _, part := range t.parts {
		p := part.(*fPart)
		if p.text != "" {
			bits = append(bits, p.text)
		}
		if p.call != nil {
			bits = append(bits, "call:"+p.call.name)
		}
		if p.resp != nil {
			bits = append(bits, "resp:"+p.resp.name)
		}
	}
	return t.role + ": " + strings.Join(bits, "|")
}

// ─── The script ──────────────────────────────────────────────────────────────

// text is _text: one hop that speaks, each string its own chunk.
func text(chunks ...string) []fChunk {
	out := textOpen(chunks...)
	return append(out, fChunk{finish: "STOP"})
}

// textOpen is _text(..., done=False).
func textOpen(chunks ...string) []fChunk {
	var out []fChunk
	for _, c := range chunks {
		out = append(out, fChunk{parts: []*fPart{{text: c}}})
	}
	return out
}

// calls is _calls: one hop that only calls tools.
func calls(names ...string) []fChunk {
	var parts []*fPart
	for _, n := range names {
		parts = append(parts, callPart(n))
	}
	return []fChunk{{parts: parts}, {finish: "STOP"}}
}

func callPart(name string) *fPart {
	args := map[string]any{}
	if name == "show" {
		args = map[string]any{"name": "glucose"}
	}
	return &fPart{call: &fCall{id: "id-" + name, name: name, args: args}}
}

// sayAndCall is _say_and_call: speak first, then call.
func sayAndCall(text, name string) []fChunk {
	return []fChunk{{parts: []*fPart{{text: text}}}, {parts: []*fPart{callPart(name)}}, {finish: "STOP"}}
}

func malformedChunk(reason string) fChunk { return fChunk{finish: reason} }

func join(hops ...[]fChunk) []fChunk {
	var out []fChunk
	for _, h := range hops {
		out = append(out, h...)
	}
	return out
}

// ─── A brain with five tools (_Coach) ────────────────────────────────────────

type section string

func (section) JSONSchemaEnum() []any { return []any{"glucose", "meals"} }

type sectionArgs struct {
	Name section `json:"name" jsonschema:"Section to show."`
}

func (sectionArgs) JSONSchemaDescription() string { return "Which part of the screen to show." }

type coach struct {
	mu   sync.Mutex
	ran  []string
	fake *clock.Fake
	// during runs inside a tool (lookup), when set.
	during func()
}

func (k *coach) record(name string) {
	k.mu.Lock()
	defer k.mu.Unlock()
	k.ran = append(k.ran, name)
}

func (k *coach) Ran() []string {
	k.mu.Lock()
	defer k.mu.Unlock()
	return append([]string(nil), k.ran...)
}

func (k *coach) tools() []Tool {
	return []Tool{
		NewTool("show", "Put a section of the screen in front of the caller.",
			func(ctx context.Context, s *voqalize.Session, args sectionArgs) (string, error) {
				k.record("show:" + string(args.Name))
				return "shown", nil
			}),
		NewTool("ping", "Say hello to nothing in particular.",
			func(ctx context.Context, s *voqalize.Session, _ struct{}) (string, error) {
				k.record("ping")
				if k.during != nil {
					k.during()
				}
				return "pong", nil
			}),
		NewTool("boom", "Fail.", func(ctx context.Context, s *voqalize.Session, _ struct{}) (string, error) {
			return "", fmt.Errorf("kaboom")
		}),
		NeedsResultNow(NewTool("lookup", "Read a number the model needs to answer.",
			func(ctx context.Context, s *voqalize.Session, _ struct{}) (int, error) {
				k.record("lookup")
				return 42, nil
			})),
		NewTool("slow", "Take longer than a tool may.", func(ctx context.Context, s *voqalize.Session, _ struct{}) (string, error) {
			k.fake.Advance(2 * ToolBudget)
			k.record("slow")
			return "done", nil
		}),
	}
}

// rig is one brain on the scripted model, with its log and a fake clock.
type rig struct {
	core  *VoiceCore[*fTurn, *fRequest]
	model *fakeModel
	coach *coach
	clock *clock.Fake
	log   []string
}

func newRig(script []fChunk, opts ...func(*Options)) *rig {
	r := &rig{clock: clock.NewFake(time.Unix(1000, 0))}
	r.model = &fakeModel{script: script, log: &r.log}
	r.coach = &coach{fake: r.clock}
	o := Options{Model: "gemini-test", ProviderName: "google", Tools: r.coach.tools}
	for _, f := range opts {
		f(&o)
	}
	p := &fakeProvider{model: r.model}
	r.core = New[*fTurn, *fRequest](p, o)
	p.core = r.core
	r.core.clock = r.clock
	return r
}

func (r *rig) history() []string {
	r.core.mu.Lock()
	defer r.core.mu.Unlock()
	var out []string
	for _, t := range r.core.history {
		out = append(out, shortTurn(t))
	}
	return out
}

// turn runs OnUserMessage("hello") through a recording speaker.
func (r *rig) turn(t *testing.T) []string {
	t.Helper()
	sp := &recSpeaker{ctx: context.Background(), log: &r.log}
	if err := r.core.OnUserMessage(context.Background(), nil, voqalize.UserMessage{Text: "hello"}, sp); err != nil {
		t.Fatalf("OnUserMessage: %v", err)
	}
	return sp.shape
}

func (r *rig) finalize(t *testing.T, id int64, heard, generated string) {
	t.Helper()
	if err := r.core.OnFinalize(context.Background(), nil, voqalize.Finalize{SpeechID: id, Heard: heard, Generated: generated}); err != nil {
		t.Fatal(err)
	}
}

// recSpeaker records what a turn spoke, in _shape's form: "[" for a Start,
// the text of each Chunk, "]" for an End. Each call fails with ctx's error
// once it is done (a barge-in), and on is called after each one.
type recSpeaker struct {
	ctx   context.Context
	shape []string
	log   *[]string
	id    int64
	on    func(event string)
}

func (s *recSpeaker) event(e string) error {
	if err := s.ctx.Err(); err != nil {
		return err
	}
	s.shape = append(s.shape, e)
	if s.on != nil {
		s.on(e)
	}
	return nil
}

func (s *recSpeaker) Start() (int64, error) {
	if err := s.event("["); err != nil {
		return 0, err
	}
	s.id++
	return s.id, nil
}

func (s *recSpeaker) Chunk(text string) error {
	if err := s.ctx.Err(); err != nil {
		return err
	}
	if s.log != nil {
		*s.log = append(*s.log, "spoke:"+text)
	}
	return s.event(text)
}

func (s *recSpeaker) End() error { return s.event("]") }

func equal(t *testing.T, what string, got, want any) {
	t.Helper()
	g, _ := json.Marshal(got)
	w, _ := json.Marshal(want)
	if string(g) != string(w) {
		t.Errorf("%s:\n got %s\nwant %s", what, g, w)
	}
}

func sortedKeys(m map[string]uint64) []string {
	var out []string
	for k := range m {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}
