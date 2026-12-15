package gemini

// The requests GeminiBrain sends, compared with Python's.
//
// testdata/requests/python.json is what Python's GeminiBrain (voqalize-agent-
// sdk 0.18.0 on google-genai 3.9.0) POSTs for each scenario of
// testdata/requests/probe.py: its own _turn_request / _answer_now_request /
// _retry_note_turn / _model_stream on a real client whose transport records
// the body. Regenerate with `make parity-python`, then
// `parity/.venv/bin/python gemini/testdata/requests/probe.py`.
//
// Here the same scenarios run Go's provider on a real genai client pointed at
// an httptest server, and the two bodies are compared as JSON values (member
// order aside), after one normalisation: google-genai 3.9 writes three keys
// in snake case (parameters_json_schema, response_json_schema,
// thinking_level) where the Go client writes the API's camel case; the API
// takes either (proto3 JSON).

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"reflect"
	"strings"
	"sync"
	"testing"

	"google.golang.org/genai"

	"github.com/voqalize/voqalize-go/voice"
)

// The probe's tools, as Go declares them (Python's Probe brain). A named type
// with JSONSchemaEnum is Python's Literal (voice.NewTool's mapping); a struct
// is a BaseModel unless it has ActionName (Python's Action).

type SectionName string

func (SectionName) JSONSchemaEnum() []any { return []any{"glucose", "meals"} }

type Section struct {
	Name SectionName `json:"name" jsonschema:"Section to show."`
}

func (Section) JSONSchemaDescription() string { return "Which part of the screen to show." }
func (Section) ActionName() string            { return "section" }

type Query struct {
	Q    string   `json:"q"`
	N    int      `json:"n,omitempty"`
	Tags []string `json:"tags,omitempty"`
	Note *string  `json:"note,omitempty"`
}

func (Query) ActionName() string { return "query" }

type Row struct {
	Name string `json:"name"`
}

type Pick struct {
	Which *SectionName  `json:"which,omitempty"`
	Rows  []Row         `json:"rows,omitempty"`
	Order []SectionName `json:"order"`
}

func (Pick) JSONSchemaDescription() string {
	return "A plain model: extra keys allowed, a nested model, an optional Literal."
}

// probeTools are Probe.tools, built by hand (the declaration reads Name,
// Description, Args and Result only).
func probeTools() []voice.Tool {
	return []voice.Tool{
		{Name: "show", Description: "Put a section of the screen in front of the caller.", Args: Section{}, Result: ""},
		{Name: "ping", Description: "Say hello to nothing in particular.", Args: struct{}{}, Result: ""},
		voice.NeedsResultNow(voice.Tool{Name: "lookup", Description: "Read a number the model needs to answer.", Args: struct{}{}, Result: 0}),
		{
			Name:        "search",
			Description: "Search the catalogue.\n\nIndented second paragraph, as a docstring has it.",
			Args:        Query{}, Result: map[string]int{},
		},
		{Name: "pick", Description: "Pick one.", Args: Pick{}, Result: SectionName("")},
	}
}

// shapeTools are probe.py's Shapes.tools: every result type, and a tool with
// no description.
func shapeTools() []voice.Tool {
	var anything any
	return []voice.Tool{
		{Name: "bare", Args: Query{}, Result: struct{}{}},
		{Name: "rows", Description: "Rows.", Args: Query{}, Result: []Section(nil)},
		{Name: "one", Description: "One.", Args: Query{}, Result: Section{}},
		{Name: "maybe", Description: "Maybe.", Args: Query{}, Result: (*int)(nil)},
		{Name: "flag", Description: "Flag.", Args: Query{}, Result: false},
		{Name: "ratio", Description: "Ratio.", Args: Query{}, Result: 0.0},
		{Name: "loose", Description: "Loose.", Args: Query{}, Result: map[string]any(nil)},
		{Name: "anything", Description: "Anything.", Args: Query{}, Result: anything},
	}
}

func userTurn(text string) *genai.Content {
	return &genai.Content{Role: "user", Parts: []*genai.Part{{Text: text}}}
}

// probeHistory is probe.py's history().
func probeHistory() []*genai.Content {
	return []*genai.Content{
		userTurn("hello"),
		{Role: "model", Parts: []*genai.Part{
			{Text: "weighing it up", Thought: true, ThoughtSignature: []byte("sig-1")},
			{Text: "Opening it now."},
			{
				FunctionCall:     &genai.FunctionCall{ID: "call-7", Name: "show", Args: map[string]any{"args": map[string]any{"name": "glucose"}}},
				ThoughtSignature: []byte("sig-2"),
			},
			{FunctionCall: &genai.FunctionCall{Name: "search", Args: map[string]any{"args": map[string]any{"q": "tea", "n": 3.0}}}},
		}},
		{Role: "user", Parts: []*genai.Part{
			{FunctionResponse: &genai.FunctionResponse{ID: "call-7", Name: "show", Response: map[string]any{"result": "shown"}}},
			{FunctionResponse: &genai.FunctionResponse{Name: "search", Response: map[string]any{"error": "there is no tool named 'search'"}}},
		}},
		{Role: "user", Parts: []*genai.Part{}},
		userTurn("and the meals?"),
	}
}

// recorder is the API: it keeps each request's path and body and answers
// with an empty stream.
type recorder struct {
	mu   sync.Mutex
	sent []sentRequest
}

type sentRequest struct {
	Path string `json:"path"`
	Body any    `json:"body"`
}

func (r *recorder) ServeHTTP(w http.ResponseWriter, req *http.Request) {
	b, _ := io.ReadAll(req.Body)
	var body any
	if err := json.Unmarshal(b, &body); err != nil {
		body = map[string]any{"(undecodable)": string(b)}
	}
	path := strings.TrimPrefix(req.URL.Path, "/")
	path = strings.TrimPrefix(path, "v1beta/")
	if req.URL.RawQuery != "" {
		path += "?" + req.URL.RawQuery
	}
	r.mu.Lock()
	r.sent = append(r.sent, sentRequest{Path: path, Body: body})
	r.mu.Unlock()
	w.Header().Set("Content-Type", "text/event-stream")
}

func realModels(t *testing.T) (Models, *recorder) {
	t.Helper()
	rec := &recorder{}
	srv := httptest.NewServer(rec)
	t.Cleanup(srv.Close)
	client, err := genai.NewClient(context.Background(), &genai.ClientConfig{
		APIKey:      "not-used-no-call-is-made",
		Backend:     genai.BackendGeminiAPI,
		HTTPClient:  srv.Client(),
		HTTPOptions: genai.HTTPOptions{BaseURL: srv.URL, APIVersion: "v1beta"},
	})
	if err != nil {
		t.Fatal(err)
	}
	return client.Models, rec
}

func send(t *testing.T, p *provider, contents []*genai.Content, request *genai.GenerateContentConfig) {
	t.Helper()
	for _, err := range p.ModelStream(context.Background(), contents, request) {
		if err != nil {
			t.Fatalf("stream: %v", err)
		}
	}
}

func TestRequestParity(t *testing.T) {
	raw, err := os.ReadFile("testdata/requests/python.json")
	if err != nil {
		t.Fatal(err)
	}
	var want map[string]sentRequest
	if err := json.Unmarshal(raw, &want); err != nil {
		t.Fatal(err)
	}
	low := &genai.ThinkingConfig{ThinkingLevel: genai.ThinkingLevelLow}
	scenarios := []struct {
		name     string
		tools    func() []voice.Tool
		thinking *genai.ThinkingConfig
		run      func(p *provider, tools []voice.Tool) ([]*genai.Content, *genai.GenerateContentConfig)
	}{
		{"no_tools", nil, nil, func(p *provider, tools []voice.Tool) ([]*genai.Content, *genai.GenerateContentConfig) {
			return []*genai.Content{userTurn("hello")}, p.TurnRequest(tools, voice.ToolChoice{})
		}},
		{"none_without_tools", nil, nil, func(p *provider, tools []voice.Tool) ([]*genai.Content, *genai.GenerateContentConfig) {
			return []*genai.Content{userTurn("hello")}, p.TurnRequest(tools, voice.ToolChoiceNone)
		}},
		{"auto", probeTools, nil, func(p *provider, tools []voice.Tool) ([]*genai.Content, *genai.GenerateContentConfig) {
			return probeHistory(), p.TurnRequest(tools, voice.ToolChoiceAuto)
		}},
		{"none", probeTools, nil, func(p *provider, tools []voice.Tool) ([]*genai.Content, *genai.GenerateContentConfig) {
			return probeHistory(), p.TurnRequest(tools, voice.ToolChoiceNone)
		}},
		{"only", probeTools, nil, func(p *provider, tools []voice.Tool) ([]*genai.Content, *genai.GenerateContentConfig) {
			return probeHistory(), p.TurnRequest(tools, voice.ToolChoiceOnly("show"))
		}},
		{"answer_now", probeTools, nil, func(p *provider, tools []voice.Tool) ([]*genai.Content, *genai.GenerateContentConfig) {
			return probeHistory(), p.AnswerNowRequest(p.TurnRequest(tools, voice.ToolChoice{}))
		}},
		{"retry", probeTools, nil, func(p *provider, tools []voice.Tool) ([]*genai.Content, *genai.GenerateContentConfig) {
			return append(probeHistory(), p.RetryNoteTurn()), p.TurnRequest(tools, voice.ToolChoice{})
		}},
		{"thinking_and_prompt", probeTools, low, func(p *provider, tools []voice.Tool) ([]*genai.Content, *genai.GenerateContentConfig) {
			p.setSystemInstruction("be very brief", nil)
			return []*genai.Content{userTurn("hello")}, p.TurnRequest(tools, voice.ToolChoice{})
		}},
		{"shapes", shapeTools, nil, func(p *provider, tools []voice.Tool) ([]*genai.Content, *genai.GenerateContentConfig) {
			return []*genai.Content{userTurn("hello")}, p.TurnRequest(tools, voice.ToolChoice{})
		}},
	}
	if len(scenarios) != len(want) {
		t.Errorf("%d scenarios here, %d in python.json", len(scenarios), len(want))
	}
	for _, sc := range scenarios {
		t.Run(sc.name, func(t *testing.T) {
			models, rec := realModels(t)
			thinking := sc.thinking
			if thinking == nil {
				v := VoiceThinking
				thinking = &v
			}
			p := newProvider(models, "gemini-3.5-flash", "be brief", thinking)
			var tools []voice.Tool
			if sc.tools != nil {
				tools = sc.tools()
			}
			contents, request := sc.run(p, tools)
			send(t, p, contents, request)
			if len(rec.sent) != 1 {
				t.Fatalf("%d requests, want 1", len(rec.sent))
			}
			got := rec.sent[0]
			py, ok := want[sc.name]
			if !ok {
				t.Fatalf("no Python request %q", sc.name)
			}
			if got.Path != py.Path {
				t.Errorf("path %q, Python's %q", got.Path, py.Path)
			}
			g, w := normalize(got.Body), normalize(py.Body)
			if !reflect.DeepEqual(g, w) {
				gj, _ := json.MarshalIndent(g, "", " ")
				wj, _ := json.MarshalIndent(w, "", " ")
				t.Errorf("request body differs from Python's\n--- go\n%s\n--- python\n%s", gj, wj)
			}
		})
	}
}

// normalize also reads an empty "parts" list and an empty "description" as
// absent, as the API does (proto3: an empty repeated field or string is not
// set): google-genai writes them, and genai's Go types cannot (omitempty).
// The first is an empty results turn ("parts": []), the second a tool with no
// docstring ("description": "").
//
// snakeKeys are the keys google-genai 3.9 writes in snake case.
var snakeKeys = map[string]string{
	"parameters_json_schema": "parametersJsonSchema",
	"response_json_schema":   "responseJsonSchema",
	"thinking_level":         "thinkingLevel",
}

func normalize(v any) any {
	switch x := v.(type) {
	case map[string]any:
		out := make(map[string]any, len(x))
		for k, e := range x {
			if l, ok := e.([]any); ok && k == "parts" && len(l) == 0 {
				continue
			}
			if e == "" && k == "description" {
				continue
			}
			if c, ok := snakeKeys[k]; ok {
				k = c
			}
			out[k] = normalize(e)
		}
		return out
	case []any:
		out := make([]any, len(x))
		for i, e := range x {
			out[i] = normalize(e)
		}
		return out
	}
	return v
}
