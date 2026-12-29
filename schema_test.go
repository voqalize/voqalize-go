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
	"github.com/voqalize/voqalize-go/internal/tsgen/testdata/go/rev1"
	"github.com/voqalize/voqalize-go/internal/tsgen/testdata/go/rev2"
	"github.com/voqalize/voqalize-go/internal/tsgen/testdata/go/rev3"
	"github.com/voqalize/voqalize-go/internal/tsgen/testdata/go/rev3/other"
	"github.com/voqalize/voqalize-go/internal/tsgen/testdata/go/screen"
	"github.com/voqalize/voqalize-go/internal/tsgen/testdata/go/tags"
	"github.com/voqalize/voqalize-go/wire"
)

// schemaFixture is a Python fixture module (internal/tsgen/testdata/py)
// with Go twins: testdata/<name>.schema.json holds model_json_schema() of
// each named model (written by schema.py), and each twin's JSONSchema must
// be its bytes. rev1..rev3 are a reviewer's: deep nesting and generics
// (Box[str], Box[Leaf]), enums of every kind and time, shared shapes,
// aliases and imports.
type schemaFixture struct {
	name, module string
	twins        []schemaTwin // in schema.py's order
}

type schemaTwin struct {
	name string
	v    any
}

var schemaFixtures = []schemaFixture{
	{"screen", "screen.actions", []schemaTwin{
		{"ShowTable", screen.ShowTable{}}, {"Dismiss", screen.Dismiss{}}, {"OpenURL", &screen.OpenURL{}},
		{"RowPicked", screen.RowPicked{}}, {"FilterChanged", screen.FilterChanged{}}, {"Ping", (*screen.Ping)(nil)},
	}},
	{"rev1", "rev1.actions", []schemaTwin{
		{"PlaceOrder", rev1.PlaceOrder{}}, {"HTTPRequestSent", rev1.HTTPRequestSent{}},
		{"Get2FACode", rev1.Get2FACode{}}, {"TreeChanged", rev1.TreeChanged{}},
	}},
	{"rev2", "rev2.actions", []schemaTwin{{"SetTheme", rev2.SetTheme{}}, {"ModeChanged", rev2.ModeChanged{}}}},
	{"rev3", "rev3.actions", []schemaTwin{
		{"Ping", other.Ping{}}, {"Show", rev3.Show{}}, {"Clicked", rev3.Clicked{}}, {"Typed", rev3.Typed{}},
	}},
	{"tags", "tags.actions", []schemaTwin{
		{"AddItem", tags.AddItem{}}, {"BasketShown", tags.BasketShown{}}, {"BasketEdited", tags.BasketEdited{}},
	}},
}

func (f schemaFixture) path() string {
	return filepath.Join("internal", "tsgen", "testdata", f.name+".schema.json")
}

// TestPythonSchemasAreCurrent re-runs schema.py when PARITY_PYTHON names a
// Python with the pinned SDK (a relative path is from the repository root),
// and checks each committed output is what it writes. PARITY_WRITE_RESULTS=1
// rewrites them.
func TestPythonSchemasAreCurrent(t *testing.T) {
	py := os.Getenv("PARITY_PYTHON")
	if py == "" {
		t.Skip("PARITY_PYTHON not set: comparing against the committed Python output")
	}
	if !filepath.IsAbs(py) && strings.Contains(py, string(filepath.Separator)) {
		py, _ = filepath.Abs(py) // this package is the repository root
	}
	for _, f := range schemaFixtures {
		t.Run(f.name, func(t *testing.T) {
			args := []string{"-B", "schema.py", f.module}
			for _, tw := range f.twins {
				args = append(args, tw.name)
			}
			cmd := exec.Command(py, args...)
			cmd.Dir = filepath.Join("internal", "tsgen", "testdata", "py")
			var stderr bytes.Buffer
			cmd.Stderr = &stderr
			out, err := cmd.Output()
			if err != nil {
				t.Fatalf("python: %v\n%s", err, stderr.String())
			}
			if os.Getenv("PARITY_WRITE_RESULTS") == "1" {
				if err := os.WriteFile(f.path(), out, 0o644); err != nil {
					t.Fatal(err)
				}
			}
			want, err := os.ReadFile(f.path())
			if err != nil {
				t.Fatal(err)
			}
			if !bytes.Equal(out, want) {
				t.Fatalf("%s is stale: Python now writes\n%s", f.path(), out)
			}
		})
	}
}

// TestJSONSchemaSameAsPython is the parity test: each Go twin's schema is
// the bytes json.dumps writes for the Python model's model_json_schema().
func TestJSONSchemaSameAsPython(t *testing.T) {
	for _, f := range schemaFixtures {
		t.Run(f.name, func(t *testing.T) {
			raw, err := os.ReadFile(f.path())
			if err != nil {
				t.Fatal(err)
			}
			tree, err := pyjson.Parse(raw)
			if err != nil {
				t.Fatal(err)
			}
			models := tree.(pyjson.Object)
			if len(models) != len(f.twins) {
				t.Fatalf("%d Python models, %d Go twins", len(models), len(f.twins))
			}
			for i, m := range models {
				if m.Key != f.twins[i].name {
					t.Fatalf("model %d is %s, twin %s", i, m.Key, f.twins[i].name)
				}
				want, err := pyjson.Dump(m.Value)
				if err != nil {
					t.Fatal(err)
				}
				got, err := voqalize.JSONSchema(f.twins[i].v)
				if err != nil {
					t.Fatalf("%s: %v", m.Key, err)
				}
				if string(got) != string(want) {
					t.Errorf("%s differs from Python:\n go: %s\n py: %s", m.Key, got, want)
				}
			}
		})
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

type genLeaf struct {
	V int `json:"v"`
}

type genBox[T any] struct {
	Item T `json:"item"`
}

type genPair[T, U any] struct {
	A T `json:"a"`
	B U `json:"b"`
}

type genInner struct {
	N int `json:"n"`
}

func (genInner) ActionName() string { return "gen_inner" }

type genTapped struct {
	X int `json:"x"`
}

func (*genTapped) EventName() string { return "gen_tapped" }

// genAll's Python twin (pydantic 2, the pinned SDK) is
//
//	class genAll(Action):
//	    a: genBox[list[int]]
//	    b: genBox[float]
//	    c: genBox[bool]
//	    d: genPair[int, str]
//	    e: genBox[dict[str, genLeaf | None]]
//	    f: genBox[genPair[int, str]]
//	    h: genBox[Any]
//	    i: genBox[datetime]
//	    inner: genInner   # an Action
//	    tapped: genTapped | None   # an AppEvent
type genAll struct {
	A      genBox[[]int]                `json:"a"`
	B      genBox[float64]              `json:"b"`
	C      genBox[bool]                 `json:"c"`
	D      genPair[int, string]         `json:"d"`
	E      genBox[map[string]*genLeaf]  `json:"e"`
	F      genBox[genPair[int, string]] `json:"f"`
	H      genBox[any]                  `json:"h"`
	I      genBox[time.Time]            `json:"i"`
	Inner  genInner                     `json:"inner"`
	Tapped *genTapped                   `json:"tapped"`
}

// pyGenAll is genAll.model_json_schema() as json.dumps writes it.
const pyGenAll = `{"$defs": {"genBox_Any_": {"properties": {"item": {"title": "Item"}}, "required": ["item"], "title": "genBox[Any]", "type": "object"}, "genBox_bool_": {"properties": {"item": {"title": "Item", "type": "boolean"}}, "required": ["item"], "title": "genBox[bool]", "type": "object"}, "genBox_datetime_": {"properties": {"item": {"format": "date-time", "title": "Item", "type": "string"}}, "required": ["item"], "title": "genBox[datetime]", "type": "object"}, "genBox_dict_str__Union_genLeaf__NoneType___": {"properties": {"item": {"additionalProperties": {"anyOf": [{"$ref": "#/$defs/genLeaf"}, {"type": "null"}]}, "title": "Item", "type": "object"}}, "required": ["item"], "title": "genBox[dict[str, Union[genLeaf, NoneType]]]", "type": "object"}, "genBox_float_": {"properties": {"item": {"title": "Item", "type": "number"}}, "required": ["item"], "title": "genBox[float]", "type": "object"}, "genBox_genPair_int__str__": {"properties": {"item": {"$ref": "#/$defs/genPair_int_str_"}}, "required": ["item"], "title": "genBox[genPair[int, str]]", "type": "object"}, "genBox_list_int__": {"properties": {"item": {"items": {"type": "integer"}, "title": "Item", "type": "array"}}, "required": ["item"], "title": "genBox[list[int]]", "type": "object"}, "genInner": {"additionalProperties": false, "properties": {"n": {"title": "N", "type": "integer"}}, "required": ["n"], "title": "genInner", "type": "object"}, "genLeaf": {"properties": {"v": {"title": "V", "type": "integer"}}, "required": ["v"], "title": "genLeaf", "type": "object"}, "genPair_int_str_": {"properties": {"a": {"title": "A", "type": "integer"}, "b": {"title": "B", "type": "string"}}, "required": ["a", "b"], "title": "genPair[int, str]", "type": "object"}, "genTapped": {"additionalProperties": false, "properties": {"x": {"title": "X", "type": "integer"}}, "required": ["x"], "title": "genTapped", "type": "object"}}, "additionalProperties": false, "properties": {"a": {"$ref": "#/$defs/genBox_list_int__"}, "b": {"$ref": "#/$defs/genBox_float_"}, "c": {"$ref": "#/$defs/genBox_bool_"}, "d": {"$ref": "#/$defs/genPair_int_str_"}, "e": {"$ref": "#/$defs/genBox_dict_str__Union_genLeaf__NoneType___"}, "f": {"$ref": "#/$defs/genBox_genPair_int__str__"}, "h": {"$ref": "#/$defs/genBox_Any_"}, "i": {"$ref": "#/$defs/genBox_datetime_"}, "inner": {"$ref": "#/$defs/genInner"}, "tapped": {"anyOf": [{"$ref": "#/$defs/genTapped"}, {"type": "null"}]}}, "required": ["a", "b", "c", "d", "e", "f", "h", "i", "inner", "tapped"], "title": "genAll", "type": "object"}`

// TestJSONSchemaNamesGenericsAndNestedModelsAsPydantic: a generic's type
// arguments are Python's names (Box[list[int]], key Box_list_int__), and a
// nested action or event forbids extra keys in its def.
func TestJSONSchemaNamesGenericsAndNestedModelsAsPydantic(t *testing.T) {
	got, err := voqalize.JSONSchema(genAll{})
	if err != nil {
		t.Fatal(err)
	}
	if string(got) != pyGenAll {
		t.Errorf("got\n%s\nPython\n%s", got, pyGenAll)
	}
}

type genOdd struct {
	K genBox[*[]map[int8]struct{}]         `json:"k"`
	J genBox[[]byte]                       `json:"j"`
	L genBox[[3]genPair[uint, *genLeaf]]   `json:"l"`
	M genBox[json.RawMessage]              `json:"m"`
	O genPair[genBox[string], genBox[int]] `json:"o"`
}

// TestJSONSchemaParsesTypeArgumentText: reflect gives a generic's type
// arguments only as text; each is read back as its Python name (keys as
// pydantic writes them for the Python spelling, checked in pystr's tests).
func TestJSONSchemaParsesTypeArgumentText(t *testing.T) {
	got, err := voqalize.JSONSchema(genOdd{})
	if err != nil {
		t.Fatal(err)
	}
	tree, err := pyjson.Parse(got)
	if err != nil {
		t.Fatal(err)
	}
	var keys, titles []string
	for _, m := range tree.(pyjson.Object) {
		if m.Key == "$defs" {
			for _, d := range m.Value.(pyjson.Object) {
				keys = append(keys, d.Key)
				for _, f := range d.Value.(pyjson.Object) {
					if f.Key == "title" {
						titles = append(titles, f.Value.(string))
					}
				}
			}
		}
	}
	wantKeys := "genBox_Any_ genBox_Union_list_dict_int__dict_str__Any_____NoneType__ genBox_bytes_ " +
		"genBox_int_ genBox_list_genPair_int__Union_genLeaf__NoneType____ genBox_str_ genLeaf " +
		"genPair_genBox_str__genBox_int__ genPair_int_Union_genLeaf__NoneType__"
	if strings.Join(keys, " ") != wantKeys {
		t.Errorf("keys %q\nwant %q", strings.Join(keys, " "), wantKeys)
	}
	if want := "genBox[list[genPair[int, Union[genLeaf, NoneType]]]]"; !strings.Contains(strings.Join(titles, "|"), want) {
		t.Errorf("titles %q, want one %q", titles, want)
	}
}
