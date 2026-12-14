package conformance

import (
	"context"
	"os"
	"os/exec"
	"strings"
	"testing"
)

// failOnSkipEnv runs TestFailOnSkipHelper for real (in a child go test
// process), with FailOnSkip "1" or "0".
const failOnSkipEnv = "VOQALIZE_TEST_FAIL_ON_SKIP_HELPER"

// TestFailOnSkipHelper is Run's subtests over a two-scenario catalog, one
// skipped (it needs the grammar, which is off). It does nothing unless
// TestFailOnSkip starts it.
func TestFailOnSkipHelper(t *testing.T) {
	mode := os.Getenv(failOnSkipEnv)
	if mode == "" {
		t.Skip("run by TestFailOnSkip")
	}
	off := false
	catalog := []Scenario{
		{Name: "wire", Run: func(context.Context, *ScenarioContext) error { return nil }},
		{Name: "deep", RequiresReference: true, Run: func(context.Context, *ScenarioContext) error { return nil }},
	}
	hooks := suiteHooks{catalog: catalog, newContext: func() *ScenarioContext { return NewScenarioContext("ws://x", nil) }}
	opts := SuiteOptions{IncludeReference: &off, FailOnSkip: mode == "1"}
	report, err := runSuite(t.Context(), "ws://x", opts, hooks, subtests(t, opts.FailOnSkip))
	if err != nil {
		t.Fatal(err)
	}
	// The report is the same either way.
	if report.Skipped() != 1 || report.Passed() != 1 || !report.OK() {
		t.Fatalf("report %+v", report)
	}
}

// With FailOnSkip a skipped scenario fails its subtest (and so the test);
// without, it is skipped and the test passes.
func TestFailOnSkip(t *testing.T) {
	if os.Getenv(failOnSkipEnv) != "" {
		t.Skip("in the helper process")
	}
	run := func(mode string) (string, error) {
		cmd := exec.Command(os.Args[0], "-test.run", "^TestFailOnSkipHelper$", "-test.v", "-test.count=1")
		cmd.Env = append(os.Environ(), failOnSkipEnv+"="+mode)
		out, err := cmd.CombinedOutput()
		return string(out), err
	}
	out, err := run("1")
	if err == nil || !strings.Contains(out, "--- FAIL: TestFailOnSkipHelper/deep") ||
		!strings.Contains(out, "skipped ("+grammarOffReason+"), and FailOnSkip is set") ||
		!strings.Contains(out, "--- PASS: TestFailOnSkipHelper/wire") {
		t.Fatalf("FailOnSkip: err %v\n%s", err, out)
	}
	out, err = run("0")
	if err != nil || !strings.Contains(out, "--- SKIP: TestFailOnSkipHelper/deep") {
		t.Fatalf("without FailOnSkip: err %v\n%s", err, out)
	}
}
