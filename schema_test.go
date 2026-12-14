package voqalize_test

import (
	"bytes"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	voqalize "github.com/voqalize/voqalize-go"
	"github.com/voqalize/voqalize-go/internal/pyjson"
	"github.com/voqalize/voqalize-go/internal/tsgen/testdata/go/screen"
	"github.com/voqalize/voqalize-go/wire"
)

// pySchemas is model_json_schema() of every action and event of the Python
// twin of the screen fixture (internal/tsgen/testdata/py/schema.py).
const pySchemas = "internal/tsgen/testdata/screen.schema.json"

// TestPythonSchemasAreCurrent re-runs schema.py when PARITY_PYTHON names a
// Python with the pinned SDK (a relative path is from the repository root),
// and checks the committed output is what it writes. PARITY_WRITE_RESULTS=1
// rewrites it.
func TestPythonSchemasAreCurrent(t *testing.T) {
	py := os.Getenv("PARITY_PYTHON")
	if py == "" {
		t.Skip("PARITY_PYTHON not set: comparing against the committed Python output")
	}
	if !filepath.IsAbs(py) && strings.Contains(py, string(filepath.Separator)) {
		py, _ = filepath.Abs(py) // this package is the repository root
	}
	cmd := exec.Command(py, "schema.py")
	cmd.Dir = filepath.Join("internal", "tsgen", "testdata", "py")
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	if err != nil {
		t.Fatalf("python: %v\n%s", err, stderr.String())
	}
	if os.Getenv("PARITY_WRITE_RESULTS") == "1" {
		if err := os.WriteFile(pySchemas, out, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	want, err := os.ReadFile(pySchemas)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(out, want) {
		t.Fatalf("%s is stale: Python now writes\n%s", pySchemas, out)
	}
}

// TestJSONSchemaSameAsPython is the parity test: each Go twin's schema is
// the bytes json.dumps writes for the Python model's model_json_schema().
func TestJSONSchemaSameAsPython(t *testing.T) {
	raw, err := os.ReadFile(pySchemas)
	if err != nil {
		t.Fatal(err)
	}
	tree, err := pyjson.Parse(raw)
	if err != nil {
		t.Fatal(err)
	}
	twins := map[string]any{
		"ShowTable": screen.ShowTable{}, "Dismiss": screen.Dismiss{}, "OpenURL": &screen.OpenURL{},
		"RowPicked": screen.RowPicked{}, "FilterChanged": screen.FilterChanged{}, "Ping": (*screen.Ping)(nil),
	}
	models := tree.(pyjson.Object)
	if len(models) != len(twins) {
		t.Fatalf("%d Python models, %d Go twins", len(models), len(twins))
	}
	for _, m := range models {
		want, err := pyjson.Dump(m.Value)
		if err != nil {
			t.Fatal(err)
		}
		got, err := voqalize.JSONSchema(twins[m.Key])
		if err != nil {
			t.Fatalf("%s: %v", m.Key, err)
		}
		if string(got) != string(want) {
			t.Errorf("%s differs from Python:\n go: %s\n py: %s", m.Key, got, want)
		}
	}
}

type schemaTree struct {
	Name string        `json:"name"`
	Kids []*schemaTree `json:"kids"`
}

type schemaBox[T any] struct {
	V T `json:"v"`
}

type schemaRow struct {
	A int `json:"a"`
}

type schemaMisc struct {
	When    time.Time            `json:"when"`
	Wait    time.Duration        `json:"wait"`
	Box     schemaBox[schemaRow] `json:"box"`
	Count   int64                `json:"count,string"`
	Maybe   **string             `json:"maybe,omitempty"`
	Raw     wire.JSON            `json:"raw"`
	Num     json.Number          `json:"num"`
	Anon    struct{ X int }      `json:"anon"`
	Ratio   float64              `json:"ratio,omitzero"`
	Names   []string             `json:"names,omitempty"`
	ByName  map[string]any       `json:"by_name,omitempty"`
	URLPath string               // untagged: the Go name, title "Urlpath"
	skipped int
	Dropped int `json:"-"`
}

func TestJSONSchemaShapes(t *testing.T) {
	cases := []struct {
		name string
		v    any
		want string
	}{
		{"recursive top", schemaTree{},
			`{"$defs": {"schemaTree": {"additionalProperties": false, "properties": {"name": {"title": "Name", "type": "string"}, "kids": {"items": {"anyOf": [{"$ref": "#/$defs/schemaTree"}, {"type": "null"}]}, "title": "Kids", "type": "array"}}, "required": ["name", "kids"], "title": "schemaTree", "type": "object"}}, "$ref": "#/$defs/schemaTree"}`},
		{"misc", schemaMisc{},
			`{"$defs": {"schemaBox_schemaRow_": {"properties": {"v": {"$ref": "#/$defs/schemaRow"}}, "required": ["v"], "title": "schemaBox[schemaRow]", "type": "object"}, "schemaRow": {"properties": {"a": {"title": "A", "type": "integer"}}, "required": ["a"], "title": "schemaRow", "type": "object"}}, ` +
				`"additionalProperties": false, "properties": {` +
				`"when": {"format": "date-time", "title": "When", "type": "string"}, ` +
				`"wait": {"title": "Wait", "type": "integer"}, ` +
				`"box": {"$ref": "#/$defs/schemaBox_schemaRow_"}, ` +
				`"count": {"title": "Count", "type": "string"}, ` +
				`"maybe": {"anyOf": [{"type": "string"}, {"type": "null"}], "default": null, "title": "Maybe"}, ` +
				`"raw": {"title": "Raw"}, ` +
				`"num": {"title": "Num", "type": "number"}, ` +
				`"anon": {"additionalProperties": true, "title": "Anon", "type": "object"}, ` +
				`"ratio": {"default": 0.0, "title": "Ratio", "type": "number"}, ` +
				`"names": {"default": [], "items": {"type": "string"}, "title": "Names", "type": "array"}, ` +
				`"by_name": {"additionalProperties": true, "default": {}, "title": "By Name", "type": "object"}, ` +
				`"URLPath": {"title": "Urlpath", "type": "string"}}, ` +
				`"required": ["when", "wait", "box", "count", "raw", "num", "anon", "URLPath"], "title": "schemaMisc", "type": "object"}`},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, err := voqalize.JSONSchema(tc.v)
			if err != nil {
				t.Fatal(err)
			}
			if string(got) != tc.want {
				t.Errorf("got\n%s\nwant\n%s", got, tc.want)
			}
		})
	}
}

type schemaChan struct {
	C chan int `json:"c"`
}

type ShowTable struct{}

func TestJSONSchemaErrors(t *testing.T) {
	for _, tc := range []struct {
		name string
		v    any
		want string
	}{
		{"not a struct", 3, "takes a struct or a pointer to one; got int"},
		{"nil", nil, "got <nil>"},
		{"channel", schemaChan{}, "chan int cannot be sent as JSON"},
		{"two types one name", struct {
			A screen.ShowTable `json:"a"`
			B ShowTable        `json:"b"`
		}{}, "two types are named ShowTable"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, err := voqalize.JSONSchema(tc.v)
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("err = %v, want it to contain %q", err, tc.want)
			}
		})
	}
}
