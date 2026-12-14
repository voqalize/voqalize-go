package main

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const screenPkg = "../../internal/tsgen/testdata/go/screen"

func runArgs(args ...string) (code int, stdout, stderr string) {
	var out, errb bytes.Buffer
	code = run(args, &out, &errb)
	return code, out.String(), errb.String()
}

func TestTypesWritesTheFileAndCounts(t *testing.T) {
	out := filepath.Join(t.TempDir(), "actions.gen.ts")
	code, stdout, stderr := runArgs("types", screenPkg, "-o", out)
	if code != 0 || stdout != "" {
		t.Fatalf("exit %d, stdout %q, stderr %q", code, stdout, stderr)
	}
	if want := "3 actions, 3 events → " + out + "\n"; stderr != want {
		t.Fatalf("stderr %q, want %q", stderr, want)
	}
	text, err := os.ReadFile(out)
	if err != nil {
		t.Fatal(err)
	}
	head := strings.SplitN(string(text), "\n", 3)
	if head[0] != "// Generated from "+screenPkg+" by `voqalize types`. Do not edit — regenerate with:" ||
		head[1] != "//   voqalize types "+screenPkg+" -o "+out {
		t.Fatalf("header %q", head[:2])
	}
}

func TestTypesWritesStdoutWithoutOut(t *testing.T) {
	code, stdout, stderr := runArgs("types", "--union-name=DeskAction", screenPkg)
	if code != 0 || stderr != "" {
		t.Fatalf("exit %d, stderr %q", code, stderr)
	}
	if !strings.HasPrefix(stdout, "// Generated from "+screenPkg+" ") || !strings.Contains(stdout, "export type DeskAction =") {
		t.Fatalf("stdout %q", stdout)
	}
	if !strings.Contains(stdout, "//   voqalize types "+screenPkg+"\n") {
		t.Fatal("the command in the header has no -o")
	}
}

func TestTypesErrorsAreOneLineExitOne(t *testing.T) {
	for _, tc := range []struct {
		args []string
		want string
	}{
		{[]string{"types"}, "voqalize types: name the package declaring your actions\n"},
		{[]string{"types", screenPkg + "/shapes"}, "voqalize types: no Action or AppEvent types in " + screenPkg + "/shapes\n"},
		{[]string{"types", "./nope"}, "voqalize types: cannot load ./nope: "},
	} {
		code, stdout, stderr := runArgs(tc.args...)
		if code != 1 || stdout != "" || !strings.HasPrefix(stderr, tc.want) {
			t.Errorf("%q: exit %d, stdout %q, stderr %q", tc.args, code, stdout, stderr)
		}
	}
}

func TestTypesUsageErrorsAreArgparses(t *testing.T) {
	for _, tc := range []struct {
		args []string
		msg  string
		root bool // reported by the top-level parser, under the root usage
	}{
		{[]string{"a", "b", "--x", "c"}, "unrecognized arguments: b --x c", true},
		{[]string{"--x", "a", "b"}, "unrecognized arguments: --x b", true},
		{[]string{"-x", "a"}, "unrecognized arguments: -x", true},
		{[]string{"--u", "X", "--", "a", "b"}, "unrecognized arguments: b", true},
		{[]string{"-o"}, "argument -o/--out: expected one argument", false},
		{[]string{"--ou"}, "argument -o/--out: expected one argument", false},
		{[]string{"--union-name"}, "argument --union-name: expected one argument", false},
		{[]string{"--help=1"}, "argument -h/--help: ignored explicit argument '1'", false},
		{[]string{"--he="}, "argument -h/--help: ignored explicit argument ''", false},
	} {
		code, stdout, stderr := runArgs(append([]string{"types"}, tc.args...)...)
		want := typesUsage + "voqalize types: error: " + tc.msg + "\n"
		if tc.root {
			want = rootUsage + "voqalize: error: " + tc.msg + "\n"
		}
		if code != 2 || stdout != "" || stderr != want {
			t.Errorf("%q: exit %d, stderr %q, want %q", tc.args, code, stderr, want)
		}
	}
}

func TestTypesParsesLikeArgparse(t *testing.T) {
	f, err := parseTypes([]string{"-oout.ts", "--event-union=Ev", "--union-name", "Ui", "pkg"})
	if err != nil {
		t.Fatal(err)
	}
	if f.out != "out.ts" || f.eventUnionName != "Ev" || f.unionName != "Ui" || f.pkg != "pkg" {
		t.Fatalf("%+v", f)
	}
	f, _ = parseTypes([]string{"pkg"})
	if f.unionName != "UiAction" || f.eventUnionName != "AppEvent" {
		t.Fatalf("defaults %+v", f)
	}
}

func TestTypesHelp(t *testing.T) {
	code, stdout, _ := runArgs("types", "--help")
	if code != 0 || stdout != typesHelp {
		t.Fatalf("exit %d, stdout %q", code, stdout)
	}
}

// The //parity:positional directive the bench reads declares the positional
// --help prints: same name, same help text.
func TestTypesPositionalDirectiveMatchesHelp(t *testing.T) {
	src, err := os.ReadFile("types.go")
	if err != nil {
		t.Fatal(err)
	}
	_, line, ok := strings.Cut(string(src), "\t//parity:positional ")
	if !ok {
		t.Fatal("types.go has no //parity:positional directive")
	}
	line, _, _ = strings.Cut(line, "\n")
	fields := strings.Fields(line)
	name, help := fields[0], strings.Join(fields[2:], " ")
	_, section, _ := strings.Cut(typesHelp, "positional arguments:\n")
	section, _, _ = strings.Cut(section, "\n\n")
	if got := strings.Join(strings.Fields(section), " "); got != name+" "+help {
		t.Errorf("--help positional section %q, directive %q", got, name+" "+help)
	}
}
