package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// The CLI fixture lists every command and flag form the contract allows.
func TestCLIFixture(t *testing.T) {
	items, err := listCLI(filepath.Join("testdata", "cli"))
	if err != nil {
		t.Fatal(err)
	}
	type row struct{ id, kind, parent, sig, value string }
	want := []row{
		{"cli:voqalize", "cli_command", "", "", "Command voqalize is a CLI fixture."},
		{"cli:voqalize --verbose", "cli_flag", "cli:voqalize", "names=--verbose type=bool default=false", "say more"},
		{"cli:voqalize stage", "cli_command", "cli:voqalize", "", ""}, // implied
		{"cli:voqalize stage check", "cli_command", "cli:voqalize stage", "", "check validates specs."},
		{"cli:voqalize stage check --budget", "cli_flag", "cli:voqalize stage check", "names=--budget type=int default=800", "tokens the cue lines may take (default 800)"},
		{"cli:voqalize stage check --count", "cli_flag", "cli:voqalize stage check", "names=--count type=uint default=16", "a count"},
		{"cli:voqalize stage check --name", "cli_flag", "cli:voqalize stage check", `names=--name type=string default="Ui\"Action"`, "union name"},
		{"cli:voqalize stage check --offset", "cli_flag", "cli:voqalize stage check", "names=--offset type=int64 default=-3", "an offset"},
		{"cli:voqalize stage check --out", "cli_flag", "cli:voqalize stage check", `names=-o,--out type=string default=""`, "file to write; stdout when omitted."},
		{"cli:voqalize stage check --ratio", "cli_flag", "cli:voqalize stage check", "names=--ratio type=float64 default=2.0", "a ratio"},
		{"cli:voqalize stage check --strict", "cli_flag", "cli:voqalize stage check", "names=--strict type=bool default=true", "fail on a warning too"},
		{"cli:voqalize stage check --wait", "cli_flag", "cli:voqalize stage check", "names=--wait type=time.Duration default=0", "how long"},
		{"cli:voqalize stage check <extra>", "cli_flag", "cli:voqalize stage check", "nargs=2", "two more"},
		{"cli:voqalize stage check <spec>", "cli_flag", "cli:voqalize stage check", "nargs=+", "path to a Stage Spec (JSON)."},
		{"cli:voqalize types", "cli_command", "cli:voqalize", "", ""},
		{"cli:voqalize types --union-name", "cli_flag", "cli:voqalize types", `names=--union-name type=string default="UiAction"`, "name of the action union"},
		{"cli:voqalize types <module>", "cli_flag", "cli:voqalize types", "", "the module"},
	}
	var got []row
	for _, it := range items {
		p := ""
		if it.Parent != nil {
			p = *it.Parent
		}
		got = append(got, row{it.ID, it.Kind, p, it.Signature, it.Value})
	}
	if len(got) != len(want) {
		t.Fatalf("got %d items, want %d:\n%v", len(got), len(want), got)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Errorf("item %d:\n got  %+v\n want %+v", i, got[i], want[i])
		}
	}
}

// No cmd/voqalize: no CLI items.
func TestCLIAbsent(t *testing.T) {
	items, err := listCLI(t.TempDir())
	if err != nil || len(items) != 0 {
		t.Fatalf("items %v, err %v", items, err)
	}
}

// Every flag gosurface cannot read fails the run, naming it.
func TestCLIUnreadableFlags(t *testing.T) {
	cases := []struct{ name, body, want string }{
		{"Var", `fs.Var(nil, "x", "usage")`, "fs.Var: type and default cannot be read"},
		{"Func", `fs.Func("x", "usage", nil)`, "fs.Func: type and default cannot be read"},
		{"BoolFunc", `fs.BoolFunc("x", "usage", nil)`, "fs.BoolFunc"},
		{"TextVar", `fs.TextVar(nil, "x", nil, "usage")`, "fs.TextVar"},
		{"global flag", `flag.String("x", "", "usage")`, "flag.String defines a flag on flag.CommandLine"},
		{"CommandLine", `_ = flag.CommandLine`, "flag.CommandLine is not read"},
		{"non-literal default", `fs.Int("x", def, "usage")`, "name, default and usage must be literals"},
		{"constant default", `fs.Duration("x", 5*time.Second, "usage")`, "must be literals"},
		{"non-literal name", `fs.Bool(name, false, "usage")`, "must be literals"},
		{"non-literal usage", `fs.Bool("x", false, help)`, "must be literals"},
		{"float literal for int", `fs.Int("x", 1.5, "usage")`, "must be literals"},
		{"other receiver", `var p *flag.FlagSet = fs; p.String("y", "", "usage")`, "p.String(...): the receiver is not a flag.NewFlagSet variable"},
		{"non-literal command", `_ = flag.NewFlagSet(name, flag.ExitOnError)`, "needs a string-literal command name"},
		{"foreign command", `_ = flag.NewFlagSet("other", flag.ExitOnError)`, `name "other" must be "voqalize"`},
		{"two FlagSets", `gs := flag.NewFlagSet("voqalize sub", flag.ExitOnError); gs.Bool("y", false, "u")`, `command "voqalize sub" has two FlagSets`},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			dir := writeCLI(t, tc.body)
			_, err := listCLI(dir)
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("err = %v, want it to contain %q", err, tc.want)
			}
			if !strings.Contains(err.Error(), "cmd/voqalize/main.go:") {
				t.Errorf("err does not name the file: %v", err)
			}
		})
	}
}

// A positional directive that is malformed or not directly above a
// NewFlagSet call fails the run.
func TestCLIPositionalErrors(t *testing.T) {
	for _, tc := range []struct{ name, src, want string }{
		{"not above a FlagSet", "fs := flag.NewFlagSet(\"voqalize sub\", flag.ExitOnError)\n\t//parity:positional x ? help\n\t_ = fs", "is not in the comment directly above a flag.NewFlagSet call"},
		{"blank line between", "//parity:positional x ? help\n\n\tfs := flag.NewFlagSet(\"voqalize sub\", flag.ExitOnError)\n\t_ = fs", "not in the comment directly above"},
		{"spaced", "// parity:positional x ? help\n\tfs := flag.NewFlagSet(\"voqalize sub\", flag.ExitOnError)\n\t_ = fs", "write //parity:positional <name> <nargs> <help>"},
		{"no help", "//parity:positional x ?\n\tfs := flag.NewFlagSet(\"voqalize sub\", flag.ExitOnError)\n\t_ = fs", "write //parity:positional"},
		{"bad nargs", "//parity:positional x 0 help\n\tfs := flag.NewFlagSet(\"voqalize sub\", flag.ExitOnError)\n\t_ = fs", `nargs "0" is not`},
		{"bad name", "//parity:positional <x> ? help\n\tfs := flag.NewFlagSet(\"voqalize sub\", flag.ExitOnError)\n\t_ = fs", `name "<x>" is not valid`},
		{"twice", "//parity:positional x ? help\n\t//parity:positional x * help\n\tfs := flag.NewFlagSet(\"voqalize sub\", flag.ExitOnError)\n\t_ = fs", "positional <x> of \"voqalize sub\" declared twice"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			cdir := filepath.Join(dir, "cmd", "voqalize")
			if err := os.MkdirAll(cdir, 0o755); err != nil {
				t.Fatal(err)
			}
			src := "package main\n\nimport \"flag\"\n\nfunc sub() {\n\t" + tc.src + "\n}\n"
			if err := os.WriteFile(filepath.Join(cdir, "main.go"), []byte(src), 0o644); err != nil {
				t.Fatal(err)
			}
			_, err := listCLI(dir)
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("err = %v, want it to contain %q", err, tc.want)
			}
		})
	}
}

func TestCLIDuplicateAndAliasErrors(t *testing.T) {
	for _, tc := range []struct{ name, body, want string }{
		{"duplicate", `fs.Bool("x", false, "u"); fs.Bool("x", false, "u")`, "flag --x of \"voqalize sub\" declared twice"},
		{"alias mismatch", `var v string; fs.StringVar(&v, "o", "a", "u"); fs.StringVar(&v, "out", "b", "u")`, "is an alias of --o"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, err := listCLI(writeCLI(t, tc.body))
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("err = %v, want it to contain %q", err, tc.want)
			}
		})
	}
}

// writeCLI writes a cmd/voqalize whose sub function holds body after
// fs := flag.NewFlagSet("voqalize sub", ...), and returns the module dir.
func writeCLI(t *testing.T, body string) string {
	t.Helper()
	dir := t.TempDir()
	cdir := filepath.Join(dir, "cmd", "voqalize")
	if err := os.MkdirAll(cdir, 0o755); err != nil {
		t.Fatal(err)
	}
	src := `package main

import (
	"flag"
	"time"
)

var def, name, help = 1, "n", "h"

func sub() {
	fs := flag.NewFlagSet("voqalize sub", flag.ExitOnError)
	_ = time.Second
	` + body + `
}
`
	if err := os.WriteFile(filepath.Join(cdir, "main.go"), []byte(src), 0o644); err != nil {
		t.Fatal(err)
	}
	return dir
}
