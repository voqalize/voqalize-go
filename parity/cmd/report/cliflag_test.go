package main

import (
	"strings"
	"testing"
)

// The normalisation table of parity/CONTRACT.md, "CLI", both sides.
func TestNormCLIFlag(t *testing.T) {
	py := []struct{ sig, want, names string }{
		{"names=--brain-url", "str", "brain-url"},
		{"names=--x default=None", "str", "x"},
		{"names=--x default=''", "str", "x"},
		{"names=--event-union-name default='AppEvent'", `str = "AppEvent"`, "event-union-name"},
		{`names=--x default="it's"`, `str = "it's"`, "x"},
		{`names=--x default='say "hi"'`, `str = "say \"hi\""`, "x"},
		{"names=--x type=str metavar=FILE", "str", "x"},
		{"action=storetrue names=--no-auth nargs=0", "bool", "no-auth"},
		{"action=storetrue names=--x nargs=0 default=True", "bool = true", "x"},
		{"action=storefalse names=--x nargs=0", "bool = true", "x"},
		{"names=--timeout type=float default=5.0", "float = 5.0", "timeout"},
		{"names=--x type=float default=5", "float = 5.0", "x"},
		{"names=--x type=float default=0.25", "float = 0.25", "x"},
		{"names=--budget type=int default=800", "int = 800", "budget"},
		{"names=--x type=int default=0", "int = 0", "x"},
		{"names=--x type=int", "int = None", "x"},
		{"names=-o,--out", "str", "o,out"},
		{"", "positional nargs=1", ""},
		{"nargs=?", "positional nargs=?", ""},
		{"metavar=FILE nargs=+ type=str default=None", "positional nargs=+", ""},
	}
	for _, tc := range py {
		f, err := normPythonFlag(tc.sig)
		if err != nil {
			t.Errorf("python %q: %v", tc.sig, err)
			continue
		}
		if f.String() != tc.want || strings.Join(f.Names, ",") != tc.names {
			t.Errorf("python %q = %s names %v, want %s names %s", tc.sig, f, f.Names, tc.want, tc.names)
		}
	}
	gosigs := []struct{ sig, want, names string }{
		{`names=--brain-url type=string default=""`, "str", "brain-url"},
		{`names=--x type=string default="AppEvent"`, `str = "AppEvent"`, "x"},
		{`names=--no-auth type=bool default=false`, "bool", "no-auth"},
		{`names=--x type=bool default=true`, "bool = true", "x"},
		{`names=--timeout type=float64 default=5.0`, "float = 5.0", "timeout"},
		{`names=--x type=float64 default=5`, "float = 5.0", "x"},
		{`names=--x type=int default=800`, "int = 800", "x"},
		{`names=--x type=int64 default=-3`, "int = -3", "x"},
		{`names=--x type=uint default=3`, "uint = 3", "x"},
		{`names=--x type=uint64 default=3`, "uint = 3", "x"},
		{`names=--x type=time.Duration default=0`, "duration = 0", "x"},
		{`names=-o,--out type=string default=""`, "str", "o,out"},
		{``, "positional nargs=1", ""},
		{`nargs=?`, "positional nargs=?", ""},
		{`nargs=2`, "positional nargs=2", ""},
	}
	for _, tc := range gosigs {
		f, err := normGoFlag(tc.sig)
		if err != nil {
			t.Errorf("go %q: %v", tc.sig, err)
			continue
		}
		if f.String() != tc.want || strings.Join(f.Names, ",") != tc.names {
			t.Errorf("go %q = %s names %v, want %s names %s", tc.sig, f, f.Names, tc.want, tc.names)
		}
	}
}

// Python flags a Go `flag` flag cannot express do not normalise.
func TestNormPythonFlagRejects(t *testing.T) {
	for _, sig := range []string{
		"type=int",                           // a positional of a type the directive cannot say
		"nargs=? default='x'",                // a positional with a default
		"nargs=? choices=a,b",                // a positional with choices
		"nargs=1",                            // argparse's list of one
		"nargs=...",                          // REMAINDER
		"names=--x nargs=?",                  // optional value
		"names=--x choices=a,b",              // choices
		"names=--x required",                 // required
		"action=count names=-v nargs=0",      // count
		"action=append names=--x",            // append
		"action=storetrue names=--x nargs=1", // odd nargs
		"names=--x type=Path",                // a type Go has no flag for
		"names=--x type=int default='a'",     // default not of the type
	} {
		if f, err := normPythonFlag(sig); err == nil {
			t.Errorf("normPythonFlag(%q) = %s, want an error", sig, f)
		}
	}
	for _, sig := range []string{
		`names=--x type=complex128 default=0`,
		`names=--x type=string`,
		`names=--x type=string default=bare`,
		`type=string default=""`,
		`nargs=?x=1`,
	} {
		if f, err := normGoFlag(sig); err == nil {
			t.Errorf("normGoFlag(%q) = %s, want an error", sig, f)
		}
	}
}

func TestCompareCLIFlag(t *testing.T) {
	cases := []struct{ py, go_, want string }{
		{"names=--timeout type=float default=5.0", "names=--timeout type=float64 default=5.0", ""},
		{"names=--brain-url", `names=--brain-url type=string default=""`, ""},
		{"action=storetrue names=--no-auth nargs=0", "names=--no-auth type=bool default=false", ""},
		{"names=--timeout type=float default=5.0", "names=--timeout type=float64 default=10.0", "type/default: python float = 5.0, go float = 10.0"},
		{"names=--timeout type=float default=5.0", "names=--timeout type=time.Duration default=5", "type/default: python float = 5.0, go duration = 5"},
		{"names=--x type=int", "names=--x type=int default=0", "type/default: python int = None, go int = 0"},
		{"action=storetrue names=--x nargs=0", `names=--x type=string default=""`, "type/default: python bool, go str"},
		{"names=-o,--out", `names=--out type=string default=""`, "names: python o,out, go out"},
		{"names=--x choices=a,b", `names=--x type=string default=""`, `python signature "names=--x choices=a,b": choices has no Go flag equivalent`},
		{"nargs=?", "nargs=?", ""},
		{"", "", ""},
		{"nargs=?", "", "python positional nargs=?, go positional nargs=1"},
		{"nargs=?", `names=--x type=string default=""`, "python positional nargs=?, go flag x str"},
		{"names=--x", "nargs=?", "python flag x str, go positional nargs=?"},
	}
	for _, tc := range cases {
		if got := compareCLIFlag(tc.py, tc.go_); got != tc.want {
			t.Errorf("compareCLIFlag(%q, %q) = %q, want %q", tc.py, tc.go_, got, tc.want)
		}
	}
}

// In the report: a same cli_flag whose type or default differ is an error;
// differs is not checked.
func TestReportCLIFlagRule(t *testing.T) {
	setup := func(goSig, status string) *Result {
		in := loadClean(t)
		in.Python.Items = sortItems(append(in.Python.Items,
			SurfaceItem{ID: "cli:tool", Kind: "cli_command"},
			SurfaceItem{ID: "cli:tool --timeout", Kind: "cli_flag", Parent: ptr("cli:tool"), Signature: "names=--timeout type=float default=5.0"}))
		in.Go.Items = sortItems(append(in.Go.Items,
			SurfaceItem{ID: "cli:voqalize tool", Kind: "cli_command"},
			SurfaceItem{ID: "cli:voqalize tool --timeout", Kind: "cli_flag", Parent: ptr("cli:voqalize tool"), Signature: goSig}))
		in.Map.Items["cli:tool"] = Entry{Status: StatusDiffers, Go: "cli:voqalize tool", Reason: "one binary in Go"}
		e := Entry{Status: status, Go: "cli:voqalize tool --timeout"}
		if status == StatusDiffers {
			e.Reason = "the default is ten seconds"
		}
		in.Map.Items["cli:tool --timeout"] = e
		return analyze(in)
	}
	if r := setup("names=--timeout type=float64 default=5.0", StatusSame); !r.OK() {
		t.Errorf("equal flag: %s", problemsText(r))
	}
	r := setup("names=--timeout type=float64 default=10.0", StatusSame)
	if got := classes(r); len(got) != 1 || len(got[ClassCLIFlag]) != 1 || got[ClassCLIFlag][0] != "cli:tool --timeout" {
		t.Errorf("differing default marked same: %v", got)
	}
	if !strings.Contains(problemsText(r), "python float = 5.0, go float = 10.0") {
		t.Errorf("message: %s", problemsText(r))
	}
	if r := setup("names=--timeout type=float64 default=10.0", StatusDiffers); !r.OK() {
		t.Errorf("differs is not checked: %s", problemsText(r))
	}
}
