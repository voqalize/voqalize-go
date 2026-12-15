package stage

import (
	"bytes"
	"encoding/json"
	"fmt"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/voqalize/voqalize-go/internal/pyjson"
)

// Ports of Python's tests/unit/stage/test_spec.py, all but its gen and CLI
// tests, which GN ports with stage gen (doc/phase3-seams.md):
//
// test_the_generated_python_runs_and_types_the_arguments: GN's (gen; Go
// writes Go, RenderGo).
// test_the_typescript_keeps_only_what_the_page_reads: GN's (gen).
// test_the_prompt_lines_are_the_cues_say_lines: GN's (gen).
// test_the_cli_writes_all_three_and_checks: GN's (CLI).
// test_a_python_keyword_argument_is_refused_by_the_python_generator: GN's
// (gen; Go has no --py).
//
// test_the_spec_is_frozen: not ported: a Go StageSpec is a value; LoadSpec
// returns a pointer to a fresh copy and no method changes it, so there is
// no assignment to refuse.

var testSpec = map[string]any{
	"$schema":   "stage.schema.json",
	"stage":     1,
	"id":        "shop",
	"languages": []string{"en", "es"},
	"moves": []any{
		map[string]any{
			"id":    "core.show",
			"verb":  "show",
			"class": "look",
			"args":  []any{map[string]any{"name": "target", "doc": `A heading, as the page writes it: "Rooms".`}},
			"say":   "{show: Heading} scrolls to it.",
		},
		map[string]any{
			"id":    "shop.filter",
			"class": "reversible",
			"args": []any{
				map[string]any{"name": "category_path"},
				map[string]any{"name": "color", "type": "array", "optional": true},
				map[string]any{"name": "sort", "enum": []string{"price_asc", "price_desc"}, "optional": true},
				map[string]any{"name": "qty", "type": "integer", "default": 1},
			},
			"claims":  []string{"filtering the * listing"},
			"objects": []string{"filter", "filtro"},
			"doc":     "Filter a listing.",
			"notes":   []string{"Dev call 1: why it is so."},
		},
		map[string]any{"id": "shop.checkout", "class": "confirmed"},
	},
}

// specWith is testSpec with changes, as JSON.
func specWith(t *testing.T, changes map[string]any) []byte {
	t.Helper()
	doc := maps.Clone(testSpec)
	maps.Copy(doc, changes)
	b, err := json.Marshal(doc)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func showMove() map[string]any {
	return maps.Clone(testSpec["moves"].([]any)[0].(map[string]any))
}

func TestASpecBecomesTheMovesTheDirectorRuns(t *testing.T) {
	spec := mustSpec(t, specWith(t, nil))
	moves := spec.MoveSet()
	if !slices.Equal(moves.Verbs(), []string{"show"}) {
		t.Fatalf("verbs %v", moves.Verbs())
	}
	filter, _ := moves.Get("shop.filter")
	if filter.Class != MoveClassReversible ||
		!slices.Equal(filter.Args, []string{"category_path", "color", "sort", "qty"}) ||
		!slices.Equal(filter.Objects, []string{"filter", "filtro"}) {
		t.Fatalf("%+v", filter)
	}
	if !slices.Equal(spec.PromptLines(), []string{"{show: Heading} scrolls to it."}) {
		t.Fatalf("%q", spec.PromptLines())
	}
}

// test_a_spec_loads_from_a_file_or_text: Go's forms are LoadSpecFile (a
// path) and LoadSpec (the text); Python's str-as-path form has no Go twin.
func TestASpecLoadsFromAFileOrText(t *testing.T) {
	path := filepath.Join(t.TempDir(), "scene.json")
	if err := os.WriteFile(path, specWith(t, nil), 0o644); err != nil {
		t.Fatal(err)
	}
	fromFile, err := LoadSpecFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(fromFile, mustSpec(t, specWith(t, nil))) {
		t.Fatal("file and text differ")
	}
	if _, err := LoadSpecFile(filepath.Join(t.TempDir(), "none.json")); !os.IsNotExist(err) {
		t.Fatalf("missing file: %v", err)
	}
}

func TestABadMoveFailsWhenTheSpecIsLoaded(t *testing.T) {
	names := func(ns ...string) []any {
		var out []any
		for _, n := range ns {
			out = append(out, map[string]any{"name": n})
		}
		return out
	}
	cases := []struct {
		change map[string]any
		why    string
	}{
		{map[string]any{"verb": "Show"}, "one lowercase word"},
		{map[string]any{"verb": "name"}, "names a function call"},
		{map[string]any{"args": names("a", "b", "c", "d", "e")}, "a cue carries at most 4"},
		{map[string]any{"args": []any{map[string]any{"name": "a", "type": "array"}}}, "a cue's arguments are words"},
		{map[string]any{"args": names("a", "a")}, "names an argument twice"},
		{map[string]any{"args": []any{map[string]any{"name": "a", "type": "integer", "enum": []string{"1"}}}}, "only a string takes an enum"},
		{map[string]any{"args": []any{map[string]any{"name": "a", "optional": true, "default": "x"}}}, "drop 'optional'"},
		{map[string]any{"class": "confirmed"}, "only ever made by a tool"},
		{map[string]any{"class": "commit"}, "class"},
		{map[string]any{"surprise": 1}, "surprise"},
	}
	for _, c := range cases {
		show := showMove()
		maps.Copy(show, c.change)
		_, err := LoadSpec(specWith(t, map[string]any{"moves": []any{show}}))
		wantErr(t, err, c.why)
	}
}

func TestOneIDOrOneVerbTwiceIsRefused(t *testing.T) {
	show := showMove()
	_, err := LoadSpec(specWith(t, map[string]any{"moves": []any{show, show}}))
	wantErr(t, err, "two moves have the id")
	other := showMove()
	other["id"] = "core.show2"
	_, err = LoadSpec(specWith(t, map[string]any{"moves": []any{show, other}}))
	wantErr(t, err, "share the verb")
}

func TestTheHashIgnoresWhereTheSchemaIsAndFollowsTheMoves(t *testing.T) {
	a := mustSpec(t, specWith(t, nil))
	if a.SHA256() != mustSpec(t, specWith(t, map[string]any{"$schema": "elsewhere.json"})).SHA256() {
		t.Fatal("$schema changed the hash")
	}
	if a.SHA256() == mustSpec(t, specWith(t, map[string]any{"id": "other"})).SHA256() {
		t.Fatal("the id did not change the hash")
	}
}

// test_the_schema_on_disk_is_the_one_the_model_makes: Python's
// sdk/js/stage/stage.schema.json is `voqalize stage schema`'s output; Go
// pins the pinned SDK's output in testdata/stage.schema.json (kept current
// by TestSpecSchemaIsCurrent) and compares byte for byte.
func TestTheSchemaOnDiskIsTheOneTheModelMakes(t *testing.T) {
	want, err := os.ReadFile(filepath.Join("testdata", "stage.schema.json"))
	if err != nil {
		t.Fatal(err)
	}
	tree, err := pyjson.Parse(SpecSchema())
	if err != nil {
		t.Fatal(err)
	}
	got, err := pyjson.DumpWith(tree, pyjson.DumpOptions{Indent: 2, NoASCII: true})
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(append(got, '\n'), want) {
		t.Fatalf("SpecSchema differs from Python's:\n%s", got)
	}
	// SpecSchema itself is json.dumps' default form of the same document.
	wantTree, _ := pyjson.Parse(want)
	wantDefault, _ := pyjson.Dump(wantTree)
	if !bytes.Equal(SpecSchema(), wantDefault) {
		t.Fatal("SpecSchema is not json.dumps' default form")
	}
}

// TestSpecSchemaIsCurrent re-runs `voqalize stage schema` on the Python
// PARITY_PYTHON names (a relative path is from the repository root) and
// checks testdata/stage.schema.json is what it writes.
// PARITY_WRITE_RESULTS=1 rewrites it.
func TestSpecSchemaIsCurrent(t *testing.T) {
	py := os.Getenv("PARITY_PYTHON")
	if py == "" {
		t.Skip("PARITY_PYTHON not set: comparing against the committed Python output")
	}
	if !filepath.IsAbs(py) && strings.Contains(py, string(filepath.Separator)) {
		py = filepath.Join("..", py)
	}
	out, err := exec.Command(py, "-I", "-c", "from voqalize.sdk.cli import main; main(['stage', 'schema'])").Output()
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join("testdata", "stage.schema.json")
	if os.Getenv("PARITY_WRITE_RESULTS") == "1" {
		if err := os.WriteFile(path, out, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	want, _ := os.ReadFile(path)
	if !bytes.Equal(out, want) {
		t.Fatalf("%s is stale", path)
	}
}

// Go's own: the accessors, the defaults read from zero values, Canonical of
// a literal, and the error's shape.

func TestSpecAccessors(t *testing.T) {
	spec := mustSpec(t, specDoc(t, map[string]any{"kits": []any{map[string]any{"id": "commerce", "major": 1}}}))
	if s, ok := spec.Slice("cart"); !ok || s.Window != Window {
		t.Fatalf("%+v", s)
	}
	if _, ok := spec.Slice("nope"); ok {
		t.Fatal("nope")
	}
	if e, ok := spec.Event("cart.changed"); !ok || e.Op != "set" || e.React != "note" {
		t.Fatalf("%+v", e)
	}
	if _, ok := spec.Event("nope"); ok {
		t.Fatal("nope")
	}
	if m, ok := spec.Get("commerce.cart_add"); !ok || m.Args[1].Default != int64(1) || m.Args[1].Required() {
		t.Fatalf("%+v", m)
	}
	if _, ok := spec.Get("nope"); ok {
		t.Fatal("nope")
	}
}

func TestCanonicalOfALiteralReadsZeroAsTheDefault(t *testing.T) {
	lit := &StageSpec{Stage: 1, ID: "shop", Moves: []MoveSpec{{
		ID: "a.b", Class: MoveClassLook,
		Args: []ArgSpec{{Name: "x", Type: "string"}, {Name: "n", Type: "integer", Default: 2}, {Name: "f", Default: float32(0.5)}},
	}}, Slices: []SliceSpec{{ID: "c", Fields: []FieldSpec{{Name: "a"}}, Window: 20}}, Events: []EventSpec{{ID: "c.x", Slice: "c", Op: "merge", React: "note"}}}
	want := `{"events":[{"id":"c.x","slice":"c"}],"id":"shop","moves":[{"args":[{"name":"x"},{"default":2,"name":"n","type":"integer"},{"default":0.5,"name":"f"}],"class":"look","id":"a.b"}],"slices":[{"fields":[{"name":"a"}],"id":"c"}],"stage":1}`
	if got := lit.Canonical(); got != want {
		t.Fatalf("\n got %s\nwant %s", got, want)
	}
	loaded := mustSpec(t, []byte(want))
	if loaded.Canonical() != want || loaded.SHA256() != lit.SHA256() {
		t.Fatal("loading the canonical text changed it")
	}
}

func TestASpecErrorListsEveryError(t *testing.T) {
	_, err := LoadSpec([]byte(`{"stage":1,"id":"shop","moves":[{"id":"a.b","verb":"Show","class":"look"},{"id":"a.c","verb":"name","class":"look"}],"slices":[{"id":"X","fields":[]}]}`))
	want := "3 validation errors for StageSpec\n" +
		"moves.0\n  Value error, move 'a.b': verb 'Show' must be one lowercase word of 2 to 12 letters, with no digit, underscore or dot\n" +
		"moves.1\n  Value error, move 'a.c': 'name' names a function call, and a reply that writes it is held back as one; choose another verb\n" +
		"slices.0.id\n  String should match pattern '^[a-z][a-z0-9_]*$'"
	if err == nil || err.Error() != want {
		t.Fatalf("%v", err)
	}
	_, err = LoadSpec([]byte(`{"stage":1,"id":"shop","kits":[{"id":"bank","major":1}]}`))
	if err == nil || err.Error() != "1 validation error for StageSpec\n  Value error, no kit 'bank'" {
		t.Fatalf("%v", err)
	}
}

func TestPluginDeadlineIsWholeMilliseconds(t *testing.T) {
	p := maps.Clone(prices)
	p["deadline_ms"] = "  1_500.00 "
	spec := mustSpec(t, specDoc(t, map[string]any{"plugins": []any{p}}))
	if spec.Plugins[0].Deadline.Milliseconds() != 1500 {
		t.Fatal(spec.Plugins[0].Deadline)
	}
	if !strings.Contains(spec.Canonical(), `"deadline_ms":1500`) {
		t.Fatal(spec.Canonical())
	}
}

// A refused spec's whole message is pydantic's (less its [type=...] and URL
// lines): a path part holding a dot in backticks, bool_parsing against
// bool_type for numbers, a JSON int beyond int64 for stage, and values
// quoted with Python's Unicode 15 printable set.
func TestSpecErrorTextIsPydantics(t *testing.T) {
	var texts []string
	for _, v := range []string{"2", "2.0", "-1.0", "0.5", "1E2", "1e30", "1e400", "99999999999999999999",
		"-99999999999999999999", "9223372036854775807", "9223372036854775808", "-9223372036854775808",
		"9223372036854775807.0", "-9223372036854775808.0", `"maybe"`, `"2"`, "[]"} {
		texts = append(texts, `{"stage": 1, "id": "a", "moves": [{"id": "a.go", "class": "look", "args": [{"name": "t", "optional": `+v+`}]}]}`)
	}
	for _, v := range []string{"99999999999999999999", "-99999999999999999999", "9223372036854775808", "-9223372036854775809",
		"9223372036854775807", "1e400", "1e30", "2", "1.5", "true", `"1"`, "0"} {
		texts = append(texts, `{"stage": `+v+`, "id": "a"}`)
	}
	texts = append(texts,
		`{"stage": 1, "id": "a", "kits": [{"id": "commerce", "major": 1, "events": {"form.changed": {"react": "loud"}}}]}`,
		`{"stage": 1, "id": "a", "x.y": 1}`,
		`{"stage": 1, "id": "a", "slices": [{"id": "s", "fields": [{"name": "f"}]}], "events": [{"id": "s.c", "slice": "nope🫩"}]}`,
		`{"stage": 1, "id": "a", "moves": [{"id": "a.go", "class": "look", "objects": ["🫩"]}]}`,
	)
	tj, _ := json.Marshal(texts)
	out := python(t, fmt.Sprintf(`
import json, re
from voqalize.sdk.stage import load_spec
for t in json.loads(%q):
    try:
        load_spec(t)
        print(json.dumps("ok"))
    except Exception as e:
        s = "\n".join(l for l in str(e).split("\n") if not l.startswith("    For further information"))
        print(json.dumps(re.sub(r" \[type=[^\n]*", "", s)))
`, tj))
	lines := strings.Split(strings.TrimSpace(out), "\n")
	for i, text := range texts {
		var want string
		if err := json.Unmarshal([]byte(lines[i]), &want); err != nil {
			t.Fatal(err)
		}
		got := "ok"
		if _, err := LoadSpec([]byte(text)); err != nil {
			got = err.Error()
		}
		if got != want {
			t.Errorf("%s\ngo:\n%s\npython:\n%s", text, got, want)
		}
	}
}
