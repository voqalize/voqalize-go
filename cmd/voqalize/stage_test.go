package main

import (
	"bytes"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// `voqalize stage gen|check` and `types --scene`: Python's cli.py
// (_stage_gen, _stage_check, _spec_or_exit, _types) and the CLI tests of
// test_check.py and test_spec.py.

// needsSP runs f, skipping the test while the spec builder's bodies are
// still stubs (they panic "voqalize: not implemented").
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

const genUsageErr = stageGenUsage + "voqalize stage gen: error: "
const checkUsageErr = stageCheckUsage + "voqalize stage check: error: "
const stageUsageErr = stageUsage + "voqalize stage: error: "
const rootUsageErr = rootUsage + "voqalize: error: "

// The arguments read as Python's argparse reads them: each case's message
// and exit code are what Python's `voqalize` prints for the same arguments
// (with Go's usage lines and --go for --py).
func TestStageArgumentsAreArgparses(t *testing.T) {
	missing := filepath.Join(t.TempDir(), "nofile")
	for _, tc := range []struct {
		args   []string
		code   int
		stderr string
	}{
		{[]string{"stage"}, 2, stageUsageErr + "the following arguments are required: stage_command\n"},
		{[]string{"stage", "x"}, 2, stageUsageErr + "argument stage_command: invalid choice: 'x' (choose from 'gen', 'check', 'schema')\n"},
		{[]string{"stage", "--", "gen", "s"}, 2, stageUsageErr + "argument stage_command: invalid choice: '--' (choose from 'gen', 'check', 'schema')\n"},
		{[]string{"stage", "--a b"}, 2, stageUsageErr + "argument stage_command: invalid choice: '--a b' (choose from 'gen', 'check', 'schema')\n"},
		{[]string{"stage", "--help=x"}, 2, stageUsageErr + "argument -h/--help: ignored explicit argument 'x'\n"},
		{[]string{"stage", "gen"}, 2, genUsageErr + "the following arguments are required: spec\n"},
		{[]string{"stage", "--foo", "gen"}, 2, genUsageErr + "the following arguments are required: spec\n"},
		{[]string{"stage", "gen", "--g", "x"}, 2, genUsageErr + "ambiguous option: --g could match --go, --go-package\n"},
		{[]string{"stage", "gen", "s", "--j"}, 2, genUsageErr + "argument --json: expected one argument\n"},
		{[]string{"stage", "gen", "--ts", "--", "s"}, 2, genUsageErr + "argument --ts: expected one argument\n"},
		{[]string{"stage", "gen", "--help=x"}, 2, genUsageErr + "argument -h/--help: ignored explicit argument 'x'\n"},
		{[]string{"stage", "check"}, 2, checkUsageErr + "the following arguments are required: spec\n"},
		{[]string{"stage", "check", "--budget", "x", "s"}, 2, checkUsageErr + "argument --budget: invalid int value: 'x'\n"},
		{[]string{"stage", "check", "--budget", "٣", "--strict"}, 2, checkUsageErr + "the following arguments are required: spec\n"},
		{[]string{"stage", "check", "a", "--budget"}, 2, checkUsageErr + "argument --budget: expected one argument\n"},
		{[]string{"stage", "check", "--strict=1", "s"}, 2, checkUsageErr + "argument --strict: ignored explicit argument '1'\n"},
		{[]string{"stage", "gen", "a", "b"}, 2, rootUsageErr + "unrecognized arguments: b\n"},
		{[]string{"--x", "stage", "-y", "gen", "nofile", "--zz"}, 2, rootUsageErr + "unrecognized arguments: --x -y --zz\n"},
		{[]string{"stage", "gen", "-ts", "x", "s.json"}, 2, rootUsageErr + "unrecognized arguments: -ts s.json\n"},
		{[]string{"stage", "gen", "s", "--", "x"}, 2, rootUsageErr + "unrecognized arguments: x\n"},
		{[]string{"stage", "gen", "--", "--", "x"}, 2, rootUsageErr + "unrecognized arguments: x\n"},
		{[]string{"stage", "gen", "s.json", "--ts", "a", "--", "b"}, 2, rootUsageErr + "unrecognized arguments: -- b\n"},
		{[]string{"stage", "gen", "s.json", "--py", "x"}, 2, rootUsageErr + "unrecognized arguments: --py x\n"},
		{[]string{"stage", "check", "s", "s", "--strict", "s"}, 2, rootUsageErr + "unrecognized arguments: s\n"},
		{[]string{"stage", "gen", missing, "--ts", "x"}, 1, "voqalize stage: no spec at " + missing + "\n"},
		{[]string{"stage", "gen", "--", "--ts"}, 1, "voqalize stage: no spec at --ts\n"},
		{[]string{"stage", "gen", "--z z"}, 1, "voqalize stage: no spec at --z z\n"},
		{[]string{"stage", "check", "--st", missing}, 1, "voqalize stage: no spec at " + missing + "\n"},
		{[]string{"stage", "check", missing, "--", "--", "b"}, 1, "voqalize stage: no spec at " + missing + "\n"},
		{[]string{"types", "--scene", "s"}, 1, "voqalize types --scene: say where with -o\n"},
		{[]string{"types", "--sc", missing, "pkg", "-o", "out"}, 1, "voqalize stage: no spec at " + missing + "\n"},
		{[]string{"types", "--scene"}, 2, typesUsage + "voqalize types: error: argument --scene: expected one argument\n"},
		{[]string{"nope"}, 2, rootUsageErr + "argument command: invalid choice: 'nope' (choose from 'types', 'stage', 'conformance')\n"},
	} {
		code, stdout, stderr := runCLI(tc.args...)
		if code != tc.code || stdout != "" || stderr != tc.stderr {
			t.Errorf("%q: exit %d, stdout %q, stderr\n%s\nwant exit %d, stderr\n%s", tc.args, code, stdout, stderr, tc.code, tc.stderr)
		}
	}
}

// The helps are argparse's for the parsers Python declares (gen with --go
// and --go-package for --py), at 80 columns.
func TestStageHelpIsArgparses(t *testing.T) {
	for _, tc := range []struct {
		args []string
		want string
	}{
		{[]string{"stage", "-h"}, stageHelp},
		{[]string{"stage", "--h"}, stageHelp},
		{[]string{"stage", "-hx"}, stageHelp},
		{[]string{"stage", "-y", "-h", "gen"}, stageHelp},
		{[]string{"stage", "gen", "--help"}, stageGenHelp},
		{[]string{"stage", "gen", "s", "--ts", "x", "-h"}, stageGenHelp},
		{[]string{"stage", "check", "--he"}, stageCheckHelp},
		{[]string{"stage", "check", "-h", "--budget", "x"}, stageCheckHelp},
		{[]string{"-h"}, rootHelp},
	} {
		code, stdout, stderr := runCLI(tc.args...)
		if code != 0 || stdout != tc.want || stderr != "" {
			t.Errorf("%q: exit %d, stdout\n%s\nstderr %q", tc.args, code, stdout, stderr)
		}
	}
	// Python's own texts, where Go's parser is the same.
	if !strings.HasPrefix(stageCheckHelp, "usage: voqalize stage check [-h] [--strict] [--budget BUDGET] spec [spec ...]\n\npositional arguments:\n  spec             path to a Stage Spec (JSON)\n") {
		t.Error("stage check help")
	}
}

// Each //parity:positional directive declares the positional --help prints.
func TestStagePositionalDirectivesMatchHelp(t *testing.T) {
	src, err := os.ReadFile("stage.go")
	if err != nil {
		t.Fatal(err)
	}
	rest := string(src)
	for _, help := range []string{stageGenHelp, stageCheckHelp} {
		var line string
		var ok bool
		_, rest, ok = strings.Cut(rest, "\t//parity:positional ")
		if !ok {
			t.Fatal("too few //parity:positional directives")
		}
		line, _, _ = strings.Cut(rest, "\n")
		fields := strings.Fields(line)
		_, section, _ := strings.Cut(help, "positional arguments:\n")
		section, _, _ = strings.Cut(section, "\n\n")
		if got, want := strings.Join(strings.Fields(section), " "), fields[0]+" "+strings.Join(fields[2:], " "); got != want {
			t.Errorf("--help positional section %q, directive %q", got, want)
		}
	}
}

func TestPyInt(t *testing.T) {
	for in, want := range map[string]int{"7": 7, " 7 ": 7, "　7\t": 7, "+3": 3, "-5": -5, "1_0": 10, "٣": 3, "\U0001D7D9": 1, "0": 0} {
		if got, ok := pyInt(in); !ok || got != want {
			t.Errorf("pyInt(%q) = %d, %v", in, got, ok)
		}
	}
	for _, in := range []string{"", "x", "1.0", "_1", "1_", "1__0", "- 1", "+", "0x10"} {
		if _, ok := pyInt(in); ok {
			t.Errorf("pyInt(%q) ok", in)
		}
	}
}

// TestStageSameAsPython is gate 4 for the CLI: for every spec of the
// fixture set, run from a copy of the repository's paths, `stage gen`
// writes Python's TypeScript, JSON and prompt files and names them as
// Python does; `stage check` prints Python's lines and exits as Python
// does, with and without --strict; `types --scene` says what Python says
// and exits as it does; and one `stage check` over the whole set prints
// Python's report.
func TestStageSameAsPython(t *testing.T) {
	root, err := filepath.Abs(filepath.Join("..", ".."))
	if err != nil {
		t.Fatal(err)
	}
	expected := filepath.Join(root, "parity", "stage", "expected")
	specs, err := filepath.Glob(filepath.Join(root, "parity", "stage", "specs", "*.json"))
	if err != nil || len(specs) == 0 {
		t.Fatalf("no fixtures: %v", err)
	}
	dir := t.TempDir()
	if err := os.MkdirAll(filepath.Join(dir, "parity", "stage", "specs"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(dir, "parity", "stage", "expected"), 0o755); err != nil {
		t.Fatal(err)
	}
	for _, s := range specs {
		b, err := os.ReadFile(s)
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, "parity", "stage", "specs", filepath.Base(s)), b, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	t.Chdir(dir)
	want := func(name string) string {
		b, err := os.ReadFile(filepath.Join(expected, name))
		if err != nil {
			t.Fatal(err)
		}
		return string(b)
	}
	for _, s := range specs {
		name := strings.TrimSuffix(filepath.Base(s), ".json")
		t.Run(name, func(t *testing.T) {
			needsSP(t, func() {
				var log strings.Builder
				for _, entry := range strings.Split(want(name+".cli"), "$ voqalize ")[1:] {
					cmd, _, _ := strings.Cut(entry, "\n")
					args := strings.Fields(cmd) // the fixture paths hold no spaces
					code, stdout, stderr := runCLI(args...)
					log.WriteString("$ voqalize " + cmd + "\n[exit " + itoa(code) + "]\n" + stderr)
					if args[1] == "check" && args[2] != "--strict" && stdout != want(name+".check") {
						t.Errorf("stage check stdout\n%s\nwant\n%s", stdout, want(name+".check"))
					}
				}
				if got := log.String(); got != want(name+".cli") {
					t.Errorf("commands differ from Python's\n--- got\n%s--- want\n%s", got, want(name+".cli"))
				}
				for _, ext := range []string{"ts", "json", "prompt"} {
					got, err := os.ReadFile(filepath.Join("parity", "stage", "expected", name+"."+ext))
					if err != nil {
						t.Fatal(err)
					}
					if string(got) != want(name+"."+ext) {
						t.Errorf("%s.%s differs from Python's\n--- got\n%s\n--- want\n%s", name, ext, got, want(name+"."+ext))
					}
				}
			})
		})
	}
	t.Run("all", func(t *testing.T) {
		needsSP(t, func() {
			cmd, _, _ := strings.Cut(strings.TrimPrefix(want("all.cli"), "$ voqalize "), "\n")
			code, stdout, stderr := runCLI(strings.Fields(cmd)...)
			if got := "$ voqalize " + cmd + "\n[exit " + itoa(code) + "]\n" + stderr; got != want("all.cli") || stdout != want("all.check") {
				t.Errorf("stage check over the set: exit %d\n%s\nwant\n%s", code, stdout, want("all.check"))
			}
		})
	})
}

func itoa(n int) string {
	b, _ := json.Marshal(n)
	return string(b)
}

// test_check.py, test_the_cli_fails_on_an_error_and_on_a_warning_when_strict.
func TestStageCheckExitCodes(t *testing.T) {
	dir := t.TempDir()
	write := func(name, text string) string {
		p := filepath.Join(dir, name)
		if err := os.WriteFile(p, []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
		return p
	}
	const moves = `"slices": [{"id": "cart", "fields": [{"name": "count", "type": "integer"}]}], "events": [{"id": "cart.changed", "slice": "cart"}]`
	good := write("good.json", `{"stage": 1, "id": "shop", "moves": [
		{"id": "core.show", "verb": "show", "class": "look", "args": [{"name": "target"}], "say": "{show: Heading} rings it."},
		{"id": "listing.sort", "verb": "sort", "class": "reversible", "args": [{"name": "order", "enum": ["price_asc"]}], "say": "{sort: price_asc} sorts it."},
		{"id": "cart.add", "class": "confirmed", "args": [{"name": "path"}], "objects": ["cart"]}], `+moves+`}`)
	warned := write("warned.json", `{"stage": 1, "id": "shop", "moves": [{"id": "cart.add", "class": "confirmed"}], `+moves+`}`)
	bad := write("bad.json", `{"stage": 1, "id": "shop", "moves": [{"id": "core.show", "verb": "show", "class": "look", "args": [{"name": "target"}], "say": "{ring: x}"}], `+moves+`}`)
	needsSP(t, func() {
		var all strings.Builder
		for _, tc := range []struct {
			args []string
			code int
		}{
			{[]string{"stage", "check", good}, 0},
			{[]string{"stage", "check", warned}, 0},
			{[]string{"stage", "check", "--strict", warned}, 1},
			{[]string{"stage", "check", bad}, 1},
		} {
			code, stdout, _ := runCLI(tc.args...)
			if code != tc.code {
				t.Errorf("%q: exit %d, want %d", tc.args, code, tc.code)
			}
			all.WriteString(stdout)
		}
		if !strings.Contains(all.String(), "1 error, 1 warning") {
			t.Errorf("stdout %s", all.String())
		}
	})
}

// test_spec.py, test_the_cli_writes_all_three_and_checks, with --go for
// --py: `types --scene SPEC -o OUT` writes what `stage gen SPEC --go OUT`
// writes.
func TestStageCLIWritesAllThreeAndChecks(t *testing.T) {
	dir := t.TempDir()
	spec := filepath.Join(dir, "scene.json")
	if err := os.WriteFile(spec, []byte(`{"stage": 1, "id": "shop", "languages": ["en", "es"], "moves": [
		{"id": "core.show", "verb": "show", "class": "look", "args": [{"name": "target"}], "say": "{show: Heading} scrolls to it."},
		{"id": "shop.filter", "class": "reversible", "args": [{"name": "category_path"}], "claims": ["filtering the * listing"]},
		{"id": "shop.checkout", "class": "confirmed"}]}`), 0o644); err != nil {
		t.Fatal(err)
	}
	gen, ts, prompt := filepath.Join(dir, "gen.go"), filepath.Join(dir, "scene.gen.ts"), filepath.Join(dir, "cues.txt")
	read := func(p string) string {
		b, err := os.ReadFile(p)
		if err != nil {
			t.Fatal(err)
		}
		return string(b)
	}
	needsSP(t, func() {
		code, _, stderr := runCLI("stage", "gen", spec, "--go", gen, "--ts", ts, "--prompt", prompt)
		if code != 0 {
			t.Fatalf("gen: exit %d: %s", code, stderr)
		}
		if want := "3 moves → " + gen + "\n3 moves → " + ts + "\n1 cue line → " + prompt + "\n"; stderr != want {
			t.Errorf("gen stderr %q, want %q", stderr, want)
		}
		if !strings.Contains(read(gen), "stage.NewMoveSet(") || !strings.Contains(read(ts), "defineScene(") || !strings.HasPrefix(read(prompt), "{show:") {
			t.Error("files")
		}
		code, stdout, _ := runCLI("stage", "check", spec)
		if code != 0 || !strings.Contains(stdout, "3 moves, 1 cue") {
			t.Errorf("check: exit %d: %s", code, stdout)
		}
		out := filepath.Join(dir, "t.go")
		if code, _, stderr := runCLI("types", "--scene", spec, "-o", out); code != 0 || stderr != "3 moves → "+out+"\n" {
			t.Errorf("types --scene: exit %d: %q", code, stderr)
		}
		if want := strings.Replace(read(gen), "--go "+gen+" --ts "+ts+" --prompt "+prompt, "--go "+out, 1); read(out) != want {
			t.Errorf("types --scene wrote\n%s\nwant\n%s", read(out), want)
		}
		if code, _, stderr := runCLI("stage", "gen", spec); code != 1 || stderr != "voqalize stage gen: say what to write: --go, --ts, --json and/or --prompt\n" {
			t.Errorf("nothing to write: exit %d %q", code, stderr)
		}
		bad := filepath.Join(dir, "bad.json")
		if err := os.WriteFile(bad, []byte(`{"stage": 2, "id": "shop"}`), 0o644); err != nil {
			t.Fatal(err)
		}
		if code, _, stderr := runCLI("stage", "check", bad); code != 1 || !strings.HasPrefix(stderr, "voqalize stage: "+bad+" is not a valid Stage Spec\n") {
			t.Errorf("bad spec: exit %d %q", code, stderr)
		}
	})
}

// TestStageExpectedIsCurrent reruns parity/python/stage_gen.py --check with
// PARITY_PYTHON (a relative path is from the repository root): the
// committed Python outputs are what the pinned SDK writes.
func TestStageExpectedIsCurrent(t *testing.T) {
	py := os.Getenv("PARITY_PYTHON")
	if py == "" {
		t.Skip("PARITY_PYTHON not set: comparing against the committed Python output")
	}
	root, err := filepath.Abs(filepath.Join("..", ".."))
	if err != nil {
		t.Fatal(err)
	}
	if !filepath.IsAbs(py) && strings.Contains(py, string(filepath.Separator)) {
		py = filepath.Join(root, py)
	}
	cmd := exec.Command(py, "-I", "parity/python/stage_gen.py", "--check")
	cmd.Dir = root
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		t.Fatalf("parity/stage/expected is stale (make parity-stage-gen): %v\n%s", err, stderr.String())
	}
}
