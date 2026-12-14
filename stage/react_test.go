package stage

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/voqalize/voqalize-go"
	"github.com/voqalize/voqalize-go/wire"
)

// Ports of Python's tests/unit/stage/test_react.py: what the visitor does on
// the page, and how much the agent makes of it.

const reactSpec = `{
  "stage": 1,
  "id": "shop",
  "moves": [],
  "slices": [
    {"id": "form", "fields": [{"name": "filled", "type": "array"}, {"name": "missing", "type": "integer"}]},
    {"id": "view", "fields": [{"name": "label"}]}
  ],
  "events": [
    {"id": "form.changed", "slice": "form", "op": "set",
     "note": "{by} filled part of the form; {missing} fields left", "react": "speak",
     "ask": "If they stopped with {missing} fields left, offer to help with them."},
    {"id": "view.changed", "slice": "view", "op": "set", "note": "{by} is reading {label}", "react": "silent"}
  ]
}`

func loadSpec(t *testing.T, text string) *StageSpec {
	t.Helper()
	needsSpec(t)
	spec, err := LoadSpec([]byte(text))
	if err != nil {
		t.Fatal(err)
	}
	return spec
}

// data builds a StageEvent's Data from name, JSON text pairs.
func data(kv ...string) map[string]wire.JSON {
	out := map[string]wire.JSON{}
	for i := 0; i < len(kv); i += 2 {
		out[kv[i]] = wire.JSON(kv[i+1])
	}
	return out
}

func reactStage(t *testing.T) (*Stage, *fakeClock) {
	spec := loadSpec(t, reactSpec)
	clock := newClock(1000)
	return NewStage(func(voqalize.Action) error { return nil }, spec.MoveSet(), StageOptions{Mirror: NewMirror(spec), Clock: clock.now}), clock
}

func form(missing string, by By) StageEvent {
	return StageEvent{Name: "form.changed", By: by, Data: data("filled", `["name"]`, "missing", missing)}
}

func folded(t *testing.T, got any) Folded {
	t.Helper()
	f, ok := got.(Folded)
	if !ok {
		t.Fatalf("Handle returned %#v, want a Folded", got)
	}
	return f
}

func TestASilentEventIsKeptAndNeverSaid(t *testing.T) {
	st, _ := reactStage(t)
	f := folded(t, st.Handle(StageEvent{Name: "view.changed", Data: data("label", `"Our rooms"`)}))
	if f.Note != "" || f.Ask != "" {
		t.Fatal(f)
	}
	if v, ok := st.Mirror().Value("view"); !ok || string(v) != `{"label": "Our rooms"}` {
		t.Fatal(string(v))
	}
	if st.Reaction() != "" {
		t.Fatal(st.Reaction())
	}
}

func TestTheVisitorsActMayBeSpokenAboutOnceTheyAreQuietAndNowAndThen(t *testing.T) {
	st, clock := reactStage(t)
	f := folded(t, st.Handle(form("3", ByVisitor)))
	if f.Note != "[The visitor filled part of the form; 3 fields left]" ||
		f.Ask != "If they stopped with 3 fields left, offer to help with them." {
		t.Fatal(f)
	}
	if st.TakeReaction() != f.Ask || st.Reaction() != "" {
		t.Fatal("take")
	}
	// Another act soon after: kept for later, not said yet.
	clock.add(5)
	st.Handle(form("2", ByVisitor))
	if st.Reaction() != "" {
		t.Fatal("too soon")
	}
	clock.add(ReactGap.Seconds())
	if got := st.TakeReaction(); got != "If they stopped with 2 fields left, offer to help with them." {
		t.Fatal(got)
	}
}

func TestTheAgentsOwnActAndTheVisitorsWordsAreNeverSpokenAbout(t *testing.T) {
	st, _ := reactStage(t)
	st.Handle(form("3", ByAgent))
	if st.Reaction() != "" {
		t.Fatal("agent's act")
	}
	st.Handle(&StageEvent{Name: "form.changed", Data: data("filled", `["name"]`, "missing", "1")})
	st.VisitorSpoke()
	if st.Reaction() != "" {
		t.Fatal("visitor spoke")
	}
}

func TestSpeakNeedsAnAskAndOnlySpeakTakesOne(t *testing.T) {
	needsSpec(t)
	for _, c := range []struct{ change, why string }{
		{`"ask": ""`, "say what about"},
		{`"react": "note"`, "only for react 'speak'"},
		{`"ask": "Read back {email}."`, "names {email}"},
	} {
		var spec map[string]any
		if err := json.Unmarshal([]byte(reactSpec), &spec); err != nil {
			t.Fatal(err)
		}
		ev := spec["events"].([]any)[0].(map[string]any)
		var patch map[string]any
		_ = json.Unmarshal([]byte("{"+c.change+"}"), &patch)
		for k, v := range patch {
			ev[k] = v
		}
		spec["events"] = []any{ev}
		b, _ := json.Marshal(spec)
		if _, err := LoadSpec(b); err == nil || !strings.Contains(err.Error(), c.why) {
			t.Errorf("%s: %v", c.change, err)
		}
	}
}

func TestByDefaultAnEventIsALineAndNothingMore(t *testing.T) {
	text := strings.Replace(reactSpec, reactSpec[strings.Index(reactSpec, `"events"`):],
		`"events": [{"id": "form.changed", "slice": "form", "note": "{by} typed"}]}`, 1)
	spec := loadSpec(t, text)
	f, ok := NewMirror(spec).Fold(form("1", ""))
	if !ok || f.Note != "[The visitor typed]" || f.Ask != "" {
		t.Fatal(f)
	}
}

func TestASiteTakesTheWatchKitAndChoosesWhatSpeaks(t *testing.T) {
	spec := loadSpec(t, `{"stage": 1, "id": "lodge", "kits": [{"id": "watch", "major": 1, "events": {
		"form.changed": {"react": "speak", "ask": "If they paused with {left} fields left, offer to help."}}}]}`)
	events := map[string]EventSpec{}
	for _, e := range spec.Events {
		events[e.ID] = e
	}
	if events["view.changed"].React != "silent" || events["form.changed"].React != "speak" {
		t.Fatal(events)
	}
	// (Python reloads model_dump(mode="json", by_alias=True) and compares:
	// that round trip is SP's, in spec_test.go.)
	st := NewStage(func(voqalize.Action) error { return nil }, spec.MoveSet(), StageOptions{Mirror: NewMirror(spec)})
	f := folded(t, st.Handle(StageEvent{Name: "form.changed", Data: data(
		"form", `"Enquiry"`, "filled", `["name"]`, "missing", `["email"]`, "left", "1", "done", "false")}))
	if f.Note != "[The visitor is filling in Enquiry: 1 required fields left]" {
		t.Fatal(f.Note)
	}
	if got := st.TakeReaction(); got != "If they paused with 1 fields left, offer to help." {
		t.Fatal(got)
	}
	if _, err := LoadSpec([]byte(`{"stage": 1, "id": "x", "kits": [{"id": "watch", "major": 1, "events": {"nope": {"react": "note"}}}]}`)); err == nil ||
		!strings.Contains(err.Error(), "has no event") {
		t.Fatal(err)
	}
}
