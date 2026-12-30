package gemini

// Ports of the Python SDK's tests/unit/test_flat_parameters.py: why a tool
// takes one model.
//
// test_a_flat_json_native_parameter_is_fine, test_a_flat_literal_raises_before_
// the_tool_is_called, test_a_flat_parameter_that_needs_parsing_is_rejected:
// not ported: they pin google-genai's isinstance checks on a flat parameter
// (str, Literal, date, ...), and Go has no flat parameters: voice.NewTool's
// argument is always one struct type, decoded by Tool.Call.
//
// test_the_interactions_path_parses_the_model_and_nothing_else: not ported:
// the Interactions engine is not in Go (D1).
//
// test_a_model_whose_own_fields_are_still_forward_refs_does_not_declare: not
// ported: postponed annotations are Python's; a Go type is complete at
// compile time. Its other half, that a model naming a type declared after it
// declares, is TestAModelNamingALaterTypeDeclares.

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"github.com/voqalize/voqalize-go"
	"github.com/voqalize/voqalize-go/voice"
)

type Payload struct {
	Section SectionName `json:"section"`
	Count   int         `json:"count"`
	Ratio   float64     `json:"ratio"`
	Tags    []string    `json:"tags"`
}

// TestOneModelParameterParsesEveryOneOfThem: the one argument struct is
// validated as pydantic validates Python's model (enum, integer, list), out of
// the call's {"args": {...}}, whole numbers back to integers.
func TestOneModelParameterParsesEveryOneOfThem(t *testing.T) {
	needCore(t)
	var got Payload
	tool := voice.NewTool("show", "Show.", func(_ context.Context, _ *voqalize.Session, p Payload) (string, error) {
		got = p
		return "ok", nil
	})
	args := wholeNumbers(map[string]any{"args": map[string]any{
		"section": "meals", "count": 3.0, "ratio": 1.5, "tags": []any{"a"},
	}}).(map[string]any)
	if _, err := invoke(context.Background(), nil, tool, args); err != nil {
		t.Fatal(err)
	}
	eq(t, "payload", got, Payload{Section: "meals", Count: 3, Ratio: 1.5, Tags: []string{"a"}})

	_, err := invoke(context.Background(), nil, tool, map[string]any{"args": map[string]any{
		"section": "nope", "count": 1, "ratio": 1, "tags": []any{},
	}})
	// google-genai's UnknownFunctionCallArgumentError wrapper; the error
	// inside is Go's decoder's (Python's is pydantic's).
	wantPrefix := "Failed to parse parameter args for function show from function call part because function call argument value " +
		"{'section': 'nope', 'count': 1, 'ratio': 1, 'tags': []} is not compatible with parameter annotation " +
		"<class 'github.com/voqalize/voqalize-go/gemini.Payload'>, due to error Payload: 'section': "
	if err == nil || !strings.HasPrefix(err.Error(), wantPrefix) {
		t.Errorf("a value outside the enum: %v", err)
	}
	if _, err := invoke(context.Background(), nil, tool, map[string]any{}); err == nil ||
		err.Error() != "Failed to invoke function show with converted arguments {} from model returned "+
			"function call argument {} because of error show() missing 1 required positional argument: 'args'" {
		t.Errorf("a call without args: %v", err)
	}
}

type Rebuilt struct {
	Rows []RebuiltRow `json:"rows,omitempty"`
}

type RebuiltRow struct {
	Name string `json:"name"`
}

func TestAModelNamingALaterTypeDeclares(t *testing.T) {
	d, err := declare(voice.Tool{Name: "compare", Description: "Compare rows.", Args: Rebuilt{}, Result: ""})
	if err != nil {
		t.Fatal(err)
	}
	var schema struct {
		Properties map[string]struct {
			Properties map[string]json.RawMessage `json:"properties"`
		} `json:"properties"`
		Defs map[string]json.RawMessage `json:"$defs"`
	}
	if err := json.Unmarshal(d.ParametersJsonSchema.(json.RawMessage), &schema); err != nil {
		t.Fatal(err)
	}
	if _, ok := schema.Properties["args"].Properties["rows"]; !ok || len(schema.Properties["args"].Properties) != 1 {
		t.Errorf("args properties %v, want rows", schema.Properties["args"].Properties)
	}
	if _, ok := schema.Defs["RebuiltRow"]; !ok {
		t.Errorf("$defs %v, want RebuiltRow lifted to the top", schema.Defs)
	}
}

type WrapRow struct {
	Name string `json:"name"`
}

type WrapPick struct {
	Which *SectionName `json:"which,omitempty"`
	Rows  []WrapRow    `json:"rows,omitempty"`
	N     int          `json:"n,omitempty"`
	Ratio float64      `json:"ratio,omitempty"`
	OK    bool         `json:"ok,omitempty"`
}

// TestAFailingToolIsAnsweredInGoogleGenaisWrapper: the text is google-genai's
// FunctionInvocationError, byte for byte as Python's (probed in the venv:
// _extra_utils.invoke_function_from_dict_args_async on the same model).
func TestAFailingToolIsAnsweredInGoogleGenaisWrapper(t *testing.T) {
	needCore(t)
	tool := voice.NewTool("pick", "Pick.", func(context.Context, *voqalize.Session, WrapPick) (string, error) {
		return "", errors.New("kaboom")
	})
	args := wholeNumbers(map[string]any{"args": map[string]any{
		"which": "meals", "rows": []any{map[string]any{"name": "a"}}, "n": 3.0, "ratio": 1.5, "ok": true,
	}}).(map[string]any)
	_, err := invoke(context.Background(), nil, tool, args)
	want := "Failed to invoke function pick with converted arguments {'args': WrapPick(which='meals', rows=[WrapRow(name='a')], n=3, ratio=1.5, ok=True)} " +
		"from model returned function call argument {'args': {'which': 'meals', 'rows': [{'name': 'a'}], 'n': 3, 'ratio': 1.5, 'ok': True}} because of error kaboom"
	if err == nil || err.Error() != want {
		t.Errorf("error\n got %v\nwant %s", err, want)
	}

	boom := voice.NewTool("boom", "Fail.", func(context.Context, *voqalize.Session, struct{}) (string, error) {
		panic("kaboom")
	})
	_, err = invoke(context.Background(), nil, boom, map[string]any{})
	want = "Failed to invoke function boom with converted arguments {} from model returned function call argument {} because of error kaboom"
	if err == nil || err.Error() != want {
		t.Errorf("panic: %v", err)
	}
}

// TestArgumentErrorsAreTheDecoders pins isArgumentError against
// voice.NewTool's decoder: each way it refuses arguments is left unwrapped
// (google-genai refuses them before the call), and a tool's own error is not
// mistaken for one.
func TestArgumentErrorsAreTheDecoders(t *testing.T) {
	needCore(t)
	tool := voice.NewTool("show", "Show.", func(context.Context, *voqalize.Session, Payload) (string, error) {
		return "", errors.New("kaboom")
	})
	for _, raw := range []string{
		`{"section": "nope", "count": 1, "ratio": 1, "tags": []}`,
		`{"section": "meals", "count": "x", "ratio": 1, "tags": []}`,
		`{"count": 1, "ratio": 1, "tags": []}`,
		`{"section": null, "count": 1, "ratio": 1, "tags": []}`,
		`[]`,
	} {
		_, err := tool.Call(context.Background(), nil, json.RawMessage(raw))
		if err == nil || !isArgumentError(err, tool) {
			t.Errorf("%s: %v is not read as the decoder's", raw, err)
		}
	}
	if _, err := tool.Call(context.Background(), nil, json.RawMessage(`{"section": "meals", "count": 1, "ratio": 1, "tags": []}`)); err == nil || isArgumentError(err, tool) {
		t.Errorf("the tool's own error %v read as the decoder's", err)
	}
	if isArgumentError(errors.New("kaboom"), tool) {
		t.Error("a tool's own error read as the decoder's")
	}
	// A tool's own error that happens to read like the decoder's is still
	// the tool's: the decoder's is told by its type, not its text.
	for _, own := range []string{"Payload: out of stock", "Payload.section: gone", "arguments must be a JSON object, got 1"} {
		named := voice.NewTool("show", "Show.", func(context.Context, *voqalize.Session, Payload) (string, error) {
			return "", errors.New(own)
		})
		_, err := named.Call(context.Background(), nil, json.RawMessage(`{"section": "meals", "count": 1, "ratio": 1, "tags": []}`))
		if err == nil || isArgumentError(err, named) {
			t.Errorf("the tool's own error %v read as the decoder's", err)
		}
	}
}

// A value of args that is not an object is refused before any validation,
// in google-genai's shorter text (no "due to error"), its value as Python's
// str writes it.
func TestANonObjectArgsIsRefusedBeforeValidation(t *testing.T) {
	needCore(t)
	ran := false
	tool := voice.NewTool("show", "Show.", func(context.Context, *voqalize.Session, Payload) (string, error) {
		ran = true
		return "ok", nil
	})
	for v, shown := range map[any]string{"meals": "meals", nil: "None", 3: "3"} {
		_, err := invoke(context.Background(), nil, tool, map[string]any{"args": v})
		want := "Failed to parse parameter args for function show from function call part because function call argument value " +
			shown + " is not compatible with parameter annotation <class 'github.com/voqalize/voqalize-go/gemini.Payload'>."
		if err == nil || err.Error() != want {
			t.Errorf("%v: %v\nwant %s", v, err, want)
		}
	}
	_, err := invoke(context.Background(), nil, tool, map[string]any{"args": []any{1.0}})
	if err == nil || !strings.HasSuffix(err.Error(), "value [1.0] is not compatible with parameter annotation <class 'github.com/voqalize/voqalize-go/gemini.Payload'>.") {
		t.Errorf("a list: %v", err)
	}
	if ran {
		t.Error("ran")
	}
}

// A tool that fails after its arguments were read laxly shows them as read
// (pydantic's repr of the model: "3" became 3), as google-genai's
// FunctionInvocationError does. Python's text, from the parity venv.
func TestAFailedCallShowsTheArgumentsAsRead(t *testing.T) {
	needCore(t)
	tool := voice.NewTool("show", "Show.", func(context.Context, *voqalize.Session, Payload) (string, error) {
		return "", errors.New("kaboom")
	})
	_, err := invoke(context.Background(), nil, tool, map[string]any{"args": map[string]any{
		"section": "meals", "count": "3", "ratio": "1.5", "tags": []any{},
	}})
	want := "Failed to invoke function show with converted arguments {'args': Payload(section='meals', count=3, ratio=1.5, tags=[])} " +
		"from model returned function call argument {'args': {'section': 'meals', 'count': '3', 'ratio': '1.5', 'tags': []}} because of error kaboom"
	if err == nil || err.Error() != want {
		t.Errorf("got  %v\nwant %s", err, want)
	}
}

// A tool whose Param is named is called with that parameter and its errors
// say so; with voice.FlatParams the call's arguments are the struct's fields.
func TestParamSaysWhereACallsArgumentsAre(t *testing.T) {
	needCore(t)
	var got Payload
	tool := voice.NewTool("show", "Show.", func(_ context.Context, _ *voqalize.Session, p Payload) (string, error) {
		got = p
		return "ok", nil
	})
	fields := map[string]any{"section": "meals", "count": 3, "ratio": 1.5, "tags": []any{"a"}}
	want := Payload{Section: "meals", Count: 3, Ratio: 1.5, Tags: []string{"a"}}

	tool.Param = "action"
	if _, err := invoke(context.Background(), nil, tool, map[string]any{"action": fields}); err != nil {
		t.Fatal(err)
	}
	eq(t, "named", got, want)
	_, err := invoke(context.Background(), nil, tool, map[string]any{"args": fields})
	if err == nil || !strings.HasSuffix(err.Error(), "because of error show() missing 1 required positional argument: 'action'") {
		t.Errorf("under another name: %v", err)
	}
	_, err = invoke(context.Background(), nil, tool, map[string]any{"action": map[string]any{}})
	if err == nil || !strings.HasPrefix(err.Error(), "Failed to parse parameter action for function show ") {
		t.Errorf("refused: %v", err)
	}

	got, tool.Param = Payload{}, voice.FlatParams
	if _, err := invoke(context.Background(), nil, tool, fields); err != nil {
		t.Fatal(err)
	}
	eq(t, "flat", got, want)
	if _, err = invoke(context.Background(), nil, tool, map[string]any{}); err == nil || err.Error() != "Payload: 'section': field required" {
		t.Errorf("flat, refused: %v", err)
	}
}

type NoArgs struct{ voice.EmptyModel }

// A model with no fields is still one required parameter, as in Python; the
// texts are google-genai's.
func TestAModelWithNoFieldsIsARequiredParameter(t *testing.T) {
	needCore(t)
	ran := 0
	tool := voice.NewTool("end_call", "Hang up.", func(context.Context, *voqalize.Session, NoArgs) (string, error) {
		ran++
		return "ended", nil
	})
	for _, args := range []map[string]any{{"args": map[string]any{}}, {"args": map[string]any{"x": 1}}} {
		if _, err := invoke(context.Background(), nil, tool, args); err != nil {
			t.Errorf("%v: %v", args, err)
		}
	}
	_, err := invoke(context.Background(), nil, tool, map[string]any{})
	if err == nil || !strings.HasSuffix(err.Error(), "end_call() missing 1 required positional argument: 'args'") {
		t.Errorf("left out: %v", err)
	}
	if _, err := invoke(context.Background(), nil, tool, map[string]any{"args": nil}); err == nil {
		t.Error("null was accepted")
	}
	if ran != 2 {
		t.Errorf("ran %d times", ran)
	}
}
