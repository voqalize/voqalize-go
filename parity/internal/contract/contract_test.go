package contract

import (
	"encoding/json"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// The committed scripts load, carry each of the 21 tests once, and cover
// every clause.
func TestCommittedScripts(t *testing.T) {
	all, err := Load(filepath.Join(repoRoot(t), "parity", "contract"))
	if err != nil {
		t.Fatal(err)
	}
	tests := map[string]int{}
	clauses := map[string]bool{}
	for _, s := range all {
		if s.Test != "" {
			tests[s.Test]++
		}
		clauses[s.Clause] = true
	}
	for _, name := range Tests {
		if tests[name] != 1 {
			t.Errorf("%s is carried by %d scripts, want 1", name, tests[name])
		}
	}
	for _, c := range Clauses {
		if !clauses[c] {
			t.Errorf("no script for clause %s", c)
		}
	}
}

// Python's run, when make parity-contract has written it, passes every
// assertion of every script (it is the reference).
func TestPythonPassesItsClauses(t *testing.T) {
	root := repoRoot(t)
	all, err := Load(filepath.Join(root, "parity", "contract"))
	if err != nil {
		t.Fatal(err)
	}
	res, err := LoadResults(filepath.Join(root, "parity", "contract", "results", "python.json"))
	if err != nil {
		t.Fatal(err)
	}
	if res == nil {
		t.Skip("no parity/contract/results/python.json (make parity-contract writes it)")
	}
	runs := map[string]Run{}
	for _, r := range res.Runs {
		runs[r.Key()] = r
	}
	for _, s := range all {
		for _, e := range s.EnginesOf() {
			r, ok := runs[s.Name+"."+e]
			if !ok {
				t.Errorf("%s.%s: no Python run", s.Name, e)
				continue
			}
			for _, f := range Failed(Evaluate(s, r)) {
				t.Errorf("%s.%s: %s", s.Name, e, f)
			}
		}
	}
}

func TestScriptSchema(t *testing.T) {
	ok := `{"name": "x", "about": "a", "clause": "1", "hops": [[{"say": ["Hi."]}]],
		"steps": [{"user": "hello"}], "assert": [{"check": "units", "equals": 1}]}`
	for _, tc := range []struct {
		name, edit, want string
	}{
		{"ok", "", ""},
		{"unknown key", `"clause": "1", "extra": 1`, "unknown field"},
		{"bad clause", `"clause": "10"`, "clause"},
		{"bad test", `"clause": "1", "test": "test_nope"`, "test"},
		{"bad engine", `"clause": "1", "engines": ["claude"]`, "engine"},
		{"two step actions", `"steps": [{"user": "hello", "open": "g"}]`, "exactly one"},
		{"declare not python only", `"steps": [{"declare": true}]`, "Python only"},
		{"finalize both", `"steps": [{"finalize": {"unit": 1, "speech_id": 2, "heard": ""}}]`, "exactly one of unit"},
		{"bad item", `"hops": [[{"say": ["a"], "call": "ping"}]]`, "exactly one of say"},
		{"bad finish", `"hops": [{"items": [], "finish": "late"}]`, "finish"},
		{"bad check", `"assert": [{"check": "vibes"}]`, "check"},
		{"short reason", `"clause": "1", "go_differs": {"gemini": "no"}`, "shorter"},
		{"sync without python only", `"clause": "1", "brain": {"sync_tool": true}`, "sync_tool"},
		{"gemini finish on openai", `"hops": [{"items": [], "finish": "MAX_TOKENS"}]`, "gemini only"},
		{"gemini finish", `"hops": [{"items": [], "finish": "MAX_TOKENS"}], "engines": ["gemini"]`, ""},
		{"incomplete on gemini", `"hops": [{"items": [], "finish": "incomplete"}]`, "openai only"},
		{"chunk on openai", `"hops": [[{"chunk": [{"say": ["a"]}, {"call": "ping"}]}]]`, "gemini only"},
		{"bad chunk part", `"hops": [[{"chunk": [{"wait": "g"}]}]], "engines": ["gemini"]`, "part 1"},
		{"phase on gemini", `"hops": [[{"say": ["a"], "phase": "commentary"}]]`, "openai only"},
		{"phase alone", `"hops": [[{"call": "ping", "phase": "commentary"}]], "engines": ["openai"]`, "phase goes on"},
		{"bad signature", `"hops": [[{"say": ["a"], "signature": "%%"}]]`, "signature"},
		{"signature alone", `"hops": [[{"wait": "g", "signature": "YQ=="}]]`, "signature goes on"},
		{"bad respond_with", `"clause": "1", "brain": {"respond_with": "only:"}`, "respond_with"},
		{"zero advance", `"steps": [{"advance": 0}]`, "positive"},
		{"two step actions, new keys", `"steps": [{"set_system": "x", "append_note": "y"}]`, "exactly one"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			src := ok
			if tc.edit != "" {
				key := tc.edit[:strings.Index(tc.edit, ":")]
				start := strings.Index(src, key)
				end := map[string]string{`"clause"`: `"1"`, `"steps"`: `}]`, `"hops"`: `]]`, `"assert"`: `}]`}[key]
				stop := start + strings.Index(src[start:], end) + len(end)
				src = src[:start] + tc.edit + src[stop:]
			}
			var s Script
			err := strictDecode([]byte(src), &s)
			if err == nil {
				err = s.Check()
			}
			switch {
			case tc.want == "" && err != nil:
				t.Fatalf("err = %v (%s)", err, src)
			case tc.want != "" && (err == nil || !strings.Contains(err.Error(), tc.want)):
				t.Fatalf("err = %v, want %q (%s)", err, tc.want, src)
			}
		})
	}
}

func TestHopForms(t *testing.T) {
	var hops []Hop
	if err := json.Unmarshal([]byte(`[[{"say": ["a"]}, {"call": "ping"}], {"items": [{"call": "ping"}], "finish": "none", "usage": {"input": 3}}]`), &hops); err != nil {
		t.Fatal(err)
	}
	if hops[0].Finish != "stop" || len(hops[0].Items) != 2 || hops[1].Finish != "none" || hops[1].Usage.Input != 3 {
		t.Fatalf("hops = %+v", hops)
	}
	if got := hops[0].NoCalls(); len(got.Items) != 1 || got.Items[0].Say == nil {
		t.Fatalf("no calls = %+v", got)
	}
}

func raw(s ...string) []json.RawMessage {
	var out []json.RawMessage
	for _, x := range s {
		out = append(out, json.RawMessage(x))
	}
	return out
}

func TestCompare(t *testing.T) {
	a := Run{Name: "x", Engine: "gemini", Ended: "ok", Steps: []StepResult{{
		Frames: raw(`{"speech_start": {"speech_id": "1", "turn_id": "2"}}`), Tools: []string{"ping {} session=true"},
		Requests: raw(`{"model": "m", "n": 1}`), Context: []string{"user: hi"}, ToolsRead: 1,
	}}}
	b := a
	b.Steps = []StepResult{a.Steps[0]}
	b.Steps[0].Frames = raw(`{"speech_start":{"turn_id":"2","speech_id":"1"}}`)
	b.Steps[0].Requests = raw(`{"n": 1.0, "model": "m"}`)
	if d := Compare(a, b); len(d) != 0 {
		t.Fatalf("equal runs differ: %v", d)
	}
	b.Steps[0].Requests = raw(`{"n": 2, "model": "m"}`)
	b.Steps[0].Context = []string{"user: hi", "model: x"}
	b.Steps[0].Panics = []string{"boom"}
	d := Compare(a, b)
	if len(d) != 3 || !strings.Contains(d[0], "$.n: want 1, got 2") || !strings.Contains(d[1], "context") || !strings.Contains(d[2], "panics") {
		t.Fatalf("diffs = %q", d)
	}
	b.Ended = "hung"
	if d := Compare(a, b); !slices.ContainsFunc(d, func(s string) bool { return strings.HasPrefix(s, "ended") }) {
		t.Fatalf("ended not compared: %q", d)
	}
}

// Each check on a small run, holding and failing.
func TestEvaluate(t *testing.T) {
	run := Run{Name: "x", Engine: "gemini", Steps: []StepResult{
		{},
		{
			Frames: raw(
				`{"turn_step": {"kind": "tool", "name": "ping"}}`,
				`{"turn_step": {"kind": "model", "counts": {"input_tokens": "3"}}}`,
				`{"speech_start": {"speech_id": "1"}}`, `{"speech_chunk": {"speech_id": "1", "text": "Hi."}}`,
				`{"speech_end": {"speech_id": "1"}}`),
			Tools: []string{"ping {} session=true"},
			Requests: raw(
				`{"contents": [{"role": "user", "parts": [{"text": "hello"}]}], "config": {"tools": [{"name": "ping", "description": "P."}]}}`,
				`{"contents": [{"role": "user", "parts": [{"text": "hello"}]}, {"role": "model", "parts": [{"text": "Hi."}]}], "config": {"tools": [{"name": "ping", "description": "P."}], "toolConfig": {"functionCallingConfig": {"mode": "NONE"}}}}`),
			Context:   []string{"user: hello", "call: ping{}", "result: ping -> pong", "model: Hi."},
			ToolsRead: 1,
		},
	}}
	hold := []string{
		`{"check": "shape", "step": 1, "equals": ["[", "Hi.", "]"]}`,
		`{"check": "units", "equals": 1}`,
		`{"check": "units_balance"}`,
		`{"check": "tools", "equals": ["ping {}"]}`,
		`{"check": "tool_count_max", "name": "ping", "max": 1}`,
		`{"check": "unanswered"}`,
		`{"check": "result_has", "all": ["ping", "pong"]}`,
		`{"check": "declare", "equals": {"ping": "P."}}`,
		`{"check": "declared_every_request", "equals": ["ping"]}`,
		`{"check": "session_seen"}`,
		`{"check": "tools_read", "step": 1, "equals": 1}`,
		`{"check": "said", "equals": ["Hi."]}`,
		`{"check": "said_last", "equals": "Hi."}`,
		`{"check": "context", "equals": ["user: hello", "call: ping{}", "result: ping -> pong", "model: Hi."]}`,
		`{"check": "calls_in_context", "equals": ["call: ping{}"]}`,
		`{"check": "requests_extend", "order": ["hello", "Hi."]}`,
		`{"check": "requests", "equals": 2, "min": 1}`,
		`{"check": "answer_now", "request": 2}`,
		`{"check": "turn_steps", "equals": ["tool ping", "model"]}`,
		`{"check": "step_counts", "index": 2, "equals": {"input_tokens": "3"}}`,
		`{"check": "shape", "step": 1, "equals": [], "engines": ["openai"]}`,
	}
	fail := []string{
		`{"check": "shape", "step": 1, "equals": ["[", "]"]}`,
		`{"check": "units", "equals": 2}`,
		`{"check": "tools", "equals": []}`,
		`{"check": "tool_count_max", "name": "ping", "max": 0}`,
		`{"check": "result_has", "all": ["kaboom"]}`,
		`{"check": "declare", "equals": {"ping": "Q."}}`,
		`{"check": "said", "equals": []}`,
		`{"check": "requests_extend", "order": ["Hi.", "hello"]}`,
		`{"check": "requests", "min": 3}`,
		`{"check": "answer_now", "request": 1}`,
		`{"check": "retry_note", "request": 2}`,
		`{"check": "raised", "step": 1, "contains": "async"}`,
		`{"check": "step_counts", "index": 2, "equals": {"input_tokens": "4"}}`,
	}
	for _, list := range []struct {
		src  []string
		pass bool
	}{{hold, true}, {fail, false}} {
		for _, src := range list.src {
			var a Assertion
			if err := strictDecode([]byte(src), &a); err != nil {
				t.Fatal(err)
			}
			vs := Evaluate(Script{Assert: []Assertion{a}}, run)
			if len(a.Engines) > 0 {
				if len(vs) != 0 {
					t.Errorf("%s: not skipped on another engine", src)
				}
				continue
			}
			if got := len(Failed(vs)) == 0; got != list.pass {
				t.Errorf("%s: holds = %v, want %v (%v)", src, got, list.pass, Failed(vs))
			}
		}
	}
}
