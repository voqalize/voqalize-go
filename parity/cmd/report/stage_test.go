package main

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// The clean fixture's layer 3s: one case the same, one accepted difference
// (pinned), one pending.
func TestStageClean(t *testing.T) {
	r := analyze(loadClean(t))
	if !r.OK() {
		t.Fatalf("errors: %v", r.Problems)
	}
	if got := r.StageCounts; got[CaseSame] != 1 || got[CaseExempt] != 1 || got[CasePending] != 1 {
		t.Fatalf("counts = %v", got)
	}
	if len(r.StageNotes) != 1 || !strings.Contains(r.StageNotes[0], "`key_order`: Go writes the args sorted") {
		t.Fatalf("notes = %v", r.StageNotes)
	}
}

func stageResult(m map[string]any, name string) map[string]any {
	for _, c := range m["cases"].([]any) {
		if c.(map[string]any)["name"] == name {
			return c.(map[string]any)
		}
	}
	return nil
}

func firstEvents(c map[string]any) []any {
	return c["steps"].([]any)[0].(map[string]any)["events"].([]any)
}

func TestStageErrors(t *testing.T) {
	for _, tc := range []struct {
		name  string
		edit  func(t *testing.T, dir string, p Paths)
		class string
		id    string
	}{
		{"go differs", func(t *testing.T, _ string, p Paths) {
			editJSON(t, p.StageGo, func(m map[string]any) {
				c := stageResult(m, "all_topics")
				firstEvents(c)[0] = `return "c2"`
			})
		}, ClassStageDiffers, "all_topics"},
		{"go log differs", func(t *testing.T, _ string, p Paths) {
			editJSON(t, p.StageGo, func(m map[string]any) {
				c := stageResult(m, "all_topics")
				c["steps"].([]any)[0].(map[string]any)["log"] = []any{}
			})
		}, ClassStageDiffers, "all_topics"},
		{"python fails", func(t *testing.T, _ string, p Paths) {
			editJSON(t, p.StagePython, func(m map[string]any) {
				firstEvents(stageResult(m, "later"))[0] = "return null"
			})
		}, ClassStagePythonFails, "later"},
		{"go missing, not pending", func(t *testing.T, _ string, p Paths) {
			editJSON(t, p.StageGo, func(m map[string]any) { delete(m, "pending") })
		}, ClassStageMissing, "later"},
		{"python missing", func(t *testing.T, _ string, p Paths) {
			editJSON(t, p.StagePython, func(m map[string]any) {
				m["cases"] = slices.DeleteFunc(m["cases"].([]any), func(c any) bool { return c.(map[string]any)["name"] == "later" })
			})
		}, ClassStageMissing, "later"},
		{"stale result", func(t *testing.T, _ string, p Paths) {
			editJSON(t, p.StageGo, func(m map[string]any) {
				m["pending"] = append(m["pending"].([]any), map[string]any{"name": "gone", "why": "x"})
			})
		}, ClassStageStale, "gone"},
		{"pin missing", func(t *testing.T, dir string, p Paths) {
			os.Remove(filepath.Join(p.Stage, "go_differs", "key_order.json"))
		}, ClassStagePinMissing, "key_order"},
		{"pin differs", func(t *testing.T, _ string, p Paths) {
			editJSON(t, p.StageGo, func(m map[string]any) {
				firstEvents(stageResult(m, "key_order"))[0] = `return {"a": 3, "b": 1}`
			})
		}, ClassStagePinDiffers, "key_order"},
		{"go_differs but same", func(t *testing.T, _ string, p Paths) {
			editJSON(t, p.StageGo, func(m map[string]any) {
				firstEvents(stageResult(m, "key_order"))[0] = `return {"b": 1, "a": 2}`
			})
		}, ClassStageSameExempt, "key_order"},
		{"stale pin", func(t *testing.T, _ string, p Paths) {
			b, _ := os.ReadFile(filepath.Join(p.Stage, "go_differs", "key_order.json"))
			os.WriteFile(filepath.Join(p.Stage, "go_differs", "later.json"), []byte(strings.Replace(string(b), "key_order", "later", 1)), 0o644)
		}, ClassStagePinStale, "later"},
		{"source", func(t *testing.T, _ string, p Paths) {
			editJSON(t, p.StagePython, func(m map[string]any) { m["source"] = "voqalize-agent-sdk 0.17.0" })
		}, ClassStageSource, ""},
		{"topic gap", func(t *testing.T, _ string, p Paths) {
			editJSON(t, filepath.Join(p.Stage, "all_topics.json"), func(m map[string]any) {
				m["topics"] = []any{"mirror", "move_classes"}
			})
		}, ClassStageTopicGap, "watch"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir, p := copyClean(t)
			tc.edit(t, dir, p)
			in, err := loadInputs(p)
			if err != nil {
				t.Fatal(err)
			}
			r := analyze(in)
			if ids := classes(r)[tc.class]; !slices.Contains(ids, tc.id) {
				t.Fatalf("want %s %q, got %v", tc.class, tc.id, r.Problems)
			}
			for _, pr := range r.Problems {
				if pr.Layer == LayerStage && !strings.Contains(pr.String(), "[layer 3s]") {
					t.Fatalf("problem %q does not name layer 3s", pr.String())
				}
			}
		})
	}
}

// A case breaking the schema is unreadable input.
func TestStageBadCase(t *testing.T) {
	for _, tc := range []struct {
		name string
		edit func(m map[string]any)
		want string
	}{
		{"unknown key", func(m map[string]any) { m["extra"] = 1 }, "unknown field"},
		{"two actions", func(m map[string]any) {
			m["steps"].([]any)[0].(map[string]any)["state"] = true
		}, "more than one action"},
		{"unknown step", func(m map[string]any) {
			m["steps"] = []any{map[string]any{"jump": true}}
		}, "unknown step key"},
		{"advance not a multiple of 125", func(m map[string]any) {
			m["steps"] = []any{map[string]any{"advance_ms": 100}}
		}, "multiple of 125"},
		{"unknown topic", func(m map[string]any) { m["topics"] = []any{"dancing"} }, "topic"},
		{"moves and spec", func(m map[string]any) { m["spec"] = map[string]any{} }, "exactly one of moves and spec"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, p := copyClean(t)
			editJSON(t, filepath.Join(p.Stage, "later.json"), tc.edit)
			if _, err := loadInputs(p); err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("err = %v, want %q", err, tc.want)
			}
		})
	}
}

// Not read, and not run.
func TestStageNotReadNotRun(t *testing.T) {
	_, p := copyClean(t)
	p.Stage = ""
	in, err := loadInputs(p)
	if err != nil {
		t.Fatal(err)
	}
	r := analyze(in)
	if sec := stageSection(r); len(sec.lines) != 1 || !strings.Contains(sec.lines[0], "Not read") {
		t.Fatalf("lines = %v", sec.lines)
	}
	_, p = copyClean(t)
	os.Remove(p.StageGo)
	os.Remove(p.StagePython)
	if in, err = loadInputs(p); err != nil {
		t.Fatal(err)
	}
	r = analyze(in)
	if !r.OK() {
		t.Fatalf("errors: %v", r.Problems)
	}
	sec := stageSection(r)
	if !strings.Contains(strings.Join(sec.lines, "\n"), "Go: not run") || r.StageCounts[CaseNotRun] != 3 {
		t.Fatalf("lines = %v counts = %v", sec.lines, r.StageCounts)
	}
}
