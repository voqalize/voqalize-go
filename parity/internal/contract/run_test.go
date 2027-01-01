package contract

// The Go runner of layer 5 (parity/CONTRACT.md, "Layer 5: adapter contract").
//
// Each script runs once per engine: Go's gemini.GeminiBrain over a scripted
// gemini.Models and openai.OpenAIBrain over a scripted openai.Responses (one
// level below the brain, as Python's runner fakes client.aio.models and
// client.responses), each in one session through the public RunSession over
// an in-memory Channel inside a testing/synctest bubble, as layer 3 runs.
// The context is read with internal/voicehook. The test records what Go did
// and never judges it: the report compares with Python's run.
//
// A run that reaches something still panicking "voqalize: not implemented"
// (the brain's constructor, or a hook the SDK recovered) is pending, listed
// in go.json, so the layer lights up as the phase-4 bodies land.

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"iter"
	"log/slog"
	"math"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/openai/openai-go/v4/option"
	"github.com/openai/openai-go/v4/packages/ssestream"
	"github.com/openai/openai-go/v4/responses"
	"github.com/openai/openai-go/v4/shared"
	"google.golang.org/genai"
	"google.golang.org/protobuf/encoding/protojson"
	"google.golang.org/protobuf/proto"

	voqalize "github.com/voqalize/voqalize-go"
	"github.com/voqalize/voqalize-go/gemini"
	"github.com/voqalize/voqalize-go/internal/framespb"
	"github.com/voqalize/voqalize-go/internal/voicehook"
	"github.com/voqalize/voqalize-go/openai"
	"github.com/voqalize/voqalize-go/voice"
)

const (
	notImplemented = "voqalize: not implemented"
	openaiModel    = "gpt-x"
	system         = "be brief"
	// failsafe bounds the final wait in virtual time.
	failsafe = time.Hour
)

var capabilities = []string{
	"CAPABILITY_SPEECH_CANCEL", "CAPABILITY_STRING_CONFIG", "CAPABILITY_TURN_STEPS", "CAPABILITY_REDIAL", "CAPABILITY_LATE",
}

func repoRoot(t *testing.T) string {
	t.Helper()
	dir, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	for {
		if _, err := os.Stat(filepath.Join(dir, "parity", "go.mod")); err == nil {
			return dir
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			t.Fatal("no parity/go.mod above the test directory")
		}
		dir = parent
	}
}

// TestContractResults runs every script Go can run on both engines and, with
// PARITY_WRITE_RESULTS=1, writes parity/contract/results/go.json.
func TestContractResults(t *testing.T) {
	if v, ok := os.LookupEnv("VOQAL_GEMINI_MODEL"); ok {
		t.Fatalf("VOQAL_GEMINI_MODEL=%q is set: Python's runner clears it, so Go's DefaultModel would differ", v)
	}
	root := repoRoot(t)
	dir := filepath.Join(root, "parity", "contract")
	all, err := Load(dir)
	if err != nil {
		t.Fatal(err)
	}
	var py map[string]Run
	if res, err := LoadResults(filepath.Join(dir, "results", "python.json")); err == nil && res != nil {
		py = map[string]Run{}
		for _, r := range res.Runs {
			py[r.Key()] = r
		}
	}
	results := &Results{Source: "github.com/voqalize/voqalize-go@dev", Runs: []Run{}}
	for _, s := range all {
		if s.PythonOnly != "" {
			t.Logf("n/a     %s (python only)", s.Name)
			continue
		}
		for _, engine := range s.EnginesOf() {
			var got Run
			var pending string
			t.Run(s.Name+"/"+engine, func(t *testing.T) {
				synctest.Test(t, func(t *testing.T) { got, pending = runScript(t, s, engine) })
			})
			if pending != "" {
				t.Logf("PENDING %s.%s (%s)", s.Name, engine, pending)
				results.Pending = append(results.Pending, Pending{Name: s.Name, Engine: engine, Why: pending})
				continue
			}
			results.Runs = append(results.Runs, got)
			want, ok := py[got.Key()]
			switch {
			case !ok:
				t.Logf("ran     %s (no Python run to compare)", got.Key())
			case len(Compare(want, got)) == 0:
				t.Logf("same    %s", got.Key())
			default:
				t.Logf("DIFFERS %s", got.Key())
				for _, d := range Compare(want, got) {
					t.Logf("    %s", d)
				}
			}
		}
	}
	// PARITY_PIN_GO=1 (make parity-contract-pin) pins Go's run of every
	// go_differs engine, and removes every other pin.
	if os.Getenv("PARITY_PIN_GO") == "1" {
		pins := filepath.Join(dir, PinDir)
		got := map[string]Run{}
		for _, r := range results.Runs {
			got[r.Key()] = r
		}
		for _, s := range all {
			for _, engine := range Engines {
				key := s.Name + "." + engine
				r, ran := got[key]
				switch {
				case s.GoDiffers[engine] != "" && ran:
					if err := r.WritePin(pins); err != nil {
						t.Fatal(err)
					}
				case s.GoDiffers[engine] == "":
					if err := os.Remove(filepath.Join(pins, key+".json")); err != nil && !os.IsNotExist(err) {
						t.Fatal(err)
					}
				}
			}
		}
	}
	if os.Getenv("PARITY_WRITE_RESULTS") == "1" {
		if err := results.Write(filepath.Join(dir, "results", "go.json")); err != nil {
			t.Fatal(err)
		}
	}
}

// ─── The three tools (engines.py's Tools) ─────────────────────────────────────

// Name is _Section's Literal field: an enum named as pydantic titles the
// field, so the inlined schema reads the same.
type Name string

// JSONSchemaEnum is the Literal's values.
func (Name) JSONSchemaEnum() []any { return []any{"glucose", "meals"} }

// _Section is engines.py's _Section, under its Python name (the schema's
// title).
type _Section struct {
	Name Name `json:"name" jsonschema:"Section to show."`
}

// JSONSchemaDescription is the docstring.
func (_Section) JSONSchemaDescription() string { return "Which part of the screen to show." }

// recorder records what the tools saw, as Python's runner does.
type recorder struct {
	mu      sync.Mutex
	invoked []string
	reads   int
	// The script's brain options.
	showReturns json.RawMessage
	noteInShow  string
	appendNote  func(string)
	gated       bool
	gates       *gates
}

func (r *recorder) note(name string, args any, s *voqalize.Session) {
	b, _ := json.Marshal(args)
	r.mu.Lock()
	defer r.mu.Unlock()
	r.invoked = append(r.invoked, fmt.Sprintf("%s %s session=%v", name, b, s != nil))
}

func (r *recorder) tools() []voice.Tool {
	r.mu.Lock()
	r.reads++
	r.mu.Unlock()
	out := []voice.Tool{
		r.showTool(),
		voice.NeedsResultNow(voice.NewTool("ping", "Say hello to nothing in particular.",
			func(ctx context.Context, s *voqalize.Session, args struct{}) (string, error) {
				r.note("ping", args, s)
				return "pong", nil
			})),
		voice.NeedsResultNow(voice.NewTool("boom", "Fail.",
			func(ctx context.Context, s *voqalize.Session, args struct{}) (string, error) {
				r.note("boom", args, s)
				return "", errors.New("kaboom")
			})),
	}
	if r.gated {
		out = append(out, r.gatedTools()...)
	}
	return out
}

// gatedTools are slow and lag: each waits for the gate "tool", or for the
// turn's cancellation.
func (r *recorder) gatedTools() []voice.Tool {
	wait := func(ctx context.Context, result string) (string, error) {
		select {
		case <-r.gates.get("tool"):
			return result, nil
		case <-ctx.Done():
			return "", ctx.Err()
		}
	}
	return []voice.Tool{
		voice.NewTool("slow", "Take a while.",
			func(ctx context.Context, s *voqalize.Session, args struct{}) (string, error) {
				r.note("slow", args, s)
				return wait(ctx, "done")
			}),
		voice.NeedsResultNow(voice.NewTool("lag", "Take a while, then answer.",
			func(ctx context.Context, s *voqalize.Session, args struct{}) (string, error) {
				r.note("lag", args, s)
				return wait(ctx, "late")
			})),
	}
}

func (r *recorder) showTool() voice.Tool {
	if r.showReturns == nil {
		return voice.NewTool("show", "Put a section of the screen in front of the caller.",
			func(ctx context.Context, s *voqalize.Session, args _Section) (string, error) {
				r.note("show", args, s)
				if r.noteInShow != "" {
					r.appendNote(r.noteInShow)
				}
				return "shown", nil
			})
	}
	t := voice.NewTool("show", "Put a section of the screen in front of the caller.",
		func(ctx context.Context, s *voqalize.Session, args _Section) (any, error) {
			r.note("show", args, s)
			if r.noteInShow != "" {
				r.appendNote(r.noteInShow)
			}
			var v any
			dec := json.NewDecoder(bytes.NewReader(r.showReturns))
			dec.UseNumber()
			_ = dec.Decode(&v)
			return specialFloats(v), nil
		})
	// Python's show stays annotated -> str: keep the declaration's result type.
	t.Result = ""
	return t
}

// specialFloats turns show_returns' {"$float": "nan" | "inf" | "-inf"} into
// that float64 (JSON has none), and every number Python reads as a float
// into a float64.
func specialFloats(v any) any {
	switch x := v.(type) {
	case map[string]any:
		if f, ok := x["$float"].(string); ok && len(x) == 1 {
			switch f {
			case "nan":
				return math.NaN()
			case "inf":
				return math.Inf(1)
			case "-inf":
				return math.Inf(-1)
			}
		}
		out := map[string]any{}
		for k, e := range x {
			out[k] = specialFloats(e)
		}
		return out
	case []any:
		out := make([]any, len(x))
		for i, e := range x {
			out[i] = specialFloats(e)
		}
		return out
	case json.Number:
		// A number with a fraction or an exponent is a float in Python: a
		// float64 here. An integer stays as written (beyond int64 too).
		if strings.ContainsAny(string(x), ".eE") {
			if f, err := x.Float64(); err == nil {
				return f
			}
		}
	}
	return v
}

func (r *recorder) since(invoked, reads int) ([]string, int) {
	r.mu.Lock()
	defer r.mu.Unlock()
	return slices.Clone(r.invoked[invoked:]), r.reads - reads
}

func (r *recorder) mark() (int, int) {
	r.mu.Lock()
	defer r.mu.Unlock()
	return len(r.invoked), r.reads
}

// ─── Gates ────────────────────────────────────────────────────────────────────

type gates struct {
	mu sync.Mutex
	ch map[string]chan struct{}
}

func (g *gates) get(name string) chan struct{} {
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.ch == nil {
		g.ch = map[string]chan struct{}{}
	}
	c, ok := g.ch[name]
	if !ok {
		c = make(chan struct{})
		g.ch[name] = c
	}
	return c
}

func (g *gates) open(name string) {
	c := g.get(name)
	select {
	case <-c:
	default:
		close(c)
	}
}

// ─── Requests ─────────────────────────────────────────────────────────────────

// requestLog is the requests a scripted client recorded.
type requestLog struct {
	mu   sync.Mutex
	list []json.RawMessage
}

func (l *requestLog) add(v any) {
	b, err := json.Marshal(v)
	if err != nil {
		b, _ = json.Marshal(map[string]string{"(unrecordable)": err.Error()})
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	l.list = append(l.list, b)
}

func (l *requestLog) since(n int) []json.RawMessage {
	l.mu.Lock()
	defer l.mu.Unlock()
	return append([]json.RawMessage{}, l.list[n:]...)
}

func (l *requestLog) len() int {
	l.mu.Lock()
	defer l.mu.Unlock()
	return len(l.list)
}

// userData are the keys whose values are the user's (a call's args, a
// response, a JSON schema): the empty-dropping rule does not reach inside.
var userData = []string{"args", "response", "parametersJsonSchema", "responseJsonSchema", "parameters", "response_json_schema"}

// strip is Gemini's normalization (CONTRACT.md): drop keys whose value is
// null, "", false, {} or [], except inside user data.
func strip(v any, keep bool) any {
	switch x := v.(type) {
	case map[string]any:
		out := map[string]any{}
		for k, val := range x {
			val = strip(val, keep || slices.Contains(userData, k))
			if !keep && empty(val) {
				continue
			}
			out[k] = val
		}
		return out
	case []any:
		out := make([]any, len(x))
		for i, val := range x {
			out[i] = strip(val, keep)
		}
		return out
	}
	return v
}

func empty(v any) bool {
	switch x := v.(type) {
	case nil:
		return true
	case string:
		return x == ""
	case bool:
		return !x
	case map[string]any:
		return len(x) == 0
	case []any:
		return len(x) == 0
	}
	return false
}

func asJSON(v any) any {
	b, err := json.Marshal(v)
	if err != nil {
		return map[string]string{"(unmarshalable)": err.Error()}
	}
	var out any
	dec := json.NewDecoder(bytes.NewReader(b))
	dec.UseNumber()
	_ = dec.Decode(&out)
	return out
}

// geminiRequest is one GenerateContentStream call, normalized as Python's
// runner normalizes it: the config's system instruction as its text, its
// tools' function declarations flattened, then strip.
func geminiRequest(model string, contents []*genai.Content, config *genai.GenerateContentConfig) any {
	cfg, _ := asJSON(config).(map[string]any)
	if cfg == nil {
		cfg = map[string]any{}
	}
	si := ""
	if config != nil && config.SystemInstruction != nil {
		for _, p := range config.SystemInstruction.Parts {
			if p != nil {
				si += p.Text
			}
		}
	}
	delete(cfg, "systemInstruction")
	cfg["systemInstruction"] = si
	if tools, ok := cfg["tools"].([]any); ok {
		var decls []any
		for _, t := range tools {
			tm, _ := t.(map[string]any)
			fds, _ := tm["functionDeclarations"].([]any)
			decls = append(decls, fds...)
			delete(tm, "functionDeclarations")
			if len(tm) > 0 {
				decls = append(decls, map[string]any{"(other tool)": tm})
			}
		}
		cfg["tools"] = decls
	}
	return strip(map[string]any{"model": model, "contents": asJSON(contents), "config": cfg}, false)
}

// ─── Engine: Gemini ───────────────────────────────────────────────────────────

// geminiModels stands in for client.Models: one scripted hop per request.
type geminiModels struct {
	mu    sync.Mutex
	hops  []Hop
	gates *gates
	log   *requestLog
}

func (m *geminiModels) GenerateContentStream(ctx context.Context, model string, contents []*genai.Content, config *genai.GenerateContentConfig) iter.Seq2[*genai.GenerateContentResponse, error] {
	m.log.add(geminiRequest(model, contents, config))
	m.mu.Lock()
	hop := Hop{Finish: "stop"}
	if len(m.hops) > 0 {
		hop, m.hops = m.hops[0], m.hops[1:]
	}
	m.mu.Unlock()
	if config != nil && config.ToolConfig != nil && config.ToolConfig.FunctionCallingConfig != nil &&
		config.ToolConfig.FunctionCallingConfig.Mode == genai.FunctionCallingConfigModeNone {
		hop = hop.NoCalls()
	}
	return func(yield func(*genai.GenerateContentResponse, error) bool) {
		for i, it := range hop.Items {
			if it.Wait != "" {
				select {
				case <-m.gates.get(it.Wait):
				case <-ctx.Done():
					yield(nil, ctx.Err())
					return
				}
				continue
			}
			if it.Raise != nil {
				yield(nil, errors.New(*it.Raise))
				return
			}
			if it.Chunk != nil {
				var parts []*genai.Part
				for j, in := range it.Chunk {
					parts = append(parts, geminiParts(fmt.Sprintf("call_%d_%d_%s", i, j, in.Call), in)...)
				}
				if !yield(geminiChunk(parts, "", nil), nil) {
					return
				}
				continue
			}
			for _, p := range geminiParts(fmt.Sprintf("call_%d_%s", i, it.Call), it) {
				if !yield(geminiChunk([]*genai.Part{p}, "", nil), nil) {
					return
				}
			}
		}
		switch hop.Finish {
		case "none":
		case "failed", "error":
			yield(nil, errors.New("stream broke"))
		default:
			yield(geminiChunk(nil, hop.Finish, hop.Usage), nil)
		}
	}
}

// geminiParts are an item's parts, a call's with this id.
func geminiParts(id string, it Item) []*genai.Part {
	var out []*genai.Part
	switch {
	case it.Say != nil:
		for _, c := range it.Say {
			if c != "" {
				out = append(out, &genai.Part{Text: c})
			}
		}
	case it.Thought != nil:
		out = []*genai.Part{{Text: *it.Thought, Thought: true}}
	default:
		out = []*genai.Part{{FunctionCall: &genai.FunctionCall{ID: id, Name: it.Call, Args: geminiArgs(it)}}}
	}
	if it.Signature != "" && len(out) > 0 {
		sig, _ := base64.StdEncoding.DecodeString(it.Signature)
		out[0].ThoughtSignature = sig
	}
	return out
}

// geminiArgs: Gemini declares a tool's one argument model as "args", so the
// call carries {"args": {...}}; no arguments, {}.
func geminiArgs(it Item) map[string]any {
	out := map[string]any{}
	if it.RawArgs != nil {
		_ = json.Unmarshal([]byte(*it.RawArgs), &out)
		return out
	}
	var args map[string]any
	_ = json.Unmarshal(it.Args, &args)
	if len(args) > 0 {
		out["args"] = args
	}
	return out
}

func geminiChunk(parts []*genai.Part, finish string, u *Usage) *genai.GenerateContentResponse {
	c := &genai.Candidate{Content: &genai.Content{Role: "model", Parts: parts}}
	switch finish {
	case "stop":
		c.FinishReason = genai.FinishReasonStop
	case "malformed":
		c.FinishReason = genai.FinishReasonMalformedFunctionCall
	default:
		if geminiReason(finish) {
			c.FinishReason = genai.FinishReason(finish)
		}
	}
	r := &genai.GenerateContentResponse{Candidates: []*genai.Candidate{c}}
	if u != nil {
		r.UsageMetadata = &genai.GenerateContentResponseUsageMetadata{
			PromptTokenCount:        int32(u.Input),
			CachedContentTokenCount: int32(u.CachedInput),
			CandidatesTokenCount:    int32(u.Output),
			ThoughtsTokenCount:      int32(u.Reasoning),
		}
	}
	return r
}

// geminiCoach is engines.py's GeminiCoach: the brain with the three tools
// and, when the script says, a greeting.
type geminiCoach struct {
	*gemini.GeminiBrain
	greeting string
	turn     turnOpts
}

type turnOpts struct {
	respondWith string
	sayLine     *SayLine
	// turns counts the turns in OnUserMessage; sideBySide is set when one
	// starts while another is still there (CONTRACT.md: no script may).
	turns      *atomic.Int32
	sideBySide *atomic.Bool
}

func (o turnOpts) choice() voice.ToolChoice {
	switch {
	case o.respondWith == "none":
		return voice.ToolChoiceNone
	case strings.HasPrefix(o.respondWith, "only:"):
		return voice.ToolChoiceOnly(strings.TrimPrefix(o.respondWith, "only:"))
	}
	return voice.ToolChoiceAuto
}

type turner interface {
	AppendNote(string)
	SayLine(voqalize.Speaker, string, voice.SayLineOptions) error
	Respond(context.Context, *voqalize.Session, voqalize.Speaker) error
	RespondWith(context.Context, *voqalize.Session, voqalize.Speaker, voice.ToolChoice) error
	OnUserMessage(context.Context, *voqalize.Session, voqalize.UserMessage, voqalize.Speaker) error
}

func (o turnOpts) onUserMessage(b turner, ctx context.Context, s *voqalize.Session, msg voqalize.UserMessage, out voqalize.Speaker) error {
	if o.turns.Add(1) > 1 {
		o.sideBySide.Store(true)
	}
	defer o.turns.Add(-1)
	if o.respondWith == "" && o.sayLine == nil {
		return b.OnUserMessage(ctx, s, msg, out)
	}
	b.AppendNote(msg.Text)
	if o.sayLine != nil {
		if err := b.SayLine(out, o.sayLine.Line, voice.SayLineOptions{Remember: o.sayLine.Remember}); err != nil {
			return err
		}
	}
	if o.respondWith != "" {
		return b.RespondWith(ctx, s, out, o.choice())
	}
	return b.Respond(ctx, s, out)
}

func (b *geminiCoach) OnUserMessage(ctx context.Context, s *voqalize.Session, msg voqalize.UserMessage, out voqalize.Speaker) error {
	return b.turn.onUserMessage(b.GeminiBrain, ctx, s, msg, out)
}

func (b *openaiCoach) OnUserMessage(ctx context.Context, s *voqalize.Session, msg voqalize.UserMessage, out voqalize.Speaker) error {
	return b.turn.onUserMessage(b.OpenAIBrain, ctx, s, msg, out)
}

func (b *geminiCoach) Greet(ctx context.Context, s *voqalize.Session) (string, error) {
	return b.greeting, nil
}

// ─── Engine: OpenAI ───────────────────────────────────────────────────────────

// openaiEvent is one scripted stream event, or a gate to wait on.
type openaiEvent struct {
	typ   string
	data  []byte
	wait  string
	raise string
}

// openaiEvents is a hop as the Responses API streams it, the same JSON
// Python's runner hands to the openai package's constructor.
func openaiEvents(hop Hop) []openaiEvent {
	var out []openaiEvent
	seq := 0
	ev := func(body map[string]any) {
		body["sequence_number"] = seq
		seq++
		b, _ := json.Marshal(body)
		out = append(out, openaiEvent{typ: body["type"].(string), data: b})
	}
	ev(map[string]any{"type": "response.created", "response": map[string]any{
		"id": "resp_1", "object": "response", "status": "in_progress", "output": []any{}}})
	for i, it := range hop.Items {
		switch {
		case it.Wait != "":
			out = append(out, openaiEvent{wait: it.Wait})
		case it.Raise != nil:
			out = append(out, openaiEvent{raise: *it.Raise})
		case it.Say != nil:
			if it.Phase != "" {
				ev(map[string]any{"type": "response.output_item.added", "output_index": i, "item": map[string]any{
					"type": "message", "id": fmt.Sprintf("msg_%d", i), "role": "assistant", "status": "in_progress",
					"content": []any{}, "phase": it.Phase}})
			}
			for _, c := range it.Say {
				ev(map[string]any{"type": "response.output_text.delta", "item_id": fmt.Sprintf("msg_%d", i),
					"output_index": i, "content_index": 0, "delta": c, "logprobs": []any{}})
			}
		case it.Thought != nil:
			ev(map[string]any{"type": "response.output_item.done", "output_index": i, "item": map[string]any{
				"type": "reasoning", "id": fmt.Sprintf("rs_%d", i), "summary": []any{},
				"encrypted_content": *it.Thought, "status": "completed"}})
		default:
			ev(map[string]any{"type": "response.output_item.done", "output_index": i, "item": map[string]any{
				"type": "function_call", "id": fmt.Sprintf("fc_%d", i), "call_id": fmt.Sprintf("call_%d_%s", i, it.Call),
				"name": it.Call, "arguments": openaiArguments(it), "status": "completed"}})
		}
	}
	switch hop.Finish {
	case "failed":
		ev(map[string]any{"type": "response.failed", "response": map[string]any{"id": "resp_1", "object": "response", "status": "failed", "output": []any{},
			"error": map[string]any{"code": "server_error", "message": "The model is down — sorry"}}})
		return out
	case "error":
		ev(map[string]any{"type": "error", "code": "rate_limit_exceeded", "message": "Slow down — please", "param": nil})
		return out
	}
	if hop.Finish != "none" {
		body := map[string]any{"id": "resp_1", "object": "response", "status": "completed", "output": []any{}}
		typ := "response.completed"
		if hop.Finish == "incomplete" {
			typ = "response.incomplete"
			body["status"] = "incomplete"
		}
		if u := hop.Usage; u != nil {
			body["usage"] = map[string]any{
				"input_tokens":          u.Input,
				"input_tokens_details":  map[string]any{"cached_tokens": u.CachedInput},
				"output_tokens":         u.Output + u.Reasoning,
				"output_tokens_details": map[string]any{"reasoning_tokens": u.Reasoning},
				"total_tokens":          u.Input + u.Output + u.Reasoning,
			}
		}
		ev(map[string]any{"type": typ, "response": body})
	}
	return out
}

// openaiArguments: OpenAI declares the parameters flat, so the arguments are
// the tool's own, as compact JSON with sorted keys (Python's
// json.dumps(separators=(",", ":"), sort_keys=True)).
func openaiArguments(it Item) string {
	if it.RawArgs != nil {
		return *it.RawArgs
	}
	var args map[string]any
	_ = json.Unmarshal(it.Args, &args)
	if args == nil {
		args = map[string]any{}
	}
	var b bytes.Buffer
	enc := json.NewEncoder(&b)
	enc.SetEscapeHTML(false)
	_ = enc.Encode(args)
	return strings.TrimSuffix(b.String(), "\n")
}

// decoder yields the scripted events to ssestream.Stream, blocking at a gate.
type decoder struct {
	ctx    context.Context
	events []openaiEvent
	gates  *gates
	cur    ssestream.Event
	err    error
}

func (d *decoder) Next() bool {
	for len(d.events) > 0 {
		e := d.events[0]
		d.events = d.events[1:]
		if e.raise != "" {
			d.err = errors.New(e.raise)
			return false
		}
		if e.wait != "" {
			select {
			case <-d.gates.get(e.wait):
				continue
			case <-d.ctx.Done():
				d.err = d.ctx.Err()
				return false
			}
		}
		d.cur = ssestream.Event{Type: e.typ, Data: e.data}
		return true
	}
	return false
}

func (d *decoder) Event() ssestream.Event { return d.cur }
func (d *decoder) Close() error           { return nil }
func (d *decoder) Err() error             { return d.err }

// responsesFake stands in for client.Responses: one scripted response per
// request. It records the body as NewStreaming sends it: the params'
// JSON, plus "stream": true, which NewStreaming always adds.
type responsesFake struct {
	mu    sync.Mutex
	hops  []Hop
	gates *gates
	log   *requestLog
}

func (f *responsesFake) NewStreaming(ctx context.Context, body responses.ResponseNewParams, opts ...option.RequestOption) *ssestream.Stream[responses.ResponseStreamEventUnion] {
	req, _ := asJSON(body).(map[string]any)
	if req == nil {
		req = map[string]any{}
	}
	req["stream"] = true
	f.log.add(req)
	f.mu.Lock()
	hop := Hop{Finish: "stop"}
	if len(f.hops) > 0 {
		hop, f.hops = f.hops[0], f.hops[1:]
	}
	f.mu.Unlock()
	if req["tool_choice"] == "none" {
		hop = hop.NoCalls()
	}
	return ssestream.NewStream[responses.ResponseStreamEventUnion](&decoder{ctx: ctx, events: openaiEvents(hop), gates: f.gates}, nil)
}

type openaiCoach struct {
	*openai.OpenAIBrain
	greeting string
	turn     turnOpts
}

func (b *openaiCoach) Greet(ctx context.Context, s *voqalize.Session) (string, error) {
	return b.greeting, nil
}

// ─── The in-memory socket (layer 3's) ─────────────────────────────────────────

type memChannel struct {
	inbox chan []byte // a nil message = closed
	mu    sync.Mutex
	out   [][]byte
}

var errClosed = errors.New("closed by the script")

func (c *memChannel) Send(ctx context.Context, data []byte) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.out = append(c.out, append([]byte(nil), data...))
	return nil
}

func (c *memChannel) Recv(ctx context.Context) ([]byte, error) {
	select {
	case b := <-c.inbox:
		if b == nil {
			c.inbox <- nil
			return nil, errClosed
		}
		return b, nil
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

func (c *memChannel) take() [][]byte {
	c.mu.Lock()
	defer c.mu.Unlock()
	out := c.out
	c.out = nil
	return out
}

func encode(t *testing.T, v any) []byte {
	raw, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	var env framespb.Envelope
	if err := protojson.Unmarshal(raw, &env); err != nil {
		t.Fatalf("encode %s: %v", raw, err)
	}
	b, err := proto.Marshal(&env)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func renderFrame(b []byte) json.RawMessage {
	var env framespb.Envelope
	if err := proto.Unmarshal(b, &env); err != nil {
		j, _ := json.Marshal(map[string]string{"(undecodable)": hex.EncodeToString(b), "error": err.Error()})
		return j
	}
	j, err := protojson.MarshalOptions{UseProtoNames: true}.Marshal(&env)
	if err != nil {
		j, _ = json.Marshal(map[string]string{"(unrenderable)": hex.EncodeToString(b), "error": err.Error()})
	}
	return compact(j)
}

// ─── Panics the SDK recovered ─────────────────────────────────────────────────

// panicLog keeps the panics the SDK logs as "voqalize: brain hook panicked".
type panicLog struct {
	mu     sync.Mutex
	panics []string
}

func (p *panicLog) Enabled(context.Context, slog.Level) bool { return true }
func (p *panicLog) WithAttrs([]slog.Attr) slog.Handler       { return p }
func (p *panicLog) WithGroup(string) slog.Handler            { return p }
func (p *panicLog) Handle(_ context.Context, r slog.Record) error {
	if r.Message != "voqalize: brain hook panicked" {
		return nil
	}
	r.Attrs(func(a slog.Attr) bool {
		if a.Key == "panic" {
			p.mu.Lock()
			p.panics = append(p.panics, a.Value.String())
			p.mu.Unlock()
		}
		return true
	})
	return nil
}

func (p *panicLog) take() []string {
	p.mu.Lock()
	defer p.mu.Unlock()
	out := p.panics
	p.panics = nil
	return out
}

// ─── One script on one engine ─────────────────────────────────────────────────

func runScript(t *testing.T, s Script, engine string) (res Run, pending string) {
	g := &gates{}
	rec := &recorder{showReturns: s.Brain.ShowReturns, noteInShow: s.Brain.NoteInShow, gated: s.Brain.GatedTools, gates: g}
	topts := turnOpts{respondWith: s.Brain.RespondWith, sayLine: s.Brain.SayLine, turns: &atomic.Int32{}, sideBySide: &atomic.Bool{}}
	var setSystem func(string)
	log := &requestLog{}
	plog := &panicLog{}
	saved := slog.Default()
	slog.SetDefault(slog.New(plog))
	defer slog.SetDefault(saved)

	var brain voqalize.Brain
	var core any
	hops := slices.Clone(s.Hops)
	greeting := ""
	if s.Brain.Greet != nil {
		greeting = *s.Brain.Greet
	}
	maxHops := 0
	if s.Brain.MaxToolHops != nil {
		maxHops = *s.Brain.MaxToolHops
		if maxHops == 0 {
			maxHops = -1 // Python's max_tool_hops=0
		}
	}
	build := func() {
		switch engine {
		case "gemini":
			b := gemini.New(&geminiModels{hops: hops, gates: g, log: log}, gemini.Options{
				SystemInstruction: system, MaxToolHops: maxHops, NoReportSteps: s.Brain.NoReportSteps, Tools: rec.tools,
			})
			brain, core = &geminiCoach{GeminiBrain: b, greeting: greeting, turn: topts}, b
			rec.appendNote, setSystem = b.AppendNote, b.SetSystemInstruction
		default:
			b := openai.New(&responsesFake{hops: hops, gates: g, log: log}, openai.Options{
				SystemInstruction: system, Model: openaiModel, Reasoning: shared.ReasoningEffort(s.Brain.Reasoning),
				MaxToolHops: maxHops, NoReportSteps: s.Brain.NoReportSteps, Tools: rec.tools,
			})
			brain, core = &openaiCoach{OpenAIBrain: b, greeting: greeting, turn: topts}, b
			rec.appendNote, setSystem = b.AppendNote, b.SetSystemInstruction
		}
	}
	if p := catch(build); p != "" {
		if strings.Contains(p, notImplemented) {
			return Run{}, "building the brain: " + notImplemented
		}
		t.Fatalf("building the brain panicked: %s", p)
	}

	ch := &memChannel{inbox: make(chan []byte, 64)}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan error, 1)
	go func() {
		done <- voqalize.RunSession(ctx, ch, func(context.Context, voqalize.Identity) (voqalize.Brain, error) {
			return brain, nil
		}, voqalize.RunOptions{SessionID: "s", AllowUnverified: true})
	}()
	synctest.Wait()

	res = Run{Name: s.Name, Engine: engine}
	var starts []uint64
	turn := uint64(1)
	steps := append([]Step{{}}, s.Steps...)
	for i, st := range steps {
		invoked, reads := rec.mark()
		asked := log.len()
		switch {
		case i == 0:
			ch.inbox <- encode(t, map[string]any{"session_start": map[string]any{
				"session_id": "s", "turn_id": 1, "wire_version": 3, "capabilities": capabilities}})
		case st.User != nil:
			turn++
			ch.inbox <- encode(t, map[string]any{"user_message": map[string]any{"turn_id": turn, "text": *st.User}})
		case st.Finalize != nil:
			var id uint64
			if st.Finalize.SpeechID != nil {
				id = *st.Finalize.SpeechID
			} else if st.Finalize.Unit <= len(starts) {
				id = starts[st.Finalize.Unit-1]
			} else {
				t.Errorf("%s: step %d: unit %d never started (%d did)", s.Name, i, st.Finalize.Unit, len(starts))
			}
			ch.inbox <- encode(t, map[string]any{"finalize": map[string]any{"speech_id": id, "heard_text": st.Finalize.Heard}})
		case st.Open != "":
			g.open(st.Open)
		case st.SetSystem != nil:
			setSystem(*st.SetSystem)
		case st.AppendNote != nil:
			rec.appendNote(*st.AppendNote)
		case st.Advance != nil:
			time.Sleep(time.Duration(*st.Advance * float64(time.Second)))
		case st.Interrupt:
			ch.inbox <- encode(t, map[string]any{"interruption": map[string]any{"through_turn": turn}})
		default:
			t.Fatalf("%s: step %d: not a step Go runs", s.Name, i)
		}
		synctest.Wait()
		step := StepResult{Frames: []json.RawMessage{}, Requests: log.since(asked)}
		for _, b := range ch.take() {
			f := renderFrame(b)
			step.Frames = append(step.Frames, f)
			var m struct {
				SpeechStart *struct {
					SpeechID string `json:"speech_id"`
				} `json:"speech_start"`
			}
			if json.Unmarshal(f, &m) == nil && m.SpeechStart != nil {
				var id uint64
				fmt.Sscan(m.SpeechStart.SpeechID, &id)
				starts = append(starts, id)
			}
		}
		step.Tools, step.ToolsRead = rec.since(invoked, reads)
		if step.Tools == nil {
			step.Tools = []string{}
		}
		lines, ok := voicehook.Context(core)
		if !ok {
			return Run{}, fmt.Sprintf("step %d: no voicehook renderer for %T yet", i, core)
		}
		step.Context = lines
		if step.Context == nil {
			step.Context = []string{}
		}
		step.Panics = plog.take()
		for _, p := range step.Panics {
			if strings.Contains(p, notImplemented) {
				cancel()
				<-done
				return Run{}, fmt.Sprintf("step %d: a hook panicked: %s", i, p)
			}
		}
		res.Steps = append(res.Steps, step)
	}
	if topts.sideBySide.Load() {
		t.Errorf("%s.%s: a user message started a turn while the last one still ran: Go runs the two side by side, "+
			"so the run's order is not fixed (CONTRACT.md, \"Layer 5\": end the turn first)", s.Name, engine)
	}
	ch.inbox <- nil
	select {
	case err := <-done:
		res.Ended = "ok"
		if err != nil {
			t.Logf("RunSession returned %v", err)
			res.Ended = "error"
		}
	case <-time.After(failsafe):
		res.Ended = "hung"
		cancel()
		<-done
	}
	if p := plog.take(); len(p) > 0 && slices.ContainsFunc(p, func(s string) bool { return strings.Contains(s, notImplemented) }) {
		return Run{}, "closing the session: a hook panicked: " + strings.Join(p, "; ")
	}
	return res, ""
}

// catch runs f and returns what it panicked with, "" when it did not.
func catch(f func()) (p string) {
	defer func() {
		if r := recover(); r != nil {
			p = fmt.Sprint(r)
		}
	}()
	f()
	return ""
}
