package openai

// output against what the pinned Python SDK's _portable.output writes for the
// same responses: ../testdata/tool_output/python.json, written by
// ../testdata/tool_output/gen.py (whose classes the types below mirror). With
// PARITY_PYTHON set the file is regenerated and compared first
// (PARITY_WRITE_RESULTS=1 rewrites it).

import (
	"bytes"
	"encoding/json"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

const toTable = "../testdata/tool_output/python.json"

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

type toDoc struct {
	Cases map[string]struct {
		OpenAI string `json:"openai"`
		Gemini string `json:"gemini"`
	} `json:"cases"`
}

func TestOutputMatchesPython(t *testing.T) {
	if py := os.Getenv("PARITY_PYTHON"); py != "" {
		toRegenerate(t, py)
	}
	raw, err := os.ReadFile(toTable)
	if err != nil {
		t.Fatal(err)
	}
	var doc toDoc
	if err := json.Unmarshal(raw, &doc); err != nil {
		t.Fatal(err)
	}
	cases := toCases()
	if len(doc.Cases) != len(cases) {
		t.Fatalf("%d cases in the table, %d mirrored", len(doc.Cases), len(cases))
	}
	for name, want := range doc.Cases {
		resp, ok := cases[name]
		if !ok {
			t.Fatalf("no Go twin of %s", name)
		}
		if got := output(resp); got != want.OpenAI {
			t.Errorf("%s:\n got %s\nwant %s", name, got, want.OpenAI)
		}
	}
}

func toRegenerate(t *testing.T, py string) {
	t.Helper()
	root, _ := filepath.Abs("..")
	if !filepath.IsAbs(py) && strings.Contains(py, string(filepath.Separator)) {
		py = filepath.Join(root, py) // a relative path is from the repository root
	}
	cmd := exec.Command(py, "-B", "testdata/tool_output/gen.py")
	cmd.Dir = root
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	if err != nil {
		t.Fatalf("python: %v\n%s", err, stderr.String())
	}
	if os.Getenv("PARITY_WRITE_RESULTS") == "1" {
		if err := os.WriteFile(toTable, out, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	want, err := os.ReadFile(toTable)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(out, want) {
		t.Fatalf("%s is stale: regenerate it (PARITY_WRITE_RESULTS=1)", toTable)
	}
}
