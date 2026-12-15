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

	if _, err := invoke(context.Background(), nil, tool, map[string]any{"args": map[string]any{
		"section": "nope", "count": 1, "ratio": 1, "tags": []any{},
	}}); err == nil {
		t.Error("a value outside the enum ran the tool")
	}
	if _, err := invoke(context.Background(), nil, tool, map[string]any{}); err == nil ||
		err.Error() != "show() missing 1 required positional argument: 'args'" {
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
