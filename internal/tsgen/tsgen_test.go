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
	pyOut    = "testdata/screen.ts" // Python's output, committed
)

// generate runs the generator on the Go twin with Python's header strings.
func generate(t *testing.T, opts Options) string {
	t.Helper()
	if opts.Source == "" {
		opts.Source = pySource
		opts.Command = "voqalize types " + pySource
	}
	res, err := Generate(goPkg, opts)
	if err != nil {
		t.Fatal(err)
	}
	return res.Text
}

// TestPythonOutputIsCurrent re-runs Python's `voqalize types` on the Python
// fixture when PARITY_PYTHON names a Python with the pinned SDK (the bench's
// parity/.venv/bin/python; a relative path is from the repository root), and checks the committed output is what it
// writes. PARITY_WRITE_RESULTS=1 rewrites it.
func TestPythonOutputIsCurrent(t *testing.T) {
	py := os.Getenv("PARITY_PYTHON")
	if py == "" {
		t.Skip("PARITY_PYTHON not set: comparing against the committed Python output")
	}
	if !filepath.IsAbs(py) && strings.Contains(py, string(filepath.Separator)) {
		// A relative path is relative to the repository root (the first
		// directory upward holding parity/go.mod), as make runs it.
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
	cmd := exec.Command(py, "-m", "voqalize.sdk.cli", "types", pySource)
	cmd.Dir = filepath.Join("testdata", "py")
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	if err != nil {
		t.Fatalf("python: %v\n%s", err, stderr.String())
	}
	if os.Getenv("PARITY_WRITE_RESULTS") == "1" {
		if err := os.WriteFile(pyOut, out, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	want, err := os.ReadFile(pyOut)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(out, want) {
		t.Fatalf("%s is stale: Python now writes\n%s", pyOut, out)
	}
}

// TestSameTypeScriptAsPython is the parity test: the Go twin of the Python
// fixture generates Python's file byte for byte.
func TestSameTypeScriptAsPython(t *testing.T) {
	want, err := os.ReadFile(pyOut)
	if err != nil {
		t.Fatal(err)
	}
	got := generate(t, Options{})
	if got != string(want) {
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
