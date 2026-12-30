package gemini

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/voqalize/voqalize-go"
	"github.com/voqalize/voqalize-go/internal/tsgen/testdata/go/screen"
	"github.com/voqalize/voqalize-go/voice"
)

func declared(t *testing.T, tool voice.Tool) (params, response string) {
	t.Helper()
	d, err := declare(tool)
	if err != nil {
		t.Fatal(err)
	}
	return string(d.ParametersJsonSchema.(json.RawMessage)), string(d.ResponseJsonSchema.(json.RawMessage))
}

type Seek struct {
	Sec int `json:"sec" default:"0"`
}

// Copies of one tool that differ in Param are declared each its own way.
func TestEachParamHasItsOwnDeclaration(t *testing.T) {
	tool := voice.NewTool("seek", "Seek.", func(context.Context, *voqalize.Session, Seek) (string, error) { return "", nil })
	model := `{"properties":{"sec":{"default":0,"title":"Sec","type":"integer"}},"title":"Seek","type":"object"}`
	for range 2 {
		for param, want := range map[string]string{
			"":               `{"type":"object","properties":{"args":` + model + `},"required":["args"]}`,
			"to":             `{"type":"object","properties":{"to":` + model + `},"required":["to"]}`,
			voice.FlatParams: `{"type":"object","properties":{"sec":{"type":"integer","default":0}},"required":[]}`,
		} {
			tool.Param = param
			if got, _ := declared(t, tool); got != want {
				t.Errorf("Param %q\n got %s\nwant %s", param, got, want)
			}
		}
	}
}

// A type with fields of which none is JSON's: no arguments on OpenAI, a model
// with none on Gemini.
func TestATypeWithNoJSONFieldsIsDeclared(t *testing.T) {
	type Private struct {
		N int `json:"-"`
	}
	got, _ := declared(t, voice.NewTool("p", "P.", func(context.Context, *voqalize.Session, Private) (string, error) { return "", nil }))
	if want := `{"type":"object","properties":{"args":{"properties":{},"title":"Private","type":"object"}},"required":["args"]}`; got != want {
		t.Errorf("got  %s\nwant %s", got, want)
	}
}

var onOffer = "tea"

type Order struct {
	Item string `json:"item"`
}

func (Order) JSONSchemaFieldDescriptions() map[string]string {
	return map[string]string{"item": "Today: " + onOffer}
}

// What a method computes is asked for when the tool is built, and both
// providers are sent that.
func TestComputedDescriptionsAreThoseOfTheToolOnBothProviders(t *testing.T) {
	t.Cleanup(func() { onOffer = "tea" })
	build := func() voice.Tool {
		return voice.NewTool("order", "Order.", func(context.Context, *voqalize.Session, Order) (string, error) { return "", nil })
	}
	check := func(tool voice.Tool, want string) {
		t.Helper()
		params, _ := declared(t, tool)
		for provider, text := range map[string]string{"Gemini": params, "OpenAI": string(tool.Parameters)} {
			if !strings.Contains(text, "Today: "+want) {
				t.Errorf("%s: %s, want %s", provider, text, want)
			}
		}
	}
	first := build()
	onOffer = "soup"
	check(first, "tea")
	check(build(), "soup")
	check(first, "tea")
}

type (
	// Stored is a program's own type, tagged for other libraries.
	Stored struct {
		Tags  []string `json:"tags" default:"a,b"`
		Wait  int      `json:"wait" default:"5s" limits:"cpu"`
		Both  int      `json:"both" default:"1" default_factory:"2"`
		Slip  int      `json:"slip" defualt:"1"`
		Good  int      `json:"good" default:"1" limits:"ge=0"`
		Self  []Stored `json:"self" default:"[{}]"`
		Other string   `json:"other" limits:"min_length=1" default_factory:"x"`
	}
	ShowTable struct {
		Rows int `json:"rows"`
	}
	TwoTables struct {
		A screen.ShowTable `json:"a"`
		B ShowTable        `json:"b"`
	}
)

// A result's type is declared, never read: no tag of it can end a turn.
func TestAResultTypesTagsNeverBreakATurn(t *testing.T) {
	_, got := declared(t, voice.NewTool("t", "T.", func(context.Context, *voqalize.Session, Seek) (Stored, error) { return Stored{}, nil }))
	want := `{"$defs":{"Stored":{"properties":{` +
		`"tags":{"items":{"type":"string"},"title":"Tags","type":"array"},` +
		`"wait":{"title":"Wait","type":"integer"},"both":{"title":"Both","type":"integer"},"slip":{"title":"Slip","type":"integer"},` +
		`"good":{"default":1,"minimum":0,"title":"Good","type":"integer"},` +
		`"self":{"items":{"$ref":"#/$defs/Stored"},"title":"Self","type":"array"},` +
		`"other":{"minLength":1,"title":"Other","type":"string"}},` +
		`"required":["tags","wait","both","slip","self"],"title":"Stored","type":"object"}},"$ref":"#/$defs/Stored"}`
	if got != want {
		t.Errorf("got  %s\nwant %s", got, want)
	}
	_, got = declared(t, voice.NewTool("t", "T.", func(context.Context, *voqalize.Session, Seek) (TwoTables, error) { return TwoTables{}, nil }))
	if !strings.Contains(got, `"a":{"$ref":"#/$defs/ShowTable"},"b":{"$ref":"#/$defs/github__com__voqalize__voqalize-go__gemini__ShowTable"}`) {
		t.Errorf("two types of one name: %s", got)
	}
}

func TestAResultNoJSONCanHoldIsFoundByNewTool(t *testing.T) {
	type Live struct {
		Updates chan int `json:"updates"`
	}
	for range 2 {
		func() {
			defer func() {
				if p := fmt.Sprint(recover()); !strings.Contains(p, `NewTool("watch"): the result type: `) || !strings.Contains(p, "chan int cannot be sent as JSON") {
					t.Errorf("panic: %s", p)
				}
			}()
			voice.NewTool("watch", "Watch.", func(context.Context, *voqalize.Session, Seek) (Live, error) { return Live{}, nil })
		}()
	}
	for name, refused := range map[string]func(){
		"a func": func() { returning[func()]() },
		"a func omitempty never omits": func() {
			returning[struct {
				F func() `json:"f,omitempty"`
			}]()
		},
		"an array of them":      func() { returning[[1]Live]() },
		"in an embedded struct": func() { returning[struct{ Live }]() },
	} {
		func() {
			defer func() {
				if recover() == nil {
					t.Errorf("%s: no panic", name)
				}
			}()
			refused()
		}()
	}
	if _, got := declared(t, voice.Tool{Name: "watch", Args: Seek{}, Result: Live{}}); got != `{}` {
		t.Errorf("built by hand: %s", got)
	}
}

// Python's text for async def seek(self, sec: int = 0) that raises kaboom,
// called with {"sec": 5}, but for the method's class.
func TestAFlatCallInErrorText(t *testing.T) {
	needCore(t)
	tool := voice.NewTool("seek", "Seek.", func(context.Context, *voqalize.Session, Seek) (string, error) {
		return "", errors.New("kaboom")
	})
	tool.Param = voice.FlatParams
	_, err := invoke(context.Background(), nil, tool, map[string]any{"sec": 5, "a": []any{"b", nil}})
	want := "Failed to invoke function seek with converted arguments {'sec': 5, 'a': ['b', None]} " +
		"from model returned function call argument {'sec': 5, 'a': ['b', None]} because of error kaboom"
	if err == nil || err.Error() != want {
		t.Errorf("got  %v\nwant %s", err, want)
	}
}

func returning[R any]() voice.Tool {
	return voice.NewTool("t", "T.", func(context.Context, *voqalize.Session, Seek) (R, error) { return *new(R), nil })
}

type (
	hook     struct{ Run func() }
	ownJSON  struct{ C chan int }
	ownText  struct{ C chan int }
	ownEmpty struct{}
	oddEnum  string
	misnamed struct {
		N int `json:"n"`
	}
)

func (ownJSON) MarshalJSON() ([]byte, error)  { return []byte(`{"c":1}`), nil }
func (*ownText) MarshalText() ([]byte, error) { return []byte("c"), nil }
func (ownEmpty) MarshalJSON() ([]byte, error) { return []byte("[]"), nil }
func (oddEnum) JSONSchemaEnum() []any         { return []any{func() {}} }
func (misnamed) JSONSchemaFieldDescriptions() map[string]string {
	return map[string]string{"m": "No such field.", "n": "The n."}
}

// Every one of these has values that JSON can hold, so a tool may return it.
func TestAResultThatCanBeSentIsDeclared(t *testing.T) {
	type (
		Pointer struct {
			Next *hook `json:"next"`
		}
		Below struct {
			List  []hook          `json:"list,omitempty"`
			Map   map[string]hook `json:"map"`
			None  [0]hook         `json:"none"`
			Fixed [2]*hook        `json:"fixed"`
		}
		LeftOut struct {
			F func()      `json:"f,omitzero"`
			C *complex128 `json:"c,omitempty"`
		}
		Odd struct {
			E oddEnum `json:"e"`
		}
		ByPointer struct {
			N int `json:"n"`
			*hook
		}
	)
	for name, c := range map[string]struct {
		tool voice.Tool
		want string
	}{
		"its own JSON":            {returning[ownJSON](), `{}`},
		"a pointer to its own":    {returning[*ownJSON](), `{"anyOf":[{},{"type":"null"}]}`},
		"its own text":            {returning[ownText](), `{"type":"string"}`},
		"its own JSON, no fields": {returning[ownEmpty](), `{}`},
		"a time":                  {returning[time.Time](), `{"format":"date-time","type":"string"}`},
		"a pointer to a hook":     {returning[*hook](), `{"anyOf":[{},{"type":"null"}]}`},
		"in a pointer": {returning[Pointer](), `{"properties":{"next":{"anyOf":[{},{"type":"null"}],"title":"Next"}},` +
			`"required":["next"],"title":"Pointer","type":"object"}`},
		"below others": {returning[Below](), `{"properties":{"list":{"default":[],"items":{},"title":"List","type":"array"},` +
			`"map":{"additionalProperties":true,"title":"Map","type":"object"},"none":{"items":{},"title":"None","type":"array"},` +
			`"fixed":{"items":{"anyOf":[{},{"type":"null"}]},"title":"Fixed","type":"array"}},` +
			`"required":["map","none","fixed"],"title":"Below","type":"object"}`},
		"left out": {returning[LeftOut](), `{"properties":{"f":{"title":"F"},` +
			`"c":{"anyOf":[{},{"type":"null"}],"default":null,"title":"C"}},"title":"LeftOut","type":"object"}`},
		"below an embedded pointer": {returning[ByPointer](), `{"properties":{"n":{"title":"N","type":"integer"},` +
			`"Run":{"title":"Run"}},"required":["n","Run"],"title":"ByPointer","type":"object"}`},
		"an enum of what JSON cannot hold": {returning[Odd](), `{"properties":{"e":{"title":"E"}},"required":["e"],"title":"Odd","type":"object"}`},
		"a description of no field": {returning[misnamed](), `{"properties":{"n":{"description":"The n.","title":"N","type":"integer"}},` +
			`"required":["n"],"title":"misnamed","type":"object"}`},
	} {
		if _, got := declared(t, c.tool); got != c.want {
			t.Errorf("%s:\n got %s\nwant %s", name, got, c.want)
		}
	}
}

// A program may give a tool another argument type after NewTool read the first.
func TestAToolWhoseArgsWereChangedIsDeclaredByThem(t *testing.T) {
	type Other struct {
		Name string `json:"name"`
	}
	tool := returning[string]()
	declared(t, tool)
	tool.Args = Other{}
	want := `{"type":"object","properties":{"args":{"properties":{"name":{"title":"Name","type":"string"}},` +
		`"required":["name"],"title":"Other","type":"object"}},"required":["args"]}`
	if got, _ := declared(t, tool); got != want {
		t.Errorf("got  %s\nwant %s", got, want)
	}
}

// tellers says something new each time it is asked.
type tellers struct {
	N int `json:"n"`
}

var told int

func (tellers) JSONSchemaFieldDescriptions() map[string]string {
	return map[string]string{"n": fmt.Sprintf("Answer %d.", told)}
}

// The declarations kept between turns are kept for what the types say, not for
// the types.
func TestAToolBuiltAgainSaysWhatItsTypesSayNow(t *testing.T) {
	for told = range 3 {
		tool := voice.NewTool("t", "T.", func(context.Context, *voqalize.Session, tellers) (tellers, error) { return tellers{}, nil })
		params, response := declared(t, tool)
		if want := fmt.Sprintf(`"description":"Answer %d."`, told); !strings.Contains(params, want) || !strings.Contains(response, want) {
			t.Errorf("want %s in\n%s\n%s", want, params, response)
		}
	}
}
