package voice

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"github.com/voqalize/voqalize-go"
)

// Ports of the Python SDK's tests/unit/test_portable_tools.py: tools declared
// for the JSON-schema layers (Python's _portable.declare; Go's NewTool).
//
// test_plain_parameters_are_validated_before_the_call: not ported as written:
// Go has no plain parameters (a function's parameter names are not known at
// run time), so every tool takes one argument struct. Its validation half
// (an enum value outside the enum is refused before the call) is
// TestArgumentsAreValidatedBeforeTheCall, on a struct. pydantic's lax
// coercion ({"level": "2"} read as 2) is not reproduced: Go refuses a value
// of the wrong JSON type (doc/phase4-seams.md, section 3).
//
// test_a_sync_tool_is_refused: not ported: Go has one kind of function, so
// there is no synchronous tool to refuse.

type Where struct {
	City   string `json:"city"`
	Nights int    `json:"nights,omitempty"`
}

func (Where) JSONSchemaDescription() string { return "Where to go." }

type Kind string

func (Kind) JSONSchemaEnum() []any { return []any{"work", "leisure"} }

type Trip struct {
	Where Where  `json:"where" jsonschema:"The place."`
	Kind  Kind   `json:"kind"`
	Back  *Where `json:"back,omitempty"`
}

func (Trip) JSONSchemaDescription() string { return "A trip." }

// pythonTrip is Python's declare(book).parameters for the equivalent pydantic
// model (Where, Trip with where: Where = Field(description="The place."),
// kind: Literal["work", "leisure"], back: Where | None = None), as json.dumps
// writes it, from the pinned SDK.
const pythonTrip = `{"description": "A trip.", "properties": {"where": {"description": "The place.", "properties": {"city": {"title": "City", "type": "string"}, "nights": {"default": 0, "title": "Nights", "type": "integer"}}, "required": ["city"], "title": "Where", "type": "object"}, "kind": {"enum": ["work", "leisure"], "title": "Kind", "type": "string"}, "back": {"anyOf": [{"description": "Where to go.", "properties": {"city": {"title": "City", "type": "string"}, "nights": {"default": 0, "title": "Nights", "type": "integer"}}, "required": ["city"], "title": "Where", "type": "object"}, {"type": "null"}], "default": null}}, "required": ["where", "kind"], "type": "object"}`

func TestOneModelIsDeclaredFlatWithItsRefsWrittenOut(t *testing.T) {
	var seen []Trip
	tool := NewTool("book", "Book a trip.", func(ctx context.Context, s *voqalize.Session, trip Trip) (string, error) {
		seen = append(seen, trip)
		return "booked", nil
	})
	if tool.Name != "book" || tool.Description != "Book a trip." {
		t.Fatal(tool.Name, tool.Description)
	}
	if got := string(tool.Parameters); got != pythonTrip {
		t.Fatalf("parameters\n got %s\nwant %s", got, pythonTrip)
	}
	if strings.Contains(string(tool.Parameters), "$defs") {
		t.Fatal("$defs left in")
	}
	got, err := tool.Call(context.Background(), nil, json.RawMessage(`{"where": {"city": "Pune"}, "kind": "work"}`))
	if err != nil || got != "booked" {
		t.Fatal(got, err)
	}
	if seen[0].Where.City != "Pune" || seen[0].Where.Nights != 0 {
		t.Fatalf("%+v", seen[0])
	}
	if _, ok := tool.Args.(Trip); !ok {
		t.Fatalf("Args %T", tool.Args)
	}
	if _, ok := tool.Result.(string); !ok {
		t.Fatalf("Result %T", tool.Result)
	}
}

type nudge struct {
	Level int  `json:"level"`
	Tone  tone `json:"tone,omitempty"`
}

type tone string

func (tone) JSONSchemaEnum() []any { return []any{"soft", "firm"} }

func TestArgumentsAreValidatedBeforeTheCall(t *testing.T) {
	calls := 0
	tool := NewTool("nudge", "Nudge.", func(ctx context.Context, s *voqalize.Session, a nudge) (string, error) {
		calls++
		return "ok", nil
	})
	var p map[string]any
	if err := json.Unmarshal(tool.Parameters, &p); err != nil {
		t.Fatal(err)
	}
	equal(t, "required", p["required"], []any{"level"})
	for _, args := range []string{
		`{"level": 1, "tone": "loud"}`, // outside the enum
		`{"tone": "soft"}`,             // a required field missing
		`{"level": "two"}`,             // no lax rule reads it as an int
		`{"level": null}`,              // null where the field takes none
		`[1]`,                          // not an object
		`{"Level": 1}`,                 // keys match exactly, case included
	} {
		_, err := tool.Call(context.Background(), nil, json.RawMessage(args))
		var ae *ArgumentsError
		if !errors.As(err, &ae) {
			t.Errorf("%s: %v is not an *ArgumentsError", args, err)
		}
	}
	if calls != 0 {
		t.Fatal("ran on refused arguments")
	}
	// pydantic's lax mode: "2" and 2.0 read as 2.
	for _, args := range []string{`{"level": 1}`, `{"level": 2, "tone": "firm", "extra": true}`, `{"level": "2"}`, `{"level": 2.0}`} {
		if _, err := tool.Call(context.Background(), nil, json.RawMessage(args)); err != nil {
			t.Errorf("%s: %v", args, err)
		}
	}
}

func TestNoParametersIsAnEmptyObject(t *testing.T) {
	tool := NewTool("ping", "Ping.", func(ctx context.Context, s *voqalize.Session, _ struct{}) (string, error) {
		return "pong", nil
	})
	if got := string(tool.Parameters); got != `{"type": "object", "properties": {}, "additionalProperties": false}` {
		t.Fatal(got)
	}
	for _, args := range []string{``, `{}`, `{"x": 1}`} {
		if got, err := tool.Call(context.Background(), nil, json.RawMessage(args)); got != "pong" || err != nil {
			t.Fatal(args, got, err)
		}
	}
}

type looped struct {
	Next *looped `json:"next,omitempty"`
}

func TestABadArgumentTypePanics(t *testing.T) {
	for name, build := range map[string]func(){
		"not a struct": func() {
			NewTool("x", "", func(context.Context, *voqalize.Session, int) (int, error) { return 0, nil })
		},
		"recursive": func() {
			NewTool("x", "", func(context.Context, *voqalize.Session, looped) (int, error) { return 0, nil })
		},
	} {
		t.Run(name, func(t *testing.T) {
			defer func() {
				if recover() == nil {
					t.Fatal("no panic")
				}
			}()
			build()
		})
	}
}

func TestNeedsResultNowMarksACopy(t *testing.T) {
	tool := NewTool("ping", "", func(context.Context, *voqalize.Session, struct{}) (string, error) { return "", nil })
	marked := NeedsResultNow(tool)
	if tool.resultNow || !marked.resultNow {
		t.Fatal("mark")
	}
}

func TestAToolWithNoFnIsAnError(t *testing.T) {
	if _, err := (Tool{Name: "x"}).Call(context.Background(), nil, nil); err == nil {
		t.Fatal("no error")
	}
}

func BenchmarkNewTool(b *testing.B) {
	type Row struct {
		ID   string   `json:"id" jsonschema:"The id."`
		Tags []string `json:"tags,omitempty"`
	}
	type Find struct {
		Query string `json:"query" jsonschema:"What to look for."`
		Most  *int   `json:"most,omitempty" limits:"ge=1"`
		Rows  []Row  `json:"rows"`
	}
	for b.Loop() {
		NewTool("find", "Find.", func(context.Context, *voqalize.Session, Find) (Row, error) { return Row{}, nil })
	}
}
