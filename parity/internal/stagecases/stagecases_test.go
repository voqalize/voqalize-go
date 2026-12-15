package stagecases

import (
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// The committed cases load, cover every topic, and each step has an expect
// recorded from Python.
func TestCommittedCases(t *testing.T) {
	all, err := Load(filepath.Join(repoRoot(t), "parity", "stage", "cases"))
	if err != nil {
		t.Fatal(err)
	}
	covered := map[string]bool{}
	for _, c := range all {
		for _, tp := range c.Topics {
			covered[tp] = true
		}
		for i, s := range c.Steps {
			if s.Key != "advance_ms" && s.Key != "advance_us" && s.Key != "begin_turn" && s.Key != "visitor_spoke" && len(s.Expect.Events) == 0 && len(s.Expect.Log) == 0 {
				t.Errorf("%s step %d (%s): no expect", c.Name, i+1, s.Key)
			}
		}
	}
	for _, tp := range Topics {
		if !covered[tp] {
			t.Errorf("no case covers %s", tp)
		}
	}
}

func TestCompare(t *testing.T) {
	c := Case{Steps: []Step{{Key: "state", Expect: StepResult{Events: []string{"a", "b"}, Log: []string{"INFO x"}}}}}
	if d := Compare(c, Result{Steps: []StepResult{{Events: []string{"a", "b"}, Log: []string{"INFO x"}}}}); len(d) != 0 {
		t.Fatalf("diffs = %v", d)
	}
	d := Compare(c, Result{Steps: []StepResult{{Events: []string{"b", "a"}}}})
	if len(d) != 2 || !strings.Contains(d[0], "events: item 1 of 2/2: want a, got b") || !strings.Contains(d[1], "log:") {
		t.Fatalf("diffs = %v", d)
	}
	if d := Compare(c, Result{}); len(d) != 1 {
		t.Fatalf("diffs = %v", d)
	}
	pin := Result{Steps: []StepResult{{Events: []string{"z"}}}}
	if d := ComparePinned(c, pin)(Result{Steps: []StepResult{{Events: []string{"z"}}}}); len(d) != 0 {
		t.Fatalf("pinned diffs = %v", d)
	}
}

func TestStepStrict(t *testing.T) {
	for in, want := range map[string]string{
		`{"state": true, "running": true}`:          "more than one action",
		`{"note": "x"}`:                             "no action",
		`{"jump": 1}`:                               "unknown step key",
		`{"state": true, "expect": {"frames": []}}`: "unknown field",
	} {
		var s Step
		if err := s.UnmarshalJSON([]byte(in)); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%s: err = %v, want %q", in, err, want)
		}
	}
	if !slices.Contains(StepKeys, "watch") {
		t.Fatal("watch is a step")
	}
}
