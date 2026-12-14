package main

import (
	"bytes"
	"context"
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
	suite = func(ctx context.Context, u string, o conformance.SuiteOptions) *conformance.Report {
		url, opts = u, o
		return report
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
	// An unreadable key file: Python dies with a traceback, exit 1.
	if code, _, errOut := runCLI("conformance", "--brain-url", "ws://b", "--private-key", "/nonexistent/key.pem"); code != 1 || errOut == "" {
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
