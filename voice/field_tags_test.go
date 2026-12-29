package voice_test

// The struct tags voqalize.JSONSchema documents (default, default_factory,
// limits, jsonschema:"-"), held to the pinned Python SDK by a table: each type
// below is the twin of a class of testdata/field_tags/gen.py. Declarations are
// compared byte for byte as each provider is sent them, and every argument
// text is read as Python reads it.

import (
	"bytes"
	"context"
	"encoding/json"
	"iter"
	"os"
	"os/exec"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"google.golang.org/genai"

	"github.com/voqalize/voqalize-go"
	"github.com/voqalize/voqalize-go/gemini"
	"github.com/voqalize/voqalize-go/internal/pyjson"
	"github.com/voqalize/voqalize-go/voice"
	"github.com/voqalize/voqalize-go/wire"
)

type (
	Tone  string
	Level int
	Only  string
	Ratio float64
)

func (Tone) JSONSchemaEnum() []any  { return []any{"soft", "firm"} }
func (Level) JSONSchemaEnum() []any { return []any{1, 2} }
func (Only) JSONSchemaEnum() []any  { return []any{"one"} }
func (Ratio) JSONSchemaEnum() []any { return []any{0.5, Ratio(2)} }

type (
	DefStr struct {
		V string `json:"v" default:"other"`
	}
	DefStrQuoted struct {
		V string `json:"v" default:"say \"hi\", हि 5"`
	}
	DefInt struct {
		V int `json:"v" default:"3"`
	}
	DefFloat struct {
		V float64 `json:"v" default:"0.5"`
	}
	DefFloatInt struct {
		V float64 `json:"v" default:"1"`
	}
	DefFloatWhole struct {
		V float64 `json:"v" default:"1.0"`
	}
	DefBool struct {
		V bool `json:"v" default:"true"`
	}
	DefNone struct {
		V *string `json:"v" default:"null"`
	}
	DefOptStr struct {
		V *string `json:"v" default:"x"`
	}
	DefOptInt struct {
		V *int `json:"v" default:"7"`
	}
	DefList struct {
		V []string `json:"v" default:"[]"`
	}
	DefListFull struct {
		V []int `json:"v" default:"[1, 2]"`
	}
	DefListNone struct {
		V *[]string `json:"v" default:"null"`
	}
	DefDict struct {
		V map[string]int `json:"v" default:"{\"a\": 1}"`
	}
	FacList struct {
		V []string `json:"v" default_factory:"[]"`
	}
	FacListFull struct {
		V []string `json:"v" default_factory:"[\"a\"]"`
	}
	FacDict struct {
		V map[string]int `json:"v" default_factory:"{}"`
	}
	FacStr struct {
		V string `json:"v" default_factory:"made"`
	}

	ReqLit struct {
		V Tone `json:"v"`
	}
	ReqOptLit struct {
		V *Tone `json:"v"`
	}
	DefLit struct {
		V Tone `json:"v" default:"firm"`
	}
	DefLitNone struct {
		V *Tone `json:"v" default:"null"`
	}
	DefLitOpt struct {
		V *Tone `json:"v" default:"soft"`
	}
	DefLitInt struct {
		V Level `json:"v" default:"2"`
	}
	OneLit struct {
		V Only `json:"v"`
	}
	ListLit struct {
		V []Tone `json:"v" jsonschema:"Each tone."`
	}
	ListLitNone struct {
		V *[]Tone `json:"v" default:"null"`
	}
	DictLit struct {
		V map[string]Tone `json:"v"`
	}
	DescLit struct {
		V *Tone `json:"v" default:"null" jsonschema:"Which tone."`
	}

	IntGeLe struct {
		V int `json:"v" default:"1" limits:"ge=1,le=20"`
	}
	IntGtLt struct {
		V int `json:"v" limits:"gt=1,lt=3"`
	}
	IntOptGe struct {
		V *int `json:"v" default:"null" limits:"ge=1,le=5"`
	}
	IntReqOpt struct {
		V *int `json:"v" limits:"ge=1"`
	}
	IntBadDef struct {
		V int `json:"v" default:"0" limits:"ge=1"`
	}
	FloatGeLe struct {
		V float64 `json:"v" limits:"ge=0.5,le=2"`
	}
	FloatGtLt struct {
		V float64 `json:"v" limits:"gt=0,lt=2.5"`
	}
	StrLen struct {
		V string `json:"v" limits:"min_length=1,max_length=3"`
	}
	StrOptLen struct {
		V *string `json:"v" default:"null" limits:"max_length=3"`
	}
	ListLen struct {
		V []int `json:"v" limits:"min_length=1,max_length=2"`
	}
	ListOptLen struct {
		V *[]int `json:"v" default:"null" limits:"min_length=1"`
	}
	FacListLen struct {
		V []int `json:"v" default_factory:"[]" limits:"max_length=2"`
	}
	DictLen struct {
		V map[string]int `json:"v" limits:"min_length=1,max_length=1"`
	}
	UintLen struct {
		V uint8 `json:"v" default:"3" limits:"ge=2,lt=20"`
	}
	MsLen struct {
		V time.Duration `json:"v" unit:"ms" default:"5" limits:"ge=2,lt=20"`
	}
	KeyLit struct {
		V map[Tone]int `json:"v"`
	}
	KeyLitOne struct {
		V map[Only]any `json:"v"`
	}
	KeyLitInt struct {
		V map[Level]int `json:"v"`
	}
	DefDeep struct {
		V map[string]map[string]int `json:"v" default:"{\"z\": {\"y\": 1, \"b\": 2}, \"a\": {}}"`
	}
	DefObjects struct {
		V []map[string]map[string]int `json:"v" default:"[{\"z\": {\"y\": 1, \"b\": 2}, \"a\": {}}]"`
	}

	Leaf struct {
		X    int      `json:"x" default:"1" limits:"ge=1" jsonschema:"How many."`
		Tone Tone     `json:"tone" default:"soft"`
		Tags []string `json:"tags" default_factory:"[]"`
	}
	Nested struct {
		V Leaf `json:"v"`
	}
	NestedNone struct {
		V *Leaf `json:"v" default:"null" jsonschema:"Maybe a leaf."`
	}
	NestedFac struct {
		V Leaf `json:"v" default_factory:"{}"`
	}
	NestedList struct {
		V []Leaf `json:"v" limits:"min_length=1"`
	}
	Computed struct {
		V     int `json:"v" default:"2"`
		Total int `json:"total" jsonschema:"-"`
	}
	ComputedAct struct {
		V     int `json:"v" default:"2"`
		Total int `json:"total" jsonschema:"-"`
	}
	Empty     struct{ voice.EmptyModel }
	EmptyDoc  struct{ voice.EmptyModel }
	EmptyAct  struct{ voice.EmptyModel }
	Described struct {
		V *string `json:"v" default:"null"`
	}
	Act struct {
		V    Tone    `json:"v" default:"firm"`
		N    int     `json:"n" default:"1" limits:"ge=1"`
		Note *string `json:"note" default:"null"`
	}
	LeafEvent struct {
		V      int    `json:"v" default:"3" limits:"ge=1,le=9"`
		Leaf   Leaf   `json:"leaf" default_factory:"{}"`
		Leaves []Leaf `json:"leaves" default_factory:"[]"`
	}
	PlainEvent struct {
		V    int      `json:"v" default:"3" limits:"ge=1,le=9"`
		Note *string  `json:"note" default:"null" limits:"max_length=2"`
		Path []string `json:"path" default_factory:"[]" limits:"max_length=2"`
	}
	TabEvent struct {
		V     Tone   `json:"v"`
		Other *Tone  `json:"other" default:"null"`
		Level Level  `json:"level" default:"1"`
		Tones []Tone `json:"tones" default_factory:"[]"`
	}
	LevelEvent struct {
		V Level `json:"v"`
	}
	LevelsEvent struct {
		V *[]Level `json:"v" default:"null"`
	}
	RatioEvent struct {
		V Ratio `json:"v"`
	}
	KeyEvent struct {
		V map[Level]int `json:"v"`
	}
	KeyToneEvent struct {
		V map[Tone]int `json:"v"`
	}

	Result struct {
		N     int      `json:"n" default:"3" limits:"ge=1"`
		Tone  Tone     `json:"tone" default:"soft"`
		Names []string `json:"names" default_factory:"[]" limits:"max_length=2"`
		Leaf  Leaf     `json:"leaf"`
		Why   string   `json:"why" jsonschema:"In a word."`
		Total int      `json:"total" jsonschema:"-"`
	}
)

func (LevelEvent) EventName() string         { return "level_event" }
func (LevelsEvent) EventName() string        { return "levels_event" }
func (RatioEvent) EventName() string         { return "ratio_event" }
func (KeyEvent) EventName() string           { return "key_event" }
func (KeyToneEvent) EventName() string       { return "key_tone_event" }
func (Result) JSONSchemaDescription() string { return "What it found." }

func (Leaf) JSONSchemaDescription() string     { return "A leaf." }
func (ComputedAct) ActionName() string         { return "computed_act" }
func (EmptyDoc) JSONSchemaDescription() string { return "Nothing to say." }
func (EmptyAct) JSONSchemaDescription() string { return "End it." }
func (EmptyAct) ActionName() string            { return "empty_act" }
func (Act) ActionName() string                 { return "act" }
func (LeafEvent) EventName() string            { return "leaf_event" }
func (PlainEvent) EventName() string           { return "plain_event" }
func (TabEvent) EventName() string             { return "tab_event" }
func (Described) JSONSchemaFieldDescriptions() map[string]string {
	return map[string]string{"v": "One of: " + strings.Join([]string{"a", "b"}, ", ") + "."}
}

// twin is one Go type: the tool that takes it, and the value to describe it by.
type twin struct {
	tool  voice.Tool
	value any
}

func twinOf[A any]() twin {
	return twin{value: *new(A), tool: voice.NewTool("show", "Show.",
		func(_ context.Context, _ *voqalize.Session, a A) (A, error) { return a, nil })}
}

var twins = map[string]twin{
	"DefStr": twinOf[DefStr](), "DefStrQuoted": twinOf[DefStrQuoted](), "DefInt": twinOf[DefInt](),
	"DefFloat": twinOf[DefFloat](), "DefFloatInt": twinOf[DefFloatInt](), "DefFloatWhole": twinOf[DefFloatWhole](),
	"DefBool": twinOf[DefBool](), "DefNone": twinOf[DefNone](), "DefOptStr": twinOf[DefOptStr](),
	"DefOptInt": twinOf[DefOptInt](), "DefList": twinOf[DefList](), "DefListFull": twinOf[DefListFull](),
	"DefListNone": twinOf[DefListNone](), "DefDict": twinOf[DefDict](), "FacList": twinOf[FacList](),
	"FacListFull": twinOf[FacListFull](), "FacDict": twinOf[FacDict](), "FacStr": twinOf[FacStr](),
	"ReqLit": twinOf[ReqLit](), "ReqOptLit": twinOf[ReqOptLit](), "DefLit": twinOf[DefLit](),
	"DefLitNone": twinOf[DefLitNone](), "DefLitOpt": twinOf[DefLitOpt](), "DefLitInt": twinOf[DefLitInt](),
	"OneLit": twinOf[OneLit](), "ListLit": twinOf[ListLit](), "ListLitNone": twinOf[ListLitNone](),
	"DictLit": twinOf[DictLit](), "DescLit": twinOf[DescLit](), "IntGeLe": twinOf[IntGeLe](),
	"IntGtLt": twinOf[IntGtLt](), "IntOptGe": twinOf[IntOptGe](), "IntReqOpt": twinOf[IntReqOpt](),
	"IntBadDef": twinOf[IntBadDef](), "FloatGeLe": twinOf[FloatGeLe](), "FloatGtLt": twinOf[FloatGtLt](),
	"StrLen": twinOf[StrLen](), "StrOptLen": twinOf[StrOptLen](), "ListLen": twinOf[ListLen](),
	"ListOptLen": twinOf[ListOptLen](), "FacListLen": twinOf[FacListLen](), "DictLen": twinOf[DictLen](),
	"Nested": twinOf[Nested](), "NestedNone": twinOf[NestedNone](), "NestedFac": twinOf[NestedFac](),
	"NestedList": twinOf[NestedList](), "Computed": twinOf[Computed](), "ComputedAct": twinOf[ComputedAct](),
	"Empty": twinOf[Empty](), "EmptyDoc": twinOf[EmptyDoc](), "EmptyAct": twinOf[EmptyAct](),
	"Described": twinOf[Described](), "Act": twinOf[Act](), "LeafEvent": twinOf[LeafEvent](),
	"PlainEvent": twinOf[PlainEvent](), "TabEvent": twinOf[TabEvent](),
	"UintLen": twinOf[UintLen](), "MsLen": twinOf[MsLen](), "KeyLit": twinOf[KeyLit](),
	"KeyLitOne": twinOf[KeyLitOne](), "KeyLitInt": twinOf[KeyLitInt](), "DefDeep": twinOf[DefDeep](),
	"DefObjects": twinOf[DefObjects](), "LevelEvent": twinOf[LevelEvent](), "LevelsEvent": twinOf[LevelsEvent](),
	"RatioEvent": twinOf[RatioEvent](), "KeyEvent": twinOf[KeyEvent](), "KeyToneEvent": twinOf[KeyToneEvent](),
}

type fieldTagModel struct {
	Name, Gemini, OpenAI, Schema string
	Reads                        map[string]*string
}

type fieldTagFile struct {
	Models []fieldTagModel
	// What google-genai declares for a Python signature, and for what it returns.
	Params, Results map[string]string
}

const fieldTagTable = "testdata/field_tags/python.json"

func fieldTagTables(t *testing.T) fieldTagFile {
	t.Helper()
	raw, err := os.ReadFile(fieldTagTable)
	if err != nil {
		t.Fatal(err)
	}
	if py := os.Getenv("PARITY_PYTHON"); py != "" {
		if !strings.HasPrefix(py, "/") {
			py = "parity/.venv/bin/python"
		}
		cmd := exec.Command(py, "-B", "voice/testdata/field_tags/gen.py")
		cmd.Dir = ".."
		cmd.Stderr = os.Stderr
		now, err := cmd.Output()
		if err != nil {
			t.Fatal(err)
		}
		if os.Getenv("PARITY_WRITE_RESULTS") == "1" {
			if err := os.WriteFile(fieldTagTable, now, 0o644); err != nil {
				t.Fatal(err)
			}
			raw = now
		}
		if !bytes.Equal(raw, now) {
			t.Fatalf("%s is stale: regenerate it (PARITY_WRITE_RESULTS=1)", fieldTagTable)
		}
	}
	var file fieldTagFile
	if err := json.Unmarshal(raw, &file); err != nil {
		t.Fatal(err)
	}
	if len(file.Models) != len(twins) {
		t.Fatalf("%d classes in the table, %d Go twins", len(file.Models), len(twins))
	}
	return file
}

// configs is a Gemini that keeps what it was asked with and answers nothing.
type configs struct{ last *genai.GenerateContentConfig }

func (c *configs) GenerateContentStream(_ context.Context, _ string, _ []*genai.Content, cfg *genai.GenerateContentConfig) iter.Seq2[*genai.GenerateContentResponse, error] {
	c.last = cfg
	return func(func(*genai.GenerateContentResponse, error) bool) {}
}

type mute struct{}

func (mute) Start() (int64, error) { return 1, nil }
func (mute) Chunk(string) error    { return nil }
func (mute) End() error            { return nil }

func geminiParameters(t *testing.T, tool voice.Tool) string {
	t.Helper()
	raw, _ := geminiDeclaration(t, tool).ParametersJsonSchema.(json.RawMessage)
	return string(raw)
}

func geminiDeclaration(t *testing.T, tool voice.Tool) *genai.FunctionDeclaration {
	t.Helper()
	model := &configs{}
	b := gemini.New(model, gemini.Options{Tools: func() []voice.Tool { return []voice.Tool{tool} }})
	if err := b.OnUserMessage(context.Background(), nil, voqalize.UserMessage{Text: "hi"}, mute{}); err != nil {
		t.Fatal(err)
	}
	return model.last.Tools[0].FunctionDeclarations[0]
}

func TestFieldTagsAreDeclaredAsPydanticDeclaresThem(t *testing.T) {
	for _, m := range fieldTagTables(t).Models {
		tw := twins[m.Name]
		if got := geminiParameters(t, tw.tool); m.Gemini != "" && got != m.Gemini {
			t.Errorf("%s on Gemini\n got %s\nwant %s", m.Name, got, m.Gemini)
		}
		if got := string(tw.tool.Parameters); m.OpenAI != "" && got != m.OpenAI {
			t.Errorf("%s on OpenAI\n got %s\nwant %s", m.Name, got, m.OpenAI)
		}
		if m.Schema == "" {
			continue
		}
		if got, err := voqalize.JSONSchema(tw.value); err != nil || string(got) != m.Schema {
			t.Errorf("%s by JSONSchema (%v)\n got %s\nwant %s", m.Name, err, got, m.Schema)
		}
	}
}

func TestFieldTagsAreReadAsPydanticReadsThem(t *testing.T) {
	n := 0
	for _, m := range fieldTagTables(t).Models {
		for text, want := range m.Reads {
			if want != nil && *want == "skipped" {
				continue
			}
			n++
			got, err := readTwin(t, twins[m.Name], text)
			switch {
			case want == nil && err == nil:
				t.Errorf("%s %s: Python refuses it, Go read %s", m.Name, text, got)
			case want != nil && err != nil:
				t.Errorf("%s %s: Python reads %s, Go refuses: %v", m.Name, text, *want, err)
			case m.Name == "DefFloatInt" && got == `{"v": 1.0}` && *want == `{"v": 1}`:
				// Python keeps the int a float field defaults to; a Go float is a float.
			case want != nil && !sameTree(t, got, dropComputed(*want)):
				t.Errorf("%s %s\n got %s\nwant %s", m.Name, text, got, *want)
			}
		}
	}
	if n < 3000 {
		t.Fatalf("only %d texts", n)
	}
}

type refused struct{}

func (refused) Error() string { return "the event was refused" }

// readTwin reads text as the twin's tool does, or as an event set does for an
// event, and returns what a dispatch of the value would send.
func readTwin(t *testing.T, tw twin, text string) (string, error) {
	t.Helper()
	var got any
	if n, ok := tw.value.(interface{ EventName() string }); ok {
		set, err := voqalize.NewAppEvents(tw.value)
		if err != nil {
			t.Fatal(err)
		}
		data := `{"event": "` + n.EventName() + `", "payload": ` + text + `}`
		if got, ok = set.Parse(context.Background(), voqalize.RTVIMessage{Type: wire.RTVITypeUIEvent, Data: wire.JSON(data)}); !ok {
			return "", refused{}
		}
	} else {
		var err error
		if got, err = tw.tool.Call(context.Background(), nil, json.RawMessage(text)); err != nil {
			return "", err
		}
	}
	raw, err := voqalize.ActionPayload(got)
	if err != nil {
		t.Fatal(err)
	}
	return dropComputed(string(raw)), nil
}

// dropComputed leaves out the total, which the brain computes and Go leaves 0.
func dropComputed(text string) string {
	tree, _ := pyjson.Parse([]byte(text))
	obj, _ := tree.(pyjson.Object)
	raw, _ := pyjson.Dump(slices.DeleteFunc(obj, func(m pyjson.Member) bool { return m.Key == "total" }))
	return string(raw)
}

// sameTree compares two JSON texts, an object's order aside (a Go map has none).
func sameTree(t *testing.T, a, b string) bool {
	t.Helper()
	x, err1 := pyjson.Parse([]byte(a))
	y, err2 := pyjson.Parse([]byte(b))
	if err1 != nil || err2 != nil {
		t.Fatal(err1, err2)
	}
	return reflect.DeepEqual(sorted(x), sorted(y))
}

func sorted(tree any) any {
	switch n := tree.(type) {
	case pyjson.Object:
		slices.SortFunc(n, func(a, b pyjson.Member) int { return strings.Compare(a.Key, b.Key) })
		for i := range n {
			n[i].Value = sorted(n[i].Value)
		}
	case []any:
		for i := range n {
			n[i] = sorted(n[i])
		}
	}
	return tree
}

// A type with no fields that does not say it is a model takes no arguments.
func TestAnEmptyStructStillTakesNoArguments(t *testing.T) {
	type Nothing struct{}
	tool := twinOf[Nothing]().tool
	if got := string(tool.Parameters); got != `{"type": "object", "properties": {}, "additionalProperties": false}` {
		t.Errorf("OpenAI: %s", got)
	}
	if got := geminiParameters(t, tool); got != "" {
		t.Errorf("Gemini: %s", got)
	}
	if _, err := tool.Call(context.Background(), nil, json.RawMessage(`[]`)); err != nil {
		t.Error(err)
	}
}

// Two calls never share a default's slice.
func TestADefaultIsANewValueEachTime(t *testing.T) {
	read := func() DefListFull {
		v, err := twins["DefListFull"].tool.Call(context.Background(), nil, nil)
		if err != nil {
			t.Fatal(err)
		}
		return v.(DefListFull)
	}
	read().V[0] = 9
	if got := read().V[0]; got != 1 {
		t.Errorf("a changed default came back: %d", got)
	}
}

func TestALimitIsRefusedInPydanticsWords(t *testing.T) {
	for _, c := range []struct{ model, text, want string }{
		{"IntGeLe", `{"v": 21}`, "IntGeLe: 'v': input should be less than or equal to 20"},
		{"IntGtLt", `{"v": 1}`, "IntGtLt: 'v': input should be greater than 1"},
		{"StrLen", `{"v": ""}`, "StrLen: 'v': string should have at least 1 character"},
		{"StrLen", `{"v": "abcd"}`, "StrLen: 'v': string should have at most 3 characters"},
		{"ListLen", `{"v": []}`, "ListLen: 'v': list should have at least 1 item after validation, not 0"},
		{"DictLen", `{"v": {"a": 1, "b": 2}}`, "DictLen: 'v': dictionary should have at most 1 item after validation, not 2"},
	} {
		if _, err := twins[c.model].tool.Call(context.Background(), nil, json.RawMessage(c.text)); err == nil || err.Error() != c.want {
			t.Errorf("%s %s: %v, want %s", c.model, c.text, err, c.want)
		}
	}
}

func TestAWrongTagIsAnError(t *testing.T) {
	type inner struct {
		V int `json:"v" limits:"min_length=1"`
	}
	for name, c := range map[string]struct {
		v    any
		want string
	}{
		"not JSON": {struct {
			V int `json:"v" default:"three"`
		}{}, "not JSON"},
		"another type": {struct {
			V int `json:"v" default:"[]"`
		}{}, "valid integer"},
		"null for a value": {struct {
			V int `json:"v" default:"null"`
		}{}, "not null"},
		"outside the enum": {struct {
			V Tone `json:"v" default:"loud"`
		}{}, "'soft' or 'firm'"},
		"both": {struct {
			V []int `json:"v" default:"[]" default_factory:"[]"`
		}{}, "not both"},
		"nested, unknown for the type": {struct {
			V []inner `json:"v"`
		}{}, `"min_length" is not a limit of a int (ge, gt, le, lt)`},
		"no number": {struct {
			V int `json:"v" limits:"ge"`
		}{}, "ge wants a number"},
		"a bool has none": {struct {
			V bool `json:"v" limits:"ge=1"`
		}{}, "a bool has no limits"},
	} {
		if _, err := voqalize.JSONSchema(c.v); err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s: JSONSchema: %v", name, err)
		}
		if _, err := voqalize.NewAppEvents(c.v); err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s: NewAppEvents: %v", name, err)
		}
	}
}

// A tool's parameters on Gemini follow the Python signature a port names.
func TestParamDeclaresAPythonSignature(t *testing.T) {
	type Flat struct {
		SKU      string  `json:"sku"`
		Quantity int     `json:"quantity" default:"1"`
		Tone     Tone    `json:"tone" default:"firm"`
		Leaves   []Leaf  `json:"leaves" default:"[]"`
		Note     *string `json:"note" default:"null"`
	}
	type Seek struct {
		StartSec int `json:"start_sec" default:"0"`
	}
	type Place struct {
		Z      []Leaf `json:"z"`
		Leaf   Leaf   `json:"leaf"`
		Extra  any    `json:"extra"`
		Maybe  *Leaf  `json:"maybe"`
		Tone   Tone   `json:"tone"`
		Nested Nested `json:"nested"`
		Note   any    `json:"note" default:"null"`
	}
	type Alone struct {
		Leaf Leaf `json:"leaf"`
	}
	type Anything struct {
		Extra any `json:"extra"`
	}
	flat, seek, named := twinOf[Flat]().tool, twinOf[Seek]().tool, twins["Act"].tool
	place, alone, anything := twinOf[Place]().tool, twinOf[Alone]().tool, twinOf[Anything]().tool
	named.Param = "action"
	for _, tool := range []*voice.Tool{&flat, &seek, &place, &alone, &anything} {
		tool.Param = voice.FlatParams
	}
	want := fieldTagTables(t).Params
	for name, tool := range map[string]voice.Tool{
		"flat": flat, "seek": seek, "named": named, "place": place, "alone": alone, "anything": anything,
	} {
		if got := geminiParameters(t, tool); got != want[name] {
			t.Errorf("%s\n got %s\nwant %s", name, got, want[name])
		}
	}
}

func returning[R any]() voice.Tool {
	return voice.NewTool("show", "Show.", func(context.Context, *voqalize.Session, DefInt) (R, error) { return *new(R), nil })
}

func TestAResultIsDeclaredAsPydanticDeclaresIt(t *testing.T) {
	want := fieldTagTables(t).Results
	for name, tool := range map[string]voice.Tool{
		"flat": returning[string](), "place": returning[Result](), "alone": returning[[]Result](), "anything": returning[map[string]*Result](),
	} {
		if got, _ := geminiDeclaration(t, tool).ResponseJsonSchema.(json.RawMessage); string(got) != want[name] {
			t.Errorf("%s\n got %s\nwant %s", name, got, want[name])
		}
	}
}
