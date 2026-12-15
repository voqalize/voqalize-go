package stage

import (
	"context"
	"encoding/json"
	"errors"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/voqalize/voqalize-go"
	"github.com/voqalize/voqalize-go/wire"
)

// The wire messages: payload bytes as Python's, strict literals, strict
// Refusal, ms durations, ordered tool arguments.

// python runs code with the bench's pinned Python SDK (parity/.venv, made by
// `make parity-python`) and returns its stdout; the test is skipped when the
// venv is absent.
func python(t *testing.T, code string) string {
	t.Helper()
	py, err := filepath.Abs(filepath.Join("..", "parity", ".venv", "bin", "python"))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(py); err != nil {
		t.Skip("parity/.venv is absent: make parity-python")
	}
	cmd := exec.Command(py, "-I", "-c", code)
	cmd.Dir = t.TempDir()
	out, err := cmd.Output()
	if err != nil {
		var ee *exec.ExitError
		if errors.As(err, &ee) {
			t.Fatalf("python: %v\n%s", err, ee.Stderr)
		}
		t.Fatal(err)
	}
	return string(out)
}

func payload(t *testing.T, a voqalize.Action) string {
	t.Helper()
	p, err := voqalize.ActionPayload(a)
	if err != nil {
		t.Fatal(err)
	}
	return string(p)
}

// Override 1: StageMove.Args keep the tool's order on the wire, byte for
// byte Python's payload (Python does not sort).
func TestStageMovePayloadIsPythons(t *testing.T) {
	move := StageMove{CallRef: "c1", Move: "m", When: "quiet", Args: args(
		"z", 1, "a", 2.0, "m", true, "l", []string{"x", "é"}, "n", nil, "u", "é", "f", float32(0.1),
		"big", int64(math.MaxInt64), "neg", math.Copysign(0, -1), "inf", math.Inf(1), "e", 1e16, "z", 3)}
	cue := StageCue{CallRef: "c2", Move: "core.show", Verb: "show", Args: []string{"A", "ü"}, At: "x y", Before: 3, Unit: 1}
	got := payload(t, move) + "\n" + payload(t, cue) + "\n"
	want := python(t, `
import json
from voqalize.sdk.stage import StageMove, StageCue
m = StageMove(call_ref="c1", move="m", when="quiet", args={"z": 1, "a": 2.0, "m": True, "l": ["x", "é"], "n": None,
    "u": "é", "f": 0.1, "big": 9223372036854775807, "neg": -0.0, "inf": float("inf"), "e": 1e16, "z": 3})
print(json.dumps(m.to_payload()))
print(json.dumps(StageCue(call_ref="c2", move="core.show", verb="show", args=["A", "ü"], at="x y", before=3, unit=1).to_payload()))
`)
	if got != want {
		t.Fatalf("go:\n%s\npython:\n%s", got, want)
	}
}

func TestToolArgsDecodeKeepsTheOrder(t *testing.T) {
	var a ToolArgs
	if err := json.Unmarshal([]byte(`{"z": 1, "a": 2.5, "b": true, "l": ["x"], "n": null, "s": "t", "z": 4}`), &a); err != nil {
		t.Fatal(err)
	}
	want := ToolArgs{{"z", int64(4)}, {"a", 2.5}, {"b", true}, {"l", []string{"x"}}, {"n", nil}, {"s", "t"}}
	// json.loads keeps a repeated key's first place and last value.
	if !reflect.DeepEqual(a.dict(), want) {
		t.Fatalf("%#v", a)
	}
	if v, ok := a.Get("z"); !ok || v != int64(4) {
		t.Fatal(v)
	}
	if _, ok := a.Get("nope"); ok {
		t.Fatal("nope")
	}
	for _, bad := range []string{`[1]`, `{"l": [1]}`, `{"o": {}}`, `{"i": 99999999999999999999}`, `{`} {
		if err := json.Unmarshal([]byte(bad), &a); err == nil {
			t.Errorf("%s decoded", bad)
		}
	}
	if err := json.Unmarshal([]byte(`null`), &a); err != nil || a != nil {
		t.Fatal(a, err)
	}
	if b, err := json.Marshal(ToolArgs(nil)); err != nil || string(b) != "null" {
		t.Fatal(string(b), err)
	}
	if _, err := json.Marshal(ToolArgs{{"c", make(chan int)}}); err == nil {
		t.Fatal("a chan marshalled")
	}
}

// Override 3: a bad argument or When fails after the move was minted and
// registered, as Python's StageMove fails in _send: call_refs count on, and
// the move is in flight (it expires unknown).
func TestABadArgumentFailsAfterTheMoveIsMinted(t *testing.T) {
	st, rec, clock := newStage(t, StageOptions{})
	ref, err := st.Send("core.show", args("target", map[string]int{}), SendOptions{})
	if err == nil || ref != "" || !strings.Contains(err.Error(), "'target'") {
		t.Fatal(ref, err)
	}
	if _, err := st.Send("core.show", args("target", "x"), SendOptions{When: "later"}); err == nil {
		t.Fatal("when later")
	}
	if len(rec.all()) != 0 {
		t.Fatal("sent")
	}
	if m, ok := st.MoveOf("c1"); !ok || m.ID != "core.show" {
		t.Fatal("c1 not minted")
	}
	if r := st.Running(); len(r) != 2 || r[0].CallRef != "c1" || r[1].CallRef != "c2" {
		t.Fatal(r)
	}
	if ref := mustSend(t, st, "core.show", args("target", "Rooms"), SendOptions{}); ref != "c3" {
		t.Fatal(ref)
	}
	// A serial move that fails so is the running move, as in Python.
	if _, err := st.Send("core.page", args("path", struct{}{}), SendOptions{}); err == nil {
		t.Fatal("struct arg")
	}
	if st.Busy() != "core.page" {
		t.Fatal(st.Busy())
	}
	clock.add(30)
	if ex := st.Expire(); len(ex) != 4 {
		t.Fatal(ex)
	}
}

// Every ArgValue kind is sent; named types of those kinds too.
func TestEveryArgValueKindIsSent(t *testing.T) {
	type label string
	st, rec, _ := newStage(t, StageOptions{})
	a := args("a", "s", "b", true, "c", int8(1), "d", uint64(2), "e", float32(1.5), "f", 2.5, "g", []string{"x"}, "h", nil, "i", label("l"))
	if _, err := st.Send("core.show", a, SendOptions{}); err != nil {
		t.Fatal(err)
	}
	got := payload(t, rec.all()[0])
	want := `{"call_ref": "c1", "move": "core.show", "args": {"a": "s", "b": true, "c": 1, "d": 2, "e": 1.5, "f": 2.5, "g": ["x"], "h": null, "i": "l"}, "when": "now"}`
	if got != want {
		t.Fatal(got)
	}
}

// A refusal compares arguments as Python's dict == does: any order, and 1 ==
// 1.0 == True.
func TestRefusalComparesArgsAsPython(t *testing.T) {
	cases := []struct {
		a, b ToolArgs
		same bool
	}{
		{args("x", 1, "y", "a"), args("y", "a", "x", 1.0), true},
		{args("x", true), args("x", 1), true},
		{args("x", int64(math.MaxInt64)), args("x", float64(math.MaxInt64)), false},
		{args("x", 1<<53), args("x", float64(1<<53)), true},
		{args("x", math.NaN()), args("x", math.NaN()), false},
		{args("x", "1"), args("x", 1), false},
		{args("x", []string{"a"}), args("x", []string{"a"}), true},
		{args("x", []string{"a"}), args("x", []string{"b"}), false},
		{args("x", nil), args("x", nil), true},
		{args("x", nil), args("x", 0), false},
		{args("x", 1), args("x", 1, "y", 2), false},
		{args("x", 1, "x", 2), args("x", 2), true},
	}
	for i, c := range cases {
		if got := argsEqual(c.a, c.b); got != c.same {
			t.Errorf("%d: argsEqual(%v, %v) = %v", i, c.a, c.b, got)
		}
	}
}

func TestLiteralsAreStrict(t *testing.T) {
	var o Outcome
	if err := json.Unmarshal([]byte(`"applied"`), &o); err != nil || o != OutcomeApplied {
		t.Fatal(o, err)
	}
	err := json.Unmarshal([]byte(`"Applied"`), &o)
	if err == nil || !strings.Contains(err.Error(), "input should be 'applied', 'partial', 'refused', 'failed', 'undone' or 'unknown'") {
		t.Fatal(err)
	}
	var f Fired
	var p Phase
	var b By
	for _, c := range []struct {
		dst  any
		good string
	}{{&f, "fuzzy"}, {&p, "waiting_site"}, {&b, "agent"}} {
		if err := json.Unmarshal([]byte(`"`+c.good+`"`), c.dst); err != nil {
			t.Fatal(err)
		}
		if err := json.Unmarshal([]byte(`"nope"`), c.dst); err == nil {
			t.Fatal("nope read")
		}
		if err := json.Unmarshal([]byte(`1`), c.dst); err == nil {
			t.Fatal("1 read")
		}
	}
	if f != FiredFuzzy || p != PhaseWaitingSite || b != ByAgent {
		t.Fatal(f, p, b)
	}
}

func TestRefusalIsReadStrictly(t *testing.T) {
	var r Refusal
	if err := json.Unmarshal([]byte(`{"arg": "size", "why": "no such size", "options": ["S", "M"]}`), &r); err != nil ||
		!reflect.DeepEqual(r, Refusal{Arg: "size", Why: "no such size", Options: []string{"S", "M"}}) {
		t.Fatal(r, err)
	}
	if err := json.Unmarshal([]byte(`{"arg": "a", "why": "b"}`), &r); err != nil || r.Options != nil {
		t.Fatal(r, err)
	}
	for _, bad := range []string{
		`{"arg": "a"}`, `{"why": "b"}`, `{"arg": "a", "why": "b", "x": 1}`, `{"Arg": "a", "why": "b"}`,
		`{"arg": 1, "why": "b"}`, `{"arg": "a", "why": "b", "options": [1]}`, `{"arg": "a", "why": "b", "options": null}`,
		`[]`, `null`,
	} {
		if err := json.Unmarshal([]byte(bad), &r); err == nil {
			t.Errorf("%s read", bad)
		}
	}
}

func parse(t *testing.T, event, payload string) (voqalize.AppEvent, bool) {
	t.Helper()
	return StagePageEvents.Parse(context.Background(), voqalize.RTVIMessage{Type: wire.RTVITypeUIEvent,
		Data: wire.JSON(`{"event": "` + event + `", "payload": ` + payload + `}`)})
}

func TestAResultParsesAsPythonReadsIt(t *testing.T) {
	got, ok := parse(t, "stage_result", `{"call_ref": "c1", "move": "m", "outcome": "partial", "detail": "8 products",
		"refused": [{"arg": "size", "why": "none", "options": ["S"]}], "moved": true, "ms": "1_200", "fired": "anchor",
		"received_ms": 900, "queued_ms": null, "fired_ms": 2.0, "ringed_ms": true, "lag_ms": -5, "late": false}`)
	want := StageResult{CallRef: "c1", Move: "m", Outcome: OutcomePartial, Detail: ptr("8 products"),
		Refused: []Refusal{{Arg: "size", Why: "none", Options: []string{"S"}}}, Moved: true, Took: 1200 * time.Millisecond,
		Fired: ptr(FiredAnchor), ResultAfter: ptr(900 * time.Millisecond), FiredAfter: ptr(2 * time.Millisecond),
		RingedAfter: ptr(time.Millisecond), Lag: ptr(-5 * time.Millisecond)}
	if !ok || !reflect.DeepEqual(got, want) {
		t.Fatalf("%#v", got)
	}
	for _, bad := range []string{
		`{"call_ref": "c1", "move": "m", "outcome": "Applied"}`,
		`{"call_ref": "c1", "move": "m", "outcome": "applied", "fired": "nope"}`,
		`{"call_ref": "c1", "move": "m", "outcome": "applied", "ms": 1.5}`,
		`{"call_ref": "c1", "move": "m", "outcome": "applied", "ms": 9223372036854775807}`,
		`{"call_ref": "c1", "move": "m", "outcome": "applied", "ms": null}`,
		`{"call_ref": "c1", "move": "m", "outcome": "applied", "refused": [{"arg": "a", "why": "b", "extra": 1}]}`,
		`{"call_ref": "c1", "move": "m", "outcome": "applied", "Late": true}`,
		`{"call_ref": "c1", "move": "m"}`,
	} {
		if got, ok := parse(t, "stage_result", bad); ok {
			t.Errorf("%s parsed: %#v", bad, got)
		}
	}
}

func TestAStateEventKeepsPythonsNumbers(t *testing.T) {
	got, ok := parse(t, "stage_event", `{"name": "cart.changed", "by": "agent", "call_ref": "c3",
		"data": {"n": 2.0, "i": 2, "x": NaN, "o": {"b": 1, "a": [Infinity]}, "s": "é", "z": null}}`)
	ev, isEvent := got.(StageEvent)
	if !ok || !isEvent || ev.By != ByAgent || *ev.CallRef != "c3" {
		t.Fatalf("%#v", got)
	}
	want := map[string]string{"n": "2.0", "i": "2", "x": "NaN", "o": `{"b": 1, "a": [Infinity]}`, "s": "\"\\u00e9\"", "z": "null"}
	if len(ev.Data) != len(want) {
		t.Fatal(ev.Data)
	}
	for k, v := range want {
		if string(ev.Data[k]) != v {
			t.Errorf("%s: %s, want %s", k, ev.Data[k], v)
		}
	}
	if _, ok := parse(t, "stage_event", `{"name": "x", "by": "robot"}`); ok {
		t.Fatal("by robot")
	}
}

func TestDurationsAreWrittenAsWholeMilliseconds(t *testing.T) {
	r := StageResult{CallRef: "c1", Move: "m", Outcome: OutcomeApplied, Took: 1999 * time.Microsecond, Lag: ptr(-1500 * time.Microsecond)}
	b, err := wire.NewJSON(r)
	if err != nil {
		t.Fatal(err)
	}
	if string(b) != `{"call_ref": "c1", "move": "m", "outcome": "applied", "ms": 1, "lag_ms": -1}` {
		t.Fatal(string(b))
	}
	p, _ := wire.NewJSON(StageProgress{CallRef: "c1", Move: "m", Phase: PhaseActing})
	if string(p) != `{"call_ref": "c1", "move": "m", "phase": "acting"}` {
		t.Fatal(string(p))
	}
}

// A null for a required choice (pydantic's Literal) is refused, as Python
// refuses it: null is not one of the values.
func TestANullChoiceIsRefused(t *testing.T) {
	cases := []struct{ event, payload string }{
		{"stage_result", `{"call_ref": "c1", "move": "m", "outcome": null}`},
		{"stage_progress", `{"call_ref": "c1", "move": "m", "phase": null}`},
		{"stage_event", `{"name": "cart.changed", "by": null}`},
		{"stage_result", `{"call_ref": "c1", "move": "m", "outcome": "applied", "fired": null}`},
	}
	for i, c := range cases {
		_, ok := parse(t, c.event, c.payload)
		if want := i == 3; ok != want { // fired is optional: null reads as absent
			t.Errorf("%s %s: parsed %v, want %v", c.event, c.payload, ok, want)
		}
	}
	got := python(t, `
from voqalize.sdk.stage import StageResult, StageProgress, StageEvent
for cls, d in [(StageResult, {"call_ref": "c1", "move": "m", "outcome": None}),
               (StageProgress, {"call_ref": "c1", "move": "m", "phase": None}),
               (StageEvent, {"name": "cart.changed", "by": None}),
               (StageResult, {"call_ref": "c1", "move": "m", "outcome": "applied", "fired": None})]:
    try:
        cls.model_validate(d)
        print("ok")
    except Exception:
        print("refused")
`)
	if got != "refused\nrefused\nrefused\nok\n" {
		t.Fatalf("python: %q", got)
	}
}
