package main

import (
	"bytes"
	"encoding/json"
	"flag"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

var update = flag.Bool("update", false, "rewrite testdata/clean/*.golden")

const cleanDir = "testdata/clean"

func cleanPaths(dir string) Paths {
	return Paths{
		Python:      filepath.Join(dir, "python.json"),
		Go:          filepath.Join(dir, "go.json"),
		Surface:     filepath.Join(dir, "surface.yaml"),
		Golden:      filepath.Join(dir, "frames.json"),
		GoResults:   filepath.Join(dir, "go-results.json"),
		Calls:       filepath.Join(dir, "calls.json"),
		Cases:       filepath.Join(dir, "cases"),
		CasesPython: filepath.Join(dir, "cases", "results", "python.json"),
		CasesGo:     filepath.Join(dir, "cases", "results", "go.json"),
		Stage:       filepath.Join(dir, "stage"),
		StagePython: filepath.Join(dir, "stage", "results", "python.json"),
		StageGo:     filepath.Join(dir, "stage", "results", "go.json"),
	}
}

// loadClean returns a fresh copy of the clean fixture.
func loadClean(t *testing.T) *Inputs {
	t.Helper()
	in, err := loadInputs(cleanPaths(cleanDir))
	if err != nil {
		t.Fatal(err)
	}
	return in
}

func ptr[T any](v T) *T { return &v }

func classes(r *Result) map[string][]string {
	m := map[string][]string{}
	for _, p := range r.Problems {
		m[p.Class] = append(m[p.Class], p.ID)
	}
	return m
}

func TestCleanPass(t *testing.T) {
	r := analyze(loadClean(t))
	if !r.OK() {
		t.Fatalf("clean fixture has errors:\n%v", r.Problems)
	}
	want := map[string]int{
		StatusSame: 2, StatusDiffers: 1, StatusPending: 3,
		StatusNotInGo: 1, StatusInheritedNotInGo: 2,
	}
	for s, n := range want {
		if r.StatusCounts[s] != n {
			t.Errorf("status %s = %d, want %d", s, r.StatusCounts[s], n)
		}
	}
	if r.PythonTotal != 9 {
		t.Errorf("python total = %d, want 9", r.PythonTotal)
	}
	if r.PhaseCounts[1] != 2 || r.PhaseCounts[2] != 1 {
		t.Errorf("phase counts = %v, want 1:2 2:1", r.PhaseCounts)
	}
	if r.SameCount != 2 || r.SameBase != 6 {
		t.Errorf("same = %d/%d, want 2/6", r.SameCount, r.SameBase)
	}
	if got := r.SamePercent(); got < 33.3 || got > 33.4 {
		t.Errorf("same %% = %v", got)
	}
	if r.GoTotal != 5 || r.GoTargeted != 3 || r.GoOnlyListed != 1 || r.GoOnlyInherit != 1 || r.GoUnlisted != 0 {
		t.Errorf("go counts total=%d targeted=%d go_only=%d inherited=%d unlisted=%d",
			r.GoTotal, r.GoTargeted, r.GoOnlyListed, r.GoOnlyInherit, r.GoUnlisted)
	}
	if r.GoldenTotal != 6 || r.GoldenCounts[GoldenSame] != 5 || r.GoldenCounts[GoldenExempt] != 1 || r.GoldenCounts[GoldenPending] != 0 {
		t.Errorf("golden = %d %v", r.GoldenTotal, r.GoldenCounts)
	}
	if r.GoldenKindCounts[GoldenRoundTrip][GoldenSame] != 3 || r.GoldenKindCounts[GoldenRoundTrip][GoldenExempt] != 1 ||
		r.GoldenKindCounts[GoldenDecodeOnly][GoldenSame] != 2 {
		t.Errorf("golden by kind = %v", r.GoldenKindCounts)
	}
	if len(r.GoldenNotes) != 1 || !strings.HasPrefix(r.GoldenNotes[0], "tts_language_hi: encode not_in_go: ") {
		t.Errorf("golden notes = %q", r.GoldenNotes)
	}
	if r.GoldenByFrame[GoldenDecodeOnly]["SessionStartFrame"][GoldenSame] != 1 || r.GoldenByFrame[GoldenRoundTrip]["SessionStartFrame"][GoldenSame] != 1 {
		t.Errorf("golden by frame = %v", r.GoldenByFrame)
	}
	if st := r.PythonStatus["voqalize.sdk.litellm.LiteLLMBrain.respond"]; st != StatusInheritedNotInGo {
		t.Errorf("grandchild of not_in_go module has status %q", st)
	}
}

// Phase 0: go.json holds only the root package, so the root module entry is
// same and everything else is pending; no go-results.json yet.
func TestPhase0ShapeNoGoResults(t *testing.T) {
	in := loadClean(t)
	in.GoResults = nil
	in.Map.GoldenRequired = false
	in.Go.Items = in.Go.Items[:1] // the root package "voqalize"
	in.Map.GoOnly = map[string]GoOnly{}
	for id, e := range in.Map.Items {
		if (e.Status == StatusSame || e.Status == StatusDiffers) && e.Go != "voqalize" {
			in.Map.Items[id] = Entry{Status: StatusPending, Phase: ptr(1), Go: e.Go}
		}
	}
	r := analyze(in)
	if !r.OK() {
		t.Fatalf("errors: %v", r.Problems)
	}
	if r.SameCount != 1 || r.StatusCounts[StatusPending] != 5 {
		t.Errorf("same = %d, pending = %d, want 1 and 5", r.SameCount, r.StatusCounts[StatusPending])
	}
	if r.GoldenCounts[GoldenPending] != 6 || r.GoResultsFound {
		t.Errorf("golden = %v found=%v", r.GoldenCounts, r.GoResultsFound)
	}
	var md bytes.Buffer
	writeMarkdown(&md, r)
	if !strings.Contains(md.String(), "every case is pending") {
		t.Errorf("report does not say layer 2 is pending:\n%s", md.String())
	}
}

func TestErrors(t *testing.T) {
	cases := []struct {
		name   string
		mutate func(in *Inputs)
		want   map[string][]string // class -> ids (exact, in report order)
	}{
		{
			name: "unlisted python item",
			mutate: func(in *Inputs) {
				in.Python.Items = append(in.Python.Items, SurfaceItem{ID: "voqalize.sdk.wire.Zeta", Kind: "class"})
			},
			want: map[string][]string{ClassUnlisted: {"voqalize.sdk.wire.Zeta"}},
		},
		{
			name: "member of listed (not not_in_go) class is not inherited",
			mutate: func(in *Inputs) {
				delete(in.Map.Items, "voqalize.sdk.Brain.on_greeting")
			},
			want: map[string][]string{ClassUnlisted: {"voqalize.sdk.Brain.on_greeting"}},
		},
		{
			name: "removing not_in_go parent un-inherits the members",
			mutate: func(in *Inputs) {
				delete(in.Map.Items, "voqalize.sdk.litellm")
			},
			want: map[string][]string{ClassUnlisted: {
				"voqalize.sdk.litellm",
				"voqalize.sdk.litellm.LiteLLMBrain",
				"voqalize.sdk.litellm.LiteLLMBrain.respond",
			}},
		},
		{
			name: "missing in Go (same)",
			mutate: func(in *Inputs) {
				e := in.Map.Items["voqalize.sdk.Brain"]
				e.Go = "voqalize.Brian"
				in.Map.Items["voqalize.sdk.Brain"] = e
			},
			// voqalize.Brain is no longer a target either.
			want: map[string][]string{
				ClassMissingInGo: {"voqalize.sdk.Brain"},
				ClassUnlistedGo:  {"voqalize.Brain"},
			},
		},
		{
			name: "missing in Go (differs)",
			mutate: func(in *Inputs) {
				in.Go.Items = removeItem(in.Go.Items, "voqalize.Brain.OnUserMessage")
			},
			want: map[string][]string{ClassMissingInGo: {"voqalize.sdk.Brain.on_user_message"}},
		},
		{
			name: "pending go target need not exist in Go",
			mutate: func(in *Inputs) {
				e := in.Map.Items["voqalize.sdk.wire.ErrorCode"]
				e.Go = "voqalize.ErrorCode"
				in.Map.Items["voqalize.sdk.wire.ErrorCode"] = e
			},
			want: map[string][]string{},
		},
		{
			name: "pending go target that exists in Go",
			mutate: func(in *Inputs) {
				in.Go.Items = sortItems(append(in.Go.Items, SurfaceItem{ID: "voqalize.Greeter", Kind: "interface", Parent: ptr("voqalize")}))
			},
			// Still counts as listed: no unlisted Go item.
			want: map[string][]string{ClassPendingExists: {"voqalize.sdk.Brain.on_greeting"}},
		},
		{
			name: "go_only on a package",
			mutate: func(in *Inputs) {
				in.Go.Items = sortItems(append(in.Go.Items,
					SurfaceItem{ID: "voqalize/extra", Kind: "module"},
					SurfaceItem{ID: "voqalize/extra.Thing", Kind: "struct", Parent: ptr("voqalize/extra")}))
				in.Map.GoOnly["voqalize/extra"] = GoOnly{Reason: "a Go-only helper"}
			},
			want: map[string][]string{ClassSchema: {"voqalize/extra"}},
		},
		{
			name: "same target under go_only",
			mutate: func(in *Inputs) {
				in.Map.Items["voqalize.sdk.Brain.on_greeting"] = Entry{Status: StatusSame, Go: "voqalize.Speaker.Start"}
			},
			want: map[string][]string{ClassConflict: {"voqalize.sdk.Brain.on_greeting"}},
		},
		{
			name: "differs target under go_only",
			mutate: func(in *Inputs) {
				in.Map.Items["voqalize.sdk.Brain.on_greeting"] = Entry{Status: StatusDiffers, Go: "voqalize.Speaker.Start", Reason: "differs for a reason"}
			},
			want: map[string][]string{ClassConflict: {"voqalize.sdk.Brain.on_greeting"}},
		},
		{
			name: "method of a go_only interface may be a target",
			mutate: func(in *Inputs) {
				in.Go.Items = sortItems(append(in.Go.Items,
					SurfaceItem{ID: "voqalize.Hooks", Kind: "interface", Parent: ptr("voqalize"), Signature: "interface"},
					SurfaceItem{ID: "voqalize.Hooks.Greeting", Kind: "method", Parent: ptr("voqalize.Hooks"), Signature: "func() string"},
					SurfaceItem{ID: "voqalize.Hooks.Other", Kind: "method", Parent: ptr("voqalize.Hooks"), Signature: "func()"}))
				in.Map.GoOnly["voqalize.Hooks"] = GoOnly{Reason: "the set of provider hooks"}
				in.Map.Items["voqalize.sdk.Brain.on_greeting"] = Entry{Status: StatusDiffers, Go: "voqalize.Hooks.Greeting", Reason: "a method of Hooks"}
			},
			// Hooks.Other inherits go_only; Hooks.Greeting is mapped.
			want: map[string][]string{},
		},
		{
			name: "go_only interface itself still may not be a target",
			mutate: func(in *Inputs) {
				in.Go.Items = sortItems(append(in.Go.Items,
					SurfaceItem{ID: "voqalize.Hooks", Kind: "interface", Parent: ptr("voqalize"), Signature: "interface"}))
				in.Map.GoOnly["voqalize.Hooks"] = GoOnly{Reason: "the set of provider hooks"}
				in.Map.Items["voqalize.sdk.Brain.on_greeting"] = Entry{Status: StatusDiffers, Go: "voqalize.Hooks", Reason: "the whole of Hooks"}
			},
			want: map[string][]string{ClassConflict: {"voqalize.Hooks"}},
		},
		{
			name: "pending target under go_only is not a conflict",
			mutate: func(in *Inputs) {
				in.Map.Items["voqalize.sdk.wire.ErrorCode"] = Entry{Status: StatusPending, Phase: ptr(1), Go: "voqalize.Speaker.Later"}
			},
			want: map[string][]string{},
		},
		{
			name: "two same entries on one go target",
			mutate: func(in *Inputs) {
				in.Map.Items["voqalize.sdk.Brain.on_greeting"] = Entry{Status: StatusSame, Go: "voqalize.Brain"}
			},
			want: map[string][]string{ClassConflict: {"voqalize.Brain"}},
		},
		{
			name: "same and differs on one go target is fine",
			mutate: func(in *Inputs) {
				in.Map.Items["voqalize.sdk.Brain.on_greeting"] = Entry{Status: StatusDiffers, Go: "voqalize.Brain", Reason: "folded into Brain"}
			},
			want: map[string][]string{},
		},
		{
			name: "unlisted Go item",
			mutate: func(in *Inputs) {
				in.Go.Items = append(in.Go.Items, SurfaceItem{ID: "voqalize.Zeta", Kind: "struct", Parent: ptr("voqalize")})
			},
			want: map[string][]string{ClassUnlistedGo: {"voqalize.Zeta"}},
		},
		{
			name: "member of a Go target is not inherited",
			mutate: func(in *Inputs) {
				in.Go.Items = sortItems(append(in.Go.Items, SurfaceItem{ID: "voqalize.Brain.Zeta", Kind: "method", Parent: ptr("voqalize.Brain")}))
			},
			want: map[string][]string{ClassUnlistedGo: {"voqalize.Brain.Zeta"}},
		},
		{
			name: "stale yaml key",
			mutate: func(in *Inputs) {
				in.Map.Items["voqalize.sdk.Gone"] = Entry{Status: StatusPending, Phase: ptr(1)}
			},
			want: map[string][]string{ClassStaleKey: {"voqalize.sdk.Gone"}},
		},
		{
			name: "alias path as yaml key is stale",
			mutate: func(in *Inputs) {
				in.Map.Items["voqalize.sdk.brain.Brain"] = Entry{Status: StatusPending, Phase: ptr(1)}
			},
			want: map[string][]string{ClassStaleKey: {"voqalize.sdk.brain.Brain"}},
		},
		{
			name: "stale go_only key",
			mutate: func(in *Inputs) {
				in.Map.GoOnly["voqalize.Gone"] = GoOnly{Reason: "a Go-only helper"}
			},
			want: map[string][]string{ClassStaleGoOnly: {"voqalize.Gone"}},
		},
		{
			name: "member listed with another status under not_in_go",
			mutate: func(in *Inputs) {
				in.Map.Items["voqalize.sdk.litellm.LiteLLMBrain.respond"] = Entry{Status: StatusPending, Phase: ptr(4)}
			},
			want: map[string][]string{ClassConflict: {"voqalize.sdk.litellm.LiteLLMBrain.respond"}},
		},
		{
			name: "member re-listed as not_in_go is fine",
			mutate: func(in *Inputs) {
				in.Map.Items["voqalize.sdk.litellm.LiteLLMBrain"] = Entry{Status: StatusNotInGo, Reason: "Python-only (D1)"}
			},
			want: map[string][]string{},
		},
		{
			name: "go_only key is also a go target",
			mutate: func(in *Inputs) {
				in.Map.GoOnly["voqalize.Brain"] = GoOnly{Reason: "a Go-only helper"}
			},
			// The differs entry on its method now sits under go_only too,
			// which is allowed because voqalize.Brain is an interface (a
			// go_only interface's methods may map Python items).
			want: map[string][]string{ClassConflict: {"voqalize.Brain"}},
		},
		{
			name: "surface.yaml python version mismatch",
			mutate: func(in *Inputs) {
				in.Map.Python = "voqalize-agent-sdk 0.17.0"
			},
			want: map[string][]string{ClassVersionMismatch: {""}},
		},
		{
			name: "surface.yaml python header missing",
			mutate: func(in *Inputs) {
				in.Map.Python = ""
			},
			want: map[string][]string{ClassSchema: {""}},
		},
		{
			name: "python.json integrity",
			mutate: func(in *Inputs) {
				in.Python.Language = "go"
				in.Python.Items = append(in.Python.Items,
					SurfaceItem{ID: "voqalize.sdk.wire.ErrorCode.INTERNAL", Kind: "enum_value"}, // duplicate (also unsorted? no: equal)
					SurfaceItem{ID: "voqalize.sdk.wire.Zeta", Kind: "gadget", Parent: ptr("voqalize.sdk.wire")},
					SurfaceItem{ID: "voqalize.sdk.wire.Alpha", Kind: "class"},
				)
				in.Map.Items["voqalize.sdk.wire.Zeta"] = Entry{Status: StatusPending, Phase: ptr(1)}
				in.Map.Items["voqalize.sdk.wire.Alpha"] = Entry{Status: StatusPending, Phase: ptr(1)}
			},
			want: map[string][]string{ClassInput: {
				"",                                     // language
				"voqalize.sdk.wire.Alpha",              // not sorted
				"voqalize.sdk.wire.ErrorCode.INTERNAL", // duplicate
				"voqalize.sdk.wire.Zeta",               // unknown kind
				"voqalize.sdk.wire.Zeta",               // parent not an item
			}},
		},
		{
			name: "golden frames integrity",
			mutate: func(in *Inputs) {
				in.Golden.Source = "voqalize-agent-sdk 0.17.0"
				in.Golden.Cases = append(in.Golden.Cases,
					GoldenCase{Name: "aaa", Direction: "sideways", Frame: "", Hex: "00", Decoded: json.RawMessage(`{}`)},
				)
			},
			want: map[string][]string{
				ClassGoldenSource:  {""},
				ClassGoldenSchema:  {"aaa", "aaa", "aaa"}, // direction, frame, unsorted
				ClassGoldenMissing: {"aaa"},
			},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			in := loadClean(t)
			tc.mutate(in)
			r := analyze(in)
			got := classes(r)
			if len(got) != len(tc.want) {
				t.Fatalf("problems:\n%s\nwant classes %v", problemsText(r), tc.want)
			}
			for class, ids := range tc.want {
				if strings.Join(got[class], ",") != strings.Join(ids, ",") {
					t.Errorf("class %q ids = %q, want %q\nall problems:\n%s", class, got[class], ids, problemsText(r))
				}
			}
			if r.OK() != (len(tc.want) == 0) {
				t.Errorf("OK() = %v", r.OK())
			}
		})
	}
}

// Empty or missing items (python.json, go.json) and cases (frames.json) are
// errors: an empty surface would otherwise pass with nothing to compare.
func TestEmptyInputs(t *testing.T) {
	cases := []struct {
		name   string
		mutate func(in *Inputs)
		class  string
		msg    string
	}{
		{"python items missing", func(in *Inputs) { in.Python.Items = nil }, ClassInput, "python.json: items is empty or missing"},
		{"python items empty", func(in *Inputs) { in.Python.Items = []SurfaceItem{} }, ClassInput, "python.json: items is empty or missing"},
		{"go items missing", func(in *Inputs) { in.Go.Items = nil }, ClassInput, "go.json: items is empty or missing"},
		{"frames cases missing", func(in *Inputs) { in.Golden.Cases = nil; in.GoResults = nil }, ClassGoldenSchema, "frames.json: cases is empty or missing"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			in := loadClean(t)
			tc.mutate(in)
			r := analyze(in)
			for _, p := range r.Problems {
				if p.Class == tc.class && p.Msg == tc.msg {
					return
				}
			}
			t.Fatalf("no %s problem %q:\n%s", tc.class, tc.msg, problemsText(r))
		})
	}
	// The strict decoder fills a missing "items" with nil: same error.
	dir := t.TempDir()
	p := filepath.Join(dir, "go.json")
	os.WriteFile(p, []byte(`{"language":"go","source":"s"}`), 0o644)
	s, err := loadSurface(p)
	if err != nil {
		t.Fatal(err)
	}
	in := loadClean(t)
	in.Go = s
	if !strings.Contains(problemsText(analyze(in)), "go.json: items is empty or missing") {
		t.Fatal("missing items key not reported")
	}
}

func TestEntrySchema(t *testing.T) {
	cases := []struct {
		name string
		e    Entry
		want string // substring of the single expected message; "" = valid
	}{
		{"same ok", Entry{Status: "same", Go: "voqalize.X"}, ""},
		{"same with reason ok", Entry{Status: "same", Go: "voqalize.X", Reason: "a short note"}, ""},
		{"differs ok", Entry{Status: "differs", Go: "voqalize.X", Reason: "differs for a reason"}, ""},
		{"differs reason 8 chars", Entry{Status: "differs", Go: "voqalize.X", Reason: " a b c d e f g h "}, ""},
		{"differs reason 7 chars", Entry{Status: "differs", Go: "voqalize.X", Reason: "abcdefg"}, "too short"},
		{"differs reason padded with zero-width spaces", Entry{Status: "differs", Go: "voqalize.X", Reason: "ab\u200b\u200b\u200b\u200b\u200b\u200bcd"}, "too short"},
		{"differs reason padded with BOM and no-break spaces", Entry{Status: "differs", Go: "voqalize.X", Reason: "\ufeff\u00a0\u3000\u2028abc\u200d\u2060"}, "too short"},
		{"differs reason only zero-width", Entry{Status: "differs", Go: "voqalize.X", Reason: "\u200b\u200b"}, "too short"},
		{"same with short optional reason", Entry{Status: "same", Go: "voqalize.X", Reason: "ok"}, "too short"},
		{"kind_ok ok", Entry{Status: "same", Go: "voqalize.X", KindOK: "Go field stands for it"}, ""},
		{"kind_ok on pending ok", Entry{Status: "pending", Phase: ptr(1), KindOK: "Go field stands for it"}, ""},
		{"kind_ok too short", Entry{Status: "same", Go: "voqalize.X", KindOK: "\u200bshort\u200b"}, "kind_ok"},
		{"kind_ok on not_in_go", Entry{Status: "not_in_go", Reason: "not in Go at all", KindOK: "Go field stands for it"}, "kind_ok is not allowed"},
		{"pending ok", Entry{Status: "pending", Phase: ptr(4)}, ""},
		{"pending with go ok", Entry{Status: "pending", Phase: ptr(1), Go: "voqalize.X"}, ""},
		{"not_in_go ok", Entry{Status: "not_in_go", Reason: "differs for a reason"}, ""},
		{"missing status", Entry{}, "missing status"},
		{"unknown status", Entry{Status: "done"}, "unknown status"},
		{"pending no phase", Entry{Status: "pending"}, "needs phase"},
		{"phase 0", Entry{Status: "pending", Phase: ptr(0)}, "out of range"},
		{"phase 5", Entry{Status: "pending", Phase: ptr(5)}, "out of range"},
		{"phase on same", Entry{Status: "same", Go: "voqalize.X", Phase: ptr(1)}, "only allowed with status pending"},
		{"differs no reason", Entry{Status: "differs", Go: "voqalize.X"}, "needs reason"},
		{"differs blank reason", Entry{Status: "differs", Go: "voqalize.X", Reason: "  "}, "needs reason"},
		{"not_in_go no reason", Entry{Status: "not_in_go"}, "needs reason"},
		{"same no go", Entry{Status: "same"}, "needs go"},
		{"differs no go", Entry{Status: "differs", Reason: "differs for a reason"}, "needs go"},
		{"not_in_go with go", Entry{Status: "not_in_go", Reason: "Python-only", Go: "voqalize.X"}, "must not have go"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			msgs := validateEntry(tc.e)
			if tc.want == "" {
				if len(msgs) != 0 {
					t.Fatalf("unexpected: %v", msgs)
				}
				return
			}
			if len(msgs) != 1 || !strings.Contains(msgs[0], tc.want) {
				t.Fatalf("got %v, want one message containing %q", msgs, tc.want)
			}
		})
	}
}

// A schema-invalid entry is an error, and its item is counted as invalid,
// not as unlisted or as its claimed status.
func TestInvalidEntryInReport(t *testing.T) {
	in := loadClean(t)
	in.Map.Items["voqalize.sdk.wire.ErrorCode"] = Entry{Status: StatusPending}
	in.Map.GoOnly["voqalize.Speaker"] = GoOnly{}
	r := analyze(in)
	got := classes(r)
	if strings.Join(got[ClassSchema], ",") != "voqalize.Speaker,voqalize.sdk.wire.ErrorCode" || len(got) != 1 {
		t.Fatalf("problems:\n%s", problemsText(r))
	}
	if r.PythonStatus["voqalize.sdk.wire.ErrorCode"] != StatusInvalid || r.StatusCounts[StatusInvalid] != 1 {
		t.Errorf("status = %q", r.PythonStatus["voqalize.sdk.wire.ErrorCode"])
	}
}

func TestParseSurfaceMap(t *testing.T) {
	cases := []struct {
		name, src, wantErr string
	}{
		{"placeholder", "python: voqalize-agent-sdk 0.18.0\nitems: {}\ngo_only: {}\n", ""},
		{"empty maps omitted", "python: voqalize-agent-sdk 0.18.0\n", ""},
		{"unknown entry key", "python: x\nitems:\n  a: {status: same, go: b, why: c}\n", "field why not found"},
		{"unknown top key", "python: x\nextra: 1\n", "field extra not found"},
		{"duplicate key", "python: x\nitems:\n  a: {status: same, go: b}\n  a: {status: same, go: b}\n", "already defined"},
		{"phase not int", "python: x\nitems:\n  a: {status: pending, phase: one}\n", "cannot unmarshal"},
		{"empty file", "", "empty file"},
		{"leading document marker is fine", "---\npython: x\n", ""},
		{"second document", "python: x\n---\npython: y\n", "more than one YAML document (line 2)"},
		{"empty trailing document", "python: x\n---\n", "more than one YAML document"},
		{"trailing document marker then comment", "python: x\n--- # more\n", "more than one YAML document"},
		{"bad second document", "python: x\n---\n[\n", "after the first YAML document"},
		{"golden keys", "python: x\ngolden_required: true\ngolden:\n  c: {part: encode, status: not_in_go, reason: \"long enough\"}\n", ""},
		{"golden unknown key", "python: x\ngolden:\n  c: {part: encode, status: not_in_go, why: x}\n", "field why not found"},
		{"golden_required not bool", "python: x\ngolden_required: sometimes\n", "cannot unmarshal"},
		{"kind_ok key", "python: x\nitems:\n  a: {status: same, go: b, kind_ok: \"long enough\"}\n", ""},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			m, err := parseSurfaceMap("surface.yaml", []byte(tc.src))
			if tc.wantErr == "" {
				if err != nil {
					t.Fatal(err)
				}
				if m.Items == nil || m.GoOnly == nil || m.Golden == nil {
					t.Fatal("nil maps")
				}
				return
			}
			if err == nil || !strings.Contains(err.Error(), tc.wantErr) {
				t.Fatalf("err = %v, want %q", err, tc.wantErr)
			}
		})
	}
}

func TestPlaceholderSurfaceYAML(t *testing.T) {
	m, err := loadSurfaceMap("../../surface.yaml")
	if err != nil {
		t.Fatal(err)
	}
	if m.Python != "voqalize-agent-sdk 0.18.0" {
		t.Errorf("python = %q", m.Python)
	}
}

func TestSurfaceJSONStrict(t *testing.T) {
	dir := t.TempDir()
	p := filepath.Join(dir, "python.json")
	os.WriteFile(p, []byte(`{"language":"python","source":"s","items":[{"id":"a","kind":"class","parent":null,"signature":"","doc":"x"}]}`), 0o644)
	if _, err := loadSurface(p); err == nil || !strings.Contains(err.Error(), "unknown field") {
		t.Fatalf("err = %v", err)
	}
}

// run end to end: exit codes, stdout, report.md bytes and determinism.
func TestRunClean(t *testing.T) {
	root := t.TempDir()
	out := filepath.Join(root, "report.md")
	args := func(extra ...string) []string {
		p := cleanPaths(mustAbs(t, cleanDir))
		return append([]string{
			"-root", root,
			"-python", p.Python, "-go", p.Go, "-surface", p.Surface,
			"-golden", p.Golden, "-go-results", p.GoResults, "-calls", p.Calls, "-out", "report.md",
			"-cases", p.Cases, "-cases-python", p.CasesPython, "-cases-go", p.CasesGo,
			"-stage", p.Stage, "-stage-python", p.StagePython, "-stage-go", p.StageGo, "-contract", "",
		}, extra...)
	}
	var stdout, stderr bytes.Buffer
	if code := run(args(), &stdout, &stderr); code != 0 {
		t.Fatalf("exit %d\nstdout:\n%s\nstderr:\n%s", code, stdout.String(), stderr.String())
	}
	md1, err := os.ReadFile(out)
	if err != nil {
		t.Fatal(err)
	}
	stdout1 := stdout.String()
	stdout.Reset()
	if code := run(args(), &stdout, &stderr); code != 0 {
		t.Fatalf("second run exit %d", code)
	}
	md2, _ := os.ReadFile(out)
	if !bytes.Equal(md1, md2) || stdout1 != stdout.String() {
		t.Fatal("output is not deterministic")
	}
	checkGolden(t, filepath.Join(cleanDir, "report.md.golden"), md1)
	checkGolden(t, filepath.Join(cleanDir, "stdout.txt.golden"), []byte(stdout1))
}

func TestRunErrorsExit1AndStillWritesReport(t *testing.T) {
	dir := t.TempDir()
	for _, f := range []string{"python.json", "go.json", "frames.json", "go-results.json"} {
		b, err := os.ReadFile(filepath.Join(cleanDir, f))
		if err != nil {
			t.Fatal(err)
		}
		os.WriteFile(filepath.Join(dir, f), b, 0o644)
	}
	os.WriteFile(filepath.Join(dir, "surface.yaml"), []byte("python: voqalize-agent-sdk 0.18.0\nitems: {}\ngo_only: {}\n"), 0o644)
	p := cleanPaths(dir)
	var stdout, stderr bytes.Buffer
	code := run([]string{"-python", p.Python, "-go", p.Go, "-surface", p.Surface,
		"-golden", p.Golden, "-go-results", p.GoResults, "-calls", p.Calls, "-out", filepath.Join(dir, "report.md"),
		"-cases", "", "-stage", "", "-contract", ""}, &stdout, &stderr)
	if code != 1 {
		t.Fatalf("exit %d, want 1", code)
	}
	md, err := os.ReadFile(filepath.Join(dir, "report.md"))
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"Result: FAIL (15 errors)", "unlisted: `voqalize.sdk.Brain`", "unlisted Go item: `voqalize.Speaker.Start`"} {
		if !strings.Contains(string(md), want) {
			t.Errorf("report.md lacks %q:\n%s", want, md)
		}
	}
	if !strings.Contains(stdout.String(), "unlisted: voqalize.sdk.Brain:") {
		t.Errorf("stdout lacks plain error line:\n%s", stdout.String())
	}
}

// An unknown key in go-results.json is a golden schema error: the run fails
// but still writes the report, naming the key.
func TestRunUnknownGoResultKeyStillWritesReport(t *testing.T) {
	dir := t.TempDir()
	for _, f := range []string{"python.json", "go.json", "frames.json", "surface.yaml"} {
		b, err := os.ReadFile(filepath.Join(cleanDir, f))
		if err != nil {
			t.Fatal(err)
		}
		os.WriteFile(filepath.Join(dir, f), b, 0o644)
	}
	b, err := os.ReadFile(filepath.Join(cleanDir, "go-results.json"))
	if err != nil {
		t.Fatal(err)
	}
	withKey := strings.Replace(string(b), `"name": "error_internal",`, `"name": "error_internal", "encode": "same",`, 1)
	if withKey == string(b) {
		t.Fatal("fixture has no error_internal result to add a key to")
	}
	os.WriteFile(filepath.Join(dir, "go-results.json"), []byte(withKey), 0o644)
	p := cleanPaths(dir)
	var stdout, stderr bytes.Buffer
	code := run([]string{"-python", p.Python, "-go", p.Go, "-surface", p.Surface,
		"-golden", p.Golden, "-go-results", p.GoResults, "-calls", p.Calls, "-out", filepath.Join(dir, "report.md"),
		"-cases", "", "-stage", "", "-contract", ""}, &stdout, &stderr)
	if code != 1 {
		t.Fatalf("exit %d, want 1; stderr: %s", code, stderr.String())
	}
	md, err := os.ReadFile(filepath.Join(dir, "report.md"))
	if err != nil {
		t.Fatalf("report not written: %v", err)
	}
	for _, want := range []string{"Result: FAIL (1 error)", `go-results.json: unknown key "encode"`} {
		if !strings.Contains(string(md), want) {
			t.Errorf("report.md lacks %q:\n%s", want, md)
		}
	}
}

func TestRunMissingInputs(t *testing.T) {
	dir := t.TempDir()
	var stdout, stderr bytes.Buffer
	if code := run([]string{"-root", dir}, &stdout, &stderr); code != 1 {
		t.Fatalf("exit %d, want 1", code)
	}
	if !strings.Contains(stderr.String(), "python.json") {
		t.Errorf("stderr = %q", stderr.String())
	}
	// Missing go-results.json is fine unless golden_required: layer 2 is pending.
	p := cleanPaths(mustAbs(t, cleanDir))
	y, err := os.ReadFile(p.Surface)
	if err != nil {
		t.Fatal(err)
	}
	notRequired := filepath.Join(dir, "surface.yaml")
	os.WriteFile(notRequired, bytes.Replace(y, []byte("golden_required: true"), []byte("golden_required: false"), 1), 0o644)
	for _, tc := range []struct {
		surface string
		code    int
	}{{notRequired, 0}, {p.Surface, 1}} {
		stdout.Reset()
		code := run([]string{"-python", p.Python, "-go", p.Go, "-surface", tc.surface,
			"-golden", p.Golden, "-go-results", filepath.Join(dir, "nope.json"), "-calls", filepath.Join(dir, "nope.json"), "-out", "",
			"-cases", "", "-stage", "", "-contract", ""}, &stdout, &stderr)
		if code != tc.code {
			t.Fatalf("%s: exit %d with absent go-results, want %d:\n%s", tc.surface, code, tc.code, stdout.String())
		}
	}
	if code := run([]string{"stray"}, &stdout, &stderr); code != 1 {
		t.Fatalf("stray arg exit %d", code)
	}
}

func TestFindRoot(t *testing.T) {
	// The test runs in parity/cmd/report; the root is the repo root.
	got := findRoot()
	if _, err := os.Stat(filepath.Join(got, "parity", "go.mod")); err != nil {
		t.Fatalf("findRoot() = %q: %v", got, err)
	}
}

func removeResult(rs []GoResult, name string) []GoResult {
	var out []GoResult
	for _, r := range rs {
		if r.Name != name {
			out = append(out, r)
		}
	}
	return out
}

func sortItems(items []SurfaceItem) []SurfaceItem {
	slices.SortFunc(items, func(a, b SurfaceItem) int { return strings.Compare(a.ID, b.ID) })
	return items
}

func removeItem(items []SurfaceItem, id string) []SurfaceItem {
	var out []SurfaceItem
	for _, it := range items {
		if it.ID != id {
			out = append(out, it)
		}
	}
	return out
}

func problemsText(r *Result) string {
	var b strings.Builder
	for _, p := range r.Problems {
		b.WriteString("  " + p.String() + "\n")
	}
	return b.String()
}

func mustAbs(t *testing.T, p string) string {
	t.Helper()
	a, err := filepath.Abs(p)
	if err != nil {
		t.Fatal(err)
	}
	return a
}

func checkGolden(t *testing.T, path string, got []byte) {
	t.Helper()
	if *update {
		if err := os.WriteFile(path, got, 0o644); err != nil {
			t.Fatal(err)
		}
		return
	}
	want, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("%v (run with -update)", err)
	}
	if !bytes.Equal(got, want) {
		t.Errorf("%s differs (run with -update):\ngot:\n%s", path, got)
	}
}
