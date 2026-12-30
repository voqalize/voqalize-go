package tsgen

import (
	"bytes"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

const (
	pySource = "screen.actions" // what Python is pointed at, in testdata/py
	goPkg    = "./testdata/go/screen"
)

// fixtures are the Python modules (in testdata/py) with Go twins (in
// testdata/go) whose `voqalize types` output must be the same, byte for
// byte; testdata/<name>.ts is Python's output, committed. rev1..rev3 are a
// reviewer's: deep nesting and generics, enums and time, shared shapes and
// imports. (A time.Duration field is a documented difference, so rev2 has
// none; see TestDurationIsANumber.) tags is the struct tags of
// voqalize.JSONSchema.
var fixtures = []struct{ name, pySource, goPkg string }{
	{"screen", pySource, goPkg},
	{"rev1", "rev1.actions", "./testdata/go/rev1"},
	{"rev2", "rev2.actions", "./testdata/go/rev2"},
	{"rev3", "rev3.actions", "./testdata/go/rev3"},
	{"tags", "tags.actions", "./testdata/go/tags"},
}

func pyOut(name string) string { return "testdata/" + name + ".ts" }

// generate runs the generator on the screen twin with Python's header
// strings.
func generate(t *testing.T, opts Options) string {
	t.Helper()
	return generateFrom(t, pySource, goPkg, opts)
}

func generateFrom(t *testing.T, source, pkg string, opts Options) string {
	t.Helper()
	if opts.Source == "" {
		opts.Source = source
		opts.Command = "voqalize types " + source
	}
	res, err := Generate(pkg, opts)
	if err != nil {
		t.Fatal(err)
	}
	return res.Text
}

// pythonPath is PARITY_PYTHON, a relative path taken from the repository
// root (the first directory upward holding parity/go.mod), as make runs it;
// "" skips.
func pythonPath(t *testing.T) string {
	py := os.Getenv("PARITY_PYTHON")
	if py == "" {
		t.Skip("PARITY_PYTHON not set: comparing against the committed Python output")
	}
	if !filepath.IsAbs(py) && strings.Contains(py, string(filepath.Separator)) {
		dir, err := filepath.Abs(".")
		if err != nil {
			t.Fatal(err)
		}
		for {
			if _, err := os.Stat(filepath.Join(dir, "parity", "go.mod")); err == nil {
				break
			}
			parent := filepath.Dir(dir)
			if parent == dir {
				t.Fatal("no repository root (parity/go.mod) above the test")
			}
			dir = parent
		}
		py = filepath.Join(dir, py)
	}
	return py
}

// TestPythonOutputIsCurrent re-runs Python's `voqalize types` on each
// Python fixture when PARITY_PYTHON names a Python with the pinned SDK (the
// bench's parity/.venv/bin/python), and checks the committed output is what
// it writes. PARITY_WRITE_RESULTS=1 rewrites it.
func TestPythonOutputIsCurrent(t *testing.T) {
	py := pythonPath(t)
	for _, f := range fixtures {
		t.Run(f.name, func(t *testing.T) {
			cmd := exec.Command(py, "-B", "-m", "voqalize.sdk.cli", "types", f.pySource)
			cmd.Dir = filepath.Join("testdata", "py")
			var stderr bytes.Buffer
			cmd.Stderr = &stderr
			out, err := cmd.Output()
			if err != nil {
				t.Fatalf("python: %v\n%s", err, stderr.String())
			}
			if os.Getenv("PARITY_WRITE_RESULTS") == "1" {
				if err := os.WriteFile(pyOut(f.name), out, 0o644); err != nil {
					t.Fatal(err)
				}
			}
			want, err := os.ReadFile(pyOut(f.name))
			if err != nil {
				t.Fatal(err)
			}
			if !bytes.Equal(out, want) {
				t.Fatalf("%s is stale: Python now writes\n%s", pyOut(f.name), out)
			}
		})
	}
}

// TestSameTypeScriptAsPython is the parity test: the Go twin of each Python
// fixture generates Python's file byte for byte.
func TestSameTypeScriptAsPython(t *testing.T) {
	for _, f := range fixtures {
		t.Run(f.name, func(t *testing.T) {
			want, err := os.ReadFile(pyOut(f.name))
			if err != nil {
				t.Fatal(err)
			}
			got := generateFrom(t, f.pySource, f.goPkg, Options{})
			if got == string(want) {
				return
			}
			gl, wl := strings.Split(got, "\n"), strings.Split(string(want), "\n")
			for i := range max(len(gl), len(wl)) {
				var g, w string
				if i < len(gl) {
					g = gl[i]
				}
				if i < len(wl) {
					w = wl[i]
				}
				if g != w {
					t.Fatalf("differs from Python at line %d:\n go: %q\n py: %q\n\nGo wrote:\n%s", i+1, g, w, got)
				}
			}
		})
	}
}

func TestTheOutputIsByteIdenticalRunToRun(t *testing.T) {
	if generate(t, Options{}) != generate(t, Options{}) {
		t.Fatal("two runs differ")
	}
}

func TestTheUnionCanBeRenamedAndEverythingDerivedFollows(t *testing.T) {
	text := generate(t, Options{UnionName: "DeskAction", EventUnionName: "DeskEvent"})
	for _, want := range []string{
		"export type DeskAction =",
		"export const DESK_ACTION_COMMANDS: readonly DeskActionCommand[] = [",
		"export function asDeskAction(",
		"export function unhandledDeskAction(",
		"export const DESK_EVENT_NAMES: readonly DeskEventName[] = [",
		"export function sendDeskEvent(",
	} {
		if !strings.Contains(text, want) {
			t.Errorf("missing %q", want)
		}
	}
	if strings.Contains(text, "UiAction") || strings.Contains(text, "AppEvent") {
		t.Error("the default names are still there")
	}
}

func TestOnlyMarkedTypesAreGenerated(t *testing.T) {
	if text := generate(t, Options{}); strings.Contains(text, "Unrelated") {
		t.Fatal("an unmarked struct was generated")
	}
}

func TestAPackageDeclaringNothingIsAnError(t *testing.T) {
	_, err := Generate("./testdata/go/screen/shapes", Options{})
	if !errors.Is(err, ErrNothing) {
		t.Fatalf("err = %v", err)
	}
}

func TestAMissingPackageIsALoadError(t *testing.T) {
	_, err := Generate("./testdata/go/nope", Options{})
	var le *LoadError
	if !errors.As(err, &le) {
		t.Fatalf("err = %v", err)
	}
}

// The file ships in the customer's web page: what a type tells the model, and
// a comment kept by //voqalize:nodoc, stay out of it.
func TestTheModelsTextStaysOutOfThePage(t *testing.T) {
	text := generateFrom(t, "private", "./testdata/go/private", Options{})
	if strings.Contains(text, "SECRET") {
		t.Errorf("the page can read the prompt:\n%s", text)
	}
	for _, want := range []string{"/** The code to show. */", "price: number;", "export interface Quiet {"} {
		if !strings.Contains(text, want) {
			t.Errorf("missing %q in\n%s", want, text)
		}
	}
}

func TestNewAppEventsAndActionPayloadMarkTypes(t *testing.T) {
	// The fake SDK stands in for the root package: its NewAppEvents and
	// ActionPayload mark events and actions at their call sites, including a
	// type from another package.
	prev := sdkPath
	sdkPath = "github.com/voqalize/voqalize-go/internal/tsgen/testdata/go/fakesdk"
	t.Cleanup(func() { sdkPath = prev })
	res, err := Generate("./testdata/go/calls", Options{Source: "calls", Command: "voqalize types calls"})
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		"  | { command: 'show_table'; payload: ShowTable }\n  | { command: 'local_action'; payload: LocalAction };",
		"  | { event: 'tapped'; payload: Tapped }\n  | { event: 'swiped_left'; payload: SwipedLeft };",
		"  depth?: number;",
		"  inner: string;",
		"  outer: string;",
		"  shadow: number;",
		"  stamp: string;",
		"  count: string;",
	} {
		if !strings.Contains(res.Text, want) {
			t.Errorf("missing %q in\n%s", want, res.Text)
		}
	}
	if res.Actions != 2 || res.Events != 2 {
		t.Errorf("counted %d actions, %d events", res.Actions, res.Events)
	}
}

func TestDocAndHelpersFollowPython(t *testing.T) {
	if got := snakeCase("OpenURL"); got != "open_url" {
		t.Errorf("snakeCase = %q", got)
	}
	if got := splitLines("a\r\nb\rc\n\nd\n"); strings.Join(got, "|") != "a|b|c||d" {
		t.Errorf("splitLines = %q", got)
	}
	if got := doc("  \n ", ""); strings.Join(got, "|") != "/**| */" {
		t.Errorf("doc of blank text = %q", got)
	}
	if got := lit(int64(3)); got != "3" {
		t.Errorf("lit = %q", got)
	}
	if got := lit(`a\b`); got != `"a\\b"` {
		t.Errorf("lit = %q", got)
	}
}

func TestGenericsAreNamedByPythonTypes(t *testing.T) {
	text := generateFrom(t, "generics", "./testdata/go/generics", Options{})
	// pydantic's keys for the Python twin's genBox[list[int]], ...
	// (pystr's tests hold the rule against Python).
	for _, want := range []string{
		"  a: Box_list_int__;", "  b: Box_float_;", "  c: Box_bool_;", "  d: Pair_int_str_;",
		"  e: Box_dict_str__Union_Leaf__NoneType___;", "  f: Box_Pair_int__str__;", "  h: Box_Any_;",
		"  i: Box_datetime_;", "  j: Box_bytes_;", "  k: Box_Union_list_dict_int__dict_str__Any_____NoneType__;",
		"export interface Box_Pair_int__str__ {\n  item: Pair_int_str_;",
	} {
		if !strings.Contains(text, want) {
			t.Errorf("missing %q in\n%s", want, text)
		}
	}
}

func TestAFieldOnlyTheBrainFillsInAShapeBothReachIsOptional(t *testing.T) {
	text := generateFrom(t, "unfilled", "./testdata/go/unfilled", Options{})
	for _, want := range []string{
		"export interface Line {\n  sku: string;\n\n  total?: number;\n}",
		"export type Left = Record<string, never>;",
	} {
		if !strings.Contains(text, want) {
			t.Errorf("missing %q in\n%s", want, text)
		}
	}
}
