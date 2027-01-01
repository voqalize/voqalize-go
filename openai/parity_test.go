package openai

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"maps"
	"os"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/openai/openai-go/v4/option"
	"github.com/openai/openai-go/v4/shared"

	"github.com/voqalize/voqalize-go"
	"github.com/voqalize/voqalize-go/voice"
	"github.com/voqalize/voqalize-go/wire"
)

// Request-JSON parity with Python. testdata/python_requests.json holds, per
// scenario, every request Python's OpenAIBrain made over a real AsyncOpenAI
// client (the HTTP body), with the context and request settings its
// _model_stream was handed and the stream that answered it. Regenerate with
// testdata/python_requests.py (its docstring says how).

type pyScenario struct {
	Name    string `json:"name"`
	Options struct {
		Reasoning string                     `json:"reasoning"`
		Options   map[string]json.RawMessage `json:"options"`
	} `json:"options"`
	Steps    []json.RawMessage `json:"steps"`
	Errors   []string          `json:"errors"`
	Requests []pyRequest       `json:"requests"`
}

type pyRequest struct {
	Contents []struct {
		Role  string            `json:"role"`
		Parts []json.RawMessage `json:"parts"`
	} `json:"contents"`
	Request struct {
		Tools  []string `json:"tools"`
		Choice struct {
			Mode string `json:"mode"`
			Name string `json:"name"`
		} `json:"choice"`
	} `json:"request"`
	Events []json.RawMessage `json:"events"`
	// Read is what Python's _model_stream passed on of the events.
	Read []readPart      `json:"read"`
	Body json.RawMessage `json:"body"`
}

type readPart struct {
	Kind string `json:"kind"`
	Text string `json:"text"`
}

func loadScenarios(t *testing.T) []pyScenario {
	t.Helper()
	b, err := os.ReadFile("testdata/python_requests.json")
	if err != nil {
		t.Fatal(err)
	}
	var out []pyScenario
	if err := json.Unmarshal(b, &out); err != nil {
		t.Fatal(err)
	}
	return out
}

// requestOptions are Python's options mapping as RequestOptions.
func requestOptions(t *testing.T, m map[string]json.RawMessage) []option.RequestOption {
	var out []option.RequestOption
	for k, v := range m {
		var x any
		if err := json.Unmarshal(v, &x); err != nil {
			t.Fatal(err)
		}
		out = append(out, option.WithJSONSet(k, x))
	}
	return out
}

// goTurns builds the context Python handed _model_stream from its part
// dicts.
func goTurns(t *testing.T, r pyRequest) []*turn {
	t.Helper()
	var out []*turn
	for _, c := range r.Contents {
		tn := &turn{role: c.Role}
		for _, raw := range c.Parts {
			var d struct {
				Type      string `json:"type"`
				Text      string `json:"text"`
				Phase     string `json:"phase"`
				CallID    string `json:"call_id"`
				Name      string `json:"name"`
				Arguments string `json:"arguments"`
				Output    string `json:"output"`
			}
			if err := json.Unmarshal(raw, &d); err != nil {
				t.Fatal(err)
			}
			p := &part{kind: d.Type, text: d.Text, phase: d.Phase, callID: d.CallID, name: d.Name, arguments: d.Arguments, output: d.Output}
			if d.Type == kindReasoning {
				var buf bytes.Buffer
				if err := json.Compact(&buf, raw); err != nil {
					t.Fatal(err)
				}
				p.raw = buf.Bytes()
			}
			tn.parts = append(tn.parts, p)
		}
		out = append(out, tn)
	}
	return out
}

// declaredTools are the request's tools as a voice.Tool carries them, read
// back from Python's body (name, description, parameters).
func declaredTools(t *testing.T, r pyRequest) []voice.Tool {
	t.Helper()
	var body struct {
		Tools []struct {
			Name        string          `json:"name"`
			Description string          `json:"description"`
			Parameters  json.RawMessage `json:"parameters"`
		} `json:"tools"`
	}
	if err := json.Unmarshal(r.Body, &body); err != nil {
		t.Fatal(err)
	}
	byName := map[string]voice.Tool{}
	for _, d := range body.Tools {
		byName[d.Name] = voice.Tool{Name: d.Name, Description: d.Description, Parameters: wire.JSON(d.Parameters)}
	}
	var out []voice.Tool
	for _, name := range r.Request.Tools {
		tool, ok := byName[name]
		if !ok {
			t.Fatalf("tool %s is not in Python's body", name)
		}
		out = append(out, tool)
	}
	return out
}

func decodeJSON(t *testing.T, b []byte) any {
	t.Helper()
	d := json.NewDecoder(bytes.NewReader(b))
	d.UseNumber()
	var v any
	if err := d.Decode(&v); err != nil {
		t.Fatalf("%v: %s", err, b)
	}
	return v
}

func sameJSON(t *testing.T, what string, got, want []byte) {
	t.Helper()
	g, w := decodeJSON(t, got), decodeJSON(t, want)
	if diffs := jsonDiff("$", g, w, nil); len(diffs) > 0 {
		t.Errorf("%s differs from Python's:\n%s", what, strings.Join(diffs, "\n"))
	}
}

// validationErrors returns Go's body with the error text of every function
// response Python answered with a pydantic ValidationError replaced by
// Python's text, when Go's is an error too: Go's argument validation
// (voice.Tool.Call) cannot word pydantic's messages, and the test is about
// where the error goes, not its words.
func validationErrors(t *testing.T, got, want []byte) []byte {
	t.Helper()
	var g, w map[string]any
	if json.Unmarshal(got, &g) != nil || json.Unmarshal(want, &w) != nil {
		return got
	}
	gi, _ := g["input"].([]any)
	wi, _ := w["input"].([]any)
	if len(gi) != len(wi) {
		return got
	}
	for i := range wi {
		wm, _ := wi[i].(map[string]any)
		gm, _ := gi[i].(map[string]any)
		wo, _ := wm["output"].(string)
		go_, _ := gm["output"].(string)
		if !strings.Contains(wo, "validation error for") || !strings.HasPrefix(go_, `{"error":`) {
			continue
		}
		gm["output"] = wo
	}
	b, err := json.Marshal(g)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

// jsonDiff lists where two decoded JSON values differ, by path.
func jsonDiff(path string, got, want any, out []string) []string {
	switch w := want.(type) {
	case map[string]any:
		g, ok := got.(map[string]any)
		if !ok {
			break
		}
		keys := map[string]bool{}
		for k := range w {
			keys[k] = true
		}
		for k := range g {
			keys[k] = true
		}
		for _, k := range slices.Sorted(maps.Keys(keys)) {
			gv, gok := g[k]
			wv, wok := w[k]
			switch {
			case !gok:
				out = append(out, fmt.Sprintf("%s.%s: missing in Go (Python: %s)", path, k, compactJSON(wv)))
			case !wok:
				out = append(out, fmt.Sprintf("%s.%s: only in Go: %s", path, k, compactJSON(gv)))
			default:
				out = jsonDiff(path+"."+k, gv, wv, out)
			}
		}
		return out
	case []any:
		g, ok := got.([]any)
		if !ok || len(g) != len(w) {
			break
		}
		for i := range w {
			out = jsonDiff(fmt.Sprintf("%s[%d]", path, i), g[i], w[i], out)
		}
		return out
	}
	if !reflect.DeepEqual(got, want) {
		out = append(out, fmt.Sprintf("%s: Go %s, Python %s", path, compactJSON(got), compactJSON(want)))
	}
	return out
}

func compactJSON(v any) string {
	b, _ := json.Marshal(v)
	return string(b)
}

// TestRequestParityWithPython builds every request Python made from the same
// context and settings, through this layer's provider alone (no voice
// core), sends it over a real openai-go client, and compares the HTTP body
// with Python's; the same stream then reads into the same parts.
func TestRequestParityWithPython(t *testing.T) {
	for _, sc := range loadScenarios(t) {
		t.Run(sc.Name, func(t *testing.T) {
			for i, r := range sc.Requests {
				var events [][]byte
				for _, e := range r.Events {
					events = append(events, e)
				}
				h := newHTTPRaw([][][]byte{events})
				p := &provider{
					client:      h.responses(),
					model:       "gpt-x",
					instruction: "be brief",
					reasoning:   shared.ReasoningEffort(sc.Options.Reasoning),
					options:     requestOptions(t, sc.Options.Options),
				}
				choice := voice.ToolChoice{Mode: voice.ChoiceMode(r.Request.Choice.Mode), Name: r.Request.Choice.Name}
				req := p.TurnRequest(declaredTools(t, r), choice)
				var read []readPart
				for chunk, err := range p.ModelStream(context.Background(), goTurns(t, r), req) {
					if err != nil {
						t.Fatalf("request %d: stream: %v", i, err)
					}
					for _, p := range chunk.Parts {
						read = append(read, readPart{string(p.Kind), p.Text})
					}
				}
				h.mu.Lock()
				body := h.bodies[0]
				h.mu.Unlock()
				sameJSON(t, fmt.Sprintf("request %d body", i), body, r.Body)
				if !slices.Equal(read, r.Read) {
					t.Errorf("request %d: read %v, want %v", i, read, r.Read)
				}
			}
		})
	}
}

// Section is python_requests.py's Literal["pricing", "security"]: pydantic
// titles the field "Section", and JSONSchema titles an enum by its type name.
type Section string

func (Section) JSONSchemaEnum() []any { return []any{"pricing", "security"} }

// sectionArgs is the open_section arguments (Python's Section model; its
// docstring is the description; its title is removed from a declaration).
type sectionArgs struct {
	Section Section `json:"section"`
}

func (sectionArgs) JSONSchemaDescription() string { return "Which section to open." }

// guideTools are python_requests.py's Guide tools in Go.
func guideTools(ran *[]string) func() []voice.Tool {
	return func() []voice.Tool {
		return []voice.Tool{
			voice.NewTool("open_section", "Open a section.",
				func(_ context.Context, _ *voqalize.Session, args sectionArgs) (string, error) {
					*ran = append(*ran, "open:"+string(args.Section))
					return "ok", nil
				}),
			voice.NeedsResultNow(voice.NewTool("where", "Where they are.",
				func(context.Context, *voqalize.Session, struct{}) (string, error) {
					*ran = append(*ran, "where")
					return "on pricing", nil
				})),
			voice.NewTool("label", "A label to read.",
				func(context.Context, *voqalize.Session, struct{}) (string, error) {
					return "Café <b> & \"q\"   ☕ \\u2028", nil
				}),
		}
	}
}

// TestTurnParityWithPython replays each scenario's steps through a whole
// OpenAIBrain (the voice core driving this layer) and compares every
// request it makes with Python's.
func TestTurnParityWithPython(t *testing.T) {
	requireCore(t)
	for _, sc := range loadScenarios(t) {
		t.Run(sc.Name, func(t *testing.T) {
			var script [][][]byte
			for _, r := range sc.Requests {
				var events [][]byte
				for _, e := range r.Events {
					events = append(events, e)
				}
				script = append(script, events)
			}
			h := newHTTPRaw(script)
			var ran []string
			b := New(h.responses(), Options{
				SystemInstruction: "be brief",
				Model:             "gpt-x",
				Reasoning:         shared.ReasoningEffort(sc.Options.Reasoning),
				RequestOptions:    requestOptions(t, sc.Options.Options),
				Tools:             guideTools(&ran),
			})
			ctx := context.Background()
			out := &speaker{}
			for _, raw := range sc.Steps {
				var step struct {
					User        *string `json:"user"`
					RespondWith string  `json:"respond_with"`
					Finalize    []any   `json:"finalize"`
				}
				if err := json.Unmarshal(raw, &step); err != nil {
					t.Fatal(err)
				}
				var err error
				switch {
				case step.User != nil:
					err = b.OnUserMessage(ctx, nil, voqalize.UserMessage{Text: *step.User}, out)
				case step.RespondWith == "none":
					err = b.RespondWith(ctx, nil, out, voice.ToolChoiceNone)
				case step.RespondWith != "":
					err = b.RespondWith(ctx, nil, out, voice.ToolChoiceOnly(step.RespondWith))
				case step.Finalize != nil:
					err = b.OnFinalize(ctx, nil, voqalize.Finalize{
						SpeechID: int64(step.Finalize[0].(float64)), Heard: step.Finalize[1].(string), Generated: step.Finalize[2].(string),
					})
				}
				if err != nil {
					t.Fatalf("step %s: %v", raw, err)
				}
			}
			h.mu.Lock()
			bodies := append([][]byte(nil), h.bodies...)
			h.mu.Unlock()
			if len(bodies) != len(sc.Requests) {
				t.Fatalf("%d requests, Python made %d", len(bodies), len(sc.Requests))
			}
			for i, r := range sc.Requests {
				sameJSON(t, fmt.Sprintf("request %d body", i), validationErrors(t, bodies[i], r.Body), r.Body)
			}
		})
	}
}
