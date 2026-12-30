package voqalize_test

// What voice/field_tags_test.go's table cannot hold: tags that are mistakes, and
// what only Go has (embedded structs, []byte, json:",string", computed
// descriptions by method). Every text about Python was read off the pinned SDK.

import (
	"context"
	"encoding/json"
	"fmt"
	"maps"
	"reflect"
	"strings"
	"testing"
	"time"

	voqalize "github.com/voqalize/voqalize-go"
	"github.com/voqalize/voqalize-go/internal/pyjson"
	"github.com/voqalize/voqalize-go/voice"
	"github.com/voqalize/voqalize-go/wire"
)

// parsed reads payload as an event of e's type, whose name is read_event.
func parsed(t *testing.T, e voqalize.AppEvent, payload string) (voqalize.AppEvent, bool) {
	t.Helper()
	set, err := voqalize.NewAppEvents(e)
	if err != nil {
		t.Fatal(err)
	}
	return set.Parse(context.Background(), voqalize.RTVIMessage{
		Type: wire.RTVITypeUIEvent, Data: wire.JSON(`{"event": "read_event", "payload": ` + payload + `}`),
	})
}

// property is one field of v's schema, as JSON.
func property(t *testing.T, v any, name string) string {
	t.Helper()
	raw, err := voqalize.JSONSchema(v)
	if err != nil {
		t.Fatal(err)
	}
	tree, _ := pyjson.Parse(raw)
	props, _ := tree.(pyjson.Object).Get("properties")
	field, ok := props.(pyjson.Object).Get(name)
	if !ok {
		return ""
	}
	text, _ := pyjson.Dump(field)
	return string(text)
}

// newTool is NewTool of A, or what it panics with.
func newTool[A any]() (tool voice.Tool, panicked string) {
	defer func() {
		if p := recover(); p != nil {
			panicked = fmt.Sprint(p)
		}
	}()
	return voice.NewTool("t", "T.", func(_ context.Context, _ *voqalize.Session, a A) (any, error) { return a, nil }), ""
}

// refusedAtStart checks that each way of handing type T to the SDK says want.
func refusedAtStart[T any](t *testing.T, want ...string) {
	t.Helper()
	_, schemaErr := voqalize.JSONSchema(*new(T))
	_, eventsErr := voqalize.NewAppEvents(*new(T))
	_, toolErr := newTool[T]()
	for how, text := range map[string]string{
		"JSONSchema": fmt.Sprint(schemaErr), "NewAppEvents": fmt.Sprint(eventsErr), "NewTool": toolErr,
	} {
		for _, w := range want {
			if !strings.Contains(text, w) {
				t.Errorf("%s: %s\nwant it to say %s", how, text, w)
			}
		}
	}
}

func TestAMisspelledTagIsFoundAtStart(t *testing.T) {
	refusedAtStart[struct {
		V int `json:"v" defualt:"1"`
	}](t, `field V, tag defualt:"1": is default meant?`)
	refusedAtStart[struct {
		V int `json:"v" Default:"1"`
	}](t, `tag Default:"1": is default meant?`)
	refusedAtStart[struct {
		V int `json:"v" limit:"ge=1"`
	}](t, `tag limit:"ge=1": is limits meant?`)
	refusedAtStart[struct {
		V int `json:"v" limitss:"ge=1"`
	}](t, `tag limitss:"ge=1": is limits meant?`)
	refusedAtStart[struct {
		V int `json:"v" LIMITS:"ge=1"`
	}](t, `is limits meant?`)
	refusedAtStart[struct {
		V []int `json:"v" defaultFactory:"[]"`
	}](t, `is default_factory meant?`)
	refusedAtStart[struct {
		V []struct {
			W int `json:"w" defalt:"1"`
		} `json:"v"`
	}](t, `is default meant?`)
}

func TestOtherLibrariesTagsAreLeftAlone(t *testing.T) {
	type Row struct {
		V int `json:"v" limit:"10" envDefault:"a,b" default_value:"x" gorm:"default:now()" validate:"min=1" db:"v" mapstructure:"v"`
		// A tag beside the one it resembles is no slip.
		W int `json:"w" default:"1" Default:"other"`
		// Fields the SDK never reads.
		X int `json:"-" default:"a,b"`
		Y int `json:"y" jsonschema:"-" default:"a,b"`
		z int `default:"a,b"`
	}
	if _, err := voqalize.JSONSchema(Row{z: 1}); err != nil {
		t.Error(err)
	}
	if _, err := voqalize.NewAppEvents(Row{}); err != nil {
		t.Error(err)
	}
	if _, p := newTool[Row](); p != "" {
		t.Error(p)
	}
}

// ownReader reads itself, so its tags are its own.
type ownReader struct {
	N int `json:"n" default:"a,b"`
}

func (*ownReader) UnmarshalJSON([]byte) error { return nil }
func (ownReader) MarshalJSON() ([]byte, error) {
	return []byte("1"), nil
}

func TestATypeThatReadsItselfKeepsItsTags(t *testing.T) {
	type Holder struct {
		V ownReader `json:"v"`
	}
	if _, err := voqalize.NewAppEvents(Holder{}); err != nil {
		t.Error(err)
	}
	if _, err := voqalize.JSONSchema(Holder{}); err != nil {
		t.Error(err)
	}
}

func TestATagInAnotherLibrarysMeaningSaysWhatToDo(t *testing.T) {
	const say = "if this one is for another library, give the SDK a type of its own"
	refusedAtStart[struct {
		V []string `json:"v" default:"a,b"`
	}](t, `field V, tag default:"a,b": not JSON`, say)
	refusedAtStart[struct {
		V time.Duration `json:"v" default:"5s"`
	}](t, `tag default:"5s": not JSON`, say)
	refusedAtStart[struct {
		V int `json:"v" limits:"cpu"`
	}](t, `tag limits:"cpu"`, say)
}

type mood string

func (mood) JSONSchemaEnum() []any { return []any{"calm", "cross"} }

func TestALimitThatCannotHoldIsAnError(t *testing.T) {
	refusedAtStart[struct {
		V int `json:"v" limits:"ge=1,ge=2"`
	}](t, "ge twice")
	refusedAtStart[struct {
		V string `json:"v" limits:"min_length=-1"`
	}](t, "min_length=-1 is not a limit of a string")
	refusedAtStart[struct {
		V int `json:"v" limits:"ge=1.5"`
	}](t, "ge=1.5 is not a limit of a int")
	refusedAtStart[struct {
		V []int `json:"v" limits:"max_length=1.5"`
	}](t, "max_length=1.5 is not a limit")
	refusedAtStart[struct {
		V mood `json:"v" limits:"min_length=1"`
	}](t, "has no limits")
}

type readNested struct {
	V struct {
		N int `json:"n" limits:"ge=1"`
	} `json:"v" default:"{\"n\": 0}"`
}

func (readNested) EventName() string { return "read_event" }

// Python validates no default, whatever it holds.
func TestADefaultsOwnFieldsAreNotLimited(t *testing.T) {
	if got, ok := parsed(t, readNested{}, `{}`); !ok || got.(readNested).V.N != 0 {
		t.Errorf("%+v %v", got, ok)
	}
	if got, ok := parsed(t, readNested{}, `{"v": {"n": 0}}`); ok {
		t.Errorf("a sent value outside the limits was read: %+v", got)
	}
	tool, p := newTool[readNested]()
	if p != "" {
		t.Fatal(p)
	}
	if _, err := tool.Call(context.Background(), nil, nil); err != nil {
		t.Error(err)
	}
}

type (
	Inner struct {
		V int `json:"v"`
		W int `json:"w"`
	}
	hiddenAfter struct {
		Inner
		V int `json:"v" jsonschema:"-"`
	}
	hiddenBefore struct {
		V int `json:"v" jsonschema:"-"`
		*Inner
	}
	replaced struct {
		Inner
		V string `json:"v"`
	}
)

func (hiddenAfter) EventName() string  { return "read_event" }
func (hiddenBefore) EventName() string { return "read_event" }
func (replaced) EventName() string     { return "read_event" }

func TestAnOuterFieldHidesTheEmbeddedOneOfItsName(t *testing.T) {
	for _, e := range []voqalize.AppEvent{hiddenAfter{}, hiddenBefore{}} {
		if got := property(t, e, "v"); got != "" {
			t.Errorf("%T declares v: %s", e, got)
		}
		if got, ok := parsed(t, e, `{"v": 7, "w": 1}`); ok {
			t.Errorf("%T: a sender filled v: %+v", e, got)
		}
		if _, ok := parsed(t, e, `{"w": 1}`); !ok {
			t.Errorf("%T: refused without v", e)
		}
	}
	got, ok := parsed(t, replaced{}, `{"v": "hi", "w": 1}`)
	if want := (replaced{Inner: Inner{W: 1}, V: "hi"}); !ok || got != want {
		t.Errorf("%+v %v", got, ok)
	}
}

type readBytes struct {
	V []byte  `json:"v" limits:"min_length=1,max_length=3"`
	P *[]byte `json:"p" default:"null" limits:"max_length=1"`
}

func (readBytes) EventName() string { return "read_event" }

// pydantic counts a bytes field's limits in bytes: "Data should have at most 3
// bytes" for "हि" (6) and "abcd", at least 1 for "".
func TestLimitsOfBytesAreCountedInBytes(t *testing.T) {
	if got := property(t, readBytes{}, "v"); got != `{"format": "base64", "maxLength": 3, "minLength": 1, "title": "V", "type": "string"}` {
		t.Error(got)
	}
	for payload, ok := range map[string]bool{
		`{"v": "abc"}`: true, `{"v": "a", "p": "b"}`: true, `{"v": "abcd"}`: false, `{"v": "हि"}`: false, `{"v": ""}`: false, `{"v": "a", "p": "bc"}`: false,
	} {
		if _, read := parsed(t, readBytes{}, payload); read != ok {
			t.Errorf("%s read: %v", payload, read)
		}
	}
	tool, _ := newTool[readBytes]()
	for text, want := range map[string]string{
		`{"v": "abcd"}`: "data should have at most 3 bytes", `{"v": ""}`: "data should have at least 1 byte",
	} {
		if _, err := tool.Call(context.Background(), nil, json.RawMessage(text)); err == nil || !strings.HasSuffix(err.Error(), want) {
			t.Errorf("%s: %v", text, err)
		}
	}
}

type (
	treeOnce struct {
		Kids []treeOnce `json:"kids" default:"[{\"kids\": []}]"`
	}
	treeForever struct {
		Kids []treeForever `json:"kids" default:"[{}, {}]"`
	}
	ping struct {
		Pong *pong `json:"pong" default:"{}"`
	}
	pong struct {
		Ping []ping `json:"ping" default:"[{}]"`
	}
)

func (treeOnce) EventName() string { return "read_event" }

func TestADefaultOfItsOwnType(t *testing.T) {
	got, ok := parsed(t, treeOnce{}, `{}`)
	if want := (treeOnce{Kids: []treeOnce{{Kids: []treeOnce{}}}}); !ok || !reflect.DeepEqual(got, want) {
		t.Errorf("%+v %v", got, ok)
	}
	// Python's text for class Node(BaseModel): kids: list["Node"] = [{"kids": []}].
	raw, err := voqalize.JSONSchema(treeOnce{})
	if want := `"properties": {"kids": {"default": [{"kids": []}], "items": {"$ref": "#/$defs/treeOnce"}, "title": "Kids", "type": "array"}}`; err != nil || !strings.Contains(string(raw), want) {
		t.Errorf("%s %v", raw, err)
	}
	refusedAtStart[struct {
		V treeForever `json:"v"`
	}](t, "the default contains itself")
	refusedAtStart[struct {
		V ping `json:"v"`
	}](t, "the default contains itself")
}

type readQuoted struct {
	N int   `json:"n,string" default:"3" limits:"ge=1"`
	B *bool `json:"b,string" default:"null"`
	F bool  `json:"f,string" default:"true"`
}

func (readQuoted) EventName() string { return "read_event" }

func TestAStringFieldsDefaultIsAString(t *testing.T) {
	for name, want := range map[string]string{
		"n": `{"default": "3", "title": "N", "type": "string"}`,
		"b": `{"anyOf": [{"type": "string"}, {"type": "null"}], "default": null, "title": "B"}`,
		"f": `{"default": "true", "title": "F", "type": "string"}`,
	} {
		if got := property(t, readQuoted{}, name); got != want {
			t.Errorf("%s: %s", name, got)
		}
	}
	if got, ok := parsed(t, readQuoted{}, `{}`); !ok || got != (readQuoted{N: 3, F: true}) {
		t.Errorf("%+v %v", got, ok)
	}
	if _, ok := parsed(t, readQuoted{}, `{"n": "0"}`); ok {
		t.Error("the limit is not obeyed")
	}
}

// ─── Descriptions by method ──────────────────────────────────────────────────

var catalogue = map[string]string{"x": "The x, computed."}

type (
	Base struct {
		X int `json:"x" jsonschema:"The x, written."`
		Q int `json:"q" jsonschema:"The q, written."`
	}
	Side struct {
		Z int `json:"z"`
	}
	both struct {
		Base
		*Side
		Own int `json:"own"`
	}
	bothAndOwn struct {
		Base
		Side
		Own int `json:"own"`
	}
	overBase struct {
		Base
		X string `json:"x" jsonschema:"Mine."`
	}
	wrongName struct {
		X int `json:"x"`
	}
	wrongBelow struct{ wrongName }
	aside      struct {
		W int `json:"w"`
	}
	// The methods of these are promoted from below embedded pointers.
	byPointer  struct{ *Base }
	byPointers struct{ *byPointer }
	byHidden   struct{ *aside }
	loop       struct {
		*loop
		*aside
	}
)

func (aside) JSONSchemaDescription() string { return "Aside." }
func (aside) EventName() string             { return "read_event" }
func (aside) JSONSchemaFieldDescriptions() map[string]string {
	return map[string]string{"w": "The w."}
}

func (Base) JSONSchemaFieldDescriptions() map[string]string { return catalogue }
func (Side) JSONSchemaFieldDescriptions() map[string]string { return map[string]string{"z": "The z."} }
func (bothAndOwn) JSONSchemaFieldDescriptions() map[string]string {
	return map[string]string{"own": "The own.", "z": "The outer z."}
}
func (wrongName) JSONSchemaFieldDescriptions() map[string]string {
	return map[string]string{"y": "No such field."}
}

func TestComputedDescriptions(t *testing.T) {
	kept := maps.Clone(catalogue)
	for _, c := range []struct {
		v          any
		name, want string
	}{
		{Base{}, "x", "The x, computed."}, {Base{}, "q", "The q, written."},
		{both{}, "x", "The x, computed."}, {both{}, "z", "The z."}, {both{}, "own", ""},
		{bothAndOwn{}, "x", "The x, computed."}, {bothAndOwn{}, "z", "The outer z."}, {bothAndOwn{}, "own", "The own."},
		{byPointer{}, "x", "The x, computed."}, {byPointers{}, "x", "The x, computed."},
		{byHidden{}, "w", "The w."}, {loop{}, "w", "The w."},
		{overBase{}, "x", "Mine."}, {overBase{}, "q", "The q, written."},
	} {
		var schema struct{ Description string }
		if err := json.Unmarshal([]byte(property(t, c.v, c.name)), &schema); err != nil || schema.Description != c.want {
			t.Errorf("%T.%s: %q, want %q (%v)", c.v, c.name, schema.Description, c.want, err)
		}
	}
	if !maps.Equal(catalogue, kept) {
		t.Errorf("the program's own map was changed: %v", catalogue)
	}
	for _, v := range []any{wrongName{}, wrongBelow{}} {
		if _, err := voqalize.JSONSchema(v); err == nil || !strings.Contains(err.Error(), `names "y", which is not a field`) {
			t.Errorf("%T: %v", v, err)
		}
	}
}

// ─── Closed sets ─────────────────────────────────────────────────────────────

// shade is an enum that is an int in Go and a word on the wire.
type shade int

const (
	light shade = iota
	dark
)

func (shade) JSONSchemaEnum() []any { return []any{light, dark} }
func (s shade) MarshalText() ([]byte, error) {
	return []byte([]string{"light", "dark"}[s]), nil
}
func (s *shade) UnmarshalText(text []byte) error {
	switch string(text) {
	case "light":
		*s = light
	case "dark":
		*s = dark
	default:
		return fmt.Errorf("no shade %q", text)
	}
	return nil
}

type readShade struct {
	V shade `json:"v"`
}

func (readShade) EventName() string { return "read_event" }

func TestAnEnumWithItsOwnText(t *testing.T) {
	tool, _ := newTool[readShade]()
	for payload, ok := range map[string]bool{`{"v": "dark"}`: true, `{"v": "black"}`: false, `{"v": 1}`: false} {
		got, read := parsed(t, readShade{}, payload)
		if read != ok || ok && got != (readShade{V: dark}) {
			t.Errorf("event %s: %+v %v", payload, got, read)
		}
		if _, err := tool.Call(context.Background(), nil, json.RawMessage(payload)); (err == nil) != ok {
			t.Errorf("tool %s: %v", payload, err)
		}
	}
}

type grade int

func (grade) JSONSchemaEnum() []any { return []any{1, 2} }

type readGrades struct {
	V map[grade]int `json:"v" default:"{\"2\": 5}"`
}

func (readGrades) EventName() string { return "read_event" }

// JSON writes a key as text only, so that is how a default writes a number's.
func TestADefaultKeyedByAnIntegerEnum(t *testing.T) {
	want := readGrades{V: map[grade]int{2: 5}}
	if got, ok := parsed(t, readGrades{}, `{}`); !ok || !reflect.DeepEqual(got, want) {
		t.Errorf("%+v %v", got, ok)
	}
	tool, p := newTool[readGrades]()
	if p != "" {
		t.Fatal(p)
	}
	if got, err := tool.Call(context.Background(), nil, nil); err != nil || !reflect.DeepEqual(got, want) {
		t.Errorf("%+v %v", got, err)
	}
	refusedAtStart[struct {
		V map[grade]int `json:"v" default:"{\"3\": 5}"`
	}](t, "input should be 1 or 2")
}

func TestAMethodFromBelowAnEmbeddedPointer(t *testing.T) {
	raw, err := voqalize.JSONSchema(byHidden{})
	if err != nil || !strings.Contains(string(raw), `"description": "Aside."`) {
		t.Errorf("%s %v", raw, err)
	}
	if _, p := newTool[byHidden](); p != "" {
		t.Error(p)
	}
	if _, err := voqalize.NewAppEvents(byHidden{}); err != nil {
		t.Error(err)
	}
}

type onlyTrue bool

func (onlyTrue) JSONSchemaEnum() []any { return []any{true} }

type readOnlyTrue struct {
	V onlyTrue `json:"v"`
}

func (readOnlyTrue) EventName() string { return "read_event" }

// class V(Enum): YES = True, which pydantic looks up by value and does not read
// as a bool first.
func TestAnEnumOfBools(t *testing.T) {
	for value, want := range map[string]bool{
		"true": true, "1": true, "1.0": true, "false": false, "0": false, `"true"`: false, `"1"`: false, "null": false,
	} {
		if got, ok := parsed(t, readOnlyTrue{}, `{"v": `+value+`}`); ok != want {
			t.Errorf("%s: %v %v", value, got, ok)
		}
	}
}

// Tools can be built on every turn, and each tag of theirs is looked at.
func TestReadingTagsCopiesNothing(t *testing.T) {
	type Row struct {
		Q string `json:"q,omitempty" jsonschema:"What to look for." db:"q"`
	}
	type Bare struct {
		Q string `json:"q,omitempty"`
	}
	build := func(v any) func() { return func() { _, _ = voqalize.JSONSchema(v) } }
	tagged, bare := testing.AllocsPerRun(100, build(Row{})), testing.AllocsPerRun(100, build(Bare{}))
	if tagged > bare+6 { // the description's own
		t.Errorf("%v allocations with tags, %v without", tagged, bare)
	}
}
