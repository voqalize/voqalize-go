package main

import (
	"bytes"
	"context"
	"errors"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/voqalize/voqalize-go/conformance"
)

// fakeSuite replaces the suite for a test and records its arguments.
func fakeSuite(t *testing.T, report *conformance.Report) (*string, *conformance.SuiteOptions) {
	t.Helper()
	var url string
	var opts conformance.SuiteOptions
	old := suite
	suite = func(ctx context.Context, u string, o conformance.SuiteOptions) (*conformance.Report, error) {
		url, opts = u, o
		return report, nil
	}
	t.Cleanup(func() { suite = old })
	return &url, &opts
}

func runCLI(args ...string) (int, string, string) {
	var out, errOut bytes.Buffer
	code := run(args, &out, &errOut)
	return code, out.String(), errOut.String()
}

// The usage errors, worded as Python's argparse words them (its prog is
// "voqalize.conformance"; ours is "voqalize conformance"), exit code 2.
func TestUsageErrors(t *testing.T) {
	cases := []struct {
		args []string
		msg  string
	}{
		{nil, "--brain-url is required (or use --self-test)"},
		{[]string{"--brain-url", "x"}, "pass --private-key to sign a token, or --no-auth"},
		{[]string{"--no", "x"}, "ambiguous option: --no could match --no-auth, --no-reference"},
		{[]string{"--timeout", "abc"}, "argument --timeout: invalid float value: 'abc'"},
		{[]string{"--brain", "x", "--no-a", "extra"}, "unrecognized arguments: extra"},
		{[]string{"--frob"}, "unrecognized arguments: --frob"},
		{[]string{"--brain-url"}, "argument --brain-url: expected one argument"},
		{[]string{"--brain-url", "--no-auth"}, "argument --brain-url: expected one argument"},
		{[]string{"--no-auth=yes"}, "argument --no-auth: ignored explicit argument 'yes'"},
		{[]string{"-brain-url", "x"}, "unrecognized arguments: -brain-url x"},
		// argparse keeps "--" among the unrecognized arguments.
		{[]string{"--brain-url", "x", "--no-auth", "--", "--x"}, "unrecognized arguments: -- --x"},
		{[]string{"a", "--", "b"}, "unrecognized arguments: a -- b"},
		{[]string{"--brain-url", "x", "--"}, "unrecognized arguments: --"},
		{[]string{"--only", "--"}, "argument --only: expected one argument"},
		// -h takes no value.
		{[]string{"-h=x"}, "argument -h/--help: ignored explicit argument 'x'"},
		{[]string{"-h="}, "argument -h/--help: ignored explicit argument ''"},
		{[]string{"-hh=x"}, "argument -h/--help: ignored explicit argument 'x'"},
		{[]string{"-h-x"}, "argument -h/--help: ignored explicit argument '-x'"},
		{[]string{"-hh-"}, "argument -h/--help: ignored explicit argument '-'"},
	}
	for _, c := range cases {
		code, out, errOut := runCLI(append([]string{"conformance"}, c.args...)...)
		want := usage + "voqalize conformance: error: " + c.msg + "\n"
		if code != 2 || out != "" || errOut != want {
			t.Errorf("%v: exit %d, stdout %q, stderr:\n%s\nwant:\n%s", c.args, code, out, errOut, want)
		}
	}
}

func TestHelp(t *testing.T) {
	for _, arg := range []string{"-h", "--help", "--he"} {
		code, out, errOut := runCLI("conformance", "--brain-url", "x", arg)
		if code != 0 || out != help || errOut != "" {
			t.Errorf("%s: exit %d", arg, code)
		}
	}
	// A single-dash cluster starting with -h: argparse runs -h as soon as it
	// reads the cluster, whatever follows, and whatever came before.
	for _, args := range [][]string{{"-hx"}, {"-hh"}, {"-hxyz"}, {"-hx=1"}, {"--bogus", "-hx"}, {"extra", "-h"}, {"-hx", "--bogus"}} {
		code, out, errOut := runCLI(append([]string{"conformance"}, args...)...)
		if code != 0 || out != help || errOut != "" {
			t.Errorf("%v: exit %d stderr %q", args, code, errOut)
		}
	}
}

// --timeout past the largest Duration (1e10 s, inf) is that Duration, not an
// overflow: Python waits unbounded.
func TestTimeoutClamp(t *testing.T) {
	cases := map[float64]time.Duration{
		1e10:         math.MaxInt64,
		math.Inf(1):  math.MaxInt64,
		1e300:        math.MaxInt64,
		9.2e9:        9.2e18,
		2.5:          2500 * time.Millisecond,
		1e-12:        time.Nanosecond,
		0:            time.Nanosecond,
		-1:           time.Nanosecond,
		math.Inf(-1): time.Nanosecond,
		math.NaN():   time.Nanosecond,
	}
	for in, want := range cases {
		if got := secondsToDuration(in); got != want {
			t.Errorf("secondsToDuration(%v) = %v, want %v", in, got, want)
		}
	}
	report := &conformance.Report{}
	for _, arg := range []string{"1e10", "inf", "infinity"} {
		_, opts := fakeSuite(t, report)
		if code, _, _ := runCLI("conformance", "--brain-url", "ws://b", "--no-auth", "--timeout", arg); code != 0 ||
			opts.DefaultTimeout != math.MaxInt64 {
			t.Errorf("--timeout %s: exit %d timeout %v", arg, code, opts.DefaultTimeout)
		}
	}
}

// A run that stops (a driver's reader died): Python's run_suite raises, so
// no report and exit 1; we print one error line instead of a traceback.
func TestRunStopped(t *testing.T) {
	old := suite
	t.Cleanup(func() { suite = old })
	suite = func(context.Context, string, conformance.SuiteOptions) (*conformance.Report, error) {
		return nil, errors.New("conformance run stopped: the driver's reader stopped: boom")
	}
	for _, args := range [][]string{
		{"conformance", "--brain-url", "ws://b", "--no-auth"},
		{"conformance", "--self-test"},
	} {
		code, out, errOut := runCLI(args...)
		if code != 1 || out != "" || errOut != "voqalize conformance: error: conformance run stopped: the driver's reader stopped: boom\n" {
			t.Fatalf("%v: exit %d stdout %q stderr %q", args, code, out, errOut)
		}
	}
}

func TestFlagsReachTheSuite(t *testing.T) {
	report := &conformance.Report{Results: []conformance.ScenarioResult{{Name: "greeting", Passed: true}}}
	url, opts := fakeSuite(t, report)
	key := filepath.Join(t.TempDir(), "k.pem")
	if err := os.WriteFile(key, []byte("PEM"), 0o600); err != nil {
		t.Fatal(err)
	}
	code, out, _ := runCLI("conformance", "--brain=ws://b:1", "--priv", key, "--only", "greeting,,x", "--timeout", " 2.5 ", "--ref")
	if code != 0 || out != report.Summary()+"\n" {
		t.Fatalf("exit %d out %q", code, out)
	}
	if *url != "ws://b:1" || string(opts.PrivateKeyPEM) != "PEM" || opts.NoAuth ||
		strings.Join(opts.Only, "|") != "greeting||x" || opts.DefaultTimeout != 2500*time.Millisecond ||
		opts.IncludeReference == nil || !*opts.IncludeReference {
		t.Fatalf("opts %+v", *opts)
	}

	_, opts = fakeSuite(t, report)
	runCLI("conformance", "--brain-url", "ws://b", "--no-auth", "--no-reference", "--only", "")
	if !opts.NoAuth || opts.Only != nil || opts.IncludeReference == nil || *opts.IncludeReference || opts.PrivateKeyPEM != nil ||
		opts.DefaultTimeout != 5*time.Second {
		t.Fatalf("opts %+v", *opts)
	}

	// Neither override: nil, the probe decides. A zero timeout is the
	// smallest positive one (Go's zero Duration is "the default").
	_, opts = fakeSuite(t, report)
	runCLI("conformance", "--brain-url", "ws://b", "--no-auth", "--timeout", "0")
	if opts.IncludeReference != nil || opts.DefaultTimeout != time.Nanosecond {
		t.Fatalf("opts %+v", *opts)
	}
}

func TestExitCodes(t *testing.T) {
	failed := &conformance.Report{Results: []conformance.ScenarioResult{
		{Name: "greeting", Passed: false, Error: "ConformanceError: x"},
		{Name: "barge_in", Skipped: true, SkipReason: "r"},
	}}
	fakeSuite(t, failed)
	if code, out, _ := runCLI("conformance", "--brain-url", "ws://b", "--no-auth"); code != 1 || out != failed.Summary()+"\n" {
		t.Fatalf("exit %d", code)
	}
	skippedOnly := &conformance.Report{Results: []conformance.ScenarioResult{{Name: "barge_in", Skipped: true, SkipReason: "r"}}}
	fakeSuite(t, skippedOnly)
	if code, _, _ := runCLI("conformance", "--brain-url", "ws://b", "--no-auth"); code != 0 {
		t.Fatalf("skips failed the run: exit %d", code)
	}
	// An unreadable key file: Python dies with a FileNotFoundError traceback,
	// exit 1; we print one line.
	if code, out, errOut := runCLI("conformance", "--brain-url", "ws://b", "--private-key", "/nonexistent/key.pem"); code != 1 || out != "" ||
		errOut != "voqalize conformance: error: open /nonexistent/key.pem: no such file or directory\n" {
		t.Fatalf("exit %d stderr %q", code, errOut)
	}
	if code, _, _ := runCLI(); code != 2 {
		t.Fatalf("no command: exit %d", code)
	}
	if code, _, _ := runCLI("nope"); code != 2 {
		t.Fatalf("unknown command: exit %d", code)
	}
}

// TestUsageErrorsMatchPython runs the Python kit's CLI on the same bad
// arguments (PARITY_PYTHON) and compares exit code and error line.
func TestUsageErrorsMatchPython(t *testing.T) {
	py := os.Getenv("PARITY_PYTHON")
	if py == "" {
		t.Skip("PARITY_PYTHON not set: not running the Python CLI")
	}
	if py == "1" {
		root, _ := filepath.Abs(filepath.Join("..", ".."))
		py = filepath.Join(root, "parity", ".venv", "bin", "python")
	}
	for _, args := range [][]string{
		{}, {"--brain-url", "x"}, {"--no", "x"}, {"--timeout", "abc"}, {"--brain", "x", "--no-a", "extra"},
		{"--frob"}, {"--brain-url"}, {"--no-auth=yes"}, {"--help"},
		{"-hx"}, {"-hh"}, {"--bogus", "-hx"}, {"-h=x"}, {"-h="}, {"-hh=x"}, {"-h-x"}, {"-hx=1"},
		{"--brain-url", "x", "--no-auth", "--", "--x"}, {"a", "--", "b"}, {"--brain-url", "x", "--"},
	} {
		cmd := exec.Command(py, append([]string{"-I", "-m", "voqalize.conformance"}, args...)...)
		var pyOut, pyErr bytes.Buffer
		cmd.Stdout, cmd.Stderr = &pyOut, &pyErr
		_ = cmd.Run()
		pyCode := cmd.ProcessState.ExitCode()
		code, out, errOut := runCLI(append([]string{"conformance"}, args...)...)
		rename := func(s string) string { return strings.ReplaceAll(s, "voqalize.conformance", "voqalize conformance") }
		if code != pyCode {
			t.Errorf("%v: exit %d, Python %d", args, code, pyCode)
		}
		if lastLine(errOut) != rename(lastLine(pyErr.String())) {
			t.Errorf("%v: %q, Python %q", args, lastLine(errOut), lastLine(pyErr.String()))
		}
		if code == 0 && !strings.HasPrefix(out, "usage: voqalize conformance [-h]") {
			t.Errorf("%v: help %q", args, out)
		}
	}
}

func lastLine(s string) string {
	lines := strings.Split(strings.TrimRight(s, "\n"), "\n")
	return lines[len(lines)-1]
}

func TestRootIsArgparses(t *testing.T) {
	for _, h := range []string{"-h", "--help", "--he", "-hx", "-hh"} {
		if code, out, errOut := runCLI(h, "types"); code != 0 || out != rootHelp || errOut != "" {
			t.Errorf("%s: exit %d, stdout %q, stderr %q", h, code, out, errOut)
		}
	}
	for _, tc := range []struct {
		args []string
		msg  string
	}{
		{nil, "the following arguments are required: command"},
		{[]string{"--bogus"}, "the following arguments are required: command"},
		{[]string{"nope"}, "argument command: invalid choice: 'nope' (choose from 'types', 'stage', 'conformance')"},
		{[]string{"--", "types"}, "argument command: invalid choice: '--' (choose from 'types', 'stage', 'conformance')"},
		{[]string{"-h=x"}, "argument -h/--help: ignored explicit argument 'x'"},
		{[]string{"--help="}, "argument -h/--help: ignored explicit argument ''"},
		{[]string{"--bogus", "-x", "types", "pkg", "--y", "extra"}, "unrecognized arguments: --bogus -x --y extra"},
		{[]string{"--bogus", "conformance", "--self-test"}, "unrecognized arguments: --bogus"},
	} {
		code, out, errOut := runCLI(tc.args...)
		if want := rootUsage + "voqalize: error: " + tc.msg + "\n"; code != 2 || out != "" || errOut != want {
			t.Errorf("%q: exit %d, stdout %q, stderr %q, want %q", tc.args, code, out, errOut, want)
		}
	}
}

// TestRootAndTypesUsageMatchPython runs Python's `voqalize` (PARITY_PYTHON)
// on the same arguments and compares the exit code, whose usage heads the
// error (the root's or the types command's) and the error line. The
// commands differ (Python has stage, Go conformance), so no case names an
// invalid command.
func TestRootAndTypesUsageMatchPython(t *testing.T) {
	py := os.Getenv("PARITY_PYTHON")
	if py == "" {
		t.Skip("PARITY_PYTHON not set: not running the Python CLI")
	}
	if py == "1" || !filepath.IsAbs(py) {
		root, _ := filepath.Abs(filepath.Join("..", ".."))
		if py == "1" {
			py = filepath.Join("parity", ".venv", "bin", "python")
		}
		py = filepath.Join(root, py)
	}
	usageOf := func(s string) string {
		head, _, _ := strings.Cut(s, " [-h]")
		return head
	}
	for _, args := range [][]string{
		{}, {"--bogus"}, {"-h=x"}, {"--help="}, {"--he=1"},
		{"--bogus", "-x", "types", "a", "--y", "extra"},
		{"types", "a", "b", "--x", "c"}, {"types", "--x", "a", "b"}, {"types", "-x", "a"},
		{"types", "--union-name", "X", "--", "a", "b"},
		{"types", "-o"}, {"types", "--ou"}, {"types", "--union-name"}, {"types", "--help=1"}, {"types", "--he="},
		{"types", "-h=x"}, {"types", "-hh=x"},
		{"types", "--scene", "s"}, {"types", "--scene"}, {"types", "--sc", "nofile", "x", "-o", "y"},
		{"stage"}, {"stage", "x"}, {"stage", "--", "gen"}, {"stage", "--he=x"}, {"stage", "gen"}, {"stage", "-y", "gen"},
		{"stage", "gen", "s", "--j"}, {"stage", "gen", "--ts", "--", "s"}, {"stage", "gen", "--help=x"},
		{"stage", "gen", "a", "b"}, {"--x", "stage", "-y", "gen", "nofile", "--zz"}, {"stage", "gen", "-ts", "x", "s"},
		{"stage", "gen", "s", "--", "x"}, {"stage", "gen", "--", "--", "x"}, {"stage", "gen", "nofile", "--ts", "x"},
		{"stage", "gen", "--", "--ts"}, {"stage", "check"}, {"stage", "check", "--budget", "x", "s"},
		{"stage", "check", "--strict=1", "s"}, {"stage", "check", "a", "--budget"}, {"stage", "check", "s", "s", "--strict", "s"},
		{"stage", "check", "--bu=1_0", "nofile", "--", "--", "b"},
	} {
		cmd := exec.Command(py, append([]string{"-I", "-m", "voqalize.sdk.cli"}, args...)...)
		var pyErr bytes.Buffer
		cmd.Stderr = &pyErr
		_ = cmd.Run()
		pyCode := cmd.ProcessState.ExitCode()
		code, _, errOut := runCLI(args...)
		if code != pyCode {
			t.Errorf("%q: exit %d, Python %d", args, code, pyCode)
		}
		if usageOf(errOut) != usageOf(pyErr.String()) {
			t.Errorf("%q: usage %q, Python %q", args, usageOf(errOut), usageOf(pyErr.String()))
		}
		if lastLine(errOut) != lastLine(pyErr.String()) {
			t.Errorf("%q: %q, Python %q", args, lastLine(errOut), lastLine(pyErr.String()))
		}
	}
}

// --fail-on-skip (Go only): a skipped scenario fails the run, with one line
// on stderr naming the skipped scenarios after the report.
func TestFailOnSkip(t *testing.T) {
	skipped := &conformance.Report{Results: []conformance.ScenarioResult{
		{Name: "greeting", Passed: true},
		{Name: "barge_in", Skipped: true, SkipReason: "r"},
		{Name: "reject_bad_token", Skipped: true, SkipReason: "a"},
	}}
	_, opts := fakeSuite(t, skipped)
	code, out, errOut := runCLI("conformance", "--brain-url", "ws://b", "--no-auth", "--fail-on-skip")
	if code != 1 || out != skipped.Summary()+"\n" || !opts.FailOnSkip ||
		errOut != "voqalize conformance: --fail-on-skip: 2 scenario(s) skipped: barge_in, reject_bad_token\n" {
		t.Fatalf("exit %d stdout %q stderr %q opts %+v", code, out, errOut, *opts)
	}
	// Without the flag the same report passes; a prefix works.
	_, opts = fakeSuite(t, skipped)
	if code, _, errOut := runCLI("conformance", "--brain-url", "ws://b", "--no-auth"); code != 0 || errOut != "" || opts.FailOnSkip {
		t.Fatalf("without the flag: exit %d stderr %q", code, errOut)
	}
	passed := &conformance.Report{Results: []conformance.ScenarioResult{{Name: "greeting", Passed: true}}}
	_, opts = fakeSuite(t, passed)
	if code, _, errOut := runCLI("conformance", "--brain-url", "ws://b", "--no-auth", "--fail"); code != 0 || errOut != "" || !opts.FailOnSkip {
		t.Fatalf("nothing skipped: exit %d stderr %q", code, errOut)
	}
	// A failure is a failure first: no extra line.
	failed := &conformance.Report{Results: []conformance.ScenarioResult{
		{Name: "greeting", Error: "ConformanceError: x"}, {Name: "barge_in", Skipped: true, SkipReason: "r"},
	}}
	fakeSuite(t, failed)
	if code, _, errOut := runCLI("conformance", "--brain-url", "ws://b", "--no-auth", "--fail-on-skip"); code != 1 || errOut != "" {
		t.Fatalf("failed run: exit %d stderr %q", code, errOut)
	}
	// It reaches the self-test's suite too.
	_, opts = fakeSuite(t, passed)
	if code, _, _ := runCLI("conformance", "--self-test", "--fail-on-skip"); code != 0 || !opts.FailOnSkip {
		t.Fatalf("self-test: exit %d opts %+v", code, *opts)
	}
	// A bool flag takes no value, as argparse's store_true.
	if code, _, errOut := runCLI("conformance", "--fail-on-skip=yes"); code != 2 ||
		!strings.Contains(errOut, "argument --fail-on-skip: ignored explicit argument 'yes'") {
		t.Fatalf("explicit value: exit %d stderr %q", code, errOut)
	}
	if code, out, _ := runCLI("conformance", "-h"); code != 0 ||
		!strings.Contains(out, "[--self-test] [--fail-on-skip]\n") ||
		!strings.Contains(out, "  --fail-on-skip        exit 1 when a scenario is skipped\n") {
		t.Fatalf("help: %q", out)
	}
}
