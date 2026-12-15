package voice

// Tool.Call's argument decoding against a table of what the pinned Python
// SDK's _portable Tool.call did with the same JSON: testdata/tool_args/
// pydantic.json, written by testdata/tool_args/gen.py (whose classes the
// types below mirror one for one). With PARITY_PYTHON set the table is
// regenerated and compared first (PARITY_WRITE_RESULTS=1 rewrites it).

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/voqalize/voqalize-go"
	"github.com/voqalize/voqalize-go/internal/pyjson"
)

type (
	laInner struct {
		X int `json:"x"`
	}
	laInnerA struct {
		X int `json:"x"`
	}
	laStr struct {
		V string `json:"v"`
	}
	laInt struct {
		V int `json:"v"`
	}
	laFloat struct {
		V float64 `json:"v"`
	}
	laBool struct {
		V bool `json:"v"`
	}
	laOpt struct {
		V *int `json:"v"`
	}
	laDef struct {
		V int `json:"v,omitempty"`
	}
	laDefNone struct {
		V *string `json:"v,omitzero"`
	}
	laList struct {
		V []int `json:"v"`
	}
	laDict struct {
		V map[string]int `json:"v"`
	}
	laNested struct {
		V laInner `json:"v"`
	}
	laNestedA struct {
		V laInnerA `json:"v"`
	}
	laLit struct {
		V laTone `json:"v"`
	}
	laLitInt struct {
		V laLevel `json:"v"`
	}
	laTwo struct {
		ItemID   string `json:"item_id"`
		Quantity int    `json:"quantity"`
	}
	laAct struct {
		V int `json:"v"`
	}
	laTone  string
	laLevel int
)

func (laInnerA) ActionName() string  { return "inner_a" }
func (laAct) ActionName() string     { return "t_act" }
func (laTone) JSONSchemaEnum() []any { return []any{"soft", "firm"} }
func (laLevel) JSONSchemaEnum() []any {
	return []any{1, 2}
}

// laTools: the Go twin of each Python class, as a tool that hands back the
// arguments it was called with.
var laTools = map[string]Tool{
	"TStr": laEcho[laStr](), "TInt": laEcho[laInt](), "TFloat": laEcho[laFloat](),
	"TBool": laEcho[laBool](), "TOpt": laEcho[laOpt](), "TDef": laEcho[laDef](),
	"TDefNone": laEcho[laDefNone](), "TList": laEcho[laList](), "TDict": laEcho[laDict](),
	"TNested": laEcho[laNested](), "TNestedA": laEcho[laNestedA](), "TLit": laEcho[laLit](),
	"TLitInt": laEcho[laLitInt](), "TTwo": laEcho[laTwo](), "TAct": laEcho[laAct](),
}

func laEcho[A any]() Tool {
	return NewTool("echo", "Echo.", func(_ context.Context, _ *voqalize.Session, a A) (A, error) { return a, nil })
}

type laCase struct {
	Model string `json:"model"`
	Args  string `json:"args"`
	OK    bool   `json:"ok"`
	Value string `json:"value"`
}

// laResidue: cases where Go cannot do what Python does, by design. A Python
// int has no bound; a Go int is 64 bits, so 2⁶³ is refused.
var laResidue = map[string]bool{
	`TInt {"v": 9223372036854775808}`: true,
	`TAct {"v": 9223372036854775808}`: true,
	`TOpt {"v": 9223372036854775808}`: true,
	`TDef {"v": 9223372036854775808}`: true,
}

const laTable = "testdata/tool_args/pydantic.json"

func TestToolArgumentsMatchPydantic(t *testing.T) {
	if py := os.Getenv("PARITY_PYTHON"); py != "" {
		laRegenerate(t, py)
	}
	raw, err := os.ReadFile(laTable)
	if err != nil {
		t.Fatal(err)
	}
	var cases []laCase
	if err := json.Unmarshal(raw, &cases); err != nil {
		t.Fatal(err)
	}
	if len(cases) < 700 {
		t.Fatalf("only %d cases", len(cases))
	}
	for _, c := range cases {
		tool, ok := laTools[c.Model]
		if !ok {
			t.Fatalf("no Go twin of %s", c.Model)
		}
		got, err := tool.Call(context.Background(), nil, json.RawMessage(c.Args))
		key := c.Model + " " + c.Args
		if laResidue[key] {
			if err == nil {
				t.Errorf("%s: the residue case now runs: take it out of laResidue", key)
			}
			continue
		}
		if !c.OK {
			var ae *ArgumentsError
			if err == nil {
				t.Errorf("%s: Python refused it, Go ran with %+v", key, got)
			} else if !errors.As(err, &ae) {
				t.Errorf("%s: refused, but not as an *ArgumentsError: %v", key, err)
			}
			continue
		}
		if err != nil {
			t.Errorf("%s: Python ran with %s, Go refused: %v", key, c.Value, err)
			continue
		}
		gotJSON, err := pyjson.Marshal(got)
		if err != nil {
			t.Fatal(err)
		}
		g, err1 := pyjson.Canonical(gotJSON)
		w, err2 := pyjson.Canonical([]byte(c.Value))
		if err1 != nil || err2 != nil {
			t.Fatal(err1, err2)
		}
		if !bytes.Equal(g, w) {
			t.Errorf("%s: Python ran with %s, Go with %s", key, w, g)
		}
	}
}

func laRegenerate(t *testing.T, py string) {
	t.Helper()
	root, _ := filepath.Abs("..")
	if !filepath.IsAbs(py) && strings.Contains(py, string(filepath.Separator)) {
		py = filepath.Join(root, py) // a relative path is from the repository root
	}
	cmd := exec.Command(py, "-B", "voice/testdata/tool_args/gen.py")
	cmd.Dir = root
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	if err != nil {
		t.Fatalf("python: %v\n%s", err, stderr.String())
	}
	if os.Getenv("PARITY_WRITE_RESULTS") == "1" {
		if err := os.WriteFile(laTable, out, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	want, err := os.ReadFile(laTable)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(out, want) {
		t.Fatalf("%s is stale: regenerate it (PARITY_WRITE_RESULTS=1)", laTable)
	}
}
