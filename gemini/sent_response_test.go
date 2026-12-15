package gemini

// The function response Gemini is sent, against what google-genai sends for
// the same Python response: the "gemini" texts of
// ../testdata/tool_output/python.json (gen.py; openai's TestOutputMatchesPython
// regenerates it with PARITY_PYTHON). Compared as JSON values (genai's Go SDK
// re-encodes the request, so the text is its own), with Python's NaN and
// ±Infinity read as null: Go cannot send them (sentResponse).

import (
	"bytes"
	"encoding/json"
	"math"
	"os"
	"testing"

	"google.golang.org/genai"

	"github.com/voqalize/voqalize-go/internal/pyjson"
)

type toInner struct {
	B *float64 `json:"b"`
	A int      `json:"a"`
}

type toRes struct {
	Zeta  string         `json:"zeta"`
	Alpha float64        `json:"alpha"`
	Inner toInner        `json:"inner"`
	When  []float64      `json:"when"`
	D     map[string]any `json:"d"`
	Opt   *string        `json:"opt"`
}

func newToRes() toRes {
	return toRes{
		Zeta: "é<&>", Alpha: 1e20, Inner: toInner{A: 1},
		When: []float64{3.0, 1e-7, 1e16, 0.1, math.NaN(), math.Inf(1), math.Copysign(0, -1), 1e-5},
		D:    map[string]any{"a": nil, "n": math.NaN(), "z": []any{nil, 2.5}},
	}
}

// toCases mirrors gen.py's CASES.
func toCases() map[string]map[string]any {
	two := 2.0
	return map[string]map[string]any{
		"str":            {"result": "héllo <b>&\u001f\u007f/\"\\ 😀"},
		"int":            {"result": 3},
		"big_int":        {"result": int64(12345678901234567)},
		"float_whole":    {"result": 3.0},
		"float_big":      {"result": 1e20},
		"float_small":    {"result": 1e-7},
		"float_tiny":     {"result": 1e-5},
		"nan":            {"result": math.NaN()},
		"inf":            {"result": math.Inf(-1)},
		"none":           {"result": nil},
		"bool":           {"result": true},
		"list":           {"result": []any{1, 2.5, nil, "x", math.NaN()}},
		"dict":           {"result": map[string]any{"a": nil, "m": []any{1.5, nil}, "z": 1}},
		"model":          {"result": newToRes()},
		"models":         {"result": []any{newToRes(), toInner{B: &two, A: 1}}},
		"dict_of_models": {"result": map[string]any{"m": toInner{A: 1}, "n": math.NaN()}},
		"error":          {"error": "boom é <x>"},
	}
}

func TestSentResponseMatchesPython(t *testing.T) {
	raw, err := os.ReadFile("../testdata/tool_output/python.json")
	if err != nil {
		t.Fatal(err)
	}
	var doc struct {
		Cases map[string]struct {
			Gemini string `json:"gemini"`
		} `json:"cases"`
	}
	if err := json.Unmarshal(raw, &doc); err != nil {
		t.Fatal(err)
	}
	cases := toCases()
	if len(doc.Cases) != len(cases) {
		t.Fatalf("%d cases in the table, %d mirrored", len(doc.Cases), len(cases))
	}
	for name, c := range doc.Cases {
		resp, ok := cases[name]
		if !ok {
			t.Fatalf("no Go twin of %s", name)
		}
		// What ModelStream hands the client: the copy, not the context's.
		part := &genai.Part{FunctionResponse: &genai.FunctionResponse{ID: "c1", Name: "t", Response: resp}}
		sent := copyContents([]*genai.Content{{Role: "user", Parts: []*genai.Part{part}}})
		if part.FunctionResponse.Response["result"] == nil && resp["result"] != nil {
			t.Fatal("the context's response was changed")
		}
		b, err := json.Marshal(sent[0].Parts[0].FunctionResponse.Response)
		if err != nil {
			t.Errorf("%s: the request cannot be encoded: %v", name, err)
			continue
		}
		got := canonical(t, b, false)
		want := canonical(t, []byte(c.Gemini), true)
		if !bytes.Equal(got, want) {
			t.Errorf("%s:\n got %s\nwant %s", name, got, want)
		}
	}
}

func canonical(t *testing.T, text []byte, nullNonFinite bool) []byte {
	t.Helper()
	tree, err := pyjson.Parse(text)
	if err != nil {
		t.Fatal(err)
	}
	if nullNonFinite {
		tree = nulled(tree)
	}
	out, err := pyjson.DumpWith(tree, pyjson.DumpOptions{SortKeys: true})
	if err != nil {
		t.Fatal(err)
	}
	return out
}

func nulled(v any) any {
	switch x := v.(type) {
	case pyjson.Number:
		if x == "NaN" || x == "Infinity" || x == "-Infinity" {
			return nil
		}
	case []any:
		for i := range x {
			x[i] = nulled(x[i])
		}
	case pyjson.Object:
		for i := range x {
			x[i].Value = nulled(x[i].Value)
		}
	}
	return v
}
