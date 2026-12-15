package stage

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/voqalize/voqalize-go"
	"github.com/voqalize/voqalize-go/wire"
)

// Ports of Python's tests/unit/stage/test_state.py: the page sends events,
// the brain folds them into its mirror, the model hears one line and reads
// the values on demand.

const stateSpec = `{
  "stage": 1,
  "id": "shop",
  "moves": [{"id": "cart.add", "class": "confirmed", "args": [{"name": "path"}]}],
  "slices": [
    {"id": "cart", "doc": "what is in their cart", "window": 2, "fields": [
      {"name": "count", "type": "integer"},
      {"name": "subtotal", "type": "number", "optional": true},
      {"name": "items", "type": "array", "fields": [
        {"name": "name"}, {"name": "qty", "type": "integer"}, {"name": "gift_note", "private": true}]},
      {"name": "email", "private": true}]},
    {"id": "listing", "fields": [{"name": "title"}, {"name": "sort", "optional": true}]}
  ],
  "events": [
    {"id": "cart.changed", "slice": "cart", "op": "set", "note": "{by} changed the cart: {count} items"},
    {"id": "listing.sorted", "slice": "listing", "note": "{by} sorted the listing"},
    {"id": "cart.emptied", "slice": "cart", "op": "clear"}
  ]
}`

func cart() map[string]wire.JSON {
	return data(
		"count", "3",
		"subtotal", "57980",
		"items", `[{"name": "Sábana King", "qty": 1, "gift_note": "para mamá"}, {"name": "Toalla", "qty": 1}, {"name": "Plumón", "qty": 1}]`,
		"email", `"ana@example.com"`,
		"surprise", `"not declared"`,
	)
}

func stateMirror(t *testing.T) *Mirror { return NewMirror(loadSpec(t, stateSpec)) }

func mustFold(t *testing.T, m *Mirror, ev StageEvent) Folded {
	t.Helper()
	f, ok := m.Fold(ev)
	if !ok {
		t.Fatalf("Fold(%s) ignored", ev.Name)
	}
	return f
}

// value is the slice's value as JSON text, or "None".
func value(m *Mirror, id string) string {
	v, ok := m.Value(id)
	if !ok {
		return "None"
	}
	return string(v)
}

func TestASliceNothingReportedReadsAsUnknownNeverEmpty(t *testing.T) {
	m := stateMirror(t)
	if m.Version("cart") != 0 || value(m, "cart") != "None" {
		t.Fatal("not empty")
	}
	if !strings.Contains(m.Read("cart"), "Nothing is known yet about the cart") {
		t.Fatal(m.Read("cart"))
	}
	if !slices.Equal(m.Slices(), []string{"cart", "listing"}) {
		t.Fatal(m.Slices())
	}
}

func TestAnEventIsFoldedAllowlistedAndNamedInOneLine(t *testing.T) {
	m := stateMirror(t)
	f := mustFold(t, m, StageEvent{Name: "cart.changed", By: ByVisitor, Data: cart()})
	if f.Slice != "cart" || f.Version != 1 || f.Note != "[The visitor changed the cart: 3 items]" || !f.Changed {
		t.Fatal(f)
	}
	v := value(m, "cart")
	if strings.Contains(v, "email") || strings.Contains(v, "surprise") || strings.Contains(v, "gift_note") {
		t.Fatal(v)
	}
	want := `{"count": 3, "subtotal": 57980, "items": [{"name": "S` + `\` + `u00e1bana King", "qty": 1}, {"name": "Toalla", "qty": 1}, {"name": "Plum` + `\` + `u00f3n", "qty": 1}]}`
	if v != want {
		t.Fatal(v)
	}
}

func TestAReadGivesTheWindowAndCountsTheRest(t *testing.T) {
	m := stateMirror(t)
	mustFold(t, m, StageEvent{Name: "cart.changed", Data: cart()})
	text := m.Read("cart")
	want := []string{
		"The cart, as the page last reported it (version 1):",
		"count: 3",
		"subtotal: 57980",
		"items (3):",
		"  - name: Sábana King; qty: 1",
		"  - name: Toalla; qty: 1",
		"  … and 1 more",
	}
	if got := strings.Split(text, "\n"); !slices.Equal(got, want) {
		t.Fatalf("%q", got)
	}
	if strings.Contains(text, "para mamá") || strings.Contains(text, "ana@") {
		t.Fatal(text)
	}
}

func TestMergeChangesOnlyWhatItCarriesAndClearEmpties(t *testing.T) {
	m := stateMirror(t)
	mustFold(t, m, StageEvent{Name: "listing.sorted", By: ByAgent, Data: data("title", `"Sábanas"`)})
	f := mustFold(t, m, StageEvent{Name: "listing.sorted", By: ByAgent, Data: data("sort", `"price_asc"`)})
	if f.Note != "[You sorted the listing]" {
		t.Fatal(f.Note)
	}
	if v := value(m, "listing"); v != `{"title": "S`+`\`+`u00e1banas", "sort": "price_asc"}` {
		t.Fatal(v)
	}
	if m.Version("listing") != 2 {
		t.Fatal(m.Version("listing"))
	}
	mustFold(t, m, StageEvent{Name: "cart.changed", Data: cart()})
	silent := mustFold(t, m, StageEvent{Name: "cart.emptied"})
	if silent.Note != "" {
		t.Fatal(silent.Note)
	}
	if m.Read("cart") != "The cart is empty." {
		t.Fatal(m.Read("cart"))
	}
}

func TestAnUndeclaredEventOrSliceIsIgnoredAndSaid(t *testing.T) {
	m := stateMirror(t)
	if _, ok := m.Fold(StageEvent{Name: "cart.exploded"}); ok {
		t.Fatal("folded")
	}
	if got := m.Read("wishlist"); got != "There is no 'wishlist' to read; there are: cart, listing." {
		t.Fatal(got)
	}
	if m.Version("wishlist") != 0 {
		t.Fatal("version")
	}
}

func TestTheDirectorFoldsAStateEventIntoItsMirror(t *testing.T) {
	spec := loadSpec(t, stateSpec)
	rec := &dispatchRec{}
	st := NewStage(rec.dispatch, spec.MoveSet(), StageOptions{Mirror: NewMirror(spec)})
	f := folded(t, st.Handle(StageEvent{Name: "cart.changed", By: ByAgent, Data: cart()}))
	if f.Note != "[You changed the cart: 3 items]" || st.Mirror().Version("cart") != 1 || len(rec.all()) != 0 {
		t.Fatal(f)
	}
	bare := NewStage(rec.dispatch, spec.MoveSet(), StageOptions{})
	if bare.Handle(StageEvent{Name: "cart.changed", Data: cart()}) != nil {
		t.Fatal("folded without a mirror")
	}
	// An undeclared event folds to nil, not a zero Folded.
	if got := st.Handle(StageEvent{Name: "cart.exploded"}); got != nil {
		t.Fatalf("%#v", got)
	}
}

func TestThePageEventsParseAStateEvent(t *testing.T) {
	msg := voqalize.RTVIMessage{Type: wire.RTVITypeUIEvent, Data: wire.JSON(
		`{"event": "stage_event", "payload": {"name": "cart.changed", "data": {"count": 1}}}`)}
	got, ok := StagePageEvents.Parse(context.Background(), msg)
	ev, isEvent := got.(StageEvent)
	if !ok || !isEvent || (ev.By != "" && ev.By != ByVisitor) || string(ev.Data["count"]) != "1" {
		t.Fatalf("%#v", got)
	}
}

func TestABadSliceOrEventFailsWhenTheSpecIsLoaded(t *testing.T) {
	for _, c := range []struct{ change, why string }{
		{`{"events": [{"id": "cart.changed", "slice": "basket"}]}`, "not declared"},
		{`{"events": [{"id": "cart.changed", "slice": "cart", "note": "{email} changed"}]}`, "plain, public"},
		{`{"events": [{"id": "cart.changed", "slice": "cart", "note": "{items} changed"}]}`, "plain, public"},
		{`{"slices": [{"id": "cart", "fields": [{"name": "a", "type": "object"}]}]}`, "needs its fields"},
		{`{"slices": [{"id": "cart", "fields": [{"name": "a"}, {"name": "a"}]}]}`, "names a field twice"},
	} {
		var spec, change map[string]any
		_ = json.Unmarshal([]byte(stateSpec), &spec)
		_ = json.Unmarshal([]byte(c.change), &change)
		for k, v := range change {
			spec[k] = v
		}
		b, _ := json.Marshal(spec)
		if _, err := LoadSpec(b); err == nil || !strings.Contains(err.Error(), c.why) {
			t.Errorf("%s: %v", c.change, err)
		}
	}
}

// test_the_generated_python_gives_the_read_tool_its_request: not ported
// here: render_python's Go counterpart is RenderGo (GN), whose ReadRequest
// test lives with gen_test.go.
//
// test_the_typescript_keeps_private_marks_and_drops_notes: not ported here:
// RenderTypeScript is GN's (gen_test.go and the gen fixture set).

func TestAValueOfAnotherShapeIsDroppedWhateverItHolds(t *testing.T) {
	m := stateMirror(t)
	leaky := data("count", `"3"`, "subtotal", "true", "items", `[{"name": "Toalla", "qty": 1}, "not an item"]`, "email", `"a@b.c"`)
	mustFold(t, m, StageEvent{Name: "cart.changed", Data: leaky})
	if v := value(m, "cart"); v != `{"items": [{"name": "Toalla", "qty": 1}]}` {
		t.Fatal(v)
	}
	mustFold(t, m, StageEvent{Name: "listing.sorted", Data: data("title", `{"secret": "x"}`, "sort", "null")})
	if v := value(m, "listing"); v != `{"sort": null}` {
		t.Fatal(v)
	}
}

func TestTheSameStateReportedAgainChangesNothing(t *testing.T) {
	m := stateMirror(t)
	first := mustFold(t, m, StageEvent{Name: "cart.changed", By: ByAgent, Data: cart()})
	again := mustFold(t, m, StageEvent{Name: "cart.changed", By: ByAgent, Data: cart()})
	if !first.Changed || first.Note == "" || again.Changed || again.Note != "" || again.Version != 1 || first.Version != 1 {
		t.Fatal(first, again)
	}
	mustFold(t, m, StageEvent{Name: "listing.sorted", Data: data("sort", `"price_asc"`)})
	if same := mustFold(t, m, StageEvent{Name: "listing.sorted", Data: data("sort", `"price_asc"`)}); same.Changed {
		t.Fatal(same)
	}
}

// Go-only: Python's == decides "unchanged": an int and the float of the same
// value are equal, key order does not count, and NaN from the page is equal
// to NaN (json.loads's one NaN object).
func TestUnchangedIsPythonsEquality(t *testing.T) {
	m := stateMirror(t)
	mustFold(t, m, StageEvent{Name: "cart.changed", Data: data("count", "3", "subtotal", "2")})
	if f := mustFold(t, m, StageEvent{Name: "cart.changed", Data: data("subtotal", "2.0", "count", "3")}); f.Changed {
		t.Fatal("2.0 != 2")
	}
	// The value is kept as first reported: 2, not 2.0.
	if v := value(m, "cart"); v != `{"count": 3, "subtotal": 2}` {
		t.Fatal(v)
	}
	mustFold(t, m, StageEvent{Name: "cart.changed", Data: data("count", "3", "subtotal", "NaN")})
	if f := mustFold(t, m, StageEvent{Name: "cart.changed", Data: data("count", "3", "subtotal", "NaN")}); f.Changed {
		t.Fatal("NaN sent again changed the slice")
	}
	mustFold(t, m, StageEvent{Name: "listing.sorted", Data: data("title", `"a"`, "sort", `"x"`)})
	// A merge that carries nothing new over a slice changes nothing.
	if f := mustFold(t, m, StageEvent{Name: "listing.sorted", Data: data("sort", `"x"`)}); f.Changed {
		t.Fatal(f)
	}
}

// A page that sends NaN again (alone, nested, in a list, by set or merge)
// has changed nothing, as live Python finds: it reads each message with
// json.loads, whose NaN is one object, equal to itself in a dict or list.
func TestNaNSentAgainIsUnchangedAsInLivePython(t *testing.T) {
	const spec = `{"stage": 1, "id": "s", "moves": [{"id": "core.show", "verb": "show", "class": "look", "args": [{"name": "t"}]}],
  "slices": [{"id": "f", "fields": [{"name": "n", "type": "number"}, {"name": "m", "type": "number"},
    {"name": "o", "type": "object", "fields": [{"name": "x", "type": "number"}]}, {"name": "a", "type": "array", "items": {"type": "number"}}]}],
  "events": [{"id": "f.merge", "slice": "f", "op": "merge", "note": "{n} {m}"}, {"id": "f.set", "slice": "f", "op": "set", "note": "{n} {m}"}]}`
	folds := [][2]string{
		{"f.merge", `{"n": NaN, "m": 1}`}, {"f.merge", `{"n": NaN}`}, {"f.merge", `{"o": {"x": NaN}, "a": [NaN, Infinity]}`},
		{"f.merge", `{"o": {"x": NaN}}`}, {"f.merge", `{"a": [NaN, Infinity]}`}, {"f.merge", `{"n": 1}`}, {"f.merge", `{"n": NaN}`},
		{"f.set", `{"n": NaN, "m": 2, "o": {"x": NaN}, "a": [NaN]}`}, {"f.set", `{"n": NaN, "m": 2, "o": {"x": NaN}, "a": [NaN]}`},
		{"f.set", `{"n": NaN, "m": 2, "o": {"x": NaN}, "a": [NaN, NaN]}`},
	}
	m := NewMirror(loadSpec(t, spec))
	var got strings.Builder
	for _, f := range folds {
		var raw map[string]json.RawMessage
		tree := strings.NewReplacer("NaN", `"N"`, "Infinity", `"I"`).Replace(f[1])
		if err := json.Unmarshal([]byte(tree), &raw); err != nil {
			t.Fatal(err)
		}
		d := map[string]wire.JSON{}
		for k := range raw {
			// Each value's own text, NaN and Infinity as the page wrote them.
			d[k] = wire.JSON(strings.NewReplacer(`"N"`, "NaN", `"I"`, "Infinity").Replace(string(raw[k])))
		}
		r := mustFold(t, m, StageEvent{Name: f[0], Data: d})
		got.WriteString(fmt.Sprintln(r.Version, map[bool]string{true: "True", false: "False"}[r.Changed]))
	}
	fj, _ := json.Marshal(folds)
	want := python(t, fmt.Sprintf(`
import json
from voqalize.sdk.stage import Mirror, load_spec, StageEvent
m = Mirror(load_spec(json.loads(%q)))
for name, text in json.loads(%q):
    f = m.fold(StageEvent(name=name, data=json.loads(text)))
    print(f.version, f.changed)
`, spec, fj))
	if got.String() != want {
		t.Fatalf("go:\n%s\npython:\n%s", got.String(), want)
	}
}

// Go-only: what a note says of each kind of value, as Python's _say and
// str() write it.
func TestNotesSayValuesAsPython(t *testing.T) {
	spec := loadSpec(t, `{"stage": 1, "id": "s", "slices": [{"id": "x", "fields": [
		{"name": "n", "type": "number", "optional": true}, {"name": "b", "type": "boolean"}, {"name": "s"}]}],
		"events": [{"id": "x.set", "slice": "x", "op": "set", "note": "{by}: {n} {b} {s} {Missing}."}]}`)
	m := NewMirror(spec)
	for _, c := range []struct {
		d    map[string]wire.JSON
		want string
	}{
		{data("n", "2.0", "b", "true", "s", `"ß"`), "[The visitor: 2.0 yes ß .]"},
		{data("n", "1e16", "b", "false", "s", `"x"`), "[The visitor: 1e+16 no x .]"},
		{data("n", "null", "b", "false", "s", `"x"`), "[The visitor: none no x .]"},
		{data("n", "Infinity", "b", "false", "s", `"x"`), "[The visitor: inf no x .]"},
	} {
		if f := mustFold(t, m, StageEvent{Name: "x.set", Data: c.d}); f.Note != c.want {
			t.Errorf("%q, want %q", f.Note, c.want)
		}
	}
	spec = loadSpec(t, `{"stage": 1, "id": "s", "slices": [{"id": "x", "fields": [{"name": "s"}]}],
		"events": [{"id": "x.set", "slice": "x", "op": "set", "note": "{s} here"}]}`)
	if f := mustFold(t, NewMirror(spec), StageEvent{Name: "x.set", By: ByAgent, Data: data("s", `"ßtraße"`)}); f.Note != "[SStraße here]" {
		t.Fatal(f.Note)
	}
}

// A lone surrogate the page sent (a Go string cannot hold one) is one
// U+FFFD per code point, alike in Read, Value and the note.
func TestALoneSurrogateIsOneReplacementCharacterEverywhere(t *testing.T) {
	m := stateMirror(t)
	f := mustFold(t, m, StageEvent{Name: "listing.sorted", Data: data("title", `"a\udfff\ud800b\ud83d\ude00"`, "sort", `"\udc00"`)})
	if f.Note != "[The visitor sorted the listing]" {
		t.Fatal(f.Note)
	}
	if v := value(m, "listing"); v != `{"title": "a\ufffd\ufffdb\ud83d\ude00", "sort": "\ufffd"}` {
		t.Fatal(v)
	}
	if r := m.Read("listing"); !strings.Contains(r, "title: a\ufffd\ufffdb\U0001f600") || !strings.Contains(r, "sort: \ufffd") {
		t.Fatalf("%q", r)
	}
}
