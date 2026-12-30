package stage

import (
	"bytes"
	"fmt"
	"go/format"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"

	"github.com/voqalize/voqalize-go/internal/pyjson"
)

// The gen fixture set (gate 4): parity/stage/specs/*.json, with Python's
// outputs in parity/stage/expected/ (parity/python/stage_gen.py). Paths in
// the outputs are relative to the repository root.

const (
	specsDir    = "../parity/stage/specs"
	expectedDir = "../parity/stage/expected"
)

func fixtureNames(t *testing.T) []string {
	t.Helper()
	paths, err := filepath.Glob(filepath.Join(specsDir, "*.json"))
	if err != nil || len(paths) == 0 {
		t.Fatalf("no fixtures in %s: %v", specsDir, err)
	}
	var names []string
	for _, p := range paths {
		names = append(names, strings.TrimSuffix(filepath.Base(p), ".json"))
	}
	return names
}

func expectedFile(t *testing.T, name string) string {
	t.Helper()
	b, err := os.ReadFile(filepath.Join(expectedDir, name))
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

// needsSP runs f, skipping the test while a part another phase-3 builder
// owns is still a stub (it panics "voqalize: not implemented").
func needsSP(t *testing.T, f func()) {
	t.Helper()
	defer func() {
		if r := recover(); r != nil {
			if s, ok := r.(string); ok && s == "voqalize: not implemented" {
				t.Skip("waits for the spec builder's bodies (LoadSpec, tree, DumpWith, PromptLines, SHA256)")
			}
			panic(r)
		}
	}()
	f()
}

func loadFixture(t *testing.T, name string) *StageSpec {
	t.Helper()
	var spec *StageSpec
	needsSP(t, func() {
		var err error
		spec, err = LoadSpecFile(filepath.Join(specsDir, name+".json"))
		if err != nil {
			t.Fatal(err)
		}
	})
	return spec
}

// genCommand is the stage gen command stage_gen.py ran for a fixture: the
// first line of <name>.cli.
func genCommand(t *testing.T, name string) string {
	first, _, _ := strings.Cut(expectedFile(t, name+".cli"), "\n")
	cmd, ok := strings.CutPrefix(first, "$ ")
	if !ok || !strings.HasPrefix(cmd, "voqalize stage gen ") {
		t.Fatalf("%s.cli: first line %q", name, first)
	}
	return cmd
}

// TestPageTreeSameAsPython holds pageTree (Python's page_spec) to Python on
// every fixture, from Python's own model_dump tree (<name>.tree.json), so
// it runs without the spec builder's tree().
func TestPageTreeSameAsPython(t *testing.T) {
	for _, name := range fixtureNames(t) {
		t.Run(name, func(t *testing.T) {
			tree, err := pyjson.Parse([]byte(expectedFile(t, name+".tree.json")))
			if err != nil {
				t.Fatal(err)
			}
			got, err := pyjson.Dump(pageTree(tree.(pyjson.Object)))
			if err != nil {
				t.Fatal(err)
			}
			want, err := pyjson.Canonical([]byte(expectedFile(t, name+".json")))
			if err != nil {
				t.Fatal(err)
			}
			if !bytes.Equal(got, want) {
				t.Errorf("page spec\n got %s\nwant %s", got, want)
			}
		})
	}
}

// TestGenSameAsPython is gate 4 for the renderers: for every fixture the
// TypeScript, the page's JSON, the prompt lines and the findings are byte
// for byte Python's, and so are the tree and the canonical text they are
// made from.
func TestGenSameAsPython(t *testing.T) {
	for _, name := range fixtureNames(t) {
		t.Run(name, func(t *testing.T) {
			spec := loadFixture(t, name)
			source := "parity/stage/specs/" + name + ".json"
			needsSP(t, func() {
				sameText(t, "tree", dumpTree(t, spec.tree()), expectedFile(t, name+".tree.json"))
				sameText(t, "canonical", spec.Canonical()+"\n", expectedFile(t, name+".canonical.json"))
				sameText(t, "ts", RenderTypeScript(spec, source, genCommand(t, name)), expectedFile(t, name+".ts"))
				sameText(t, "json", RenderJSON(spec), expectedFile(t, name+".json"))
				want, _ := pyjson.Canonical([]byte(expectedFile(t, name+".json")))
				sameText(t, "PageSpec", string(PageSpec(spec)), string(want))
				sameText(t, "prompt", RenderPrompt(spec), expectedFile(t, name+".prompt"))
				var lines []string
				for _, line := range strings.Split(expectedFile(t, name+".check"), "\n") {
					if f, ok := strings.CutPrefix(line, "  "); ok {
						lines = append(lines, f)
					}
				}
				var got []string
				for _, f := range CheckSpec(spec, PromptBudgetTokens) {
					got = append(got, f.String())
				}
				sameText(t, "check", strings.Join(got, "\n"), strings.Join(lines, "\n"))
			})
		})
	}
}

func dumpTree(t *testing.T, tree pyjson.Object) string {
	b, err := pyjson.DumpWith(tree, pyjson.DumpOptions{Indent: 2, NoASCII: true})
	if err != nil {
		t.Fatal(err)
	}
	return string(b) + "\n"
}

func sameText(t *testing.T, what, got, want string) {
	t.Helper()
	if got != want {
		t.Errorf("%s differs from Python's\n--- got\n%s\n--- want\n%s", what, got, want)
	}
}

// specSPEC is test_spec.py's SPEC.
const specSPEC = `{
  "$schema": "stage.schema.json",
  "stage": 1,
  "id": "shop",
  "languages": ["en", "es"],
  "moves": [
    {"id": "core.show", "verb": "show", "class": "look",
     "args": [{"name": "target", "doc": "A heading, as the page writes it: \"Rooms\"."}],
     "say": "{show: Heading} scrolls to it."},
    {"id": "shop.filter", "class": "reversible",
     "args": [
       {"name": "category_path"},
       {"name": "color", "type": "array", "optional": true},
       {"name": "sort", "enum": ["price_asc", "price_desc"], "optional": true},
       {"name": "qty", "type": "integer", "default": 1}
     ],
     "claims": ["filtering the * listing"],
     "objects": ["filter", "filtro"],
     "doc": "Filter a listing.",
     "notes": ["Dev call 1: why it is so."]},
    {"id": "shop.checkout", "class": "confirmed"}
  ]
}`

// test_the_typescript_keeps_only_what_the_page_reads.
func TestTypeScriptKeepsOnlyWhatThePageReads(t *testing.T) {
	var text string
	needsSP(t, func() {
		spec, err := LoadSpec([]byte(specSPEC))
		if err != nil {
			t.Fatal(err)
		}
		text = RenderTypeScript(spec, "scene.json", "c")
	})
	_, body, _ := strings.Cut(text, "defineScene(")
	body, _, _ = strings.Cut(body, ");\n")
	tree, err := pyjson.Parse([]byte(body))
	if err != nil {
		t.Fatal(err)
	}
	moves, _ := tree.(pyjson.Object).Get("moves")
	var ids []string
	for _, m := range moves.([]any) {
		obj := m.(pyjson.Object)
		id, _ := obj.Get("id")
		ids = append(ids, id.(string))
		for _, gone := range []string{"claims", "objects", "say", "doc", "notes"} {
			if _, ok := obj.Get(gone); ok {
				t.Errorf("%s keeps %s", id, gone)
			}
		}
	}
	if !slices.Equal(ids, []string{"core.show", "shop.filter", "shop.checkout"}) {
		t.Errorf("moves %v", ids)
	}
	args, _ := moves.([]any)[0].(pyjson.Object).Get("args")
	if _, ok := args.([]any)[0].(pyjson.Object).Get("doc"); ok {
		t.Error("an argument keeps its doc")
	}
	if _, ok := tree.(pyjson.Object).Get("languages"); ok {
		t.Error("languages kept")
	}
	if !strings.Contains(text, `import { defineScene } from "@voqalize/stage";`) {
		t.Error("no import")
	}
}

// test_the_prompt_lines_are_the_cues_say_lines.
func TestPromptLinesAreTheCuesSayLines(t *testing.T) {
	needsSP(t, func() {
		spec, err := LoadSpec([]byte(specSPEC))
		if err != nil {
			t.Fatal(err)
		}
		if got := RenderPrompt(spec); got != "{show: Heading} scrolls to it.\n" {
			t.Errorf("RenderPrompt = %q", got)
		}
	})
	if got := RenderPrompt(&StageSpec{Stage: 1, ID: "x"}); got != "" {
		t.Errorf("no cues: %q", got)
	}
}

// test_example.py, test_the_brain_imports_with_its_tools: not ported: the
// example's brain is a Python module; its Go counterpart is the generated
// Go file of the example spec (fixture example_stage_shop), which
// TestRenderGoCompilesAndRuns builds and runs, checking its move ids.
//
// test_spec.py, test_a_python_keyword_argument_is_refused_by_the_python_generator:
// not ported as a refusal: a Go field is the argument's name in CamelCase,
// exported, so no argument name is a Go keyword and RenderGo never fails;
// TestRenderGoCompilesAndRuns builds a spec with arguments named from,
// type and func instead.

// TestRenderGoNames pins the names RenderGo gives (test_spec.py's
// test_the_generated_python_runs_and_types_the_arguments, the text half).
func TestRenderGoNames(t *testing.T) {
	needsSP(t, func() {
		spec, err := LoadSpec([]byte(specSPEC))
		if err != nil {
			t.Fatal(err)
		}
		text, err := RenderGo(spec, "", "scene.json", "voqalize stage gen scene.json --go moves.go")
		if err != nil {
			t.Fatal(err)
		}
		for _, want := range []string{
			"// Code generated from scene.json by \"voqalize stage gen\". DO NOT EDIT.\n",
			"//\tvoqalize stage gen scene.json --go moves.go\n",
			"package shop\n",
			"type ShowArgs struct {\n\t// A heading, as the page writes it: \"Rooms\".\n\tTarget string `json:\"target\"`\n}",
			"\tCategoryPath string `json:\"category_path\"`",
			"\tColor []string `json:\"color,omitempty\"`",
			"\tSort *FilterSort `json:\"sort,omitempty\"`",
			"\t// Left out, it is 1.\n\tQty *int64 `json:\"qty,omitempty\"`",
			"type CheckoutArgs struct{}",
			"\tFilterSortPriceAsc  FilterSort = \"price_asc\"",
			"// Note: Dev call 1: why it is so.",
			"var Filter = stage.Move{",
			"stage.NewMoveSet(Show, Filter, Checkout)",
			"const SpecSHA256 = \"" + spec.SHA256() + "\"",
			"var PromptLines = []string{\n\t\"{show: Heading} scrolls to it.\",\n}",
		} {
			if !strings.Contains(text, want) {
				t.Errorf("RenderGo lacks %q", want)
			}
		}
		if strings.Contains(text, "SliceID") {
			t.Error("a spec with no slices has a SliceID")
		}
	})
}

// TestRenderGoCompilesAndRuns builds RenderGo's file for every fixture (and
// test_spec.py's SPEC, and arguments named as Go keywords) in a temporary
// module that uses this repository, vets it, and runs a program checking
// that each file's Spec loads, its SpecSHA256 is the spec's, its Moves are
// the spec's moves in order and equal the spec's own MoveSet, and its
// PromptLines are the spec's (test_spec.py's
// test_the_generated_python_runs_and_types_the_arguments, for Go).
func TestRenderGoCompilesAndRuns(t *testing.T) {
	if testing.Short() {
		t.Skip("builds a module")
	}
	goBin := filepath.Join(runtime.GOROOT(), "bin", "go")
	if _, err := os.Stat(goBin); err != nil {
		t.Skipf("no go command: %v", err)
	}
	type gen struct{ pkg, src string }
	var gens []gen
	add := func(name string, spec *StageSpec) {
		pkg := "p_" + strings.ReplaceAll(name, "-", "_")
		source := name + ".json"
		if name == "awkward" {
			source = "\ufeffa\x00b\xffc\xed\xa0\x80.json"
		}
		src, err := RenderGo(spec, pkg, source, "voqalize stage gen "+source+" --go x.go")
		if err != nil {
			t.Fatal(err)
		}
		gens = append(gens, gen{pkg, src})
	}
	needsSP(t, func() {
		for _, name := range fixtureNames(t) {
			spec, err := LoadSpecFile(filepath.Join(specsDir, name+".json"))
			if err != nil {
				t.Fatal(err)
			}
			add(name, spec)
		}
		for name, text := range map[string]string{
			"spec_py": specSPEC,
			// What Go refuses even in a comment (a NUL, a BOM) in every
			// doc, note and value the file writes. (A spec cannot hold a
			// lone surrogate or bytes that are not UTF-8: LoadSpec refuses
			// them, as Python does; a source name can, below.)
			"awkward": `{"stage": 1, "id": "aw", "moves": [{"id": "a.bee", "verb": "bee", "class": "look",
				"doc": "x\u0000y \ufeffz \ud83d\ude00 \u2028 end", "notes": ["\u0000\ufeff"],
				"args": [{"name": "t", "doc": "\u0000 \ufeff", "enum": ["\u0000", "\ufeff", "ok"]}],
				"say": "{bee: \ufeff\u0000}", "claims": ["a\u0000 * b\ufeff"], "objects": ["x\ufeffy"]}],
				"slices": [{"id": "s", "doc": "\ufeffbom \u0000", "fields": [{"name": "f", "doc": "\u0000"}]}],
				"events": [{"id": "s.c", "slice": "s", "note": "\ufeff{by}\u0000"}]}`,
			"keywords": `{"stage": 1, "id": "kw", "moves": [{"id": "k.go", "verb": "go", "class": "navigate", "args": [{"name": "from"}, {"name": "type", "enum": ["func", "map"]}, {"name": "func", "optional": true}], "say": "{go: From | Type}"}]}`,
		} {
			spec, err := LoadSpec([]byte(text))
			if err != nil {
				t.Fatal(err)
			}
			add(name, spec)
		}
	})
	root, err := filepath.Abs("..")
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	sum, err := os.ReadFile(filepath.Join(root, "go.sum"))
	if err != nil {
		t.Fatal(err)
	}
	write := func(path, text string) {
		t.Helper()
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	write(filepath.Join(dir, "go.mod"), "module gentest\n\ngo 1.26\n\nrequire github.com/voqalize/voqalize-go v0.0.0\n\nreplace github.com/voqalize/voqalize-go => "+root+"\n")
	write(filepath.Join(dir, "go.sum"), string(sum))
	var imports, checks strings.Builder
	for _, g := range gens {
		write(filepath.Join(dir, g.pkg, "moves.go"), g.src)
		fmt.Fprintf(&imports, "\t%q\n", "gentest/"+g.pkg)
		fmt.Fprintf(&checks, "\tcheck(%q, %s.Spec, %s.SpecSHA256, %s.Moves, %s.PromptLines)\n", g.pkg, g.pkg, g.pkg, g.pkg, g.pkg)
	}
	write(filepath.Join(dir, "main.go"), `package main

import (
	"fmt"
	"os"
	"reflect"
	"slices"

	"github.com/voqalize/voqalize-go/stage"
`+imports.String()+`)

func check(pkg string, spec *stage.StageSpec, sha string, moves *stage.MoveSet, lines []string) {
	fail := func(format string, args ...any) {
		fmt.Printf(pkg+": "+format+"\n", args...)
		os.Exit(1)
	}
	if sha != spec.SHA256() {
		fail("SpecSHA256 %s, spec %s", sha, spec.SHA256())
	}
	var got, want []stage.Move
	for m := range moves.All() {
		got = append(got, m)
	}
	for m := range spec.MoveSet().All() {
		want = append(want, m)
	}
	if !reflect.DeepEqual(got, want) {
		fail("Moves %v, spec %v", got, want)
	}
	if !slices.Equal(lines, spec.PromptLines()) {
		fail("PromptLines %q, spec %q", lines, spec.PromptLines())
	}
}

func main() {
`+checks.String()+`	fmt.Println("ok")
}
`)
	run := func(args ...string) string {
		t.Helper()
		cmd := exec.Command(goBin, args...)
		cmd.Dir = dir
		cmd.Env = append(os.Environ(), "GOFLAGS=-mod=mod", "GOPROXY=off", "GOWORK=off")
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("go %s: %v\n%s", strings.Join(args, " "), err, out)
		}
		return string(out)
	}
	run("vet", "./...")
	for _, g := range gens {
		if formatted, err := format.Source([]byte(g.src)); err != nil || string(formatted) != g.src {
			t.Errorf("%s: RenderGo's file is not gofmt's: %v", g.pkg, err)
		}
	}
	if out := run("run", "."); strings.TrimSpace(out) != "ok" {
		t.Fatalf("generated files: %s", out)
	}
}

// A package name gofmt cannot read is an error, not an unformatted file.
func TestRenderGoRefusesAPackageThatIsNotAnIdentifier(t *testing.T) {
	spec, err := LoadSpec([]byte(`{"stage": 1, "id": "shop"}`))
	if err != nil {
		t.Fatal(err)
	}
	for _, pkg := range []string{"1x", "func", "a-b"} {
		if src, err := RenderGo(spec, pkg, "s.json", "voqalize stage gen s.json --go x.go"); err == nil {
			t.Errorf("package %q: no error:\n%s", pkg, src)
		}
	}
	if _, err := RenderGo(spec, "", "s.json", "c"); err != nil {
		t.Fatal(err)
	}
}

// The model reads what the class's docstring says in Python.
func TestTheReadRequestIsDescribed(t *testing.T) {
	spec, err := LoadSpec([]byte(`{"stage": 1, "id": "shop", "slices": [{"id": "cart", "fields": [{"name": "n"}]}]}`))
	if err != nil {
		t.Fatal(err)
	}
	src, err := RenderGo(spec, "shop", "s.json", "c")
	if err != nil {
		t.Fatal(err)
	}
	want := "func (ReadRequest) JSONSchemaDescription() string {\n" +
		"\treturn \"What the read tool takes: the slice to read, from the brain's mirror.\"\n}"
	if !strings.Contains(src, want) {
		t.Errorf("missing\n%s\nin\n%s", want, src)
	}
}
